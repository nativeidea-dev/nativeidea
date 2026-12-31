package workspace

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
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
	PythonTargetScript = "script"
	PythonTargetModule = "module"

	PythonTestRunnerPytest   = "pytest"
	PythonTestRunnerUnittest = "unittest"
)

// PythonRunTask describes a direct Python script or module execution.
type PythonRunTask struct {
	Interpreter    string
	Mode           string // PythonTargetScript (default) or PythonTargetModule
	Target         string // script path or module name
	Arguments      []string
	Directory      string   // project-relative working directory (empty -> ".")
	Environment    []string // KEY=VALUE overrides
	ExtraPaths     []string // additional PYTHONPATH entries
	VenvRoot       string   // optional virtualenv root for VIRTUAL_ENV and PATH
	OutputEncoding string   // Console encoding (empty -> UTF-8)
}

// PythonTestTask describes a direct pytest or unittest execution.
type PythonTestTask struct {
	Interpreter    string
	Runner         string   // PythonTestRunnerPytest or PythonTestRunnerUnittest
	Target         string   // optional single target path, node ID, or dotted name
	Targets        []string // optional explicit target list (e.g. rerun failed tests)
	Pattern        string   // optional -k filter pattern
	Arguments      []string // extra runner arguments
	Directory      string   // project-relative working directory (empty -> ".")
	Environment    []string // KEY=VALUE overrides
	ExtraPaths     []string // additional PYTHONPATH entries
	VenvRoot       string   // optional virtualenv root
	OutputEncoding string   // Console encoding (empty -> UTF-8)
}

// PythonCommandSpec is a validated, direct-argv command ready for exec.CommandContext.
type PythonCommandSpec struct {
	Executable string
	Args       []string
	Dir        string
	Env        []string
}

// PythonSourceLink represents a clickable source reference inside console output,
// either a file:line location or a JVM class/stack-frame reference.
type PythonSourceLink struct {
	Path       string
	Line       int
	Start      int
	End        int
	ClassName  string // Optional JVM fully-qualified class name (e.g. "com.example.Foo" or "com.example.Foo$Bar")
	MethodName string // Optional JVM method name (e.g. "bar", "<init>")
}

// PythonRunnableKind classifies a runnable entry discovered in a Python source file.
type PythonRunnableKind string

const (
	PythonRunnableScript   PythonRunnableKind = "script"
	PythonRunnableClass    PythonRunnableKind = "class"
	PythonRunnableMethod   PythonRunnableKind = "method"
	PythonRunnableFunction PythonRunnableKind = "function"
	PythonRunnableDoctest  PythonRunnableKind = "doctest"
)

// PythonRunnableTarget identifies a runnable Python main block, test class, or test function.
type PythonRunnableTarget struct {
	Kind      PythonRunnableKind
	Name      string
	ClassName string
	Line      int // 0-based line number
}

// BuildPythonEnvironment constructs a process environment for Python execution
// with PYTHONUNBUFFERED=1, optional virtualenv activation, PYTHONPATH extra paths,
// and explicit user environment overrides (highest precedence).
func BuildPythonEnvironment(baseEnv []string, projectRoot, interpreter, venvRoot string, extraPaths, userEnv []string) []string {
	env := slices.Clone(baseEnv)
	hasKey := func(list []string, key string) int {
		prefix := key + "="
		for i, entry := range list {
			if strings.HasPrefix(entry, prefix) {
				return i
			}
		}
		return -1
	}
	setEnv := func(key, value string) {
		entry := key + "=" + value
		if idx := hasKey(env, key); idx >= 0 {
			env[idx] = entry
		} else {
			env = append(env, entry)
		}
	}
	getEnv := func(key string) string {
		if idx := hasKey(env, key); idx >= 0 {
			_, value, _ := strings.Cut(env[idx], "=")
			return value
		}
		return ""
	}

	setEnv("PYTHONUNBUFFERED", "1")
	if hasKey(env, "PYTHONUTF8") < 0 {
		setEnv("PYTHONUTF8", "1")
	}
	if hasKey(env, "PYTHONIOENCODING") < 0 {
		setEnv("PYTHONIOENCODING", "utf-8")
	}

	if venvRoot != "" {
		cleanRoot := filepath.Clean(venvRoot)
		if IsCondaEnvRoot(cleanRoot) {
			setEnv("CONDA_PREFIX", cleanRoot)
			setEnv("CONDA_DEFAULT_ENV", filepath.Base(cleanRoot))
		} else {
			setEnv("VIRTUAL_ENV", cleanRoot)
		}
		if interpreter != "" {
			binDir := filepath.Dir(filepath.Clean(interpreter))
			pathPrefix := binDir
			if IsCondaEnvRoot(cleanRoot) {
				libBin := filepath.Join(cleanRoot, "Library", "bin")
				if st, err := os.Stat(libBin); err == nil && st.IsDir() {
					pathPrefix = binDir + string(os.PathListSeparator) + libBin
				}
			}
			if curPath := getEnv("PATH"); curPath != "" {
				setEnv("PATH", pathPrefix+string(os.PathListSeparator)+curPath)
			} else {
				setEnv("PATH", pathPrefix)
			}
		}
	}

	if len(extraPaths) > 0 {
		resolved := make([]string, 0, len(extraPaths)+1)
		for _, p := range extraPaths {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			if !filepath.IsAbs(p) && projectRoot != "" {
				p = filepath.Join(projectRoot, p)
			}
			p = filepath.Clean(p)
			if !slices.Contains(resolved, p) {
				resolved = append(resolved, p)
			}
		}
		if existing := getEnv("PYTHONPATH"); existing != "" {
			resolved = append(resolved, existing)
		}
		if len(resolved) > 0 {
			setEnv("PYTHONPATH", strings.Join(resolved, string(os.PathListSeparator)))
		}
	}

	for _, pair := range userEnv {
		if key, value, ok := strings.Cut(pair, "="); ok && key != "" {
			setEnv(key, value)
		}
	}
	return env
}

