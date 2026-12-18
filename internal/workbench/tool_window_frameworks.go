package workbench

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	frameworksPaneID               = "frameworks"
	frameworksToolID               = "toolwindow.frameworks"
	frameworksRefreshID            = "frameworks.refresh"
	frameworksRunSelectedID        = "frameworks.runSelected"
	frameworksRailsRoutesID        = "frameworks.rails.routes"
	frameworksRailsMigrateStatusID = "frameworks.rails.migrateStatus"
	frameworksRailsTestID          = "frameworks.rails.test"
)

type frameworkSourceTarget struct {
	path string
	at   editor.Position
}

type frameworkRunnableKind uint8

const (
	frameworkRunNone frameworkRunnableKind = iota
	frameworkRunWebScript
	frameworkRunCucumber
	frameworkRunRailsCommand
)

type frameworkRunnableTarget struct {
	kind           frameworkRunnableKind
	label          string
	packageManager string
	scriptName     string
	workDir        string
	featurePath    string
	scenarioLine   int
	railsCommand   string
	hasBinRails    bool
}

type projectFrameworks struct {
	discovering   *core.Signal[bool]
	reload        *core.Signal[uint64]
	snapshot      *core.Signal[workspace.FrameworkSnapshot]
	expanded      *core.Signal[[]string]
	selected      *core.Signal[string]
	statusMessage *core.Signal[string]
	treeRef       base.TreeRef
	autoShown     bool
	targets       map[string]frameworkSourceTarget
	runnables     map[string]frameworkRunnableTarget
}

func newProjectFrameworks(cx *core.Scope) *projectFrameworks {
	return &projectFrameworks{
		discovering:   core.NewSignal(cx, false),
		reload:        core.NewSignal(cx, uint64(0)),
		snapshot:      core.NewSignalFunc(cx, workspace.FrameworkSnapshot{}, nil),
		expanded:      core.NewSignalFunc(cx, []string(nil), slices.Equal),
		selected:      core.NewSignal(cx, ""),
		statusMessage: core.NewSignal(cx, ""),
		targets:       make(map[string]frameworkSourceTarget),
		runnables:     make(map[string]frameworkRunnableTarget),
	}
}

func (w *workbench) frameworkActions(projectRequired func(locales.Messages) string) actionCatalog {
	hasFrameworks := func(tr locales.Messages) string {
		if why := projectRequired(tr); why != "" {
			return why
		}
		if !w.project.Get().dockHasContent(frameworksPaneID) {
			return tr.FrameworksNoFacet()
		}
		return ""
	}
	hasRails := func(tr locales.Messages) string {
		if why := projectRequired(tr); why != "" {
			return why
		}
		if w.project.Get().frameworks.snapshot.Get().Rails == nil {
			return tr.FrameworksNoFacet()
		}
		return ""
	}
	return actionCatalog{
		{id: frameworksToolID, label: locales.Messages.FrameworksTool, menu: locales.Messages.WindowMenu,
			reason: hasFrameworks, run: w.toggleFrameworks},
		{id: frameworksRefreshID, label: locales.Messages.FrameworksRefresh, menu: locales.Messages.ToolsMenu,
			reason: projectRequired, run: func() {
				w.project.Get().frameworks.reload.Update(func(n uint64) uint64 { return n + 1 })
			}},
		{id: frameworksRunSelectedID, label: locales.Messages.FrameworksRunSelected, menu: locales.Messages.RunMenu,
			reason: func(tr locales.Messages) string {
				if why := hasFrameworks(tr); why != "" {
					return why
				}
				fw := w.project.Get().frameworks
				if _, ok := fw.runnables[fw.selected.Get()]; !ok {
					return tr.NoExecution()
				}
				return ""
			}, run: func() {
				tree := w.project.Get()
				if target, ok := tree.frameworks.runnables[tree.frameworks.selected.Get()]; ok {
					w.runFrameworkTarget(tree, target)
				}
			}},
		{id: frameworksRailsRoutesID, label: locales.Messages.FrameworksRailsRoutes, menu: locales.Messages.ToolsMenu,
			reason: hasRails, run: func() {
				tree := w.project.Get()
				rails := tree.frameworks.snapshot.Get().Rails
				if rails != nil {
					w.runFrameworkTarget(tree, frameworkRunnableTarget{
						kind: frameworkRunRailsCommand, label: "rails routes",
						railsCommand: "routes", hasBinRails: rails.HasBinRails,
					})
				}
			}},
		{id: frameworksRailsMigrateStatusID, label: locales.Messages.FrameworksRailsMigrateStatus, menu: locales.Messages.ToolsMenu,
			reason: hasRails, run: func() {
				tree := w.project.Get()
				rails := tree.frameworks.snapshot.Get().Rails
				if rails != nil {
					w.runFrameworkTarget(tree, frameworkRunnableTarget{
						kind: frameworkRunRailsCommand, label: "rails db:migrate:status",
						railsCommand: "db:migrate:status", hasBinRails: rails.HasBinRails,
					})
				}
			}},
		{id: frameworksRailsTestID, label: locales.Messages.FrameworksRailsTest, menu: locales.Messages.RunMenu,
			reason: hasRails, run: func() {
				tree := w.project.Get()
				rails := tree.frameworks.snapshot.Get().Rails
				if rails != nil {
					w.runFrameworkTarget(tree, frameworkRunnableTarget{
						kind: frameworkRunRailsCommand, label: "rails test",
						railsCommand: "test", hasBinRails: rails.HasBinRails,
					})
				}
			}},
	}
}

