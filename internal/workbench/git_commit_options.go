package workbench

import (
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) commitOptionsView(cx *core.Scope, tree *projectTree) core.Node {
	tr := locales.For(cx)
	open := core.NewSignal(cx, false)
	return base.Popover{TestID: "commit.options", LabelFunc: tr.GitCommitOptions, Tooltip: core.Text{ContentFunc: tr.GitCommitOptions},
		Open: open.Get, OnOpenChange: func(value bool, _ base.Reason) { open.Set(value) },
		Placement: core.PlaceTop, Align: core.AlignEnd, Offset: 4, Margin: 8,
		Style:      center.Merge(core.Style{Width: core.Pt(24), Height: core.Pt(24), CornerRadius: 5, FlexShrink: core.NoShrink}),
		StyleFunc:  func() core.Style { return hoverStyle(cx) },
		Trigger:    icons.View(icons.Settings, 15, ui.Inherited),
		PopupStyle: core.Style{Width: core.Pt(368), Padding: core.Edges{Top: 8, Right: 14, Bottom: 12, Left: 14}},
		PopupStyleFunc: func() core.Style {
			return welcomeMenuSurface(cx).Merge(core.Style{
				MaxWidth:  core.Pt(max(220, min(384, cx.Env().Window().Width-16))),
				MaxHeight: core.Pt(max(200, min(540, cx.Env().Window().Height-32))),
			})
		},
		Children: []core.Node{
			core.Scroll{Style: fill, Children: []core.Node{
				w.commitOptionsBody(cx, tree, func() { open.Set(false) }),
			}},
		},
	}
}

func commitOptionsSection(cx *core.Scope, title func() string, children ...core.Node) core.Node {
	return core.View{Style: core.Style{Gap: 6}, Children: []core.Node{
		core.View{Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{
			core.Text{Role: core.RoleHeader, ContentFunc: title, MaxLines: 1, Style: core.Style{FontWeight: ui.Semibold, FlexShrink: core.NoShrink}},
			core.View{Style: fill.Merge(core.Style{Height: core.Pt(1)}), StyleFunc: ui.Filled(role(cx, "line"))},
		}},
		core.View{Style: core.Style{Gap: 6, Padding: core.Edges{Left: 12}}, Children: children},
	}}
}

