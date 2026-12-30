package workbench

import (
	"bytes"
	"container/list"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"unicode/utf8"

	baseeditor "github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nativeext"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea-plugin-sdk/pkg/pluginapi"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/plugins"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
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

const maxPluginGutterSVGCacheEntries = 256

type resolvedPluginGutterMarker struct {
	id       string
	line     int
	icon     icons.Name
	lightSVG *core.SVG
	darkSVG  *core.SVG
	tooltip  string
	targets  []workspace.SourceLocation
	payload  string
}

type pluginGutterMarkerSet struct {
	pluginID  string
	namespace string
	path      string
	markers   []resolvedPluginGutterMarker
	cb        *nativeext.Callback
	handle    nativeext.Handle
	gen       uint64
}

type pluginGutterSVGCacheEntry struct {
	key string
	svg *core.SVG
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

	gutterMarkers      map[string]*pluginGutterMarkerSet
	gutterMarkersRev   *core.Signal[uint64]
	gutterSVGCache     map[string]*list.Element
	gutterSVGLRU       *list.List
	gutterBoundHandles int

	virtualDocs map[string]*pluginVirtualDocument
	toolbars    map[string]*pluginEditorToolbar
	toolbarsRev *core.Signal[uint64]

	prompt       *core.Signal[*pluginPromptState]
	promptText   *core.Signal[string]
	promptError  *core.Signal[string]
	promptRef    core.Ref
	lastClipText string
}

func newPluginEditorState(cx *core.Scope) *pluginEditorState {
	return &pluginEditorState{
		interceptorRev:   core.NewSignal[uint64](cx, 0),
		caretShape:       core.NewSignal(cx, ""),
		highlights:       make(map[string]pluginHighlightSet),
		highlightsRev:    core.NewSignal[uint64](cx, 0),
		diagnostics:      make(map[string]pluginDiagnosticSet),
		diagnosticsRev:   core.NewSignal[uint64](cx, 0),
		gutterMarkers:    make(map[string]*pluginGutterMarkerSet),
		gutterMarkersRev: core.NewSignal[uint64](cx, 0),
		gutterSVGCache:   make(map[string]*list.Element),
		gutterSVGLRU:     list.New(),
		virtualDocs:      make(map[string]*pluginVirtualDocument),
		toolbars:         make(map[string]*pluginEditorToolbar),
		toolbarsRev:      core.NewSignal[uint64](cx, 0),
		prompt:           core.NewSignal[*pluginPromptState](cx, nil),
		promptText:       core.NewSignal(cx, ""),
		promptError:      core.NewSignal(cx, ""),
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
	for _, set := range s.gutterMarkers {
		if set != nil {
			set.cb = nil
		}
	}
	s.gutterMarkers = make(map[string]*pluginGutterMarkerSet)
	s.gutterSVGCache = make(map[string]*list.Element)
	s.gutterSVGLRU = list.New()
	s.gutterBoundHandles = 0
	s.gutterMarkersRev.Update(func(n uint64) uint64 { return n + 1 })
	for _, vdoc := range s.virtualDocs {
		if vdoc != nil {
			vdoc.dispose()
		}
	}
	s.virtualDocs = make(map[string]*pluginVirtualDocument)
	for _, tb := range s.toolbars {
		if tb != nil {
			tb.cb = nil
			tb.dispose()
		}
	}
	s.toolbars = make(map[string]*pluginEditorToolbar)
	s.toolbarsRev.Update(func(n uint64) uint64 { return n + 1 })
	s.prompt.Set(nil)
	s.promptText.Set("")
	s.promptError.Set("")
}

func (s *pluginEditorState) cachedSanitizedSVG(raw string) (*core.SVG, error) {
	return s.cachedSanitizedSVGWithMode(raw, false)
}

func (s *pluginEditorState) cachedMonochromeSanitizedSVG(raw string) (*core.SVG, error) {
	return s.cachedSanitizedSVGWithMode(raw, true)
}

func (s *pluginEditorState) cachedSanitizedSVGWithMode(raw string, monochrome bool) (*core.SVG, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	if s.gutterSVGCache == nil {
		s.gutterSVGCache = make(map[string]*list.Element)
	}
	if s.gutterSVGLRU == nil {
		s.gutterSVGLRU = list.New()
	}
	sum := sha256.Sum256([]byte(trimmed))
	key := hex.EncodeToString(sum[:])
	if monochrome {
		key = "mono:" + key
	}
	if elem, ok := s.gutterSVGCache[key]; ok {
		s.gutterSVGLRU.MoveToFront(elem)
		return elem.Value.(*pluginGutterSVGCacheEntry).svg, nil
	}
	var (
		parsed *core.SVG
		err    error
	)
	if monochrome {
		var ok bool
		parsed, ok, err = icons.ParseMonochromeSanitizedSVG([]byte(trimmed))
		if err != nil {
			return nil, err
		}
		if !ok {
			parsed = nil
		}
	} else {
		parsed, err = icons.ParseSanitizedSVG([]byte(trimmed))
		if err != nil {
			return nil, err
		}
	}
	elem := s.gutterSVGLRU.PushFront(&pluginGutterSVGCacheEntry{key: key, svg: parsed})
	s.gutterSVGCache[key] = elem
	for s.gutterSVGLRU.Len() > maxPluginGutterSVGCacheEntries {
		back := s.gutterSVGLRU.Back()
		if back == nil {
			break
		}
		evicted := back.Value.(*pluginGutterSVGCacheEntry)
		s.gutterSVGLRU.Remove(back)
		delete(s.gutterSVGCache, evicted.key)
	}
	return parsed, nil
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
			b := ph.findTextBuffer(payload.DocumentID)
			if b == nil {
				return nil, nativeext.ErrNotFound
			}
			if b.isReadOnly() {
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
				if err := ph.w.applyBufferEdits(b, edits); err != nil {
					return nil, err
				}
			}
			updatedText := b.text
			updatedIndex := workspace.IndexText(updatedText)
			if len(payload.Selections) > 0 {
				sels := clampSelections(updatedIndex, payload.Selections)
				ph.w.setBufferSelections(b, sels)
			} else if payload.CaretOffsetUTF8 != nil {
				off := clampUTF8Boundary(updatedText, *payload.CaretOffsetUTF8)
				pos := baseeditor.Position(updatedIndex.Position(off))
				ph.w.setBufferSelections(b, []baseeditor.Selection{{Anchor: pos, Head: pos}})
			}
			if payload.RevealCaret && b.isEditorMounted() {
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
			b := ph.findTextBuffer(payload.DocumentID)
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
				ph.w.setBufferSelections(b, clampSelections(index, payload.Selections))
			case payload.AnchorOffsetUTF8 != nil && payload.HeadOffsetUTF8 != nil:
				aOff := clampUTF8Boundary(text, *payload.AnchorOffsetUTF8)
				hOff := clampUTF8Boundary(text, *payload.HeadOffsetUTF8)
				ph.w.setBufferSelections(b, []baseeditor.Selection{{
					Anchor: baseeditor.Position(index.Position(aOff)),
					Head:   baseeditor.Position(index.Position(hOff)),
				}})
			case payload.CaretOffsetUTF8 != nil:
				off := clampUTF8Boundary(text, *payload.CaretOffsetUTF8)
				pos := baseeditor.Position(index.Position(off))
				ph.w.setBufferSelections(b, []baseeditor.Selection{{Anchor: pos, Head: pos}})
			default:
				return nil, fmt.Errorf("setSelection requires selections or caret offsets")
			}
			if payload.RevealCaret && b.isEditorMounted() {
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
			if len(payload.Args) > maxPluginActionArgsBytes {
				return nil, fmt.Errorf("executeAction args exceed maximum %d bytes", maxPluginActionArgsBytes)
			}
			args := payload.Args
			if len(args) > 0 {
				trimmedArgs := bytes.TrimSpace(args)
				if !json.Valid(trimmedArgs) {
					return nil, fmt.Errorf("executeAction args must be valid JSON")
				}
				if bytes.Equal(trimmedArgs, []byte("null")) {
					args = nil
				} else {
					args = trimmedArgs
				}
			}
			if ph.w.actionExecDepth >= maxPluginActionDepth {
				return nil, fmt.Errorf("executeAction recursion depth limit (%d) exceeded", maxPluginActionDepth)
			}
			if mapped, ok := ideaKeymapActions[id]; ok {
				id = mapped
			}
			if !slices.ContainsFunc(ph.w.actions, func(a workbenchAction) bool { return a.id == id }) {
				return json.Marshal(pluginapi.ExecuteActionResponse{Executed: false, ActionID: id})
			}
			if !ph.isPluginExecutableAction(id) {
				return nil, fmt.Errorf("executeAction denied for privileged built-in action %q", id)
			}
			scope := strings.TrimSpace(payload.Scope)
			if scope == "" {
				scope = "editor"
			}
			ok := ph.w.runActionInWithArgs(id, scope, args)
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
						_, _ = cb.InvokeOnce(data, pluginEventReplyLimit)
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
			rawPath := strings.TrimSpace(payload.Path)
			cleanPath := ""
			if vdocID, isVirtual := ph.resolveVirtualDocumentKey(rawPath); isVirtual {
				cleanPath = vdocID
			} else if isPluginVirtualDocumentID(rawPath) {
				cleanPath = rawPath
			} else {
				cleanPath = filepath.Clean(rawPath)
			}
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

	// 13. openLocation
	_ = ph.host.RegisterService(pluginapi.ServiceEditor, pluginapi.MethodEditorOpenLocation, opts,
		func(_ *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.OpenLocationRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, fmt.Errorf("invalid openLocation payload: %w", err)
			}
			if vb := ph.findVirtualBuffer(payload.Path); vb != nil {
				pos := baseeditor.Position{Line: max(0, payload.Line), Column: max(0, payload.Column)}
				ph.w.activateTab(vb, payload.Focus || !payload.Preview)
				ph.w.cx.Post(func() {
					if ph.w.active.Get() == vb && ph.w.openDialog.Get() == "" {
						if payload.Preview && !payload.Focus {
							ph.w.revealEditorPosition(vb, pos, false)
						} else {
							ph.w.jumpTo(vb, pos, false)
						}
					}
				})
				return json.Marshal(pluginapi.OpenLocationResponse{Opened: true})
			}
			tree := ph.w.project.Get()
			if tree == nil || tree.root == nil {
				return json.Marshal(pluginapi.OpenLocationResponse{Opened: false})
			}
			targetPath, err := resolvePluginNavigationPathWithRoots(tree.root.Path, tree.externalLibraryRoots(), payload.Path)
			if err != nil {
				return nil, err
			}
			pos := baseeditor.Position{Line: max(0, payload.Line), Column: max(0, payload.Column)}
			ph.w.openEditor(tree.root, targetPath, editorOpening{
				position:         &pos,
				preview:          payload.Preview,
				keepFocus:        payload.Preview && !payload.Focus,
				externalReadOnly: filepath.IsAbs(targetPath),
			})
			return json.Marshal(pluginapi.OpenLocationResponse{Opened: true})
		})

	// 14. showLocations
	_ = ph.host.RegisterService(pluginapi.ServiceEditor, pluginapi.MethodEditorShowLocations, opts,
		func(_ *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.ShowLocationsRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, fmt.Errorf("invalid showLocations payload: %w", err)
			}
			if len(payload.Locations) == 0 {
				return json.Marshal(pluginapi.ShowLocationsResponse{Shown: false})
			}
			tree := ph.w.project.Get()
			projectRoot := ""
			var extRoots []string
			if tree != nil && tree.root != nil {
				projectRoot = tree.root.Path
				extRoots = tree.externalLibraryRoots()
			}
			sources := make([]workspace.SourceLocation, 0, len(payload.Locations))
			for _, loc := range payload.Locations {
				if vdocID, isVirtual := ph.resolveVirtualDocumentKey(loc.Path); isVirtual {
					startPos := workspace.Position{Line: max(0, loc.Line), Column: max(0, loc.Column)}
					endPos := startPos
					if loc.EndLine > loc.Line || (loc.EndLine == loc.Line && loc.EndColumn > loc.Column) {
						endPos = workspace.Position{Line: max(0, loc.EndLine), Column: max(0, loc.EndColumn)}
					}
					sources = append(sources, workspace.SourceLocation{Path: vdocID, Start: startPos, End: endPos})
					continue
				}
				if tree == nil || tree.root == nil {
					return json.Marshal(pluginapi.ShowLocationsResponse{Shown: false})
				}
				src, err := pluginEditorLocationToSourceWithRoots(projectRoot, extRoots, loc)
				if err != nil {
					return nil, err
				}
				sources = append(sources, src)
			}
			if len(sources) == 1 {
				ph.w.openSourceLocation(tree, sources[0])
				return json.Marshal(pluginapi.ShowLocationsResponse{Shown: true})
			}
			if tree == nil || tree.root == nil {
				return json.Marshal(pluginapi.ShowLocationsResponse{Shown: false})
			}
			shown := ph.w.showSourceLocationsWithTitle(tree, sources, payload.Title)
			return json.Marshal(pluginapi.ShowLocationsResponse{Shown: shown})
		})

	// 15. setGutterMarkers
	_ = ph.host.RegisterService(pluginapi.ServiceEditor, pluginapi.MethodEditorSetGutterMarkers, opts,
		func(sctx *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.SetGutterMarkersRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, fmt.Errorf("invalid setGutterMarkers payload: %w", err)
			}
			ns := strings.TrimSpace(payload.Namespace)
			if ns == "" {
				ns = "default"
			}
			projectRoot := ""
			var extRoots []string
			if tree := ph.w.project.Get(); tree != nil && tree.root != nil {
				projectRoot = tree.root.Path
				extRoots = tree.externalLibraryRoots()
			}
			var cleanPath string
			if vdocID, isVirtual := ph.resolveVirtualDocumentKey(payload.Path); isVirtual {
				cleanPath = vdocID
			} else {
				var err error
				cleanPath, err = normalizePluginGutterPathWithRoots(projectRoot, extRoots, payload.Path)
				if err != nil {
					return nil, fmt.Errorf("setGutterMarkers invalid path: %w", err)
				}
			}
			key := req.ExtensionID + "\x00" + ns + "\x00" + cleanPath

			if len(payload.Markers) == 0 {
				if old, ok := ph.editor.gutterMarkers[key]; ok {
					old.cb = nil
					delete(ph.editor.gutterMarkers, key)
					ph.editor.gutterMarkersRev.Update(func(n uint64) uint64 { return n + 1 })
				}
				return nil, nil
			}

			// Validate and sanitize every marker SVG & target before mutating host state.
			resolved := make([]resolvedPluginGutterMarker, 0, len(payload.Markers))
			for i, m := range payload.Markers {
				if m.Line < 0 {
					return nil, fmt.Errorf("gutter marker %d has negative line %d", i, m.Line)
				}
				var lightSVG, darkSVG *core.SVG
				var err error
				if strings.TrimSpace(m.IconSVG) != "" {
					lightSVG, err = ph.editor.cachedSanitizedSVG(m.IconSVG)
					if err != nil {
						return nil, fmt.Errorf("gutter marker %q icon_svg rejected: %w", m.ID, err)
					}
				}
				if strings.TrimSpace(m.IconSVGDark) != "" {
					darkSVG, err = ph.editor.cachedSanitizedSVG(m.IconSVGDark)
					if err != nil {
						return nil, fmt.Errorf("gutter marker %q icon_svg_dark rejected: %w", m.ID, err)
					}
					if lightSVG == nil {
						lightSVG = darkSVG
					}
				}
				var targets []workspace.SourceLocation
				for _, t := range m.Targets {
					var src workspace.SourceLocation
					if vdocID, isVirtual := ph.resolveVirtualDocumentKey(t.Path); isVirtual {
						startPos := workspace.Position{Line: max(0, t.Line), Column: max(0, t.Column)}
						endPos := startPos
						if t.EndLine > t.Line || (t.EndLine == t.Line && t.EndColumn > t.Column) {
							endPos = workspace.Position{Line: max(0, t.EndLine), Column: max(0, t.EndColumn)}
						}
						src = workspace.SourceLocation{Path: vdocID, Start: startPos, End: endPos}
					} else {
						var targetErr error
						src, targetErr = pluginEditorLocationToSourceWithRoots(projectRoot, extRoots, t)
						if targetErr != nil {
							return nil, fmt.Errorf("gutter marker %q target invalid: %w", m.ID, targetErr)
						}
					}
					targets = append(targets, src)
				}
				iconName := parsePluginGutterIconName(m.IconName)
				if lightSVG == nil && iconName == "" {
					iconName = icons.ToolServices
				}
				id := strings.TrimSpace(m.ID)
				if id == "" {
					id = fmt.Sprintf("marker-%d", i)
				}
				resolved = append(resolved, resolvedPluginGutterMarker{
					id:       id,
					line:     m.Line,
					icon:     iconName,
					lightSVG: lightSVG,
					darkSVG:  darkSVG,
					tooltip:  strings.TrimSpace(m.Tooltip),
					targets:  targets,
					payload:  m.Payload,
				})
			}

			// Idempotent overwrite by (pluginID, Namespace, Path):
			// When a slot already exists and no new callback is supplied, update markers
			// in place and reuse the existing handle (and any existing click callback) so
			// repeated updates accumulate zero nativeext handles. When a fresh callback is
			// supplied, bind it and immediately detach the superseded callback; callers
			// replacing callbacks can release the prior Handle via Handle.Release().
			if !req.HasCallback {
				if cur, exists := ph.editor.gutterMarkers[key]; exists {
					cur.markers = resolved
					ph.editor.gutterMarkersRev.Update(func(n uint64) uint64 { return n + 1 })
					return nil, nil
				}
			}

			ph.editor.nextGen++
			gen := ph.editor.nextGen
			h, cb, err := sctx.BindHandle(func() {
				if cur, ok := ph.editor.gutterMarkers[key]; ok && cur.gen == gen {
					cur.cb = nil
					delete(ph.editor.gutterMarkers, key)
					ph.editor.gutterMarkersRev.Update(func(n uint64) uint64 { return n + 1 })
				}
			})
			if err != nil {
				return nil, err
			}
			ph.editor.gutterBoundHandles++
			if old, exists := ph.editor.gutterMarkers[key]; exists {
				// Detach old callback immediately so superseded handlers can never fire.
				old.cb = nil
			}
			ph.editor.gutterMarkers[key] = &pluginGutterMarkerSet{
				pluginID:  req.ExtensionID,
				namespace: ns,
				path:      cleanPath,
				markers:   resolved,
				cb:        cb,
				handle:    h,
				gen:       gen,
			}
			ph.editor.gutterMarkersRev.Update(func(n uint64) uint64 { return n + 1 })
			return nil, nil
		})

	ph.registerEditorV040Services(opts)
}

