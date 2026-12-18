package workbench

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func isPythonFrameworkConfig(c goRunConfig) bool {
	switch c.TypeID {
	case "django-server", "flask", "fastapi", "celery":
		return true
	}
	return false
}

func isPythonDebugServerConfig(c goRunConfig) bool {
	return c.TypeID == "python-debug-server"
}

func isPythonRunConfig(c goRunConfig) bool {
	return c.TypeID == "python" || isPythonFrameworkConfig(c)
}

func isPythonTestConfig(c goRunConfig) bool {
	return c.TypeID == "pytest" || c.TypeID == "python-unittest"
}

func isPythonRemoteConfig(c goRunConfig) bool {
	return c.TypeID == "python-remote" || isPythonDebugServerConfig(c)
}

func isPythonConfig(c goRunConfig) bool {
	return isPythonRunConfig(c) || isPythonTestConfig(c) || isPythonRemoteConfig(c)
}

func isTestRunConfig(c goRunConfig) bool {
	return (c.TypeID == "" && c.Task.Kind == workspace.GoTest) || isPythonTestConfig(c) || isJSTestConfig(c)
}

func pythonTargetModeForConfig(c goRunConfig) string {
	if c.PythonTargetMode == workspace.PythonTargetModule {
		return workspace.PythonTargetModule
	}
	return workspace.PythonTargetScript
}

func pythonTestRunnerForConfig(c goRunConfig) string {
	if c.PythonTestRunner == workspace.PythonTestRunnerUnittest || c.PythonTestRunner == workspace.PythonTestRunnerPytest {
		return c.PythonTestRunner
	}
	if c.TypeID == "python-unittest" {
		return workspace.PythonTestRunnerUnittest
	}
	return workspace.PythonTestRunnerPytest
}

func projectHasGoFiles(root string) bool {
	if root == "" {
		return false
	}
	for _, marker := range []string{"go.mod", "go.work"} {
		if _, err := os.Stat(filepath.Join(root, marker)); err == nil {
			return true
		}
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(strings.ToLower(entry.Name()), ".go") {
			return true
		}
	}
	return false
}

func projectHasPytestMarker(root string) bool {
	for _, marker := range []string{"pytest.ini", "conftest.py", ".pytest_cache"} {
		if _, err := os.Stat(filepath.Join(root, marker)); err == nil {
			return true
		}
	}
	if data, err := os.ReadFile(filepath.Join(root, "pyproject.toml")); err == nil {
		if strings.Contains(string(data), "[tool.pytest") {
			return true
		}
	}
	return false
}

func defaultPythonRunConfigs(root string) []goRunConfig {
	var items []goRunConfig
	fw := workspace.DetectPythonWebFrameworks(root)
	if fw.Django != nil && fw.Django.ManagePy != "" {
		items = append(items, goRunConfig{
			ID:                   "python:django-server",
			Name:                 "Django Server",
			TypeID:               "django-server",
			PythonTarget:         fw.Django.ManagePy,
			DjangoSettingsModule: fw.Django.SettingsModule,
			RemoteHost:           "127.0.0.1",
			RemotePort:           "8000",
			WorkingDirectory:     ".",
		})
	}
	if fw.FlaskApp != "" {
		items = append(items, goRunConfig{
			ID:               "python:flask",
			Name:             "Flask Server",
			TypeID:           "flask",
			PythonTarget:     fw.FlaskApp,
			RemoteHost:       "127.0.0.1",
			RemotePort:       "5000",
			WorkingDirectory: ".",
		})
	}
	if fw.FastAPIApp != "" {
		items = append(items, goRunConfig{
			ID:               "python:fastapi",
			Name:             "FastAPI (" + fw.FastAPIApp + ")",
			TypeID:           "fastapi",
			PythonTarget:     fw.FastAPIApp,
			RemoteHost:       "127.0.0.1",
			RemotePort:       "8000",
			WorkingDirectory: ".",
		})
	}
	if fw.CeleryApp != "" {
		items = append(items, goRunConfig{
			ID:               "python:celery",
			Name:             "Celery Worker (" + fw.CeleryApp + ")",
			TypeID:           "celery",
			PythonTarget:     fw.CeleryApp,
			ArgumentsText:    "-l info",
			WorkingDirectory: ".",
		})
	}
	for _, script := range []string{"main.py", "app.py"} {
		if info, err := os.Stat(filepath.Join(root, script)); err == nil && !info.IsDir() {
			items = append(items, goRunConfig{
				ID:               "python:script:" + script,
				Name:             script,
				TypeID:           "python",
				PythonTargetMode: workspace.PythonTargetScript,
				PythonTarget:     script,
				WorkingDirectory: ".",
			})
			break
		}
	}
	if projectHasPytestMarker(root) {
		items = append(items, goRunConfig{
			ID:               "python:pytest",
			Name:             "pytest",
			TypeID:           "pytest",
			PythonTestRunner: workspace.PythonTestRunnerPytest,
			WorkingDirectory: ".",
		})
	} else {
		items = append(items, goRunConfig{
			ID:               "python:unittest",
			Name:             "Python tests (unittest)",
			TypeID:           "python-unittest",
			PythonTestRunner: workspace.PythonTestRunnerUnittest,
			WorkingDirectory: ".",
		})
	}
	return items
}

func (w *workbench) resolvePythonConfigInterpreter(tree *projectTree, config goRunConfig) (workspace.PythonInterpreter, error) {
	if tree == nil {
		return workspace.PythonInterpreter{}, fmt.Errorf("no project open")
	}
	if explicit := strings.TrimSpace(config.PythonInterpreter); explicit != "" {
		clean := filepath.Clean(explicit)
		if probed, err := workspace.ProbePythonInterpreter(context.Background(), clean, false); err == nil && probed.Valid {
			return probed, nil
		}
		return workspace.PythonInterpreter{Path: clean, Name: filepath.Base(clean), Valid: true}, nil
	}
	interp := tree.pythonSDK.Get()
	if !interp.Valid || interp.Path == "" {
		interp = w.effectivePythonInterpreter(tree.root.Path)
	}
	if interp.Path == "" {
		return workspace.PythonInterpreter{}, fmt.Errorf("%s", locales.For(w.cx).PythonConsoleNoInterpreter())
	}
	return interp, nil
}

func (w *workbench) pythonPreferredTestRunner(tree *projectTree, path, source string) string {
	if strings.Contains(source, "unittest.TestCase") || strings.Contains(source, "import unittest") || strings.Contains(source, "from unittest") {
		return workspace.PythonTestRunnerUnittest
	}
	if tree != nil && projectHasPytestMarker(tree.root.Path) {
		return workspace.PythonTestRunnerPytest
	}
	if tree != nil {
		interp := tree.pythonSDK.Get()
		if !interp.Valid || interp.Path == "" {
			interp = w.effectivePythonInterpreter(tree.root.Path)
		}
		if len(interp.SitePackages) > 0 {
			if pkgs, err := workspace.ScanPythonPackages(interp.SitePackages); err == nil {
				for _, pkg := range pkgs {
					if pkg.NormalizedName == "pytest" {
						return workspace.PythonTestRunnerPytest
					}
				}
			}
		}
	}
	if strings.Contains(source, "import pytest") || strings.Contains(source, "from pytest") {
		return workspace.PythonTestRunnerPytest
	}
	return workspace.PythonTestRunnerUnittest
}

