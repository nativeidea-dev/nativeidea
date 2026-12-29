package workbench

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/go-dap"
	"github.com/nsgo-dev/nsgo/core"

	dapclient "github.com/nativeidea-dev/nativeidea/internal/dap"
	"github.com/nativeidea-dev/nativeidea/internal/godebug"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/procutil"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

// runTargetForConfig resolves the Run on target semantics. An explicit local
// choice wins over the default. An empty target uses the default target, while
// an explicit id selects that target.
func (w *workbench) runTargetForConfig(root string, config goRunConfig) (workspace.RunTarget, bool, error) {
	if config.LocalTarget {
		return workspace.RunTarget{}, false, nil
	}
	settings := w.effectiveRunTargetSet(root)
	id := strings.TrimSpace(config.Target)
	if id == "" {
		id = settings.Default
	}
	if id == "" {
		return workspace.RunTarget{}, false, nil
	}
	index := slices.IndexFunc(settings.Targets, func(target workspace.RunTarget) bool { return target.ID == id })
	if index < 0 {
		return workspace.RunTarget{}, false, errors.New("run target " + id + " is no longer configured")
	}
	return settings.Targets[index], true, nil
}

func (w *workbench) currentProjectRoot() string {
	if tree := w.project.Get(); tree != nil && tree.root != nil {
		return tree.root.Path
	}
	return ""
}

func (w *workbench) startGoTargetExecution(tree *projectTree, config goRunConfig, target workspace.RunTarget) {
	if config.Task.Kind == workspace.GoRun {
		config.Task.OutputEncoding = w.effectiveConsolePreferences(tree.root.Path).Encoding
	}
	configs := workspace.NormalizeSSHConfigurations(w.sshConfigurations.Get())
	secrets := w.cx.Secrets()
	w.startExecutionTask(tree, config, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
		resolvedTarget, targetErr := resolveRunTargetWithSSHProfile(target, configs, secrets)
		if targetErr != nil {
			return nil, targetErr
		}
		return nil, tree.root.RunGoOnTarget(ctx, config.Task, resolvedTarget, emit)
	})
}

func (w *workbench) runTargetWithSSHProfile(target workspace.RunTarget) (workspace.RunTarget, error) {
	return resolveRunTargetWithSSHProfile(target, workspace.NormalizeSSHConfigurations(w.sshConfigurations.Get()), w.cx.Secrets())
}

func resolveRunTargetWithSSHProfile(target workspace.RunTarget, configs []workspace.SSHConfiguration, secrets core.Secrets) (workspace.RunTarget, error) {
	if target.SSHProfileID == "" {
		return target, nil
	}
	for _, configuration := range configs {
		if configuration.ID != target.SSHProfileID {
			continue
		}
		secret := ""
		if configuration.Auth != workspace.SSHAuthenticationOpenSSH {
			stored, found, err := secrets.Get(sshSecretAccount(configuration.ID, configuration.Auth))
			if err != nil {
				return target, err
			}
			if !found {
				return target, fmt.Errorf("SSH profile %q has no saved credential", sshConfigurationName(configuration))
			}
			secret = stored
		}
		target.SSHProfile = &workspace.SSHProfileCredential{Configuration: configuration, Secret: secret}
		return target, nil
	}
	return target, fmt.Errorf("SSH profile %q is no longer configured", target.SSHProfileID)
}

func sshConfigurationName(configuration workspace.SSHConfiguration) string {
	if configuration.Name != "" {
		return configuration.Name
	}
	return workspace.SSHConfigurationLabel(configuration)
}

func (w *workbench) rejectUnsupportedRunTarget(tree *projectTree, config goRunConfig) {
	if tree != nil {
		w.notifyGroup(tree, notificationRun, icons.Warning, config.Name, locales.RunTargetGoOnly(w.cx))
	}
}

func isRemoteDebuggableTargetConfig(config goRunConfig) bool {
	if isPythonRunConfig(config) || isPythonTestConfig(config) {
		return true
	}
	return config.TypeID == "js-launch" || config.TypeID == "npm"
}

func (w *workbench) runTargetDebugReason(root string, config goRunConfig, tr locales.Messages) string {
	if config.TypeID != "" {
		if isRemoteDebuggableTargetConfig(config) {
			if _, _, err := w.runTargetForConfig(root, config); err != nil {
				return tr.RunTargetMissing(err.Error())
			}
		}
		return ""
	}
	_, remote, err := w.runTargetForConfig(root, config)
	if err != nil {
		return tr.RunTargetMissing(err.Error())
	}
	if remote {
		return tr.RunTargetDebugUnsupported()
	}
	return ""
}

