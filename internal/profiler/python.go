package profiler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
)

// ParsePythonTextStats parses Python cProfile text output, memray summary tables,
// or yappi statistics text.
func ParsePythonTextStats(title, text string) (*Profile, error) {
	if prof, err := parseCProfileText(title, text); err == nil {
		return prof, nil
	}
	if prof, err := parseMemrayText(title, text); err == nil {
		return prof, nil
	}
	if prof, err := parseYappiText(title, text); err == nil {
		return prof, nil
	}
	return nil, errors.New("unrecognized Python profile stats format")
}

// Example cProfile row:
//
//	100/50    0.012    0.000    0.045    0.001 /app/service.py:42(process_order)
var reCProfileRow = regexp.MustCompile(`^\s*(\d+)(?:/\d+)?\s+([0-9.]+)\s+[0-9.]+\s+([0-9.]+)\s+[0-9.]+\s+(.+?):(\d+)\((.+)\)\s*$`)

func parseCProfileText(title, text string) (*Profile, error) {
	root := &Frame{ID: "root", Function: "(root)"}
	var spots []HotSpot
	var totalUS int64
	var totalCalls int64

	for _, raw := range strings.Split(text, "\n") {
		m := reCProfileRow.FindStringSubmatch(raw)
		if len(m) == 0 {
			continue
		}
		calls, _ := strconv.ParseInt(m[1], 10, 64)
		totSec, _ := strconv.ParseFloat(m[2], 64)
		cumSec, _ := strconv.ParseFloat(m[3], 64)
		file := strings.TrimSpace(m[4])
		line, _ := strconv.Atoi(m[5])
		fn := strings.TrimSpace(m[6])
		selfUS := int64(totSec * 1_000_000)
		cumUS := int64(cumSec * 1_000_000)
		if cumUS < selfUS {
			cumUS = selfUS
		}
		totalUS += selfUS
		totalCalls += calls
		root.Children = append(root.Children, &Frame{
			Function:   fn,
			File:       file,
			Line:       line,
			SelfValue:  selfUS,
			TotalValue: cumUS,
			CallCount:  calls,
		})
		spots = append(spots, HotSpot{
			Key:        hotSpotKey(fn, file, line),
			Function:   fn,
			File:       file,
			Line:       line,
			SelfValue:  selfUS,
			TotalValue: cumUS,
			CallCount:  calls,
		})
	}
	if len(spots) == 0 {
		return nil, errors.New("no cProfile rows found")
	}
	prof := &Profile{
		Kind:         KindCProfile,
		Title:        title,
		SampleUnit:   "us",
		TotalValue:   totalUS,
		TotalSamples: totalCalls,
		Root:         root,
		HotSpots:     spots,
	}
	prof.Finalize()
	return prof, nil
}

// Memray summary row example:
//
//	│ process_data at app/worker.py:88 │ 12.4 MB │ 4.2 MB │ 120 │
//
// or space-separated:
//
//	process_data at app/worker.py:88   12.4 MB   4.2 MB   120
var reMemrayRow = regexp.MustCompile(`(?i)([A-Za-z0-9_<>.]+)\s+at\s+([^:\s│|]+):(\d+)\s*[│|]?\s*([0-9.]+)\s*(B|KB|KiB|MB|MiB|GB|GiB)\s*[│|]?\s*([0-9.]+)\s*(B|KB|KiB|MB|MiB|GB|GiB)`)

