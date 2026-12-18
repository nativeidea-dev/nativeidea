package workbench

import (
	"maps"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/locales"
)

const gitConfirmationPage = "vcs.confirmation"

type confirmationSwitch uint8

const (
	confirmationDefault confirmationSwitch = iota
	confirmationOn
	confirmationOff
)

func confirmationValue(on bool) confirmationSwitch {
	if on {
		return confirmationOn
	}
	return confirmationOff
}

type patchSavedAction uint8

const (
	patchSavedDefault patchSavedAction = iota
	patchSavedAsk
	patchSavedNo
	patchSavedReveal
)

type gitFileConfirmationMode uint8

const (
	gitFileConfirmationDefault gitFileConfirmationMode = iota
	gitFileConfirmationAsk
	gitFileConfirmationSilently
	gitFileConfirmationNever
)

const (
	minGitHistoryRows = 10
	maxGitHistoryRows = 100_000
)

type gitConfirmationValues struct {
	Created       gitFileConfirmationMode
	Deleted       gitFileConfirmationMode
	UpdateOptions confirmationSwitch
	ConfirmDrop   confirmationSwitch
	DirtyDirs     confirmationSwitch
	DiffAsTab     confirmationSwitch
	PatchSaved    patchSavedAction
	LimitHistory  confirmationSwitch
	HistoryRows   int
}

func (values gitConfirmationValues) inherit(parent gitConfirmationValues) gitConfirmationValues {
	if values.Created < gitFileConfirmationAsk || values.Created > gitFileConfirmationNever {
		values.Created = parent.Created
	}
	if values.Deleted < gitFileConfirmationAsk || values.Deleted > gitFileConfirmationNever {
		values.Deleted = parent.Deleted
	}
	if values.UpdateOptions == confirmationDefault {
		values.UpdateOptions = parent.UpdateOptions
	}
	if values.ConfirmDrop == confirmationDefault {
		values.ConfirmDrop = parent.ConfirmDrop
	}
	if values.DirtyDirs == confirmationDefault {
		values.DirtyDirs = parent.DirtyDirs
	}
	if values.DiffAsTab == confirmationDefault {
		values.DiffAsTab = parent.DiffAsTab
	}
	if values.PatchSaved < patchSavedAsk || values.PatchSaved > patchSavedReveal {
		values.PatchSaved = parent.PatchSaved
	}
	if values.LimitHistory == confirmationDefault {
		values.LimitHistory = parent.LimitHistory
	}
	if values.HistoryRows == 0 {
		values.HistoryRows = parent.HistoryRows
	}
	values.HistoryRows = min(maxGitHistoryRows, max(minGitHistoryRows, values.HistoryRows))
	return values
}

type gitConfirmationPreferences struct {
	Global   gitConfirmationValues
	Projects map[string]gitConfirmationValues
}

type gitConfirmationDraft struct {
	global, project gitConfirmationValues
	scoped          bool
}

func (d gitConfirmationDraft) changed(saved gitConfirmationDraft) bool {
	return d.global != saved.global || d.project != saved.project
}

func gitConfirmationDefaults(showUpdate bool) gitConfirmationValues {
	return gitConfirmationValues{Created: gitFileConfirmationAsk, Deleted: gitFileConfirmationAsk,
		UpdateOptions: confirmationValue(showUpdate), ConfirmDrop: confirmationOn,
		DirtyDirs: confirmationOff, DiffAsTab: confirmationOn, PatchSaved: patchSavedAsk,
		LimitHistory: confirmationOn, HistoryRows: 1000}
}

func (w *workbench) gitConfirmationFor(root string) gitConfirmationValues {
	prefs := w.gitConfirmationPreferences.Get()
	global := prefs.Global.inherit(gitConfirmationDefaults(!w.gitPreferences.Get().HideOptions))
	return prefs.Projects[root].inherit(global)
}