func (w *workbench) prepareRemoteTargetDebugPlan(tree *projectTree, config goRunConfig, target workspace.RunTarget) (workspace.RemoteDebugSpec, error) {
	if tree == nil || tree.root == nil {
		return workspace.RemoteDebugSpec{}, errors.New("no project open")
	}
	if err := tree.root.RequireTrust(); err != nil {
		return workspace.RemoteDebugSpec{}, err
	}
	resolvedTarget, err := w.runTargetWithSSHProfile(target)
	if err != nil {
		return workspace.RemoteDebugSpec{}, err
	}
	appArgs, err := parseRunArguments(config.ArgumentsText)
	if err != nil {
		return workspace.RemoteDebugSpec{}, err
	}
	env, err := parseRunEnvironment(config.GenericEnvironment)
	if err != nil {
		return workspace.RemoteDebugSpec{}, err
	}
	localPort, err := workspace.AllocateLoopbackPort()
	if err != nil {
		return workspace.RemoteDebugSpec{}, err
	}
	remotePort, _ := strconv.Atoi(strings.TrimSpace(config.RemotePort))
	if isPythonRunConfig(config) || isPythonTestConfig(config) {
		if remotePort <= 0 {
			remotePort = 5678
		}
		isModule := config.PythonTargetMode == "module"
		entry := strings.TrimSpace(config.PythonTarget)
		if isPythonTestConfig(config) {
			isModule = true
			entry = pythonTestRunnerForConfig(config)
		}
		if entry == "" && len(appArgs) > 0 {
			entry = appArgs[0]
			appArgs = appArgs[1:]
		}
		return workspace.BuildRemotePythonDebugPlan(tree.root.Path, resolvedTarget, entry, isModule, appArgs, env, localPort, remotePort)
	}
	if remotePort <= 0 {
		remotePort = 9229
	}
	program := strings.TrimSpace(config.Executable)
	if program == "" && len(appArgs) > 0 {
		program = appArgs[0]
		appArgs = appArgs[1:]
	}
	return workspace.BuildRemoteNodeDebugPlan(tree.root.Path, resolvedTarget, program, appArgs, env, localPort, remotePort)
}