func (w *workbench) pythonTargetRunConfig(tree *projectTree, path, source string, target *workspace.PythonRunnableTarget) goRunConfig {
	relPath := filepath.ToSlash(filepath.Clean(path))
	if target == nil || target.Kind == workspace.PythonRunnableScript {
		return goRunConfig{
			Name:             filepath.Base(relPath),
			TypeID:           "python",
			PythonTargetMode: workspace.PythonTargetScript,
			PythonTarget:     relPath,
			WorkingDirectory: ".",
		}
	}
	if target.Kind == workspace.PythonRunnableDoctest {
		label := "doctest " + target.Name
		if target.ClassName != "" {
			label = "doctest " + target.ClassName + "." + target.Name
		}
		if tree != nil && projectHasPytestMarker(tree.root.Path) {
			return goRunConfig{
				Name:             label,
				TypeID:           "pytest",
				PythonTestRunner: workspace.PythonTestRunnerPytest,
				PythonTarget:     relPath,
				ArgumentsText:    "--doctest-modules",
				WorkingDirectory: ".",
			}
		}
		return goRunConfig{
			Name:             label,
			TypeID:           "python",
			PythonTargetMode: workspace.PythonTargetModule,
			PythonTarget:     "doctest",
			ArgumentsText:    "-v " + relPath,
			WorkingDirectory: ".",
		}
	}
	runner := w.pythonPreferredTestRunner(tree, relPath, source)
	typeID := "pytest"
	if runner == workspace.PythonTestRunnerUnittest {
		typeID = "python-unittest"
	}
	var testTarget, name string
	switch target.Kind {
	case workspace.PythonRunnableClass:
		testTarget = relPath + "::" + target.Name
		name = target.Name
	case workspace.PythonRunnableMethod:
		testTarget = relPath + "::" + target.ClassName + "::" + target.Name
		name = target.ClassName + "." + target.Name
	case workspace.PythonRunnableFunction:
		testTarget = relPath + "::" + target.Name
		name = target.Name
	}
	return goRunConfig{
		Name:             name,
		TypeID:           typeID,
		PythonTestRunner: runner,
		PythonTarget:     testTarget,
		WorkingDirectory: ".",
	}
}

func (w *workbench) pythonRunConfigForTab(tree *projectTree, tab *buffer) (goRunConfig, bool) {
	if tab == nil || tab.input != nil {
		return goRunConfig{}, false
	}
	path := tab.path.Get()
	if !filepath.IsLocal(path) || !pythonFile(path) {
		return goRunConfig{}, false
	}
	caretLine := tab.caret.Get().Line
	targets := workspace.FindPythonRunnableTargets(path, tab.text)

	// Find the nearest test function/method/class at or enclosing the caret line.
	var best *workspace.PythonRunnableTarget
	for i := range targets {
		t := targets[i]
		if t.Kind == workspace.PythonRunnableScript {
			continue
		}
		if t.Line <= caretLine {
			// Prefer the closest preceding test method/function; fall back to class if no method yet.
			if best == nil || t.Line >= best.Line {
				copyTarget := t
				best = &copyTarget
			}
		}
	}
	if best != nil && (workspace.IsPythonTestFile(path) || best.Kind == workspace.PythonRunnableClass || best.Kind == workspace.PythonRunnableMethod || best.Kind == workspace.PythonRunnableFunction) {
		return w.pythonTargetRunConfig(tree, path, tab.text, best), true
	}
	if workspace.IsPythonTestFile(path) {
		runner := w.pythonPreferredTestRunner(tree, path, tab.text)
		typeID := "pytest"
		if runner == workspace.PythonTestRunnerUnittest {
			typeID = "python-unittest"
		}
		return goRunConfig{
			Name:             filepath.Base(path),
			TypeID:           typeID,
			PythonTestRunner: runner,
			PythonTarget:     filepath.ToSlash(filepath.Clean(path)),
			WorkingDirectory: ".",
		}, true
	}
	return w.pythonTargetRunConfig(tree, path, tab.text, nil), true
}

func (w *workbench) buildPythonRunTask(tree *projectTree, config goRunConfig) (workspace.PythonRunTask, error) {
	interp, err := w.resolvePythonConfigInterpreter(tree, config)
	if err != nil {
		return workspace.PythonRunTask{}, err
	}
	args, err := parseRunArguments(config.ArgumentsText)
	if err != nil {
		return workspace.PythonRunTask{}, err
	}
	env, err := parseRunEnvironment(config.GenericEnvironment)
	if err != nil {
		return workspace.PythonRunTask{}, err
	}
	target := strings.TrimSpace(config.PythonTarget)
	mode := pythonTargetModeForConfig(config)
	switch config.TypeID {
	case "django-server":
		mode = workspace.PythonTargetScript
		if target == "" {
			target = "manage.py"
		}
		host := strings.TrimSpace(config.RemoteHost)
		if host == "" {
			host = "127.0.0.1"
		}
		port := strings.TrimSpace(config.RemotePort)
		if port == "" {
			port = "8000"
		}
		fwArgs := []string{"runserver", host + ":" + port}
		if config.PythonFrameworkNoReload {
			fwArgs = append(fwArgs, "--noreload")
		}
		args = append(fwArgs, args...)
		if settingsMod := strings.TrimSpace(config.DjangoSettingsModule); settingsMod != "" {
			env = appendIfMissingEnv(env, "DJANGO_SETTINGS_MODULE", settingsMod)
		}
	case "flask":
		mode = workspace.PythonTargetModule
		appSpec := target
		if appSpec == "" {
			appSpec = "app"
		}
		target = "flask"
		host := strings.TrimSpace(config.RemoteHost)
		if host == "" {
			host = "127.0.0.1"
		}
		port := strings.TrimSpace(config.RemotePort)
		if port == "" {
			port = "5000"
		}
		fwArgs := []string{"--app", appSpec, "run", "--host", host, "--port", port}
		if config.PythonFrameworkNoReload {
			fwArgs = append(fwArgs, "--no-reload", "--no-debugger")
		}
		args = append(fwArgs, args...)
	case "fastapi":
		mode = workspace.PythonTargetModule
		appSpec := target
		if appSpec == "" {
			appSpec = "main:app"
		}
		target = "uvicorn"
		host := strings.TrimSpace(config.RemoteHost)
		if host == "" {
			host = "127.0.0.1"
		}
		port := strings.TrimSpace(config.RemotePort)
		if port == "" {
			port = "8000"
		}
		fwArgs := []string{appSpec, "--host", host, "--port", port}
		if !config.PythonFrameworkNoReload {
			fwArgs = append(fwArgs, "--reload")
		}
		args = append(fwArgs, args...)
	case "celery":
		mode = workspace.PythonTargetModule
		appSpec := target
		if appSpec == "" {
			appSpec = "tasks"
		}
		target = "celery"
		fwArgs := []string{"-A", appSpec, "worker"}
		args = append(fwArgs, args...)
	default:
		if target == "" && len(args) > 0 {
			// Backward compatibility for legacy generic "python" configurations
			target = args[0]
			args = args[1:]
		}
	}
	return workspace.PythonRunTask{
		Interpreter:    interp.Path,
		Mode:           mode,
		Target:         target,
		Arguments:      args,
		Directory:      config.WorkingDirectory,
		Environment:    env,
		ExtraPaths:     w.effectivePythonExtraPaths(tree.root.Path),
		VenvRoot:       interp.VenvRoot,
		OutputEncoding: w.effectiveConsolePreferences(tree.root.Path).Encoding,
	}, nil
}