func (w *workbench) commitOptionsBody(cx *core.Scope, tree *projectTree, done func()) core.Node {
	tr, g := locales.For(cx), tree.git
	check := func(key commitSetting, label func() string) base.Checkbox {
		b := welcomeCheckbox(cx, "commit.options."+string(key), label, func() bool {
			return w.commitPreferences.Get().enabled(tree.root.Path, key)
		}, func(on bool) {
			if !g.busy.Get() && w.project.Get() == tree {
				w.setProjectCommitSetting(tree.root.Path, key, on)
			}
		})
		b.Disabled = g.busy.Get
		return b
	}
	filterLabel := func() string {
		id := g.commitFilter.Get()
		for _, filter := range w.todoSettings.Get().Filters {
			if filter.ID == id {
				return filter.Name
			}
		}
		return tr.GitCommitConfigure()
	}
	filter := commitLink(cx, "commit.todo.filter", tr.GitCommitConfigureTodo, filterLabel, nil)
	filter.Disabled = g.busy.Get
	choices := popupButton(filter, func() []desktop.MenuItem {
		settings := workspace.NormalizeTODOSettings(w.todoSettings.Get())
		selected := g.commitFilter.Get()
		selectFilter := func(id string) {
			if !g.busy.Get() && tree == w.project.Get() {
				w.storeSetting(g.commitFilter.Set(id))
			}
		}
		items := []desktop.MenuItem{{Label: tr.TodoShowAll(), Checkable: true,
			Checked:  !slices.ContainsFunc(settings.Filters, func(filter workspace.TODOFilter) bool { return filter.ID == selected }),
			OnSelect: func() { selectFilter("") }}}
		for _, filter := range settings.Filters {
			items = append(items, desktop.MenuItem{Label: filter.Name, Checkable: true, Checked: selected == filter.ID,
				Disabled: len(todoFilterKeywords(settings, filter.ID)) == 0, OnSelect: func() { selectFilter(filter.ID) }})
		}
		return append(items, desktop.MenuItem{Separator: true}, desktop.MenuItem{Label: tr.TodoEditFilters(), OnSelect: func() {
			done()
			w.closeGitCommitDialog(tree)
			w.showSettingsPage(todoSettingsID)
		}})
	})
	run := commitLink(cx, "commit.options.runChecks", tr.GitRunCommitChecks, tr.GitRunCommitChecks, func() {
		done()
		w.gitCommit(tree, gitCommitChecksOnly)
	})
	run.Disabled = g.busy.Get
	signOff := welcomeCheckbox(cx, "commit.options.signOff", tr.SettingsGitSignOff, func() bool {
		return w.gitCommitSignOff(tree)
	}, func(on bool) {
		if !g.busy.Get() && w.project.Get() == tree {
			g.commitSignOff.Set(gitPreference[bool]{Value: on, Set: true})
		}
	})
	signOff.Disabled = g.busy.Get
	signCommit := welcomeCheckbox(cx, "commit.options.signCommit", tr.CommitSignCommit, func() bool {
		return w.gitCommitSign(tree)
	}, func(on bool) {
		if !g.busy.Get() && w.project.Get() == tree {
			g.commitSignCommit.Set(gitPreference[bool]{Value: on, Set: true})
		}
	})
	signCommit.Disabled = g.busy.Get
	runHooks := welcomeCheckbox(cx, "commit.options.runHooks", tr.GitCommitRunHooks, g.commitRunHooks.Get, func(on bool) {
		if !g.busy.Get() && w.project.Get() == tree {
			g.commitRunHooks.Set(on)
		}
	})
	runHooks.Disabled = g.busy.Get
	authorRow := core.View{Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{
		core.Text{ContentFunc: tr.GitCommitAuthor, Style: core.Style{Width: core.Pt(78), FlexShrink: core.NoShrink}},
		ui.Input{
			TestID:          "commit.options.author",
			LabelFunc:       tr.GitCommitAuthor,
			PlaceholderFunc: tr.GitCommitAuthorPlaceholder,
			Value:           g.commitAuthor.Get,
			Disabled:        g.busy.Get,
			NoAutoCorrect:   true,
			Style:           fill.Merge(core.Style{Height: core.Pt(24)}),
			OnChange:        g.commitAuthor.Set,
		},
	}}
	authorDateRow := core.View{Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{
		core.Text{ContentFunc: tr.GitCommitAuthorDate, Style: core.Style{Width: core.Pt(78), FlexShrink: core.NoShrink}},
		ui.Input{
			TestID:        "commit.options.authorDate",
			LabelFunc:     tr.GitCommitAuthorDate,
			Placeholder:   "YYYY-MM-DD HH:MM:SS",
			Value:         g.commitAuthorDate.Get,
			Disabled:      g.busy.Get,
			NoAutoCorrect: true,
			Style:         fill.Merge(core.Style{Height: core.Pt(24)}),
			OnChange:      g.commitAuthorDate.Set,
		},
		core.Show{When: func() bool { return g.commitAuthorDate.Get() != "" }, Then: func(cx *core.Scope) core.Node {
			btn := iconButton(cx, "commit.options.authorDate.clear", tr.GitCommitClearAuthorDate, icons.Close, 20, func() {
				g.commitAuthorDate.Set("")
			})
			btn.Disabled = g.busy.Get
			return btn
		}},
	}}
	return core.View{Role: core.RoleGroup, LabelFunc: tr.GitCommitOptions, Style: core.Style{Gap: 10},
		Children: []core.Node{
			commitOptionsSection(cx, tr.Git,
				authorRow,
				authorDateRow,
				signOff,
				signCommit,
			),
			commitOptionsSection(cx, tr.GitCommitChecksSection,
				check(commitReformat, tr.SettingsCommitReformat),
				check(commitOptimizeImport, tr.SettingsCommitOptimizeImports),
				check(commitCleanup, tr.SettingsCommitCleanup),
				runHooks,
			),
			commitOptionsSection(cx, tr.GitAdvancedCommitChecks,
				core.Show{When: func() bool { return w.nonModalCommit(tree) }, Then: func(*core.Scope) core.Node {
					return check(commitPostponeChecks, tr.SettingsCommitPostpone)
				}},
				check(commitAnalyzeCode, tr.SettingsCommitAnalyze),
				core.View{Style: row.Merge(core.Style{Gap: 8, Wrap: core.Wrap}), Children: []core.Node{check(commitCheckTODO, tr.SettingsCommitCheckTodo), choices}},
			),
			run,
		},
	}
}

