package workbench

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	runSettingsPage           = "build.run"
	minimumTerminationTimeout = 0
	maximumTerminationTimeout = 600_000
	defaultTerminationTimeout = 3_000
)

type runPreferences struct {
	ConfirmRerun               bool
	ConfirmTerminate           bool
	ShowOnStart                bool
	PinTabs                    bool
	TerminationTimeout         int
	ServicesConfigTypes        []string
	ServicesHideNewConfigs     bool
	ServicesAlwaysSelectActive bool
}

type runSettings struct {
	Global   runPreferences
	Projects map[string]editorGeneralOverrides
}

type runSettingsDraft struct {
	Global       runPreferences
	Project      editorGeneralOverrides
	ProjectScope bool
}

func defaultServicesConfigTypes() []string {
	return []string{"spring-boot", "docker-compose", "docker-image", "docker-dockerfile", "tomcat"}
}

func normalizeServicesConfigTypes(types []string) []string {
	if types == nil {
		return defaultServicesConfigTypes()
	}
	out := make([]string, 0, len(types))
	for _, raw := range types {
		id := strings.TrimSpace(raw)
		if id == "" || slices.Contains(out, id) {
			continue
		}
		opt, ok := runConfigTypeOption(id)
		if !ok || opt.debugOnly {
			continue
		}
		out = append(out, id)
	}
	return out
}

func cloneRunPreferences(preferences runPreferences) runPreferences {
	preferences.ServicesConfigTypes = slices.Clone(preferences.ServicesConfigTypes)
	return preferences
}

func runPreferencesEqual(a, b runPreferences) bool {
	return a.ConfirmRerun == b.ConfirmRerun &&
		a.ConfirmTerminate == b.ConfirmTerminate &&
		a.ShowOnStart == b.ShowOnStart &&
		a.PinTabs == b.PinTabs &&
		a.TerminationTimeout == b.TerminationTimeout &&
		slices.Equal(a.ServicesConfigTypes, b.ServicesConfigTypes) &&
		a.ServicesHideNewConfigs == b.ServicesHideNewConfigs &&
		a.ServicesAlwaysSelectActive == b.ServicesAlwaysSelectActive
}

func isZeroRunPreferences(p runPreferences) bool {
	return !p.ConfirmRerun && !p.ConfirmTerminate && !p.ShowOnStart && !p.PinTabs && p.TerminationTimeout == 0 && p.ServicesConfigTypes == nil && !p.ServicesHideNewConfigs && !p.ServicesAlwaysSelectActive
}

func defaultRunPreferences() runPreferences {
	return runPreferences{
		ConfirmRerun:        true,
		ConfirmTerminate:    true,
		ShowOnStart:         true,
		TerminationTimeout:  defaultTerminationTimeout,
		ServicesConfigTypes: defaultServicesConfigTypes(),
	}
}

func normalizeRunPreferences(preferences runPreferences) runPreferences {
	defaults := defaultRunPreferences()
	if isZeroRunPreferences(preferences) {
		return defaults
	}
	if preferences.TerminationTimeout < minimumTerminationTimeout || preferences.TerminationTimeout > maximumTerminationTimeout {
		preferences.TerminationTimeout = defaults.TerminationTimeout
	}
	preferences.ServicesConfigTypes = normalizeServicesConfigTypes(preferences.ServicesConfigTypes)
	return preferences
}

func defaultRunSettings() runSettings {
	return runSettings{Global: defaultRunPreferences(), Projects: map[string]editorGeneralOverrides{}}
}

func cloneRunSettings(settings runSettings) runSettings {
	settings.Global = cloneRunPreferences(normalizeRunPreferences(settings.Global))
	settings.Projects = maps.Clone(settings.Projects)
	if settings.Projects == nil {
		settings.Projects = make(map[string]editorGeneralOverrides)
	}
	for root, overrides := range settings.Projects {
		settings.Projects[root] = maps.Clone(overrides)
	}
	return settings
}

func (w *workbench) runSettingsDraft(root string) runSettingsDraft {
	settings := cloneRunSettings(w.runPreferences.Get())
	return runSettingsDraft{Global: settings.Global, Project: settings.Projects[root], ProjectScope: root != ""}
}

func (d runSettingsDraft) preferences() runPreferences {
	if d.ProjectScope {
		return normalizeRunPreferences(applyEditorOverrides(d.Project, cloneRunPreferences(d.Global)))
	}
	return normalizeRunPreferences(cloneRunPreferences(d.Global))
}