func appendIfMissingEnv(env []string, key, value string) []string {
	prefix := key + "="
	for _, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			return env
		}
	}
	return append(env, prefix+value)
}

func (w *workbench) buildPythonTestTask(tree *projectTree, config goRunConfig, explicitTargets []string) (workspace.PythonTestTask, error) {
	interp, err := w.resolvePythonConfigInterpreter(tree, config)
	if err != nil {
		return workspace.PythonTestTask{}, err
	}
	args, err := parseRunArguments(config.ArgumentsText)
	if err != nil {
		return workspace.PythonTestTask{}, err
	}
	env, err := parseRunEnvironment(config.GenericEnvironment)
	if err != nil {
		return workspace.PythonTestTask{}, err
	}
	return workspace.PythonTestTask{
		Interpreter:    interp.Path,
		Runner:         pythonTestRunnerForConfig(config),
		Target:         strings.TrimSpace(config.PythonTarget),
		Targets:        explicitTargets,
		Pattern:        strings.TrimSpace(config.PythonTestPattern),
		Arguments:      args,
		Directory:      config.WorkingDirectory,
		Environment:    env,
		ExtraPaths:     w.effectivePythonExtraPaths(tree.root.Path),
		VenvRoot:       interp.VenvRoot,
		OutputEncoding: w.effectiveConsolePreferences(tree.root.Path).Encoding,
	}, nil
}

func (w *workbench) startPythonExecution(tree *projectTree, config goRunConfig) {
	if isPythonTestConfig(config) {
		task, taskErr := w.buildPythonTestTask(tree, config, nil)
		w.startExecutionTask(tree, config, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
			if taskErr != nil {
				return nil, taskErr
			}
			return nil, tree.root.RunPythonTests(ctx, task, emit)
		})
		return
	}
	task, taskErr := w.buildPythonRunTask(tree, config)
	w.startExecutionTask(tree, config, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
		if taskErr != nil {
			return nil, taskErr
		}
		var shimDir string
		if tree.plots != nil && !isPythonFrameworkConfig(config) {
			if sd, pd, err := workspace.PreparePlotCaptureDir(); err == nil {
				shimDir = sd
				defer os.RemoveAll(shimDir)
				task.ExtraPaths = append([]string{shimDir}, task.ExtraPaths...)
				task.Environment = append(task.Environment, workspace.PlotCaptureEnvVar+"="+pd)
			}
		}
		wrappedEmit := emit
		if shimDir != "" {
			wrappedEmit = func(ev workspace.GoEvent) {
				if ev.Action == "output" && strings.Contains(ev.Output, workspace.PlotMarkerPrefix) {
					var remaining []string
					for _, line := range strings.Split(strings.ReplaceAll(ev.Output, "\r\n", "\n"), "\n") {
						if filePath, title, ok := workspace.ParsePlotMarkerLine(line); ok {
							if fig, loadErr := workspace.LoadPlotFigureFromFile(filePath, title, config.Name); loadErr == nil {
								w.cx.Post(func() {
									if w.project.Get() == tree {
										w.addCapturedPlot(tree, fig)
									}
								})
							}
							continue
						}
						remaining = append(remaining, line)
					}
					ev.Output = strings.Join(remaining, "\n")
					if strings.TrimSpace(ev.Output) == "" {
						return
					}
				}
				emit(ev)
			}
		}
		return nil, tree.root.RunPython(ctx, task, wrappedEmit)
	})
}

func failedPythonTestTargets(session *goExecution) []string {
	runner := pythonTestRunnerForConfig(session.config)
	var targets []string
	for _, key := range session.order {
		test := session.tests[key]
		if test == nil || (test.action != "fail" && test.action != "error") {
			continue
		}
		var target string
		if runner == workspace.PythonTestRunnerUnittest {
			parts := []string{}
			if test.pkg != "" && test.pkg != "unittest" {
				parts = append(parts, test.pkg)
			}
			if test.name != "" {
				parts = append(parts, strings.ReplaceAll(test.name, "/", "."))
			}
			target = strings.Join(parts, ".")
		} else {
			// Restore parametrized node ID syntax (`test_add/[1-2]` -> `test_add[1-2]`) before joining with `::`.
			pytestName := strings.ReplaceAll(strings.ReplaceAll(test.name, "/[", "["), "/", "::")
			if test.name == "collection" {
				target = test.pkg
			} else if test.pkg != "" {
				target = test.pkg + "::" + pytestName
			} else {
				target = pytestName
			}
		}
		if target != "" && !slices.Contains(targets, target) {
			targets = append(targets, target)
		}
	}
	return targets
}

// --- Python Run/Test/Remote Configuration Forms ---

func (w *workbench) pythonInterpreterPicker(cx *core.Scope, tree *projectTree, current func() goRunConfig, change func(func(*goRunConfig))) core.Node {
	tr := locales.For(cx)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		w.pythonRevision.Get()
		global := w.pythonPreferences.Get()
		proj := w.pythonProjectPreferences.Get()[tree.root.Path]
		resolved, discovered := w.resolvePythonInterpreterFor(tree.root.Path, global, proj)
		defaultLabel := tr.SettingsPythonInterpreterNone()
		if resolved.Path != "" {
			name := resolved.Name
			if name == "" {
				name = filepath.Base(resolved.Path)
			}
			defaultLabel = tr.RunConfigPythonUseProjectInterpreter(name)
		}
		options := []runConfigOption[string]{
			{value: "", label: func() string { return defaultLabel }},
		}
		for _, it := range discovered {
			item := it
			options = append(options, runConfigOption[string]{
				value: item.Path,
				label: func() string { return fmt.Sprintf("%s — %s", item.Name, displayPath(item.Path)) },
			})
		}
		if selected := strings.TrimSpace(current().PythonInterpreter); selected != "" && !slices.ContainsFunc(options, func(o runConfigOption[string]) bool { return o.value == selected }) {
			sel := selected
			options = append(options, runConfigOption[string]{
				value: sel,
				label: func() string { return displayPath(sel) },
			})
		}
		return runConfigSelect(cx, "run-config.python.interpreter", tr.RunConfigPythonInterpreter,
			func() string { return current().PythonInterpreter },
			func(val string) { change(func(c *goRunConfig) { c.PythonInterpreter = val }) },
			options...)
	})
}

