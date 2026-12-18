package workbench

import (
	"encoding/json"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/locales"
)

const editorTabsSettingsPage = "editor.general.editorTabs"

const (
	tabsTop = iota
	tabsBottom
	tabsLeft
	tabsRight
	tabsHidden
)

const (
	closeOnRight = iota
	closeOnLeft
	closeHidden
)

const (
	activateLeft = iota
	activateRight
	activateRecent
)

type editorTabPreferences struct {
	Placement, ClosePosition, Limit, ActivateOnClose     int
	HideIcon, HideExtension, HideDirectory, HideFullPath bool
	MarkModified, OpenAtEnd, Preview, SortAlphabetically bool
	MultipleRows, Squeeze, PinnedRow, CloseUnmodified    bool
}

func persistedEditorTabPreferences(cx *core.Scope) *core.Persisted[editorTabPreferences] {
	defaults := editorTabPreferences{Limit: editorTabLimit, Preview: true}
	return core.NewPersisted(cx, "previewTabs", defaults, core.PersistOptions{
		Version: 1,
		Migrate: func(_ int, data json.RawMessage) (json.RawMessage, error) {
			prefs := defaults
			if err := json.Unmarshal(data, &prefs.Preview); err != nil {
				return nil, err
			}
			return json.Marshal(prefs)
		},
	})
}

