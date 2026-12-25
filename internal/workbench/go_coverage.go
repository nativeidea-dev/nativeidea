package workbench

import (
	"context"
	"maps"
	"path/filepath"
	"slices"
	"strconv"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	goCoverageID     = "run.coverage"
	coverageImportID = "coverage.importReport"
	coverageShowID   = "coverage.show"
	coverageHideID   = "coverage.hide"
	coveragePaneID   = "coverage"
)

type coverageSuite struct {
	name   string
	report workspace.CoverageReport
}

type projectCoverage struct {
	suites   *core.Signal[[]*coverageSuite]
	active   *core.Signal[*coverageSuite]
	ref      base.TreeRef
	importID uint64
}

func newCoverage(cx *core.Scope) *projectCoverage {
	return &projectCoverage{
		suites: core.NewSignalFunc(cx, []*coverageSuite(nil), slices.Equal),
		active: core.NewSignal(cx, (*coverageSuite)(nil)),
	}
}

func (w *workbench) coverageActions(projectRequired func(locales.Messages) string) actionCatalog {
	available := func(tr locales.Messages) string {
		if reason := projectRequired(tr); reason != "" {
			return reason
		}
		if len(w.project.Get().coverage.suites.Get()) == 0 {
			return tr.NoCoverageReport()
		}
		return ""
	}
	return actionCatalog{
		{id: goCoverageID, label: locales.Messages.RunWithCoverage, menu: locales.Messages.RunMenu, reason: projectRequired,
			run: func() { w.runGoCoverage(w.project.Get()) }},
		{id: coverageImportID, label: locales.Messages.ImportCoverageReport, menu: locales.Messages.RunMenu, reason: projectRequired,
			run: w.importCoverage},
		{id: coverageShowID, label: locales.Messages.ShowCoverage, menu: locales.Messages.RunMenu, reason: available, run: func() {
			w.showCoverage(w.project.Get())
		}},
		{id: coverageToolID, label: locales.Messages.Coverage, menu: locales.Messages.ViewMenu, reason: projectRequired, run: func() {
			tree := w.project.Get()
			if !w.hideFocusedDock(tree, coveragePaneID) {
				w.showCoverage(tree)
			}
		}},
		{id: coverageHideID, label: locales.Messages.HideCoverage, menu: locales.Messages.RunMenu, reason: available,
			run: func() { w.hideDock(w.project.Get(), coveragePaneID) }},
	}
}

func (w *workbench) runGoCoverage(tree *projectTree) {
	tr := locales.For(w.cx)
	config := w.selectedRunConfig(tree)
	if isPythonTestConfig(config) {
		pyTask, taskErr := w.buildPythonTestTask(tree, config, nil)
		config.Name = tr.CoverageOf(config.Name)
		w.startExecutionTask(tree, config, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
			if taskErr != nil {
				return nil, taskErr
			}
			report, err := tree.root.RunPythonCoverage(ctx, pyTask, emit)
			if len(report) == 0 {
				return nil, err
			}
			return func() { w.addCoverageSuite(tree, config.Name, report) }, err
		})
		return
	}
	if gradleProjectPresent(tree) && (config.TypeID == "gradle" || config.TypeID == "junit" || config.TypeID == "kotlin-test" || !projectHasGoBuild(tree)) {
		settings := w.effectiveGradleExecutionSettings(tree.root.Path)
		encoding := w.effectiveConsolePreferences(tree.root.Path).Encoding
		covConfig := goRunConfig{
			ID:               "gradle:coverage",
			Name:             tr.CoverageOf("Gradle test"),
			TypeID:           "gradle",
			Executable:       "gradle",
			ArgumentsText:    "test jacocoTestReport",
			WorkingDirectory: ".",
		}
		w.startExecutionTask(tree, covConfig, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
			args := workspace.GradleTaskArgumentsForIsolatedProjects("", "test", settings.IsolatedProjects, []string{"jacocoTestReport"})
			return nil, tree.root.RunGradle(ctx, settings, "gradle", args, ".", nil, encoding, emit)
		})
		return
	}
	if config.Task.Kind != workspace.GoTest {
		config = goRunConfig{Name: tr.RunGoTests(), Task: workspace.GoTask{Kind: workspace.GoTest, Directory: "."}}
	}
	config.Name = tr.CoverageOf(config.Name)
	w.startExecutionTask(tree, config, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
		report, err := tree.root.RunGoCoverage(ctx, config.Task, emit)
		if len(report) == 0 {
			return nil, err
		}
		return func() { w.addCoverageSuite(tree, config.Name, report) }, err
	})
}

func (w *workbench) importCoverage() {
	tree := w.project.Get()
	tr := locales.For(w.cx)
	w.cx.PickFiles(core.PickFilesOptions{Title: tr.ImportCoverageReport(), Start: tree.root.Path}, func(files []core.File, err error) {
		if w.project.Get() != tree {
			return
		}
		if err != nil {
			w.showWorkbenchError("", tr.CoverageFailed(w.reason(err)))
			return
		}
		if len(files) > 0 {
			w.loadCoverage(tree, files[0].Path)
		}
	})
}

