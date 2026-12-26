package workbench

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/go-dap"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"

	dapclient "github.com/nativeidea-dev/nativeidea/internal/dap"
	"github.com/nativeidea-dev/nativeidea/internal/godebug"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/toolchain"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	debugPaneID        = "debug"
	debugGoID          = "run.debug"
	toggleBreakpointID = "debug.toggleBreakpoint"
	debugContinueID    = "debug.resume"
	debugStepOverID    = "debug.stepOver"
	debugStepInID      = "debug.stepInto"
	debugStepOutID     = "debug.stepOut"
	debugPauseID       = "debug.pause"
	debugRerunID       = "debug.rerun"
	debugShowPointID   = "debug.showExecutionPoint"
	debugRunToID       = "debug.runToCursor"
	debugForceRunToID  = "debug.forceRunToCursor"
	debugForceOverID   = "debug.forceStepOver"
	debugForceInID     = "debug.forceStepInto"
	debugSmartInID     = "debug.smartStepInto"
	debugEvaluateID    = "debug.evaluate"
)

type projectDebug struct {
	session            *core.Signal[*goDebugSession]
	tabs               *core.Signal[[]*goDebugSession]
	muted              *core.Signal[bool]
	breakpointRevision uint64
	fieldWatchHints    map[string]fieldWatchHint
	bpSyncStop         func() bool
	bpSyncPending      bool
}

type goDebugSession struct {
	executionConsole
	config            goRunConfig
	isJavaScript      bool
	adapterID         string
	ctx               context.Context
	cmdPID            atomic.Int64 // Controlled debuggee PID from DAP ProcessEvent ONLY; cleared on exit.
	jvmPID            atomic.Int64 // Read-only JVM PID parsed from stdout banner (for jstack/jcmd ONLY; NEVER killed).
	finished          atomic.Bool
	gracefulExiting   atomic.Bool
	managedInServices bool
	client            *core.Signal[*godebug.Client]
	evaluateOverride  func(expression, mode string) (dap.Variable, error)
	verification      *core.Signal[godebug.BreakpointVerification]
	status            *core.Signal[string]
	stopped           *core.Signal[*goDebugStop]
	lastStop          *core.Signal[*goDebugStop]
	vars              *core.Signal[[]dap.Variable]
	frame             *core.Signal[int]
	active            *core.Signal[bool]
	stopping          *core.Signal[bool]
	consoleTab        *core.Signal[bool]
	native            *nativeDebugViewState
	pinned            *core.Signal[bool]
	missingDebugpy    *core.Signal[string]
	missingAdapter    *core.Signal[*dapclient.MissingAdapterError]
	cancel            context.CancelFunc
	done              chan struct{}
	onFinished        func()
	root              string
	frameRequest      uint64
}

func (s *goDebugSession) processID() int {
	if s == nil || s.finished.Load() {
		return 0
	}
	return int(s.cmdPID.Load())
}

func (s *goDebugSession) jvmProcessID() int {
	if s == nil || s.finished.Load() {
		return 0
	}
	if pid := int(s.jvmPID.Load()); pid > 0 {
		return pid
	}
	return int(s.cmdPID.Load())
}

func (s *goDebugSession) markFinished() {
	if s == nil {
		return
	}
	wasFinished := s.finished.Swap(true)
	s.cmdPID.Store(0)
	s.jvmPID.Store(0)
	s.gracefulExiting.Store(false)
	if !wasFinished && s.onFinished != nil {
		s.onFinished()
	}
}

func (s *goDebugSession) stopOrForceKill() {
	if s == nil || !s.active.Get() {
		return
	}
	if s.stopping != nil && s.stopping.Get() {
		pid := s.processID()
		if pid > 0 {
			go func() { _ = workspace.ForceKillProcess(pid) }()
		}
		if s.cancel != nil {
			s.cancel()
		}
		return
	}
	if s.stopping != nil {
		s.stopping.Set(true)
	}
	if s.cancel != nil {
		s.cancel()
	}
}

func (s *goDebugSession) gracefulExit(ownerCtx context.Context, baseURL string, onNotice func(string)) {
	if s == nil || !s.active.Get() {
		return
	}
	if !s.gracefulExiting.CompareAndSwap(false, true) {
		return
	}
	if s.stopping != nil {
		s.stopping.Set(true)
	}
	if baseURL != "" && workspace.IsLoopbackURL(baseURL) {
		cancel := s.cancel
		parent := ownerCtx
		if parent == nil {
			parent = context.Background()
		}
		go func() {
			defer s.gracefulExiting.Store(false)
			reqCtx, reqCancel := context.WithTimeout(parent, 2*time.Second)
			defer reqCancel()
			if err := workspace.RequestActuatorShutdown(reqCtx, baseURL); err != nil {
				if onNotice != nil {
					onNotice(fmt.Sprintf("Graceful shutdown fallback (%v); sending termination signal…\n", err))
				}
				if cancel != nil {
					cancel()
				}
			}
		}()
		return
	}
	s.gracefulExiting.Store(false)
	if s.cancel != nil {
		s.cancel()
	}
}

type goDebugStop struct {
	thread, stoppedThread int
	reason                string
	threads               []dap.Thread
	frames                []dap.StackFrame
}

func newProjectDebug(cx *core.Scope) *projectDebug {
	return &projectDebug{
		session: core.NewSignal(cx, (*goDebugSession)(nil)),
		tabs:    core.NewSignalFunc(cx, []*goDebugSession(nil), slices.Equal),
		muted:   core.NewSignal(cx, false),
	}
}

