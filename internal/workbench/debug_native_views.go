package workbench

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/go-dap"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	dapclient "github.com/nativeidea-dev/nativeidea/internal/dap"
	"github.com/nativeidea-dev/nativeidea/internal/godebug"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	debugViewVariables   = "variables"
	debugViewConsole     = "console"
	debugViewMemory      = "memory"
	debugViewDisassembly = "disassembly"
	debugViewThreadDump  = "threaddump"

	debugStepOverInstrID = "debug.stepOverInstruction"
	debugStepInInstrID   = "debug.stepIntoInstruction"
	debugStepOutInstrID  = "debug.stepOutInstruction"
)

type nativeDebugViewState struct {
	viewTab *core.Signal[string]

	memoryExpr  *core.Signal[string]
	memoryCount *core.Signal[int]
	memoryDump  *core.Signal[*dapclient.MemoryDump]
	memoryErr   *core.Signal[string]
	memoryBusy  *core.Signal[bool]
	memoryReq   uint64

	disasmRef   *core.Signal[string]
	disasmLines *core.Signal[[]dap.DisassembledInstruction]
	disasmErr   *core.Signal[string]
	disasmBusy  *core.Signal[bool]
	currentPC   *core.Signal[string]
	disasmReq   uint64

	threadDumpText   *core.Signal[string]
	threadDumpErr    *core.Signal[string]
	threadDumpBusy   *core.Signal[bool]
	threadDumpSource *core.Signal[string]
	threadDumpReq    uint64
}

func newNativeDebugViewState(cx *core.Scope, startConsole bool) *nativeDebugViewState {
	initial := debugViewVariables
	if startConsole {
		initial = debugViewConsole
	}
	return &nativeDebugViewState{
		viewTab:          core.NewSignal(cx, initial),
		memoryExpr:       core.NewSignal(cx, ""),
		memoryCount:      core.NewSignal(cx, 256),
		memoryDump:       core.NewSignal[*dapclient.MemoryDump](cx, nil),
		memoryErr:        core.NewSignal(cx, ""),
		memoryBusy:       core.NewSignal(cx, false),
		disasmRef:        core.NewSignal(cx, ""),
		disasmLines:      core.NewSignalFunc(cx, []dap.DisassembledInstruction(nil), nil),
		disasmErr:        core.NewSignal(cx, ""),
		disasmBusy:       core.NewSignal(cx, false),
		currentPC:        core.NewSignal(cx, ""),
		threadDumpText:   core.NewSignal(cx, ""),
		threadDumpErr:    core.NewSignal(cx, ""),
		threadDumpBusy:   core.NewSignal(cx, false),
		threadDumpSource: core.NewSignal(cx, ""),
	}
}

func (s *goDebugSession) ensureNativeState(cx *core.Scope) *nativeDebugViewState {
	if s.native == nil {
		s.native = newNativeDebugViewState(cx, s.consoleTab.GetUntracked())
	}
	return s.native
}

func (s *goDebugSession) activeDebugViewTab() string {
	if s == nil {
		return debugViewVariables
	}
	if s.native != nil {
		tab := s.native.viewTab.Get()
		// Keep legacy consoleTab signal coherent if a test toggled consoleTab directly.
		console := s.consoleTab.Get()
		if console && tab == debugViewVariables {
			return debugViewConsole
		}
		if !console && tab == debugViewConsole {
			return debugViewVariables
		}
		return tab
	}
	if s.consoleTab.Get() {
		return debugViewConsole
	}
	return debugViewVariables
}

func (s *goDebugSession) setDebugViewTab(cx *core.Scope, tab string) {
	if s == nil {
		return
	}
	ns := s.ensureNativeState(cx)
	ns.viewTab.Set(tab)
	s.consoleTab.Set(tab == debugViewConsole)
}

