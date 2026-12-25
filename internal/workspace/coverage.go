package workspace

import (
	"bufio"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
)

type CoverageFile struct {
	Lines                     map[int]bool
	Covered                   int
	Branches, CoveredBranches int
}

func (c *CoverageFile) line(number int, covered bool) {
	if number < 1 {
		return
	}
	if c.Lines == nil {
		c.Lines = make(map[int]bool)
	}
	if covered && !c.Lines[number] {
		c.Covered++
	}
	c.Lines[number] = c.Lines[number] || covered
}

type CoverageReport map[string]*CoverageFile

func (r CoverageReport) source(name string) *CoverageFile {
	if r[name] == nil {
		r[name] = new(CoverageFile)
	}
	return r[name]
}

func (f *Folder) RunGoCoverage(ctx context.Context, task GoTask, emit func(GoEvent)) (CoverageReport, error) {
	dir, err := os.MkdirTemp("", "nativeidea-coverage-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	filename := filepath.Join(dir, "cover.out")
	task.Kind = GoTest
	runErr := f.runGo(ctx, task, []string{"-coverprofile=" + filename}, ProcessTerminationTimeout(ctx), emit)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	report, reportErr := f.ReadCoverage(ctx, filename)
	if runErr != nil {
		return report, runErr
	}
	return report, reportErr
}

var coverBlock = regexp.MustCompile(`^(.+):(\d+)\.\d+,(\d+)\.(\d+)\s+\d+\s+(\d+)$`)

func (f *Folder) ReadCoverage(ctx context.Context, filename string) (CoverageReport, error) {
	reportFile, err := os.Open(filename)
	if err != nil {
		return nil, err
	}
	defer reportFile.Close()
	const maxReportSize = 48 << 20
	info, err := reportFile.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxReportSize {
		return nil, errors.New("invalid coverage report size or file type")
	}
	reader := bufio.NewReader(io.LimitReader(reportFile, maxReportSize))
	prefix, _ := reader.Peek(192)
	kind := strings.TrimSpace(strings.TrimPrefix(string(prefix), "\ufeff"))
	if strings.HasPrefix(string(prefix), "\ufeff") {
		_, _ = reader.Discard(3)
	}
	report := make(CoverageReport)
	switch {
	case strings.HasPrefix(kind, "<"):
		err = readXMLCoverage(ctx, reader, report)
	case strings.HasPrefix(kind, "{"):
		err = readCoveragePyJSON(ctx, reader, report)
	default:
		err = readCoverageLines(ctx, reader, report, strings.HasPrefix(kind, "mode:"))
	}
	if err != nil {
		return nil, err
	}
	return f.matchCoverageFiles(ctx, report)
}

// RunPythonCoverage runs pytest or unittest under coverage.py and imports the resulting JSON report.
func (f *Folder) RunPythonCoverage(ctx context.Context, task PythonTestTask, emit func(GoEvent)) (CoverageReport, error) {
	if err := f.RequireTrust(); err != nil {
		return nil, err
	}
	spec, err := f.BuildPythonTestCommand(task)
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "nativeidea-pycov-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	dataFile := filepath.Join(dir, ".coverage")
	jsonFile := filepath.Join(dir, "coverage.json")

	covArgs := append([]string{"-m", "coverage", "run", "--data-file=" + dataFile}, spec.Args...)
	cmd := procutil.CommandContext(ctx, spec.Executable, covArgs...)
	cmd.Dir = spec.Dir
	cmd.Env = spec.Env
	runErr := runTaskCommandWithTerminationTimeout(ctx, cmd, false, task.OutputEncoding, ProcessTerminationTimeout(ctx), emit)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	exportCmd := procutil.CommandContext(ctx, spec.Executable, "-m", "coverage", "json", "--data-file="+dataFile, "-o", jsonFile)
	exportCmd.Dir = spec.Dir
	exportCmd.Env = spec.Env
	if exportErr := exportCmd.Run(); exportErr != nil {
		if runErr != nil {
			return nil, runErr
		}
		return nil, exportErr
	}
	report, reportErr := f.ReadCoverage(ctx, jsonFile)
	if runErr != nil {
		return report, runErr
	}
	return report, reportErr
}

func readCoverageLines(ctx context.Context, reader io.Reader, report CoverageReport, goProfile bool) error {
	lines := bufio.NewScanner(reader)
	lines.Buffer(make([]byte, 4096), 1<<20)
	var source *CoverageFile
	for lines.Scan() {
		if err := ctx.Err(); err != nil {
			return err
		}
		line := lines.Text()
		if goProfile {
			match := coverBlock.FindStringSubmatch(line)
			if match == nil {
				continue
			}
			first, _ := strconv.Atoi(match[2])
			last, _ := strconv.Atoi(match[3])
			if match[4] == "1" && last > first {
				last--
			}
			if first < 1 || last < first || last > 2_000_000 {
				return errors.New("invalid lines in Go coverage report")
			}
			file := report.source(match[1])
			for i := first; i <= last; i++ {
				file.line(i, match[5] != "0")
			}
			continue
		}
		key, value, _ := strings.Cut(line, ":")
		switch key {
		case "SF":
			source = report.source(value)
		case "DA":
			if source == nil {
				continue
			}
			number, rest, _ := strings.Cut(value, ",")
			count, _, _ := strings.Cut(rest, ",")
			i, _ := strconv.Atoi(number)
			hits, _ := strconv.ParseUint(count, 10, 64)
			source.line(i, hits > 0)
		case "BRDA":
			if source == nil {
				continue
			}
			fields := strings.Split(value, ",")
			if len(fields) == 4 {
				source.Branches++
				hits, _ := strconv.ParseUint(fields[3], 10, 64)
				if hits > 0 {
					source.CoveredBranches++
				}
			}
		case "end_of_record":
			source = nil
		}
	}
	return lines.Err()
}

func readXMLCoverage(ctx context.Context, reader io.Reader, report CoverageReport) error {
	decoder := xml.NewDecoder(reader)
	var pkg string
	var file *CoverageFile
	openCoverFiles := make(map[string]string)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		token, err := decoder.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		switch element := token.(type) {
		case xml.StartElement:
			attr := func(name string) string {
				for _, value := range element.Attr {
					if value.Name.Local == name {
						return value.Value
					}
				}
				return ""
			}
			switch element.Name.Local {
			case "package":
				pkg = attr("name")
			case "sourcefile":
				// JaCoCo
				file = report.source(path.Join(pkg, attr("name")))
			case "class":
				// Cobertura (.NET XPlat Code Coverage / coverlet)
				if fn := strings.TrimSpace(attr("filename")); fn != "" {
					file = report.source(fn)
				}
			case "File":
				// OpenCover (.NET coverlet opencover)
				if uid, full := attr("uid"), attr("fullPath"); uid != "" && full != "" {
					openCoverFiles[uid] = full
				}
			case "SequencePoint":
				// OpenCover line entry
				if uid := attr("fileid"); uid != "" {
					if full := openCoverFiles[uid]; full != "" {
						sl, _ := strconv.Atoi(attr("sl"))
						vc, _ := strconv.Atoi(attr("vc"))
						report.source(full).line(sl, vc > 0)
					}
				}
			case "line":
				if file != nil {
					if nr := attr("nr"); nr != "" {
						// JaCoCo <line nr="..." ci="..." mb="..." cb="..."/>
						number, _ := strconv.Atoi(nr)
						hits, _ := strconv.Atoi(attr("ci"))
						missed, _ := strconv.Atoi(attr("mb"))
						covered, _ := strconv.Atoi(attr("cb"))
						file.line(number, hits > 0)
						file.Branches += max(0, missed) + max(0, covered)
						file.CoveredBranches += max(0, covered)
					} else if num := attr("number"); num != "" {
						// Cobertura <line number="..." hits="..." branch="true" condition-coverage="50% (1/2)"/>
						number, _ := strconv.Atoi(num)
						hits, _ := strconv.Atoi(attr("hits"))
						file.line(number, hits > 0)
						if strings.EqualFold(attr("branch"), "true") {
							if cov, tot, ok := parseCoberturaConditionCoverage(attr("condition-coverage")); ok {
								file.Branches += tot
								file.CoveredBranches += cov
							}
						}
					}
				}
			}
		case xml.EndElement:
			if element.Name.Local == "sourcefile" || element.Name.Local == "class" {
				file = nil
			}
		}
	}
}