func (w *workbench) debugActions(projectRequired, editorRequired func(locales.Messages) string) actionCatalog {
	paused := func(tr locales.Messages) string {
		if s := w.goDebugSession(); s != nil && s.active.Get() && s.client.Get() != nil && s.stopped.Get() != nil {
			return ""
		}
		return tr.DebuggerRunningRequired()
	}
	step := func(id, key, method string, force bool, label func(locales.Messages) string) workbenchAction {
		return workbenchAction{id: id, shortcut: key, label: label, menu: locales.Messages.RunMenu, keyWhen: core.KeyAlways,
			reason: paused, run: func() {
				w.goDebugAdvance(godebug.Execution{Method: method, IgnoreBreakpoints: force})
			}}
	}
	runTo := func(id, key string, force bool, label func(locales.Messages) string) workbenchAction {
		return workbenchAction{id: id, shortcut: key, label: label, menu: locales.Messages.RunMenu, keyWhen: core.KeyAlways,
			reason: func(tr locales.Messages) string {
				if why := paused(tr); why != "" {
					return why
				}
				if why := editorRequired(tr); why != "" {
					return why
				}
				b := w.active.Get()
				if !filepath.IsLocal(b.path.Get()) {
					return tr.RequiresRunnableFile()
				}
				return ""
			}, run: func() {
				b := w.active.Get()
				w.runDebugToLine(b.path.Get(), b.caret.Get().Line, force)
			}}
	}
	return append(actionCatalog{
		{id: debugGoID, label: locales.Messages.Debug, menu: locales.Messages.RunMenu, shortcut: "ctrl+d", keyWhen: core.KeyAlways,
			reason: func(tr locales.Messages) string {
				if reason := w.selectedRunConfigRequired(tr); reason != "" {
					return reason
				}
				c := w.selectedRunConfig(w.project.Get())
				if option, ok := runConfigTypeOption(c.TypeID); ok && option.debugOnly {
					if c.TypeID != "go-remote" && c.TypeID != "python-remote" && c.TypeID != "python-debug-server" && !isJSDebugRunConfig(c) && !isUnifiedDAPRunConfig(c) {
						return tr.RunConfigDebugTypeUnavailable()
					}
					if runConfigInvalid(c) {
						return tr.RunConfigInvalid()
					}
					return ""
				}
				if isJSDebugRunConfig(c) || isPythonRunConfig(c) || isPythonTestConfig(c) || isUnifiedDAPRunConfig(c) {
					if runConfigInvalid(c) {
						return tr.RunConfigInvalid()
					}
					return ""
				}
				if c.TypeID != "" || c.NoDebug || c.Task.Kind == workspace.GoBuild {
					return tr.RequiresDebugConfiguration()
				}
				if reason := w.runTargetDebugReason(w.currentProjectRoot(), c, tr); reason != "" {
					return reason
				}
				return ""
			}, run: w.startGoDebug},
		{id: toggleBreakpointID, label: locales.Messages.ToggleBreakpoint, menu: locales.Messages.RunMenu, shortcut: "mod+f8", keyWhen: core.KeyAlways,
			reason: func(tr locales.Messages) string {
				if why := editorRequired(tr); why != "" {
					return why
				}
				if !filepath.IsLocal(w.active.Get().path.Get()) {
					return tr.RequiresGoFile()
				}
				return ""
			}, editorOnly: true, run: w.toggleGoBreakpoint},
		{id: debugViewBreakpointsID, label: locales.Messages.DebugBreakpoints, menu: locales.Messages.RunMenu, shortcut: "mod+shift+f8", keyWhen: core.KeyAlways,
			reason: projectRequired, run: func() { w.openBreakpointsDialog(nil) }},
		step(debugContinueID, "f9", "continue", false, locales.Messages.Resume),
		step(debugStepOverID, "f8", "next", false, locales.Messages.StepOver),
		step(debugStepInID, "f7", "stepIn", false, locales.Messages.StepInto),
		step(debugStepOutID, "shift+f8", "stepOut", false, locales.Messages.StepOut),
		step(debugForceOverID, "alt+shift+f8", "next", true, locales.Messages.DebugForceStepOver),
		step(debugForceInID, "alt+shift+f7", "stepIn", false, locales.Messages.DebugForceStepInto),
		// Delve does not advertise step-in targets. The reference falls back to Step Into.
		step(debugSmartInID, "shift+f7", "stepIn", false, locales.Messages.DebugSmartStepInto),
		runTo(debugRunToID, "alt+f9", false, locales.Messages.DebugRunToCursor),
		runTo(debugForceRunToID, "mod+alt+f9", true, locales.Messages.DebugForceRunToCursor),
		{id: debugEvaluateID, label: locales.Messages.DebugEvaluateAction, menu: locales.Messages.RunMenu,
			shortcut: "alt+f8", keyWhen: core.KeyAlways, reason: func(tr locales.Messages) string {
				if s := w.goDebugSession(); s != nil && s.active.Get() {
					return ""
				}
				return tr.NoActiveExecution()
			}, run: func() { w.openDialog.Set(debugEvaluateID) }},
		{id: debugPauseID, label: locales.Messages.DebugPause, menu: locales.Messages.RunMenu, reason: func(tr locales.Messages) string {
			if s := w.goDebugSession(); s != nil && s.active.Get() && s.client.Get() != nil && s.stopped.Get() == nil {
				return ""
			}
			return tr.NoActiveExecution()
		}, run: w.pauseGoDebug},
		{id: debugRerunID, label: locales.Messages.Rerun, menu: locales.Messages.RunMenu, reason: func(tr locales.Messages) string {
			if why := projectRequired(tr); why != "" {
				return why
			}
			if w.goDebugSession() == nil {
				return tr.NoExecution()
			}
			return ""
		}, run: func() {
			tree, current := w.project.Get(), w.goDebugSession()
			w.launchGoDebug(tree, current.config, current)
		}},
		{id: debugShowPointID, label: locales.Messages.DebugShowPoint, shortcut: "alt+f10", keyWhen: core.KeyAlways,
			menu: locales.Messages.RunMenu, reason: func(tr locales.Messages) string {
				if s := w.goDebugSession(); s != nil {
					if stop := s.stopped.Get(); stop != nil && len(stop.frames) > 0 {
						return ""
					}
				}
				return tr.DebuggerRunningRequired()
			}, run: w.showDebugExecutionPoint},
	}, w.debugNativeStepActions(paused)...)
}

