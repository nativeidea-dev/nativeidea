package workbench

import (
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) openSettingsWindow(d *settingsDialog) *core.Window {
	parent := desktop.CurrentWindow(w.cx)
	if parent == nil {
		return nil
	}
	width, height := core.Points(980), core.Points(720)
	screen := w.cx.Env().Display().VisibleFrame.Size
	if screen.Width > 0 && screen.Height > 0 {
		width, height = min(width, screen.Width), min(height, screen.Height)
	}
	header := w.metrics().header
	lastHeader := header
	return desktop.OpenWindow(w.cx, desktop.WindowOptions{
		Title: locales.Settings(w.cx), Parent: parent, Width: width, Height: height,
		TitleBar: desktop.TitleBarHidden, TitleBarHeight: header,
		Constraints: desktop.WindowConstraints{MinWidth: min(900, width), MinHeight: min(700, height)},
	}, func(cx *core.Scope) core.Node {
		win := desktop.CurrentWindow(cx)
		close := func() {
			if !d.busy.Get() {
				win.Close()
			}
		}
		win.OnClosing(cx, func(event *core.WindowClosing) {
			if d.busy.Get() {
				event.Cancel()
			}
		})
		cx.Cleanup(func() { w.settingsClosed(d) })
		cx.OnBackPress(func() bool { close(); return true })
		cx.OnKeyWith("mod+w", core.KeyOptions{When: core.KeyAlways}, close)
		cx.OnKeyWith("mod+,", core.KeyOptions{When: core.KeyAlways}, func() {})
		cx.OnKeyWith("ctrl+alt+s", core.KeyOptions{When: core.KeyAlways}, func() {})
		cx.Effect(func() { desktop.SetTitle(cx, locales.Settings(cx)) })
		cx.SetTheme(w.cx.Theme())
		icons.ProvideFileIconTheme(cx, w.fileIconTheme)
		cx.SetSubtreeAppearance(core.AppearanceSystem)
		cx.Effect(func() { previewSettingsAppearance(cx, d.appearance.Get(), w.mergedUIThemes(d.uiThemes.Get()), d.uiThemePlugins.Get()) })
		contrast := core.NewMemo(cx, func() bool { return d.appearance.Get().contrastScrollbars })
		cx.Effect(func() { applyScrollbarContrast(cx, contrast.Get(), true) })
		cx.Effect(func() {
			if next := w.metrics().header; next != lastHeader {
				lastHeader = next
				desktop.SetTitleBar(cx, desktop.TitleBarHidden, next)
			}
		})
		return core.View{TestID: "settings.window", Style: fill, StyleFunc: func() core.Style {
			p := cx.Palette()
			return settingsFontStyle(d.appearance.Get()).Merge(core.Style{Background: p.Colors["dialog"], Color: p.Text}).Merge(w.zoomStyle(cx))
		}, Children: []core.Node{
			w.titlebar(cx, core.Text{Role: core.RoleHeader, ContentFunc: func() string { return locales.Settings(cx) },
				Style:     core.Style{Margin: core.Edges{Left: 6}, FontWeight: ui.Semibold},
				StyleFunc: ui.Colored(role(cx, "strong"))}),
			w.settingsForm(cx, d, close),
		}}
	})
}

func (w *workbench) focusSettingsWindow(d *settingsDialog) {
	if d == nil || d.window == nil || d.window.Closed() {
		return
	}
	if w.pane.GetUntracked() != "editor" {
		if focused := core.FocusedRef(w.cx); focused != nil {
			focused.Blur()
		}
	}
	d.window.Focus()
	// Invoking menus (such as base.Menu) close after OnSelect and restore focus to
	// their trigger on the parent window. On macOS, a focus-triggered tooltip on the
	// parent window opens a child overlay panel whose orderFront: pulls the parent
	// window above Settings. Clear non-editor parent focus and re-raise Settings
	// after the invoking menu has settled.
	w.cx.Post(func() {
		if w.settings != d || d.window == nil || d.window.Closed() {
			return
		}
		if w.pane.GetUntracked() != "editor" {
			if focused := core.FocusedRef(w.cx); focused != nil {
				focused.Blur()
			}
		}
		d.window.Focus()
	})
}

func (w *workbench) settingsClosed(d *settingsDialog) {
	if d == nil || w.settings != d {
		return
	}
	w.settings = nil
	w.settingsWindowOpen.Set(false)
	if w.plugins != nil {
		w.plugins.trimIconCache()
	}
	w.cx.Post(func() {
		if w.settings != nil {
			return
		}
		if d.refocusEditor {
			w.focusActiveEditor()
		} else if d.invoker != nil {
			d.invoker.Focus()
		}
	})
}

func settingsSearch(cx *core.Scope, ref *core.Ref, query *core.Signal[string], onClear func()) core.Node {
	tr := locales.For(cx)
	return core.View{Style: core.Style{Margin: core.Edges{Top: 7, Left: 5, Right: 5, Bottom: 6}, JustifyContent: core.JustifyCenter}, Children: []core.Node{
		core.Input{TestID: "settings.search", Ref: ref, AutoFocus: true, Role: core.RoleSearchField,
			LabelFunc: tr.SearchSettings, Value: query.Get, OnChange: func(value string) {
				query.Set(value)
				if value == "" && onClear != nil {
					onClear()
				}
			}, NoAutoCorrect: true,
			Style: core.Style{Height: core.Pt(28), Padding: core.Edges{Left: 24, Right: 24}, BorderWidth: 1, CornerRadius: 4},
			StyleFunc: func() core.Style {
				p := cx.Palette()
				return core.Style{Background: p.Colors["field"], BorderColor: p.Colors["fieldBorder"], Color: p.Colors["strong"]}
			}},
		core.View{Style: core.Style{Position: core.Absolute, Left: core.Pt(8), PointerEvents: core.PointerEventsNone},
			Children: []core.Node{icons.View(icons.Search, 14, role(cx, "textMuted"))}},
		core.Show{When: func() bool { return query.Get() != "" }, Then: func(cx *core.Scope) core.Node {
			button := iconButton(cx, "settings.search.clear", tr.SettingsClearSearch, icons.Close, 22, func() {
				query.Set("")
				if onClear != nil {
					onClear()
				}
				ref.Focus()
			})
			button.Style = button.Style.Merge(core.Style{Position: core.Absolute, Right: core.Pt(2)})
			button.Children = []core.Node{icons.View(icons.Close, 12, role(cx, "textMuted"))}
			return button
		}},
	}}
}