func validatePythonCommon(interpreter string, arguments, environment []string) error {
	if strings.TrimSpace(interpreter) == "" || strings.ContainsRune(interpreter, 0) {
		return fs.ErrInvalid
	}
	for _, arg := range arguments {
		if strings.ContainsRune(arg, 0) {
			return fs.ErrInvalid
		}
	}
	for _, entry := range environment {
		key, _, ok := strings.Cut(entry, "=")
		if !ok || key == "" || strings.ContainsAny(entry, "\x00\r\n") {
			return fs.ErrInvalid
		}
	}
	return nil
}

// BuildPythonRunCommand validates task parameters and constructs a direct argv command without shell expansion.
func (f *Folder) BuildPythonRunCommand(task PythonRunTask) (PythonCommandSpec, error) {
	if err := validatePythonCommon(task.Interpreter, task.Arguments, task.Environment); err != nil {
		return PythonCommandSpec{}, err
	}
	target := strings.TrimSpace(task.Target)
	if target == "" || strings.ContainsAny(target, "\x00\r\n") {
		return PythonCommandSpec{}, fs.ErrInvalid
	}
	mode := strings.TrimSpace(task.Mode)
	if mode == "" {
		mode = PythonTargetScript
	}
	if mode != PythonTargetScript && mode != PythonTargetModule {
		return PythonCommandSpec{}, fs.ErrInvalid
	}
	if mode == PythonTargetModule && (strings.HasPrefix(target, "-") || strings.ContainsAny(target, " \t")) {
		return PythonCommandSpec{}, fs.ErrInvalid
	}
	dirName := strings.TrimSpace(task.Directory)
	if dirName == "" {
		dirName = "."
	}
	dir, err := f.taskDirectory(dirName)
	if err != nil {
		return PythonCommandSpec{}, err
	}
	var args []string
	if mode == PythonTargetModule {
		args = append(args, "-m", target)
	} else {
		args = append(args, target)
	}
	args = append(args, task.Arguments...)
	env := BuildPythonEnvironment(os.Environ(), f.Path, task.Interpreter, task.VenvRoot, task.ExtraPaths, task.Environment)
	return PythonCommandSpec{
		Executable: strings.TrimSpace(task.Interpreter),
		Args:       args,
		Dir:        dir,
		Env:        env,
	}, nil
}

// NormalizeUnittestTarget converts pytest-style node IDs (e.g. tests/test_math.py::TestMath::test_add)
// to dotted unittest targets while preserving plain file paths or dotted identifiers.
func NormalizeUnittestTarget(target string) string {
	target = strings.TrimSpace(target)
	if target == "" {
		return ""
	}
	if !strings.Contains(target, "::") {
		return target
	}
	parts := strings.Split(target, "::")
	filePart := filepath.ToSlash(strings.TrimSpace(parts[0]))
	filePart = strings.TrimPrefix(filePart, "./")
	filePart = strings.TrimSuffix(filePart, ".py")
	modulePart := strings.ReplaceAll(filePart, "/", ".")
	rest := make([]string, 0, len(parts))
	if modulePart != "" {
		rest = append(rest, modulePart)
	}
	for _, p := range parts[1:] {
		p = strings.TrimSpace(p)
		if p != "" {
			rest = append(rest, p)
		}
	}
	return strings.Join(rest, ".")
}

func hasAnyArgPrefix(args []string, prefixes ...string) bool {
	for _, arg := range args {
		for _, prefix := range prefixes {
			if arg == prefix || strings.HasPrefix(arg, prefix+"=") {
				return true
			}
		}
	}
	return false
}

