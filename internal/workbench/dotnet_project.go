package workbench

import (
	"context"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	dotnetRestoreID      = "build.dotnetRestore"
	dotnetBuildID        = "build.dotnetBuild"
	dotnetRunID          = "run.dotnetRun"
	dotnetTestID         = "run.dotnetTest"
	dotnetWatchID        = "run.dotnetWatch"
	dotnetPublishID      = "build.dotnetPublish"
	dotnetSolutionViewID = "\x00view:dotnet-solution"
)

func dotnetProjectPresent(tree *projectTree) bool {
	if tree == nil {
		return false
	}
	if tree.dotnetModel != nil && tree.dotnetModel.Get().HasDotnet() {
		return true
	}
	if directory := tree.dirs["."]; directory != nil {
		for _, entry := range directory.Entries {
			ext := strings.ToLower(filepath.Ext(entry.Name()))
			switch ext {
			case ".sln", ".slnx", ".csproj", ".fsproj", ".vbproj":
				return true
			}
		}
	}
	return false
}

func (w *workbench) watchDotnetProject(cx *core.Scope, tree *projectTree) {
	if tree == nil || tree.remote != nil {
		return
	}
	var discoverSeq uint64
	cx.Effect(func() {
		tree.revision.Get()
		discoverSeq++
		seq := discoverSeq
		root := tree.root
		go func() {
			model, err := root.DiscoverDotnetWorkspace()
			if err != nil {
				return
			}
			cx.Post(func() {
				if w.project.Get() != tree || discoverSeq != seq {
					return
				}
				tree.dotnetModel.Set(model)
			})
		}()
	})

	// Automatically run a quiet, cancellable, RequireTrust-gated `dotnet restore` when a
	// trusted .NET project loads and RestoreOnLoad is enabled.
	cx.Effect(func() {
		trusted := tree.trusted.Get()
		model := tree.dotnetModel.Get()
		prefs := w.effectiveDotnetSettings(tree.root.Path)
		if !trusted || tree.tools == nil || !model.HasDotnet() || !prefs.RestoreOnLoad || tree.dotnetAutoRestored {
			return
		}
		tree.dotnetAutoRestored = true
		target := model.DefaultBuildTarget()
		ctx := tree.tools
		root := tree.root
		go func() {
			_ = root.RunDotnet(ctx, prefs, workspace.DotnetTask{
				Kind:   workspace.DotnetRestore,
				Target: target,
			}, func(workspace.GoEvent) {})
		}()
	})
}

func (w *workbench) dotnetExecutionActions(projectRequired func(locales.Messages) string) actionCatalog {
	dotnetRequired := func(tr locales.Messages) string {
		if reason := projectRequired(tr); reason != "" {
			return reason
		}
		tree := w.project.Get()
		if !dotnetProjectPresent(tree) {
			return tr.SettingsDotnetNeedsProject()
		}
		return ""
	}
	dotnetBuildRequired := func(tr locales.Messages) string {
		if reason := dotnetRequired(tr); reason != "" {
			return reason
		}
		if session := w.project.Get().executions.build.Get(); session != nil && session.active.Get() {
			return tr.BuildInProgress()
		}
		return ""
	}
	return actionCatalog{
		{id: dotnetRestoreID, label: locales.Messages.DotnetRestoreAction, menu: locales.Messages.BuildMenu,
			reason: dotnetBuildRequired, run: func() { w.startDotnetAction(workspace.DotnetRestore) }},
		{id: dotnetBuildID, label: locales.Messages.DotnetBuildAction, menu: locales.Messages.BuildMenu,
			reason: dotnetBuildRequired, run: func() { w.startDotnetAction(workspace.DotnetBuild) }},
		{id: dotnetRunID, label: locales.Messages.DotnetRunAction, menu: locales.Messages.RunMenu,
			reason: dotnetRequired, run: func() { w.startDotnetAction(workspace.DotnetRun) }},
		{id: dotnetTestID, label: locales.Messages.DotnetTestAction, menu: locales.Messages.RunMenu,
			reason: dotnetRequired, run: func() { w.startDotnetAction(workspace.DotnetTest) }},
		{id: dotnetWatchID, label: locales.Messages.DotnetWatchAction, menu: locales.Messages.RunMenu,
			reason: dotnetRequired, run: func() { w.startDotnetAction(workspace.DotnetWatch) }},
		{id: dotnetPublishID, label: locales.Messages.DotnetPublishAction, menu: locales.Messages.BuildMenu,
			reason: dotnetBuildRequired, run: func() { w.startDotnetAction(workspace.DotnetPublish) }},
	}
}

