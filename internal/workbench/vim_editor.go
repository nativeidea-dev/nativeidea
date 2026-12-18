package workbench

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/vim"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func (w *workbench) vimEditorKeys(cx *core.Scope, b *buffer, focused *core.Signal[bool], readOnly bool) core.Node {
	active := func() bool {
		pane := w.pane.Get()
		return !readOnly && focused.Get() && !b.composing.Get() && b.find.focused.Get() == "" &&
			(pane == "" || pane == "editor") && w.openDialog.Get() == "" &&
			w.vimSettings.Get().Enabled && b.vimMode.Get() != "" && !w.hasPluginKeyInterceptor()
	}
	modeKeys := core.Show{When: func() bool { return b.vimMode.Get() != "insert" }, Then: func(cx *core.Scope) core.Node {
		return core.Dynamic(func(cx *core.Scope) core.Node {
			mode := b.vimMode.Get()
			bindings := make([]vimKeyBindingEntry, 0, 40)
			seen := make(map[string]bool)
			add := func(entry vimKeyBindingEntry) {
				if seen[entry.binding] {
					return
				}
				seen[entry.binding] = true
				bindings = append(bindings, entry)
			}
			for _, mapped := range w.vimMappingBindings(mode) {
				add(mapped)
			}
			for _, key := range []string{
				"h", "j", "k", "l", "w", "b", "e", "E", "0", "^", "$", "G", "i", "a", "A", "I", "o", "O",
				"v", "shift+v", "x", "s", "d", "y", "c", "p", "P", "u", "\"", "shift+'", "/", "?", "n", "N", "@", ":",
			} {
				binding := key
				switch key {
				case "A", "E", "G", "I", "N", "O", "P":
					binding = "shift+" + strings.ToLower(key)
				case "?":
					binding = "shift+/"
				}
				add(vimKeyBindingEntry{binding: binding, key: key})
			}
			for _, key := range bindings {
				key := key
				repeat := strings.Contains(" hjklwb", key.key)
				cx.OnKeyWith(key.binding, core.KeyOptions{When: core.KeyAlways, Repeat: repeat}, func() {
					if key.mapping.LHS != "" {
						w.vimRunMapping(cx, b, key.mapping, 0)
					} else {
						w.vimKey(cx, b, key.key)
					}
				})
			}
			return core.Group{}
		})
	}}
	insertMappings := core.Show{When: func() bool { return b.vimMode.Get() == "insert" }, Then: func(cx *core.Scope) core.Node {
		return core.Dynamic(func(cx *core.Scope) core.Node {
			for _, mapped := range w.vimMappingBindings(b.vimMode.Get()) {
				mapped := mapped
				cx.OnKeyWith(mapped.binding, core.KeyOptions{When: core.KeyAlways}, func() {
					w.vimRunMapping(cx, b, mapped.mapping, 0)
				})
			}
			return core.Group{}
		})
	}}
	conflicts := make([]core.Node, 0, len(vim.Conflicts))
	for _, conflict := range vim.Conflicts {
		conflict := conflict
		conflicts = append(conflicts, core.Show{
			When: func() bool { return w.vimConflictNeedsBinding(b.vimMode.Get(), conflict.Stroke) },
			Then: func(cx *core.Scope) core.Node {
				return core.Dynamic(func(cx *core.Scope) core.Node {
					cx.OnKeyWith(vimKeyBinding(conflict.Stroke), core.KeyOptions{When: core.KeyAlways, Repeat: true}, func() {
						w.vimConflictKey(cx, b, conflict.Stroke)
					})
					return core.Group{}
				})
			},
		})
	}
	sequenceMappings := core.Show{When: active, Then: func(cx *core.Scope) core.Node {
		return core.Dynamic(func(cx *core.Scope) core.Node {
			mode := b.vimMode.Get()
			var keys []core.Node
			if mode != "insert" {
				for _, sequence := range []struct {
					keys []string
					key  string
				}{
					{keys: []string{"g", "g"}, key: "gg"},
					{keys: []string{"g", "e"}, key: "ge"},
					{keys: []string{"g", "shift+e"}, key: "gE"},
				} {
					sequence := sequence
					cx.OnKeySequenceWith(sequence.keys, core.KeyOptions{When: core.KeyAlways}, func() {
						w.vimKey(cx, b, sequence.key)
					})
					keys = append(keys, core.Group{})
				}
			}
			for _, mapping := range w.vimMappingSequences(mode) {
				mapping := mapping
				cx.OnKeySequenceWith(strings.Fields(mapping.LHS), core.KeyOptions{When: core.KeyAlways}, func() {
					w.vimRunMapping(cx, b, mapping, 0)
				})
				keys = append(keys, core.Group{})
			}
			return core.Group(keys)
		})
	}}
	return core.Show{When: active, Then: func(cx *core.Scope) core.Node {
		children := append([]core.Node{modeKeys, insertMappings}, conflicts...)
		children = append(children, sequenceMappings)
		children = append(children, w.vimRegisterKeys(b))
		return core.Group(children)
	}}
}

