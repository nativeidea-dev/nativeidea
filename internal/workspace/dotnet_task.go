package workspace

import (
	"context"
	"io/fs"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
)

// DotnetTaskKind selects the dotnet CLI subcommand.
type DotnetTaskKind uint8

const (
	DotnetRestore DotnetTaskKind = iota
	DotnetBuild
	DotnetRun
	DotnetTest
	DotnetWatch
	DotnetPublish
)

// DotnetTask configures one project-owned dotnet restore/build/run/test invocation.
type DotnetTask struct {
	Kind           DotnetTaskKind
	Target         string // project-relative .sln/.slnx/.*proj or empty
	Configuration  string // "Debug" or "Release"
	Framework      string // optional -f <tfm>
	Filter         string // optional --filter for dotnet test
	Arguments      []string
	Directory      string // project-relative working directory (defaults to ".")
	Environment    []string
	OutputEncoding string
}

// DotnetTestCase captures one structured test result parsed from `dotnet test` output.
type DotnetTestCase struct {
	Package string
	Name    string
	Action  string // "pass", "fail", "skip"
	Elapsed float64
	File    string
	Line    int
}

// DotnetTestSummary summarizes structured pass/fail/skip counts from `dotnet test`.
type DotnetTestSummary struct {
	Passed  int
	Failed  int
	Skipped int
	Total   int
	Cases   []DotnetTestCase
}

// RunDotnet executes a cancellable, RequireTrust-gated dotnet restore, build, run or test command.
// Arguments are passed directly to dotnet without a shell.
func (f *Folder) RunDotnet(ctx context.Context, settings DotnetSettings, task DotnetTask, emit func(GoEvent)) error {
	if err := f.RequireTrust(); err != nil {
		return err
	}
	settings = NormalizeDotnetSettings(settings)
	workDir := strings.TrimSpace(task.Directory)
	if workDir == "" {
		workDir = "."
	}
	dir, err := f.taskDirectory(workDir)
	if err != nil {
		return err
	}
	target := strings.TrimSpace(task.Target)
	if target != "" {
		cleaned := filepath.Clean(filepath.FromSlash(target))
		if !filepath.IsLocal(cleaned) || strings.ContainsAny(target, "\x00\r\n") {
			return fs.ErrInvalid
		}
		target = filepath.ToSlash(cleaned)
	}
	for _, arg := range append([]string{task.Configuration, task.Framework, task.Filter}, task.Arguments...) {
		if strings.ContainsRune(arg, 0) {
			return fs.ErrInvalid
		}
	}
	for _, entry := range task.Environment {
		key, _, ok := strings.Cut(entry, "=")
		if !ok || key == "" || strings.ContainsAny(entry, "\x00\r\n") {
			return fs.ErrInvalid
		}
	}

	cli, err := resolveDotnetCLI(dir, settings.CLIPath)
	if err != nil {
		return err
	}
	config := strings.TrimSpace(task.Configuration)
	if config == "" {
		config = string(settings.BuildConfiguration)
	}

	var args []string
	switch task.Kind {
	case DotnetRestore:
		args = []string{"restore"}
		if target != "" {
			args = append(args, target)
		}
		args = append(args, task.Arguments...)
	case DotnetBuild:
		args = []string{"build"}
		if target != "" {
			args = append(args, target)
		}
		if config != "" {
			args = append(args, "-c", config)
		}
		if fw := strings.TrimSpace(task.Framework); fw != "" {
			args = append(args, "-f", fw)
		}
		args = append(args, task.Arguments...)
	case DotnetRun:
		args = []string{"run"}
		if target != "" {
			args = append(args, "--project", target)
		}
		if config != "" {
			args = append(args, "-c", config)
		}
		if fw := strings.TrimSpace(task.Framework); fw != "" {
			args = append(args, "-f", fw)
		}
		if len(task.Arguments) > 0 {
			args = append(args, "--")
			args = append(args, task.Arguments...)
		}
	case DotnetTest:
		args = []string{"test"}
		if target != "" {
			args = append(args, target)
		}
		if config != "" {
			args = append(args, "-c", config)
		}
		if fw := strings.TrimSpace(task.Framework); fw != "" {
			args = append(args, "-f", fw)
		}
		args = append(args, "--verbosity", "normal")
		if filter := strings.TrimSpace(task.Filter); filter != "" {
			args = append(args, "--filter", filter)
		}
		args = append(args, task.Arguments...)
	case DotnetWatch:
		args = []string{"watch"}
		if target != "" {
			args = append(args, "--project", target)
		}
		args = append(args, "run")
		if config != "" {
			args = append(args, "-c", config)
		}
		if fw := strings.TrimSpace(task.Framework); fw != "" {
			args = append(args, "-f", fw)
		}
		if len(task.Arguments) > 0 {
			args = append(args, "--")
			args = append(args, task.Arguments...)
		}
	case DotnetPublish:
		args = []string{"publish"}
		if target != "" {
			args = append(args, target)
		}
		if config != "" {
			args = append(args, "-c", config)
		}
		if fw := strings.TrimSpace(task.Framework); fw != "" {
			args = append(args, "-f", fw)
		}
		args = append(args, task.Arguments...)
	}

	cmd := procutil.CommandContext(ctx, cli, args...)
	cmd.Dir = dir
	env := cmd.Environ()
	if root := inferDotnetRoot(cli); root != "" {
		env = append(env, "DOTNET_ROOT="+root)
	}
	env = append(env, task.Environment...)
	cmd.Env = env

	grace := ProcessTerminationTimeout(ctx)
	if task.Kind != DotnetTest {
		return runTaskCommandWithTerminationTimeout(ctx, cmd, false, task.OutputEncoding, grace, emit)
	}

	parser := newDotnetTestStreamParser()
	err = runTaskCommandWithTerminationTimeout(ctx, cmd, false, task.OutputEncoding, grace, func(event GoEvent) {
		if event.Action == "command" {
			emit(event)
			return
		}
		for _, parsed := range parser.feed(event) {
			emit(parsed)
		}
	})
	for _, parsed := range parser.flush() {
		emit(parsed)
	}
	return err
}

