package workbench

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base/editor"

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

func (b *buffer) cachedPythonRunnableTargets(path string) []workspace.PythonRunnableTarget {
	version := b.version.Get()
	if b.pythonRunTargetsValid && b.pythonRunTargetsPath == path && b.pythonRunTargetsVersion == version {
		return b.pythonRunTargets
	}
	targets := workspace.FindPythonRunnableTargets(path, b.text)
	b.pythonRunTargetsValid = true
	b.pythonRunTargetsPath = path
	b.pythonRunTargetsVersion = version
	b.pythonRunTargets = targets
	return targets
}

func pythonContextRunAvailable(tab *buffer) bool {
	if tab == nil || tab.input != nil {
		return false
	}
	path := tab.path.Get()
	return filepath.IsLocal(path) && pythonFile(path)
}

func (w *workbench) pythonRunConfigForTab(tree *projectTree, tab *buffer) (goRunConfig, bool) {
	if tab == nil || tab.input != nil {
		return goRunConfig{}, false
	}
	path := tab.path.Get()
	if !filepath.IsLocal(path) || !pythonFile(path) {
		return goRunConfig{}, false
	}
	// Read caret untracked so reactive menu/toolbar evaluations do not subscribe
	// to every cursor click or double-click in a Python editor.
	caretLine := tab.caret.GetUntracked().Line
	targets := tab.cachedPythonRunnableTargets(path)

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