func (w *workbench) vimConflictNeedsBinding(mode, stroke string) bool {
	if w.hasVimMapping(mode, stroke) {
		return true
	}
	if stroke == "Escape" || stroke == "Ctrl+[" || stroke == "Ctrl+C" {
		return true
	}
	if vim.HandlerFor(w.vimSettings.Get(), stroke) == vim.HandlerIDE {
		return w.vimIDEAction(stroke) != ""
	}
	if stroke == "Ctrl+V" {
		return true
	}
	if strings.HasPrefix(mode, "visual") {
		return false
	}
	if mode == "insert" {
		switch stroke {
		case "Ctrl+R", "Ctrl+T", "Ctrl+V", "Ctrl+W":
			return true
		default:
			return false
		}
	}
	switch stroke {
	case "Ctrl+A", "Ctrl+B", "Ctrl+D", "Ctrl+E", "Ctrl+F", "Ctrl+N", "Ctrl+P",
		"Ctrl+R", "Ctrl+T", "Ctrl+U", "Ctrl+W", "Ctrl+X", "Ctrl+Y":
		return true
	default:
		return false
	}
}

func (w *workbench) vimIDEAction(stroke string) string {
	macOS := w.cx.Env().OS() == core.OSMacOS
	for _, action := range w.actions {
		for _, binding := range action.shortcuts(w.keymap.Get(), macOS) {
			first, rest, hasMore := strings.Cut(binding, " ")
			if hasMore || rest != "" || isMouseKeymapBinding(binding) {
				continue
			}
			if keymapBindingLabel(first, macOS) == stroke {
				return action.id
			}
		}
	}
	return ""
}

func vimKeyBinding(stroke string) string {
	if stroke == "Escape" {
		return "escape"
	}
	return strings.ToLower(strings.ReplaceAll(stroke, "Ctrl+", "ctrl+"))
}

func (w *workbench) vimKey(cx *core.Scope, b *buffer, key string) {
	w.vimKeyWithMapping(cx, b, key, 0, true)
}

func (w *workbench) vimKeyWithMapping(cx *core.Scope, b *buffer, key string, depth int, allowMappings bool) {
	b.vimKeySequence++
	defer func() {
		if b.vimPending == "" && !b.vimRegisterInput.Get() {
			b.vimRegister = ""
		}
	}()
	mode := b.vimMode.Get()
	if mode == "" {
		return
	}
	if allowMappings && depth < maxVimMappingDepth {
		if mapping, ok := w.vimMappingFor(mode, key); ok {
			w.vimRunMapping(cx, b, mapping, depth+1)
			return
		}
	}
	if key == "escape" {
		w.vimExitMode(b)
		return
	}
	if mode == "insert" {
		return
	}
	if b.vimPending != "" {
		pending := b.vimPending
		b.vimPending = ""
		if w.vimOperator(cx, b, pending, key) {
			return
		}
	}
	switch key {
	case "\"", "shift+'":
		b.vimRegisterInput.Set(true)
	case "@":
		b.vimMacroPending = true
		b.vimRegisterInput.Set(true)
	case ":":
		w.vimBeginEx(cx, b)
	case "/", "?":
		if strings.HasPrefix(mode, "visual") {
			w.vimExitMode(b)
		}
		w.vimBeginSearch(cx, b, key == "/")
	case "n", "N":
		w.vimRepeatSearch(b, key == "n")
	case "h", "j", "k", "l", "w", "b", "e", "E", "0", "^", "$", "G", "gg", "ge", "gE":
		w.vimMove(b, key)
	case "i":
		w.vimEnterInsert(b)
	case "a":
		w.vimMove(b, "a")
		w.vimEnterInsert(b)
	case "A":
		w.vimMove(b, "$-insert")
		w.vimEnterInsert(b)
	case "I":
		w.vimMove(b, "^-insert")
		w.vimEnterInsert(b)
	case "o", "O":
		w.vimOpenLine(b, key == "O")
		w.vimEnterInsert(b)
	case "v":
		if strings.HasPrefix(mode, "visual") {
			w.vimExitMode(b)
		} else {
			b.vimMode.Set("visual")
		}
	case "shift+v":
		if mode == "visual-line" {
			w.vimExitMode(b)
		} else {
			if strings.HasPrefix(mode, "visual") {
				w.vimExitMode(b)
			}
			b.vimMode.Set("visual-line")
			w.vimSelectLine(b)
		}
	case "x", "s":
		if w.vimDeleteSelection(b, true) && key == "s" {
			w.vimEnterInsert(b)
		}
	case "d", "y", "c":
		if strings.HasPrefix(mode, "visual") {
			switch key {
			case "d", "c":
				if w.vimDeleteSelection(b, true) && key == "c" {
					w.vimEnterInsert(b)
				}
			case "y":
				w.vimCopySelection(cx, b, false)
				w.vimExitMode(b)
			}
		} else {
			b.vimPending = key
		}
	case "p", "P":
		w.vimPasteRegister(cx, b, key == "p")
	case "u":
		w.editorHistory(b, editor.Undo)
	}
}

