package workbench

import (
	"cmp"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/dartls"
	"github.com/nativeidea-dev/nativeidea/internal/profiler"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	closeTabID        = "editor.closeTab"
	closeOtherTabsID  = "editor.closeOtherTabs"
	closeAllTabsID    = "editor.closeAllTabs"
	closeUnmodifiedID = "editor.closeUnmodifiedTabs"
	closeReadOnlyID   = "editor.closeReadOnlyTabs"
	closeUnpinnedID   = "editor.closeAllButPinned"
	closeLeftID       = "editor.closeTabsToLeft"
	closeRightID      = "editor.closeTabsToRight"
	reopenTabID       = "editor.reopenClosedTab"
	pinTabID          = "editor.pinTab"
	nextTabID         = "editor.nextTab"
	prevTabID         = "editor.prevTab"
	previewTabsID     = "project.option.previewTab"
)

const editorTabLimit = 30
const closedTabLimit = 50

type closedTab struct {
	path   string
	index  int
	pinned bool
	group  *editorGroup
	input  *editorInput
}

func isJavaClassFile(path string) bool {
	if _, entry, ok := splitJarEntryPath(path); ok {
		return strings.EqualFold(filepath.Ext(entry), ".class")
	}
	return strings.EqualFold(filepath.Ext(path), ".class")
}

func splitJarEntryPath(path string) (jarPath, entryPath string, ok bool) {
	jarPath, entryPath, ok = strings.Cut(path, "!/")
	if !ok || jarPath == "" || entryPath == "" {
		return "", "", false
	}
	return jarPath, entryPath, true
}

func (w *workbench) newDocument(doc *workspace.Document, path string) *document {
	d := w.newDocumentState(path, doc.Text, doc.LineEndings)
	d.disk = doc
	d.encoding, d.hasBOM, d.nativeToASCII = doc.Encoding, doc.HasBOM, doc.NativeToASCII
	return d
}

func (w *workbench) newDocumentState(path, text, endings string) *document {
	cx := w.cx
	root := ""
	if tree := w.project.Get(); tree != nil {
		root = tree.root.Path
	}
	prefs := w.effectiveFileEncodingPreferences(root)
	encodingName := prefs.Global
	if root != "" {
		encodingName = prefs.Project
	}
	hasBOM := encodingName == "utf-8" && (prefs.UTF8BOM == "always" || prefs.UTF8BOM == "windows" && runtime.GOOS == "windows")
	return &document{
		text: text, path: core.NewSignal(cx, path),
		encoding: encodingName, hasBOM: hasBOM,
		nativeToASCII:  prefs.NativeToASCII && strings.EqualFold(filepath.Ext(path), ".properties"),
		endings:        core.NewSignal(cx, endings),
		userReadOnly:   core.NewSignal(cx, false),
		indentOverride: core.NewSignal[*codeStyleLanguage](cx, nil),
		dirty:          core.NewSignal(cx, false),
		saving:         core.NewSignal(cx, false), conflict: core.NewSignal(cx, false),
		message: core.NewSignal(cx, ""), reload: core.NewSignal(cx, uint64(0)), version: core.NewSignal(cx, uint64(1)),
	}
}