func parseMemrayText(title, text string) (*Profile, error) {
	if !strings.Contains(strings.ToLower(text), "memray") && !reMemrayRow.MatchString(text) {
		return nil, errors.New("not memray output")
	}
	root := &Frame{ID: "root", Function: "(root)"}
	var spots []HotSpot
	var totalBytes int64
	for _, raw := range strings.Split(text, "\n") {
		m := reMemrayRow.FindStringSubmatch(raw)
		if len(m) == 0 {
			continue
		}
		fn := strings.TrimSpace(m[1])
		file := strings.TrimSpace(m[2])
		line, _ := strconv.Atoi(m[3])
		totB := parseByteSize(m[4], m[5])
		ownB := parseByteSize(m[6], m[7])
		if totB < ownB {
			totB = ownB
		}
		totalBytes += ownB
		root.Children = append(root.Children, &Frame{
			Function:   fn,
			File:       file,
			Line:       line,
			SelfValue:  ownB,
			TotalValue: totB,
		})
		spots = append(spots, HotSpot{
			Key:        hotSpotKey(fn, file, line),
			Function:   fn,
			File:       file,
			Line:       line,
			SelfValue:  ownB,
			TotalValue: totB,
		})
	}
	if len(spots) == 0 {
		return nil, errors.New("no memray rows found")
	}
	prof := &Profile{
		Kind:       KindMemray,
		Title:      title,
		SampleUnit: "bytes",
		TotalValue: totalBytes,
		Root:       root,
		HotSpots:   spots,
	}
	prof.Finalize()
	return prof, nil
}

func parseByteSize(numStr, unit string) int64 {
	v, _ := strconv.ParseFloat(numStr, 64)
	switch strings.ToUpper(unit) {
	case "GB", "GIB":
		return int64(v * (1 << 30))
	case "MB", "MIB":
		return int64(v * (1 << 20))
	case "KB", "KIB":
		return int64(v * (1 << 10))
	default:
		return int64(v)
	}
}

// Yappi stats row example:
//
//	app/views.py:25 handle_request   42   0.015000   0.045000   0.001071
var reYappiRow = regexp.MustCompile(`^\s*([^:\s]+):(\d+)\s+([A-Za-z0-9_<>.]+)\s+(\d+)(?:/\d+)?\s+([0-9.]+)\s+([0-9.]+)`)

func parseYappiText(title, text string) (*Profile, error) {
	root := &Frame{ID: "root", Function: "(root)"}
	var spots []HotSpot
	var totalUS int64
	var totalCalls int64
	for _, raw := range strings.Split(text, "\n") {
		m := reYappiRow.FindStringSubmatch(raw)
		if len(m) == 0 {
			continue
		}
		file := strings.TrimSpace(m[1])
		line, _ := strconv.Atoi(m[2])
		fn := strings.TrimSpace(m[3])
		calls, _ := strconv.ParseInt(m[4], 10, 64)
		tsub, _ := strconv.ParseFloat(m[5], 64)
		ttot, _ := strconv.ParseFloat(m[6], 64)
		selfUS := int64(tsub * 1_000_000)
		totUS := int64(ttot * 1_000_000)
		if totUS < selfUS {
			totUS = selfUS
		}
		totalUS += selfUS
		totalCalls += calls
		root.Children = append(root.Children, &Frame{
			Function:   fn,
			File:       file,
			Line:       line,
			SelfValue:  selfUS,
			TotalValue: totUS,
			CallCount:  calls,
		})
		spots = append(spots, HotSpot{
			Key:        hotSpotKey(fn, file, line),
			Function:   fn,
			File:       file,
			Line:       line,
			SelfValue:  selfUS,
			TotalValue: totUS,
			CallCount:  calls,
		})
	}
	if len(spots) == 0 {
		return nil, errors.New("no yappi rows found")
	}
	prof := &Profile{
		Kind:         KindYappi,
		Title:        title,
		SampleUnit:   "us",
		TotalValue:   totalUS,
		TotalSamples: totalCalls,
		Root:         root,
		HotSpots:     spots,
	}
	prof.Finalize()
	return prof, nil
}

const pstatsMarshalReaderScript = `
import json, pstats, sys
st = pstats.Stats(sys.argv[1])
rows = []
for (filename, line, func), (cc, nc, tt, ct, callers) in st.stats.items():
    rows.append({
        "file": filename,
        "line": line,
        "func": func,
        "calls": nc,
        "self_us": int(tt * 1000000),
        "total_us": int(ct * 1000000),
    })
print(json.dumps({"rows": rows}))
`

type pstatsJSONDump struct {
	Rows []struct {
		File    string `json:"file"`
		Line    int    `json:"line"`
		Func    string `json:"func"`
		Calls   int64  `json:"calls"`
		SelfUS  int64  `json:"self_us"`
		TotalUS int64  `json:"total_us"`
	} `json:"rows"`
}

