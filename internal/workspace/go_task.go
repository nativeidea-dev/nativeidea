package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

type GoTaskKind uint8

const (
	GoRun GoTaskKind = iota
	GoTest
	GoBuild
)

type GoTask struct {
	Kind                     GoTaskKind
	Directory, Package, Test string
	Arguments                []string
	// OutputEncoding is the Console encoding selected for this run. Empty uses UTF-8.
	OutputEncoding                  string
	Rebuild                         bool
	Scope, OutputDirectory, Module  string
	ToolArguments, Environment      []string
	SkipCustomTags, TestProgramArgs bool
}

type GoOutputStream uint8

const (
	GoStdout GoOutputStream = iota
	GoStderr
	GoSystem
)

type GoEvent struct {
	Action, Package, Test, Output string
	Elapsed                       float64
	Stream                        GoOutputStream
}

func (f *Folder) taskDirectory(name string) (string, error) {
	dir := filepath.Clean(name)
	if !filepath.IsLocal(dir) {
		return "", fs.ErrInvalid
	}
	root, err := f.project.open()
	if err != nil {
		return "", err
	}
	defer root.Close()
	opened, err := root.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	opened.Close()
	realProject, err := filepath.EvalSymlinks(f.Path)
	if err != nil {
		return "", err
	}
	realDir, err := filepath.EvalSymlinks(filepath.Join(f.Path, dir))
	if err != nil {
		return "", err
	}
	relative, err := filepath.Rel(realProject, realDir)
	if err != nil || !filepath.IsLocal(relative) {
		return "", fs.ErrInvalid
	}
	return realDir, nil
}

// CommandDirectory resolves the working directory of a command started from a project file.
func (f *Folder) CommandDirectory(name string) (string, error) {
	if err := f.RequireTrust(); err != nil {
		return "", err
	}
	return f.taskDirectory(name)
}

func goExecutable() (string, error) {
	name := goBinaryNameForOS(runtime.GOOS)
	if goBin, err := exec.LookPath(name); err == nil {
		return goBin, nil
	}
	if goroot := runtime.GOROOT(); goroot != "" {
		return exec.LookPath(filepath.Join(goroot, "bin", name))
	}
	return "", exec.ErrNotFound
}

func (f *Folder) RunGo(ctx context.Context, task GoTask, emit func(GoEvent)) error {
	return f.RunGoWithTerminationTimeout(ctx, task, ProcessTerminationTimeout(ctx), emit)
}

// RunGoWithTerminationTimeout runs a Go task and escalates a stopped process group after grace.
func (f *Folder) RunGoWithTerminationTimeout(ctx context.Context, task GoTask, grace time.Duration, emit func(GoEvent)) error {
	return f.runGo(ctx, task, nil, grace, emit)
}

func (f *Folder) runGo(ctx context.Context, task GoTask, flags []string, grace time.Duration, emit func(GoEvent)) error {
	if err := f.RequireTrust(); err != nil {
		return err
	}
	if task.Kind == GoBuild {
		task.OutputEncoding = ""
	}
	dir, err := f.taskDirectory(task.workingDirectory())
	if err != nil {
		return err
	}
	tool := f.GoSettings().Config(f.Path, dir)
	binary, err := tool.Executable()
	if err != nil {
		return err
	}
	targets, err := f.goTaskTargets(task, tool.Env["GOWORK"])
	if err != nil {
		return err
	}
	buildFlags := task.buildFlags(tool)
	if task.OutputDirectory != "" && task.Kind != GoTest {
		return f.runGoWithOutputAndTerminationTimeout(ctx, task, binary, dir, tool, buildFlags, targets, grace, emit)
	}
	args := []string{"run"}
	switch task.Kind {
	case GoRun:
		args = append(args, buildFlags...)
		args = append(args, targets...)
		args = append(args, task.Arguments...)
	case GoBuild, GoTest:
		if task.Kind == GoBuild {
			args = []string{"build"}
			if task.Rebuild {
				args = append(args, "-a")
			}
		} else {
			args = []string{"test", "-json"}
			args = append(args, flags...)
			if task.Test != "" {
				args = append(args, "-run", task.Test)
			}
		}
		args = append(args, buildFlags...)
		args = append(args, targets...)
		if task.Kind == GoTest && task.TestProgramArgs && len(task.Arguments) > 0 {
			args = append(args, "-args")
		}
		args = append(args, task.Arguments...)
	}
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Dir = dir
	cmd.Env = append(tool.CommandEnvironment(cmd.Environ(), f.project.goCache), task.Environment...)
	if task.Kind == GoBuild {
		return runTaskCommandWithTerminationTimeout(ctx, cmd, false, task.OutputEncoding, grace, func(event GoEvent) {
			if event.Action == "command" {
				event.Output = renderTaskCommand(append([]string{"go"}, args...))
			}
			emit(event)
		})
	}
	return runTaskCommandWithTerminationTimeout(ctx, cmd, task.Kind == GoTest, task.OutputEncoding, grace, emit)
}

