package workbench

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/nsgo-dev/nsgo/base/terminal"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	pythonConsolePaneID = "pythonConsole"
	pythonConsoleToolID = "toolwindow.pythonConsole"
	pythonConsoleExecID = "python.executeInConsole"
)

type projectPythonConsole struct {
	terminal    *core.Signal[*terminal.Terminal]
	starting    *core.Signal[bool]
	running     *core.Signal[bool]
	exited      *core.Signal[bool]
	used        *core.Signal[bool]
	message     *core.Signal[string]
	interpreter *core.Signal[string]
	cancel      context.CancelFunc
	ref         terminal.Ref
	pendingSend []string
	generation  uint64
}

func newProjectPythonConsole(cx *core.Scope) *projectPythonConsole {
	return &projectPythonConsole{
		terminal:    core.NewSignal[*terminal.Terminal](cx, nil),
		starting:    core.NewSignal(cx, false),
		running:     core.NewSignal(cx, false),
		exited:      core.NewSignal(cx, false),
		used:        core.NewSignal(cx, false),
		message:     core.NewSignal(cx, ""),
		interpreter: core.NewSignal(cx, ""),
	}
}

func (c *projectPythonConsole) stop() {
	if c == nil {
		return
	}
	c.generation++
	c.pendingSend = nil
	if c.cancel != nil {
		c.cancel()
		c.cancel = nil
	}
	if sess := c.terminal.GetUntracked(); sess != nil {
		_ = sess.Close()
	}
	c.starting.Set(false)
	c.running.Set(false)
	if c.terminal.GetUntracked() != nil {
		c.exited.Set(true)
	}
}

func (c *projectPythonConsole) dispose() {
	if c == nil {
		return
	}
	c.generation++
	c.pendingSend = nil
	if c.cancel != nil {
		c.cancel()
		c.cancel = nil
	}
	if sess := c.terminal.GetUntracked(); sess != nil {
		_ = sess.Close()
		c.terminal.Set(nil)
	}
	c.starting.Set(false)
	c.running.Set(false)
	c.exited.Set(false)
}

type pythonConsoleLaunchConfig struct {
	InterpreterPath  string
	InterpreterLabel string
	Args             []string
	Dir              string
	Env              []string
	PlotShimDir      string
	PlotCaptureDir   string
}

