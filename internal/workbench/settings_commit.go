package workbench

import (
	"maps"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/locales"
)

const commitSettingsPage = "vcs.commit"

type commitSetting string

const (
	commitNonModal             commitSetting = "nonModal"
	commitIncludeChanges       commitSetting = "includeChangesByDefault"
	commitCheckTODO            commitSetting = "checkTodo"
	commitAnalyzeCode          commitSetting = "analyzeCode"
	commitPostponeChecks       commitSetting = "postponeSlowChecks"
	commitClearMessage         commitSetting = "clearInitialMessage"
	commitBlankLine            commitSetting = "blankLineAfterSubject"
	commitLimitSubject         commitSetting = "limitSubject"
	commitLimitBody            commitSetting = "limitBody"
	commitShowMargin           commitSetting = "showRightMargin"
	commitWrapAtMargin         commitSetting = "wrapAtMargin"
	commitCleanup              commitSetting = "cleanup"
	commitFixRuff              commitSetting = "fixOnCommit"
	commitReformat             commitSetting = "reformat"
	commitOptimizeImport       commitSetting = "optimizeImports"
	commitAllWhenNothingStaged commitSetting = "commitAllWhenNothingStaged"
	commitRunTests             commitSetting = "runTests"
)

func (key commitSetting) defaultValue() bool {
	switch key {
	case commitClearMessage, commitLimitBody, commitWrapAtMargin, commitCleanup, commitFixRuff, commitReformat, commitOptimizeImport, commitRunTests:
		return false
	default:
		return true
	}
}

type commitSettingsValues struct {
	Flags                   map[commitSetting]bool
	SubjectLimit, BodyLimit int
}

func (values commitSettingsValues) enabled(key commitSetting) bool {
	if on, set := values.Flags[key]; set {
		return on
	}
	return key.defaultValue()
}

func (values commitSettingsValues) same(other commitSettingsValues) bool {
	return values.SubjectLimit == other.SubjectLimit && values.BodyLimit == other.BodyLimit && maps.Equal(values.Flags, other.Flags)
}

func (values commitSettingsValues) empty() bool {
	return len(values.Flags) == 0 && values.SubjectLimit == 0 && values.BodyLimit == 0
}

type commitPreferences struct {
	Global   commitSettingsValues
	Projects map[string]commitSettingsValues
}

func (p commitPreferences) enabled(root string, key commitSetting) bool {
	if on, set := p.Projects[root].Flags[key]; set {
		return on
	}
	return p.Global.enabled(key)
}

func (p commitPreferences) messageLimit(root string, subject bool) int {
	global, project := p.Global.BodyLimit, p.Projects[root].BodyLimit
	if subject {
		global, project = p.Global.SubjectLimit, p.Projects[root].SubjectLimit
	}
	return firstCommitLimit(project, global)
}

func firstCommitLimit(values ...int) int {
	for _, value := range values {
		if value != 0 {
			return min(500, max(20, value))
		}
	}
	return 72
}

type commitSettingsDraft struct {
	global, project commitSettingsValues
	scoped          bool
}

func (d commitSettingsDraft) changed(saved commitSettingsDraft) bool {
	return !d.global.same(saved.global) || !d.project.same(saved.project)
}

func setCommitSetting(values commitSettingsValues, key commitSetting, on, inherited bool) commitSettingsValues {
	next := make(map[commitSetting]bool, len(values.Flags)+1)
	maps.Copy(next, values.Flags)
	if on == inherited {
		delete(next, key)
	} else {
		next[key] = on
	}
	values.Flags = next
	return values
}

func (w *workbench) setProjectCommitSetting(root string, key commitSetting, on bool) {
	w.storeSetting(w.commitPreferences.Update(func(p commitPreferences) commitPreferences {
		projects := make(map[string]commitSettingsValues, len(p.Projects)+1)
		maps.Copy(projects, p.Projects)
		projects[root] = setCommitSetting(projects[root], key, on, p.Global.enabled(key))
		if projects[root].empty() {
			delete(projects, root)
		}
		p.Projects = projects
		return p
	}))
}

func (w *workbench) applyCommitSettings(d *settingsDialog) error {
	next := d.commit.Get()
	if !next.changed(d.savedCommit) {
		return nil
	}
	err := w.commitPreferences.Update(func(p commitPreferences) commitPreferences {
		p.Global = next.global
		if d.projectRoot != "" {
			projects := make(map[string]commitSettingsValues, len(p.Projects)+1)
			maps.Copy(projects, p.Projects)
			if next.project.empty() {
				delete(projects, d.projectRoot)
			} else {
				projects[d.projectRoot] = next.project
			}
			p.Projects = projects
		}
		return p
	})
	if err == nil {
		d.savedCommit = next
	}
	return err
}

func commitSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	const id = "settings.commit"
	tr := locales.For(cx)
	var scope core.Node
	if d.projectRoot != "" {
		scope = settingsScopeButtons(cx, id, func() bool { return d.commit.Get().scoped }, func(project bool) {
			d.commit.Update(func(p commitSettingsDraft) commitSettingsDraft {
				p.scoped = project
				return p
			})
		})
	}
	value := func(key commitSetting) bool {
		p := d.commit.Get()
		if p.scoped {
			if on, set := p.project.Flags[key]; set {
				return on
			}
		}
		return p.global.enabled(key)
	}
	checkbox := func(key commitSetting, label func() string, disabled func() bool) core.Node {
		field := settingsCheckbox(cx, id+"."+string(key), label, func() bool { return value(key) }, func(on bool) {
			d.commit.Update(func(p commitSettingsDraft) commitSettingsDraft {
				if p.scoped {
					p.project = setCommitSetting(p.project, key, on, p.global.enabled(key))
				} else {
					p.global = setCommitSetting(p.global, key, on, key.defaultValue())
				}
				return p
			})
		})
		return settingsDependentCheckbox(cx, field, disabled)
	}
	check := func(key commitSetting, label, hint func() string, disabled func() bool) core.Node {
		setting := editorSettingsRow(cx, label, checkbox(key, label, disabled))
		if hint == nil {
			return setting
		}
		return core.View{Style: core.Style{Gap: 2}, Children: []core.Node{setting,
			core.Text{ContentFunc: hint, Style: core.Style{FontSize: labelSize, Padding: core.Edges{Left: 24}},
				StyleFunc: ui.Colored(role(cx, "textMuted"))},
		}}
	}
	limit := func(key commitSetting, fieldID string, label func() string, field func(*commitSettingsValues) *int) core.Node {
		number := settingsInteger(cx, id+"."+fieldID, label, 20, 500, func() int {
			p := d.commit.Get()
			if p.scoped {
				return firstCommitLimit(*field(&p.project), *field(&p.global))
			}
			return firstCommitLimit(*field(&p.global))
		}, func(number int) {
			d.commit.Update(func(p commitSettingsDraft) commitSettingsDraft {
				if p.scoped {
					if number == firstCommitLimit(*field(&p.global)) {
						number = 0
					}
					*field(&p.project) = number
				} else {
					*field(&p.global) = number
				}
				return p
			})
		}, nil)
		return editorSettingsRow(cx, label, checkbox(key, settingsLabelWithColon(cx, label), nil), number)
	}
	indented := core.View{Style: core.Style{Margin: core.Edges{Left: 20}}, Children: []core.Node{
		check(commitShowMargin, tr.SettingsCommitRightMargin, nil, func() bool { return !value(commitLimitSubject) && !value(commitLimitBody) }),
		check(commitWrapAtMargin, tr.SettingsCommitWrap, nil, func() bool { return !value(commitLimitBody) }),
	}}
	section := func(label func() string, fields ...core.Node) core.Node {
		heading := settingsSectionTitle(cx, label)
		heading.Style.Margin.Left = 0
		heading.Style.Margin.Top = 18
		heading.Style.Margin.Bottom = 4
		return core.View{Style: core.Style{AlignSelf: core.AlignStretch}, Children: append([]core.Node{heading}, fields...)}
	}
	return paddedSettingsPage(id, settingsBreadcrumbWithActions(cx, scope, tr.VersionControlSettings, tr.Commit),
		core.Edges{Top: 6, Left: 20, Right: 58, Bottom: 20},
		core.View{Style: core.Style{Margin: core.Edges{Left: 18}, AlignSelf: core.AlignStretch}, Children: []core.Node{
			check(commitNonModal, tr.SettingsCommitNonModal, tr.SettingsCommitNonModalHint, nil),
			check(commitIncludeChanges, tr.SettingsCommitIncludeChanges, nil, nil),
			check(commitClearMessage, tr.SettingsCommitClearMessage, nil, nil),
		}},
		section(tr.SettingsCommitMessageInspections,
			core.View{Style: core.Style{Margin: core.Edges{Left: 18}}, Children: []core.Node{
				check(commitBlankLine, tr.SettingsCommitBlankLine, nil, nil),
				limit(commitLimitSubject, "subjectLimit", tr.SettingsCommitSubjectLimit, func(p *commitSettingsValues) *int { return &p.SubjectLimit }),
				limit(commitLimitBody, "bodyLimit", tr.SettingsCommitBodyLimit, func(p *commitSettingsValues) *int { return &p.BodyLimit }),
				indented,
			}},
		),
		section(tr.SettingsCommitChecks,
			core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignStart, Wrap: core.Wrap, Gap: 16,
				Margin: core.Edges{Left: 18}}, Children: []core.Node{
				core.View{Style: core.Style{FlexGrow: 1, FlexBasis: core.Pt(240)}, Children: []core.Node{
					check(commitAnalyzeCode, tr.SettingsCommitAnalyze, tr.SettingsCommitAnalyzeHint, nil),
					check(commitCheckTODO, tr.SettingsCommitCheckTodo, tr.SettingsCommitCheckTodoHint, nil),
					check(commitCleanup, tr.SettingsCommitCleanup, tr.SettingsCommitCleanupHint, nil),
					check(commitFixRuff, tr.SettingsCommitFixRuff, tr.SettingsCommitFixRuffHint, nil),
				}},
				core.View{Style: core.Style{FlexGrow: 1, FlexBasis: core.Pt(240)}, Children: []core.Node{
					check(commitReformat, tr.SettingsCommitReformat, nil, nil),
					check(commitOptimizeImport, tr.SettingsCommitOptimizeImports, nil, nil),
					check(commitPostponeChecks, tr.SettingsCommitPostpone, tr.SettingsCommitPostponeHint, func() bool { return !value(commitNonModal) }),
				}},
			}},
		),
	)
}
