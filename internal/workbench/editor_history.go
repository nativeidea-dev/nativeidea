package workbench

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

// The first editor keeps the document's NSGo undo history until its last
// tab closes. The other views send their edits to that same history.
func (w *workbench) editorChanged(source *buffer, text string) {
	doc := source.document
	if doc.syncing || doc.text == text || doc.disk != nil && doc.disk.ReadOnly {
		return
	}
	before := doc.text
	w.vimPrepareInsertChange(source, before, text)
	w.vimRecordInsertChange(source, before, text)
	w.recordMacroEdit(source, before, text)
	source.smartPairs = rebaseSmartPairs(source.smartPairs, before, text)
	doc.trackMarkdownImageImports(before, text)
	doc.text = text
	doc.version.Update(func(v uint64) uint64 { return v + 1 })
	initial := ""
	if doc.disk != nil {
		initial = doc.disk.Text
	}
	doc.dirty.Set(text != initial)
	if tree := w.project.Get(); tree != nil {
		w.noteBuildFileChanged(tree, doc.path.Get())
		place := navigationPlace{path: doc.path.Get(), position: source.caret.Get()}
		old := tree.recentChanges.GetUntracked()
		if len(old) == 0 || old[len(old)-1] != place {
			tree.recentChanges.Update(func(old []navigationPlace) []navigationPlace {
				next := slices.Clone(old)
				if len(next) > 0 && next[len(next)-1].path == place.path && next[len(next)-1].position.Line == place.position.Line {
					next[len(next)-1] = place
					return next
				}
				next = append(next, place)
				return next[max(0, len(next)-100):]
			})
		}
	}
	doc.syncing = true
	defer func() { doc.syncing = false }()
	if doc.undoOwner == nil || doc.undoOwner.owner.disposed {
		doc.undoOwner = source
	}
	seenOwner := source == doc.undoOwner
	var edits []editor.Edit
	for _, tab := range w.documentTabs(doc) {
		w.keepTab(tab)
		if tab == doc.undoOwner {
			seenOwner = true
		}
		if tab != source {
			tab.smartPairs = rebaseSmartPairs(tab.smartPairs, before, text)
			if edits == nil {
				edits = []editor.Edit{editorReplacement(before, text)}
			}
			applyMirrorEdit(tab, edits)
		}
	}
	if !seenOwner && doc.undoOwner != nil {
		if edits == nil {
			edits = []editor.Edit{editorReplacement(before, text)}
		}
		applyMirrorEdit(doc.undoOwner, edits)
	}
}

// rebaseSmartPairs carries automatically inserted pair markers through a
// document edit. Pairs touched by the edit no longer describe the text at the
// caret and are discarded. Pairs after the edit move by the replacement delta.
func rebaseSmartPairs(pairs []smartPair, before, after string) []smartPair {
	if len(pairs) == 0 || before == after {
		return pairs
	}
	replacement := editorReplacement(before, after)
	oldIndex := workspace.IndexText(before)
	start := oldIndex.Offset(workspace.Position(replacement.Range.Start))
	oldEnd := oldIndex.Offset(workspace.Position(replacement.Range.End))
	newEnd := start + len(replacement.Text)
	delta := newEnd - oldEnd
	out := make([]smartPair, 0, len(pairs))
	for _, pair := range pairs {
		switch {
		case pair.close < start:
			out = append(out, pair)
		case pair.open >= oldEnd:
			out = append(out, smartPair{open: pair.open + delta, close: pair.close + delta})
		}
	}
	return out
}

func applyMirrorEdit(tab *buffer, edits []editor.Edit) {
	scroll := tab.ref.ScrollOffset()
	tab.ref.Edit(edits)
	tab.ref.SetScrollOffset(scroll)
}

func (w *workbench) editorHistory(tab *buffer, command editor.Command) {
	if tab == nil || tab.composing.Get() {
		return
	}
	if tab.undoOwner == nil || tab.undoOwner.owner.disposed {
		tab.undoOwner = tab
	}
	tab.undoOwner.ref.Run(command)
}

func editorReplacement(before, after string) editor.Edit {
	start := 0
	for start < min(len(before), len(after)) && before[start] == after[start] {
		start++
	}
	for start > 0 && ((start < len(before) && !utf8.RuneStart(before[start])) ||
		(start < len(after) && !utf8.RuneStart(after[start]))) {
		start--
	}
	oldEnd, newEnd := len(before), len(after)
	for oldEnd > start && newEnd > start && before[oldEnd-1] == after[newEnd-1] {
		oldEnd--
		newEnd--
	}
	for oldEnd < len(before) && newEnd < len(after) && (!utf8.RuneStart(before[oldEnd]) || !utf8.RuneStart(after[newEnd])) {
		oldEnd++
		newEnd++
	}
	position := func(prefix string) editor.Position {
		return editor.Position{Line: strings.Count(prefix, "\n"), Column: core.UTF16Len(prefix[strings.LastIndexByte(prefix, '\n')+1:])}
	}
	return editor.Edit{
		Range: editor.Range{Start: position(before[:start]), End: position(before[:oldEnd])},
		Text:  after[start:newEnd],
	}
}
