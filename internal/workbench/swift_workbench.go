package workbench

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/lsp"
	"github.com/nativeidea-dev/nativeidea/internal/procutil"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	swiftResolvePackagesID = "swift.resolvePackages"
	swiftUpdatePackagesID  = "swift.updatePackages"
	xcodeCleanBuildID      = "xcode.cleanBuildFolder"
	xcodeDeleteDerivedID   = "xcode.deleteDerivedData"
	swiftPodInstallID      = "swift.podInstall"
	swiftPodUpdateID       = "swift.podUpdate"
	swiftRunLintID         = "swift.runSwiftLint"
)

func swiftProjectPresent(tree *projectTree) bool {
	if tree == nil {
		return false
	}
	if tree.swiftModel != nil && tree.swiftModel.Get().HasSwiftProject() {
		return true
	}
	if dir := tree.dirs["."]; dir != nil {
		for _, entry := range dir.Entries {
			name := entry.Name()
			lower := strings.ToLower(name)
			if name == "Package.swift" || strings.HasSuffix(lower, ".xcodeproj") || strings.HasSuffix(lower, ".xcworkspace") {
				return true
			}
		}
	}
	return false
}

func (w *workbench) watchSwiftProject(cx *core.Scope, tree *projectTree) {
	if tree == nil || tree.remote != nil {
		return
	}
	var seq uint64
	cx.Effect(func() {
		tree.revision.Get()
		seq++
		req := seq
		root := tree.root
		go func() {
			model, err := root.DiscoverSwiftWorkspace()
			if err != nil {
				return
			}
			cx.Post(func() {
				if tree.ctx.Err() != nil || seq != req {
					return
				}
				tree.swiftModel.Set(model)
			})
		}()
	})
}

func (w *workbench) swiftActions(projectRequired func(locales.Messages) string) actionCatalog {
	swiftPMRequired := func(tr locales.Messages) string {
		if reason := projectRequired(tr); reason != "" {
			return reason
		}
		tree := w.project.Get()
		if !tree.swiftModel.Get().Package.HasPackage && !fileExistsAt(filepath.Join(tree.root.Path, "Package.swift")) {
			return tr.SwiftNeedsPackage()
		}
		return ""
	}
	xcodeRequired := func(tr locales.Messages) string {
		if reason := projectRequired(tr); reason != "" {
			return reason
		}
		tree := w.project.Get()
		m := tree.swiftModel.Get()
		if len(m.Projects) == 0 && len(m.Workspaces) == 0 {
			return tr.XcodeNeedsProject()
		}
		return ""
	}
	podRequired := func(tr locales.Messages) string {
		if reason := projectRequired(tr); reason != "" {
			return reason
		}
		tree := w.project.Get()
		if !tree.swiftModel.Get().HasPodfile && !fileExistsAt(filepath.Join(tree.root.Path, "Podfile")) {
			return tr.CocoaPodsNeedsPodfile()
		}
		return ""
	}

	return actionCatalog{
		{
			id: swiftResolvePackagesID, label: locales.Messages.SwiftResolvePackages,
			menu: locales.Messages.BuildMenu, reason: swiftPMRequired,
			keywords: []string{"swift", "swiftpm", "package", "resolve"},
			run:      func() { w.runSwiftPackageCommand("resolve") },
		},
		{
			id: swiftUpdatePackagesID, label: locales.Messages.SwiftUpdatePackages,
			menu: locales.Messages.BuildMenu, reason: swiftPMRequired,
			keywords: []string{"swift", "swiftpm", "package", "update"},
			run:      func() { w.runSwiftPackageCommand("update") },
		},
		{
			id: xcodeCleanBuildID, label: locales.Messages.XcodeCleanBuildFolder,
			menu: locales.Messages.BuildMenu, reason: xcodeRequired,
			keywords: []string{"xcode", "xcodebuild", "clean"},
			run:      w.runXcodeCleanBuildFolder,
		},
		{
			id: xcodeDeleteDerivedID, label: locales.Messages.XcodeDeleteDerivedData,
			menu: locales.Messages.BuildMenu, reason: xcodeRequired,
			keywords: []string{"xcode", "deriveddata", "clean", "delete"},
			run:      w.deleteXcodeDerivedDataAction,
		},
		{
			id: swiftPodInstallID, label: locales.Messages.CocoaPodsInstall,
			menu: locales.Messages.BuildMenu, reason: podRequired,
			keywords: []string{"cocoapods", "pod", "install", "ios", "xcode"},
			run:      func() { w.runCocoaPodsCommand("install") },
		},
		{
			id: swiftPodUpdateID, label: locales.Messages.CocoaPodsUpdate,
			menu: locales.Messages.BuildMenu, reason: podRequired,
			keywords: []string{"cocoapods", "pod", "update", "ios", "xcode"},
			run:      func() { w.runCocoaPodsCommand("update") },
		},
		{
			id: swiftRunLintID, label: locales.Messages.SwiftRunSwiftLint,
			menu: locales.Messages.ToolsMenu, reason: projectRequired,
			keywords: []string{"swift", "swiftlint", "lint"},
			run:      w.runSwiftLintAction,
		},
	}
}