// BuildPythonTestCommand validates a Python test task and builds direct argv for pytest or unittest.
func (f *Folder) BuildPythonTestCommand(task PythonTestTask) (PythonCommandSpec, error) {
	if err := validatePythonCommon(task.Interpreter, task.Arguments, task.Environment); err != nil {
		return PythonCommandSpec{}, err
	}
	runner := strings.TrimSpace(task.Runner)
	if runner == "" {
		runner = PythonTestRunnerPytest
	}
	if runner != PythonTestRunnerPytest && runner != PythonTestRunnerUnittest {
		return PythonCommandSpec{}, fs.ErrInvalid
	}
	if strings.ContainsAny(task.Target, "\x00\r\n") || strings.ContainsAny(task.Pattern, "\x00\r\n") {
		return PythonCommandSpec{}, fs.ErrInvalid
	}
	targets := make([]string, 0, len(task.Targets)+1)
	for _, t := range task.Targets {
		if strings.ContainsAny(t, "\x00\r\n") {
			return PythonCommandSpec{}, fs.ErrInvalid
		}
		if trimmed := strings.TrimSpace(t); trimmed != "" {
			targets = append(targets, trimmed)
		}
	}
	if len(targets) == 0 {
		if trimmed := strings.TrimSpace(task.Target); trimmed != "" {
			targets = append(targets, trimmed)
		}
	}
	dirName := strings.TrimSpace(task.Directory)
	if dirName == "" {
		dirName = "."
	}
	dir, err := f.taskDirectory(dirName)
	if err != nil {
		return PythonCommandSpec{}, err
	}

	var args []string
	switch runner {
	case PythonTestRunnerPytest:
		args = []string{"-m", "pytest"}
		if !hasAnyArgPrefix(task.Arguments, "-v", "-vv", "--verbose", "-q", "--quiet") {
			args = append(args, "-v")
		}
		if !hasAnyArgPrefix(task.Arguments, "--tb") {
			args = append(args, "--tb=short")
		}
		if pattern := strings.TrimSpace(task.Pattern); pattern != "" {
			args = append(args, "-k", pattern)
		}
		args = append(args, task.Arguments...)
		args = append(args, targets...)
	case PythonTestRunnerUnittest:
		discoverDir := ""
		if len(targets) == 0 {
			discoverDir = "."
		} else if len(targets) == 1 && !strings.Contains(targets[0], "::") {
			candidate := targets[0]
			full := candidate
			if !filepath.IsAbs(full) {
				full = filepath.Join(dir, full)
			}
			if info, statErr := os.Stat(full); statErr == nil && info.IsDir() {
				discoverDir = candidate
			}
		}
		if discoverDir != "" {
			args = []string{"-m", "unittest", "discover"}
			if !hasAnyArgPrefix(task.Arguments, "-v", "--verbose", "-q", "--quiet") {
				args = append(args, "-v")
			}
			args = append(args, "-s", discoverDir)
			if pattern := strings.TrimSpace(task.Pattern); pattern != "" {
				args = append(args, "-k", pattern)
			}
			args = append(args, task.Arguments...)
		} else {
			args = []string{"-m", "unittest"}
			if !hasAnyArgPrefix(task.Arguments, "-v", "--verbose", "-q", "--quiet") {
				args = append(args, "-v")
			}
			if pattern := strings.TrimSpace(task.Pattern); pattern != "" {
				args = append(args, "-k", pattern)
			}
			args = append(args, task.Arguments...)
			for _, t := range targets {
				args = append(args, NormalizeUnittestTarget(t))
			}
		}
	}

	env := BuildPythonEnvironment(os.Environ(), f.Path, task.Interpreter, task.VenvRoot, task.ExtraPaths, task.Environment)
	return PythonCommandSpec{
		Executable: strings.TrimSpace(task.Interpreter),
		Args:       args,
		Dir:        dir,
		Env:        env,
	}, nil
}

// RunPython executes a Python script or module directly in a trusted project.
func (f *Folder) RunPython(ctx context.Context, task PythonRunTask, emit func(GoEvent)) error {
	if err := f.RequireTrust(); err != nil {
		return err
	}
	spec, err := f.BuildPythonRunCommand(task)
	if err != nil {
		return err
	}
	cmd := procutil.CommandContext(ctx, spec.Executable, spec.Args...)
	cmd.Dir = spec.Dir
	cmd.Env = spec.Env
	return runTaskCommandWithTerminationTimeout(ctx, cmd, false, task.OutputEncoding, ProcessTerminationTimeout(ctx), emit)
}

