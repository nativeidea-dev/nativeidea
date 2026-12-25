package workbench

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf16"

	"github.com/bmatcuk/doublestar/v4"
	"github.com/nsgo-dev/nsgo/base"
	baseeditor "github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nativeext"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea-plugin-sdk/pkg/pluginapi"
	"github.com/nativeidea-dev/nativeidea/internal/filetypes"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/plugins"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

const (
	pluginVirtualDocPrefix   = "virtual:"
	maxPluginActionArgsBytes = 256 << 10
)

type pluginVirtualDocument struct {
	pluginID    string
	id          string
	documentID  string
	languageID  string
	persistPath string
	readOnly    bool
	scope       *core.Scope
	title       *core.Signal[string]
	titleText   string
	doc         *document
	gen         uint64
}

// newWorkbenchChildScope creates a disposable child scope explicitly owned by
// root (the workbench scope) rather than whichever transient component owner
// (such as a closing modal dialog button's OnPress handler) is currently active.
func newWorkbenchChildScope(root *core.Scope) *core.Scope {
	var child *core.Scope
	root.Run(func() {
		child = root.Child()
	})
	return child
}

func (v *pluginVirtualDocument) dispose() {
	if v == nil {
		return
	}
	if v.scope != nil && !v.scope.Disposed() {
		v.scope.Dispose()
	}
	v.scope = nil
}

func (v *pluginVirtualDocument) currentTitle() string {
	if v == nil {
		return ""
	}
	if v.scope != nil && !v.scope.Disposed() && v.title != nil {
		return v.title.GetUntracked()
	}
	return v.titleText
}

type resolvedEditorToolbarItem struct {
	stableKey string
	item      pluginapi.ViewToolbarItem
	svg       *core.SVG
	icon      icons.Name
}

type pluginEditorToolbar struct {
	pluginID   string
	id         string
	documentID string
	languageID string
	glob       string
	scope      *core.Scope
	itemsSig   *core.Signal[[]resolvedEditorToolbarItem]
	items      []resolvedEditorToolbarItem
	cb         *nativeext.Callback
	gen        uint64
}

func (tb *pluginEditorToolbar) dispose() {
	if tb == nil {
		return
	}
	if tb.scope != nil && !tb.scope.Disposed() {
		tb.scope.Dispose()
	}
	tb.scope = nil
}

func pluginVirtualDocumentID(pluginID, id string) string {
	return pluginVirtualDocPrefix + pluginID + ":" + id
}

func isPluginVirtualDocumentID(s string) bool {
	return strings.HasPrefix(strings.TrimSpace(s), pluginVirtualDocPrefix)
}

func bufferPluginPath(b *buffer) string {
	if b == nil {
		return ""
	}
	if p := strings.TrimSpace(b.path.GetUntracked()); p != "" {
		return p
	}
	return bufferDocID(b)
}

func bufferDisplayTitle(b *buffer) string {
	if b == nil {
		return ""
	}
	if b.virtualDoc != nil {
		if t := strings.TrimSpace(b.virtualDoc.currentTitle()); t != "" {
			return t
		}
		if b.virtualDoc.id != "" {
			return b.virtualDoc.id
		}
	}
	return b.path.GetUntracked()
}

func untitledSaveFileName(b *buffer) string {
	if b == nil {
		return "untitled.txt"
	}
	if b.virtualDoc != nil {
		name := strings.TrimSpace(b.virtualDoc.currentTitle())
		if name == "" {
			name = strings.TrimSpace(b.virtualDoc.id)
		}
		if name == "" {
			name = "untitled"
		}
		// Strip any path separators from virtual doc title.
		name = strings.ReplaceAll(name, "/", "_")
		name = strings.ReplaceAll(name, "\\", "_")
		if filepath.Ext(name) != "" {
			return name
		}
		if ext := defaultExtensionForLanguage(b.fileType); ext != "" {
			return name + "." + ext
		}
		return name + ".txt"
	}
	path := b.path.Get()
	if filepath.Ext(path) != "" {
		return path
	}
	return path + ".txt"
}

func defaultExtensionForLanguage(langID string) string {
	id := strings.ToLower(strings.TrimSpace(langID))
	if id == "" {
		return ""
	}
	if lang := filetypes.ByID(id); lang.ID != "" {
		if sample := lang.SampleName(); sample != "" {
			if ext := strings.TrimPrefix(filepath.Ext(sample), "."); ext != "" {
				return ext
			}
		}
	}
	for _, sc := range scratchLanguages {
		if strings.EqualFold(sc.extension, id) || strings.EqualFold(sc.name, id) {
			return sc.extension
		}
	}
	return ""
}

// isEditorMounted reports whether b's underlying NSGo baseeditor.Ref is
// actively mounted in the view tree. Background tabs that have never been
// focused have an unbound Ref (LineCount == 0), where calling b.ref.Edit or
// b.ref.Value would silently discard edits or return "".
func (b *buffer) isEditorMounted() bool {
	return b != nil && b.editorMounted && b.ref.LineCount() > 0
}

func utf8OffsetToUTF16(text string, utf8Off int) int {
	if utf8Off <= 0 {
		return 0
	}
	if utf8Off > len(text) {
		utf8Off = len(text)
	}
	n := 0
	for _, r := range text[:utf8Off] {
		n += utf16.RuneLen(r)
	}
	return n
}

// applyBufferEdits applies editor edits safely whether b's NSGo editor widget
// is currently mounted or sitting unmounted in a background tab.
func (w *workbench) applyBufferEdits(b *buffer, edits []baseeditor.Edit) error {
	if b == nil || len(edits) == 0 {
		return nil
	}
	if b.isReadOnly() {
		return fmt.Errorf("document is read-only")
	}
	if b.isEditorMounted() {
		b.ref.Edit(edits)
		if actual := b.ref.Value(); actual != b.text {
			w.editorChanged(b, actual)
		}
		return nil
	}
	wsEdits := make([]workspace.TextEdit, 0, len(edits))
	for _, ed := range edits {
		wsEdits = append(wsEdits, workspace.TextEdit{
			Start: workspace.Position{Line: ed.Range.Start.Line, Column: ed.Range.Start.Column},
			End:   workspace.Position{Line: ed.Range.End.Line, Column: ed.Range.End.Column},
			Text:  ed.Text,
		})
	}
	nextText, err := workspace.ApplyTextEdits(b.text, wsEdits)
	if err != nil {
		return err
	}
	if nextText != b.text {
		w.editorChanged(b, nextText)
		b.reload.Update(func(n uint64) uint64 { return n + 1 })
	}
	return nil
}

