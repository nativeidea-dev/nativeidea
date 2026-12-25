package workbench

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"

	basediff "github.com/nsgo-dev/nsgo/base/diff"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/diff"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/viewer"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const gitFileDiffDialogID = "git-file-diff-dialog"

type gitFileDiffItem struct {
	path            string
	localPath       string
	rootRel         string
	revision        string
	noBlame         bool
	beforeLabel     string
	afterLabel      string
	load            func(context.Context) (string, error)
	loadWithOptions func(context.Context, workspace.GitDiffOptions) (string, error)
	prepareLoad     func(workspace.GitDiffOptions) func(context.Context) (string, error)
	revertHunk      func(ctx context.Context, reviewed string, hunk int) error
}

type gitFileDiffViewState struct {
	fileIndex         int
	unified           bool
	whitespace        workspace.GitDiffWhitespace
	syntaxHighlight   bool
	highlightWords    bool
	collapseUnchanged bool
	softWrap          bool
	initialized       bool
}

type gitFileDiff struct {
	tree            *projectTree
	key, path, id   string
	localPath       string
	rootRel         string
	revision        string
	noBlame         bool
	beforeLabel     string
	afterLabel      string
	files           []gitFileDiffItem
	index           int
	load            func(context.Context) (string, error)
	loadWithOptions func(context.Context, workspace.GitDiffOptions) (string, error)
	prepareLoad     func(workspace.GitDiffOptions) func(context.Context) (string, error)
	revertHunk      func(ctx context.Context, reviewed string, hunk int) error
	state           *gitFileDiffViewState
}

type fileDiffPresentation struct {
	tree    *projectTree
	key     string
	title   func(locales.Messages) string
	view    func(*core.Scope, fileDiffHost) core.Node
	invoker *core.Ref
}

type fileDiffHost struct {
	tab      *buffer
	close    func()
	move     func()
	detached bool
	modal    bool
}

func (w *workbench) openGitChangeDiff(tree *projectTree, selected trackedGitSelection) {
	if selected.change.Conflicted() {
		w.showGitConflicts(tree, "")
		return
	}
	if viewer.IsComparableImagePath(selected.change.Path) {
		beforeRev, afterRev := "HEAD", "WORKTREE"
		if selected.index {
			afterRev = ":0"
		} else if selected.change.Staged() {
			beforeRev = ":0"
		}
		beforePath := selected.change.Path
		if selected.change.Original != "" {
			beforePath = selected.change.Original
		}
		w.openGitImageDiff(&gitImageDiffSpec{
			tree:        tree,
			key:         "changes-img\x00" + selected.change.Path + "\x00" + strconv.FormatBool(selected.index),
			path:        selected.change.Path,
			beforeLabel: beforeRev,
			afterLabel:  afterRev,
			load: func(ctx context.Context) ([]byte, []byte, error) {
				var before []byte
				var err error
				if !selected.change.Untracked() {
					before, err = tree.root.GitShowBlob(ctx, beforeRev, beforePath)
					if err != nil {
						return nil, nil, err
					}
				}
				after, err := tree.root.GitShowBlob(ctx, afterRev, selected.change.Path)
				return before, after, err
			},
		})
		return
	}
	tr := locales.For(w.cx)
	makeItem := func(c workspace.GitChange, staged bool) gitFileDiffItem {
		before, after := "HEAD", tr.GitLocalVersion()
		if staged {
			after = tr.GitStagedIndex()
		} else if c.Staged() {
			before = tr.GitStagedIndex()
		}
		if c.Untracked() {
			before = tr.GitDiffMissingFile()
		}
		item := gitFileDiffItem{
			path:        c.Path,
			localPath:   c.Path,
			rootRel:     ".",
			noBlame:     c.Untracked() || c.Index == 'D' || c.Worktree == 'D',
			beforeLabel: before,
			afterLabel:  after,
			load: func(ctx context.Context) (string, error) {
				return tree.root.GitDiff(ctx, c, staged)
			},
			loadWithOptions: func(ctx context.Context, opts workspace.GitDiffOptions) (string, error) {
				return tree.root.GitDiffWithOptions(ctx, c, staged, opts)
			},
		}
		if c.SupportsHunkStaging(staged) {
			item.revertHunk = func(ctx context.Context, reviewed string, hunk int) error {
				return tree.root.GitRevertHunk(ctx, c, staged, reviewed, hunk)
			}
		}
		return item
	}
	var navItems []gitFileDiffItem
	startIdx := 0
	if status := tree.git.status.Get(); status != nil {
		for _, c := range status.Changes {
			if c.Conflicted() || viewer.IsComparableImagePath(c.Path) {
				continue
			}
			staged := selected.index && c.Staged()
			if c.Path == selected.change.Path {
				startIdx = len(navItems)
				navItems = append(navItems, makeItem(selected.change, selected.index))
				continue
			}
			if !selected.index && !c.Modified() && !c.Untracked() && c.Staged() {
				staged = true
			}
			navItems = append(navItems, makeItem(c, staged))
		}
	}
	primary := makeItem(selected.change, selected.index)
	w.openGitFileDiff(&gitFileDiff{
		tree:            tree,
		key:             "changes\x00" + selected.change.Path + "\x00" + strconv.FormatBool(selected.index),
		path:            selected.change.Path,
		localPath:       selected.change.Path,
		rootRel:         ".",
		noBlame:         primary.noBlame,
		id:              "git-file-diff.patch",
		beforeLabel:     primary.beforeLabel,
		afterLabel:      primary.afterLabel,
		files:           navItems,
		index:           startIdx,
		load:            primary.load,
		loadWithOptions: primary.loadWithOptions,
		revertHunk:      primary.revertHunk,
	})
}