// RunPythonTests executes pytest or unittest in a trusted project and streams both console
// output and structured test tree events.
func (f *Folder) RunPythonTests(ctx context.Context, task PythonTestTask, emit func(GoEvent)) error {
	if err := f.RequireTrust(); err != nil {
		return err
	}
	spec, err := f.BuildPythonTestCommand(task)
	if err != nil {
		return err
	}
	cmd := procutil.CommandContext(ctx, spec.Executable, spec.Args...)
	cmd.Dir = spec.Dir
	cmd.Env = spec.Env

	grace := ProcessTerminationTimeout(ctx)
	cmd.WaitDelay = 2 * time.Second
	if grace > 0 {
		cmd.WaitDelay += grace
	}
	finishProcessGroup := useProcessGroupWithGrace(cmd, grace)
	defer finishProcessGroup()

	var mu sync.Mutex
	report := func(event GoEvent) {
		mu.Lock()
		defer mu.Unlock()
		emit(event)
	}
	parser := NewPythonTestParser(task.Runner, report)
	stdout := &pythonTestLineWriter{parser: parser, stream: GoStdout, encodingName: task.OutputEncoding}
	stderr := &pythonTestLineWriter{parser: parser, stream: GoStderr, encodingName: task.OutputEncoding}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	report(GoEvent{Action: "command", Stream: GoSystem, Output: renderTaskCommand(append([]string{cmd.Path}, cmd.Args[1:]...))})
	err = cmd.Run()
	stdout.flush()
	stderr.flush()
	parser.Finish()
	if err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

type pythonTestLineWriter struct {
	parser       *PythonTestParser
	stream       GoOutputStream
	encodingName string
	pending      []byte
}

func (w *pythonTestLineWriter) Write(p []byte) (int, error) {
	w.pending = append(w.pending, p...)
	start := 0
	for {
		next := bytes.IndexByte(w.pending[start:], '\n')
		if next < 0 {
			break
		}
		end := start + next + 1
		w.send(w.pending[start:end])
		start = end
	}
	w.pending = append(w.pending[:0], w.pending[start:]...)
	return len(p), nil
}

func (w *pythonTestLineWriter) flush() {
	if len(w.pending) > 0 {
		w.send(w.pending)
		w.pending = nil
	}
}

func (w *pythonTestLineWriter) send(raw []byte) {
	text := DecodeConsoleLine(raw, w.encodingName)
	w.parser.FeedLine(text, w.stream)
}

var (
	// Standard Python traceback: File "/path/to/file.py", line 42
	pythonTracebackFileRE = regexp.MustCompile(`File "([^"]+)", line (\d+)`)
	// Pytest short traceback / assertion location: path/to/test_file.py:42:
	pythonPytestFileLineRE = regexp.MustCompile(`(?:^|[\s(])([^\s:'"()]+\.py):(\d+):`)
)

// ParsePythonSourceLinks returns all clickable Python source file:line references in line.
func ParsePythonSourceLinks(line string) []PythonSourceLink {
	var links []PythonSourceLink
	for _, match := range pythonTracebackFileRE.FindAllStringSubmatchIndex(line, -1) {
		path := line[match[2]:match[3]]
		if path == "" || strings.HasPrefix(path, "<") {
			continue
		}
		num, err := strconv.Atoi(line[match[4]:match[5]])
		if err != nil || num <= 0 {
			continue
		}
		links = append(links, PythonSourceLink{
			Path:  path,
			Line:  num,
			Start: match[0],
			End:   match[1],
		})
	}
	for _, match := range pythonPytestFileLineRE.FindAllStringSubmatchIndex(line, -1) {
		path := line[match[2]:match[3]]
		num, err := strconv.Atoi(line[match[4]:match[5]])
		if err != nil || num <= 0 {
			continue
		}
		start, end := match[2], match[5]
		overlap := false
		for _, existing := range links {
			if start < existing.End && end > existing.Start {
				overlap = true
				break
			}
		}
		if overlap {
			continue
		}
		links = append(links, PythonSourceLink{
			Path:  path,
			Line:  num,
			Start: start,
			End:   end,
		})
	}
	slices.SortFunc(links, func(a, b PythonSourceLink) int { return a.Start - b.Start })
	return links
}

// ParsePythonSourceLink returns the first clickable Python source reference on line.
func ParsePythonSourceLink(line string) (PythonSourceLink, bool) {
	links := ParsePythonSourceLinks(line)
	if len(links) == 0 {
		return PythonSourceLink{}, false
	}
	return links[0], true
}

// PythonTestParser converts streaming pytest or unittest output lines into GoEvent test events
// while forwarding every line as normal console output.
type PythonTestParser struct {
	runner string
	emit   func(GoEvent)
	now    func() time.Time

	lastEventTime time.Time

	// unittest multi-line docstring header (method + class without "... status" yet)
	pendingUnittestHeader string
	pendingUnittestPkg    string
	pendingUnittestTest   string

	// Active failure/error detail section tracking for per-test output attribution
	inFailureDetail bool
	activePkg       string
	activeTest      string

	// Lookup table from pytest short header / unittest signature to (pkg, test)
	knownTests map[string][2]string
	mu         sync.Mutex
}

// NewPythonTestParser creates a streaming test output parser for pytest or unittest.
func NewPythonTestParser(runner string, emit func(GoEvent)) *PythonTestParser {
	if runner == "" {
		runner = PythonTestRunnerPytest
	}
	now := time.Now
	return &PythonTestParser{
		runner:        runner,
		emit:          emit,
		now:           now,
		lastEventTime: now(),
		knownTests:    make(map[string][2]string),
	}
}

var (
	pytestResultLineRE     = regexp.MustCompile(`^([^\s]+::[^\s]+)\s+(PASSED|FAILED|SKIPPED|ERROR|XFAIL|XPASS)(?:\s*\([^)]*\))?(?:\s*\[\s*\d+%\])?\s*$`)
	pytestCollectionErrRE  = regexp.MustCompile(`^ERROR\s+([^\s]+\.py)\b`)
	pytestSectionStartRE   = regexp.MustCompile(`^={3,}\s*(FAILURES|ERRORS)\s*={3,}\s*$`)
	pytestSectionEndRE     = regexp.MustCompile(`^={3,}\s*(short test summary info|\d+\s+(?:failed|passed|error|skipped).+)\s*={3,}\s*$`)
	pytestFailureHeaderRE  = regexp.MustCompile(`^_{3,}\s*(.+?)\s*_{3,}\s*$`)
	unittestResultLineRE   = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*)\s+\(([^)]+)\)\s+\.\.\.\s+(ok|FAIL|ERROR|skipped.*|expected failure|unexpected success)\s*$`)
	unittestHeaderOnlyRE   = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*)\s+\(([^)]+)\)\s*$`)
	unittestDocStatusRE    = regexp.MustCompile(`\s+\.\.\.\s+(ok|FAIL|ERROR|skipped.*|expected failure|unexpected success)\s*$`)
	unittestFailureHdrRE   = regexp.MustCompile(`^(FAIL|ERROR):\s+([A-Za-z_][A-Za-z0-9_]*)\s+\(([^)]+)\)\s*$`)
	unittestDividerRE      = regexp.MustCompile(`^-{10,}\s*$`)
	unittestSummaryStartRE = regexp.MustCompile(`^Ran \d+ tests? in `)
)