// setBufferSelections updates the buffer's caret and selections whether the
// underlying editor widget is mounted or still unmounted in a background tab.
func (w *workbench) setBufferSelections(b *buffer, sels []baseeditor.Selection) {
	if b == nil || len(sels) == 0 {
		return
	}
	head := sels[len(sels)-1].Head
	if b.caret != nil {
		b.caret.Set(head)
	}
	if b.isEditorMounted() {
		b.ref.SetSelections(sels)
		return
	}
	if b.initialView == nil {
		b.initialView = &editorViewState{}
	}
	b.initialView.Selections = slices.Clone(sels)
}

// isPluginExecutableAction enforces a strict allowlist when a plugin calls
// nativeidea.editor.v1.executeAction: plugin-owned actions and plugin tool
// window toggles are always permitted, while built-in actions are restricted
// to safe editor, navigation, search, view, refactor, and non-destructive file
// actions (blocking privileged actions such as app exit, trust changes, project
// deletion, plugin management, terminal/run/debug execution, and git mutations).
func (ph *pluginHost) isPluginExecutableAction(id string) bool {
	if ph == nil || id == "" {
		return false
	}
	if _, live := ph.liveActions[id]; live {
		return true
	}
	if strings.HasPrefix(id, pluginActionPrefix) {
		return true
	}
	if ph.manager != nil {
		for _, ps := range ph.manager.List() {
			if !ps.State.Enabled || ps.State.RevokedReason != "" || ps.State.PendingAction == plugins.PendingRemove || ps.Manifest == nil {
				continue
			}
			for _, a := range ps.Manifest.Contributes.Actions {
				if a.ID == id {
					return true
				}
			}
		}
	}
	switch id {
	case "file.save", "file.saveAll", "file.newScratchFile", "file.reload", "document.save", "document.reload":
		return true
	}
	for _, prefix := range []string{
		"navigate.",
		"find.",
		"code.",
		"edit.",
		"editor.",
		"refactor.",
		"view.",
		"toolwindow.",
		"appearance.",
	} {
		if strings.HasPrefix(id, prefix) {
			return true
		}
	}
	return false
}

func (ph *pluginHost) pluginDataDir(pluginID string) string {
	if ph == nil {
		return ""
	}
	if ph.manager != nil {
		if dir, err := ph.manager.DataDir(pluginID); err == nil && dir != "" {
			return dir
		}
	}
	seg, err := plugins.SanitizePluginDirID(pluginID)
	if err != nil || seg == "" {
		return ""
	}
	if ph.w != nil && ph.w.cx != nil {
		if dataDir := ph.w.cx.DataDir(); dataDir != "" {
			return filepath.Join(dataDir, "plugin-data", seg)
		}
	}
	return ""
}

// resolveConfinedVirtualPersistPath validates that rawPath is strictly confined
// inside the calling plugin's own data_dir (per SDK v0.4.0 contract).
// Relative paths are rooted inside dataDir; absolute paths must resolve inside
// dataDir. Any "..", drive/absolute escape, or symlink component (including
// dataDir itself or any intermediate directory/file) is rejected via os.Lstat
// and os.Root.
func resolveConfinedVirtualPersistPath(dataDir, rawPath string) (rootDir, relPath, absPath string, err error) {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" {
		return "", "", "", fmt.Errorf("persist_path is empty")
	}
	if strings.ContainsRune(trimmed, '\x00') {
		return "", "", "", &fs.PathError{Op: "persist", Path: rawPath, Err: fs.ErrInvalid}
	}
	cleanDataDir := filepath.Clean(strings.TrimSpace(dataDir))
	if cleanDataDir == "" || cleanDataDir == "." {
		return "", "", "", &fs.PathError{Op: "persist", Path: rawPath, Err: fs.ErrPermission}
	}

	// Verify dataDir itself is not a symlink (creating it only if absent).
	if info, lerr := os.Lstat(cleanDataDir); lerr == nil {
		if info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() {
			return "", "", "", &fs.PathError{Op: "persist", Path: rawPath, Err: fs.ErrPermission}
		}
	} else if errors.Is(lerr, fs.ErrNotExist) {
		if mkErr := os.MkdirAll(cleanDataDir, 0o700); mkErr != nil {
			return "", "", "", mkErr
		}
		if info, lerr2 := os.Lstat(cleanDataDir); lerr2 != nil || info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() {
			return "", "", "", &fs.PathError{Op: "persist", Path: rawPath, Err: fs.ErrPermission}
		}
	} else {
		return "", "", "", lerr
	}

	var chosenRel string
	if filepath.IsAbs(trimmed) || (len(trimmed) >= 2 && trimmed[1] == ':') || strings.HasPrefix(trimmed, `\\`) {
		cleanAbs := filepath.Clean(trimmed)
		if rel, relErr := filepath.Rel(cleanDataDir, cleanAbs); relErr == nil && rel != "." && filepath.IsLocal(rel) && fs.ValidPath(filepath.ToSlash(rel)) {
			chosenRel = filepath.ToSlash(rel)
		} else if canonBase, evalErr := filepath.EvalSymlinks(cleanDataDir); evalErr == nil {
			// Allow OS-level system mount aliases on the root prefix (e.g. macOS /var -> /private/var)
			// only after confirming cleanDataDir itself is not a symlink via os.Lstat above.
			canonBase = filepath.Clean(canonBase)
			if rel, relErr := filepath.Rel(canonBase, cleanAbs); relErr == nil && rel != "." && filepath.IsLocal(rel) && fs.ValidPath(filepath.ToSlash(rel)) {
				chosenRel = filepath.ToSlash(rel)
			}
		}
		if chosenRel == "" {
			return "", "", "", &fs.PathError{Op: "persist", Path: rawPath, Err: fs.ErrPermission}
		}
	} else {
		slashed := strings.ReplaceAll(trimmed, "\\", "/")
		if strings.HasPrefix(slashed, "/") {
			return "", "", "", &fs.PathError{Op: "persist", Path: rawPath, Err: fs.ErrPermission}
		}
		// Reject raw ".." segments before cleaning so traversal attempts are never silently collapsed.
		for _, seg := range strings.Split(slashed, "/") {
			if seg == ".." {
				return "", "", "", &fs.PathError{Op: "persist", Path: rawPath, Err: fs.ErrPermission}
			}
		}
		cleanLocal := filepath.Clean(filepath.FromSlash(slashed))
		cleanSlash := filepath.ToSlash(cleanLocal)
		if cleanSlash == "" || cleanSlash == "." || !filepath.IsLocal(cleanLocal) || !fs.ValidPath(cleanSlash) {
			return "", "", "", &fs.PathError{Op: "persist", Path: rawPath, Err: fs.ErrInvalid}
		}
		chosenRel = cleanSlash
	}

	root, err := os.OpenRoot(cleanDataDir)
	if err != nil {
		return "", "", "", err
	}
	defer root.Close()

	// Walk every path segment under os.Root to reject symlinks at any level.
	parts := strings.Split(chosenRel, "/")
	for i := range parts {
		sub := strings.Join(parts[:i+1], "/")
		isLast := i == len(parts)-1
		info, statErr := root.Lstat(sub)
		if statErr == nil {
			if info.Mode()&fs.ModeSymlink != 0 {
				return "", "", "", &fs.PathError{Op: "persist", Path: rawPath, Err: fs.ErrPermission}
			}
			if !isLast && !info.IsDir() {
				return "", "", "", &fs.PathError{Op: "persist", Path: rawPath, Err: fs.ErrInvalid}
			}
			if isLast && info.IsDir() {
				return "", "", "", &fs.PathError{Op: "persist", Path: rawPath, Err: fs.ErrInvalid}
			}
		} else if !errors.Is(statErr, fs.ErrNotExist) {
			return "", "", "", statErr
		}
	}

	return cleanDataDir, chosenRel, filepath.Join(cleanDataDir, filepath.FromSlash(chosenRel)), nil
}

