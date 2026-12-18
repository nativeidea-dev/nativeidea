package workspace

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/go-dap"

	"github.com/nativeidea-dev/nativeidea/internal/godebug"
)

type mockJSDAPServer struct {
	mu              sync.Mutex
	initializeArgs  dap.InitializeRequestArguments
	launchArgs      map[string]any
	attachArgs      map[string]any
	lastCommand     string
	configuredDone  bool
	evalExpressions []string
}

func (m *mockJSDAPServer) serve(conn net.Conn) {
	defer conn.Close()
	reader := bufio.NewReader(conn)
	seq := 0
	write := func(msg dap.Message) {
		seq++
		switch v := msg.(type) {
		case dap.ResponseMessage:
			v.GetResponse().Seq = seq
			v.GetResponse().Type = "response"
		case dap.EventMessage:
			v.GetEvent().Seq = seq
			v.GetEvent().Type = "event"
		}
		_ = dap.WriteProtocolMessage(conn, msg)
	}
	for {
		msg, err := dap.ReadProtocolMessage(reader)
		if err != nil {
			return
		}
		switch req := msg.(type) {
		case *dap.InitializeRequest:
			m.mu.Lock()
			m.initializeArgs = req.Arguments
			m.mu.Unlock()
			write(&dap.InitializeResponse{Response: dap.Response{RequestSeq: req.Seq, Success: true, Command: req.Command}})
		case *dap.LaunchRequest:
			var parsed map[string]any
			_ = json.Unmarshal(req.Arguments, &parsed)
			m.mu.Lock()
			m.lastCommand = "launch"
			m.launchArgs = parsed
			m.mu.Unlock()
			write(&dap.LaunchResponse{Response: dap.Response{RequestSeq: req.Seq, Success: true, Command: req.Command}})
		case *dap.AttachRequest:
			var parsed map[string]any
			_ = json.Unmarshal(req.Arguments, &parsed)
			m.mu.Lock()
			m.lastCommand = "attach"
			m.attachArgs = parsed
			m.mu.Unlock()
			write(&dap.AttachResponse{Response: dap.Response{RequestSeq: req.Seq, Success: true, Command: req.Command}})
		case *dap.SetBreakpointsRequest:
			bps := make([]dap.Breakpoint, len(req.Arguments.Breakpoints))
			for i, bp := range req.Arguments.Breakpoints {
				bps[i] = dap.Breakpoint{Verified: true, Line: bp.Line}
			}
			write(&dap.SetBreakpointsResponse{
				Response: dap.Response{RequestSeq: req.Seq, Success: true, Command: req.Command},
				Body:     dap.SetBreakpointsResponseBody{Breakpoints: bps},
			})
		case *dap.ConfigurationDoneRequest:
			m.mu.Lock()
			m.configuredDone = true
			m.mu.Unlock()
			write(&dap.ConfigurationDoneResponse{Response: dap.Response{RequestSeq: req.Seq, Success: true, Command: req.Command}})
		case *dap.EvaluateRequest:
			m.mu.Lock()
			m.evalExpressions = append(m.evalExpressions, req.Arguments.Expression)
			m.mu.Unlock()
			write(&dap.EvaluateResponse{
				Response: dap.Response{RequestSeq: req.Seq, Success: true, Command: req.Command},
				Body:     dap.EvaluateResponseBody{Result: "42", Type: "number"},
			})
		case *dap.DisconnectRequest:
			write(&dap.DisconnectResponse{Response: dap.Response{RequestSeq: req.Seq, Success: true, Command: req.Command}})
			return
		}
	}
}

func TestBuildJSSkipFiles(t *testing.T) {
	enabled := BuildJSSkipFiles(true, []string{"**/dist/**", "**/node_modules/**", "  "})
	wantEnabled := []string{"<node_internals>/**", "**/node_modules/**", "**/dist/**"}
	if !slices.Equal(enabled, wantEnabled) {
		t.Fatalf("BuildJSSkipFiles(true) = %v, want %v", enabled, wantEnabled)
	}

	disabled := BuildJSSkipFiles(false, nil)
	if len(disabled) != 0 {
		t.Fatalf("BuildJSSkipFiles(false, nil) = %v, want empty", disabled)
	}

	disabledCustom := BuildJSSkipFiles(false, []string{"**/vendor/**"})
	if !slices.Equal(disabledCustom, []string{"**/vendor/**"}) {
		t.Fatalf("BuildJSSkipFiles(false, custom) = %v", disabledCustom)
	}
}