func (w *workbench) vimConflictKey(cx *core.Scope, b *buffer, stroke string) {
	w.vimConflictKeyWithMapping(cx, b, stroke, 0, true)
}

func (w *workbench) vimConflictKeyWithMapping(cx *core.Scope, b *buffer, stroke string, depth int, allowMappings bool) {
	b.vimKeySequence++
	if allowMappings && depth < maxVimMappingDepth {
		if mapping, ok := w.vimMappingFor(b.vimMode.Get(), stroke); ok {
			w.vimRunMapping(cx, b, mapping, depth+1)
			return
		}
	}
	if vim.HandlerFor(w.vimSettings.Get(), stroke) == vim.HandlerIDE {
		if action := w.vimIDEAction(stroke); action != "" {
			w.runAction(action)
			return
		}
		if stroke != "Escape" && stroke != "Ctrl+C" {
			return
		}
	}
	mode := b.vimMode.Get()
	switch stroke {
	case "Escape", "Ctrl+[":
		w.vimExitMode(b)
	case "Ctrl+A":
		w.vimChangeNumber(b, 1)
	case "Ctrl+B":
		b.ref.Run(editor.MovePageUp)
	case "Ctrl+C":
		if strings.HasPrefix(mode, "visual") {
			w.vimCopySelection(cx, b, true)
		}
		w.vimExitMode(b)
	case "Ctrl+D":
		w.vimMoveLines(b, 10)
	case "Ctrl+E":
		w.vimMoveLines(b, 1)
	case "Ctrl+F":
		b.ref.Run(editor.MovePageDown)
	case "Ctrl+N":
		w.vimMove(b, "j")
	case "Ctrl+P":
		w.vimMove(b, "k")
	case "Ctrl+Q", "Ctrl+V":
		if mode == "insert" {
			w.vimPasteClipboard(cx, b)
		} else if mode == "visual-block" {
			w.vimExitMode(b)
		} else {
			if strings.HasPrefix(mode, "visual") {
				w.vimExitMode(b)
			}
			w.vimStartBlockSelection(b)
		}
	case "Ctrl+R":
		if mode == "insert" {
			b.vimRegisterInput.Set(true)
		} else {
			w.editorHistory(b, editor.Redo)
		}
	case "Ctrl+T":
		b.ref.Run(editor.Indent)
	case "Ctrl+U":
		w.vimMoveLines(b, -10)
	case "Ctrl+W":
		if mode == "insert" {
			b.ref.Run(editor.DeleteWordLeft)
		} else {
			b.ref.Run(editor.MoveWordLeft)
		}
	case "Ctrl+X":
		w.vimChangeNumber(b, -1)
	case "Ctrl+Y":
		w.vimMoveLines(b, -1)
	}
}
func (w *workbench) vimOperator(cx *core.Scope, b *buffer, operator, key string) bool {
	if operator == "d" && key == "d" {
		w.vimDeleteLine(b)
		return true
	}
	if operator == "y" && key == "y" {
		w.vimYankLineAtCaret(b)
		return true
	}
	if operator == "c" && key == "c" {
		w.vimChangeLine(b)
		return true
	}
	if operator == "d" && key == "w" {
		w.vimDeleteWord(b)
		return true
	}
	if operator == "y" && strings.HasPrefix(b.vimMode.Get(), "visual") {
		w.vimCopySelection(cx, b, false)
		w.vimExitMode(b)
		return true
	}
	return false
}

func (w *workbench) vimMove(b *buffer, command string) {
	selections := b.ref.Selections()
	if len(selections) == 0 {
		return
	}
	selection := selections[len(selections)-1]
	mode := b.vimMode.Get()
	if mode == "visual-block" {
		selection.Head = b.vimVisualHead
	}
	index := workspace.IndexText(b.text)
	offset := index.Offset(workspace.Position(selection.Head))
	insertAtLineEnd := strings.HasSuffix(command, "-insert")
	if insertAtLineEnd {
		command = strings.TrimSuffix(command, "-insert")
	}
	line := selection.Head.Line
	switch command {
	case "h":
		start, _ := vimLineBounds(b.text, line)
		if offset > start {
			offset = vimPreviousRune(b.text, offset)
		}
	case "l":
		offset = vimNextRune(b.text, offset)
	case "a":
		offset = vimNextRune(b.text, offset)
	case "j":
		offset = vimVerticalOffset(index, selection.Head, 1)
	case "k":
		offset = vimVerticalOffset(index, selection.Head, -1)
	case "w":
		offset = vimNextWord(b.text, offset)
	case "b":
		offset = vimPreviousWord(b.text, offset)
	case "e":
		offset = vimNextWordEnd(b.text, offset)
	case "E":
		offset = vimNextWORDEnd(b.text, offset)
	case "0":
		offset, _ = vimLineBounds(b.text, line)
	case "^":
		start, end := vimLineBounds(b.text, line)
		for offset = start; offset < end && (b.text[offset] == ' ' || b.text[offset] == '\t'); offset++ {
		}
	case "$":
		_, end := vimLineBounds(b.text, line)
		offset = end
		if !insertAtLineEnd && end > 0 && b.text[end-1] != '\n' {
			offset = vimPreviousRune(b.text, end)
		}
	case "G":
		offset = vimFirstNonblank(b.text, len(indexLines(b.text))-1)
	case "gg":
		offset = vimFirstNonblank(b.text, 0)
	case "ge":
		offset = vimPreviousWordEnd(b.text, offset)
	case "gE":
		offset = vimPreviousWORDEnd(b.text, offset)
	}
	position := editor.Position(index.Position(offset))
	if mode == "visual-block" {
		b.vimVisualHead = position
		w.vimUpdateBlockSelection(b)
		return
	}
	if strings.HasPrefix(mode, "visual") {
		selection.Head = position
	} else {
		selection.Anchor, selection.Head = position, position
	}
	b.ref.SetSelections([]editor.Selection{selection})
}

