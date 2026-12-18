package dap

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	godap "github.com/google/go-dap"

	"github.com/nativeidea-dev/nativeidea/internal/filetypes"
	"github.com/nativeidea-dev/nativeidea/internal/toolchain"
)

func TestMain(m *testing.M) {
	if os.Getenv("GO_WANT_MOCK_DAP_STDIO") == "1" {
		runMockDAPConn(os.Stdin, os.Stdout, true)
		os.Exit(0)
	}
	if addr := os.Getenv("GO_WANT_MOCK_DAP_TCP"); addr != "" {
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			_, _ = fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		conn, err := ln.Accept()
		_ = ln.Close()
		if err != nil {
			_, _ = fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		runMockDAPConn(conn, conn, false)
		_ = conn.Close()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func runMockDAPConn(r io.Reader, w io.Writer, asyncHandshake bool) {
	br := bufio.NewReader(r)
	var mu sync.Mutex
	seq := 0
	send := func(msg godap.Message) {
		mu.Lock()
		defer mu.Unlock()
		seq++
		switch m := msg.(type) {
		case godap.ResponseMessage:
			m.GetResponse().Seq = seq
			m.GetResponse().Type = "response"
		case godap.EventMessage:
			m.GetEvent().Seq = seq
			m.GetEvent().Type = "event"
		}
		_ = godap.WriteProtocolMessage(w, msg)
	}

	var pendingLaunchSeq int
	var pendingLaunchCmd string
	var stoppedSource string
	stoppedLine := 10
	stepCount := 0

	for {
		msg, err := godap.ReadProtocolMessage(br)
		if err != nil {
			return
		}
		req, ok := msg.(godap.RequestMessage)
		if !ok {
			continue
		}
		base := req.GetRequest()
		switch m := req.(type) {
		case *godap.InitializeRequest:
			send(&godap.InitializeResponse{
				Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command},
				Body: godap.Capabilities{
					SupportsConfigurationDoneRequest: true,
					SupportsConditionalBreakpoints:   true,
					SupportsEvaluateForHovers:        true,
					SupportsTerminateRequest:         true,
				},
			})
		case *godap.LaunchRequest:
			if asyncHandshake {
				pendingLaunchSeq = base.Seq
				pendingLaunchCmd = base.Command
				send(&godap.InitializedEvent{Event: godap.Event{Event: "initialized"}})
			} else {
				send(&godap.LaunchResponse{Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command}})
				send(&godap.InitializedEvent{Event: godap.Event{Event: "initialized"}})
			}
		case *godap.AttachRequest:
			if asyncHandshake {
				pendingLaunchSeq = base.Seq
				pendingLaunchCmd = base.Command
				send(&godap.InitializedEvent{Event: godap.Event{Event: "initialized"}})
			} else {
				send(&godap.AttachResponse{Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command}})
				send(&godap.InitializedEvent{Event: godap.Event{Event: "initialized"}})
			}
		case *godap.SetBreakpointsRequest:
			if stoppedSource == "" && m.Arguments.Source.Path != "" {
				stoppedSource = m.Arguments.Source.Path
			}
			bps := make([]godap.Breakpoint, len(m.Arguments.Breakpoints))
			for i, bp := range m.Arguments.Breakpoints {
				bps[i] = godap.Breakpoint{Verified: true, Line: bp.Line}
				if i == 0 && bp.Line > 0 {
					stoppedLine = bp.Line
				}
			}
			send(&godap.SetBreakpointsResponse{
				Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command},
				Body:     godap.SetBreakpointsResponseBody{Breakpoints: bps},
			})
		case *godap.ConfigurationDoneRequest:
			send(&godap.ConfigurationDoneResponse{Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command}})
			if pendingLaunchSeq != 0 {
				if pendingLaunchCmd == "attach" {
					send(&godap.AttachResponse{Response: godap.Response{RequestSeq: pendingLaunchSeq, Success: true, Command: pendingLaunchCmd}})
				} else {
					send(&godap.LaunchResponse{Response: godap.Response{RequestSeq: pendingLaunchSeq, Success: true, Command: pendingLaunchCmd}})
				}
				pendingLaunchSeq = 0
			}
			send(&godap.OutputEvent{
				Event: godap.Event{Event: "output"},
				Body:  godap.OutputEventBody{Category: "stdout", Output: "mock-dap started\n"},
			})
			send(&godap.StoppedEvent{
				Event: godap.Event{Event: "stopped"},
				Body:  godap.StoppedEventBody{Reason: "breakpoint", ThreadId: 1, AllThreadsStopped: true},
			})
		case *godap.ThreadsRequest:
			send(&godap.ThreadsResponse{
				Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command},
				Body:     godap.ThreadsResponseBody{Threads: []godap.Thread{{Id: 1, Name: "main"}}},
			})
		case *godap.StackTraceRequest:
			send(&godap.StackTraceResponse{
				Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command},
				Body: godap.StackTraceResponseBody{
					StackFrames: []godap.StackFrame{{
						Id:     101,
						Name:   "main",
						Line:   stoppedLine + stepCount,
						Column: 1,
						Source: &godap.Source{Path: stoppedSource},
					}},
					TotalFrames: 1,
				},
			})
		case *godap.ScopesRequest:
			send(&godap.ScopesResponse{
				Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command},
				Body:     godap.ScopesResponseBody{Scopes: []godap.Scope{{Name: "Locals", VariablesReference: 201}}},
			})
		case *godap.VariablesRequest:
			var vars []godap.Variable
			if m.Arguments.VariablesReference == 201 {
				vars = []godap.Variable{
					{Name: "count", Value: fmt.Sprintf("%d", 42+stepCount), Type: "int"},
					{Name: "user", Value: "{name: ada}", Type: "User", VariablesReference: 202},
				}
			} else if m.Arguments.VariablesReference == 202 {
				vars = []godap.Variable{{Name: "name", Value: `"ada"`, Type: "string"}}
			}
			send(&godap.VariablesResponse{
				Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command},
				Body:     godap.VariablesResponseBody{Variables: vars},
			})
		case *godap.EvaluateRequest:
			send(&godap.EvaluateResponse{
				Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command},
				Body:     godap.EvaluateResponseBody{Result: "eval:" + m.Arguments.Expression, Type: "string"},
			})
		case *godap.NextRequest:
			stepCount++
			send(&godap.NextResponse{Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command}})
			send(&godap.StoppedEvent{
				Event: godap.Event{Event: "stopped"},
				Body:  godap.StoppedEventBody{Reason: "step", ThreadId: 1, AllThreadsStopped: true},
			})
		case *godap.StepInRequest:
			stepCount++
			send(&godap.StepInResponse{Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command}})
			send(&godap.StoppedEvent{
				Event: godap.Event{Event: "stopped"},
				Body:  godap.StoppedEventBody{Reason: "step", ThreadId: 1, AllThreadsStopped: true},
			})
		case *godap.StepOutRequest:
			stepCount++
			send(&godap.StepOutResponse{Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command}})
			send(&godap.StoppedEvent{
				Event: godap.Event{Event: "stopped"},
				Body:  godap.StoppedEventBody{Reason: "step", ThreadId: 1, AllThreadsStopped: true},
			})
		case *godap.ContinueRequest:
			send(&godap.ContinueResponse{
				Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command},
				Body:     godap.ContinueResponseBody{AllThreadsContinued: true},
			})
		case *godap.PauseRequest:
			send(&godap.PauseResponse{Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command}})
			send(&godap.StoppedEvent{
				Event: godap.Event{Event: "stopped"},
				Body:  godap.StoppedEventBody{Reason: "pause", ThreadId: 1, AllThreadsStopped: true},
			})
		case *godap.TerminateRequest:
			send(&godap.TerminateResponse{Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command}})
		case *godap.DisconnectRequest:
			send(&godap.DisconnectResponse{Response: godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command}})
			return
		default:
			send(&godap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command})
		}
	}
}

