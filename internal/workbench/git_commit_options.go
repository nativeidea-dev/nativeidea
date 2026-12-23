package workbench

import (
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) commitOptionsView(cx *core.Scope, tree *projectTree, open, focusAuthor *core.Signal[bool]) core.Node {
	tr := locales.For(cx)
	if open == nil {
		open = core.NewSignal(cx, false)
	}
	if focusAuthor == nil {
		focusAuthor = core.NewSignal(cx, false)
	}
	var authorRef, focusGuardRef core.Ref
	focusGuardActive := core.NewSignal(cx, false)
	return base.Popover{TestID: "commit.options", LabelFunc: tr.GitCommitOptions, Tooltip: core.Text{ContentFunc: tr.GitCommitOptions},
		Open: open.Get,
		OnPress: func() bool {
			focusAuthor.Set(false)
			focusGuardActive.Set(true)
			return true
		},
		OnOpenChange: func(value bool, _ base.Reason) {
			if !value {
				focusAuthor.Set(false)
				focusGuardActive.Set(false)
			} else if !focusAuthor.Get() {
				focusGuardActive.Set(true)
			}
			open.Set(value)
		},
		OnOpen: func() {
			if focusAuthor.Get() {
				focusGuardActive.Set(false)
				authorRef.Focus()
				if current := tree.git.commitAuthor.Get(); current != "" {
					authorRef.SetSelection(0, workspace.UTF16Len(current))
				}
			} else {
				focusGuardActive.Set(true)
				cx.Post(func() {
					if open.Get() && !focusAuthor.Get() && focusGuardActive.Get() {
						focusGuardRef.Focus()
					}
				})
			}
		},
		Placement: core.PlaceTop, Align: core.AlignStart, Offset: 4, Margin: 6,
		Style:      center.Merge(core.Style{Width: core.Pt(20), Height: core.Pt(20), CornerRadius: 4, FlexShrink: core.NoShrink}),
		StyleFunc:  func() core.Style { return hoverStyle(cx) },
		Trigger:    icons.View(icons.Settings, 16, ui.Inherited),
		PopupStyle: core.Style{Width: core.Pt(384), Padding: core.Edges{Top: 4, Right: 16, Bottom: 12, Left: 16}},
		PopupStyleFunc: func() core.Style {
			return welcomeMenuSurface(cx).Merge(core.Style{
				MaxWidth:  core.Pt(max(220, cx.Env().Window().Width-12)),
				MaxHeight: core.Pt(max(120, min(560, cx.Env().Window().Height*0.8))),
			})
		},
		Children: []core.Node{
			core.Scroll{Style: fill, Children: []core.Node{
				w.commitOptionsBody(cx, tree, &authorRef, &focusGuardRef, focusGuardActive, func() { open.Set(false) }),
			}},
		},
	}
}

func commitOptionsSection(cx *core.Scope, id string, first bool, title func() string, children ...core.Node) core.Node {
	outer := core.Style{}
	if !first {
		outer.Margin = core.Edges{Top: 6}
	}
	return core.View{TestID: id, Style: outer, Children: []core.Node{
		core.View{Style: row.Merge(core.Style{Gap: 8, Margin: core.Edges{Top: 10, Bottom: 6}}), Children: []core.Node{
			core.Text{TestID: id + ".title", Role: core.RoleHeader, ContentFunc: title, MaxLines: 1,
				Style: core.Style{FontSize: bodySize, FontWeight: ui.Regular, FlexShrink: core.NoShrink}},
			core.View{Style: fill.Merge(core.Style{Height: core.Pt(1)}), StyleFunc: ui.Filled(role(cx, "line"))},
		}},
		core.View{TestID: id + ".body", Style: core.Style{Gap: 6, Padding: core.Edges{Left: 16}}, Children: children},
	}}
}

func commitOptionsCheckbox(cx *core.Scope, id string, label func() string, checked func() bool, change func(bool)) base.Checkbox {
	b := welcomeCheckbox(cx, id, label, checked, change)
	b.IndicatorStyle.CornerRadius = 3
	return b
}