func (w *workbench) resolveSwiftExecutable(root string) string {
	swiftPrefs := w.effectiveSwiftSettings(root)
	if swiftPrefs.ToolchainPath != "" {
		if cand := findBinaryInToolchainDir(swiftPrefs.ToolchainPath, "swift"); cand != "" {
			return cand
		}
	}
	return "swift"
}

func (w *workbench) runSwiftPackageCommand(subcmd string) {
	tree := w.project.Get()
	if tree == nil {
		return
	}
	bin := w.resolveSwiftExecutable(tree.root.Path)
	encoding := w.effectiveConsolePreferences(tree.root.Path).Encoding
	cfg := goRunConfig{
		Name:          "swift package " + subcmd,
		BuildTool:     "swift",
		Executable:    bin,
		ArgumentsText: "package " + subcmd,
	}
	w.startExecutionTask(tree, cfg, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
		return nil, tree.root.RunExecutableWithEncoding(ctx, bin, []string{"package", subcmd}, ".", nil, encoding, emit)
	})
}

func (w *workbench) runXcodeCleanBuildFolder() {
	tree := w.project.Get()
	if tree == nil {
		return
	}
	model := tree.swiftModel.Get()
	args := []string{}
	if len(model.Workspaces) > 0 {
		args = append(args, "-workspace", model.Workspaces[0])
	} else if len(model.Projects) > 0 {
		args = append(args, "-project", model.Projects[0])
	}
	if len(model.Schemes) > 0 {
		args = append(args, "-scheme", model.Schemes[0].Name)
	}
	args = append(args, "clean")
	encoding := w.effectiveConsolePreferences(tree.root.Path).Encoding
	cfg := goRunConfig{
		Name:          "xcodebuild clean",
		BuildTool:     "xcode",
		Executable:    "xcodebuild",
		ArgumentsText: strings.Join(args, " "),
	}
	w.startExecutionTask(tree, cfg, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
		return nil, tree.root.RunExecutableWithEncoding(ctx, "xcodebuild", args, ".", nil, encoding, emit)
	})
}

func (w *workbench) deleteXcodeDerivedDataAction() {
	tree := w.project.Get()
	if tree == nil {
		return
	}
	tr := locales.For(w.cx)
	name := filepath.Base(tree.root.Path)
	if model := tree.swiftModel.Get(); len(model.Projects) > 0 {
		name = strings.TrimSuffix(filepath.Base(model.Projects[0]), ".xcodeproj")
	}
	removed, err := tree.root.DeleteXcodeDerivedData(name, "")
	if err != nil {
		w.notifyGroup(tree, notificationSystem, icons.Warning, tr.XcodeDeleteDerivedData(), err.Error())
		return
	}
	if removed == 0 {
		w.notifyGroup(tree, notificationSystem, icons.Info, tr.XcodeDeleteDerivedData(), tr.XcodeDerivedDataNoneFound(name))
		return
	}
	w.notifyGroup(tree, notificationSystem, icons.Success, tr.XcodeDeleteDerivedData(), tr.XcodeDerivedDataDeleted(name))
}

func (w *workbench) runCocoaPodsCommand(subcmd string) {
	tree := w.project.Get()
	if tree == nil {
		return
	}
	encoding := w.effectiveConsolePreferences(tree.root.Path).Encoding
	cfg := goRunConfig{
		Name:          "pod " + subcmd,
		BuildTool:     "cocoapods",
		Executable:    "pod",
		ArgumentsText: subcmd,
	}
	w.startExecutionTask(tree, cfg, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
		return nil, tree.root.RunExecutableWithEncoding(ctx, "pod", []string{subcmd}, ".", nil, encoding, emit)
	})
}

func (w *workbench) runSwiftLintAction() {
	tree := w.project.Get()
	if tree == nil || tree.tools == nil {
		return
	}
	root := tree.root
	go func() {
		ctx, cancel := context.WithTimeout(tree.tools, 20*time.Second)
		defer cancel()
		cmd := procutil.CommandContext(ctx, "swiftlint", "lint", "--reporter", "json")
		cmd.Dir = root.Path
		out, _ := cmd.CombinedOutput()
		findings := workspace.ParseSwiftLintOutput(string(out))
		w.applySwiftLintFindings(tree, findings)
	}()
}