func TestDefaultRegistryIntegrity(t *testing.T) {
	reg := DefaultRegistry()
	specs := reg.Specs()
	if len(specs) != 12 {
		t.Fatalf("DefaultRegistry has %d adapters, want 12", len(specs))
	}

	validLangs := make(map[string]bool)
	for _, lang := range filetypes.Languages() {
		validLangs[lang.ID] = true
	}

	wantIDs := []string{
		"dlv", "debugpy", "js-debug", "rust-codelldb", "cpp-codelldb", "zig-codelldb",
		"java-debug", "netcoredbg", "php-debug", "rdbg", "dart-debug", "swift-lldb",
	}
	seenIDs := make(map[string]bool, len(specs))
	for _, spec := range specs {
		if seenIDs[spec.ID] {
			t.Errorf("duplicate adapter ID %q", spec.ID)
		}
		seenIDs[spec.ID] = true
		if err := spec.Validate(); err != nil {
			t.Errorf("adapter %q failed Validate: %v", spec.ID, err)
		}
		if spec.SettingsPageID == "" {
			t.Errorf("adapter %q missing SettingsPageID", spec.ID)
		}
		for _, lang := range spec.Languages {
			if !validLangs[lang] {
				t.Errorf("adapter %q references unknown filetype language %q", spec.ID, lang)
			}
		}
		for _, toolID := range spec.AllToolIDs() {
			if _, ok := toolchain.LookupSpec(toolID); !ok {
				t.Errorf("adapter %q references unknown toolchain ToolSpec %q", spec.ID, toolID)
			}
		}
		got, ok := reg.ByID(spec.ID)
		if !ok || got.ID != spec.ID {
			t.Errorf("ByID(%q) lookup failed", spec.ID)
		}
	}

	for _, id := range wantIDs {
		if !seenIDs[id] {
			t.Errorf("missing required built-in adapter %q", id)
		}
	}

	langExpectations := map[string]string{
		"go":              "dlv",
		"python":          "debugpy",
		"javascript":      "js-debug",
		"typescript":      "js-debug",
		"rust":            "rust-codelldb",
		"c":               "cpp-codelldb",
		"cpp":             "cpp-codelldb",
		"objective-c":     "cpp-codelldb",
		"zig":             "zig-codelldb",
		"java":            "java-debug",
		"kotlin":          "java-debug",
		"csharp":          "netcoredbg",
		"fsharp":          "netcoredbg",
		"php":             "php-debug",
		"ruby":            "rdbg",
		"dart":            "dart-debug",
		"swift":           "swift-lldb",
	}
	for lang, wantAdapter := range langExpectations {
		spec, ok := reg.ForLanguage(lang)
		if !ok || spec.ID != wantAdapter {
			t.Errorf("ForLanguage(%q) = (%q, %v), want %q", lang, spec.ID, ok, wantAdapter)
		}
	}
}

