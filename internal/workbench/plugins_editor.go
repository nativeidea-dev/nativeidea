package workbench

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"unicode/utf8"

	baseeditor "github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nativeext"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea-plugin-sdk/pkg/pluginapi"
)

type pluginKeyInterceptor struct {
	pluginID         string
	id               string
	capturePrintable bool
	insertKeys       []string
	cb               *nativeext.Callback
}

type pluginHighlightSet struct {
	pluginID   string
	namespace  string
	documentID string
	ranges     []pluginapi.EditorHighlightRange
	gen        uint64
}

type pluginPromptState struct {
	pluginID    string
	id          string
	buffer      *buffer
	prefix      string
	placeholder string
	cb          *nativeext.Callback
	gen         uint64
}

type pluginDiagnosticSet struct {
	pluginID string
	path     string
	items    []baseeditor.Diagnostic
	gen      uint64
}

type pluginEditorState struct {
	interceptors   []*pluginKeyInterceptor
	interceptorRev *core.Signal[uint64]

	caretShape    *core.Signal[string]
	caretPluginID string
	caretGen      uint64

	highlights    map[string]pluginHighlightSet
	highlightsRev *core.Signal[uint64]
	nextGen       uint64

	diagnostics    map[string]pluginDiagnosticSet
	diagnosticsRev *core.Signal[uint64]

	prompt       *core.Signal[*pluginPromptState]
	promptText   *core.Signal[string]
	promptError  *core.Signal[string]
	promptRef    core.Ref
	lastClipText string
}

func newPluginEditorState(cx *core.Scope) *pluginEditorState {
	return &pluginEditorState{
		interceptorRev: core.NewSignal[uint64](cx, 0),
		caretShape:     core.NewSignal(cx, ""),
		highlights:     make(map[string]pluginHighlightSet),
		highlightsRev:  core.NewSignal[uint64](cx, 0),
		diagnostics:    make(map[string]pluginDiagnosticSet),
		diagnosticsRev: core.NewSignal[uint64](cx, 0),
		prompt:         core.NewSignal[*pluginPromptState](cx, nil),
		promptText:     core.NewSignal(cx, ""),
		promptError:    core.NewSignal(cx, ""),
	}
}

func (s *pluginEditorState) reset() {
	s.interceptors = nil
	s.interceptorRev.Update(func(n uint64) uint64 { return n + 1 })
	s.caretShape.Set("")
	s.caretPluginID = ""
	s.highlights = make(map[string]pluginHighlightSet)
	s.highlightsRev.Update(func(n uint64) uint64 { return n + 1 })
	s.diagnostics = make(map[string]pluginDiagnosticSet)
	s.diagnosticsRev.Update(func(n uint64) uint64 { return n + 1 })
	s.prompt.Set(nil)
	s.promptText.Set("")
	s.promptError.Set("")
}

func (s *pluginEditorState) activeInterceptor() *pluginKeyInterceptor {
	if s == nil || len(s.interceptors) == 0 {
		return nil
	}
	return s.interceptors[len(s.interceptors)-1]
}

func (w *workbench) hasPluginKeyInterceptor() bool {
	if w == nil || w.plugins == nil || w.plugins.editor == nil {
		return false
	}
	w.plugins.editor.interceptorRev.Get()
	return len(w.plugins.editor.interceptors) > 0
}

func (w *workbench) pluginCaretShape() string {
	if w == nil || w.plugins == nil || w.plugins.editor == nil {
		return ""
	}
	return w.plugins.editor.caretShape.Get()
}