func TestJSDebugRequiresTrust(t *testing.T) {
	dir := t.TempDir()
	folder, err := OpenFolder(dir)
	if err != nil {
		t.Fatal(err)
	}
	folder.SetRestricted(true)
	if _, _, _, err := folder.BuildJSDebugSessionArgs(JSDebugLaunchConfig{
		Mode:    JSDebugModeLaunch,
		Program: "index.js",
	}); !errors.Is(err, ErrRestricted) {
		t.Fatalf("untrusted BuildJSDebugSessionArgs = %v, want ErrRestricted", err)
	}
	if _, err := folder.DialJSDebugAdapter(context.Background(), "127.0.0.1", 9229); !errors.Is(err, ErrRestricted) {
		t.Fatalf("untrusted DialJSDebugAdapter = %v, want ErrRestricted", err)
	}
}

func TestJSDebugDAPSkipFilesLaunchAttachAndBrowser(t *testing.T) {
	dir := t.TempDir()
	folder, err := OpenFolder(dir)
	if err != nil {
		t.Fatal(err)
	}
	folder.SetRestricted(false)

	runCase := func(name string, cfg JSDebugLaunchConfig, wantAdapter, wantCmd string, wantSkipFiles []string) {
		t.Helper()
		t.Run(name, func(t *testing.T) {
			server := &mockJSDAPServer{}
			clientConn, serverConn := net.Pipe()
			go server.serve(serverConn)

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			client := godebug.NewWithConn(ctx, clientConn, true)
			defer client.Close()

			if err := folder.StartJSDebug(ctx, client, cfg, godebug.Breakpoints{}); err != nil {
				t.Fatalf("StartJSDebug(%s): %v", name, err)
			}

			server.mu.Lock()
			defer server.mu.Unlock()
			if server.initializeArgs.AdapterID != wantAdapter {
				t.Fatalf("AdapterID = %q, want %q", server.initializeArgs.AdapterID, wantAdapter)
			}
			if server.lastCommand != wantCmd {
				t.Fatalf("command = %q, want %q", server.lastCommand, wantCmd)
			}
			if !server.configuredDone {
				t.Fatal("configurationDone was not sent")
			}
			payload := server.launchArgs
			if wantCmd == "attach" {
				payload = server.attachArgs
			}
			rawSkip, present := payload["skipFiles"]
			if len(wantSkipFiles) == 0 {
				if present {
					t.Fatalf("skipFiles present (%v) when SkipLibraryCode=false", rawSkip)
				}
				return
			}
			if !present {
				t.Fatalf("skipFiles missing from payload %v", payload)
			}
			items, ok := rawSkip.([]any)
			if !ok {
				t.Fatalf("skipFiles has unexpected type %T", rawSkip)
			}
			var got []string
			for _, item := range items {
				got = append(got, item.(string))
			}
			if !slices.Equal(got, wantSkipFiles) {
				t.Fatalf("skipFiles = %v, want %v", got, wantSkipFiles)
			}
		})
	}

	runCase("node-launch-skip-enabled", JSDebugLaunchConfig{
		Mode:            JSDebugModeLaunch,
		Program:         "src/index.js",
		SkipLibraryCode: true,
		SkipFiles:       []string{"**/generated/**"},
	}, JSDebugAdapterNode, "launch", []string{"<node_internals>/**", "**/node_modules/**", "**/generated/**"})

	runCase("node-launch-skip-disabled", JSDebugLaunchConfig{
		Mode:            JSDebugModeLaunch,
		Program:         "src/index.js",
		SkipLibraryCode: false,
	}, JSDebugAdapterNode, "launch", nil)

	runCase("node-attach-skip-enabled", JSDebugLaunchConfig{
		Mode:            JSDebugModeAttach,
		Host:            "127.0.0.1",
		Port:            9229,
		SkipLibraryCode: true,
	}, JSDebugAdapterNode, "attach", []string{"<node_internals>/**", "**/node_modules/**"})

	runCase("node-attach-skip-disabled", JSDebugLaunchConfig{
		Mode:            JSDebugModeAttach,
		Host:            "127.0.0.1",
		Port:            9229,
		SkipLibraryCode: false,
	}, JSDebugAdapterNode, "attach", nil)

	runCase("browser-launch-skip-enabled", JSDebugLaunchConfig{
		Mode:            JSDebugModeBrowser,
		URL:             "http://localhost:3000",
		SkipLibraryCode: true,
	}, JSDebugAdapterChrome, "launch", []string{"<node_internals>/**", "**/node_modules/**"})

	runCase("browser-launch-skip-disabled", JSDebugLaunchConfig{
		Mode:            JSDebugModeBrowser,
		URL:             "http://localhost:3000",
		SkipLibraryCode: false,
	}, JSDebugAdapterChrome, "launch", nil)
}
