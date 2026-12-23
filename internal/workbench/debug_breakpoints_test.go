package workbench

import (
	"bufio"
	"context"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-dap"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	dapclient "github.com/nativeidea-dev/nativeidea/internal/dap"
	"github.com/nativeidea-dev/nativeidea/internal/godebug"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func writeBPFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", full, err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", full, err)
		}
	}
}

func bpTempProjectDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		return real
	}
	return dir
}

func TestBreakpointsPersistenceAndBackwardCompatibility(t *testing.T) {
	root := bpTempProjectDir(t)
	writeBPFiles(t, root, map[string]string{
		"go.mod":  "module example.com/bp\n\ngo 1.24\n",
		"main.go": "package main\n\ntype Account struct {\n\tbalance int\n}\n\nfunc (a *Account) Deposit(n int) {\n\ta.balance += n\n}\n\nfunc main() {\n\ta := &Account{balance: 10}\n\ta.Deposit(5)\n}\n",
	})
	storageName := t.Name()

	// 1. First session: seed legacy line-only breakpoint snapshot, verify backward compatibility,
	//    then add Method Breakpoint, Field Watchpoint, and disable/annotate a line breakpoint.
	var w1 *workbench
	app1 := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(storageName, 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w1 = newWorkbench(cx)
		w1.setProjectTrust(root, true, false)
		return w1.view()
	}, nsgotest.Size(1120, 720))

	app1.Post(func() {
		// Simulate legacy snapshot containing only line breakpoints and conditions.
		_ = w1.breakpoints.Set(map[string]map[string][]int{
			root: {"main.go": {7, 11}},
		})
		_ = w1.breakpointConditions.Set(map[string]map[string]string{
			root: {"main.go:7": "n > 0"},
		})
		w1.openProject(root)
	})
	app1.WaitFor("id:folder-entries >> text:main.go", uiWait)

	var methodID, fieldID string
	app1.Post(func() {
		tree := w1.project.Get()
		if !w1.lineBreakpointEnabled(tree, "main.go", 7) || w1.breakpointCondition(tree, "main.go", 7) != "n > 0" {
			t.Errorf("legacy line breakpoint did not load enabled with condition")
		}
		w1.setLineBreakpointEnabled(tree, "main.go", 11, false)
		w1.updateLineBreakpointProps(tree, "main.go", 7, func(p *lineBreakpointProps) {
			p.HitCount = ">= 2"
			p.LogMessage = "deposit {n}"
		})
		mb := w1.addMethodBreakpoint(tree, methodBreakpoint{
			Path:        "main.go",
			Line:        6,
			Name:        "Account.Deposit",
			MethodEntry: true,
			MethodExit:  true,
			Enabled:     true,
			Condition:   "n > 1",
			HitCount:    "3",
			LogMessage:  "enter deposit",
		})
		methodID = mb.ID
		fw := w1.addFieldWatchpoint(tree, fieldWatchpoint{
			Path:              "main.go",
			Line:              3,
			Name:              "Account.balance",
			WatchAccess:       true,
			WatchModification: true,
			Enabled:           true,
			Condition:         "a.balance > 0",
		}, nil)
		fieldID = fw.ID

		// Verify snapshot omits disabled line 11 and carries enabled line 7 + method + field.
		snap := w1.captureDebugBreakpoints(tree, nil, 42).snapshot(root)
		fullMain := filepath.Join(root, "main.go")
		if !slices.Equal(snap.Files[fullMain], []int{7}) {
			t.Errorf("snapshot lines = %v, want [7]", snap.Files[fullMain])
		}
		if snap.Conditions[godebug.SourceLine{Path: fullMain, Line: 7}] != "n > 0" ||
			snap.HitConditions[godebug.SourceLine{Path: fullMain, Line: 7}] != ">= 2" ||
			snap.LogMessages[godebug.SourceLine{Path: fullMain, Line: 7}] != "deposit {n}" {
			t.Errorf("snapshot line props mismatch: cond=%q hit=%q log=%q",
				snap.Conditions[godebug.SourceLine{Path: fullMain, Line: 7}],
				snap.HitConditions[godebug.SourceLine{Path: fullMain, Line: 7}],
				snap.LogMessages[godebug.SourceLine{Path: fullMain, Line: 7}])
		}
		if len(snap.Functions) != 1 || snap.Functions[0].Name != "Account.Deposit" || !snap.Functions[0].MethodExit {
			t.Errorf("snapshot functions = %+v", snap.Functions)
		}
		if len(snap.Data) != 1 || snap.Data[0].Name != "Account.balance" || snap.Data[0].AccessType != godebug.DataBreakpointReadWrite {
			t.Errorf("snapshot data = %+v", snap.Data)
		}
		if snap.ActiveFrameID != 42 {
			t.Errorf("snapshot ActiveFrameID = %d, want 42", snap.ActiveFrameID)
		}
	})
	app1.WaitUntil(uiWait, func() bool { return methodID != "" && fieldID != "" })

	// Snapshot persisted storage payloads from w1's scoped storage to verify full JSON round-trip in a fresh workbench.
	var savedBreakpoints, savedConditions, savedExtra string
	var hasSavedBP, hasSavedCond, hasSavedExtra bool
	app1.Post(func() {
		savedBreakpoints, hasSavedBP = w1.cx.Storage().GetItem("breakpoints")
		savedConditions, hasSavedCond = w1.cx.Storage().GetItem("breakpointConditions")
		savedExtra, hasSavedExtra = w1.cx.Storage().GetItem("breakpointsExtra")
	})
	app1.Settle()
	if !hasSavedBP || !hasSavedCond || !hasSavedExtra {
		t.Fatalf("expected persisted keys in storage: bp=%v cond=%v extra=%v", hasSavedBP, hasSavedCond, hasSavedExtra)
	}

	// 2. Second workbench instance seeded with the persisted JSON payloads: verify full restoration.
	var w2 *workbench
	app2 := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(storageName+"-reload", 0)
		cx.Storage().Clear()
		_ = cx.Storage().SetItem("breakpoints", savedBreakpoints)
		_ = cx.Storage().SetItem("breakpointConditions", savedConditions)
		_ = cx.Storage().SetItem("breakpointsExtra", savedExtra)
		cx.SetLocale("en")
		w2 = newWorkbench(cx)
		w2.setProjectTrust(root, true, false)
		return w2.view()
	}, nsgotest.Size(1120, 720))

	app2.Post(func() { w2.openProject(root) })
	app2.WaitFor("id:folder-entries >> text:main.go", uiWait)

	checked := false
	app2.Post(func() {
		tree := w2.project.Get()
		if w2.lineBreakpointEnabled(tree, "main.go", 11) {
			t.Errorf("line 11 should remain disabled after reload")
		}
		if props := w2.lineBreakpointPropsFor(tree, "main.go", 7); props.HitCount != ">= 2" || props.LogMessage != "deposit {n}" {
			t.Errorf("line 7 props after reload = %+v", props)
		}
		mb, ok := w2.methodBreakpointByID(tree, methodID)
		if !ok || mb.Name != "Account.Deposit" || !mb.MethodEntry || !mb.MethodExit || mb.Condition != "n > 1" || mb.HitCount != "3" || mb.LogMessage != "enter deposit" {
			t.Errorf("restored method breakpoint = %+v (ok=%v)", mb, ok)
		}
		fw, ok := w2.fieldWatchpointByID(tree, fieldID)
		if !ok || fw.Name != "Account.balance" || !fw.WatchAccess || !fw.WatchModification || fw.Condition != "a.balance > 0" {
			t.Errorf("restored field watchpoint = %+v (ok=%v)", fw, ok)
		}
		checked = true
	})
	app2.Settle()
	if !checked {
		t.Fatal("verification callback did not run")
	}
}