// openConfinedVirtualPersistDocument creates parent directories and the target
// file strictly through os.Root(rootDir), then opens it via a rooted workspace
// Folder. If any step after creation fails (or if the target is a non-text
// binary/image file), any newly created file is cleaned up before returning err.
func openConfinedVirtualPersistDocument(rootDir, relPath, initialContent string) (*workspace.Document, bool, error) {
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return nil, false, err
	}
	defer root.Close()

	parts := strings.Split(relPath, "/")
	for i := 0; i < len(parts)-1; i++ {
		dir := strings.Join(parts[:i+1], "/")
		info, statErr := root.Lstat(dir)
		if statErr == nil {
			if info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() {
				return nil, false, &fs.PathError{Op: "mkdir", Path: dir, Err: fs.ErrPermission}
			}
			continue
		}
		if !errors.Is(statErr, fs.ErrNotExist) {
			return nil, false, statErr
		}
		if mkErr := root.Mkdir(dir, 0o700); mkErr != nil && !errors.Is(mkErr, fs.ErrExist) {
			return nil, false, mkErr
		}
	}

	created := false
	info, statErr := root.Lstat(relPath)
	if statErr == nil {
		if info.Mode()&fs.ModeSymlink != 0 || info.IsDir() {
			return nil, false, &fs.PathError{Op: "open", Path: relPath, Err: fs.ErrPermission}
		}
	} else if errors.Is(statErr, fs.ErrNotExist) {
		f, err := root.OpenFile(relPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return nil, false, err
		}
		if _, err := f.WriteString(initialContent); err != nil {
			_ = f.Close()
			_ = root.Remove(relPath)
			return nil, false, err
		}
		if err := f.Close(); err != nil {
			_ = root.Remove(relPath)
			return nil, false, err
		}
		created = true
	} else {
		return nil, false, statErr
	}

	folder, err := workspace.OpenFolder(rootDir)
	if err != nil {
		if created {
			_ = root.Remove(relPath)
		}
		return nil, false, err
	}
	diskDoc, err := folder.OpenEditorDocumentWithEncoding(filepath.FromSlash(relPath), false, workspace.EncodingOptions{Fallback: "utf-8"})
	if err != nil {
		if created {
			_ = root.Remove(relPath)
		}
		return nil, false, err
	}
	if diskDoc.Kind != workspace.TextFile {
		if created {
			_ = root.Remove(relPath)
		}
		return nil, false, fmt.Errorf("persist_path %q is not a text file", relPath)
	}
	return diskDoc, created, nil
}

func (ph *pluginHost) findVirtualBuffer(idOrPath string) *buffer {
	if ph == nil || ph.editor == nil || ph.w == nil {
		return nil
	}
	trimmed := strings.TrimSpace(idOrPath)
	if trimmed == "" {
		return nil
	}
	if vdoc, ok := ph.editor.virtualDocs[trimmed]; ok && vdoc != nil && vdoc.doc != nil {
		if tabs := ph.w.documentTabs(vdoc.doc); len(tabs) > 0 {
			return tabs[0]
		}
	}
	for _, vdoc := range ph.editor.virtualDocs {
		if vdoc == nil || vdoc.doc == nil {
			continue
		}
		if vdoc.persistPath != "" && (filepath.ToSlash(vdoc.persistPath) == filepath.ToSlash(trimmed) || sameEditorPath(vdoc.persistPath, trimmed)) {
			if tabs := ph.w.documentTabs(vdoc.doc); len(tabs) > 0 {
				return tabs[0]
			}
		}
	}
	return nil
}

// resolveVirtualDocumentKey returns the canonical DocumentID if raw references
// an active plugin-owned virtual document (by DocumentID or persistPath).
func (ph *pluginHost) resolveVirtualDocumentKey(raw string) (string, bool) {
	if b := ph.findVirtualBuffer(raw); b != nil && b.virtualDoc != nil {
		return b.virtualDoc.documentID, true
	}
	return "", false
}