func (w *workbench) toggleFrameworks() {
	tree := w.project.Get()
	if tree == nil || !tree.dockHasContent(frameworksPaneID) {
		return
	}
	if w.hideFocusedDock(tree, frameworksPaneID) {
		return
	}
	tree.docks.show(frameworksPaneID)
	w.focusDock(tree, frameworksPaneID, tree.frameworks.treeRef.Focus)
}

func (w *workbench) watchFrameworks(cx *core.Scope, tree *projectTree) {
	fw := tree.frameworks
	cx.Effect(func() {
		fw.reload.Get()
		tree.revision.Get()
		settings := w.effectiveFrameworkSettings(tree.root.Path)
		ctx := cx.Context()
		fw.discovering.Set(true)
		go func() {
			timer := time.NewTimer(60 * time.Millisecond)
			defer timer.Stop()
			select {
			case <-timer.C:
			case <-ctx.Done():
				return
			}
			snap, err := tree.root.DiscoverFrameworks(ctx, settings)
			cx.Post(func() {
				if ctx.Err() != nil || w.project.Get() != tree {
					return
				}
				fw.discovering.Set(false)
				if err != nil {
					fw.statusMessage.Set(locales.FrameworksScanFailed(cx, w.reason(err)))
					return
				}
				fw.statusMessage.Set("")
				fw.snapshot.Set(snap)
				if len(fw.expanded.Get()) == 0 && snap.Any() {
					fw.expanded.Set(defaultFrameworkExpandedIDs(snap))
				}
				w.syncFrameworksDockVisibility(tree, snap.Any())
			})
		}()
	})
}

func (w *workbench) syncFrameworksDockVisibility(tree *projectTree, detected bool) {
	layout := tree.docks.layout.Get()
	if detected {
		if !tree.frameworks.autoShown {
			tree.frameworks.autoShown = true
			if _, explicit := layout.Buttons[frameworksPaneID]; !explicit {
				layout.SetButton(frameworksPaneID, true)
				tree.docks.layout.Set(layout)
			}
		}
		return
	}
	if tree.docks.visible(frameworksPaneID) {
		w.hideDock(tree, frameworksPaneID)
	}
	if tree.frameworks.autoShown {
		tree.frameworks.autoShown = false
		if visible, ok := layout.Buttons[frameworksPaneID]; ok && visible {
			layout.SetButton(frameworksPaneID, false)
			tree.docks.layout.Set(layout)
		}
	}
}

func defaultFrameworkExpandedIDs(snap workspace.FrameworkSnapshot) []string {
	var ids []string
	if snap.Web != nil {
		ids = append(ids, "fw:web", "fw:web/scripts", "fw:web/entries")
	}
	if snap.Cucumber != nil {
		ids = append(ids, "fw:cucumber", "fw:cucumber/features")
		for i := range snap.Cucumber.Features {
			ids = append(ids, "fw:cucumber/feature/"+strconv.Itoa(i))
		}
	}
	if snap.Rails != nil {
		ids = append(ids, "fw:rails", "fw:rails/routes", "fw:rails/controllers", "fw:rails/models")
	}
	if snap.Thymeleaf != nil {
		ids = append(ids, "fw:thymeleaf", "fw:thymeleaf/templates")
		for i := range snap.Thymeleaf.Templates {
			baseID := "fw:thymeleaf/tpl/" + strconv.Itoa(i)
			ids = append(ids, baseID, baseID+"/fragments", baseID+"/refs")
		}
	}
	return ids
}