// isNativeDebugSession reports whether the session targets a native DAP adapter
// (C/C++/Rust/Zig/Swift) or advertises DAP readMemory / disassemble capabilities.
func isNativeDebugSession(session *goDebugSession) bool {
	if session == nil {
		return false
	}
	switch session.adapterID {
	case "cpp-codelldb", "rust-codelldb", "zig-codelldb", "swift-lldb":
		return true
	}
	switch session.config.TypeID {
	case "cmake-app", "ctest", "cargo-run", "cargo-test", "zig-run", "zig-test", "swift-run", "swift-test":
		return true
	}
	if client := session.client.Get(); client != nil {
		caps := client.Capabilities()
		if caps.SupportsReadMemoryRequest || caps.SupportsDisassembleRequest {
			return true
		}
	}
	return false
}

// syncNativeDebugFrame updates Disassembly / Memory references whenever a native
// session stops or switches stack frames.
func (w *workbench) syncNativeDebugFrame(tree *projectTree, session *goDebugSession, frame dap.StackFrame) {
	if session == nil || !isNativeDebugSession(session) {
		return
	}
	ns := session.ensureNativeState(w.cx)
	pc := strings.TrimSpace(frame.InstructionPointerReference)
	if pc != "" {
		ns.currentPC.Set(pc)
		ns.disasmRef.Set(pc)
		if strings.TrimSpace(ns.memoryExpr.GetUntracked()) == "" {
			ns.memoryExpr.Set(pc)
		}
		if ns.viewTab.GetUntracked() == debugViewDisassembly {
			w.loadSessionDisassembly(tree, session, pc, 48)
		}
	}
	if ns.viewTab.GetUntracked() == debugViewMemory {
		if expr := strings.TrimSpace(ns.memoryExpr.GetUntracked()); expr != "" {
			w.readSessionMemory(tree, session, expr, ns.memoryCount.GetUntracked())
		}
	}
}

func (w *workbench) readSessionMemory(tree *projectTree, session *goDebugSession, exprOrAddr string, count int) {
	if session == nil {
		return
	}
	client := session.client.Get()
	if client == nil {
		return
	}
	ns := session.ensureNativeState(w.cx)
	exprOrAddr = strings.TrimSpace(exprOrAddr)
	if exprOrAddr == "" {
		ns.memoryErr.Set("Enter a hex address or expression")
		return
	}
	if count <= 0 {
		count = 256
	}
	ns.memoryReq++
	reqID := ns.memoryReq
	frameID := session.frame.GetUntracked()
	ns.memoryBusy.Set(true)
	ns.memoryErr.Set("")

	go func() {
		ctx, cancel := context.WithTimeout(session.ctx, 5*time.Second)
		defer cancel()
		memRef := exprOrAddr
		if !strings.HasPrefix(strings.ToLower(memRef), "0x") && frameID > 0 {
			if eval, err := client.Evaluate(ctx, frameID, exprOrAddr, "watch"); err == nil {
				if strings.TrimSpace(eval.MemoryReference) != "" {
					memRef = strings.TrimSpace(eval.MemoryReference)
				} else if strings.HasPrefix(strings.ToLower(strings.TrimSpace(eval.Result)), "0x") {
					memRef = strings.TrimSpace(eval.Result)
				}
			}
		}
		dump, err := client.ReadMemory(ctx, memRef, 0, count)
		w.cx.Post(func() {
			if !w.debugSessionCurrent(tree, session) || ns.memoryReq != reqID {
				return
			}
			ns.memoryBusy.Set(false)
			if err != nil {
				ns.memoryErr.Set(err.Error())
				return
			}
			copyDump := dump
			ns.memoryDump.Set(&copyDump)
		})
	}()
}

