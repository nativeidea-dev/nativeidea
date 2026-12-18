package workbench

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/clipperhouse/uax29/v2/graphemes"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

type smartKeyEdit struct {
	start, end   int
	text         string
	anchor, head int
	selectResult bool
	pair         bool
}

func smartKeyReplacement(from, to int, text string) smartKeyEdit {
	return smartKeyEdit{start: from, end: to, text: text, anchor: len(text), head: len(text), selectResult: true}
}

type smartPair struct{ open, close int }

func (b *buffer) applySmartKeyEdits(index workspace.TextIndex, changes []smartKeyEdit) bool {
	if len(changes) == 0 {
		return false
	}
	slices.SortStableFunc(changes, func(a, b smartKeyEdit) int { return a.start - b.start })
	var edits []editor.Edit
	end := -1
	for _, change := range changes {
		if change.start < end {
			return false
		}
		end = change.end
		if change.start != change.end || change.text != "" {
			edits = append(edits, editor.Edit{Range: editor.Range{
				Start: editor.Position(index.Position(change.start)), End: editor.Position(index.Position(change.end)),
			}, Text: change.text})
		}
	}
	b.ref.Edit(edits)
	after := workspace.IndexText(b.text)
	var selections []editor.Selection
	delta := 0
	for _, change := range changes {
		start := change.start + delta
		if change.selectResult {
			selections = append(selections, editor.Selection{
				Anchor: editor.Position(after.Position(start + change.anchor)),
				Head:   editor.Position(after.Position(start + change.head)),
			})
		}
		if change.pair {
			b.smartPairs = append(b.smartPairs, smartPair{start, start + len(change.text) - 1})
		}
		delta += len(change.text) - (change.end - change.start)
	}
	if len(selections) != 0 {
		b.ref.SetSelections(selections)
	}
	return true
}

func smartSelectionOffsets(index workspace.TextIndex, selection editor.Selection) (start, end int) {
	a, b := index.Offset(workspace.Position(selection.Anchor)), index.Offset(workspace.Position(selection.Head))
	return min(a, b), max(a, b)
}

func smartLine(text string, offset int) (start, end int) {
	start = strings.LastIndexByte(text[:offset], '\n') + 1
	end = len(text)
	if next := strings.IndexByte(text[offset:], '\n'); next >= 0 {
		end = offset + next
	}
	return start, end
}

func leadingIndent(line string) string {
	return line[:len(line)-len(strings.TrimLeft(line, " \t"))]
}

func (w *workbench) smartTyping(b *buffer, inserted string) bool {
	p := w.smartKeysPreferences.Get()
	linkedTags := !p.SeparateTags && linkedTagLanguage(b.fileType)
	symbol := len(inserted) == 1 && strings.Contains("()[]{}<>\"'\x60;", inserted)
	if inserted == "" || !symbol && !linkedTags {
		return false
	}
	index := workspace.IndexText(b.text)
	selections := b.ref.Selections()
	if len(selections) == 1 && linkedTags {
		start, end := smartSelectionOffsets(index, selections[0])
		if mirror, ok := linkedTagEdit(b.text, start, end, inserted); ok {
			return b.applySmartKeyEdits(index, []smartKeyEdit{smartKeyReplacement(start, end, inserted), mirror})
		}
	}
	if !symbol {
		return false
	}
	var changes []smartKeyEdit
	handled := false
	for _, selection := range selections {
		start, end := smartSelectionOffsets(index, selection)
		change := smartKeyReplacement(start, end, inserted)
		if inserted == ";" {
			if p.KeepSemicolon || start != end {
				return false
			}
			target, ok := smartSemicolonTarget(b.fileType, b.text, start)
			if !ok {
				return false
			}
			change = smartKeyReplacement(target, target, inserted)
		} else {
			change = b.smartPairEdit(p, change, index.Offset(workspace.Position(selection.Anchor)) == end, inserted[0])
		}
		handled = handled || change.start != start || change.text != inserted
		changes = append(changes, change)
	}
	return handled && b.applySmartKeyEdits(index, changes)
}