func (w *workbench) preparePythonConsoleLaunch(tree *projectTree) (pythonConsoleLaunchConfig, error) {
	if tree == nil {
		return pythonConsoleLaunchConfig{}, errors.New("no project open")
	}
	if !tree.trusted.Get() || tree.tools == nil {
		return pythonConsoleLaunchConfig{}, workspace.ErrRestricted
	}
	root := projectRootPath(tree)
	prefs := w.effectivePythonConsolePreferences(root)

	interp := tree.pythonSDK.Get()
	if !interp.Valid || interp.Path == "" {
		interp = w.effectivePythonInterpreter(root)
	}
	exePath := strings.TrimSpace(prefs.InterpreterPath)
	label := ""
	if exePath != "" {
		exePath = filepath.Clean(exePath)
		label = filepath.Base(exePath)
	} else if interp.Path != "" {
		exePath = interp.Path
		label = interp.Name
		if label == "" {
			label = filepath.Base(exePath)
		}
	}
	if exePath == "" {
		return pythonConsoleLaunchConfig{}, errors.New(locales.For(w.cx).PythonConsoleNoInterpreter())
	}

	dir := strings.TrimSpace(prefs.WorkingDirectory)
	if dir == "" {
		dir = root
	} else if !filepath.IsAbs(dir) {
		dir = filepath.Join(root, dir)
	}
	dir = filepath.Clean(dir)

	var env []string
	env = append(env, "PYTHONUNBUFFERED=1")
	if interp.VenvRoot != "" && prefs.InterpreterPath == "" {
		if workspace.IsCondaEnvRoot(interp.VenvRoot) || interp.Kind == workspace.PythonKindConda {
			env = append(env, "CONDA_PREFIX="+interp.VenvRoot, "CONDA_DEFAULT_ENV="+filepath.Base(interp.VenvRoot))
		} else {
			env = append(env, "VIRTUAL_ENV="+interp.VenvRoot)
		}
		binDir := filepath.Dir(interp.Path)
		if existingPath := os.Getenv("PATH"); existingPath != "" {
			env = append(env, "PATH="+binDir+string(os.PathListSeparator)+existingPath)
		} else {
			env = append(env, "PATH="+binDir)
		}
	}
	var extraPaths []string
	var shimDir, plotsDir string
	if sd, pd, err := workspace.PreparePlotCaptureDir(); err == nil {
		shimDir, plotsDir = sd, pd
		extraPaths = append(extraPaths, shimDir)
		env = append(env, workspace.PlotCaptureEnvVar+"="+plotsDir)
	}
	for _, p := range w.effectivePythonExtraPaths(root) {
		if !filepath.IsAbs(p) {
			extraPaths = append(extraPaths, filepath.Join(root, p))
		} else {
			extraPaths = append(extraPaths, p)
		}
	}
	if len(extraPaths) > 0 {
		if curPyPath := os.Getenv("PYTHONPATH"); curPyPath != "" {
			extraPaths = append(extraPaths, curPyPath)
		}
		env = append(env, "PYTHONPATH="+strings.Join(extraPaths, string(os.PathListSeparator)))
	}
	// Auto-configure DJANGO_SETTINGS_MODULE for Django projects unless overridden by user env.
	userEnv := parseEnvLines(prefs.Environment)
	if dj := workspace.DetectDjangoProject(root); dj != nil && dj.SettingsModule != "" {
		hasDjangoEnv := false
		for _, entry := range userEnv {
			if strings.HasPrefix(entry, "DJANGO_SETTINGS_MODULE=") {
				hasDjangoEnv = true
				break
			}
		}
		if !hasDjangoEnv {
			env = append(env, "DJANGO_SETTINGS_MODULE="+dj.SettingsModule)
		}
	}
	env = append(env, userEnv...)

	args := []string{exePath, "-i", "-u"}
	if script := strings.TrimSpace(prefs.StartingScript); script != "" {
		args = append(args, "-c", prefs.StartingScript)
	}
	return pythonConsoleLaunchConfig{
		InterpreterPath:  exePath,
		InterpreterLabel: label,
		Args:             args,
		Dir:              dir,
		Env:              env,
		PlotShimDir:      shimDir,
		PlotCaptureDir:   plotsDir,
	}, nil
}

func (w *workbench) pythonConsoleActions(projectRequired, editorRequired func(locales.Messages) string) actionCatalog {
	return actionCatalog{
		{
			id: pythonConsoleToolID, label: locales.Messages.PythonConsole, menu: locales.Messages.ToolsMenu,
			keyWhen: core.KeyAlways, reason: projectRequired, run: w.togglePythonConsole,
		},
		{
			id: pythonConsoleExecID, label: locales.Messages.PythonExecuteInConsole, menu: locales.Messages.CodeMenu,
			shortcut: "alt+shift+e", keyWhen: core.KeyAlways, editorOnly: true,
			reason: func(tr locales.Messages) string {
				if why := editorRequired(tr); why != "" {
					return why
				}
				tab := w.active.Get()
				if !pythonFile(tab.path.Get()) && editorLanguage(tab.fileType) != "python" {
					return tr.RequiresPythonFile()
				}
				return ""
			},
			run: w.executeSelectionInPythonConsole,
		},
	}
}