// snapshotVirtualDocKeys captures an immutable lookup table of active virtual
// document IDs and persistence paths on the engine goroutine for safe use off-engine.
func (ph *pluginHost) snapshotVirtualDocKeys(writableOnly bool) map[string]string {
	if ph == nil || ph.editor == nil || len(ph.editor.virtualDocs) == 0 {
		return nil
	}
	out := make(map[string]string, len(ph.editor.virtualDocs)*2)
	for docID, vdoc := range ph.editor.virtualDocs {
		if vdoc == nil || vdoc.doc == nil {
			continue
		}
		if writableOnly && vdoc.readOnly {
			continue
		}
		out[docID] = docID
		if vdoc.persistPath != "" {
			out[vdoc.persistPath] = docID
			out[filepath.ToSlash(vdoc.persistPath)] = docID
		}
	}
	return out
}

func (ph *pluginHost) findTextBuffer(docID string) *buffer {
	if ph == nil || ph.w == nil {
		return nil
	}
	trimmed := strings.TrimSpace(docID)
	if trimmed == "" {
		return ph.activeTextBuffer("")
	}
	if b := ph.activeTextBuffer(trimmed); b != nil {
		return b
	}
	for _, b := range ph.w.allTabs() {
		if b == nil || b.input != nil || (b.disk != nil && b.disk.Kind != workspace.TextFile) {
			continue
		}
		if bufferDocID(b) == trimmed {
			return b
		}
	}
	return nil
}

func (ph *pluginHost) findTextBufferByPath(rawPath string) *buffer {
	if ph == nil || ph.w == nil {
		return nil
	}
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" {
		return nil
	}
	if vb := ph.findVirtualBuffer(trimmed); vb != nil {
		return vb
	}
	projectRoot := ""
	var extRoots []string
	if tree := ph.w.project.Get(); tree != nil && tree.root != nil {
		projectRoot = tree.root.Path
		extRoots = tree.externalLibraryRoots()
	}
	resolved, resolveErr := resolvePluginNavigationPathWithRoots(projectRoot, extRoots, trimmed)
	cleanSlash := filepath.ToSlash(filepath.Clean(trimmed))
	resolvedSlash := ""
	if resolveErr == nil {
		resolvedSlash = filepath.ToSlash(filepath.Clean(resolved))
	}
	for _, b := range ph.w.allTabs() {
		if b == nil || b.input != nil || (b.disk != nil && b.disk.Kind != workspace.TextFile) {
			continue
		}
		bp := strings.TrimSpace(b.path.GetUntracked())
		if bp == "" {
			continue
		}
		bpSlash := filepath.ToSlash(filepath.Clean(bp))
		if bp == trimmed || bpSlash == cleanSlash || sameEditorPath(bp, trimmed) {
			return b
		}
		if resolvedSlash != "" && (bpSlash == resolvedSlash || sameEditorPath(bp, resolved)) {
			return b
		}
		if projectRoot != "" && !filepath.IsAbs(bp) && filepath.IsAbs(trimmed) {
			if sameEditorPath(filepath.Join(projectRoot, bp), trimmed) {
				return b
			}
		}
	}
	return nil
}

func (ph *pluginHost) notifyVirtualDocumentClosed(b *buffer) {
	if ph == nil || ph.editor == nil || b == nil || b.virtualDoc == nil {
		return
	}
	vdoc := b.virtualDoc
	if cur, ok := ph.editor.virtualDocs[vdoc.documentID]; ok && cur == vdoc {
		delete(ph.editor.virtualDocs, vdoc.documentID)
	}
	vdoc.dispose()
}

func (ph *pluginHost) detachVirtualDocument(b *buffer) {
	if b == nil || b.virtualDoc == nil {
		return
	}
	if ph != nil {
		ph.notifyVirtualDocumentClosed(b)
	} else {
		b.virtualDoc.dispose()
	}
	b.virtualDoc = nil
}

func (ph *pluginHost) cleanupVirtualDocument(docID string, gen uint64) {
	if ph == nil || ph.editor == nil || ph.w == nil {
		return
	}
	vdoc, ok := ph.editor.virtualDocs[docID]
	if !ok || vdoc == nil || vdoc.gen != gen {
		return
	}
	delete(ph.editor.virtualDocs, docID)
	vdoc.dispose()
	if vdoc.doc != nil && !ph.w.disposed {
		tabs := ph.w.documentTabs(vdoc.doc)
		if len(tabs) > 0 {
			ph.w.removeTabs(tabs)
		}
	}
}

