package godebug

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-dap"
)

func TestPythonLaunchAndAttachArguments(t *testing.T) {
	launchArgs := PythonLaunchArguments(PythonLaunch{
		Program:     "/proj/app.py",
		Arguments:   []string{"--flag", "value"},
		Directory:   "/proj",
		Environment: []string{"FOO=bar"},
		Python:      "/proj/.venv/bin/python",
		JustMyCode:  false,
		SubProcess:  true,
		Gevent:      true,
		StopOnEntry: false,
	})
	if launchArgs["program"] != "/proj/app.py" {
		t.Fatalf("program = %v", launchArgs["program"])
	}
	if _, hasModule := launchArgs["module"]; hasModule {
		t.Fatalf("unexpected module key in script launch: %v", launchArgs)
	}
	if launchArgs["justMyCode"] != false || launchArgs["subProcess"] != true || launchArgs["gevent"] != true {
		t.Fatalf("unexpected debugger flags: justMyCode=%v subProcess=%v gevent=%v",
			launchArgs["justMyCode"], launchArgs["subProcess"], launchArgs["gevent"])
	}
	if launchArgs["console"] != "internalConsole" || launchArgs["redirectOutput"] != true {
		t.Fatalf("unexpected console/redirectOutput: %v", launchArgs)
	}

	modArgs := PythonLaunchArguments(PythonLaunch{
		Module:     "pytest",
		Arguments:  []string{"-v", "tests/test_math.py"},
		Directory:  "/proj",
		Python:     "/proj/.venv/bin/python",
		JustMyCode: true,
		SubProcess: false,
		Gevent:     false,
	})
	if modArgs["module"] != "pytest" {
		t.Fatalf("module = %v", modArgs["module"])
	}
	if _, hasProgram := modArgs["program"]; hasProgram {
		t.Fatalf("unexpected program key in module launch: %v", modArgs)
	}
	if modArgs["justMyCode"] != true || modArgs["subProcess"] != false || modArgs["gevent"] != false {
		t.Fatalf("unexpected module debugger flags: %+v", modArgs)
	}

	attachArgs := PythonAttachArguments(PythonAttach{
		Host:       "127.0.0.1",
		Port:       5678,
		LocalRoot:  "/local/proj",
		RemoteRoot: "/remote/proj",
		JustMyCode: false,
		SubProcess: true,
		Gevent:     true,
	})
	if attachArgs["justMyCode"] != false || attachArgs["subProcess"] != true || attachArgs["gevent"] != true {
		t.Fatalf("unexpected attach flags: %+v", attachArgs)
	}
	mappings, ok := attachArgs["pathMappings"].([]map[string]string)
	if !ok || len(mappings) != 1 || mappings[0]["localRoot"] != "/local/proj" || mappings[0]["remoteRoot"] != "/remote/proj" {
		t.Fatalf("unexpected pathMappings: %#v", attachArgs["pathMappings"])
	}
}

func TestPythonDebugServerListenAndTemplateFlags(t *testing.T) {
	djangoLaunch := PythonLaunchArguments(PythonLaunch{
		Program: "/proj/manage.py",
		Django:  true,
	})
	if djangoLaunch["django"] != true {
		t.Fatalf("expected django=true in launch args, got %+v", djangoLaunch)
	}
	flaskLaunch := PythonLaunchArguments(PythonLaunch{
		Module: "flask",
		Jinja:  true,
	})
	if flaskLaunch["jinja"] != true {
		t.Fatalf("expected jinja=true in launch args, got %+v", flaskLaunch)
	}
	listenArgs := PythonAttachArguments(PythonAttach{
		Host:       "0.0.0.0",
		Port:       5678,
		Listen:     true,
		LocalRoot:  "/local/app",
		RemoteRoot: "/app",
		Django:     true,
	})
	listenMap, ok := listenArgs["listen"].(map[string]any)
	if !ok || listenMap["host"] != "0.0.0.0" || listenMap["port"] != 5678 {
		t.Fatalf("expected listen map for Python Debug Server, got %+v", listenArgs)
	}
	if _, hasConnect := listenArgs["connect"]; hasConnect {
		t.Fatalf("listen mode should not include connect key: %+v", listenArgs)
	}
	if listenArgs["django"] != true {
		t.Fatalf("expected django=true in listen args, got %+v", listenArgs)
	}
}