func (t GoTask) workingDirectory() string {
	if strings.TrimSpace(t.Directory) != "" {
		return t.Directory
	}
	return t.Module
}

// PrepareRemoteGoTask resolves the project's local Go settings and package
// selection into values that can be applied at the same relative location on
// a remote project root. Host-specific executable and cache paths are omitted.
func (f *Folder) PrepareRemoteGoTask(task GoTask, remoteRoot string) (GoTask, error) {
	directory := task.workingDirectory()
	if directory == "" {
		directory = "."
	}
	cleanDirectory := filepath.Clean(directory)
	if !filepath.IsLocal(cleanDirectory) {
		return GoTask{}, fs.ErrInvalid
	}
	localDirectory := filepath.Join(f.Path, cleanDirectory)
	tool := f.GoSettings().Config(f.Path, localDirectory)
	targets, err := f.goTaskTargets(task, tool.Env["GOWORK"])
	if err != nil {
		return GoTask{}, err
	}
	task.Directory = filepath.ToSlash(cleanDirectory)
	task.Package = strings.Join(targets, "|")
	task.ToolArguments = task.buildFlags(tool)
	environment := make(map[string]string, len(task.Environment)+len(tool.Env))
	for _, entry := range task.Environment {
		key, value, ok := strings.Cut(entry, "=")
		if !ok || key == "" || strings.ContainsAny(entry, "\x00\r\n") {
			return GoTask{}, fs.ErrInvalid
		}
		environment[key] = value
	}
	for key, value := range tool.Env {
		switch key {
		case "GOPROXY", "GOPRIVATE", "GOFLAGS", "GONOPROXY", "GONOSUMDB", "GOSUMDB", "GOTOOLCHAIN", "GOOS", "GOARCH", "CGO_ENABLED", "GOEXPERIMENT":
			environment[key] = value
		case "GOWORK":
			if filepath.IsAbs(value) {
				relative, err := filepath.Rel(f.Path, value)
				if err == nil && filepath.IsLocal(relative) {
					environment[key] = path.Join(remoteRoot, filepath.ToSlash(relative))
				}
			} else if value == "off" || value == "auto" {
				environment[key] = value
			}
		}
	}
	task.Environment = nil
	for key, value := range environment {
		task.Environment = append(task.Environment, key+"="+value)
	}
	slices.Sort(task.Environment)
	return task, nil
}

func (t GoTask) buildFlags(tool GoToolConfig) []string {
	flags := slices.Clone(tool.BuildFlags)
	if t.SkipCustomTags {
		flags = slices.DeleteFunc(flags, func(flag string) bool { return strings.HasPrefix(flag, "-tags=") })
	}
	return append(flags, t.ToolArguments...)
}

func (f *Folder) goTaskTargets(task GoTask, workspaceSetting string) ([]string, error) {
	target := strings.TrimSpace(task.Package)
	if target == "" && task.Kind != GoRun && task.Scope == "" {
		return f.goWorkspaceTargets(task.workingDirectory(), workspaceSetting), nil
	}
	if target == "" {
		target = "."
	}
	if task.Scope == "directory" && target != "." && target != ".." && !filepath.IsAbs(target) && filepath.IsLocal(target) &&
		!strings.HasPrefix(target, "./") {
		target = "./" + filepath.ToSlash(target)
	}
	targets := []string{target}
	if task.Scope == "file" {
		targets = strings.Split(target, "|")
		if task.Kind == GoTest && len(targets) != 1 {
			return nil, fs.ErrInvalid
		}
	}
	for i, item := range targets {
		item = strings.TrimSpace(item)
		if item == "" || strings.HasPrefix(item, "-") || strings.ContainsAny(item, "\r\n\x00") {
			return nil, fs.ErrInvalid
		}
		targets[i] = item
	}
	return targets, nil
}

func (f *Folder) RunCommandLine(ctx context.Context, line string, emit func(GoEvent)) error {
	return f.RunCommandLineWithTerminationTimeout(ctx, line, ProcessTerminationTimeout(ctx), emit)
}