var (
	dotnetTestResultLine = regexp.MustCompile(`^(Passed|Failed|Skipped|✓|x|X|!)\s+(.+?)(?:\s+\[([^\]]+)\])?$`)
	dotnetStackTraceLine = regexp.MustCompile(`\bin\s+(.+\.(?:cs|fs|vb)):line\s+([0-9]+)\b`)
	dotnetBuildErrorLine = regexp.MustCompile(`^(.+?)\(([0-9]+),([0-9]+)\):\s*(error|warning)\s+([A-Za-z0-9]+):\s*(.+?)(?:\s+\[[^\]]+\])?$`)
)

type dotnetTestStreamParser struct {
	pending        strings.Builder
	lastFailedPkg  string
	lastFailedTest string
}

func newDotnetTestStreamParser() *dotnetTestStreamParser {
	return &dotnetTestStreamParser{}
}

func (p *dotnetTestStreamParser) feed(event GoEvent) []GoEvent {
	if event.Output == "" {
		return []GoEvent{event}
	}
	if event.Stream == GoSystem {
		return []GoEvent{event}
	}
	p.pending.WriteString(strings.ReplaceAll(event.Output, "\r\n", "\n"))
	text := p.pending.String()
	var events []GoEvent
	for {
		idx := strings.IndexByte(text, '\n')
		if idx < 0 {
			break
		}
		line := text[:idx]
		text = text[idx+1:]
		events = append(events, p.parseLine(line, event.Stream))
	}
	p.pending.Reset()
	p.pending.WriteString(text)
	return events
}

func (p *dotnetTestStreamParser) flush() []GoEvent {
	if p.pending.Len() == 0 {
		return nil
	}
	line := p.pending.String()
	p.pending.Reset()
	return []GoEvent{p.parseLine(line, GoStdout)}
}

func (p *dotnetTestStreamParser) parseLine(line string, stream GoOutputStream) GoEvent {
	trimmed := strings.TrimSpace(line)
	if tc, ok := parseDotnetTestCaseLine(trimmed); ok {
		if tc.Action == "fail" {
			p.lastFailedPkg, p.lastFailedTest = tc.Package, tc.Name
		} else {
			p.lastFailedPkg, p.lastFailedTest = "", ""
		}
		return GoEvent{
			Action:  tc.Action,
			Package: tc.Package,
			Test:    tc.Name,
			Elapsed: tc.Elapsed,
			Output:  line + "\n",
			Stream:  stream,
		}
	}
	if p.lastFailedTest != "" && dotnetStackTraceLine.MatchString(trimmed) {
		return GoEvent{
			Action:  "output",
			Package: p.lastFailedPkg,
			Test:    p.lastFailedTest,
			Output:  line + "\n",
			Stream:  stream,
		}
	}
	return GoEvent{Action: "output", Output: line + "\n", Stream: stream}
}