func (w *workbench) loadCoverage(tree *projectTree, filename string) {
	c := tree.coverage
	c.importID++
	id := c.importID
	go func() {
		report, err := tree.root.ReadCoverage(tree.ctx, filename)
		w.cx.Post(func() {
			if w.project.Get() != tree || c.importID != id {
				return
			}
			if err != nil {
				w.showWorkbenchError("", locales.CoverageFailed(w.cx, w.reason(err)))
			} else {
				w.clearStatusMessage()
				w.addCoverageSuite(tree, filepath.Base(filename), report)
			}
		})
	}()
}

func (w *workbench) addCoverageSuite(tree *projectTree, label string, report workspace.CoverageReport) {
	c := tree.coverage
	suite := &coverageSuite{name: label, report: report}
	w.cx.Batch(func() {
		c.suites.Update(func(suites []*coverageSuite) []*coverageSuite {
			return append([]*coverageSuite{suite}, suites...)
		})
		c.active.Set(suite)
		tree.docks.show(coveragePaneID)
	})
}

func (w *workbench) showCoverage(tree *projectTree) {
	tree.docks.show(coveragePaneID)
	w.focusDock(tree, coveragePaneID, func() {
		if tree.coverage.active.Get() != nil {
			tree.coverage.ref.Focus()
		} else {
			tree.docks.contentRefs[coveragePaneID].Focus()
		}
	})
}

func (w *workbench) coverageDecorations(cx *core.Scope, tab *buffer) []editor.Decoration {
	tree := w.bufferProjectTree(tab)
	if tree == nil || !tree.docks.visible(coveragePaneID) || tab.dirty.Get() {
		return nil
	}
	if suite := tree.coverage.active.Get(); suite != nil {
		if file := suite.report[tab.path.Get()]; file != nil {
			lines := slices.Sorted(maps.Keys(file.Lines))
			decorations := make([]editor.Decoration, 0, len(lines))
			p := cx.Palette().Colors
			for _, line := range lines {
				ink := p["danger"]
				if file.Lines[line] {
					ink = p["success"]
				}
				position := editor.Position{Line: line - 1}
				decorations = append(decorations, editor.Decoration{Range: editor.Range{Start: position, End: position},
					Gutter: &editor.GutterMark{Style: core.Style{Width: core.Pt(3), Background: ink}}})
			}
			return decorations
		}
	}
	return nil
}

func coveragePercent(covered, total int) string {
	if total == 0 {
		return "—"
	}
	return strconv.Itoa((covered*100+total/2)/total) + "%"
}

