package workbench

import (
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/macros"
	"github.com/nativeidea-dev/nativeidea/internal/vim"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func (w *workbench) vimRegisterKeys(b *buffer) core.Node {
	return core.Show{When: b.vimRegisterInput.Get, Then: func(cx *core.Scope) core.Node {
		bind := func(binding, name string) {
			cx.OnKeyWith(binding, core.KeyOptions{When: core.KeyAlways}, func() {
				b.vimKeySequence++
				b.vimRegisterInput.Set(false)
				if b.vimMacroPending {
					b.vimMacroPending = false
					selected := name
					if selected == "@" {
						selected = b.vimMacroRegister
					}
					if selected == "." {
						b.vimMacroRegister = selected
						w.vimReplayLastInsert(b)
					} else if selected == ":" {
						b.vimMacroRegister = selected
						w.vimRepeatExCommand(b)
					}
					return
				}
				if b.vimMode.Get() == "insert" {
					w.vimReadRegister(cx, b, name, func(value vim.Register) {
						if value.Text != "" {
							b.ref.Insert(value.Text)
						}
					})
				} else {
					b.vimRegister = name
				}
			})
		}
		for _, char := range "abcdefghijklmnopqrstuvwxyz0123456789-./" {
			name := string(char)
			bind(name, name)
			if char >= 'a' && char <= 'z' {
				bind("shift+"+name, strings.ToUpper(name))
			}
		}
		for _, key := range []struct{ binding, name string }{
			{"@", "@"},
			{"\"", "\""}, {"shift+'", "\""},
			{"_", "_"}, {"shift+-", "_"},
			{":", ":"}, {"shift+;", ":"},
			{"shift+8", "*"},
			{"shift+=", "+"},
		} {
			bind(key.binding, key.name)
		}
		return core.Group{}
	}}
}

func (w *workbench) vimStoreRegister(b *buffer, operation vim.RegisterOperation, value vim.Register) {
	name := b.vimRegister
	b.vimRegister = ""
	w.vimRegisters.Push(name, operation, value)
	if w.vimClipboardRegister(name) {
		stored := w.vimRegisters.Get(name)
		w.cx.SetClipboard(stored.Text)
		if name == "" || name == "\"" {
			w.mirrorUnnamedClipboardRegisters(stored)
		}
	}
}

func (w *workbench) vimEnterInsert(b *buffer) {
	b.vimInsertRecording = true
	b.vimInsertText = ""
	b.vimInsertOrigin = caretOffset(b)
	b.vimInsertInvalid = false
	b.vimInsertReset = false
	b.vimInsertExpectSelection = false
	b.vimInsertRecorder = &macroRecorder{document: b.document, anchor: b.vimInsertOrigin}
	b.vimMode.Set("insert")
}

func (w *workbench) vimFinishInsert(b *buffer) {
	if !b.vimInsertRecording {
		return
	}
	b.vimInsertRecording = false
	hasEdits := false
	if recorder := b.vimInsertRecorder; recorder != nil && !b.vimInsertReset {
		hasEdits = slices.ContainsFunc(recorder.steps, func(step macros.Step) bool { return !step.SelectionSet })
		if hasEdits {
			w.vimInsertSteps = slices.Clone(recorder.steps)
		}
	}
	if !b.vimInsertInvalid && (hasEdits || b.vimInsertText != "") {
		w.vimRegisters.Set(".", vim.Register{Text: b.vimInsertText})
	}
	b.vimInsertRecorder = nil
	b.vimInsertText = ""
	b.vimInsertOrigin = 0
	b.vimInsertInvalid = false
	b.vimInsertReset = false
	b.vimInsertExpectSelection = false
}

func (w *workbench) vimReplayLastInsert(b *buffer) {
	if len(w.vimInsertSteps) == 0 || b == nil || b.input != nil || b.disk != nil && (b.disk.Kind != workspace.TextFile || b.disk.ReadOnly) {
		return
	}
	anchor := caretOffset(b)
	updated, finalSelection, err := macros.Replay(b.text, anchor, w.vimInsertSteps)
	if err != nil {
		return
	}
	if updated != b.text {
		b.ref.Edit([]editor.Edit{editorReplacement(b.text, updated)})
		if actual := b.ref.Value(); actual != b.text {
			w.editorChanged(b, actual)
		}
	}
	index := workspace.IndexText(updated)
	position := finalSelection.Head
	line := index.Position(position).Line
	lineStart, _ := vimLineBounds(updated, line)
	if position > lineStart {
		position = vimPreviousRune(updated, position)
	}
	caret := editor.Position(index.Position(position))
	b.ref.SetSelections([]editor.Selection{{Anchor: caret, Head: caret}})
	b.vimMode.Set("normal")
}

func (w *workbench) vimRecordInsertChange(b *buffer, before, after string) {
	if !b.vimInsertRecording {
		return
	}
	replacement := editorReplacement(before, after)
	index := workspace.IndexText(before)
	start := index.Offset(workspace.Position(replacement.Range.Start))
	end := index.Offset(workspace.Position(replacement.Range.End))
	spanStart := b.vimInsertOrigin
	spanEnd := spanStart + len(b.vimInsertText)
	if start == end {
		switch {
		case start >= spanStart && start <= spanEnd:
			relative := start - spanStart
			b.vimInsertText = b.vimInsertText[:relative] + replacement.Text + b.vimInsertText[relative:]
		case start < spanStart:
			b.vimInsertOrigin += len(replacement.Text)
			b.vimInsertInvalid = b.vimInsertInvalid || replacement.Text != ""
		case replacement.Text != "":
			b.vimInsertInvalid = true
		}
		return
	}
	if end <= spanStart {
		if end == spanStart && replacement.Text != "" {
			b.vimInsertOrigin = start
			b.vimInsertText = replacement.Text + b.vimInsertText
		} else {
			b.vimInsertOrigin += len(replacement.Text) - (end - start)
			b.vimInsertInvalid = b.vimInsertInvalid || replacement.Text != ""
		}
		return
	}
	if start >= spanEnd {
		if start == spanEnd && replacement.Text != "" {
			b.vimInsertText += replacement.Text
		} else {
			b.vimInsertInvalid = b.vimInsertInvalid || replacement.Text != ""
		}
		return
	}
	from := max(0, start-spanStart)
	to := min(len(b.vimInsertText), end-spanStart)
	b.vimInsertText = b.vimInsertText[:from] + replacement.Text + b.vimInsertText[to:]
	if start < spanStart {
		b.vimInsertOrigin = start
	}
}

func (w *workbench) vimPrepareInsertChange(b *buffer, before, after string) {
	if !b.vimInsertRecording || !b.vimInsertReset {
		return
	}
	replacement := editorReplacement(before, after)
	start := workspace.IndexText(before).Offset(workspace.Position(replacement.Range.Start))
	b.vimInsertText = ""
	b.vimInsertOrigin = start
	b.vimInsertInvalid = false
	b.vimInsertRecorder = &macroRecorder{document: b.document, anchor: start}
	b.vimInsertReset = false
	b.vimInsertExpectSelection = false
}

func (w *workbench) vimPasteRegister(cx *core.Scope, b *buffer, after bool) {
	name := b.vimRegister
	b.vimRegister = ""
	w.vimReadRegister(cx, b, name, func(value vim.Register) {
		w.vimPasteYank(b, value, after)
	})
}

func (w *workbench) vimReadRegister(cx *core.Scope, b *buffer, name string, apply func(vim.Register)) {
	if !w.vimClipboardRegister(name) {
		apply(w.vimRegisters.Get(name))
		return
	}
	path, version, sequence := b.path.Get(), b.version.Get(), b.vimKeySequence
	mode, tree := b.vimMode.Get(), w.project.Get()
	selections := b.ref.Selections()
	cx.ReadClipboard(func(text string) {
		if w.disposed || w.active.Get() != b || w.project.Get() != tree || b.path.Get() != path ||
			b.version.Get() != version || b.vimKeySequence != sequence || b.vimMode.Get() != mode ||
			!b.editorFocus.Get() || !w.vimSettings.Get().Enabled || b.composing.Get() ||
			w.openDialog.Get() != "" || w.settings != nil || !slices.Equal(selections, b.ref.Selections()) ||
			b.disk != nil && b.disk.ReadOnly {
			return
		}
		text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
		value := vim.Register{Text: text, Linewise: strings.HasSuffix(text, "\n")}
		if name == "+" || name == "*" {
			w.vimRegisters.Set(name, value)
		} else {
			w.vimRegisters.Set("\"", value)
			w.mirrorUnnamedClipboardRegisters(value)
		}
		apply(value)
	})
}

func (w *workbench) mirrorUnnamedClipboardRegisters(value vim.Register) {
	options := w.vimRC.Get().Clipboard
	if options.Unnamed {
		w.vimRegisters.Set("*", value)
	}
	if options.UnnamedPlus {
		w.vimRegisters.Set("+", value)
	}
}
