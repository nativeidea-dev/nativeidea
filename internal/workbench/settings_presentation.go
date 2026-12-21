package workbench

import (
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/locales"
)

const presentationSettingsPage = "appearance.presentationAssistant"

type presentationPreferences struct {
	Enabled, Alternate    bool
	Size, Seconds, Anchor int
}

var defaultPresentationPreferences = presentationPreferences{Size: 1, Seconds: 4, Anchor: 4}

type presentedAction struct {
	title, shortcut, alternate string
}

func (w *workbench) presentationSettingsView(cx *core.Scope, draft *core.Signal[presentationPreferences]) core.Node {
	tr := locales.For(cx)
	enabled := welcomeCheckbox(cx, "settings.presentation.enabled", tr.SettingsPresentationShow,
		func() bool { return draft.Get().Enabled }, func(value bool) {
			draft.Update(func(p presentationPreferences) presentationPreferences { p.Enabled = value; return p })
		})
	picker := func(id string, label func() string, options []func() string, field func(*presentationPreferences) *int) core.Node {
		return labeledField(140, label, w.welcomeSelect(cx, welcomePicker{
			id: "settings.presentation." + id, label: label, options: options, minWidth: 180,
			selected: func() int {
				p := draft.Get()
				return min(len(options)-1, max(0, *field(&p)))
			}, choose: func(index int) {
				draft.Update(func(p presentationPreferences) presentationPreferences { *field(&p) = index; return p })
			},
		}))
	}
	return settingsPage(cx, "settings.presentation", []func() string{tr.AppearanceAndBehavior, tr.Appearance, tr.SettingsPresentation},
		settingsCheckboxHint(cx, enabled, tr.SettingsPresentationShowHint),
		picker("size", tr.SettingsPresentationSize, []func() string{tr.SettingsPresentationSmall, tr.SettingsPresentationMedium, tr.SettingsPresentationLarge},
			func(p *presentationPreferences) *int { return &p.Size }),
		labeledField(140, tr.SettingsPresentationDuration, settingsInteger(cx, "settings.presentation.seconds", tr.SettingsPresentationDuration, 1, 60,
			func() int { return draft.Get().Seconds }, func(seconds int) {
				draft.Update(func(p presentationPreferences) presentationPreferences { p.Seconds = seconds; return p })
			}, nil), core.Text{ContentFunc: tr.SettingsSeconds}),
		picker("position", tr.SettingsPresentationPosition, []func() string{tr.SettingsAnchorTopLeft, tr.SettingsNavigationTop, tr.SettingsAnchorTopRight,
			tr.SettingsAnchorBottomLeft, tr.SettingsAnchorBottom, tr.SettingsAnchorBottomRight}, func(p *presentationPreferences) *int { return &p.Anchor }),
		settingsCheckboxHint(cx,
			welcomeCheckbox(cx, "settings.presentation.alternate", tr.SettingsPresentationAlternate,
				func() bool { return draft.Get().Alternate }, func(value bool) {
					draft.Update(func(p presentationPreferences) presentationPreferences { p.Alternate = value; return p })
				}),
			tr.SettingsPresentationAlternateHint),
	)
}

func (w *workbench) presentAction(a workbenchAction, tr locales.Messages) {
	prefs := w.presentationPreferences.Get()
	if !prefs.Enabled {
		return
	}
	if w.stopPresentation != nil {
		w.stopPresentation()
	}
	item := presentedAction{title: a.label(tr)}
	if key := w.primaryShortcut(a); key != "" {
		item.shortcut = w.cx.KeyLabel(key)
	}
	if prefs.Alternate && a.shortcut != "" {
		apple := w.cx.Env().OS() == core.OSMacOS
		os, platform := core.OSMacOS, tr.KeymapMacOS()
		if apple {
			os, platform = core.OSWindows, tr.KeymapWindowsLinux()
		}
		key := a.shortcut
		if a.id == gotoLineID {
			key = "mod+l"
			if apple {
				key = "mod+g"
			}
		}
		item.alternate = core.KeyLabel(key, os, !apple, w.cx.Env().Language()) + " (" + platform + ")"
	}
	w.presentationAction.Set(&item)
	w.stopPresentation = w.cx.AfterFunc(time.Duration(min(60, max(1, prefs.Seconds)))*time.Second, func() {
		w.stopPresentation = nil
		w.presentationAction.Set(nil)
	})
}

func (w *workbench) presentationView(cx *core.Scope) core.Node {
	return core.Show{When: func() bool { return w.presentationPreferences.Get().Enabled && w.presentationAction.Get() != nil },
		Then: func(cx *core.Scope) core.Node {
			placement := func() core.Style {
				anchor := min(5, max(0, w.presentationPreferences.Get().Anchor))
				align := []core.Align{core.AlignStart, core.AlignCenter, core.AlignEnd}[anchor%3]
				style := core.Style{AlignItems: align}
				if anchor < 3 {
					style.Top = core.Pt(56)
				} else {
					style.Bottom = core.Pt(48)
				}
				return style
			}
			font := func(shortcut bool) core.Style {
				size := min(2, max(0, w.presentationPreferences.Get().Size))
				if shortcut {
					return core.Style{FontSize: []core.Points{13, 18, 26}[size], Color: role(cx, "textMuted")()}
				}
				return core.Style{FontSize: []core.Points{15, 22, 32}[size], FontWeight: ui.Semibold}
			}
			text := func(field func(*presentedAction) string, shortcut bool) core.Node {
				content := func() string {
					if action := w.presentationAction.Get(); action != nil {
						return field(action)
					}
					return ""
				}
				return core.Show{When: func() bool { return content() != "" }, Then: func(*core.Scope) core.Node {
					return core.Text{ContentFunc: content, MaxLines: 1, Style: core.Style{MinWidth: core.Pt(0), FlexShrink: core.Shrink(1)},
						StyleFunc: func() core.Style { return font(shortcut) }}
				}}
			}
			return core.View{Style: core.Style{Position: core.Absolute, Left: core.Pt(24), Right: core.Pt(24), ZIndex: 9,
				PointerEvents: core.PointerEventsNone}, StyleFunc: placement, Children: []core.Node{
				core.View{TestID: "presentation-assistant", Role: core.RoleStatus, Style: row.Merge(core.Style{
					Gap: 12, RowGap: 4, Wrap: core.Wrap, Padding: core.Symmetric(9, 12), MaxWidth: core.Pct(100)}),
					StyleFunc: func() core.Style { return welcomeMenuSurface(cx) },
					Children: []core.Node{
						text(func(p *presentedAction) string { return p.title }, false),
						text(func(p *presentedAction) string { return p.shortcut }, true),
						text(func(p *presentedAction) string { return p.alternate }, true),
					}},
			}}
		}}
}

func (w *workbench) clearPresentation() {
	if w.stopPresentation != nil {
		w.stopPresentation()
		w.stopPresentation = nil
	}
	w.presentationAction.Set(nil)
}
