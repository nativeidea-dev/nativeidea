package workbench

import (
	"context"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func isNodeRunConfig(c goRunConfig) bool {
	return c.TypeID == "node"
}

func isJSTestConfig(c goRunConfig) bool {
	switch c.TypeID {
	case "jest", "vitest", "cypress", "jasmine":
		return true
	default:
		return false
	}
}

func isJSWatchableTestConfig(c goRunConfig) bool {
	return c.TypeID == "jest" || c.TypeID == "vitest"
}

func jsTestRunnerForConfig(c goRunConfig) string {
	return workspace.NormalizeJSTestRunner(c.TypeID)
}

func (w *workbench) buildNodeRunCommand(tree *projectTree, config goRunConfig) (multiLangRunCommand, error) {
	if tree == nil || tree.root == nil {
		return multiLangRunCommand{}, workspace.ErrRestricted
	}
	if err := tree.root.RequireTrust(); err != nil {
		return multiLangRunCommand{}, err
	}
	p := hydrateRunConfigParams(config)
	args, err := parseRunArguments(firstNonEmpty(p["arguments"], config.ArgumentsText))
	if err != nil {
		return multiLangRunCommand{}, err
	}
	env, err := resolveRunConfigEnv(tree.root.Path, config)
	if err != nil {
		return multiLangRunCommand{}, err
	}
	workingDir := strings.TrimSpace(config.WorkingDirectory)
	if workingDir == "" {
		workingDir = "."
	}
	jsRuntime := w.effectiveJSRuntimePreferences(tree.root.Path)
	execName := firstNonEmpty(strings.TrimSpace(p["interpreter"]), strings.TrimSpace(config.Executable))
	if execName == "" || execName == "node" {
		if jsRuntime.RuntimePath != "" {
			execName = jsRuntime.RuntimePath
		} else {
			execName = "node"
		}
	}
	var finalArgs []string
	if nodeOpts, err := parseRunArguments(p["nodeOptions"]); err != nil {
		return multiLangRunCommand{}, err
	} else {
		finalArgs = append(finalArgs, nodeOpts...)
	}
	// If a script target is specified in Params/JSTestTarget, prepend it before program arguments.
	if script := firstNonEmpty(strings.TrimSpace(p["file"]), strings.TrimSpace(config.JSTestTarget)); script != "" {
		finalArgs = append(finalArgs, script)
	}
	finalArgs = append(finalArgs, args...)
	return multiLangRunCommand{
		Executable: execName,
		Args:       finalArgs,
		WorkingDir: workingDir,
		Env:        env,
	}, nil
}

func (w *workbench) startNodeExecution(tree *projectTree, config goRunConfig) {
	encoding := w.effectiveConsolePreferences(tree.root.Path).Encoding
	cmd, buildErr := w.buildNodeRunCommand(tree, config)
	w.startExecutionTask(tree, config, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
		if buildErr != nil {
			return nil, buildErr
		}
		return nil, tree.root.RunExecutableWithEncoding(ctx, cmd.Executable, cmd.Args, cmd.WorkingDir, cmd.Env, encoding, emit)
	})
}

func (w *workbench) buildJSTestTask(tree *projectTree, config goRunConfig, targets []string, testPattern string, updateSnapshots bool) (workspace.JSTestTask, error) {
	args, err := parseRunArguments(config.ArgumentsText)
	if err != nil {
		return workspace.JSTestTask{}, err
	}
	env, err := parseRunEnvironment(config.GenericEnvironment)
	if err != nil {
		return workspace.JSTestTask{}, err
	}
	pattern := strings.TrimSpace(testPattern)
	if pattern == "" {
		pattern = strings.TrimSpace(config.JSTestPattern)
	}
	execPath := strings.TrimSpace(config.Executable)
	runner := jsTestRunnerForConfig(config)
	if execPath == runner {
		execPath = ""
	}
	return workspace.JSTestTask{
		Runner:          runner,
		ExecutablePath:  execPath,
		Target:          strings.TrimSpace(config.JSTestTarget),
		Targets:         targets,
		TestNamePattern: pattern,
		WatchMode:       config.WatchMode && !updateSnapshots,
		UpdateSnapshots: updateSnapshots,
		Arguments:       args,
		Directory:       config.WorkingDirectory,
		Environment:     env,
		OutputEncoding:  w.effectiveConsolePreferences(tree.root.Path).Encoding,
	}, nil
}

func (w *workbench) startJSTestExecution(tree *projectTree, config goRunConfig) {
	task, taskErr := w.buildJSTestTask(tree, config, nil, "", false)
	w.startExecutionTask(tree, config, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
		if taskErr != nil {
			return nil, taskErr
		}
		return nil, tree.root.RunJSTests(ctx, task, emit)
	})
}

func (w *workbench) rerunJSTestSession(tree *projectTree, session *goExecution, targets []string, testPattern string, updateSnapshots bool) {
	if tree == nil || session == nil {
		return
	}
	config := session.config
	task, taskErr := w.buildJSTestTask(tree, config, targets, testPattern, updateSnapshots)
	w.launchExecution(tree, config, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
		if taskErr != nil {
			return nil, taskErr
		}
		return nil, tree.root.RunJSTests(ctx, task, emit)
	}, session)
}

func (w *workbench) updateJSSnapshotForTest(tree *projectTree, session *goExecution, test *goTestResult) {
	if tree == nil || session == nil || test == nil {
		return
	}
	var targets []string
	if test.pkg != "" && test.pkg != jsTestRunnerForConfig(session.config) && strings.Contains(test.pkg, ".") {
		targets = []string{test.pkg}
	}
	pattern := ""
	if test.name != "" {
		// Use the leaf test title for Jest/Vitest -t matching.
		leaf := test.name
		if idx := strings.LastIndexByte(leaf, '/'); idx >= 0 {
			leaf = leaf[idx+1:]
		}
		pattern = regexp.QuoteMeta(strings.TrimSpace(leaf))
	}
	w.rerunJSTestSession(tree, session, targets, pattern, true)
}