func (w *workbench) runFrameworkTarget(tree *projectTree, target frameworkRunnableTarget) {
	if tree == nil || w.project.Get() != tree {
		return
	}
	tr := locales.For(w.cx)
	if err := tree.root.RequireTrust(); err != nil {
		if errors.Is(err, workspace.ErrRestricted) {
			tree.frameworks.statusMessage.Set(tr.FrameworksActionRestricted())
		} else {
			tree.frameworks.statusMessage.Set(w.reason(err))
		}
		return
	}
	if tree.tools == nil {
		tree.frameworks.statusMessage.Set(tr.FrameworksActionRestricted())
		return
	}
	tree.frameworks.statusMessage.Set("")
	settings := w.effectiveFrameworkSettings(tree.root.Path)
	encoding := w.effectiveConsolePreferences(tree.root.Path).Encoding

	switch target.kind {
	case frameworkRunWebScript:
		config := goRunConfig{
			ID:               "framework.web." + target.scriptName,
			Name:             "Web: " + target.scriptName,
			TypeID:           "framework-web",
			WorkingDirectory: target.workDir,
		}
		w.startExecutionTask(tree, config, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
			return nil, tree.root.RunWebScript(ctx, settings.Web, target.packageManager, target.scriptName, target.workDir, encoding, emit)
		})
	case frameworkRunCucumber:
		config := goRunConfig{
			ID:     fmt.Sprintf("framework.cucumber.%s:%d", target.featurePath, target.scenarioLine),
			Name:   "Cucumber: " + target.label,
			TypeID: "framework-cucumber",
		}
		w.startExecutionTask(tree, config, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
			return nil, tree.root.RunCucumber(ctx, settings.Cucumber, target.featurePath, target.scenarioLine, encoding, emit)
		})
	case frameworkRunRailsCommand:
		config := goRunConfig{
			ID:               "framework.rails." + target.railsCommand,
			Name:             "Rails: " + target.railsCommand,
			TypeID:           "framework-rails",
			WorkingDirectory: settings.Rails.RailsRoot,
		}
		w.startExecutionTask(tree, config, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
			return nil, tree.root.RunRailsCommand(ctx, settings.Rails, target.hasBinRails, target.railsCommand, nil, encoding, emit)
		})
	}
}