// FeedLine processes one line of output (including trailing newline if any).
func (p *PythonTestParser) FeedLine(rawLine string, stream GoOutputStream) {
	p.mu.Lock()
	defer p.mu.Unlock()

	trimmed := strings.TrimRight(rawLine, "\r\n")
	if p.runner == PythonTestRunnerUnittest {
		p.feedUnittestLocked(rawLine, trimmed, stream)
		return
	}
	p.feedPytestLocked(rawLine, trimmed, stream)
}

// Finish flushes any parser state at process completion.
func (p *PythonTestParser) Finish() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.inFailureDetail = false
	p.activePkg, p.activeTest = "", ""
	p.pendingUnittestHeader = ""
}

func (p *PythonTestParser) elapsedSinceLast() float64 {
	now := p.now()
	dt := now.Sub(p.lastEventTime).Seconds()
	if dt < 0 {
		dt = 0
	}
	p.lastEventTime = now
	return dt
}

func splitPytestNodeID(nodeID string) (pkg, test string) {
	parts := strings.Split(nodeID, "::")
	if len(parts) == 1 {
		return parts[0], parts[0]
	}
	last := parts[len(parts)-1]
	// Group parametrized pytest cases under their parent test function:
	// `test_math.py::test_add[1-2]` -> pkg="test_math.py", test="test_add/[1-2]"
	// `test_math.py::TestMath::test_add[1-2]` -> pkg="test_math.py", test="TestMath/test_add/[1-2]"
	if bracket := strings.IndexByte(last, '['); bracket > 0 && strings.HasSuffix(last, "]") {
		baseName := last[:bracket]
		paramPart := last[bracket:]
		parts[len(parts)-1] = baseName + "/" + paramPart
	}
	return parts[0], strings.Join(parts[1:], "/")
}

func splitUnittestIdentity(method, qualified string) (pkg, test string) {
	qualified = strings.TrimSpace(qualified)
	segments := strings.Split(qualified, ".")
	// Python 3.11+ formats as (module.Class.test_method); strip duplicate method suffix.
	if len(segments) >= 2 && segments[len(segments)-1] == method {
		segments = segments[:len(segments)-1]
	}
	if len(segments) >= 2 {
		pkg = strings.Join(segments[:len(segments)-1], ".")
		test = segments[len(segments)-1] + "/" + method
		return pkg, test
	}
	if len(segments) == 1 && segments[0] != "" {
		return segments[0], method
	}
	return "unittest", method
}

func mapPytestStatus(status string) string {
	switch status {
	case "PASSED", "XPASS":
		return "pass"
	case "FAILED":
		return "fail"
	case "ERROR":
		return "error"
	case "SKIPPED", "XFAIL":
		return "skip"
	default:
		return "run"
	}
}