func (w *workbench) applyGitConfirmation(d *settingsDialog) error {
	next := d.gitConfirmation.Get()
	if !next.changed(d.savedGitConfirmation) {
		return nil
	}
	err := w.gitConfirmationPreferences.Update(func(p gitConfirmationPreferences) gitConfirmationPreferences {
		p.Global = next.global
		if d.projectRoot != "" {
			projects := make(map[string]gitConfirmationValues, len(p.Projects)+1)
			maps.Copy(projects, p.Projects)
			if next.project == (gitConfirmationValues{}) {
				delete(projects, d.projectRoot)
			} else {
				projects[d.projectRoot] = next.project
			}
			p.Projects = projects
		}
		return p
	})
	if err == nil {
		d.savedGitConfirmation = next
	}
	return err
}

func (w *workbench) rememberGitConfirmation(root string, overridden func(gitConfirmationValues) bool, change func(*gitConfirmationValues)) {
	w.storeSetting(w.gitConfirmationPreferences.Update(func(p gitConfirmationPreferences) gitConfirmationPreferences {
		project := p.Projects[root]
		if overridden(project) {
			change(&project)
			p.Projects = maps.Clone(p.Projects)
			p.Projects[root] = project
		} else {
			change(&p.Global)
		}
		return p
	}))
}