func (w *workbench) goDebugSession() *goDebugSession {
	if tree := w.project.Get(); tree != nil {
		return tree.debug.session.Get()
	}
	return nil
}

func (w *workbench) toggleGoBreakpoint() {
	tree, b := w.project.Get(), w.active.Get()
	if tree == nil || b == nil {
		return
	}
	path, line := b.path.Get(), b.caret.Get().Line
	w.toggleGoBreakpointAt(tree, path, line)
}

func (w *workbench) isDebuggableFilePath(tree *projectTree, path string) bool {
	if tree == nil || !filepath.IsLocal(path) {
		return false
	}
	ft := w.fileTypes.Get()[tree.root.Path].Detect(path, "")
	lang := strings.ToLower(strings.TrimSpace(editorLanguage(ft)))
	if lang == "" {
		return false
	}
	switch lang {
	case "vue", "svelte", "astro":
		return true
	}
	for _, spec := range w.debugAdapterRegistry().Specs() {
		for _, supported := range spec.Languages {
			if strings.EqualFold(supported, lang) || strings.EqualFold(supported, ft) {
				return true
			}
		}
	}
	return false
}

func (w *workbench) handleDebugSessionTerminated(tree *projectTree) {
	if tree == nil {
		return
	}
	w.clearFieldWatchHints(tree, nil)
	w.tryActivatePendingToolsAsync()
	if !w.effectiveDebuggerGeneralPreferences(tree.root.Path).HideOnTermination {
		return
	}
	for _, s := range tree.debug.tabs.Get() {
		if s.active.Get() {
			return
		}
	}
	w.hideDock(tree, debugPaneID)
}

func (w *workbench) toggleGoBreakpointAt(tree *projectTree, path string, line int) {
	if !filepath.IsLocal(path) || line < 0 {
		return
	}
	breakpoints := w.breakpoints.Get()
	next := maps.Clone(breakpoints)
	files := maps.Clone(next[tree.root.Path])
	if files == nil {
		files = make(map[string][]int)
	}
	lines := slices.Clone(files[path])
	if i := slices.Index(lines, line); i >= 0 {
		lines = slices.Delete(lines, i, i+1)
		w.clearBreakpointCondition(tree, path, line)
		w.clearLineBreakpointProps(tree, path, line)
	} else {
		if !w.effectiveDebuggerGeneralPreferences(tree.root.Path).BreakpointsAnyFile && !w.isDebuggableFilePath(tree, path) {
			tr := locales.For(w.cx)
			w.notifyGroup(tree, notificationRun, icons.Info, tr.SettingsDebuggerBreakpointNotAllowedTitle(), tr.SettingsDebuggerBreakpointNotAllowedBody())
			return
		}
		lines = append(lines, line)
		slices.Sort(lines)
	}
	files[path] = lines
	next[tree.root.Path] = files
	w.storeSetting(w.breakpoints.Set(next))
	w.updateDebugBreakpoints(tree)
}

func breakpointConditionKey(path string, line int) string {
	return path + ":" + strconv.Itoa(line)
}

func (w *workbench) breakpointCondition(tree *projectTree, path string, line int) string {
	if tree == nil {
		return ""
	}
	return w.breakpointConditions.Get()[tree.root.Path][breakpointConditionKey(path, line)]
}

func (w *workbench) setBreakpointCondition(tree *projectTree, path string, line int, condition string) {
	w.storeBreakpointCondition(tree, path, line, condition, false)
}

func (w *workbench) storeBreakpointCondition(tree *projectTree, path string, line int, condition string, debounced bool) {
	if tree == nil || !filepath.IsLocal(path) || line < 0 {
		return
	}
	all := maps.Clone(w.breakpointConditions.Get())
	if all == nil {
		all = make(map[string]map[string]string)
	}
	proj := maps.Clone(all[tree.root.Path])
	if proj == nil {
		proj = make(map[string]string)
	}
	key := breakpointConditionKey(path, line)
	if strings.TrimSpace(condition) == "" {
		delete(proj, key)
	} else {
		proj[key] = condition
	}
	if len(proj) == 0 {
		delete(all, tree.root.Path)
	} else {
		all[tree.root.Path] = proj
	}
	w.storeSetting(w.breakpointConditions.Set(all))
	if debounced {
		w.scheduleDebugBreakpointSync(tree)
	} else {
		w.updateDebugBreakpoints(tree)
	}
}

func (w *workbench) clearBreakpointCondition(tree *projectTree, path string, line int) {
	if tree == nil {
		return
	}
	all := w.breakpointConditions.Get()
	proj := all[tree.root.Path]
	key := breakpointConditionKey(path, line)
	if _, exists := proj[key]; !exists {
		return
	}
	nextAll := maps.Clone(all)
	nextProj := maps.Clone(proj)
	delete(nextProj, key)
	if len(nextProj) == 0 {
		delete(nextAll, tree.root.Path)
	} else {
		nextAll[tree.root.Path] = nextProj
	}
	w.storeSetting(w.breakpointConditions.Set(nextAll))
}

const debugBreakpointSyncDebounce = 250 * time.Millisecond

func (w *workbench) scheduleDebugBreakpointSync(tree *projectTree) {
	if tree == nil || w.cx == nil {
		return
	}
	if tree.debug.bpSyncStop != nil {
		tree.debug.bpSyncStop()
		tree.debug.bpSyncStop = nil
	}
	tree.debug.bpSyncPending = true
	w.cx.Run(func() {
		tree.debug.bpSyncStop = w.cx.AfterFunc(debugBreakpointSyncDebounce, func() {
			tree.debug.bpSyncStop = nil
			if !tree.debug.bpSyncPending {
				return
			}
			tree.debug.bpSyncPending = false
			if w.project.GetUntracked() == tree {
				w.updateDebugBreakpoints(tree)
			}
		})
	})
}

