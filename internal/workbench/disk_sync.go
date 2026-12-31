package workbench

import (
	"context"
	"errors"
	"hash/fnv"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type focusGitMetaState struct {
	mu      sync.Mutex
	ready   bool
	hash    uint64
	syncGen atomic.Uint64
}

func (s *focusGitMetaState) markSynced() {
	s.syncGen.Add(1)
}

func (s *focusGitMetaState) syncedGen() uint64 {
	return s.syncGen.Load()
}

func (s *focusGitMetaState) isReady() bool {
	s.mu.Lock()
	ready := s.ready
	s.mu.Unlock()
	return ready
}

func (s *focusGitMetaState) seedIfUnset(hash uint64) {
	s.mu.Lock()
	if !s.ready {
		s.ready = true
		s.hash = hash
	}
	s.mu.Unlock()
}

func (s *focusGitMetaState) update(hash uint64) {
	s.mu.Lock()
	s.ready = true
	s.hash = hash
	s.mu.Unlock()
}

func (s *focusGitMetaState) checkAndUpdate(hash uint64) (changed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.ready {
		s.ready = true
		s.hash = hash
		return false
	}
	if s.hash == hash {
		return false
	}
	s.hash = hash
	return true
}

func (s *focusGitMetaState) reset() {
	s.mu.Lock()
	s.ready = false
	s.hash = 0
	s.mu.Unlock()
}

const (
	refreshProjectID                   = "project.refresh"
	syncOnFocusID                      = "files.syncOnFocus"
	defaultDeferredUnexpandedSyncDelay = 1500 * time.Millisecond
)

// watchWindowActivation triggers syncProject only on real OS window
// inactive->active transitions (when syncOnFocus is enabled). Reading
// w.project untracked is an intentional trade-off: in-app project tab switches
// keep the window active and must not invalidate Git/TODO/tree
// caches on every switch. External disk changes made while away are picked up
// on OS window reactivation, explicit Reload All from Disk, or the per-project
// background watchers.
func (w *workbench) watchWindowActivation() {
	var initialized bool
	var wasActive bool
	w.cx.Effect(func() {
		active := w.cx.Env().Lifecycle() == core.LifecycleActive
		sync := w.syncOnFocus.Get()
		if !initialized {
			initialized = true
			wasActive = active
			return
		}
		prevActive := wasActive
		wasActive = active
		if !active {
			if tree := w.project.GetUntracked(); tree != nil {
				tree.cancelDeferredUnexpandedCheck()
			}
			return
		}
		if !sync || prevActive {
			return
		}
		// Read the active project untracked so switching between already-open
		// project tabs inside an active window never triggers a full-project
		// disk/git/TODO resync storm.
		if tree := w.project.GetUntracked(); tree != nil {
			w.cx.AfterFunc(200*time.Millisecond, func() { w.syncProjectOnActivation(tree) })
		}
	})
}

type diskCheck struct {
	document *document
	baseline *workspace.Document
}

func (w *workbench) syncProject(tree *projectTree) {
	w.runSyncProject(tree, true)
}

func (w *workbench) syncProjectOnActivation(tree *projectTree) {
	w.runSyncProject(tree, false)
}

func (w *workbench) runSyncProject(tree *projectTree, forced bool) {
	if tree == nil || w.project.Get() != tree || w.closing.Get() || w.confirming {
		return
	}
	if tree.syncing {
		tree.resync = true
		if forced {
			tree.resyncForced = true
		}
		return
	}
	tree.cancelDeferredUnexpandedCheck()
	// Remote projects always perform the full sync path.
	if tree.remote != nil {
		forced = true
	}
	tree.syncing = true
	if forced {
		tree.focusGitMeta.markSynced()
		tree.git.refresh.Update(func(n uint64) uint64 { return n + 1 })
		tree.todo.invalidate()
		if tree.javaHierarchy != nil {
			tree.javaHierarchy.Invalidate()
		}
		if tree.springIndex != nil {
			tree.springIndex.Invalidate()
		}
		tree.refreshScopeContext()
	}

	type dirCheck struct {
		path    string
		id      uint64
		entries []fs.DirEntry
	}
	var localDirs []dirCheck
	seenDirs := make(map[string]bool)
	var batchSeq uint64
	addLocalDir := func(clean string) {
		if seenDirs[clean] {
			return
		}
		seenDirs[clean] = true
		if batchSeq == 0 {
			batchSeq = tree.nextBatchReadSeq()
		}
		tree.reads[clean] = batchSeq
		var prevEntries []fs.DirEntry
		if prev := tree.dirs[clean]; prev != nil {
			prevEntries = prev.Entries
		}
		localDirs = append(localDirs, dirCheck{path: clean, id: batchSeq, entries: prevEntries})
	}
	for _, name := range tree.expanded.Get() {
		clean, ok := isLocalProjectDirPath(tree, name)
		if !ok {
			if forced {
				tree.read(name)
			}
			continue
		}
		addLocalDir(clean)
	}
	if forced {
		addLocalDir(".")
	}

	compactFolders := w.projectCompactFolders.Get()
	layout := tree.jvmLayout.GetUntracked()
	var cachedDirs map[string]bool
	if compactFolders {
		cachedDirs = tree.snapshotCachedDirKeys()
	}

	var gitRoots []string
	if !forced && w.gitIntegrationEnabled() {
		roots := tree.git.roots.GetUntracked()
		gitRoots = make([]string, 0, len(roots)+1)
		for _, root := range roots {
			if root.Path != "" {
				gitRoots = append(gitRoots, root.Path)
			}
		}
		if len(gitRoots) == 0 && slices.ContainsFunc(tree.root.Entries, func(entry fs.DirEntry) bool { return entry.Name() == ".git" }) {
			gitRoots = append(gitRoots, tree.root.Path)
		}
	}

	var protected map[string]bool
	var remoteSeq uint64
	if tree.remote != nil {
		protected = tree.remoteProtectedDocuments()
		remoteSeq = tree.remote.nextSyncSeq()
	}
	var checks []diskCheck
	seen := make(map[*document]bool)
	for _, b := range w.allTabs() {
		d := b.document
		if d.disk != nil && !seen[d] {
			seen[d] = true
			checks = append(checks, diskCheck{d, d.disk})
		}
	}
	type result struct {
		check diskCheck
		next  *workspace.Document
		err   error
	}
	go func() {
		// Refresh directories before reading open tabs so remote projects load
		// updated remote directory caches before ReadEditorCurrent runs.
		var dirResults []dirBatchResult
		listed := make(map[string]bool, len(localDirs))
		for _, dc := range localDirs {
			listed[dc.path] = true
		}
		for _, dc := range localDirs {
			if tree.ctx.Err() != nil {
				return
			}
			var err error
			if tree.remote != nil {
				err = tree.remote.loadDirectoryWithSeq(tree.ctx, filepath.ToSlash(dc.path), protected, remoteSeq)
				if errors.Is(err, errStaleRemoteParentSync) {
					continue
				}
			}
			var dir *workspace.Folder
			if err == nil {
				dir, err = tree.root.List(dc.path)
			}
			if !forced && err == nil && dc.entries != nil && sameDirEntries(dc.entries, dir.Entries) {
				continue
			}
			dirResults = append(dirResults, dirBatchResult{path: dc.path, id: dc.id, dir: dir, err: err})
			if err == nil && compactFolders {
				dirResults = append(dirResults, tree.readCompactChildrenInBatch(dc.path, dir, batchSeq, remoteSeq, layout, protected, cachedDirs, listed)...)
			}
		}
		results := make([]result, 0, len(checks))
		for _, check := range checks {
			if tree.ctx.Err() != nil {
				return
			}
			if forced {
				next, err := check.baseline.ReadEditorCurrent()
				results = append(results, result{check, next, err})
				continue
			}
			next, changed, err := check.baseline.ReadEditorCurrentIfChanged()
			if changed || err != nil {
				results = append(results, result{check, next, err})
			}
		}
		gitMetaChanged := false
		if !forced && len(gitRoots) > 0 && tree.ctx.Err() == nil {
			gitMetaChanged = tree.focusGitMeta.checkAndUpdate(computeGitMetadataFingerprint(gitRoots))
		}
		w.cx.Post(func() {
			tree.syncing = false
			if w.project.Get() != tree || w.closing.Get() || w.confirming {
				return
			}
			var tabsChanged, dirsChanged, rootChanged bool
			w.cx.Batch(func() {
				for _, r := range results {
					if w.applyDiskCheck(tree, r.check, r.next, r.err) {
						tabsChanged = true
					}
				}
				if len(dirResults) > 0 {
					dirsChanged, rootChanged = tree.applyDirBatchResults(dirResults)
				}
				if !forced && (tabsChanged || dirsChanged || gitMetaChanged) {
					tree.focusGitMeta.markSynced()
					tree.git.refresh.Update(func(n uint64) uint64 { return n + 1 })
					tree.todo.invalidate()
					if tree.javaHierarchy != nil {
						tree.javaHierarchy.Invalidate()
					}
					if tree.springIndex != nil {
						tree.springIndex.Invalidate()
					}
					if gitMetaChanged && (tree.javaHierarchy != nil || tree.springIndex != nil) {
						tree.invalidateJavaFileCache()
					}
					if dirsChanged || rootChanged || gitMetaChanged {
						tree.refreshScopeContext()
					}
				}
			})
			if tree.resync {
				nextForced := tree.resyncForced
				tree.resync = false
				tree.resyncForced = false
				w.runSyncProject(tree, nextForced)
				return
			}
			if !forced && !tabsChanged && !dirsChanged && !gitMetaChanged && len(gitRoots) > 0 {
				w.scheduleDeferredUnexpandedCheck(tree)
			}
		})
	}()
}

func hashGitStatusForDeferredCheck(status *workspace.GitStatus) uint64 {
	h := fnv.New64a()
	if status == nil {
		return h.Sum64()
	}
	_, _ = h.Write([]byte(status.Branch + "\x00" + status.Upstream + "\x00"))
	for _, ch := range status.Changes {
		_, _ = h.Write([]byte(ch.Path + "\x00" + ch.Original + "\x00"))
		_, _ = h.Write([]byte{ch.Index, ch.Worktree, 0})
	}
	return h.Sum64()
}

// scheduleDeferredUnexpandedCheck runs a cancelable, low-priority background
// Git status probe after a calm focus-settle window so external edits or new
// untracked files inside unexpanded subdirectories are discovered without
// contending with initial focus-regain interaction or causing any UI signal
// writes on a no-op resume.
func (w *workbench) scheduleDeferredUnexpandedCheck(tree *projectTree) {
	if tree == nil || tree.remote != nil || w.project.Get() != tree || w.closing.Get() || w.confirming {
		return
	}
	if !w.gitIntegrationEnabled() || tree.git.busy.Get() || w.cx.Env().Lifecycle() != core.LifecycleActive {
		return
	}
	tree.cancelDeferredUnexpandedCheck()
	delay := tree.deferredSyncDelay
	if delay <= 0 {
		delay = defaultDeferredUnexpandedSyncDelay
	}
	deferredCtx, cancel := context.WithCancel(tree.ctx)
	tree.deferredSyncCancel = cancel

	baselineStatus := tree.git.status.GetUntracked()
	baselineNested := tree.git.nestedStatus.GetUntracked()
	roots := tree.git.roots.GetUntracked()
	var nestedRel []string
	for _, r := range roots {
		if r.Relative != "" && r.Relative != "." {
			nestedRel = append(nestedRel, r.Relative)
		}
	}

	go func() {
		posted := false
		defer func() {
			if !posted {
				cancel()
			}
		}()
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-deferredCtx.Done():
			return
		case <-timer.C:
		}
		if deferredCtx.Err() != nil {
			return
		}
		gitCtx := tree.root.GitOperationContext(deferredCtx)
		liveStatus, statusErr := tree.root.GitStatus(gitCtx)
		if deferredCtx.Err() != nil {
			return
		}
		changed := false
		if statusErr == nil {
			if baselineStatus != nil {
				changed = !gitStatusEqual(baselineStatus, &liveStatus)
			} else {
				changed = tree.focusGitStatus.checkAndUpdate(hashGitStatusForDeferredCheck(&liveStatus))
			}
		}
		if !changed && len(nestedRel) > 0 {
			merged := workspace.GitStatus{}
			for _, rel := range nestedRel {
				if deferredCtx.Err() != nil {
					return
				}
				sub, err := tree.root.GitRootFolder(rel)
				if err != nil {
					continue
				}
				st, err := sub.GitStatus(gitCtx)
				if err != nil {
					continue
				}
				prefix := strings.TrimSuffix(filepath.ToSlash(rel), "/") + "/"
				for _, ch := range st.Changes {
					p := ch
					p.Path = prefix + strings.TrimPrefix(ch.Path, "/")
					if p.Original != "" {
						p.Original = prefix + strings.TrimPrefix(p.Original, "/")
					}
					merged.Changes = append(merged.Changes, p)
				}
				for _, ig := range st.Ignored {
					merged.Ignored = append(merged.Ignored, prefix+strings.TrimPrefix(ig, "/"))
				}
			}
			var liveNested *workspace.GitStatus
			if len(merged.Changes) > 0 || len(merged.Ignored) > 0 {
				liveNested = &merged
			}
			if !gitStatusEqual(baselineNested, liveNested) {
				changed = true
			}
		}
		if !changed || deferredCtx.Err() != nil {
			return
		}
		posted = true
		w.cx.Post(func() {
			defer cancel()
			if deferredCtx.Err() != nil || w.project.Get() != tree || w.closing.Get() || w.confirming ||
				!w.gitIntegrationEnabled() || tree.git.busy.Get() {
				return
			}
			w.cx.Batch(func() {
				tree.git.refresh.Update(func(n uint64) uint64 { return n + 1 })
				tree.todo.invalidate()
				if tree.javaHierarchy != nil {
					tree.javaHierarchy.Invalidate()
				}
				if tree.springIndex != nil {
					tree.springIndex.Invalidate()
				}
				if tree.javaHierarchy != nil || tree.springIndex != nil {
					tree.invalidateJavaFileCache()
				}
				tree.refreshScopeContext()
			})
		})
	}()
}