func (w *workbench) editorTabsSettingsView(cx *core.Scope, draft *core.Signal[editorTabPreferences]) core.Node {
	tr := locales.For(cx)
	change := func(fn func(*editorTabPreferences)) {
		draft.Update(func(p editorTabPreferences) editorTabPreferences {
			fn(&p)
			return p
		})
	}
	check := func(id string, label func() string, field func(*editorTabPreferences) *bool, inverted bool) core.Node {
		return settingsCheckbox(cx, "settings.editorTabs."+id, label, func() bool {
			p := draft.Get()
			return *field(&p) != inverted
		}, func(v bool) { change(func(p *editorTabPreferences) { *field(p) = v != inverted }) })
	}
	picker := func(id string, label func() string, options []func() string, field func(*editorTabPreferences) *int) core.Node {
		displayed := settingsLabel(cx, settingsLabelWithColon(cx, label))
		displayed.Style = core.Style{Width: core.Pt(134), FlexShrink: core.NoShrink, WhiteSpace: core.WhiteSpaceNoWrap}
		return core.View{Style: row.Merge(core.Style{Gap: 8, Wrap: core.Wrap}), Children: []core.Node{
			displayed,
			w.welcomeSelect(cx, welcomePicker{
				id: "settings.editorTabs." + id, label: label, minWidth: 180, options: options,
				selected: func() int {
					p := draft.Get()
					return min(len(options)-1, max(0, *field(&p)))
				},
				choose: func(index int) { change(func(p *editorTabPreferences) { *field(p) = index }) },
			}),
		}}
	}
	radio := func(id string, label func() string, checked, disabled func() bool, selectOption func()) core.Node {
		return settingsRadio(cx, "settings.editorTabs."+id, label, checked, disabled, selectOption)
	}
	radioGroup := func(label func() string, children ...core.Node) core.Node {
		return core.View{Style: core.Style{Gap: 4, MaxWidth: core.Pct(100)}, Children: []core.Node{
			settingsLabel(cx, settingsLabelWithColon(cx, label)),
			base.RadioGroup{Label: label(), Style: core.Style{Gap: 4, Padding: core.Edges{Left: 20}}, Children: children},
		}}
	}
	choice := func(id string, label func() string, field func(*editorTabPreferences) *bool, value bool, disabled func() bool) core.Node {
		return radio(id, label, func() bool {
			p := draft.Get()
			return *field(&p) == value
		}, disabled, func() { change(func(p *editorTabPreferences) { *field(p) = value }) })
	}
	rowsDisabled := func() bool { return draft.Get().Placement >= tabsLeft }
	overflowDisabled := func() bool { return rowsDisabled() || draft.Get().MultipleRows }
	multiple := func(p *editorTabPreferences) *bool { return &p.MultipleRows }
	squeeze := func(p *editorTabPreferences) *bool { return &p.Squeeze }
	closeUnmodified := func(p *editorTabPreferences) *bool { return &p.CloseUnmodified }
	activate := func(id string, label func() string, value int) core.Node {
		return radio(id, label, func() bool { return draft.Get().ActivateOnClose == value }, nil,
			func() { change(func(p *editorTabPreferences) { p.ActivateOnClose = value }) })
	}
	title := settingsSectionTitle(cx, tr.Appearance)
	title.Style.Margin.Top = 1
	return settingsPage(cx, "settings.editorTabs", []func() string{tr.EditorSettings, tr.GeneralSettings, tr.EditorTabs},
		title,
		picker("placement", tr.SettingsTabPlacement, []func() string{tr.SettingsNavigationTop, tr.SettingsAnchorBottom,
			tr.SettingsAnchorLeft, tr.SettingsAnchorRight, tr.SettingsTabNone}, func(p *editorTabPreferences) *int { return &p.Placement }),
		radioGroup(tr.SettingsTabRows,
			choice("oneRow", tr.SettingsTabOneRow, multiple, false, rowsDisabled),
			base.RadioGroup{Label: tr.SettingsTabOverflow(), Style: core.Style{Gap: 4, Padding: core.Edges{Left: 20}}, Children: []core.Node{
				choice("scrollTabs", tr.SettingsTabScroll, squeeze, false, overflowDisabled),
				choice("squeeze", tr.SettingsTabSqueeze, squeeze, true, overflowDisabled),
			}},
			choice("multipleRows", tr.SettingsTabMultipleRows, multiple, true, rowsDisabled)),
		check("pinnedRow", tr.SettingsTabPinnedRow, func(p *editorTabPreferences) *bool { return &p.PinnedRow }, false),
		check("fileIcon", tr.SettingsTabFileIcon, func(p *editorTabPreferences) *bool { return &p.HideIcon }, true),
		check("extension", tr.SettingsTabExtension, func(p *editorTabPreferences) *bool { return &p.HideExtension }, true),
		check("uniquePath", tr.SettingsTabUniquePath, func(p *editorTabPreferences) *bool { return &p.HideDirectory }, true),
		check("modified", tr.SettingsTabModified, func(p *editorTabPreferences) *bool { return &p.MarkModified }, false),
		check("fullPath", tr.SettingsTabFullPath, func(p *editorTabPreferences) *bool { return &p.HideFullPath }, true),
		picker("closePosition", tr.SettingsTabClosePosition, []func() string{tr.SettingsAnchorRight, tr.SettingsAnchorLeft,
			tr.SettingsTabNone}, func(p *editorTabPreferences) *int { return &p.ClosePosition }),
		settingsSectionTitle(cx, tr.SettingsTabOrder),
		check("sort", tr.SettingsTabSort, func(p *editorTabPreferences) *bool { return &p.SortAlphabetically }, false),
		check("openAtEnd", tr.SettingsTabOpenAtEnd, func(p *editorTabPreferences) *bool { return &p.OpenAtEnd }, false),
		settingsSectionTitle(cx, tr.SettingsTabOpening),
		check("preview", tr.SettingsTabPreview, func(p *editorTabPreferences) *bool { return &p.Preview }, false),
		settingsSectionTitle(cx, tr.SettingsTabClosing),
		labeledField(130, settingsLabelWithColon(cx, tr.SettingsTabLimit), settingsInteger(cx, "settings.editorTabs.limit", tr.SettingsTabLimit, 1, 100,
			func() int { return draft.Get().limit() }, func(value int) {
				change(func(p *editorTabPreferences) { p.Limit = value })
			}, nil)),
		radioGroup(tr.SettingsTabLimitPolicy,
			choice("closeUnmodified", tr.SettingsTabCloseUnmodified, closeUnmodified, true, nil),
			choice("closeLRU", tr.SettingsTabCloseLRU, closeUnmodified, false, nil)),
		radioGroup(tr.SettingsTabActivate,
			activate("activateLeft", tr.SettingsTabActivateLeft, activateLeft),
			activate("activateRight", tr.SettingsTabActivateRight, activateRight),
			activate("activateRecent", tr.SettingsTabActivateRecent, activateRecent)),
	)
}

func (p editorTabPreferences) limit() int {
	if p.Limit == 0 {
		return editorTabLimit
	}
	return min(100, max(1, p.Limit))
}

func (w *workbench) tabPlacement() int {
	return min(tabsHidden, max(tabsTop, w.editorTabPreferences.Get().Placement))
}

func (w *workbench) previewTabsEnabled() bool { return w.editorTabPreferences.Get().Preview }

func (w *workbench) setEditorTabPreferences(next editorTabPreferences) error {
	previous := w.editorTabPreferences.Get()
	if err := w.editorTabPreferences.Set(next); err != nil {
		return err
	}
	for _, group := range w.editorLayout.Get().groups() {
		if previous.Preview && !next.Preview {
			for _, tab := range group.tabs.Get() {
				w.keepTab(tab)
			}
		}
		if !previous.SortAlphabetically && next.SortAlphabetically {
			group.tabs.Set(w.orderEditorTabs(group.tabs.Get()))
		}
		if next.limit() < previous.limit() {
			w.enforceTabLimit(group)
		}
	}
	return nil
}