func (w *workbench) vimStartBlockSelection(b *buffer) {
	selections := b.ref.Selections()
	if len(selections) == 0 {
		return
	}
	position := selections[len(selections)-1].Head
	b.vimVisualAnchor = position
	b.vimVisualHead = position
	b.vimMode.Set("visual-block")
	w.vimUpdateBlockSelection(b)
}

func (w *workbench) vimUpdateBlockSelection(b *buffer) {
	selections := vimBlockSelections(b.text, b.vimVisualAnchor, b.vimVisualHead)
	if len(selections) > 1 {
		firstLine := min(b.vimVisualAnchor.Line, b.vimVisualHead.Line)
		active := b.vimVisualHead.Line - firstLine
		if active >= 0 && active < len(selections)-1 {
			selection := selections[active]
			copy(selections[active:], selections[active+1:])
			selections[len(selections)-1] = selection
		}
	}
	b.ref.SetSelections(selections)
}

func vimBlockSelections(text string, anchor, head editor.Position) []editor.Selection {
	index := workspace.IndexText(text)
	firstLine, lastLine := min(anchor.Line, head.Line), max(anchor.Line, head.Line)
	firstColumn, lastColumn := min(anchor.Column, head.Column), max(anchor.Column, head.Column)
	selections := make([]editor.Selection, 0, lastLine-firstLine+1)
	for line := firstLine; line <= lastLine; line++ {
		start := index.Offset(workspace.Position{Line: line, Column: firstColumn})
		end := index.Offset(workspace.Position{Line: line, Column: lastColumn})
		_, lineEnd := vimLineBounds(text, line)
		if end < lineEnd {
			end = vimNextRune(text, end)
		}
		startPosition := editor.Position(index.Position(start))
		endPosition := editor.Position(index.Position(max(start, end)))
		selection := editor.Selection{Anchor: startPosition, Head: endPosition}
		if head.Column < anchor.Column {
			selection.Anchor, selection.Head = endPosition, startPosition
		}
		selections = append(selections, selection)
	}
	return selections
}

func (w *workbench) vimOpenLine(b *buffer, above bool) {
	selections := b.ref.Selections()
	if len(selections) == 0 {
		return
	}
	index := workspace.IndexText(b.text)
	caret := index.Offset(workspace.Position(selections[len(selections)-1].Head))
	start, end := vimLineBounds(b.text, selections[len(selections)-1].Head.Line)
	insertAt, text := end, "\n"
	if above {
		insertAt, text = start, "\n"
	}
	after := b.text[:insertAt] + text + b.text[insertAt:]
	if above {
		caret = start
	} else if end < len(b.text) && b.text[end] == '\n' {
		caret = end + 1
	} else {
		caret = end + 1
	}
	b.ref.Edit([]editor.Edit{{Range: editor.Range{Start: editor.Position(index.Position(insertAt)), End: editor.Position(index.Position(insertAt))}, Text: text}})
	w.vimSetCaret(b, after, caret)
}

func (w *workbench) vimExitMode(b *buffer) {
	b.vimRegister = ""
	b.vimRegisterInput.Set(false)
	b.vimMacroPending = false
	if b.vimMode.Get() == "visual-block" {
		position := b.vimVisualHead
		b.ref.SetSelections([]editor.Selection{{Anchor: position, Head: position}})
		b.vimVisualAnchor = editor.Position{}
		b.vimVisualHead = editor.Position{}
		b.vimPending = ""
		b.vimMode.Set("normal")
		return
	}
	if b.vimMode.Get() == "insert" {
		w.vimFinishInsert(b)
	}
	selections := b.ref.Selections()
	if len(selections) > 0 {
		selection := selections[len(selections)-1]
		position := selection.Head
		if b.vimMode.Get() == "insert" {
			index := workspace.IndexText(b.text)
			offset := index.Offset(workspace.Position(position))
			start, _ := vimLineBounds(b.text, position.Line)
			if offset > start {
				position = editor.Position(index.Position(vimPreviousRune(b.text, offset)))
			}
		}
		selection.Anchor, selection.Head = position, position
		b.ref.SetSelections([]editor.Selection{selection})
	}
	b.vimPending = ""
	b.vimMode.Set("normal")
}

