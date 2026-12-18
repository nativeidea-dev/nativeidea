package workbench

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nativeidea-dev/nativeidea/internal/icons"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type searchHistory struct {
	Queries, Replacements []string
}

func (w *workbench) rememberSearch(query string, replacement *string) {
	project := w.project.Get()
	if project == nil || strings.TrimSpace(query) == "" {
		return
	}
	add := func(list []string, value string) []string {
		if strings.TrimSpace(value) == "" {
			return list
		}
		next := []string{value}
		for _, item := range list {
			if item != value && len(next) < 20 {
				next = append(next, item)
			}
		}
		return next
	}
	items := maps.Clone(w.findHistory.Get())
	history := items[project.root.Path]
	history.Queries = add(history.Queries, query)
	if replacement != nil {
		history.Replacements = add(history.Replacements, *replacement)
	}
	items[project.root.Path] = history
	w.storeSetting(w.findHistory.Set(items))
}

func (w *workbench) rememberEditorSearch(b *buffer, replace bool) {
	var replacement *string
	if replace {
		value := b.find.text.Get()
		replacement = &value
	}
	q := b.find.query.Get()
	w.lastFindQuery = q
	w.rememberSearch(q.Text, replacement)
}

func (w *workbench) searchHistoryItems(replacement bool, choose func(string)) []desktop.MenuItem {
	project := w.project.Get()
	if project == nil {
		return nil
	}
	history := w.findHistory.Get()[project.root.Path]
	items := history.Queries
	if replacement {
		items = history.Replacements
	}
	menu := make([]desktop.MenuItem, 0, len(items))
	for _, item := range items {
		menu = append(menu, desktop.MenuItem{Label: strings.ReplaceAll(item, "\n", " ↵ "), OnSelect: func() { choose(item) }})
	}
	return menu
}

func searchContextItems(tr locales.Messages, selected workspace.SearchContext, choose func(workspace.SearchContext)) []desktop.MenuItem {
	labels := []string{tr.SearchAnywhere(), tr.InComments(), tr.InStringLiterals(),
		tr.ExceptComments(), tr.ExceptStringLiterals(), tr.ExceptCommentsAndStrings()}
	items := make([]desktop.MenuItem, 0, len(labels))
	for i, label := range labels {
		option := workspace.SearchContext(i)
		items = append(items, desktop.MenuItem{Label: label, Radio: true, Checked: selected == option, OnSelect: func() { choose(option) }})
	}
	return items
}

func updateEditorQuery(f *editorFindState, change func(*workspace.TextQuery)) {
	q := f.query.Get()
	change(&q)
	if q != f.query.Get() {
		f.excluded.Set(nil)
		f.query.Set(q)
	}
}

func fieldMenu(cx *core.Scope, ref *core.Ref, items []desktop.MenuItem) {
	if bounds, ok := ref.Bounds(); ok && len(items) > 0 {
		showPopupMenu(cx, items, core.Point{X: bounds.Origin.X, Y: bounds.Origin.Y + bounds.Size.Height}, nil)
	}
}