func (w *workbench) flushDebugBreakpointSync(tree *projectTree) {
	if tree == nil || !tree.debug.bpSyncPending {
		return
	}
	if tree.debug.bpSyncStop != nil {
		tree.debug.bpSyncStop()
		tree.debug.bpSyncStop = nil
	}
	tree.debug.bpSyncPending = false
	w.updateDebugBreakpoints(tree)
}

func (w *workbench) updateDebugBreakpoints(tree *projectTree) {
	if tree == nil {
		return
	}
	if tree.debug.bpSyncStop != nil {
		tree.debug.bpSyncStop()
		tree.debug.bpSyncStop = nil
	}
	tree.debug.bpSyncPending = false
	tree.debug.breakpointRevision++
	for _, session := range tree.debug.tabs.Get() {
		if client := session.client.Get(); client != nil && session.active.Get() {
			w.syncDebugBreakpoints(tree, session, client)
		}
	}
}

func (w *workbench) syncDebugBreakpoints(tree *projectTree, session *goDebugSession, client *godebug.Client) {
	activeFrameID := 0
	if session.stopped.GetUntracked() != nil {
		activeFrameID = session.frame.GetUntracked()
	}
	draft := w.captureDebugBreakpoints(tree, session, activeFrameID)
	snapshot := draft.snapshot(session.root)
	go func() {
		ctx, cancel := context.WithTimeout(session.ctx, 4*time.Second)
		defer cancel()
		err := client.UpdateBreakpoints(ctx, snapshot)
		verification := client.BreakpointVerification()
		w.cx.Post(func() {
			if w.debugSessionCurrent(tree, session) && session.active.Get() && tree.debug.breakpointRevision == snapshot.Revision {
				if err != nil {
					w.reportDebugError(tree, session, err)
				} else if verification.Revision == snapshot.Revision {
					session.verification.Set(verification)
				}
			}
		})
	}()
}

func (w *workbench) toggleDebugMute(tree *projectTree) {
	tree.debug.muted.Set(!tree.debug.muted.Get())
	w.updateDebugBreakpoints(tree)
}

func (w *workbench) reportDebugError(tree *projectTree, session *goDebugSession, err error) {
	message := locales.DebugFailed(w.cx, err.Error())
	session.status.Set(message)
	w.notifyGroup(tree, notificationRun, icons.Error, locales.Debug(w.cx), err.Error())
}

func (w *workbench) debuggerDecorations(cx *core.Scope, b *buffer) []editor.Decoration {
	_, line, ok := w.debugFrameFor(b)
	if !ok {
		return nil
	}
	p := editor.Position{Line: line}
	return []editor.Decoration{{Range: editor.Range{Start: p, End: p}, LineStyle: core.Style{Background: role(cx, "debugLine")()}}}
}

func (w *workbench) debugFrameFor(b *buffer) (*goDebugSession, int, bool) {
	tree := w.bufferProjectTree(b)
	var session *goDebugSession
	if tree != nil {
		session = tree.debug.session.Get()
	}
	if session != nil {
		stop, selected := session.stopped.Get(), session.frame.Get()
		if stop != nil && selected != 0 {
			path := filepath.Join(session.root, b.path.Get())
			for _, frame := range stop.frames {
				if frame.Id == selected && frame.Line > 0 && frame.Source != nil && filepath.Clean(frame.Source.Path) == path {
					return session, frame.Line - 1, true
				}
			}
		}
	}
	return nil, 0, false
}

func (w *workbench) startGoDebug() {
	tree := w.project.Get()
	if tree != nil {
		w.debugGoConfig(tree, w.selectedRunConfig(tree))
	}
}

func (w *workbench) debugGoConfig(tree *projectTree, config goRunConfig) {
	if reason := w.runTargetDebugReason(tree.root.Path, config, locales.For(w.cx)); reason != "" {
		w.notifyGroup(tree, notificationRun, icons.Warning, config.Name, reason)
		return
	}
	if (config.TypeID == "go-remote" || isJSDebugRunConfig(config) || isPythonConfig(config) || isUnifiedDAPRunConfig(config)) && runConfigInvalid(config) {
		w.notifyGroup(tree, notificationRun, icons.Warning, config.Name, locales.RunConfigInvalid(w.cx))
		return
	}
	if option, ok := runConfigTypeOption(config.TypeID); ok && option.debugOnly && config.TypeID != "go-remote" && config.TypeID != "python-remote" && config.TypeID != "python-debug-server" && !isJSDebugRunConfig(config) && !isUnifiedDAPRunConfig(config) {
		w.notifyGroup(tree, notificationRun, icons.Warning, config.Name, locales.RunConfigDebugTypeUnavailable(w.cx))
		return
	}
	w.launchGoDebug(tree, config, nil)
}

func (w *workbench) debugSessionCurrent(tree *projectTree, session *goDebugSession) bool {
	return w.project.Get() == tree && slices.Contains(tree.debug.tabs.Get(), session)
}

func (w *workbench) launchGoDebug(tree *projectTree, config goRunConfig, replace *goDebugSession) {
	if tree == nil || tree.tools == nil || w.project.Get() != tree {
		return
	}
	if w.confirmRunRerun(tree, config, true, func() {
		w.launchGoDebugNow(tree, config, replace)
	}) {
		return
	}
	w.launchGoDebugNow(tree, config, replace)
}