func (w *workbench) startDotnetAction(kind workspace.DotnetTaskKind) {
	tree := w.project.Get()
	if tree == nil {
		return
	}
	model := tree.dotnetModel.Get()
	settings := w.effectiveDotnetSettings(tree.root.Path)
	var target, label string
	var config goRunConfig
	switch kind {
	case workspace.DotnetRestore:
		target = model.DefaultBuildTarget()
		label = filepath.Base(tree.root.Path) + " — dotnet restore"
		config = goRunConfig{Name: label, BuildTool: "dotnet", BuildToolProfile: int(workspace.DotnetRestore), ArgumentsText: target}
	case workspace.DotnetBuild:
		target = model.DefaultBuildTarget()
		label = filepath.Base(tree.root.Path) + " — dotnet build (" + string(settings.BuildConfiguration) + ")"
		config = goRunConfig{Name: label, BuildTool: "dotnet", BuildToolProfile: int(workspace.DotnetBuild), BuildToolBuild: true, ArgumentsText: target}
	case workspace.DotnetRun:
		target = model.DefaultRunTarget()
		if target == "" {
			target = model.DefaultBuildTarget()
		}
		label = filepath.Base(tree.root.Path) + " — dotnet run"
		config = goRunConfig{ID: "dotnet:run", Name: label, TypeID: "dotnet-project", Executable: "dotnet", ArgumentsText: target}
	case workspace.DotnetTest:
		target = model.DefaultTestTarget()
		label = filepath.Base(tree.root.Path) + " — dotnet test"
		config = goRunConfig{ID: "dotnet:test", Name: label, TypeID: "dotnet-test", Executable: "dotnet", ArgumentsText: target}
	case workspace.DotnetWatch:
		target = model.DefaultRunTarget()
		if target == "" {
			target = model.DefaultBuildTarget()
		}
		label = filepath.Base(tree.root.Path) + " — dotnet watch"
		config = goRunConfig{ID: "dotnet:watch", Name: label, TypeID: "dotnet-watch", Executable: "dotnet", ArgumentsText: target}
	case workspace.DotnetPublish:
		target = model.DefaultBuildTarget()
		label = filepath.Base(tree.root.Path) + " — dotnet publish (" + string(settings.BuildConfiguration) + ")"
		config = goRunConfig{Name: label, BuildTool: "dotnet", BuildToolProfile: int(workspace.DotnetPublish), BuildToolBuild: true, ArgumentsText: target}
	}
	w.startExecution(tree, config)
}

