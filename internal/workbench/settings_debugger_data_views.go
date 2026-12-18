package workbench

import (
	"maps"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/locales"
)

type debuggerDataViewPreferences struct {
	SortValues              bool
	LiveWatches             bool
	InlineValues            bool
	ValueTooltip            bool
	ValueTooltipOnSelection bool
	ValueTooltipDelay       int
}

type debuggerDataViewSettings struct {
	Global   debuggerDataViewPreferences
	Projects map[string]editorGeneralOverrides
}

type debuggerDataViewSettingsDraft struct {
	Global       debuggerDataViewPreferences
	Project      editorGeneralOverrides
	ProjectScope bool
}

func defaultDebuggerDataViewPreferences() debuggerDataViewPreferences {
	return debuggerDataViewPreferences{
		InlineValues: true, ValueTooltip: true, ValueTooltipOnSelection: true, ValueTooltipDelay: 700,
	}
}

func defaultDebuggerDataViewSettings() debuggerDataViewSettings {
	return debuggerDataViewSettings{Global: defaultDebuggerDataViewPreferences(), Projects: map[string]editorGeneralOverrides{}}
}

func normalizeDebuggerDataViewPreferences(p debuggerDataViewPreferences) debuggerDataViewPreferences {
	if p.ValueTooltipDelay < 0 || p.ValueTooltipDelay > 10_000 {
		p.ValueTooltipDelay = 700
	}
	return p
}

func cloneDebuggerDataViewSettings(settings debuggerDataViewSettings) debuggerDataViewSettings {
	settings.Global = normalizeDebuggerDataViewPreferences(settings.Global)
	settings.Projects = maps.Clone(settings.Projects)
	if settings.Projects == nil {
		settings.Projects = make(map[string]editorGeneralOverrides)
	}
	for root, overrides := range settings.Projects {
		settings.Projects[root] = maps.Clone(overrides)
	}
	return settings
}

func (w *workbench) debuggerDataViewSettingsDraft(root string) debuggerDataViewSettingsDraft {
	settings := cloneDebuggerDataViewSettings(w.debuggerDataViews.Get())
	return debuggerDataViewSettingsDraft{Global: settings.Global, Project: settings.Projects[root], ProjectScope: root != ""}
}

func (d debuggerDataViewSettingsDraft) preferences() debuggerDataViewPreferences {
	if d.ProjectScope {
		return normalizeDebuggerDataViewPreferences(applyEditorOverrides(d.Project, d.Global))
	}
	return normalizeDebuggerDataViewPreferences(d.Global)
}

func (d debuggerDataViewSettingsDraft) dirty(saved debuggerDataViewSettingsDraft) bool {
	return d.Global != saved.Global || !d.Project.equal(saved.Project)
}

func debuggerDataViewSettingsDraftEqual(a, b debuggerDataViewSettingsDraft) bool {
	return a.ProjectScope == b.ProjectScope && !a.dirty(b)
}

func setDebuggerDataViewValue[T comparable](draft *core.Signal[debuggerDataViewSettingsDraft], key string,
	field func(*debuggerDataViewPreferences) *T, value T) {
	draft.Update(func(d debuggerDataViewSettingsDraft) debuggerDataViewSettingsDraft {
		if d.ProjectScope {
			d.Project = updateEditorOverride(d.Project, key, *field(&d.Global), value)
		} else {
			*field(&d.Global) = value
		}
		return d
	})
}

func (w *workbench) effectiveDebuggerDataViewPreferences(root string) debuggerDataViewPreferences {
	settings := w.debuggerDataViews.Get()
	if p, ok := settings.Projects[root]; root != "" && ok {
		return normalizeDebuggerDataViewPreferences(applyEditorOverrides(p, settings.Global))
	}
	return normalizeDebuggerDataViewPreferences(settings.Global)
}

func (w *workbench) currentDebuggerDataViewPreferences() debuggerDataViewPreferences {
	root := ""
	if tree := w.project.Get(); tree != nil {
		root = tree.root.Path
	}
	return w.effectiveDebuggerDataViewPreferences(root)
}

func (w *workbench) applyDebuggerDataViewSettings(d *settingsDialog) error {
	next, saved := d.debuggerDataViews.Get(), d.savedDebuggerDataViews
	next.Global = normalizeDebuggerDataViewPreferences(next.Global)
	if !next.dirty(saved) {
		return nil
	}
	settings := cloneDebuggerDataViewSettings(w.debuggerDataViews.Get())
	if next.Global != saved.Global {
		settings.Global = next.Global
	}
	if d.projectRoot != "" && !next.Project.equal(saved.Project) {
		if len(next.Project) == 0 {
			delete(settings.Projects, d.projectRoot)
		} else {
			settings.Projects[d.projectRoot] = maps.Clone(next.Project)
		}
	}
	if err := w.debuggerDataViews.Set(settings); err != nil {
		return err
	}
	d.savedDebuggerDataViews = w.debuggerDataViewSettingsDraft(d.projectRoot)
	d.savedDebuggerDataViews.ProjectScope = next.ProjectScope
	d.debuggerDataViews.Set(d.savedDebuggerDataViews)
	return nil
}