func (w *workbench) launchGoDebugNow(tree *projectTree, config goRunConfig, replace *goDebugSession) {
	if isRemoteDebuggableTargetConfig(config) {
		if target, remote, err := w.runTargetForConfig(tree.root.Path, config); err == nil && remote {
			w.launchRemoteTargetDebugNow(tree, config, target, replace)
			return
		}
	}
	if isJSDebugRunConfig(config) {
		w.launchJSDebugNow(tree, config, replace)
		return
	}
	if isUnifiedDAPRunConfig(config) {
		w.launchUnifiedDAPNow(tree, config, replace)
		return
	}
	w.recordRunConfiguration(tree, config)
	debug := tree.debug
	tabs := slices.Clone(debug.tabs.Get())
	if replace == nil {
		for _, tab := range tabs {
			if !tab.active.Get() && !tab.pinned.Get() && sameRunConfig(config, tab.config) {
				replace = tab
				break
			}
		}
	}
	cx, tr := w.cx, locales.For(w.cx)
	runPreferences := w.effectiveRunPreferences(tree.root.Path)
	processOwner := workspace.WithProcessTerminationTimeout(tree.tools,
		time.Duration(runPreferences.TerminationTimeout)*time.Millisecond)
	ctx, cancel := context.WithCancel(processOwner)
	console := newExecutionConsole(cx)
	console.applyPreferences(w.effectiveConsolePreferences(tree.root.Path))
	console.onOutput = w.pluginRunOutputTap(config)
	status := tr.DebugBuilding()
	if config.TypeID == "python-debug-server" {
		status = tr.DebugListeningPython()
	} else if config.TypeID == "go-remote" || config.TypeID == "python-remote" {
		status = tr.ExecutionConnecting()
	} else if isPythonConfig(config) {
		status = tr.DebugStartingPython()
	}
	managedInServices := w.isManagedInServices(tree, config)
	sessionID := config.ID
	if sessionID == "" {
		sessionID = config.Name
	}
	session := &goDebugSession{
		config: config, ctx: ctx, executionConsole: console, managedInServices: managedInServices,
		status: core.NewSignal(cx, status), active: core.NewSignal(cx, true), stopping: core.NewSignal(cx, false),
		client: core.NewSignal(cx, (*godebug.Client)(nil)), stopped: core.NewSignal(cx, (*goDebugStop)(nil)),
		verification: core.NewSignalFunc(cx, godebug.BreakpointVerification{}, nil),
		lastStop:     core.NewSignal(cx, (*goDebugStop)(nil)),
		vars:         core.NewSignalFunc(cx, []dap.Variable(nil), nil), frame: core.NewSignal(cx, 0),
		consoleTab: core.NewSignal(cx, true), pinned: core.NewSignal(cx, runPreferences.PinTabs),
		missingDebugpy: core.NewSignal(cx, ""), cancel: cancel,
		done: make(chan struct{}),
	}
	if i := slices.Index(tabs, replace); i >= 0 {
		replace.cancel()
		session.pinned.Set(replace.pinned.Get())
		if replace.softWrapOverride.Get() {
			session.softWrapOverride.Set(true)
			session.softWrap.Set(replace.softWrap.Get())
		}
		tabs[i] = session
	} else {
		tabs = append(tabs, session)
	}
	cx.Batch(func() {
		debug.tabs.Set(tabs)
		debug.session.Set(session)
		if managedInServices && tree.services != nil {
			tree.services.attachDebugSession(session)
			tree.services.selectNode(servicesRunNodeID(sessionID))
		}
	})
	if !config.HideToolWindow && (config.FocusToolWindow || runPreferences.ShowOnStart) {
		targetPane := debugPaneID
		if managedInServices {
			targetPane = servicesPaneID
		}
		tree.docks.show(targetPane)
		if config.FocusToolWindow || managedInServices {
			w.focusDockContent(tree, targetPane)
		}
	}
	w.clearFieldWatchHints(tree, nil)
	bpDraft := w.captureDebugBreakpoints(tree, session, 0)
	breakpointRevision := bpDraft.revision
	grace := time.Duration(runPreferences.TerminationTimeout) * time.Millisecond
	var pyPlan pythonDebugPlan
	if isPythonConfig(config) {
		pyPlan = w.preparePythonDebugPlan(tree, config)
	}
	valid := func() bool { return w.debugSessionCurrent(tree, session) }
	finish := func(message string) {
		cx.Post(func() {
			if valid() {
				session.active.Set(false)
				session.stopping.Set(false)
				session.client.Set(nil)
				session.stopped.Set(nil)
				session.vars.Set(nil)
				session.frame.Set(0)
				session.status.Set(message)
				if tree.services != nil {
					if config.TypeID == "spring-boot" {
						tree.services.syncSpringBootActive(sessionID)
					} else if managedInServices {
						tree.services.bumpRevision()
					}
				}
				w.handleDebugSessionTerminated(tree)
			}
		})
	}
	go func() {
		defer close(session.done)
		defer session.markFinished()
		defer cancel()
		root, err := filepath.EvalSymlinks(tree.root.Path)
		if err != nil {
			finish(tr.DebugFailed(err.Error()))
			return
		}
		breakpoints := bpDraft.snapshot(root)
		var dir, binary string
		var remoteTarget *workspace.RemoteDebugTarget
		var remoteForward workspace.RemotePortForward
		var client *godebug.Client
		var pythonLaunchFn func(context.Context) error
		var pythonBanner string
		if isPythonConfig(config) {
			var releaseDebugpy = func() {}
			var managedDebugpyVer string
			var pre preResolvedDebugpy
			needsLocalAdapter := !pyPlan.remote || pyPlan.attach.Listen
			if needsLocalAdapter && pyPlan.mgr != nil && pyPlan.err == nil && pyPlan.factory == nil {
				w.tryActivatePendingToolInBackground("debugpy")
				targetPy := pyPlan.launch.Python
				if pyPlan.remote {
					targetPy = pyPlan.attach.Python
				}
				// Atomically resolve + acquire following strict priority:
				// Custom -> project Python with debugpy -> ProjectEnv -> SystemPATH -> IDE-managed.
				resPy, resCmd, ver, src, relVer, found := resolveAndAcquireDebugpyAdapter(pyPlan)
				switch {
				case found && src == toolchain.SourceCustom:
					pre = preResolvedDebugpy{set: true, adapterPy: resPy, adapterCmd: resCmd}
					if ver != "" {
						managedDebugpyVer = ver
						localRelease := w.acquireActiveLocalTool("debugpy", "")
						releaseDebugpy = func() {
							relVer()
							localRelease()
						}
					} else {
						releaseDebugpy = relVer
					}
				default:
					if hasMod, _ := workspace.PythonModuleExists(ctx, targetPy, "debugpy", true); hasMod {
						relVer()
						pre = preResolvedDebugpy{set: true, adapterPy: targetPy}
					} else if found {
						pre = preResolvedDebugpy{set: true, adapterPy: resPy, adapterCmd: resCmd}
						if src == toolchain.SourceIDEManaged && ver != "" {
							managedDebugpyVer = ver
							localRelease := w.acquireActiveLocalTool("debugpy", "")
							releaseDebugpy = func() {
								relVer()
								localRelease()
							}
						} else {
							releaseDebugpy = relVer
						}
					} else {
						relVer()
						pre = preResolvedDebugpy{set: true, adapterPy: targetPy}
					}
				}
			}
			defer releaseDebugpy()
			client, pythonLaunchFn, pythonBanner, err = startPythonDebugClientFromPlanWithAdapter(ctx, pyPlan, root, breakpoints, grace, pre)
			if err != nil {
				if ctx.Err() != nil || errors.Is(err, context.Canceled) {
					finish(tr.ExecutionStopped())
					return
				}
				if managedDebugpyVer != "" {
					w.handleManagedToolStartFailure("debugpy", managedDebugpyVer, true)
				}
				finish(tr.DebugFailed(err.Error()))
				return
			}
			if managedDebugpyVer != "" {
				launchedVer := managedDebugpyVer
				origLaunch := pythonLaunchFn
				pythonLaunchFn = func(setupCtx context.Context) error {
					launchErr := origLaunch(setupCtx)
					if launchErr != nil {
						if ctx.Err() == nil && !errors.Is(launchErr, context.Canceled) {
							w.handleManagedToolStartFailure("debugpy", launchedVer, true)
						}
					} else if pyPlan.mgr != nil {
						pyPlan.mgr.ConfirmVersionHealthy("debugpy", launchedVer)
					}
					return launchErr
				}
			}
			defer client.Close()
		} else if tree.remote != nil && config.TypeID != "go-remote" {
			target, err := tree.remote.startGoDebug(ctx, config.Task)
			if err != nil {
				if ctx.Err() != nil {
					finish(tr.ExecutionStopped())
				} else {
					finish(tr.DebugFailed(err.Error()))
				}
				return
			}
			remoteTarget = &target
			defer func() { _ = target.Close() }()
			remoteForward, err = tree.remote.forwardPort(ctx, target.Port)
			if err != nil {
				finish(tr.DebugFailed(err.Error()))
				return
			}
			defer tree.remote.stopForwardedPort(remoteForward.LocalPort())
		} else if config.TypeID != "go-remote" {
			temp, err := os.MkdirTemp("", "nativeidea-debug-")
			if err != nil {
				finish(tr.DebugFailed(err.Error()))
				return
			}
			defer os.RemoveAll(temp)
			binary = filepath.Join(temp, "debug")
			if runtime.GOOS == "windows" {
				binary += ".exe"
			}
			var output string
			dir, output, err = tree.root.BuildDebugTarget(ctx, config.Task, binary)
			if output != "" {
				cx.Post(func() {
					if valid() {
						session.appendOutput([]runOutput{{stream: workspace.GoStderr, text: output}})
					}
				})
			}
			if err != nil {
				if ctx.Err() != nil {
					finish(tr.ExecutionStopped())
				} else {
					finish(tr.DebugFailed(err.Error()))
				}
				return
			}
		}
		if client == nil {
			if remoteTarget != nil {
				address := net.JoinHostPort("127.0.0.1", strconv.Itoa(remoteForward.LocalPort()))
				client, err = godebug.ConnectRemote(ctx, address)
				if err != nil {
					finish(tr.DebugFailed(err.Error()))
					return
				}
			} else {
				client = godebug.New(ctx)
			}
			defer client.Close()
		}
		cx.Post(func() {
			if valid() {
				session.root = root
				message := "Connecting to Delve at " + config.RemoteHost + ":" + config.RemotePort + "\n"
				if pythonBanner != "" {
					message = pythonBanner
				} else if remoteTarget != nil {
					message = "Connecting to remote debugger at 127.0.0.1:" + strconv.Itoa(remoteForward.LocalPort()) + "\n"
				} else if config.TypeID != "go-remote" {
					message = tr.DebugBuildingPath(dir) + "\n"
				}
				session.appendOutput([]runOutput{{stream: workspace.GoSystem, text: message}})
			}
		})
		launched := make(chan error, 1)
		go func() {
			setup, stop := context.WithTimeout(ctx, 15*time.Second)
			defer stop()
			if pythonLaunchFn != nil {
				launched <- pythonLaunchFn(setup)
				return
			}
			if config.TypeID == "go-remote" {
				localRoot := root
				if config.LocalRoot != "" {
					localRoot = filepath.Join(root, config.LocalRoot)
				}
				port, _ := strconv.Atoi(config.RemotePort)
				launched <- client.AttachRemote(setup, godebug.RemoteAttach{Host: config.RemoteHost, Port: port,
					LocalRoot: localRoot, RemoteRoot: config.RemoteRoot, Breakpoints: breakpoints})
				return
			}
			if remoteTarget != nil {
				args := slices.Clone(config.Task.Arguments)
				if config.Task.Kind == workspace.GoTest && config.Task.Test != "" {
					args = append([]string{"-test.run", config.Task.Test}, args...)
				}
				launched <- client.LaunchRemote(setup, godebug.RemoteLaunch{
					Directory: remoteTarget.Directory, Program: remoteTarget.Program,
					LocalRoot: root, RemoteRoot: tree.remote.remotePath,
					Arguments: args, Environment: config.Task.Environment, Breakpoints: breakpoints,
				})
				return
			}
			args := slices.Clone(config.Task.Arguments)
			if config.Task.Kind == workspace.GoTest && config.Task.Test != "" {
				args = append([]string{"-test.run", config.Task.Test}, args...)
			}
			launched <- client.Launch(setup, godebug.Launch{Directory: dir, Program: binary, Arguments: args,
				Environment: config.Task.Environment, Breakpoints: breakpoints})
		}()
		handleLaunchError := func(err error) {
			var missing *godebug.DebugpyNotInstalledError
			if errors.As(err, &missing) {
				interp := missing.Interpreter
				cx.Post(func() {
					if valid() {
						session.missingDebugpy.Set(interp)
						session.appendOutput([]runOutput{{stream: workspace.GoStderr, text: tr.DebugpyMissingMessage(interp) + "\n"}})
						var noteID uint64
						noteID = w.notifyGroup(tree, "run", icons.Warning, tr.DebugpyMissingTitle(), tr.DebugpyMissingMessage(interp),
							notificationAction{
								testID: "dap.missing.install",
								label:  tr.DapMissingInstall(),
								run: func() {
									tree.notifications.dismiss(noteID, false)
									w.installDebugAdapterFromNotification(tree, "debugpy", "debugpy")
								},
							},
							notificationAction{
								testID: "dap.missing.settings",
								label:  tr.DapMissingOpenSettings(),
								run: func() {
									tree.notifications.dismiss(noteID, false)
									w.showSettingsPage(languageServersSettingsPage + "#debugpy")
								},
							},
						)
					}
				})
				finish(tr.DebugpyMissingTitle())
				return
			}
			if errors.Is(err, exec.ErrNotFound) || strings.Contains(strings.ToLower(err.Error()), "dlv") && strings.Contains(strings.ToLower(err.Error()), "not found") {
				cx.Post(func() {
					if valid() {
						if spec, ok := w.debugAdapterRegistry().ByID("dlv"); ok {
							w.notifyMissingDebugAdapter(tree, &dapclient.MissingAdapterError{
								Spec:        spec,
								BinaryNames: []string{"dlv"},
							})
						}
					}
				})
			}
			finish(tr.DebugFailed(err.Error()))
		}
		outBatch := newConsoleBatcher(cx.Post, func(chunks []runOutput) {
			if valid() {
				session.appendOutput(chunks)
			}
		})
		defer func() {
			cx.Post(func() {
				outBatch.Flush()
				outBatch.Stop()
			})
		}()
		launchPending := true
		for {
			select {
			case <-ctx.Done():
				finish(tr.ExecutionStopped())
				return
			case err := <-launched:
				launchPending = false
				if err != nil {
					handleLaunchError(err)
					return
				}
				verification := client.BreakpointVerification()
				cx.Post(func() {
					if valid() {
						session.client.Set(client)
						session.verification.Set(verification)
						if debug.breakpointRevision != breakpointRevision {
							w.syncDebugBreakpoints(tree, session, client)
						}
						if session.stopped.Get() == nil {
							session.status.Set(tr.ExecutionRunning())
						}
					}
				})
			case event, ok := <-client.Events():
				if !ok {
					if launchPending {
						select {
						case err := <-launched:
							if err != nil {
								handleLaunchError(err)
								return
							}
						case <-time.After(500 * time.Millisecond):
						}
					}
					finish(tr.ExecutionStopped())
					return
				}
				switch event := event.(type) {
				case *dap.ProcessEvent:
					if event.Body.SystemProcessId > 0 && !session.finished.Load() {
						session.cmdPID.Store(int64(event.Body.SystemProcessId))
					}
				case *dap.StoppedEvent:
					restore, cancel := context.WithTimeout(ctx, 4*time.Second)
					err := client.RestoreBreakpoints(restore)
					cancel()
					w.readGoDebugStop(tree, session, client, event.Body, client.BreakpointVerification(), err)
				case *dap.OutputEvent:
					chunk := runOutput{text: event.Body.Output}
					switch event.Body.Category {
					case "stderr":
						chunk.stream = workspace.GoStderr
					case "console", "important":
						chunk.stream = workspace.GoSystem
					}
					outBatch.Add(chunk)
				case *dap.ExitedEvent:
					code := strconv.Itoa(event.Body.ExitCode)
					outBatch.Add(runOutput{stream: workspace.GoSystem, text: "\n" + tr.RunProcessExited(code) + "\n"})
					finish(tr.ExecutionExitCode(code))
					return
				case *dap.TerminatedEvent:
					finish(tr.ExecutionSucceeded())
					return
				}
			}
		}
	}()
}