func TestAll12AdapterLaunchAndAttachArgs(t *testing.T) {
	reg := DefaultRegistry()

	// 1. Go (Delve)
	dlv, _ := reg.ByID("dlv")
	aid, req, args, err := dlv.BuildArgs(LaunchOptions{
		Program: "/tmp/app", Directory: "/proj", Arguments: []string{"--port", "8080"},
		Environment: []string{"ENV=dev"}, LocalRoot: "/local", RemoteRoot: "/remote",
	})
	if err != nil || aid != "go" || req != "launch" || args["mode"] != "exec" || args["program"] != "/tmp/app" {
		t.Fatalf("dlv launch = (%q,%q,%#v,%v)", aid, req, args, err)
	}
	aid, req, args, err = dlv.BuildArgs(LaunchOptions{Mode: "attach", Host: "127.0.0.1", Port: 2345, LocalRoot: "/local", RemoteRoot: "/remote"})
	if err != nil || aid != "go" || req != "attach" || args["port"] != 2345 {
		t.Fatalf("dlv attach = (%q,%q,%#v,%v)", aid, req, args, err)
	}

	// 2. Python (debugpy)
	py, _ := reg.ByID("debugpy")
	aid, req, args, err = py.BuildArgs(LaunchOptions{
		Program: "/proj/app.py", Directory: "/proj", RuntimeExecutable: "/venv/bin/python",
		JustMyCode: false, SubProcess: true, Gevent: true,
	})
	if err != nil || aid != "python" || req != "launch" ||
		args["justMyCode"] != false || args["subProcess"] != true || args["gevent"] != true {
		t.Fatalf("debugpy launch = (%q,%q,%#v,%v)", aid, req, args, err)
	}

	// 3. JS/TS (js-debug)
	js, _ := reg.ByID("js-debug")
	if !js.Capabilities.SupportsLiveWatches {
		t.Fatal("js-debug must advertise SupportsLiveWatches")
	}
	aid, req, args, err = js.BuildArgs(LaunchOptions{
		Program: "/proj/index.js", Directory: "/proj", SkipLibraryCode: true, SkipFiles: []string{"**/vendor/**"},
	})
	if err != nil || aid != "pwa-node" || req != "launch" {
		t.Fatalf("js-debug launch = (%q,%q,%#v,%v)", aid, req, args, err)
	}
	skip, _ := args["skipFiles"].([]string)
	if !slices.Contains(skip, "<node_internals>/**") || !slices.Contains(skip, "**/vendor/**") {
		t.Fatalf("js-debug skipFiles = %#v", args["skipFiles"])
	}

	// 4. Rust (codelldb)
	rust, _ := reg.ByID("rust-codelldb")
	aid, req, args, err = rust.BuildArgs(LaunchOptions{
		Program: "/proj/target/debug/app", Directory: "/proj",
		Extra: map[string]any{"cargo": map[string]any{"args": []string{"build"}}},
	})
	if err != nil || aid != "lldb" || req != "launch" || args["program"] != "/proj/target/debug/app" {
		t.Fatalf("rust-codelldb launch = (%q,%q,%#v,%v)", aid, req, args, err)
	}

	// 5. C/C++/Obj-C (codelldb)
	cpp, _ := reg.ByID("cpp-codelldb")
	aid, req, args, err = cpp.BuildArgs(LaunchOptions{Program: "/proj/build/app", Directory: "/proj"})
	if err != nil || aid != "lldb" || req != "launch" || args["program"] != "/proj/build/app" {
		t.Fatalf("cpp-codelldb launch = (%q,%q,%#v,%v)", aid, req, args, err)
	}

	// 6. Zig (codelldb)
	zig, _ := reg.ByID("zig-codelldb")
	aid, req, args, err = zig.BuildArgs(LaunchOptions{Program: "/proj/zig-out/bin/app", Directory: "/proj"})
	if err != nil || aid != "lldb" || req != "launch" || args["program"] != "/proj/zig-out/bin/app" {
		t.Fatalf("zig-codelldb launch = (%q,%q,%#v,%v)", aid, req, args, err)
	}

	// 7. Java/Kotlin (java-debug)
	java, _ := reg.ByID("java-debug")
	aid, req, args, err = java.BuildArgs(LaunchOptions{
		MainClass: "com.example.Main", Classpath: []string{"/proj/build/classes/kotlin/main"},
		RuntimeExecutable: "/jdk/bin/java", Directory: "/proj",
	})
	if err != nil || aid != "java" || req != "launch" || args["mainClass"] != "com.example.Main" || args["javaExec"] != "/jdk/bin/java" {
		t.Fatalf("java-debug launch = (%q,%q,%#v,%v)", aid, req, args, err)
	}
	aid, req, args, err = java.BuildArgs(LaunchOptions{Mode: "attach", Host: "127.0.0.1", Port: 5005})
	if err != nil || aid != "java" || req != "attach" || args["port"] != 5005 {
		t.Fatalf("java-debug attach = (%q,%q,%#v,%v)", aid, req, args, err)
	}

	// 8. .NET (netcoredbg)
	dotnet, _ := reg.ByID("netcoredbg")
	aid, req, args, err = dotnet.BuildArgs(LaunchOptions{Program: "/proj/bin/Debug/App.dll", Directory: "/proj", JustMyCode: true})
	if err != nil || aid != "coreclr" || req != "launch" || args["justMyCode"] != true {
		t.Fatalf("netcoredbg launch = (%q,%q,%#v,%v)", aid, req, args, err)
	}

	// 9. PHP (php-debug / Xdebug)
	php, _ := reg.ByID("php-debug")
	aid, req, args, err = php.BuildArgs(LaunchOptions{
		Program: "/proj/index.php", Directory: "/proj", Port: 9005, StopOnEntry: true,
		MaxConnections: 5, RuntimeExecutable: "/usr/bin/php",
		PathMappings: map[string]string{"/var/www/html": "/proj"},
	})
	if err != nil || aid != "php" || req != "launch" || args["port"] != 9005 || args["stopOnEntry"] != true || args["maxConnections"] != 5 {
		t.Fatalf("php-debug launch = (%q,%q,%#v,%v)", aid, req, args, err)
	}

	// 10. Ruby (rdbg)
	ruby, _ := reg.ByID("rdbg")
	aid, req, args, err = ruby.BuildArgs(LaunchOptions{
		Program: "/proj/app.rb", Directory: "/proj", RuntimeExecutable: "/rbenv/ruby", UseBundler: true,
	})
	if err != nil || aid != "rdbg" || req != "launch" || args["script"] != "/proj/app.rb" || args["useBundler"] != true {
		t.Fatalf("rdbg launch = (%q,%q,%#v,%v)", aid, req, args, err)
	}

	// 11. Dart / Flutter (dart-debug)
	dart, _ := reg.ByID("dart-debug")
	aid, req, args, err = dart.BuildArgs(LaunchOptions{
		Program: "/proj/bin/main.dart", Directory: "/proj", DartSDKPath: "/sdk/dart", JustMyCode: true,
	})
	if err != nil || aid != "dart" || req != "launch" || args["dartSdkPath"] != "/sdk/dart" || args["debugSdkLibraries"] != false {
		t.Fatalf("dart-debug launch = (%q,%q,%#v,%v)", aid, req, args, err)
	}

	// 12. Swift (swift-lldb)
	swift, _ := reg.ByID("swift-lldb")
	aid, req, args, err = swift.BuildArgs(LaunchOptions{
		Program: "/proj/.build/debug/App", Directory: "/proj", ToolchainPath: "/Library/Developer/Toolchains/swift",
	})
	if err != nil || aid != "lldb-dap" || req != "launch" || args["toolchainPath"] != "/Library/Developer/Toolchains/swift" {
		t.Fatalf("swift-lldb launch = (%q,%q,%#v,%v)", aid, req, args, err)
	}

	// Verify all launch args marshal cleanly to JSON.
	if _, err := json.Marshal(args); err != nil {
		t.Fatalf("marshal launch args: %v", err)
	}
}