func (w *workbench) loadSessionDisassembly(tree *projectTree, session *goDebugSession, memRef string, count int) {
	if session == nil {
		return
	}
	client := session.client.Get()
	if client == nil {
		return
	}
	ns := session.ensureNativeState(w.cx)
	memRef = strings.TrimSpace(memRef)
	if memRef == "" {
		memRef = strings.TrimSpace(ns.currentPC.GetUntracked())
	}
	if memRef == "" {
		ns.disasmErr.Set("No instruction pointer available")
		return
	}
	if count <= 0 {
		count = 48
	}
	ns.disasmReq++
	reqID := ns.disasmReq
	ns.disasmBusy.Set(true)
	ns.disasmErr.Set("")

	go func() {
		ctx, cancel := context.WithTimeout(session.ctx, 5*time.Second)
		defer cancel()
		insns, err := client.Disassemble(ctx, memRef, 0, -4, count, true)
		w.cx.Post(func() {
			if !w.debugSessionCurrent(tree, session) || ns.disasmReq != reqID {
				return
			}
			ns.disasmBusy.Set(false)
			if err != nil {
				ns.disasmErr.Set(err.Error())
				return
			}
			ns.disasmLines.Set(insns)
		})
	}()
}

func (w *workbench) debugNativeStepActions(paused func(locales.Messages) string) actionCatalog {
	instrStep := func(id, method string, label func(locales.Messages) string) workbenchAction {
		return workbenchAction{
			id: id, label: label, menu: locales.Messages.RunMenu, keyWhen: core.KeyAlways,
			reason: paused,
			run: func() {
				w.goDebugAdvance(godebug.Execution{Method: method, Granularity: "instruction"})
			},
		}
	}
	return actionCatalog{
		instrStep(debugStepOverInstrID, "next", locales.Messages.DebugStepOverInstruction),
		instrStep(debugStepInInstrID, "stepIn", locales.Messages.DebugStepIntoInstruction),
		instrStep(debugStepOutInstrID, "stepOut", locales.Messages.DebugStepOutInstruction),
	}
}

func (w *workbench) debugMemoryView(cx *core.Scope, tree *projectTree, session *goDebugSession) core.Node {
	tr := locales.For(cx)
	ns := session.ensureNativeState(cx)

	readNow := func() {
		w.readSessionMemory(tree, session, ns.memoryExpr.Get(), ns.memoryCount.Get())
	}

	countOptions := []runConfigOption[int]{
		{value: 64, label: func() string { return "64 B" }},
		{value: 128, label: func() string { return "128 B" }},
		{value: 256, label: func() string { return "256 B" }},
		{value: 512, label: func() string { return "512 B" }},
	}

	toolbar := core.View{
		TestID: "debug.memory.toolbar",
		Style: row.Merge(core.Style{
			Gap: 6, Padding: core.Symmetric(4, 8), Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink,
		}),
		StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} },
		Children: []core.Node{
			core.Input{
				TestID:          "debug.memory.address",
				LabelFunc:       tr.DebugMemoryAddress,
				PlaceholderFunc: tr.DebugMemoryAddressPlaceholder,
				Value:           ns.memoryExpr.Get,
				NoAutoCorrect:   true,
				OnChange:        ns.memoryExpr.Set,
				OnSubmit:        func(string) { readNow() },
				Style:           core.Style{Height: core.Pt(24), FontFamily: codeFont, FlexGrow: 1, MinWidth: core.Pt(160), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4},
				StyleFunc:       func() core.Style { return settingsFieldStyle(cx) },
			},
			runConfigSelect(cx, "debug.memory.count", tr.DebugMemoryBytes, ns.memoryCount.Get, func(v int) {
				ns.memoryCount.Set(v)
				if strings.TrimSpace(ns.memoryExpr.Get()) != "" {
					w.readSessionMemory(tree, session, ns.memoryExpr.Get(), v)
				}
			}, countOptions...),
			ui.Button{
				TestID:   "debug.memory.read",
				TextFunc: tr.DebugMemoryRead,
				Variant:  ui.ButtonOutline,
				Size:     ui.SizeSmall,
				Disabled: func() bool { return ns.memoryBusy.Get() || session.client.Get() == nil },
				OnPress:  readNow,
			},
		},
	}

	body := core.Dynamic(func(cx *core.Scope) core.Node {
		if errText := ns.memoryErr.Get(); errText != "" {
			return core.Text{
				TestID:    "debug.memory.error",
				Content:   errText,
				Style:     core.Style{Padding: core.All(10), FontSize: labelSize},
				StyleFunc: ui.Colored(role(cx, "danger")),
			}
		}
		dump := ns.memoryDump.Get()
		if dump == nil || len(dump.Rows) == 0 {
			return core.Text{
				TestID:      "debug.memory.empty",
				ContentFunc: tr.DebugMemoryEmpty,
				Style:       core.Style{Padding: core.All(12), FontSize: labelSize},
				StyleFunc:   ui.Colored(role(cx, "textMuted")),
			}
		}
		rows := make([]core.Node, 0, len(dump.Rows)+1)
		rows = append(rows, core.Text{
			TestID:    "debug.memory.header",
			Content:   fmt.Sprintf("Base %s · %d bytes", dump.Address, len(dump.Data)),
			Style:     core.Style{FontFamily: codeFont, FontSize: labelSize, Padding: core.Edges{Bottom: 4}},
			StyleFunc: ui.Colored(role(cx, "textMuted")),
		})
		for idx, r := range dump.Rows {
			lineText := fmt.Sprintf("%s   %s   |%s|", r.Address, r.Hex, r.ASCII)
			rows = append(rows, core.Text{
				TestID:  "debug.memory.row." + strconv.Itoa(idx),
				Content: lineText,
				Style:   core.Style{FontFamily: codeFont, FontSize: labelSize, LineHeight: 18},
			})
		}
		return core.Scroll{
			TestID: "debug.memory.scroll",
			Style:  fill,
			Children: []core.Node{
				core.View{Style: core.Style{Padding: core.All(8), Gap: 2}, Children: rows},
			},
		}
	})

	return core.View{
		TestID:    "debug.memory-view",
		Role:      core.RoleRegion,
		LabelFunc: tr.DebugMemory,
		Style:     fill,
		Children:  []core.Node{toolbar, body},
	}
}