func (w *workbench) readGoDebugStop(tree *projectTree, session *goDebugSession, client *godebug.Client,
	event dap.StoppedEventBody, verification godebug.BreakpointVerification, breakpointErr error) {
	w.cx.Post(func() {
		if !w.debugSessionCurrent(tree, session) || !session.active.Get() {
			return
		}
		session.status.Set(locales.DebugPaused(w.cx))
		if breakpointErr != nil {
			w.reportDebugError(tree, session, breakpointErr)
		} else if verification.Revision == tree.debug.breakpointRevision {
			session.verification.Set(verification)
		}
		if event.Reason != "step" && w.debugFocusOnBreakpoint.Get() {
			session.consoleTab.Set(false)
		}
		dbgPrefs := w.effectiveDebuggerGeneralPreferences(tree.root.Path)
		if dbgPrefs.ShowOnBreakpoint {
			tree.docks.show(debugPaneID)
		}
		if dbgPrefs.FocusAppOnBreakpoint {
			w.focusDockContent(tree, debugPaneID)
		}
		// A background session may stop without stealing the editor from the active one.
		stop := &goDebugStop{thread: event.ThreadId, stoppedThread: event.ThreadId, reason: event.Reason}
		session.stopped.Set(stop)
		w.loadDebugThread(tree, session, client, stop, event.ThreadId, false)
	})
}