func resolvePluginNavigationPathWithRoots(projectRoot string, externalRoots []string, raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", &fs.PathError{Op: "open", Path: raw, Err: fs.ErrInvalid}
	}
	if filepath.IsAbs(trimmed) {
		cleaned := filepath.Clean(trimmed)
		if projectRoot != "" {
			if rel, err := filepath.Rel(projectRoot, cleaned); err == nil && filepath.IsLocal(rel) && rel != "." && fs.ValidPath(filepath.ToSlash(rel)) {
				return rel, nil
			}
			if realRoot, errRoot := filepath.EvalSymlinks(projectRoot); errRoot == nil {
				if realClean, errClean := filepath.EvalSymlinks(cleaned); errClean == nil {
					if rel, err := filepath.Rel(realRoot, realClean); err == nil && filepath.IsLocal(rel) && rel != "." && fs.ValidPath(filepath.ToSlash(rel)) {
						return rel, nil
					}
				}
			}
		}
		if libRoot, rel := resolveExternalLibraryPathInRoots(externalRoots, cleaned); libRoot != "" && rel != "" && rel != "." {
			return cleaned, nil
		}
		return "", &fs.PathError{Op: "open", Path: raw, Err: fs.ErrPermission}
	}
	slashed := strings.ReplaceAll(trimmed, "\\", "/")
	relLocal := filepath.Clean(filepath.FromSlash(slashed))
	relSlash := filepath.ToSlash(relLocal)
	if relSlash == "" || relSlash == "." || !filepath.IsLocal(relLocal) || !fs.ValidPath(relSlash) {
		return "", &fs.PathError{Op: "open", Path: raw, Err: fs.ErrInvalid}
	}
	return relLocal, nil
}