func waitForLoopbackDebugPort(ctx context.Context, port int, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	for {
		conn, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timed out waiting for remote debugger on %s", addr)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
}

func (w *workbench) launchRemoteTargetDebugNow(tree *projectTree, config goRunConfig, target workspace.RunTarget, replace *goDebugSession) {
	w.recordRunConfiguration(tree, config)
	debug := tree.debug
	tabs := slices.Clone(debug.tabs.Get())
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
		isJavaScript:     config.TypeID == "js-launch" || config.TypeID == "npm",
		adapterID:        "debugpy",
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
		consoleTab:       core.NewSignal(cx, true),
		pinned:           core.NewSignal(cx, runPreferences.PinTabs),
		missingDebugpy:   core.NewSignal(cx, ""),
		missingAdapter:   core.NewSignal(cx, (*dapclient.MissingAdapterError)(nil)),
		cancel:           cancel,
		done:             make(chan struct{}),
	}
	if session.isJavaScript {
		session.adapterID = "js-debug"
	}
	if i := slices.Index(tabs, replace); i >= 0 {
		replace.cancel()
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
	}

	plan, planErr := w.prepareRemoteTargetDebugPlan(tree, config, target)
	w.clearFieldWatchHints(tree, nil)
	bpDraft := w.captureDebugBreakpoints(tree, session, 0)
	breakpointRevision := bpDraft.revision
	stepping := w.effectiveDebuggerSteppingPreferences(tree.root.Path)
	pyDebug := w.effectivePythonDebuggerPreferences(tree.root.Path)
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
				w.clearFieldWatchHints(tree, session)
			}
		})
	}

	go func() {
		defer close(session.done)
		defer session.markFinished()
		defer cancel()
		if planErr != nil {
			finish(tr.DebugFailed(planErr.Error()))
			return
		}
		if err := tree.root.RequireTrust(); err != nil {
			finish(tr.DebugFailed(err.Error()))
			return
		}
		cx.Post(func() {
			if valid() {
				session.root = plan.LocalRoot
				session.appendOutput([]runOutput{{stream: workspace.GoSystem, text: plan.Summary() + "\n"}})
			}
		})

		// Start remote target process with loopback forwarding.
		cmd := procutil.CommandContext(ctx, plan.Command, plan.Args...)
		cmd.Dir = plan.LocalRoot
		if len(plan.Env) > 0 {
			cmd.Env = append(os.Environ(), plan.Env...)
		}
		pr, pw := io.Pipe()
		cmd.Stdout = pw
		cmd.Stderr = pw
		if err := cmd.Start(); err != nil {
			_ = pr.Close()
			_ = pw.Close()
			finish(tr.DebugFailed(err.Error()))
			return
		}
		procDone := make(chan error, 1)
		go func() {
			procDone <- cmd.Wait()
			_ = pw.Close()
		}()
		go func() {
			outBatch := newConsoleBatcher(cx.Post, func(chunks []runOutput) {
				if valid() {
					session.appendOutput(chunks)
				}
			})
			scanner := bufio.NewScanner(pr)
			for scanner.Scan() {
				outBatch.Add(runOutput{stream: workspace.GoStdout, text: workspace.DecodeConsoleLine(scanner.Bytes(), "") + "\n"})
			}
			cx.Post(func() {
				outBatch.Flush()
				outBatch.Stop()
			})
			_ = pr.Close()
		}()

		if err := waitForLoopbackDebugPort(ctx, plan.LocalPort, 15*time.Second); err != nil {
			finish(tr.DebugFailed(err.Error()))
			return
		}

		root, _ := filepath.EvalSymlinks(plan.LocalRoot)
		if root == "" {
			root = plan.LocalRoot
		}
		breakpoints := bpDraft.snapshot(root)
		address := net.JoinHostPort("127.0.0.1", strconv.Itoa(plan.LocalPort))

		if plan.Language == "node" {
			jsCfg := workspace.JSDebugLaunchConfig{
				Mode:            workspace.JSDebugModeAttach,
				Host:            "127.0.0.1",
				Port:            plan.LocalPort,
				LocalRoot:       plan.LocalRoot,
				RemoteRoot:      plan.RemoteRoot,
				SkipLibraryCode: stepping.SkipLibraryCode,
				SkipFiles:       slices.Clone(config.SkipFiles),
			}
			client, err := tree.root.DialJSDebugAdapter(ctx, jsCfg.Host, jsCfg.Port)
			if err != nil {
				finish(tr.DebugFailed(err.Error()))
				return
			}
			defer client.Close()
			setupCtx, stopSetup := context.WithTimeout(ctx, 15*time.Second)
			err = tree.root.StartJSDebug(setupCtx, client, jsCfg, breakpoints)
			stopSetup()
			if err != nil {
				finish(tr.DebugFailed(err.Error()))
				return
			}
			w.runRemoteAttachedDAPSession(ctx, tree, session, client, breakpointRevision, procDone, finish)
			return
		}

		client, err := godebug.ConnectRemote(ctx, address)
		if err != nil {
			finish(tr.DebugFailed(err.Error()))
			return
		}
		defer client.Close()
		attachCfg := godebug.PythonAttach{
			Host:        "127.0.0.1",
			Port:        plan.LocalPort,
			LocalRoot:   plan.LocalRoot,
			RemoteRoot:  plan.RemoteRoot,
			JustMyCode:  stepping.SkipLibraryCode,
			SubProcess:  pyDebug.AttachSubprocess,
			Gevent:      pyDebug.Gevent,
			Breakpoints: breakpoints,
		}
		setupCtx, stopSetup := context.WithTimeout(ctx, 15*time.Second)
		err = client.AttachPython(setupCtx, attachCfg)
		stopSetup()
		if err != nil {
			finish(tr.DebugFailed(err.Error()))
			return
		}
		w.runRemoteAttachedDAPSession(ctx, tree, session, client, breakpointRevision, procDone, finish)
	}()
}

func (w *workbench) runRemoteAttachedDAPSession(ctx context.Context, tree *projectTree, session *goDebugSession,
	client *godebug.Client, breakpointRevision uint64, procDone <-chan error, finish func(string)) {
	cx, tr := w.cx, locales.For(w.cx)
	valid := func() bool { return w.debugSessionCurrent(tree, session) }
	verification := client.BreakpointVerification()
	cx.Post(func() {
		if valid() {
			session.client.Set(client)
			session.verification.Set(verification)
			if tree.debug.breakpointRevision != breakpointRevision {
				w.syncDebugBreakpoints(tree, session, client)
			}
			if session.stopped.Get() == nil {
				session.status.Set(tr.ExecutionRunning())
			}
		}
	})
	outBatch := newConsoleBatcher(cx.Post, func(chunks []runOutput) {
		if valid() {
			session.appendOutput(chunks)
		}
	})
	flushFinish := func(status string) {
		cx.Post(func() {
			outBatch.Flush()
			outBatch.Stop()
		})
		finish(status)
	}
	for {
		select {
		case <-ctx.Done():
			flushFinish(tr.ExecutionStopped())
			return
		case err := <-procDone:
			if err != nil && ctx.Err() == nil {
				flushFinish(tr.DebugFailed(err.Error()))
			} else {
				flushFinish(tr.ExecutionSucceeded())
			}
			return
		case event, ok := <-client.Events():
			if !ok {
				flushFinish(tr.ExecutionStopped())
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
				if event.Body.Category == "stderr" {
					chunk.stream = workspace.GoStderr
				}
				outBatch.Add(chunk)
			case *dap.TerminatedEvent:
				flushFinish(tr.ExecutionSucceeded())
				return
			}
		}
	}
}