func (w *workbench) debugDisassemblyView(cx *core.Scope, tree *projectTree, session *goDebugSession) core.Node {
	tr := locales.For(cx)
	ns := session.ensureNativeState(cx)

	refresh := func() {
		w.loadSessionDisassembly(tree, session, ns.disasmRef.Get(), 48)
	}

	stepButton := func(id string, icon glyph, label func() string) base.Button {
		b := iconButton(cx, id, label, icon, 24, func() { w.runAction(id) })
		b.Disabled = func() bool {
			return session.stopped.Get() == nil || session.client.Get() == nil
		}
		b.StyleFunc = func() core.Style {
			st := hoverStyle(cx)
			if b.Disabled() {
				st.Opacity = core.Alpha(.42)
			}
			return st
		}
		return b
	}

	toolbar := core.View{
		TestID: "debug.disassembly.toolbar",
		Style: row.Merge(core.Style{
			Gap: 6, Padding: core.Symmetric(4, 8), Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink,
		}),
		StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} },
		Children: []core.Node{
			stepButton(debugStepOverInstrID, icons.StepOver, tr.DebugStepOverInstruction),
			stepButton(debugStepInInstrID, icons.StepInto, tr.DebugStepIntoInstruction),
			stepButton(debugStepOutInstrID, icons.StepOut, tr.DebugStepOutInstruction),
			core.Input{
				TestID:          "debug.disassembly.address",
				LabelFunc:       tr.DebugDisassemblyAddress,
				PlaceholderFunc: tr.DebugDisassemblyAddressPlaceholder,
				Value:           ns.disasmRef.Get,
				NoAutoCorrect:   true,
				OnChange:        ns.disasmRef.Set,
				OnSubmit:        func(string) { refresh() },
				Style:           core.Style{Height: core.Pt(24), FontFamily: codeFont, FlexGrow: 1, MinWidth: core.Pt(140), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4},
				StyleFunc:       func() core.Style { return settingsFieldStyle(cx) },
			},
			ui.Button{
				TestID:   "debug.disassembly.refresh",
				TextFunc: tr.DebugDisassemblyRefresh,
				Variant:  ui.ButtonOutline,
				Size:     ui.SizeSmall,
				Disabled: func() bool { return ns.disasmBusy.Get() || session.client.Get() == nil },
				OnPress:  refresh,
			},
		},
	}

	body := core.Dynamic(func(cx *core.Scope) core.Node {
		if errText := ns.disasmErr.Get(); errText != "" {
			return core.Text{
				TestID:    "debug.disassembly.error",
				Content:   errText,
				Style:     core.Style{Padding: core.All(10), FontSize: labelSize},
				StyleFunc: ui.Colored(role(cx, "danger")),
			}
		}
		insns := ns.disasmLines.Get()
		if len(insns) == 0 {
			return core.Text{
				TestID:      "debug.disassembly.empty",
				ContentFunc: tr.DebugDisassemblyEmpty,
				Style:       core.Style{Padding: core.All(12), FontSize: labelSize},
				StyleFunc:   ui.Colored(role(cx, "textMuted")),
			}
		}
		pc := strings.ToLower(strings.TrimSpace(ns.currentPC.Get()))
		rows := make([]core.Node, 0, len(insns))
		for idx, insn := range insns {
			isCurrent := pc != "" && strings.EqualFold(strings.TrimSpace(insn.Address), pc)
			if insn.Symbol != "" {
				rows = append(rows, core.Text{
					Content:   insn.Symbol + ":",
					Style:     core.Style{FontFamily: codeFont, FontSize: labelSize, FontWeight: ui.Semibold, Padding: core.Edges{Top: 4}},
					StyleFunc: ui.Colored(role(cx, "strong")),
				})
			}
			marker := "  "
			if isCurrent {
				marker = "▶ "
			}
			bytesCol := strings.TrimSpace(insn.InstructionBytes)
			if bytesCol != "" {
				bytesCol = fmt.Sprintf("%-18s ", bytesCol)
			}
			lineText := fmt.Sprintf("%s%s  %s%s", marker, insn.Address, bytesCol, insn.Instruction)
			rowStyle := core.Style{
				FontFamily: codeFont, FontSize: labelSize, LineHeight: 18, Padding: core.Symmetric(1, 6), CornerRadius: 3,
			}
			cur := isCurrent
			rows = append(rows, core.View{
				TestID: "debug.disassembly.row." + strconv.Itoa(idx),
				Style:  rowStyle,
				StyleFunc: func() core.Style {
					if cur {
						return core.Style{Background: role(cx, "selection")()}
					}
					return core.Style{}
				},
				Children: []core.Node{
					core.Text{Content: lineText, Style: core.Style{FontFamily: codeFont, FontSize: labelSize}},
				},
			})
		}
		return core.Scroll{
			TestID: "debug.disassembly.scroll",
			Style:  fill,
			Children: []core.Node{
				core.View{Style: core.Style{Padding: core.All(8), Gap: 1}, Children: rows},
			},
		}
	})

	return core.View{
		TestID:    "debug.disassembly-view",
		Role:      core.RoleRegion,
		LabelFunc: tr.DebugDisassembly,
		Style:     fill,
		Children:  []core.Node{toolbar, body},
	}
}