func (w *workbench) togglePythonConsole() {
	tree := w.project.Get()
	if tree == nil || tree.pythonConsole == nil {
		return
	}
	if w.hideFocusedDock(tree, pythonConsolePaneID) {
		return
	}
	tree.pythonConsole.used.Set(true)
	tree.docks.show(pythonConsolePaneID)
	if !tree.trusted.Get() {
		w.focusDock(tree, pythonConsolePaneID, func() {
			if ref := tree.docks.contentRefs[pythonConsolePaneID]; ref != nil {
				ref.Focus()
			}
		})
		return
	}
	if tree.pythonConsole.terminal.Get() == nil && !tree.pythonConsole.starting.Get() {
		w.startPythonConsole(tree, "")
	} else {
		w.focusDock(tree, pythonConsolePaneID, tree.pythonConsole.ref.Focus)
	}
}

func (w *workbench) startPythonConsole(tree *projectTree, initialSnippet string) {
	if tree == nil || tree.pythonConsole == nil {
		return
	}
	console := tree.pythonConsole
	console.used.Set(true)
	if !tree.trusted.Get() || tree.tools == nil {
		console.stop()
		console.message.Set(locales.For(w.cx).PythonConsoleRestrictedBody())
		return
	}

	cfg, err := w.preparePythonConsoleLaunch(tree)
	if err != nil {
		console.stop()
		console.message.Set(err.Error())
		return
	}

	// Stop any previous session cleanly before launching replacement.
	if console.cancel != nil {
		console.cancel()
		console.cancel = nil
	}
	if prev := console.terminal.GetUntracked(); prev != nil {
		_ = prev.Close()
	}

	console.generation++
	gen := console.generation
	ctx, cancel := context.WithCancel(tree.tools)
	console.cancel = cancel
	if initialSnippet != "" {
		console.pendingSend = append(console.pendingSend, initialSnippet)
	}
	w.cx.Batch(func() {
		console.starting.Set(true)
		console.running.Set(false)
		console.exited.Set(false)
		console.message.Set("")
		console.interpreter.Set(cfg.InterpreterLabel)
		console.terminal.Set(nil)
	})

	cx := w.cx
	tr := locales.For(cx)
	prefs := w.effectiveTerminalPreferences(projectRootPath(tree))
	go func() {
		session, startErr := terminal.New(terminal.Options{
			Command:     cfg.Args,
			Dir:         cfg.Dir,
			Env:         cfg.Env,
			Cursor:      prefs.Cursor,
			CursorBlink: prefs.CursorBlink,
			OnExit: func(int) {
				cx.Post(func() {
					if ctx.Err() != nil || w.project.Get() != tree || console.generation != gen {
						return
					}
					console.starting.Set(false)
					console.running.Set(false)
					console.exited.Set(true)
				})
			},
		})
		if session != nil {
			context.AfterFunc(ctx, func() {
				_ = session.Close()
				if cfg.PlotShimDir != "" {
					_ = os.RemoveAll(cfg.PlotShimDir)
				}
			})
			if cfg.PlotCaptureDir != "" {
				go w.watchPlotCaptureDirectory(ctx, tree, cfg.PlotCaptureDir, tr.PythonConsole())
			}
		} else if cfg.PlotShimDir != "" {
			_ = os.RemoveAll(cfg.PlotShimDir)
		}
		cx.Post(func() {
			if ctx.Err() != nil || w.project.Get() != tree || console.generation != gen {
				if session != nil {
					_ = session.Close()
				}
				return
			}
			console.starting.Set(false)
			if startErr != nil {
				console.running.Set(false)
				console.exited.Set(false)
				console.message.Set(tr.PythonConsoleStartFailed(w.reason(startErr)))
				return
			}
			console.terminal.Set(session)
			console.running.Set(true)
			console.exited.Set(false)
			if len(console.pendingSend) > 0 {
				queued := console.pendingSend
				console.pendingSend = nil
				for _, snippet := range queued {
					session.Send([]byte(snippet))
				}
			}
			cx.Post(func() {
				if ctx.Err() == nil && w.project.Get() == tree && tree.docks.visible(pythonConsolePaneID) {
					console.ref.Focus()
				}
			})
		})
	}()
}

func (w *workbench) restartPythonConsole(tree *projectTree) {
	if tree == nil || tree.pythonConsole == nil {
		return
	}
	w.startPythonConsole(tree, "")
}