// RunCommandLineWithTerminationTimeout runs a project command with an explicit stop grace period.
func (f *Folder) RunCommandLineWithTerminationTimeout(ctx context.Context, line string, grace time.Duration, emit func(GoEvent)) error {
	if err := f.RequireTrust(); err != nil {
		return err
	}
	if strings.TrimSpace(line) == "" || strings.ContainsRune(line, 0) {
		return fs.ErrInvalid
	}
	dir, err := f.taskDirectory(".")
	if err != nil {
		return err
	}
	shell, args := "/bin/sh", []string{"-c", line}
	if runtime.GOOS == "windows" {
		shell, args = "cmd.exe", []string{"/d", "/s", "/c", line}
	}
	cmd := exec.CommandContext(ctx, shell, args...)
	cmd.Dir = dir
	return runTaskCommandWithTerminationTimeout(ctx, cmd, false, "", grace, emit)
}

// RunExecutable starts a configured program from a project-relative working directory.
func (f *Folder) RunExecutable(ctx context.Context, executable string, arguments []string, directory string,
	environment []string, emit func(GoEvent)) error {
	return f.RunExecutableWithEncoding(ctx, executable, arguments, directory, environment, "", emit)
}

// RunExecutableWithEncoding starts a configured program and decodes its output with encodingName.
func (f *Folder) RunExecutableWithEncoding(ctx context.Context, executable string, arguments []string, directory string,
	environment []string, encodingName string, emit func(GoEvent)) error {
	return f.RunExecutableWithTerminationTimeout(ctx, executable, arguments, directory, environment, encodingName, ProcessTerminationTimeout(ctx), emit)
}

// RunExecutableWithTerminationTimeout runs a configured process with an explicit stop grace period.
func (f *Folder) RunExecutableWithTerminationTimeout(ctx context.Context, executable string, arguments []string,
	directory string, environment []string, encodingName string, grace time.Duration, emit func(GoEvent)) error {
	if err := f.RequireTrust(); err != nil {
		return err
	}
	if strings.TrimSpace(executable) == "" || strings.ContainsRune(executable, 0) {
		return fs.ErrInvalid
	}
	for _, argument := range arguments {
		if strings.ContainsRune(argument, 0) {
			return fs.ErrInvalid
		}
	}
	for _, entry := range environment {
		key, _, ok := strings.Cut(entry, "=")
		if !ok || key == "" || strings.ContainsAny(entry, "\x00\r\n") {
			return fs.ErrInvalid
		}
	}
	dir, err := f.taskDirectory(directory)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, executable, arguments...)
	cmd.Dir = dir
	if len(environment) != 0 {
		cmd.Env = append(cmd.Environ(), environment...)
	}
	return runTaskCommandWithTerminationTimeout(ctx, cmd, false, encodingName, grace, emit)
}

func runTaskCommand(ctx context.Context, cmd *exec.Cmd, tests bool, encodingName string, emit func(GoEvent)) error {
	return runTaskCommandWithTerminationTimeout(ctx, cmd, tests, encodingName, ProcessTerminationTimeout(ctx), emit)
}

