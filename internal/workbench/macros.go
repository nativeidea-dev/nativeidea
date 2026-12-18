package workbench

import (
	"crypto/rand"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/macros"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	macroStartRecordingID = "macro.startRecording"
	macroStopRecordingID  = "macro.stopRecording"
	macroPlayBackID       = "macro.playBack"
	macroPlaySavedID      = "macro.playSaved"
	macroEditID           = "macro.edit"
)

type macroRecorder struct {
	document *document
	anchor   int
	steps    []macros.Step
}

func (w *workbench) macroActions(editorRequired, editableRequired func(locales.Messages) string) actionCatalog {
	return actionCatalog{
		{id: macroStartRecordingID, label: locales.Messages.MacroStartRecording, menu: locales.Messages.EditMenu,
			reason: func(tr locales.Messages) string {
				if w.macroRecording.Get() {
					return tr.MacroAlreadyRecording()
				}
				return editableRequired(tr)
			}, run: w.startMacroRecording},
		{id: macroStopRecordingID, label: locales.Messages.MacroStopRecording, menu: locales.Messages.EditMenu,
			reason: func(tr locales.Messages) string {
				if !w.macroRecording.Get() {
					return tr.MacroNotRecording()
				}
				return ""
			}, run: w.stopMacroRecording},
		{id: macroPlayBackID, label: locales.Messages.MacroPlayBack, menu: locales.Messages.EditMenu,
			reason: func(tr locales.Messages) string {
				if w.macroRecording.Get() || w.macroPlayback {
					return tr.MacroUnavailableWhileRecording()
				}
				if _, exists := macros.ByID(w.macroSettings.Get(), w.macroSettings.Get().LastID); !exists {
					return tr.MacroNoSavedMacros()
				}
				return editableRequired(tr)
			}, run: w.playLastMacro},
		{id: macroPlaySavedID, label: locales.Messages.MacroPlaySaved, menu: locales.Messages.EditMenu,
			reason: func(tr locales.Messages) string {
				if w.macroRecording.Get() || w.macroPlayback {
					return tr.MacroUnavailableWhileRecording()
				}
				if len(w.macroSettings.Get().Items) == 0 {
					return tr.MacroNoSavedMacros()
				}
				return editableRequired(tr)
			}, run: w.showSavedMacros},
		{id: macroEditID, label: locales.Messages.MacroEdit, menu: locales.Messages.EditMenu,
			run: func() { w.showSettingsPage(macrosSettingsPage) }},
	}
}

func (w *workbench) startMacroRecording() {
	if w.macroRecording.Get() {
		return
	}
	b := w.active.Get()
	if b == nil || b.input != nil || b.disk != nil && (b.disk.Kind != workspace.TextFile || b.disk.ReadOnly) {
		return
	}
	w.macroRecorder = &macroRecorder{document: b.document, anchor: caretOffset(b)}
	w.macroRecording.Set(true)
}

func (w *workbench) stopMacroRecording() {
	recorder := w.macroRecorder
	if !w.macroRecording.Get() || recorder == nil {
		return
	}
	if len(recorder.steps) == 0 {
		w.macroRecorder = nil
		w.macroRecording.Set(false)
		if tree := w.project.Get(); tree != nil {
			w.notify(tree, icons.Info, locales.Macro(w.cx), locales.MacroNothingRecorded(w.cx))
		}
		return
	}
	settings := macros.NormalizeSettings(w.macroSettings.Get())
	item := macros.Macro{ID: rand.Text(), Name: macros.NextName(settings), Steps: recorder.steps}
	settings = macros.Save(settings, item)
	if err := w.macroSettings.Set(settings); err != nil {
		w.storeSetting(err)
		return
	}
	w.macroRecorder = nil
	w.macroRecording.Set(false)
	if tree := w.project.Get(); tree != nil {
		w.notify(tree, icons.Info, locales.Macro(w.cx), locales.MacroRecorded(w.cx, item.Name))
	}
}

func (w *workbench) recordMacroEdit(source *buffer, before, after string) {
	recorder := w.macroRecorder
	if recorder != nil && w.macroRecording.Get() && !w.macroPlayback && source.document == recorder.document && before != after {
		recordMacroEditStep(recorder, before, after)
	}
	if source.vimInsertRecording && source.vimInsertRecorder != nil && !w.macroPlayback {
		recordMacroEditStep(source.vimInsertRecorder, before, after)
		source.vimInsertExpectSelection = true
	}
}