func (w *workbench) vimDeleteSelection(b *buffer, yank bool) bool {
	if b.vimMode.Get() == "visual-block" {
		return w.vimDeleteBlockSelection(b, yank)
	}
	selections := b.ref.Selections()
	if len(selections) == 0 {
		return false
	}
	index := workspace.IndexText(b.text)
	start, end := smartSelectionOffsets(index, selections[len(selections)-1])
	yankStart := start
	linewise := b.vimMode.Get() == "visual-line"
	if linewise && end == len(b.text) && start > 0 {
		start = vimPreviousRune(b.text, start)
	}
	if start == end {
		end = vimNextRune(b.text, end)
	}
	if start == end {
		w.vimExitMode(b)
		return false
	}
	if yank {
		w.vimStoreRegister(b, vim.Delete, vim.Register{Text: b.text[yankStart:end], Linewise: linewise})
	}
	after := b.text[:start] + b.text[end:]
	b.ref.Edit([]editor.Edit{{Range: editor.Range{Start: editor.Position(index.Position(start)), End: editor.Position(index.Position(end))}}})
	w.vimSetCaret(b, after, start)
	if strings.HasPrefix(b.vimMode.Get(), "visual") {
		b.vimMode.Set("normal")
	}
	return true
}

func (w *workbench) vimDeleteBlockSelection(b *buffer, yank bool) bool {
	selections := vimBlockSelections(b.text, b.vimVisualAnchor, b.vimVisualHead)
	if len(selections) == 0 {
		w.vimExitMode(b)
		return false
	}
	index := workspace.IndexText(b.text)
	parts := make([]string, len(selections))
	edits := make([]editor.Edit, 0, len(selections))
	for i, selection := range selections {
		start, end := smartSelectionOffsets(index, selection)
		parts[i] = b.text[start:end]
		if start < end {
			edits = append(edits, editor.Edit{Range: editor.Range{
				Start: editor.Position(index.Position(start)),
				End:   editor.Position(index.Position(end)),
			}})
		}
	}
	if len(edits) == 0 {
		w.vimExitMode(b)
		return false
	}
	if yank {
		w.vimStoreRegister(b, vim.Delete, vim.Register{Text: strings.Join(parts, "\n"), Blockwise: true})
	}
	updated := b.text
	for i := len(selections) - 1; i >= 0; i-- {
		start, end := smartSelectionOffsets(index, selections[i])
		if start < end {
			updated = updated[:start] + updated[end:]
		}
	}
	line := min(b.vimVisualAnchor.Line, b.vimVisualHead.Line)
	column := min(b.vimVisualAnchor.Column, b.vimVisualHead.Column)
	caret := index.Offset(workspace.Position{Line: line, Column: column})
	b.ref.Edit(edits)
	w.vimSetCaret(b, updated, caret)
	return true
}

func (w *workbench) vimDeleteLine(b *buffer) {
	selections := b.ref.Selections()
	if len(selections) == 0 {
		return
	}
	line := selections[len(selections)-1].Head.Line
	start, end := vimLineBounds(b.text, line)
	yankStart := start
	if end < len(b.text) {
		end++
	} else if start > 0 {
		start = vimPreviousRune(b.text, start)
	}
	w.vimStoreRegister(b, vim.Delete, vim.Register{Text: b.text[yankStart:end], Linewise: true})
	after := b.text[:start] + b.text[end:]
	b.ref.Edit([]editor.Edit{{Range: editor.Range{Start: editor.Position(workspace.IndexText(b.text).Position(start)), End: editor.Position(workspace.IndexText(b.text).Position(end))}}})
	w.vimSetCaret(b, after, min(start, len(after)))
}

func (w *workbench) vimYankLineAtCaret(b *buffer) {
	selections := b.ref.Selections()
	if len(selections) == 0 {
		return
	}
	start, end := vimLineBounds(b.text, selections[len(selections)-1].Head.Line)
	if end < len(b.text) {
		end++
	}
	w.vimStoreRegister(b, vim.Yank, vim.Register{Text: b.text[start:end], Linewise: true})
}

func (w *workbench) vimChangeLine(b *buffer) {
	selections := b.ref.Selections()
	if len(selections) == 0 {
		return
	}
	start, end := vimLineBounds(b.text, selections[len(selections)-1].Head.Line)
	w.vimStoreRegister(b, vim.Change, vim.Register{Text: b.text[start:end], Linewise: true})
	after := b.text[:start] + b.text[end:]
	index := workspace.IndexText(b.text)
	b.ref.Edit([]editor.Edit{{Range: editor.Range{Start: editor.Position(index.Position(start)), End: editor.Position(index.Position(end))}}})
	w.vimSetCaret(b, after, start)
	w.vimEnterInsert(b)
}