func (w *workbench) pythonModifyOptionsButton(cx *core.Scope, current func() goRunConfig, change func(func(*goRunConfig))) core.Node {
	tr := locales.For(cx)
	modify := base.Button{TestID: "run-config.modify", LabelFunc: tr.ModifyRunOptions,
		Style:     row.Merge(core.Style{Height: core.Pt(20), Padding: core.Symmetric(0, 4), Gap: 2, CornerRadius: 4}),
		StyleFunc: func() core.Style { return hoverStyle(cx).Merge(core.Style{Color: role(cx, "link")()}) },
		Children:  []core.Node{core.Text{ContentFunc: tr.ModifyRunOptions}, icons.View(icons.ChevronDown, 12, ui.Inherited)}}
	return menuButton(modify, func() []desktop.MenuItem {
		c := current()
		return []desktop.MenuItem{
			{Label: tr.OpenRunToolsOnStart(), Checkable: true, Checked: !c.HideToolWindow,
				OnSelect: func() { change(func(c *goRunConfig) { c.HideToolWindow = !c.HideToolWindow }) }},
			{Label: tr.FocusRunToolsOnStart(), Checkable: true, Checked: c.FocusToolWindow, Disabled: c.HideToolWindow,
				OnSelect: func() { change(func(c *goRunConfig) { c.FocusToolWindow = !c.FocusToolWindow }) }},
		}
	}, core.AlignEnd, nil)
}

func (w *workbench) pythonRunConfigForm(cx *core.Scope, tree *projectTree, current func() goRunConfig,
	change func(func(*goRunConfig))) core.Node {
	tr := locales.For(cx)
	width := core.NewSignal(cx, core.Points(600))
	wide := func() bool { return width.Get() > 360 }

	input := func(id string, label, placeholder func() string, mono bool, get func(goRunConfig) string, set func(*goRunConfig, string)) core.Input {
		return core.Input{TestID: id, LabelFunc: label, PlaceholderFunc: placeholder, NoAutoCorrect: true,
			Value: func() string { return get(current()) }, OnChange: func(value string) { change(func(c *goRunConfig) { set(c, value) }) },
			Style: fill.Merge(core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 8), CornerRadius: 4, BorderWidth: 1}),
			StyleFunc: func() core.Style {
				style := w.textStyle(bodySize).Merge(settingsFieldStyle(cx))
				if mono {
					style.FontFamily = codeFont
				}
				return style
			}}
	}
	field := func(label func() string, control core.Node) core.Node {
		return core.View{Style: core.Style{Gap: 4}, StyleFunc: func() core.Style {
			if !wide() {
				return core.Style{Direction: core.Column}
			}
			return core.Style{Direction: core.Row, Gap: 12, AlignItems: core.AlignStart}
		}, Children: []core.Node{
			core.View{StyleFunc: func() core.Style {
				if !wide() {
					return core.Style{}
				}
				return core.Style{Width: core.Pt((width.Get() - 32) * .328), FlexShrink: core.NoShrink, MinHeight: core.Pt(28), JustifyContent: core.JustifyCenter}
			}, Children: []core.Node{core.Text{ContentFunc: label,
				StyleFunc: func() core.Style { return w.textStyle(bodySize).Merge(core.Style{Color: role(cx, "secondary")()}) }}}},
			core.View{Style: fill, Children: []core.Node{control}},
		}}
	}

	name := input("run-config.name", tr.ConfigurationName, nil, false, func(c goRunConfig) string { return c.Name },
		func(c *goRunConfig, v string) { c.Name = v })
	name.Invalid = func() bool { return strings.TrimSpace(current().Name) == "" }
	shared := welcomeCheckbox(cx, "run-config.shared", tr.StoreRunConfigurationAsProjectFile,
		func() bool { return current().Shared }, func(v bool) { change(func(c *goRunConfig) { c.Shared = v }) })
	shared.Disabled = func() bool { return !tree.trusted.Get() }

	modeSelect := runConfigSelect(cx, "run-config.python.mode", tr.RunConfigPythonTargetMode,
		func() string { return pythonTargetModeForConfig(current()) },
		func(v string) { change(func(c *goRunConfig) { c.PythonTargetMode = v }) },
		runConfigOption[string]{workspace.PythonTargetScript, tr.RunConfigPythonScript},
		runConfigOption[string]{workspace.PythonTargetModule, tr.RunConfigPythonModule})

	targetInput := input("run-config.python.target",
		func() string {
			if pythonTargetModeForConfig(current()) == workspace.PythonTargetModule {
				return tr.RunConfigPythonModule()
			}
			return tr.RunConfigPythonScript()
		},
		func() string {
			if pythonTargetModeForConfig(current()) == workspace.PythonTargetModule {
				return tr.RunConfigPythonModulePlaceholder()
			}
			return tr.RunConfigPythonScriptPlaceholder()
		}, true,
		func(c goRunConfig) string { return c.PythonTarget },
		func(c *goRunConfig, v string) { c.PythonTarget = v })
	targetInput.Invalid = func() bool {
		c := current()
		target := strings.TrimSpace(c.PythonTarget)
		if target == "" {
			return true
		}
		if pythonTargetModeForConfig(c) == workspace.PythonTargetModule {
			return strings.HasPrefix(target, "-") || strings.ContainsAny(target, " \t")
		}
		return false
	}

	browseScript := iconButton(cx, "run-config.python.target.browse", tr.RunBrowse, icons.OpenFolder, 20, func() {
		start := tree.root.Path
		if cur := strings.TrimSpace(current().PythonTarget); cur != "" {
			if filepath.IsAbs(cur) {
				start = filepath.Dir(cur)
			} else {
				start = filepath.Dir(filepath.Join(tree.root.Path, cur))
			}
		}
		cx.PickFiles(core.PickFilesOptions{Title: tr.RunConfigPythonSelectScript(), Start: start}, func(files []core.File, err error) {
			if err != nil || len(files) == 0 || w.project.Get() != tree {
				return
			}
			rel, relErr := filepath.Rel(tree.root.Path, files[0].Path)
			if relErr == nil && filepath.IsLocal(rel) {
				change(func(c *goRunConfig) { c.PythonTarget = filepath.ToSlash(rel) })
			} else {
				change(func(c *goRunConfig) { c.PythonTarget = files[0].Path })
			}
		})
	})

	targetControl := core.View{Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{
		targetInput,
		core.Show{When: func() bool { return pythonTargetModeForConfig(current()) != workspace.PythonTargetModule },
			Then: func(*core.Scope) core.Node { return browseScript }},
	}}

	arguments := input("run-config.generic-args", tr.RunProgramArguments, nil, true,
		func(c goRunConfig) string { return c.ArgumentsText }, func(c *goRunConfig, v string) { c.ArgumentsText = v })
	arguments.Invalid = func() bool { _, err := parseRunArguments(current().ArgumentsText); return err != nil }

	directory := input("run-config.generic-dir", tr.WorkingDirectory, tr.SettingsTerminalProjectRoot, true,
		func(c goRunConfig) string { return c.WorkingDirectory }, func(c *goRunConfig, v string) { c.WorkingDirectory = v })
	directory.Invalid = func() bool {
		v := strings.TrimSpace(current().WorkingDirectory)
		return v != "" && !filepath.IsLocal(v)
	}
	browseDir := iconButton(cx, "run-config.generic-dir.browse", tr.RunBrowse, icons.OpenFolder, 20, func() {
		start := filepath.Join(tree.root.Path, current().WorkingDirectory)
		cx.PickDirectories(core.PickDirectoriesOptions{Title: tr.WorkingDirectory(), Start: start}, func(dirs []core.Directory, err error) {
			if err != nil || len(dirs) == 0 || w.project.Get() != tree {
				return
			}
			if rel, relErr := filepath.Rel(tree.root.Path, dirs[0].Path); relErr == nil && filepath.IsLocal(rel) {
				change(func(c *goRunConfig) { c.WorkingDirectory = rel })
			}
		})
	})

	environment := input("run-config.generic-env", tr.RunEnvironment, nil, true,
		func(c goRunConfig) string { return c.GenericEnvironment }, func(c *goRunConfig, v string) { c.GenericEnvironment = v })
	environment.Invalid = func() bool { _, err := parseRunEnvironment(current().GenericEnvironment); return err != nil }

	header := core.View{Style: row.Merge(core.Style{Gap: 16, RowGap: 8}), StyleFunc: func() core.Style {
		if width.Get() < 480 {
			return core.Style{Direction: core.Column, AlignItems: core.AlignStretch}
		}
		return core.Style{}
	}, Children: []core.Node{name, shared}}

	return core.View{TestID: "run-config.form", OnLayout: func(bounds core.Bounds) { width.Set(bounds.Size.Width) },
		Style: fill.Merge(core.Style{Padding: core.Edges{Left: 16, Right: 16, Top: 12}, Gap: 8}),
		Children: []core.Node{
			core.View{Style: core.Style{Padding: core.Edges{Bottom: 10}, Borders: core.Edges{Bottom: 1}},
				StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "popupBorder")()} },
				Children:  []core.Node{field(tr.ConfigurationName, header)}},
			core.Scroll{TestID: "run-config.settings", Style: fill, Children: []core.Node{core.View{
				Style: core.Style{Gap: 8, Padding: core.Edges{Right: 10, Bottom: 12}},
				Children: []core.Node{
					core.View{Style: row.Merge(core.Style{Height: core.Pt(18), Gap: 6}), Children: []core.Node{
						icons.View(icons.File("main.py"), 13, nil),
						core.Text{ContentFunc: tr.RunConfigTypePython, Style: core.Style{FontWeight: ui.Semibold}},
						core.View{Style: fill},
						w.pythonModifyOptionsButton(cx, current, change),
					}},
					field(tr.RunConfigPythonTargetMode, modeSelect),
					field(func() string {
						if pythonTargetModeForConfig(current()) == workspace.PythonTargetModule {
							return tr.RunConfigPythonModule()
						}
						return tr.RunConfigPythonScript()
					}, targetControl),
					field(tr.RunProgramArguments, arguments),
					field(tr.RunConfigPythonInterpreter, w.pythonInterpreterPicker(cx, tree, current, change)),
					field(tr.WorkingDirectory, core.View{Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{directory, browseDir}}),
					field(tr.RunEnvironment, core.View{Style: core.Style{Gap: 4}, Children: []core.Node{
						environment,
						core.Text{ContentFunc: tr.RunEnvironmentHint, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
					}}),
				},
			}}},
		}}
}

