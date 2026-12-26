package workbench

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/go-dap"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/godebug"
	"github.com/nativeidea-dev/nativeidea/internal/procutil"
	"github.com/nativeidea-dev/nativeidea/internal/toolchain"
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

	managedInServices := w.isManagedInServices(tree, config)
	sessionID := firstNonEmpty(config.ID, config.Name)
	mgr := w.toolchainManager()
	jsGlobalCustom, jsProjCustom := w.debuggerAdapterCustomPaths(tree.root.Path, "js-debug")
	session := &goDebugSession{
		config:            config,
		isJavaScript:      true,
		ctx:               ctx,
		executionConsole:  console,
		managedInServices: managedInServices,
		status:            core.NewSignal(cx, tr.ExecutionConnecting()),
		active:            core.NewSignal(cx, true),
		stopping:          core.NewSignal(cx, false),
		client:            core.NewSignal(cx, (*godebug.Client)(nil)),
		stopped:           core.NewSignal(cx, (*goDebugStop)(nil)),
		verification:      core.NewSignalFunc(cx, godebug.BreakpointVerification{}, nil),
		lastStop:          core.NewSignal(cx, (*goDebugStop)(nil)),
		vars:              core.NewSignalFunc(cx, []dap.Variable(nil), nil),
		frame:             core.NewSignal(cx, 0),
		consoleTab:        core.NewSignal(cx, false),
		pinned:            core.NewSignal(cx, runPreferences.PinTabs),
		missingDebugpy:    core.NewSignal(cx, ""),
		cancel:            cancel,
		done:              make(chan struct{}),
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
	jsCfg := w.buildJSDebugLaunchConfig(tree, config)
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
				if managedInServices && tree.services != nil {
					tree.services.bumpRevision()
				}
				w.handleDebugSessionTerminated(tree)
			}
		})
	}

	go func() {
		defer close(session.done)
		defer session.markFinished()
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
		var (
			adapterCmd     *exec.Cmd
			adapterExited  chan error
			adapterDone    chan struct{}
			managedVersion string
			releaseTool    = func() {}
		)
		defer func() {
			if adapterCmd != nil && adapterCmd.Process != nil {
				_ = adapterCmd.Process.Kill()
				if adapterDone != nil {
					<-adapterDone
				} else {
					_ = adapterCmd.Wait()
				}
			}
			releaseTool()
		}()

		// P1-6: Separate DAP adapter transport endpoint (adapterHost:adapterPort)
		// strictly from target/browser debuggee endpoint (jsCfg.Host:jsCfg.Port).
		adapterHost := strings.TrimSpace(jsCfg.AdapterHost)
		adapterPort := jsCfg.AdapterPort
		if adapterPort <= 0 {
			w.tryActivatePendingToolInBackground("js-debug")
			if jsSpec, ok := toolchain.LookupSpec("js-debug"); ok {
				res, releaseVer := mgr.ResolveAndAcquire(jsSpec, toolchain.ResolveOptions{
					ProjectRoot:       root,
					GlobalCustomPath:  jsGlobalCustom,
					ProjectCustomPath: jsProjCustom,
				})
				if res.Found && res.Path != "" && !toolchain.IsThirdPartyIDEToolPath(res.Path, mgr.ToolsDir()) {
					if res.Source == toolchain.SourceIDEManaged {
						managedVersion = res.Version
						localRel := w.acquireActiveLocalTool("js-debug", "")
						releaseTool = func() {
							releaseVer()
							localRel()
						}
					} else {
						releaseVer()
					}
					ln, listenErr := net.Listen("tcp", "127.0.0.1:0")
					if listenErr != nil {
						if managedVersion != "" {
							w.handleManagedToolStartFailure("js-debug", managedVersion, true)
						}
						finish(tr.DebugFailed(listenErr.Error()))
						return
					}
					port := ln.Addr().(*net.TCPAddr).Port
					_ = ln.Close()
					cmd := procutil.CommandContext(ctx, res.Path, strconv.Itoa(port), "127.0.0.1")
					cmd.Dir = root
					cmd.Env = toolchain.MergeAndCleanEnv(os.Environ(), nil, mgr.ToolsDir())
					if startErr := cmd.Start(); startErr != nil {
						if ctx.Err() != nil || errors.Is(startErr, context.Canceled) {
							finish(tr.ExecutionStopped())
							return
						}
						if managedVersion != "" {
							w.handleManagedToolStartFailure("js-debug", managedVersion, true)
						}
						finish(tr.DebugFailed(startErr.Error()))
						return
					}
					adapterCmd = cmd
					adapterExited = make(chan error, 1)
					adapterDone = make(chan struct{})
					go func() {
						adapterExited <- cmd.Wait()
						close(adapterDone)
					}()
					adapterHost = "127.0.0.1"
					adapterPort = port
					ready, exitErr := waitForLocalLoopbackPortOrExit(ctx, "127.0.0.1", port, 5*time.Second, adapterExited)
					if !ready {
						if ctx.Err() != nil || errors.Is(exitErr, context.Canceled) {
							finish(tr.ExecutionStopped())
							return
						}
						if managedVersion != "" {
							w.handleManagedToolStartFailure("js-debug", managedVersion, true)
						}
						if exitErr != nil {
							finish(tr.DebugFailed("js-debug adapter exited before listening: " + exitErr.Error()))
						} else {
							finish(tr.DebugFailed("js-debug adapter failed to listen on 127.0.0.1:" + strconv.Itoa(port)))
						}
						return
					}
				} else {
					releaseVer()
				}
			}
		}
		if adapterPort <= 0 {
			// Fallback when no managed/custom js-debug binary is installed and caller
			// supplied a direct TCP DAP endpoint via jsCfg.Host:jsCfg.Port.
			adapterHost = jsCfg.Host
			adapterPort = jsCfg.Port
		}
		if adapterHost == "" {
			adapterHost = "127.0.0.1"
		}

		autoReconnect := config.TypeID == "node-remote" && jsCfg.AutoReconnect
		backoff := 500 * time.Millisecond
		for {
			breakpoints := bpDraft.snapshot(root)
			client, err := tree.root.DialJSDebugAdapter(ctx, adapterHost, adapterPort)
			if err != nil {
				if ctx.Err() != nil || errors.Is(err, context.Canceled) {
					finish(tr.ExecutionStopped())
					return
				}
				if managedVersion != "" {
					w.handleManagedToolStartFailure("js-debug", managedVersion, true)
				}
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
					msg := "Connecting to JavaScript debugger at " + adapterHost + ":" + strconv.Itoa(adapterPort) + "\n"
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
			launchPending := true
			for !shouldReconnect {
				select {
				case <-ctx.Done():
					client.Close()
					finish(tr.ExecutionStopped())
					return
				case err := <-launched:
					launchPending = false
					if err != nil {
						client.Close()
						if ctx.Err() != nil || errors.Is(err, context.Canceled) {
							finish(tr.ExecutionStopped())
							return
						}
						if managedVersion != "" {
							w.handleManagedToolStartFailure("js-debug", managedVersion, true)
						}
						if autoReconnect && ctx.Err() == nil {
							shouldReconnect = true
							break
						}
						finish(tr.DebugFailed(err.Error()))
						return
					}
					if managedVersion != "" {
						mgr.ConfirmVersionHealthy("js-debug", managedVersion)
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
						if launchPending && ctx.Err() == nil && managedVersion != "" {
							w.handleManagedToolStartFailure("js-debug", managedVersion, true)
						}
						if autoReconnect && ctx.Err() == nil {
							shouldReconnect = true
							break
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
