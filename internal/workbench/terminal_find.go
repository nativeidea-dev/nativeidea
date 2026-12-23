package workbench

import (
	"strconv"

	"github.com/nsgo-dev/nsgo/base/terminal"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) terminalFindBar(cx *core.Scope, tab *terminalTab, query *core.Signal[string],
	opts *core.Signal[terminal.SearchOptions], searchErr *core.Signal[string], field *core.Ref,
	frame *core.Signal[core.Size], close func()) core.Node {
	tr := locales.For(cx)
	move := func(previous bool) {
		if searchErr.Get() != "" {
			return
		}
		if session := tab.terminal.Get(); session != nil {
			if previous {
				session.SearchPrevious()
			} else {
				session.SearchNext()
			}
		}
	}
	toggleOpt := func(change func(*terminal.SearchOptions)) {
		opts.Update(func(o terminal.SearchOptions) terminal.SearchOptions {
			change(&o)
			return o
		})
		field.Focus()
	}
	focused := core.NewSignal(cx, false)
	composing := core.NewSignal(cx, false)
	cx.Effect(func() {
		if focused.Get() {
			keys := core.KeyOptions{When: core.KeyAlways}
			cx.OnKeyWith("escape", keys, func() {
				if !composing.Get() {
					close()
				}
			})
			cx.OnKeyWith("alt+c", keys, func() { toggleOpt(func(o *terminal.SearchOptions) { o.CaseSensitive = !o.CaseSensitive }) })
			cx.OnKeyWith("alt+w", keys, func() { toggleOpt(func(o *terminal.SearchOptions) { o.WholeWord = !o.WholeWord }) })
			cx.OnKeyWith("alt+x", keys, func() { toggleOpt(func(o *terminal.SearchOptions) { o.Regex = !o.Regex }) })
			for _, key := range []string{"f3", "mod+g"} {
				cx.OnKeyWith(key, keys, func() { move(false) })
				cx.OnKeyWith("shift+"+key, keys, func() { move(true) })
			}
		}
	})
	optButton := func(id string, label func() string, icon glyph, fieldOf func(*terminal.SearchOptions) *bool) core.Node {
		return runToggle(cx, id, label, icon, func() bool {
			o := opts.Get()
			return *fieldOf(&o)
		}, func() {
			toggleOpt(func(o *terminal.SearchOptions) {
				v := fieldOf(o)
				*v = !*v
			})
		})
	}
	prev := terminalHeaderButton(cx, "terminal.find.previous", tr.FindPreviousOccurrence, icons.Up, 22, 16, func() { move(true) })
	next := terminalHeaderButton(cx, "terminal.find.next", tr.FindNextOccurrence, icons.Down, 22, 16, func() { move(false) })
	prev.Disabled = func() bool { return searchErr.Get() != "" || tab.search.Get().Total == 0 }
	next.Disabled = prev.Disabled
	searchField := core.View{
		Style: row.Merge(core.Style{
			Width: core.Pt(272), MaxWidth: core.Pct(100), Height: core.Pt(26),
			Padding: core.Edges{Left: 6, Right: 2}, Gap: 2, BorderWidth: 1, CornerRadius: 4,
		}),
		StyleFunc: func() core.Style {
			border := cx.Palette().Colors["fieldBorder"]
			if searchErr.Get() != "" {
				border = role(cx, "danger")()
			}
			return core.Style{Background: cx.Palette().Colors["field"], BorderColor: border}
		},
		Children: []core.Node{
			core.Input{TestID: "terminal.find.query", Ref: field, LabelFunc: tr.TerminalFind, PlaceholderFunc: tr.TerminalFind,
				Value: query.Get, OnChange: query.Set, NoAutoCorrect: true,
				OnCompositionChange: func(e core.Composition) { composing.Set(e.Composing) },
				OnBlur:              func() { composing.Set(false) },
				OnSubmit: func(string) {
					if !composing.Get() {
						move(core.KeyHeld(cx, "shift"))
					}
				},
				Style: fill.Merge(core.Style{Height: core.Pt(24), Padding: core.Symmetric(0, 4)}),
				StyleFunc: func() core.Style {
					return w.textStyle(bodySize).Merge(core.Style{Color: cx.Palette().Text, PlaceholderColor: role(cx, "faint")()})
				}},
			optButton("terminal.find.case", tr.MatchCase, icons.MatchCase, func(o *terminal.SearchOptions) *bool { return &o.CaseSensitive }),
			optButton("terminal.find.words", tr.WholeWords, icons.WholeWord, func(o *terminal.SearchOptions) *bool { return &o.WholeWord }),
			optButton("terminal.find.regex", tr.RegularExpression, icons.Regex, func(o *terminal.SearchOptions) *bool { return &o.Regex }),
		},
	}
	return core.View{TestID: "terminal.find", OnFocusIn: func() { focused.Set(true) }, OnFocusOut: func() { focused.Set(false) },
		Style: row.Merge(core.Style{Padding: core.Symmetric(4, 8), Gap: 4, Wrap: core.Wrap,
			JustifyContent: core.JustifyEnd, FlexShrink: core.NoShrink, Borders: core.Edges{Bottom: 1}}), StyleFunc: func() core.Style {
			style := core.Style{Background: role(cx, "raised")(), BorderColor: role(cx, "line")()}
			if size := frame.Get(); size.Width >= 500 && size.Height >= 160 {
				style.Position, style.Top, style.Right, style.ZIndex = core.Absolute, core.Pt(0), core.Pt(0), 1
				style.Borders = core.Edges{Bottom: 1, Left: 1}
			}
			return style
		}, Children: []core.Node{
			searchField,
			core.Text{TestID: "terminal.find.count", ContentFunc: func() string {
				if err := searchErr.Get(); err != "" {
					return err
				}
				result := tab.search.Get()
				if query.Get() == "" || result.Text != query.Get() {
					return ""
				}
				if result.Searching {
					return tr.Searching()
				}
				if result.Total == 0 {
					return tr.NoTextMatches()
				}
				current := 0
				if result.Selected > 0 {
					current = result.Total - result.Selected + 1
				}
				return tr.TerminalMatchCount(strconv.Itoa(current), strconv.Itoa(result.Total))
			}, Style: core.Style{MinWidth: core.Pt(52), TextAlign: core.TextAlignCenter}, StyleFunc: func() core.Style {
				if searchErr.Get() != "" {
					return core.Style{Color: role(cx, "danger")()}
				}
				return core.Style{Color: role(cx, "textMuted")()}
			}},
			prev, next, terminalHeaderButton(cx, "terminal.find.close", tr.Close, icons.Close, 22, 14, close),
		}}
}