func (w *workbench) newTab(g *editorGroup, doc *document, preview, pinned bool) *buffer {
	cx := w.cx
	var ownerTree *projectTree
	if doc != nil && doc.disk != nil {
		folder := doc.disk.Folder()
		if cur := w.project.GetUntracked(); cur != nil && cur.root == folder {
			ownerTree = cur
		} else {
			for _, pt := range w.projectTabs.GetUntracked() {
				if pt.tree != nil && pt.tree.root == folder {
					ownerTree = pt.tree
					break
				}
			}
		}
	}
	if ownerTree == nil {
		ownerTree = w.project.GetUntracked()
	}
	tab := &buffer{
		owner: w, document: doc, group: g, project: ownerTree,
		contentRev: core.NewSignal(cx, uint64(0)),
		scrollRef:  core.NewSignal[*core.Ref](cx, nil),
		caret:      core.NewSignal(cx, editor.Position{}), composing: core.NewSignal(cx, false),
		editorFocus: core.NewSignal(cx, false),
		pinned:      core.NewSignal(cx, pinned), preview: core.NewSignal(cx, preview),
		viewChanged:        core.NewSignal(cx, uint64(0)),
		selectionRev:       core.NewSignal(cx, uint64(0)),
		selectionMatch:     core.NewSignal(cx, selectionMatchState{}),
		dartClosingLabels:  core.NewSignalFunc(cx, dartls.ClosingLabelSnapshot{}, dartls.EqualClosingLabelSnapshots),
		find:               newEditorFindState(cx),
		graphqlSent:        core.NewSignalFunc(cx, []workspace.ByteRange(nil), slices.Equal),
		spelling:           core.NewSignalFunc(cx, spellingReport{}, nil),
		annotations:        core.NewSignal(cx, false),
		annotationHistory:  core.NewSignalFunc(cx, []gitAnnotationRevision(nil), slices.Equal),
		annotationSelected: core.NewSignal(cx, ""),
		annotationPopup:    core.NewSignal(cx, (*gitAnnotationPopupState)(nil)),
		gitGutter:          core.NewSignalFunc(cx, editorGitGutterState{}, equalEditorGitGutterState),
		gitGutterPopup:     core.NewSignal(cx, (*editorGitGutterPopupState)(nil)),
		outline:            core.NewSignal(cx, (*fileOutline)(nil)),
		completion:         core.NewSignal(cx, (*editorCompletion)(nil)),
		completionListbox:  core.NewSignal[*core.Ref](cx, nil),
		completionActive:   core.NewSignal[*core.Ref](cx, nil),
		viewOverrides:      core.NewSignal(cx, bufferViewOverrides{}),
		definitionLink:     core.NewSignal(cx, editor.Range{}),
	}
	if w.activeUndoOwner(tab) == nil {
		doc.undoOwner = tab
	}
	if doc.disk != nil {
		w.configureViewerTab(tab)
	}
	tab.content = w.newTabContentHolder(tab)
	return tab
}

func (w *workbench) newTabContentHolder(tab *buffer) *core.Holder {
	doc := tab.document
	return core.NewHolder(w.cx, func(cx *core.Scope) core.Node {
		return core.Dynamic(func(cx *core.Scope) core.Node {
			doc.reload.Get()
			return core.Func(func(cx *core.Scope) core.Node {
				return w.bufferEditor(cx, tab)
			})
		})
	})
}

func sameEditorPath(a, b string) bool {
	if a == b {
		return true
	}
	if jarA, entryA, okA := splitJarEntryPath(a); okA {
		jarB, entryB, okB := splitJarEntryPath(b)
		return okB && entryA == entryB && sameEditorPath(jarA, jarB)
	}
	if _, _, okB := splitJarEntryPath(b); okB {
		return false
	}
	return sameNavigationPath(a, b)
}

func (w *workbench) openFile(root *workspace.Folder, path string, preview bool) {
	w.openEditor(root, path, editorOpening{preview: preview})
}

type editorOpening struct {
	preview          bool
	keepFocus        bool
	inEditor         bool
	background       bool
	externalReadOnly bool
	splitRight       bool
	closed           *closedTab
	position         *editor.Position
	history          *int
	onReady          func(*buffer)
}

func (w *workbench) resolveSplitRightGroup(from *editorGroup) *editorGroup {
	if from == nil || len(from.tabs.Get()) == 0 {
		return from
	}
	if opposite := w.oppositeGroup(from); opposite != nil {
		return opposite
	}
	to := w.newEditorGroup()
	next := w.editorLayout.Get().replace(from, &editorLayout{
		axis:   base.Horizontal,
		sizes:  core.NewSignal(w.cx, [2]core.Points{}),
		first:  &editorLayout{group: from},
		second: &editorLayout{group: to},
	})
	w.setActiveEditorLayout(next)
	return to
}

