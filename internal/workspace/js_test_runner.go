package workspace

import (
	"bufio"
	"context"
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

const (
	JSTestRunnerJest    = "jest"
	JSTestRunnerVitest  = "vitest"
	JSTestRunnerCypress = "cypress"
	JSTestRunnerJasmine = "jasmine"
)

// JSTestTask describes a Jest, Vitest, Cypress, or Jasmine test execution.
type JSTestTask struct {
	Runner          string // "jest", "vitest", "cypress", "jasmine"
	ExecutablePath  string
	Target          string   // optional spec/test file path
	Targets         []string // optional explicit list of spec files (e.g. Rerun Failed)
	TestNamePattern string   // optional -t / --grep / --filter pattern
	WatchMode       bool     // Jest/Vitest watch mode
	UpdateSnapshots bool     // Jest/Vitest -u snapshot update
	Arguments       []string
	Directory       string
	Environment     []string
	OutputEncoding  string
}

// JSSourceLocation holds a file:line:col reference parsed from JS/TS test output or stack traces.
type JSSourceLocation struct {
	Path   string
	Line   int
	Column int
}

var (
	// Jest/Vitest file header lines: "PASS src/app.test.ts" or "FAIL src/app.test.ts (1.23 s)"
	jsTestFileHeaderRe = regexp.MustCompile(`^(PASS|FAIL|RUNS)\s+([^\s(]+)`)
	// Jest verbose test row: "  ✓ adds two numbers (12 ms)" or "  ✕ renders snapshot (5 ms)" or "  ○ skipped"
	jestTestLineRe = regexp.MustCompile(`^(\s*)(✓|✔|√|✕|×|✗|✖|○|◌|✎|−|-)\s+(.+?)(?:\s+\((\d+(?:\.\d+)?)\s*(ms|s)\))?$`)
	// Vitest test row: " ✓ src/math.test.ts > Math > adds numbers 12ms" or " × src/snap.test.ts > renders 4ms"
	vitestTestLineRe = regexp.MustCompile(`^\s*(✓|✔|√|×|✕|✗|↓|−)\s+([^\s>]+\.(?:[cm]?[jt]sx?|spec\.[jt]sx?|test\.[jt]sx?))\s*>\s*(.+?)(?:\s+(\d+(?:\.\d+)?)\s*(ms|s))?$`)
	// Jest failure section header: "  ● Suite › test name"
	jestFailHeaderRe = regexp.MustCompile(`^\s*●\s+(.+)$`)
	// Cypress spec header: "Running:  cypress/e2e/login.cy.ts"
	cypressRunningRe = regexp.MustCompile(`Running:\s+([^\s(]+)`)
	// Cypress numbered failure: "  1) logs in user" or "  1) Login suite logs in user:"
	cypressFailRowRe = regexp.MustCompile(`^\s*(\d+)\)\s+(.+?):?$`)
	// Jasmine failure: "1) Math adds numbers"
	jasmineFailRowRe = regexp.MustCompile(`^\s*(\d+)\)\s+(.+)$`)
	// Stack trace / file:line:col: "at Object.<anonymous> (src/app.test.ts:14:9)" or "❯ src/app.test.ts:14:9" or "src/app.test.ts:14:9"
	jsStackLocRe = regexp.MustCompile(`(?:\(|❯\s*|at\s+)([A-Za-z0-9_./\\-]+\.(?:[cm]?[jt]sx?|vue|svelte)):(\d+)(?::(\d+))?`)
	// Jest/Vitest watch cycle start banner
	jsWatchCycleRe = regexp.MustCompile(`(?i)(?:RERUN\s+|Determining test suites to run|Watch Usage|Re-running tests)`)
)

// NormalizeJSTestRunner canonicalizes a JS/TS test runner name.
func NormalizeJSTestRunner(runner string) string {
	switch strings.ToLower(strings.TrimSpace(runner)) {
	case JSTestRunnerVitest:
		return JSTestRunnerVitest
	case JSTestRunnerCypress:
		return JSTestRunnerCypress
	case JSTestRunnerJasmine:
		return JSTestRunnerJasmine
	default:
		return JSTestRunnerJest
	}
}

// IsJSSnapshotFailure reports whether test failure output indicates a Jest/Vitest snapshot mismatch.
func IsJSSnapshotFailure(output string) bool {
	lower := strings.ToLower(output)
	return strings.Contains(lower, "snapshot") && (strings.Contains(lower, "mismatch") ||
		strings.Contains(lower, "failed") ||
		strings.Contains(lower, "obsolete") ||
		strings.Contains(lower, "tomatchsnapshot") ||
		strings.Contains(lower, "tomatchinlinesnapshot") ||
		strings.Contains(lower, "received") ||
		strings.Contains(lower, "inspect your code changes or run"))
}

// ExtractJSSourceLocation parses a `file.ts:line:col` location from a JS/TS stack trace line.
func ExtractJSSourceLocation(line string) (JSSourceLocation, bool) {
	clean := StripANSI(line)
	m := jsStackLocRe.FindStringSubmatch(clean)
	if m == nil {
		return JSSourceLocation{}, false
	}
	lineNum, err := strconv.Atoi(m[2])
	if err != nil || lineNum <= 0 {
		return JSSourceLocation{}, false
	}
	colNum := 0
	if len(m) > 3 && m[3] != "" {
		if c, err := strconv.Atoi(m[3]); err == nil && c > 0 {
			colNum = c
		}
	}
	return JSSourceLocation{
		Path:   filepath.ToSlash(strings.TrimSpace(m[1])),
		Line:   lineNum,
		Column: colNum,
	}, true
}

// BuildJSTestCommand constructs the direct-argv executable and arguments for Jest,
// Vitest, Cypress, or Jasmine without invoking a shell.
func BuildJSTestCommand(projectRoot string, task JSTestTask) (string, []string, error) {
	runner := NormalizeJSTestRunner(task.Runner)
	for _, s := range append([]string{task.ExecutablePath, task.Target, task.TestNamePattern, task.Directory}, task.Targets...) {
		if strings.ContainsRune(s, 0) {
			return "", nil, fs.ErrInvalid
		}
	}
	for _, a := range task.Arguments {
		if strings.ContainsRune(a, 0) {
			return "", nil, fs.ErrInvalid
		}
	}

	exe := strings.TrimSpace(task.ExecutablePath)
	var prefixArgs []string
	if exe == "" {
		if local := jsLocalNodeBin(projectRoot, runner); local != "" {
			exe = local
		} else if looked, err := exec.LookPath(runner); err == nil && isRegularExecutable(looked) {
			exe = looked
		} else if npx, err := exec.LookPath("npx"); err == nil {
			exe = npx
			prefixArgs = []string{"--no-install", runner}
		} else {
			exe = runner
		}
	}

	args := append([]string(nil), prefixArgs...)
	switch runner {
	case JSTestRunnerJest:
		args = append(args, "--verbose", "--no-color")
		if task.WatchMode && !task.UpdateSnapshots {
			args = append(args, "--watch")
		}
		if task.UpdateSnapshots {
			args = append(args, "-u")
		}
		if p := strings.TrimSpace(task.TestNamePattern); p != "" {
			args = append(args, "-t", p)
		}
		if len(task.Targets) > 0 {
			args = append(args, task.Targets...)
		} else if t := strings.TrimSpace(task.Target); t != "" {
			args = append(args, t)
		}
	case JSTestRunnerVitest:
		if task.WatchMode && !task.UpdateSnapshots {
			args = append(args, "watch", "--reporter=verbose")
		} else {
			args = append(args, "run", "--reporter=verbose")
		}
		if task.UpdateSnapshots {
			args = append(args, "-u")
		}
		if p := strings.TrimSpace(task.TestNamePattern); p != "" {
			args = append(args, "-t", p)
		}
		if len(task.Targets) > 0 {
			args = append(args, task.Targets...)
		} else if t := strings.TrimSpace(task.Target); t != "" {
			args = append(args, t)
		}
	case JSTestRunnerCypress:
		args = append(args, "run", "--reporter", "spec")
		if len(task.Targets) > 0 {
			args = append(args, "--spec", strings.Join(task.Targets, ","))
		} else if t := strings.TrimSpace(task.Target); t != "" {
			args = append(args, "--spec", t)
		}
	case JSTestRunnerJasmine:
		if p := strings.TrimSpace(task.TestNamePattern); p != "" {
			args = append(args, "--filter="+p)
		}
		if len(task.Targets) > 0 {
			args = append(args, task.Targets...)
		} else if t := strings.TrimSpace(task.Target); t != "" {
			args = append(args, t)
		}
	}

	args = append(args, task.Arguments...)
	return exe, args, nil
}

// JSTestStreamParser converts streaming console output from Jest, Vitest, Cypress,
// or Jasmine into structured GoEvent test tree updates.
type JSTestStreamParser struct {
	runner         string
	currentPkg     string
	suiteStack     []suiteFrame
	activeFailPkg  string
	activeFailTest string
	inFailuresSec  bool
}

type suiteFrame struct {
	indent int
	name   string
}

// NewJSTestStreamParser initializes a line-by-line parser for the given runner.
func NewJSTestStreamParser(runner string) *JSTestStreamParser {
	r := NormalizeJSTestRunner(runner)
	return &JSTestStreamParser{
		runner:     r,
		currentPkg: r,
	}
}

// FeedLine parses one output line and emits structured GoEvent updates to emit.
func (p *JSTestStreamParser) FeedLine(rawLine string, stream GoOutputStream, emit func(GoEvent)) {
	line := strings.TrimRight(rawLine, "\r\n")
	clean := StripANSI(line)
	trimmed := strings.TrimSpace(clean)

	// Always emit raw output line for the console.
	outEvent := GoEvent{Action: "output", Output: clean + "\n", Stream: stream}
	if p.activeFailTest != "" {
		outEvent.Package = p.activeFailPkg
		outEvent.Test = p.activeFailTest
	}
	if emit != nil {
		emit(outEvent)
	}
	if trimmed == "" {
		return
	}

	// Detect watch-mode rerun reset signal.
	if jsWatchCycleRe.MatchString(trimmed) && (p.runner == JSTestRunnerJest || p.runner == JSTestRunnerVitest) {
		p.activeFailTest = ""
		p.inFailuresSec = false
		if emit != nil {
			emit(GoEvent{Action: "watch-reset", Package: p.runner, Output: clean + "\n", Stream: GoSystem})
		}
		return
	}

	switch p.runner {
	case JSTestRunnerVitest:
		p.feedVitest(clean, trimmed, emit)
	case JSTestRunnerCypress:
		p.feedCypress(clean, trimmed, emit)
	case JSTestRunnerJasmine:
		p.feedJasmine(clean, trimmed, emit)
	default:
		p.feedJest(clean, trimmed, emit)
	}
}

func (p *JSTestStreamParser) feedJest(clean, trimmed string, emit func(GoEvent)) {
	if m := jsTestFileHeaderRe.FindStringSubmatch(trimmed); m != nil {
		p.currentPkg = filepath.ToSlash(m[2])
		p.suiteStack = nil
		p.activeFailTest = ""
		return
	}
	if m := jestFailHeaderRe.FindStringSubmatch(clean); m != nil {
		testName := normalizeJSSuitePath(m[1])
		p.activeFailPkg = p.currentPkg
		p.activeFailTest = testName
		if emit != nil {
			emit(GoEvent{Action: "fail", Package: p.currentPkg, Test: testName})
		}
		return
	}
	if m := jestTestLineRe.FindStringSubmatch(clean); m != nil {
		p.activeFailTest = ""
		indent := len(m[1])
		symbol, name, durStr, unit := m[2], strings.TrimSpace(m[3]), m[4], m[5]
		p.popSuitesTo(indent)
		fullName := p.joinSuite(name)
		action := jsSymbolToAction(symbol)
		elapsed := parseJSDuration(durStr, unit)
		if emit != nil {
			emit(GoEvent{Action: "run", Package: p.currentPkg, Test: fullName})
			emit(GoEvent{Action: action, Package: p.currentPkg, Test: fullName, Elapsed: elapsed})
		}
		return
	}
	// Track indented describe() suite headings inside Jest verbose output.
	if p.activeFailTest == "" && strings.HasPrefix(clean, "  ") &&
		!strings.HasPrefix(trimmed, "at ") && !strings.HasPrefix(trimmed, "Expected") &&
		!strings.HasPrefix(trimmed, "Received") && !strings.HasPrefix(trimmed, "Test Suites:") &&
		!strings.HasPrefix(trimmed, "Tests:") && !strings.HasPrefix(trimmed, "Snapshots:") &&
		!strings.HasPrefix(trimmed, "Time:") && !strings.Contains(trimmed, ":") {
		indent := len(leadingWhitespace(clean))
		p.popSuitesTo(indent)
		p.suiteStack = append(p.suiteStack, suiteFrame{indent: indent, name: trimmed})
	}
}

func (p *JSTestStreamParser) feedVitest(clean, trimmed string, emit func(GoEvent)) {
	if m := vitestTestLineRe.FindStringSubmatch(clean); m != nil {
		p.activeFailTest = ""
		symbol, file, rest, durStr, unit := m[1], filepath.ToSlash(m[2]), m[3], m[4], m[5]
		p.currentPkg = file
		fullName := normalizeJSSuitePath(rest)
		action := jsSymbolToAction(symbol)
		elapsed := parseJSDuration(durStr, unit)
		if emit != nil {
			emit(GoEvent{Action: "run", Package: file, Test: fullName})
			emit(GoEvent{Action: action, Package: file, Test: fullName, Elapsed: elapsed})
		}
		return
	}
	if strings.HasPrefix(trimmed, "FAIL ") {
		rest := strings.TrimSpace(strings.TrimPrefix(trimmed, "FAIL "))
		if file, name, ok := strings.Cut(rest, " > "); ok {
			p.currentPkg = filepath.ToSlash(strings.TrimSpace(file))
			p.activeFailPkg = p.currentPkg
			p.activeFailTest = normalizeJSSuitePath(name)
			if emit != nil {
				emit(GoEvent{Action: "fail", Package: p.activeFailPkg, Test: p.activeFailTest})
			}
			return
		}
	}
	// Also handle Jest-style indented lines emitted by Vitest reporters.
	p.feedJest(clean, trimmed, emit)
}

func (p *JSTestStreamParser) feedCypress(clean, trimmed string, emit func(GoEvent)) {
	if m := cypressRunningRe.FindStringSubmatch(clean); m != nil {
		p.currentPkg = filepath.ToSlash(m[1])
		p.suiteStack = nil
		p.activeFailTest = ""
		p.inFailuresSec = false
		return
	}
	if strings.HasPrefix(trimmed, "0 passing") || strings.Contains(trimmed, " passing (") || strings.Contains(trimmed, " failing") {
		p.activeFailTest = ""
		if strings.Contains(trimmed, " failing") {
			p.inFailuresSec = true
		}
		return
	}
	if m := cypressFailRowRe.FindStringSubmatch(clean); m != nil {
		name := strings.TrimSpace(m[2])
		if p.inFailuresSec {
			p.activeFailPkg = p.currentPkg
			p.activeFailTest = normalizeJSSuitePath(name)
			return
		}
		fullName := p.joinSuite(name)
		p.activeFailPkg = p.currentPkg
		p.activeFailTest = fullName
		if emit != nil {
			emit(GoEvent{Action: "run", Package: p.currentPkg, Test: fullName})
			emit(GoEvent{Action: "fail", Package: p.currentPkg, Test: fullName})
		}
		return
	}
	if m := jestTestLineRe.FindStringSubmatch(clean); m != nil && !p.inFailuresSec {
		p.activeFailTest = ""
		indent := len(m[1])
		symbol, name, durStr, unit := m[2], strings.TrimSpace(m[3]), m[4], m[5]
		p.popSuitesTo(indent)
		fullName := p.joinSuite(name)
		action := jsSymbolToAction(symbol)
		elapsed := parseJSDuration(durStr, unit)
		if emit != nil {
			emit(GoEvent{Action: "run", Package: p.currentPkg, Test: fullName})
			emit(GoEvent{Action: action, Package: p.currentPkg, Test: fullName, Elapsed: elapsed})
		}
		return
	}
	// Track Mocha/Cypress suite titles (indented non-border lines).
	if !p.inFailuresSec && strings.HasPrefix(clean, "  ") &&
		!strings.HasPrefix(trimmed, "│") && !strings.HasPrefix(trimmed, "┌") &&
		!strings.HasPrefix(trimmed, "└") && !strings.HasPrefix(trimmed, "├") &&
		!strings.HasPrefix(trimmed, "=") && !strings.HasPrefix(trimmed, "-") &&
		!strings.HasPrefix(trimmed, "(") {
		indent := len(leadingWhitespace(clean))
		p.popSuitesTo(indent)
		p.suiteStack = append(p.suiteStack, suiteFrame{indent: indent, name: trimmed})
	}
}

func (p *JSTestStreamParser) feedJasmine(clean, trimmed string, emit func(GoEvent)) {
	if trimmed == "Failures:" {
		p.inFailuresSec = true
		p.activeFailTest = ""
		return
	}
	if p.inFailuresSec {
		if m := jasmineFailRowRe.FindStringSubmatch(clean); m != nil {
			name := normalizeJSSuitePath(m[2])
			p.activeFailPkg = p.currentPkg
			p.activeFailTest = name
			if emit != nil {
				emit(GoEvent{Action: "fail", Package: p.currentPkg, Test: name})
			}
		}
		return
	}
	if m := jestTestLineRe.FindStringSubmatch(clean); m != nil {
		indent := len(m[1])
		symbol, name, durStr, unit := m[2], strings.TrimSpace(m[3]), m[4], m[5]
		p.popSuitesTo(indent)
		fullName := p.joinSuite(name)
		action := jsSymbolToAction(symbol)
		elapsed := parseJSDuration(durStr, unit)
		if emit != nil {
			emit(GoEvent{Action: "run", Package: p.currentPkg, Test: fullName})
			emit(GoEvent{Action: action, Package: p.currentPkg, Test: fullName, Elapsed: elapsed})
		}
		return
	}
	if strings.HasPrefix(trimmed, "* ") {
		name := p.joinSuite(strings.TrimSpace(strings.TrimPrefix(trimmed, "* ")))
		if emit != nil {
			emit(GoEvent{Action: "run", Package: p.currentPkg, Test: name})
			emit(GoEvent{Action: "skip", Package: p.currentPkg, Test: name})
		}
		return
	}
	// Suite header line in Jasmine spec reporter.
	if !strings.HasPrefix(trimmed, "Started") && !strings.HasPrefix(trimmed, "Randomized") &&
		!strings.HasPrefix(trimmed, "Pending:") && !strings.Contains(trimmed, " specs, ") &&
		!strings.HasPrefix(trimmed, "Finished in ") {
		indent := len(leadingWhitespace(clean))
		p.popSuitesTo(indent)
		p.suiteStack = append(p.suiteStack, suiteFrame{indent: indent, name: trimmed})
	}
}

func (p *JSTestStreamParser) popSuitesTo(indent int) {
	for len(p.suiteStack) > 0 && p.suiteStack[len(p.suiteStack)-1].indent >= indent {
		p.suiteStack = p.suiteStack[:len(p.suiteStack)-1]
	}
}

func (p *JSTestStreamParser) joinSuite(testName string) string {
	if len(p.suiteStack) == 0 {
		return testName
	}
	parts := make([]string, 0, len(p.suiteStack)+1)
	for _, f := range p.suiteStack {
		parts = append(parts, f.name)
	}
	parts = append(parts, testName)
	return strings.Join(parts, "/")
}

func normalizeJSSuitePath(raw string) string {
	raw = strings.TrimSpace(raw)
	raw = strings.ReplaceAll(raw, " › ", "/")
	raw = strings.ReplaceAll(raw, " > ", "/")
	return raw
}

func jsSymbolToAction(sym string) string {
	switch sym {
	case "✓", "✔", "√":
		return "pass"
	case "✕", "×", "✗", "✖":
		return "fail"
	default:
		return "skip"
	}
}

func parseJSDuration(numStr, unit string) float64 {
	if numStr == "" {
		return 0
	}
	v, err := strconv.ParseFloat(numStr, 64)
	if err != nil || v < 0 {
		return 0
	}
	if unit == "ms" {
		return v / 1000.0
	}
	return v
}

// RunJSTests executes a Jest, Vitest, Cypress, or Jasmine test task for a trusted
// project and streams structured test events to emit.
func (f *Folder) RunJSTests(ctx context.Context, task JSTestTask, emit func(GoEvent)) error {
	if f == nil {
		return ErrRestricted
	}
	if err := f.RequireTrust(); err != nil {
		return err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	workDir := strings.TrimSpace(task.Directory)
	if workDir == "" {
		workDir = "."
	}
	dir, err := f.taskDirectory(workDir)
	if err != nil {
		return err
	}
	exe, args, err := BuildJSTestCommand(f.Path, task)
	if err != nil {
		return err
	}

	cmd := procutil.CommandContext(ctx, exe, args...)
	cmd.Dir = dir
	cmd.WaitDelay = 2 * time.Second
	if len(task.Environment) > 0 {
		cmd.Env = append(slices.Clone(cmd.Environ()), task.Environment...)
	}
	useProcessGroup(cmd)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if emit != nil {
		emit(GoEvent{Action: "output", Stream: GoSystem, Output: fmt.Sprintf("%s %s\n", exe, strings.Join(args, " "))})
	}
	if err := cmd.Start(); err != nil {
		return err
	}

	parser := NewJSTestStreamParser(task.Runner)
	var mu sync.Mutex
	scan := func(r io.Reader, stream GoOutputStream) {
		scanner := bufio.NewScanner(r)
		scanner.Buffer(make([]byte, 64*1024), 2*1024*1024)
		for scanner.Scan() {
			line := DecodeConsoleLine(scanner.Bytes(), "")
			mu.Lock()
			parser.FeedLine(line, stream, emit)
			mu.Unlock()
		}
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); scan(stdout, GoStdout) }()
	go func() { defer wg.Done(); scan(stderr, GoStderr) }()
	wg.Wait()

	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return waitErr
}