func (w *workbench) debuggerDataViewsSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	read := func() debuggerDataViewPreferences { return d.debuggerDataViews.Get().preferences() }
	check := func(id, key string, label func() string, field func(*debuggerDataViewPreferences) *bool) core.Node {
		return settingsCheckbox(cx, "settings.debugger.dataViews."+id, label,
			func() bool { p := read(); return *field(&p) },
			func(value bool) { setDebuggerDataViewValue(d.debuggerDataViews, key, field, value) })
	}
	toggle := func(control core.Node, description func() string) core.View {
		children := []core.Node{control}
		if description != nil {
			children = append(children, core.Text{ContentFunc: description,
				Style: core.Style{Margin: core.Edges{Top: 4, Left: 24}, Padding: core.Edges{Bottom: 2}, LineHeightEm: 1.4},
				StyleFunc: func() core.Style {
					return core.Style{FontSize: settingsSmallFontSize(cx), Color: role(cx, "textMuted")()}
				}})
		}
		return core.View{Style: core.Style{MinHeight: core.Pt(26), Padding: core.Symmetric(2, 6),
			Margin: core.Edges{Left: -6, Right: -6}, AlignSelf: core.AlignStretch}, Children: children}
	}
	var scope core.Node
	if d.projectRoot != "" {
		scope = settingsScopeButtonsWithPadding(cx, "settings.debugger.dataViews", func() bool { return d.debuggerDataViews.Get().ProjectScope }, func(project bool) {
			d.debuggerDataViews.Update(func(draft debuggerDataViewSettingsDraft) debuggerDataViewSettingsDraft {
				draft.ProjectScope = project
				return draft
			})
		}, 6)
	}
	width := core.NewSignal[core.Points](cx, 600)
	hover := core.View{TestID: "settings.debugger.dataViews.hoverRow", Style: core.Style{AlignSelf: core.AlignStretch}, Children: []core.Node{
		core.Dynamic(func(cx *core.Scope) core.Node {
			narrow := width.Get() <= 540
			style := row.Merge(core.Style{Gap: 16, AlignItems: core.AlignStart})
			left := core.Style{Width: core.Pt(320), MinWidth: core.Pt(0), Padding: core.Edges{Top: 6}}
			right := row.Merge(core.Style{Gap: 8, MinWidth: core.Pt(0), FlexShrink: core.Shrink(1)})
			if narrow {
				style.Direction = core.Column
				style.Gap = 8
				left.Width, left.Padding.Top = core.Pct(100), 0
				right.Margin.Left = 18
			}
			return core.View{Style: style, Children: []core.Node{
				core.View{Style: left, Children: []core.Node{toggle(
					check("valueTooltip", "ValueTooltip", tr.SettingsDebuggerValueTooltip, func(p *debuggerDataViewPreferences) *bool { return &p.ValueTooltip }),
					tr.SettingsDebuggerValueTooltipHint)}},
				core.View{Style: right, Children: []core.Node{
					core.Text{ContentFunc: func() string { return tr.SettingsDebuggerValueTooltipDelay() + ":" },
						Style: core.Style{MinWidth: core.Pt(0), FlexShrink: core.Shrink(1)}},
					settingsInteger(cx, "settings.debugger.dataViews.delay", tr.SettingsDebuggerValueTooltipDelay, 0, 10_000,
						func() int { return read().ValueTooltipDelay }, func(value int) {
							setDebuggerDataViewValue(d.debuggerDataViews, "ValueTooltipDelay", func(p *debuggerDataViewPreferences) *int { return &p.ValueTooltipDelay }, value)
						},
						func() bool { return !read().ValueTooltip }),
				}},
			}}
		}),
	}}
	title := settingsSectionTitle(cx, tr.EditorSettings)
	title.Style.Height, title.Style.Margin.Top, title.Style.Margin.Bottom = core.Pt(22), 22, 6
	return core.View{TestID: debuggerDataViewsSettingsPage, Style: fill,
		OnLayout: func(bounds core.Bounds) { width.Set(bounds.Size.Width) }, Children: []core.Node{
			settingsBreadcrumbWithActionsResponsive(cx, scope, tr.SettingsBuildExecutionDeployment, tr.SettingsDebugger, tr.SettingsDataViews),
			core.Scroll{TestID: debuggerDataViewsSettingsPage + ".scroll", Style: fill, Children: []core.Node{
				core.View{Style: core.Style{Padding: core.Edges{Top: 4, Left: 38, Right: 20, Bottom: 20}, LineHeightEm: 1.4}, Children: []core.Node{
					toggle(check("sortValues", "SortValues", tr.SettingsDebuggerSortValues, func(p *debuggerDataViewPreferences) *bool { return &p.SortValues }), nil),
					toggle(check("liveWatches", "LiveWatches", tr.SettingsDebuggerLiveWatches, func(p *debuggerDataViewPreferences) *bool { return &p.LiveWatches }), tr.SettingsDebuggerLiveWatchesHint),
					title,
					toggle(check("inlineValues", "InlineValues", tr.SettingsDebuggerInlineValues, func(p *debuggerDataViewPreferences) *bool { return &p.InlineValues }), tr.SettingsDebuggerInlineValuesHint),
					hover,
					toggle(check("selection", "ValueTooltipOnSelection", tr.SettingsDebuggerSelectionValues, func(p *debuggerDataViewPreferences) *bool { return &p.ValueTooltipOnSelection }), nil),
				}},
			}},
		}}
}

func debuggerDataViewsSearchTerms(tr locales.Messages) []string {
	en := locales.In("en")
	return []string{tr.SettingsDataViews(), en.SettingsDataViews(), tr.SettingsDebuggerSortValues(), en.SettingsDebuggerSortValues(),
		tr.SettingsDebuggerLiveWatches(), en.SettingsDebuggerLiveWatches(), tr.SettingsDebuggerInlineValues(), en.SettingsDebuggerInlineValues(),
		tr.SettingsDebuggerValueTooltip(), en.SettingsDebuggerValueTooltip(), tr.SettingsDebuggerValueTooltipDelay(), en.SettingsDebuggerValueTooltipDelay(),
		tr.SettingsDebuggerSelectionValues(), en.SettingsDebuggerSelectionValues(), "variables", "inline", "tooltip"}
}