func failedJSTestTargets(session *goExecution) (files []string, pattern string) {
	if session == nil {
		return nil, ""
	}
	runner := jsTestRunnerForConfig(session.config)
	var names []string
	for _, key := range session.order {
		test := session.tests[key]
		if test == nil || (test.action != "fail" && test.action != "error") {
			continue
		}
		if test.pkg != "" && test.pkg != runner && strings.Contains(test.pkg, ".") && !slices.Contains(files, test.pkg) {
			files = append(files, test.pkg)
		}
		if test.name != "" {
			leaf := test.name
			if idx := strings.LastIndexByte(leaf, '/'); idx >= 0 {
				leaf = leaf[idx+1:]
			}
			quoted := regexp.QuoteMeta(strings.TrimSpace(leaf))
			if quoted != "" && !slices.Contains(names, quoted) {
				names = append(names, quoted)
			}
		}
	}
	if len(names) > 0 {
		pattern = "(" + strings.Join(names, "|") + ")"
	}
	return files, pattern
}

func (w *workbench) openJSSourceLocation(tree *projectTree, workingDir, rawPath string, line int) {
	if tree == nil || rawPath == "" {
		return
	}
	rel, ok := resolvePythonProjectFile(tree.root.Path, workingDir, rawPath)
	if !ok {
		return
	}
	at := editor.Position{Line: max(0, line-1)}
	w.openEditor(tree.root, rel, editorOpening{position: &at})
}

func jsContextRunConfigForTab(tab *buffer) (goRunConfig, bool) {
	if tab == nil || tab.input != nil {
		return goRunConfig{}, false
	}
	path := tab.path.Get()
	if !filepath.IsLocal(path) || !isTSOrJSFile(path, tab.fileType) {
		return goRunConfig{}, false
	}
	slash := filepath.ToSlash(filepath.Clean(path))
	lower := strings.ToLower(slash)
	base := filepath.Base(slash)
	switch {
	case strings.Contains(lower, ".cy."):
		return goRunConfig{Name: base, TypeID: "cypress", JSTestTarget: slash, WorkingDirectory: "."}, true
	case strings.Contains(lower, "jasmine") || (strings.HasPrefix(lower, "spec/") && strings.Contains(lower, ".spec.")):
		return goRunConfig{Name: base, TypeID: "jasmine", JSTestTarget: slash, WorkingDirectory: "."}, true
	case strings.Contains(lower, ".test.") || strings.Contains(lower, ".spec."):
		runner := "jest"
		if strings.Contains(tab.text, "vitest") {
			runner = "vitest"
		}
		return goRunConfig{Name: base, TypeID: runner, JSTestTarget: slash, WorkingDirectory: "."}, true
	default:
		return goRunConfig{Name: base, TypeID: "node", Executable: "node", JSTestTarget: slash, WorkingDirectory: "."}, true
	}
}

// --- Node.js & JS Test Run Configuration Forms ---

// --- Non-blocking package.json / Lockfile Dependency Change Notification ---

func (w *workbench) checkJSDependenciesChanged(tree *projectTree, changedRelPath string) {
	if tree == nil || tree.root == nil || !tree.trusted.Get() || tree.tools == nil {
		return
	}
	if changedRelPath != "" && !workspace.IsJSDependencyManifestPath(changedRelPath) {
		return
	}
	root := tree.root.Path
	prev := tree.jsDepsState
	jsRuntime := w.effectiveJSRuntimePreferences(root)
	go func() {
		next := workspace.ReadJSDependencyState(root)
		if !next.Present || next.Fingerprint == prev.Fingerprint {
			return
		}
		pmName, exe, args := workspace.JSInstallDependenciesCommand(root, jsRuntime)
		displayFile := filepath.Base(changedRelPath)
		if displayFile == "" || displayFile == "." {
			displayFile = "package.json"
		}
		w.cx.Post(func() {
			if w.project.Get() != tree || !tree.trusted.Get() {
				return
			}
			tree.jsDepsState = next
			if tree.jsDepsPrompted == next.Fingerprint {
				return
			}
			tree.jsDepsPrompted = next.Fingerprint
			tr := locales.For(w.cx)
			var noteID uint64
			noteID = w.notifyGroup(
				tree,
				notificationGroup("tools"),
				icons.Package,
				tr.JsDepsChangedTitle(),
				tr.JsDepsChangedBody(displayFile, pmName),
				notificationAction{
					testID: "js.deps.install",
					label:  tr.JsDepsInstallAction(pmName),
					run: func() {
						if noteID != 0 {
							tree.notifications.dismiss(noteID, false)
						}
						w.startExecutionTask(tree, goRunConfig{
							Name:             pmName + " install",
							TypeID:           "npm",
							Executable:       exe,
							ArgumentsText:    strings.Join(args, " "),
							WorkingDirectory: ".",
						}, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
							encoding := w.effectiveConsolePreferences(tree.root.Path).Encoding
							return nil, tree.root.RunExecutableWithEncoding(ctx, exe, args, ".", nil, encoding, emit)
						})
					},
				},
				notificationAction{
					testID: "js.deps.dismiss",
					label:  tr.JsDepsDismissAction(),
					run: func() {
						if noteID != 0 {
							tree.notifications.dismiss(noteID, false)
						}
					},
				},
			)
		})
	}()
}

// Keep ui import clean if needed
var _ = ui.ButtonGhost