func (w *workbench) openEditor(root *workspace.Folder, path string, open editorOpening) {
	project := w.project.Get()
	if project == nil || project.root != root || w.confirming || w.closing.Get() ||
		path == "" || isVirtualProjectTreeID(path) {
		return
	}
	if _, _, isJarEntry := splitJarEntryPath(path); !isJarEntry {
		path = filepath.Clean(path)
	}
	if !open.inEditor && !open.keepFocus && open.closed == nil && open.position == nil && profiler.IsProfileFile(path) {
		w.openProfileSnapshot(project, path)
		return
	}
	w.cancelSourceNavigationLookup()
	w.request++
	request := w.request
	g := w.group.Get()
	if open.closed != nil && slices.Contains(w.editorLayout.Get().groups(), open.closed.group) {
		g = open.closed.group
	}
	w.clearStatusMessage()
	targetGroup := func() *editorGroup {
		if open.splitRight {
			return w.resolveSplitRightGroup(g)
		}
		return g
	}
	if !open.splitRight {
		for _, b := range g.tabs.Get() {
			if sameEditorPath(b.path.Get(), path) {
				if !open.preview {
					w.keepTab(b)
				}
				w.activateOpenedFile(b, open)
				return
			}
		}
	} else if opposite := w.oppositeGroup(g); opposite != nil {
		for _, b := range opposite.tabs.Get() {
			if sameEditorPath(b.path.Get(), path) {
				if !open.preview {
					w.keepTab(b)
				}
				w.activateOpenedFile(b, open)
				return
			}
		}
	}
	for _, b := range w.allTabs() {
		if sameEditorPath(b.path.Get(), path) {
			w.insertTab(targetGroup(), b.document, open)
			return
		}
	}
	if doc := w.sharedEditorDocument(root.Path, path); doc != nil {
		w.insertTab(targetGroup(), doc, open)
		return
	}
	associated := !open.inEditor && !open.keepFocus && open.closed == nil && open.position == nil &&
		matchesAssociatedFile(w.associatedFilePatterns(root.Path), path, w.cx.Env().OS())
	if associated && open.preview {
		return
	}
	writing, fileRevision := project.writing[path], project.writeRevision
	current := func() bool {
		return w.project.Get() == project && w.request == request && !w.closing.Get() && !w.confirming
	}
	encodingOptions := w.fileEncodingOptions(project.root.Path, path)
	jdkHome := w.effectiveJavaHome(project.root.Path)
	trusted := project.trusted.Get()
	externalRoots := project.externalLibraryRoots()
	go func() {
		if writing != nil {
			select {
			case <-writing:
			case <-project.ctx.Done():
				return
			}
		}
		if jarPath, entryPath, isJarEntry := splitJarEntryPath(path); isJarEntry {
			var doc *workspace.Document
			raw, readErr := workspace.ReadJarEntry(jarPath, entryPath)
			if readErr == nil {
				text := string(raw)
				if strings.EqualFold(filepath.Ext(entryPath), ".class") {
					if decompiled, decErr := workspace.InspectJavaClassBinary(raw, filepath.Base(entryPath)); decErr == nil {
						text = decompiled
					}
				}
				doc = &workspace.Document{
					Path:        path,
					Kind:        workspace.TextFile,
					Text:        strings.ReplaceAll(text, "\r\n", "\n"),
					LineEndings: "\n",
					Encoding:    "utf-8",
					ReadOnly:    true,
				}
			}
			w.cx.Post(func() {
				if !current() {
					return
				}
				if readErr != nil {
					w.showWorkbenchError("", locales.OpenFileFailed(w.cx, path, w.reason(readErr)))
					return
				}
				w.insertTab(targetGroup(), w.newDocument(doc, path), open)
			})
			return
		}
		folder, name, err := workbenchFileScope(root, project.scratchDir, path)
		externalLibrary := false
		if libRoot, rel := resolveExternalLibraryPathInRoots(externalRoots, path); libRoot != "" && rel != "" && rel != "." {
			folder, err = workspace.OpenFolder(libRoot)
			name = rel
			externalLibrary = true
		} else if open.externalReadOnly && filepath.IsAbs(path) && !scratchFilePath(project.scratchDir, path) {
			target := path
			if resolved, evalErr := filepath.EvalSymlinks(path); evalErr == nil {
				target = filepath.Clean(resolved)
			}
			folder, err = workspace.OpenFolder(filepath.Dir(target))
			name = filepath.Base(target)
			externalLibrary = true
		}
		var doc *workspace.Document
		var externalPath string
		if err == nil {
			if strings.EqualFold(filepath.Ext(name), ".class") {
				fullClassPath := filepath.Join(folder.Path, filepath.FromSlash(name))
				decompiled, decErr := workspace.DecompileJavaClass(project.ctx, jdkHome, fullClassPath, trusted)
				if decErr == nil {
					doc = &workspace.Document{
						Path:        name,
						Kind:        workspace.TextFile,
						Text:        decompiled,
						LineEndings: "\n",
						Encoding:    "utf-8",
						ReadOnly:    true,
					}
				} else {
					err = decErr
				}
			} else if associated {
				externalPath, err = folder.AssociatedFilePath(name)
			} else {
				doc, err = folder.OpenEditorDocumentWithEncoding(name, false, encodingOptions)
				if err == nil && doc != nil && externalLibrary {
					doc.ReadOnly = true
				}
			}
		}
		w.cx.Post(func() {
			if !current() {
				return
			}
			if fileRevision != project.writeRevision {
				w.openEditor(root, path, open)
				return
			}
			if err != nil {
				w.showWorkbenchError("", locales.OpenFileFailed(w.cx, path, w.reason(err)))
				return
			}
			if externalPath != "" {
				w.cx.OpenFile(core.SharedFile{Path: externalPath}, func(opened bool, _ error) {
					if !opened && current() {
						open.inEditor = true
						w.openEditor(root, path, open)
					}
				})
				return
			}
			w.insertTab(targetGroup(), w.newDocument(doc, path), open)
		})
	}()
}