func commitRunConfigID(cfg goRunConfig) string {
	if cfg.ID != "" {
		return cfg.ID
	}
	return cfg.Name
}

func (w *workbench) commitTestRunConfigs(tree *projectTree) []goRunConfig {
	configs := w.runConfigs(tree).Items
	var tests, others []goRunConfig
	for _, cfg := range configs {
		if option, ok := runConfigTypeOption(cfg.TypeID); ok && option.debugOnly {
			continue
		}
		if cfg.TypeID == "unity-editor" || cfg.TypeID == "compound" || isBuildOnlyRunConfig(cfg) {
			continue
		}
		if isTestRunConfig(cfg) {
			tests = append(tests, cfg)
		} else {
			others = append(others, cfg)
		}
	}
	return append(tests, others...)
}

func (w *workbench) resolveCommitTestConfig(tree *projectTree, id string) (goRunConfig, bool) {
	if id == "" {
		return goRunConfig{}, false
	}
	for _, cfg := range w.commitTestRunConfigs(tree) {
		if commitRunConfigID(cfg) == id || cfg.Name == id {
			return cfg, true
		}
	}
	return goRunConfig{}, false
}

func (w *workbench) commitOptionsBody(cx *core.Scope, tree *projectTree, authorRef, focusGuardRef *core.Ref, focusGuardActive *core.Signal[bool], done func()) core.Node {
	tr, g := locales.For(cx), tree.git
	check := func(key commitSetting, label func() string) base.Checkbox {
		b := commitOptionsCheckbox(cx, "commit.options."+string(key), label, func() bool {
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
	signOff := commitOptionsCheckbox(cx, "commit.options.signOff", tr.SettingsGitSignOff, func() bool {
		return w.gitCommitSignOff(tree)
	}, func(on bool) {
		if !g.busy.Get() && w.project.Get() == tree {
			g.commitSignOff.Set(gitPreference[bool]{Value: on, Set: true})
		}
	})
	signOff.Disabled = g.busy.Get
	runHooks := commitOptionsCheckbox(cx, "commit.options.runHooks", tr.GitCommitRunHooks, g.commitRunHooks.Get, func(on bool) {
		if !g.busy.Get() && w.project.Get() == tree {
			g.commitRunHooks.Set(on)
		}
	})
	runHooks.Disabled = g.busy.Get

	identityWidth := core.NewSignal(cx, core.Points(336))
	narrowIdentity := core.NewMemo(cx, func() bool {
		width := identityWidth.Get()
		return width > 0 && width < 328
	})
	labelWidth := func() core.Points {
		font := core.Font{Family: w.interfaceFont.Get().fontFamily(), Size: bodySize, Weight: ui.Regular}
		w1 := cx.MeasureText(tr.GitCommitAuthor(), font).Width
		w2 := cx.MeasureText(tr.GitCommitAuthorDate(), font).Width
		want := core.Points(max(w1, w2) + 4)
		if cw := identityWidth.Get(); cw > 0 {
			if limit := cw * 0.32; want > limit {
				want = limit
			}
		}
		return want
	}
	fieldHeight := func() core.Points { return w.metrics().control }
	authorTooltip := func() string {
		if g.commitAmend.Get() {
			return tr.GitCommitAuthorAmendTooltip()
		}
		return tr.GitCommitAuthorTooltip()
	}
	authorDateTooltip := func() string {
		if g.commitAmend.Get() {
			return tr.GitCommitAuthorDateAmendTooltip()
		}
		return tr.GitCommitAuthorDateTooltip()
	}
	authorDateInvalid := func() bool {
		_, ok := workspace.NormalizeGitAuthorDate(g.commitAuthorDate.Get(), time.Local)
		return !ok
	}
	identityFieldStyle := func() core.Style {
		if narrowIdentity.Get() {
			return core.Style{Direction: core.Column, AlignItems: core.AlignStretch, Gap: 4}
		}
		return row.Merge(core.Style{Gap: 8})
	}
	identityLabelStyle := func() core.Style {
		s := core.Style{Color: role(cx, "text")(), FontSize: bodySize, FlexShrink: core.NoShrink}
		if !narrowIdentity.Get() {
			s.Width = core.Pt(labelWidth())
		}
		return s
	}
	authorInput := ui.Tooltip{
		TestID:   "commit.options.author.tooltip",
		TextFunc: authorTooltip,
		Style:    fill,
		Trigger: ui.Input{
			Ref:           authorRef,
			TestID:        "commit.options.author",
			LabelFunc:     tr.GitCommitAuthor,
			Value:         g.commitAuthor.Get,
			Disabled:      g.busy.Get,
			NoAutoCorrect: true,
			Style:         fill.Merge(core.Style{Padding: core.Symmetric(0, 8)}),
			StyleFunc:     func() core.Style { return core.Style{Height: core.Pt(fieldHeight())} },
			OnChange:      g.commitAuthor.Set,
		},
	}
	authorDateInput := core.View{
		Style: row.Merge(core.Style{Gap: 4, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}),
		Children: []core.Node{
			ui.Tooltip{
				TestID:   "commit.options.authorDate.tooltip",
				TextFunc: authorDateTooltip,
				Style:    fill,
				Trigger: ui.Input{
					TestID:        "commit.options.authorDate",
					LabelFunc:     tr.GitCommitAuthorDate,
					Placeholder:   "YYYY-MM-DD HH:MM:SS",
					Value:         g.commitAuthorDate.Get,
					Invalid:       authorDateInvalid,
					Disabled:      g.busy.Get,
					NoAutoCorrect: true,
					Style:         fill.Merge(core.Style{Padding: core.Symmetric(0, 8)}),
					StyleFunc:     func() core.Style { return core.Style{Height: core.Pt(fieldHeight())} },
					OnChange:      g.commitAuthorDate.Set,
				},
			},
			core.Show{When: func() bool { return g.commitAuthorDate.Get() != "" }, Then: func(cx *core.Scope) core.Node {
				btn := iconButton(cx, "commit.options.authorDate.clear", tr.GitCommitClearAuthorDate, icons.Close, 20, func() {
					g.commitAuthorDate.Set("")
				})
				btn.Disabled = g.busy.Get
				return btn
			}},
		},
	}
	identityFields := core.View{
		TestID: "commit.options.identity",
		Style:  core.Style{Gap: 6},
		OnLayout: func(b core.Bounds) {
			if b.Size.Width > 0 {
				identityWidth.Set(b.Size.Width)
			}
		},
		Children: []core.Node{
			core.View{StyleFunc: identityFieldStyle, Children: []core.Node{
				core.Text{TestID: "commit.options.author.label", ContentFunc: tr.GitCommitAuthor, MaxLines: 1, StyleFunc: identityLabelStyle},
				authorInput,
			}},
			core.View{StyleFunc: identityFieldStyle, Children: []core.Node{
				core.Text{TestID: "commit.options.authorDate.label", ContentFunc: tr.GitCommitAuthorDate, MaxLines: 1, StyleFunc: identityLabelStyle},
				authorDateInput,
			}},
		},
	}

	testConfigSelect := ui.Tooltip{
		TestID:   "commit.options.testConfig.tooltip",
		TextFunc: tr.GitCommitTestsWorkingTreeHint,
		Style:    core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(120)},
		Trigger: ui.Select[string]{
			TestID:          "commit.options.testConfig",
			LabelFunc:       tr.GitCommitTestRunConfiguration,
			PlaceholderFunc: tr.GitCommitChooseConfiguration,
			Searchable:      true,
			Disabled:        g.busy.Get,
			OptionsFunc: func() []ui.Option[string] {
				cfgs := w.commitTestRunConfigs(tree)
				opts := make([]ui.Option[string], 0, len(cfgs))
				for _, cfg := range cfgs {
					opts = append(opts, ui.Option[string]{Value: commitRunConfigID(cfg), Label: cfg.Name})
				}
				return opts
			},
			Value: g.commitTestConfig.Get,
			OnChange: func(id string) {
				if !g.busy.Get() && w.project.Get() == tree {
					w.storeSetting(g.commitTestConfig.Set(id))
				}
			},
			Style: core.Style{
				Width:       core.Pct(100),
				Height:      core.Pt(24),
				Padding:     core.Symmetric(0, 8),
				BorderWidth: 0,
				Background:  core.Transparent,
			},
		},
	}

	var focusGuard core.Node
	if focusGuardRef != nil && focusGuardActive != nil {
		focusGuard = core.View{
			TestID:    "commit.options.focus-guard",
			Ref:       focusGuardRef,
			Focusable: focusGuardActive.Get,
			OnBlur:    func() { focusGuardActive.Set(false) },
			LabelFunc: tr.GitCommitOptions,
			Style:     core.Style{Width: core.Pt(1), Height: core.Pt(0), Overflow: core.Hidden, Opacity: core.Alpha(0)},
		}
	}

	return core.View{TestID: "commit.options.body", Role: core.RoleGroup, LabelFunc: tr.GitCommitOptions,
		Children: []core.Node{
			focusGuard,
			commitOptionsSection(cx, "commit.options.section.git", true, tr.Git,
				identityFields,
				signOff,
				core.Show{When: g.useStagingArea, Then: func(*core.Scope) core.Node {
					return check(commitAllWhenNothingStaged, tr.SettingsCommitAllWhenNothingStaged)
				}},
			),
			commitOptionsSection(cx, "commit.options.section.checks", false, tr.GitCommitChecksSection,
				check(commitReformat, tr.SettingsCommitReformat),
				check(commitOptimizeImport, tr.SettingsCommitOptimizeImports),
				check(commitCleanup, tr.SettingsCommitCleanup),
				check(commitFixRuff, tr.SettingsCommitFixRuff),
				runHooks,
			),
			commitOptionsSection(cx, "commit.options.section.advanced", false, tr.GitAdvancedCommitChecks,
				core.Show{When: func() bool { return w.nonModalCommit(tree) }, Then: func(*core.Scope) core.Node {
					return check(commitPostponeChecks, tr.SettingsCommitPostpone)
				}},
				check(commitAnalyzeCode, tr.SettingsCommitAnalyze),
				core.View{TestID: "commit.options.todoRow", Style: row.Merge(core.Style{Gap: 10, Wrap: core.Wrap}), Children: []core.Node{
					check(commitCheckTODO, tr.SettingsCommitCheckTodo), choices,
				}},
				core.Show{When: func() bool { return w.nonModalCommit(tree) }, Then: func(*core.Scope) core.Node {
					return core.View{TestID: "commit.options.testRow", Style: row.Merge(core.Style{Gap: 10, Wrap: core.Wrap}), Children: []core.Node{
						check(commitRunTests, tr.GitCommitRunTests),
						testConfigSelect,
					}}
				}},
			),
			core.View{Style: core.Style{Margin: core.Edges{Top: 10}}, Children: []core.Node{run}},
		},
	}
}

func commitLink(cx *core.Scope, id string, title, label func() string, run func()) base.Button {
	return base.Button{TestID: id, LabelFunc: title, OnPress: func(core.PressEvent) {
		if run != nil {
			run()
		}
	}, StyleFunc: func() core.Style {
		return core.Style{
			Color:        role(cx, "link")(),
			FocusVisible: hoverStyle(cx).FocusVisible,
			Hover: &core.Style{
				Color:          role(cx, "linkHover")(),
				TextDecoration: core.TextDecorationUnderline,
			},
			Disabled: &core.Style{Color: role(cx, "textMuted")()},
		}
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
		if review.TestFailure != "" {
			msg := tr.GitCommitTestsFailed(review.TestFailure)
			if review.TestStopped {
				msg = tr.GitCommitTestsStopped(review.TestFailure)
			}
			rows = append(rows, commitCheckRow(cx, msg, nil, nil))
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