func (ph *pluginHost) registerEditorServices(opts nativeext.ServiceOptions) {
	// 1. registerKeyInterceptor
	_ = ph.host.RegisterService(pluginapi.ServiceEditor, pluginapi.MethodEditorRegisterKeyInterceptor, opts,
		func(sctx *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.RegisterKeyInterceptorRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, fmt.Errorf("invalid registerKeyInterceptor payload: %w", err)
			}
			payload.ID = strings.TrimSpace(payload.ID)
			if payload.ID == "" || !req.HasCallback {
				return nil, fmt.Errorf("key interceptor requires id and callback")
			}
			var entry *pluginKeyInterceptor
			_, cb, err := sctx.BindHandle(func() {
				ph.editor.interceptors = slices.DeleteFunc(ph.editor.interceptors, func(it *pluginKeyInterceptor) bool {
					return it == entry
				})
				ph.editor.interceptorRev.Update(func(n uint64) uint64 { return n + 1 })
			})
			if err != nil {
				return nil, err
			}
			entry = &pluginKeyInterceptor{
				pluginID:         req.ExtensionID,
				id:               payload.ID,
				capturePrintable: payload.CapturePrintable,
				insertKeys:       normalizePluginInsertKeys(payload.InsertKeys),
				cb:               cb,
			}
			// Replace any existing interceptor with the same pluginID+id.
			ph.editor.interceptors = slices.DeleteFunc(ph.editor.interceptors, func(it *pluginKeyInterceptor) bool {
				return it.pluginID == req.ExtensionID && it.id == payload.ID
			})
			ph.editor.interceptors = append(ph.editor.interceptors, entry)
			ph.editor.interceptorRev.Update(func(n uint64) uint64 { return n + 1 })
			return nil, nil
		})

	// 2. setKeyInterceptorMode
	_ = ph.host.RegisterService(pluginapi.ServiceEditor, pluginapi.MethodEditorSetKeyInterceptorMode, opts,
		func(_ *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.SetKeyInterceptorModeRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, fmt.Errorf("invalid setKeyInterceptorMode payload: %w", err)
			}
			id := strings.TrimSpace(payload.ID)
			for _, it := range ph.editor.interceptors {
				if it.pluginID == req.ExtensionID && (id == "" || it.id == id) {
					changed := it.capturePrintable != payload.CapturePrintable
					it.capturePrintable = payload.CapturePrintable
					if payload.UpdateInsertKeys {
						nextKeys := normalizePluginInsertKeys(payload.InsertKeys)
						if !slices.Equal(it.insertKeys, nextKeys) {
							it.insertKeys = nextKeys
							changed = true
						}
					}
					if changed {
						ph.editor.interceptorRev.Update(func(n uint64) uint64 { return n + 1 })
					}
					return nil, nil
				}
			}
			return nil, nativeext.ErrNotFound
		})

	// 3. activeDocument
	_ = ph.host.RegisterService(pluginapi.ServiceEditor, pluginapi.MethodEditorActiveDocument, opts,
		func(_ *nativeext.ServiceContext, _ nativeext.ServiceRequest) ([]byte, error) {
			b := ph.activeTextBuffer("")
			if b == nil {
				return json.Marshal(pluginapi.ActiveDocumentResponse{HasDocument: false})
			}
			snap := snapshotBuffer(b)
			return json.Marshal(pluginapi.ActiveDocumentResponse{HasDocument: true, Document: &snap})
		})

	// 4. applyEdit
	_ = ph.host.RegisterService(pluginapi.ServiceEditor, pluginapi.MethodEditorApplyEdit, opts,
		func(_ *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.ApplyEditRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, fmt.Errorf("invalid applyEdit payload: %w", err)
			}
			b := ph.activeTextBuffer(payload.DocumentID)
			if b == nil {
				return nil, nativeext.ErrNotFound
			}
			if b.disk != nil && b.disk.ReadOnly {
				return nil, fmt.Errorf("document is read-only")
			}
			curVersion := b.version.GetUntracked()
			if payload.ExpectedVersion > 0 && curVersion != payload.ExpectedVersion {
				return nil, fmt.Errorf("document version mismatch: expected %d, got %d", payload.ExpectedVersion, curVersion)
			}
			text := b.text
			index := workspace.IndexText(text)
			edits := make([]baseeditor.Edit, 0, len(payload.Edits))
			for _, ed := range payload.Edits {
				var startPos, endPos baseeditor.Position
				if ed.StartOffsetUTF8 != nil && ed.EndOffsetUTF8 != nil {
					sOff := clampUTF8Boundary(text, *ed.StartOffsetUTF8)
					eOff := clampUTF8Boundary(text, *ed.EndOffsetUTF8)
					if eOff < sOff {
						sOff, eOff = eOff, sOff
					}
					startPos = baseeditor.Position(index.Position(sOff))
					endPos = baseeditor.Position(index.Position(eOff))
				} else if ed.Range != nil {
					sOff := index.Offset(workspace.Position{Line: ed.Range.Start.Line, Column: ed.Range.Start.Column})
					eOff := index.Offset(workspace.Position{Line: ed.Range.End.Line, Column: ed.Range.End.Column})
					if eOff < sOff {
						sOff, eOff = eOff, sOff
					}
					startPos = baseeditor.Position(index.Position(sOff))
					endPos = baseeditor.Position(index.Position(eOff))
				} else {
					return nil, fmt.Errorf("edit requires start/end UTF-8 offsets or range")
				}
				edits = append(edits, baseeditor.Edit{
					Range: baseeditor.Range{Start: startPos, End: endPos},
					Text:  ed.Text,
				})
			}
			if len(edits) > 0 {
				b.ref.Edit(edits)
				if actual := b.ref.Value(); actual != b.text {
					ph.w.editorChanged(b, actual)
				}
			}
			updatedText := b.text
			updatedIndex := workspace.IndexText(updatedText)
			if len(payload.Selections) > 0 {
				sels := clampSelections(updatedIndex, payload.Selections)
				b.ref.SetSelections(sels)
			} else if payload.CaretOffsetUTF8 != nil {
				off := clampUTF8Boundary(updatedText, *payload.CaretOffsetUTF8)
				pos := baseeditor.Position(updatedIndex.Position(off))
				b.ref.SetSelections([]baseeditor.Selection{{Anchor: pos, Head: pos}})
			}
			if payload.RevealCaret {
				if sels := b.ref.Selections(); len(sels) > 0 {
					b.ref.RevealPosition(sels[len(sels)-1].Head, false)
				}
			}
			snap := snapshotBuffer(b)
			return json.Marshal(pluginapi.ApplyEditResponse{
				Applied:          true,
				Version:          snap.Version,
				CaretOffsetUTF8:  snap.CaretOffsetUTF8,
				CaretOffsetUTF16: snap.CaretOffsetUTF16,
				Caret:            snap.Caret,
				Selections:       snap.Selections,
			})
		})

	// 5. setSelection
	_ = ph.host.RegisterService(pluginapi.ServiceEditor, pluginapi.MethodEditorSetSelection, opts,
		func(_ *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.SetSelectionRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, fmt.Errorf("invalid setSelection payload: %w", err)
			}
			b := ph.activeTextBuffer(payload.DocumentID)
			if b == nil {
				return nil, nativeext.ErrNotFound
			}
			curVersion := b.version.GetUntracked()
			if payload.ExpectedVersion > 0 && curVersion != payload.ExpectedVersion {
				return nil, fmt.Errorf("document version mismatch: expected %d, got %d", payload.ExpectedVersion, curVersion)
			}
			text := b.text
			index := workspace.IndexText(text)
			switch {
			case len(payload.Selections) > 0:
				b.ref.SetSelections(clampSelections(index, payload.Selections))
			case payload.AnchorOffsetUTF8 != nil && payload.HeadOffsetUTF8 != nil:
				aOff := clampUTF8Boundary(text, *payload.AnchorOffsetUTF8)
				hOff := clampUTF8Boundary(text, *payload.HeadOffsetUTF8)
				b.ref.SetSelections([]baseeditor.Selection{{
					Anchor: baseeditor.Position(index.Position(aOff)),
					Head:   baseeditor.Position(index.Position(hOff)),
				}})
			case payload.CaretOffsetUTF8 != nil:
				off := clampUTF8Boundary(text, *payload.CaretOffsetUTF8)
				pos := baseeditor.Position(index.Position(off))
				b.ref.SetSelections([]baseeditor.Selection{{Anchor: pos, Head: pos}})
			default:
				return nil, fmt.Errorf("setSelection requires selections or caret offsets")
			}
			if payload.RevealCaret {
				if sels := b.ref.Selections(); len(sels) > 0 {
					b.ref.RevealPosition(sels[len(sels)-1].Head, false)
				}
			}
			snap := snapshotBuffer(b)
			return json.Marshal(pluginapi.SetSelectionResponse{
				Version:          snap.Version,
				CaretOffsetUTF8:  snap.CaretOffsetUTF8,
				CaretOffsetUTF16: snap.CaretOffsetUTF16,
				Caret:            snap.Caret,
				Selections:       snap.Selections,
			})
		})

	// 6. setCaretShape
	_ = ph.host.RegisterService(pluginapi.ServiceEditor, pluginapi.MethodEditorSetCaretShape, opts,
		func(sctx *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.SetCaretShapeRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, fmt.Errorf("invalid setCaretShape payload: %w", err)
			}
			shape := strings.ToLower(strings.TrimSpace(payload.Shape))
			switch shape {
			case "", pluginapi.CaretShapeBeam, pluginapi.CaretShapeBlock, pluginapi.CaretShapeUnderline:
			default:
				return nil, fmt.Errorf("unsupported caret shape %q", payload.Shape)
			}
			ph.editor.nextGen++
			gen := ph.editor.nextGen
			if _, _, err := sctx.BindHandle(func() {
				if ph.editor.caretPluginID == req.ExtensionID && ph.editor.caretGen == gen {
					ph.editor.caretShape.Set("")
					ph.editor.caretPluginID = ""
				}
			}); err != nil {
				return nil, err
			}
			ph.editor.caretPluginID = req.ExtensionID
			ph.editor.caretGen = gen
			ph.editor.caretShape.Set(shape)
			return nil, nil
		})

	// 7. setHighlights
	_ = ph.host.RegisterService(pluginapi.ServiceEditor, pluginapi.MethodEditorSetHighlights, opts,
		func(sctx *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.SetHighlightsRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, fmt.Errorf("invalid setHighlights payload: %w", err)
			}
			ns := strings.TrimSpace(payload.Namespace)
			if ns == "" {
				ns = "default"
			}
			key := req.ExtensionID + ":" + ns
			ph.editor.nextGen++
			gen := ph.editor.nextGen
			if _, _, err := sctx.BindHandle(func() {
				if cur, ok := ph.editor.highlights[key]; ok && cur.gen == gen {
					delete(ph.editor.highlights, key)
					ph.editor.highlightsRev.Update(func(n uint64) uint64 { return n + 1 })
				}
			}); err != nil {
				return nil, err
			}
			if len(payload.Ranges) == 0 {
				delete(ph.editor.highlights, key)
			} else {
				ph.editor.highlights[key] = pluginHighlightSet{
					pluginID:   req.ExtensionID,
					namespace:  ns,
					documentID: strings.TrimSpace(payload.DocumentID),
					ranges:     slices.Clone(payload.Ranges),
					gen:        gen,
				}
			}
			ph.editor.highlightsRev.Update(func(n uint64) uint64 { return n + 1 })
			return nil, nil
		})

	// 8. executeAction
	_ = ph.host.RegisterService(pluginapi.ServiceEditor, pluginapi.MethodEditorExecuteAction, opts,
		func(_ *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.ExecuteActionRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, fmt.Errorf("invalid executeAction payload: %w", err)
			}
			id := strings.TrimSpace(payload.ActionID)
			if id == "" {
				return nil, fmt.Errorf("executeAction requires action_id")
			}
			if mapped, ok := ideaKeymapActions[id]; ok {
				id = mapped
			}
			if !slices.ContainsFunc(ph.w.actions, func(a workbenchAction) bool { return a.id == id }) {
				return json.Marshal(pluginapi.ExecuteActionResponse{Executed: false, ActionID: id})
			}
			scope := strings.TrimSpace(payload.Scope)
			if scope == "" {
				scope = "editor"
			}
			ok := ph.w.runActionIn(id, scope)
			return json.Marshal(pluginapi.ExecuteActionResponse{Executed: ok, ActionID: id})
		})

	// 9. documentCommand
	_ = ph.host.RegisterService(pluginapi.ServiceEditor, pluginapi.MethodEditorDocumentCommand, opts,
		func(_ *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.DocumentCommandRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, fmt.Errorf("invalid documentCommand payload: %w", err)
			}
			b := ph.w.active.Get()
			switch strings.TrimSpace(payload.Command) {
			case pluginapi.DocCmdSave:
				if b == nil {
					return json.Marshal(pluginapi.DocumentCommandResponse{OK: false, Message: "no active document"})
				}
				ph.w.saveActive()
				return json.Marshal(pluginapi.DocumentCommandResponse{OK: true})
			case pluginapi.DocCmdSaveAll:
				ph.w.saveAll()
				return json.Marshal(pluginapi.DocumentCommandResponse{OK: true})
			case pluginapi.DocCmdClose:
				if b == nil {
					return json.Marshal(pluginapi.DocumentCommandResponse{OK: false, Message: "no active document"})
				}
				ph.w.runTabAction(closeTabID, b)
				return json.Marshal(pluginapi.DocumentCommandResponse{OK: true})
			case pluginapi.DocCmdCloseAll:
				ok := ph.w.runActionIn(closeAllTabsID, "editor")
				return json.Marshal(pluginapi.DocumentCommandResponse{OK: ok})
			case pluginapi.DocCmdSaveAndClose:
				if b == nil {
					return json.Marshal(pluginapi.DocumentCommandResponse{OK: false, Message: "no active document"})
				}
				ph.w.saveBeforeClose(ph.w.allTabs(), func(saved bool) {
					if saved && !ph.w.disposed {
						ph.w.runTabAction(closeTabID, b)
					}
				})
				return json.Marshal(pluginapi.DocumentCommandResponse{OK: true})
			case pluginapi.DocCmdUndo:
				if b == nil {
					return json.Marshal(pluginapi.DocumentCommandResponse{OK: false})
				}
				ph.w.editorHistory(b, baseeditor.Undo)
				return json.Marshal(pluginapi.DocumentCommandResponse{OK: true})
			case pluginapi.DocCmdRedo:
				if b == nil {
					return json.Marshal(pluginapi.DocumentCommandResponse{OK: false})
				}
				ph.w.editorHistory(b, baseeditor.Redo)
				return json.Marshal(pluginapi.DocumentCommandResponse{OK: true})
			case pluginapi.DocCmdPageUp:
				if b != nil {
					b.ref.Run(baseeditor.MovePageUp)
				}
				return json.Marshal(pluginapi.DocumentCommandResponse{OK: b != nil})
			case pluginapi.DocCmdPageDown:
				if b != nil {
					b.ref.Run(baseeditor.MovePageDown)
				}
				return json.Marshal(pluginapi.DocumentCommandResponse{OK: b != nil})
			case pluginapi.DocCmdIndent:
				if b != nil {
					b.ref.Run(baseeditor.Indent)
				}
				return json.Marshal(pluginapi.DocumentCommandResponse{OK: b != nil})
			case pluginapi.DocCmdOutdent:
				if b != nil {
					b.ref.Run(baseeditor.Outdent)
				}
				return json.Marshal(pluginapi.DocumentCommandResponse{OK: b != nil})
			case pluginapi.DocCmdDeleteWordLeft:
				if b != nil {
					b.ref.Run(baseeditor.DeleteWordLeft)
				}
				return json.Marshal(pluginapi.DocumentCommandResponse{OK: b != nil})
			case pluginapi.DocCmdMoveWordLeft:
				if b != nil {
					b.ref.Run(baseeditor.MoveWordLeft)
				}
				return json.Marshal(pluginapi.DocumentCommandResponse{OK: b != nil})
			default:
				return nil, fmt.Errorf("unsupported document command %q", payload.Command)
			}
		})

	// 10. clipboard
	_ = ph.host.RegisterService(pluginapi.ServiceEditor, pluginapi.MethodEditorClipboard, opts,
		func(sctx *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.ClipboardRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, fmt.Errorf("invalid clipboard payload: %w", err)
			}
			switch strings.ToLower(strings.TrimSpace(payload.Op)) {
			case pluginapi.ClipboardOpWrite:
				ph.editor.lastClipText = payload.Text
				ph.w.cx.SetClipboard(payload.Text)
				return nil, nil
			case pluginapi.ClipboardOpRead:
				if req.HasCallback {
					_, cb, err := sctx.BindHandle(nil)
					if err != nil {
						return nil, err
					}
					ph.w.cx.ReadClipboard(func(text string) {
						ph.editor.lastClipText = text
						if ph.w.disposed || cb == nil {
							return
						}
						data, _ := json.Marshal(pluginapi.ClipboardResponse{Text: text})
						_, _ = cb.Invoke(data)
					})
					return nil, nil
				}
				ph.w.cx.ReadClipboard(func(text string) {
					ph.editor.lastClipText = text
				})
				return json.Marshal(pluginapi.ClipboardResponse{Text: ph.editor.lastClipText})
			default:
				return nil, fmt.Errorf("unsupported clipboard op %q", payload.Op)
			}
		})

	// 11. openPrompt
	_ = ph.host.RegisterService(pluginapi.ServiceEditor, pluginapi.MethodEditorOpenPrompt, opts,
		func(sctx *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.OpenPromptRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, fmt.Errorf("invalid openPrompt payload: %w", err)
			}
			b := ph.activeTextBuffer("")
			if b == nil {
				return nil, nativeext.ErrNotFound
			}
			ph.editor.nextGen++
			gen := ph.editor.nextGen
			_, cb, err := sctx.BindHandle(func() {
				if cur := ph.editor.prompt.GetUntracked(); cur != nil && cur.pluginID == req.ExtensionID && cur.gen == gen {
					ph.closePluginPrompt(true)
				}
			})
			if err != nil {
				return nil, err
			}
			st := &pluginPromptState{
				pluginID:    req.ExtensionID,
				id:          strings.TrimSpace(payload.ID),
				buffer:      b,
				prefix:      payload.Prefix,
				placeholder: payload.Placeholder,
				cb:          cb,
				gen:         gen,
			}
			ph.w.cx.Batch(func() {
				ph.editor.promptText.Set(payload.InitialValue)
				ph.editor.promptError.Set(payload.Error)
				ph.editor.prompt.Set(st)
			})
			ph.w.cx.Post(func() {
				if !ph.w.disposed && ph.editor.prompt.GetUntracked() == st && ph.w.active.Get() == b {
					ph.editor.promptRef.Focus()
				}
			})
			return nil, nil
		})

	// 12. setDiagnostics
	_ = ph.host.RegisterService(pluginapi.ServiceEditor, pluginapi.MethodEditorSetDiagnostics, opts,
		func(sctx *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.SetDiagnosticsRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, fmt.Errorf("invalid setDiagnostics payload: %w", err)
			}
			cleanPath := filepath.Clean(strings.TrimSpace(payload.Path))
			if cleanPath == "" || cleanPath == "." {
				return nil, fmt.Errorf("setDiagnostics requires a document path")
			}
			key := req.ExtensionID + "\x00" + cleanPath
			ph.editor.nextGen++
			gen := ph.editor.nextGen
			items := make([]baseeditor.Diagnostic, 0, len(payload.Diagnostics))
			for _, d := range payload.Diagnostics {
				src := strings.TrimSpace(d.Source)
				if src == "" {
					src = req.ExtensionID
				}
				items = append(items, baseeditor.Diagnostic{
					Range: baseeditor.Range{
						Start: baseeditor.Position{Line: d.Range.Start.Line, Column: d.Range.Start.Column},
						End:   baseeditor.Position{Line: d.Range.End.Line, Column: d.Range.End.Column},
					},
					Severity: pluginDiagnosticSeverity(d.Severity),
					Source:   src,
					Code:     strings.TrimSpace(d.Code),
					Message:  d.Message,
				})
			}
			if len(items) == 0 {
				delete(ph.editor.diagnostics, key)
				ph.editor.diagnosticsRev.Update(func(n uint64) uint64 { return n + 1 })
				return nil, nil
			}
			_, _, err := sctx.BindHandle(func() {
				if cur, ok := ph.editor.diagnostics[key]; ok && cur.gen == gen {
					delete(ph.editor.diagnostics, key)
					ph.editor.diagnosticsRev.Update(func(n uint64) uint64 { return n + 1 })
				}
			})
			if err != nil {
				return nil, err
			}
			ph.editor.diagnostics[key] = pluginDiagnosticSet{
				pluginID: req.ExtensionID,
				path:     cleanPath,
				items:    items,
				gen:      gen,
			}
			producer := "plugin:" + req.ExtensionID
			seen := noteInspectionCodes(ph.w.inspectionSeenCodes.Get(), producer, items)
			if !reflect.DeepEqual(seen, ph.w.inspectionSeenCodes.Get()) {
				ph.w.storeSetting(ph.w.inspectionSeenCodes.Set(seen))
			}
			ph.editor.diagnosticsRev.Update(func(n uint64) uint64 { return n + 1 })
			return nil, nil
		})
}