func normalizePluginGutterPathWithRoots(projectRoot string, externalRoots []string, raw string) (string, error) {
	resolved, err := resolvePluginNavigationPathWithRoots(projectRoot, externalRoots, raw)
	if err != nil {
		return "", err
	}
	return filepath.ToSlash(resolved), nil
}

// pluginEditorLocationToSource converts a 0-based pluginapi.EditorLocation into
// a workspace.SourceLocation. Because EndLine/EndColumn are omitempty and Line
// is 0-based, end positions on line 0 (EndLine == 0 && EndColumn > Column) are
// preserved as valid ranges rather than treated as absent.
func pluginEditorLocationToSource(projectRoot string, loc pluginapi.EditorLocation) (workspace.SourceLocation, error) {
	return pluginEditorLocationToSourceWithRoots(projectRoot, nil, loc)
}

func pluginEditorLocationToSourceWithRoots(projectRoot string, externalRoots []string, loc pluginapi.EditorLocation) (workspace.SourceLocation, error) {
	targetPath, err := resolvePluginNavigationPathWithRoots(projectRoot, externalRoots, loc.Path)
	if err != nil {
		return workspace.SourceLocation{}, err
	}
	startLine := max(0, loc.Line)
	startCol := max(0, loc.Column)
	endLine := max(0, loc.EndLine)
	endCol := max(0, loc.EndColumn)

	startPos := workspace.Position{Line: startLine, Column: startCol}
	endPos := startPos
	if endLine > startLine || (endLine == startLine && endCol > startCol) {
		endPos = workspace.Position{Line: endLine, Column: endCol}
	}
	return workspace.SourceLocation{
		Path:  targetPath,
		Start: startPos,
		End:   endPos,
	}, nil
}