func (w *workbench) insertTab(g *editorGroup, d *document, open editorOpening) *buffer {
	preview, closed := open.preview && w.previewTabsEnabled(), open.closed
	tabs := g.tabs.Get()
	index := max(pinnedTabs(tabs), slices.Index(tabs, g.active.Get())+1)
	if w.editorTabPreferences.Get().OpenAtEnd {
		index = len(tabs)
	}
	pinned := closed != nil && closed.pinned
	if closed != nil {
		w.closedTabs.Update(func(history []closedTab) []closedTab { return history[:len(history)-1] })
		index = clampTabIndex(tabs, closed.index, pinned)
	}
	var replaced *buffer
	for i, tab := range tabs {
		if !tab.preview.Get() {
			continue
		}
		replaced = tab
		if preview {
			index = i
		} else if i < index {
			index--
		}
		tabs = slices.Delete(slices.Clone(tabs), i, i+1)
		break
	}
	next := w.newTab(g, d, preview && !d.dirty.Get(), pinned)
	tabs = slices.Insert(slices.Clone(tabs), index, next)
	if closed == nil {
		tabs = w.orderEditorTabs(tabs)
	}
	g.tabs.Set(tabs)
	if replaced != nil {
		w.reconcileClosedTabs([]*buffer{replaced})
	}
	if !open.background || g.active.Get() == nil {
		w.activateOpenedFile(next, open)
	}
	w.enforceTabLimit(g)
	if w.plugins != nil && len(w.documentTabs(d)) == 1 {
		w.plugins.notifyWorkspaceDocumentOpened(next)
	}
	return next
}

func (w *workbench) orderEditorTabs(tabs []*buffer) []*buffer {
	if !w.editorTabPreferences.Get().SortAlphabetically || len(tabs) < 2 {
		return tabs
	}
	tr := locales.For(w.cx)
	name := func(tab *buffer) string {
		if tab.input != nil {
			return tab.input.title(tr)
		}
		if tab.virtualDoc != nil {
			if title := strings.TrimSpace(tab.virtualDoc.title.Get()); title != "" {
				return title
			}
		}
		return filepath.Base(tab.path.Get())
	}
	sorted := slices.Clone(tabs)
	slices.SortStableFunc(sorted, func(a, b *buffer) int {
		if a.pinned.Get() != b.pinned.Get() {
			if a.pinned.Get() {
				return -1
			}
			return 1
		}
		left, right := name(a), name(b)
		return cmp.Or(strings.Compare(strings.ToLower(left), strings.ToLower(right)), strings.Compare(left, right))
	})
	return sorted
}

func (w *workbench) beginEditorFocusTransfer(b *buffer) {
	if b == nil {
		w.clearEditorFocusTransfer()
		return
	}
	w.focusTransfer = b
	w.focusTransferToken++
	token := w.focusTransferToken
	w.cx.Post(func() {
		w.cx.Post(func() {
			if w.focusTransferToken == token {
				w.focusTransfer = nil
			}
		})
	})
}

