package workbench

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-dap"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/godebug"
)

type testJSDAPServer struct {
	listener  net.Listener
	port      int
	mu        sync.Mutex
	requests  []testDAPSessionRecord
	evalCount atomic.Int32
}

type testDAPSessionRecord struct {
	adapterID string
	command   string
	args      map[string]any
}

func startTestJSDAPServer(t *testing.T) *testJSDAPServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock DAP server: %v", err)
	}
	srv := &testJSDAPServer{
		listener: ln,
		port:     ln.Addr().(*net.TCPAddr).Port,
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go srv.handle(conn)
		}
	}()
	return srv
}

func (s *testJSDAPServer) handle(conn net.Conn) {
	defer conn.Close()
	reader := bufio.NewReader(conn)
	seq := 0
	write := func(msg dap.Message) {
		seq++
		if resp, ok := msg.(dap.ResponseMessage); ok {
			resp.GetResponse().Seq = seq
			resp.GetResponse().Type = "response"
		}
		_ = dap.WriteProtocolMessage(conn, msg)
	}
	var rec testDAPSessionRecord
	for {
		msg, err := dap.ReadProtocolMessage(reader)
		if err != nil {
			return
		}
		switch req := msg.(type) {
		case *dap.InitializeRequest:
			rec.adapterID = req.Arguments.AdapterID
			write(&dap.InitializeResponse{Response: dap.Response{RequestSeq: req.Seq, Success: true, Command: req.Command}})
		case *dap.LaunchRequest:
			var parsed map[string]any
			_ = json.Unmarshal(req.Arguments, &parsed)
			rec.command = "launch"
			rec.args = parsed
			write(&dap.LaunchResponse{Response: dap.Response{RequestSeq: req.Seq, Success: true, Command: req.Command}})
		case *dap.AttachRequest:
			var parsed map[string]any
			_ = json.Unmarshal(req.Arguments, &parsed)
			rec.command = "attach"
			rec.args = parsed
			write(&dap.AttachResponse{Response: dap.Response{RequestSeq: req.Seq, Success: true, Command: req.Command}})
		case *dap.SetBreakpointsRequest:
			write(&dap.SetBreakpointsResponse{Response: dap.Response{RequestSeq: req.Seq, Success: true, Command: req.Command}})
		case *dap.ConfigurationDoneRequest:
			s.mu.Lock()
			s.requests = append(s.requests, rec)
			s.mu.Unlock()
			write(&dap.ConfigurationDoneResponse{Response: dap.Response{RequestSeq: req.Seq, Success: true, Command: req.Command}})
		case *dap.EvaluateRequest:
			n := s.evalCount.Add(1)
			write(&dap.EvaluateResponse{
				Response: dap.Response{RequestSeq: req.Seq, Success: true, Command: req.Command},
				Body:     dap.EvaluateResponseBody{Result: fmt.Sprintf("tick-%d", n), Type: "string"},
			})
		case *dap.DisconnectRequest:
			write(&dap.DisconnectResponse{Response: dap.Response{RequestSeq: req.Seq, Success: true, Command: req.Command}})
			return
		}
	}
}

func (s *testJSDAPServer) lastRecord() (testDAPSessionRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.requests) == 0 {
		return testDAPSessionRecord{}, false
	}
	return s.requests[len(s.requests)-1], true
}

func (s *testJSDAPServer) recordCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.requests)
}

func extractSkipFiles(args map[string]any) ([]string, bool) {
	raw, ok := args["skipFiles"]
	if !ok {
		return nil, false
	}
	items, ok := raw.([]any)
	if !ok {
		return nil, true
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, item.(string))
	}
	return out, true
}