func TestBreakpointGutterIconsAndSymbolDetection(t *testing.T) {
	// Verify all icon matrix transitions directly first.
	if got := breakpointGutterIcon(breakpointKindLine, true, false, false, false, false); got != icons.Breakpoint {
		t.Errorf("line default = %s, want %s", got, icons.Breakpoint)
	}
	if got := breakpointGutterIcon(breakpointKindLine, false, false, true, true, true); got != icons.BreakpointDisabled {
		t.Errorf("line disabled = %s, want %s", got, icons.BreakpointDisabled)
	}
	if got := breakpointGutterIcon(breakpointKindLine, true, true, true, true, true); got != icons.BreakpointMuted {
		t.Errorf("line muted = %s, want %s", got, icons.BreakpointMuted)
	}
	if got := breakpointGutterIcon(breakpointKindLine, true, false, true, true, true); got != icons.BreakpointValid {
		t.Errorf("line valid = %s, want %s", got, icons.BreakpointValid)
	}
	if got := breakpointGutterIcon(breakpointKindMethod, true, false, false, false, false); got != icons.BreakpointMethod {
		t.Errorf("method unverified = %s, want %s", got, icons.BreakpointMethod)
	}
	if got := breakpointGutterIcon(breakpointKindMethod, true, false, true, true, true); got != icons.BreakpointMethodValid {
		t.Errorf("method valid = %s, want %s", got, icons.BreakpointMethodValid)
	}
	if got := breakpointGutterIcon(breakpointKindMethod, false, false, true, true, true); got != icons.BreakpointMethodDisabled {
		t.Errorf("method disabled = %s, want %s", got, icons.BreakpointMethodDisabled)
	}
	if got := breakpointGutterIcon(breakpointKindField, true, false, false, false, false); got != icons.BreakpointField {
		t.Errorf("field unverified = %s, want %s", got, icons.BreakpointField)
	}
	if got := breakpointGutterIcon(breakpointKindField, true, false, true, true, true); got != icons.BreakpointFieldValid {
		t.Errorf("field valid = %s, want %s", got, icons.BreakpointFieldValid)
	}
	if got := breakpointGutterIcon(breakpointKindField, false, false, true, true, true); got != icons.BreakpointFieldDisabled {
		t.Errorf("field disabled = %s, want %s", got, icons.BreakpointFieldDisabled)
	}

	root := bpTempProjectDir(t)
	src := "package main\n\ntype Counter struct {\n\tcount int\n}\n\nfunc (c *Counter) Inc() {\n\tc.count++\n}\n\nfunc main() {\n\tc := &Counter{}\n\tc.Inc()\n}\n"
	writeBPFiles(t, root, map[string]string{
		"go.mod":  "module example.com/gutter\n\ngo 1.24\n",
		"main.go": src,
	})

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.setProjectTrust(root, true, false)
		return w.view()
	}, nsgotest.Size(1120, 720))

	app.Post(func() {
		w.openProject(root)
	})
	app.WaitFor("id:folder-entries >> text:main.go", uiWait)
	app.Post(func() {
		w.openEditor(w.project.Get().root, "main.go", editorOpening{})
	})
	app.WaitFor("id:document-editor", uiWait)

	var methodID, fieldID string
	app.Post(func() {
		b := w.active.Get()
		kField, nField := detectBreakpointSymbolOnLine(b, 3)
		if kField != breakpointKindField || !strings.HasSuffix(nField, "count") {
			t.Errorf("line 3 symbol = (%q, %q), want field *count", kField, nField)
		}
		kMethod, nMethod := detectBreakpointSymbolOnLine(b, 6)
		if kMethod != breakpointKindMethod || !strings.Contains(nMethod, "Inc") {
			t.Errorf("line 6 symbol = (%q, %q), want method *Inc", kMethod, nMethod)
		}

		tree := w.project.Get()
		w.toggleGoBreakpointAt(tree, "main.go", 7)
		methodID = w.addMethodBreakpoint(tree, methodBreakpoint{Path: "main.go", Line: 6, Name: "Counter.Inc", MethodEntry: true, Enabled: true}).ID
		fieldID = w.addFieldWatchpoint(tree, fieldWatchpoint{Path: "main.go", Line: 3, Name: "Counter.count", WatchModification: true, Enabled: true}, nil).ID
	})

	// Wait for all 3 gutter marks (field on line 3, method on line 6, line on line 7) with unverified icons.
	app.WaitFor("label:"+string(icons.BreakpointField), uiWait)
	app.WaitFor("label:"+string(icons.BreakpointMethod), uiWait)
	app.WaitFor("label:"+string(icons.Breakpoint), uiWait)

	// Simulate an active verified debug session and verify icons switch to Valid variants.
	app.Post(func() {
		tree := w.project.Get()
		session := &goDebugSession{
			executionConsole: newExecutionConsole(w.cx),
			root:             tree.root.Path,
			status:           core.NewSignal(w.cx, "Running"),
			active:           core.NewSignal(w.cx, true),
			client:           core.NewSignal(w.cx, (*godebug.Client)(nil)),
			stopped:          core.NewSignal(w.cx, (*goDebugStop)(nil)),
			lastStop:         core.NewSignal(w.cx, (*goDebugStop)(nil)),
			vars:             core.NewSignalFunc(w.cx, []dap.Variable(nil), nil),
			frame:            core.NewSignal(w.cx, 0),
			consoleTab:       core.NewSignal(w.cx, false),
			pinned:           core.NewSignal(w.cx, false),
			missingDebugpy:   core.NewSignal(w.cx, ""),
			missingAdapter:   core.NewSignal(w.cx, (*dapclient.MissingAdapterError)(nil)),
			verification:     core.NewSignalFunc(w.cx, godebug.BreakpointVerification{}, nil),
		}
		session.verification.Set(godebug.BreakpointVerification{
			Revision: tree.debug.breakpointRevision,
			Verified: map[godebug.SourceLine]bool{
				{Path: filepath.Join(tree.root.Path, "main.go"), Line: 7}: true,
			},
			FunctionSupported: true,
			FunctionVerified: map[string]godebug.BreakpointStatus{
				methodID: {Verified: true},
			},
			DataSupported: true,
			DataVerified: map[string]godebug.BreakpointStatus{
				fieldID: {Verified: true, DataID: "watch:Counter.count"},
			},
		})
		tree.debug.tabs.Set([]*goDebugSession{session})
		tree.debug.session.Set(session)
	})
	app.WaitFor("label:"+string(icons.BreakpointFieldValid), uiWait)
	app.WaitFor("label:"+string(icons.BreakpointMethodValid), uiWait)
	app.WaitFor("label:"+string(icons.BreakpointValid), uiWait)

	// Disable Method, Field, and Line breakpoints and verify Disabled variants appear in the gutter.
	app.Post(func() {
		tree := w.project.Get()
		w.updateMethodBreakpoint(tree, methodID, func(m *methodBreakpoint) { m.Enabled = false })
		w.updateFieldWatchpoint(tree, fieldID, func(f *fieldWatchpoint) { f.Enabled = false })
		w.setLineBreakpointEnabled(tree, "main.go", 7, false)
	})
	app.WaitFor("label:"+string(icons.BreakpointFieldDisabled), uiWait)
	app.WaitFor("label:"+string(icons.BreakpointMethodDisabled), uiWait)
	app.WaitFor("label:"+string(icons.BreakpointDisabled), uiWait)
}