func mapUnittestStatus(status string) string {
	switch {
	case status == "ok" || status == "unexpected success":
		return "pass"
	case status == "FAIL":
		return "fail"
	case status == "ERROR":
		return "error"
	case strings.HasPrefix(status, "skipped") || status == "expected failure":
		return "skip"
	default:
		return "run"
	}
}

func (p *PythonTestParser) feedPytestLocked(rawLine, trimmed string, stream GoOutputStream) {
	// Always detect section transitions before emitting line
	if pytestSectionStartRE.MatchString(trimmed) {
		p.inFailureDetail = true
		p.activePkg, p.activeTest = "", ""
		p.emit(GoEvent{Action: "output", Output: rawLine, Stream: stream})
		return
	}
	if pytestSectionEndRE.MatchString(trimmed) {
		p.inFailureDetail = false
		p.activePkg, p.activeTest = "", ""
		p.emit(GoEvent{Action: "output", Output: rawLine, Stream: stream})
		return
	}
	if p.inFailureDetail {
		if m := pytestFailureHeaderRE.FindStringSubmatch(trimmed); m != nil {
			header := strings.TrimSpace(m[1])
			// Match against known failed/errored tests (e.g. "TestMath.test_sub" or "test_simple")
			p.activePkg, p.activeTest = p.resolvePytestFailureHeader(header)
		}
		p.emit(GoEvent{Action: "output", Package: p.activePkg, Test: p.activeTest, Output: rawLine, Stream: stream})
		return
	}

	if m := pytestResultLineRE.FindStringSubmatch(trimmed); m != nil {
		nodeID, status := m[1], m[2]
		pkg, test := splitPytestNodeID(nodeID)
		action := mapPytestStatus(status)
		elapsed := p.elapsedSinceLast()

		// Register lookup keys for failure section headers (pytest formats them as Class.method or func)
		dotName := strings.ReplaceAll(strings.ReplaceAll(test, "/[", "["), "/", ".")
		p.knownTests[dotName] = [2]string{pkg, test}
		p.knownTests[test] = [2]string{pkg, test}
		p.knownTests[nodeID] = [2]string{pkg, test}
		if idx := strings.LastIndex(dotName, "."); idx >= 0 {
			p.knownTests[dotName[idx+1:]] = [2]string{pkg, test}
		}
		if idx := strings.LastIndex(test, "/"); idx >= 0 {
			p.knownTests[test[idx+1:]] = [2]string{pkg, test}
		}

		p.emit(GoEvent{Action: "run", Package: pkg, Test: test, Stream: stream})
		p.emit(GoEvent{Action: "output", Package: pkg, Test: test, Output: rawLine, Stream: stream})
		p.emit(GoEvent{Action: action, Package: pkg, Test: test, Elapsed: elapsed, Stream: stream})
		return
	}

	if m := pytestCollectionErrRE.FindStringSubmatch(trimmed); m != nil {
		pkg := m[1]
		test := "collection"
		p.knownTests["ERROR collecting "+pkg] = [2]string{pkg, test}
		p.emit(GoEvent{Action: "run", Package: pkg, Test: test, Stream: stream})
		p.emit(GoEvent{Action: "output", Package: pkg, Test: test, Output: rawLine, Stream: stream})
		p.emit(GoEvent{Action: "error", Package: pkg, Test: test, Elapsed: p.elapsedSinceLast(), Stream: stream})
		return
	}

	p.emit(GoEvent{Action: "output", Output: rawLine, Stream: stream})
}

func (p *PythonTestParser) resolvePytestFailureHeader(header string) (string, string) {
	if pair, ok := p.knownTests[header]; ok {
		return pair[0], pair[1]
	}
	// Strip prefixes like "ERROR at setup of TestMath.test_foo"
	for _, prefix := range []string{"ERROR at setup of ", "ERROR at teardown of ", "ERROR collecting "} {
		if stripped, ok := strings.CutPrefix(header, prefix); ok {
			if pair, found := p.knownTests[strings.TrimSpace(stripped)]; found {
				return pair[0], pair[1]
			}
		}
	}
	// Fallback: check suffix match
	for key, pair := range p.knownTests {
		if strings.HasSuffix(key, "."+header) || strings.HasSuffix(key, "::"+header) {
			return pair[0], pair[1]
		}
	}
	return "", ""
}