func (d runSettingsDraft) dirty(saved runSettingsDraft) bool {
	return !runPreferencesEqual(d.Global, saved.Global) || !d.Project.equal(saved.Project)
}

func runSettingsDraftEqual(a, b runSettingsDraft) bool {
	return a.ProjectScope == b.ProjectScope && !a.dirty(b)
}

func setRunValue[T comparable](draft *core.Signal[runSettingsDraft], key string, field func(*runPreferences) *T, value T) {
	draft.Update(func(d runSettingsDraft) runSettingsDraft {
		if d.ProjectScope {
			preferences := d.preferences()
			if *field(&preferences) == value {
				return d
			}
			d.Project = updateEditorOverride(d.Project, key, *field(&d.Global), value)
			return d
		}
		*field(&d.Global) = value
		return d
	})
}

func (w *workbench) effectiveRunPreferences(root string) runPreferences {
	settings := cloneRunSettings(w.runPreferences.Get())
	if overrides, ok := settings.Projects[root]; root != "" && ok {
		return normalizeRunPreferences(applyEditorOverrides(overrides, cloneRunPreferences(settings.Global)))
	}
	return settings.Global
}

func runConfigEffectiveTypeID(config goRunConfig) string {
	if config.TypeID != "" {
		return config.TypeID
	}
	switch config.Task.Kind {
	case workspace.GoRun:
		return "go"
	case workspace.GoTest:
		return "go-test"
	default:
		return ""
	}
}

func (w *workbench) servicesConfigTypes(tree *projectTree) []string {
	root := ""
	if tree != nil && tree.root != nil {
		root = tree.root.Path
	}
	return w.effectiveRunPreferences(root).ServicesConfigTypes
}

func (w *workbench) servicesShowNewConfigs(tree *projectTree) bool {
	root := ""
	if tree != nil && tree.root != nil {
		root = tree.root.Path
	}
	return !w.effectiveRunPreferences(root).ServicesHideNewConfigs
}

func (w *workbench) setServicesShowNewConfigs(tree *projectTree, show bool, applyGlobally bool) {
	hide := !show
	settings := cloneRunSettings(w.runPreferences.Get())
	root := ""
	if tree != nil && tree.root != nil {
		root = tree.root.Path
	}
	if applyGlobally || root == "" {
		settings.Global.ServicesHideNewConfigs = hide
		if root != "" {
			if overrides := settings.Projects[root]; overrides != nil {
				delete(overrides, "ServicesHideNewConfigs")
				if len(overrides) == 0 {
					delete(settings.Projects, root)
				} else {
					settings.Projects[root] = overrides
				}
			}
		}
	} else {
		overrides := maps.Clone(settings.Projects[root])
		if overrides == nil {
			overrides = make(editorGeneralOverrides)
		}
		if hide == settings.Global.ServicesHideNewConfigs {
			delete(overrides, "ServicesHideNewConfigs")
		} else {
			raw, _ := json.Marshal(hide)
			overrides["ServicesHideNewConfigs"] = raw
		}
		if len(overrides) == 0 {
			delete(settings.Projects, root)
		} else {
			settings.Projects[root] = overrides
		}
	}
	w.storeSetting(w.runPreferences.Set(settings))
	if tree != nil && tree.services != nil {
		tree.services.showNewConfigs.Set(show)
	}
}

func (w *workbench) servicesAlwaysSelectActive(tree *projectTree) bool {
	root := ""
	if tree != nil && tree.root != nil {
		root = tree.root.Path
	}
	return w.effectiveRunPreferences(root).ServicesAlwaysSelectActive
}

func (w *workbench) setServicesAlwaysSelectActive(tree *projectTree, always bool) {
	settings := cloneRunSettings(w.runPreferences.Get())
	root := ""
	if tree != nil && tree.root != nil {
		root = tree.root.Path
	}
	if root != "" {
		overrides := maps.Clone(settings.Projects[root])
		if overrides == nil {
			overrides = make(editorGeneralOverrides)
		}
		if always == settings.Global.ServicesAlwaysSelectActive {
			delete(overrides, "ServicesAlwaysSelectActive")
		} else {
			raw, _ := json.Marshal(always)
			overrides["ServicesAlwaysSelectActive"] = raw
		}
		if len(overrides) == 0 {
			delete(settings.Projects, root)
		} else {
			settings.Projects[root] = overrides
		}
	} else {
		settings.Global.ServicesAlwaysSelectActive = always
	}
	w.storeSetting(w.runPreferences.Set(settings))
	if tree != nil && tree.services != nil {
		tree.services.alwaysSelectActive.Set(always)
		if always {
			w.locateActiveServiceNoFocus(tree)
		}
	}
}

