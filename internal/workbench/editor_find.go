package workbench

import (
	"cmp"
	"context"
	"regexp"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	findInFileID    = "find.inFile"
	replaceInFileID = "find.replaceInFile"
	findNextID      = "find.next"
	findPreviousID  = "find.previous"
)

type editorFindState struct {
	open, replace, preserveCase, composing *core.Signal[bool]
	query                                  *core.Signal[workspace.TextQuery]
	text                                   *core.Signal[string]
	results                                *core.Signal[*editorFindResults]
	scope                                  *core.Signal[editor.Range]
	excluded                               *core.Signal[[]editor.Range]
	openedOver                             editor.Range
	nextAfterEdit                          uint64
	field, replacement                     core.Ref
	focused                                *core.Signal[string]
}

type editorFindResults struct {
	version                            uint64
	query                              workspace.TextQuery
	matcher                            workspace.TextMatcher
	text                               workspace.TextIndex
	matches                            []workspace.TextMatch
	ranges                             []editor.Range
	invalid, timedOut                  bool
	selectOnCommit, fromSelectionStart bool
}

func newEditorFindState(cx *core.Scope) *editorFindState {
	return &editorFindState{
		open: core.NewSignal(cx, false), replace: core.NewSignal(cx, false),
		preserveCase: core.NewSignal(cx, false), composing: core.NewSignal(cx, false),
		query: core.NewSignal(cx, workspace.TextQuery{}), text: core.NewSignal(cx, ""),
		results: core.NewSignal(cx, (*editorFindResults)(nil)),
		scope:   core.NewSignal(cx, editor.Range{}), focused: core.NewSignal(cx, ""),
		excluded: core.NewSignalFunc(cx, []editor.Range(nil), slices.Equal[[]editor.Range]),
	}
}

func (w *workbench) watchEditorFind(cx *core.Scope, b *buffer) {
	find := b.find
	lastQuery, lastScope := find.query.GetUntracked(), find.scope.GetUntracked()
	cx.Effect(func() {
		open := find.open.Get()
		q, version, scope := find.query.Get(), b.version.Get(), find.scope.Get()
		queryChanged := q != lastQuery || scope != lastScope
		lastQuery, lastScope = q, scope
		if !open {
			if q.Text == "" {
				find.results.Set(nil)
			}
			return
		}
		find.results.Set(nil)
		if q.Text == "" {
			return
		}
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		text, name := b.text, b.path.Get()
		go func() {
			matcher, err := workspace.CompileTextQuery(q)
			result := &editorFindResults{query: q, version: version, invalid: err != nil, matcher: matcher}
			if err == nil {
				result.text = workspace.IndexText(text)
				var within *workspace.ByteRange
				if scope.Start != scope.End {
					within = &workspace.ByteRange{
						Start: result.text.Offset(workspace.Position(scope.Start)),
						End:   result.text.Offset(workspace.Position(scope.End)),
					}
				}
				result.matches, err = matcher.FindFile(ctx, text, name, within, 0)
				result.timedOut = err != nil
				result.ranges = make([]editor.Range, 0, len(result.matches))
				for _, match := range result.matches {
					if ctx.Err() != nil {
						return
					}
					result.ranges = append(result.ranges, editor.Range{
						Start: editor.Position(result.text.Position(match.Start)),
						End:   editor.Position(result.text.Position(match.End)),
					})
				}
			}
			cx.Post(func() {
				if ctx.Err() != nil || b.version.Get() != version || find.query.Get() != q || find.scope.Get() != scope {
					return
				}
				result.selectOnCommit = find.nextAfterEdit == version || queryChanged && w.scrollToFind.Get()
				result.fromSelectionStart = queryChanged
				find.results.Set(result)
			})
		}()
	})
	cx.Effect(func() {
		result := find.results.Get()
		if result == nil || !result.selectOnCommit || find.composing.Get() || b.composing.Get() {
			return
		}
		result.selectOnCommit = false
		if w.active.Get() == b && find.open.Get() {
			find.nextAfterEdit = 0
			cx.Untrack(func() { w.stepFind(b, 1, result.fromSelectionStart, false) })
		}
	})
}