func commitLink(cx *core.Scope, id string, title, label func() string, run func()) base.Button {
	return base.Button{TestID: id, LabelFunc: title, OnPress: func(core.PressEvent) { run() },
		Style: core.Style{MinHeight: core.Pt(20)}, StyleFunc: func() core.Style {
			return core.Style{Color: role(cx, "info")(), FocusVisible: hoverStyle(cx).FocusVisible,
				Hover: &core.Style{Color: role(cx, "strong")()}, Disabled: &core.Style{Color: role(cx, "textMuted")()}}
		}, Children: []core.Node{core.Text{ContentFunc: label, MaxLines: 1}}}
}

func (w *workbench) commitCheckSummary(cx *core.Scope, tree *projectTree) core.Node {
	tr, g := locales.For(cx), tree.git
	return core.Dynamic(func(cx *core.Scope) core.Node {
		if g.commitChecking.Get() {
			return core.View{Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{
				ui.Spinner{Size: 12, Label: tr.GitCommitChecking()},
				core.Text{Role: core.RoleStatus, ContentFunc: tr.GitCommitChecking, StyleFunc: ui.Colored(role(cx, "textMuted"))},
			}}
		}
		result := w.currentCommitFeedback(tree)
		if result == nil {
			return nil
		}
		again := iconButton(cx, "commit.checks.rerun", tr.GitRerunCommitChecks, icons.Refresh, 24, func() { w.gitCommit(tree, gitCommitChecksOnly) })
		again.Disabled = g.busy.Get
		review := result.review
		if !review.HasProblems() {
			return commitCheckRow(cx, tr.GitCommitChecksPassed(), nil, again)
		}
		var rows []core.Node
		for _, message := range gitCommitWarningMessages(tr, tree.root.Path, review.Warnings) {
			rows = append(rows, commitCheckRow(cx, message, nil, nil))
		}
		if len(review.Code) > 0 {
			show := commitLink(cx, "commit.checks.code", tr.GitReviewCommitCode, tr.GitReviewCommitCode, func() {
				w.openCommitCodeReview(tree, review)
			})
			rows = append(rows, commitCheckRow(cx, commitCodeMessage(tr, review.Code), show, nil))
		}
		if review.CodeError != nil {
			rows = append(rows, commitCheckRow(cx, tr.GitCommitCodeFailed(), nil, nil))
		}
		if review.HasTODOs() {
			show := commitLink(cx, "commit.checks.review", tr.GitCommitReviewTodos, tr.GitCommitReviewTodos, func() {
				subject, _, _ := strings.Cut(result.attempt.message, "\n")
				w.closeGitCommitDialog(tree)
				w.showCommitTODOReview(tree, review, subject)
			})
			rows = append(rows, commitCheckRow(cx, commitTODOMessage(tr, review), show, nil))
		}
		return core.View{Style: row.Merge(core.Style{AlignItems: core.AlignStart, Gap: 4}), Children: []core.Node{
			core.View{Style: fill.Merge(core.Style{Gap: 4}), Children: rows}, again,
		}}
	})
}

func commitCheckRow(cx *core.Scope, message string, details, rerun core.Node) core.Node {
	icon, tint := icons.Warning, "danger"
	if rerun != nil {
		icon, tint = icons.Check, "success"
	}
	return core.View{Style: row.Merge(core.Style{Gap: 4, AlignItems: core.AlignStart}), Children: []core.Node{
		icons.View(icon, 14, role(cx, tint)),
		core.View{Style: fill, Children: []core.Node{
			core.Text{TestID: "commit.checks.result", Role: core.RoleStatus, Content: message},
			details,
		}},
		rerun,
	}}
}
