package workbench

import (
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func centeredDialog(cx *core.Scope, width core.Points) base.Dialog {
	insets := core.All(24)
	if cx.Env().OS() == core.OSMacOS {
		insets.Top = 40
	}
	return base.Dialog{Animation: core.ModalNone, NoCloseOnBackdropPress: true,
		BackdropStyle: core.Style{Background: core.Transparent}, LayerStyle: core.Style{Padding: insets},
		PopupStyle: core.Style{Width: core.Pt(width), MaxWidth: core.Pct(100), MaxHeight: core.Pct(100), FlexShrink: core.Shrink(1),
			BorderWidth: 1, CornerRadius: 10},
		PopupStyleFunc: func() core.Style {
			p := cx.Palette()
			return core.Style{Background: p.Colors["dialog"], Color: p.Colors["strong"],
				BorderColor: p.Colors["popupBorder"], Shadows: dialogShadows(p)}
		}}
}

func centeredDialogTitle(cx *core.Scope, title func() string, close func(), disabled func() bool) core.Node {
	label := core.Text{Role: core.RoleHeader, ContentFunc: title, MaxLines: 1,
		Style: fill.Merge(core.Style{FontWeight: ui.Semibold})}
	closeButton := iconButton(cx, "", locales.For(cx).Close, icons.Close, 24, close)
	closeButton.Disabled = disabled
	if cx.Env().OS() != core.OSMacOS {
		return core.View{Style: row.Merge(core.Style{Height: core.Pt(32), Padding: core.Edges{Left: 14, Right: 6}, FlexShrink: core.NoShrink}),
			Children: []core.Node{label, closeButton}}
	}
	light := center.Merge(core.Style{Width: core.Pt(12), Height: core.Pt(12), CornerRadius: 6, BorderWidth: .5, FlexShrink: core.NoShrink})
	inactive := func() core.Style {
		return core.Style{Background: role(cx, "fieldBorder")(), BorderColor: role(cx, "popupBorder")()}
	}
	closeButton.NoFocus = true
	closeButton.Style = light
	closeButton.StyleFunc = func() core.Style {
		if disabled != nil && disabled() {
			return inactive()
		}
		return core.Style{Background: core.RGB(0xff5f57), BorderColor: core.RGB(0xe0443e), Color: core.Transparent,
			Hover: &core.Style{Color: core.RGB(0x710d0d)}}
	}
	closeButton.Children = []core.Node{icons.View(icons.Close, 10, ui.Inherited)}
	return core.View{Style: row.Merge(core.Style{Height: core.Pt(28), Gap: 12, Padding: core.Edges{Left: 8, Right: 12}, FlexShrink: core.NoShrink}),
		Children: []core.Node{
			core.View{Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{closeButton,
				core.View{Style: light, StyleFunc: inactive}, core.View{Style: light, StyleFunc: inactive}}},
			label,
		}}
}