func (w *workbench) interruptPythonConsole(tree *projectTree) {
	if tree == nil || tree.pythonConsole == nil {
		return
	}
	if sess := tree.pythonConsole.terminal.Get(); sess != nil && tree.pythonConsole.running.Get() {
		sess.Send([]byte{0x03}) // Ctrl+C / SIGINT
	}
}

func (w *workbench) stopPythonConsole(tree *projectTree) {
	if tree == nil || tree.pythonConsole == nil {
		return
	}
	tree.pythonConsole.stop()
}

func (w *workbench) clearPythonConsole(tree *projectTree) {
	if tree == nil || tree.pythonConsole == nil {
		return
	}
	if sess := tree.pythonConsole.terminal.Get(); sess != nil {
		sess.ClearScreen()
		sess.ClearScrollback()
	}
}

func (w *workbench) executeSelectionInPythonConsole() {
	tree, tab := w.project.Get(), w.active.Get()
	if tree == nil || tab == nil || tree.pythonConsole == nil {
		return
	}
	if !tree.trusted.Get() || tree.tools == nil {
		tree.pythonConsole.used.Set(true)
		tree.docks.show(pythonConsolePaneID)
		return
	}
	snippet := extractPythonConsoleSnippet(tab)
	if snippet == "" {
		return
	}
	payload := formatPythonConsolePayload(snippet)
	console := tree.pythonConsole
	console.used.Set(true)
	tree.docks.show(pythonConsolePaneID)

	if sess := console.terminal.Get(); sess != nil && console.running.Get() && !console.exited.Get() {
		sess.Send([]byte(payload))
		w.focusDock(tree, pythonConsolePaneID, console.ref.Focus)
		return
	}
	if console.starting.Get() {
		console.pendingSend = append(console.pendingSend, payload)
		return
	}
	w.startPythonConsole(tree, payload)
}

func extractPythonConsoleSnippet(tab *buffer) string {
	if tab == nil {
		return ""
	}
	if selected := tab.ref.SelectedText(); strings.TrimSpace(selected) != "" {
		return dedentPythonSnippet(selected)
	}
	index := workspace.IndexText(tab.text)
	offset := index.Offset(workspace.Position(tab.caret.Get()))
	start, end := smartLine(tab.text, offset)
	line := strings.TrimSpace(tab.text[start:end])
	return line
}

func dedentPythonSnippet(snippet string) string {
	snippet = strings.ReplaceAll(snippet, "\r\n", "\n")
	lines := strings.Split(snippet, "\n")
	minIndent := -1
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		n := len(line) - len(strings.TrimLeft(line, " \t"))
		if minIndent < 0 || n < minIndent {
			minIndent = n
		}
	}
	if minIndent > 0 {
		for i, line := range lines {
			if len(line) >= minIndent && strings.TrimSpace(line) != "" {
				lines[i] = line[minIndent:]
			}
		}
	}
	return strings.TrimRight(strings.Join(lines, "\n"), " \t\n")
}

func formatPythonConsolePayload(snippet string) string {
	snippet = strings.ReplaceAll(snippet, "\r\n", "\n")
	snippet = strings.TrimRight(snippet, "\n")
	if snippet == "" {
		return ""
	}
	lines := strings.Split(snippet, "\n")
	// Convert newlines to CR for PTY input; add a trailing blank CR for multi-line
	// compound blocks so Python REPL executes the block immediately.
	out := strings.Join(lines, "\r") + "\r"
	if len(lines) > 1 {
		out += "\r"
	}
	return out
}