func (p *PythonTestParser) feedUnittestLocked(rawLine, trimmed string, stream GoOutputStream) {
	// Failure/error detail header: "FAIL: test_sub (test_math.TestMath)"
	if m := unittestFailureHdrRE.FindStringSubmatch(trimmed); m != nil {
		pkg, test := splitUnittestIdentity(m[2], m[3])
		p.inFailureDetail = true
		p.activePkg, p.activeTest = pkg, test
		p.emit(GoEvent{Action: "output", Package: pkg, Test: test, Output: rawLine, Stream: stream})
		return
	}
	if p.inFailureDetail {
		if unittestSummaryStartRE.MatchString(trimmed) {
			p.inFailureDetail = false
			p.activePkg, p.activeTest = "", ""
			p.emit(GoEvent{Action: "output", Output: rawLine, Stream: stream})
			return
		}
		if strings.HasPrefix(trimmed, "======") {
			p.activePkg, p.activeTest = "", ""
			p.emit(GoEvent{Action: "output", Output: rawLine, Stream: stream})
			return
		}
		if unittestDividerRE.MatchString(trimmed) && p.activeTest != "" {
			p.emit(GoEvent{Action: "output", Package: p.activePkg, Test: p.activeTest, Output: rawLine, Stream: stream})
			return
		}
		p.emit(GoEvent{Action: "output", Package: p.activePkg, Test: p.activeTest, Output: rawLine, Stream: stream})
		return
	}

	// Single-line unittest result: "test_add (test_math.TestMath) ... ok"
	if m := unittestResultLineRE.FindStringSubmatch(trimmed); m != nil {
		p.pendingUnittestHeader = ""
		pkg, test := splitUnittestIdentity(m[1], m[2])
		action := mapUnittestStatus(m[3])
		elapsed := p.elapsedSinceLast()
		p.emit(GoEvent{Action: "run", Package: pkg, Test: test, Stream: stream})
		p.emit(GoEvent{Action: "output", Package: pkg, Test: test, Output: rawLine, Stream: stream})
		p.emit(GoEvent{Action: action, Package: pkg, Test: test, Elapsed: elapsed, Stream: stream})
		return
	}

	// Multi-line unittest docstring continuation: "<docstring> ... ok"
	if p.pendingUnittestHeader != "" {
		if m := unittestDocStatusRE.FindStringSubmatch(trimmed); m != nil {
			pkg, test := p.pendingUnittestPkg, p.pendingUnittestTest
			p.pendingUnittestHeader = ""
			action := mapUnittestStatus(m[1])
			elapsed := p.elapsedSinceLast()
			p.emit(GoEvent{Action: "run", Package: pkg, Test: test, Stream: stream})
			p.emit(GoEvent{Action: "output", Package: pkg, Test: test, Output: rawLine, Stream: stream})
			p.emit(GoEvent{Action: action, Package: pkg, Test: test, Elapsed: elapsed, Stream: stream})
			return
		}
	}

	// First line of multi-line unittest output (when test has a docstring)
	if m := unittestHeaderOnlyRE.FindStringSubmatch(trimmed); m != nil {
		pkg, test := splitUnittestIdentity(m[1], m[2])
		p.pendingUnittestHeader = trimmed
		p.pendingUnittestPkg = pkg
		p.pendingUnittestTest = test
		p.emit(GoEvent{Action: "output", Package: pkg, Test: test, Output: rawLine, Stream: stream})
		return
	}

	p.emit(GoEvent{Action: "output", Output: rawLine, Stream: stream})
}

var (
	pyMainGuardRE = regexp.MustCompile(`^if\s+__name__\s*==\s*["']__main__["']\s*:`)
	pyClassDefRE  = regexp.MustCompile(`^(\s*)class\s+([A-Za-z_][A-Za-z0-9_]*)\s*(?:\(([^)]*)\))?\s*:`)
	pyFuncDefRE   = regexp.MustCompile(`^(\s*)(?:async\s+)?def\s+([A-Za-z_][A-Za-z0-9_]*)\s*\(`)
)

// IsPythonTestFile reports whether path follows pytest/unittest naming conventions.
func IsPythonTestFile(path string) bool {
	base := strings.ToLower(filepath.Base(path))
	if !strings.HasSuffix(base, ".py") {
		return false
	}
	return strings.HasPrefix(base, "test_") || strings.HasSuffix(base, "_test.py") || base == "tests.py"
}