// readCoveragePyJSON parses coverage.py JSON reports generated by `coverage json` or `pytest --cov --cov-report=json`.
func readCoveragePyJSON(ctx context.Context, reader io.Reader, report CoverageReport) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var payload struct {
		Files map[string]struct {
			ExecutedLines    []int   `json:"executed_lines"`
			MissingLines     []int   `json:"missing_lines"`
			ExecutedBranches [][]int `json:"executed_branches"`
			MissingBranches  [][]int `json:"missing_branches"`
		} `json:"files"`
	}
	if err := json.NewDecoder(reader).Decode(&payload); err != nil {
		return err
	}
	for filename, entry := range payload.Files {
		if err := ctx.Err(); err != nil {
			return err
		}
		file := report.source(filename)
		for _, n := range entry.ExecutedLines {
			file.line(n, true)
		}
		for _, n := range entry.MissingLines {
			file.line(n, false)
		}
		file.CoveredBranches += len(entry.ExecutedBranches)
		file.Branches += len(entry.ExecutedBranches) + len(entry.MissingBranches)
	}
	return nil
}

func parseCoberturaConditionCoverage(s string) (covered, total int, ok bool) {
	open := strings.IndexByte(s, '(')
	close := strings.IndexByte(s, ')')
	if open < 0 || close <= open+1 {
		return 0, 0, false
	}
	left, right, found := strings.Cut(s[open+1:close], "/")
	if !found {
		return 0, 0, false
	}
	c, err1 := strconv.Atoi(strings.TrimSpace(left))
	t, err2 := strconv.Atoi(strings.TrimSpace(right))
	if err1 != nil || err2 != nil || t < 0 || c < 0 {
		return 0, 0, false
	}
	return c, t, true
}

