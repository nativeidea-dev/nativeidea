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

	"github.com/bmatcuk/doublestar/v4"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nativeext"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea-plugin-sdk/pkg/pluginapi"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

const pluginVirtualDocPrefix = "virtual:"

type pluginVirtualDocument struct {
	pluginID    string
	id          string
	documentID  string
	languageID  string
	persistPath string
	readOnly    bool
	title       *core.Signal[string]
	doc         *document
	gen         uint64
}

type resolvedEditorToolbarItem struct {
	item pluginapi.ViewToolbarItem
	svg  *core.SVG
	icon icons.Name
}

type pluginEditorToolbar struct {
	pluginID   string
	id         string
	documentID string
	languageID string
	glob       string
	items      []resolvedEditorToolbarItem
	cb         *nativeext.Callback
	gen        uint64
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

func (ph *pluginHost) pluginDataDir(pluginID string) string {
	if ph == nil {
		return ""
	}
	if ph.manager != nil {
		if dir := ph.manager.PluginDataDir(pluginID); dir != "" {
			return dir
		}
	}
	id := strings.TrimSpace(pluginID)
	if id == "" || id == "." || id == ".." || strings.ContainsAny(id, `/\:`+"\x00") || strings.Contains(id, "..") {
		return ""
	}
	if ph.w != nil && ph.w.cx != nil {
		if dataDir := ph.w.cx.DataDir(); dataDir != "" {
			return filepath.Join(dataDir, "plugins", "data", id)
		}
	}
	return ""
}

// resolveConfinedVirtualPersistPath validates that rawPath is strictly confined
// inside either the plugin's data_dir or the host's scratch directory.
// Relative paths are rooted inside dataDir. Any "..", drive/absolute escape,
// or symlink component (directory or file) is rejected using os.Root.
func resolveConfinedVirtualPersistPath(dataDir, scratchDir, rawPath string) (rootDir, relPath, absPath string, err error) {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" {
		return "", "", "", fmt.Errorf("persist_path is empty")
	}
	if strings.ContainsRune(trimmed, '\x00') {
		return "", "", "", &fs.PathError{Op: "persist", Path: rawPath, Err: fs.ErrInvalid}
	}

	tryUnderRoot := func(baseDir, candidate string) (string, string, bool, error) {
		if strings.TrimSpace(baseDir) == "" {
			return "", "", false, nil
		}
		cleanBase := filepath.Clean(baseDir)
		if rel, relErr := filepath.Rel(cleanBase, candidate); relErr == nil && rel != "." && filepath.IsLocal(rel) && fs.ValidPath(filepath.ToSlash(rel)) {
			return cleanBase, filepath.ToSlash(rel), true, nil
		}
		if evalBase, evalErr := filepath.EvalSymlinks(cleanBase); evalErr == nil {
			evalBase = filepath.Clean(evalBase)
			if rel, relErr := filepath.Rel(evalBase, candidate); relErr == nil && rel != "." && filepath.IsLocal(rel) && fs.ValidPath(filepath.ToSlash(rel)) {
				return evalBase, filepath.ToSlash(rel), true, nil
			}
		}
		return "", "", false, nil
	}

	var chosenRoot string
	var chosenRel string

	if filepath.IsAbs(trimmed) || (len(trimmed) >= 2 && trimmed[1] == ':') || strings.HasPrefix(trimmed, `\\`) {
		cleanAbs := filepath.Clean(trimmed)
		if r, rel, ok, e := tryUnderRoot(dataDir, cleanAbs); e != nil {
			return "", "", "", e
		} else if ok {
			chosenRoot, chosenRel = r, rel
		} else if r, rel, ok, e := tryUnderRoot(scratchDir, cleanAbs); e != nil {
			return "", "", "", e
		} else if ok {
			chosenRoot, chosenRel = r, rel
		} else {
			return "", "", "", &fs.PathError{Op: "persist", Path: rawPath, Err: fs.ErrPermission}
		}
	} else {
		if strings.TrimSpace(dataDir) == "" {
			return "", "", "", &fs.PathError{Op: "persist", Path: rawPath, Err: fs.ErrPermission}
		}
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
		chosenRoot = filepath.Clean(dataDir)
		chosenRel = cleanSlash
	}

	if err := os.MkdirAll(chosenRoot, 0o700); err != nil {
		return "", "", "", err
	}
	if canon, evalErr := filepath.EvalSymlinks(chosenRoot); evalErr == nil {
		chosenRoot = filepath.Clean(canon)
	}

	root, err := os.OpenRoot(chosenRoot)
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

	return chosenRoot, chosenRel, filepath.Join(chosenRoot, filepath.FromSlash(chosenRel)), nil
}

