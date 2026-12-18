package workbench

import (
	"fmt"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func gitPanelEmpty(cx *core.Scope, message func() string) core.Node {
	return core.View{Style: fill.Merge(center).Merge(core.Style{Padding: core.All(12)}), Children: []core.Node{
		core.Text{ContentFunc: message, StyleFunc: ui.Colored(role(cx, "textMuted"))},
	}}
}

func (w *workbench) gitConsoleView(cx *core.Scope, g *projectGit) core.Node {
	tr := locales.For(cx)
	var scroll core.Ref
	cx.Effect(func() {
		entries := g.console.Get()
		if len(entries) > 0 {
			cx.Post(func() { scroll.ScrollTo(core.Point{Y: 1_000_000}, false) })
		}
	})
	clear := iconButton(cx, "git-console.clear", tr.GitConsoleClear, icons.Delete, 24, func() { g.console.Set(nil) })
	return core.View{TestID: "git-console", Style: row.Merge(fill), Children: []core.Node{
		core.View{Style: core.Style{Width: core.Pt(27), AlignSelf: core.AlignStretch, AlignItems: core.AlignCenter}, Children: []core.Node{clear}},
		core.View{Style: core.Style{Width: core.Pt(1), AlignSelf: core.AlignStretch}, StyleFunc: ui.Filled(role(cx, "line"))},
		core.Scroll{Ref: &scroll, Style: fill.Merge(core.Style{AlignSelf: core.AlignStretch}), Children: []core.Node{
			core.View{Ref: &g.consoleRef, Role: core.RoleRegion, LabelFunc: tr.GitConsoleLabel,
				Focusable: func() bool { return true }, Style: core.Style{Padding: core.Symmetric(8, 10)},
				Children: []core.Node{core.Text{TestID: "git-console.output", ContentFunc: func() string {
					history := g.console.Get()
					if len(history) == 0 {
						return tr.GitConsoleEmpty()
					}
					var text strings.Builder
					for _, entry := range history {
						fmt.Fprintf(&text, "%s %s\n", entry.Time.Format("15:04:05"), entry.Command)
						if entry.Output != "" {
							text.WriteString(entry.Output)
							text.WriteByte('\n')
						}
					}
					return strings.TrimSuffix(text.String(), "\n")
				}, Selectable: core.SelectableOn, Style: core.Style{FontFamily: codeFont, FontSize: labelSize},
					StyleFunc: func() core.Style {
						if len(g.console.Get()) == 0 {
							return core.Style{Color: role(cx, "textMuted")()}
						}
						return core.Style{Color: role(cx, "text")()}
					}}},
			},
		}},
	}}
}