func parsePluginGutterIconName(name string) icons.Name {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "":
		return ""
	case "run", "gutter_run":
		return icons.GutterRun
	case "bookmark":
		return icons.Bookmark
	case "implemented", "down", "gutter_implemented":
		return icons.GutterImplemented
	case "implementing", "up", "gutter_implementing":
		return icons.GutterImplementing
	case "spring", "bean":
		return icons.SpringBean
	default:
		return parsePluginIcon(name)
	}
}

func (w *workbench) watchPluginGutterIcons(cx *core.Scope, b *buffer) func() []editorGutterIcon {
	return core.NewMemoFunc(cx, func() []editorGutterIcon {
		if w == nil || w.plugins == nil || w.plugins.editor == nil || b == nil {
			return nil
		}
		w.plugins.editor.gutterMarkersRev.Get()
		if len(w.plugins.editor.gutterMarkers) == 0 {
			return nil
		}
		if w.gutterIconPreferences.Get().Disabled&gutterPlugin != 0 {
			return nil
		}
		var normPaths []string
		if b.virtualDoc != nil {
			normPaths = append(normPaths, b.virtualDoc.documentID)
			if b.virtualDoc.persistPath != "" {
				normPaths = append(normPaths, filepath.ToSlash(b.virtualDoc.persistPath))
			}
		} else {
			path := strings.TrimSpace(b.path.Get())
			if path == "" {
				return nil
			}
			tree := w.bufferProjectTree(b)
			projectRoot := ""
			var extRoots []string
			if tree != nil && tree.root != nil {
				projectRoot = tree.root.Path
				extRoots = tree.externalLibraryRoots()
			}
			normPath, err := normalizePluginGutterPathWithRoots(projectRoot, extRoots, path)
			if err != nil {
				return nil
			}
			normPaths = append(normPaths, normPath)
		}
		var keys []string
		for k, set := range w.plugins.editor.gutterMarkers {
			if set != nil && len(set.markers) > 0 && slices.Contains(normPaths, set.path) {
				keys = append(keys, k)
			}
		}
		if len(keys) == 0 {
			return nil
		}
		slices.Sort(keys)
		var out []editorGutterIcon
		for _, k := range keys {
			set := w.plugins.editor.gutterMarkers[k]
			if set == nil {
				continue
			}
			for _, m := range set.markers {
				marker := m
				capturedSet := set
				var svgFn func(dark bool) *core.SVG
				if marker.lightSVG != nil || marker.darkSVG != nil {
					light, dark := marker.lightSVG, marker.darkSVG
					svgFn = func(isDark bool) *core.SVG {
						if isDark && dark != nil {
							return dark
						}
						if light != nil {
							return light
						}
						return dark
					}
				}
				label := marker.tooltip
				if label == "" {
					label = marker.id
				}
				out = append(out, editorGutterIcon{
					line:  marker.line,
					group: gutterPlugin,
					icon:  marker.icon,
					svg:   svgFn,
					label: label,
					run: func() {
						curTree := w.project.Get()
						if len(marker.targets) == 1 && curTree != nil {
							w.openSourceLocation(curTree, marker.targets[0])
							return
						}
						if len(marker.targets) > 1 && curTree != nil {
							w.showSourceLocations(curTree, marker.targets)
							return
						}
						if capturedSet.cb != nil {
							ev := pluginapi.GutterMarkerClickEvent{
								Namespace: capturedSet.namespace,
								Path:      capturedSet.path,
								MarkerID:  marker.id,
								Line:      marker.line,
								Payload:   marker.payload,
							}
							if data, err := json.Marshal(ev); err == nil {
								_, _ = capturedSet.cb.InvokeOnce(data, pluginEventReplyLimit)
							}
						}
					},
				})
			}
		}
		return out
	}, nil).Get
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
	return w.pluginDiagnosticsGroupedFor(w.project.Get(), path)
}