func (w *workbench) openGitFileDiff(d *gitFileDiff) {
	if d.path == "" {
		return
	}
	w.presentFileDiff(&fileDiffPresentation{
		tree:  d.tree,
		key:   d.key,
		title: func(tr locales.Messages) string { return tr.GitDiffTab(filepath.Base(d.path)) },
		view:  func(cx *core.Scope, host fileDiffHost) core.Node { return w.gitFileDiffPane(cx, d, host) },
	})
}

func (w *workbench) presentFileDiff(d *fileDiffPresentation) {
	if w.project.Get() != d.tree || w.closing.Get() || w.confirming || w.openDialog.Get() != "" {
		return
	}
	if !w.nonModalCommit(d.tree) {
		d.invoker = core.FocusedRef(w.cx)
		w.gitFileDiff = d
		w.openDialog.Set(gitFileDiffDialogID)
		return
	}
	if w.gitConfirmationFor(d.tree.root.Path).DiffAsTab == confirmationOn {
		w.openFileDiffTab(d)
		return
	}
	w.openFileDiffWindow(d)
}

func (w *workbench) openFileDiffTab(d *fileDiffPresentation) {
	w.openInput(&editorInput{key: d.key, icon: icons.Diff, title: d.title,
		view: func(cx *core.Scope, tab *buffer) core.Node {
			return d.view(cx, fileDiffHost{
				tab:   tab,
				close: func() { w.runTabAction(closeTabID, tab) },
				move: func() {
					w.openFileDiffWindow(d)
					w.runTabAction(closeTabID, tab)
				},
			})
		}})
}

func (w *workbench) openFileDiffWindow(d *fileDiffPresentation) {
	language := w.cx.Env().Language()
	desktop.OpenWindow(w.windowOwner, desktop.WindowOptions{
		Key: "git-file-diff:" + d.tree.root.Path + ":" + d.key, Title: d.title(locales.For(w.cx)), Width: 900, Height: 580,
	}, func(cx *core.Scope) core.Node {
		cx.SetLocale(language)
		cx.Effect(func() { w.applyAppearance(cx) })
		window, ctx := cx.CurrentWindow(), cx.Context()
		go func() {
			select {
			case <-d.tree.ctx.Done():
				cx.Post(window.Close)
			case <-ctx.Done():
			}
		}()
		close := window.Close
		cx.OnKeyWith("mod+w", core.KeyOptions{When: core.KeyAlways}, close)
		cx.OnKeyWith("escape", core.KeyOptions{When: core.KeyAlways}, close)
		return withPopupMenu(func(cx *core.Scope) core.Node {
			return d.view(cx, fileDiffHost{close: close, detached: true, move: func() {
				if w.project.Get() == d.tree && !w.closing.Get() && !w.confirming && w.openDialog.Get() == "" {
					w.openFileDiffTab(d)
					close()
					w.cx.CurrentWindow().Focus()
				}
			}})
		})
	})
}