func (w *workbench) vimDeleteWord(b *buffer) {
	selections := b.ref.Selections()
	if len(selections) == 0 {
		return
	}
	index := workspace.IndexText(b.text)
	start := index.Offset(workspace.Position(selections[len(selections)-1].Head))
	end := vimNextWord(b.text, start)
	if end <= start {
		end = vimNextRune(b.text, start)
	}
	w.vimStoreRegister(b, vim.Delete, vim.Register{Text: b.text[start:end]})
	after := b.text[:start] + b.text[end:]
	b.ref.Edit([]editor.Edit{{Range: editor.Range{Start: editor.Position(index.Position(start)), End: editor.Position(index.Position(end))}}})
	w.vimSetCaret(b, after, start)
}

func (w *workbench) vimPasteYank(b *buffer, value vim.Register, after bool) {
	if value.Text == "" && !value.Linewise && !value.Blockwise {
		return
	}
	if value.Blockwise {
		w.vimPasteBlock(b, value, after)
		return
	}
	selections := b.ref.Selections()
	if len(selections) == 0 {
		return
	}
	index := workspace.IndexText(b.text)
	offset := index.Offset(workspace.Position(selections[len(selections)-1].Head))
	pasteText := value.Text
	if value.Linewise {
		start, end := vimLineBounds(b.text, selections[len(selections)-1].Head.Line)
		if !strings.HasSuffix(pasteText, "\n") {
			pasteText += "\n"
		}
		if after {
			offset = end
			if offset < len(b.text) && b.text[offset] == '\n' {
				offset++
			} else if end > start && b.text[end-1] != '\n' {
				pasteText = "\n" + pasteText
			}
		} else {
			offset = start
		}
	} else if after {
		offset = vimNextRune(b.text, offset)
	}
	updated := b.text[:offset] + pasteText + b.text[offset:]
	index = workspace.IndexText(b.text)
	b.ref.Edit([]editor.Edit{{Range: editor.Range{Start: editor.Position(index.Position(offset)), End: editor.Position(index.Position(offset))}, Text: pasteText}})
	caret := vimPreviousRune(updated, offset+len(pasteText))
	if value.Linewise && strings.HasSuffix(pasteText, "\n") {
		caret = max(offset, vimPreviousRune(updated, caret))
	}
	w.vimSetCaret(b, updated, caret)
}

func (w *workbench) vimPasteBlock(b *buffer, value vim.Register, after bool) {
	selections := b.ref.Selections()
	if len(selections) == 0 {
		return
	}
	index := workspace.IndexText(b.text)
	position := selections[len(selections)-1].Head
	offset := index.Offset(workspace.Position(position))
	if after {
		offset = vimNextRune(b.text, offset)
		position = editor.Position(index.Position(offset))
	}
	parts := strings.Split(value.Text, "\n")
	lineCount := len(indexLines(b.text))
	var insertions []editor.Edit
	var appendParts []string
	for row, part := range parts {
		line := position.Line + row
		if line >= lineCount {
			appendParts = append(appendParts, part)
			continue
		}
		if part == "" {
			continue
		}
		at := index.Offset(workspace.Position{Line: line, Column: position.Column})
		atPosition := editor.Position(index.Position(at))
		insertions = append(insertions, editor.Edit{Range: editor.Range{Start: atPosition, End: atPosition}, Text: part})
	}
	if len(appendParts) > 0 {
		text := "\n" + strings.Join(appendParts, "\n")
		end := editor.Position(index.Position(len(b.text)))
		if len(insertions) > 0 && insertions[len(insertions)-1].Range.Start == end {
			insertions[len(insertions)-1].Text += text
		} else {
			insertions = append(insertions, editor.Edit{Range: editor.Range{Start: end, End: end}, Text: text})
		}
	}
	if len(insertions) == 0 {
		return
	}
	updated := b.text
	for i := len(insertions) - 1; i >= 0; i-- {
		start := index.Offset(workspace.Position(insertions[i].Range.Start))
		updated = updated[:start] + insertions[i].Text + updated[start:]
	}
	b.ref.Edit(insertions)
	w.vimSetCaret(b, updated, offset)
}