func (w *workbench) gitConfirmationView(cx *core.Scope, d *settingsDialog) core.Node {
	const id = "settings.gitConfirmation"
	tr := locales.For(cx)
	var scope core.Node
	if d.projectRoot != "" {
		scope = settingsScopeButtons(cx, id, func() bool { return d.gitConfirmation.Get().scoped }, func(project bool) {
			d.gitConfirmation.Update(func(p gitConfirmationDraft) gitConfirmationDraft { p.scoped = project; return p })
		})
	}
	value := func() gitConfirmationValues {
		p := d.gitConfirmation.Get()
		global := p.global.inherit(gitConfirmationDefaults(!d.git.Get().hideOptions))
		if p.scoped {
			return p.project.inherit(global)
		}
		return global
	}
	update := func(change func(*gitConfirmationValues)) {
		d.gitConfirmation.Update(func(p gitConfirmationDraft) gitConfirmationDraft {
			if p.scoped {
				change(&p.project)
			} else {
				change(&p.global)
			}
			return p
		})
	}
	fileMode := func(key string, label, silently, never func() string, field func(*gitConfirmationValues) *gitFileConfirmationMode) core.Node {
		picker := w.welcomeSelect(cx, welcomePicker{id: id + "." + key, label: label, minWidth: 180,
			options: []func() string{tr.SettingsGitAsk, silently, never},
			selected: func() int {
				p := value()
				return int(*field(&p) - gitFileConfirmationAsk)
			},
			choose: func(index int) {
				update(func(p *gitConfirmationValues) { *field(p) = gitFileConfirmationAsk + gitFileConfirmationMode(index) })
			},
		})
		return settingsSearchRow(cx, label, labeledField(138, settingsLabelWithColon(cx, label), picker))
	}
	showUpdate := settingsCheckbox(cx, id+".showUpdate", tr.GitShowUpdateOptions, func() bool {
		return value().UpdateOptions == confirmationOn
	}, func(on bool) { update(func(p *gitConfirmationValues) { p.UpdateOptions = confirmationValue(on) }) })
	confirmDrop := settingsCheckbox(cx, id+".dropCommits", tr.SettingsGitConfirmDrop, func() bool {
		return value().ConfirmDrop == confirmationOn
	}, func(on bool) { update(func(p *gitConfirmationValues) { p.ConfirmDrop = confirmationValue(on) }) })
	dirtyDirs := settingsCheckbox(cx, id+".dirtyDirs", tr.SettingsGitDirtyDirs, func() bool {
		return value().DirtyDirs == confirmationOn
	}, func(on bool) { update(func(p *gitConfirmationValues) { p.DirtyDirs = confirmationValue(on) }) })
	diffTab := settingsCheckbox(cx, id+".diffAsTab", tr.SettingsGitDiffAsTab, func() bool {
		return value().DiffAsTab == confirmationOn
	}, func(on bool) { update(func(p *gitConfirmationValues) { p.DiffAsTab = confirmationValue(on) }) })
	limitHistory := settingsCheckbox(cx, id+".limitHistory", settingsLabelWithColon(cx, tr.SettingsGitHistoryLimit), func() bool {
		return value().LimitHistory == confirmationOn
	}, func(on bool) { update(func(p *gitConfirmationValues) { p.LimitHistory = confirmationValue(on) }) })
	historyRows := settingsInteger(cx, id+".historyRows", tr.SettingsGitHistoryLimit, minGitHistoryRows, maxGitHistoryRows,
		func() int { return value().HistoryRows }, func(rows int) { update(func(p *gitConfirmationValues) { p.HistoryRows = rows }) },
		func() bool { return value().LimitHistory != confirmationOn })
	patch := w.welcomeSelect(cx, welcomePicker{id: id + ".patchSaved", label: tr.SettingsGitPatchSaved, minWidth: 180,
		options:  []func() string{tr.SettingsGitAsk, tr.SettingsGitNo, func() string { return gitPatchRevealLabel(cx) }},
		selected: func() int { return int(value().PatchSaved - patchSavedAsk) },
		choose: func(index int) {
			update(func(p *gitConfirmationValues) { p.PatchSaved = patchSavedAsk + patchSavedAction(index) })
		},
	})
	return paddedSettingsPage(id, settingsBreadcrumbWithActions(cx, scope, tr.VersionControlSettings, tr.SettingsGitConfirmation),
		core.Edges{Top: 4, Left: 39, Right: 59, Bottom: 20},
		editorSettingsSection(cx, tr.SettingsGitConfirmation, true,
			fileMode("created", tr.SettingsGitFileCreated, tr.SettingsGitAddSilently, tr.SettingsGitDontAdd,
				func(p *gitConfirmationValues) *gitFileConfirmationMode { return &p.Created }),
			fileMode("deleted", tr.SettingsGitFileDeleted, tr.SettingsGitRemoveSilently, tr.SettingsGitDontRemove,
				func(p *gitConfirmationValues) *gitFileConfirmationMode { return &p.Deleted }),
			editorSettingsRow(cx, tr.GitShowUpdateOptions, showUpdate),
			settingsGitConfirmationHint(cx, tr.SettingsGitConfirmDrop, confirmDrop, tr.SettingsGitConfirmDropHint)),
		editorSettingsSection(cx, tr.GitChanges, false,
			editorSettingsRow(cx, tr.SettingsGitDirtyDirs, dirtyDirs),
			settingsGitConfirmationHint(cx, tr.SettingsGitDiffAsTab, diffTab, tr.SettingsGitDiffAsTabHint)),
		core.View{Style: core.Style{AlignSelf: core.AlignStretch, Gap: 2, Margin: core.Edges{Top: 10}}, Children: []core.Node{
			settingsSearchRow(cx, tr.SettingsGitPatchSaved, labeledField(138, settingsLabelWithColon(cx, tr.SettingsGitPatchSaved), patch)),
			editorSettingsRow(cx, tr.SettingsGitHistoryLimit, limitHistory, historyRows,
				core.Text{ContentFunc: tr.SettingsGitHistoryRows}),
		}},
	)
}

func settingsGitConfirmationHint(cx *core.Scope, label func() string, checkbox core.Node, hint func() string) core.Node {
	return settingsSearchRow(cx, label, core.View{Style: core.Style{Gap: 2, Padding: core.Edges{Bottom: 4}}, Children: []core.Node{
		checkbox,
		core.Text{ContentFunc: hint, Style: core.Style{FontSize: labelSize, Padding: core.Edges{Left: 24}},
			StyleFunc: ui.Colored(role(cx, "textMuted"))},
	}})
}