func (w *workbench) gitFileDiffDialog(cx *core.Scope) core.Node {
	return core.Show{When: func() bool { return w.openDialog.Get() == gitFileDiffDialogID }, Then: func(cx *core.Scope) core.Node {
		d := w.gitFileDiff
		title := func() string { return d.title(locales.For(cx)) }
		close := func() { w.openDialog.Set("") }
		cx.Cleanup(func() {
			if w.gitFileDiff == d {
				w.gitFileDiff = nil
			}
			w.cx.Post(func() {
				if w.project.Get() == d.tree && w.openDialog.Get() == "" && d.invoker != nil {
					d.invoker.Focus()
				}
			})
		})
		cx.Effect(func() {
			if w.project.Get() != d.tree {
				close()
			}
		})
		dialog := centeredDialog(cx, 880)
		dialog.TestID, dialog.LabelFunc, dialog.DefaultOpen = gitFileDiffDialogID, title, true
		dialog.NoCloseOnEscape, dialog.OnCancel = true, close
		dialog.Children = []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node {
				cx.OnKeyWith("escape", core.KeyOptions{When: core.KeyAlways}, func() { core.TriggerBack(cx) })
				return centeredDialogTitle(cx, title, close, nil)
			}),
			core.View{Style: core.Style{Height: core.Pt(490), MinHeight: core.Pt(0), FlexShrink: core.Shrink(1)},
				Children: []core.Node{withPopupMenu(func(cx *core.Scope) core.Node {
					return d.view(cx, fileDiffHost{close: close, modal: true, move: func() {
						close()
						w.openFileDiffWindow(d)
					}})
				})}},
		}
		return dialog
	}}
}