func exerciseDAPClientLifecycle(t *testing.T, client *Client, adapterID string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	bps := Breakpoints{
		Revision: 1,
		Files:    map[string][]int{"/proj/main.rs": {9}},
		Conditions: map[SourceLine]string{
			{Path: "/proj/main.rs", Line: 9}: "count > 10",
		},
	}
	if err := client.StartSession(ctx, adapterID, "launch", map[string]any{"program": "/proj/app"}, bps); err != nil {
		t.Fatalf("StartSession failed: %v", err)
	}
	ver := client.BreakpointVerification()
	if !ver.Verified[SourceLine{Path: "/proj/main.rs", Line: 9}] {
		t.Fatalf("expected verified breakpoint, got %+v", ver)
	}

	waitStopped := func(wantReason string) godap.StoppedEventBody {
		for {
			select {
			case <-ctx.Done():
				t.Fatalf("timed out waiting for StoppedEvent(%q)", wantReason)
			case ev, ok := <-client.Events():
				if !ok {
					t.Fatalf("event channel closed before StoppedEvent(%q)", wantReason)
				}
				if s, ok := ev.(*godap.StoppedEvent); ok {
					if wantReason == "" || s.Body.Reason == wantReason {
						return s.Body
					}
				}
			}
		}
	}

	stop := waitStopped("breakpoint")
	threads, err := client.Threads(ctx)
	if err != nil || len(threads) != 1 || threads[0].Id != stop.ThreadId {
		t.Fatalf("Threads = (%+v, %v)", threads, err)
	}
	frames, err := client.Frames(ctx, stop.ThreadId)
	if err != nil || len(frames) != 1 || frames[0].Line != 10 {
		t.Fatalf("Frames = (%+v, %v)", frames, err)
	}
	vars, err := client.Variables(ctx, frames[0].Id)
	if err != nil || len(vars) != 2 || vars[0].Name != "count" || vars[0].Value != "42" {
		t.Fatalf("Variables = (%+v, %v)", vars, err)
	}
	children, err := client.Children(ctx, vars[1].VariablesReference)
	if err != nil || len(children) != 1 || children[0].Name != "name" {
		t.Fatalf("Children = (%+v, %v)", children, err)
	}
	eval, err := client.Evaluate(ctx, frames[0].Id, "count + 1", "watch")
	if err != nil || eval.Result != "eval:count + 1" {
		t.Fatalf("Evaluate = (%+v, %v)", eval, err)
	}

	// Step over
	if err := client.Next(ctx, stop.ThreadId); err != nil {
		t.Fatalf("Next failed: %v", err)
	}
	waitStopped("step")
	frames, err = client.Frames(ctx, stop.ThreadId)
	if err != nil || frames[0].Line != 11 {
		t.Fatalf("Frames after Next = (%+v, %v)", frames, err)
	}

	// StepIn & StepOut
	if err := client.StepIn(ctx, stop.ThreadId); err != nil {
		t.Fatalf("StepIn failed: %v", err)
	}
	waitStopped("step")
	if err := client.StepOut(ctx, stop.ThreadId); err != nil {
		t.Fatalf("StepOut failed: %v", err)
	}
	waitStopped("step")

	// Execute (Run to Cursor + RestoreBreakpoints)
	cursor := &SourceLine{Path: "/proj/main.rs", Line: 15}
	if err := client.Execute(ctx, Execution{Method: "continue", Thread: stop.ThreadId, Cursor: cursor}, bps); err != nil {
		t.Fatalf("Execute(RunToCursor) failed: %v", err)
	}
	if err := client.RestoreBreakpoints(ctx); err != nil {
		t.Fatalf("RestoreBreakpoints failed: %v", err)
	}
	if err := client.Pause(ctx); err != nil {
		t.Fatalf("Pause failed: %v", err)
	}
	waitStopped("pause")

	if err := client.Terminate(ctx); err != nil {
		t.Fatalf("Terminate failed: %v", err)
	}
	client.Close()
	select {
	case <-client.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("client.Done() did not close after Close()")
	}
}

