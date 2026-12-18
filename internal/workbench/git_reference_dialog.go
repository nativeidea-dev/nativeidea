package workbench

import (
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
)

func gitReferenceDialogStyle(cx *core.Scope, width core.Points) core.Style {
	p := cx.Palette()
	window := cx.Env().Window()
	return core.Style{
		Width:        core.Pt(max(0, min(width, window.Width-28))),
		MaxHeight:    core.Pt(max(0, window.Height-35)),
		CornerRadius: 10,
		Padding:      core.Edges{Top: 8, Left: 16, Right: 16, Bottom: 12},
		Background:   p.Colors["raised"],
		BorderColor:  p.Colors["popupBorder"],
		Shadows:      dialogShadows(p),
	}
}

func gitRepositoryFormRow(cx *core.Scope) func(label string, content core.Node) core.Node {
	narrow := func() bool { return cx.Env().Window().Width <= 430 }
	return func(label string, content core.Node) core.Node {
		return core.View{Style: core.Style{Gap: 8, FlexShrink: core.NoShrink}, StyleFunc: func() core.Style {
			if narrow() {
				return core.Style{Gap: 3}
			}
			return core.Style{Direction: core.Row}
		}, Children: []core.Node{
			core.Text{Content: label, StyleFunc: func() core.Style {
				if narrow() {
					return core.Style{}
				}
				return core.Style{Width: core.Pt(110), Padding: core.Edges{Top: 5}}
			}},
			content,
		}}
	}
}

func gitIntegrationRow(id string, command ...core.Node) core.Node {
	return core.View{TestID: id, Style: core.Style{Direction: core.Row, AlignItems: core.AlignStart, Gap: 8, MinWidth: core.Pt(0)}, Children: command}
}

func gitCommandStyle() core.Style {
	return core.Style{FontFamily: codeFont, FontSize: bodySize, FlexShrink: core.NoShrink, Padding: core.Edges{Top: 5}}
}

func gitChipStyle() core.Style {
	return core.Style{FontFamily: codeFont, FontSize: bodySize, FlexShrink: core.NoShrink, Padding: core.Symmetric(3, 6), CornerRadius: 4}
}

func gitIntegrationFlags(cx *core.Scope, id, label string, flags []string) core.Node {
	if len(flags) == 0 {
		return nil
	}
	var chips []core.Node
	for _, flag := range flags {
		chips = append(chips, core.Text{Content: flag, Style: gitChipStyle(),
			StyleFunc: ui.Filled(role(cx, "inactiveRow"))})
	}
	return core.View{TestID: id, Role: core.RoleGroup, Label: label, Style: row.Merge(core.Style{Gap: 5, Wrap: core.Wrap}), Children: chips}
}

func gitIntegrationButtons(id string, options core.Node, buttons ...core.Node) core.Node {
	return core.View{TestID: id, Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{options, core.View{Style: fill}, gitDialogButtons(buttons...)}}
}