func (w *workbench) frameworksView(cx *core.Scope, tree *projectTree) core.Node {
	tr, fw := locales.For(cx), tree.frameworks

	model := core.NewMemoFunc(cx, func() []base.TreeItem {
		return w.buildFrameworkTree(tr, fw)
	}, nil)

	runSelected := iconButton(cx, "frameworks.run-selected", tr.FrameworksRunSelected, icons.Run, 24, func() {
		model.Get()
		if target, ok := fw.runnables[fw.selected.Get()]; ok {
			w.runFrameworkTarget(tree, target)
		}
	})
	runSelected.Disabled = func() bool {
		model.Get()
		_, ok := fw.runnables[fw.selected.Get()]
		return !ok
	}

	railsRoutesBtn := ui.Button{
		TestID: "frameworks.rails.routes", Text: tr.FrameworksRailsRoutes(),
		Size: ui.SizeSmall, Variant: ui.ButtonOutline,
		OnPress: func() {
			if rails := fw.snapshot.Get().Rails; rails != nil {
				w.runFrameworkTarget(tree, frameworkRunnableTarget{
					kind: frameworkRunRailsCommand, label: "rails routes",
					railsCommand: "routes", hasBinRails: rails.HasBinRails,
				})
			}
		},
	}
	railsMigrateBtn := ui.Button{
		TestID: "frameworks.rails.migrateStatus", Text: tr.FrameworksRailsMigrateStatus(),
		Size: ui.SizeSmall, Variant: ui.ButtonOutline,
		OnPress: func() {
			if rails := fw.snapshot.Get().Rails; rails != nil {
				w.runFrameworkTarget(tree, frameworkRunnableTarget{
					kind: frameworkRunRailsCommand, label: "rails db:migrate:status",
					railsCommand: "db:migrate:status", hasBinRails: rails.HasBinRails,
				})
			}
		},
	}
	railsTestBtn := ui.Button{
		TestID: "frameworks.rails.test", Text: tr.FrameworksRailsTest(),
		Size: ui.SizeSmall, Variant: ui.ButtonOutline,
		OnPress: func() {
			if rails := fw.snapshot.Get().Rails; rails != nil {
				w.runFrameworkTarget(tree, frameworkRunnableTarget{
					kind: frameworkRunRailsCommand, label: "rails test",
					railsCommand: "test", hasBinRails: rails.HasBinRails,
				})
			}
		},
	}

	return core.View{
		TestID: "frameworks-tool-window",
		Role:   core.RoleRegion,
		Label:  tr.FrameworksTool(),
		Style:  fill.Merge(core.Style{Overflow: core.Hidden}),
		StyleFunc: func() core.Style {
			return core.Style{Background: w.toolWindowSurface(cx), CornerRadius: w.metrics().radius}
		},
		Children: []core.Node{
			core.View{
				Role:  core.RoleToolbar,
				Label: tr.FrameworksTool(),
				Style: row.Merge(core.Style{Gap: 4, Padding: core.Symmetric(2, 8)}),
				StyleFunc: func() core.Style {
					return core.Style{Height: core.Pt(w.metrics().header)}
				},
				Children: []core.Node{
					core.Text{Content: tr.FrameworksTool(), Style: core.Style{FontWeight: ui.Semibold}},
					core.View{Style: fill},
					runSelected,
					iconButton(cx, "frameworks.refresh", tr.FrameworksRefresh, icons.Refresh, 24, func() {
						fw.reload.Update(func(n uint64) uint64 { return n + 1 })
					}),
					w.dockControls(cx, tree, frameworksPaneID, "frameworks.hide", tr.HideToolWindow),
				},
			},
			core.Show{
				When: func() bool { return fw.snapshot.Get().Rails != nil },
				Then: func(*core.Scope) core.Node {
					return core.View{
						TestID: "frameworks.rails.actions",
						Style:  row.Merge(core.Style{Gap: 4, Padding: core.Symmetric(4, 8), Wrap: core.Wrap}),
						Children: []core.Node{
							railsRoutesBtn,
							railsMigrateBtn,
							railsTestBtn,
						},
					}
				},
			},
			notice(cx, "frameworks-status", fw.statusMessage),
			core.Show{
				When: fw.discovering.Get,
				Then: func(*core.Scope) core.Node {
					return core.Text{
						Content:   tr.FrameworksDiscovering(),
						Style:     core.Style{Padding: core.Symmetric(3, 8)},
						StyleFunc: ui.Colored(role(cx, "textMuted")),
					}
				},
			},
			core.Show{
				When: func() bool { return !fw.discovering.Get() && !fw.snapshot.Get().Any() },
				Then: func(*core.Scope) core.Node {
					return core.Text{
						TestID:    "frameworks.empty",
						Content:   tr.FrameworksEmpty(),
						Style:     core.Style{Padding: core.All(10)},
						StyleFunc: ui.Colored(role(cx, "textMuted")),
					}
				},
			},
			base.Tree{
				TestID:           "frameworks-tree",
				Label:            tr.FrameworksTool(),
				Ref:              &fw.treeRef,
				Style:            fill,
				Items:            model.Get,
				Expanded:         fw.expanded.Get,
				OnExpandedChange: fw.expanded.Set,
				Selected: func() *string {
					id := fw.selected.Get()
					if id == "" {
						return nil
					}
					return &id
				},
				OnSelectedChange: fw.selected.Set,
				OnAction: func(id string) {
					model.Get()
					fw.selected.Set(id)
					if target, ok := fw.targets[id]; ok {
						at := target.at
						w.openEditor(tree.root, target.path, editorOpening{position: &at})
					}
				},
				EstimatedSize: w.metrics().row,
				ItemStyleFunc: func() core.Style {
					p := cx.Palette()
					return core.Style{
						Height:       core.Pt(w.metrics().row),
						CornerRadius: 4,
						Padding:      core.Symmetric(0, 6),
						Hover:        &core.Style{Background: p.SurfaceHover},
						AriaSelected: &core.Style{Background: p.Selection},
					}
				},
			},
		},
	}
}