func (ph *pluginHost) registerEditorV040Services(opts nativeext.ServiceOptions) {
	// 16. openVirtualDocument
	// Note on NSGo nativeext v0.7.0 handle boundary: nativeext.Host does not
	// expose a host-initiated release_handle call; the Go host detaches and
	// disposes all virtual-doc signals/state on tab close (preventing any
	// Go-side use-after-close), while the nativeext handle slot releases when
	// the plugin deactivates or closes.
	_ = ph.host.RegisterService(pluginapi.ServiceEditor, pluginapi.MethodEditorOpenVirtualDocument, opts,
		func(sctx *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.OpenVirtualDocumentRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, fmt.Errorf("invalid openVirtualDocument payload: %w", err)
			}
			payload.ID = strings.TrimSpace(payload.ID)
			payload.Title = strings.TrimSpace(payload.Title)
			if payload.ID == "" {
				return nil, fmt.Errorf("openVirtualDocument requires id")
			}
			if payload.Title == "" {
				payload.Title = payload.ID
			}
			langID := strings.ToLower(strings.TrimSpace(payload.LanguageID))
			docID := pluginVirtualDocumentID(req.ExtensionID, payload.ID)

			// Validate PersistPath confinement strictly inside this plugin's data_dir before mutating state.
			var rootDir, relPath, absPersist string
			if strings.TrimSpace(payload.PersistPath) != "" {
				var err error
				rootDir, relPath, absPersist, err = resolveConfinedVirtualPersistPath(
					ph.pluginDataDir(req.ExtensionID),
					payload.PersistPath,
				)
				if err != nil {
					return nil, fmt.Errorf("openVirtualDocument invalid persist_path: %w", err)
				}
			}

			// Reuse an already-open virtual document owned by the same plugin + ID.
			if existing, ok := ph.editor.virtualDocs[docID]; ok && existing != nil && existing.doc != nil {
				if tabs := ph.w.documentTabs(existing.doc); len(tabs) > 0 {
					tab := tabs[0]
					needReload := false
					existing.titleText = payload.Title
					if existing.scope != nil && !existing.scope.Disposed() && existing.title != nil {
						existing.title.Set(payload.Title)
					}
					if existing.readOnly != payload.ReadOnly {
						existing.readOnly = payload.ReadOnly
						if existing.doc.disk != nil {
							existing.doc.disk.ReadOnly = payload.ReadOnly
						}
						needReload = true
					}
					if langID != "" && tab.fileType != langID {
						existing.languageID = langID
						for _, t := range tabs {
							t.fileType = langID
						}
						needReload = true
					}
					// Protect unsaved user edits: only update content in place when the
					// existing virtual document is not dirty.
					if payload.Content != "" && !existing.doc.dirty.GetUntracked() {
						normalized := strings.ReplaceAll(payload.Content, "\r\n", "\n")
						if normalized != existing.doc.text {
							existing.doc.text = normalized
							existing.doc.version.Update(func(v uint64) uint64 { return v + 1 })
							initial := ""
							if existing.doc.disk != nil {
								initial = existing.doc.disk.Text
							}
							existing.doc.dirty.Set(normalized != initial && !existing.readOnly)
							needReload = true
						}
					}
					if needReload {
						existing.doc.reload.Update(func(n uint64) uint64 { return n + 1 })
					}
					if payload.Focus {
						ph.w.activateTab(tab, true)
					}
					return json.Marshal(pluginapi.OpenVirtualDocumentResponse{
						DocumentID: existing.documentID,
						Path:       existing.persistPath,
					})
				}
				// Tab was closed out from under us; clean stale entry and create fresh.
				existing.dispose()
				delete(ph.editor.virtualDocs, docID)
			}

			content := strings.ReplaceAll(payload.Content, "\r\n", "\n")
			var doc *document
			if absPersist != "" {
				diskDoc, created, err := openConfinedVirtualPersistDocument(rootDir, relPath, content)
				if err != nil {
					return nil, fmt.Errorf("openVirtualDocument persist file: %w", err)
				}
				diskDoc.ReadOnly = payload.ReadOnly
				doc = ph.w.newDocument(diskDoc, absPersist)
				if !created && payload.Content != "" && content != diskDoc.Text {
					doc.text = content
					doc.dirty.Set(!payload.ReadOnly)
				}
			} else {
				doc = ph.w.newDocumentState("", content, "\n")
			}

			ph.editor.nextGen++
			gen := ph.editor.nextGen
			if _, _, err := sctx.BindHandle(func() {
				ph.cleanupVirtualDocument(docID, gen)
			}); err != nil {
				return nil, err
			}

			vdocScope := newWorkbenchChildScope(ph.w.cx)
			vdoc := &pluginVirtualDocument{
				pluginID:    req.ExtensionID,
				id:          payload.ID,
				documentID:  docID,
				languageID:  langID,
				persistPath: absPersist,
				readOnly:    payload.ReadOnly,
				scope:       vdocScope,
				title:       core.NewSignal(vdocScope, payload.Title),
				titleText:   payload.Title,
				doc:         doc,
				gen:         gen,
			}
			doc.virtualDoc = vdoc
			ph.editor.virtualDocs[docID] = vdoc

			g := ph.w.group.Get()
			if g == nil {
				g = ph.w.newEditorGroup()
				ph.w.setActiveEditorGroup(g)
				ph.w.setActiveEditorLayout(&editorLayout{group: g})
			}
			tab := ph.w.insertTab(g, doc, editorOpening{background: !payload.Focus, keepFocus: !payload.Focus})
			if langID != "" {
				tab.fileType = langID
			} else if tab.fileType == "" {
				hint := absPersist
				if hint == "" {
					hint = payload.Title
				}
				tab.fileType = ph.w.detectFileType(hint, doc.text)
			}
			// Reload once if fileType was set after newTab (for non-disk virtual docs).
			if doc.disk == nil && tab.fileType != "" {
				doc.reload.Update(func(n uint64) uint64 { return n + 1 })
			}
			if payload.Focus {
				ph.w.activateTab(tab, true)
			}
			return json.Marshal(pluginapi.OpenVirtualDocumentResponse{
				DocumentID: vdoc.documentID,
				Path:       vdoc.persistPath,
			})
		})

	// 17. getDocument
	_ = ph.host.RegisterService(pluginapi.ServiceEditor, pluginapi.MethodEditorGetDocument, opts,
		func(_ *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.GetDocumentRequest
			if len(req.Payload) > 0 {
				if err := json.Unmarshal(req.Payload, &payload); err != nil {
					return nil, fmt.Errorf("invalid getDocument payload: %w", err)
				}
			}
			docID := strings.TrimSpace(payload.DocumentID)
			rawPath := strings.TrimSpace(payload.Path)
			var b *buffer
			switch {
			case docID != "":
				// DocumentID takes strict precedence over Path.
				b = ph.findTextBuffer(docID)
			case rawPath != "":
				b = ph.findTextBufferByPath(rawPath)
			default:
				b = ph.activeTextBuffer("")
			}
			if b == nil {
				return json.Marshal(pluginapi.GetDocumentResponse{HasDocument: false})
			}
			snap := snapshotBuffer(b)
			return json.Marshal(pluginapi.GetDocumentResponse{HasDocument: true, Document: &snap})
		})

	// 18. setEditorToolbar
	_ = ph.host.RegisterService(pluginapi.ServiceEditor, pluginapi.MethodEditorSetToolbar, opts,
		func(sctx *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.SetEditorToolbarRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, fmt.Errorf("invalid setEditorToolbar payload: %w", err)
			}
			payload.ID = strings.TrimSpace(payload.ID)
			if payload.ID == "" {
				return nil, fmt.Errorf("setEditorToolbar requires id")
			}
			key := req.ExtensionID + "\x00" + payload.ID

			// Empty Items clears/hides the toolbar registered under ID.
			if len(payload.Items) == 0 {
				if old, ok := ph.editor.toolbars[key]; ok {
					old.cb = nil
					old.dispose()
					delete(ph.editor.toolbars, key)
					ph.editor.toolbarsRev.Update(func(n uint64) uint64 { return n + 1 })
				}
				return nil, nil
			}

			// Validate and sanitize every toolbar item before mutating host state.
			resolved := make([]resolvedEditorToolbarItem, 0, len(payload.Items))
			seenKeys := make(map[string]int, len(payload.Items))
			for i, it := range payload.Items {
				var parsedSVG *core.SVG
				if strings.TrimSpace(it.IconSVG) != "" {
					var err error
					parsedSVG, err = ph.editor.cachedSanitizedSVG(it.IconSVG)
					if err != nil {
						return nil, fmt.Errorf("toolbar item %d (%q) icon_svg rejected: %w", i, it.ID, err)
					}
				}
				var iconName icons.Name
				if parsedSVG == nil && strings.TrimSpace(it.Icon) != "" {
					iconName = parsePluginToolbarIcon(it.Icon)
				}
				it.Options = slices.Clone(it.Options)
				kind := strings.ToLower(strings.TrimSpace(it.Kind))
				if kind == "" {
					kind = pluginapi.ToolbarItemButton
				}
				itemID := strings.TrimSpace(it.ID)
				if itemID == "" {
					itemID = fmt.Sprintf("item-%d", i)
				}
				baseKey := kind + ":" + itemID
				seenKeys[baseKey]++
				stableKey := baseKey
				if seenKeys[baseKey] > 1 {
					stableKey = fmt.Sprintf("%s#%d", baseKey, seenKeys[baseKey])
				}
				resolved = append(resolved, resolvedEditorToolbarItem{
					stableKey: stableKey,
					item:      it,
					svg:       parsedSVG,
					icon:      iconName,
				})
			}

			docFilter := strings.TrimSpace(payload.DocumentID)
			langFilter := strings.TrimSpace(payload.LanguageID)
			globFilter := strings.TrimSpace(payload.Glob)

			// Idempotent update in place when no new callback is provided and slot exists.
			// Updating tb.itemsSig updates individual toolbar items without remounting inputs/selects!
			if !req.HasCallback {
				if cur, exists := ph.editor.toolbars[key]; exists {
					filterChanged := cur.documentID != docFilter || cur.languageID != langFilter || cur.glob != globFilter
					cur.documentID = docFilter
					cur.languageID = langFilter
					cur.glob = globFilter
					cur.items = resolved
					if cur.scope != nil && !cur.scope.Disposed() && cur.itemsSig != nil {
						cur.itemsSig.Set(resolved)
					}
					if filterChanged {
						ph.editor.toolbarsRev.Update(func(n uint64) uint64 { return n + 1 })
					}
					return nil, nil
				}
			}

			ph.editor.nextGen++
			gen := ph.editor.nextGen
			_, cb, err := sctx.BindHandle(func() {
				if cur, ok := ph.editor.toolbars[key]; ok && cur.gen == gen {
					cur.cb = nil
					cur.dispose()
					delete(ph.editor.toolbars, key)
					ph.editor.toolbarsRev.Update(func(n uint64) uint64 { return n + 1 })
				}
			})
			if err != nil {
				return nil, err
			}

			// Preserve existing toolbar object when replacing callback on same slot so
			// mounted toolbar inputs/selects keep focus and IME composition intact.
			if old, exists := ph.editor.toolbars[key]; exists {
				filterChanged := old.documentID != docFilter || old.languageID != langFilter || old.glob != globFilter
				old.cb = cb
				old.gen = gen
				old.documentID = docFilter
				old.languageID = langFilter
				old.glob = globFilter
				old.items = resolved
				if old.scope != nil && !old.scope.Disposed() && old.itemsSig != nil {
					old.itemsSig.Set(resolved)
				}
				if filterChanged {
					ph.editor.toolbarsRev.Update(func(n uint64) uint64 { return n + 1 })
				}
				return nil, nil
			}

			tbScope := newWorkbenchChildScope(ph.w.cx)
			ph.editor.toolbars[key] = &pluginEditorToolbar{
				pluginID:   req.ExtensionID,
				id:         payload.ID,
				documentID: docFilter,
				languageID: langFilter,
				glob:       globFilter,
				scope:      tbScope,
				itemsSig:   core.NewSignalFunc(tbScope, resolved, nil),
				items:      resolved,
				cb:         cb,
				gen:        gen,
			}
			ph.editor.toolbarsRev.Update(func(n uint64) uint64 { return n + 1 })
			return nil, nil
		})
}