func (w *workbench) isManagedInServices(tree *projectTree, config goRunConfig) bool {
	if tree == nil || tree.root == nil || tree.services == nil || isBuildOnlyRunConfig(config) {
		return false
	}
	typeID := runConfigEffectiveTypeID(config)
	if typeID == "" {
		return false
	}
	return slices.Contains(w.servicesConfigTypes(tree), typeID)
}

func (w *workbench) setServicesConfigTypes(tree *projectTree, types []string) {
	normalized := normalizeServicesConfigTypes(types)
	settings := cloneRunSettings(w.runPreferences.Get())
	root := ""
	if tree != nil && tree.root != nil {
		root = tree.root.Path
	}
	if root != "" {
		overrides := maps.Clone(settings.Projects[root])
		if overrides == nil {
			overrides = make(editorGeneralOverrides)
		}
		if slices.Equal(normalized, settings.Global.ServicesConfigTypes) {
			delete(overrides, "ServicesConfigTypes")
		} else {
			raw, _ := json.Marshal(normalized)
			overrides["ServicesConfigTypes"] = raw
		}
		if len(overrides) == 0 {
			delete(settings.Projects, root)
		} else {
			settings.Projects[root] = overrides
		}
	} else {
		settings.Global.ServicesConfigTypes = normalized
	}
	w.storeSetting(w.runPreferences.Set(settings))
	if tree != nil && tree.services != nil {
		tree.services.bumpRevision()
	}
}

func (w *workbench) toggleServicesConfigType(tree *projectTree, typeID string) bool {
	typeID = strings.TrimSpace(typeID)
	if typeID == "" {
		return false
	}
	current := slices.Clone(w.servicesConfigTypes(tree))
	if idx := slices.Index(current, typeID); idx >= 0 {
		current = slices.Delete(current, idx, idx+1)
		w.setServicesConfigTypes(tree, current)
		return false
	}
	current = append(current, typeID)
	w.setServicesConfigTypes(tree, current)
	return true
}

func (w *workbench) applyRunSettings(d *settingsDialog) error {
	next, saved := d.run.Get(), d.savedRun
	next.Global = normalizeRunPreferences(next.Global)
	if !next.dirty(saved) {
		return nil
	}
	settings := cloneRunSettings(w.runPreferences.Get())
	if !runPreferencesEqual(next.Global, saved.Global) {
		settings.Global = cloneRunPreferences(next.Global)
	}
	if d.projectRoot != "" && !next.Project.equal(saved.Project) {
		if len(next.Project) == 0 {
			delete(settings.Projects, d.projectRoot)
		} else {
			settings.Projects[d.projectRoot] = maps.Clone(next.Project)
		}
	}
	if err := w.runPreferences.Set(settings); err != nil {
		return err
	}
	d.savedRun = w.runSettingsDraft(d.projectRoot)
	d.savedRun.ProjectScope = next.ProjectScope
	d.run.Set(d.savedRun)
	return nil
}