// ensureConfinedVirtualPersistFile creates parent directories and initializes
// the file via os.Root if it does not already exist.
func ensureConfinedVirtualPersistFile(rootDir, relPath, initialContent string) (created bool, err error) {
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return false, err
	}
	defer root.Close()

	parts := strings.Split(relPath, "/")
	for i := 0; i < len(parts)-1; i++ {
		dir := strings.Join(parts[:i+1], "/")
		info, statErr := root.Lstat(dir)
		if statErr == nil {
			if info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() {
				return false, &fs.PathError{Op: "mkdir", Path: dir, Err: fs.ErrPermission}
			}
			continue
		}
		if !errors.Is(statErr, fs.ErrNotExist) {
			return false, statErr
		}
		if mkErr := root.Mkdir(dir, 0o700); mkErr != nil && !errors.Is(mkErr, fs.ErrExist) {
			return false, mkErr
		}
	}

	info, statErr := root.Lstat(relPath)
	if statErr == nil {
		if info.Mode()&fs.ModeSymlink != 0 || info.IsDir() {
			return false, &fs.PathError{Op: "open", Path: relPath, Err: fs.ErrPermission}
		}
		return false, nil
	}
	if !errors.Is(statErr, fs.ErrNotExist) {
		return false, statErr
	}
	f, err := root.OpenFile(relPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return false, err
	}
	if _, err := f.WriteString(initialContent); err != nil {
		_ = f.Close()
		return false, err
	}
	if err := f.Close(); err != nil {
		return false, err
	}
	return true, nil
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
	if vdoc.doc != nil && !ph.w.disposed {
		tabs := ph.w.documentTabs(vdoc.doc)
		if len(tabs) > 0 {
			ph.w.removeTabs(tabs)
		}
	}
}