func (w *workbench) buildFrameworkTree(tr locales.Messages, fw *projectFrameworks) []base.TreeItem {
	snap := fw.snapshot.Get()
	targets := make(map[string]frameworkSourceTarget)
	runnables := make(map[string]frameworkRunnableTarget)
	var roots []base.TreeItem

	if snap.Web != nil {
		web := snap.Web
		title := tr.SettingsWeb()
		if len(web.Frameworks) > 0 {
			title += " (" + strings.Join(web.Frameworks, ", ") + ")"
		}
		var children []base.TreeItem
		if len(web.Scripts) > 0 {
			scriptsNode := base.TreeItem{ID: "fw:web/scripts", Label: tr.FrameworksSectionScripts()}
			workDir := "."
			if web.PackageJSON != "" {
				workDir = filepath.Dir(web.PackageJSON)
			}
			for _, script := range web.Scripts {
				id := "fw:web/script/" + script.Name
				scriptsNode.Children = append(scriptsNode.Children, base.TreeItem{
					ID:    id,
					Label: script.Name + " — " + script.Command,
				})
				targets[id] = frameworkSourceTarget{path: script.Path, at: editor.Position{Line: script.Line}}
				runnables[id] = frameworkRunnableTarget{
					kind:           frameworkRunWebScript,
					label:          script.Name,
					packageManager: web.PackageManager,
					scriptName:     script.Name,
					workDir:        workDir,
				}
			}
			children = append(children, scriptsNode)
		}
		if len(web.ConfigFiles) > 0 {
			cfgNode := base.TreeItem{ID: "fw:web/configs", Label: tr.FrameworksSectionConfigs()}
			for i, cfg := range web.ConfigFiles {
				id := "fw:web/config/" + strconv.Itoa(i)
				cfgNode.Children = append(cfgNode.Children, base.TreeItem{ID: id, Label: cfg.Path})
				targets[id] = frameworkSourceTarget{path: cfg.Path}
			}
			children = append(children, cfgNode)
		}
		if len(web.EntryFiles) > 0 {
			entriesNode := base.TreeItem{ID: "fw:web/entries", Label: tr.FrameworksSectionEntries()}
			for i, entry := range web.EntryFiles {
				id := "fw:web/entry/" + strconv.Itoa(i)
				entriesNode.Children = append(entriesNode.Children, base.TreeItem{ID: id, Label: entry.Path})
				targets[id] = frameworkSourceTarget{path: entry.Path}
			}
			children = append(children, entriesNode)
		}
		if len(web.AssetRoots) > 0 {
			assetsNode := base.TreeItem{ID: "fw:web/assets", Label: tr.FrameworksSectionAssetRoots()}
			for i, root := range web.AssetRoots {
				assetsNode.Children = append(assetsNode.Children, base.TreeItem{ID: "fw:web/asset/" + strconv.Itoa(i), Label: root})
			}
			children = append(children, assetsNode)
		}
		if web.PackageJSON != "" {
			targets["fw:web"] = frameworkSourceTarget{path: web.PackageJSON}
		}
		roots = append(roots, base.TreeItem{ID: "fw:web", Label: title, Children: children})
	}

	if snap.Cucumber != nil {
		cuke := snap.Cucumber
		var children []base.TreeItem
		if len(cuke.Features) > 0 {
			featuresNode := base.TreeItem{ID: "fw:cucumber/features", Label: tr.FrameworksSectionFeatures()}
			for i, feat := range cuke.Features {
				featID := "fw:cucumber/feature/" + strconv.Itoa(i)
				featItem := base.TreeItem{ID: featID, Label: feat.Name + " (" + feat.Path + ")"}
				targets[featID] = frameworkSourceTarget{path: feat.Path, at: editor.Position{Line: feat.Line}}
				runnables[featID] = frameworkRunnableTarget{
					kind:         frameworkRunCucumber,
					label:        feat.Name,
					featurePath:  feat.Path,
					scenarioLine: -1,
				}
				for j, sc := range feat.Scenarios {
					scID := featID + "/scenario/" + strconv.Itoa(j)
					featItem.Children = append(featItem.Children, base.TreeItem{
						ID:    scID,
						Label: sc.Kind + ": " + sc.Name,
					})
					targets[scID] = frameworkSourceTarget{path: feat.Path, at: editor.Position{Line: sc.Line}}
					runnables[scID] = frameworkRunnableTarget{
						kind:         frameworkRunCucumber,
						label:        sc.Name,
						featurePath:  feat.Path,
						scenarioLine: sc.Line,
					}
				}
				featuresNode.Children = append(featuresNode.Children, featItem)
			}
			children = append(children, featuresNode)
		}
		if len(cuke.GlueFiles) > 0 {
			glueNode := base.TreeItem{ID: "fw:cucumber/glue", Label: tr.FrameworksSectionGlue()}
			for i, glue := range cuke.GlueFiles {
				gID := "fw:cucumber/glue/" + strconv.Itoa(i)
				gItem := base.TreeItem{ID: gID, Label: glue.Path}
				targets[gID] = frameworkSourceTarget{path: glue.Path}
				for j, step := range glue.StepPatterns {
					sID := gID + "/step/" + strconv.Itoa(j)
					gItem.Children = append(gItem.Children, base.TreeItem{ID: sID, Label: step.Keyword + " " + step.Pattern})
					targets[sID] = frameworkSourceTarget{path: glue.Path, at: editor.Position{Line: step.Line}}
				}
				glueNode.Children = append(glueNode.Children, gItem)
			}
			children = append(children, glueNode)
		}
		roots = append(roots, base.TreeItem{ID: "fw:cucumber", Label: tr.SettingsCucumber(), Children: children})
	}

	if snap.Rails != nil {
		rails := snap.Rails
		title := tr.SettingsRails()
		if rails.RailsVersion != "" {
			title += " (" + rails.RailsVersion + ")"
		}
		var children []base.TreeItem
		if len(rails.Routes) > 0 {
			routesNode := base.TreeItem{ID: "fw:rails/routes", Label: tr.FrameworksSectionRoutes()}
			for i, route := range rails.Routes {
				rID := "fw:rails/route/" + strconv.Itoa(i)
				label := route.Verb + " " + route.Path
				if route.Target != "" {
					label += " → " + route.Target
				}
				routesNode.Children = append(routesNode.Children, base.TreeItem{ID: rID, Label: label})
				targets[rID] = frameworkSourceTarget{path: route.File, at: editor.Position{Line: route.Line}}
			}
			children = append(children, routesNode)
		}
		if len(rails.Controllers) > 0 {
			ctrlNode := base.TreeItem{ID: "fw:rails/controllers", Label: tr.FrameworksSectionControllers()}
			for i, ctrl := range rails.Controllers {
				cID := "fw:rails/controller/" + strconv.Itoa(i)
				cItem := base.TreeItem{ID: cID, Label: ctrl.Name}
				targets[cID] = frameworkSourceTarget{path: ctrl.Path, at: editor.Position{Line: ctrl.Line}}
				for j, act := range ctrl.Actions {
					aID := cID + "/action/" + strconv.Itoa(j)
					cItem.Children = append(cItem.Children, base.TreeItem{ID: aID, Label: "#" + act.Name})
					targets[aID] = frameworkSourceTarget{path: ctrl.Path, at: editor.Position{Line: act.Line}}
				}
				ctrlNode.Children = append(ctrlNode.Children, cItem)
			}
			children = append(children, ctrlNode)
		}
		if len(rails.Models) > 0 {
			modelsNode := base.TreeItem{ID: "fw:rails/models", Label: tr.FrameworksSectionModels()}
			for i, model := range rails.Models {
				mID := "fw:rails/model/" + strconv.Itoa(i)
				label := model.Name
				if len(model.Associations) > 0 {
					label += " (" + strings.Join(model.Associations, ", ") + ")"
				}
				modelsNode.Children = append(modelsNode.Children, base.TreeItem{ID: mID, Label: label})
				targets[mID] = frameworkSourceTarget{path: model.Path, at: editor.Position{Line: model.Line}}
			}
			children = append(children, modelsNode)
		}
		if len(rails.Migrations) > 0 {
			migsNode := base.TreeItem{ID: "fw:rails/migrations", Label: tr.FrameworksSectionMigrations()}
			for i, mig := range rails.Migrations {
				mID := "fw:rails/migration/" + strconv.Itoa(i)
				label := mig.Name
				if mig.Version != "" {
					label = mig.Version + " " + mig.Name
				}
				migsNode.Children = append(migsNode.Children, base.TreeItem{ID: mID, Label: label})
				targets[mID] = frameworkSourceTarget{path: mig.Path, at: editor.Position{Line: mig.Line}}
			}
			children = append(children, migsNode)
		}
		runnables["fw:rails"] = frameworkRunnableTarget{
			kind: frameworkRunRailsCommand, label: "rails routes",
			railsCommand: "routes", hasBinRails: rails.HasBinRails,
		}
		roots = append(roots, base.TreeItem{ID: "fw:rails", Label: title, Children: children})
	}

	if snap.Thymeleaf != nil {
		th := snap.Thymeleaf
		var children []base.TreeItem
		if len(th.Templates) > 0 {
			tplsNode := base.TreeItem{ID: "fw:thymeleaf/templates", Label: tr.FrameworksSectionTemplates()}
			for i, tpl := range th.Templates {
				tID := "fw:thymeleaf/tpl/" + strconv.Itoa(i)
				tItem := base.TreeItem{ID: tID, Label: tpl.LogicalName}
				targets[tID] = frameworkSourceTarget{path: tpl.Path}
				if len(tpl.Fragments) > 0 {
					fragsNode := base.TreeItem{ID: tID + "/fragments", Label: tr.FrameworksSectionFragments()}
					for j, frag := range tpl.Fragments {
						fID := tID + "/frag/" + strconv.Itoa(j)
						fragsNode.Children = append(fragsNode.Children, base.TreeItem{ID: fID, Label: "th:fragment " + frag.Signature})
						targets[fID] = frameworkSourceTarget{path: frag.Path, at: editor.Position{Line: frag.Line}}
					}
					tItem.Children = append(tItem.Children, fragsNode)
				}
				if len(tpl.References) > 0 {
					refsNode := base.TreeItem{ID: tID + "/refs", Label: tr.FrameworksSectionReferences()}
					for j, ref := range tpl.References {
						rID := tID + "/ref/" + strconv.Itoa(j)
						refsNode.Children = append(refsNode.Children, base.TreeItem{ID: rID, Label: "th:" + ref.Kind + " " + ref.Raw})
						if resolvedPath, resolvedLine, ok := workspace.ResolveThymeleafFragment(th, ref); ok {
							targets[rID] = frameworkSourceTarget{path: resolvedPath, at: editor.Position{Line: resolvedLine}}
						} else {
							targets[rID] = frameworkSourceTarget{path: ref.Path, at: editor.Position{Line: ref.Line}}
						}
					}
					tItem.Children = append(tItem.Children, refsNode)
				}
				if len(tpl.Variables) > 0 {
					varsNode := base.TreeItem{ID: tID + "/vars", Label: tr.FrameworksSectionVariables()}
					for j, v := range tpl.Variables {
						vID := tID + "/var/" + strconv.Itoa(j)
						varsNode.Children = append(varsNode.Children, base.TreeItem{ID: vID, Label: "${" + v.Expression + "}"})
						targets[vID] = frameworkSourceTarget{path: v.Path, at: editor.Position{Line: v.Line}}
					}
					tItem.Children = append(tItem.Children, varsNode)
				}
				if len(tpl.Issues) > 0 {
					issuesNode := base.TreeItem{ID: tID + "/issues", Label: tr.FrameworksSectionIssues()}
					for j, issue := range tpl.Issues {
						iID := tID + "/issue/" + strconv.Itoa(j)
						issuesNode.Children = append(issuesNode.Children, base.TreeItem{ID: iID, Label: issue.Message})
						targets[iID] = frameworkSourceTarget{path: issue.Path, at: editor.Position{Line: issue.Line}}
					}
					tItem.Children = append(tItem.Children, issuesNode)
				}
				tplsNode.Children = append(tplsNode.Children, tItem)
			}
			children = append(children, tplsNode)
		}
		roots = append(roots, base.TreeItem{ID: "fw:thymeleaf", Label: tr.SettingsThymeleaf(), Children: children})
	}

	fw.targets = targets
	fw.runnables = runnables
	return roots
}