func pluginDiagnosticSeverity(s string) baseeditor.Severity {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "error":
		return baseeditor.SeverityError
	case "warning":
		return baseeditor.SeverityWarning
	case "hint":
		return baseeditor.SeverityHint
	default:
		return baseeditor.SeverityInfo
	}
}

func (w *workbench) setPluginDiagnostics(pluginID, path string, items []baseeditor.Diagnostic) {
	if w == nil || w.plugins == nil || w.plugins.editor == nil || pluginID == "" {
		return
	}
	cleanPath := filepath.Clean(strings.TrimSpace(path))
	key := pluginID + "\x00" + cleanPath
	w.plugins.editor.nextGen++
	if len(items) == 0 {
		delete(w.plugins.editor.diagnostics, key)
	} else {
		w.plugins.editor.diagnostics[key] = pluginDiagnosticSet{
			pluginID: pluginID,
			path:     cleanPath,
			items:    slices.Clone(items),
			gen:      w.plugins.editor.nextGen,
		}
		producer := "plugin:" + pluginID
		seen := noteInspectionCodes(w.inspectionSeenCodes.Get(), producer, items)
		if !reflect.DeepEqual(seen, w.inspectionSeenCodes.Get()) {
			w.storeSetting(w.inspectionSeenCodes.Set(seen))
		}
	}
	w.plugins.editor.diagnosticsRev.Update(func(n uint64) uint64 { return n + 1 })
}