func (w *workbench) pythonTestConfigForm(cx *core.Scope, tree *projectTree, current func() goRunConfig,
	change func(func(*goRunConfig))) core.Node {
	tr := locales.For(cx)
	width := core.NewSignal(cx, core.Points(600))
	wide := func() bool { return width.Get() > 360 }

	input := func(id string, label, placeholder func() string, mono bool, get func(goRunConfig) string, set func(*goRunConfig, string)) core.Input {
		return core.Input{TestID: id, LabelFunc: label, PlaceholderFunc: placeholder, NoAutoCorrect: true,
			Value: func() string { return get(current()) }, OnChange: func(value string) { change(func(c *goRunConfig) { set(c, value) }) },
			Style: fill.Merge(core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 8), CornerRadius: 4, BorderWidth: 1}),
			StyleFunc: func() core.Style {
				style := w.textStyle(bodySize).Merge(settingsFieldStyle(cx))
				if mono {
					style.FontFamily = codeFont
				}
				return style
			}}
	}
	field := func(label func() string, control core.Node) core.Node {
		return core.View{Style: core.Style{Gap: 4}, StyleFunc: func() core.Style {
			if !wide() {
				return core.Style{Direction: core.Column}
			}
			return core.Style{Direction: core.Row, Gap: 12, AlignItems: core.AlignStart}
		}, Children: []core.Node{
			core.View{StyleFunc: func() core.Style {
				if !wide() {
					return core.Style{}
				}
				return core.Style{Width: core.Pt((width.Get() - 32) * .328), FlexShrink: core.NoShrink, MinHeight: core.Pt(28), JustifyContent: core.JustifyCenter}
			}, Children: []core.Node{core.Text{ContentFunc: label,
				StyleFunc: func() core.Style { return w.textStyle(bodySize).Merge(core.Style{Color: role(cx, "secondary")()}) }}}},
			core.View{Style: fill, Children: []core.Node{control}},
		}}
	}

	name := input("run-config.name", tr.ConfigurationName, nil, false, func(c goRunConfig) string { return c.Name },
		func(c *goRunConfig, v string) { c.Name = v })
	name.Invalid = func() bool { return strings.TrimSpace(current().Name) == "" }
	shared := welcomeCheckbox(cx, "run-config.shared", tr.StoreRunConfigurationAsProjectFile,
		func() bool { return current().Shared }, func(v bool) { change(func(c *goRunConfig) { c.Shared = v }) })
	shared.Disabled = func() bool { return !tree.trusted.Get() }

	runnerSelect := runConfigSelect(cx, "run-config.python.runner", tr.RunConfigPythonTestRunner,
		func() string { return pythonTestRunnerForConfig(current()) },
		func(v string) {
			change(func(c *goRunConfig) {
				c.PythonTestRunner = v
				if v == workspace.PythonTestRunnerUnittest {
					c.TypeID = "python-unittest"
				} else {
					c.TypeID = "pytest"
				}
			})
		},
		runConfigOption[string]{workspace.PythonTestRunnerPytest, tr.RunConfigTypePytest},
		runConfigOption[string]{workspace.PythonTestRunnerUnittest, func() string { return "unittest" }})

	targetInput := input("run-config.python.testTarget", tr.RunConfigPythonTestTarget, tr.RunConfigPythonTestTargetPlaceholder, true,
		func(c goRunConfig) string { return c.PythonTarget }, func(c *goRunConfig, v string) { c.PythonTarget = v })

	patternInput := input("run-config.python.testPattern", tr.RunConfigPythonTestPattern, tr.RunConfigPythonTestPatternPlaceholder, true,
		func(c goRunConfig) string { return c.PythonTestPattern }, func(c *goRunConfig, v string) { c.PythonTestPattern = v })

	arguments := input("run-config.generic-args", tr.RunConfigPythonExtraArgs, nil, true,
		func(c goRunConfig) string { return c.ArgumentsText }, func(c *goRunConfig, v string) { c.ArgumentsText = v })
	arguments.Invalid = func() bool { _, err := parseRunArguments(current().ArgumentsText); return err != nil }

	directory := input("run-config.generic-dir", tr.WorkingDirectory, tr.SettingsTerminalProjectRoot, true,
		func(c goRunConfig) string { return c.WorkingDirectory }, func(c *goRunConfig, v string) { c.WorkingDirectory = v })
	directory.Invalid = func() bool {
		v := strings.TrimSpace(current().WorkingDirectory)
		return v != "" && !filepath.IsLocal(v)
	}
	browseDir := iconButton(cx, "run-config.generic-dir.browse", tr.RunBrowse, icons.OpenFolder, 20, func() {
		start := filepath.Join(tree.root.Path, current().WorkingDirectory)
		cx.PickDirectories(core.PickDirectoriesOptions{Title: tr.WorkingDirectory(), Start: start}, func(dirs []core.Directory, err error) {
			if err != nil || len(dirs) == 0 || w.project.Get() != tree {
				return
			}
			if rel, relErr := filepath.Rel(tree.root.Path, dirs[0].Path); relErr == nil && filepath.IsLocal(rel) {
				change(func(c *goRunConfig) { c.WorkingDirectory = rel })
			}
		})
	})

	environment := input("run-config.generic-env", tr.RunEnvironment, nil, true,
		func(c goRunConfig) string { return c.GenericEnvironment }, func(c *goRunConfig, v string) { c.GenericEnvironment = v })
	environment.Invalid = func() bool { _, err := parseRunEnvironment(current().GenericEnvironment); return err != nil }

	header := core.View{Style: row.Merge(core.Style{Gap: 16, RowGap: 8}), StyleFunc: func() core.Style {
		if width.Get() < 480 {
			return core.Style{Direction: core.Column, AlignItems: core.AlignStretch}
		}
		return core.Style{}
	}, Children: []core.Node{name, shared}}

	return core.View{TestID: "run-config.form", OnLayout: func(bounds core.Bounds) { width.Set(bounds.Size.Width) },
		Style: fill.Merge(core.Style{Padding: core.Edges{Left: 16, Right: 16, Top: 12}, Gap: 8}),
		Children: []core.Node{
			core.View{Style: core.Style{Padding: core.Edges{Bottom: 10}, Borders: core.Edges{Bottom: 1}},
				StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "popupBorder")()} },
				Children:  []core.Node{field(tr.ConfigurationName, header)}},
			core.Scroll{TestID: "run-config.settings", Style: fill, Children: []core.Node{core.View{
				Style: core.Style{Gap: 8, Padding: core.Edges{Right: 10, Bottom: 12}},
				Children: []core.Node{
					core.View{Style: row.Merge(core.Style{Height: core.Pt(18), Gap: 6}), Children: []core.Node{
						icons.View(icons.File("main.py"), 13, nil),
						core.Text{ContentFunc: func() string {
							if pythonTestRunnerForConfig(current()) == workspace.PythonTestRunnerUnittest {
								return tr.RunConfigTypePythonUnittest()
							}
							return tr.RunConfigTypePytest()
						}, Style: core.Style{FontWeight: ui.Semibold}},
						core.View{Style: fill},
						w.pythonModifyOptionsButton(cx, current, change),
					}},
					field(tr.RunConfigPythonTestRunner, runnerSelect),
					field(tr.RunConfigPythonTestTarget, targetInput),
					field(tr.RunConfigPythonTestPattern, patternInput),
					field(tr.RunConfigPythonExtraArgs, arguments),
					field(tr.RunConfigPythonInterpreter, w.pythonInterpreterPicker(cx, tree, current, change)),
					field(tr.WorkingDirectory, core.View{Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{directory, browseDir}}),
					field(tr.RunEnvironment, core.View{Style: core.Style{Gap: 4}, Children: []core.Node{
						environment,
						core.Text{ContentFunc: tr.RunEnvironmentHint, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
					}}),
				},
			}}},
		}}
}