func (w *workbench) editorFindBar(cx *core.Scope, b *buffer) core.Node {
	tr, f := locales.For(cx), b.find
	changeQuery := func(change func(*workspace.TextQuery)) { updateEditorQuery(f, change) }
	setQuery := func(s string) {
		w.cx.Batch(func() { changeQuery(func(q *workspace.TextQuery) { q.Text = s }) })
		w.lastFindQuery = f.query.Get()
	}
	matchCase := func() { changeQuery(func(q *workspace.TextQuery) { q.Case = !q.Case }) }
	wholeWord := func() { changeQuery(func(q *workspace.TextQuery) { q.Words = !q.Words }) }
	regex := func() { changeQuery(func(q *workspace.TextQuery) { q.Regex = !q.Regex }) }
	shift := func(direction int) { w.stepFind(b, direction, false, false) }
	next := func() {
		w.rememberEditorSearch(b, false)
		shift(1)
	}
	history := func(replacement bool) {
		if replacement {
			fieldMenu(cx, &f.replacement, w.searchHistoryItems(true, f.text.Set))
		} else {
			fieldMenu(cx, &f.field, w.searchHistoryItems(false, setQuery))
		}
	}
	cx.Effect(func() {
		focused := f.focused.Get()
		if w.active.Get() != b || w.pane.Get() != "editor" || f.composing.Get() || b.composing.Get() {
			return
		}
		key := func(chord string, run func()) { cx.OnKeyWith(chord, core.KeyOptions{When: core.KeyAlways}, run) }
		key("escape", func() { w.hideEditorFind(b) })
		if focused == "" {
			return
		}
		key("alt+f7", func() { w.runAction(findOpenInWindowID) })
		key("alt+c", matchCase)
		key("alt+w", wholeWord)
		key("alt+x", regex)
		key("alt+e", func() { w.toggleFindScope(b) })
		key("alt+down", func() { history(focused == "replace") })
		key("shift+enter", func() { shift(-1) })
		key("f3", func() { shift(1) })
		key("shift+f3", func() { shift(-1) })
		value := f.query.Get().Text
		if focused == "replace" {
			value = f.text.Get()
		}
		if !strings.Contains(value, "\n") {
			key("down", func() { shift(1) })
			key("up", func() { shift(-1) })
		}
		if f.replace.Get() {
			key("alt+p", func() { w.replaceMatches(b, false) })
			key("alt+a", func() { w.replaceMatches(b, true) })
			key("alt+l", func() { w.excludeFindMatch(b) })
			if focused == "find" {
				key("tab", f.replacement.Focus)
			} else {
				key("shift+tab", f.field.Focus)
				key("mod+enter", func() { w.replaceMatches(b, true) })
			}
		}
	})
	input := func(ref *core.Ref, field, label string, value func() string, changed func(string), submit func()) core.Node {
		return ui.Input{
			Ref: ref, TestID: "editor-find." + field, Label: label, Placeholder: label, Value: value, OnChange: changed,
			OnFocus: func() { f.focused.Set(field) },
			OnBlur: func() {
				if f.focused.Get() == field {
					f.focused.Set("")
					f.composing.Set(false)
				}
			},
			OnCompositionChange: func(e core.Composition) { f.composing.Set(e.Composing) },
			Multiline:           true, NoAutoCorrect: true, HideIndicator: true, MaxLength: 10000,
			SubmitBehavior: core.SubmitBehaviorSubmit, OnSubmit: func(string) {
				if !f.composing.Get() {
					submit()
				}
			},
			Style: fill.Merge(core.Style{Padding: core.Symmetric(4, 6)}),
			StyleFunc: func() core.Style {
				lines := min(3, 1+strings.Count(value(), "\n"))
				return w.textStyle(bodySize).Merge(core.Style{Height: core.Pt(w.metrics().control + 16*core.Points(lines-1))})
			},
		}
	}
	button := func(id, label string, icon glyph, change func()) base.Button {
		return iconButton(cx, id, func() string { return label }, icon, 24, change)
	}
	filter := func(id, label string, icon glyph, pressed func() bool, change func(), ref *core.Ref) core.Node {
		b := button(id, label, icon, func() { w.cx.Batch(change); ref.Focus() })
		b.Selected = pressed
		b.StyleFunc = func() core.Style {
			s := hoverStyle(cx)
			s.AriaSelected = &core.Style{Background: cx.Palette().Selection}
			return s
		}
		return b
	}
	counter := func() string {
		b.viewChanged.Get()
		r := f.results.Get()
		switch {
		case r == nil:
			return ""
		case r.invalid:
			return tr.InvalidRegularExpression()
		case r.timedOut:
			return tr.SearchTimedOut()
		case len(r.matches) == 0:
			return tr.NoTextMatches()
		}
		total := fmt.Sprint(len(r.matches))
		if len(r.matches) > 9999 {
			total = "9999+"
		}
		current := "?"
		if index := r.current(b); index >= 0 {
			current = fmt.Sprint(index + 1)
		}
		return current + "/" + total
	}
	filterMenu := popupButton(button("editor-find.filter", tr.SearchScopeMenu(), icons.Filter, nil), func() []desktop.MenuItem {
		span := f.scope.Get()
		q := f.query.Get()
		return append([]desktop.MenuItem{
			{Label: tr.SearchInSelection(), Shortcut: "alt+e", Checkable: true, Checked: span.Start != span.End,
				OnSelect: func() { w.toggleFindScope(b) }},
			{Separator: true},
		}, searchContextItems(tr, q.Context, func(value workspace.SearchContext) {
			changeQuery(func(q *workspace.TextQuery) { q.Context = value })
		})...)
	})
	more := popupButton(button("editor-find.more", tr.SearchOptions(), icons.More, nil), func() []desktop.MenuItem {
		return []desktop.MenuItem{
			w.menuAction(tr, findOpenInWindowID),
			{Separator: true},
			{Label: tr.SearchHistory(), Items: w.searchHistoryItems(false, setQuery)},
			{Label: tr.ReplacementHistory(), Items: w.searchHistoryItems(true, f.text.Set)},
			{Separator: true},
			{Label: tr.ScrollToFindResults(), Checkable: true, Checked: w.scrollToFind.Get(),
				OnSelect: func() { w.storeSetting(w.scrollToFind.Set(!w.scrollToFind.Get())) }},
		}
	})
	toggle := iconButton(cx, "editor-find.toggle", func() string {
		if f.replace.Get() {
			return tr.HideReplace()
		}
		return tr.ShowReplace()
	}, icons.ChevronRight, 24, func() {
		f.replace.Set(!f.replace.Get())
		f.field.Focus()
	})
	toggle.Children = []core.Node{core.Dynamic(func(*core.Scope) core.Node {
		icon := icons.ChevronRight
		if f.replace.Get() {
			icon = icons.ChevronDown
		}
		return icons.View(icon, 16, ui.Inherited)
	})}
	disabled := func() bool {
		r := validEditorFind(b)
		return r == nil || len(r.matches) == 0
	}
	repButton := func(id string, label func() string, run func()) core.Node {
		btn := base.Button{TestID: id, LabelFunc: label, Disabled: disabled, OnPress: func(core.PressEvent) { run() },
			Style: center.Merge(core.Style{Padding: core.Symmetric(0, 5), CornerRadius: 4}),
			StyleFunc: func() core.Style {
				return hoverStyle(cx).Merge(core.Style{Height: core.Pt(w.metrics().control - 4), BorderWidth: 1, BorderColor: cx.Palette().Colors["line"]})
			},
			Children: []core.Node{core.Text{ContentFunc: label, MaxLines: 1, StyleFunc: func() core.Style { return w.textStyle(labelSize) }}},
		}
		return btn
	}
	findControls := core.View{Style: row.Merge(core.Style{Gap: 2, JustifyContent: core.JustifyEnd}), Children: []core.Node{
		core.Text{TestID: "editor-find.count", ContentFunc: counter, MaxLines: 1, LiveRegion: core.LiveRegionPolite,
			Style:     core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
			StyleFunc: func() core.Style { return w.textStyle(labelSize).Merge(core.Style{Color: cx.Palette().TextMuted}) }},
		button("editor-find.previous", tr.FindPreviousOccurrence(), icons.Up, func() { shift(-1) }),
		button("editor-find.next", tr.FindNextOccurrence(), icons.Down, func() { shift(1) }),
		filterMenu, more, button("editor-find.close", tr.Close(), icons.Close, func() { w.hideEditorFind(b) }),
	}}
	findField := core.View{Style: row.Merge(fill).Merge(core.Style{Gap: 2}), Children: []core.Node{
		input(&f.field, "find", tr.FindText(), func() string { return f.query.Get().Text }, setQuery, next),
		filter("editor-find.case", tr.MatchCase(), icons.MatchCase, func() bool { return f.query.Get().Case }, matchCase, &f.field),
		filter("editor-find.words", tr.WholeWords(), icons.WholeWord, func() bool { return f.query.Get().Words }, wholeWord, &f.field),
		filter("editor-find.regex", tr.RegularExpression(), icons.Regex, func() bool { return f.query.Get().Regex }, regex, &f.field),
	}}
	narrow := core.NewSignal(cx, false)
	return core.View{TestID: "editor-find", LabelFunc: func() string {
		if f.replace.Get() {
			return tr.ReplaceInFile()
		}
		return tr.FindInFile()
	}, OnLayout: func(bounds core.Bounds) { narrow.Set(bounds.Size.Width < 420) },
		Style: row.Merge(core.Style{Gap: 4, Padding: core.Symmetric(4, 8), AlignItems: core.AlignStart}),
		StyleFunc: func() core.Style {
			return core.Style{Background: cx.Palette().Colors["raised"], Shadows: []core.BoxShadow{ui.Inner(0, -1, 0, cx.Palette().Colors["line"])}}
		}, Children: []core.Node{
			toggle,
			core.View{Style: fill.Merge(core.Style{Gap: 4}), StyleFunc: func() core.Style {
				if narrow.Get() {
					return core.Style{Direction: core.Column}
				}
				return core.Style{Direction: core.Row}
			}, Children: []core.Node{
				core.View{Style: fill.Merge(core.Style{Gap: 4}), Children: []core.Node{
					findField,
					core.Show{When: f.replace.Get, Then: func(*core.Scope) core.Node {
						return core.View{Style: row.Merge(core.Style{Gap: 2}), Children: []core.Node{
							input(&f.replacement, "replace", tr.ReplaceText(), f.text.Get, f.text.Set, func() { w.replaceMatches(b, false) }),
							filter("editor-find.preserve", tr.PreserveCase(), icons.PreserveCase, f.preserveCase.Get,
								func() { f.preserveCase.Set(!f.preserveCase.Get()) }, &f.replacement),
							core.View{Style: core.Style{Width: core.Pt(50)}},
						}}
					}},
				}},
				core.View{Style: core.Style{Gap: 4, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}, Children: []core.Node{
					findControls,
					core.Show{When: f.replace.Get, Then: func(*core.Scope) core.Node {
						return core.View{Style: row.Merge(core.Style{Gap: 3, JustifyContent: core.JustifyEnd}), Children: []core.Node{
							repButton("editor-find.replace-one", tr.ReplaceText, func() { w.replaceMatches(b, false) }),
							repButton("editor-find.replace-all", tr.ReplaceAll, func() { w.replaceMatches(b, true) }),
							repButton("editor-find.exclude", func() string {
								b.viewChanged.Get()
								if slices.Contains(f.excluded.Get(), editorSelection(b)) {
									return tr.IncludeMatch()
								}
								return tr.ExcludeMatch()
							}, func() { w.excludeFindMatch(b) }),
						}}
					}},
				}},
			}},
		}}
}
