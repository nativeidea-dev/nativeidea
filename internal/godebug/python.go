package godebug

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"

	dapclient "github.com/nativeidea-dev/nativeidea/internal/dap"
	"github.com/nativeidea-dev/nativeidea/internal/procutil"
)

// DebugpyNotInstalledError reports that the selected Python interpreter does not have debugpy installed.
type DebugpyNotInstalledError struct {
	Interpreter string
	Detail      string
}

func (e *DebugpyNotInstalledError) Error() string {
	if e.Interpreter != "" {
		return fmt.Sprintf("debugpy is not installed in Python interpreter %s", e.Interpreter)
	}
	return "debugpy is not installed in the selected Python interpreter"
}

// PythonLaunch configures a local debugpy DAP launch request.
type PythonLaunch struct {
	Program     string
	Module      string
	Arguments   []string
	Directory   string
	Environment []string
	// AdapterPython optionally specifies an isolated Python interpreter (such as
	// NativeIDEA's managed debugpy venv) used to run `debugpy.adapter`, while
	// Python remains the target debuggee interpreter passed to DAP launch args.
	AdapterPython string
	// AdapterCommand optionally specifies an executable launcher for debugpy
	// when a managed wrapper binary is used instead of `<python> -m debugpy.adapter`.
	AdapterCommand string
	Python         string
	JustMyCode     bool
	SubProcess     bool
	Gevent         bool
	Django         bool
	Jinja          bool
	StopOnEntry    bool
	Breakpoints    Breakpoints
}

// PythonAttach configures a remote debugpy DAP attach or listen (Python Debug Server) request.
type PythonAttach struct {
	Host           string
	Port           int
	Listen         bool // true for Python Debug Server (listen for debugpy.connect)
	AdapterPython  string
	AdapterCommand string
	Python         string
	Directory      string
	Environment    []string
	LocalRoot      string
	RemoteRoot     string
	JustMyCode     bool
	SubProcess     bool
	Gevent         bool
	Django         bool
	Jinja          bool
	Breakpoints    Breakpoints
}

// PythonLaunchArguments returns the JSON-serializable debugpy launch arguments map.
func PythonLaunchArguments(cfg PythonLaunch) map[string]any {
	spec, _ := dapclient.DefaultRegistry().ByID("debugpy")
	_, _, args, _ := spec.BuildLaunchArgs(dapclient.LaunchOptions{
		Program:           cfg.Program,
		Module:            cfg.Module,
		Arguments:         cfg.Arguments,
		Directory:         cfg.Directory,
		Environment:       cfg.Environment,
		RuntimeExecutable: cfg.Python,
		JustMyCode:        cfg.JustMyCode,
		SubProcess:        cfg.SubProcess,
		Gevent:            cfg.Gevent,
		Django:            cfg.Django,
		Jinja:             cfg.Jinja,
		StopOnEntry:       cfg.StopOnEntry,
	})
	return args
}

// PythonAttachArguments returns the JSON-serializable debugpy attach or listen arguments map.
func PythonAttachArguments(cfg PythonAttach) map[string]any {
	spec, _ := dapclient.DefaultRegistry().ByID("debugpy")
	_, _, args, _ := spec.BuildAttachArgs(dapclient.LaunchOptions{
		Host:       cfg.Host,
		Port:       cfg.Port,
		Listen:     cfg.Listen,
		LocalRoot:  cfg.LocalRoot,
		RemoteRoot: cfg.RemoteRoot,
		JustMyCode: cfg.JustMyCode,
		SubProcess: cfg.SubProcess,
		Gevent:     cfg.Gevent,
		Django:     cfg.Django,
		Jinja:      cfg.Jinja,
	})
	return args
}

// StartProcess launches an external DAP adapter command speaking DAP over stdio,
// capturing stderr and guaranteeing process-group cleanup on Close or context cancel.
func StartProcess(owner context.Context, cmd *exec.Cmd, grace time.Duration) (*Client, error) {
	c, err := dapclient.StartProcess(owner, cmd, grace)
	if err != nil {
		return nil, err
	}
	return &Client{Client: c}, nil
}

// StartDebugpyAdapter starts `<pythonPath> -m debugpy.adapter` directly without a shell.
func StartDebugpyAdapter(owner context.Context, pythonPath, dir string, env []string, grace time.Duration) (*Client, error) {
	if strings.TrimSpace(pythonPath) == "" {
		return nil, errors.New("python interpreter path is required")
	}
	cmd := procutil.CommandContext(owner, pythonPath, "-m", "debugpy.adapter")
	cmd.Dir = dir
	if len(env) > 0 {
		cmd.Env = env
	}
	return StartProcess(owner, cmd, grace)
}

// StartDebugpyAdapterCommand starts a standalone managed debugpy adapter launcher
// speaking DAP over stdio (passing adapterArgs if provided).
func StartDebugpyAdapterCommand(owner context.Context, adapterBin string, adapterArgs []string, dir string, env []string, grace time.Duration) (*Client, error) {
	if strings.TrimSpace(adapterBin) == "" {
		return nil, errors.New("debugpy adapter executable path is required")
	}
	cmd := procutil.CommandContext(owner, adapterBin, adapterArgs...)
	cmd.Dir = dir
	if len(env) > 0 {
		cmd.Env = env
	}
	return StartProcess(owner, cmd, grace)
}

func isMissingDebugpyStderr(stderr string) bool {
	lower := strings.ToLower(stderr)
	return strings.Contains(lower, "no module named debugpy") ||
		strings.Contains(lower, "no module named 'debugpy'") ||
		strings.Contains(lower, `no module named "debugpy"`)
}

// LaunchPython executes the debugpy DAP launch sequence:
// initialize -> launch (concurrent) -> initialized -> setBreakpoints -> configurationDone -> await launch response.
func (c *Client) LaunchPython(ctx context.Context, cfg PythonLaunch) error {
	err := c.Client.StartSession(ctx, "python", "launch", PythonLaunchArguments(cfg), cfg.Breakpoints)
	if err != nil {
		return c.wrapPythonStartError(cfg.Python, err)
	}
	return nil
}

// AttachPython executes the debugpy DAP attach sequence against a listening debugpy server,
// or listens for an incoming remote `debugpy.connect` when cfg.Listen is true.
func (c *Client) AttachPython(ctx context.Context, cfg PythonAttach) error {
	err := c.Client.StartSession(ctx, "python", "attach", PythonAttachArguments(cfg), cfg.Breakpoints)
	if err != nil {
		return c.wrapPythonStartError(cfg.Python, err)
	}
	return nil
}

func (c *Client) wrapPythonStartError(interpreter string, err error) error {
	// Wait briefly for stderr pipe drain if transport just closed
	select {
	case <-c.Done():
		time.Sleep(30 * time.Millisecond)
	default:
	}
	stderr := c.Stderr()
	if isMissingDebugpyStderr(stderr) {
		return &DebugpyNotInstalledError{Interpreter: interpreter, Detail: stderr}
	}
	if stderr != "" && (errors.Is(err, io.EOF) || strings.Contains(err.Error(), "closed")) {
		return fmt.Errorf("%w: %s", err, stderr)
	}
	return err
}