func (w *workbench) pythonRemoteRunConfigForm(cx *core.Scope, tree *projectTree, current func() goRunConfig,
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
	host := input("run-config.remote.host", tr.RunConfigRemoteHost, nil,
		func(config goRunConfig) string { return config.RemoteHost }, func(config *goRunConfig, value string) { config.RemoteHost = value })
	host.Invalid = func() bool { return strings.TrimSpace(current().RemoteHost) == "" }
	port := input("run-config.remote.port", tr.RunConfigRemotePort, nil,
		func(config goRunConfig) string { return config.RemotePort }, func(config *goRunConfig, value string) { config.RemotePort = value })
	port.Invalid = func() bool { return !validDebugPort(current().RemotePort) }
	localRoot := input("run-config.remote.localRoot", tr.RunConfigLocalRoot, tr.SettingsTerminalProjectRoot,
		func(config goRunConfig) string { return config.LocalRoot }, func(config *goRunConfig, value string) { config.LocalRoot = value })
	localRoot.Invalid = func() bool {
		value := strings.TrimSpace(current().LocalRoot)
		return value != "" && !filepath.IsLocal(value)
	}
	remoteRoot := input("run-config.remote.remoteRoot", tr.RunConfigRemoteRoot, nil,
		func(config goRunConfig) string { return config.RemoteRoot }, func(config *goRunConfig, value string) { config.RemoteRoot = value })
	remoteRoot.Invalid = func() bool {
		value := strings.TrimSpace(current().RemoteRoot)
		return value != "" && !filepath.IsAbs(value)
	}
	content := core.View{TestID: "run-config.remote.form", Style: core.Style{Gap: 10}, Children: []core.Node{
		core.Text{TestID: "run-config.remote.hint", ContentFunc: tr.RunConfigPythonRemoteHint, Style: core.Style{FontFamily: codeFont, FontSize: labelSize},
			StyleFunc: ui.Colored(role(cx, "textMuted"))},
		core.View{Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{
			field(tr.RunConfigRemoteHost, host), field(tr.RunConfigRemotePort, port),
		}},
		field(tr.RunConfigLocalRoot, localRoot),
		field(tr.RunConfigRemoteRoot, remoteRoot),
	}}
	return w.specialRunConfigForm(cx, tree, current, change, core.Untracked(cx, current), content)
}