func parsePluginToolbarIcon(name string) icons.Name {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "":
		return ""
	case "run", "play":
		return icons.Run
	case "stop":
		return icons.Stop
	case "refresh", "reload":
		return icons.Refresh
	case "plus", "add":
		return icons.Plus
	case "close":
		return icons.Close
	case "delete", "trash":
		return icons.Delete
	case "copy":
		return icons.Copy
	case "lock", "readonly":
		return icons.Lock
	case "folder":
		return icons.Folder
	case "save":
		return icons.Save
	case "filter":
		return icons.Filter
	default:
		return parsePluginIcon(name)
	}
}

// matchesBuffer applies logical AND across all non-empty filters
// (DocumentID, LanguageID, Glob).
func (tb *pluginEditorToolbar) matchesBuffer(b *buffer) bool {
	if tb == nil || b == nil || len(tb.items) == 0 {
		return false
	}
	if tb.documentID != "" {
		docID := bufferDocID(b)
		if docID != tb.documentID {
			if bp := strings.TrimSpace(b.path.Get()); bp == "" || filepath.ToSlash(bp) != filepath.ToSlash(tb.documentID) {
				return false
			}
		}
	}
	if tb.languageID != "" {
		if !pluginLanguageMatches([]string{tb.languageID}, b.fileType) {
			return false
		}
	}
	if tb.glob != "" {
		if !bufferMatchesPluginGlob(b, tb.glob) {
			return false
		}
	}
	return true
}