func parseDotnetTestCaseLine(trimmed string) (DotnetTestCase, bool) {
	if strings.HasPrefix(trimmed, "Passed!") || strings.HasPrefix(trimmed, "Failed!") || strings.HasPrefix(trimmed, "Skipped!") {
		return DotnetTestCase{}, false
	}
	match := dotnetTestResultLine.FindStringSubmatch(trimmed)
	if match == nil {
		return DotnetTestCase{}, false
	}
	var action string
	switch match[1] {
	case "Passed", "✓":
		action = "pass"
	case "Failed", "x", "X":
		action = "fail"
	case "Skipped", "!":
		action = "skip"
	default:
		return DotnetTestCase{}, false
	}
	fullName := strings.TrimSpace(match[2])
	if fullName == "" {
		return DotnetTestCase{}, false
	}
	pkg, name := splitDotnetTestName(fullName)
	elapsed := parseDotnetDuration(match[3])
	return DotnetTestCase{Package: pkg, Name: name, Action: action, Elapsed: elapsed}, true
}

func splitDotnetTestName(full string) (pkg, name string) {
	// Keep method arguments intact when splitting Foo.Bar.Test(1, 2).
	prefix := full
	suffix := ""
	if paren := strings.IndexByte(full, '('); paren >= 0 {
		prefix = full[:paren]
		suffix = full[paren:]
	}
	if dot := strings.LastIndexByte(prefix, '.'); dot > 0 && dot < len(prefix)-1 {
		return prefix[:dot], prefix[dot+1:] + suffix
	}
	return "dotnet", full
}

func parseDotnetDuration(raw string) float64 {
	raw = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw), "<"))
	if raw == "" {
		return 0
	}
	fields := strings.Fields(raw)
	if len(fields) < 2 {
		return 0
	}
	value, err := strconv.ParseFloat(fields[0], 64)
	if err != nil {
		return 0
	}
	switch strings.ToLower(fields[1]) {
	case "ms":
		return value / 1000.0
	case "s":
		return value
	case "m":
		return value * 60.0
	default:
		return 0
	}
}

// ParseDotnetTestOutput parses complete `dotnet test` console output into a structured summary.
func ParseDotnetTestOutput(output string) DotnetTestSummary {
	var summary DotnetTestSummary
	lastFailed := -1
	for rawLine := range strings.SplitSeq(strings.ReplaceAll(output, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(rawLine)
		if tc, ok := parseDotnetTestCaseLine(trimmed); ok {
			summary.Cases = append(summary.Cases, tc)
			switch tc.Action {
			case "pass":
				summary.Passed++
				lastFailed = -1
			case "fail":
				summary.Failed++
				lastFailed = len(summary.Cases) - 1
			case "skip":
				summary.Skipped++
				lastFailed = -1
			}
			continue
		}
		if lastFailed >= 0 {
			if match := dotnetStackTraceLine.FindStringSubmatch(trimmed); match != nil {
				summary.Cases[lastFailed].File = strings.TrimSpace(match[1])
				summary.Cases[lastFailed].Line, _ = strconv.Atoi(match[2])
			}
		}
	}
	summary.Total = summary.Passed + summary.Failed + summary.Skipped
	return summary
}

// DotnetBuildMessages extracts MSBuild compiler errors and warnings with file/line/column locations.
func (f *Folder) DotnetBuildMessages(output string) []GoBuildMessage {
	root, err := filepath.EvalSymlinks(f.Path)
	if err != nil {
		return nil
	}
	linesByFile := make(map[string][]string)
	var messages []GoBuildMessage
	for rawLine := range strings.SplitSeq(strings.ReplaceAll(output, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(rawLine)
		match := dotnetBuildErrorLine.FindStringSubmatch(trimmed)
		if match == nil {
			continue
		}
		sev := strings.ToLower(match[4])
		path := match[1]
		if !filepath.IsAbs(path) {
			path = filepath.Join(root, path)
		}
		rel, err := filepath.Rel(root, path)
		if err != nil || !filepath.IsLocal(rel) {
			messages = append(messages, GoBuildMessage{Text: trimmed, Severity: sev})
			continue
		}
		row, _ := strconv.Atoi(match[2])
		col, _ := strconv.Atoi(match[3])
		lines, seen := linesByFile[rel]
		if !seen {
			if doc, err := f.OpenDocument(rel); err == nil {
				lines = strings.Split(doc.Text, "\n")
			}
			linesByFile[rel] = lines
		}
		if row < 1 || row > len(lines) || col < 1 {
			messages = append(messages, GoBuildMessage{Text: match[5] + ": " + match[6], Severity: sev})
			continue
		}
		text := lines[row-1]
		at := Position{Line: row - 1, Column: UTF16Len(text[:min(col-1, len(text))])}
		messages = append(messages, GoBuildMessage{
			SourceLocation: SourceLocation{Path: rel, Start: at, End: at},
			Text:           match[5] + ": " + match[6],
			Severity:       sev,
		})
	}
	return messages
}