func (b *buffer) smartPairEdit(p smartKeysPreferences, change smartKeyEdit, backwards bool, typed byte) smartKeyEdit {
	start, end := change.start, change.end
	close := smartClosingCharacter(b.fileType, typed)
	quote := typed == '\'' || typed == '"' || typed == '\x60'
	if (quote && p.NoQuotePairs) || (!quote && p.NoBracketPairs) {
		return change
	}
	if start != end {
		if close != 0 && typed != '<' && !p.ReplaceSelection {
			inner := b.text[start:end]
			change.text = string(typed) + inner + string(close)
			change.anchor, change.head = 1, 1+len(inner)
			if backwards {
				change.anchor, change.head = change.head, change.anchor
			}
		}
		return change
	}
	line, last := smartLine(b.text, start)
	rest := b.text[start:last]
	before := b.text[line:start]
	code, literal := smartCodePrefix(b.fileType, before)
	if len(rest) > 0 && rest[0] == typed &&
		(slices.ContainsFunc(b.smartPairs, func(p smartPair) bool { return p.close == start }) ||
			quote && literal == typed && !strings.HasSuffix(before, "\\") ||
			!quote && literal == 0 && hasUnclosedBracket(code, typed)) {
		change = smartKeyReplacement(start, start, "")
		change.anchor, change.head = 1, 1
		return change
	}
	if close == 0 || literal != 0 || typed == '<' && !smartGenericStart(b.fileType, code) ||
		len(rest) != 0 && !strings.ContainsRune(" \t)]}>,;", rune(rest[0])) {
		return change
	}
	if quote {
		prev, _ := utf8.DecodeLastRuneInString(before)
		if unicode.IsLetter(prev) || unicode.IsDigit(prev) || prev == '_' || prev == '\\' {
			return change
		}
	}
	change.text = string([]byte{typed, close})
	change.anchor, change.head, change.pair = 1, 1, true
	return change
}

func (w *workbench) bindSmartEditorKeys(cx *core.Scope, b *buffer, e *editor.Editor) {
	opts := core.KeyOptions{When: core.KeyAlways, Repeat: true}
	prefs := w.smartKeysPreferences.Get
	apple := cx.Env().AppleKeys()
	for _, key := range []string{"home", "shift+home", "cmd+left", "cmd+shift+left"} {
		if strings.HasPrefix(key, "cmd+") && !apple {
			continue
		}
		extend := strings.Contains(key, "shift+")
		cx.OnKeyWith(key, opts, func() {
			if !prefs().PlainHome {
				command := editor.MoveLineStart
				if extend {
					command = editor.SelectLineStart
				}
				b.ref.Run(command)
				return
			}
			selections := b.ref.Selections()
			for i := range selections {
				selections[i].Head.Column = 0
				if !extend {
					selections[i].Anchor = selections[i].Head
				}
			}
			b.ref.SetSelections(selections)
		})
	}
	cx.Effect(func() {
		if prefs().CamelHumps {
			b.bindCamelHumps(cx, e.ReadOnly)
		}
	})
	if e.ReadOnly {
		return
	}
	cx.OnKeyWith("tab", opts, func() {
		if w.expandLiveTemplateAtTab(b) {
			return
		}
		if prefs().NoTabOut || !b.smartTabOut() {
			b.ref.Run(editor.Indent)
		}
	})
	for _, key := range []string{"enter", "shift+enter"} {
		cx.OnKeyWith(key, opts, func() {
			if !w.smartEnter(b, prefs()) {
				b.ref.Run(editor.Newline)
			}
		})
	}
	for _, key := range []string{"backspace", "shift+backspace"} {
		cx.OnKeyWith(key, opts, func() { b.smartBackspace(prefs(), editorIndentWidth(e), e.HardTabs || e.Language == "go") })
	}
}

func (b *buffer) smartTabOut() bool {
	if len(b.smartPairs) == 0 {
		return false
	}
	selections := b.ref.Selections()
	index := workspace.IndexText(b.text)
	for i, selection := range selections {
		offset := index.Offset(workspace.Position(selection.Head))
		if selection.Anchor != selection.Head ||
			!slices.ContainsFunc(b.smartPairs, func(p smartPair) bool { return p.close == offset }) {
			return false
		}
		next := editor.Position(index.Position(offset + 1))
		selections[i] = editor.Selection{Anchor: next, Head: next}
	}
	b.ref.SetSelections(selections)
	return true
}

func (w *workbench) smartEnter(b *buffer, p smartKeysPreferences) bool {
	if p.NoDocStub && !p.CopyIndent {
		return false
	}
	index := workspace.IndexText(b.text)
	selections := b.ref.Selections()
	if len(selections) == 1 && !p.NoDocStub {
		start, end := smartSelectionOffsets(index, selections[0])
		if start == end {
			if change, ok := w.smartPythonDocStub(b, start); ok {
				return b.applySmartKeyEdits(index, []smartKeyEdit{change})
			}
			if change, ok := w.smartJSDocStub(b, start); ok {
				return b.applySmartKeyEdits(index, []smartKeyEdit{change})
			}
			if change, ok := smartDocStub(b.fileType, b.text, start); ok {
				return b.applySmartKeyEdits(index, []smartKeyEdit{change})
			}
		}
	}
	return b.smartEnter(p)
}

