package workbench

import (
	"context"
	"errors"
	"path/filepath"
	"slices"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/diff"

	"github.com/nativeidea-dev/nativeidea/internal/docking"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (kind gitTabKind) isStash() bool {
	return kind == gitShelfTab || kind == gitStashTab || kind == gitStashShelfTab
}

func (w *workbench) visibleStashTab(tree *projectTree, kind gitTabKind) gitTabKind {
	if kind.isStash() && w.combineStashShelf(tree) {
		return gitStashShelfTab
	}
	if kind == gitStashShelfTab {
		return gitShelfTab
	}
	return kind
}

func (w *workbench) gitStashTabs(tree *projectTree) []gitTab {
	if w.combineStashShelf(tree) {
		return []gitTab{{kind: gitStashShelfTab}}
	}
	return []gitTab{{kind: gitShelfTab}, {kind: gitStashTab}}
}

func (w *workbench) showCommitStashTab(tree *projectTree, kind gitTabKind) {
	tree.git.commitTab.Set(kind)
	tree.docks.show(commitPaneID)
	if w.visibleStashTab(tree, kind) == gitShelfTab {
		w.focusDock(tree, commitPaneID, tree.git.shelfRef.Focus)
	} else {
		w.focusDock(tree, commitPaneID, tree.git.stashRef.Focus)
	}
}

func (w *workbench) gitStashDockAxis(tree *projectTree) base.Axis {
	if w.nonModalCommit(tree) {
		if tree.docks.layout.Get().Slot(commitPaneID, docking.LeftTop).Side() == docking.Bottom {
			return base.Horizontal
		}
		return base.Vertical
	}
	return gitLocalSplitAxis(tree)
}

func (w *workbench) gitStashTabContent(cx *core.Scope, tree *projectTree, kind gitTabKind) core.Node {
	if kind == gitShelfTab {
		return w.gitShelfView(cx, tree)
	}
	stashes := w.gitDockedStashView(cx, tree)
	if kind == gitStashTab {
		return stashes
	}
	return base.ResizablePanelGroup{TestID: "git-stashes-shelves", Axis: base.Vertical, Style: fill,
		HandleLabel:     locales.For(cx).GitResizeStashesAndShelves(),
		HandleStyleFunc: ui.Filled(role(cx, "line")),
		Panels: []base.ResizablePanel{
			{MinSize: 90, Children: []core.Node{stashes}},
			{MinSize: 90, Children: []core.Node{w.gitShelfView(cx, tree)}},
		}}
}

func (w *workbench) gitDockedStashView(cx *core.Scope, tree *projectTree) core.Node {
	tr, g := locales.For(cx), tree.git
	stashes := g.stashes
	initialStashes := stashes.GetUntracked()
	var initialSelected workspace.GitStash
	if len(initialStashes) > 0 {
		initialSelected = initialStashes[0]
	}
	selected := core.NewSignal(cx, initialSelected)
	files := core.NewSignalFunc(cx, []workspace.GitChange(nil), slices.Equal)
	selectedFile := core.NewSignal(cx, workspace.GitChange{})
	preview := core.NewSignal(cx, false)
	patch := core.NewSignal(cx, "")
	loading := core.NewSignal(cx, len(initialStashes) == 0)
	busy := g.busy.Get

	syncSelected := func(list []workspace.GitStash) {
		if !slices.Contains(list, selected.GetUntracked()) {
			if len(list) > 0 {
				selected.Set(list[0])
			} else {
				selected.Set(workspace.GitStash{})
			}
		}
	}

	cx.Effect(func() {
		list := stashes.Get()
		syncSelected(list)
		if len(list) > 0 && loading.GetUntracked() {
			loading.Set(false)
		}
	})

	cx.Effect(func() {
		g.refresh.Get()
		if busy() {
			return
		}
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		go func() {
			list, err := tree.root.GitStashes(ctx)
			cx.Post(func() {
				if ctx.Err() != nil || w.project.Get() != tree {
					return
				}
				if err != nil {
					cx.Batch(func() {
						loading.Set(false)
						g.errorMessage.Set(w.gitError(err))
					})
					return
				}
				cx.Batch(func() {
					loading.Set(false)
					stashes.Set(list)
					syncSelected(list)
				})
			})
		}()
	})

	cx.Effect(func() {
		stash := selected.Get()
		files.Set(nil)
		selectedFile.Set(workspace.GitChange{})
		if stash.Hash == "" {
			return
		}
		g.refresh.Get()
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		go func() {
			list, err := tree.root.GitStashFiles(ctx, stash)
			cx.Post(func() {
				if ctx.Err() != nil || w.project.Get() != tree {
					return
				}
				if err == nil {
					files.Set(list)
				}
			})
		}()
	})

	collectDrafts := func() map[string]string {
		drafts := make(map[string]string)
		for _, tab := range w.allTabs() {
			path := tab.path.Get()
			if filepath.IsLocal(path) && tab.dirty.Get() {
				tab.version.Get()
				drafts[path] = tab.text
			}
		}
		return drafts
	}

	cx.Effect(func() {
		stash := selected.Get()
		file := selectedFile.Get()
		patch.Set("")
		if !preview.Get() || stash.Hash == "" {
			return
		}
		g.refresh.Get()
		withParent := w.gitPreferences.Get().CompareStashWithParent
		var drafts map[string]string
		if !withParent {
			drafts = collectDrafts()
		}
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		go func() {
			var result string
			var err error
			if file.Path != "" {
				result, err = tree.root.GitStashFileDiff(ctx, stash, file, withParent, drafts, workspace.GitDiffOptions{})
			} else if withParent {
				result, err = tree.root.GitStashDiff(ctx, stash)
			} else {
				result, err = tree.root.GitStashLocalDiff(ctx, stash, drafts)
			}
			cx.Post(func() {
				if ctx.Err() != nil || w.project.Get() != tree {
					return
				}
				if err != nil {
					g.errorMessage.Set(w.gitError(err))
				} else {
					patch.Set(result)
				}
			})
		}()
	})

	available := func() bool {
		return !busy() && w.project.Get() == tree && tree.trusted.Get() && selected.Get().Hash != ""
	}

	useStash := func(stash workspace.GitStash, action workspace.GitStashAction) {
		if busy() || w.project.Get() != tree || !tree.trusted.Get() || stash.Hash == "" {
			return
		}
		w.saveBeforeClose(w.allTabs(), func(clean bool) {
			if !clean || busy() || w.project.Get() != tree || !tree.trusted.Get() {
				return
			}
			w.gitMutation(tree, func(ctx context.Context) error {
				return tree.root.GitUseStash(ctx, stash, action, false, "")
			}, func(err error) {
				var conflict *workspace.GitUnstashConflictError
				if errors.As(err, &conflict) {
					g.errorMessage.Set("")
					w.notify(tree, icons.Warning, tr.GitUnstashConflicts(), conflict.Stash.Message)
					w.showGitConflicts(tree, conflict.Stash.Name)
				}
				if action != workspace.GitStashDrop {
					w.syncProject(tree)
				}
			})
		})
	}

	dropStash := func(stash workspace.GitStash) {
		if busy() || w.project.Get() != tree || !tree.trusted.Get() || stash.Hash == "" {
			return
		}
		w.openConfirmDialog(tr.GitDropStash(), stash.Message, tr.GitDropStash(), true, func() {
			useStash(stash, workspace.GitStashDrop)
		})
	}

	createBranch := func(stash workspace.GitStash) {
		if busy() || w.project.Get() != tree || !tree.trusted.Get() || stash.Hash == "" {
			return
		}
		w.openGitLogPrompt(&gitLogPromptState{
			tree:  tree,
			kind:  gitLogPromptStashBranch,
			stash: stash,
		})
	}

	clearAllStashes := func() {
		if busy() || w.project.Get() != tree || !tree.trusted.Get() || len(stashes.Get()) == 0 {
			return
		}
		w.openConfirmDialog(tr.GitStashClearAll(), tr.GitStashClearAllPrompt(), tr.GitStashClearAll(), true, func() {
			w.gitMutation(tree, func(ctx context.Context) error {
				return tree.root.GitClearStashes(ctx)
			}, func(err error) {
				if err == nil {
					w.notify(tree, icons.Info, tr.GitStashCleared(), "")
				}
			})
		})
	}

	openStashFileDiff := func(file workspace.GitChange) {
		stash := selected.Get()
		if stash.Hash == "" || file.Path == "" {
			return
		}
		withParent := w.gitPreferences.Get().CompareStashWithParent
		beforeLabel, afterLabel := tr.GitLocalVersion(), stash.Name
		if withParent {
			beforeLabel, afterLabel = stash.Name+"^1", stash.Name
		}
		makePrepare := func(target workspace.GitChange) func(workspace.GitDiffOptions) func(context.Context) (string, error) {
			return func(opts workspace.GitDiffOptions) func(context.Context) (string, error) {
				var drafts map[string]string
				if !withParent {
					drafts = collectDrafts()
				}
				return func(ctx context.Context) (string, error) {
					return tree.root.GitStashFileDiff(ctx, stash, target, withParent, drafts, opts)
				}
			}
		}
		all := files.Get()
		navItems := make([]gitFileDiffItem, 0, len(all))
		startIdx := 0
		for i, f := range all {
			fCopy := f
			if f.Path == file.Path {
				startIdx = i
			}
			navItems = append(navItems, gitFileDiffItem{
				path:        fCopy.Path,
				localPath:   fCopy.Path,
				beforeLabel: beforeLabel,
				afterLabel:  afterLabel,
				prepareLoad: makePrepare(fCopy),
			})
		}
		w.openGitFileDiff(&gitFileDiff{
			tree:        tree,
			key:         "stash\x00" + stash.Hash + "\x00" + file.Path,
			path:        file.Path,
			localPath:   file.Path,
			id:          "git-file-diff.patch",
			beforeLabel: beforeLabel,
			afterLabel:  afterLabel,
			files:       navItems,
			index:       startIdx,
			prepareLoad: makePrepare(file),
		})
	}

	stashByName := func(name string) (workspace.GitStash, bool) {
		for _, item := range stashes.Get() {
			if item.Name == name {
				return item, true
			}
		}
		return workspace.GitStash{}, false
	}

	toolbarBtn := func(testID string, label func() string, icon icons.Name, disabled func() bool, onPress func()) base.Button {
		b := iconButton(cx, testID, label, icon, 22, onPress)
		b.Disabled = disabled
		return b
	}

	previewBtn := toolbarBtn("git-unstash.preview", tr.ShowGitStashChanges, icons.Diff, func() bool { return !available() }, func() {
		preview.Set(!preview.Get())
	})
	previewBtn.Selected = preview.Get
	previewBtn.StyleFunc = func() core.Style {
		s := hoverStyle(cx)
		if preview.Get() {
			s.Background = role(cx, "selection")()
		}
		return s
	}

	toolbar := core.View{
		TestID: "git-stash.toolbar",
		Role:   core.RoleToolbar,
		Style:  row.Merge(core.Style{Gap: 3, Padding: core.Symmetric(2, 6), Height: core.Pt(28), FlexShrink: core.NoShrink}),
		Children: []core.Node{
			toolbarBtn("git-stash.refresh", tr.RefreshGit, icons.Refresh, busy, func() { w.refreshGit(tree) }),
			toolbarBtn("git-stash.new", tr.GitStashAction, icons.Shelve, func() bool { return busy() || !tree.trusted.Get() }, func() { w.showGitStash(false) }),
			core.View{Style: core.Style{Width: core.Pt(1), Height: core.Pt(16)}, StyleFunc: ui.Filled(role(cx, "line"))},
			toolbarBtn("git-stash.apply", tr.GitApplyStash, icons.Unshelve, func() bool { return !available() }, func() { useStash(selected.Get(), workspace.GitStashApply) }),
			toolbarBtn("git-stash.pop", tr.GitPopStash, icons.GitResolve, func() bool { return !available() }, func() { useStash(selected.Get(), workspace.GitStashPop) }),
			toolbarBtn("git-stash.branch", tr.GitStashCreateBranch, icons.Branch, func() bool { return !available() }, func() { createBranch(selected.Get()) }),
			toolbarBtn("git-unstash.drop", tr.GitDropStash, icons.Delete, func() bool { return !available() }, func() { dropStash(selected.Get()) }),
			previewBtn,
		},
	}

	stashListWidth := core.NewSignal[core.Points](cx, 0)
	stashList := base.Tree{
		Ref: &g.stashRef, TestID: "git-unstash.list", Label: tr.GitStashes(), EstimatedSize: w.metrics().row,
		Style: fill, Disabled: busy,
		OnLayout: func(b core.Bounds) { stashListWidth.Set(b.Size.Width) },
		Items: func() []base.TreeItem {
			list := stashes.Get()
			items := make([]base.TreeItem, 0, len(list))
			for _, stash := range list {
				items = append(items, base.TreeItem{ID: stash.Name, Label: stash.Message})
			}
			return items
		},
		Selected: func() *string {
			name := selected.Get().Name
			if name == "" {
				return nil
			}
			return &name
		},
		OnSelectedChange: func(name string) {
			if item, ok := stashByName(name); ok {
				selected.Set(item)
			}
		},
		OnAction: func(name string) {
			if item, ok := stashByName(name); ok {
				selected.Set(item)
				preview.Set(true)
			}
		},
		ItemStyleFunc: func() core.Style {
			p := cx.Palette()
			return core.Style{Height: core.Pt(w.metrics().row), Padding: core.Symmetric(0, 6), CornerRadius: 4,
				AriaSelected: &core.Style{Background: p.Selection}, Hover: &core.Style{Background: p.SurfaceHover}}
		},
		RenderItem: func(entry base.TreeEntry) core.Node {
			stash, _ := stashByName(entry.ID)
			var branchChip core.Node
			if stash.Branch != "" {
				branchChip = core.Show{
					When: func() bool { return stashListWidth.Get() == 0 || stashListWidth.Get() >= 220 },
					Then: func(cx *core.Scope) core.Node {
						return core.Text{
							Content:  stash.Branch,
							MaxLines: 1,
							Style:    core.Style{FontSize: tinySize, CornerRadius: 4, Padding: core.Symmetric(0, 4), FlexShrink: core.NoShrink},
							StyleFunc: func() core.Style {
								c := role(cx, "vcsAdded")()
								return core.Style{Background: c.Faded(.14), Color: c}
							},
						}
					},
				}
			}
			var dateNode core.Node
			if !stash.Date.IsZero() {
				dateNode = core.Show{
					When: func() bool { return stashListWidth.Get() >= 340 },
					Then: func(cx *core.Scope) core.Node {
						return core.Text{
							ContentFunc: func() string { return w.datePreferences.Get().format(cx, stash.Date, cx.WallTime().Local()) },
							MaxLines:    1,
							Style:       core.Style{FontSize: tinySize, FlexShrink: core.NoShrink},
							StyleFunc:   ui.Colored(role(cx, "textMuted")),
						}
					},
				}
			}
			return core.View{
				Style: row.Merge(fill).Merge(core.Style{Gap: 5, Overflow: core.Hidden}),
				OnContextMenu: func(event core.ContextMenuEvent) {
					if stash.Hash == "" {
						return
					}
					selected.Set(stash)
					dis := busy() || !tree.trusted.Get()
					showPopupMenu(cx, []desktop.MenuItem{
						{Label: tr.GitApplyStash(), Disabled: dis, OnSelect: func() { useStash(stash, workspace.GitStashApply) }},
						{Label: tr.GitPopStash(), Disabled: dis, OnSelect: func() { useStash(stash, workspace.GitStashPop) }},
						{Label: tr.GitStashCreateBranch(), Disabled: dis, OnSelect: func() { createBranch(stash) }},
						{Label: tr.GitUnstashAction(), Disabled: dis, OnSelect: func() { w.showGitStash(true) }},
						{Separator: true},
						{Label: tr.ShowGitStashChanges(), OnSelect: func() { preview.Set(true) }},
						{Separator: true},
						{Label: tr.GitDropStash(), Disabled: dis, OnSelect: func() { dropStash(stash) }},
						{Label: tr.GitStashClearAll(), Disabled: dis || len(stashes.Get()) == 0, OnSelect: clearAllStashes},
					}, event.PagePosition, nil)
				},
				Children: []core.Node{
					icons.View(icons.Shelve, 14, role(cx, "icon")),
					core.Text{Content: entry.Label, MaxLines: 1, Style: fill.Merge(core.Style{MinWidth: core.Pt(80), TextOverflow: core.EllipsizeTail})},
					branchChip,
					dateNode,
				},
			}
		},
		Empty: core.Text{ContentFunc: func() string {
			if loading.Get() {
				return tr.Loading()
			}
			return tr.NoGitStashes()
		}, Style: core.Style{Padding: core.All(8)}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
	}

	stashFilesTree := base.Tree{
		TestID: "git-stash.files", Label: tr.GitStashFiles(), Style: fill, EstimatedSize: w.metrics().row,
		Items: func() []base.TreeItem {
			list := files.Get()
			rows := make([]base.TreeItem, 0, len(list))
			for _, f := range list {
				rows = append(rows, base.TreeItem{ID: f.Path, Label: filepath.ToSlash(f.Path)})
			}
			return rows
		},
		Selected: func() *string {
			if p := selectedFile.Get().Path; p != "" {
				return &p
			}
			return nil
		},
		OnSelectedChange: func(path string) {
			for _, f := range files.Get() {
				if f.Path == path {
					selectedFile.Set(f)
					return
				}
			}
		},
		OnAction: func(path string) {
			for _, f := range files.Get() {
				if f.Path == path {
					openStashFileDiff(f)
					return
				}
			}
		},
		ItemStyleFunc: func() core.Style {
			p := cx.Palette()
			return core.Style{Height: core.Pt(w.metrics().row), Padding: core.Symmetric(0, 6), CornerRadius: 4,
				AriaSelected: &core.Style{Background: p.Selection}, Hover: &core.Style{Background: p.SurfaceHover}}
		},
		RenderItem: func(entry base.TreeEntry) core.Node {
			var file workspace.GitChange
			for _, f := range files.Get() {
				if f.Path == entry.ID {
					file = f
					break
				}
			}
			return core.View{
				Style: row.Merge(fill).Merge(core.Style{Gap: 5}),
				OnContextMenu: func(event core.ContextMenuEvent) {
					selectedFile.Set(file)
					showPopupMenu(cx, []desktop.MenuItem{
						{Label: tr.ShowGitDiff(), OnSelect: func() { openStashFileDiff(file) }},
						{Label: tr.GitJumpToSource(), OnSelect: func() { w.openFile(tree.root, file.Path, false) }},
						{Label: tr.GitLogCopyPath(), OnSelect: func() { cx.SetClipboard(filepath.ToSlash(file.Path)) }},
					}, event.PagePosition, nil)
				},
				Children: []core.Node{
					w.fileIconView(cx, "", func() string { return entry.ID }, 14, role(cx, "textMuted")),
					core.Text{Content: entry.Label, MaxLines: 1, Style: fill.Merge(core.Style{TextOverflow: core.EllipsizeTail}), StyleFunc: ui.Colored(role(cx, gitLocalFileColor(file)))},
				},
			}
		},
		Empty: core.Text{ContentFunc: func() string {
			if selected.Get().Hash == "" {
				return tr.GitStashSelectHint()
			}
			return tr.GitStagingNoDiff()
		}, Style: core.Style{Padding: core.All(8)}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
	}

	axis := core.NewMemo(cx, func() base.Axis { return w.gitStashDockAxis(tree) })

	return core.View{
		TestID: "git-stash-docked",
		Style:  fill,
		Children: []core.Node{
			toolbar,
			core.View{Style: core.Style{Height: core.Pt(1)}, StyleFunc: ui.Filled(role(cx, "line"))},
			core.Dynamic(func(cx *core.Scope) core.Node {
				return base.ResizablePanelGroup{
					Axis:            axis.Get(),
					TestID:          "git-stash.split",
					Style:           fill,
					HandleLabel:     tr.GitStashResize(),
					HandleStyleFunc: ui.Filled(role(cx, "line")),
					Panels: []base.ResizablePanel{
						{MinSize: 120, Size: func() core.Points { return 240 }, Children: []core.Node{stashList}},
						{MinSize: 90, Children: []core.Node{stashFilesTree}},
						{MinSize: 100, Visible: preview.Get, Children: []core.Node{
							diff.View{
								TestID: "git-unstash.diff", StylesFunc: w.gitDiffStyles(cx), Patch: patch.Get,
								Unified: true, Selectable: true, SoftWrap: true,
								FontFamily: codeFont, FontSize: bodySize, SeparatorHeight: 22, Style: fill,
							},
						}},
					},
				}
			}),
		},
	}
}

func (w *workbench) commitTabs(cx *core.Scope, tree *projectTree) core.Node {
	tr := locales.For(cx)
	hasHead := core.NewMemo(cx, func() bool { return tree.git.head.Get() != nil })
	showShelfTab := core.NewMemo(cx, func() bool {
		return len(tree.git.shelves.Get()) > 0 || tree.git.commitTab.Get() == gitShelfTab
	})
	return core.Scroll{Horizontal: true, HideIndicator: true, Style: fill.Merge(core.Style{Height: core.Pt(26)}),
		Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
			tabs := []gitTab{{kind: gitChangesTab}}
			if hasHead.Get() {
				for _, tab := range w.gitStashTabs(tree) {
					if tab.kind != gitShelfTab || showShelfTab.Get() {
						tabs = append(tabs, tab)
					}
				}
			}
			var buttons []core.Node
			for _, tab := range tabs {
				label := tab.title(tr)
				if tab.kind == gitChangesTab {
					label = tr.Commit()
				}
				selected := func() bool { return w.visibleStashTab(tree, tree.git.commitTab.Get()) == tab.kind }
				children := []core.Node{core.Text{Content: label, MaxLines: 1}}
				if badge := w.gitTabCountBadge(cx, tree, tab.kind); badge != nil {
					children = append(children, badge)
				}
				buttons = append(buttons, base.Button{Label: label, Role: core.RoleTab, Selected: selected,
					Style: row.Merge(core.Style{Gap: 4, Padding: core.Symmetric(0, 6), Height: core.Pt(26), CornerRadius: 5, FlexShrink: core.NoShrink}),
					StyleFunc: func() core.Style {
						style := hoverStyle(cx)
						if selected() {
							style.Background = cx.Palette().Selection
						}
						return style
					},
					OnPress: func(core.PressEvent) {
						if tab.kind == gitChangesTab {
							tree.git.commitTab.Set(gitChangesTab)
						} else {
							w.showCommitStashTab(tree, tab.kind)
						}
					},
					Children: children})
			}
			return core.View{Role: core.RoleTabList, Label: tr.Commit(), Style: row.Merge(core.Style{Gap: 2}), Children: buttons}
		})}}
}
