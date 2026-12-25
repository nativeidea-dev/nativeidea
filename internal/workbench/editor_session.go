package workbench

import (
	"maps"
	"path/filepath"
	"slices"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/docking"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

type editorSession struct {
	Layout        *savedEditorLayout
	ProjectHidden bool
	Expanded      []string
	ProjectScope  string
	Docks         *docking.Layout
}

type savedEditorLayout struct {
	First, Second *savedEditorLayout
	Axis          base.Axis
	Sizes         [2]core.Points
	Tabs          []savedEditorTab
	Selected      string
	Focused       bool
}

type savedEditorTab struct {
	Path    string
	Pinned  bool
	Preview bool
	View    editorViewState
}

func (w *workbench) watchEditorSession() {
	w.cx.Effect(func() {
		if w.project.Get() == nil {
			return
		}
		w.trackSessionChanges(w.editorLayout.Get())
		w.group.Get()
		w.project.Get().docks.layout.Get()
		w.project.Get().expanded.Get()
		w.project.Get().scopeView.name.Get()
		w.cx.AfterFunc(400*time.Millisecond, w.saveEditorSession)
	})
}

func (w *workbench) trackSessionChanges(l *editorLayout) {
	if l.group == nil {
		l.sizes.Get()
		w.trackSessionChanges(l.first)
		w.trackSessionChanges(l.second)
		return
	}
	l.group.active.Get()
	for _, tab := range l.group.tabs.Get() {
		tab.path.Get()
		tab.pinned.Get()
		tab.preview.Get()
		tab.viewChanged.Get()
	}
}

func (w *workbench) saveEditorSession() {
	w.storeEditorSession(true)
}

func (w *workbench) saveClosingEditorSession() {
	w.flushRecentFiles()
	w.storeEditorSession(!w.exitPreferences.Get().CloseTabs)
	w.flushPendingStartupProject()
}

func (w *workbench) storeEditorSession(keepTabs bool) {
	tree := w.project.Get()
	if tree == nil {
		return
	}
	w.storeProjectSession(tree, w.editorLayout.Get(), w.group.Get(), keepTabs)
}

func (w *workbench) storeProjectSession(tree *projectTree, layout *editorLayout, focused *editorGroup, keepTabs bool) {
	if tree == nil {
		return
	}
	session := w.buildProjectSession(tree, layout, focused, keepTabs)
	sessions := w.sessions.GetUntracked()
	next := make(map[string]editorSession, len(sessions)+1)
	maps.Copy(next, sessions)
	next[tree.root.Path] = session
	// Also flush any background tabs queued during recent project-tab switches
	// in the same single storage write.
	if len(w.pendingSessionTabs) > 0 {
		openTabs := w.projectTabs.GetUntracked()
		for tab := range w.pendingSessionTabs {
			if tab == nil || tab.tree == nil || tab.tree == tree || !slices.Contains(openTabs, tab) {
				continue
			}
			next[tab.tree.root.Path] = w.buildProjectSession(tab.tree, tab.editorLayout, tab.group, true)
		}
		clear(w.pendingSessionTabs)
	}
	w.storeSetting(w.sessions.Set(next))
}

func (w *workbench) buildProjectSession(tree *projectTree, layout *editorLayout, focused *editorGroup, keepTabs bool) editorSession {
	dockLayout := tree.docks.layout.Get()
	session := editorSession{
		Expanded:     slices.Clone(tree.expanded.Get()),
		ProjectScope: tree.scopeView.name.Get(),
		Docks:        &dockLayout,
	}
	if keepTabs && layout != nil {
		session.Layout = w.snapshotLayoutFor(layout, focused)
	}
	return session
}

func (w *workbench) snapshotLayoutFor(l *editorLayout, focused *editorGroup) *savedEditorLayout {
	if l.group == nil {
		first, second := w.snapshotLayoutFor(l.first, focused), w.snapshotLayoutFor(l.second, focused)
		if first == nil {
			return second
		}
		if second == nil {
			return first
		}
		return &savedEditorLayout{Axis: l.axis, Sizes: l.sizes.Get(), First: first, Second: second}
	}
	g := l.group
	saved := &savedEditorLayout{Focused: focused == g}
	if b := g.active.Get(); b != nil {
		saved.Selected = b.path.Get()
	}
	for _, tab := range g.tabs.Get() {
		if tab.disk == nil {
			continue
		}
		view := tab.initialView
		if view == nil {
			view = &editorViewState{Selections: tab.ref.Selections(), Scroll: tab.ref.ScrollOffset()}
		}
		if tab.markdown != nil {
			view.MarkdownMode = tab.markdown.mode.Get()
			view.MarkdownScroll = tab.markdown.offset
			view.MarkdownZoom = tab.markdown.zoom.Get()
		}
		view.AsText = tab.disk.AsText
		if tab.image != nil {
			view.ImageView = tab.image.view.Get()
		}
		if tab.hex != nil {
			view.HexScroll = tab.hex.scrollTop.Get()
			view.HexSelection = tab.hex.selected.Get()
		}
		saved.Tabs = append(saved.Tabs, savedEditorTab{Path: tab.path.Get(), Pinned: tab.pinned.Get(), Preview: tab.preview.Get(), View: *view})
	}
	if len(saved.Tabs) == 0 {
		return nil
	}
	return saved
}

// The restore worker reads through the same rooted file service as Project.
// The same file can appear in several saved groups and is read just once.
func readSessionDocuments(root *workspace.Folder, scratches string, l *savedEditorLayout, reads map[string]*workspace.Document, options ...workspace.EncodingOptions) {
	if l == nil {
		return
	}
	for _, tab := range l.Tabs {
		if !filepath.IsLocal(tab.Path) && !scratchFilePath(scratches, tab.Path) || filepath.Clean(tab.Path) != tab.Path {
			continue
		}
		if _, read := reads[tab.Path]; !read {
			doc, _ := openWorkbenchDocumentAs(root, scratches, tab.Path, tab.View.AsText, options...)
			reads[tab.Path] = doc
		}
	}
	readSessionDocuments(root, scratches, l.First, reads, options...)
	readSessionDocuments(root, scratches, l.Second, reads, options...)
}

func (w *workbench) restoreEditorSession(tree *projectTree, session editorSession, reads map[string]*workspace.Document) {
	tree.restoreDocks(session.Docks, session.ProjectHidden)
	tree.setProjectScope(session.ProjectScope)
	if len(session.Expanded) > 0 {
		tree.expanded.Set(slices.Clone(session.Expanded))
		for _, path := range session.Expanded {
			if path != "." {
				tree.read(path)
			}
		}
	}
	documents := make(map[string]*document)
	var focused *editorGroup
	var restore func(*savedEditorLayout) *editorLayout
	restore = func(saved *savedEditorLayout) *editorLayout {
		if saved == nil {
			return nil
		}
		if saved.First != nil || saved.Second != nil {
			first, second := restore(saved.First), restore(saved.Second)
			if first == nil {
				return second
			}
			if second == nil {
				return first
			}
			return &editorLayout{axis: saved.Axis, first: first, second: second, sizes: core.NewSignal(w.cx, saved.Sizes)}
		}
		g := w.newEditorGroup()
		var tabs []*buffer
		for _, item := range saved.Tabs {
			if reads[item.Path] == nil || slices.ContainsFunc(tabs, func(b *buffer) bool { return b.path.Get() == item.Path }) {
				continue
			}
			d := documents[item.Path]
			if d == nil {
				d = w.newDocument(reads[item.Path], item.Path)
				documents[item.Path] = d
			}
			tab := w.newTab(g, d, item.Preview && w.previewTabsEnabled(), item.Pinned)
			tab.initialView = &item.View
			if tab.markdown != nil {
				if item.View.MarkdownMode != "" {
					tab.markdown.mode.Set(item.View.MarkdownMode)
				}
				tab.markdown.offset = item.View.MarkdownScroll
				offset := item.View.MarkdownScroll
				tab.markdown.restoreOffset = &offset
				tab.markdown.zoom.Set(item.View.MarkdownZoom)
			}
			if tab.image != nil {
				tab.image.view.Set(item.View.ImageView)
			}
			if tab.hex != nil {
				tab.hex.scrollTop.Set(item.View.HexScroll)
				tab.hex.selected.Set(item.View.HexSelection)
			}
			tabs = append(tabs, tab)
			if item.Path == saved.Selected {
				g.active.Set(tab)
			}
		}
		if len(tabs) == 0 {
			g.content.Dispose()
			return nil
		}
		g.tabs.Set(tabs)
		if g.active.Get() == nil {
			g.active.Set(tabs[0])
		}
		if saved.Focused {
			focused = g
		}
		return &editorLayout{group: g}
	}
	layout := restore(session.Layout)
	if layout == nil {
		return
	}
	w.group.Get().content.Dispose()
	w.setActiveEditorLayout(layout)
	if focused == nil {
		focused = layout.groups()[0]
	}
	w.setActiveEditorGroup(focused)
	w.setActiveTab(focused.active.Get())
	w.recordNavigation(w.active.Get(), false)
	w.focusActiveEditor()
}