func (w *workbench) pythonDebugServerRunConfigForm(cx *core.Scope, tree *projectTree, current func() goRunConfig,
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
	host := input("run-config.debugServer.host", tr.RunConfigRemoteHost, nil,
		func(config goRunConfig) string { return config.RemoteHost }, func(config *goRunConfig, value string) { config.RemoteHost = value })
	host.Invalid = func() bool { return strings.TrimSpace(current().RemoteHost) == "" }
	port := input("run-config.debugServer.port", tr.RunConfigRemotePort, nil,
		func(config goRunConfig) string { return config.RemotePort }, func(config *goRunConfig, value string) { config.RemotePort = value })
	port.Invalid = func() bool { return !validDebugPort(current().RemotePort) }
	localRoot := input("run-config.debugServer.localRoot", tr.RunConfigLocalRoot, tr.SettingsTerminalProjectRoot,
		func(config goRunConfig) string { return config.LocalRoot }, func(config *goRunConfig, value string) { config.LocalRoot = value })
	localRoot.Invalid = func() bool {
		value := strings.TrimSpace(current().LocalRoot)
		return value != "" && !filepath.IsLocal(value)
	}
	remoteRoot := input("run-config.debugServer.remoteRoot", tr.RunConfigRemoteRoot, nil,
		func(config goRunConfig) string { return config.RemoteRoot }, func(config *goRunConfig, value string) { config.RemoteRoot = value })
	remoteRoot.Invalid = func() bool {
		value := strings.TrimSpace(current().RemoteRoot)
		return value != "" && !filepath.IsAbs(value)
	}
	content := core.View{TestID: "run-config.debugServer.form", Style: core.Style{Gap: 10}, Children: []core.Node{
		core.Text{TestID: "run-config.debugServer.hint", ContentFunc: tr.RunConfigPythonDebugServerHint, Style: core.Style{FontFamily: codeFont, FontSize: labelSize},
			StyleFunc: ui.Colored(role(cx, "textMuted"))},
		core.View{Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{
			field(tr.RunConfigRemoteHost, host), field(tr.RunConfigRemotePort, port),
		}},
		field(tr.RunConfigPythonInterpreter, w.pythonInterpreterPicker(cx, tree, current, change)),
		field(tr.RunConfigLocalRoot, localRoot),
		field(tr.RunConfigRemoteRoot, remoteRoot),
	}}
	return w.specialRunConfigForm(cx, tree, current, change, core.Untracked(cx, current), content)
}

func (w *workbench) pythonFrameworkRunConfigForm(cx *core.Scope, tree *projectTree, current func() goRunConfig,
	change func(func(*goRunConfig))) core.Node {
	tr := locales.For(cx)
	width := core.NewSignal(cx, core.Points(600))
	wide := func() bool { return width.Get() > 360 }

	input := func(id string, label, placeholder func() string, mono bool, get func(goRunConfig) string, set func(*goRunConfig, string)) core.Input {
		return core.Input{TestID: id, LabelFunc: label, PlaceholderFunc: placeholder, NoAutoCorrect: true,
			Value: func() string { return get(current()) }, OnChange: func(value string) { change(func(c *goRunConfig) { set(c, value) }) },
			Style: fill.Merge(core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 8), CornerRadius: 4, BorderWidth: 1}),
			StyleFunc: func() core.Style {
				style := w.textStyle(bodySize).Merge(settingsFieldStyle(cx))
				if mono {
					style.FontFamily = codeFont
				}
				return style
			}}
	}
	field := func(label func() string, control core.Node) core.Node {
		return core.View{Style: core.Style{Gap: 4}, StyleFunc: func() core.Style {
			if !wide() {
				return core.Style{Direction: core.Column}
			}
			return core.Style{Direction: core.Row, Gap: 12, AlignItems: core.AlignStart}
		}, Children: []core.Node{
			core.View{StyleFunc: func() core.Style {
				if !wide() {
					return core.Style{}
				}
				return core.Style{Width: core.Pt((width.Get() - 32) * .328), FlexShrink: core.NoShrink, MinHeight: core.Pt(28), JustifyContent: core.JustifyCenter}
			}, Children: []core.Node{core.Text{ContentFunc: label,
				StyleFunc: func() core.Style { return w.textStyle(bodySize).Merge(core.Style{Color: role(cx, "secondary")()}) }}}},
			core.View{Style: fill, Children: []core.Node{control}},
		}}
	}

	name := input("run-config.name", tr.ConfigurationName, nil, false, func(c goRunConfig) string { return c.Name },
		func(c *goRunConfig, v string) { c.Name = v })
	name.Invalid = func() bool { return strings.TrimSpace(current().Name) == "" }
	shared := welcomeCheckbox(cx, "run-config.shared", tr.StoreRunConfigurationAsProjectFile,
		func() bool { return current().Shared }, func(v bool) { change(func(c *goRunConfig) { c.Shared = v }) })
	shared.Disabled = func() bool { return !tree.trusted.Get() }

	appTarget := input("run-config.framework.app", tr.RunConfigFrameworkApp, tr.RunConfigFrameworkAppPlaceholder, true,
		func(c goRunConfig) string { return c.PythonTarget }, func(c *goRunConfig, v string) { c.PythonTarget = v })
	hostInput := input("run-config.framework.host", tr.RunConfigFrameworkHost, nil, true,
		func(c goRunConfig) string { return c.RemoteHost }, func(c *goRunConfig, v string) { c.RemoteHost = v })
	portInput := input("run-config.framework.port", tr.RunConfigFrameworkPort, nil, true,
		func(c goRunConfig) string { return c.RemotePort }, func(c *goRunConfig, v string) { c.RemotePort = v })
	portInput.Invalid = func() bool {
		p := strings.TrimSpace(current().RemotePort)
		return p != "" && !validDebugPort(p)
	}
	djangoSettings := input("run-config.django.settings", tr.RunConfigDjangoSettings, nil, true,
		func(c goRunConfig) string { return c.DjangoSettingsModule }, func(c *goRunConfig, v string) { c.DjangoSettingsModule = v })
	noReload := welcomeCheckbox(cx, "run-config.framework.noReload", tr.RunConfigDjangoNoReload,
		func() bool { return current().PythonFrameworkNoReload },
		func(v bool) { change(func(c *goRunConfig) { c.PythonFrameworkNoReload = v }) })

	arguments := input("run-config.generic-args", tr.RunProgramArguments, nil, true,
		func(c goRunConfig) string { return c.ArgumentsText }, func(c *goRunConfig, v string) { c.ArgumentsText = v })
	arguments.Invalid = func() bool { _, err := parseRunArguments(current().ArgumentsText); return err != nil }
	directory := input("run-config.generic-dir", tr.WorkingDirectory, tr.SettingsTerminalProjectRoot, true,
		func(c goRunConfig) string { return c.WorkingDirectory }, func(c *goRunConfig, v string) { c.WorkingDirectory = v })
	environment := input("run-config.generic-env", tr.RunEnvironment, nil, true,
		func(c goRunConfig) string { return c.GenericEnvironment }, func(c *goRunConfig, v string) { c.GenericEnvironment = v })

	typeID := core.Untracked(cx, current).TypeID
	titleFn := func() string { return runConfigTypeLabel(tr, typeID) }
	rows := []core.Node{
		core.View{Style: row.Merge(core.Style{Height: core.Pt(18), Gap: 6}), Children: []core.Node{
			icons.View(runConfigTypeIcon(typeID), 13, nil),
			core.Text{ContentFunc: titleFn, Style: core.Style{FontWeight: ui.Semibold}},
			core.View{Style: fill},
			w.pythonModifyOptionsButton(cx, current, change),
		}},
		field(tr.RunConfigFrameworkApp, appTarget),
	}
	if typeID == "django-server" {
		rows = append(rows, field(tr.RunConfigDjangoSettings, djangoSettings))
	}
	if typeID != "celery" {
		rows = append(rows,
			field(tr.RunConfigFrameworkHost, hostInput),
			field(tr.RunConfigFrameworkPort, portInput),
			field(func() string { return "" }, noReload),
		)
	}
	rows = append(rows,
		field(tr.RunProgramArguments, arguments),
		field(tr.RunConfigPythonInterpreter, w.pythonInterpreterPicker(cx, tree, current, change)),
		field(tr.WorkingDirectory, directory),
		field(tr.RunEnvironment, environment),
	)

	header := core.View{Style: row.Merge(core.Style{Gap: 16, RowGap: 8}), Children: []core.Node{name, shared}}
	return core.View{TestID: "run-config.form", OnLayout: func(bounds core.Bounds) { width.Set(bounds.Size.Width) },
		Style: fill.Merge(core.Style{Padding: core.Edges{Left: 16, Right: 16, Top: 12}, Gap: 8}),
		Children: []core.Node{
			core.View{Style: core.Style{Padding: core.Edges{Bottom: 10}, Borders: core.Edges{Bottom: 1}},
				StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "popupBorder")()} },
				Children:  []core.Node{field(tr.ConfigurationName, header)}},
			core.Scroll{TestID: "run-config.settings", Style: fill, Children: []core.Node{core.View{
				Style:    core.Style{Gap: 8, Padding: core.Edges{Right: 10, Bottom: 12}},
				Children: rows,
			}}},
		}}
}