func bufferMatchesPluginGlob(b *buffer, pattern string) bool {
	glob := strings.ReplaceAll(strings.TrimSpace(pattern), "\\", "/")
	if glob == "" {
		return true
	}
	var candidates []string
	if p := strings.TrimSpace(b.path.Get()); p != "" {
		slashed := filepath.ToSlash(p)
		candidates = append(candidates, slashed)
		if base := filepath.Base(p); base != "" && base != "." {
			candidates = append(candidates, base)
		}
	}
	if b.virtualDoc != nil {
		if t := strings.TrimSpace(b.virtualDoc.currentTitle()); t != "" {
			candidates = append(candidates, filepath.ToSlash(t))
		}
	}
	hasSlash := strings.Contains(glob, "/")
	for _, cand := range candidates {
		if ok, err := doublestar.Match(glob, cand); err == nil && ok {
			return true
		}
		if !hasSlash {
			if base := filepath.Base(cand); base != "" && base != "." {
				if ok, err := doublestar.Match(glob, base); err == nil && ok {
					return true
				}
			}
		}
	}
	return false
}

func (w *workbench) matchingPluginEditorToolbars(b *buffer) []*pluginEditorToolbar {
	if w == nil || w.plugins == nil || w.plugins.editor == nil || b == nil {
		return nil
	}
	w.plugins.editor.toolbarsRev.Get()
	if len(w.plugins.editor.toolbars) == 0 {
		return nil
	}
	var out []*pluginEditorToolbar
	for _, tb := range w.plugins.editor.toolbars {
		if tb.matchesBuffer(b) {
			out = append(out, tb)
		}
	}
	slices.SortFunc(out, func(a, b *pluginEditorToolbar) int {
		if c := strings.Compare(a.pluginID, b.pluginID); c != 0 {
			return c
		}
		return strings.Compare(a.id, b.id)
	})
	return out
}

func (w *workbench) dispatchPluginEditorToolbarEvent(tb *pluginEditorToolbar, b *buffer, ev pluginapi.ViewEvent) {
	if tb == nil || tb.cb == nil || w == nil || w.disposed {
		return
	}
	ev.DocumentID = bufferDocID(b)
	ev.NodeID = tb.id
	payload, err := json.Marshal(ev)
	if err != nil {
		return
	}
	_, _ = tb.cb.InvokeOnce(payload, pluginEventReplyLimit)
}

// pluginEditorToolbars renders matching plugin-registered header toolbars in
// the same slot used by httpToolbar / graphqlEditorToolbar.
// Both the toolbar list and each toolbar's items use keyed core.Each + signals
// so in-place toolbar updates preserve input focus and IME composition.
func (w *workbench) pluginEditorToolbars(cx *core.Scope, b *buffer) core.Node {
	if w == nil || w.plugins == nil || w.plugins.editor == nil {
		return core.Group{}
	}
	matching := core.NewMemoFunc(cx, func() []*pluginEditorToolbar {
		return w.matchingPluginEditorToolbars(b)
	}, slices.Equal)

	return core.Each(matching.Get, func(tb *pluginEditorToolbar) string {
		return tb.pluginID + "\x00" + tb.id
	}, func(cx *core.Scope, tbFn func() *pluginEditorToolbar, _ func() int) core.Node {
		tb := tbFn()
		return core.View{
			TestID: "plugin-editor-toolbar." + tb.id,
			Role:   core.RoleToolbar,
			Label:  tb.id,
			Style: row.Merge(core.Style{
				Gap:        6,
				Padding:    core.Symmetric(3, 8),
				Borders:    core.Edges{Bottom: 1},
				FlexShrink: core.NoShrink,
				AlignItems: core.AlignCenter,
			}),
			StyleFunc: func() core.Style {
				p := cx.Palette()
				return core.Style{
					Background:  p.Colors["raised"],
					BorderColor: p.Colors["line"],
				}
			},
			Children: []core.Node{
				core.Each(tb.itemsSig.Get, func(r resolvedEditorToolbarItem) string {
					return r.stableKey
				}, func(cx *core.Scope, itemFn func() resolvedEditorToolbarItem, idxFn func() int) core.Node {
					return w.renderPluginEditorToolbarItem(cx, tb, b, itemFn, idxFn)
				}),
			},
		}
	})
}