func (w *workbench) loadDebugThread(tree *projectTree, session *goDebugSession, client *godebug.Client, stop *goDebugStop, thread int, focus bool) {
	session.frameRequest++
	requestID := session.frameRequest
	session.frame.Set(0)
	session.vars.Set(nil)
	go func() {
		request, cancel := context.WithTimeout(session.ctx, 5*time.Second)
		defer cancel()
		threads := stop.threads
		if threads == nil {
			threads, _ = client.Threads(request)
		}
		if thread <= 0 && len(threads) > 0 {
			thread = threads[0].Id
		}
		frames, err := client.Frames(request, thread)
		var variables []dap.Variable
		if err == nil && len(frames) > 0 {
			variables, _ = client.Variables(request, frames[0].Id)
		}
		w.cx.Post(func() {
			if !w.debugSessionCurrent(tree, session) || session.stopped.Get() != stop || session.frameRequest != requestID {
				return
			}
			if err != nil {
				session.status.Set(locales.DebugFailed(w.cx, err.Error()))
				return
			}
			stoppedThread := stop.stoppedThread
			if stoppedThread <= 0 {
				stoppedThread = thread
			}
			loaded := &goDebugStop{thread: thread, stoppedThread: stoppedThread, frames: frames, threads: threads, reason: stop.reason}
			session.stopped.Set(loaded)
			session.lastStop.Set(loaded)
			if len(frames) > 0 {
				w.clearFieldWatchHints(tree, session)
				session.frame.Set(frames[0].Id)
				session.vars.Set(variables)
				w.syncNativeDebugFrame(tree, session, frames[0])
				if w.hasEnabledFieldWatchpoints(tree) && client.Capabilities().SupportsDataBreakpoints {
					w.syncDebugBreakpoints(tree, session, client)
				}
				if tree.debug.session.Get() == session {
					w.openDebuggerFrame(tree, session, frames[0], focus)
				}
			}
		})
	}()
}

