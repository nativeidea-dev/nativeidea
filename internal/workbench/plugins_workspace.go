package workbench

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	baseeditor "github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/nativeext"

	"github.com/nativeidea-dev/nativeidea-plugin-sdk/pkg/pluginapi"
	"github.com/nativeidea-dev/nativeidea/internal/plugins"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

const (
	pluginWorkspaceEventMaxTextBytes   = 512 << 10
	pluginWorkspaceTriggerScanMaxFiles = 4000
)

type pluginWorkspaceSub struct {
	id               uint64
	pluginID         string
	events           map[string]struct{}
	changeDebounceMs int
	cb               *nativeext.Callback
	active           bool
}

type pluginWorkspaceBufferSnap struct {
	relSlash string
	text     string
	version  uint64
	readOnly bool
}

type pluginWorkspaceReadSnap struct {
	folder      *workspace.Folder
	projectRoot string
	ctx         context.Context
	buffers     map[string]pluginWorkspaceBufferSnap
}

type pluginWorkspaceState struct {
	subs            map[uint64]*pluginWorkspaceSub
	nextSubID       uint64
	lastProjectRoot string
	lastTrusted     bool
	lastActiveDocID string
	triggerGen      uint64

	snapMu   sync.RWMutex
	readSnap pluginWorkspaceReadSnap

	debounceMu     sync.Mutex
	debounceTimers map[string]*time.Timer
}

func newPluginWorkspaceState() *pluginWorkspaceState {
	return &pluginWorkspaceState{
		subs:           make(map[uint64]*pluginWorkspaceSub),
		debounceTimers: make(map[string]*time.Timer),
	}
}

func (s *pluginWorkspaceState) snapshot() pluginWorkspaceReadSnap {
	if s == nil {
		return pluginWorkspaceReadSnap{}
	}
	s.snapMu.RLock()
	snap := s.readSnap
	s.snapMu.RUnlock()
	return snap
}

func (s *pluginWorkspaceState) setSnapshot(snap pluginWorkspaceReadSnap) {
	if s == nil {
		return
	}
	s.snapMu.Lock()
	s.readSnap = snap
	s.snapMu.Unlock()
}

func (s *pluginWorkspaceState) stopAllTimers() {
	if s == nil {
		return
	}
	s.debounceMu.Lock()
	timers := s.debounceTimers
	s.debounceTimers = make(map[string]*time.Timer)
	s.debounceMu.Unlock()
	for _, t := range timers {
		t.Stop()
	}
}

func (s *pluginWorkspaceState) stopTimersForSub(subID uint64) {
	if s == nil {
		return
	}
	prefix := fmt.Sprintf("%d:", subID)
	s.debounceMu.Lock()
	var toStop []*time.Timer
	for k, t := range s.debounceTimers {
		if strings.HasPrefix(k, prefix) {
			toStop = append(toStop, t)
			delete(s.debounceTimers, k)
		}
	}
	s.debounceMu.Unlock()
	for _, t := range toStop {
		t.Stop()
	}
}

func (s *pluginWorkspaceState) stopTimersForDoc(docID string) {
	if s == nil || docID == "" {
		return
	}
	suffix := ":" + docID
	s.debounceMu.Lock()
	var toStop []*time.Timer
	for k, t := range s.debounceTimers {
		if strings.HasSuffix(k, suffix) {
			toStop = append(toStop, t)
			delete(s.debounceTimers, k)
		}
	}
	s.debounceMu.Unlock()
	for _, t := range toStop {
		t.Stop()
	}
}

func (s *pluginWorkspaceState) reset() {
	if s == nil {
		return
	}
	s.stopAllTimers()
	for _, sub := range s.subs {
		sub.active = false
	}
	s.subs = make(map[uint64]*pluginWorkspaceSub)
	s.lastProjectRoot = ""
	s.lastTrusted = false
	s.lastActiveDocID = ""
	s.triggerGen++
	s.setSnapshot(pluginWorkspaceReadSnap{})
}

// syncWorkspaceReadSnapshot captures an immutable read-only view of the active
// project root and open text buffers on the engine goroutine so thread-safe
// findFiles and readFile calls can execute off the UI thread without races.
func (ph *pluginHost) syncWorkspaceReadSnapshot() {
	if ph == nil || ph.workspace == nil || ph.w == nil {
		return
	}
	var snap pluginWorkspaceReadSnap
	if tree := ph.w.project.Get(); tree != nil && tree.root != nil {
		snap.folder = tree.root
		snap.projectRoot = tree.root.Path
		snap.ctx = tree.ctx
	}
	tabs := ph.w.allTabs()
	if len(tabs) > 0 {
		bufs := make(map[string]pluginWorkspaceBufferSnap, len(tabs))
		for _, b := range tabs {
			if b == nil || b.input != nil || (b.disk != nil && b.disk.Kind != workspace.TextFile) {
				continue
			}
			bp := strings.TrimSpace(b.path.GetUntracked())
			if bp == "" {
				continue
			}
			relSlash, err := normalizePluginProjectRelPath(snap.projectRoot, bp)
			if err != nil {
				continue
			}
			bufs[relSlash] = pluginWorkspaceBufferSnap{
				relSlash: relSlash,
				text:     b.text,
				version:  b.version.GetUntracked(),
				readOnly: b.isReadOnly(),
			}
		}
		if len(bufs) > 0 {
			snap.buffers = bufs
		}
	}
	ph.workspace.setSnapshot(snap)
}