func (w *workbench) renderPluginEditorToolbarItem(
	cx *core.Scope,
	tb *pluginEditorToolbar,
	b *buffer,
	itemFn func() resolvedEditorToolbarItem,
	idxFn func() int,
) core.Node {
	initial := itemFn()
	itemID := strings.TrimSpace(initial.item.ID)
	if itemID == "" {
		itemID = fmt.Sprintf("item-%d", idxFn())
	}
	testID := "plugin-editor-toolbar." + tb.id + "." + itemID
	kind := strings.ToLower(strings.TrimSpace(initial.item.Kind))

	switch kind {
	case pluginapi.ToolbarItemSeparator:
		return core.View{
			TestID: testID,
			Style:  core.Style{Width: core.Pt(1), Height: core.Pt(16), FlexShrink: core.NoShrink},
			StyleFunc: func() core.Style {
				return core.Style{Background: role(cx, "line")()}
			},
		}

	case pluginapi.ToolbarItemSpacer:
		return core.View{TestID: testID, Style: fill}

	case pluginapi.ToolbarItemBadge:
		return core.View{
			TestID: testID,
			Style: center.Merge(core.Style{
				Height:       core.Pt(20),
				Padding:      core.Symmetric(0, 6),
				CornerRadius: 6,
				FlexShrink:   core.NoShrink,
			}),
			StyleFunc: func() core.Style {
				it := itemFn().item
				p := cx.Palette()
				bg := p.Colors["inactiveRow"]
				fg := p.Colors["secondary"]
				if it.Primary {
					bg = p.Selection
					fg = p.Accent
				} else if it.Danger {
					bg = p.Danger.Faded(0.16)
					fg = p.Danger
				}
				return core.Style{Background: bg, Color: fg}
			},
			Children: []core.Node{
				core.Text{
					ContentFunc: func() string {
						it := itemFn().item
						if it.Label != "" {
							return it.Label
						}
						return it.Value
					},
					Style: core.Style{FontSize: tinySize, FontWeight: ui.Semibold},
				},
			},
		}

	case pluginapi.ToolbarItemToggle:
		active := core.NewSignal(cx, initial.item.Active)
		lastRemoteActive := initial.item.Active
		cx.Effect(func() {
			remote := itemFn().item.Active
			if remote != lastRemoteActive {
				lastRemoteActive = remote
				active.Set(remote)
			}
		})
		var children []core.Node
		if initial.svg != nil || initial.icon != "" {
			children = append(children, core.SVGView{
				SVGFunc: func() *core.SVG {
					r := itemFn()
					if r.svg != nil {
						return r.svg
					}
					if r.icon != "" {
						return r.icon.SVG(cx.Dark(), 14)
					}
					return nil
				},
				Style: core.Style{Width: core.Pt(14), Height: core.Pt(14)},
			})
		}
		children = append(children, core.Text{
			ContentFunc: func() string {
				it := itemFn().item
				return firstNonEmpty(it.Label, it.Tooltip)
			},
			Style: core.Style{FontSize: labelSize, FontWeight: ui.Medium},
		})
		return base.Button{
			TestID: testID,
			LabelFunc: func() string {
				it := itemFn().item
				return firstNonEmpty(it.Tooltip, it.Label, itemID)
			},
			Selected: active.Get,
			Disabled: func() bool { return itemFn().item.Disabled },
			Style: row.Merge(core.Style{
				Height:       core.Pt(24),
				Padding:      core.Symmetric(0, 8),
				Gap:          4,
				CornerRadius: 4,
				AlignItems:   core.AlignCenter,
				FlexShrink:   core.NoShrink,
			}),
			StyleFunc: func() core.Style {
				p := cx.Palette()
				st := core.Style{
					Background:   core.Transparent,
					Color:        p.Text,
					Hover:        &core.Style{Background: p.SurfaceHover},
					FocusVisible: hoverStyle(cx).FocusVisible,
				}
				if active.Get() {
					st.Background = p.Selection
					st.Color = p.Accent
				}
				return st
			},
			OnPress: func(core.PressEvent) {
				next := !active.GetUntracked()
				active.Set(next)
				w.dispatchPluginEditorToolbarEvent(tb, b, pluginapi.ViewEvent{
					ItemID:    itemFn().item.ID,
					EventType: pluginapi.ViewEventChange,
					BoolValue: next,
				})
			},
			Children: children,
		}

	case pluginapi.ToolbarItemSelect:
		selected := core.NewSignal(cx, initial.item.Value)
		lastRemoteVal := initial.item.Value
		cx.Effect(func() {
			remote := itemFn().item.Value
			if remote != lastRemoteVal {
				lastRemoteVal = remote
				selected.Set(remote)
			}
		})
		return ui.Select[string]{
			TestID: testID,
			LabelFunc: func() string {
				it := itemFn().item
				return firstNonEmpty(it.Label, it.Tooltip, itemID)
			},
			PlaceholderFunc: func() string { return itemFn().item.Placeholder },
			OptionsFunc: func() []ui.Option[string] {
				raw := itemFn().item.Options
				opts := make([]ui.Option[string], 0, len(raw))
				for _, opt := range raw {
					opts = append(opts, ui.Option[string]{Value: opt, Label: opt})
				}
				return opts
			},
			Value:    selected.Get,
			Disabled: func() bool { return itemFn().item.Disabled },
			Style:    core.Style{Width: core.Pt(140), Height: core.Pt(24), FlexShrink: core.NoShrink},
			OnChange: func(val string) {
				selected.Set(val)
				w.dispatchPluginEditorToolbarEvent(tb, b, pluginapi.ViewEvent{
					ItemID:    itemFn().item.ID,
					EventType: pluginapi.ViewEventChange,
					Value:     val,
				})
			},
		}

	case pluginapi.ToolbarItemInput:
		val := core.NewSignal(cx, initial.item.Value)
		lastRemoteVal := initial.item.Value
		cx.Effect(func() {
			remote := itemFn().item.Value
			if remote != lastRemoteVal {
				lastRemoteVal = remote
				val.Set(remote)
			}
		})
		return ui.Input{
			TestID: testID,
			LabelFunc: func() string {
				it := itemFn().item
				return firstNonEmpty(it.Label, it.Placeholder, it.Tooltip, itemID)
			},
			PlaceholderFunc: func() string { return itemFn().item.Placeholder },
			Value:           val.Get,
			Disabled:        func() bool { return itemFn().item.Disabled },
			NoAutoCorrect:   true,
			SubmitBehavior:  core.SubmitBehaviorSubmit,
			Style:           core.Style{Width: core.Pt(160), Height: core.Pt(24), Padding: core.Symmetric(0, 6), CornerRadius: 4, FlexShrink: core.NoShrink},
			OnChange: func(text string) {
				val.Set(text)
				w.dispatchPluginEditorToolbarEvent(tb, b, pluginapi.ViewEvent{
					ItemID:    itemFn().item.ID,
					EventType: pluginapi.ViewEventChange,
					Value:     text,
				})
			},
			OnSubmit: func(text string) {
				val.Set(text)
				w.dispatchPluginEditorToolbarEvent(tb, b, pluginapi.ViewEvent{
					ItemID:    itemFn().item.ID,
					EventType: pluginapi.ViewEventSubmit,
					Value:     text,
				})
			},
		}

	default: // ToolbarItemButton
		variant := ui.ButtonOutline
		if initial.item.Primary {
			variant = ui.ButtonPrimary
		} else if initial.item.Danger {
			variant = ui.ButtonDanger
		} else if initial.item.Label == "" {
			variant = ui.ButtonGhost
		}
		var iconFn func() *core.SVG
		if initial.svg != nil || initial.icon != "" {
			iconFn = func() *core.SVG {
				r := itemFn()
				if r.svg != nil {
					return r.svg
				}
				if r.icon != "" {
					return r.icon.SVG(cx.Dark(), 14)
				}
				return nil
			}
		}
		return ui.Button{
			TestID:   testID,
			TextFunc: func() string { return itemFn().item.Label },
			LabelFunc: func() string {
				it := itemFn().item
				return firstNonEmpty(it.Tooltip, it.Label, itemID)
			},
			Icon:     iconFn,
			Variant:  variant,
			Size:     ui.SizeSmall,
			Disabled: func() bool { return itemFn().item.Disabled },
			Style:    core.Style{Height: core.Pt(24), CornerRadius: 4, FlexShrink: core.NoShrink},
			OnPress: func() {
				w.dispatchPluginEditorToolbarEvent(tb, b, pluginapi.ViewEvent{
					ItemID:    itemFn().item.ID,
					EventType: pluginapi.ViewEventToolbar,
				})
			},
		}
	}
}
