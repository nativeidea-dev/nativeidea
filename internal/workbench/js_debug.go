package workbench

import (
	"context"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/go-dap"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/godebug"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

// jsLiveWatchRefreshInterval controls the live-watch polling interval while a
// JavaScript debug target is running and Debugger › Data Views live watches is enabled.
var jsLiveWatchRefreshInterval = 1000 * time.Millisecond

func isJSDebugRunConfig(config goRunConfig) bool {
	switch config.TypeID {
	case "node", "node-remote", "js-browser", "js-launch":
		return true
	default:
		return false
	}
}

func (w *workbench) buildJSDebugLaunchConfig(tree *projectTree, config goRunConfig) workspace.JSDebugLaunchConfig {
	stepping := w.effectiveDebuggerSteppingPreferences(tree.root.Path)
	jsRuntime := w.effectiveJSRuntimePreferences(tree.root.Path)
	port, _ := strconv.Atoi(strings.TrimSpace(config.RemotePort))
	args, _ := parseRunArguments(config.ArgumentsText)
	env, _ := parseRunEnvironment(config.GenericEnvironment)

	cfg := workspace.JSDebugLaunchConfig{
		WorkingDirectory: config.WorkingDirectory,
		Arguments:        args,
		Environment:      env,
		Host:             strings.TrimSpace(config.RemoteHost),
		Port:             port,
		URL:              strings.TrimSpace(config.DebugURL),
		LocalRoot:        strings.TrimSpace(config.LocalRoot),
		RemoteRoot:       strings.TrimSpace(config.RemoteRoot),
		SkipLibraryCode:  stepping.SkipLibraryCode,
		SkipFiles:        slices.Clone(config.SkipFiles),
		AutoReconnect:    config.AutoReconnect,
	}
	switch config.TypeID {
	case "node-remote":
		cfg.Mode = workspace.JSDebugModeAttach
		if cfg.Host == "" {
			cfg.Host = "127.0.0.1"
		}
	case "js-browser":
		cfg.Mode = workspace.JSDebugModeBrowser
		if cfg.Host == "" {
			cfg.Host = "127.0.0.1"
		}
	default:
		cfg.Mode = workspace.JSDebugModeLaunch
		cfg.Program = strings.TrimSpace(config.JSTestTarget)
		if cfg.Program == "" {
			cfg.Program = strings.TrimSpace(config.Executable)
		}
		cfg.RuntimeExecutable = jsRuntime.RuntimePath
	}
	return cfg
}

func (w *workbench) launchJSDebugNow(tree *projectTree, config goRunConfig, replace *goDebugSession) {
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

	session := &goDebugSession{
		config:           config,
		isJavaScript:     true,
		ctx:              ctx,
		executionConsole: console,
		status:           core.NewSignal(cx, tr.ExecutionConnecting()),
		active:           core.NewSignal(cx, true),
		client:           core.NewSignal(cx, (*godebug.Client)(nil)),
		stopped:          core.NewSignal(cx, (*goDebugStop)(nil)),
		verification:     core.NewSignalFunc(cx, godebug.BreakpointVerification{}, nil),
		lastStop:         core.NewSignal(cx, (*goDebugStop)(nil)),
		vars:             core.NewSignalFunc(cx, []dap.Variable(nil), nil),
		frame:            core.NewSignal(cx, 0),
		consoleTab:       core.NewSignal(cx, false),
		pinned:           core.NewSignal(cx, runPreferences.PinTabs),
		missingDebugpy:   core.NewSignal(cx, ""),
		cancel:           cancel,
		done:             make(chan struct{}),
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
	})
	if !config.HideToolWindow && (config.FocusToolWindow || runPreferences.ShowOnStart) {
		tree.docks.show(debugPaneID)
		if config.FocusToolWindow {
			w.focusDockContent(tree, debugPaneID)
		}
	}

	files, conditions := w.enabledDebugBreakpoints(tree)
	breakpointRevision := debug.breakpointRevision
	jsCfg := w.buildJSDebugLaunchConfig(tree, config)
	valid := func() bool { return w.debugSessionCurrent(tree, session) }
	finish := func(message string) {
		cx.Post(func() {
			if valid() {
				session.active.Set(false)
				session.client.Set(nil)
				session.stopped.Set(nil)
				session.vars.Set(nil)
				session.frame.Set(0)
				session.status.Set(message)
				w.handleDebugSessionTerminated(tree)
			}
		})
	}

	go func() {
		defer close(session.done)
		defer cancel()
		if err := tree.root.RequireTrust(); err != nil {
			finish(tr.DebugFailed(err.Error()))
			return
		}
		root, err := filepath.EvalSymlinks(tree.root.Path)
		if err != nil {
			finish(tr.DebugFailed(err.Error()))
			return
		}
		autoReconnect := config.TypeID == "node-remote" && jsCfg.AutoReconnect
		backoff := 500 * time.Millisecond
		for {
			breakpoints := debugBreakpointSnapshot(root, breakpointRevision, files, conditions)
			client, err := tree.root.DialJSDebugAdapter(ctx, jsCfg.Host, jsCfg.Port)
			if err != nil {
				if autoReconnect && ctx.Err() == nil {
					cx.Post(func() {
						if valid() {
							session.client.Set(nil)
							session.stopped.Set(nil)
							session.status.Set(tr.JsDebugReconnecting())
						}
					})
					select {
					case <-ctx.Done():
						finish(tr.ExecutionStopped())
						return
					case <-time.After(backoff):
						backoff = min(2*time.Second, backoff+250*time.Millisecond)
						continue
					}
				}
				finish(tr.DebugFailed(err.Error()))
				return
			}
			backoff = 500 * time.Millisecond

			cx.Post(func() {
				if valid() {
					session.root = root
					msg := "Connecting to JavaScript debugger at " + jsCfg.Host + ":" + strconv.Itoa(jsCfg.Port) + "\n"
					session.appendOutput([]runOutput{{stream: workspace.GoSystem, text: msg}})
				}
			})

			launched := make(chan error, 1)
			go func() {
				setup, stop := context.WithTimeout(ctx, 15*time.Second)
				defer stop()
				launched <- tree.root.StartJSDebug(setup, client, jsCfg, breakpoints)
			}()

			shouldReconnect := false
			for !shouldReconnect {
				select {
				case <-ctx.Done():
					client.Close()
					finish(tr.ExecutionStopped())
					return
				case err := <-launched:
					if err != nil {
						client.Close()
						if autoReconnect && ctx.Err() == nil {
							shouldReconnect = true
							break
						}
						finish(tr.DebugFailed(err.Error()))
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
						client.Close()
						if autoReconnect && ctx.Err() == nil {
							shouldReconnect = true
							break
						}
						finish(tr.ExecutionStopped())
						return
					}
					switch event := event.(type) {
					case *dap.StoppedEvent:
						restore, stopRestore := context.WithTimeout(ctx, 4*time.Second)
						err := client.RestoreBreakpoints(restore)
						stopRestore()
						w.readGoDebugStop(tree, session, client, event.Body, client.BreakpointVerification(), err)
					case *dap.OutputEvent:
						chunk := runOutput{text: event.Body.Output}
						switch event.Body.Category {
						case "stderr":
							chunk.stream = workspace.GoStderr
						case "console", "important":
							chunk.stream = workspace.GoSystem
						}
						cx.Post(func() {
							if valid() {
								session.appendOutput([]runOutput{chunk})
							}
						})
					case *dap.ExitedEvent:
						code := strconv.Itoa(event.Body.ExitCode)
						cx.Post(func() {
							if valid() {
								session.appendOutput([]runOutput{{stream: workspace.GoSystem, text: "\n" + tr.RunProcessExited(code) + "\n"}})
							}
						})
						client.Close()
						if autoReconnect && ctx.Err() == nil {
							shouldReconnect = true
							break
						}
						finish(tr.ExecutionExitCode(code))
						return
					case *dap.TerminatedEvent:
						client.Close()
						if autoReconnect && ctx.Err() == nil {
							shouldReconnect = true
							break
						}
						finish(tr.ExecutionSucceeded())
						return
					}
				}
			}

			cx.Post(func() {
				if valid() {
					session.client.Set(nil)
					session.stopped.Set(nil)
					session.status.Set(tr.JsDebugReconnecting())
					session.appendOutput([]runOutput{{stream: workspace.GoSystem, text: tr.JsDebugReconnecting() + "\n"}})
				}
			})
			select {
			case <-ctx.Done():
				finish(tr.ExecutionStopped())
				return
			case <-time.After(backoff):
			}
		}
	}()
}