func runTaskCommandWithTerminationTimeout(ctx context.Context, cmd *exec.Cmd, tests bool, encodingName string,
	grace time.Duration, emit func(GoEvent)) error {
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
	stdout := &goTaskOutput{report: report, tests: tests, encodingName: encodingName}
	stderr := &goTaskOutput{report: report, stream: GoStderr, encodingName: encodingName}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	emit(GoEvent{Action: "command", Stream: GoSystem, Output: renderTaskCommand(append([]string{cmd.Path}, cmd.Args[1:]...))})
	err := cmd.Run()
	stdout.flush()
	stderr.flush()
	if err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

func renderTaskCommand(args []string) string {
	for i, arg := range args {
		if arg == "" || strings.ContainsAny(arg, "`'$\"\\") || strings.ContainsFunc(arg, func(r rune) bool {
			return unicode.IsSpace(r) || unicode.IsControl(r)
		}) {
			args[i] = strconv.Quote(arg)
		}
	}
	return strings.Join(args, " ") + "\n"
}

type goTaskOutput struct {
	report       func(GoEvent)
	pending      []byte
	decoder      *ConsoleStreamDecoder
	stream       GoOutputStream
	tests        bool
	encodingName string
}

func (out *goTaskOutput) Write(p []byte) (int, error) {
	if out.tests {
		out.pending = append(out.pending, p...)
		start := 0
		for {
			next := bytes.IndexByte(out.pending[start:], '\n')
			if next < 0 {
				break
			}
			end := start + next + 1
			out.send(out.pending[start:end])
			start = end
		}
		out.pending = append(out.pending[:0], out.pending[start:]...)
		return len(p), nil
	}
	if out.decoder == nil {
		out.decoder = NewConsoleStreamDecoder(out.encodingName, out.emitText)
	}
	return out.decoder.Write(p)
}

func (out *goTaskOutput) emitText(text string) {
	out.report(GoEvent{Action: "output", Output: text, Stream: out.stream})
}

func (out *goTaskOutput) send(raw []byte) {
	encodingName := out.encodingName
	if out.tests {
		encodingName = "UTF-8"
	}
	text := DecodeConsoleLine(raw, encodingName)
	event := GoEvent{Action: "output", Output: text, Stream: out.stream}
	if out.tests {
		var parsed GoEvent
		if json.Unmarshal([]byte(text), &parsed) == nil && parsed.Action != "" {
			event = parsed
			if parsed.Action == "build-output" {
				event.Stream = GoStderr
			}
		}
	}
	out.report(event)
}

func (out *goTaskOutput) flush() {
	if out.decoder != nil {
		out.decoder.Flush()
	}
	if len(out.pending) != 0 {
		out.send(out.pending)
		out.pending = nil
	}
}

func (f *Folder) goWorkspaceTargets(directory, configured string) []string {
	// A workspace root can build and test each of its local modules.
	if filepath.Clean(directory) != "." {
		return []string{"./..."}
	}
	if configured == "off" {
		return []string{"./..."}
	}
	if _, err := f.OpenDocument("go.mod"); err == nil {
		return []string{"./..."}
	}
	workFile := "go.work"
	if configured != "" && configured != "auto" {
		relative, err := filepath.Rel(f.Path, configured)
		if err != nil || !filepath.IsLocal(relative) {
			return []string{"./..."}
		}
		workFile = relative
	}
	work, err := f.OpenDocument(workFile)
	if err != nil {
		return []string{"./..."}
	}
	var targets []string
	inUse := false
	for line := range strings.SplitSeq(work.Text, "\n") {
		line, _, _ = strings.Cut(line, "//")
		line = strings.TrimSpace(line)
		switch {
		case line == "use (":
			inUse = true
			continue
		case line == ")":
			inUse = false
			continue
		case strings.HasPrefix(line, "use "):
			line = strings.TrimSpace(strings.TrimPrefix(line, "use "))
		case !inUse:
			continue
		}
		name := filepath.Join(filepath.Dir(workFile), strings.Trim(line, "\x22"))
		if filepath.IsLocal(name) {
			if name == "." {
				targets = append(targets, "./...")
			} else {
				targets = append(targets, "./"+filepath.ToSlash(name)+"/...")
			}
		}
	}
	if len(targets) == 0 {
		return []string{"./..."}
	}
	return targets
}

// GoTaskExit reports the subprocess status when launch and I/O succeeded.
func GoTaskExit(err error) (int, bool) {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode(), true
	}
	var remoteExit interface{ ExitStatus() int }
	if errors.As(err, &remoteExit) {
		return remoteExit.ExitStatus(), true
	}
	return 0, err == nil
}

func (f *Folder) BuildDebugTarget(ctx context.Context, task GoTask, targetFile string) (string, string, error) {
	return f.BuildDebugTargetWithTerminationTimeout(ctx, task, targetFile, ProcessTerminationTimeout(ctx))
}

// BuildDebugTargetWithTerminationTimeout builds a debugger target with an explicit stop grace period.
func (f *Folder) BuildDebugTargetWithTerminationTimeout(ctx context.Context, task GoTask, targetFile string,
	grace time.Duration) (string, string, error) {
	if err := f.RequireTrust(); err != nil {
		return "", "", err
	}
	dir, err := f.taskDirectory(task.workingDirectory())
	if err != nil {
		return "", "", err
	}
	tool := f.GoSettings().Config(f.Path, dir)
	binary, err := tool.Executable()
	if err != nil {
		return "", "", err
	}
	if task.Package == "" && task.Scope == "" {
		task.Package = "."
	}
	targets, err := f.goTaskTargets(task, tool.Env["GOWORK"])
	if err != nil {
		return "", "", err
	}
	args := []string{"build"}
	if task.Kind == GoTest {
		args = []string{"test", "-c"}
	}
	args = append(args, task.buildFlags(tool)...)
	args = append(args, "-gcflags=all=-N -l", "-o", targetFile)
	args = append(args, targets...)
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Dir = dir
	cmd.Env = append(tool.CommandEnvironment(cmd.Environ(), f.project.goCache), task.Environment...)
	cmd.WaitDelay = 2*time.Second + grace
	finishProcessGroup := useProcessGroupWithGrace(cmd, grace)
	output, err := cmd.CombinedOutput()
	finishProcessGroup()
	return dir, string(output), err
}
