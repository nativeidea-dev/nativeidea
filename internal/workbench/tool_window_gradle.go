package workbench

import (
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	gradlePaneID = "gradle"
	gradleToolID = "toolwindow.gradle"
)

type gradleToolState struct {
	model         *core.Signal[*workspace.GradleProjectModel]
	loading       *core.Signal[bool]
	reloadPending *core.Signal[bool]
	errorText     *core.Signal[string]
	selected      *core.Signal[string]
	expanded      *core.Signal[[]string]
	request       uint64
}

func newGradleToolState(cx *core.Scope) *gradleToolState {
	return &gradleToolState{
		model:         core.NewSignal(cx, (*workspace.GradleProjectModel)(nil)),
		loading:       core.NewSignal(cx, false),
		reloadPending: core.NewSignal(cx, false),
		errorText:     core.NewSignal(cx, ""),
		selected:      core.NewSignal(cx, ""),
		expanded: core.NewSignalFunc(cx, []string{
			"gradle:root", "gradle:subprojects", "gradle:tasks",
			"gradle:group:build", "gradle:group:verification", "gradle:group:application",
			"gradle:dependencies",
		}, slices.Equal[[]string]),
	}
}

func (w *workbench) reloadGradleProject(tree *projectTree) {
	if tree == nil || tree.gradle == nil {
		return
	}
	state := tree.gradle
	state.request++
	req := state.request
	state.loading.Set(true)
	state.reloadPending.Set(false)
	state.errorText.Set("")
	go func() {
		model, err := tree.root.InspectGradleProject()
		w.cx.Post(func() {
			if w.project.Get() != tree || state.request != req {
				return
			}
			state.loading.Set(false)
			if err != nil {
				state.model.Set(nil)
				state.errorText.Set(w.reason(err))
				return
			}
			state.model.Set(model)
		})
	}()
}