func (w *workbench) startDotnetExecution(tree *projectTree, config goRunConfig) {
	settings := w.effectiveDotnetSettings(tree.root.Path)
	encoding := w.effectiveConsolePreferences(tree.root.Path).Encoding
	w.startExecutionTask(tree, config, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
		environment, err := parseRunEnvironment(config.GenericEnvironment)
		if err != nil {
			return nil, err
		}
		task := workspace.DotnetTask{
			Configuration:  string(settings.BuildConfiguration),
			Directory:      config.WorkingDirectory,
			Environment:    environment,
			OutputEncoding: encoding,
		}
		switch {
		case config.BuildTool == "dotnet":
			task.Kind = workspace.DotnetTaskKind(config.BuildToolProfile)
			task.Target = strings.TrimSpace(config.ArgumentsText)
		case config.TypeID == "dotnet-watch":
			task.Kind = workspace.DotnetWatch
			args, err := parseRunArguments(config.ArgumentsText)
			if err != nil {
				return nil, err
			}
			if len(args) > 0 && args[0] == "watch" {
				args = args[1:]
			}
			if len(args) > 0 && !strings.HasPrefix(args[0], "-") && isDotnetTargetFile(args[0]) {
				task.Target = args[0]
				args = args[1:]
			} else if model := tree.dotnetModel.Get(); model.HasDotnet() {
				task.Target = model.DefaultRunTarget()
			}
			task.Arguments = args
		case config.TypeID == "dotnet-publish":
			task.Kind = workspace.DotnetPublish
			args, err := parseRunArguments(config.ArgumentsText)
			if err != nil {
				return nil, err
			}
			if len(args) > 0 && args[0] == "publish" {
				args = args[1:]
			}
			if len(args) > 0 && !strings.HasPrefix(args[0], "-") && isDotnetTargetFile(args[0]) {
				task.Target = args[0]
				args = args[1:]
			} else if model := tree.dotnetModel.Get(); model.HasDotnet() {
				task.Target = model.DefaultBuildTarget()
			}
			task.Arguments = args
		case config.TypeID == "dotnet-test":
			task.Kind = workspace.DotnetTest
			args, err := parseRunArguments(config.ArgumentsText)
			if err != nil {
				return nil, err
			}
			// Allow either "test <args...>" or direct target/args.
			if len(args) > 0 && args[0] == "test" {
				args = args[1:]
			}
			if len(args) > 0 && !strings.HasPrefix(args[0], "-") && isDotnetTargetFile(args[0]) {
				task.Target = args[0]
				args = args[1:]
			} else if model := tree.dotnetModel.Get(); model.HasDotnet() {
				task.Target = model.DefaultTestTarget()
			}
			task.Arguments = args
		default:
			task.Kind = workspace.DotnetRun
			args, err := parseRunArguments(config.ArgumentsText)
			if err != nil {
				return nil, err
			}
			if len(args) > 0 && args[0] == "run" {
				args = args[1:]
			}
			if len(args) > 0 && !strings.HasPrefix(args[0], "-") && isDotnetTargetFile(args[0]) {
				task.Target = args[0]
				args = args[1:]
			} else if model := tree.dotnetModel.Get(); model.HasDotnet() {
				task.Target = model.DefaultRunTarget()
			}
			task.Arguments = args
		}
		if config.Executable != "" && config.Executable != "dotnet" {
			settings.CLIPath = config.Executable
		}
		return nil, tree.root.RunDotnet(ctx, settings, task, emit)
	})
}

func isDotnetTargetFile(arg string) bool {
	switch strings.ToLower(filepath.Ext(arg)) {
	case ".sln", ".slnx", ".csproj", ".fsproj", ".vbproj":
		return true
	}
	return false
}