func (w *workbench) runSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	read := func() runPreferences { return d.run.Get().preferences() }
	check := func(id, key string, label func() string, field func(*runPreferences) *bool) core.Node {
		return settingsCheckbox(cx, "settings.run."+id, label, func() bool {
			preferences := read()
			return *field(&preferences)
		}, func(value bool) { setRunValue(d.run, key, field, value) })
	}
	var scope core.Node
	if d.projectRoot != "" {
		scope = settingsScopeButtons(cx, "settings.run", func() bool { return d.run.Get().ProjectScope }, func(project bool) {
			d.run.Update(func(draft runSettingsDraft) runSettingsDraft { draft.ProjectScope = project; return draft })
		})
	}
	timeout := core.View{Style: core.Style{Gap: 4}, Children: []core.Node{
		core.View{Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{
			settingsLabel(cx, settingsLabelWithColon(cx, tr.SettingsRunTerminationTimeout)),
			settingsInteger(cx, "settings.run.terminationTimeout", tr.SettingsRunTerminationTimeout,
				minimumTerminationTimeout, maximumTerminationTimeout,
				func() int { return read().TerminationTimeout }, func(value int) {
					setRunValue(d.run, "TerminationTimeout", func(p *runPreferences) *int { return &p.TerminationTimeout }, value)
				}, nil),
			core.Text{Content: "ms", Style: core.Style{FontSize: labelSize, Color: core.ColorTextMuted}},
		}},
		core.Text{ContentFunc: tr.SettingsRunTerminationTimeoutHint, Style: core.Style{FontSize: labelSize, MaxWidth: core.Pt(520), Color: core.ColorTextMuted}},
	}}
	setServicesTypes := func(next []string) {
		normalized := normalizeServicesConfigTypes(next)
		d.run.Update(func(draft runSettingsDraft) runSettingsDraft {
			if draft.ProjectScope {
				cur := draft.preferences().ServicesConfigTypes
				if slices.Equal(cur, normalized) {
					return draft
				}
				overrides := maps.Clone(draft.Project)
				if overrides == nil {
					overrides = make(editorGeneralOverrides)
				}
				if slices.Equal(normalized, draft.Global.ServicesConfigTypes) {
					delete(overrides, "ServicesConfigTypes")
				} else {
					raw, _ := json.Marshal(normalized)
					overrides["ServicesConfigTypes"] = raw
				}
				draft.Project = overrides
				return draft
			}
			draft.Global.ServicesConfigTypes = normalized
			return draft
		})
	}
	quickTypes := []string{"spring-boot", "docker-compose", "docker-image", "docker-dockerfile", "tomcat", "go", "node", "python"}
	serviceTypeChecks := make([]core.Node, 0, len(quickTypes))
	for _, tid := range quickTypes {
		typeID := tid
		label := func() string { return runConfigTypeLabel(tr, typeID) }
		serviceTypeChecks = append(serviceTypeChecks, settingsCheckbox(cx, "settings.run.servicesType."+typeID, label, func() bool {
			return slices.Contains(read().ServicesConfigTypes, typeID)
		}, func(on bool) {
			cur := slices.Clone(read().ServicesConfigTypes)
			idx := slices.Index(cur, typeID)
			if on && idx < 0 {
				cur = append(cur, typeID)
			} else if !on && idx >= 0 {
				cur = slices.Delete(cur, idx, idx+1)
			}
			setServicesTypes(cur)
		}))
	}
	servicesTypesSection := core.View{
		TestID: "settings.run.servicesTypes",
		Style:  core.Style{Gap: 6, Margin: core.Edges{Top: 6}},
		Children: []core.Node{
			settingsLabel(cx, tr.SettingsRunServicesTypes),
			core.Text{ContentFunc: tr.SettingsRunServicesTypesHint, Style: core.Style{FontSize: labelSize, MaxWidth: core.Pt(520), Color: core.ColorTextMuted}},
			core.View{Style: row.Merge(core.Style{Wrap: core.Wrap, Gap: 10}), Children: serviceTypeChecks},
		},
	}
	return settingsPageWithHeader(runSettingsPage,
		settingsBreadcrumbWithActions(cx, scope, tr.SettingsBuildExecutionDeployment, tr.SettingsRunDebug),
		check("confirmRerun", "ConfirmRerun", tr.SettingsRunConfirmRerun, func(p *runPreferences) *bool { return &p.ConfirmRerun }),
		check("confirmTerminate", "ConfirmTerminate", tr.SettingsRunConfirmTerminate, func(p *runPreferences) *bool { return &p.ConfirmTerminate }),
		check("showOnStart", "ShowOnStart", tr.SettingsRunShowOnStart, func(p *runPreferences) *bool { return &p.ShowOnStart }),
		settingsCheckboxHint(cx, check("pinTabs", "PinTabs", tr.SettingsRunPinTabs, func(p *runPreferences) *bool { return &p.PinTabs }), tr.SettingsRunPinTabsHint),
		timeout,
		servicesTypesSection)
}

func runSettingsSearchTerms(tr locales.Messages) []string {
	en := locales.In("en")
	return []string{
		tr.SettingsRunDebug(), en.SettingsRunDebug(), tr.SettingsRunConfirmRerun(), en.SettingsRunConfirmRerun(),
		tr.SettingsRunConfirmTerminate(), en.SettingsRunConfirmTerminate(), tr.SettingsRunShowOnStart(), en.SettingsRunShowOnStart(),
		tr.SettingsRunPinTabs(), en.SettingsRunPinTabs(), tr.SettingsRunPinTabsHint(), en.SettingsRunPinTabsHint(),
		tr.SettingsRunTerminationTimeout(), en.SettingsRunTerminationTimeout(), tr.SettingsRunTerminationTimeoutHint(), en.SettingsRunTerminationTimeoutHint(),
		tr.SettingsRunServicesTypes(), en.SettingsRunServicesTypes(), tr.SettingsRunServicesTypesHint(), en.SettingsRunServicesTypesHint(),
		"run configuration", "rerun", "terminate", "process", "launch", "termination", "termination timeout", "process termination timeout", "services",
	}
}