func TestBreakpointsDialogAddEditToggleRemove(t *testing.T) {
	root := bpTempProjectDir(t)
	writeBPFiles(t, root, map[string]string{
		"go.mod":  "module example.com/dialog\n\ngo 1.24\n",
		"main.go": "package main\n\nfunc main() {\n\tprintln(1)\n}\n",
	})

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.setProjectTrust(root, true, false)
		return w.view()
	}, nsgotest.Size(1120, 760))

	app.Post(func() { w.openProject(root) })
	app.WaitFor("id:folder-entries >> text:main.go", uiWait)

	app.Post(func() {
		tree := w.project.Get()
		w.toggleGoBreakpointAt(tree, "main.go", 3)
		w.openBreakpointsDialog(nil)
	})
	app.WaitFor("id:debug.breakpoints-dialog >> text:main.go:4", uiWait)
	app.WaitFor("id:debug.breakpoints.group.line", uiWait)

	// Open + menu -> add Method Breakpoint (Method exit is disabled as unsupported by DAP).
	tr := locales.For(w.cx)
	app.Press("id:debug.breakpoints.add")
	app.WaitFor("id:"+popupMenuID+" >> label:"+tr.DebugAddMethodBreakpoint(), uiWait)
	app.Press("id:" + popupMenuID + " >> label:" + tr.DebugAddMethodBreakpoint())
	app.WaitFor("id:debug.breakpoints.add.form", uiWait)
	if !app.Find("id:debug.breakpoints.add.exit").Props.Disabled {
		t.Fatal("expected Method exit checkbox to be disabled (unsupported by DAP)")
	}
	if app.Exists("id:debug.breakpoints.add.logMessage") {
		t.Fatal("Method breakpoint add form should not expose unsupported logMessage input")
	}
	app.Type("id:debug.breakpoints.add.name", "main.compute")
	app.Type("id:debug.breakpoints.add.condition", "x > 10")
	app.Type("id:debug.breakpoints.add.hitCount", "2")
	app.Press("id:debug.breakpoints.add.confirm")
	app.WaitFor("id:debug.breakpoints.group.method", uiWait)
	app.WaitFor("id:debug.breakpoint.row.method >> text:main.compute", uiWait)

	// Select Line Breakpoint and verify typing a condition with spaces preserves spaces cleanly.
	app.Press("id:debug.breakpoint.row.line >> text:main.go:4")
	app.WaitFor("id:debug.breakpoint.condition", uiWait)
	app.Type("id:debug.breakpoint.condition", "x is not None")
	app.Submit("id:debug.breakpoint.condition")
	app.WaitUntil(uiWait, func() bool {
		return w.breakpointCondition(w.project.Get(), "main.go", 3) == "x is not None"
	})

	// Open + menu -> add Field Watchpoint with Access & Modification.
	app.Press("id:debug.breakpoints.add")
	app.WaitFor("id:"+popupMenuID+" >> label:"+tr.DebugAddFieldWatchpoint(), uiWait)
	app.Press("id:" + popupMenuID + " >> label:" + tr.DebugAddFieldWatchpoint())
	app.WaitFor("id:debug.breakpoints.add.form", uiWait)
	app.Type("id:debug.breakpoints.add.name", "account.balance")
	app.Press("id:debug.breakpoints.add.access")
	app.Type("id:debug.breakpoints.add.condition", "account.balance < 0")
	app.Press("id:debug.breakpoints.add.confirm")
	app.WaitFor("id:debug.breakpoints.group.field", uiWait)
	app.WaitFor("id:debug.breakpoint.row.field >> text:account.balance", uiWait)

	// Verify Access & Modification cannot both be unchecked simultaneously.
	app.Press("id:debug.breakpoint.field.access")
	app.WaitUntil(uiWait, func() bool {
		fields := w.fieldWatchpoints(w.project.Get())
		return len(fields) == 1 && !fields[0].WatchAccess && fields[0].WatchModification
	})
	app.Press("id:debug.breakpoint.field.modification")
	app.Settle()
	app.WaitUntil(uiWait, func() bool {
		fields := w.fieldWatchpoints(w.project.Get())
		return len(fields) == 1 && !fields[0].WatchAccess && fields[0].WatchModification
	})
	// Re-enable Access so both are checked before toggling Enabled.
	app.Press("id:debug.breakpoint.field.access")
	app.WaitUntil(uiWait, func() bool {
		fields := w.fieldWatchpoints(w.project.Get())
		return len(fields) == 1 && fields[0].WatchAccess && fields[0].WatchModification
	})

	// Toggle Enabled off in detail pane for the selected Field Watchpoint.
	app.Press("id:debug.breakpoint.detail.enabled")
	app.WaitUntil(uiWait, func() bool {
		fields := w.fieldWatchpoints(w.project.Get())
		return len(fields) == 1 && !fields[0].Enabled && fields[0].WatchAccess && fields[0].WatchModification && fields[0].Condition == "account.balance < 0"
	})

	// Remove the selected Field Watchpoint via toolbar remove button.
	app.Press("id:debug.breakpoints.remove")
	app.WaitForGone("id:debug.breakpoints.group.field", uiWait)

	// Verify Method Breakpoint persisted its Entry/Condition/HitCount and deduplication preserves Path/Line.
	verified := false
	app.Post(func() {
		tree := w.project.Get()
		methods := w.methodBreakpoints(tree)
		if len(methods) != 1 {
			t.Errorf("methods = %+v, want 1", methods)
			return
		}
		m := methods[0]
		if m.Name != "main.compute" || !m.MethodEntry || m.MethodExit || m.Condition != "x > 10" || m.HitCount != "2" {
			t.Errorf("method breakpoint = %+v", m)
			return
		}
		// Deduplication checks (P2 #4): adding without location keeps existing Path/Line.
		mLoc := w.addMethodBreakpoint(tree, methodBreakpoint{Path: "main.go", Line: 2, Name: "main.work", MethodEntry: true, Enabled: true})
		mDup := w.addMethodBreakpoint(tree, methodBreakpoint{Line: -1, Name: "main.work", MethodEntry: true, Enabled: true, Condition: "y > 0"})
		if mDup.ID != mLoc.ID || mDup.Path != "main.go" || mDup.Line != 2 {
			t.Errorf("method dedup lost location: orig=%+v dup=%+v", mLoc, mDup)
			return
		}
		fLoc := w.addFieldWatchpoint(tree, fieldWatchpoint{Path: "main.go", Line: 1, Name: "counter", WatchModification: true, Enabled: true}, nil)
		fDup := w.addFieldWatchpoint(tree, fieldWatchpoint{Line: -1, Name: "counter", WatchAccess: true, WatchModification: true, Enabled: true}, nil)
		if fDup.ID != fLoc.ID || fDup.Path != "main.go" || fDup.Line != 1 {
			t.Errorf("field dedup lost location: orig=%+v dup=%+v", fLoc, fDup)
			return
		}
		verified = true
	})
	app.Settle()
	if !verified {
		t.Fatal("method breakpoint verification failed")
	}

	app.Press("id:debug.breakpoints.close")
	app.WaitForGone("id:debug.breakpoints-dialog", uiWait)
}