func (ph *pluginHost) registerWorkspaceServices(opts nativeext.ServiceOptions) {
	ws := ph.workspace
	threadSafeOpts := nativeext.ServiceOptions{ThreadSafe: true}

	// 1. info
	_ = ph.host.RegisterService(pluginapi.ServiceWorkspace, pluginapi.MethodWorkspaceInfo, opts,
		func(_ *nativeext.ServiceContext, _ nativeext.ServiceRequest) ([]byte, error) {
			resp := pluginapi.WorkspaceInfoResponse{}
			if tree := ph.w.project.Get(); tree != nil && tree.root != nil {
				resp.HasProject = true
				resp.ProjectRoot = tree.root.Path
				resp.Trusted = tree.trusted.Get()
			}
			seen := make(map[string]bool)
			for _, b := range ph.w.allTabs() {
				if b == nil || b.input != nil {
					continue
				}
				id := bufferDocID(b)
				if seen[id] {
					continue
				}
				seen[id] = true
				resp.OpenDocuments = append(resp.OpenDocuments, workspaceDocInfo(b))
			}
			if active := ph.w.active.Get(); active != nil && active.input == nil {
				resp.ActiveDocumentID = bufferDocID(active)
			}
			return json.Marshal(resp)
		})

	// 2. findFiles (ThreadSafe: true so disk traversal never blocks the NSGo UI goroutine)
	_ = ph.host.RegisterService(pluginapi.ServiceWorkspace, pluginapi.MethodWorkspaceFindFiles, threadSafeOpts,
		func(_ *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.WorkspaceFindFilesRequest
			if len(req.Payload) > 0 {
				if err := json.Unmarshal(req.Payload, &payload); err != nil {
					return nil, fmt.Errorf("invalid findFiles payload: %w", err)
				}
			}
			snap := ws.snapshot()
			if snap.folder == nil {
				return json.Marshal(pluginapi.WorkspaceFindFilesResponse{Files: []string{}})
			}
			parentCtx := snap.ctx
			if parentCtx == nil {
				parentCtx = context.Background()
			}
			ctx, cancel := context.WithTimeout(parentCtx, 10*time.Second)
			defer cancel()
			files, truncated, err := snap.folder.FindFiles(ctx, payload.IncludeGlobs, payload.ExcludeGlobs, payload.MaxResults)
			if err != nil {
				return nil, err
			}
			if files == nil {
				files = []string{}
			}
			return json.Marshal(pluginapi.WorkspaceFindFilesResponse{
				Files:     files,
				Truncated: truncated,
			})
		})

	// 3. readFile (ThreadSafe: true using immutable open-buffer snapshot + rooted disk I/O)
	_ = ph.host.RegisterService(pluginapi.ServiceWorkspace, pluginapi.MethodWorkspaceReadFile, threadSafeOpts,
		func(_ *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.WorkspaceReadFileRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, fmt.Errorf("invalid readFile payload: %w", err)
			}
			if payload.MaxBytes < 0 || payload.MaxBytes > workspace.MaxWorkspaceReadMaxBytes {
				return nil, fmt.Errorf("max_bytes %d exceeds allowed limit %d: %w",
					payload.MaxBytes, workspace.MaxWorkspaceReadMaxBytes, fs.ErrInvalid)
			}
			snap := ws.snapshot()
			if snap.folder == nil {
				return nil, nativeext.ErrNotFound
			}
			relSlash, err := normalizePluginProjectRelPath(snap.projectRoot, payload.Path)
			if err != nil {
				return nil, err
			}
			maxBytes := payload.MaxBytes
			if maxBytes == 0 {
				maxBytes = workspace.DefaultWorkspaceReadMaxBytes
			}

			if payload.PreferBuffer {
				if buf, ok := snap.buffers[relSlash]; ok {
					if len(buf.text) > maxBytes {
						return nil, fmt.Errorf("%w: %s (%d > %d)", workspace.ErrFileTooLarge, relSlash, len(buf.text), maxBytes)
					}
					return json.Marshal(pluginapi.WorkspaceReadFileResponse{
						Path:       relSlash,
						Text:       buf.text,
						Version:    buf.version,
						FromBuffer: true,
						ReadOnly:   buf.readOnly,
					})
				}
			}

			text, readOnly, err := snap.folder.ReadProjectFile(relSlash, maxBytes)
			if err != nil {
				return nil, err
			}
			return json.Marshal(pluginapi.WorkspaceReadFileResponse{
				Path:       relSlash,
				Text:       text,
				FromBuffer: false,
				ReadOnly:   readOnly,
			})
		})

	// 4. applyWorkspaceEdit
	_ = ph.host.RegisterService(pluginapi.ServiceWorkspace, pluginapi.MethodWorkspaceApplyWorkspaceEdit, opts,
		func(_ *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.ApplyWorkspaceEditRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, fmt.Errorf("invalid applyWorkspaceEdit payload: %w", err)
			}
			tree := ph.w.project.Get()
			if tree == nil || tree.root == nil {
				return nil, nativeext.ErrNotFound
			}
			resp, err := ph.applyPluginWorkspaceEdit(tree, payload.Title, payload.CreateFiles, payload.Edits, payload.OpenFirst)
			if err != nil {
				return nil, err
			}
			return json.Marshal(resp)
		})

	// 5. subscribeEvents
	_ = ph.host.RegisterService(pluginapi.ServiceWorkspace, pluginapi.MethodWorkspaceSubscribeEvents, opts,
		func(sctx *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.SubscribeWorkspaceEventsRequest
			if len(req.Payload) > 0 {
				if err := json.Unmarshal(req.Payload, &payload); err != nil {
					return nil, fmt.Errorf("invalid subscribeEvents payload: %w", err)
				}
			}
			if !req.HasCallback {
				return nil, fmt.Errorf("subscribeEvents requires a callback")
			}
			var filter map[string]struct{}
			if len(payload.Events) > 0 {
				filter = make(map[string]struct{}, len(payload.Events))
				for _, ev := range payload.Events {
					if trimmed := strings.TrimSpace(ev); trimmed != "" {
						filter[trimmed] = struct{}{}
					}
				}
			}
			debounceMs := payload.ChangeDebounceMs
			if debounceMs < 0 {
				debounceMs = 0
			}
			ws.nextSubID++
			subID := ws.nextSubID
			var sub *pluginWorkspaceSub
			_, cb, err := sctx.BindHandle(func() {
				if sub != nil {
					sub.active = false
				}
				delete(ws.subs, subID)
				ws.stopTimersForSub(subID)
			})
			if err != nil {
				return nil, err
			}
			sub = &pluginWorkspaceSub{
				id:               subID,
				pluginID:         req.ExtensionID,
				events:           filter,
				changeDebounceMs: debounceMs,
				cb:               cb,
				active:           true,
			}
			ws.subs[subID] = sub
			return nil, nil
		})
}