func (w *workbench) clearEditorFocusTransfer() {
	w.focusTransfer = nil
	w.focusTransferToken++
}

func (w *workbench) activateOpenedFile(tab *buffer, open editorOpening) {
	previous := w.active.Get()
	if open.history != nil {
		state := w.project.Get().navigation
		history := state.Get()
		history.index = *open.history
		state.Set(history)
		w.movingCaret = true
	}
	if !open.preview && !open.keepFocus {
		w.beginEditorFocusTransfer(tab)
	}
	w.activateTab(tab, !open.preview && open.position == nil)
	w.movingCaret = false
	if open.position != nil {
		p := *open.position
		var applyPosition func(attempts int)
		applyPosition = func(attempts int) {
			if w.active.Get() != tab || w.openDialog.Get() != "" {
				return
			}
			if tab.disk != nil && tab.disk.Kind == workspace.TextFile && tab.input == nil && !tab.editorMounted && attempts < 4 {
				w.cx.Post(func() { applyPosition(attempts + 1) })
				return
			}
			record := open.history == nil && previous == tab
			if open.keepFocus {
				w.revealEditorPosition(tab, p, record)
			} else {
				w.jumpTo(tab, p, record)
			}
		}
		w.cx.Post(func() { applyPosition(0) })
	}
	if open.onReady != nil {
		w.cx.Post(func() {
			if w.active.Get() == tab && w.openDialog.Get() == "" {
				open.onReady(tab)
			}
		})
	}
}

func pinnedTabs(tabs []*buffer) int {
	for i, b := range tabs {
		if !b.pinned.Get() {
			return i
		}
	}
	return len(tabs)
}

func clampTabIndex(tabs []*buffer, index int, pinned bool) int {
	pins := pinnedTabs(tabs)
	if pinned {
		return min(index, pins)
	}
	return min(max(index, pins), len(tabs))
}

func (w *workbench) activateTab(b *buffer, focus bool) {
	if b == nil || !slices.Contains(b.group.tabs.Get(), b) || w.closing.Get() || w.confirming {
		return
	}
	if focus {
		w.beginEditorFocusTransfer(b)
	}
	alreadyActive := w.group.Get() == b.group && b.group.active.Get() == b
	w.cancelSourceNavigationLookup()
	w.request++
	w.tabUse++
	b.used = w.tabUse
	if !alreadyActive {
		w.setActiveTab(b)
		w.recordNavigation(b, false)
	}
	if focus {
		w.focusActiveEditor()
	}
}

func (w *workbench) warmTab(b *buffer, after func()) {
	if b == nil || b.group == nil {
		if after != nil {
			after()
		}
		return
	}
	g := b.group
	if g.active.Get() != b {
		g.warm.Set(b)
	}
	w.cx.Post(func() {
		if after != nil {
			after()
		}
		if g.warm.Get() == b {
			g.warm.Set(nil)
		}
	})
}

func (w *workbench) setActiveTab(b *buffer) {
	w.cx.Batch(func() {
		if w.active.Get() != b && w.openDialog.Get() == gotoLineID {
			w.openDialog.Set("")
		}
		w.clearStatusMessage()
		if b != nil {
			w.setActiveEditorGroup(b.group)
			b.group.active.Set(b)
			if tree := w.project.Get(); b.disk != nil && b.virtualDoc == nil && tree != nil {
				path := b.path.Get()
				if filepath.IsLocal(path) || scratchFilePath(tree.scratchDir, path) {
					tree.selected.Set(path)
					w.rememberRecentFile(tree, path)
				}
			}
		} else {
			w.group.Get().active.Set(nil)
		}
	})
	w.scheduleInactiveEditorEviction()
}

func (w *workbench) focusActiveEditor() {
	b := w.active.Get()
	if b != nil {
		w.beginEditorFocusTransfer(b)
	}
	var focus func(attempts int)
	focus = func(attempts int) {
		if b != w.active.Get() || w.openDialog.Get() != "" {
			return
		}
		if b != nil {
			if b.disk != nil && b.disk.Kind == workspace.TextFile && b.input == nil && !b.editorMounted && attempts < 4 {
				w.cx.Post(func() { focus(attempts + 1) })
				return
			}
			w.focusBuffer(b)
		} else if tree := w.project.Get(); tree != nil && tree.docks.visible(projectPaneID) {
			tree.ref.Focus()
		}
	}
	w.cx.Post(func() { focus(0) })
}