func recordMacroEditStep(recorder *macroRecorder, before, after string) {
	replacement := editorReplacement(before, after)
	index := workspace.IndexText(before)
	start := index.Offset(workspace.Position(replacement.Range.Start))
	end := index.Offset(workspace.Position(replacement.Range.End))
	recorder.steps = append(recorder.steps, macros.Step{Start: start - recorder.anchor, End: end - recorder.anchor, Text: replacement.Text})
	recorder.anchor = macros.RebaseAnchor(recorder.anchor, start, end, len(replacement.Text))
}

func (w *workbench) recordMacroSelection(source *buffer, selections []editor.Selection) {
	insertSelectionExpected := source.vimInsertExpectSelection
	source.vimInsertExpectSelection = false
	if source.vimInsertRecording && source.vimInsertRecorder != nil && !w.macroPlayback && !insertSelectionExpected && source.document == source.vimInsertRecorder.document && len(selections) > 0 {
		index := workspace.IndexText(source.text)
		selection := selections[len(selections)-1]
		anchor := index.Offset(workspace.Position(selection.Anchor))
		head := index.Offset(workspace.Position(selection.Head))
		if anchor != source.vimInsertRecorder.anchor || head != source.vimInsertRecorder.anchor {
			source.vimInsertReset = true
		}
	}
	recorder := w.macroRecorder
	if recorder != nil && w.macroRecording.Get() && !w.macroPlayback && source.document == recorder.document && len(selections) != 0 {
		recordMacroSelectionStep(recorder, source, selections)
	}
	if source.vimInsertRecording && source.vimInsertRecorder != nil && !w.macroPlayback && !insertSelectionExpected && len(selections) != 0 {
		recordMacroSelectionStep(source.vimInsertRecorder, source, selections)
	}
}

func recordMacroSelectionStep(recorder *macroRecorder, source *buffer, selections []editor.Selection) {
	if source.document != recorder.document || len(selections) == 0 {
		return
	}
	index := workspace.IndexText(source.text)
	selection := selections[len(selections)-1]
	anchor := index.Offset(workspace.Position(selection.Anchor))
	head := index.Offset(workspace.Position(selection.Head))
	if anchor == recorder.anchor && head == recorder.anchor {
		return
	}
	recorder.steps = append(recorder.steps, macros.Step{
		SelectionSet: true, SelectionAnchor: anchor - recorder.anchor, SelectionHead: head - recorder.anchor,
	})
	recorder.anchor = head
}

func (w *workbench) playLastMacro() {
	settings := w.macroSettings.Get()
	item, exists := macros.ByID(settings, settings.LastID)
	if exists {
		w.playMacro(item)
	}
}

func (w *workbench) showSavedMacros() {
	items := w.savedMacroMenuItems()
	if len(items) == 0 {
		return
	}
	at := core.Point{}
	if b := w.active.Get(); b != nil {
		if caret, ok := b.ref.CaretBounds(); ok {
			at = caret.Page.Origin
		}
	}
	showPopupMenu(w.cx, items, at, nil)
}

func (w *workbench) savedMacroMenuItems() []desktop.MenuItem {
	settings := macros.NormalizeSettings(w.macroSettings.Get())
	items := make([]desktop.MenuItem, 0, len(settings.Items))
	for _, item := range settings.Items {
		item := item
		items = append(items, desktop.MenuItem{Label: item.Name, OnSelect: func() { w.playMacro(item) }})
	}
	return items
}

func (w *workbench) playMacro(item macros.Macro) {
	b := w.active.Get()
	if b == nil || w.macroRecording.Get() || w.macroPlayback || b.input != nil || b.disk != nil && (b.disk.Kind != workspace.TextFile || b.disk.ReadOnly) {
		return
	}
	anchor := caretOffset(b)
	updated, finalSelection, err := macros.Replay(b.text, anchor, item.Steps)
	if err != nil {
		if tree := w.project.Get(); tree != nil {
			w.notify(tree, icons.Warning, locales.Macro(w.cx), locales.MacroPlaybackFailed(w.cx, err.Error()))
		}
		return
	}
	if updated != b.text {
		w.macroPlayback = true
		b.ref.Edit([]editor.Edit{editorReplacement(b.text, updated)})
		if actual := b.ref.Value(); actual != b.text {
			w.editorChanged(b, actual)
		}
		w.macroPlayback = false
	}
	index := workspace.IndexText(updated)
	b.ref.SetSelections([]editor.Selection{{
		Anchor: editor.Position(index.Position(finalSelection.Anchor)), Head: editor.Position(index.Position(finalSelection.Head)),
	}})
}