func (b *buffer) smartEnter(p smartKeysPreferences) bool {
	if p.NoDocStub && !p.CopyIndent {
		return false
	}
	index := workspace.IndexText(b.text)
	selections := b.ref.Selections()
	if len(selections) == 1 && !p.NoDocStub {
		start, end := smartSelectionOffsets(index, selections[0])
		if start == end {
			if change, ok := smartDocStub(b.fileType, b.text, start); ok {
				return b.applySmartKeyEdits(index, []smartKeyEdit{change})
			}
		}
	}
	if !p.CopyIndent {
		return false
	}
	changes := make([]smartKeyEdit, 0, len(selections))
	for _, selection := range selections {
		start, end := smartSelectionOffsets(index, selection)
		first, last := smartLine(b.text, start)
		changes = append(changes, smartKeyReplacement(start, end, "\n"+leadingIndent(b.text[first:last])))
	}
	return b.applySmartKeyEdits(index, changes)
}

func (b *buffer) smartBackspace(p smartKeysPreferences, tabSize int, hardTabs bool) {
	index := workspace.IndexText(b.text)
	selections := b.ref.Selections()
	var changes []smartKeyEdit
	for _, selection := range selections {
		start, end := smartSelectionOffsets(index, selection)
		if start == end && start > 0 {
			first, _ := smartLine(b.text, start)
			if first == start {
				start--
			} else {
				start = previousGrapheme(b.text[first:start]) + first
			}
			if p.Backspace != backspaceDisabled &&
				slices.ContainsFunc(b.smartPairs, func(pair smartPair) bool { return pair.open == start && pair.close == end }) {
				end++
			} else if p.Backspace != backspaceDisabled {
				if change, ok := smartUnindent(b.fileType, b.text, end, tabSize, hardTabs, p.Backspace); ok {
					changes = append(changes, change)
					continue
				}
			}
		}
		changes = append(changes, smartKeyReplacement(start, end, ""))
		if !p.SeparateTags && len(selections) == 1 && linkedTagLanguage(b.fileType) {
			if mirror, ok := linkedTagEdit(b.text, start, end, ""); ok {
				changes = append(changes, mirror)
			}
		}
	}
	if !b.applySmartKeyEdits(index, changes) {
		b.ref.Run(editor.DeleteBackward)
	}
}

func previousGrapheme(text string) int {
	g := graphemes.FromString(text)
	start := 0
	for g.Next() {
		start = g.Start()
	}
	return start
}

func smartUnindent(language, text string, at, tabSize int, hardTabs bool, mode int) (smartKeyEdit, bool) {
	lineStart, _ := smartLine(text, at)
	indent := text[lineStart:at]
	if indent == "" || strings.Trim(indent, " \t") != "" {
		return smartKeyEdit{}, false
	}
	if tabSize <= 0 {
		tabSize = 4
	}
	current := indentColumns(indent, tabSize)
	if current == 0 {
		return smartKeyEdit{}, false
	}
	target := 0
	if mode == backspaceNearest || indentationLanguage(language) {
		target = max(0, ((current-1)/tabSize)*tabSize)
	} else {
		target = previousIndent(text, lineStart, tabSize)
		if target >= current {
			target = max(0, ((current-1)/tabSize)*tabSize)
		}
	}
	if target >= current {
		return smartKeyEdit{}, false
	}
	replacement := indentText(target, tabSize, hardTabs)
	return smartKeyEdit{start: lineStart, end: at, text: replacement, anchor: len(replacement), head: len(replacement), selectResult: true}, true
}

func indentationLanguage(language string) bool {
	switch language {
	case "python", "gdscript", "yaml", "shellscript":
		return true
	default:
		return false
	}
}

func indentText(columns, tabSize int, hardTabs bool) string {
	if hardTabs {
		return strings.Repeat("\t", columns/tabSize) + strings.Repeat(" ", columns%tabSize)
	}
	return strings.Repeat(" ", columns)
}

func previousIndent(text string, lineStart, tabSize int) int {
	line := lineStart
	for line > 0 {
		previousEnd := line - 1
		previousStart := strings.LastIndexByte(text[:previousEnd], '\n') + 1
		candidate := text[previousStart:previousEnd]
		if strings.TrimSpace(candidate) != "" {
			return indentColumns(leadingIndent(candidate), tabSize)
		}
		line = previousStart
	}
	return 0
}