func (w *workbench) defaultDotnetRunConfigs(tree *projectTree) []goRunConfig {
	model := tree.dotnetModel.Get()
	var items []goRunConfig
	if runTarget := model.DefaultRunTarget(); runTarget != "" {
		items = append(items,
			goRunConfig{ID: "dotnet:run", Name: "dotnet run", TypeID: "dotnet-project", Executable: "dotnet", ArgumentsText: runTarget},
			goRunConfig{ID: "dotnet:watch", Name: "dotnet watch", TypeID: "dotnet-watch", Executable: "dotnet", ArgumentsText: runTarget},
			goRunConfig{ID: "dotnet:publish", Name: "dotnet publish", TypeID: "dotnet-publish", Executable: "dotnet", ArgumentsText: runTarget},
		)
	}
	// Add dedicated F# and Visual Basic project run configs when discovered.
	for _, proj := range model.Projects {
		if proj.IsTestProject {
			continue
		}
		switch proj.Kind {
		case "fsharp":
			items = append(items, goRunConfig{
				ID: "dotnet:fsharp:" + proj.Name, Name: "F#: " + proj.Name, TypeID: "dotnet-project", Executable: "dotnet", ArgumentsText: proj.Path,
			})
		case "vb":
			items = append(items, goRunConfig{
				ID: "dotnet:vb:" + proj.Name, Name: "VB: " + proj.Name, TypeID: "dotnet-project", Executable: "dotnet", ArgumentsText: proj.Path,
			})
		}
	}
	if testTarget := model.DefaultTestTarget(); testTarget != "" {
		items = append(items, goRunConfig{
			ID: "dotnet:test", Name: "dotnet test", TypeID: "dotnet-test", Executable: "dotnet", ArgumentsText: testTarget,
		})
	}
	if len(items) == 0 && dotnetProjectPresent(tree) {
		items = append(items,
			goRunConfig{ID: "dotnet:run", Name: "dotnet run", TypeID: "dotnet-project", Executable: "dotnet"},
			goRunConfig{ID: "dotnet:watch", Name: "dotnet watch", TypeID: "dotnet-watch", Executable: "dotnet"},
			goRunConfig{ID: "dotnet:publish", Name: "dotnet publish", TypeID: "dotnet-publish", Executable: "dotnet"},
			goRunConfig{ID: "dotnet:test", Name: "dotnet test", TypeID: "dotnet-test", Executable: "dotnet"},
		)
	}
	return items
}

