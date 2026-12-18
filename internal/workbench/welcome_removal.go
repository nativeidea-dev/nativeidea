package workbench

import (
	"path/filepath"
	"slices"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type recentRemovalDialog struct {
	path    string
	missing bool
	invoker *core.Ref
}

func (w *workbench) confirmRemoveRecent(path string, missing bool, invoker *core.Ref) {
	if w.confirming || w.closing.Get() || (!missing && w.openDialog.Get() != "") {
		return
	}
	w.confirming = true
	w.recentRemoval.Set(&recentRemovalDialog{path: path, missing: missing, invoker: invoker})
}

func (w *workbench) removeRecent(path string) {
	w.cx.Batch(func() {
		if err := w.recent.Update(func(paths []string) []string {
			return slices.DeleteFunc(slices.Clone(paths), func(other string) bool { return other == path })
		}); err != nil {
			w.storeSetting(err)
			return
		}
		w.moveRecentToGroup(path, "")
		if w.startupProject.Get() == path {
			w.storeSetting(w.startupProject.Set(""))
		}
	})
}

func (w *workbench) recentRemovalView(cx *core.Scope) core.Node {
	tr := locales.For(cx)
	var invoker *core.Ref
	finish := func(remove bool) {
		request := w.recentRemoval.Get()
		if request == nil {
			return
		}
		invoker = request.invoker
		w.recentRemoval.Set(nil)
		if remove {
			w.removeRecent(request.path)
		}
	}
	cancel := func() { finish(false) }
	confirm := func() { finish(true) }
	title := func() string {
		if request := w.recentRemoval.Get(); request != nil && request.missing {
			return tr.WelcomeProjectMissingTitle(filepath.Base(request.path))
		}
		return tr.WelcomeRemoveTitle()
	}
	message := func() string {
		request := w.recentRemoval.Get()
		if request == nil {
			return ""
		}
		if request.missing {
			return request.path
		}
		return tr.WelcomeRemovePrompt(filepath.Base(request.path))
	}
	confirmLabel := func() string {
		if request := w.recentRemoval.Get(); request != nil && request.missing {
			return tr.WelcomeRemoveUnavailable()
		}
		return tr.WelcomeRemove()
	}
	insets := core.All(24)
	mac := cx.Env().OS() == core.OSMacOS
	if mac {
		insets.Top = 40
	}
	cancelButton := recentRemovalButton(cx, "recent.remove.cancel", tr.Cancel, cancel, false)
	removeButton := recentRemovalButton(cx, "recent.remove.confirm", confirmLabel, confirm, true)
	buttons := []core.Node{removeButton, cancelButton}
	if mac {
		buttons[0], buttons[1] = buttons[1], buttons[0]
	}
	buttonBar := core.View{Style: row.Merge(core.Style{Gap: 12, Wrap: core.Wrap, JustifyContent: core.JustifyEnd,
		Padding: core.Edges{Top: 16, Left: 24, Right: 24, Bottom: 20}}), Children: buttons}
	mark := core.View{Style: center.Merge(core.Style{Width: core.Pt(32), Height: core.Pt(32), FlexShrink: core.NoShrink}), Children: []core.Node{
		core.View{Style: core.Style{Width: core.Pt(28), Height: core.Pt(28), CornerRadius: 14}, StyleFunc: ui.Filled(role(cx, "info")),
			Children: []core.Node{icons.View(icons.MessageQuestion, 28, role(cx, "accentText"))}},
	}}
	body := core.Scroll{Style: core.Style{FlexShrink: core.Shrink(1), MinHeight: core.Pt(0)}, Children: []core.Node{
		core.View{Style: row.Merge(core.Style{AlignItems: core.AlignStart, Gap: 16,
			Padding: core.Edges{Top: 20, Left: 20, Right: 24, Bottom: 4}}), Children: []core.Node{
			mark,
			core.View{Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Gap: 8, Padding: core.Edges{Top: 4}},
				Children: []core.Node{
					core.Text{ContentFunc: title, Role: core.RoleHeader, Selectable: core.SelectableOn,
						Style: core.Style{FontWeight: ui.Semibold, LineHeightEm: 1.4}},
					core.Text{ContentFunc: message, Selectable: core.SelectableOn, Style: core.Style{LineHeightEm: 1.5}},
				}},
		}},
	}}
	return base.Dialog{Animation: core.ModalNone, TestID: "recent.remove.dialog", LabelFunc: title, AccessibilityDescriptionFunc: message,
		Open: func() bool { return w.recentRemoval.Get() != nil },
		OnOpenChange: func(open bool, _ base.Reason) {
			if !open {
				cancel()
			}
		},
		OnConfirm: confirm,
		OnClose: func() {
			w.confirming = false
			if invoker != nil {
				invoker.Focus()
				invoker = nil
			}
		},
		NoCloseOnBackdropPress: true,
		BackdropStyle:          core.Style{Background: core.Transparent},
		BackdropTestID:         "recent.remove.backdrop",
		LayerStyle:             core.Style{Padding: insets},
		PopupStyle: core.Style{Width: core.Pt(460), MaxWidth: core.Pct(100), MaxHeight: core.Pct(100),
			BorderWidth: 1, CornerRadius: 10, FlexShrink: core.Shrink(1)},
		PopupStyleFunc: func() core.Style {
			p := cx.Palette()
			return w.interfaceStyle(bodySize).Merge(core.Style{Color: p.Colors["strong"], Background: p.Colors["dialog"],
				BorderColor: p.Colors["popupBorder"], Shadows: dialogShadows(p)})
		},
		Children: []core.Node{body, buttonBar},
	}
}

func recentRemovalButton(cx *core.Scope, id string, label func() string, action func(), primary bool) core.Node {
	return base.Button{TestID: id, LabelFunc: label, AutoFocus: primary, OnPress: func(core.PressEvent) { action() },
		Style: center.Merge(core.Style{MinWidth: core.Pt(72), MinHeight: core.Pt(28), MaxWidth: core.Pct(100),
			Padding: core.Symmetric(0, 16), CornerRadius: 4}),
		StyleFunc: func() core.Style {
			p := cx.Palette()
			style := core.Style{FocusVisible: &core.Style{OutlineWidth: 2, OutlineOffset: 1, OutlineColor: p.Focus}}
			if primary {
				return style.Merge(core.Style{Background: p.Accent, Color: p.AccentText,
					Hover: &core.Style{Background: p.AccentHover}, Active: &core.Style{Background: p.AccentPressed}})
			}
			surface := p.Surface
			if cx.Dark() {
				surface = p.Colors["dialog"]
			}
			return style.Merge(core.Style{
				Background: surface, Color: p.Colors["strong"], BorderWidth: 1, BorderColor: p.Colors["fieldBorder"],
				Padding: core.Symmetric(0, 15), Hover: &core.Style{Background: ui.Mix(surface, p.Colors["strong"], .06)},
			})
		},
		Children: []core.Node{core.Text{ContentFunc: label}},
	}
}