func (w *workbench) captureDebugThreadDump(tree *projectTree, session *goDebugSession) {
	if tree == nil || session == nil {
		return
	}
	ns := session.ensureNativeState(w.cx)
	if tree.root == nil {
		return
	}
	if err := tree.root.RequireTrust(); err != nil {
		ns.threadDumpErr.Set(err.Error())
		session.setDebugViewTab(w.cx, debugViewThreadDump)
		return
	}
	if tree.tools == nil {
		ns.threadDumpErr.Set(locales.For(w.cx).ServicesThreadDumpUnavailable())
		session.setDebugViewTab(w.cx, debugViewThreadDump)
		return
	}
	ns.threadDumpReq++
	reqID := ns.threadDumpReq
	ns.threadDumpBusy.Set(true)
	ns.threadDumpErr.Set("")
	session.setDebugViewTab(w.cx, debugViewThreadDump)

	pid := session.jvmProcessID()
	rootPath := tree.root.Path
	jdkHome := w.effectiveJavaHome(rootPath)
	isSpring := session.config.TypeID == "spring-boot"
	cfgID := session.config.ID
	cfgName := session.config.Name
	argsText := session.config.ArgumentsText
	envText := session.config.GenericEnvironment
	outputText := plainRunOutput(session.output.GetUntracked())
	active := session.active.GetUntracked()

	ctx := session.ctx
	if ctx == nil {
		ctx = tree.tools
	}
	go func() {
		baseURL := ""
		if isSpring {
			args, _ := parseRunArguments(argsText)
			env, _ := parseRunEnvironment(envText)
			info := workspace.ResolveSpringBootService(rootPath, cfgID, cfgName, args, env, outputText, active)
			baseURL = info.BaseURL
		}
		dump, source, err := workspace.CaptureThreadDump(ctx, workspace.CaptureThreadDumpOptions{
			PID:             pid,
			JDKHome:         jdkHome,
			ActuatorBaseURL: baseURL,
		})
		w.cx.Post(func() {
			if (tree.ctx != nil && tree.ctx.Err() != nil) || ns.threadDumpReq != reqID {
				return
			}
			ns.threadDumpBusy.Set(false)
			if err != nil {
				ns.threadDumpErr.Set(locales.For(w.cx).ServicesThreadDumpFailed(w.reason(err)))
				return
			}
			ns.threadDumpSource.Set(source)
			ns.threadDumpText.Set(dump)
		})
	}()
}