type mockWorkbenchDAPState struct {
	mu           sync.Mutex
	caps         dap.Capabilities
	frameID      int
	functionReqs []dap.SetFunctionBreakpointsArguments
	dataInfoReqs []dap.DataBreakpointInfoArguments
	setDataReqs  []dap.SetDataBreakpointsArguments
}

func newMockWorkbenchDAPClient(t *testing.T, state *mockWorkbenchDAPState, mainPath string) *dapclient.Client {
	t.Helper()
	clientConn, serverConn := net.Pipe()
	t.Cleanup(func() {
		_ = clientConn.Close()
		_ = serverConn.Close()
	})
	go func() {
		defer serverConn.Close()
		br := bufio.NewReader(serverConn)
		var wmu sync.Mutex
		seq := 0
		send := func(msg dap.Message) {
			wmu.Lock()
			defer wmu.Unlock()
			seq++
			switch m := msg.(type) {
			case dap.ResponseMessage:
				m.GetResponse().Seq = seq
				m.GetResponse().Type = "response"
			case dap.EventMessage:
				m.GetEvent().Seq = seq
				m.GetEvent().Type = "event"
			}
			_ = dap.WriteProtocolMessage(serverConn, msg)
		}
		for {
			msg, err := dap.ReadProtocolMessage(br)
			if err != nil {
				return
			}
			req, ok := msg.(dap.RequestMessage)
			if !ok {
				continue
			}
			base := req.GetRequest()
			switch m := req.(type) {
			case *dap.InitializeRequest:
				state.mu.Lock()
				caps := state.caps
				state.mu.Unlock()
				send(&dap.InitializeResponse{
					Response: dap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command},
					Body:     caps,
				})
			case *dap.LaunchRequest:
				send(&dap.LaunchResponse{Response: dap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command}})
				send(&dap.InitializedEvent{Event: dap.Event{Event: "initialized"}})
			case *dap.SetBreakpointsRequest:
				bps := make([]dap.Breakpoint, len(m.Arguments.Breakpoints))
				for i, bp := range m.Arguments.Breakpoints {
					bps[i] = dap.Breakpoint{Verified: true, Line: bp.Line}
				}
				send(&dap.SetBreakpointsResponse{
					Response: dap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command},
					Body:     dap.SetBreakpointsResponseBody{Breakpoints: bps},
				})
			case *dap.SetFunctionBreakpointsRequest:
				state.mu.Lock()
				state.functionReqs = append(state.functionReqs, m.Arguments)
				state.mu.Unlock()
				bps := make([]dap.Breakpoint, len(m.Arguments.Breakpoints))
				for i := range m.Arguments.Breakpoints {
					bps[i] = dap.Breakpoint{Verified: true}
				}
				send(&dap.SetFunctionBreakpointsResponse{
					Response: dap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command},
					Body:     dap.SetFunctionBreakpointsResponseBody{Breakpoints: bps},
				})
			case *dap.DataBreakpointInfoRequest:
				state.mu.Lock()
				state.dataInfoReqs = append(state.dataInfoReqs, m.Arguments)
				state.mu.Unlock()
				body := dap.DataBreakpointInfoResponseBody{Description: "pause execution to resolve"}
				if m.Arguments.FrameId > 0 || m.Arguments.VariablesReference > 0 {
					body = dap.DataBreakpointInfoResponseBody{
						DataId:      "data:" + m.Arguments.Name,
						Description: m.Arguments.Name,
						AccessTypes: []dap.DataBreakpointAccessType{
							dap.DataBreakpointAccessType("read"),
							dap.DataBreakpointAccessType("write"),
							dap.DataBreakpointAccessType("readWrite"),
						},
					}
				}
				send(&dap.DataBreakpointInfoResponse{
					Response: dap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command},
					Body:     body,
				})
			case *dap.SetDataBreakpointsRequest:
				state.mu.Lock()
				state.setDataReqs = append(state.setDataReqs, m.Arguments)
				state.mu.Unlock()
				bps := make([]dap.Breakpoint, len(m.Arguments.Breakpoints))
				for i := range m.Arguments.Breakpoints {
					bps[i] = dap.Breakpoint{Verified: true}
				}
				send(&dap.SetDataBreakpointsResponse{
					Response: dap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command},
					Body:     dap.SetDataBreakpointsResponseBody{Breakpoints: bps},
				})
			case *dap.ConfigurationDoneRequest:
				send(&dap.ConfigurationDoneResponse{Response: dap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command}})
				send(&dap.StoppedEvent{
					Event: dap.Event{Event: "stopped"},
					Body:  dap.StoppedEventBody{Reason: "breakpoint", ThreadId: 1, AllThreadsStopped: true},
				})
			case *dap.ThreadsRequest:
				send(&dap.ThreadsResponse{
					Response: dap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command},
					Body:     dap.ThreadsResponseBody{Threads: []dap.Thread{{Id: 1, Name: "main"}}},
				})
			case *dap.StackTraceRequest:
				state.mu.Lock()
				fid := state.frameID
				state.mu.Unlock()
				if fid == 0 {
					fid = 101
				}
				send(&dap.StackTraceResponse{
					Response: dap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command},
					Body: dap.StackTraceResponseBody{
						StackFrames: []dap.StackFrame{{
							Id: fid, Name: "main", Line: 3, Column: 1,
							Source: &dap.Source{Path: mainPath},
						}},
						TotalFrames: 1,
					},
				})
			case *dap.ScopesRequest:
				send(&dap.ScopesResponse{
					Response: dap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command},
					Body:     dap.ScopesResponseBody{Scopes: []dap.Scope{{Name: "Locals", VariablesReference: 201}}},
				})
			case *dap.VariablesRequest:
				var vars []dap.Variable
				if m.Arguments.VariablesReference == 201 {
					vars = []dap.Variable{
						{Name: "account", Value: "{balance: 100}", Type: "Account", VariablesReference: 202},
					}
				} else if m.Arguments.VariablesReference == 202 {
					vars = []dap.Variable{
						{Name: "balance", Value: "100", Type: "int", EvaluateName: "account.balance"},
					}
				}
				send(&dap.VariablesResponse{
					Response: dap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command},
					Body:     dap.VariablesResponseBody{Variables: vars},
				})
			case *dap.DisconnectRequest:
				send(&dap.DisconnectResponse{Response: dap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command}})
				return
			default:
				send(&dap.Response{RequestSeq: base.Seq, Success: true, Command: base.Command})
			}
		}
	}()
	return dapclient.NewWithConn(context.Background(), clientConn, true)
}