func (ph *pluginHost) registerEditorV040Services(opts nativeext.ServiceOptions) {
	// 16. openVirtualDocument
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

			// Validate PersistPath confinement strictly before mutating any state.
			var rootDir, relPath, absPersist string
			if strings.TrimSpace(payload.PersistPath) != "" {
				var err error
				rootDir, relPath, absPersist, err = resolveConfinedVirtualPersistPath(
					ph.pluginDataDir(req.ExtensionID),
					ph.w.scratchDirectory(),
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
					existing.title.Set(payload.Title)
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
					if payload.Content != "" && payload.Content != existing.doc.text {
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
				delete(ph.editor.virtualDocs, docID)
			}

			content := strings.ReplaceAll(payload.Content, "\r\n", "\n")
			var doc *document
			if absPersist != "" {
				created, err := ensureConfinedVirtualPersistFile(rootDir, relPath, content)
				if err != nil {
					return nil, fmt.Errorf("openVirtualDocument persist file: %w", err)
				}
				diskDoc, err := openLooseDocument(absPersist, workspace.EncodingOptions{Fallback: "utf-8"})
				if err != nil {
					return nil, fmt.Errorf("openVirtualDocument open persisted file: %w", err)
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

			vdoc := &pluginVirtualDocument{
				pluginID:    req.ExtensionID,
				id:          payload.ID,
				documentID:  docID,
				languageID:  langID,
				persistPath: absPersist,
				readOnly:    payload.ReadOnly,
				title:       core.NewSignal(ph.w.cx, payload.Title),
				doc:         doc,
				gen:         gen,
			}
			doc.virtualDoc = vdoc
			ph.editor.virtualDocs[docID] = vdoc

			g := ph.w.group.Get()
			if g == nil {
				g = ph.w.newEditorGroup()
				ph.w.group.Set(g)
				ph.w.editorLayout.Set(&editorLayout{group: g})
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
					delete(ph.editor.toolbars, key)
					ph.editor.toolbarsRev.Update(func(n uint64) uint64 { return n + 1 })
				}
				return nil, nil
			}

			// Validate and sanitize every toolbar item before mutating host state.
			resolved := make([]resolvedEditorToolbarItem, 0, len(payload.Items))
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
				resolved = append(resolved, resolvedEditorToolbarItem{
					item: it,
					svg:  parsedSVG,
					icon: iconName,
				})
			}

			docFilter := strings.TrimSpace(payload.DocumentID)
			langFilter := strings.TrimSpace(payload.LanguageID)
			globFilter := strings.TrimSpace(payload.Glob)

			// Idempotent update in place when no new callback is provided and slot exists.
			if !req.HasCallback {
				if cur, exists := ph.editor.toolbars[key]; exists {
					cur.documentID = docFilter
					cur.languageID = langFilter
					cur.glob = globFilter
					cur.items = resolved
					ph.editor.toolbarsRev.Update(func(n uint64) uint64 { return n + 1 })
					return nil, nil
				}
			}

			ph.editor.nextGen++
			gen := ph.editor.nextGen
			_, cb, err := sctx.BindHandle(func() {
				if cur, ok := ph.editor.toolbars[key]; ok && cur.gen == gen {
					cur.cb = nil
					delete(ph.editor.toolbars, key)
					ph.editor.toolbarsRev.Update(func(n uint64) uint64 { return n + 1 })
				}
			})
			if err != nil {
				return nil, err
			}
			if old, exists := ph.editor.toolbars[key]; exists {
				old.cb = nil
			}
			ph.editor.toolbars[key] = &pluginEditorToolbar{
				pluginID:   req.ExtensionID,
				id:         payload.ID,
				documentID: docFilter,
				languageID: langFilter,
				glob:       globFilter,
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
		if t := strings.TrimSpace(b.virtualDoc.title.Get()); t != "" {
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
func (w *workbench) pluginEditorToolbars(cx *core.Scope, b *buffer) core.Node {
	if w == nil || w.plugins == nil || w.plugins.editor == nil {
		return core.Group{}
	}
	return core.Dynamic(func(cx *core.Scope) core.Node {
		toolbars := w.matchingPluginEditorToolbars(b)
		if len(toolbars) == 0 {
			return nil
		}
		bars := make([]core.Node, 0, len(toolbars))
		for _, toolbar := range toolbars {
			tb := toolbar
			children := make([]core.Node, 0, len(tb.items))
			for idx, resolved := range tb.items {
				children = append(children, w.renderPluginEditorToolbarItem(cx, tb, b, idx, resolved))
			}
			bars = append(bars, core.View{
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
				Children: children,
			})
		}
		return core.Group(bars)
	})
}

func (w *workbench) renderPluginEditorToolbarItem(
	cx *core.Scope,
	tb *pluginEditorToolbar,
	b *buffer,
	idx int,
	resolved resolvedEditorToolbarItem,
) core.Node {
	it := resolved.item
	itemID := it.ID
	if itemID == "" {
		itemID = fmt.Sprintf("item-%d", idx)
	}
	testID := "plugin-editor-toolbar." + tb.id + "." + itemID
	kind := strings.ToLower(strings.TrimSpace(it.Kind))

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
		label := it.Label
		if label == "" {
			label = it.Value
		}
		variant := ""
		if it.Primary {
			variant = "primary"
		} else if it.Danger {
			variant = "danger"
		}
		return pluginBadgeChip(cx, testID, label, variant)

	case pluginapi.ToolbarItemToggle:
		active := core.NewSignal(cx, it.Active)
		label := it.Label
		if label == "" {
			label = it.Tooltip
		}
		var iconFn func() *core.SVG
		if resolved.svg != nil {
			svg := resolved.svg
			iconFn = func() *core.SVG { return svg }
		} else if resolved.icon != "" {
			iconName := resolved.icon
			iconFn = func() *core.SVG { return iconName.SVG(cx.Dark(), 14) }
		}
		return core.Dynamic(func(cx *core.Scope) core.Node {
			variant := ui.ButtonGhost
			if active.Get() {
				variant = ui.ButtonTinted
			}
			return ui.Button{
				TestID:   testID,
				Text:     label,
				Label:    firstNonEmpty(it.Tooltip, label, itemID),
				Icon:     iconFn,
				Variant:  variant,
				Size:     ui.SizeSmall,
				Disabled: func() bool { return it.Disabled },
				Style:    core.Style{Height: core.Pt(24), CornerRadius: 4, FlexShrink: core.NoShrink},
				OnPress: func() {
					next := !active.GetUntracked()
					active.Set(next)
					w.dispatchPluginEditorToolbarEvent(tb, b, pluginapi.ViewEvent{
						ItemID:    it.ID,
						EventType: pluginapi.ViewEventChange,
						BoolValue: next,
					})
				},
			}
		})

	case pluginapi.ToolbarItemSelect:
		selected := core.NewSignal(cx, it.Value)
		opts := make([]ui.Option[string], 0, len(it.Options))
		for _, opt := range it.Options {
			opts = append(opts, ui.Option[string]{Value: opt, Label: opt})
		}
		return ui.Select[string]{
			TestID:      testID,
			Label:       firstNonEmpty(it.Label, it.Tooltip, itemID),
			Placeholder: it.Placeholder,
			Options:     opts,
			Value:       selected.Get,
			Disabled:    func() bool { return it.Disabled },
			Style:       core.Style{Width: core.Pt(140), Height: core.Pt(24), FlexShrink: core.NoShrink},
			OnChange: func(val string) {
				selected.Set(val)
				w.dispatchPluginEditorToolbarEvent(tb, b, pluginapi.ViewEvent{
					ItemID:    it.ID,
					EventType: pluginapi.ViewEventChange,
					Value:     val,
				})
			},
		}

	case pluginapi.ToolbarItemInput:
		val := core.NewSignal(cx, it.Value)
		return ui.Input{
			TestID:         testID,
			Label:          firstNonEmpty(it.Label, it.Placeholder, it.Tooltip, itemID),
			Placeholder:    it.Placeholder,
			Value:          val.Get,
			Disabled:       func() bool { return it.Disabled },
			NoAutoCorrect:  true,
			SubmitBehavior: core.SubmitBehaviorSubmit,
			Style:          core.Style{Width: core.Pt(160), Height: core.Pt(24), Padding: core.Symmetric(0, 6), CornerRadius: 4, FlexShrink: core.NoShrink},
			OnChange: func(text string) {
				val.Set(text)
				w.dispatchPluginEditorToolbarEvent(tb, b, pluginapi.ViewEvent{
					ItemID:    it.ID,
					EventType: pluginapi.ViewEventChange,
					Value:     text,
				})
			},
			OnSubmit: func(text string) {
				val.Set(text)
				w.dispatchPluginEditorToolbarEvent(tb, b, pluginapi.ViewEvent{
					ItemID:    it.ID,
					EventType: pluginapi.ViewEventSubmit,
					Value:     text,
				})
			},
		}

	default: // ToolbarItemButton
		variant := ui.ButtonOutline
		if it.Primary {
			variant = ui.ButtonPrimary
		} else if it.Danger {
			variant = ui.ButtonDanger
		} else if it.Label == "" {
			variant = ui.ButtonGhost
		}
		var iconFn func() *core.SVG
		if resolved.svg != nil {
			svg := resolved.svg
			iconFn = func() *core.SVG { return svg }
		} else if resolved.icon != "" {
			iconName := resolved.icon
			iconFn = func() *core.SVG { return iconName.SVG(cx.Dark(), 14) }
		}
		return ui.Button{
			TestID:   testID,
			Text:     it.Label,
			Label:    firstNonEmpty(it.Tooltip, it.Label, itemID),
			Icon:     iconFn,
			Variant:  variant,
			Size:     ui.SizeSmall,
			Disabled: func() bool { return it.Disabled },
			Style:    core.Style{Height: core.Pt(24), CornerRadius: 4, FlexShrink: core.NoShrink},
			OnPress: func() {
				w.dispatchPluginEditorToolbarEvent(tb, b, pluginapi.ViewEvent{
					ItemID:    it.ID,
					EventType: pluginapi.ViewEventToolbar,
				})
			},
		}
	}
}