func (w *workbench) debugThreadDumpView(cx *core.Scope, tree *projectTree, session *goDebugSession) core.Node {
	tr := locales.For(cx)
	ns := session.ensureNativeState(cx)
	toolbar := core.View{
		Role:  core.RoleToolbar,
		Style: row.Merge(core.Style{Gap: 6, Padding: core.Symmetric(4, 8), Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink}),
		StyleFunc: func() core.Style {
			return core.Style{Background: role(cx, "raised")(), BorderColor: role(cx, "line")()}
		},
		Children: []core.Node{
			core.Text{ContentFunc: tr.ServicesThreadDump, Style: core.Style{FontWeight: ui.Semibold, FontSize: labelSize}},
			core.Text{
				ContentFunc: func() string {
					if ns.threadDumpBusy.Get() {
						return tr.ServicesThreadDumpCapturing()
					}
					if src := ns.threadDumpSource.Get(); src != "" {
						return "(" + src + ")"
					}
					return ""
				},
				StyleFunc: func() core.Style { return w.textStyle(labelSize).Merge(core.Style{Color: role(cx, "textMuted")()}) },
			},
			core.View{Style: fill},
			iconButton(cx, "debug.threaddump.refresh", tr.Refresh, icons.Refresh, 24, func() { w.captureDebugThreadDump(tree, session) }),
		},
	}
	return core.View{
		TestID:    "debug.threaddump-view",
		Role:      core.RoleRegion,
		LabelFunc: tr.ServicesThreadDump,
		Style:     fill,
		Children: []core.Node{
			toolbar,
			notice(cx, "debug.threaddump.error", ns.threadDumpErr),
			core.Scroll{
				TestID: "debug.threaddump.scroll",
				Style:  fill.Merge(core.Style{Padding: core.All(10)}),
				Children: []core.Node{
					core.Text{
						TestID: "debug.threaddump.text",
						ContentFunc: func() string {
							if txt := ns.threadDumpText.Get(); txt != "" {
								return txt
							}
							if ns.threadDumpBusy.Get() {
								return tr.ServicesThreadDumpCapturing()
							}
							return tr.ServicesThreadDumpUnavailable()
						},
						Selectable: core.SelectableOn,
						Style:      core.Style{FontFamily: codeFont, FontSize: labelSize, LineHeight: 18},
					},
				},
			},
		},
	}
}