func (w *workbench) showEditorFind(replace bool) {
	b := w.active.Get()
	if b == nil {
		return
	}
	if !replace && b.markdown != nil && b.markdown.wantsPreviewFind() {
		w.showMarkdownFind(b)
		return
	}
	f := b.find
	w.cx.Batch(func() {
		q := f.query.Get()
		if q.Text == "" && !f.open.Get() {
			q = w.lastFindQuery
		}
		if selected := b.ref.SelectedText(); selected != "" && f.focused.Get() == "" {
			f.openedOver = editorSelection(b)
			f.scope.Set(editor.Range{})
			if replace && strings.Contains(selected, "\n") {
				f.scope.Set(f.openedOver)
				q.Text = ""
			} else if core.UTF16Len(selected) < 10000 {
				q.Text = selected
				if q.Regex {
					q.Text = regexp.QuoteMeta(selected)
				}
			}
		} else if !f.open.Get() && strings.Contains(q.Text, "\n") {
			q.Text = ""
		}
		if q != f.query.Get() {
			f.excluded.Set(nil)
		}
		f.query.Set(q)
		f.replace.Set(replace)
		f.open.Set(true)
	})
	w.cx.Post(func() {
		if w.active.Get() == b && f.open.Get() {
			f.field.Focus()
			f.field.SetSelection(0, core.UTF16Len(f.query.Get().Text))
		}
	})
}

func (w *workbench) hideEditorFind(b *buffer) {
	w.rememberEditorSearch(b, b.find.replace.Get())
	b.find.open.Set(false)
	b.find.scope.Set(editor.Range{})
	b.find.openedOver = editor.Range{}
	b.find.excluded.Set(nil)
	b.find.composing.Set(false)
	b.ref.Focus()
}

func comparePosition(a, b editor.Position) int {
	if a.Line != b.Line {
		return cmp.Compare(a.Line, b.Line)
	}
	return cmp.Compare(a.Column, b.Column)
}

func editorSelection(b *buffer) editor.Range {
	s := b.ref.Selections()
	if len(s) == 0 {
		return editor.Range{Start: b.caret.Get(), End: b.caret.Get()}
	}
	start, end := s[len(s)-1].Anchor, s[len(s)-1].Head
	if comparePosition(start, end) > 0 {
		start, end = end, start
	}
	return editor.Range{Start: start, End: end}
}

func (r *editorFindResults) current(b *buffer) int {
	b.caret.Get()
	b.selectionMatch.Get()
	selection := editorSelection(b)
	i, ok := slices.BinarySearchFunc(r.ranges, selection.Start, func(span editor.Range, p editor.Position) int {
		return comparePosition(span.Start, p)
	})
	if ok && r.ranges[i] == selection {
		return i
	}
	return -1
}

func validEditorFind(b *buffer) *editorFindResults {
	r := b.find.results.Get()
	if r == nil || r.version != b.version.Get() || r.query != b.find.query.Get() || r.invalid || r.timedOut {
		return nil
	}
	return r
}