func (w *workbench) gitFileDiffPane(cx *core.Scope, d *gitFileDiff, host fileDiffHost) core.Node {
	tr := locales.For(cx)
	items := d.files
	if len(items) == 0 {
		items = []gitFileDiffItem{{
			path:            d.path,
			localPath:       d.localPath,
			beforeLabel:     d.beforeLabel,
			afterLabel:      d.afterLabel,
			load:            d.load,
			loadWithOptions: d.loadWithOptions,
			prepareLoad:     d.prepareLoad,
			revertHunk:      d.revertHunk,
		}}
	}
	if d.state == nil {
		d.state = &gitFileDiffViewState{}
	}
	st := d.state
	if !st.initialized {
		st.fileIndex = min(max(d.index, 0), len(items)-1)
		st.unified = false
		st.whitespace = workspace.GitDiffWhitespaceDefault
		st.syntaxHighlight = true
		st.highlightWords = true
		st.collapseUnchanged = true
		st.softWrap = true
		st.initialized = true
	}
	startIdx := min(max(st.fileIndex, 0), len(items)-1)
	fileIndex := core.NewSignal(cx, startIdx)
	message := core.NewSignal(cx, tr.Loading())
	patch := core.NewSignal(cx, "")
	unified := core.NewSignal(cx, st.unified)
	whitespace := core.NewSignal(cx, st.whitespace)
	syntaxHighlight := core.NewSignal(cx, st.syntaxHighlight)
	highlightWords := core.NewSignal(cx, st.highlightWords)
	collapseUnchanged := core.NewSignal(cx, st.collapseUnchanged)
	softWrap := core.NewSignal(cx, st.softWrap)
	pendingRevertHunk := core.NewSignal(cx, -1)
	diffFocused := core.NewSignal(cx, false)
	diffRef := new(basediff.Ref)

	cx.Effect(func() {
		st.fileIndex = fileIndex.Get()
		st.unified = unified.Get()
		st.whitespace = whitespace.Get()
		st.syntaxHighlight = syntaxHighlight.Get()
		st.highlightWords = highlightWords.Get()
		st.collapseUnchanged = collapseUnchanged.Get()
		st.softWrap = softWrap.Get()
	})

	currentItem := func() gitFileDiffItem {
		idx := min(max(fileIndex.Get(), 0), len(items)-1)
		return items[idx]
	}

	cx.Effect(func() {
		d.tree.git.refresh.Get()
		item := currentItem()
		ws := whitespace.Get()
		collapsed := collapseUnchanged.Get()
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		message.Set(tr.Loading())
		opts := workspace.GitDiffOptions{Whitespace: ws, UnifiedContext: 3}
		if !collapsed {
			opts.UnifiedContext = 99999
		}
		var runLoad func(context.Context) (string, error)
		switch {
		case item.prepareLoad != nil:
			runLoad = item.prepareLoad(opts)
		case item.loadWithOptions != nil:
			runLoad = func(ctx context.Context) (string, error) { return item.loadWithOptions(ctx, opts) }
		case item.load != nil:
			runLoad = item.load
		}
		go func() {
			var body string
			var err error
			if runLoad != nil {
				body, err = runLoad(ctx)
			}
			cx.Post(func() {
				if ctx.Err() != nil || d.tree != w.project.Get() {
					return
				}
				message.Set("")
				if err != nil {
					message.Set(w.gitError(err))
				} else if body == "" {
					message.Set(tr.GitStagingNoDiff())
				}
				patch.Set(body)
			})
		}()
	})
	prevFile := func() {
		if idx := fileIndex.Get(); idx > 0 {
			fileIndex.Set(idx - 1)
		}
	}
	nextFile := func() {
		if idx := fileIndex.Get(); idx+1 < len(items) {
			fileIndex.Set(idx + 1)
		}
	}
	jumpToSource := func() {
		item := currentItem()
		target := item.localPath
		if target == "" {
			target = item.path
		}
		if target == "" || !filepath.IsLocal(target) {
			return
		}
		if host.modal && host.close != nil {
			host.close()
		}
		w.openFile(d.tree.root, target, false)
		if host.detached {
			w.cx.CurrentWindow().Focus()
		}
	}
	canRevert := func() bool {
		item := currentItem()
		return item.revertHunk != nil &&
			whitespace.Get() == workspace.GitDiffWhitespaceDefault &&
			collapseUnchanged.Get() &&
			!d.tree.git.busy.Get() &&
			d.tree.trusted.Get() &&
			strings.Contains(patch.Get(), "\n@@ ")
	}
	requestRevertHunk := func(hunk int) {
		if !canRevert() || hunk < 0 {
			return
		}
		pendingRevertHunk.Set(hunk)
	}
	executeRevertHunk := func(hunk int) {
		item := currentItem()
		reviewed := patch.Get()
		pendingRevertHunk.Set(-1)
		if item.revertHunk == nil || hunk < 0 || d.tree.git.busy.Get() || !d.tree.trusted.Get() {
			return
		}
		target := item.localPath
		if target == "" {
			target = item.path
		}
		var targetTabs []*buffer
		for _, tab := range w.allTabs() {
			if tab.path.Get() == target && (tab.dirty.Get() || tab.saving.Get()) {
				targetTabs = append(targetTabs, tab)
			}
		}
		runRevert := func() {
			if d.tree != w.project.Get() || d.tree.git.busy.Get() || !d.tree.trusted.Get() {
				return
			}
			w.gitMutation(d.tree, func(ctx context.Context) error {
				return item.revertHunk(ctx, reviewed, hunk)
			}, func(err error) {
				if err == nil {
					w.syncProject(d.tree)
				} else {
					message.Set(w.gitError(err))
				}
			})
		}
		if len(targetTabs) > 0 {
			w.saveBeforeClose(targetTabs, func(clean bool) {
				if !clean {
					return
				}
				runRevert()
			})
			return
		}
		runRevert()
	}

	shortcutsActive := func() bool {
		if host.detached {
			return true
		}
		if host.modal {
			return w.openDialog.Get() == gitFileDiffDialogID && w.alertDialog.Get() == nil && !w.confirming
		}
		return host.tab != nil &&
			w.active.Get() == host.tab &&
			(diffFocused.Get() || w.pane.Get() == "editor") &&
			w.openDialog.Get() == "" && w.alertDialog.Get() == nil && !w.confirming
	}
	shortcutBindings := core.Show{
		When: shortcutsActive,
		Then: func(cx *core.Scope) core.Node {
			cx.OnKeyWith("f7", core.KeyOptions{When: core.KeyNotEditing}, func() { diffRef.NextHunk() })
			cx.OnKeyWith("shift+f7", core.KeyOptions{When: core.KeyNotEditing}, func() { diffRef.PreviousHunk() })
			cx.OnKeyWith("ctrl+shift+left", core.KeyOptions{When: core.KeyNotEditing}, prevFile)
			cx.OnKeyWith("ctrl+shift+right", core.KeyOptions{When: core.KeyNotEditing}, nextFile)
			cx.OnKeyWith("f4", core.KeyOptions{When: core.KeyNotEditing}, jumpToSource)
			return nil
		},
	}

	modeBtn := func(testID string, label func() string, icon icons.Name, isUnified bool) core.Node {
		btn := iconButton(cx, testID, label, icon, 22, func() { unified.Set(isUnified) })
		btn.Selected = func() bool { return unified.Get() == isUnified }
		btn.StyleFunc = func() core.Style {
			s := hoverStyle(cx)
			if btn.Selected() {
				s.Background = role(cx, "selection")()
			}
			return s
		}
		return btn
	}

	prevFileBtn := iconButton(cx, "git-file-diff.prev-file", tr.GitDiffPrevFile, icons.Left, 22, prevFile)
	prevFileBtn.Disabled = func() bool { return fileIndex.Get() <= 0 }
	nextFileBtn := iconButton(cx, "git-file-diff.next-file", tr.GitDiffNextFile, icons.Right, 22, nextFile)
	nextFileBtn.Disabled = func() bool { return fileIndex.Get()+1 >= len(items) }

	softWrapBtn := iconButton(cx, "git-file-diff.soft-wrap", tr.GitDiffSoftWrap, icons.SoftWrap, 22, func() {
		softWrap.Set(!softWrap.Get())
	})
	softWrapBtn.Selected = softWrap.Get
	softWrapBtn.StyleFunc = func() core.Style {
		s := hoverStyle(cx)
		if softWrap.Get() {
			s.Background = role(cx, "selection")()
		}
		return s
	}

	jumpBtn := iconButton(cx, "git-file-diff.jump-to-source", tr.GitJumpToSource, icons.AutoscrollToSource, 22, jumpToSource)
	jumpBtn.Disabled = func() bool {
		item := currentItem()
		target := item.localPath
		if target == "" {
			target = item.path
		}
		return target == "" || !filepath.IsLocal(target)
	}

	revertBtn := iconButton(cx, "git-file-diff.revert-hunk", tr.GitDiffRevertHunk, icons.Undo, 22, func() {
		block := 0
		if cur, ok := diffRef.CurrentHunk(); ok {
			block = cur
		}
		if unifiedIdx, ok := unifiedHunkIndexForDiffBlock(patch.Get(), block); ok {
			requestRevertHunk(unifiedIdx)
		}
	})
	revertBtn.Disabled = func() bool { return !canRevert() }

	whitespaceBtn := popupButton(iconButton(cx, "git-file-diff.whitespace", tr.GitDiffWhitespace, icons.Filter, 22, nil), func() []desktop.MenuItem {
		cur := whitespace.Get()
		return []desktop.MenuItem{
			{Label: tr.GitDiffWhitespaceDefault(), Checkable: true, Checked: cur == workspace.GitDiffWhitespaceDefault,
				OnSelect: func() { whitespace.Set(workspace.GitDiffWhitespaceDefault) }},
			{Label: tr.GitDiffWhitespaceIgnoreAll(), Checkable: true, Checked: cur == workspace.GitDiffIgnoreAllSpace,
				OnSelect: func() { whitespace.Set(workspace.GitDiffIgnoreAllSpace) }},
			{Label: tr.GitDiffWhitespaceIgnoreChange(), Checkable: true, Checked: cur == workspace.GitDiffIgnoreSpaceChange,
				OnSelect: func() { whitespace.Set(workspace.GitDiffIgnoreSpaceChange) }},
			{Label: tr.GitDiffWhitespaceIgnoreBlank(), Checkable: true, Checked: cur == workspace.GitDiffIgnoreBlankLines,
				OnSelect: func() { whitespace.Set(workspace.GitDiffIgnoreBlankLines) }},
		}
	})

	optionsBtn := popupButton(iconButton(cx, "git-file-diff.options", tr.GitLocalViewOptions, icons.Settings, 22, nil), func() []desktop.MenuItem {
		return []desktop.MenuItem{
			{Label: tr.GitDiffSyntaxHighlight(), Checkable: true, Checked: syntaxHighlight.Get(),
				OnSelect: func() { syntaxHighlight.Set(!syntaxHighlight.Get()) }},
			{Label: tr.GitDiffHighlightWords(), Checkable: true, Checked: highlightWords.Get(),
				OnSelect: func() { highlightWords.Set(!highlightWords.Get()) }},
			{Label: tr.GitDiffCollapseUnchanged(), Checkable: true, Checked: collapseUnchanged.Get(),
				OnSelect: func() {
					next := !collapseUnchanged.Get()
					collapseUnchanged.Set(next)
					if next {
						diffRef.CollapseAll()
					} else {
						diffRef.ExpandAll()
					}
				}},
			{Separator: true},
			{Label: tr.GitDiffSoftWrap(), Checkable: true, Checked: softWrap.Get(),
				OnSelect: func() { softWrap.Set(!softWrap.Get()) }},
		}
	})

	var moveBtn core.Node
	if host.move != nil {
		moveLabel, moveIcon := tr.GitDiffMoveToWindow, icons.ExternalLink
		if host.detached {
			moveLabel, moveIcon = tr.GitDiffMoveToTab, icons.OpenInToolWindow
		}
		moveBtn = iconButton(cx, "git-file-diff.move", moveLabel, moveIcon, 22, host.move)
	}

	toolbar := core.View{
		TestID:    "git-file-diff.toolbar",
		Role:      core.RoleToolbar,
		LabelFunc: tr.ShowGitDiff,
		Style:     row.Merge(core.Style{Gap: 3, MinHeight: core.Pt(30), Padding: core.Symmetric(2, 6), Wrap: core.Wrap, AlignContent: core.AlignCenter, FlexShrink: core.NoShrink}),
		Children: []core.Node{
			iconButton(cx, "git-file-diff.prev-hunk", tr.GitDiffPrevious, icons.Up, 22, func() { diffRef.PreviousHunk() }),
			iconButton(cx, "git-file-diff.next-hunk", tr.GitDiffNext, icons.Down, 22, func() { diffRef.NextHunk() }),
			core.Show{When: func() bool { return len(items) > 1 }, Then: func(*core.Scope) core.Node {
				return core.View{Style: row.Merge(core.Style{Gap: 2}), Children: []core.Node{
					core.View{Style: core.Style{Width: core.Pt(1), Height: core.Pt(16)}, StyleFunc: ui.Filled(role(cx, "line"))},
					prevFileBtn,
					nextFileBtn,
				}}
			}},
			core.View{Style: core.Style{Width: core.Pt(1), Height: core.Pt(16)}, StyleFunc: ui.Filled(role(cx, "line"))},
			modeBtn("git-file-diff.split", tr.GitDiffSplitViewer, icons.DiffSideBySide, false),
			modeBtn("git-file-diff.unified", tr.GitDiffUnifiedViewer, icons.DiffUnified, true),
			whitespaceBtn,
			optionsBtn,
			softWrapBtn,
			jumpBtn,
			core.Show{When: func() bool { return currentItem().revertHunk != nil }, Then: func(*core.Scope) core.Node {
				return revertBtn
			}},
			core.View{Style: fill},
			core.Text{
				TestID: "git-file-diff.path",
				ContentFunc: func() string {
					item := currentItem()
					name := filepath.ToSlash(item.path)
					if len(items) > 1 {
						name += " (" + strconv.Itoa(fileIndex.Get()+1) + "/" + strconv.Itoa(len(items)) + ")"
					}
					return name
				},
				MaxLines:  1,
				Style:     core.Style{FontSize: labelSize, MaxWidth: core.Pt(240), TextOverflow: core.EllipsizeTail},
				StyleFunc: ui.Colored(role(cx, "textMuted")),
			},
			core.Text{
				TestID: "git-file-diff.hunk-count",
				ContentFunc: func() string {
					hunks := strings.Count(patch.Get(), "\n@@ ")
					if hunks == 0 {
						return ""
					}
					if hunks == 1 {
						return tr.GitDiffOneDifference()
					}
					return tr.GitDiffDifferences(strconv.Itoa(hunks))
				},
				MaxLines:  1,
				Style:     core.Style{FontSize: labelSize, FlexShrink: core.NoShrink},
				StyleFunc: ui.Colored(role(cx, "textMuted")),
			},
			iconButton(cx, "git-file-diff.refresh", tr.RefreshGit, icons.Refresh, 22, func() { w.refreshGit(d.tree) }),
			moveBtn,
		},
	}

	revertConfirmBar := core.Show{
		When: func() bool { return pendingRevertHunk.Get() >= 0 },
		Then: func(cx *core.Scope) core.Node {
			return core.View{
				TestID: "git-file-diff.revert-confirm",
				Style:  row.Merge(core.Style{Gap: 8, Padding: core.Symmetric(6, 10), FlexShrink: core.NoShrink}),
				StyleFunc: func() core.Style {
					p := cx.Palette()
					return core.Style{Background: p.Colors["raised"], Borders: core.Edges{Bottom: 1}, BorderColor: p.Colors["line"]}
				},
				Children: []core.Node{
					core.Text{
						ContentFunc: func() string { return tr.GitDiffRevertHunkPrompt(filepath.Base(currentItem().path)) },
						Style:       fill,
					},
					ui.Button{TestID: "git-file-diff.revert-cancel", TextFunc: tr.Cancel, Variant: ui.ButtonOutline, OnPress: func() { pendingRevertHunk.Set(-1) }},
					ui.Button{TestID: "git-file-diff.revert-apply", TextFunc: tr.GitDiffRevertHunk, Variant: ui.ButtonPrimary, OnPress: func() { executeRevertHunk(pendingRevertHunk.Get()) }},
				},
			}
		},
	}

	sideHeaders := core.Show{
		When: func() bool {
			item := currentItem()
			return item.beforeLabel != "" || item.afterLabel != ""
		},
		Then: func(cx *core.Scope) core.Node {
			return core.View{
				Style: row.Merge(core.Style{Height: core.Pt(22), Padding: core.Symmetric(0, 8), Gap: 8, FlexShrink: core.NoShrink}),
				StyleFunc: func() core.Style {
					return core.Style{Borders: core.Edges{Bottom: 1}, BorderColor: role(cx, "line")()}
				},
				Children: []core.Node{
					core.Text{
						TestID:      "git-file-diff.before",
						ContentFunc: func() string { return currentItem().beforeLabel },
						MaxLines:    1,
						Style:       fill.Merge(core.Style{FontSize: labelSize, TextOverflow: core.EllipsizeTail}),
						StyleFunc:   ui.Colored(role(cx, "textMuted")),
					},
					core.Text{
						TestID:      "git-file-diff.after",
						ContentFunc: func() string { return currentItem().afterLabel },
						MaxLines:    1,
						Style:       fill.Merge(core.Style{FontSize: labelSize, TextOverflow: core.EllipsizeTail}),
						StyleFunc:   ui.Colored(role(cx, "textMuted")),
					},
				},
			}
		},
	}

	return core.View{
		Style:      fill,
		OnFocusIn:  func() { diffFocused.Set(true) },
		OnFocusOut: func() { diffFocused.Set(false) },
		OnContextMenu: func(event core.ContextMenuEvent) {
			if d.tree == nil {
				return
			}
			item := currentItem()
			if item.path == "" || item.noBlame {
				return
			}
			body := patch.GetUntracked()
			if strings.Contains(body, "\n+++ /dev/null\n") || strings.Contains(body, "\n--- /dev/null\n") {
				return
			}
			rootRel := item.rootRel
			if rootRel == "" {
				rootRel = d.rootRel
			}
			if rootRel == "" {
				rootRel = "."
			}
			rev := item.revision
			if rev == "" {
				rev = d.revision
			}
			items := []desktop.MenuItem{
				{
					Label: tr.AnnotateWithGitBlame(),
					OnSelect: func() {
						if host.modal && host.close != nil {
							host.close()
						}
						w.openFileWithGitBlame(d.tree, rootRel, item.path, rev)
						if host.detached {
							w.cx.CurrentWindow().Focus()
						}
					},
				},
			}
			showPopupMenu(cx, items, event.PagePosition, nil)
		},
		StyleFunc: func() core.Style {
			return core.Style{Background: cx.Palette().Surface, Color: cx.Palette().Text}
		},
		Children: []core.Node{
			shortcutBindings,
			toolbar,
			core.View{Style: core.Style{Height: core.Pt(1)}, StyleFunc: ui.Filled(role(cx, "line"))},
			revertConfirmBar,
			sideHeaders,
			notice(cx, d.id+".message", message),
			core.Dynamic(func(cx *core.Scope) core.Node {
				if ptr, ok := workspace.ParseGitLFSPointerFromDiff(patch.Get()); ok {
					return w.gitLFSPointerBanner(cx, d.tree, "git-diff.lfs-banner", currentItem().path, ptr)
				}
				return core.Group{}
			}),
			func() core.Node {
				hasHunks := core.NewMemo(cx, func() bool { return strings.Contains(patch.Get(), "\n@@ ") })
				showRevertAction := core.NewMemo(cx, func() bool {
					item := currentItem()
					return item.revertHunk != nil &&
						whitespace.Get() == workspace.GitDiffWhitespaceDefault &&
						collapseUnchanged.Get() &&
						d.tree.trusted.Get()
				})
				return core.Dynamic(func(cx *core.Scope) core.Node {
					if !hasHunks.Get() {
						return core.Scroll{TestID: d.id, Style: fill, Children: []core.Node{
							core.Text{ContentFunc: patch.Get, Style: core.Style{FontFamily: codeFont, FontSize: bodySize, Padding: core.All(6)}},
						}}
					}
					inlineMode := basediff.InlineWordAlt
					if !highlightWords.Get() {
						inlineMode = basediff.InlineNone
					}
					var customHL func(string) basediff.Highlighter
					if !syntaxHighlight.Get() {
						customHL = func(string) basediff.Highlighter {
							return diffPlainHighlighter{}
						}
					}
					view := diff.View{
						TestID:          d.id,
						Ref:             diffRef,
						Patch:           patch.Get,
						UnifiedFunc:     unified.Get,
						Inline:          inlineMode,
						Highlighter:     customHL,
						ExpandAll:       !collapseUnchanged.Get(),
						Selectable:      true,
						SoftWrap:        softWrap.Get(),
						StylesFunc:      w.gitDiffStyles(cx),
						FontFamily:      codeFont,
						FontSize:        bodySize,
						SeparatorHeight: 22,
						Style:           fill,
					}
					if showRevertAction.Get() {
						view.RenderSeparator = func(cx *core.Scope, sep basediff.Separator) core.Node {
							btn := iconButton(cx, "git-file-diff.hunk-revert."+strconv.Itoa(sep.Gap), tr.GitDiffRevertHunk, icons.Undo, 20, func() {
								requestRevertHunk(sep.Gap)
							})
							btn.Disabled = func() bool { return !canRevert() }
							return core.View{
								Style: row.Merge(fill).Merge(core.Style{Gap: 4, Padding: core.Symmetric(0, 4)}),
								Children: []core.Node{
									core.Text{Content: sep.Header, MaxLines: 1, Style: fill.Merge(core.Style{FontFamily: codeFont, FontSize: labelSize}),
										StyleFunc: ui.Colored(role(cx, "textMuted"))},
									btn,
								},
							}
						}
					}
					return view
				})
			}(),
		}}
}