func workspaceDocInfo(b *buffer) pluginapi.WorkspaceDocumentInfo {
	p := filepath.ToSlash(strings.TrimSpace(b.path.GetUntracked()))
	return pluginapi.WorkspaceDocumentInfo{
		ID:         bufferDocID(b),
		Path:       p,
		LanguageID: b.fileType,
		Version:    b.version.GetUntracked(),
		Dirty:      b.dirty.GetUntracked(),
		ReadOnly:   b.isReadOnly(),
	}
}

func workspaceEventDoc(b *buffer, includeText bool) *pluginapi.WorkspaceEventDocument {
	if b == nil || b.input != nil {
		return nil
	}
	doc := &pluginapi.WorkspaceEventDocument{
		ID:         bufferDocID(b),
		Path:       filepath.ToSlash(strings.TrimSpace(b.path.GetUntracked())),
		LanguageID: b.fileType,
		Version:    b.version.GetUntracked(),
		Dirty:      b.dirty.GetUntracked(),
		ReadOnly:   b.isReadOnly(),
	}
	if includeText {
		if len(b.text) > pluginWorkspaceEventMaxTextBytes {
			doc.TextOmitted = true
		} else {
			doc.Text = b.text
		}
	}
	return doc
}

// normalizePluginProjectRelPath converts a project-relative path (or an absolute
// path strictly inside projectRoot) into a validated, slash-separated relative path.
// Rejects path traversal (".."), empty paths, and paths outside projectRoot.
func normalizePluginProjectRelPath(projectRoot, raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", &fs.PathError{Op: "path", Path: raw, Err: fs.ErrInvalid}
	}
	candidate := trimmed
	if filepath.IsAbs(candidate) {
		if projectRoot == "" {
			return "", &fs.PathError{Op: "path", Path: raw, Err: fs.ErrInvalid}
		}
		rel, err := filepath.Rel(projectRoot, filepath.Clean(candidate))
		if err != nil {
			return "", &fs.PathError{Op: "path", Path: raw, Err: fs.ErrInvalid}
		}
		candidate = rel
	} else {
		candidate = strings.ReplaceAll(candidate, "\\", "/")
		if strings.HasPrefix(candidate, "/") || hasWindowsDrivePrefix(candidate) {
			return "", &fs.PathError{Op: "path", Path: raw, Err: fs.ErrInvalid}
		}
	}
	cleanLocal := filepath.Clean(filepath.FromSlash(candidate))
	cleanSlash := filepath.ToSlash(cleanLocal)
	if cleanSlash == "" || cleanSlash == "." || !filepath.IsLocal(cleanLocal) || !fs.ValidPath(cleanSlash) {
		return "", &fs.PathError{Op: "path", Path: raw, Err: fs.ErrInvalid}
	}
	return cleanSlash, nil
}