func (w *workbench) vimCopySelection(cx *core.Scope, b *buffer, clipboard bool) {
	if b.vimMode.Get() == "visual-block" {
		selections := vimBlockSelections(b.text, b.vimVisualAnchor, b.vimVisualHead)
		parts := make([]string, len(selections))
		index := workspace.IndexText(b.text)
		for i, selection := range selections {
			start, end := smartSelectionOffsets(index, selection)
			parts[i] = b.text[start:end]
		}
		value := vim.Register{Text: strings.Join(parts, "\n"), Blockwise: true}
		w.vimStoreRegister(b, vim.Yank, value)
		if clipboard {
			cx.SetClipboard(value.Text)
		}
		return
	}
	selections := b.ref.Selections()
	if len(selections) == 0 {
		return
	}
	index := workspace.IndexText(b.text)
	start, end := smartSelectionOffsets(index, selections[len(selections)-1])
	linewise := b.vimMode.Get() == "visual-line"
	if start < end || linewise {
		value := vim.Register{Text: b.text[start:end], Linewise: linewise}
		w.vimStoreRegister(b, vim.Yank, value)
		if clipboard {
			if value.Linewise && !strings.HasSuffix(value.Text, "\n") {
				value.Text += "\n"
			}
			cx.SetClipboard(value.Text)
		}
	}
}

func (w *workbench) vimPasteClipboard(cx *core.Scope, b *buffer) {
	version := b.version.Get()
	cx.ReadClipboard(func(text string) {
		if text == "" || b.version.Get() != version || !b.editorFocus.Get() {
			return
		}
		b.ref.Insert(text)
	})
}

func (w *workbench) vimSetCaret(b *buffer, text string, offset int) {
	index := workspace.IndexText(text)
	position := editor.Position(index.Position(min(max(offset, 0), len(text))))
	b.ref.SetSelections([]editor.Selection{{Anchor: position, Head: position}})
	b.vimVisualAnchor = editor.Position{}
	b.vimVisualHead = editor.Position{}
	b.vimMode.Set("normal")
}

func (w *workbench) vimSelectLine(b *buffer) {
	selections := b.ref.Selections()
	if len(selections) == 0 {
		return
	}
	start, end := vimLineBounds(b.text, selections[len(selections)-1].Head.Line)
	if end < len(b.text) {
		end++
	}
	index := workspace.IndexText(b.text)
	b.ref.SetSelections([]editor.Selection{{Anchor: editor.Position(index.Position(start)), Head: editor.Position(index.Position(end))}})
}

func (w *workbench) vimMoveLines(b *buffer, delta int) {
	for step := 0; step < abs(delta); step++ {
		key := "j"
		if delta < 0 {
			key = "k"
		}
		w.vimMove(b, key)
	}
}

func (w *workbench) vimChangeNumber(b *buffer, delta int) {
	selections := b.ref.Selections()
	if len(selections) == 0 {
		return
	}
	index := workspace.IndexText(b.text)
	offset := index.Offset(workspace.Position(selections[len(selections)-1].Head))
	start, end := vimNumberBounds(b.text, offset)
	if start == end {
		return
	}
	value, err := strconv.Atoi(b.text[start:end])
	if err != nil {
		return
	}
	text := strconv.Itoa(value + delta)
	updated := b.text[:start] + text + b.text[end:]
	b.ref.Edit([]editor.Edit{{Range: editor.Range{Start: editor.Position(index.Position(start)), End: editor.Position(index.Position(end))}, Text: text}})
	w.vimSetCaret(b, updated, start+len(text)-1)
}

func vimNumberBounds(text string, offset int) (int, int) {
	if offset >= len(text) {
		return offset, offset
	}
	start, end := offset, offset
	for start > 0 && text[start-1] >= '0' && text[start-1] <= '9' {
		start--
	}
	for end < len(text) && text[end] >= '0' && text[end] <= '9' {
		end++
	}
	return start, end
}

func vimLineBounds(text string, line int) (int, int) {
	index := workspace.IndexText(text)
	line = min(max(0, line), len(indexLines(text))-1)
	start := index.Offset(workspace.Position{Line: line})
	end := len(text)
	if line+1 < len(indexLines(text)) {
		end = index.Offset(workspace.Position{Line: line + 1}) - 1
	}
	return start, end
}

func indexLines(text string) []int {
	lines := []int{0}
	for offset, char := range text {
		if char == '\n' {
			lines = append(lines, offset+1)
		}
	}
	return lines
}

func vimVerticalOffset(index workspace.TextIndex, position editor.Position, delta int) int {
	line := min(max(position.Line+delta, 0), len(indexLines(index.Text))-1)
	start, end := vimLineBounds(index.Text, line)
	offset := index.Offset(workspace.Position{Line: line, Column: position.Column})
	return min(max(offset, start), end)
}

func vimPreviousRune(text string, offset int) int {
	if offset <= 0 {
		return 0
	}
	if text[offset-1] == '\n' {
		return offset - 1
	}
	_, size := utf8.DecodeLastRuneInString(text[:offset])
	return offset - size
}

func vimNextRune(text string, offset int) int {
	if offset >= len(text) || text[offset] == '\n' {
		return offset
	}
	_, size := utf8.DecodeRuneInString(text[offset:])
	return offset + size
}