func (w *workbench) applyDiskCheck(tree *projectTree, check diskCheck, next *workspace.Document, err error) bool {
	d := check.document
	open := w.allTabs()
	if d.disk != check.baseline || !slices.ContainsFunc(open, func(b *buffer) bool { return b.document == d }) {
		return false
	}
	if d.saving.Get() {
		if !d.refreshAfterSave {
			d.refreshAfterSave = true
			d.afterSave = append(d.afterSave, func(bool) {
				d.refreshAfterSave = false
				w.syncProject(tree)
			})
		}
		return false
	}
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, workspace.ErrRegular) {
			if d.dirty.Get() {
				d.conflict.Set(true)
			} else {
				d.message.Set(locales.OpenFileFailed(w.cx, d.path.Get(), w.reason(err)))
			}
			return true
		}
		return false
	}
	if d.disk.SameDiskVersion(next) && d.disk.Kind == next.Kind && d.disk.ReadOnly == next.ReadOnly {
		return false
	}
	if d.dirty.Get() {
		d.conflict.Set(true)
		return true
	}
	tree.invalidateJavaFileCache(d.path.Get())
	w.useDiskVersion(d, open, next, true)
	return true
}

func (w *workbench) useDiskVersion(d *document, tabs []*buffer, next *workspace.Document, keepView bool) {
	if d.sharedWindow {
		tabs = w.documentTabs(d)
	}
	oldText := d.text
	oldDisk := d.disk
	active := w.active.Get()
	var focused bool
	if active != nil && active.document == d {
		focused = w.pane.Get() == "editor"
	}
	d.disk, d.text = next, next.Text
	kindChanged := oldDisk.Kind != next.Kind || oldDisk.ReadOnly != next.ReadOnly
	if next.Text != oldText || kindChanged || next.Kind != workspace.TextFile {
		d.version.Update(func(v uint64) uint64 { return v + 1 })
	}
	d.endings.Set(next.LineEndings)
	d.dirty.Set(false)
	d.conflict.Set(false)
	d.message.Set("")
	if keepView && oldText == next.Text && !kindChanged && next.Kind == workspace.TextFile {
		return
	}
	for _, tab := range tabs {
		if tab.document != d {
			continue
		}
		tab.owner.configureViewerTab(tab)
		if keepView {
			if tab.initialView == nil {
				tab.initialView = &editorViewState{Selections: tab.ref.Selections(), Scroll: tab.ref.ScrollOffset()}
			}
			if oldText != next.Text || kindChanged || next.Kind != workspace.TextFile {
				tab.clearSelectionMatch()
			}
		} else {
			tab.initialView = nil
			tab.caret.Set(editor.Position{})
			tab.clearSelectionMatch()
		}
	}
	d.reload.Update(func(n uint64) uint64 { return n + 1 })
	if focused {
		w.focusActiveEditor()
	}
}