// dotnetSolutionTreeItems builds a Solution Explorer tree rendering .sln/.slnx
// Solution Folders, Solution Items, Projects, and each project's Dependencies
// (Frameworks, NuGet Packages with Central Package Management fallback, and Project References).
func dotnetSolutionTreeItems(model workspace.DotnetWorkspaceModel) []base.TreeItem {
	projByPath := make(map[string]workspace.DotnetProject, len(model.Projects))
	for _, p := range model.Projects {
		projByPath[path.Clean(p.Path)] = p
	}
	cpmVersion := make(map[string]string, len(model.CentralPackages))
	for _, cp := range model.CentralPackages {
		cpmVersion[strings.ToLower(cp.Include)] = cp.Version
	}

	buildProjectNode := func(projPath string) base.TreeItem {
		cleanPath := path.Clean(projPath)
		p, ok := projByPath[cleanPath]
		label := path.Base(cleanPath)
		if ok {
			label = p.Name
		}
		var depChildren []base.TreeItem
		if ok {
			if len(p.TargetFrameworks) > 0 {
				fwItems := make([]base.TreeItem, 0, len(p.TargetFrameworks))
				for _, tfm := range p.TargetFrameworks {
					fwItems = append(fwItems, base.TreeItem{
						ID: "\x00dotnet:fw:" + cleanPath + ":" + tfm, Label: tfm,
					})
				}
				depChildren = append(depChildren, base.TreeItem{
					ID: "\x00dotnet:fws:" + cleanPath, Label: "Frameworks", Children: fwItems,
				})
			}
			if len(p.PackageReferences) > 0 {
				pkgItems := make([]base.TreeItem, 0, len(p.PackageReferences))
				for _, pkg := range p.PackageReferences {
					ver := pkg.Version
					if ver == "" {
						if cv := cpmVersion[strings.ToLower(pkg.Include)]; cv != "" {
							ver = cv + " (central)"
						}
					}
					lbl := pkg.Include
					if ver != "" {
						lbl = fmt.Sprintf("%s (%s)", pkg.Include, ver)
					}
					pkgItems = append(pkgItems, base.TreeItem{
						ID: "\x00dotnet:pkg:" + cleanPath + ":" + pkg.Include, Label: lbl,
					})
				}
				depChildren = append(depChildren, base.TreeItem{
					ID: "\x00dotnet:pkgs:" + cleanPath, Label: "Packages", Children: pkgItems,
				})
			}
			if len(p.ProjectReferences) > 0 {
				refItems := make([]base.TreeItem, 0, len(p.ProjectReferences))
				for _, ref := range p.ProjectReferences {
					refItems = append(refItems, base.TreeItem{
						ID: filepath.FromSlash(ref), Label: strings.TrimSuffix(path.Base(ref), path.Ext(ref)),
					})
				}
				depChildren = append(depChildren, base.TreeItem{
					ID: "\x00dotnet:refs:" + cleanPath, Label: "Projects", Children: refItems,
				})
			}
		}
		var children []base.TreeItem
		if len(depChildren) > 0 {
			children = append(children, base.TreeItem{
				ID: "\x00dotnet:deps:" + cleanPath, Label: "Dependencies", Children: depChildren,
			})
		}
		return base.TreeItem{
			ID:       filepath.FromSlash(cleanPath),
			Label:    label,
			Children: children,
		}
	}

	var roots []base.TreeItem
	if len(model.Solutions) > 0 {
		for _, sln := range model.Solutions {
			inFolder := make(map[string]bool)
			var folderNodes []base.TreeItem
			for _, folder := range sln.Folders {
				var fChildren []base.TreeItem
				for _, itemPath := range folder.Items {
					fChildren = append(fChildren, base.TreeItem{
						ID:    filepath.FromSlash(itemPath),
						Label: path.Base(itemPath),
					})
				}
				for _, pPath := range folder.Projects {
					inFolder[path.Clean(pPath)] = true
					fChildren = append(fChildren, buildProjectNode(pPath))
				}
				folderNodes = append(folderNodes, base.TreeItem{
					ID:       "\x00dotnet:slnfolder:" + sln.Path + ":" + folder.ID,
					Label:    folder.Name,
					Children: fChildren,
				})
			}
			var slnChildren []base.TreeItem
			slnChildren = append(slnChildren, folderNodes...)
			for _, pPath := range sln.Projects {
				if !inFolder[path.Clean(pPath)] {
					slnChildren = append(slnChildren, buildProjectNode(pPath))
				}
			}
			roots = append(roots, base.TreeItem{
				ID:       "\x00dotnet:sln:" + sln.Path,
				Label:    fmt.Sprintf("Solution '%s' (%d projects)", sln.Name, len(sln.Projects)),
				Children: slnChildren,
			})
		}
	} else {
		for _, p := range model.Projects {
			roots = append(roots, buildProjectNode(p.Path))
		}
	}
	if len(model.NuGetSources) > 0 || model.ManagePackageVersionsCentrally {
		var nugetChildren []base.TreeItem
		for _, src := range model.NuGetSources {
			nugetChildren = append(nugetChildren, base.TreeItem{
				ID:    "\x00dotnet:nuget:src:" + src.Name,
				Label: fmt.Sprintf("%s — %s", src.Name, src.Value),
			})
		}
		if model.ManagePackageVersionsCentrally {
			var cpmItems []base.TreeItem
			for _, cp := range model.CentralPackages {
				cpmItems = append(cpmItems, base.TreeItem{
					ID:    "\x00dotnet:cpm:" + cp.Include,
					Label: fmt.Sprintf("%s (%s)", cp.Include, cp.Version),
				})
			}
			nugetChildren = append(nugetChildren, base.TreeItem{
				ID:       "\x00dotnet:cpm",
				Label:    fmt.Sprintf("Directory.Packages.props (%d)", len(cpmItems)),
				Children: cpmItems,
			})
		}
		roots = append(roots, base.TreeItem{
			ID:       "\x00dotnet:nuget",
			Label:    "NuGet",
			Children: nugetChildren,
		})
	}
	slices.SortStableFunc(roots, func(a, b base.TreeItem) int {
		return 0
	})
	return roots
}