// ReadPythonPStats invokes the project Python interpreter with direct argv to read
// a binary marshal cProfile (.pstats / .prof) file.
func ReadPythonPStats(ctx context.Context, pythonBin, path string) (*Profile, error) {
	if strings.TrimSpace(pythonBin) == "" {
		var err error
		pythonBin, err = exec.LookPath("python3")
		if err != nil {
			pythonBin, err = exec.LookPath("python")
			if err != nil {
				return nil, errors.New("python interpreter not found to decode binary .pstats snapshot")
			}
		}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := procutil.CommandContext(runCtx, pythonBin, "-c", pstatsMarshalReaderScript, path)
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("read binary pstats via python: %w", err)
	}
	var dump pstatsJSONDump
	if err := json.Unmarshal(out, &dump); err != nil {
		return nil, fmt.Errorf("decode pstats JSON: %w", err)
	}
	root := &Frame{ID: "root", Function: "(root)"}
	var spots []HotSpot
	var totalUS, totalCalls int64
	for _, r := range dump.Rows {
		totalUS += r.SelfUS
		totalCalls += r.Calls
		tot := max(r.SelfUS, r.TotalUS)
		root.Children = append(root.Children, &Frame{
			Function:   r.Func,
			File:       r.File,
			Line:       r.Line,
			SelfValue:  r.SelfUS,
			TotalValue: tot,
			CallCount:  r.Calls,
		})
		spots = append(spots, HotSpot{
			Key:        hotSpotKey(r.Func, r.File, r.Line),
			Function:   r.Func,
			File:       r.File,
			Line:       r.Line,
			SelfValue:  r.SelfUS,
			TotalValue: tot,
			CallCount:  r.Calls,
		})
	}
	prof := &Profile{
		Kind:         KindCProfile,
		Title:        filepath.Base(path),
		SourcePath:   path,
		SampleUnit:   "us",
		TotalValue:   totalUS,
		TotalSamples: totalCalls,
		Root:         root,
		HotSpots:     spots,
	}
	prof.Finalize()
	return prof, nil
}

// IsProfileFile reports whether a filename uses a recognized profiler snapshot extension.
func IsProfileFile(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".cpuprofile", ".pprof", ".prof", ".pstats", ".memray", ".yappi":
		return true
	default:
		return false
	}
}

// ParseBytes detects and parses profile data from memory.
func ParseBytes(name string, data []byte) (*Profile, error) {
	if len(data) == 0 {
		return nil, errors.New("profile snapshot is empty")
	}
	ext := strings.ToLower(filepath.Ext(name))
	title := filepath.Base(name)
	trimmed := strings.TrimSpace(string(data))

	// JSON .cpuprofile
	if ext == ".cpuprofile" || strings.HasPrefix(trimmed, "{") {
		if prof, err := ParseCPUProfile(title, data); err == nil {
			return prof, nil
		}
	}
	// Go pprof (gzipped or protobuf or text)
	if ext == ".pprof" || (len(data) >= 2 && data[0] == 0x1f && data[1] == 0x8b) {
		if prof, err := ParsePprof(title, data); err == nil {
			return prof, nil
		}
	}
	// Python text stats (cProfile / memray / yappi)
	if prof, err := ParsePythonTextStats(title, string(data)); err == nil {
		return prof, nil
	}
	// Fallback: try pprof protobuf/text even for .prof extension.
	if prof, err := ParsePprof(title, data); err == nil {
		return prof, nil
	}
	return nil, fmt.Errorf("unsupported profile format for %s", title)
}

// ParseFile reads and parses a profile snapshot from disk, using pythonBin for
// binary Python marshal .pstats/.prof files when needed.
func ParseFile(ctx context.Context, path, pythonBin string) (*Profile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	prof, parseErr := ParseBytes(path, data)
	if parseErr == nil {
		prof.SourcePath = path
		return prof, nil
	}
	ext := strings.ToLower(filepath.Ext(path))
	if ext == ".pstats" || ext == ".prof" {
		if pyProf, pyErr := ReadPythonPStats(ctx, pythonBin, path); pyErr == nil {
			return pyProf, nil
		}
	}
	return nil, parseErr
}