func (w *workbench) focusBuffer(b *buffer) {
	w.beginEditorFocusTransfer(b)
	if tree := w.project.Get(); tree != nil {
		tree.docks.focusRequest++
		tree.docks.pendingFocus = ""
		layout := tree.docks.layout.Get()
		if layout.Maximized != "" {
			layout.Maximized = ""
			tree.docks.layout.Set(layout)
			w.cx.Post(func() {
				if w.project.Get() == tree && w.active.Get() == b && w.openDialog.Get() == "" {
					w.focusBuffer(b)
				}
			})
			return
		}
	}
	if b.input != nil && b.input.terminal != nil {
		b.input.terminal.ref.Focus()
		return
	}
	if b.focusInput != nil {
		b.focusInput()
		return
	}
	if b.input != nil || b.disk != nil && b.disk.Kind != workspace.TextFile {
		b.viewerRef.Focus()
		return
	}
	if b.markdown != nil && b.markdown.wantsPreviewFind() {
		b.markdown.ref.Focus()
		return
	}
	b.ref.Focus()
}

func (w *workbench) configureViewerTab(b *buffer) {
	disk := b.disk
	switch disk.Kind {
	case workspace.ImageFile:
		if b.image == nil {
			b.image = newImageViewerState(w.cx)
		}
		b.markdown, b.svgPreview, b.hex = nil, nil, nil
	case workspace.HexFile:
		if b.hex == nil {
			b.hex = newHexViewerState(w.cx)
		}
		b.markdown, b.svgPreview, b.image = nil, nil, nil
	default:
		if b.virtualDoc != nil {
			if lang := strings.TrimSpace(b.virtualDoc.languageID); lang != "" {
				b.fileType = lang
			} else {
				hint := b.path.Get()
				if hint == "" {
					hint = b.virtualDoc.title.Get()
				}
				b.fileType = w.detectFileType(hint, disk.Text)
			}
			b.image, b.hex, b.markdown, b.svgPreview = nil, nil, nil, nil
			return
		}
		if isJavaClassFile(b.path.Get()) {
			b.fileType = "java"
		} else if _, entry, ok := splitJarEntryPath(b.path.Get()); ok && strings.EqualFold(filepath.Ext(entry), ".java") {
			b.fileType = "java"
		} else {
			b.fileType = w.detectFileType(b.path.Get(), disk.Text)
		}
		b.image, b.hex = nil, nil
		if w.isMarkdownPreview(b.path.Get(), b.fileType) && !disk.ReadOnly {
			if b.markdown == nil {
				b.markdown = newMarkdownState(w.cx, w.markdownDefault.Get())
			}
			b.svgPreview = nil
		} else if isSVGPath(b.path.Get()) && !disk.ReadOnly {
			if b.svgPreview == nil {
				b.svgPreview = newSVGPreviewState(w.cx, markdownSplit)
			}
			b.markdown = nil
		} else {
			b.markdown = nil
			b.svgPreview = nil
		}
	}
}

func (w *workbench) clearTabs() {
	tabs := w.allTabs()
	for _, g := range w.editorLayout.Get().groups() {
		g.content.Dispose()
	}
	g := w.newEditorGroup()
	w.setActiveEditorGroup(g)
	w.setActiveEditorLayout(&editorLayout{group: g})
	w.reconcileClosedTabs(tabs)
	w.clearStatusMessage()
	if w.openDialog.Get() == gotoLineID {
		w.openDialog.Set("")
	}
	w.closedTabs.Set(nil)
}

func (w *workbench) keepTab(b *buffer) {
	b.preview.Set(false)
}

func (w *workbench) togglePin(b *buffer) {
	if b == nil {
		return
	}
	g := b.group
	tabs := g.tabs.Get()
	i := slices.Index(tabs, b)
	if i < 0 {
		return
	}
	tabs = slices.Delete(slices.Clone(tabs), i, i+1)
	b.pinned.Set(!b.pinned.Get())
	w.keepTab(b)
	g.tabs.Set(slices.Insert(tabs, pinnedTabs(tabs), b))
	w.enforceTabLimit(g)
}