func (w *workbench) findAgain(direction int) {
	b := w.active.Get()
	if b == nil {
		return
	}
	if b.markdown != nil && b.markdown.wantsPreviewFind() {
		if !b.markdown.findOpen.Get() {
			w.showMarkdownFind(b)
		} else {
			b.markdown.stepFind(direction)
		}
		return
	}
	r := b.find.results.Get()
	q := b.find.query.Get()
	if q.Text == "" || r != nil && r.invalid {
		w.showEditorFind(false)
		return
	}
	if validEditorFind(b) == nil {
		version := b.version.Get()
		matcher, err := workspace.CompileTextQuery(q)
		res := &editorFindResults{query: q, version: version, invalid: err != nil, matcher: matcher}
		if err == nil {
			res.text = workspace.IndexText(b.text)
			var within *workspace.ByteRange
			scope := b.find.scope.Get()
			if scope.Start != scope.End {
				within = &workspace.ByteRange{
					Start: res.text.Offset(workspace.Position(scope.Start)),
					End:   res.text.Offset(workspace.Position(scope.End)),
				}
			}
			res.matches, err = matcher.FindFile(context.Background(), b.text, b.path.Get(), within, 0)
			res.timedOut = err != nil
			res.ranges = make([]editor.Range, 0, len(res.matches))
			for _, match := range res.matches {
				res.ranges = append(res.ranges, editor.Range{
					Start: editor.Position(res.text.Position(match.Start)),
					End:   editor.Position(res.text.Position(match.End)),
				})
			}
		}
		b.find.results.Set(res)
		if res.invalid {
			w.showEditorFind(false)
			return
		}
	}
	w.stepFind(b, direction, false, false)
}

func (w *workbench) stepFind(b *buffer, direction int, fromStart, skipExcluded bool) {
	if b == nil || b.find.composing.Get() || b.composing.Get() {
		return
	}
	r := validEditorFind(b)
	if r == nil || len(r.ranges) == 0 {
		return
	}
	selection := editorSelection(b)
	index, n := 0, len(r.ranges)
	if direction == 1 {
		point := selection.End
		if fromStart {
			point = selection.Start
		}
		index, _ = slices.BinarySearchFunc(r.ranges, point, func(span editor.Range, p editor.Position) int {
			return comparePosition(span.Start, p)
		})
	} else {
		index, _ = slices.BinarySearchFunc(r.ranges, selection.Start, func(span editor.Range, p editor.Position) int {
			return comparePosition(span.End, p)
		})
		if index < n && r.ranges[index].End == selection.Start {
			index++
		}
		index--
	}
	for offset := range n {
		match := r.ranges[(index+direction*offset+n)%n]
		if !skipExcluded || !slices.Contains(b.find.excluded.Get(), match) {
			w.selectFindMatch(b, match)
			return
		}
	}
}

func (w *workbench) selectFindMatch(b *buffer, match editor.Range) {
	w.movingCaret = true
	b.ref.SetSelections([]editor.Selection{{Anchor: match.Start, Head: match.End}})
	b.ref.RevealPosition(match.Start, true)
	w.movingCaret = false
}

func (w *workbench) replaceMatches(b *buffer, all bool) {
	f := b.find
	r := validEditorFind(b)
	if r == nil || f.composing.Get() || b.composing.Get() {
		return
	}
	w.rememberEditorSearch(b, true)
	at := r.current(b)
	excluded := f.excluded.Get()
	if !all && (at < 0 || slices.Contains(excluded, r.ranges[at])) {
		w.stepFind(b, 1, false, true)
		return
	}
	replacement, preserve := f.text.Get(), f.preserveCase.Get()
	edits := make([]editor.Edit, 0, len(r.matches))
	for i, match := range r.matches {
		if (all || i == at) && !slices.Contains(excluded, r.ranges[i]) {
			text := r.matcher.Replacement(r.text.Text, match, replacement, preserve)
			text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
			if text != r.text.Text[match.Start:match.End] {
				edits = append(edits, editor.Edit{Range: r.ranges[i], Text: text})
			}
		}
	}
	if len(edits) == 0 && !all {
		w.stepFind(b, 1, false, true)
		return
	}
	w.cx.Batch(func() {
		if !all {
			f.nextAfterEdit = r.version + 1
		}
		b.ref.Edit(edits)
	})
}

func (w *workbench) toggleFindScope(b *buffer) {
	f := b.find
	span := f.scope.Get()
	if span.Start == span.End {
		span = editorSelection(b)
		if saved := f.openedOver; saved.Start != saved.End && (span.Start == span.End ||
			comparePosition(saved.Start, span.Start) <= 0 && comparePosition(saved.End, span.End) >= 0) {
			span = saved
		}
	} else {
		span = editor.Range{}
	}
	f.scope.Set(span)
}