// FindPythonRunnableTargets scans a Python source file for runnable main guards, test classes, and test functions.
func FindPythonRunnableTargets(path, source string) []PythonRunnableTarget {
	lines := strings.Split(strings.ReplaceAll(source, "\r\n", "\n"), "\n")
	var targets []PythonRunnableTarget
	type activeClass struct {
		name   string
		indent int
		isTest bool
	}
	var currentClass *activeClass

	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " \t"))
		if currentClass != nil && indent <= currentClass.indent {
			currentClass = nil
		}

		if indent == 0 && pyMainGuardRE.MatchString(trimmed) {
			targets = append(targets, PythonRunnableTarget{
				Kind: PythonRunnableScript,
				Name: filepath.Base(path),
				Line: i,
			})
			continue
		}

		if m := pyClassDefRE.FindStringSubmatch(line); m != nil {
			classIndent := len(m[1])
			className := m[2]
			bases := m[3]
			isTestClass := strings.HasPrefix(className, "Test") || strings.Contains(bases, "TestCase")
			if classIndent == 0 {
				currentClass = &activeClass{name: className, indent: classIndent, isTest: isTestClass}
				if isTestClass {
					targets = append(targets, PythonRunnableTarget{
						Kind: PythonRunnableClass,
						Name: className,
						Line: i,
					})
				}
			}
			continue
		}

		if m := pyFuncDefRE.FindStringSubmatch(line); m != nil {
			funcIndent := len(m[1])
			funcName := m[2]
			if !strings.HasPrefix(funcName, "test_") && funcName != "test" {
				if pythonDefHasDoctest(lines, i, funcIndent) {
					clsName := ""
					if currentClass != nil && funcIndent > currentClass.indent {
						clsName = currentClass.name
					}
					targets = append(targets, PythonRunnableTarget{
						Kind:      PythonRunnableDoctest,
						Name:      funcName,
						ClassName: clsName,
						Line:      i,
					})
				}
				continue
			}
			if currentClass != nil && funcIndent > currentClass.indent && currentClass.isTest {
				targets = append(targets, PythonRunnableTarget{
					Kind:      PythonRunnableMethod,
					Name:      funcName,
					ClassName: currentClass.name,
					Line:      i,
				})
			} else if funcIndent == 0 {
				targets = append(targets, PythonRunnableTarget{
					Kind: PythonRunnableFunction,
					Name: funcName,
					Line: i,
				})
			}
		}
	}
	return targets
}

// pythonDefHasDoctest checks whether the Python def at defLine has a docstring containing a `>>> ` doctest prompt.
func pythonDefHasDoctest(lines []string, defLine, defIndent int) bool {
	// Skip multi-line signature to first body line
	l := defLine
	for l < len(lines) && !strings.Contains(lines[l], ":") {
		l++
	}
	l++
	for l < len(lines) && strings.TrimSpace(lines[l]) == "" {
		l++
	}
	if l >= len(lines) {
		return false
	}
	trimmed := strings.TrimSpace(lines[l])
	quote := ""
	switch {
	case strings.HasPrefix(trimmed, `"""`) || strings.HasPrefix(trimmed, `r"""`) || strings.HasPrefix(trimmed, `f"""`):
		quote = `"""`
	case strings.HasPrefix(trimmed, `'''`) || strings.HasPrefix(trimmed, `r'''`) || strings.HasPrefix(trimmed, `f'''`):
		quote = `'''`
	default:
		return false
	}
	firstIdx := strings.Index(lines[l], quote)
	rest := lines[l][firstIdx+3:]
	if strings.Contains(rest, ">>> ") {
		return true
	}
	if strings.Contains(rest, quote) {
		return false
	}
	for k := l + 1; k < len(lines); k++ {
		if strings.Contains(lines[k], ">>> ") {
			return true
		}
		if strings.Contains(lines[k], quote) {
			return false
		}
		lineTrim := strings.TrimSpace(lines[k])
		if lineTrim != "" {
			ind := len(lines[k]) - len(strings.TrimLeft(lines[k], " \t"))
			if ind <= defIndent && !strings.HasPrefix(lineTrim, quote) {
				return false
			}
		}
	}
	return false
}

// FindPythonTestDefinitionLine returns the 1-based line number of a Python test function or class.
func FindPythonTestDefinitionLine(source, className, funcName string) int {
	targets := FindPythonRunnableTargets("test.py", source)
	for _, t := range targets {
		if className != "" && funcName != "" {
			if t.Kind == PythonRunnableMethod && t.ClassName == className && t.Name == funcName {
				return t.Line + 1
			}
		} else if funcName != "" {
			if (t.Kind == PythonRunnableFunction || t.Kind == PythonRunnableMethod) && t.Name == funcName {
				return t.Line + 1
			}
		} else if className != "" {
			if t.Kind == PythonRunnableClass && t.Name == className {
				return t.Line + 1
			}
		}
	}
	return 0
}

// PythonModuleExists reports whether pythonPath has moduleName installed via filesystem or direct probe.
// If trusted is false, it returns ErrRestricted.
func PythonModuleExists(ctx context.Context, pythonPath, moduleName string, trusted bool) (bool, error) {
	if !trusted {
		return false, ErrRestricted
	}
	if strings.TrimSpace(pythonPath) == "" || strings.TrimSpace(moduleName) == "" {
		return false, errors.New("python path and module name are required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := procutil.CommandContext(probeCtx, pythonPath, "-c", "import importlib.util, sys; sys.exit(0 if importlib.util.find_spec(sys.argv[1]) else 1)", moduleName)
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	if err == nil {
		return true, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		return false, nil
	}
	return false, err
}
