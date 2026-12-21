package workbench

import (
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const runTargetsSettingsPage = "build.runTargets"

type runTargetKind = workspace.RunTargetKind
type runTarget = workspace.RunTarget
type runTargetsSettings = workspace.RunTargetsSettings
type runTargetSet = workspace.RunTargetSet

type runTargetsSettingsDraft struct {
	Global, Project               runTargetSet
	ProjectScope, ProjectOverride bool
}

const (
	runTargetSSH     = workspace.RunTargetSSH
	runTargetDocker  = workspace.RunTargetDocker
	runTargetCompose = workspace.RunTargetCompose
	runTargetWSL     = workspace.RunTargetWSL
)

func defaultRunTargetsSettings() runTargetsSettings {
	return workspace.DefaultRunTargetsSettings()
}

func normalizeRunTargetsSettings(settings runTargetsSettings) runTargetsSettings {
	return workspace.NormalizeRunTargetsSettings(settings)
}

func cloneRunTargetsSettings(settings runTargetsSettings) runTargetsSettings {
	return workspace.CloneRunTargetsSettings(settings)
}

func cloneRunTargetSet(set runTargetSet) runTargetSet {
	return workspace.CloneRunTargetSet(set)
}

func (w *workbench) runTargetsSettingsDraft(root string) runTargetsSettingsDraft {
	settings := cloneRunTargetsSettings(w.runTargets.Get())
	global := runTargetSet{Targets: settings.Targets, Default: settings.Default}
	project, overridden := settings.Projects[root]
	if !overridden {
		project = global
	}
	return runTargetsSettingsDraft{
		Global: cloneRunTargetSet(global), Project: cloneRunTargetSet(project),
		ProjectScope: root != "", ProjectOverride: overridden,
	}
}

func (d runTargetsSettingsDraft) dirty(saved runTargetsSettingsDraft) bool {
	return !reflect.DeepEqual(d.Global, saved.Global) || d.ProjectOverride != saved.ProjectOverride ||
		d.ProjectOverride && !reflect.DeepEqual(d.Project, saved.Project)
}

func runTargetsSettingsDraftEqual(a, b runTargetsSettingsDraft) bool {
	return !a.dirty(b) && a.ProjectScope == b.ProjectScope
}

func (d runTargetsSettingsDraft) targetSet() runTargetSet {
	if d.ProjectScope {
		return cloneRunTargetSet(d.Project)
	}
	return cloneRunTargetSet(d.Global)
}

func cloneRunTargetsSettingsDraft(draft runTargetsSettingsDraft) runTargetsSettingsDraft {
	draft.Global = cloneRunTargetSet(draft.Global)
	draft.Project = cloneRunTargetSet(draft.Project)
	return draft
}

func (w *workbench) effectiveRunTargetSet(root string) runTargetSet {
	return workspace.EffectiveRunTargetSet(w.runTargets.Get(), root)
}

func (w *workbench) applyRunTargetsSettings(d *settingsDialog) error {
	next, saved := d.runTargets.Get(), d.savedRunTargets
	next.Global = cloneRunTargetSet(next.Global)
	next.Project = cloneRunTargetSet(next.Project)
	if !next.dirty(saved) {
		return nil
	}
	for _, list := range [][]runTarget{next.Global.Targets, next.Project.Targets} {
		for _, target := range list {
			if target.Kind == runTargetWSL && strings.TrimSpace(target.WSLDistro) != "" {
				if err := workspace.ValidateWSLDistroName(strings.TrimSpace(target.WSLDistro)); err != nil {
					return err
				}
			}
		}
	}
	settings := cloneRunTargetsSettings(w.runTargets.Get())
	if !reflect.DeepEqual(next.Global, saved.Global) {
		settings.Targets = cloneRunTargetSet(next.Global).Targets
		settings.Default = next.Global.Default
	}
	if d.projectRoot != "" && (next.ProjectOverride != saved.ProjectOverride ||
		next.ProjectOverride && !reflect.DeepEqual(next.Project, saved.Project)) {
		project := cloneRunTargetSet(next.Project)
		if !next.ProjectOverride || reflect.DeepEqual(project, next.Global) {
			delete(settings.Projects, d.projectRoot)
		} else {
			settings.Projects[d.projectRoot] = project
		}
	}
	if err := w.runTargets.Set(settings); err != nil {
		return err
	}
	d.savedRunTargets = w.runTargetsSettingsDraft(d.projectRoot)
	d.savedRunTargets.ProjectScope = next.ProjectScope
	d.runTargets.Set(d.savedRunTargets)
	return nil
}

func (w *workbench) runTargetsSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	const prefix = "settings.runTargets."
	selected := core.NewSignal(cx, "")
	selection := base.NewSelection(cx, false)
	selection.Set(0)
	type textDraft struct {
		targetID string
		value    *core.Signal[string]
		dirty    *core.Signal[bool]
		set      func(*runTarget, string)
	}
	drafts := make(map[string]*textDraft)
	activeSettings := func() runTargetSet { return d.runTargets.Get().targetSet() }
	updateActiveSettings := func(update func(*runTargetSet)) {
		d.runTargets.Update(func(draft runTargetsSettingsDraft) runTargetsSettingsDraft {
			active := draft.targetSet()
			update(&active)
			active = cloneRunTargetSet(active)
			if draft.ProjectScope {
				if reflect.DeepEqual(active, draft.Global) {
					draft.Project = cloneRunTargetSet(draft.Global)
					draft.ProjectOverride = false
				} else {
					draft.Project = active
					draft.ProjectOverride = true
				}
			} else {
				draft.Global = active
			}
			return draft
		})
	}
	items := func() []runTarget { return activeSettings().Targets }
	index := func() int {
		id := selected.Get()
		if id != "" {
			return slices.IndexFunc(items(), func(target runTarget) bool { return target.ID == id })
		}
		cursor, ok := selection.Cursor().(int)
		if !ok {
			return -1
		}
		return cursor
	}
	current := func() (runTarget, bool) {
		at := index()
		values := items()
		if at < 0 || at >= len(values) {
			return runTarget{}, false
		}
		return values[at], true
	}
	var flushTextDrafts func()
	selectAt := func(at int) {
		flushTextDrafts()
		values := items()
		if at < 0 || at >= len(values) {
			selected.Set("")
			selection.Set(0)
			return
		}
		selected.Set(values[at].ID)
		selection.Set(at)
	}
	commitTextDraft := func(draft *textDraft) {
		if draft == nil || !draft.dirty.Get() {
			return
		}
		updateActiveSettings(func(state *runTargetSet) {
			at := slices.IndexFunc(state.Targets, func(target runTarget) bool { return target.ID == draft.targetID })
			if at < 0 {
				return
			}
			values := slices.Clone(state.Targets)
			values[at].ComposeFiles = slices.Clone(values[at].ComposeFiles)
			values[at].Ports = slices.Clone(values[at].Ports)
			draft.set(&values[at], draft.value.Get())
			state.Targets = values
		})
		draft.dirty.Set(false)
	}
	flushTextDrafts = func() {
		if len(drafts) == 0 {
			return
		}
		pending := make([]*textDraft, 0, len(drafts))
		for _, draft := range drafts {
			pending = append(pending, draft)
		}
		for _, draft := range pending {
			commitTextDraft(draft)
		}
		clear(drafts)
		if d.runTargetsDraftDirty != nil {
			d.runTargetsDraftDirty.Set(false)
		}
		if d.runTargetsDraftRevision != nil {
			d.runTargetsDraftRevision.Update(func(revision uint64) uint64 { return revision + 1 })
		}
	}
	d.runTargetsFlush = flushTextDrafts
	getTextDraft := func(target runTarget, id string, get func(runTarget) string, set func(*runTarget, string)) *textDraft {
		key := target.ID + "\x00" + id
		if draft := drafts[key]; draft != nil {
			return draft
		}
		draft := &textDraft{targetID: target.ID, value: core.NewSignal(cx, get(target)), dirty: core.NewSignal(cx, false), set: set}
		drafts[key] = draft
		return draft
	}
	setTargets := func(next []runTarget) { updateActiveSettings(func(state *runTargetSet) { state.Targets = next }) }
	updateCurrent := func(update func(*runTarget)) {
		at := index()
		values := slices.Clone(items())
		if at < 0 || at >= len(values) {
			return
		}
		values[at].ComposeFiles = slices.Clone(values[at].ComposeFiles)
		values[at].Ports = slices.Clone(values[at].Ports)
		update(&values[at])
		setTargets(values)
	}
	newID := func(values []runTarget) string {
		for n := 1; ; n++ {
			id := "target-" + strconv.Itoa(n)
			if !slices.ContainsFunc(values, func(target runTarget) bool { return target.ID == id }) {
				return id
			}
		}
	}
	add := iconButton(cx, prefix+"add", tr.SettingsRunTargetsAdd, icons.Plus, 22, func() {
		flushTextDrafts()
		values := slices.Clone(items())
		target := runTarget{Kind: runTargetSSH, ID: newID(values), Name: tr.SettingsRunTargetsTargetNumber(strconv.Itoa(len(values) + 1)), SyncBeforeRun: true}
		values = append(values, target)
		setTargets(values)
		selectAt(len(values) - 1)
	})
	remove := iconButton(cx, prefix+"remove", tr.SettingsRunTargetsRemove, icons.Minus, 22, func() {
		flushTextDrafts()
		at := index()
		values := items()
		if at < 0 || at >= len(values) {
			return
		}
		next := slices.Delete(slices.Clone(values), at, at+1)
		setTargets(next)
		selectAt(min(at, len(next)-1))
	})
	remove.Disabled = func() bool { _, ok := current(); return !ok }
	copyTarget := iconButton(cx, prefix+"copy", tr.SettingsRunTargetsCopy, icons.Copy, 22, func() {
		flushTextDrafts()
		at := index()
		values := slices.Clone(items())
		if at < 0 || at >= len(values) {
			return
		}
		copy := values[at]
		copy.ID = newID(values)
		copy.Name = strings.TrimSpace(copy.Name) + " (copy)"
		if copy.Name == " (copy)" {
			copy.Name = copy.ID
		}
		next := append(values, copy)
		setTargets(next)
		selectAt(len(next) - 1)
	})
	copyTarget.Disabled = remove.Disabled
	move := func(id string, label func() string, icon icons.Name, direction int) base.Button {
		button := iconButton(cx, prefix+id, label, icon, 22, func() {
			flushTextDrafts()
			at := index()
			values := slices.Clone(items())
			to := at + direction
			if at < 0 || at >= len(values) || to < 0 || to >= len(values) {
				return
			}
			values[at], values[to] = values[to], values[at]
			setTargets(values)
			selectAt(to)
		})
		button.Disabled = func() bool {
			at := index()
			return at < 0 || at+direction < 0 || at+direction >= len(items())
		}
		return button
	}
	up, down := move("up", tr.MoveUp, icons.Up, -1), move("down", tr.MoveDown, icons.Down, 1)
	border := func() core.Style { return core.Style{BorderColor: role(cx, "border")()} }
	targetSummary := func(target runTarget) string {
		if target.SSHProfileID == "" {
			return runTargetSummary(tr, target)
		}
		for _, profile := range workspace.NormalizeSSHConfigurations(w.sshConfigurations.Get()) {
			if profile.ID == target.SSHProfileID {
				if profile.Name != "" {
					return profile.Name
				}
				return workspace.SSHConfigurationLabel(profile)
			}
		}
		return tr.SettingsRunTargetsMissingSSHProfile(target.SSHProfileID)
	}
	list := core.View{TestID: prefix + "list", Role: core.RoleListbox, Style: fill, Children: []core.Node{
		core.Dynamic(func(cx *core.Scope) core.Node {
			values := items()
			if len(values) == 0 {
				return core.Text{TestID: prefix + "empty", ContentFunc: tr.SettingsRunTargetsEmpty, Style: core.Style{Padding: core.All(8)}, StyleFunc: ui.Colored(role(cx, "textMuted"))}
			}
			rows := make([]core.Node, 0, len(values))
			for at := range values {
				position := at
				rows = append(rows, core.View{TestID: prefix + "row." + strconv.Itoa(at), Role: core.RoleOption,
					Selected: func() bool { return index() == position }, SelectionItem: func() bool { return true },
					OnPress: func(core.PressEvent) { selectAt(position) },
					Style:   row.Merge(core.Style{Height: core.Pt(34), Padding: core.Symmetric(0, 8), CornerRadius: 4}),
					StyleFunc: func() core.Style {
						return core.Style{Hover: &core.Style{Background: role(cx, "treeHover")()}, AriaSelected: &core.Style{Background: role(cx, "selection")()}}
					}, Children: []core.Node{
						core.View{Style: core.Style{MinWidth: core.Pt(0), FlexGrow: 1, FlexShrink: core.Shrink(1)}, Children: []core.Node{
							core.Text{ContentFunc: func() string { return values[position].Name }, MaxLines: 1, Style: core.Style{TextOverflow: core.EllipsizeTail}, StyleFunc: ui.Colored(role(cx, "strong"))},
							core.Text{ContentFunc: func() string { return targetSummary(values[position]) }, MaxLines: 1, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
						}},
					}})
			}
			return core.Scroll{TestID: prefix + "scroll", Style: fill, Children: []core.Node{core.View{Style: core.Style{Gap: 2, Padding: core.Symmetric(4, 4)}, Children: rows}}}
		}),
	}}
	toolbar := core.View{Role: core.RoleToolbar, LabelFunc: tr.SettingsRunTargetsActions, Style: row.Merge(core.Style{Gap: 2, Padding: core.Symmetric(2, 4), Borders: core.Edges{Bottom: 1}}), StyleFunc: border,
		Children: []core.Node{add, remove, copyTarget, up, down}}
	left := core.View{TestID: prefix + "pane", Style: core.Style{Width: core.Pt(230), MinWidth: core.Pt(180), Height: core.Pt(430), FlexShrink: core.NoShrink, BorderWidth: 1, CornerRadius: 4, Overflow: core.Hidden}, StyleFunc: border,
		Children: []core.Node{toolbar, list}}

	textFieldHint := func(id string, label func() string, placeholder, hint func() string, get func(runTarget) string, set func(*runTarget, string)) core.Node {
		value := func() string {
			target, ok := current()
			if !ok {
				return ""
			}
			return getTextDraft(target, id, get, set).value.Get()
		}
		input := core.Input{TestID: prefix + id, LabelFunc: label, PlaceholderFunc: placeholder, NoAutoCorrect: true,
			Value: value, Disabled: func() bool { _, ok := current(); return !ok },
			OnChange: func(value string) {
				target, ok := current()
				if ok {
					draft := getTextDraft(target, id, get, set)
					draft.value.Set(value)
					draft.dirty.Set(true)
					if d.runTargetsDraftRevision != nil {
						d.runTargetsDraftRevision.Update(func(revision uint64) uint64 { return revision + 1 })
					}
					if d.runTargetsDraftDirty != nil {
						d.runTargetsDraftDirty.Set(true)
					}
				}
			},
			Style:     core.Style{Height: core.Pt(28), FlexGrow: 1, Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4},
			StyleFunc: func() core.Style { return settingsFieldStyle(cx) }}
		var control core.Node = input
		if hint != nil {
			control = core.View{Style: core.Style{Gap: 3}, Children: []core.Node{input,
				core.Text{ContentFunc: hint, Style: core.Style{FontSize: labelSize, MaxWidth: core.Pt(520)}, StyleFunc: ui.Colored(role(cx, "textMuted"))}}}
		}
		return settingsLanguageRow(settingsLabel(cx, settingsLabelWithColon(cx, label)), control)
	}
	textField := func(id string, label func() string, placeholder func() string, get func(runTarget) string, set func(*runTarget, string)) core.Node {
		return textFieldHint(id, label, placeholder, nil, get, set)
	}
	listField := func(id string, label func() string, placeholder, hint func() string, get func(runTarget) []string, set func(*runTarget, []string)) core.Node {
		return textFieldHint(id, label, placeholder, hint, func(target runTarget) string { return strings.Join(get(target), " ") },
			func(target *runTarget, value string) { set(target, splitRunTargetList(value)) })
	}
	checkbox := func(id string, label func() string, get func(runTarget) bool, set func(*runTarget, bool)) core.Node {
		return settingsCheckbox(cx, prefix+id, label, func() bool { target, ok := current(); return ok && get(target) }, func(value bool) { updateCurrent(func(target *runTarget) { set(target, value) }) })
	}
	typePicker := func() core.Node {
		labels := []func() string{tr.SettingsRunTargetsSSH, tr.SettingsRunTargetsDocker, tr.SettingsRunTargetsCompose}
		values := []runTargetKind{runTargetSSH, runTargetDocker, runTargetCompose}
		curTarget, hasCur := current()
		if runtime.GOOS == "windows" || (hasCur && curTarget.Kind == runTargetWSL) {
			labels = append(labels, tr.SettingsRunTargetsWSL)
			values = append(values, runTargetWSL)
		}
		return labeledField(142, settingsLabelWithColon(cx, tr.SettingsRunTargetsType), w.welcomeSelect(cx, welcomePicker{id: prefix + "type", label: tr.SettingsRunTargetsType, options: labels,
			selected: func() int {
				target, ok := current()
				if !ok {
					return 0
				}
				return max(0, slices.Index(values, target.Kind))
			}, choose: func(at int) {
				flushTextDrafts()
				updateCurrent(func(target *runTarget) { target.Kind = values[at] })
			}, minWidth: 180}))
	}
	form := core.Dynamic(func(cx *core.Scope) core.Node {
		target, ok := current()
		if !ok {
			return core.View{Style: fill.Merge(core.Style{JustifyContent: core.JustifyCenter}), Children: []core.Node{core.Text{ContentFunc: tr.SettingsRunTargetsSelect, StyleFunc: ui.Colored(role(cx, "textMuted"))}}}
		}
		fields := []core.Node{
			settingsSectionTitle(cx, tr.SettingsRunTargetsTargetSettings),
			textField("name", tr.SettingsRunTargetsName, nil, func(target runTarget) string { return target.Name }, func(target *runTarget, value string) { target.Name = value }),
			typePicker(),
		}
		if target.Kind == runTargetSSH {
			profilePicker := w.sshProfilePicker(cx, prefix+"sshProfile", tr.SettingsRunTargetsSSHProfile,
				func() string {
					current, ok := current()
					if !ok {
						return ""
					}
					return current.SSHProfileID
				}, func(id string) {
					updateCurrent(func(target *runTarget) { target.SSHProfileID = id })
				})
			sshProjectInput := core.Input{
				TestID: prefix + "projectFolder", LabelFunc: tr.SettingsRunTargetsProjectFolder, NoAutoCorrect: true,
				Value: func() string {
					t, ok := current()
					if !ok {
						return ""
					}
					return getTextDraft(t, "projectFolder", func(rt runTarget) string { return rt.ProjectRoot }, func(rt *runTarget, v string) { rt.ProjectRoot = v }).value.Get()
				},
				OnChange: func(value string) {
					if t, ok := current(); ok {
						dr := getTextDraft(t, "projectFolder", func(rt runTarget) string { return rt.ProjectRoot }, func(rt *runTarget, v string) { rt.ProjectRoot = v })
						dr.value.Set(value)
						dr.dirty.Set(true)
						if d.runTargetsDraftRevision != nil {
							d.runTargetsDraftRevision.Update(func(rev uint64) uint64 { return rev + 1 })
						}
						if d.runTargetsDraftDirty != nil {
							d.runTargetsDraftDirty.Set(true)
						}
					}
				},
				Style:     core.Style{Height: core.Pt(28), FlexGrow: 1, Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4, FontFamily: codeFont},
				StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
			}
			sshProjectField := settingsLanguageRow(settingsLabel(cx, settingsLabelWithColon(cx, tr.SettingsRunTargetsProjectFolder)),
				core.View{Style: core.Style{Gap: 3}, Children: []core.Node{
					sshProjectInput,
					core.Text{ContentFunc: tr.SettingsRunTargetsProjectFolderHint, Style: core.Style{FontSize: labelSize, MaxWidth: core.Pt(520)}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
					core.Text{TestID: prefix + "projectFolder.remoteNote", ContentFunc: tr.SettingsRunTargetsSSHRemotePathNote, Style: core.Style{FontSize: labelSize, MaxWidth: core.Pt(520)}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
				}})
			fields = append(fields,
				labeledField(142, settingsLabelWithColon(cx, tr.SettingsRunTargetsSSHProfile), profilePicker),
				core.Show{When: func() bool { current, ok := current(); return ok && current.SSHProfileID == "" }, Then: func(cx *core.Scope) core.Node {
					return textFieldHint("sshConfiguration", tr.SettingsRunTargetsSSHConfiguration, nil, tr.SettingsRunTargetsSSHConfigurationHint,
						func(target runTarget) string { return target.SSHConfig }, func(target *runTarget, value string) { target.SSHConfig = value })
				}},
				sshProjectField,
				checkbox("syncBeforeRun", tr.SettingsRunTargetsUploadBeforeRun, func(target runTarget) bool { return target.SyncBeforeRun }, func(target *runTarget, value bool) { target.SyncBeforeRun = value }),
			)
		} else if target.Kind == runTargetWSL {
			wslDistroError := core.Show{
				When: func() bool {
					t, ok := current()
					if !ok {
						return false
					}
					val := strings.TrimSpace(getTextDraft(t, "wslDistro", func(rt runTarget) string { return rt.WSLDistro }, func(rt *runTarget, v string) { rt.WSLDistro = v }).value.Get())
					return val != "" && workspace.ValidateWSLDistroName(val) != nil
				},
				Then: func(cx *core.Scope) core.Node {
					return core.Text{
						TestID:      prefix + "wslDistro.error",
						Role:        core.RoleStatus,
						ContentFunc: tr.SettingsRunTargetsWSLDistroInvalid,
						Style:       core.Style{FontSize: labelSize},
						StyleFunc:   ui.Colored(role(cx, "danger")),
					}
				},
			}
			fields = append(fields,
				textField("wslDistro", tr.SettingsRunTargetsWSLDistro, func() string { return "Ubuntu" },
					func(target runTarget) string { return target.WSLDistro },
					func(target *runTarget, value string) { target.WSLDistro = value }),
				wslDistroError,
				textFieldHint("wslProjectFolder", tr.SettingsRunTargetsWSLProjectFolder, func() string { return "/mnt/c/…" }, tr.SettingsRunTargetsWSLProjectFolderHint,
					func(target runTarget) string { return target.ProjectRoot },
					func(target *runTarget, value string) { target.ProjectRoot = value }),
			)
		} else {
			fields = append(fields, core.Text{ContentFunc: tr.SettingsRunTargetsDockerContextHint,
				Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))})
			fields = append(fields, textField("dockerConnection", tr.SettingsRunTargetsDockerConnection,
				tr.SettingsRunTargetsDockerConnectionPlaceholder,
				func(target runTarget) string { return target.DockerConnection }, func(target *runTarget, value string) { target.DockerConnection = value }))
			if target.Kind == runTargetDocker {
				fields = append(fields,
					textField("image", tr.SettingsRunTargetsImage, func() string { return "python:3.12" }, func(target runTarget) string { return target.Image }, func(target *runTarget, value string) { target.Image = value }),
				)
			} else {
				fields = append(fields,
					listField("composeFiles", tr.SettingsRunTargetsComposeFiles, func() string { return "compose.yaml" }, tr.SettingsRunTargetsComposeFilesHint, func(target runTarget) []string { return target.ComposeFiles }, func(target *runTarget, values []string) { target.ComposeFiles = values }),
					textField("service", tr.SettingsRunTargetsService, nil, func(target runTarget) string { return target.Service }, func(target *runTarget, value string) { target.Service = value }),
				)
			}
			fields = append(fields,
				textFieldHint("containerFolder", tr.SettingsRunTargetsContainerFolder, nil,
					func() string {
						if target.Kind == runTargetCompose {
							return tr.SettingsRunTargetsContainerFolderComposeHint()
						}
						return tr.SettingsRunTargetsContainerFolderDockerHint()
					},
					func(target runTarget) string { return target.ContainerRoot }, func(target *runTarget, value string) { target.ContainerRoot = value }),
				listField("publishedPorts", tr.SettingsRunTargetsPublishedPorts, func() string { return "8000:8000" }, tr.SettingsRunTargetsPublishedPortsHint,
					func(target runTarget) []string { return target.Ports }, func(target *runTarget, values []string) { target.Ports = values }),
				textFieldHint("runOptions", tr.SettingsRunTargetsRunOptions, func() string { return "--network host" }, tr.SettingsRunTargetsRunOptionsHint,
					func(target runTarget) string { return target.RunOptions }, func(target *runTarget, value string) { target.RunOptions = value }),
				checkbox("imageUser", tr.SettingsRunTargetsImageUser, func(target runTarget) bool { return target.ImageUser }, func(target *runTarget, value bool) { target.ImageUser = value }),
			)
		}
		fields = append(fields,
			settingsSectionTitle(cx, tr.SettingsRunTargetsInterpreters),
			core.Text{ContentFunc: tr.SettingsRunTargetsInterpretersHint, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
			textField("python", tr.SettingsRunTargetsPython, func() string { return "python3" }, func(target runTarget) string { return target.Python }, func(target *runTarget, value string) { target.Python = value }),
			textField("node", tr.SettingsRunTargetsNode, func() string { return "node" }, func(target runTarget) string { return target.Node }, func(target *runTarget, value string) { target.Node = value }),
			textField("java", tr.SettingsRunTargetsJava, func() string { return "java" }, func(target runTarget) string { return target.Java }, func(target *runTarget, value string) { target.Java = value }),
			textField("php", tr.SettingsRunTargetsPHP, func() string { return "php" }, func(target runTarget) string { return target.PHP }, func(target *runTarget, value string) { target.PHP = value }),
		)
		return core.Scroll{TestID: prefix + "form.scroll", Style: fill, Children: []core.Node{core.View{Style: core.Style{Gap: 10, Padding: core.Edges{Left: 20, Right: 18, Bottom: 20}}, Children: fields}}}
	})
	defaultPicker := core.Dynamic(func(cx *core.Scope) core.Node {
		options := []func() string{tr.RunOnLocalMachine}
		for _, target := range items() {
			id := target.ID
			options = append(options, func() string {
				for _, candidate := range items() {
					if candidate.ID == id {
						if draft := drafts[id+"\x00name"]; draft != nil && draft.dirty.Get() {
							return draft.value.Get()
						}
						return candidate.Name
					}
				}
				return id
			})
		}
		missingDefault := activeSettings().Default
		if missingDefault != "" && !slices.ContainsFunc(items(), func(target runTarget) bool { return target.ID == missingDefault }) {
			id := missingDefault
			options = append(options, func() string { return tr.SettingsRunTargetsMissing(id) })
		}
		return w.welcomeSelect(cx, welcomePicker{id: prefix + "default", label: tr.SettingsRunTargetsDefault, options: options,
			selected: func() int {
				value := activeSettings().Default
				if value == "" {
					return 0
				}
				at := slices.IndexFunc(items(), func(target runTarget) bool { return target.ID == value })
				if at < 0 {
					return len(items()) + 1
				}
				return at + 1
			},
			choose: func(at int) {
				flushTextDrafts()
				updateActiveSettings(func(state *runTargetSet) {
					if at == 0 {
						state.Default = ""
					} else if at-1 < len(state.Targets) {
						state.Default = state.Targets[at-1].ID
					}
				})
			}, minWidth: 180})
	})
	var scope core.Node
	if d.projectRoot != "" {
		scope = settingsScopeButtons(cx, "settings.runTargets", func() bool { return d.runTargets.Get().ProjectScope }, func(project bool) {
			flushTextDrafts()
			d.runTargets.Update(func(draft runTargetsSettingsDraft) runTargetsSettingsDraft {
				draft.ProjectScope = project
				return draft
			})
			selectAt(0)
		})
	}
	return settingsPageWithHeader(runTargetsSettingsPage, settingsBreadcrumbWithActions(cx, scope, tr.SettingsBuildExecutionDeployment, tr.SettingsRunTargets),
		core.View{Style: core.Style{Gap: 8}, Children: []core.Node{settingsLanguageRow(settingsLabel(cx, settingsLabelWithColon(cx, tr.SettingsRunTargetsDefault)), defaultPicker),
			core.View{Style: row.Merge(core.Style{Gap: 16, AlignItems: core.AlignStart}), Children: []core.Node{left, form}}}})
}

func splitRunTargetList(value string) []string {
	return strings.FieldsFunc(value, func(r rune) bool {
		return r == ',' || r == ';' || r == '\n' || r == '\r' || r == '\t' || r == ' '
	})
}

func runTargetKindLabel(tr locales.Messages, kind runTargetKind) string {
	switch kind {
	case runTargetDocker:
		return tr.SettingsRunTargetsDocker()
	case runTargetCompose:
		return tr.SettingsRunTargetsCompose()
	case runTargetWSL:
		return tr.SettingsRunTargetsWSL()
	default:
		return tr.SettingsRunTargetsSSH()
	}
}

func runTargetSummary(tr locales.Messages, target runTarget) string {
	switch target.Kind {
	case runTargetDocker:
		return target.Image
	case runTargetCompose:
		if target.Service == "" {
			return "compose"
		}
		return "compose:" + target.Service
	case runTargetWSL:
		if target.WSLDistro == "" {
			return "wsl"
		}
		return "wsl:" + target.WSLDistro
	default:
		if target.SSHProfileID != "" {
			return target.SSHProfileID
		}
		return target.SSHConfig
	}
}

func runTargetsSettingsSearchTerms(tr locales.Messages) []string {
	en := locales.In("en")
	return []string{tr.SettingsRunTargets(), en.SettingsRunTargets(), tr.SettingsRunTargetsDefault(), en.SettingsRunTargetsDefault(),
		tr.SettingsRunTargetsSSHConfiguration(), en.SettingsRunTargetsSSHConfiguration(), tr.SettingsRunTargetsSSHProfile(), en.SettingsRunTargetsSSHProfile(),
		tr.SettingsRunTargetsUseHostOrAlias(), en.SettingsRunTargetsUseHostOrAlias(),
		tr.SettingsRunTargetsProjectFolder(), en.SettingsRunTargetsProjectFolder(),
		tr.SettingsRunTargetsUploadBeforeRun(), en.SettingsRunTargetsUploadBeforeRun(), tr.SettingsRunTargetsPython(), en.SettingsRunTargetsPython(),
		tr.SettingsRunTargetsNode(), en.SettingsRunTargetsNode(), tr.SettingsRunTargetsJava(), en.SettingsRunTargetsJava(),
		tr.SettingsRunTargetsDockerConnection(), en.SettingsRunTargetsDockerConnection(), tr.SettingsRunTargetsImage(), en.SettingsRunTargetsImage(),
		tr.SettingsRunTargetsComposeFiles(), en.SettingsRunTargetsComposeFiles(), tr.SettingsRunTargetsService(), en.SettingsRunTargetsService(),
		tr.SettingsRunTargetsContainerFolder(), en.SettingsRunTargetsContainerFolder(), tr.SettingsRunTargetsPublishedPorts(), en.SettingsRunTargetsPublishedPorts(),
		tr.SettingsRunTargetsRunOptions(), en.SettingsRunTargetsRunOptions(), "ssh", "docker", "compose", "container", "remote", "target"}
}