func (w *workbench) excludeFindMatch(b *buffer) {
	r := validEditorFind(b)
	if r == nil {
		return
	}
	i := r.current(b)
	if i >= 0 {
		span := r.ranges[i]
		b.find.excluded.Update(func(old []editor.Range) []editor.Range {
			if slices.Contains(old, span) {
				return slices.DeleteFunc(slices.Clone(old), func(r editor.Range) bool { return r == span })
			}
			return append(slices.Clone(old), span)
		})
		if !slices.Contains(b.find.excluded.Get(), span) {
			return
		}
	}
	w.stepFind(b, 1, false, true)
}

func (w *workbench) editorFindActions(reason func(locales.Messages) string) actionCatalog {
	next, previous := "f3", "shift+f3"
	nextKeys, previousKeys := []string{"ctrl+l"}, []string{"ctrl+shift+l"}
	if w.cx.Env().OS() == core.OSMacOS {
		next, previous = "mod+g", "mod+shift+g"
		nextKeys, previousKeys = nil, nil
	}
	return actionCatalog{
		{id: findInFileID, label: locales.Messages.FindInFile, menu: locales.Messages.EditMenu, shortcut: "mod+f",
			reason: reason, keyWhen: core.KeyAlways, editorOnly: true, run: func() { w.showEditorFind(false) }},
		{id: replaceInFileID, label: locales.Messages.ReplaceInFile, menu: locales.Messages.EditMenu, shortcut: "mod+r",
			reason: func(tr locales.Messages) string {
				if why := reason(tr); why != "" {
					return why
				}
				if b := w.active.Get(); (b.disk != nil && b.disk.ReadOnly) || b.markdown != nil && b.markdown.mode.Get() == markdownPreview {
					return tr.FileReadOnly()
				}
				return ""
			}, keyWhen: core.KeyAlways, editorOnly: true, run: func() { w.showEditorFind(true) }},
		{id: findNextID, label: locales.Messages.FindNextOccurrence, menu: locales.Messages.EditMenu, shortcut: next, otherKeys: nextKeys,
			reason: reason, keyWhen: core.KeyAlways, editorOnly: true, run: func() { w.findAgain(1) }},
		{id: findPreviousID, label: locales.Messages.FindPreviousOccurrence, menu: locales.Messages.EditMenu, shortcut: previous, otherKeys: previousKeys,
			reason: reason, keyWhen: core.KeyAlways, editorOnly: true, run: func() { w.findAgain(-1) }},
	}
}

func (w *workbench) editorFindMenu(tr locales.Messages) []desktop.MenuItem {
	find, replace := w.menuAction(tr, findInFileID), w.menuAction(tr, replaceInFileID)
	find.Label, replace.Label = tr.FindMenuItem(), tr.ReplaceMenuItem()
	return []desktop.MenuItem{find, replace, {Separator: true}, w.menuAction(tr, findInFilesID), w.menuAction(tr, replaceInFilesID),
		{Separator: true}, w.menuAction(tr, goFindUsagesID)}
}

func (w *workbench) editorFindDecorations(cx *core.Scope, b *buffer) []editor.Decoration {
	if !b.find.open.Get() {
		return nil
	}
	r := validEditorFind(b)
	if r == nil {
		return nil
	}
	p := cx.Palette()
	current, excluded := r.current(b), b.find.excluded.Get()
	count := min(len(r.ranges), 9999)
	decorations := make([]editor.Decoration, 0, count+1)
	for i, span := range r.ranges {
		if i >= count && i != current {
			continue
		}
		role := "searchMatch"
		if i == current {
			role = "currentSearchMatch"
		}
		style := core.Style{Background: p.Colors[role]}
		if slices.Contains(excluded, span) {
			style = core.Style{Color: p.TextMuted, TextDecoration: core.TextDecorationLineThrough}
		}
		decorations = append(decorations, editor.Decoration{Range: span, Style: style})
	}
	return decorations
}