func vimNextWord(text string, offset int) int {
	if offset >= len(text) {
		return len(text)
	}
	currentClass := vimWordClass(runeAt(text, offset))
	_, width := utf8.DecodeRuneInString(text[offset:])
	offset += width
	for offset < len(text) {
		class := vimWordClass(runeAt(text, offset))
		if currentClass == 0 && class != 0 {
			return offset
		}
		if currentClass != 0 && class != currentClass {
			break
		}
		_, width = utf8.DecodeRuneInString(text[offset:])
		offset += width
	}
	for offset < len(text) && vimWordClass(runeAt(text, offset)) == 0 {
		_, width = utf8.DecodeRuneInString(text[offset:])
		offset += width
	}
	return offset
}

func vimPreviousWord(text string, offset int) int {
	if offset <= 0 {
		return 0
	}
	offset = vimPreviousRune(text, offset)
	for vimWordClass(runeAt(text, offset)) == 0 {
		if offset == 0 {
			return 0
		}
		offset = vimPreviousRune(text, offset)
	}
	for offset > 0 {
		previous := vimPreviousRune(text, offset)
		if vimWordClass(runeAt(text, previous)) != vimWordClass(runeAt(text, offset)) {
			break
		}
		offset = previous
	}
	return offset
}

func vimNextWordEnd(text string, offset int) int {
	if offset >= len(text) {
		return offset
	}

	currentClass := vimWordClass(runeAt(text, offset))
	_, width := utf8.DecodeRuneInString(text[offset:])
	next := offset + width
	if currentClass != 0 && next < len(text) && vimWordClass(runeAt(text, next)) == currentClass {
		for next < len(text) && vimWordClass(runeAt(text, next)) == currentClass {
			_, width = utf8.DecodeRuneInString(text[next:])
			next += width
		}
		return vimPreviousRune(text, next)
	}

	for next < len(text) && vimWordClass(runeAt(text, next)) == 0 {
		_, width = utf8.DecodeRuneInString(text[next:])
		next += width
	}
	if next == len(text) {
		return offset
	}

	nextClass := vimWordClass(runeAt(text, next))
	for next < len(text) && vimWordClass(runeAt(text, next)) == nextClass {
		_, width = utf8.DecodeRuneInString(text[next:])
		next += width
	}
	return vimPreviousRune(text, next)
}

func vimNextWORDEnd(text string, offset int) int {
	if offset >= len(text) {
		return offset
	}

	_, width := utf8.DecodeRuneInString(text[offset:])
	next := offset + width
	for next < len(text) && unicode.IsSpace(runeAt(text, next)) {
		_, width = utf8.DecodeRuneInString(text[next:])
		next += width
	}
	if next == len(text) {
		return offset
	}
	for next < len(text) && !unicode.IsSpace(runeAt(text, next)) {
		_, width = utf8.DecodeRuneInString(text[next:])
		next += width
	}
	return vimPreviousRune(text, next)
}

func vimPreviousWordEnd(text string, offset int) int {
	return vimPreviousClassEnd(text, offset, false)
}

func vimPreviousWORDEnd(text string, offset int) int {
	return vimPreviousClassEnd(text, offset, true)
}

func vimPreviousClassEnd(text string, offset int, wordOnly bool) int {
	if offset <= 0 {
		return 0
	}

	if offset > len(text) {
		offset = len(text)
	}
	if offset < len(text) {
		currentClass := vimWordClass(runeAt(text, offset))
		if wordOnly {
			currentClass = 1
			if unicode.IsSpace(runeAt(text, offset)) {
				currentClass = 0
			}
		}
		if currentClass != 0 {
			for offset > 0 {
				previous := vimPreviousRune(text, offset)
				previousClass := vimWordClass(runeAt(text, previous))
				if wordOnly {
					previousClass = 1
					if unicode.IsSpace(runeAt(text, previous)) {
						previousClass = 0
					}
				}
				if previousClass != currentClass {
					break
				}
				offset = previous
			}
		}
	}
	for offset > 0 {
		previous := vimPreviousRune(text, offset)
		character := runeAt(text, previous)
		if wordOnly && !unicode.IsSpace(character) || !wordOnly && vimWordClass(character) != 0 {
			return previous
		}
		offset = previous
	}
	return 0
}

func vimFirstNonblank(text string, line int) int {
	start, end := vimLineBounds(text, line)
	for start < end {
		character, width := utf8.DecodeRuneInString(text[start:end])
		if !unicode.IsSpace(character) {
			break
		}
		start += width
	}
	return start
}

func runeAt(text string, offset int) rune {
	if offset < 0 || offset >= len(text) {
		return utf8.RuneError
	}
	r, _ := utf8.DecodeRuneInString(text[offset:])
	return r
}

func vimWordRune(char rune) bool {
	return char == '_' || unicode.IsLetter(char) || unicode.IsDigit(char)
}

func vimWordClass(char rune) int {
	if vimWordRune(char) {
		return 1
	}
	if unicode.IsSpace(char) {
		return 0
	}
	return 2
}

func abs(value int) int {
	if value < 0 {
		return -value
	}
	return value
}