func (w *workbench) cycleTabs(step int) {
	tabs := w.tabs.Get()
	if i := slices.Index(tabs, w.active.Get()); i >= 0 && len(tabs) > 1 {
		w.activateTab(tabs[(i+step+len(tabs))%len(tabs)], true)
	}
}

func (w *workbench) closeFile() {
	w.runTabAction(closeTabID, w.active.Get())
}

func (b *buffer) isDirtyTab() bool {
	return b != nil && (b.dirty.Get() || (b.input != nil && b.input.dirty != nil && b.input.dirty()))
}

func (w *workbench) tabTargets(id string, tab *buffer) []*buffer {
	if tab == nil {
		return nil
	}
	tabs := tab.group.tabs.Get()
	at := slices.Index(tabs, tab)
	if at < 0 {
		return nil
	}
	if id == closeTabID {
		return []*buffer{tab}
	}
	if id == closeAllTabsID {
		return tabs
	}
	var targets []*buffer
	for i, b := range tabs {
		if b.pinned.Get() {
			continue
		}
		if (id == closeOtherTabsID && b != tab) || id == closeUnpinnedID ||
			(id == closeLeftID && i < at) || (id == closeRightID && i > at) ||
			(id == closeUnmodifiedID && !b.isDirtyTab() && !b.saving.Get() && !b.modifiedInput()) ||
			(id == closeReadOnlyID && b.disk != nil && b.disk.ReadOnly) {
			targets = append(targets, b)
		}
	}
	return targets
}

func (w *workbench) runTabAction(id string, tab *buffer) {
	if w.openDialog.Get() != "" || w.confirming || w.closing.Get() {
		return
	}
	switch id {
	case pinTabID:
		w.togglePin(tab)
	default:
		targets := w.tabTargets(id, tab)
		if len(targets) == 0 {
			return
		}
		w.guardClose(targets, func(ok bool) {
			if ok {
				w.removeTabs(targets)
				if id == closeOtherTabsID {
					w.setActiveTab(tab)
					w.focusActiveEditor()
				}
			}
		})
	}
}

func (w *workbench) removeTabs(targets []*buffer) {
	had := w.active.Get()
	layout := w.editorLayout.Get()
	groups := layout.groups()
	var closed []closedTab
	for _, g := range groups {
		for i, b := range g.tabs.Get() {
			if slices.Contains(targets, b) && b.virtualDoc == nil && (b.disk != nil || b.input != nil && b.input.draftModified == nil && !b.input.noReopen) {
				closed = append(closed, closedTab{path: b.path.Get(), index: i, pinned: b.pinned.Get(), group: g, input: b.input})
			}
		}
		w.detachTabs(g, targets)
	}
	slices.Reverse(closed)
	w.closedTabs.Update(func(history []closedTab) []closedTab {
		history = append(slices.Clone(history), closed...)
		return history[max(0, len(history)-closedTabLimit):]
	})
	w.reconcileClosedTabs(targets)
	if w.lightEdit.Get() && len(w.allTabs()) == 0 {
		w.closedTabs.Set(nil)
		w.lightEdit.Set(false)
		if w.auxiliaryEditor || w.exitPreferences.Get().CloseWithoutWelcome {
			w.cx.CurrentWindow().Close()
		}
		return
	}
	if slices.Contains(targets, had) {
		w.setActiveTab(w.active.Get())
		w.focusActiveEditor()
	}
}

func (w *workbench) detachTabs(g *editorGroup, targets []*buffer) {
	tabs, active := g.tabs.Get(), g.active.Get()
	activeIndex := slices.Index(tabs, active)
	var kept []*buffer
	previous := 0
	for i, b := range tabs {
		if !slices.Contains(targets, b) {
			kept = append(kept, b)
			if i < activeIndex {
				previous++
			}
		}
	}
	g.tabs.Set(kept)
	if slices.Contains(targets, active) {
		g.active.Set(nil)
		if len(kept) > 0 {
			next := kept[max(previous-1, 0)]
			switch w.editorTabPreferences.Get().ActivateOnClose {
			case activateRight:
				next = kept[min(previous, len(kept)-1)]
			case activateRecent:
				for _, b := range kept {
					if b.used > next.used {
						next = b
					}
				}
			}
			g.active.Set(next)
		}
	}
}

