//go:build delveprobe

package probe_test

import (
	"bufio"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/go-delve/delve/service"
	delvedap "github.com/go-delve/delve/service/dap"
	"github.com/go-delve/delve/service/debugger"
	"github.com/google/go-dap"
)

// Launch only the temporary program compiled by this test.
func TestLocalDelve(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	path := filepath.Join(root, "main.go")
	program := filepath.Join(root, "fixture")
	if runtime.GOOS == "windows" {
		program += ".exe"
	}
	must(t, os.WriteFile(path, []byte("package main\n\nfunc main() {\n\tvalue := 42\n\tprintln(value)\n}\n"), 0600))
	if out, err := command(t, root, "go", "build", "-gcflags=all=-N -l", "-o", program, path); err != nil {
		t.Fatalf("build fixture: %v\n%s", err, out)
	}
	// Delve's CLI loads and can migrate the account's configuration even for
	// DAP sessions. Its DAP service accepts an explicit configuration.
	adapter := delvedap.NewServer(&service.Config{
		Debugger:       debugger.Config{Backend: "default", CheckGoVersion: true},
		DisconnectChan: make(chan struct{}),
	})
	conn, peer := net.Pipe()
	adapter.RunWithClient(peer)
	defer adapter.Stop()
	defer conn.Close()
	must(t, conn.SetDeadline(time.Now().Add(40*time.Second)))
	reader := bufio.NewReader(conn)
	var sequence int
	send := func(name string, request dap.RequestMessage) {
		t.Helper()
		sequence++
		*request.GetRequest() = dap.Request{ProtocolMessage: dap.ProtocolMessage{Seq: sequence, Type: "request"}, Command: name}
		must(t, dap.WriteProtocolMessage(conn, request))
	}
	var events []dap.EventMessage
	// A stopped event may arrive before configurationDone's response.
	next := func() dap.Message {
		t.Helper()
		msg, err := dap.ReadProtocolMessage(reader)
		must(t, err)
		if failure, ok := msg.(*dap.ErrorResponse); ok && failure.Body.Error != nil {
			t.Fatalf("%s: %s", failure.Command, failure.Body.Error.Format)
		}
		if reply, ok := msg.(dap.ResponseMessage); ok && !reply.GetResponse().Success {
			t.Fatalf("Delve rejected request: %+v", msg)
		}
		return msg
	}
	response := func() dap.ResponseMessage {
		t.Helper()
		for {
			switch msg := next().(type) {
			case dap.EventMessage:
				events = append(events, msg)
			case dap.ResponseMessage:
				if msg.GetResponse().RequestSeq != sequence {
					t.Fatalf("unexpected response %+v", msg)
				}
				return msg
			}
		}
	}
	send("initialize", &dap.InitializeRequest{Arguments: dap.InitializeRequestArguments{
		AdapterID: "go", PathFormat: "path", LinesStartAt1: true, ColumnsStartAt1: true,
	}})
	response()
	args, err := json.Marshal(object{"mode": "exec", "program": program, "cwd": root})
	must(t, err)
	send("launch", &dap.LaunchRequest{Arguments: args})
	response()
	send("setBreakpoints", &dap.SetBreakpointsRequest{Arguments: dap.SetBreakpointsArguments{
		Source: dap.Source{Path: path}, Breakpoints: []dap.SourceBreakpoint{{Line: 5}},
	}})
	breakpoints := response().(*dap.SetBreakpointsResponse).Body.Breakpoints
	if len(breakpoints) != 1 || !breakpoints[0].Verified || breakpoints[0].Line != 5 {
		t.Fatalf("breakpoint: %+v", breakpoints)
	}
	send("configurationDone", &dap.ConfigurationDoneRequest{})
	response()
	var stopped *dap.StoppedEvent
	for stopped == nil {
		for _, event := range events {
			if stop, ok := event.(*dap.StoppedEvent); ok {
				stopped = stop
				break
			}
		}
		events = nil
		if stopped == nil {
			if event, ok := next().(dap.EventMessage); ok {
				events = append(events, event)
			}
		}
	}
	if stopped.Body.Reason != "breakpoint" {
		t.Fatalf("stop reason %q", stopped.Body.Reason)
	}
	send("stackTrace", &dap.StackTraceRequest{Arguments: dap.StackTraceArguments{ThreadId: stopped.Body.ThreadId, Levels: 1}})
	frames := response().(*dap.StackTraceResponse).Body.StackFrames
	if len(frames) != 1 || frames[0].Name != "main.main" || frames[0].Line != 5 {
		t.Fatalf("stack %+v", frames)
	}
	send("evaluate", &dap.EvaluateRequest{Arguments: dap.EvaluateArguments{Expression: "value", FrameId: frames[0].Id, Context: "watch"}})
	if result := response().(*dap.EvaluateResponse).Body.Result; result != "42" {
		t.Fatalf("value = %q", result)
	}
	send("disconnect", &dap.DisconnectRequest{Arguments: &dap.DisconnectArguments{TerminateDebuggee: true}})
	response()
	t.Log("verified breakpoint main.go:5, stack main.main, local value = 42")
}
