package remoteserver

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
)

type remoteDebugParams struct {
	Kind            int      `json:"kind"`
	Directory       string   `json:"directory"`
	Package         string   `json:"package"`
	Test            string   `json:"test"`
	Arguments       []string `json:"arguments"`
	ToolArguments   []string `json:"toolArguments"`
	Environment     []string `json:"environment"`
	TestProgramArgs bool     `json:"testProgramArgs"`
}

type remoteDebugResult struct {
	ToolID    string `json:"toolID"`
	Port      int    `json:"port"`
	Program   string `json:"program"`
	Directory string `json:"directory"`
}

var remoteServerExecutable = os.Executable

func (s *serviceState) toolRegistry() *toolRegistry {
	if s.tools == nil {
		s.tools = newToolRegistry()
	}
	return s.tools
}

func (s *serviceState) startGoLanguageService(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if s.projectRoot == nil {
		return "", errors.New("no remote project is open")
	}
	if !s.projectTrusted {
		return "", errors.New("remote Go tools require project trust")
	}
	executable, err := findGoTool("gopls")
	if err != nil {
		return "", fmt.Errorf("gopls is unavailable on the remote host: %w", err)
	}
	command := procutil.Command(executable, "serve")
	command.Dir = s.projectPath
	command.Env = os.Environ()
	id, _, err := s.toolRegistry().start(command, true, "")
	if err != nil {
		return "", fmt.Errorf("start remote gopls: %w", err)
	}
	return id, nil
}

func (s *serviceState) startGoDebug(ctx context.Context, params remoteDebugParams) (remoteDebugResult, error) {
	if err := ctx.Err(); err != nil {
		return remoteDebugResult{}, err
	}
	if s.projectRoot == nil {
		return remoteDebugResult{}, errors.New("no remote project is open")
	}
	if !s.projectTrusted {
		return remoteDebugResult{}, errors.New("remote debugging requires project trust")
	}
	if params.Kind != 0 && params.Kind != 1 {
		return remoteDebugResult{}, errors.New("remote debugging supports Go run and test configurations")
	}
	directory, err := cleanProjectRelativePath(params.Directory)
	if err != nil {
		return remoteDebugResult{}, err
	}
	packagePath := strings.TrimSpace(params.Package)
	if packagePath == "" {
		packagePath = "."
	}
	if strings.Contains(packagePath, "|") || strings.HasPrefix(packagePath, "-") || path.IsAbs(packagePath) || strings.ContainsAny(packagePath, "\x00\r\n") {
		return remoteDebugResult{}, errors.New("remote Go debug package is invalid")
	}
	for _, value := range append(append([]string(nil), params.Arguments...), params.ToolArguments...) {
		if strings.ContainsAny(value, "\x00\r\n") {
			return remoteDebugResult{}, errors.New("remote Go debug argument is invalid")
		}
	}
	for _, value := range params.Environment {
		name, _, ok := strings.Cut(value, "=")
		if !ok || name == "" || strings.ContainsAny(value, "\x00\r\n") {
			return remoteDebugResult{}, errors.New("remote Go debug environment is invalid")
		}
	}
	goExecutable, err := findGoTool("go")
	if err != nil {
		return remoteDebugResult{}, fmt.Errorf("Go is unavailable on the remote host: %w", err)
	}
	tempDir, err := os.MkdirTemp("", "nativeidea-debug-")
	if err != nil {
		return remoteDebugResult{}, err
	}
	program := filepath.Join(tempDir, "debug")
	if runtime.GOOS == "windows" {
		program += ".exe"
	}
	buildArgs := []string{"build"}
	if params.Kind == 1 {
		buildArgs = []string{"test", "-c"}
	}
	buildArgs = append(buildArgs, params.ToolArguments...)
	buildArgs = append(buildArgs, "-gcflags=all=-N -l", "-o", program, packagePath)
	build := procutil.CommandContext(ctx, goExecutable, buildArgs...)
	build.Dir = filepath.Join(s.projectPath, filepath.FromSlash(directory))
	build.Env = append(os.Environ(), params.Environment...)
	var stdout, stderr boundedRemoteOutput
	build.Stdout, build.Stderr = &stdout, &stderr
	if err := build.Run(); err != nil {
		_ = os.RemoveAll(tempDir)
		output := strings.TrimSpace(stdout.String() + stderr.String())
		if output != "" {
			return remoteDebugResult{}, fmt.Errorf("build remote debug target: %w: %s", err, output)
		}
		return remoteDebugResult{}, fmt.Errorf("build remote debug target: %w", err)
	}
	if err := ctx.Err(); err != nil {
		_ = os.RemoveAll(tempDir)
		return remoteDebugResult{}, err
	}
	port, err := availableLoopbackPort()
	if err != nil {
		_ = os.RemoveAll(tempDir)
		return remoteDebugResult{}, err
	}
	serverExecutable, err := remoteServerExecutable()
	if err != nil {
		_ = os.RemoveAll(tempDir)
		return remoteDebugResult{}, fmt.Errorf("resolve remote NativeIDEA service executable: %w", err)
	}
	debugger := procutil.Command(serverExecutable, "--dap", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	debugger.Dir = filepath.Join(s.projectPath, filepath.FromSlash(directory))
	debugger.Env = append(os.Environ(), params.Environment...)
	id, tool, err := s.toolRegistry().start(debugger, true, tempDir)
	if err != nil {
		_ = os.RemoveAll(tempDir)
		return remoteDebugResult{}, fmt.Errorf("start remote Delve: %w", err)
	}
	if err := waitForDAPReady(ctx, tool); err != nil {
		_ = s.toolRegistry().stop(id)
		return remoteDebugResult{}, err
	}
	return remoteDebugResult{ToolID: id, Port: port, Program: program,
		Directory: filepath.Join(s.projectPath, filepath.FromSlash(directory))}, nil
}

func findGoTool(name string) (string, error) {
	if runtime.GOOS == "windows" && !strings.HasSuffix(strings.ToLower(name), ".exe") {
		name += ".exe"
	}
	if path, err := exec.LookPath(name); err == nil {
		return path, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", exec.ErrNotFound
	}
	path, err := exec.LookPath(filepath.Join(home, "go", "bin", name))
	if err != nil {
		return "", exec.ErrNotFound
	}
	return path, nil
}

func availableLoopbackPort() (int, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer listener.Close()
	_, portText, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(portText)
}

func waitForDAPReady(ctx context.Context, tool *managedTool) error {
	readyContext, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	for {
		output, err := tool.read(readyContext)
		if err != nil {
			return err
		}
		if strings.Contains(string(output.data), "NATIVEIDEA_DAP_READY") {
			return nil
		}
		if output.err != nil {
			return fmt.Errorf("remote DAP server exited before opening its listener: %w", output.err)
		}
		if output.eof {
			return errors.New("remote DAP server exited before opening its listener")
		}
	}
}