func (w *workbench) reconcileClosedTabs(closed []*buffer) {
	layout := w.editorLayout.Get()
	for _, g := range layout.groups() {
		if len(g.tabs.Get()) != 0 || layout.group != nil {
			continue
		}
		if w.group.Get() == g {
			groups := layout.groups()
			i := slices.Index(groups, g)
			if i > 0 {
				w.setActiveEditorGroup(groups[i-1])
			} else {
				w.setActiveEditorGroup(groups[1])
			}
		}
		layout = layout.replace(g, nil)
		g.content.Dispose()
	}
	w.setActiveEditorLayout(layout)
	for _, b := range closed {
		tabs := w.documentTabs(b.document)
		if len(tabs) > 0 && !slices.Contains(tabs, b) && b == b.undoOwner && !b.isEditorMounted() {
			b.undoOwner = nil
			w.activeUndoOwner(tabs[0])
		}
		if !slices.Contains(tabs, b) && b != b.undoOwner {
			b.content.Dispose()
			b.ref = editor.Ref{}
			b.scrollRef.Set(nil)
			trimBufferCaches(b, true)
		}
		if len(tabs) == 0 && b.undoOwner != nil {
			b.undoOwner.content.Dispose()
			b.undoOwner.ref = editor.Ref{}
			b.undoOwner.scrollRef.Set(nil)
			trimBufferCaches(b.undoOwner, true)
			b.undoOwner = nil
			if tree := w.project.Get(); tree != nil && b.input != nil && b.input.terminal != nil && b.input.terminal.group.Get() == nil {
				w.closeTerminal(tree, b.input.terminal)
			}
		}
		if len(tabs) == 0 && b.input != nil && b.input.onClose != nil {
			b.input.onClose()
		}
		if len(tabs) == 0 && w.plugins != nil {
			w.plugins.notifyVirtualDocumentClosed(b)
			w.plugins.notifyWorkspaceDocumentClosed(b)
		}
	}
}

func (w *workbench) reopenClosedTab() {
	history := slices.Clone(w.closedTabs.Get())
	for len(history) > 0 {
		last := history[len(history)-1]
		g := last.group
		if !slices.Contains(w.editorLayout.Get().groups(), g) {
			g = w.group.Get()
		}
		if last.input != nil {
			if !slices.ContainsFunc(g.tabs.Get(), func(b *buffer) bool { return b.input != nil && b.input.key == last.input.key }) {
				w.insertTab(g, w.inputDocument(last.input), editorOpening{closed: &last})
				return
			}
		} else if !slices.ContainsFunc(g.tabs.Get(), func(b *buffer) bool { return b.path.Get() == last.path }) {
			if tree := w.project.Get(); tree != nil {
				w.openEditor(tree.root, last.path, editorOpening{closed: &last})
			} else if w.lightEdit.Get() {
				w.openLightFiles([]string{last.path}, editorOpening{closed: &last})
			}
			return
		}
		history = history[:len(history)-1]
		w.closedTabs.Set(history)
	}
}

func (w *workbench) enforceTabLimit(g *editorGroup) {
	tabs := g.tabs.Get()
	active := g.active.Get()
	count := len(tabs) - pinnedTabs(tabs)
	prefs := w.editorTabPreferences.Get()
	limit := prefs.limit()
	if count <= limit {
		return
	}
	var candidates []*buffer
	for _, b := range tabs {
		if b != active && !b.pinned.Get() && !b.isDirtyTab() && !b.saving.Get() && !b.modifiedInput() {
			candidates = append(candidates, b)
		}
	}
	changed := make(map[string]bool)
	if tree := w.project.Get(); prefs.CloseUnmodified && tree != nil {
		if status := tree.git.projectTreeStatus(); status != nil {
			for _, change := range status.Changes {
				changed[filepath.Clean(filepath.FromSlash(change.Path))] = true
			}
		}
	}
	slices.SortStableFunc(candidates, func(a, b *buffer) int {
		left, right := changed[filepath.Clean(a.path.Get())], changed[filepath.Clean(b.path.Get())]
		if left != right {
			if left {
				return 1
			}
			return -1
		}
		return cmp.Compare(a.used, b.used)
	})
	if n := min(len(candidates), count-limit); n > 0 {
		w.removeTabs(candidates[:n])
	}
}
