package workbench

import (
	"errors"
	"io/fs"
	"slices"
	"time"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	refreshProjectID = "project.refresh"
	syncOnFocusID    = "files.syncOnFocus"
)

// watchWindowActivation triggers syncProject only on real OS window
// inactive->active transitions (when syncOnFocus is enabled). Reading
// w.project untracked is an intentional trade-off: in-app project tab switches
// keep the window active and must not invalidate EndpointIndex/Git/TODO/tree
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
		if !active || !sync || prevActive {
			return
		}
		// Read the active project untracked so switching between already-open
		// project tabs inside an active window never triggers a full-project
		// disk/git/endpoints/TODO resync storm.
		if tree := w.project.GetUntracked(); tree != nil {
			w.cx.AfterFunc(200*time.Millisecond, func() { w.syncProject(tree) })
		}
	})
}

type diskCheck struct {
	document *document
	baseline *workspace.Document
}

func (w *workbench) syncProject(tree *projectTree) {
	if tree == nil || w.project.Get() != tree || w.closing.Get() || w.confirming {
		return
	}
	if tree.syncing {
		tree.resync = true
		return
	}
	tree.syncing = true
	tree.git.refresh.Update(func(n uint64) uint64 { return n + 1 })
	tree.todo.invalidate()
	tree.endpoints.invalidate()
	if tree.javaHierarchy != nil {
		tree.javaHierarchy.Invalidate()
	}
	if tree.springIndex != nil {
		tree.springIndex.Invalidate()
	}
	tree.refreshScopeContext()
	for _, name := range tree.expanded.Get() {
		tree.read(name)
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
		results := make([]result, 0, len(checks))
		for _, check := range checks {
			if tree.ctx.Err() != nil {
				return
			}
			next, err := check.baseline.ReadEditorCurrent()
			results = append(results, result{check, next, err})
		}
		w.cx.Post(func() {
			tree.syncing = false
			if w.project.Get() != tree || w.closing.Get() || w.confirming {
				return
			}
			for _, r := range results {
				w.applyDiskCheck(tree, r.check, r.next, r.err)
			}
			if tree.resync {
				tree.resync = false
				w.syncProject(tree)
			}
		})
	}()
}

func (w *workbench) applyDiskCheck(tree *projectTree, check diskCheck, next *workspace.Document, err error) {
	d := check.document
	open := w.allTabs()
	if d.disk != check.baseline || !slices.ContainsFunc(open, func(b *buffer) bool { return b.document == d }) {
		return
	}
	if d.saving.Get() {
		if !d.refreshAfterSave {
			d.refreshAfterSave = true
			d.afterSave = append(d.afterSave, func(bool) {
				d.refreshAfterSave = false
				w.syncProject(tree)
			})
		}
		return
	}
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, workspace.ErrRegular) {
			if d.dirty.Get() {
				d.conflict.Set(true)
			} else {
				d.message.Set(locales.OpenFileFailed(w.cx, d.path.Get(), w.reason(err)))
			}
		}
		return
	}
	if d.disk.SameDiskVersion(next) && d.disk.Kind == next.Kind && d.disk.ReadOnly == next.ReadOnly {
		return
	}
	if d.dirty.Get() {
		d.conflict.Set(true)
		return
	}
	tree.invalidateJavaFileCache(d.path.Get())
	w.useDiskVersion(d, open, next, true)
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
