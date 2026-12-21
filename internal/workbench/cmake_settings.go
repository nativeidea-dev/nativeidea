package workbench

import (
	"fmt"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const cmakeSettingsPage = "build.cmake"

type cmakeSettings struct {
	Global              []workspace.CMakeProfile
	Projects            map[string][]workspace.CMakeProfile
	IgnorePresets       bool
	ProjectIgnorePreset map[string]bool
}

type cmakeSettingsDraft struct {
	Global, Project               []workspace.CMakeProfile
	GlobalIgnorePresets           bool
	ProjectIgnorePresets          bool
	ProjectScope, ProjectOverride bool
}

type cmakeEnvironmentDraft struct {
	ProjectScope bool
	ProfileIndex int
	Name, Value  string
}

func (d *settingsDialog) cmakeEnvironmentDraftsDirty() bool {
	drafts := d.cmakeEnvironmentDrafts.Get()
	if len(drafts) == 0 {
		return false
	}
	settings := d.cmake.Get()
	for _, draft := range drafts {
		profiles := settings.Global
		if draft.ProjectScope {
			profiles = settings.Project
		}
		if draft.ProfileIndex < 0 || draft.ProfileIndex >= len(profiles) {
			continue
		}
		if profiles[draft.ProfileIndex].Env[draft.Name] != draft.Value {
			return true
		}
	}
	return false
}

func (d *settingsDialog) flushCMakeEnvironmentDrafts() {
	drafts := d.cmakeEnvironmentDrafts.Get()
	if len(drafts) == 0 {
		return
	}
	d.cmakeEnvironmentDrafts.Set(make(map[string]cmakeEnvironmentDraft))
	d.cmake.Update(func(settings cmakeSettingsDraft) cmakeSettingsDraft {
		for _, draft := range drafts {
			profiles := settings.Global
			if draft.ProjectScope {
				if !settings.ProjectOverride {
					settings.Project = cloneCMakeProfiles(settings.Global)
					settings.ProjectOverride = true
				}
				profiles = settings.Project
			}
			if draft.ProfileIndex < 0 || draft.ProfileIndex >= len(profiles) {
				continue
			}
			profile := &profiles[draft.ProfileIndex]
			if _, exists := profile.Env[draft.Name]; exists {
				profile.Env[draft.Name] = draft.Value
			}
		}
		return settings
	})
	d.applied.Update(func(revision uint64) uint64 { return revision + 1 })
}

func defaultCMakeProfile() workspace.CMakeProfile {
	return workspace.CMakeProfile{Name: "Debug", BuildType: "Debug", Env: map[string]string{}}
}

func defaultCMakeSettings() cmakeSettings {
	return cmakeSettings{Global: []workspace.CMakeProfile{defaultCMakeProfile()}, Projects: map[string][]workspace.CMakeProfile{}}
}

func cloneCMakeProfiles(profiles []workspace.CMakeProfile) []workspace.CMakeProfile {
	if profiles == nil {
		return []workspace.CMakeProfile{defaultCMakeProfile()}
	}
	cloned := make([]workspace.CMakeProfile, len(profiles))
	for index, profile := range profiles {
		profile.CMakeArgs = slices.Clone(profile.CMakeArgs)
		profile.BuildArgs = slices.Clone(profile.BuildArgs)
		profile.Env = maps.Clone(profile.Env)
		if profile.Env == nil {
			profile.Env = map[string]string{}
		}
		cloned[index] = profile
	}
	return cloned
}

func cloneCMakeSettings(settings cmakeSettings) cmakeSettings {
	settings.Global = cloneCMakeProfiles(settings.Global)
	settings.Projects = maps.Clone(settings.Projects)
	for root, profiles := range settings.Projects {
		settings.Projects[root] = cloneCMakeProfiles(profiles)
	}
	if settings.Projects == nil {
		settings.Projects = map[string][]workspace.CMakeProfile{}
	}
	settings.ProjectIgnorePreset = maps.Clone(settings.ProjectIgnorePreset)
	if settings.ProjectIgnorePreset == nil {
		settings.ProjectIgnorePreset = map[string]bool{}
	}
	return settings
}

func equalCMakeProfiles(a, b []workspace.CMakeProfile) bool {
	if len(a) != len(b) {
		return false
	}
	for index := range a {
		if a[index].Name != b[index].Name || a[index].BuildType != b[index].BuildType || a[index].Generator != b[index].Generator ||
			a[index].Toolchain != b[index].Toolchain || a[index].Disabled != b[index].Disabled ||
			a[index].BuildDir != b[index].BuildDir || !slices.Equal(a[index].CMakeArgs, b[index].CMakeArgs) ||
			!slices.Equal(a[index].BuildArgs, b[index].BuildArgs) || !maps.Equal(a[index].Env, b[index].Env) {
			return false
		}
	}
	return true
}

func (draft cmakeSettingsDraft) dirty(saved cmakeSettingsDraft) bool {
	return !equalCMakeProfiles(draft.Global, saved.Global) || draft.GlobalIgnorePresets != saved.GlobalIgnorePresets ||
		draft.ProjectOverride != saved.ProjectOverride ||
		draft.ProjectOverride && (!equalCMakeProfiles(draft.Project, saved.Project) || draft.ProjectIgnorePresets != saved.ProjectIgnorePresets)
}

func equalCMakeSettingsDraft(a, b cmakeSettingsDraft) bool {
	return equalCMakeProfiles(a.Global, b.Global) && equalCMakeProfiles(a.Project, b.Project) &&
		a.GlobalIgnorePresets == b.GlobalIgnorePresets && a.ProjectIgnorePresets == b.ProjectIgnorePresets &&
		a.ProjectScope == b.ProjectScope && a.ProjectOverride == b.ProjectOverride
}

func (w *workbench) cmakeSettingsDraft(root string) cmakeSettingsDraft {
	settings := cloneCMakeSettings(w.cmakePreferences.Get())
	project, overridden := settings.Projects[root]
	projectIgnore, ignoreOverridden := settings.ProjectIgnorePreset[root]
	if !overridden {
		project = settings.Global
	}
	if !ignoreOverridden {
		projectIgnore = settings.IgnorePresets
	}
	return cmakeSettingsDraft{
		Global:               settings.Global,
		Project:              cloneCMakeProfiles(project),
		GlobalIgnorePresets:  settings.IgnorePresets,
		ProjectIgnorePresets: projectIgnore,
		ProjectScope:         root != "",
		ProjectOverride:      overridden || ignoreOverridden,
	}
}

func (w *workbench) effectiveCMakeProfile(root string, index int) workspace.CMakeProfile {
	settings := w.cmakeSettingsDraft(root)
	profiles := settings.Global
	if settings.ProjectScope && settings.ProjectOverride {
		profiles = settings.Project
	}
	if index < 0 || index >= len(profiles) {
		return defaultCMakeProfile()
	}
	return cloneCMakeProfiles(profiles)[index]
}

func (w *workbench) applyCMakeSettings(d *settingsDialog) error {
	d.flushCMakeEnvironmentDrafts()
	next, saved := d.cmake.Get(), d.savedCMake
	next.Global, next.Project = cloneCMakeProfiles(next.Global), cloneCMakeProfiles(next.Project)
	if !next.dirty(saved) {
		return nil
	}
	settings := cloneCMakeSettings(w.cmakePreferences.Get())
	if !equalCMakeProfiles(next.Global, saved.Global) {
		settings.Global = next.Global
	}
	if next.GlobalIgnorePresets != saved.GlobalIgnorePresets {
		settings.IgnorePresets = next.GlobalIgnorePresets
	}
	if d.projectRoot != "" && (next.ProjectOverride != saved.ProjectOverride ||
		next.ProjectOverride && (!equalCMakeProfiles(next.Project, saved.Project) || next.ProjectIgnorePresets != saved.ProjectIgnorePresets)) {
		if !next.ProjectOverride || equalCMakeProfiles(next.Project, next.Global) {
			delete(settings.Projects, d.projectRoot)
		} else {
			settings.Projects[d.projectRoot] = next.Project
		}
		if !next.ProjectOverride || next.ProjectIgnorePresets == next.GlobalIgnorePresets {
			delete(settings.ProjectIgnorePreset, d.projectRoot)
		} else {
			settings.ProjectIgnorePreset[d.projectRoot] = next.ProjectIgnorePresets
		}
	}
	if err := w.cmakePreferences.Set(settings); err != nil {
		return err
	}
	d.savedCMake = w.cmakeSettingsDraft(d.projectRoot)
	d.cmake.Set(d.savedCMake)
	return nil
}

func (w *workbench) cmakeSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	profiles := func() []workspace.CMakeProfile {
		draft := d.cmake.Get()
		if draft.ProjectScope {
			return draft.Project
		}
		return draft.Global
	}
	selected := core.NewSignal(cx, 0)
	updateProfiles := func(update func([]workspace.CMakeProfile) []workspace.CMakeProfile) {
		d.cmake.Update(func(draft cmakeSettingsDraft) cmakeSettingsDraft {
			if draft.ProjectScope {
				if !draft.ProjectOverride {
					draft.Project = cloneCMakeProfiles(draft.Global)
					draft.ProjectOverride = true
				}
				draft.Project = update(cloneCMakeProfiles(draft.Project))
				if equalCMakeProfiles(draft.Project, draft.Global) {
					draft.ProjectOverride = false
					draft.Project = cloneCMakeProfiles(draft.Global)
				}
				return draft
			}
			draft.Global = update(cloneCMakeProfiles(draft.Global))
			return draft
		})
	}
	current := func() (workspace.CMakeProfile, bool) {
		items := profiles()
		index := selected.Get()
		if index < 0 || index >= len(items) {
			return workspace.CMakeProfile{}, false
		}
		return items[index], true
	}
	change := func(update func(*workspace.CMakeProfile)) {
		updateProfiles(func(items []workspace.CMakeProfile) []workspace.CMakeProfile {
			if index := selected.Get(); index >= 0 && index < len(items) {
				update(&items[index])
			}
			return items
		})
	}
	argumentDrafts := []*core.Signal[string]{}
	argumentEditing := []*core.Signal[bool]{}
	argumentInvalid := []*core.Signal[bool]{}
	resetArgumentDrafts := func() {
		for index, text := range argumentDrafts {
			text.Set("")
			argumentEditing[index].Set(false)
			if argumentInvalid[index].Get() {
				argumentInvalid[index].Set(false)
				d.cmakeArgumentErrors.Update(func(count int) int { return max(0, count-1) })
			}
		}
	}
	var scope core.Node
	if d.projectRoot != "" {
		scope = settingsScopeButtons(cx, "settings.cmake", func() bool { return d.cmake.Get().ProjectScope }, func(project bool) {
			d.flushCMakeEnvironmentDrafts()
			d.cmake.Update(func(draft cmakeSettingsDraft) cmakeSettingsDraft {
				draft.ProjectScope = project
				resetArgumentDrafts()
				selected.Set(0)
				return draft
			})
		})
	}
	add := iconButton(cx, "settings.cmake.add", tr.AddConfiguration, icons.Plus, 22, func() {
		d.flushCMakeEnvironmentDrafts()
		updateProfiles(func(items []workspace.CMakeProfile) []workspace.CMakeProfile {
			items = append(items, defaultCMakeProfile())
			items[len(items)-1].Name = tr.SettingsCMakeProfileNumber(strconv.Itoa(len(items)))
			resetArgumentDrafts()
			selected.Set(len(items) - 1)
			return items
		})
	})
	remove := iconButton(cx, "settings.cmake.remove", tr.RemoveConfiguration, icons.Minus, 22, func() {
		d.flushCMakeEnvironmentDrafts()
		updateProfiles(func(items []workspace.CMakeProfile) []workspace.CMakeProfile {
			index := selected.Get()
			if index >= 0 && index < len(items) {
				items = slices.Delete(items, index, index+1)
			}
			resetArgumentDrafts()
			selected.Set(max(0, index-1))
			return items
		})
	})
	remove.Disabled = func() bool { _, ok := current(); return !ok }
	copyProfile := iconButton(cx, "settings.cmake.copy", tr.SettingsExternalToolCopy, icons.Copy, 22, func() {
		d.flushCMakeEnvironmentDrafts()
		updateProfiles(func(items []workspace.CMakeProfile) []workspace.CMakeProfile {
			if index := selected.Get(); index >= 0 && index < len(items) {
				dup := cloneCMakeProfiles([]workspace.CMakeProfile{items[index]})[0]
				dup.Name = strings.TrimSpace(dup.Name) + " (copy)"
				items = append(items, dup)
				resetArgumentDrafts()
				selected.Set(len(items) - 1)
			}
			return items
		})
	})
	copyProfile.Disabled = func() bool { _, ok := current(); return !ok }
	moveUp := iconButton(cx, "settings.cmake.moveUp", tr.SettingsExternalToolMoveUp, icons.Up, 22, func() {
		d.flushCMakeEnvironmentDrafts()
		updateProfiles(func(items []workspace.CMakeProfile) []workspace.CMakeProfile {
			if index := selected.Get(); index > 0 && index < len(items) {
				items[index-1], items[index] = items[index], items[index-1]
				resetArgumentDrafts()
				selected.Set(index - 1)
			}
			return items
		})
	})
	moveUp.Disabled = func() bool { return selected.Get() <= 0 }
	moveDown := iconButton(cx, "settings.cmake.moveDown", tr.SettingsExternalToolMoveDown, icons.Down, 22, func() {
		d.flushCMakeEnvironmentDrafts()
		updateProfiles(func(items []workspace.CMakeProfile) []workspace.CMakeProfile {
			if index := selected.Get(); index >= 0 && index < len(items)-1 {
				items[index+1], items[index] = items[index], items[index+1]
				resetArgumentDrafts()
				selected.Set(index + 1)
			}
			return items
		})
	})
	moveDown.Disabled = func() bool {
		idx := selected.Get()
		return idx < 0 || idx >= len(profiles())-1
	}
	profileList := core.Dynamic(func(cx *core.Scope) core.Node {
		items := profiles()
		rows := make([]core.Node, 0, len(items))
		for index, profile := range items {
			position, label := index, profile.Name
			rows = append(rows, core.View{TestID: "settings.cmake.profile." + strconv.Itoa(index), Role: core.RoleOption,
				Label: label, Selected: func() bool { return selected.Get() == position },
				OnPress: func(core.PressEvent) {
					d.flushCMakeEnvironmentDrafts()
					resetArgumentDrafts()
					selected.Set(position)
				},
				Style: row.Merge(core.Style{Height: core.Pt(26), Padding: core.Symmetric(0, 8), CornerRadius: 4}),
				StyleFunc: func() core.Style {
					if selected.Get() == position {
						return core.Style{Background: role(cx, "selection")()}
					}
					return core.Style{Hover: &core.Style{Background: role(cx, "treeHover")()}}
				}, Children: []core.Node{core.Text{Content: label, MaxLines: 1}}})
		}
		if len(rows) == 0 {
			return core.Text{ContentFunc: tr.SettingsCMakeNoProfiles, Style: core.Style{Padding: core.Symmetric(6, 8)}}
		}
		return core.View{TestID: "settings.cmake.profiles", Role: core.RoleListbox, Style: core.Style{Gap: 2}, Children: rows}
	})
	field := func(id string, label, placeholder func() string, value func(workspace.CMakeProfile) string, update func(*workspace.CMakeProfile, string)) core.Node {
		return settingsLanguageRow(settingsLabel(cx, settingsLabelWithColon(cx, label)), core.Input{
			TestID: "settings.cmake." + id, LabelFunc: label, PlaceholderFunc: placeholder,
			Value: func() string {
				profile, ok := current()
				if !ok {
					return ""
				}
				return value(profile)
			},
			Disabled: func() bool { _, ok := current(); return !ok }, NoAutoCorrect: true,
			OnChange:  func(text string) { change(func(profile *workspace.CMakeProfile) { update(profile, text) }) },
			Style:     core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4, FontFamily: codeFont},
			StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
		})
	}
	argsField := func(id string, label, hint func() string, read func(workspace.CMakeProfile) []string, write func(*workspace.CMakeProfile, []string)) core.Node {
		text := core.NewSignal(cx, "")
		editing := core.NewSignal(cx, false)
		invalid := core.NewSignal(cx, false)
		argumentDrafts = append(argumentDrafts, text)
		argumentEditing = append(argumentEditing, editing)
		argumentInvalid = append(argumentInvalid, invalid)
		return core.View{Style: core.Style{Gap: 4}, Children: []core.Node{
			field(id, label, func() string { return "" }, func(profile workspace.CMakeProfile) string {
				if editing.Get() {
					return text.Get()
				}
				return formatRunArguments(read(profile))
			}, func(profile *workspace.CMakeProfile, value string) {
				text.Set(value)
				editing.Set(true)
				arguments, err := parseRunArguments(value)
				if err == nil {
					if invalid.Get() {
						invalid.Set(false)
						d.cmakeArgumentErrors.Update(func(count int) int { return max(0, count-1) })
					}
					write(profile, arguments)
				} else if !invalid.Get() {
					invalid.Set(true)
					d.cmakeArgumentErrors.Update(func(count int) int { return count + 1 })
				}
			}),
			core.Text{ContentFunc: hint, Style: core.Style{FontSize: labelSize, MaxWidth: core.Pt(520)}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
		}}
	}
	environment := core.Dynamic(func(cx *core.Scope) core.Node {
		profile, ok := current()
		if !ok {
			return core.View{}
		}
		keys := sortedCMakeEnvironmentKeys(profile.Env)
		rows := make([]core.Node, 0, len(keys)+1)
		for index, key := range keys {
			position, name := index, key
			nameText := core.NewSignal(cx, name)
			valueText := core.NewSignal(cx, profile.Env[name])
			nameFieldID := "settings.cmake.env." + strconv.Itoa(position) + ".name"
			valueFieldID := "settings.cmake.env." + strconv.Itoa(position) + ".value"
			removeID := "settings.cmake.env." + strconv.Itoa(position) + ".remove"
			draftKey := strconv.FormatBool(d.cmake.Get().ProjectScope) + "\x00" + strconv.Itoa(selected.Get()) + "\x00" + name
			commitName := func() {
				newName := strings.TrimSpace(nameText.Get())
				if !validCMakeEnvironmentName(newName) || newName == name {
					nameText.Set(name)
					return
				}
				currentProfile, ok := current()
				if !ok {
					return
				}
				if _, exists := currentProfile.Env[newName]; exists {
					nameText.Set(name)
					return
				}
				change(func(p *workspace.CMakeProfile) {
					delete(p.Env, name)
					p.Env[newName] = valueText.Get()
				})
			}
			commitValue := func() { d.flushCMakeEnvironmentDrafts() }
			rows = append(rows, core.View{TestID: "settings.cmake.env." + strconv.Itoa(position), Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{
				core.Input{TestID: nameFieldID, Label: tr.SettingsCMakeEnvironmentName(), Value: nameText.Get,
					NoAutoCorrect: true, Style: core.Style{Height: core.Pt(26), Padding: core.Symmetric(0, 6), BorderWidth: 1, CornerRadius: 4, FlexGrow: 1},
					StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
					OnChange:  func(value string) { nameText.Set(value) }, OnBlur: commitName, OnSubmit: func(string) { commitName() }},
				core.Input{TestID: valueFieldID, Label: tr.SettingsCMakeEnvironmentValue(), Value: func() string {
					if draft, exists := d.cmakeEnvironmentDrafts.Get()[draftKey]; exists {
						return draft.Value
					}
					return valueText.Get()
				},
					NoAutoCorrect: true, Style: core.Style{Height: core.Pt(26), Padding: core.Symmetric(0, 6), BorderWidth: 1, CornerRadius: 4, FlexGrow: 2},
					StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
					OnChange: func(value string) {
						valueText.Set(value)
						d.cmakeEnvironmentDrafts.Update(func(drafts map[string]cmakeEnvironmentDraft) map[string]cmakeEnvironmentDraft {
							if drafts == nil {
								drafts = make(map[string]cmakeEnvironmentDraft)
							}
							drafts[draftKey] = cmakeEnvironmentDraft{
								ProjectScope: d.cmake.Get().ProjectScope, ProfileIndex: selected.Get(), Name: name, Value: value,
							}
							return drafts
						})
					}, OnBlur: commitValue, OnSubmit: func(string) { commitValue() }},
				iconButton(cx, removeID, tr.RemoveConfiguration, icons.Minus, 20, func() {
					d.flushCMakeEnvironmentDrafts()
					change(func(p *workspace.CMakeProfile) { delete(p.Env, name) })
				}),
			}})
		}
		addEnvironment := iconButton(cx, "settings.cmake.env.add", tr.AddConfiguration, icons.Plus, 20, func() {
			d.flushCMakeEnvironmentDrafts()
			change(func(p *workspace.CMakeProfile) {
				name := "NAME"
				for index := 2; ; index++ {
					if _, exists := p.Env[name]; !exists {
						break
					}
					name = "NAME_" + strconv.Itoa(index)
				}
				p.Env[name] = ""
			})
		})
		rows = append(rows, addEnvironment)
		return core.View{Style: core.Style{Gap: 4}, Children: rows}
	})

	enableProfile := settingsCheckbox(cx, "settings.cmake.enabled", tr.SettingsCMakeEnableProfile,
		func() bool {
			profile, ok := current()
			return ok && !profile.Disabled
		},
		func(on bool) { change(func(p *workspace.CMakeProfile) { p.Disabled = !on }) })
	enableProfile.Disabled = func() bool { _, ok := current(); return !ok }
	toolchainPicker := core.Dynamic(func(cx *core.Scope) core.Node {
		tcs := d.toolchains.Get()
		values := []string{""}
		options := []func() string{tr.SettingsCMakeToolchainDefault}
		for _, tc := range tcs {
			name := strings.TrimSpace(tc.Name)
			if name != "" && !slices.Contains(values, name) {
				values = append(values, name)
				n := name
				options = append(options, func() string { return n })
			}
		}
		if prof, ok := current(); ok && prof.Toolchain != "" && !slices.Contains(values, prof.Toolchain) {
			values = append(values, prof.Toolchain)
			missing := prof.Toolchain
			options = append(options, func() string { return missing })
		}
		return settingsLanguageRow(settingsLabel(cx, settingsLabelWithColon(cx, tr.SettingsCMakeToolchain)),
			w.welcomeSelect(cx, welcomePicker{
				id: "settings.cmake.toolchain", label: tr.SettingsCMakeToolchain, minWidth: 190,
				disabled: func() bool { _, ok := current(); return !ok },
				options:  options,
				selected: func() int {
					prof, ok := current()
					if !ok {
						return 0
					}
					if idx := slices.Index(values, prof.Toolchain); idx >= 0 {
						return idx
					}
					return 0
				},
				choose: func(idx int) { change(func(p *workspace.CMakeProfile) { p.Toolchain = values[idx] }) },
			}))
	})
	usePresets := settingsCheckbox(cx, "settings.cmake.usePresets", tr.SettingsCMakeUsePresets,
		func() bool {
			draft := d.cmake.Get()
			if draft.ProjectScope {
				return !draft.ProjectIgnorePresets
			}
			return !draft.GlobalIgnorePresets
		},
		func(on bool) {
			d.cmake.Update(func(draft cmakeSettingsDraft) cmakeSettingsDraft {
				if draft.ProjectScope {
					if !draft.ProjectOverride {
						draft.Project = cloneCMakeProfiles(draft.Global)
						draft.ProjectIgnorePresets = draft.GlobalIgnorePresets
						draft.ProjectOverride = true
					}
					draft.ProjectIgnorePresets = !on
					if equalCMakeProfiles(draft.Project, draft.Global) && draft.ProjectIgnorePresets == draft.GlobalIgnorePresets {
						draft.ProjectOverride = false
					}
					return draft
				}
				draft.GlobalIgnorePresets = !on
				return draft
			})
		})

	showAdvancedCache := core.NewSignal(cx, false)
	cacheNameDraft := core.NewSignal(cx, "")
	cacheValueDraft := core.NewSignal(cx, "")
	validCacheVarName := func(raw string) bool {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return false
		}
		baseName, typeSuffix, hasType := strings.Cut(raw, ":")
		if baseName == "" {
			return false
		}
		for i, r := range baseName {
			isLetter := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '_'
			isDigit := r >= '0' && r <= '9'
			if i == 0 && !isLetter {
				return false
			}
			if !isLetter && !isDigit && r != '-' && r != '.' {
				return false
			}
		}
		if hasType {
			if typeSuffix == "" {
				return false
			}
			for _, r := range typeSuffix {
				if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '_') {
					return false
				}
			}
		}
		return true
	}
	parseCacheEntry := func(arg string) (name, typeSuffix, value string, ok bool) {
		if !strings.HasPrefix(arg, "-D") {
			return "", "", "", false
		}
		body := strings.TrimPrefix(arg, "-D")
		k, v, found := strings.Cut(body, "=")
		if !found || strings.TrimSpace(k) == "" {
			return "", "", "", false
		}
		baseName, typ, hasType := strings.Cut(k, ":")
		baseName = strings.TrimSpace(baseName)
		if baseName == "" {
			return "", "", "", false
		}
		if hasType {
			typ = strings.TrimSpace(typ)
		}
		return baseName, typ, v, true
	}
	setCacheVar := func(rawName, value string) {
		rawName = strings.TrimSpace(rawName)
		if !validCacheVarName(rawName) {
			return
		}
		baseName, explicitType, _ := strings.Cut(rawName, ":")
		change(func(p *workspace.CMakeProfile) {
			next := make([]string, 0, len(p.CMakeArgs)+1)
			replaced := false
			for _, arg := range p.CMakeArgs {
				if k, existingType, _, ok := parseCacheEntry(arg); ok && k == baseName {
					if !replaced {
						typ := explicitType
						if typ == "" {
							typ = existingType
						}
						key := baseName
						if typ != "" {
							key += ":" + typ
						}
						next = append(next, "-D"+key+"="+value)
						replaced = true
					}
					continue
				}
				next = append(next, arg)
			}
			if !replaced {
				key := baseName
				if explicitType != "" {
					key += ":" + explicitType
				}
				next = append(next, "-D"+key+"="+value)
			}
			p.CMakeArgs = next
		})
	}
	removeCacheVar := func(name string) {
		baseName, _, _ := strings.Cut(strings.TrimSpace(name), ":")
		change(func(p *workspace.CMakeProfile) {
			next := make([]string, 0, len(p.CMakeArgs))
			for _, arg := range p.CMakeArgs {
				if k, _, _, ok := parseCacheEntry(arg); ok && k == baseName {
					continue
				}
				next = append(next, arg)
			}
			p.CMakeArgs = next
		})
	}
	cacheAddBtn := iconButton(cx, "settings.cmake.cache.add", tr.AddConfiguration, icons.Plus, 26, func() {
		name := strings.TrimSpace(cacheNameDraft.Get())
		if !validCacheVarName(name) {
			return
		}
		setCacheVar(name, cacheValueDraft.Get())
		cacheNameDraft.Set("")
		cacheValueDraft.Set("")
	})
	cacheAddBtn.Disabled = func() bool {
		return !validCacheVarName(cacheNameDraft.Get())
	}
	cacheSection := core.View{
		TestID: "settings.cmake.cache",
		Style:  core.Style{Direction: core.Column, Gap: 6, AlignSelf: core.AlignStretch, MaxWidth: core.Pt(560)},
		Children: []core.Node{
			settingsCheckbox(cx, "settings.cmake.cache.showAdvanced", tr.SettingsCMakeCacheShowAdvanced,
				showAdvancedCache.Get, showAdvancedCache.Set),
			core.View{
				Style: row.Merge(core.Style{Gap: 6, AlignItems: core.AlignCenter}),
				Children: []core.Node{
					core.Input{
						TestID: "settings.cmake.cache.newName", LabelFunc: tr.SettingsCMakeCacheName, Placeholder: "CMAKE_CXX_STANDARD",
						Value: cacheNameDraft.Get, OnChange: cacheNameDraft.Set, NoAutoCorrect: true,
						Style:     core.Style{FlexGrow: 1, MinWidth: core.Pt(120), Height: core.Pt(26), Padding: core.Symmetric(0, 6), BorderWidth: 1, CornerRadius: 4, FontFamily: codeFont},
						StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
					},
					core.Input{
						TestID: "settings.cmake.cache.newValue", LabelFunc: tr.SettingsCMakeCacheValue, Placeholder: "20",
						Value: cacheValueDraft.Get, OnChange: cacheValueDraft.Set, NoAutoCorrect: true,
						Style:     core.Style{FlexGrow: 1, MinWidth: core.Pt(100), Height: core.Pt(26), Padding: core.Symmetric(0, 6), BorderWidth: 1, CornerRadius: 4, FontFamily: codeFont},
						StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
					},
					cacheAddBtn,
				},
			},
			core.Show{
				When: func() bool {
					raw := strings.TrimSpace(cacheNameDraft.Get())
					return raw != "" && !validCacheVarName(raw)
				},
				Then: func(cx *core.Scope) core.Node {
					return core.Text{
						TestID:      "settings.cmake.cache.nameError",
						Role:        core.RoleStatus,
						ContentFunc: tr.SettingsCMakeCacheInvalidName,
						Style:       core.Style{FontSize: labelSize},
						StyleFunc:   ui.Colored(role(cx, "danger")),
					}
				},
			},
			core.Dynamic(func(cx *core.Scope) core.Node {
				prof, ok := current()
				if !ok {
					return nil
				}
				type cacheRow struct{ name, displayName, value string }
				var entries []cacheRow
				for _, arg := range prof.CMakeArgs {
					if k, typ, v, matched := parseCacheEntry(arg); matched {
						if !showAdvancedCache.Get() && strings.HasPrefix(k, "_") {
							continue
						}
						display := k
						if typ != "" {
							display = k + ":" + typ
						}
						entries = append(entries, cacheRow{name: k, displayName: display, value: v})
					}
				}
				if len(entries) == 0 {
					return core.Text{
						TestID:      "settings.cmake.cache.empty",
						ContentFunc: tr.SettingsCMakeCacheEmpty,
						Style:       core.Style{FontSize: labelSize, Padding: core.Symmetric(4, 2)},
						StyleFunc:   ui.Colored(role(cx, "textMuted")),
					}
				}
				rows := make([]core.Node, 0, len(entries))
				for idx, entry := range entries {
					e := entry
					rows = append(rows, core.View{
						TestID: fmt.Sprintf("settings.cmake.cache.row.%d", idx),
						Style:  row.Merge(core.Style{Gap: 8, Padding: core.Symmetric(3, 6), Borders: core.Edges{Bottom: 1}, AlignItems: core.AlignCenter}),
						StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} },
						Children: []core.Node{
							core.Text{Content: e.displayName, Style: core.Style{FlexGrow: 1, FontFamily: codeFont, FontSize: labelSize}},
							core.Text{Content: e.value, Style: core.Style{FlexGrow: 1, FontFamily: codeFont, FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
							iconButton(cx, fmt.Sprintf("settings.cmake.cache.remove.%d", idx), tr.RemoveConfiguration, icons.Minus, 20, func() {
								removeCacheVar(e.name)
							}),
						},
					})
				}
				return core.View{
					TestID:    "settings.cmake.cache.table",
					Style:     core.Style{BorderWidth: 1, CornerRadius: 4, Overflow: core.Hidden},
					StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} },
					Children:  rows,
				}
			}),
		},
	}

	return settingsPageWithHeader(cmakeSettingsPage,
		settingsBreadcrumbWithActions(cx, scope, tr.SettingsBuildExecutionDeployment, tr.SettingsCMake),
		settingsSectionTitle(cx, tr.SettingsCMakeProfiles),
		core.View{Style: core.Style{Gap: 6}, Children: []core.Node{core.View{Style: row.Merge(core.Style{Gap: 4}), Children: []core.Node{add, remove, copyProfile, moveUp, moveDown}}, profileList}},
		settingsSectionTitle(cx, tr.SettingsCMakeProfileSettings),
		enableProfile,
		field("name", tr.SettingsCMakeName, func() string { return "" }, func(profile workspace.CMakeProfile) string { return profile.Name }, func(profile *workspace.CMakeProfile, value string) { profile.Name = value }),
		field("buildType", tr.SettingsCMakeBuildType, func() string { return "Debug, Release, RelWithDebInfo, MinSizeRel" }, func(profile workspace.CMakeProfile) string { return profile.BuildType }, func(profile *workspace.CMakeProfile, value string) { profile.BuildType = value }),
		toolchainPicker,
		field("generator", tr.SettingsCMakeGenerator, tr.SettingsCMakeDefault, func(profile workspace.CMakeProfile) string { return profile.Generator }, func(profile *workspace.CMakeProfile, value string) { profile.Generator = value }),
		argsField("cmakeArgs", tr.SettingsCMakeArguments, tr.SettingsCMakeArgumentsHint,
			func(profile workspace.CMakeProfile) []string { return profile.CMakeArgs }, func(profile *workspace.CMakeProfile, args []string) { profile.CMakeArgs = args }),
		field("buildDir", tr.SettingsCMakeBuildDirectory, func() string { return "cmake-build-debug" }, func(profile workspace.CMakeProfile) string { return profile.BuildDir }, func(profile *workspace.CMakeProfile, value string) { profile.BuildDir = value }),
		argsField("buildArgs", tr.SettingsCMakeBuildArguments, tr.SettingsCMakeBuildArgumentsHint,
			func(profile workspace.CMakeProfile) []string { return profile.BuildArgs }, func(profile *workspace.CMakeProfile, args []string) { profile.BuildArgs = args }),
		settingsSectionTitle(cx, tr.SettingsCMakeEnvironment), environment,
		settingsSectionTitle(cx, tr.SettingsCMakeCacheVariables), cacheSection,
		settingsSectionTitle(cx, tr.SettingsCMakePresets), usePresets,
	)
}

func cmakePageSearchTerms(tr locales.Messages) []string {
	en := locales.In("en")
	return []string{tr.SettingsCMake(), en.SettingsCMake(), tr.SettingsCMakeProfiles(), en.SettingsCMakeProfiles(),
		tr.SettingsCMakeGenerator(), en.SettingsCMakeGenerator(), tr.SettingsCMakeBuildType(), en.SettingsCMakeBuildType(),
		tr.SettingsCMakeArguments(), en.SettingsCMakeArguments(), tr.SettingsCMakeBuildDirectory(), en.SettingsCMakeBuildDirectory(),
		tr.SettingsCMakeEnvironment(), en.SettingsCMakeEnvironment(), "toolchain", "ninja", "cmake arguments"}
}

func sortedCMakeEnvironmentKeys(environment map[string]string) []string {
	keys := make([]string, 0, len(environment))
	for key := range environment {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func validCMakeEnvironmentName(name string) bool {
	return name != "" && !strings.ContainsAny(name, "=\x00\r\n")
}