func TestJSDebugSkipFilesFollowsSteppingPreference(t *testing.T) {
	srv := startTestJSDAPServer(t)
	root := t.TempDir()
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.setAppearance(islandsDark)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1120, 760))
	waitProjectOpen(t, app, w)

	portStr := strconv.Itoa(srv.port)
	nodeAttachCfg := goRunConfig{
		ID:         "generic:node-remote:test",
		Name:       "Attach Node",
		TypeID:     "node-remote",
		RemoteHost: "127.0.0.1",
		RemotePort: portStr,
		SkipFiles:  []string{"**/vendor/**"},
		Custom:     true,
	}
	browserCfg := goRunConfig{
		ID:         "generic:js-browser:test",
		Name:       "Browser Debug",
		TypeID:     "js-browser",
		RemoteHost: "127.0.0.1",
		RemotePort: portStr,
		DebugURL:   "http://localhost:3000",
		Custom:     true,
	}

	// 1. Default Debugger › Stepping (SkipLibraryCode=true): Node attach sends skipFiles.
	app.Post(func() { w.debugGoConfig(w.project.Get(), nodeAttachCfg) })
	app.WaitUntil(uiWait, func() bool { return srv.recordCount() == 1 })
	rec, _ := srv.lastRecord()
	gotSkip, present := extractSkipFiles(rec.args)
	wantSkip := []string{"<node_internals>/**", "**/node_modules/**", "**/vendor/**"}
	if rec.command != "attach" || rec.adapterID != "pwa-node" || !present || !slices.Equal(gotSkip, wantSkip) {
		t.Fatalf("node-remote with SkipLibraryCode=true: rec=%+v skipFiles=%v present=%v", rec, gotSkip, present)
	}
	app.Post(func() {
		if s := w.goDebugSession(); s != nil {
			s.cancel()
		}
	})
	app.WaitUntil(uiWait, func() bool {
		s := w.goDebugSession()
		return s == nil || !s.active.Get()
	})

	// 2. Browser debug with SkipLibraryCode=true sends default skipFiles.
	app.Post(func() { w.debugGoConfig(w.project.Get(), browserCfg) })
	app.WaitUntil(uiWait, func() bool { return srv.recordCount() == 2 })
	rec, _ = srv.lastRecord()
	gotSkip, present = extractSkipFiles(rec.args)
	wantDefault := []string{"<node_internals>/**", "**/node_modules/**"}
	if rec.command != "launch" || rec.adapterID != "pwa-chrome" || !present || !slices.Equal(gotSkip, wantDefault) {
		t.Fatalf("js-browser with SkipLibraryCode=true: rec=%+v skipFiles=%v present=%v", rec, gotSkip, present)
	}
	app.Post(func() {
		if s := w.goDebugSession(); s != nil {
			s.cancel()
		}
	})
	app.WaitUntil(uiWait, func() bool {
		s := w.goDebugSession()
		return s == nil || !s.active.Get()
	})

	// 3. Disable Debugger › Stepping SkipLibraryCode via Settings UI, then relaunch browser debug.
	app.Post(func() { w.settingsPage = debuggerSteppingSettingsPage })
	app.Settle()
	app.Key("mod+,")
	s := app.Surface("id:settings.window")
	s.WaitFor("id:settings.debugger.stepping.skipLibraryCode", uiWait)
	s.Press("id:settings.debugger.stepping.skipLibraryCode")
	s.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	if w.effectiveDebuggerSteppingPreferences(root).SkipLibraryCode {
		t.Fatal("Stepping SkipLibraryCode stayed enabled after Settings OK")
	}

	app.Post(func() { w.debugGoConfig(w.project.Get(), browserCfg) })
	app.WaitUntil(uiWait, func() bool { return srv.recordCount() == 3 })
	rec, _ = srv.lastRecord()
	if gotSkip, present := extractSkipFiles(rec.args); present {
		t.Fatalf("js-browser with SkipLibraryCode=false still sent skipFiles=%v", gotSkip)
	}
	app.Post(func() {
		if s := w.goDebugSession(); s != nil {
			s.cancel()
		}
	})
	app.WaitUntil(uiWait, func() bool {
		s := w.goDebugSession()
		return s == nil || !s.active.Get()
	})
}