func (w *workbench) pythonConsoleView(cx *core.Scope, tree *projectTree) core.Node {
	tr := locales.For(cx)
	console := tree.pythonConsole

	// Ensure revoking project trust immediately tears down any active console session.
	cx.Effect(func() {
		if !tree.trusted.Get() && (console.running.Get() || console.starting.Get() || console.terminal.Get() != nil) {
			console.dispose()
		}
	})

	font := core.NewMemoFunc(cx, func() core.Font {
		return w.effectiveTerminalPreferences(projectRootPath(tree)).font(w.currentEditorFont.Get())
	}, core.Font.Equal)
	theme := core.NewMemo(cx, func() terminal.Theme { return w.terminalTheme(cx) })
	cursorBlink := core.NewMemo(cx, func() bool {
		return w.effectiveTerminalPreferences(projectRootPath(tree)).CursorBlink
	})
	var syncedSession *terminal.Terminal
	var syncedBlink bool
	cx.Effect(func() {
		blink := cursorBlink.Get()
		session := console.terminal.Get()
		if session == nil {
			syncedSession = nil
			return
		}
		if syncedSession == session && syncedBlink != blink {
			session.SetCursorBlink(blink)
		}
		syncedSession, syncedBlink = session, blink
	})

	restartBtn := terminalHeaderButton(cx, "pythonConsole.restart", tr.PythonConsoleRestart, icons.Rerun, 22, 14, func() {
		w.restartPythonConsole(tree)
	})
	restartBtn.Disabled = func() bool { return !tree.trusted.Get() }

	interruptBtn := terminalHeaderButton(cx, "pythonConsole.interrupt", tr.PythonConsoleInterrupt, icons.Pause, 22, 14, func() {
		w.interruptPythonConsole(tree)
	})
	interruptBtn.Disabled = func() bool { return !console.running.Get() }

	stopBtn := terminalHeaderButton(cx, "pythonConsole.stop", tr.PythonConsoleStop, icons.Stop, 22, 14, func() {
		w.stopPythonConsole(tree)
	})
	stopBtn.Disabled = func() bool { return !console.running.Get() && !console.starting.Get() }

	clearBtn := terminalHeaderButton(cx, "pythonConsole.clear", tr.PythonConsoleClear, icons.Delete, 22, 14, func() {
		w.clearPythonConsole(tree)
	})
	clearBtn.Disabled = func() bool { return console.terminal.Get() == nil }

	settingsBtn := terminalHeaderButton(cx, "pythonConsole.settings", tr.PythonConsoleSettings, icons.Settings, 22, 14, func() {
		w.showSettingsPage(pythonConsoleSettingsPage)
	})

	hideBtn := terminalHeaderButton(cx, "pythonConsole.hide", tr.PythonConsoleHide, icons.Hide, 20, 16, func() {
		w.hideDock(tree, pythonConsolePaneID)
	})

	statusBadge := core.Text{
		TestID: "pythonConsole.status",
		ContentFunc: func() string {
			if !tree.trusted.Get() {
				return tr.PythonConsoleRestrictedTitle()
			}
			switch {
			case console.starting.Get():
				return tr.PythonConsoleStarting()
			case console.running.Get():
				if interp := console.interpreter.Get(); interp != "" {
					return interp + " · " + tr.PythonConsoleRunning()
				}
				return tr.PythonConsoleRunning()
			case console.exited.Get():
				return tr.PythonConsoleStopped()
			default:
				return ""
			}
		},
		MaxLines:  1,
		Style:     core.Style{FontSize: labelSize, Margin: core.Edges{Left: 8}, TextOverflow: core.EllipsizeTail, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
		StyleFunc: ui.Colored(role(cx, "textMuted")),
	}

	header := core.View{
		TestID: "pythonConsole.header",
		Style:  row.Merge(core.Style{FlexShrink: core.NoShrink, Padding: core.Symmetric(0, 8), Gap: 4, Borders: core.Edges{Bottom: 1}}),
		StyleFunc: func() core.Style {
			return core.Style{Height: core.Pt(w.metrics().header), BorderColor: role(cx, "line")()}
		},
		Children: []core.Node{
			icons.View(icons.Python, 14, role(cx, "secondary")),
			core.Text{ContentFunc: tr.PythonConsole, TestID: "pythonConsole.title", MaxLines: 1,
				Style: core.Style{FontWeight: ui.Semibold, Margin: core.Edges{Left: 2, Right: 4}, FlexShrink: core.NoShrink}},
			restartBtn, interruptBtn, stopBtn, clearBtn, settingsBtn,
			statusBadge,
			core.View{Style: fill},
			hideBtn,
		},
	}

	type pythonConsoleViewConfig struct {
		noLinkHighlight bool
		optionAsMeta    bool
		escapeToEditor  bool
	}
	consoleViewCfg := core.NewMemo(cx, func() pythonConsoleViewConfig {
		p := w.effectiveTerminalPreferences(projectRootPath(tree))
		return pythonConsoleViewConfig{
			noLinkHighlight: p.NoLinkHighlight,
			optionAsMeta:    p.OptionAsMeta,
			escapeToEditor:  p.EscapeToEditor,
		}
	})

	body := core.Dynamic(func(cx *core.Scope) core.Node {
		if !tree.trusted.Get() {
			return core.View{
				TestID: "pythonConsole.restricted",
				Style:  fill.Merge(center).Merge(core.Style{Direction: core.Column, Gap: 8, Padding: core.All(16)}),
				Children: []core.Node{
					core.Text{ContentFunc: tr.PythonConsoleRestrictedTitle, Style: core.Style{FontWeight: ui.Semibold}},
					core.Text{ContentFunc: tr.PythonConsoleRestrictedBody, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
					ui.Button{
						TestID:   "pythonConsole.trustProject",
						TextFunc: tr.TrustProject,
						Variant:  ui.ButtonOutline,
						OnPress:  func() { w.runAction(trustProjectID) },
					},
				},
			}
		}
		session := console.terminal.Get()
		if session == nil {
			return core.View{
				TestID: "pythonConsole.empty",
				Style:  fill.Merge(center).Merge(core.Style{Direction: core.Column, Gap: 8, Padding: core.All(16)}),
				Children: []core.Node{
					notice(cx, "pythonConsole.message", console.message),
					core.Show{When: console.starting.Get, Then: func(cx *core.Scope) core.Node {
						return w.busySpinner(cx, 16, tr.PythonConsoleStarting)
					}, Else: func(cx *core.Scope) core.Node {
						return core.Text{ContentFunc: tr.PythonConsoleEmptyHint, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))}
					}},
				},
			}
		}
		palette := theme.Get()
		cfg := consoleViewCfg.Get()
		var passKeys []string
		if cfg.escapeToEditor {
			passKeys = []string{"escape"}
		}
		return core.View{
			TestID: "pythonConsole.output",
			Style:  fill.Merge(core.Style{Padding: core.Edges{Left: 8, Top: 6}}),
			Children: []core.Node{
				notice(cx, "pythonConsole.message", console.message),
				terminal.View{
					Terminal: session, Ref: &console.ref, Font: font.Get(),
					LabelFunc: tr.PythonConsole, TestID: "pythonConsole-session", Style: fill,
					NoLinkHighlight: cfg.noLinkHighlight, OptionAsMeta: cfg.optionAsMeta,
					PassKeys: passKeys,
					Theme:    &palette, DarkTheme: &palette, Padding: terminal.Padding{X: -1, Y: -1}, MinimumContrast: 4.5,
					RightClickAction: terminal.RightClickIgnore,
					MouseReporting:   func() bool { return w.effectiveTerminalPreferences(projectRootPath(tree)).MouseReporting },
					OnOpenLink:       func(link terminal.Link) bool { return w.openTerminalLink(tree, link) },
					OnFocus:          func() { w.autoSaveOnSwitch() },
				},
			},
		}
	})

	return core.View{
		TestID:    "python-console-tool-window",
		Role:      core.RoleRegion,
		LabelFunc: tr.PythonConsole,
		Style:     fill.Merge(core.Style{Overflow: core.Hidden}),
		StyleFunc: func() core.Style {
			return core.Style{Background: w.toolWindowSurface(cx), CornerRadius: w.metrics().radius}
		},
		Children: []core.Node{header, body},
	}
}