func (w *workbench) gradleToolWindowView(cx *core.Scope, tree *projectTree) core.Node {
	tr := locales.For(cx)
	state := tree.gradle
	hovered, menuOpen := core.NewSignal(cx, false), core.NewSignal(cx, false)

	cx.Effect(func() {
		if gradleProjectPresent(tree) && state.model.GetUntracked() == nil && !state.loading.GetUntracked() {
			w.reloadGradleProject(tree)
		}
	})

	selectedTask := func() string {
		if task, ok := strings.CutPrefix(state.selected.Get(), "gradle:task:"); ok && task != "" {
			return task
		}
		return "build"
	}

	reloadBtn := iconButton(cx, "gradle.reload", tr.GradleToolReload, icons.Refresh, 20, func() {
		w.reloadGradleProject(tree)
	})
	runTaskBtn := iconButton(cx, "gradle.runTask", tr.GradleToolRunTask, icons.Run, 20, func() {
		w.startGradleTask(tree, selectedTask())
	})
	runTaskBtn.Disabled = func() bool { return !tree.trusted.Get() }

	modeLabel := func() string {
		if w.effectiveGradlePreferences(tree.root.Path).RunUsing == "ide" {
			return tr.GradleToolModeIDE()
		}
		return tr.GradleToolModeGradle()
	}
	modeToggle := base.Button{
		TestID: "gradle.modeToggle", LabelFunc: tr.GradleToolModeTooltip,
		OnPress: func(core.PressEvent) {
			w.toggleGradleRunUsing(tree.root.Path)
		},
		Style: center.Merge(core.Style{
			Height: core.Pt(20), Padding: core.Symmetric(0, 6), CornerRadius: 4, BorderWidth: 1, FlexShrink: core.NoShrink,
		}),
		StyleFunc: func() core.Style {
			return settingsFieldStyle(cx).Merge(hoverStyle(cx))
		},
		Children: []core.Node{core.Text{ContentFunc: modeLabel, Style: core.Style{FontSize: labelSize}}},
	}

	settingsBtn := iconButton(cx, "gradle.settings", tr.SettingsGradle, icons.Settings, 20, func() {
		w.showSettingsPage(gradleSettingsPage)
	})

	header := w.executionHeader(cx, tree, gradlePaneID, tr.GradleToolWindow, hovered.Get, menuOpen, nil,
		reloadBtn, runTaskBtn, settingsBtn)

	modeBar := core.View{
		TestID: "gradle.modeBar",
		Style: row.Merge(core.Style{
			Padding: core.Symmetric(4, 10), Gap: 6, Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink,
		}),
		StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} },
		Children:  []core.Node{modeToggle},
	}

	items := func() []base.TreeItem {
		model := state.model.Get()
		if model == nil {
			return nil
		}
		var children []base.TreeItem

		if len(model.Subprojects) > 0 {
			subChildren := make([]base.TreeItem, 0, len(model.Subprojects))
			for _, sub := range model.Subprojects {
				subChildren = append(subChildren, base.TreeItem{
					ID:    "gradle:sub:" + sub.Name,
					Label: sub.Name,
				})
			}
			children = append(children, base.TreeItem{
				ID:       "gradle:subprojects",
				Label:    tr.GradleToolSubprojects(),
				Children: subChildren,
			})
		}

		groupItems := make([]base.TreeItem, 0, len(model.TaskGroups))
		for _, group := range model.TaskGroups {
			taskItems := make([]base.TreeItem, 0, len(group.Tasks))
			for _, task := range group.Tasks {
				taskItems = append(taskItems, base.TreeItem{
					ID:    "gradle:task:" + task.Name,
					Label: task.Name,
				})
			}
			groupItems = append(groupItems, base.TreeItem{
				ID:       "gradle:group:" + group.Name,
				Label:    group.Name,
				Children: taskItems,
			})
		}
		children = append(children, base.TreeItem{
			ID:       "gradle:tasks",
			Label:    tr.GradleToolTasks(),
			Children: groupItems,
		})

		depChildren := make([]base.TreeItem, 0, len(model.Dependencies))
		for _, dep := range model.Dependencies {
			label := dep.Coordinate()
			if dep.Scope != "" {
				label = dep.Scope + ": " + label
			}
			depChildren = append(depChildren, base.TreeItem{
				ID:    "gradle:dep:" + dep.Scope + ":" + dep.Coordinate(),
				Label: label,
			})
		}
		if len(depChildren) == 0 {
			depChildren = []base.TreeItem{{ID: "gradle:dep:empty", Label: tr.GradleToolNoDependencies()}}
		}
		children = append(children, base.TreeItem{
			ID:       "gradle:dependencies",
			Label:    tr.GradleToolDependencies(),
			Children: depChildren,
		})

		return []base.TreeItem{{
			ID:       "gradle:root",
			Label:    model.RootName,
			Children: children,
		}}
	}

	treeView := base.Tree{
		TestID: "gradle.tree", Label: tr.GradleToolWindow(), Style: fill,
		EstimatedSize: w.metrics().row, ListStyle: core.Style{Padding: core.Symmetric(4, 6)},
		Items:    items,
		Expanded: state.expanded.Get, OnExpandedChange: state.expanded.Set,
		Selected: func() *string { id := state.selected.Get(); return &id }, OnSelectedChange: state.selected.Set,
		OnAction: func(id string) {
			if task, ok := strings.CutPrefix(id, "gradle:task:"); ok && task != "" {
				w.startGradleTask(tree, task)
			}
		},
		ItemStyleFunc: func() core.Style {
			return core.Style{
				Height: core.Pt(w.metrics().row), CornerRadius: 4,
				Hover:        &core.Style{Background: cx.Palette().SurfaceHover},
				AriaSelected: &core.Style{Background: role(cx, "selection")()},
			}
		},
		Row: func(cx *core.Scope, info base.TreeRow) core.Node {
			return core.Dynamic(func(cx *core.Scope) core.Node {
				entry := info.Entry()
				if entry.ID == "" {
					return nil
				}
				icon := gradleNodeIcon(entry.ID)
				return core.View{
					Style: row.Merge(core.Style{Gap: 5, Padding: core.Edges{Left: core.Points(entry.Depth) * 12, Right: 6}}),
					Children: []core.Node{
						workbenchTreeDisclosure(cx, info, ""),
						icons.View(icon, 14, role(cx, "icon")),
						core.Text{Content: entry.Label, MaxLines: 1, Style: fill, StyleFunc: func() core.Style { return w.textStyle(bodySize) }},
					},
				}
			})
		},
	}

	body := core.Dynamic(func(cx *core.Scope) core.Node {
		if errText := state.errorText.Get(); errText != "" {
			return core.Text{TestID: "gradle.error", Content: errText, Style: core.Style{Padding: core.All(12)}, StyleFunc: ui.Colored(role(cx, "danger"))}
		}
		if state.model.Get() == nil {
			return executionEmpty(cx, "gradle.empty", tr.GradleToolWindow, core.Text{ContentFunc: tr.GradleToolWindowNeedsProject})
		}
		return core.View{Style: fill, Children: []core.Node{modeBar, treeView}}
	})

	return core.View{
		TestID: "gradle-tool-window", Role: core.RoleRegion, LabelFunc: tr.GradleToolWindow,
		OnMouseEnter: func(core.MouseEvent) { hovered.Set(true) },
		OnMouseLeave: func(core.MouseEvent) { hovered.Set(false) },
		Style:        fill.Merge(core.Style{Overflow: core.Hidden}),
		StyleFunc: func() core.Style {
			return core.Style{Background: w.toolWindowSurface(cx), CornerRadius: w.metrics().radius}
		},
		Children: []core.Node{header, body},
	}
}

func gradleNodeIcon(id string) icons.Name {
	switch {
	case id == "gradle:root":
		return icons.GradleProject
	case strings.HasPrefix(id, "gradle:sub:"):
		return icons.GradleModule
	case strings.HasPrefix(id, "gradle:task:"):
		return icons.Run
	case strings.HasPrefix(id, "gradle:dep:"):
		return icons.Library
	default:
		return icons.Folder
	}
}