func (w *workbench) pluginDiagnosticsGroupedFor(tree *projectTree, path string) []struct {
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
	clean := path
	if !isPluginVirtualDocumentID(path) {
		clean = filepath.Clean(path)
	}
	overrides := w.inspectionOverridesFor(tree)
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
	return w.pluginProblemsForTree(w.project.Get(), path)
}

func (w *workbench) pluginProblemsForTree(tree *projectTree, path string) []baseeditor.Diagnostic {
	grouped := w.pluginDiagnosticsGroupedFor(tree, path)
	if len(grouped) == 0 {
		return nil
	}
	var out []baseeditor.Diagnostic
	for _, g := range grouped {
		out = append(out, g.items...)
	}
	return out
}

func (w *workbench) pluginProblemsForBuffer(b *buffer) []baseeditor.Diagnostic {
	if w == nil || b == nil {
		return nil
	}
	tree := w.bufferProjectTree(b)
	if b.virtualDoc != nil {
		var out []baseeditor.Diagnostic
		out = append(out, w.pluginProblemsForTree(tree, b.virtualDoc.documentID)...)
		if p := strings.TrimSpace(b.path.Get()); p != "" && p != b.virtualDoc.documentID {
			out = append(out, w.pluginProblemsForTree(tree, p)...)
		}
		return out
	}
	return w.pluginProblemsForTree(tree, b.path.Get())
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

// triggerLanguageActivationForOpenEditors runs TriggerLanguage for every unique
// language currently open across all editor tabs (active and inactive) on the
// NSGo engine goroutine.
func (ph *pluginHost) triggerLanguageActivationForOpenEditors() {
	if ph == nil || ph.w == nil || ph.manager == nil {
		return
	}
	seenLangs := make(map[string]struct{})
	var langs []string
	addBuffer := func(b *buffer) {
		if b == nil || b.input != nil {
			return
		}
		lang := strings.TrimSpace(b.fileType)
		if lang == "" {
			return
		}
		if _, ok := seenLangs[lang]; !ok {
			seenLangs[lang] = struct{}{}
			langs = append(langs, lang)
		}
	}
	collectLayout := func(layout *editorLayout) {
		if layout == nil {
			return
		}
		for _, g := range layout.groups() {
			if g == nil {
				continue
			}
			for _, b := range g.tabs.GetUntracked() {
				addBuffer(b)
			}
		}
	}
	collectWB := func(wb *workbench) {
		if wb == nil || wb.disposed {
			return
		}
		addBuffer(wb.active.GetUntracked())
		collectLayout(wb.editorLayout.GetUntracked())
		for _, pt := range wb.projectTabs.GetUntracked() {
			if pt != nil {
				collectLayout(pt.editorLayout)
			}
		}
	}
	collectWB(ph.w)
	for _, candidate := range ph.w.liveWorkbenches() {
		collectWB(candidate)
	}
	slices.Sort(langs)
	if len(langs) == 0 {
		return
	}
	mgr := ph.manager
	bgCtx := ph.iconCtx
	go func(langs []string) {
		for _, lang := range langs {
			if bgCtx != nil && bgCtx.Err() != nil {
				return
			}
			_ = mgr.TriggerLanguage(plugins.WithOffEngine(bgCtx), lang)
		}
	}(langs)
}

func bufferDocID(b *buffer) string {
	if b == nil {
		return ""
	}
	if b.virtualDoc != nil && b.virtualDoc.documentID != "" {
		return b.virtualDoc.documentID
	}
	if p := b.path.GetUntracked(); p != "" {
		return p
	}
	return fmt.Sprintf("buffer:%p", b.document)
}

func snapshotBuffer(b *buffer) pluginapi.EditorDocumentSnapshot {
	text := b.text
	index := workspace.IndexText(text)
	var rawSels []baseeditor.Selection
	if b.isEditorMounted() {
		rawSels = b.ref.Selections()
	} else if b.initialView != nil && len(b.initialView.Selections) > 0 {
		rawSels = b.initialView.Selections
	} else if b.caret != nil {
		pos := b.caret.GetUntracked()
		rawSels = []baseeditor.Selection{{Anchor: pos, Head: pos}}
	}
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
	var utf16Off int
	if b.isEditorMounted() {
		utf16Off = b.ref.PositionToOffset(head)
	} else {
		utf16Off = utf8OffsetToUTF16(text, utf8Off)
	}
	return pluginapi.EditorDocumentSnapshot{
		ID:               bufferDocID(b),
		Path:             b.path.GetUntracked(),
		LanguageID:       editorLanguage(b.fileType),
		Version:          b.version.GetUntracked(),
		Text:             text,
		Encoding:         b.encoding,
		ReadOnly:         b.isReadOnly(),
		Dirty:            b.dirty.GetUntracked(),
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
func (w *workbench) pluginEditorKeys(cx *core.Scope, b *buffer, focused *core.Signal[bool]) core.Node {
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
					w.dispatchPluginEditorKey(b, entry)
				})
			}
			return core.Group{}
		})
	}}
}

func (w *workbench) dispatchPluginEditorKey(b *buffer, kb pluginEditorKeyBinding) {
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
		ReadOnly:  b.isReadOnly(),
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
					_, _ = st.cb.InvokeOnce(ev, pluginEventReplyLimit)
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
							out, err := st.cb.InvokeOnce(ev, pluginEventReplyLimit)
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