func TestLiveDAPMethodFieldBreakpointsAndVariablesWatchField(t *testing.T) {
	root := bpTempProjectDir(t)
	src := "fn compute(x: i32) -> i32 { x + 1 }\nfn main() {\n    let y = compute(41);\n    println!(\"{}\", y);\n}\n"
	writeBPFiles(t, root, map[string]string{
		"Cargo.toml":  "[package]\nname = \"bp-demo\"\nversion = \"0.1.0\"\n",
		"src/main.rs": src,
	})
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		realRoot = root
	}
	mainPath := filepath.Join(realRoot, "src", "main.rs")
	if _, err := os.Stat(mainPath); err != nil {
		t.Fatalf("stat main.rs: %v", err)
	}

	supportedState := &mockWorkbenchDAPState{
		caps: dap.Capabilities{
			SupportsConfigurationDoneRequest: true,
			SupportsConditionalBreakpoints:   true,
			SupportsFunctionBreakpoints:      true,
			SupportsDataBreakpoints:          true,
		},
		frameID: 101,
	}

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.setProjectTrust(root, true, false)
		w.dapClientFactory = func(_ context.Context, _ dapclient.AdapterSpec, _ string, _ dapclient.LaunchOptions) (*dapclient.Client, error) {
			return newMockWorkbenchDAPClient(t, supportedState, mainPath), nil
		}
		return w.view()
	}, nsgotest.Size(1120, 760))

	app.Post(func() { w.openProject(root) })
	app.WaitFor("id:folder-entries >> text:Cargo.toml", uiWait)

	var methodID string
	app.Post(func() {
		tree := w.project.Get()
		w.openEditor(tree.root, "src/main.rs", editorOpening{})
		w.toggleGoBreakpointAt(tree, "src/main.rs", 2)
		methodID = w.addMethodBreakpoint(tree, methodBreakpoint{
			Path: "src/main.rs", Line: 0, Name: "compute", MethodEntry: true, Enabled: true,
		}).ID
		w.debugGoConfig(tree, goRunConfig{
			ID: "rust-bp-test", Name: "Cargo Run", TypeID: "cargo-run",
			Executable: "cargo", ArgumentsText: "run", WorkingDirectory: ".",
		})
	})

	// Wait until paused and variables loaded.
	app.WaitUntil(goLanguageWait, func() bool {
		s := w.goDebugSession()
		return s != nil && s.stopped.Get() != nil && len(s.vars.Get()) == 1 &&
			s.verification.Get().FunctionVerified[methodID].Verified
	})

	// Expand `account` in Variables tree and right-click `balance` -> Watch Field.
	app.WaitFor(`id:debug-variables >> role:treeitem "account = {balance: 100}"`, uiWait)
	app.Press(`id:debug-variables >> role:treeitem "account = {balance: 100}"`)
	app.WaitFor(`id:debug-variables >> role:treeitem "balance = 100" >> id:debug.variable.row`, uiWait)
	app.RightClick(`id:debug-variables >> role:treeitem "balance = 100" >> id:debug.variable.row`)
	tr := locales.For(w.cx)
	app.WaitFor("id:"+popupMenuID+" >> label:"+tr.DebugWatchField(), uiWait)
	app.Press("id:" + popupMenuID + " >> label:" + tr.DebugWatchField())

	var watchID string
	app.WaitUntil(goLanguageWait, func() bool {
		fields := w.fieldWatchpoints(w.project.Get())
		if len(fields) != 1 || fields[0].Name != "account.balance" {
			return false
		}
		watchID = fields[0].ID
		s := w.goDebugSession()
		if s == nil {
			return false
		}
		st := s.verification.Get().DataVerified[watchID]
		return st.Verified && st.DataID == "data:balance"
	})

	supportedState.mu.Lock()
	if len(supportedState.functionReqs) == 0 || len(supportedState.dataInfoReqs) == 0 || len(supportedState.setDataReqs) == 0 {
		supportedState.mu.Unlock()
		t.Fatalf("expected DAP function/data requests, got fn=%d info=%d data=%d",
			len(supportedState.functionReqs), len(supportedState.dataInfoReqs), len(supportedState.setDataReqs))
	}
	supportedState.mu.Unlock()

	// Start a second supported session with a DIFFERENT frameId (303) to verify stale
	// Variables hints from session 1 (frame 101, varRef 202) were cleared and watchpoint resolves in frame 303.
	session2State := &mockWorkbenchDAPState{
		caps: dap.Capabilities{
			SupportsConfigurationDoneRequest: true,
			SupportsConditionalBreakpoints:   true,
			SupportsFunctionBreakpoints:      true,
			SupportsDataBreakpoints:          true,
		},
		frameID: 303,
	}
	app.Post(func() {
		if s := w.goDebugSession(); s != nil {
			s.cancel()
		}
	})
	app.WaitUntil(goLanguageWait, func() bool {
		s := w.goDebugSession()
		return s != nil && !s.active.Get()
	})
	app.Post(func() {
		w.dapClientFactory = func(_ context.Context, _ dapclient.AdapterSpec, _ string, _ dapclient.LaunchOptions) (*dapclient.Client, error) {
			return newMockWorkbenchDAPClient(t, session2State, mainPath), nil
		}
		w.debugGoConfig(w.project.Get(), goRunConfig{
			ID: "rust-bp-test-session2", Name: "Cargo Run Session 2", TypeID: "cargo-run",
			Executable: "cargo", ArgumentsText: "run", WorkingDirectory: ".",
		})
	})
	app.WaitUntil(goLanguageWait, func() bool {
		s := w.goDebugSession()
		if s == nil || s.stopped.Get() == nil {
			return false
		}
		st := s.verification.Get().DataVerified[watchID]
		return st.Verified && st.DataID == "data:account.balance"
	})
	session2State.mu.Lock()
	sawFrame303 := false
	for _, req := range session2State.dataInfoReqs {
		if req.FrameId == 101 || req.VariablesReference == 202 {
			session2State.mu.Unlock()
			t.Fatalf("session 2 sent stale frame/varRef hint from session 1: %+v", req)
		}
		if req.FrameId == 303 && req.Name == "account.balance" {
			sawFrame303 = true
		}
	}
	session2State.mu.Unlock()
	if !sawFrame303 {
		t.Fatal("expected session 2 to resolve watchpoint with fresh frameId 303")
	}

	// Now switch factory to an adapter that does NOT support function/data breakpoints and verify graceful fallback.
	unsupportedState := &mockWorkbenchDAPState{
		caps: dap.Capabilities{
			SupportsConfigurationDoneRequest: true,
			SupportsFunctionBreakpoints:      false,
			SupportsDataBreakpoints:          false,
		},
		frameID: 404,
	}
	app.Post(func() {
		if s := w.goDebugSession(); s != nil {
			s.cancel()
		}
	})
	app.WaitUntil(goLanguageWait, func() bool {
		s := w.goDebugSession()
		return s != nil && !s.active.Get()
	})
	app.Post(func() {
		w.dapClientFactory = func(_ context.Context, _ dapclient.AdapterSpec, _ string, _ dapclient.LaunchOptions) (*dapclient.Client, error) {
			return newMockWorkbenchDAPClient(t, unsupportedState, mainPath), nil
		}
		w.debugGoConfig(w.project.Get(), goRunConfig{
			ID: "rust-bp-test-2", Name: "Cargo Run Fallback", TypeID: "cargo-run",
			Executable: "cargo", ArgumentsText: "run", WorkingDirectory: ".",
		})
	})

	app.WaitUntil(goLanguageWait, func() bool {
		s := w.goDebugSession()
		if s == nil || s.stopped.Get() == nil {
			return false
		}
		v := s.verification.Get()
		return v.Verified[godebug.SourceLine{Path: mainPath, Line: 2}] &&
			!v.FunctionSupported && !v.DataSupported &&
			!v.FunctionVerified[methodID].Verified && !v.DataVerified[watchID].Verified
	})

	// Open Breakpoints dialog and select the method breakpoint to verify unsupported feedback is displayed.
	app.Post(func() { w.openBreakpointsDialog(nil) })
	app.WaitFor("id:debug.breakpoints-dialog >> id:debug.breakpoint.row.method", uiWait)
	app.Press("id:debug.breakpoint.row.method >> text:compute")
	app.WaitFor("id:debug.breakpoint.status >> text:"+locales.For(w.cx).DebugBreakpointMethodUnsupported(), uiWait)
	app.Press("id:debug.breakpoints.close")
	app.WaitForGone("id:debug.breakpoints-dialog", uiWait)

	// Re-enabling an existing disabled field watchpoint on an unsupported adapter must still notify (P2 #4).
	notified := false
	app.Post(func() {
		tree := w.project.Get()
		before := len(tree.notifications.items.Get())
		w.updateFieldWatchpoint(tree, watchID, func(f *fieldWatchpoint) { f.Enabled = false })
		w.watchDebugVariableField(tree, w.goDebugSession(), "account.balance", "balance", 202)
		notified = len(tree.notifications.items.Get()) > before
	})
	app.Settle()
	if !notified {
		t.Fatal("expected unsupported data breakpoint notification when re-enabling an existing disabled watchpoint")
	}
}