func (f *Folder) matchCoverageFiles(ctx context.Context, report CoverageReport) (CoverageReport, error) {
	if len(report) == 0 {
		return nil, errors.New("coverage report has no source entries")
	}
	index, err := f.FileIndex(ctx)
	if err != nil {
		return nil, err
	}
	modules, suffixes := make(map[string]string), make(map[string]string)
	paths := make(map[string]bool, len(index))
	for _, entry := range index {
		if entry.Directory {
			continue
		}
		paths[entry.Path] = true
		relative := filepath.ToSlash(entry.Path)
		for relative != "" {
			if other, found := suffixes[relative]; found && other != entry.Path {
				suffixes[relative] = ""
			} else {
				suffixes[relative] = entry.Path
			}
			_, relative, _ = strings.Cut(relative, "/")
		}
		if filepath.Base(entry.Path) == "go.mod" {
			if doc, err := f.OpenDocument(entry.Path); err == nil {
				for line := range strings.SplitSeq(doc.Text, "\n") {
					fields := strings.Fields(line)
					if len(fields) >= 2 && fields[0] == "module" {
						modules[strings.Trim(fields[1], "\"")] = filepath.Dir(entry.Path)
						break
					}
				}
			}
		}
	}
	out := make(CoverageReport)
	for _, name := range slices.Sorted(maps.Keys(report)) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		file := report[name]
		relative := path.Clean(strings.ReplaceAll(name, "\\", "/"))
		local := ""
		for prefix := path.Dir(relative); prefix != "." && prefix != "/"; prefix = path.Dir(prefix) {
			if dir, ok := modules[prefix]; ok {
				candidate := filepath.Join(dir, filepath.FromSlash(strings.TrimPrefix(relative, prefix+"/")))
				if paths[candidate] {
					local = candidate
					break
				}
			}
		}
		for suffix := relative; local == "" && suffix != ""; {
			if local = suffixes[suffix]; local == "" {
				_, suffix, _ = strings.Cut(suffix, "/")
			}
		}
		if local != "" && len(file.Lines) > 0 {
			out[local] = file
		}
	}
	if len(out) == 0 {
		return nil, errors.New("no coverage files match this project")
	}
	return out, nil
}