type diffPlainHighlighter struct{}

func (diffPlainHighlighter) Highlight(_ []string, from, to int) [][]basediff.Token {
	if to <= from {
		return nil
	}
	return make([][]basediff.Token, to-from)
}

// unifiedHunkIndexForDiffBlock maps NSGo base/diff's 0-based change-block index
// (each contiguous run of '-'/'+' lines separated by unchanged context lines)
// back to the owning unified diff '@@' hunk index for a single-file patch.
func unifiedHunkIndexForDiffBlock(patch string, blockIndex int) (int, bool) {
	if blockIndex < 0 {
		return -1, false
	}
	fileCount := 0
	unifiedIdx := -1
	oldLeft, newLeft := 0, 0
	inBlock := false
	var blockToUnified []int
	for line := range strings.SplitSeq(strings.ReplaceAll(patch, "\r\n", "\n"), "\n") {
		if unifiedIdx >= 0 && (oldLeft > 0 || newLeft > 0) {
			switch {
			case strings.HasPrefix(line, "-"):
				oldLeft--
				if !inBlock {
					inBlock = true
					blockToUnified = append(blockToUnified, unifiedIdx)
				}
				continue
			case strings.HasPrefix(line, "+"):
				newLeft--
				if !inBlock {
					inBlock = true
					blockToUnified = append(blockToUnified, unifiedIdx)
				}
				continue
			case strings.HasPrefix(line, " ") || line == "":
				oldLeft--
				newLeft--
				inBlock = false
				continue
			}
		}
		switch {
		case strings.HasPrefix(line, `\ `):
			continue
		case strings.HasPrefix(line, "diff --git "):
			fileCount++
		case strings.HasPrefix(line, "@@ "):
			oc, nc, ok := parseUnifiedHunkCounts(line)
			if !ok {
				return -1, false
			}
			unifiedIdx++
			oldLeft, newLeft = oc, nc
		}
	}
	if fileCount != 1 || blockIndex >= len(blockToUnified) {
		return -1, false
	}
	return blockToUnified[blockIndex], true
}

func parseUnifiedHunkCounts(header string) (oldCount, newCount int, ok bool) {
	rest, found := strings.CutPrefix(header, "@@ ")
	if !found {
		return 0, 0, false
	}
	rangeText, _, found := strings.Cut(rest, " @@")
	if !found {
		return 0, 0, false
	}
	ranges := strings.Fields(rangeText)
	if len(ranges) < 2 {
		return 0, 0, false
	}
	oc, ok1 := parseUnifiedRangeCount(ranges[0], '-')
	nc, ok2 := parseUnifiedRangeCount(ranges[1], '+')
	if !ok1 || !ok2 {
		return 0, 0, false
	}
	return oc, nc, true
}

func parseUnifiedRangeCount(spec string, sign byte) (int, bool) {
	if len(spec) < 2 || spec[0] != sign {
		return 0, false
	}
	startStr, countStr, hasCount := strings.Cut(spec[1:], ",")
	if _, err := strconv.Atoi(startStr); err != nil {
		return 0, false
	}
	if !hasCount {
		return 1, true
	}
	n, err := strconv.Atoi(countStr)
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}