func TestGenericDAPClientOverLoopbackTCP(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		runMockDAPConn(conn, conn, false)
	}()

	owner, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	client, err := ConnectTCP(owner, ln.Addr().String())
	if err != nil {
		t.Fatalf("ConnectTCP: %v", err)
	}
	exerciseDAPClientLifecycle(t, client, "lldb")
}

func TestGenericDAPClientOverStdioSubprocess(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	owner, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(owner, exe)
	cmd.Env = append(os.Environ(), "GO_WANT_MOCK_DAP_STDIO=1")
	client, err := StartProcess(owner, cmd, 500*time.Millisecond)
	if err != nil {
		t.Fatalf("StartProcess: %v", err)
	}
	exerciseDAPClientLifecycle(t, client, "php")
}

func TestGenericDAPClientOverTCPSubprocess(t *testing.T) {
	// Reserve an ephemeral free loopback port.
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := probe.Addr().String()
	_ = probe.Close()

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	owner, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(owner, exe)
	cmd.Env = append(os.Environ(), "GO_WANT_MOCK_DAP_TCP="+addr)
	client, err := StartTCPProcess(owner, cmd, addr, 5*time.Second, 500*time.Millisecond)
	if err != nil {
		t.Fatalf("StartTCPProcess: %v", err)
	}
	exerciseDAPClientLifecycle(t, client, "pwa-node")
}

func TestMissingAdapterErrorFormatting(t *testing.T) {
	spec, _ := DefaultRegistry().ByID("rust-codelldb")
	err := &MissingAdapterError{Spec: spec, BinaryNames: []string{"codelldb", "lldb-dap"}}
	if !strings.Contains(err.Error(), "codelldb") || !strings.Contains(err.Error(), "lldb-dap") {
		t.Fatalf("unexpected error text: %q", err.Error())
	}
}