func (w *workbench) selectDebugFrame(tree *projectTree, session *goDebugSession, frame dap.StackFrame, focus bool) {
	client, stop := session.client.Get(), session.stopped.Get()
	if client == nil || stop == nil {
		return
	}
	w.openDebuggerFrame(tree, session, frame, focus)
	if session.frame.Get() == frame.Id {
		return
	}
	session.frameRequest++
	request := session.frameRequest
	session.frame.Set(frame.Id)
	session.vars.Set(nil)
	w.syncNativeDebugFrame(tree, session, frame)
	if w.hasEnabledFieldWatchpoints(tree) && client.Capabilities().SupportsDataBreakpoints {
		w.syncDebugBreakpoints(tree, session, client)
	}
	go func() {
		ctx, cancel := context.WithTimeout(session.ctx, 5*time.Second)
		defer cancel()
		variables, err := client.Variables(ctx, frame.Id)
		w.cx.Post(func() {
			if err == nil && w.debugSessionCurrent(tree, session) && session.stopped.Get() == stop && session.frameRequest == request {
				session.vars.Set(variables)
			}
		})
	}()
}

func (w *workbench) openDebuggerFrame(tree *projectTree, session *goDebugSession, frame dap.StackFrame, focus bool) {
	if frame.Source == nil || frame.Line <= 0 {
		return
	}
	name, err := filepath.Rel(session.root, frame.Source.Path)
	if err != nil || !filepath.IsLocal(name) {
		return
	}
	p := editor.Position{Line: frame.Line - 1, Column: max(frame.Column-1, 0)}
	w.openEditor(tree.root, name, editorOpening{position: &p, keepFocus: !focus})
}

func (w *workbench) showDebugExecutionPoint() {
	tree, session := w.project.Get(), w.goDebugSession()
	if session == nil {
		return
	}
	stop, client := session.stopped.Get(), session.client.Get()
	if stop == nil || client == nil || len(stop.frames) == 0 {
		return
	}
	if stop.thread != stop.stoppedThread {
		w.loadDebugThread(tree, session, client, stop, stop.stoppedThread, true)
	} else {
		w.selectDebugFrame(tree, session, stop.frames[0], true)
	}
}

func (w *workbench) runDebugToLine(path string, line int, force bool) {
	s := w.goDebugSession()
	if s == nil || !filepath.IsLocal(path) {
		return
	}
	w.goDebugAdvance(godebug.Execution{Method: "continue", IgnoreBreakpoints: force,
		Cursor: &godebug.SourceLine{Path: filepath.Join(s.root, path), Line: line}})
}

func (w *workbench) goDebugAdvance(cmd godebug.Execution) {
	tree, session := w.project.Get(), w.goDebugSession()
	if session == nil {
		return
	}
	paused := session.stopped.Get()
	client := session.client.Get()
	if paused == nil || client == nil {
		return
	}
	cmd.Thread = paused.thread
	snapshot := w.captureDebugBreakpoints(tree, session, session.frame.GetUntracked()).snapshot(session.root)
	variables := session.vars.Get()
	session.frameRequest++
	request := session.frameRequest
	session.status.Set(locales.ExecutionRunning(w.cx))
	session.stopped.Set(nil)
	session.vars.Set(nil)
	go func() {
		if err := client.Execute(session.ctx, cmd, snapshot); err != nil {
			w.cx.Post(func() {
				if w.debugSessionCurrent(tree, session) && session.active.Get() && session.frameRequest == request {
					session.stopped.Set(paused)
					session.vars.Set(variables)
					w.reportDebugError(tree, session, err)
				}
			})
		}
	}()
}

func (w *workbench) pauseGoDebug() {
	tree, session := w.project.Get(), w.goDebugSession()
	if session == nil {
		return
	}
	client := session.client.Get()
	if client == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(session.ctx, 5*time.Second)
		defer cancel()
		if err := client.Pause(ctx); err != nil {
			w.cx.Post(func() {
				if w.debugSessionCurrent(tree, session) && session.active.Get() {
					session.status.Set(locales.DebugFailed(w.cx, err.Error()))
				}
			})
		}
	}()
}