func TestPythonDAPHandshakeBreakpointsSteppingAndSettings(t *testing.T) {
	clientConn, serverConn := net.Pipe()
	defer clientConn.Close()
	defer serverConn.Close()

	var (
		mu               sync.Mutex
		capturedLaunch   map[string]any
		capturedBPs      []dap.SourceBreakpoint
		capturedCommands []string
		gotDisconnect    bool
		disconnectTerm   bool
		gotReverseResp   bool
		serverErr        error
	)

	serverDone := make(chan struct{})
	go func() {
		defer close(serverDone)
		reader := bufio.NewReader(serverConn)
		var writeMu sync.Mutex
		seq := 0
		send := func(msg dap.Message) {
			writeMu.Lock()
			defer writeMu.Unlock()
			seq++
			switch m := msg.(type) {
			case dap.ResponseMessage:
				m.GetResponse().Seq = seq
				m.GetResponse().Type = "response"
			case dap.EventMessage:
				m.GetEvent().Seq = seq
				m.GetEvent().Type = "event"
			case dap.RequestMessage:
				m.GetRequest().Seq = seq
				m.GetRequest().Type = "request"
			}
			_ = dap.WriteProtocolMessage(serverConn, msg)
		}

		var pendingLaunchSeq int
		stepCount := 0
		for {
			msg, err := dap.ReadProtocolMessage(reader)
			if err != nil {
				return
			}
			switch req := msg.(type) {
			case dap.ResponseMessage:
				if req.GetResponse().Command == "startDebugging" && req.GetResponse().Success {
					mu.Lock()
					gotReverseResp = true
					mu.Unlock()
				}
			case *dap.InitializeRequest:
				send(&dap.InitializeResponse{
					Response: dap.Response{RequestSeq: req.Seq, Success: true, Command: "initialize"},
					Body: dap.Capabilities{
						SupportsConfigurationDoneRequest: true,
						SupportsConditionalBreakpoints:   true,
					},
				})
			case *dap.LaunchRequest:
				var args map[string]any
				if err := json.Unmarshal(req.Arguments, &args); err != nil {
					mu.Lock()
					serverErr = err
					mu.Unlock()
				}
				mu.Lock()
				capturedLaunch = args
				mu.Unlock()
				pendingLaunchSeq = req.Seq
				// Match real debugpy.adapter: emit InitializedEvent BEFORE responding to launch!
				send(&dap.InitializedEvent{Event: dap.Event{Event: "initialized"}})
			case *dap.SetBreakpointsRequest:
				mu.Lock()
				capturedBPs = slices.Clone(req.Arguments.Breakpoints)
				mu.Unlock()
				bps := make([]dap.Breakpoint, 0, len(req.Arguments.Breakpoints))
				for _, bp := range req.Arguments.Breakpoints {
					bps = append(bps, dap.Breakpoint{Verified: true, Line: bp.Line})
				}
				send(&dap.SetBreakpointsResponse{
					Response: dap.Response{RequestSeq: req.Seq, Success: true, Command: "setBreakpoints"},
					Body:     dap.SetBreakpointsResponseBody{Breakpoints: bps},
				})
			case *dap.ConfigurationDoneRequest:
				send(&dap.ConfigurationDoneResponse{
					Response: dap.Response{RequestSeq: req.Seq, Success: true, Command: "configurationDone"},
				})
				if pendingLaunchSeq != 0 {
					send(&dap.LaunchResponse{
						Response: dap.Response{RequestSeq: pendingLaunchSeq, Success: true, Command: "launch"},
					})
					pendingLaunchSeq = 0
				}
				// Send a reverse startDebugging request (as debugpy does when subProcess=true)
				send(&dap.StartDebuggingRequest{
					Request: dap.Request{Command: "startDebugging"},
				})
				// Emit initial breakpoint stop event
				send(&dap.StoppedEvent{
					Event: dap.Event{Event: "stopped"},
					Body:  dap.StoppedEventBody{Reason: "breakpoint", ThreadId: 1, AllThreadsStopped: true},
				})
			case *dap.ThreadsRequest:
				send(&dap.ThreadsResponse{
					Response: dap.Response{RequestSeq: req.Seq, Success: true, Command: "threads"},
					Body:     dap.ThreadsResponseBody{Threads: []dap.Thread{{Id: 1, Name: "MainThread"}}},
				})
			case *dap.StackTraceRequest:
				line := 4 + stepCount
				send(&dap.StackTraceResponse{
					Response: dap.Response{RequestSeq: req.Seq, Success: true, Command: "stackTrace"},
					Body: dap.StackTraceResponseBody{
						StackFrames: []dap.StackFrame{{
							Id:     10 + stepCount,
							Name:   "test_compute",
							Line:   line,
							Column: 1,
							Source: &dap.Source{Name: "test_math.py", Path: "/proj/test_math.py"},
						}},
					},
				})
			case *dap.ScopesRequest:
				send(&dap.ScopesResponse{
					Response: dap.Response{RequestSeq: req.Seq, Success: true, Command: "scopes"},
					Body: dap.ScopesResponseBody{
						Scopes: []dap.Scope{{Name: "Locals", VariablesReference: 100}},
					},
				})
			case *dap.VariablesRequest:
				if req.Arguments.VariablesReference == 100 {
					val := "40"
					if stepCount > 0 {
						val = "42"
					}
					send(&dap.VariablesResponse{
						Response: dap.Response{RequestSeq: req.Seq, Success: true, Command: "variables"},
						Body: dap.VariablesResponseBody{
							Variables: []dap.Variable{
								{Name: "total", Value: val, Type: "int"},
								{Name: "items", Value: "[1, 2]", Type: "list", VariablesReference: 200},
							},
						},
					})
				} else {
					send(&dap.VariablesResponse{
						Response: dap.Response{RequestSeq: req.Seq, Success: true, Command: "variables"},
						Body: dap.VariablesResponseBody{
							Variables: []dap.Variable{
								{Name: "0", Value: "1", Type: "int"},
								{Name: "1", Value: "2", Type: "int"},
							},
						},
					})
				}
			case *dap.EvaluateRequest:
				send(&dap.EvaluateResponse{
					Response: dap.Response{RequestSeq: req.Seq, Success: true, Command: "evaluate"},
					Body:     dap.EvaluateResponseBody{Result: "42", Type: "int"},
				})
			case *dap.NextRequest:
				mu.Lock()
				capturedCommands = append(capturedCommands, "next")
				mu.Unlock()
				stepCount++
				send(&dap.NextResponse{Response: dap.Response{RequestSeq: req.Seq, Success: true, Command: "next"}})
				send(&dap.StoppedEvent{
					Event: dap.Event{Event: "stopped"},
					Body:  dap.StoppedEventBody{Reason: "step", ThreadId: 1, AllThreadsStopped: true},
				})
			case *dap.ContinueRequest:
				mu.Lock()
				capturedCommands = append(capturedCommands, "continue")
				mu.Unlock()
				send(&dap.ContinueResponse{Response: dap.Response{RequestSeq: req.Seq, Success: true, Command: "continue"}})
				send(&dap.ExitedEvent{Event: dap.Event{Event: "exited"}, Body: dap.ExitedEventBody{ExitCode: 0}})
			case *dap.DisconnectRequest:
				mu.Lock()
				gotDisconnect = true
				if req.Arguments != nil {
					disconnectTerm = req.Arguments.TerminateDebuggee
				}
				mu.Unlock()
				send(&dap.DisconnectResponse{Response: dap.Response{RequestSeq: req.Seq, Success: true, Command: "disconnect"}})
				return
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client := NewStdio(ctx, clientConn, clientConn, nil)
	bpLine := SourceLine{Path: "/proj/test_math.py", Line: 3}
	initialBPs := Breakpoints{
		Revision:   1,
		Files:      map[string][]int{"/proj/test_math.py": {3}},
		Conditions: map[SourceLine]string{bpLine: "total > 10"},
	}
	err := client.LaunchPython(ctx, PythonLaunch{
		Module:      "unittest",
		Arguments:   []string{"-v", "test_math.py"},
		Directory:   "/proj",
		Python:      "/proj/.venv/bin/python",
		JustMyCode:  false,
		SubProcess:  true,
		Gevent:      true,
		Breakpoints: initialBPs,
	})
	if err != nil {
		t.Fatalf("LaunchPython failed: %v", err)
	}

	// Wait for StoppedEvent (skipping InitializedEvent)
	var stopped *dap.StoppedEvent
	for stopped == nil {
		ev := <-client.Events()
		if _, ok := ev.(*dap.InitializedEvent); ok {
			continue
		}
		var ok bool
		stopped, ok = ev.(*dap.StoppedEvent)
		if !ok || stopped.Body.Reason != "breakpoint" {
			t.Fatalf("expected breakpoint StoppedEvent, got %#v", ev)
		}
	}

	frames, err := client.Frames(ctx, stopped.Body.ThreadId)
	if err != nil || len(frames) != 1 || frames[0].Line != 4 {
		t.Fatalf("Frames = %+v, err=%v", frames, err)
	}
	vars, err := client.Variables(ctx, frames[0].Id)
	if err != nil || len(vars) != 2 || vars[0].Value != "40" {
		t.Fatalf("Variables = %+v, err=%v", vars, err)
	}
	children, err := client.Children(ctx, vars[1].VariablesReference)
	if err != nil || len(children) != 2 || children[1].Value != "2" {
		t.Fatalf("Children = %+v, err=%v", children, err)
	}
	evalRes, err := client.Evaluate(ctx, frames[0].Id, "total + 2", "watch")
	if err != nil || evalRes.Result != "42" {
		t.Fatalf("Evaluate = %+v, err=%v", evalRes, err)
	}

	// Step Over
	if err := client.Execute(ctx, Execution{Method: "next", Thread: 1}, initialBPs); err != nil {
		t.Fatalf("Execute next failed: %v", err)
	}
	ev := <-client.Events()
	if s2, ok := ev.(*dap.StoppedEvent); !ok || s2.Body.Reason != "step" {
		t.Fatalf("expected step StoppedEvent, got %#v", ev)
	}
	frames2, _ := client.Frames(ctx, 1)
	vars2, _ := client.Variables(ctx, frames2[0].Id)
	if len(vars2) == 0 || vars2[0].Value != "42" {
		t.Fatalf("expected updated local total=42 after step, got %+v", vars2)
	}

	// Continue to exit
	if err := client.Execute(ctx, Execution{Method: "continue", Thread: 1}, initialBPs); err != nil {
		t.Fatalf("Execute continue failed: %v", err)
	}
	ev = <-client.Events()
	if ex, ok := ev.(*dap.ExitedEvent); !ok || ex.Body.ExitCode != 0 {
		t.Fatalf("expected ExitedEvent(0), got %#v", ev)
	}

	client.Close()
	<-serverDone

	mu.Lock()
	defer mu.Unlock()
	if serverErr != nil {
		t.Fatalf("server error: %v", serverErr)
	}
	if capturedLaunch["justMyCode"] != false || capturedLaunch["subProcess"] != true || capturedLaunch["gevent"] != true {
		t.Fatalf("launch did not forward settings: %+v", capturedLaunch)
	}
	if len(capturedBPs) != 1 || capturedBPs[0].Line != 4 || capturedBPs[0].Condition != "total > 10" {
		t.Fatalf("expected conditional breakpoint at line 4 with condition 'total > 10', got %+v", capturedBPs)
	}
	if !slices.Equal(capturedCommands, []string{"next", "continue"}) {
		t.Fatalf("capturedCommands = %v", capturedCommands)
	}
	if !gotDisconnect || !disconnectTerm {
		t.Fatalf("expected disconnect(terminateDebuggee=true), got disconnect=%v term=%v", gotDisconnect, disconnectTerm)
	}
	if !gotReverseResp {
		t.Fatal("expected client to reply cleanly to reverse startDebugging request")
	}
}

func TestDebugpyMissingDetection(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not installed")
	}
	// Run a hermetic python3 one-liner simulating missing debugpy stderr and immediate exit 1
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, py, "-c", "import sys; sys.stderr.write(\"No module named 'debugpy'\\n\"); sys.exit(1)")
	client, err := StartProcess(ctx, cmd, 500*time.Millisecond)
	if err != nil {
		t.Fatalf("StartProcess failed: %v", err)
	}
	defer client.Close()
	launchErr := client.LaunchPython(ctx, PythonLaunch{
		Program: "app.py",
		Python:  py,
	})
	var missingErr *DebugpyNotInstalledError
	if !errors.As(launchErr, &missingErr) {
		t.Fatalf("expected DebugpyNotInstalledError, got %T: %v (stderr=%q)", launchErr, launchErr, client.Stderr())
	}
	if missingErr.Interpreter != py || !strings.Contains(missingErr.Error(), "debugpy") {
		t.Fatalf("unexpected missingErr: %+v", missingErr)
	}
}
