package workspace

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
)

// TypeScriptDiagnostic represents a single compiler diagnostic parsed from `tsc`.
type TypeScriptDiagnostic struct {
	File      string // project-relative slash path
	Line      int    // 0-based line
	Column    int    // 0-based UTF-16 column
	EndColumn int    // 0-based end column (best effort)
	Severity  string // "error", "warning", "message"
	Code      string // e.g. "TS2322"
	Message   string
}

// TypeScriptWatchSnapshot is emitted by the `tsc --noEmit --watch` stream as
// compilations start, produce diagnostics, and complete.
type TypeScriptWatchSnapshot struct {
	Running      bool
	Compiling    bool
	Diagnostics  []TypeScriptDiagnostic
	ErrorCount   int
	WarningCount int
	Status       string
	LogLine      string
}

var (
	ansiEscapePattern = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]|\x1b\][^\x07]*\x07`)
	// Standard tsc output: path/file.ts(10,5): error TS2322: Message
	tscStandardPattern = regexp.MustCompile(`^(.+?)\((\d+),(\d+)\):\s*(error|warning|message)\s+(TS\d+):\s*(.+)$`)
	// Pretty tsc output: path/file.ts:10:5 - error TS2322: Message
	tscPrettyPattern = regexp.MustCompile(`^(.+?):(\d+):(\d+)\s*-\s*(error|warning|message)\s+(TS\d+):\s*(.+)$`)
	// Global error without file location: error TS6053: File 'foo.ts' not found.
	tscGlobalPattern = regexp.MustCompile(`^(error|warning|message)\s+(TS\d+):\s*(.+)$`)
	// Watch summary: Found 3 errors. Watching for file changes.
	tscFoundSummaryPattern = regexp.MustCompile(`Found\s+(\d+)\s+errors?\b`)
)

// StripANSI removes ANSI escape sequences from compiler/test output lines.
func StripANSI(s string) string {
	return ansiEscapePattern.ReplaceAllString(s, "")
}

// ParseTSCOutputLine parses a single line of `tsc` output into a TypeScriptDiagnostic.
func ParseTSCOutputLine(projectRoot, rawLine string) (TypeScriptDiagnostic, bool) {
	line := strings.TrimSpace(StripANSI(rawLine))
	if line == "" {
		return TypeScriptDiagnostic{}, false
	}

	var fileRaw, lineStr, colStr, severity, code, message string
	if m := tscStandardPattern.FindStringSubmatch(line); m != nil {
		fileRaw, lineStr, colStr, severity, code, message = m[1], m[2], m[3], m[4], m[5], m[6]
	} else if m := tscPrettyPattern.FindStringSubmatch(line); m != nil {
		fileRaw, lineStr, colStr, severity, code, message = m[1], m[2], m[3], m[4], m[5], m[6]
	} else if m := tscGlobalPattern.FindStringSubmatch(line); m != nil {
		severity, code, message = m[1], m[2], m[3]
		return TypeScriptDiagnostic{
			File:     "tsconfig.json",
			Line:     0,
			Column:   0,
			Severity: strings.ToLower(severity),
			Code:     code,
			Message:  strings.TrimSpace(message),
		}, true
	} else {
		return TypeScriptDiagnostic{}, false
	}

	lineNum, err1 := strconv.Atoi(lineStr)
	colNum, err2 := strconv.Atoi(colStr)
	if err1 != nil || err2 != nil {
		return TypeScriptDiagnostic{}, false
	}
	if lineNum > 0 {
		lineNum--
	}
	if colNum > 0 {
		colNum--
	}
	rel := normalizeTSCFilePath(projectRoot, fileRaw)
	if rel == "" {
		return TypeScriptDiagnostic{}, false
	}
	return TypeScriptDiagnostic{
		File:      rel,
		Line:      lineNum,
		Column:    colNum,
		EndColumn: colNum + 1,
		Severity:  strings.ToLower(severity),
		Code:      code,
		Message:   strings.TrimSpace(message),
	}, true
}

func normalizeTSCFilePath(projectRoot, raw string) string {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" {
		return ""
	}
	if projectRoot != "" && filepath.IsAbs(cleaned) {
		if rel, err := filepath.Rel(projectRoot, cleaned); err == nil && filepath.IsLocal(rel) {
			cleaned = rel
		} else if realRoot, err := filepath.EvalSymlinks(projectRoot); err == nil {
			if realFile, err := filepath.EvalSymlinks(cleaned); err == nil {
				if rel, err := filepath.Rel(realRoot, realFile); err == nil && filepath.IsLocal(rel) {
					cleaned = rel
				}
			}
		}
	}
	cleaned = filepath.ToSlash(filepath.Clean(cleaned))
	cleaned = strings.TrimPrefix(cleaned, "./")
	return cleaned
}

// TypeScriptWatchParser accumulates streaming `tsc --noEmit --watch` lines across
// incremental compilation cycles and emits clean snapshots.
type TypeScriptWatchParser struct {
	projectRoot string
	compiling   bool
	current     []TypeScriptDiagnostic
	lastReady   []TypeScriptDiagnostic
}

// NewTypeScriptWatchParser creates a parser bound to projectRoot.
func NewTypeScriptWatchParser(projectRoot string) *TypeScriptWatchParser {
	return &TypeScriptWatchParser{projectRoot: projectRoot}
}

// Feed processes one line from `tsc --noEmit --watch`.
// It returns (snapshot, true) whenever the visible diagnostic state or compile status changes.
func (p *TypeScriptWatchParser) Feed(rawLine string) (TypeScriptWatchSnapshot, bool) {
	clean := strings.TrimRight(StripANSI(rawLine), "\r\n")
	trimmed := strings.TrimSpace(clean)
	if trimmed == "" {
		return TypeScriptWatchSnapshot{}, false
	}

	lower := strings.ToLower(trimmed)
	if strings.Contains(lower, "starting compilation in watch mode") ||
		strings.Contains(lower, "file change detected. starting incremental compilation") {
		p.compiling = true
		p.current = p.current[:0]
		return TypeScriptWatchSnapshot{
			Running:      true,
			Compiling:    true,
			Diagnostics:  slices.Clone(p.lastReady),
			ErrorCount:   countTSBySeverity(p.lastReady, "error"),
			WarningCount: countTSBySeverity(p.lastReady, "warning"),
			Status:       trimmed,
			LogLine:      trimmed,
		}, true
	}

	if diag, ok := ParseTSCOutputLine(p.projectRoot, trimmed); ok {
		p.current = append(p.current, diag)
		return TypeScriptWatchSnapshot{
			Running:      true,
			Compiling:    p.compiling,
			Diagnostics:  slices.Clone(p.current),
			ErrorCount:   countTSBySeverity(p.current, "error"),
			WarningCount: countTSBySeverity(p.current, "warning"),
			Status:       "",
			LogLine:      trimmed,
		}, true
	}

	// Continuation indented detail line for the previous diagnostic.
	if len(p.current) > 0 && (strings.HasPrefix(clean, "  ") || strings.HasPrefix(clean, "\t")) &&
		!tscFoundSummaryPattern.MatchString(trimmed) {
		last := &p.current[len(p.current)-1]
		if !strings.Contains(last.Message, trimmed) {
			last.Message += "\n" + trimmed
		}
		return TypeScriptWatchSnapshot{}, false
	}

	if tscFoundSummaryPattern.MatchString(trimmed) {
		p.compiling = false
		p.lastReady = slices.Clone(p.current)
		return TypeScriptWatchSnapshot{
			Running:      true,
			Compiling:    false,
			Diagnostics:  slices.Clone(p.lastReady),
			ErrorCount:   countTSBySeverity(p.lastReady, "error"),
			WarningCount: countTSBySeverity(p.lastReady, "warning"),
			Status:       trimmed,
			LogLine:      trimmed,
		}, true
	}

	return TypeScriptWatchSnapshot{
		Running:      true,
		Compiling:    p.compiling,
		Diagnostics:  slices.Clone(p.activeDiagnostics()),
		ErrorCount:   countTSBySeverity(p.activeDiagnostics(), "error"),
		WarningCount: countTSBySeverity(p.activeDiagnostics(), "warning"),
		Status:       "",
		LogLine:      trimmed,
	}, false
}

// FlushFinal produces the final snapshot when a non-watch or exiting tsc run terminates.
func (p *TypeScriptWatchParser) FlushFinal() TypeScriptWatchSnapshot {
	p.compiling = false
	if len(p.current) > 0 {
		p.lastReady = slices.Clone(p.current)
	}
	return TypeScriptWatchSnapshot{
		Running:      false,
		Compiling:    false,
		Diagnostics:  slices.Clone(p.lastReady),
		ErrorCount:   countTSBySeverity(p.lastReady, "error"),
		WarningCount: countTSBySeverity(p.lastReady, "warning"),
	}
}

func (p *TypeScriptWatchParser) activeDiagnostics() []TypeScriptDiagnostic {
	if len(p.current) > 0 {
		return p.current
	}
	return p.lastReady
}

func countTSBySeverity(items []TypeScriptDiagnostic, sev string) int {
	n := 0
	for _, d := range items {
		if d.Severity == sev {
			n++
		}
	}
	return n
}

// ResolveTSCExecutable locates the TypeScript compiler (`tsc`) binary for a project
// without executing any process.
func ResolveTSCExecutable(projectRoot string, settings TypeScriptSettings) string {
	settings = NormalizeTypeScriptSettings(settings)
	check := func(p string) string {
		p = expandUserPath(strings.TrimSpace(p))
		if p == "" {
			return ""
		}
		if !filepath.IsAbs(p) && projectRoot != "" && strings.ContainsAny(p, `/\`) {
			p = filepath.Join(projectRoot, p)
		}
		if isExecutableFile(p) {
			return filepath.Clean(p)
		}
		return ""
	}
	// 1. Custom ServerPath if it explicitly points to tsc (or fake tsc in tests).
	if settings.ServerPath != "" && classifyTypeScriptExecutable(settings.ServerPath) == "tsc" {
		if p := check(settings.ServerPath); p != "" {
			return p
		}
	}
	// 2. Custom PackagePath/bin/tsc.
	if settings.PackagePath != "" {
		pkg := expandUserPath(settings.PackagePath)
		if !filepath.IsAbs(pkg) && projectRoot != "" {
			pkg = filepath.Join(projectRoot, pkg)
		}
		for _, rel := range []string{filepath.Join("bin", jsBinName("tsc")), filepath.Join("bin", "tsc")} {
			if p := check(filepath.Join(pkg, rel)); p != "" {
				return p
			}
		}
	}
	// 3. Project node_modules/.bin/tsc.
	if projectRoot != "" {
		for _, rel := range []string{
			filepath.Join("node_modules", ".bin", jsBinName("tsc")),
			filepath.Join("node_modules", ".bin", "tsc"),
			filepath.Join("node_modules", "typescript", "bin", "tsc"),
		} {
			if p := check(filepath.Join(projectRoot, rel)); p != "" {
				return p
			}
		}
	}
	// 4. PATH fallback.
	if looked, err := exec.LookPath("tsc"); err == nil && isExecutableFile(looked) {
		return looked
	}
	return ""
}

// BuildTSWatchArgs constructs safe, explicit argv for `tsc --noEmit --watch`.
func BuildTSWatchArgs(projectRoot string, settings TypeScriptSettings) ([]string, error) {
	settings = NormalizeTypeScriptSettings(settings)
	args := []string{"--noEmit", "--watch", "--pretty", "false"}
	if settings.TSConfigPath != "" {
		if strings.ContainsRune(settings.TSConfigPath, 0) {
			return nil, fs.ErrInvalid
		}
		cfg := settings.TSConfigPath
		if !filepath.IsAbs(cfg) && projectRoot != "" {
			if !filepath.IsLocal(cfg) {
				return nil, fs.ErrInvalid
			}
			cfg = filepath.Join(projectRoot, cfg)
		}
		args = append(args, "-p", cfg)
	}
	if settings.Options != "" {
		if strings.ContainsRune(settings.Options, 0) {
			return nil, fs.ErrInvalid
		}
		extra := strings.Fields(settings.Options)
		for _, tok := range extra {
			if tok == "--watch" || tok == "-w" || tok == "--noEmit" {
				continue
			}
			args = append(args, tok)
		}
	}
	return args, nil
}

// StartTypeScriptWatch runs `tsc --noEmit --watch` for a trusted project, streaming
// snapshots to onUpdate until ctx is cancelled or the compiler exits. Process group
// teardown ensures child processes do not linger on project close/switch.
func (f *Folder) StartTypeScriptWatch(ctx context.Context, settings TypeScriptSettings, onUpdate func(TypeScriptWatchSnapshot)) error {
	if f == nil {
		return ErrRestricted
	}
	if err := f.RequireTrust(); err != nil {
		return err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	tscBin := ResolveTSCExecutable(f.Path, settings)
	if tscBin == "" {
		return errors.New("TypeScript compiler (tsc) not found in project or PATH")
	}
	args, err := BuildTSWatchArgs(f.Path, settings)
	if err != nil {
		return err
	}

	cmd := procutil.CommandContext(ctx, tscBin, args...)
	cmd.Dir = f.Path
	cmd.WaitDelay = 500 * time.Millisecond
	useProcessGroup(cmd)

	stdoutReader, stdoutWriter := io.Pipe()
	stderrReader, stderrWriter := io.Pipe()
	cmd.Stdout = stdoutWriter
	cmd.Stderr = stderrWriter
	if err := cmd.Start(); err != nil {
		_ = stdoutReader.Close()
		_ = stdoutWriter.Close()
		_ = stderrReader.Close()
		_ = stderrWriter.Close()
		return fmt.Errorf("start tsc watch: %w", err)
	}

	parser := NewTypeScriptWatchParser(f.Path)
	var mu sync.Mutex
	if onUpdate != nil {
		onUpdate(TypeScriptWatchSnapshot{Running: true, Compiling: true, Status: "Starting TypeScript compiler watch..."})
	}

	scanPipe := func(r io.Reader) {
		scanner := bufio.NewScanner(r)
		scanner.Buffer(make([]byte, 64*1024), 2*1024*1024)
		for scanner.Scan() {
			line := DecodeConsoleLine(scanner.Bytes(), "")
			mu.Lock()
			snap, changed := parser.Feed(line)
			mu.Unlock()
			if onUpdate != nil && (changed || snap.LogLine != "") {
				onUpdate(snap)
			}
		}
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); scanPipe(stdoutReader) }()
	go func() { defer wg.Done(); scanPipe(stderrReader) }()

	waitErr := cmd.Wait()
	_ = stdoutWriter.Close()
	_ = stderrWriter.Close()
	wg.Wait()
	_ = stdoutReader.Close()
	_ = stderrReader.Close()

	mu.Lock()
	finalSnap := parser.FlushFinal()
	mu.Unlock()
	if onUpdate != nil {
		onUpdate(finalSnap)
	}

	if ctx.Err() != nil {
		return ctx.Err()
	}
	return waitErr
}