func (w *workbench) pluginDiagnosticsGrouped(path string) []struct {
	producer string
	items    []baseeditor.Diagnostic
} {
	if w == nil || w.plugins == nil || w.plugins.editor == nil || path == "" {
		return nil
	}
	w.plugins.editor.diagnosticsRev.Get()
	if len(w.plugins.editor.diagnostics) == 0 {
		return nil
	}
	clean := filepath.Clean(path)
	overrides := w.activeInspectionOverrides()
	var keys []string
	for k, set := range w.plugins.editor.diagnostics {
		if set.path == clean {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return nil
	}
	slices.Sort(keys)
	out := make([]struct {
		producer string
		items    []baseeditor.Diagnostic
	}, 0, len(keys))
	for _, k := range keys {
		set := w.plugins.editor.diagnostics[k]
		producer := "plugin:" + set.pluginID
		filtered := applyInspectionProfile(overrides, producer, set.items)
		if len(filtered) > 0 {
			out = append(out, struct {
				producer string
				items    []baseeditor.Diagnostic
			}{producer: producer, items: filtered})
		}
	}
	return out
}

func (w *workbench) pluginProblems(path string) []baseeditor.Diagnostic {
	grouped := w.pluginDiagnosticsGrouped(path)
	if len(grouped) == 0 {
		return nil
	}
	var out []baseeditor.Diagnostic
	for _, g := range grouped {
		out = append(out, g.items...)
	}
	return out
}

func (w *workbench) allPluginDiagnosticPaths() []string {
	if w == nil || w.plugins == nil || w.plugins.editor == nil {
		return nil
	}
	w.plugins.editor.diagnosticsRev.Get()
	if len(w.plugins.editor.diagnostics) == 0 {
		return nil
	}
	seen := make(map[string]bool)
	var paths []string
	for _, set := range w.plugins.editor.diagnostics {
		if set.path != "" && !seen[set.path] {
			seen[set.path] = true
			paths = append(paths, set.path)
		}
	}
	slices.Sort(paths)
	return paths
}

func (ph *pluginHost) closePluginPrompt(refocusEditor bool) {
	cur := ph.editor.prompt.GetUntracked()
	if cur == nil {
		return
	}
	b := cur.buffer
	ph.w.cx.Batch(func() {
		ph.editor.prompt.Set(nil)
		ph.editor.promptText.Set("")
		ph.editor.promptError.Set("")
	})
	if refocusEditor && b != nil && ph.w.active.Get() == b && !ph.w.disposed {
		b.ref.Focus()
	}
}

func (ph *pluginHost) activeTextBuffer(docID string) *buffer {
	b := ph.w.active.Get()
	if b == nil || b.input != nil || (b.disk != nil && b.disk.Kind != workspace.TextFile) {
		return nil
	}
	if docID != "" && bufferDocID(b) != docID {
		return nil
	}
	return b
}

func bufferDocID(b *buffer) string {
	if b == nil {
		return ""
	}
	if p := b.path.GetUntracked(); p != "" {
		return p
	}
	return fmt.Sprintf("buffer:%p", b.document)
}

func snapshotBuffer(b *buffer) pluginapi.EditorDocumentSnapshot {
	text := b.text
	index := workspace.IndexText(text)
	rawSels := b.ref.Selections()
	sels := make([]pluginapi.EditorSelection, 0, len(rawSels))
	for _, s := range rawSels {
		sels = append(sels, pluginapi.EditorSelection{
			Anchor: pluginapi.EditorPosition{Line: s.Anchor.Line, Column: s.Anchor.Column},
			Head:   pluginapi.EditorPosition{Line: s.Head.Line, Column: s.Head.Column},
		})
	}
	var head baseeditor.Position
	if len(rawSels) > 0 {
		head = rawSels[len(rawSels)-1].Head
	}
	utf8Off := index.Offset(workspace.Position(head))
	utf16Off := b.ref.PositionToOffset(head)
	return pluginapi.EditorDocumentSnapshot{
		ID:               bufferDocID(b),
		Path:             b.path.GetUntracked(),
		LanguageID:       editorLanguage(b.fileType),
		Version:          b.version.GetUntracked(),
		Text:             text,
		Encoding:         b.encoding,
		ReadOnly:         b.disk != nil && b.disk.ReadOnly,
		CaretOffsetUTF8:  utf8Off,
		CaretOffsetUTF16: utf16Off,
		Caret:            pluginapi.EditorPosition{Line: head.Line, Column: head.Column},
		Selections:       sels,
	}
}

func clampUTF8Boundary(text string, off int) int {
	if off <= 0 {
		return 0
	}
	if off >= len(text) {
		return len(text)
	}
	for off > 0 && !utf8.RuneStart(text[off]) {
		off--
	}
	return off
}

func clampSelections(index workspace.TextIndex, in []pluginapi.EditorSelection) []baseeditor.Selection {
	out := make([]baseeditor.Selection, 0, len(in))
	for _, sel := range in {
		aOff := index.Offset(workspace.Position{Line: sel.Anchor.Line, Column: sel.Anchor.Column})
		hOff := index.Offset(workspace.Position{Line: sel.Head.Line, Column: sel.Head.Column})
		out = append(out, baseeditor.Selection{
			Anchor: baseeditor.Position(index.Position(aOff)),
			Head:   baseeditor.Position(index.Position(hOff)),
		})
	}
	if len(out) == 0 {
		out = []baseeditor.Selection{{}}
	}
	return out
}

func normalizePluginInsertKeys(keys []string) []string {
	out := make([]string, 0, len(keys))
	seen := make(map[string]struct{}, len(keys))
	for _, k := range keys {
		k = strings.ToLower(strings.TrimSpace(k))
		if k == "" {
			continue
		}
		if _, ok := seen[k]; ok {
			continue
		}
		seen[k] = struct{}{}
		out = append(out, k)
	}
	return out
}

// pluginEditorKeyBinding describes one NSGo key binding routed to the single
// nativeidea.editor.v1 key interceptor callback.
type pluginEditorKeyBinding struct {
	binding string
	key     string
	text    string
	mods    pluginapi.KeyModifiers
	repeat  bool
}

var modalKeyBindings = buildModalKeyBindings()

func buildModalKeyBindings() []pluginEditorKeyBinding {
	var list []pluginEditorKeyBinding
	seen := make(map[string]struct{})
	add := func(binding, key, text string, mods pluginapi.KeyModifiers, repeat bool) {
		if _, ok := seen[binding]; ok {
			return
		}
		seen[binding] = struct{}{}
		list = append(list, pluginEditorKeyBinding{
			binding: binding,
			key:     key,
			text:    text,
			mods:    mods,
			repeat:  repeat,
		})
	}

	// Lowercase & uppercase ASCII letters.
	for c := byte('a'); c <= 'z'; c++ {
		low := string(c)
		up := strings.ToUpper(low)
		add(low, low, low, pluginapi.KeyModifiers{}, true)
		add("shift+"+low, up, up, pluginapi.KeyModifiers{Shift: true}, true)
		add("ctrl+"+low, "ctrl+"+low, "", pluginapi.KeyModifiers{Ctrl: true}, true)
	}

	// Digits and shifted US symbols.
	digitShifted := map[byte]string{
		'0': ")", '1': "!", '2': "@", '3': "#", '4': "$",
		'5': "%", '6': "^", '7': "&", '8': "*", '9': "(",
	}
	for c := byte('0'); c <= '9'; c++ {
		d := string(c)
		sh := digitShifted[c]
		add(d, d, d, pluginapi.KeyModifiers{}, true)
		add("shift+"+d, sh, sh, pluginapi.KeyModifiers{Shift: true}, false)
		add(sh, sh, sh, pluginapi.KeyModifiers{Shift: true}, false)
	}

	// Unshifted & shifted punctuation/symbols (US keyboard layout + direct symbols).
	symPairs := [][2]string{
		{"`", "~"}, {"-", "_"}, {"=", "+"}, {"[", "{"}, {"]", "}"},
		{"\\", "|"}, {";", ":"}, {"'", "\""}, {",", "<"}, {".", ">"}, {"/", "?"},
	}
	for _, pair := range symPairs {
		un, sh := pair[0], pair[1]
		add(un, un, un, pluginapi.KeyModifiers{}, true)
		add("shift+"+un, sh, sh, pluginapi.KeyModifiers{Shift: true}, true)
		add(sh, sh, sh, pluginapi.KeyModifiers{Shift: true}, true)
	}

	// Control punctuation commonly used in Vim.
	for _, ctrlKey := range []string{"[", "]", "6", "^", "/"} {
		add("ctrl+"+ctrlKey, "ctrl+"+ctrlKey, "", pluginapi.KeyModifiers{Ctrl: true}, false)
	}

	// Special / navigation keys.
	specials := []struct {
		binding string
		key     string
		text    string
		repeat  bool
	}{
		{"escape", "escape", "", false},
		{"enter", "enter", "\n", true},
		{"tab", "tab", "\t", true},
		{"space", "space", " ", true},
		{"backspace", "backspace", "", true},
		{"delete", "delete", "", true},
		{"left", "left", "", true},
		{"right", "right", "", true},
		{"up", "up", "", true},
		{"down", "down", "", true},
		{"home", "home", "", false},
		{"end", "end", "", false},
		{"pageup", "pageup", "", true},
		{"pagedown", "pagedown", "", true},
	}
	for _, sp := range specials {
		add(sp.binding, sp.key, sp.text, pluginapi.KeyModifiers{}, sp.repeat)
	}
	return list
}

func insertKeyBindingFor(spec string) pluginEditorKeyBinding {
	norm := strings.ToLower(strings.TrimSpace(spec))
	var mods pluginapi.KeyModifiers
	parts := strings.Split(norm, "+")
	base := parts[len(parts)-1]
	for _, p := range parts[:len(parts)-1] {
		switch p {
		case "ctrl", "control":
			mods.Ctrl = true
		case "shift":
			mods.Shift = true
		case "alt", "option":
			mods.Alt = true
		case "meta", "cmd", "command", "mod":
			mods.Meta = true
		}
	}
	key := norm
	text := ""
	if !mods.Ctrl && !mods.Alt && !mods.Meta && utf8.RuneCountInString(base) == 1 {
		if mods.Shift {
			key = strings.ToUpper(base)
			text = key
		} else {
			key = base
			text = base
		}
	}
	return pluginEditorKeyBinding{
		binding: norm,
		key:     key,
		text:    text,
		mods:    mods,
		repeat:  false,
	}
}

// pluginEditorKeys mounts the single-entry modal key interception bridge for
// nativeidea.editor.v1 on a text editor. While IME composition is active or a
// plugin prompt is open, no keys are intercepted.
func (w *workbench) pluginEditorKeys(cx *core.Scope, b *buffer, focused *core.Signal[bool], readOnly bool) core.Node {
	if w.plugins == nil || w.plugins.editor == nil {
		return core.Group{}
	}
	ed := w.plugins.editor
	active := func() bool {
		ed.interceptorRev.Get()
		return focused.Get() && !b.composing.Get() && ed.prompt.Get() == nil && len(ed.interceptors) > 0
	}
	return core.Show{When: active, Then: func(cx *core.Scope) core.Node {
		return core.Dynamic(func(cx *core.Scope) core.Node {
			ed.interceptorRev.Get()
			ic := ed.activeInterceptor()
			if ic == nil {
				return core.Group{}
			}
			var bindings []pluginEditorKeyBinding
			if ic.capturePrintable {
				bindings = modalKeyBindings
			} else {
				keys := ic.insertKeys
				if len(keys) == 0 {
					keys = []string{"escape", "ctrl+["}
				}
				bindings = make([]pluginEditorKeyBinding, 0, len(keys))
				for _, k := range keys {
					bindings = append(bindings, insertKeyBindingFor(k))
				}
			}
			for _, kb := range bindings {
				entry := kb
				cx.OnKeyWith(entry.binding, core.KeyOptions{When: core.KeyAlways, Repeat: entry.repeat}, func() {
					w.dispatchPluginEditorKey(b, readOnly, entry)
				})
			}
			return core.Group{}
		})
	}}
}

func (w *workbench) dispatchPluginEditorKey(b *buffer, readOnly bool, kb pluginEditorKeyBinding) {
	if w.plugins == nil || w.plugins.editor == nil {
		return
	}
	ed := w.plugins.editor
	ic := ed.activeInterceptor()
	if ic == nil || ic.cb == nil {
		return
	}
	ev := pluginapi.EditorKeyEvent{
		Key:       kb.key,
		Text:      kb.text,
		Modifiers: kb.mods,
		Repeat:    false,
		ReadOnly:  readOnly,
		Document:  snapshotBuffer(b),
	}
	payload, err := json.Marshal(ev)
	if err != nil {
		return
	}
	out, err := ic.cb.Invoke(payload)
	if err != nil || len(out) == 0 {
		return
	}
	var resp pluginapi.EditorKeyResponse
	if err := json.Unmarshal(out, &resp); err != nil {
		return
	}
	changed := false
	if resp.CapturePrintable != nil && ic.capturePrintable != *resp.CapturePrintable {
		ic.capturePrintable = *resp.CapturePrintable
		changed = true
	}
	if resp.UpdateInsertKeys {
		nextKeys := normalizePluginInsertKeys(resp.InsertKeys)
		if !slices.Equal(ic.insertKeys, nextKeys) {
			ic.insertKeys = nextKeys
			changed = true
		}
	}
	if changed {
		ed.interceptorRev.Update(func(n uint64) uint64 { return n + 1 })
	}
}

// pluginEditorHighlights converts active plugin highlight sets into NSGo editor decorations.
func (w *workbench) pluginEditorHighlights(cx *core.Scope, b *buffer) []baseeditor.Decoration {
	if w.plugins == nil || w.plugins.editor == nil {
		return nil
	}
	ed := w.plugins.editor
	ed.highlightsRev.Get()
	if len(ed.highlights) == 0 {
		return nil
	}
	b.version.Get()
	docID := bufferDocID(b)
	index := workspace.IndexText(b.text)
	palette := cx.Palette().Colors
	var out []baseeditor.Decoration
	for _, set := range ed.highlights {
		if set.documentID != "" && set.documentID != docID {
			continue
		}
		for _, hr := range set.ranges {
			var rng baseeditor.Range
			if hr.StartOffsetUTF8 != nil && hr.EndOffsetUTF8 != nil {
				sOff := clampUTF8Boundary(b.text, *hr.StartOffsetUTF8)
				eOff := clampUTF8Boundary(b.text, *hr.EndOffsetUTF8)
				if eOff <= sOff {
					continue
				}
				rng = baseeditor.Range{
					Start: baseeditor.Position(index.Position(sOff)),
					End:   baseeditor.Position(index.Position(eOff)),
				}
			} else if hr.Range != nil {
				rng = baseeditor.Range{
					Start: baseeditor.Position{Line: hr.Range.Start.Line, Column: hr.Range.Start.Column},
					End:   baseeditor.Position{Line: hr.Range.End.Line, Column: hr.Range.End.Column},
				}
			} else {
				continue
			}
			roleName := hr.Role
			if roleName == "" {
				roleName = "searchMatch"
			}
			bg, ok := palette[roleName]
			if !ok {
				bg = palette["searchMatch"]
			}
			out = append(out, baseeditor.Decoration{
				Range: rng,
				Style: core.Style{Background: bg},
			})
		}
	}
	return out
}

// pluginEditorPrompt renders an inline editor bottom prompt opened via
// nativeidea.editor.v1 openPrompt (for Ex :, search /, ?).
func (w *workbench) pluginEditorPrompt(cx *core.Scope, b *buffer) core.Node {
	if w.plugins == nil || w.plugins.editor == nil {
		return core.Group{}
	}
	ed := w.plugins.editor
	return core.Show{
		When: func() bool {
			st := ed.prompt.Get()
			return st != nil && st.buffer == b
		},
		Then: func(cx *core.Scope) core.Node {
			cx.OnKeyWith("escape", core.KeyOptions{When: core.KeyAlways}, func() {
				st := ed.prompt.GetUntracked()
				val := ed.promptText.GetUntracked()
				w.plugins.closePluginPrompt(true)
				if st != nil && st.cb != nil {
					ev, _ := json.Marshal(pluginapi.PromptEvent{
						ID:        st.id,
						Prefix:    st.prefix,
						EventType: pluginapi.PromptEventCancel,
						Value:     val,
					})
					_, _ = st.cb.Invoke(ev)
				}
			})
			return core.View{
				TestID: "plugin.editor.prompt",
				Style:  core.Style{Position: core.Absolute, Left: core.Pt(0), Right: core.Pt(0), Bottom: core.Pt(0), Height: core.Pt(w.metrics().control + 10), ZIndex: 9},
				StyleFunc: func() core.Style {
					return core.Style{
						Direction:   core.Row,
						AlignItems:  core.AlignCenter,
						Gap:         6,
						Padding:     core.Symmetric(4, 8),
						Background:  cx.Palette().Colors["editorSurface"],
						BorderWidth: 1,
						BorderColor: cx.Palette().Colors["line"],
					}
				},
				Children: []core.Node{
					core.Text{
						TestID: "plugin.editor.prompt.prefix",
						ContentFunc: func() string {
							if st := ed.prompt.Get(); st != nil {
								return st.prefix
							}
							return ""
						},
						StyleFunc: func() core.Style {
							font := w.currentEditorFont.Get()
							size, _ := editorFontLayout(font, b.fontZoom)
							return core.Style{FontFamily: font.fontFamily(), FontSize: size}
						},
					},
					ui.Input{
						Ref:    &ed.promptRef,
						TestID: "plugin.editor.prompt.input",
						Label:  "Editor prompt",
						Value:  ed.promptText.Get,
						OnChange: func(text string) {
							cx.Batch(func() {
								ed.promptText.Set(text)
								ed.promptError.Set("")
							})
							if st := ed.prompt.GetUntracked(); st != nil && st.cb != nil {
								ev, _ := json.Marshal(pluginapi.PromptEvent{
									ID:        st.id,
									Prefix:    st.prefix,
									EventType: pluginapi.PromptEventChange,
									Value:     text,
								})
								if out, err := st.cb.Invoke(ev); err == nil && len(out) > 0 {
									var res pluginapi.PromptResult
									if json.Unmarshal(out, &res) == nil && res.Error != "" {
										ed.promptError.Set(res.Error)
									}
								}
							}
						},
						NoAutoCorrect:  true,
						HideIndicator:  true,
						MaxLength:      10000,
						SubmitBehavior: core.SubmitBehaviorSubmit,
						OnSubmit: func(string) {
							st := ed.prompt.GetUntracked()
							val := ed.promptText.GetUntracked()
							if st == nil || st.cb == nil {
								w.plugins.closePluginPrompt(true)
								return
							}
							ev, _ := json.Marshal(pluginapi.PromptEvent{
								ID:        st.id,
								Prefix:    st.prefix,
								EventType: pluginapi.PromptEventSubmit,
								Value:     val,
							})
							out, err := st.cb.Invoke(ev)
							if err != nil {
								ed.promptError.Set(err.Error())
								return
							}
							var res pluginapi.PromptResult
							if len(out) > 0 {
								_ = json.Unmarshal(out, &res)
							}
							if res.Error != "" && !res.Close {
								ed.promptError.Set(res.Error)
								return
							}
							w.plugins.closePluginPrompt(true)
						},
						Style: fill,
						StyleFunc: func() core.Style {
							font := w.currentEditorFont.Get()
							size, _ := editorFontLayout(font, b.fontZoom)
							return core.Style{FontFamily: font.fontFamily(), FontSize: size, Height: core.Pct(100), MinWidth: core.Pt(0)}
						},
					},
					core.Text{
						TestID:      "plugin.editor.prompt.error",
						ContentFunc: ed.promptError.Get,
						StyleFunc:   func() core.Style { return core.Style{Color: cx.Palette().Danger, FontSize: 12} },
					},
				},
			}
		},
	}
}