func resolvePythonProjectFile(rootPath, workingDir, candidate string) (string, bool) {
	candidate = strings.TrimSpace(candidate)
	if candidate == "" || rootPath == "" {
		return "", false
	}
	realRoot, err := filepath.EvalSymlinks(rootPath)
	if err != nil {
		realRoot = filepath.Clean(rootPath)
	}
	tryRel := func(absPath string) (string, bool) {
		clean := filepath.Clean(absPath)
		if resolved, rErr := filepath.EvalSymlinks(clean); rErr == nil {
			clean = resolved
		}
		if rel, rErr := filepath.Rel(realRoot, clean); rErr == nil && filepath.IsLocal(rel) {
			return filepath.ToSlash(rel), true
		}
		if rel, rErr := filepath.Rel(filepath.Clean(rootPath), filepath.Clean(absPath)); rErr == nil && filepath.IsLocal(rel) {
			return filepath.ToSlash(rel), true
		}
		return "", false
	}

	if filepath.IsAbs(candidate) {
		return tryRel(candidate)
	}
	if workingDir != "" && workingDir != "." {
		if rel, ok := tryRel(filepath.Join(rootPath, workingDir, candidate)); ok {
			if _, statErr := os.Stat(filepath.Join(rootPath, filepath.FromSlash(rel))); statErr == nil {
				return rel, true
			}
		}
	}
	if rel, ok := tryRel(filepath.Join(rootPath, candidate)); ok {
		return rel, true
	}
	return "", false
}

func (w *workbench) openPythonSourceLink(tree *projectTree, workingDir string, link workspace.PythonSourceLink) {
	if tree == nil || link.Path == "" {
		return
	}
	root := tree.root
	cx := w.cx
	go func() {
		rel, ok := resolvePythonProjectFile(root.Path, workingDir, link.Path)
		if !ok {
			return
		}
		if _, err := root.OpenDocument(rel); err != nil {
			return
		}
		cx.Post(func() {
			if w.project.Get() == tree {
				at := editor.Position{Line: max(0, link.Line-1)}
				w.openEditor(root, rel, editorOpening{position: &at})
			}
		})
	}()
}

func (w *workbench) openPythonTestDefinition(tree *projectTree, workingDir string, item *goTestResult) {
	if tree == nil || item == nil {
		return
	}
	root := tree.root
	cx := w.cx
	pkg, name := item.pkg, item.name
	go func() {
		var candidates []string
		if strings.HasSuffix(strings.ToLower(pkg), ".py") {
			candidates = append(candidates, pkg)
		} else if pkg != "" {
			candidates = append(candidates, strings.ReplaceAll(pkg, ".", "/")+".py")
		}
		var rel string
		var doc *workspace.Document
		for _, cand := range candidates {
			r, ok := resolvePythonProjectFile(root.Path, workingDir, cand)
			if !ok {
				continue
			}
			d, err := root.OpenDocument(r)
			if err == nil {
				rel, doc = r, d
				break
			}
		}
		if doc == nil {
			return
		}
		var className, funcName string
		// Strip parametrized suffix (`test_add/[1-2]` or `TestMath/test_add/[1-2]`) before locating def line.
		cleanName := name
		if idx := strings.Index(cleanName, "/["); idx >= 0 {
			cleanName = cleanName[:idx]
		} else if idx := strings.IndexByte(cleanName, '['); idx >= 0 {
			cleanName = cleanName[:idx]
		}
		if c, f, hasSlash := strings.Cut(cleanName, "/"); hasSlash {
			className, funcName = c, f
		} else {
			funcName = cleanName
		}
		line := workspace.FindPythonTestDefinitionLine(doc.Text, className, funcName)
		cx.Post(func() {
			if w.project.Get() == tree {
				at := editor.Position{Line: max(0, line-1)}
				w.openEditor(root, rel, editorOpening{position: &at})
			}
		})
	}()
}