func TestJSDebugLiveWatchRefreshAndGoIsolation(t *testing.T) {
	prevInterval := jsLiveWatchRefreshInterval
	jsLiveWatchRefreshInterval = 30 * time.Millisecond
	t.Cleanup(func() { jsLiveWatchRefreshInterval = prevInterval })

	srv := startTestJSDAPServer(t)
	root := t.TempDir()
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.setAppearance(islandsDark)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1120, 760))
	waitProjectOpen(t, app, w)

	app.Post(func() {
		_ = w.addDebugWatch("counter")
	})
	app.Settle()

	nodeCfg := goRunConfig{
		ID:         "generic:node-remote:livewatch",
		Name:       "Node Live Watch",
		TypeID:     "node-remote",
		RemoteHost: "127.0.0.1",
		RemotePort: strconv.Itoa(srv.port),
		Custom:     true,
	}

	// Start JS session with default Data Views (LiveWatches=false).
	app.Post(func() { w.debugGoConfig(w.project.Get(), nodeCfg) })
	app.WaitUntil(uiWait, func() bool {
		s := w.goDebugSession()
		return s != nil && s.client.Get() != nil
	})
	time.Sleep(120 * time.Millisecond)
	app.Settle()
	if count := srv.evalCount.Load(); count != 0 {
		t.Fatalf("JS live watches evaluated %d times while LiveWatches=false", count)
	}

	// Enable LiveWatches in Settings › Debugger › Data Views while JS session is running.
	app.Post(func() { w.settingsPage = debuggerDataViewsSettingsPage })
	app.Settle()
	app.Key("mod+,")
	settingsWin := app.Surface("id:settings.window")
	settingsWin.WaitFor("id:settings.debugger.dataViews.liveWatches", uiWait)
	settingsWin.Press("id:settings.debugger.dataViews.liveWatches")
	settingsWin.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	// Live watches should immediately begin refreshing while running and appear in debug-variables.
	app.WaitUntil(uiWait, func() bool { return srv.evalCount.Load() >= 2 })
	app.WaitFor(`id:debug-variables >> text:counter`, uiWait)

	// Stop the JS session and confirm live-watch polling stops cleanly.
	app.Post(func() {
		if s := w.goDebugSession(); s != nil {
			s.cancel()
		}
	})
	app.WaitUntil(uiWait, func() bool {
		s := w.goDebugSession()
		return s == nil || !s.active.Get()
	})
	time.Sleep(80 * time.Millisecond)
	afterStop := srv.evalCount.Load()
	time.Sleep(100 * time.Millisecond)
	if srv.evalCount.Load() != afterStop {
		t.Fatalf("live watches kept evaluating after JS session stopped: %d -> %d", afterStop, srv.evalCount.Load())
	}

	// Verify Go/Delve sessions NEVER trigger live-watch evaluation while running, even when LiveWatches=true!
	goSrv := startTestJSDAPServer(t)
	app.Post(func() {
		tree := w.project.Get()
		ctx, cancel := context.WithCancel(tree.tools)
		client, err := godebug.ConnectRemote(ctx, fmt.Sprintf("127.0.0.1:%d", goSrv.port))
		if err != nil {
			cancel()
			t.Errorf("connect mock Go DAP: %v", err)
			return
		}
		goSession := &goDebugSession{
			config:           goRunConfig{ID: "go:livewatch-isolation", Name: "Go Run"},
			isJavaScript:     false,
			ctx:              ctx,
			executionConsole: newExecutionConsole(w.cx),
			status:           core.NewSignal(w.cx, "Running"),
			active:           core.NewSignal(w.cx, true),
			client:           core.NewSignal(w.cx, client),
			stopped:          core.NewSignal(w.cx, (*goDebugStop)(nil)),
			verification:     core.NewSignalFunc(w.cx, godebug.BreakpointVerification{}, nil),
			lastStop:         core.NewSignal(w.cx, (*goDebugStop)(nil)),
			vars:             core.NewSignalFunc(w.cx, []dap.Variable(nil), nil),
			frame:            core.NewSignal(w.cx, 0),
			consoleTab:       core.NewSignal(w.cx, false),
			pinned:           core.NewSignal(w.cx, false),
			cancel:           cancel,
			done:             make(chan struct{}),
		}
		tree.debug.tabs.Set(append(slices.Clone(tree.debug.tabs.Get()), goSession))
		tree.debug.session.Set(goSession)
		tree.docks.show(debugPaneID)
	})
	app.Settle()
	time.Sleep(120 * time.Millisecond)
	app.Settle()
	if count := goSrv.evalCount.Load(); count != 0 {
		t.Fatalf("Go debug session triggered %d live-watch evaluations while running (must be 0)", count)
	}
	app.Post(func() {
		if s := w.goDebugSession(); s != nil {
			s.cancel()
		}
	})
	app.Settle()
}