func (w *workbench) nodeRemoteRunConfigForm(cx *core.Scope, tree *projectTree, current func() goRunConfig,
	change func(func(*goRunConfig))) core.Node {
	tr := locales.For(cx)
	input := func(id string, label, placeholder func() string, value func(goRunConfig) string, set func(*goRunConfig, string)) core.Input {
		return core.Input{TestID: id, LabelFunc: label, PlaceholderFunc: placeholder, NoAutoCorrect: true,
			Value:    func() string { return value(current()) },
			OnChange: func(value string) { change(func(config *goRunConfig) { set(config, value) }) },
			Style:    fill.Merge(core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 8), CornerRadius: 4, BorderWidth: 1}),
			StyleFunc: func() core.Style {
				style := w.textStyle(bodySize).Merge(settingsFieldStyle(cx))
				style.FontFamily = codeFont
				return style
			}}
	}
	field := func(label func() string, control core.Node) core.Node {
		return core.View{Style: core.Style{Gap: 5}, Children: []core.Node{
			core.Text{ContentFunc: label, StyleFunc: ui.Colored(role(cx, "secondary"))},
			control,
		}}
	}
	host := input("run-config.node-remote.host", tr.RunConfigRemoteHost, nil,
		func(config goRunConfig) string { return config.RemoteHost }, func(config *goRunConfig, value string) { config.RemoteHost = value })
	host.Invalid = func() bool { return strings.TrimSpace(current().RemoteHost) == "" }
	port := input("run-config.node-remote.port", tr.RunConfigRemotePort, nil,
		func(config goRunConfig) string { return config.RemotePort }, func(config *goRunConfig, value string) { config.RemotePort = value })
	port.Invalid = func() bool { return !validDebugPort(current().RemotePort) }
	localRoot := input("run-config.node-remote.localRoot", tr.RunConfigLocalRoot, tr.SettingsTerminalProjectRoot,
		func(config goRunConfig) string { return config.LocalRoot }, func(config *goRunConfig, value string) { config.LocalRoot = value })
	localRoot.Invalid = func() bool {
		value := strings.TrimSpace(current().LocalRoot)
		return value != "" && !filepath.IsLocal(value)
	}
	remoteRoot := input("run-config.node-remote.remoteRoot", tr.RunConfigRemoteRoot, nil,
		func(config goRunConfig) string { return config.RemoteRoot }, func(config *goRunConfig, value string) { config.RemoteRoot = value })
	remoteRoot.Invalid = func() bool {
		value := strings.TrimSpace(current().RemoteRoot)
		return value != "" && !filepath.IsAbs(value)
	}
	autoReconnect := welcomeCheckbox(cx, "run-config.node-remote.autoReconnect", tr.RunConfigNodeAutoReconnect,
		func() bool { return current().AutoReconnect },
		func(v bool) { change(func(config *goRunConfig) { config.AutoReconnect = v }) })
	content := core.View{TestID: "run-config.node-remote.form", Style: core.Style{Gap: 10}, Children: []core.Node{
		core.Text{TestID: "run-config.node-remote.hint", ContentFunc: tr.RunConfigNodeRemoteHint,
			Style: core.Style{FontFamily: codeFont, FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
		core.View{Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{
			field(tr.RunConfigRemoteHost, host), field(tr.RunConfigRemotePort, port),
		}},
		autoReconnect,
		field(tr.RunConfigLocalRoot, localRoot),
		field(tr.RunConfigRemoteRoot, remoteRoot),
	}}
	return w.specialRunConfigForm(cx, tree, current, change, core.Untracked(cx, current), content)
}

func (w *workbench) jsBrowserRunConfigForm(cx *core.Scope, tree *projectTree, current func() goRunConfig,
	change func(func(*goRunConfig))) core.Node {
	tr := locales.For(cx)
	input := func(id string, label, placeholder func() string, value func(goRunConfig) string, set func(*goRunConfig, string)) core.Input {
		return core.Input{TestID: id, LabelFunc: label, PlaceholderFunc: placeholder, NoAutoCorrect: true,
			Value:    func() string { return value(current()) },
			OnChange: func(value string) { change(func(config *goRunConfig) { set(config, value) }) },
			Style:    fill.Merge(core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 8), CornerRadius: 4, BorderWidth: 1}),
			StyleFunc: func() core.Style {
				style := w.textStyle(bodySize).Merge(settingsFieldStyle(cx))
				style.FontFamily = codeFont
				return style
			}}
	}
	field := func(label func() string, control core.Node) core.Node {
		return core.View{Style: core.Style{Gap: 5}, Children: []core.Node{
			core.Text{ContentFunc: label, StyleFunc: ui.Colored(role(cx, "secondary"))},
			control,
		}}
	}
	urlField := input("run-config.js-browser.url", tr.RunConfigJSBrowserURL, func() string { return "http://localhost:3000" },
		func(config goRunConfig) string { return config.DebugURL }, func(config *goRunConfig, value string) { config.DebugURL = value })
	host := input("run-config.js-browser.host", tr.RunConfigRemoteHost, nil,
		func(config goRunConfig) string { return config.RemoteHost }, func(config *goRunConfig, value string) { config.RemoteHost = value })
	port := input("run-config.js-browser.port", tr.RunConfigRemotePort, nil,
		func(config goRunConfig) string { return config.RemotePort }, func(config *goRunConfig, value string) { config.RemotePort = value })
	port.Invalid = func() bool { return !validDebugPort(current().RemotePort) }
	localRoot := input("run-config.js-browser.localRoot", tr.RunConfigLocalRoot, tr.SettingsTerminalProjectRoot,
		func(config goRunConfig) string { return config.LocalRoot }, func(config *goRunConfig, value string) { config.LocalRoot = value })
	localRoot.Invalid = func() bool {
		value := strings.TrimSpace(current().LocalRoot)
		return value != "" && !filepath.IsLocal(value)
	}
	content := core.View{TestID: "run-config.js-browser.form", Style: core.Style{Gap: 10}, Children: []core.Node{
		core.Text{TestID: "run-config.js-browser.hint", ContentFunc: tr.RunConfigJSBrowserHint,
			Style: core.Style{FontFamily: codeFont, FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
		field(tr.RunConfigJSBrowserURL, urlField),
		core.View{Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{
			field(tr.RunConfigRemoteHost, host), field(tr.RunConfigRemotePort, port),
		}},
		field(tr.RunConfigLocalRoot, localRoot),
	}}
	return w.specialRunConfigForm(cx, tree, current, change, core.Untracked(cx, current), content)
}