func hasWindowsDrivePrefix(s string) bool {
	if len(s) < 2 || s[1] != ':' {
		return false
	}
	c := s[0]
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func validateLanguageTextEdit(path string, e pluginapi.LanguageTextEdit) (workspace.TextEdit, error) {
	if e.StartLine < 0 || e.StartColumn < 0 || e.EndLine < 0 || e.EndColumn < 0 {
		return workspace.TextEdit{}, fmt.Errorf("%s: negative edit coordinates (%d:%d..%d:%d): %w",
			path, e.StartLine, e.StartColumn, e.EndLine, e.EndColumn, fs.ErrInvalid)
	}
	if e.EndLine < e.StartLine || (e.EndLine == e.StartLine && e.EndColumn < e.StartColumn) {
		return workspace.TextEdit{}, fmt.Errorf("%s: inverted edit range (%d:%d..%d:%d): %w",
			path, e.StartLine, e.StartColumn, e.EndLine, e.EndColumn, fs.ErrInvalid)
	}
	return workspace.TextEdit{
		Start: workspace.Position{Line: e.StartLine, Column: e.StartColumn},
		End:   workspace.Position{Line: e.EndLine, Column: e.EndColumn},
		Text:  e.NewText,
	}, nil
}

// applyPluginWorkspaceEdit atomically applies file creations and multi-file edits
// inside a trusted project, enforcing Restricted Mode refusal, rooted os.OpenRoot
// safety, open-buffer Undo history, and tree.refactorUndo support.
func (ph *pluginHost) applyPluginWorkspaceEdit(
	tree *projectTree,
	_ string,
	createFiles []pluginapi.WorkspaceCreateFile,
	edits map[string][]pluginapi.LanguageTextEdit,
	openFirst bool,
) (pluginapi.ApplyWorkspaceEditResponse, error) {
	if tree == nil || tree.root == nil {
		return pluginapi.ApplyWorkspaceEditResponse{}, nativeext.ErrNotFound
	}
	if !tree.trusted.Get() {
		return pluginapi.ApplyWorkspaceEditResponse{}, fmt.Errorf("workspace edit refused: project is in Restricted Mode (untrusted)")
	}
	if ph.w.closing.Get() || ph.w.confirming {
		return pluginapi.ApplyWorkspaceEditResponse{}, workspace.ErrChanged
	}

	openSources := ph.w.refactorSources()

	type normalizedCreate struct {
		relSlash         string
		text             string
		overwriteIfEmpty bool
	}
	createsByPath := make(map[string]int, len(createFiles))
	creates := make([]normalizedCreate, 0, len(createFiles))
	var openEmptyOverwrites []workspace.FileEdits
	for _, cf := range createFiles {
		relSlash, err := normalizePluginProjectRelPath(tree.root.Path, cf.Path)
		if err != nil {
			return pluginapi.ApplyWorkspaceEditResponse{}, fmt.Errorf("invalid create_files path %q: %w", cf.Path, err)
		}
		if strings.EqualFold(strings.Split(relSlash, "/")[0], ".git") {
			return pluginapi.ApplyWorkspaceEditResponse{}, fmt.Errorf("refused to write inside .git: %s", relSlash)
		}
		if _, dup := createsByPath[relSlash]; dup {
			return pluginapi.ApplyWorkspaceEditResponse{}, fmt.Errorf("duplicate create_files entry %q", relSlash)
		}
		// If an OverwriteIfEmpty target is already open in an editor buffer, route
		// the replacement through the open-buffer refactorPlan so the editor stays
		// synchronized and receives a unified Undo step.
		relLocal := filepath.FromSlash(relSlash)
		if cf.OverwriteIfEmpty {
			if openSrc, isOpen := openSources[relLocal]; isOpen && openSrc.tab != nil {
				if openSrc.text != "" {
					return pluginapi.ApplyWorkspaceEditResponse{}, fmt.Errorf("%s is not empty: %w", relSlash, fs.ErrExist)
				}
				openEmptyOverwrites = append(openEmptyOverwrites, workspace.FileEdits{
					Path: relLocal,
					Edits: []workspace.TextEdit{{
						Start: workspace.Position{Line: 0, Column: 0},
						End:   workspace.Position{Line: 0, Column: 0},
						Text:  cf.Text,
					}},
				})
				continue
			}
		}
		createsByPath[relSlash] = len(creates)
		creates = append(creates, normalizedCreate{
			relSlash:         relSlash,
			text:             cf.Text,
			overwriteIfEmpty: cf.OverwriteIfEmpty,
		})
	}

	// Normalize, validate, and aggregate edit paths deterministically (including aliases pointing to the same file).
	editPaths := make([]string, 0, len(edits))
	normalizedEdits := make(map[string][]workspace.TextEdit, len(edits))
	rawKeys := make([]string, 0, len(edits))
	for rawPath := range edits {
		rawKeys = append(rawKeys, rawPath)
	}
	slices.Sort(rawKeys)
	virtualSnap := ph.snapshotVirtualDocKeys(true)
	for _, rawPath := range rawKeys {
		rawList := edits[rawPath]
		if len(rawList) == 0 {
			continue
		}
		var targetKey string
		if vdocID, isVirt := virtualSnap[strings.TrimSpace(rawPath)]; isVirt {
			targetKey = vdocID
		} else if vdocID, isVirt := virtualSnap[filepath.ToSlash(strings.TrimSpace(rawPath))]; isVirt {
			targetKey = vdocID
		} else {
			relSlash, err := normalizePluginProjectRelPath(tree.root.Path, rawPath)
			if err != nil {
				return pluginapi.ApplyWorkspaceEditResponse{}, fmt.Errorf("invalid edit path %q: %w", rawPath, err)
			}
			if strings.EqualFold(strings.Split(relSlash, "/")[0], ".git") {
				return pluginapi.ApplyWorkspaceEditResponse{}, fmt.Errorf("refused to edit inside .git: %s", relSlash)
			}
			targetKey = relSlash
		}
		wsEdits := make([]workspace.TextEdit, 0, len(rawList))
		for _, e := range rawList {
			converted, err := validateLanguageTextEdit(targetKey, e)
			if err != nil {
				return pluginapi.ApplyWorkspaceEditResponse{}, err
			}
			wsEdits = append(wsEdits, converted)
		}
		if _, exists := normalizedEdits[targetKey]; !exists {
			editPaths = append(editPaths, targetKey)
		}
		normalizedEdits[targetKey] = append(normalizedEdits[targetKey], wsEdits...)
	}
	slices.Sort(editPaths)

	// Separate edits targeting newly created files vs existing files.
	var existingFileEdits []workspace.FileEdits
	for _, relSlash := range editPaths {
		if idx, isCreated := createsByPath[relSlash]; isCreated {
			merged, err := workspace.MergeFileEditsStrict(nil, []workspace.FileEdits{{Path: relSlash, Edits: normalizedEdits[relSlash]}})
			if err != nil {
				return pluginapi.ApplyWorkspaceEditResponse{}, err
			}
			updated, err := workspace.ApplyTextEdits(creates[idx].text, merged[0].Edits)
			if err != nil {
				return pluginapi.ApplyWorkspaceEditResponse{}, fmt.Errorf("apply edit to created file %s: %w", relSlash, err)
			}
			creates[idx].text = updated
			continue
		}
		targetPath := filepath.FromSlash(relSlash)
		if isPluginVirtualDocumentID(relSlash) {
			targetPath = relSlash
		}
		existingFileEdits = append(existingFileEdits, workspace.FileEdits{
			Path:  targetPath,
			Edits: normalizedEdits[relSlash],
		})
	}
	if len(openEmptyOverwrites) > 0 {
		var err error
		existingFileEdits, err = workspace.MergeFileEditsStrict(openEmptyOverwrites, existingFileEdits)
		if err != nil {
			return pluginapi.ApplyWorkspaceEditResponse{}, err
		}
	} else if len(existingFileEdits) > 0 {
		var err error
		existingFileEdits, err = workspace.MergeFileEditsStrict(nil, existingFileEdits)
		if err != nil {
			return pluginapi.ApplyWorkspaceEditResponse{}, err
		}
	}

	// Build refactor plan for all existing files before mutating anything on disk.
	var plan *refactorPlan
	if len(existingFileEdits) > 0 {
		var err error
		plan, err = readRefactorPlan(tree.ctx, tree.root, openSources, existingFileEdits, "")
		if err != nil {
			return pluginapi.ApplyWorkspaceEditResponse{}, err
		}
		if !ph.w.refactorCurrent(plan) {
			return pluginapi.ApplyWorkspaceEditResponse{}, workspace.ErrChanged
		}
	}

	// 1. Apply unopened existing file edits via tree.root.ChangeDocuments (rooted atomic staging).
	var diskChanges []workspace.DocumentChange
	if plan != nil {
		for _, item := range plan.files {
			if item.before.disk == nil || (item.before.tab != nil && item.before.tab.virtualDoc != nil) {
				continue
			}
			change := workspace.DocumentChange{Before: item.before.disk}
			if item.before.tab == nil {
				text := item.after
				change.Text = &text
			}
			diskChanges = append(diskChanges, change)
		}
	}
	var updatedDisks map[string]*workspace.Document
	if len(diskChanges) > 0 {
		var err error
		updatedDisks, err = tree.root.ChangeDocuments(tree.ctx, diskChanges)
		if err != nil {
			return pluginapi.ApplyWorkspaceEditResponse{}, err
		}
	}

	// 2. Create new files (or overwrite empty files) with full rollback on failure.
	var createdPaths []string
	var overwrittenEmpty []normalizedCreate
	for _, cf := range creates {
		newlyCreated, err := tree.root.CreateWorkspaceFile(cf.relSlash, cf.text, cf.overwriteIfEmpty)
		if err != nil {
			// Roll back newly created files, overwritten empty files, and disk document edits.
			for i := len(createdPaths) - 1; i >= 0; i-- {
				_ = tree.root.RemoveWorkspaceFile(createdPaths[i])
			}
			for i := len(overwrittenEmpty) - 1; i >= 0; i-- {
				_ = tree.root.TruncateWorkspaceFileToEmpty(overwrittenEmpty[i].relSlash)
			}
			if plan != nil && len(updatedDisks) > 0 {
				var rollback []workspace.DocumentChange
				for _, f := range plan.files {
					if current := updatedDisks[f.file.Path]; current != nil {
						rollback = append(rollback, workspace.DocumentChange{Before: current, Text: &f.before.text})
					}
				}
				if len(rollback) > 0 {
					_, _ = tree.root.ChangeDocuments(tree.ctx, rollback)
				}
			}
			return pluginapi.ApplyWorkspaceEditResponse{}, err
		}
		if newlyCreated {
			createdPaths = append(createdPaths, cf.relSlash)
		} else {
			overwrittenEmpty = append(overwrittenEmpty, cf)
		}
	}

	// 3. Apply open buffer edits and record unified Undo plan (including OverwriteIfEmpty disk files).
	var modifiedPaths []string
	undo := new(refactorPlan)
	for _, ov := range overwrittenEmpty {
		modifiedPaths = append(modifiedPaths, ov.relSlash)
		relLocal := filepath.FromSlash(ov.relSlash)
		if nextDisk, err := tree.root.OpenDocument(relLocal); err == nil {
			undo.files = append(undo.files, refactorFile{
				file:   workspace.FileEdits{Path: relLocal},
				before: refactorSource{disk: nextDisk, text: ov.text},
				after:  "",
			})
		}
	}
	if plan != nil && len(plan.files) > 0 {
		openNow := ph.w.refactorSources()
		for _, item := range plan.files {
			name := item.file.Path
			modifiedPaths = append(modifiedPaths, filepath.ToSlash(name))
			inverse := refactorFile{file: workspace.FileEdits{Path: name}, after: item.before.text}
			if state := openNow[name]; state.tab != nil {
				var edits []baseeditor.Edit
				if len(item.file.Edits) == 0 {
					edits = []baseeditor.Edit{editorReplacement(state.text, item.after)}
				} else {
					edits = workbenchTextEdits(item.file.Edits)
				}
				if err := ph.w.applyBufferEdits(state.tab, edits); err != nil {
					return pluginapi.ApplyWorkspaceEditResponse{}, err
				}
				nextDisk := state.disk
				if state.tab.virtualDoc != nil && state.tab.disk != nil {
					saved, saveErr := state.tab.disk.Save(state.tab.text)
					if saveErr != nil {
						return pluginapi.ApplyWorkspaceEditResponse{}, saveErr
					}
					state.tab.disk = saved
					state.tab.dirty.Set(state.tab.text != saved.Text)
					nextDisk = saved
				}
				inverse.before = refactorSource{tab: state.tab, version: state.tab.version.GetUntracked(), disk: nextDisk, text: item.after}
			} else {
				inverse.before = refactorSource{disk: updatedDisks[name], text: item.after}
			}
			undo.files = append(undo.files, inverse)
		}
	}
	if len(undo.files) > 0 {
		tree.refactorUndo.Set(undo)
	}

	if len(createdPaths) > 0 || len(modifiedPaths) > 0 {
		tree.writeRevision++
		for _, p := range createdPaths {
			tree.read(filepath.Dir(filepath.FromSlash(p)))
		}
		if tree.git != nil && tree.git.started.Get() {
			ph.w.refreshGit(tree)
		}
		if tree.todo != nil {
			tree.todo.invalidate()
		}
		ph.syncWorkspaceReadSnapshot()
	}

	slices.Sort(createdPaths)
	slices.Sort(modifiedPaths)

	if openFirst {
		first := ""
		if len(createdPaths) > 0 {
			first = createdPaths[0]
		} else if len(modifiedPaths) > 0 {
			first = modifiedPaths[0]
		}
		if first != "" {
			ph.w.openFile(tree.root, filepath.FromSlash(first), false)
		}
	}

	return pluginapi.ApplyWorkspaceEditResponse{
		Applied:       true,
		ModifiedFiles: modifiedPaths,
		CreatedFiles:  createdPaths,
	}, nil
}

// --- Workspace Event Emitters & Activation Triggers ---

func (ph *pluginHost) openProjectTrees() []*projectTree {
	if ph == nil || ph.w == nil {
		return nil
	}
	seenPaths := make(map[string]bool)
	seenPtrs := make(map[*projectTree]bool)
	var out []*projectTree
	add := func(tree *projectTree) {
		if tree == nil || tree.root == nil || seenPtrs[tree] {
			return
		}
		if tree.root.Path != "" && seenPaths[tree.root.Path] {
			return
		}
		seenPtrs[tree] = true
		if tree.root.Path != "" {
			seenPaths[tree.root.Path] = true
		}
		out = append(out, tree)
	}
	collectWB := func(wb *workbench) {
		if wb == nil || wb.disposed {
			return
		}
		add(wb.project.GetUntracked())
		for _, pt := range wb.projectTabs.GetUntracked() {
			if pt != nil {
				add(pt.tree)
			}
		}
	}
	collectWB(ph.w)
	for _, candidate := range ph.w.liveWorkbenches() {
		collectWB(candidate)
	}
	return out
}

func (ph *pluginHost) triggerWorkspaceActivationForOpenProjects() {
	ph.triggerWorkspaceActivationForTrees(ph.openProjectTrees())
}

func (ph *pluginHost) triggerWorkspaceActivation(tree *projectTree) {
	if tree == nil || tree.root == nil {
		return
	}
	ph.triggerWorkspaceActivationForTrees([]*projectTree{tree})
}

func (ph *pluginHost) triggerWorkspaceActivationForTrees(trees []*projectTree) {
	if ph == nil || ph.workspace == nil || ph.manager == nil || len(trees) == 0 {
		return
	}
	// Skip scanning workspace files when no inactive enabled plugin declares
	// an onWorkspaceContains:<glob> activation event.
	if !ph.manager.HasPendingWorkspaceTrigger() {
		return
	}
	type scanTarget struct {
		tree *projectTree
		root *workspace.Folder
		ctx  context.Context
	}
	targets := make([]scanTarget, 0, len(trees))
	for _, tree := range trees {
		if tree == nil || tree.root == nil {
			continue
		}
		targets = append(targets, scanTarget{
			tree: tree,
			root: tree.root,
			ctx:  tree.ctx,
		})
	}
	if len(targets) == 0 {
		return
	}
	ph.workspace.triggerGen++
	gen := ph.workspace.triggerGen
	type scannedTreeFiles struct {
		tree  *projectTree
		files []string
	}
	go func() {
		results := make([]scannedTreeFiles, 0, len(targets))
		for _, target := range targets {
			parentCtx := target.ctx
			if parentCtx == nil {
				parentCtx = context.Background()
			}
			ctx, cancel := context.WithTimeout(parentCtx, 8*time.Second)
			found, _, err := target.root.FindFiles(ctx, nil, nil, pluginWorkspaceTriggerScanMaxFiles)
			cancel()
			if err != nil || parentCtx.Err() != nil || len(found) == 0 {
				continue
			}
			results = append(results, scannedTreeFiles{
				tree:  target.tree,
				files: found,
			})
		}
		if len(results) == 0 {
			return
		}
		ph.w.cx.Post(func() {
			if ph.w.cx.Disposed() || ph.w.disposed || ph.workspace.triggerGen != gen || ph.manager == nil {
				return
			}
			openNow := ph.openProjectTrees()
			seen := make(map[string]struct{})
			var files []string
			for _, res := range results {
				if !slices.Contains(openNow, res.tree) {
					continue
				}
				for _, f := range res.files {
					if _, ok := seen[f]; !ok {
						seen[f] = struct{}{}
						files = append(files, f)
					}
				}
			}
			if len(files) == 0 {
				return
			}
			mgr := ph.manager
			bgCtx := ph.iconCtx
			go func() {
				_ = mgr.TriggerWorkspace(plugins.WithOffEngine(bgCtx), files)
			}()
		})
	}()
}

func (ph *pluginHost) emitWorkspaceEvent(ev pluginapi.WorkspaceEvent) {
	if ph == nil || ph.workspace == nil || len(ph.workspace.subs) == 0 {
		return
	}
	data, err := json.Marshal(ev)
	if err != nil {
		return
	}
	ids := make([]uint64, 0, len(ph.workspace.subs))
	for id := range ph.workspace.subs {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		sub := ph.workspace.subs[id]
		if sub == nil || !sub.active || sub.cb == nil {
			continue
		}
		if len(sub.events) > 0 {
			if _, ok := sub.events[ev.Event]; !ok {
				continue
			}
		}
		_, _ = sub.cb.InvokeOnce(data, pluginEventReplyLimit)
	}
}

func (ph *pluginHost) notifyWorkspaceProjectChanged(tree *projectTree) {
	if ph == nil || ph.workspace == nil {
		return
	}
	ph.syncWorkspaceReadSnapshot()
	ws := ph.workspace
	nextRoot := ""
	nextTrusted := false
	if tree != nil && tree.root != nil {
		nextRoot = tree.root.Path
		nextTrusted = tree.trusted.Get()
	}
	if ws.lastProjectRoot == nextRoot && ws.lastTrusted == nextTrusted {
		return
	}
	prevRoot := ws.lastProjectRoot
	ws.lastProjectRoot = nextRoot
	ws.lastTrusted = nextTrusted
	if prevRoot != "" && prevRoot != nextRoot {
		ph.emitWorkspaceEvent(pluginapi.WorkspaceEvent{
			Event:       pluginapi.WorkspaceEventProjectClosed,
			ProjectRoot: prevRoot,
		})
	}
	if nextRoot != "" {
		ph.emitWorkspaceEvent(pluginapi.WorkspaceEvent{
			Event:       pluginapi.WorkspaceEventProjectOpened,
			ProjectRoot: nextRoot,
			Trusted:     nextTrusted,
		})
	}
}

func (ph *pluginHost) notifyWorkspaceActiveChanged(b *buffer) {
	if ph == nil || ph.workspace == nil {
		return
	}
	nextID := ""
	if b != nil && b.input == nil {
		nextID = bufferDocID(b)
	}
	if ph.workspace.lastActiveDocID == nextID {
		return
	}
	ph.workspace.lastActiveDocID = nextID
	ev := pluginapi.WorkspaceEvent{
		Event:    pluginapi.WorkspaceEventActiveChanged,
		Document: workspaceEventDoc(b, false),
	}
	if tree := ph.w.project.Get(); tree != nil && tree.root != nil {
		ev.ProjectRoot = tree.root.Path
		ev.Trusted = tree.trusted.Get()
	}
	ph.emitWorkspaceEvent(ev)
}

func (ph *pluginHost) notifyWorkspaceDocumentOpened(b *buffer) {
	if ph == nil || ph.workspace == nil || b == nil || b.input != nil {
		return
	}
	ph.syncWorkspaceReadSnapshot()
	if len(ph.workspace.subs) == 0 {
		return
	}
	ev := pluginapi.WorkspaceEvent{
		Event:    pluginapi.WorkspaceEventDocumentOpened,
		Document: workspaceEventDoc(b, true),
	}
	if tree := ph.w.project.Get(); tree != nil && tree.root != nil {
		ev.ProjectRoot = tree.root.Path
		ev.Trusted = tree.trusted.Get()
	}
	ph.emitWorkspaceEvent(ev)
}

func (ph *pluginHost) notifyWorkspaceDocumentSaved(b *buffer) {
	if ph == nil || ph.workspace == nil || b == nil || b.input != nil {
		return
	}
	ph.syncWorkspaceReadSnapshot()
	if len(ph.workspace.subs) == 0 {
		return
	}
	ev := pluginapi.WorkspaceEvent{
		Event:    pluginapi.WorkspaceEventDocumentSaved,
		Document: workspaceEventDoc(b, true),
	}
	if tree := ph.w.project.Get(); tree != nil && tree.root != nil {
		ev.ProjectRoot = tree.root.Path
		ev.Trusted = tree.trusted.Get()
	}
	ph.emitWorkspaceEvent(ev)
}

func (ph *pluginHost) notifyWorkspaceDocumentClosed(b *buffer) {
	if ph == nil || ph.workspace == nil || b == nil || b.input != nil {
		return
	}
	// Cancel any pending debounced document_changed timers for this document
	// immediately so stale change events never fire after close.
	ph.workspace.stopTimersForDoc(bufferDocID(b))
	ph.syncWorkspaceReadSnapshot()
	if len(ph.workspace.subs) == 0 {
		return
	}
	ev := pluginapi.WorkspaceEvent{
		Event:    pluginapi.WorkspaceEventDocumentClosed,
		Document: workspaceEventDoc(b, false),
	}
	if tree := ph.w.project.Get(); tree != nil && tree.root != nil {
		ev.ProjectRoot = tree.root.Path
		ev.Trusted = tree.trusted.Get()
	}
	ph.emitWorkspaceEvent(ev)
}

func (ph *pluginHost) notifyWorkspaceDocumentChanged(b *buffer) {
	if ph == nil || ph.workspace == nil || b == nil || b.input != nil {
		return
	}
	ph.syncWorkspaceReadSnapshot()
	if len(ph.workspace.subs) == 0 {
		return
	}
	ws := ph.workspace
	docID := bufferDocID(b)
	projectRoot := ""
	trusted := false
	if tree := ph.w.project.Get(); tree != nil && tree.root != nil {
		projectRoot = tree.root.Path
		trusted = tree.trusted.Get()
	}
	ids := make([]uint64, 0, len(ws.subs))
	for id := range ws.subs {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	cx := ph.w.cx
	for _, id := range ids {
		sub := ws.subs[id]
		if sub == nil || !sub.active || sub.cb == nil {
			continue
		}
		if len(sub.events) > 0 {
			if _, ok := sub.events[pluginapi.WorkspaceEventDocumentChanged]; !ok {
				continue
			}
		}
		if sub.changeDebounceMs <= 0 {
			ev := pluginapi.WorkspaceEvent{
				Event:       pluginapi.WorkspaceEventDocumentChanged,
				ProjectRoot: projectRoot,
				Trusted:     trusted,
				Document:    workspaceEventDoc(b, true),
			}
			if data, err := json.Marshal(ev); err == nil {
				_, _ = sub.cb.InvokeOnce(data, pluginEventReplyLimit)
			}
			continue
		}
		timerKey := fmt.Sprintf("%d:%s", sub.id, docID)
		capturedSub := sub
		capturedBuf := b
		delay := time.Duration(sub.changeDebounceMs) * time.Millisecond
		ws.debounceMu.Lock()
		if old := ws.debounceTimers[timerKey]; old != nil {
			old.Stop()
		}
		var timer *time.Timer
		timer = time.AfterFunc(delay, func() {
			ws.debounceMu.Lock()
			if ws.debounceTimers[timerKey] == timer {
				delete(ws.debounceTimers, timerKey)
			}
			ws.debounceMu.Unlock()
			if cx == nil || cx.Disposed() {
				return
			}
			cx.Post(func() {
				if cx.Disposed() || ph.w.disposed || !capturedSub.active || capturedSub.cb == nil {
					return
				}
				pRoot := ""
				pTrusted := false
				if tree := ph.w.project.Get(); tree != nil && tree.root != nil {
					pRoot = tree.root.Path
					pTrusted = tree.trusted.Get()
				}
				ev := pluginapi.WorkspaceEvent{
					Event:       pluginapi.WorkspaceEventDocumentChanged,
					ProjectRoot: pRoot,
					Trusted:     pTrusted,
					Document:    workspaceEventDoc(capturedBuf, true),
				}
				if data, err := json.Marshal(ev); err == nil {
					_, _ = capturedSub.cb.InvokeOnce(data, pluginEventReplyLimit)
				}
			})
		})
		ws.debounceTimers[timerKey] = timer
		ws.debounceMu.Unlock()
	}
}