// applySwiftLintFindings publishes SwiftLint findings into the project's unified Problems diagnostics.
func (w *workbench) applySwiftLintFindings(tree *projectTree, findings []workspace.SwiftLintFinding) {
	if tree == nil || tree.lsp == nil {
		return
	}
	byPath := make(map[string][]lspDiagnosticItem)
	for _, f := range findings {
		rel := f.File
		if filepath.IsAbs(rel) {
			if r, err := filepath.Rel(tree.root.Path, rel); err == nil && filepath.IsLocal(r) {
				rel = filepath.ToSlash(r)
			}
		}
		sev := editor.SeverityWarning
		lspSev := 2
		if strings.EqualFold(f.Severity, "error") {
			sev = editor.SeverityError
			lspSev = 1
		}
		line := max(0, f.Line-1)
		col := max(0, f.Column-1)
		pos := editor.Position{Line: line, Column: col}
		byPath[rel] = append(byPath[rel], lspDiagnosticItem{
			serverID: "swiftlint",
			raw: lsp.Diagnostic{
				ServerID: "swiftlint",
				Severity: lspSev,
				Source:   "SwiftLint",
				Message:  f.Reason,
			},
			diag: editor.Diagnostic{
				Range:    editor.Range{Start: pos, End: pos},
				Severity: sev,
				Source:   "SwiftLint",
				Code:     f.RuleID,
				Message:  f.Reason,
			},
		})
	}
	w.cx.Post(func() {
		if w.project.Get() != tree {
			return
		}
		next := make(map[string][]lspDiagnosticItem, len(tree.lsp.diagnostics.GetUntracked())+len(byPath))
		for p, existing := range tree.lsp.diagnostics.GetUntracked() {
			filtered := slices.DeleteFunc(slices.Clone(existing), func(it lspDiagnosticItem) bool {
				return it.serverID == "swiftlint"
			})
			if len(filtered) > 0 {
				next[p] = filtered
			}
		}
		for p, items := range byPath {
			next[p] = append(next[p], items...)
		}
		tree.lsp.diagnostics.Set(next)
	})
}

func (w *workbench) defaultSwiftRunConfigs(tree *projectTree) []goRunConfig {
	model := tree.swiftModel.Get()
	var items []goRunConfig
	if model.Package.HasPackage {
		for _, exe := range model.Package.Executables {
			items = append(items, goRunConfig{
				ID:            "swift:run:" + exe,
				Name:          "swift run " + exe,
				TypeID:        "swift-run",
				Executable:    "swift",
				ArgumentsText: "run " + exe,
			})
		}
		if len(model.Package.Executables) == 0 {
			items = append(items, goRunConfig{
				ID: "swift:run", Name: "swift run", TypeID: "swift-run", Executable: "swift", ArgumentsText: "run",
			})
		}
		hasTest := false
		for _, target := range model.Package.Targets {
			if target.Kind == workspace.SwiftTargetTest {
				hasTest = true
				items = append(items, goRunConfig{
					ID:            "swift:test:" + target.Name,
					Name:          "swift test " + target.Name,
					TypeID:        "swift-test",
					Executable:    "swift",
					ArgumentsText: "test --filter " + target.Name,
				})
			}
		}
		if !hasTest {
			items = append(items, goRunConfig{
				ID: "swift:test", Name: "swift test", TypeID: "swift-test", Executable: "swift", ArgumentsText: "test",
			})
		}
	}
	for _, sc := range model.Schemes {
		args := []string{}
		if sc.IsWorkspace && sc.ContainerPath != "" {
			args = append(args, "-workspace", sc.ContainerPath)
		} else if sc.ContainerPath != "" {
			args = append(args, "-project", sc.ContainerPath)
		}
		args = append(args, "-scheme", sc.Name)
		if dest := w.effectiveSwiftSettings(tree.root.Path).XcodeDestination; dest != "" {
			args = append(args, "-destination", dest)
		}
		args = append(args, "build")
		items = append(items, goRunConfig{
			ID:            "xcode:scheme:" + sc.Name,
			Name:          "Xcode: " + sc.Name,
			TypeID:        "xcode-build",
			Executable:    "xcodebuild",
			ArgumentsText: strings.Join(args, " "),
		})
	}
	return items
}

func (w *workbench) runSwiftSingleTest(tree *projectTree, filter string) {
	if tree == nil || filter == "" {
		return
	}
	cfg := goRunConfig{
		ID:            "swift:test:" + filter,
		Name:          "swift test " + filter,
		TypeID:        "swift-test",
		Executable:    "swift",
		ArgumentsText: "test --filter " + filter,
	}
	w.startExecution(tree, cfg)
}
