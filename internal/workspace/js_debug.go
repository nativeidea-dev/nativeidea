package workspace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/godebug"
)

const (
	JSDebugModeLaunch  = "launch"
	JSDebugModeAttach  = "attach"
	JSDebugModeBrowser = "browser"

	JSDebugAdapterNode   = "pwa-node"
	JSDebugAdapterChrome = "pwa-chrome"
)

// DefaultJSSkipFiles are the library script globs skipped when Debugger › Stepping's
// "Do not step into library scripts" preference is enabled.
var DefaultJSSkipFiles = []string{
	"<node_internals>/**",
	"**/node_modules/**",
}

// JSDebugLaunchConfig describes a JavaScript/Node launch, attach, or browser DAP session.
type JSDebugLaunchConfig struct {
	Mode              string
	Program           string
	RuntimeExecutable string
	Arguments         []string
	WorkingDirectory  string
	Environment       []string
	Host              string
	Port              int
	URL               string
	LocalRoot         string
	RemoteRoot        string
	SkipLibraryCode   bool
	SkipFiles         []string
	DisableSourceMaps bool
	AutoReconnect     bool
}

// BuildJSSkipFiles builds the DAP skipFiles list from Debugger › Stepping's
// SkipLibraryCode preference merged cleanly with any user-configured patterns.
// When SkipLibraryCode is false and no custom patterns are set, it returns nil.
func BuildJSSkipFiles(skipLibrary bool, custom []string) []string {
	var out []string
	appendUnique := func(pattern string) {
		pattern = strings.TrimSpace(pattern)
		if pattern == "" || strings.ContainsRune(pattern, 0) {
			return
		}
		if !slices.Contains(out, pattern) {
			out = append(out, pattern)
		}
	}
	if skipLibrary {
		for _, pattern := range DefaultJSSkipFiles {
			appendUnique(pattern)
		}
	}
	for _, pattern := range custom {
		appendUnique(pattern)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// BuildJSDebugSessionArgs validates a JavaScript debug configuration for a trusted
// project and constructs the DAP adapter ID, request type ("launch" or "attach"),
// and JSON arguments payload.
func (f *Folder) BuildJSDebugSessionArgs(cfg JSDebugLaunchConfig) (adapterID, requestType string, args map[string]any, err error) {
	if err := f.RequireTrust(); err != nil {
		return "", "", nil, err
	}
	mode := strings.TrimSpace(strings.ToLower(cfg.Mode))
	if mode == "" {
		mode = JSDebugModeLaunch
	}
	for _, text := range []string{cfg.Program, cfg.RuntimeExecutable, cfg.WorkingDirectory, cfg.Host, cfg.URL, cfg.LocalRoot, cfg.RemoteRoot} {
		if strings.ContainsRune(text, 0) {
			return "", "", nil, fs.ErrInvalid
		}
	}
	for _, arg := range cfg.Arguments {
		if strings.ContainsRune(arg, 0) {
			return "", "", nil, fs.ErrInvalid
		}
	}
	env := make(map[string]string, len(cfg.Environment))
	for _, entry := range cfg.Environment {
		key, val, ok := strings.Cut(entry, "=")
		if !ok || key == "" || strings.ContainsAny(entry, "\x00\r\n") {
			return "", "", nil, fs.ErrInvalid
		}
		env[key] = val
	}

	cwd := f.Path
	if dir := strings.TrimSpace(cfg.WorkingDirectory); dir != "" && dir != "." {
		if filepath.IsAbs(dir) {
			cwd = filepath.Clean(dir)
		} else {
			if !filepath.IsLocal(dir) {
				return "", "", nil, fs.ErrInvalid
			}
			cwd = filepath.Join(f.Path, dir)
		}
	}

	skipFiles := BuildJSSkipFiles(cfg.SkipLibraryCode, cfg.SkipFiles)
	sourceMaps := !cfg.DisableSourceMaps

	switch mode {
	case JSDebugModeLaunch:
		program := strings.TrimSpace(cfg.Program)
		if program == "" {
			return "", "", nil, errors.New("JavaScript debug launch requires a program path")
		}
		if !filepath.IsAbs(program) {
			if !filepath.IsLocal(program) {
				return "", "", nil, fs.ErrInvalid
			}
			program = filepath.Join(f.Path, program)
		}
		adapterID = JSDebugAdapterNode
		requestType = "launch"
		args = map[string]any{
			"type":        JSDebugAdapterNode,
			"request":     "launch",
			"program":     program,
			"cwd":         cwd,
			"sourceMaps":  sourceMaps,
			"console":     "internalConsole",
			"stopOnEntry": false,
		}
		if len(cfg.Arguments) > 0 {
			args["args"] = slices.Clone(cfg.Arguments)
		}
		if len(env) > 0 {
			args["env"] = env
		}
		if rt := strings.TrimSpace(cfg.RuntimeExecutable); rt != "" {
			args["runtimeExecutable"] = rt
		}
	case JSDebugModeAttach:
		host := strings.TrimSpace(cfg.Host)
		if host == "" {
			host = "127.0.0.1"
		}
		if cfg.Port <= 0 || cfg.Port > 65535 {
			return "", "", nil, fmt.Errorf("invalid debug attach port: %d", cfg.Port)
		}
		localRoot := f.Path
		if lr := strings.TrimSpace(cfg.LocalRoot); lr != "" {
			if !filepath.IsLocal(lr) {
				return "", "", nil, fs.ErrInvalid
			}
			localRoot = filepath.Join(f.Path, lr)
		}
		adapterID = JSDebugAdapterNode
		requestType = "attach"
		args = map[string]any{
			"type":       JSDebugAdapterNode,
			"request":    "attach",
			"address":    host,
			"port":       cfg.Port,
			"localRoot":  localRoot,
			"sourceMaps": sourceMaps,
		}
		if cfg.AutoReconnect {
			args["restart"] = true
		}
		if rr := strings.TrimSpace(cfg.RemoteRoot); rr != "" {
			if !filepath.IsAbs(rr) {
				return "", "", nil, fs.ErrInvalid
			}
			args["remoteRoot"] = rr
		}
	case JSDebugModeBrowser:
		url := strings.TrimSpace(cfg.URL)
		if url == "" && (cfg.Port <= 0 || cfg.Port > 65535) {
			return "", "", nil, errors.New("JavaScript browser debug requires a URL or debugging port")
		}
		webRoot := f.Path
		if lr := strings.TrimSpace(cfg.LocalRoot); lr != "" {
			if !filepath.IsLocal(lr) {
				return "", "", nil, fs.ErrInvalid
			}
			webRoot = filepath.Join(f.Path, lr)
		}
		adapterID = JSDebugAdapterChrome
		if url != "" {
			requestType = "launch"
		} else {
			requestType = "attach"
		}
		args = map[string]any{
			"type":       JSDebugAdapterChrome,
			"request":    requestType,
			"webRoot":    webRoot,
			"sourceMaps": sourceMaps,
		}
		if url != "" {
			args["url"] = url
		}
		if host := strings.TrimSpace(cfg.Host); host != "" {
			args["address"] = host
		}
		if cfg.Port > 0 && cfg.Port <= 65535 {
			args["port"] = cfg.Port
		}
	default:
		return "", "", nil, fmt.Errorf("unsupported JavaScript debug mode: %s", cfg.Mode)
	}

	if len(skipFiles) > 0 {
		args["skipFiles"] = skipFiles
	}
	return adapterID, requestType, args, nil
}

// StartJSDebug initializes and starts a JavaScript DAP session on an existing client.
func (f *Folder) StartJSDebug(ctx context.Context, client *godebug.Client, cfg JSDebugLaunchConfig, breakpoints godebug.Breakpoints) error {
	if client == nil {
		return errors.New("nil DAP client")
	}
	adapterID, requestType, args, err := f.BuildJSDebugSessionArgs(cfg)
	if err != nil {
		return err
	}
	if requestType == "attach" {
		return client.AttachDAP(ctx, adapterID, args, breakpoints)
	}
	return client.LaunchDAP(ctx, adapterID, args, breakpoints)
}

// DialJSDebugAdapter connects over TCP to a JavaScript DAP adapter for a trusted project.
func (f *Folder) DialJSDebugAdapter(ctx context.Context, host string, port int) (*godebug.Client, error) {
	if err := f.RequireTrust(); err != nil {
		return nil, err
	}
	host = strings.TrimSpace(host)
	if host == "" {
		host = "127.0.0.1"
	}
	if port <= 0 || port > 65535 {
		return nil, fmt.Errorf("invalid debug adapter port: %d", port)
	}
	return godebug.ConnectRemote(ctx, net.JoinHostPort(host, strconv.Itoa(port)))
}

// StartJSDebugStdioAdapter launches a trusted stdio DAP adapter binary with explicit argv
// and wraps its stdin/stdout as a DAP client connection.
func (f *Folder) StartJSDebugStdioAdapter(ctx context.Context, binary string, args []string) (*godebug.Client, error) {
	if err := f.RequireTrust(); err != nil {
		return nil, err
	}
	binary = strings.TrimSpace(binary)
	if binary == "" || strings.ContainsRune(binary, 0) {
		return nil, fs.ErrInvalid
	}
	for _, arg := range args {
		if strings.ContainsRune(arg, 0) {
			return nil, fs.ErrInvalid
		}
	}
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Dir = f.Path
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return nil, err
	}
	conn := &stdioConn{
		reader: stdout,
		writer: stdin,
		closeFn: func() error {
			err1 := stdin.Close()
			err2 := stdout.Close()
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
			_ = cmd.Wait()
			return errors.Join(err1, err2)
		},
	}
	return godebug.NewWithConn(ctx, conn, true), nil
}

type stdioConn struct {
	reader  io.ReadCloser
	writer  io.WriteCloser
	closeFn func() error
	once    sync.Once
}

func (c *stdioConn) Read(p []byte) (int, error)  { return c.reader.Read(p) }
func (c *stdioConn) Write(p []byte) (int, error) { return c.writer.Write(p) }
func (c *stdioConn) Close() error {
	var err error
	c.once.Do(func() {
		if c.closeFn != nil {
			err = c.closeFn()
		}
	})
	return err
}
func (c *stdioConn) LocalAddr() net.Addr                { return stdioAddr("local") }
func (c *stdioConn) RemoteAddr() net.Addr               { return stdioAddr("remote") }
func (c *stdioConn) SetDeadline(time.Time) error        { return nil }
func (c *stdioConn) SetReadDeadline(time.Time) error    { return nil }
func (c *stdioConn) SetWriteDeadline(time.Time) error   { return nil }

type stdioAddr string

func (a stdioAddr) Network() string { return "stdio" }
func (a stdioAddr) String() string  { return string(a) }