func (w *workbench) coverageView(cx *core.Scope, tree *projectTree) core.Node {
	tr, coverage := locales.For(cx), tree.coverage
	sortByCoverage := core.NewSignal(cx, false)
	branchColumn := core.NewMemo(cx, func() bool {
		if suite := coverage.active.Get(); suite != nil {
			for _, file := range suite.report {
				if file.Branches > 0 {
					return true
				}
			}
		}
		return false
	})
	rows := core.NewMemoFunc(cx, func() []base.TreeItem {
		suite := coverage.active.Get()
		if suite == nil {
			return nil
		}
		paths := slices.Sorted(maps.Keys(suite.report))
		if sortByCoverage.Get() {
			slices.SortStableFunc(paths, func(a, b string) int {
				left, right := suite.report[a], suite.report[b]
				return right.Covered*len(left.Lines) - left.Covered*len(right.Lines)
			})
		}
		items := make([]base.TreeItem, 0, len(paths))
		for _, path := range paths {
			items = append(items, base.TreeItem{ID: path, Label: filepath.Base(path)})
		}
		return items
	}, nil)
	stat := func(text, tooltip string) core.Node {
		return core.View{Tooltip: core.Text{Content: tooltip}, Style: core.Style{Width: core.Pt(57)}, Children: []core.Node{
			core.Text{Content: text, MaxLines: 1, Style: core.Style{TextAlign: core.TextAlignEnd},
				StyleFunc: func() core.Style { return w.textStyle(labelSize).Merge(core.Style{Color: cx.Palette().TextMuted}) }},
		}}
	}
	return core.View{TestID: "coverage-tool-window", Role: core.RoleRegion, Label: tr.Coverage(),
		Style: fill.Merge(core.Style{Margin: core.Edges{Left: w.metrics().gap}, Overflow: core.Hidden}),
		StyleFunc: func() core.Style {
			return core.Style{Background: w.toolWindowSurface(cx), CornerRadius: w.metrics().radius}
		}, Children: []core.Node{
			core.View{Style: row.Merge(core.Style{Gap: 4, Padding: core.Symmetric(2, 6)}),
				StyleFunc: func() core.Style { return core.Style{Height: core.Pt(w.metrics().header)} }, Children: []core.Node{
					core.Text{Content: tr.Coverage(), Style: fill.Merge(core.Style{FontWeight: ui.Semibold})},
					iconButton(cx, "coverage.import", tr.ImportCoverageReport, icons.OpenFolder, 24, func() { w.runAction(coverageImportID) }),
					w.dockControls(cx, tree, coveragePaneID, "coverage.hide", tr.HideCoverage),
				}},
			core.Show{When: func() bool { return coverage.active.Get() != nil }, Then: func(*core.Scope) core.Node {
				return core.Group{
					ui.Select[*coverageSuite]{TestID: "coverage.suite", Label: tr.CoverageReport(), Value: coverage.active.Get, OnChange: coverage.active.Set,
						Style: core.Style{Margin: core.Symmetric(2, 6)}, OptionsFunc: func() []ui.Option[*coverageSuite] {
							var reports []ui.Option[*coverageSuite]
							for _, suite := range coverage.suites.Get() {
								reports = append(reports, ui.Option[*coverageSuite]{Value: suite, Label: suite.name})
							}
							return reports
						}},
					core.View{Style: row.Merge(core.Style{Padding: core.Symmetric(1, 10)}), Children: []core.Node{
						core.Text{Content: tr.CoverageElement(), Role: core.RoleColumnHeader, Style: fill},
						base.Button{Label: tr.LineCoverage(), Role: core.RoleColumnHeader, Style: core.Style{Width: core.Pt(57)},
							OnPress:  func(core.PressEvent) { sortByCoverage.Set(!sortByCoverage.Get()) },
							Children: []core.Node{core.Text{Content: tr.LineCoverage(), Style: core.Style{TextAlign: core.TextAlignEnd, FontSize: labelSize}}}},
						core.Show{When: branchColumn.Get, Then: func(*core.Scope) core.Node { return stat(tr.BranchCoverage(), tr.BranchCoverage()) }},
					}},
					base.Tree{TestID: "coverage.files", Ref: &coverage.ref, Label: tr.Coverage(), Style: fill, EstimatedSize: w.metrics().row, Items: rows.Get,
						ListStyle: core.Style{Padding: core.Symmetric(0, 6)}, ItemStyleFunc: func() core.Style {
							p := cx.Palette()
							return core.Style{Height: core.Pt(w.metrics().row), CornerRadius: 4,
								Hover: &core.Style{Background: p.SurfaceHover}, AriaSelected: &core.Style{Background: p.Selection}}
						},
						RenderItem: func(entry base.TreeEntry) core.Node {
							suite := coverage.active.Get()
							if suite == nil || suite.report[entry.ID] == nil {
								return nil
							}
							file := suite.report[entry.ID]
							percent := func(count, total int) core.Node {
								return stat(coveragePercent(count, total), tr.CoverageCount(strconv.Itoa(count), strconv.Itoa(total)))
							}
							return core.View{Style: row.Merge(core.Style{Gap: 4, Padding: core.Symmetric(0, 4)}),
								Tooltip: core.Text{Content: filepath.ToSlash(entry.ID)}, Children: []core.Node{
									w.fileIconView(cx, "", func() string { return entry.ID }, 14, role(cx, "textMuted")),
									core.Text{Content: entry.Label, MaxLines: 1, Style: fill},
									percent(file.Covered, len(file.Lines)),
									core.Show{When: branchColumn.Get, Then: func(*core.Scope) core.Node {
										return percent(file.CoveredBranches, file.Branches)
									}},
								}}
						},
						OnAction: func(path string) {
							if suite := coverage.active.Get(); suite != nil && suite.report[path] != nil {
								first := slices.Min(slices.Collect(maps.Keys(suite.report[path].Lines)))
								at := editor.Position{Line: first - 1}
								w.openEditor(tree.root, path, editorOpening{position: &at})
							}
						}},
				}
			}, Else: w.emptyCoverageView},
		}}
}

func (w *workbench) emptyCoverageView(cx *core.Scope) core.Node {
	tr := locales.For(cx)
	link := func(id string, label func() string) core.Node {
		return base.Button{Role: core.RoleLink, LabelFunc: label,
			Disabled:  func() bool { return w.menuAction(tr, id).Disabled },
			OnPress:   func(core.PressEvent) { w.runAction(id) },
			StyleFunc: ui.Colored(role(cx, "link")),
			Children:  []core.Node{core.Text{ContentFunc: label, Style: core.Style{TextAlign: core.TextAlignCenter}}}}
	}
	return core.View{TestID: "coverage.empty", Style: fill.Merge(center).Merge(core.Style{Gap: 8, Padding: core.All(16)}),
		Children: []core.Node{
			core.Text{ContentFunc: tr.NoCoverageData, Style: core.Style{FontWeight: ui.Semibold, TextAlign: core.TextAlignCenter}},
			core.Text{ContentFunc: tr.CoverageEmptyHint, Style: core.Style{TextAlign: core.TextAlignCenter}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
			link(goCoverageID, tr.RunWithCoverage),
			link(coverageImportID, tr.ImportCoverageFromCI),
		}}
}
