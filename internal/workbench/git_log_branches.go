package workbench

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type gitLogBranch struct {
	ref, label string
}

const gitSubmoduleRowPrefix = "submodule:"

type gitLogFilterState struct {
	tab           gitTab
	searchRef     *core.Ref
	query         *core.Signal[string]
	regex         *core.Signal[bool]
	matchCase     *core.Signal[bool]
	user          *core.Signal[string]
	date          *core.Signal[gitLogDateFilter]
	paths         *core.Signal[[]string]
	authors       *core.Signal[[]string]
	selfName      *core.Signal[string]
	limit         *core.Signal[int]
	resetLimit    func()
	branchVisible *core.Signal[bool]
	searchFocused *core.Signal[bool]
	clear         func()
	selected      func() []workspace.GitCommit
	selectCommit  func(string)
	goToRef       func()
}

func (w *workbench) selectGitLogBranch(tree *projectTree, branch gitLogBranch, clear func()) {
	w.cx.Batch(func() {
		clear()
		tree.git.logSelectFirst.Set(false)
		tree.git.logBranch.Set(branch)
	})
}

func (w *workbench) checkoutGitRefFromLog(tree *projectTree, ref workspace.GitRef) {
	tr := locales.For(w.cx)
	if tree == nil || w.project.Get() != tree || w.gitWriteReason(tr) != "" {
		return
	}
	previousBranch := ""
	if head := tree.git.head.Get(); head != nil {
		previousBranch = head.Branch
	}
	w.saveBeforeClose(w.allTabs(), func(clean bool) {
		if !clean || w.project.Get() != tree || w.gitWriteReason(tr) != "" {
			return
		}
		w.gitMutation(tree, func(ctx context.Context) error {
			return tree.root.GitCheckout(ctx, ref)
		}, func(err error) {
			var review *workspace.GitLocalChangesProblem
			if errors.As(err, &review) {
				tree.git.errorMessage.Set("")
				w.showGitBranches(nil)
				if d := w.branchDialog; d != nil {
					d.checkout.Set(&gitCheckoutReview{target: ref, problem: review})
				}
				return
			}
			w.syncProject(tree)
			if err == nil {
				if previousBranch != "" && previousBranch != ref.Name {
					w.recordRecentGitBranch(tree.root.Path, previousBranch)
				}
				w.notify(tree, icons.Info, tr.GitCheckedOut(ref.Name), "")
			}
		})
	})
}

func (w *workbench) integrateGitRefFromLog(tree *projectTree, ref workspace.GitRef, rebase bool) {
	tr := locales.For(w.cx)
	if tree == nil || w.project.Get() != tree || w.gitWriteReason(tr) != "" {
		return
	}
	head := tree.git.head.Get()
	if head == nil || head.Branch == "" {
		return
	}
	headVal := *head
	w.saveBeforeClose(w.allTabs(), func(clean bool) {
		if !clean || w.project.Get() != tree || w.gitWriteReason(tr) != "" {
			return
		}
		w.gitMutation(tree, func(ctx context.Context) error {
			return tree.root.GitIntegrateBranch(ctx, headVal, ref, rebase)
		}, func(err error) {
			w.syncProject(tree)
			var conflict *workspace.GitOperationConflictError
			switch {
			case err == nil:
				title := tr.GitMergedBranch(ref.Name, headVal.Branch)
				if rebase {
					title = tr.GitRebasedBranch(headVal.Branch, ref.Name)
				}
				w.notify(tree, icons.Info, title, "")
			case errors.As(err, &conflict):
				tree.git.errorMessage.Set("")
				w.showGitConflicts(tree, "")
			}
		})
	})
}

func (w *workbench) deleteGitRefFromLog(tree *projectTree, ref workspace.GitRef) {
	tr := locales.For(w.cx)
	if tree == nil || w.project.Get() != tree || w.gitWriteReason(tr) != "" {
		return
	}
	if ref.Kind == workspace.GitTag {
		w.openConfirmDialog(tr.GitDeleteTag(), tr.GitLogDeleteBranchPrompt(ref.Name), tr.GitDeleteTag(), true, func() {
			w.gitMutation(tree, func(ctx context.Context) error {
				return tree.root.GitDeleteTag(ctx, ref)
			}, func(err error) {
				if err == nil {
					w.syncProject(tree)
				}
			})
		})
		return
	}
	w.openConfirmDialog(tr.DeleteGitBranch(), tr.GitLogDeleteBranchPrompt(ref.Name), tr.DeleteGitBranch(), true, func() {
		w.gitMutation(tree, func(ctx context.Context) error {
			return tree.root.GitDeleteBranch(ctx, ref)
		}, func(err error) {
			if err == nil {
				w.syncProject(tree)
			}
		})
	})
}

func (w *workbench) gitLogBranchContextMenu(cx *core.Scope, tree *projectTree, ref workspace.GitRef, clear func()) []desktop.MenuItem {
	tr := locales.For(cx)
	writeDisabled := w.gitWriteReason(tr) != ""
	conflictBusy := tree.git.conflicts.Get().context.InProgress()
	head := tree.git.head.Get()
	var items []desktop.MenuItem

	if !ref.Current {
		checkoutLabel := tr.GitCheckout()
		if ref.Kind == workspace.GitTag {
			checkoutLabel = tr.GitCheckoutDetached()
		}
		items = append(items, desktop.MenuItem{
			Label:    checkoutLabel,
			Disabled: writeDisabled,
			OnSelect: func() { w.checkoutGitRefFromLog(tree, ref) },
		})
	}
	items = append(items, desktop.MenuItem{
		Label:    tr.NewGitBranchFrom(ref.Name),
		Disabled: writeDisabled,
		OnSelect: func() { w.showGitBranches(&gitBranchForm{source: ref}) },
	})
	if head != nil && head.Branch != "" && !ref.Current {
		items = append(items,
			desktop.MenuItem{Separator: true},
			desktop.MenuItem{
				Label:    tr.GitMergeInto(ref.Name, head.Branch),
				Disabled: writeDisabled || conflictBusy,
				OnSelect: func() { w.integrateGitRefFromLog(tree, ref, false) },
			},
			desktop.MenuItem{
				Label:    tr.GitRebaseOnto(head.Branch, ref.Name),
				Disabled: writeDisabled || conflictBusy,
				OnSelect: func() { w.integrateGitRefFromLog(tree, ref, true) },
			},
		)
	}
	if ref.Kind == workspace.GitLocalBranch {
		items = append(items,
			desktop.MenuItem{Separator: true},
			desktop.MenuItem{
				Label:    tr.GitPush(),
				Disabled: writeDisabled,
				OnSelect: func() {
					w.showGitRemoteDialog(gitPushID)
					if w.remoteDialog != nil {
						w.remoteDialog.source = ref
					}
				},
			},
			desktop.MenuItem{
				Label:    tr.Rename(),
				Disabled: writeDisabled,
				OnSelect: func() { w.showGitBranches(&gitBranchForm{source: ref, rename: true}) },
			},
		)
	}
	if !ref.Current {
		items = append(items, desktop.MenuItem{
			Label:    tr.CompareWithCurrent(),
			OnSelect: func() { w.compareGitBranches(tree, ref) },
		})
	}
	items = append(items,
		desktop.MenuItem{Separator: true},
		desktop.MenuItem{
			Label:    tr.GitLogFilterByBranch(ref.Name),
			OnSelect: func() { w.selectGitLogBranch(tree, gitLogBranch{ref: ref.FullName, label: ref.Name}, clear) },
		},
	)
	if ref.Kind == workspace.GitLocalBranch || ref.Kind == workspace.GitRemoteBranch {
		favLabel := tr.GitAddToFavorites()
		if w.isFavoriteGitRef(tree.root.Path, ref) {
			favLabel = tr.GitRemoveFromFavorites()
		}
		items = append(items, desktop.MenuItem{
			Label:    favLabel,
			OnSelect: func() { w.toggleFavoriteGitRef(tree.root.Path, ref, nil) },
		})
	}
	if (ref.Kind == workspace.GitLocalBranch && !ref.Current) || ref.Kind == workspace.GitTag {
		label := tr.DeleteGitBranch()
		if ref.Kind == workspace.GitTag {
			label = tr.GitDeleteTag()
		}
		items = append(items,
			desktop.MenuItem{Separator: true},
			desktop.MenuItem{
				Label:    label,
				Disabled: writeDisabled,
				OnSelect: func() { w.deleteGitRefFromLog(tree, ref) },
			},
		)
	}
	return items
}

const gitLogRemoteFolderPrefix = "remote:"

func sortGitLogBranches(list []workspace.GitRef, isFav func(workspace.GitRef) bool) {
	slices.SortFunc(list, func(a, b workspace.GitRef) int {
		ra, rb := gitBranchRank(a, isFav(a)), gitBranchRank(b, isFav(b))
		if ra != rb {
			return ra - rb
		}
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
}

func buildGitLogRemoteTreeItems(refs []workspace.GitRef, filter string, isFav func(workspace.GitRef) bool) base.TreeItem {
	type remoteGroup struct {
		name string
		refs []workspace.GitRef
	}
	byRemote := make(map[string]*remoteGroup)
	var remoteOrder []string
	var ungrouped []workspace.GitRef
	for _, ref := range refs {
		if ref.Kind != workspace.GitRemoteBranch {
			continue
		}
		remoteName, branchName, hasSlash := strings.Cut(ref.Name, "/")
		if filter != "" {
			if !strings.Contains(strings.ToLower(ref.Name), filter) &&
				(!hasSlash || !strings.Contains(strings.ToLower(branchName), filter)) {
				continue
			}
		}
		if hasSlash && remoteName != "" && branchName != "" {
			g, ok := byRemote[remoteName]
			if !ok {
				g = &remoteGroup{name: remoteName}
				byRemote[remoteName] = g
				remoteOrder = append(remoteOrder, remoteName)
			}
			g.refs = append(g.refs, ref)
		} else {
			ungrouped = append(ungrouped, ref)
		}
	}
	slices.SortFunc(remoteOrder, func(a, b string) int {
		if a == "origin" && b != "origin" {
			return -1
		}
		if b == "origin" && a != "origin" {
			return 1
		}
		return strings.Compare(strings.ToLower(a), strings.ToLower(b))
	})
	root := base.TreeItem{ID: "remote"}
	for _, remoteName := range remoteOrder {
		g := byRemote[remoteName]
		sortGitLogBranches(g.refs, isFav)
		folder := base.TreeItem{
			ID:       gitLogRemoteFolderPrefix + remoteName,
			Label:    remoteName,
			Children: make([]base.TreeItem, 0, len(g.refs)),
		}
		for _, ref := range g.refs {
			_, branchName, _ := strings.Cut(ref.Name, "/")
			folder.Children = append(folder.Children, base.TreeItem{
				ID:    ref.FullName,
				Label: branchName,
			})
		}
		root.Children = append(root.Children, folder)
	}
	sortGitLogBranches(ungrouped, isFav)
	for _, ref := range ungrouped {
		root.Children = append(root.Children, base.TreeItem{
			ID:    ref.FullName,
			Label: ref.Name,
		})
	}
	return root
}

func (w *workbench) gitLogBranches(cx *core.Scope, tree *projectTree, visible *core.Signal[bool], clear func()) core.Node {
	tr := locales.For(cx)
	query := core.NewSignal(cx, "")
	searchFocused := core.NewSignal(cx, false)
	refs := core.NewSignalFunc(cx, []workspace.GitRef(nil), slices.Equal)
	submodules := core.NewSignalFunc(cx, []workspace.GitSubmodule(nil), slices.Equal)
	cx.Effect(func() {
		tree.git.refresh.Get()
		if !visible.Get() {
			return
		}
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		go func() {
			rows, err := tree.root.GitRefs(ctx)
			subs, _ := tree.root.GitSubmodules(ctx)
			cx.Post(func() {
				if ctx.Err() == nil && projectTreeAlive(tree) {
					if err == nil {
						refs.Set(rows)
					}
					submodules.Set(subs)
				}
			})
		}()
	})
	refByID := core.NewMemoFunc(cx, func() map[string]workspace.GitRef {
		m := make(map[string]workspace.GitRef)
		for _, r := range refs.Get() {
			m[r.FullName] = r
		}
		return m
	}, nil)
	isFav := func(ref workspace.GitRef) bool {
		return w.isFavoriteGitRef(tree.root.Path, ref)
	}
	localGroup := func() base.TreeItem {
		item := base.TreeItem{ID: "local", Label: tr.GitLogLocal()}
		filter := strings.ToLower(strings.TrimSpace(query.Get()))
		var matched []workspace.GitRef
		for _, ref := range refs.Get() {
			if ref.Kind == workspace.GitLocalBranch && strings.Contains(strings.ToLower(ref.Name), filter) {
				matched = append(matched, ref)
			}
		}
		sortGitLogBranches(matched, isFav)
		for _, ref := range matched {
			item.Children = append(item.Children, base.TreeItem{ID: ref.FullName, Label: ref.Name})
		}
		return item
	}
	remoteGroup := func() base.TreeItem {
		filter := strings.ToLower(strings.TrimSpace(query.Get()))
		item := buildGitLogRemoteTreeItems(refs.Get(), filter, isFav)
		item.Label = tr.GitLogRemote()
		return item
	}
	tagsGroup := func() base.TreeItem {
		item := base.TreeItem{ID: "tags", Label: tr.GitTags()}
		filter := strings.ToLower(strings.TrimSpace(query.Get()))
		var matched []workspace.GitRef
		for _, ref := range refs.Get() {
			if ref.Kind == workspace.GitTag && strings.Contains(strings.ToLower(ref.Name), filter) {
				matched = append(matched, ref)
			}
		}
		slices.SortFunc(matched, func(a, b workspace.GitRef) int {
			return compareNaturalDesc(a.Name, b.Name)
		})
		for _, ref := range matched {
			item.Children = append(item.Children, base.TreeItem{ID: ref.FullName, Label: ref.Name})
		}
		return item
	}
	submodulesGroup := func() base.TreeItem {
		item := base.TreeItem{ID: "submodules", Label: tr.GitSubmodules()}
		filter := strings.ToLower(strings.TrimSpace(query.Get()))
		for _, sub := range submodules.Get() {
			label := sub.Path
			if sub.Status != "" {
				label = "[" + sub.Status + "] " + label
			}
			if sub.Commit != "" && len(sub.Commit) >= 7 {
				label += " (" + sub.Commit[:7] + ")"
			}
			if filter == "" || strings.Contains(strings.ToLower(sub.Path+" "+sub.Name+" "+sub.URL), filter) {
				item.Children = append(item.Children, base.TreeItem{ID: gitSubmoduleRowPrefix + sub.Path, Label: label})
			}
		}
		return item
	}
	treeItems := core.NewMemoFunc(cx, func() []base.TreeItem {
		var items []base.TreeItem
		if strings.Contains(strings.ToLower(tr.GitLogCurrentHead()), strings.ToLower(query.Get())) {
			items = append(items, base.TreeItem{ID: "HEAD", Label: tr.GitLogCurrentHead()})
		}
		for _, item := range []base.TreeItem{
			localGroup(),
			remoteGroup(),
			tagsGroup(),
			submodulesGroup(),
		} {
			if len(item.Children) > 0 {
				items = append(items, item)
			}
		}
		return items
	}, nil)
	expanded := core.NewSignalFunc(cx, []string{"local", "remote", "tags", "submodules"}, slices.Equal)
	seenRemotes := make(map[string]bool)
	cx.Effect(func() {
		var newlyDiscovered []string
		for _, ref := range refs.Get() {
			if ref.Kind != workspace.GitRemoteBranch {
				continue
			}
			if remoteName, _, ok := strings.Cut(ref.Name, "/"); ok && remoteName != "" {
				folderID := gitLogRemoteFolderPrefix + remoteName
				if !seenRemotes[folderID] {
					seenRemotes[folderID] = true
					newlyDiscovered = append(newlyDiscovered, folderID)
				}
			}
		}
		if len(newlyDiscovered) > 0 {
			expanded.Update(func(cur []string) []string {
				next := slices.Clone(cur)
				for _, id := range newlyDiscovered {
					if !slices.Contains(next, id) {
						next = append(next, id)
					}
				}
				return next
			})
		}
	})
	pick := func(id string) {
		if id == "HEAD" {
			w.selectGitLogBranch(tree, gitLogBranch{ref: id, label: id}, clear)
			return
		}
		if strings.HasPrefix(id, gitSubmoduleRowPrefix) || strings.HasPrefix(id, gitLogRemoteFolderPrefix) {
			return
		}
		if ref, ok := refByID.Get()[id]; ok {
			w.selectGitLogBranch(tree, gitLogBranch{ref: id, label: ref.Name}, clear)
		}
	}
	selectedBranchRef := func() (workspace.GitRef, bool) {
		id := tree.git.logBranch.Get().ref
		ref, ok := refByID.Get()[id]
		return ref, ok
	}
	add := iconButton(cx, "git-log.new-branch", tr.NewGitBranch, icons.Plus, 20, func() { w.runAction(gitNewBranchID) })
	add.Disabled = func() bool { return w.gitWriteReason(tr) != "" }
	fetchBtn := iconButton(cx, "git-log.fetch-branches", tr.GitFetch, icons.GitPull, 20, func() { w.runAction(gitFetchID) })
	fetchBtn.Disabled = func() bool { return w.gitWriteReason(tr) != "" }
	deleteBtn := iconButton(cx, "git-log.delete-branch", tr.DeleteGitBranch, icons.Delete, 20, func() {
		if ref, ok := selectedBranchRef(); ok && ((ref.Kind == workspace.GitLocalBranch && !ref.Current) || ref.Kind == workspace.GitTag) {
			w.deleteGitRefFromLog(tree, ref)
		}
	})
	deleteBtn.Disabled = func() bool {
		if w.gitWriteReason(tr) != "" {
			return true
		}
		ref, ok := selectedBranchRef()
		return !ok || !((ref.Kind == workspace.GitLocalBranch && !ref.Current) || ref.Kind == workspace.GitTag)
	}
	locateBtn := iconButton(cx, "git-log.locate-branch", tr.GitLogLocateBranch, icons.Locate, 20, func() {
		if head := tree.git.head.Get(); head != nil && head.Branch != "" {
			w.selectGitLogBranch(tree, gitLogBranch{ref: "refs/heads/" + head.Branch, label: head.Branch}, clear)
			return
		}
		w.selectGitLogBranch(tree, gitLogBranch{ref: "HEAD", label: "HEAD"}, clear)
	})
	favBtn := base.Button{
		TestID:    "git-log.favorite-branch",
		LabelFunc: tr.GitLogToggleFavoriteBranch,
		Tooltip:   core.Text{ContentFunc: tr.GitLogToggleFavoriteBranch},
		Disabled: func() bool {
			ref, ok := selectedBranchRef()
			return !ok || (ref.Kind != workspace.GitLocalBranch && ref.Kind != workspace.GitRemoteBranch)
		},
		Style:     center.Merge(core.Style{Width: core.Pt(20), Height: core.Pt(20), CornerRadius: 4, FlexShrink: core.NoShrink}),
		StyleFunc: func() core.Style { return hoverStyle(cx) },
		OnPress: func(core.PressEvent) {
			if ref, ok := selectedBranchRef(); ok && (ref.Kind == workspace.GitLocalBranch || ref.Kind == workspace.GitRemoteBranch) {
				w.toggleFavoriteGitRef(tree.root.Path, ref, nil)
			}
		},
		Children: []core.Node{
			icons.ViewOf(func() icons.Name {
				if ref, ok := selectedBranchRef(); ok && isFav(ref) {
					return icons.Favorite
				}
				return icons.NotFavorite
			}, 14, func() core.Color {
				if ref, ok := selectedBranchRef(); ok && isFav(ref) {
					var none core.Color
					return none
				}
				return role(cx, "textMuted")()
			}),
		},
	}
	expandAll := iconButton(cx, "git-log.expand-branches", tr.GitLogExpandBranches, icons.ExpandAll, 20, func() {
		expanded.Set(collectTreeFolderIDs(treeItems.Get()))
	})
	collapseAll := iconButton(cx, "git-log.collapse-branches", tr.GitLogCollapseBranches, icons.CollapseAll, 20, func() {
		expanded.Set(nil)
	})
	colors := ui.ColorsOf(cx)
	branchSearchBox := core.View{
		Style: row.Merge(core.Style{
			Gap: 4, Height: core.Pt(25), Padding: core.Symmetric(0, 6), CornerRadius: 4, BorderWidth: 1, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0),
		}),
		StyleFunc: func() core.Style {
			border := colors.FieldBorder()
			if searchFocused.Get() {
				border = colors.Accent()
			}
			return core.Style{Background: colors.Field(), BorderColor: border}
		},
		Children: []core.Node{
			icons.View(icons.Search, 13, role(cx, "textMuted")),
			base.Input{
				Ref: &tree.git.branchSearchRef, TestID: "git-log.branch-search",
				LabelFunc: tr.GitLogBranchSearch, PlaceholderFunc: tr.GitLogBranchSearch,
				Value: query.Get, OnChange: query.Set, NoAutoCorrect: true,
				OnFocus: func() { searchFocused.Set(true) },
				OnBlur:  func() { searchFocused.Set(false) },
				Style: fill.Merge(core.Style{
					Height: core.Pt(23), MinWidth: core.Pt(40), Padding: core.Edges{},
					FontSize: bodySize, BorderWidth: 0, Background: core.Transparent,
				}),
				StyleFunc: func() core.Style {
					return core.Style{
						Color: colors.Text(), PlaceholderColor: colors.Faint(),
						SelectionColor: cx.Palette().Selection, CaretColor: colors.Accent(),
					}
				},
			},
		},
	}
	return core.View{Style: row.Merge(fill), Children: []core.Node{
		core.View{Style: core.Style{Width: core.Pt(26), Gap: 2, Padding: core.Edges{Top: 6, Left: 2, Right: 2}, AlignItems: core.AlignCenter, AlignSelf: core.AlignStretch, FlexShrink: core.NoShrink},
			Children: []core.Node{
				iconButton(cx, "git-log.hide-branches", tr.GitLogHideBranches, icons.Left, 20, func() {
					visible.Set(false)
					cx.Post(tree.git.logListRef.Focus)
				}),
				add,
				fetchBtn,
				deleteBtn,
				locateBtn,
				favBtn,
				iconButton(cx, "git-log.refresh-branches", tr.RefreshGit, icons.Refresh, 20, func() { w.refreshGit(tree) }),
				expandAll,
				collapseAll,
			}},
		core.View{Style: fill.Merge(core.Style{AlignSelf: core.AlignStretch, MinWidth: core.Pt(0)}), Children: []core.Node{
			core.View{
				TestID: "git-log.branch-search-bar",
				Style:  row.Merge(core.Style{Height: core.Pt(32), Padding: core.Edges{Left: 2, Right: 8}, AlignItems: core.AlignCenter, FlexShrink: core.NoShrink}),
				Children: []core.Node{
					branchSearchBox,
				},
			},
			core.View{Style: core.Style{Height: core.Pt(1), FlexShrink: core.NoShrink}, StyleFunc: ui.Filled(role(cx, "line"))},
			base.Tree{TestID: "git-log.branches", Label: tr.GitLogBranches(), Style: fill.Merge(core.Style{Padding: core.Edges{Top: 3, Left: 2, Right: 2}}), EstimatedSize: gitLogRowHeight,
				Expanded: expanded.Get, OnExpandedChange: expanded.Set,
				Selected: func() *string { ref := tree.git.logBranch.Get().ref; return &ref }, OnSelectedChange: pick, OnAction: pick,
				Items: treeItems.Get,
				ItemStyleFunc: func() core.Style {
					p := cx.Palette()
					return core.Style{Height: core.Pt(gitLogRowHeight), CornerRadius: 4,
						Hover: &core.Style{Background: p.SurfaceHover}, AriaSelected: &core.Style{Background: p.Colors["inactiveRow"]}}
				},
				Row: func(cx *core.Scope, rowInfo base.TreeRow) core.Node {
					lookupRef := func() (workspace.GitRef, bool) {
						entry := rowInfo.Entry()
						ref, ok := refByID.Get()[entry.ID]
						return ref, ok
					}
					disclosure := base.Button{
						LabelFunc: tr.ToggleFolder,
						Style:     core.Style{Width: core.Pt(14), Height: core.Pt(14), AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, CornerRadius: 3, FlexShrink: core.NoShrink},
						StyleFunc: func() core.Style {
							entry := rowInfo.Entry()
							if entry.ID == "HEAD" || strings.HasPrefix(entry.ID, gitSubmoduleRowPrefix) || !entry.Folder {
								return core.Style{Display: core.DisplayNone}
							}
							return hoverStyle(cx)
						},
						OnPress: func(core.PressEvent) { rowInfo.Toggle() },
						Children: []core.Node{
							icons.ViewOf(func() icons.Name {
								if rowInfo.Expanded() {
									return icons.ChevronDown
								}
								return icons.ChevronRight
							}, 11, role(cx, "textMuted")),
						},
					}
					return core.View{
						Style: row.Merge(core.Style{Gap: 5}),
						StyleFunc: func() core.Style {
							return core.Style{Padding: core.Edges{Left: 4 + 14*core.Points(rowInfo.Entry().Depth), Right: 10}}
						},
						OnContextMenu: func(event core.ContextMenuEvent) {
							entry := rowInfo.Entry()
							if entry.ID == "submodules" || strings.HasPrefix(entry.ID, gitSubmoduleRowPrefix) {
								subPath := strings.TrimPrefix(entry.ID, gitSubmoduleRowPrefix)
								if entry.ID == "submodules" {
									subPath = ""
								}
								disabled := w.gitWriteReason(tr) != ""
								showPopupMenu(cx, []desktop.MenuItem{
									{Label: tr.GitSubmoduleUpdateInit(), Disabled: disabled, OnSelect: func() { w.runGitSubmoduleUpdate(tree, subPath) }},
									{Label: tr.GitSubmoduleSync(), Disabled: disabled, OnSelect: func() { w.runGitSubmoduleSync(tree, subPath) }},
									{Label: tr.RefreshGit(), OnSelect: func() { w.refreshGit(tree) }},
								}, event.PagePosition, nil)
								return
							}
							if ref, isRef := lookupRef(); isRef {
								showPopupMenu(cx, w.gitLogBranchContextMenu(cx, tree, ref, clear), event.PagePosition, nil)
							}
						},
						Children: []core.Node{
							disclosure,
							icons.ViewOf(func() icons.Name {
								entry := rowInfo.Entry()
								switch {
								case entry.ID == "HEAD":
									return icons.Commit
								case strings.HasPrefix(entry.ID, gitSubmoduleRowPrefix):
									return icons.RepositoryFolder
								case entry.Folder:
									return icons.Folder
								}
								if ref, isRef := lookupRef(); isRef {
									switch {
									case ref.Current:
										return icons.CurrentBranch
									case ref.Kind == workspace.GitTag:
										return icons.Tag
									case isFav(ref):
										return icons.Favorite
									}
								}
								return icons.Branch
							}, 13, func() core.Color {
								entry := rowInfo.Entry()
								if entry.ID != "HEAD" && !strings.HasPrefix(entry.ID, gitSubmoduleRowPrefix) && !entry.Folder {
									if ref, isRef := lookupRef(); isRef {
										switch {
										case ref.Current, isFav(ref):
											var none core.Color
											return none
										case ref.Kind == workspace.GitTag:
											return role(cx, "warning")()
										default:
											return role(cx, "textMuted")()
										}
									}
								}
								return role(cx, "textMuted")()
							}),
							core.Text{
								ContentFunc: func() string { return rowInfo.Entry().Label },
								MaxLines:    1,
								Style:       core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), FontSize: bodySize + 0.5, TextOverflow: core.EllipsizeTail},
							},
							core.Text{
								ContentFunc: func() string {
									if ref, isRef := lookupRef(); isRef && ref.Current {
										return tr.GitLogCurrentBranchTag()
									}
									return ""
								},
								MaxLines: 1,
								Style:    core.Style{FontSize: 12.5, FlexShrink: core.NoShrink},
								StyleFunc: func() core.Style {
									if ref, isRef := lookupRef(); isRef && ref.Current {
										return core.Style{Color: role(cx, "textMuted")()}
									}
									return core.Style{Display: core.DisplayNone}
								},
							},
							core.View{
								TestID: "git-log.branch-behind",
								Style:  row.Merge(core.Style{Gap: 1, FlexShrink: core.NoShrink}),
								StyleFunc: func() core.Style {
									if ref, isRef := lookupRef(); isRef && ref.Kind == workspace.GitLocalBranch && ref.Behind > 0 {
										return core.Style{}
									}
									return core.Style{Display: core.DisplayNone}
								},
								Children: []core.Node{
									icons.View(icons.GitIncoming, 12, nil),
									core.Text{
										ContentFunc: func() string {
											if ref, isRef := lookupRef(); isRef && ref.Kind == workspace.GitLocalBranch && ref.Behind > 0 {
												return formatGitCommitCount(ref.Behind)
											}
											return ""
										},
										MaxLines:  1,
										Style:     core.Style{FontSize: bodySize, FontFamily: codeFont, FlexShrink: core.NoShrink},
										StyleFunc: ui.Colored(role(cx, "link")),
									},
								},
							},
							core.View{
								TestID: "git-log.branch-ahead",
								Style:  row.Merge(core.Style{Gap: 1, FlexShrink: core.NoShrink}),
								StyleFunc: func() core.Style {
									if ref, isRef := lookupRef(); isRef && ref.Kind == workspace.GitLocalBranch && ref.Ahead > 0 {
										return core.Style{}
									}
									return core.Style{Display: core.DisplayNone}
								},
								Children: []core.Node{
									icons.View(icons.GitOutgoing, 12, nil),
									core.Text{
										ContentFunc: func() string {
											if ref, isRef := lookupRef(); isRef && ref.Kind == workspace.GitLocalBranch && ref.Ahead > 0 {
												return formatGitCommitCount(ref.Ahead)
											}
											return ""
										},
										MaxLines:  1,
										Style:     core.Style{FontSize: bodySize, FontFamily: codeFont, FlexShrink: core.NoShrink},
										StyleFunc: ui.Colored(role(cx, "vcsAdded")),
									},
								},
							},
						},
					}
				}},
		}},
	}}
}

func (w *workbench) gitLogFilterBar(cx *core.Scope, tree *projectTree, st *gitLogFilterState) core.Node {
	tr, g := locales.For(cx), tree.git
	colors := ui.ColorsOf(cx)
	refs := core.NewSignalFunc(cx, []workspace.GitRef(nil), slices.Equal)
	cx.Effect(func() {
		g.refresh.Get()
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		go func() {
			list, err := tree.root.GitRefs(ctx)
			cx.Post(func() {
				if ctx.Err() == nil && projectTreeAlive(tree) && err == nil {
					refs.Set(list)
				}
			})
		}()
	})

	resetPageLimit := func() {
		if st.resetLimit != nil {
			st.resetLimit()
			return
		}
		st.limit.Set(gitLogPage)
	}

	inlineToggleBtn := func(testID string, label func() string, icon icons.Name, active func() bool, toggle func()) core.Node {
		b := iconButton(cx, testID, label, icon, 18, toggle)
		b.Selected = active
		b.Style = b.Style.Merge(core.Style{CornerRadius: 3, FlexShrink: core.NoShrink})
		b.StyleFunc = func() core.Style {
			s := hoverStyle(cx)
			if active() {
				s.Background = role(cx, "selection")()
			}
			return s
		}
		return b
	}

	searchBox := core.View{
		TestID: "git-log.search-box",
		Style: row.Merge(core.Style{
			Gap: 2, Height: core.Pt(25), Padding: core.Edges{Left: 6, Right: 2},
			CornerRadius: 4, BorderWidth: 1, FlexShrink: core.NoShrink,
			Width: core.Pt(188),
		}),
		StyleFunc: func() core.Style {
			border := colors.FieldBorder()
			if st.searchFocused.Get() {
				border = colors.Accent()
			}
			return core.Style{Background: colors.Field(), BorderColor: border}
		},
		Children: []core.Node{
			icons.View(icons.Search, 13, role(cx, "textMuted")),
			base.Input{
				Ref: st.searchRef, TestID: "git-log.search", LabelFunc: tr.SearchGitLog, PlaceholderFunc: tr.SearchGitLog,
				NoAutoCorrect: true, Value: st.query.Get,
				Style: fill.Merge(core.Style{
					Height: core.Pt(23), MinWidth: core.Pt(20), Padding: core.Edges{},
					FontSize: bodySize, BorderWidth: 0, Background: core.Transparent,
				}),
				StyleFunc: func() core.Style {
					return core.Style{
						Color: colors.Text(), PlaceholderColor: colors.Faint(),
						SelectionColor: cx.Palette().Selection, CaretColor: colors.Accent(),
					}
				},
				OnFocus: func() { st.searchFocused.Set(true) },
				OnBlur:  func() { st.searchFocused.Set(false) },
				OnChange: func(value string) {
					g.logQueries[st.tab] = value
					cx.Batch(func() { st.query.Set(value); resetPageLimit() })
				},
			},
			inlineToggleBtn("git-log.regex", tr.GitLogRegex, icons.Regex, st.regex.Get, func() {
				cx.Batch(func() { st.regex.Set(!st.regex.Get()); resetPageLimit() })
			}),
			inlineToggleBtn("git-log.match-case", tr.GitLogMatchCase, icons.MatchCase, st.matchCase.Get, func() {
				cx.Batch(func() { st.matchCase.Set(!st.matchCase.Get()); resetPageLimit() })
			}),
		},
	}

	filterPill := func(testID, clearID string, active func() bool, label func() string, maxLabelW core.Points, compactIconWhenInactive bool, items func() []desktop.MenuItem, onClear func()) core.Node {
		btn := base.Button{
			TestID:    testID,
			LabelFunc: label,
			Tooltip:   core.Text{ContentFunc: label},
			Style: row.Merge(core.Style{
				Gap: 2, Height: core.Pt(24), Padding: core.Symmetric(0, 4), CornerRadius: 4, FlexShrink: core.NoShrink,
			}),
			StyleFunc: func() core.Style {
				s := hoverStyle(cx)
				s.Color = role(cx, "strong")()
				if active() {
					s.Background = core.Transparent
					s.Padding = core.Edges{Left: 7, Right: 2}
				} else if compactIconWhenInactive {
					s.Padding = core.Symmetric(0, 3)
				}
				return s
			},
			Children: []core.Node{
				core.Text{
					ContentFunc: label,
					MaxLines:    1,
					Style:       core.Style{FontSize: bodySize, MaxWidth: core.Pt(maxLabelW), TextOverflow: core.EllipsizeTail},
					StyleFunc: func() core.Style {
						if compactIconWhenInactive && !active() {
							return core.Style{Display: core.DisplayNone}
						}
						return core.Style{}
					},
				},
				core.View{
					Style: core.Style{FlexShrink: core.NoShrink},
					StyleFunc: func() core.Style {
						if active() {
							return core.Style{Display: core.DisplayNone}
						}
						return core.Style{}
					},
					Children: []core.Node{
						icons.ViewOf(func() icons.Name {
							if compactIconWhenInactive {
								return icons.ChevronRight
							}
							return icons.ChevronDown
						}, 11, role(cx, "textMuted")),
					},
				},
			},
		}
		pill := popupButton(btn, items)
		return core.View{
			Style: row.Merge(core.Style{Gap: 0, Height: core.Pt(24), CornerRadius: 4, FlexShrink: core.NoShrink}),
			StyleFunc: func() core.Style {
				if active() {
					return core.Style{Background: cx.Palette().Selection, Padding: core.Edges{Right: 3}}
				}
				return core.Style{}
			},
			Children: []core.Node{
				pill,
				core.Show{When: active, Then: func(cx *core.Scope) core.Node {
					clearBtn := iconButton(cx, clearID, tr.GitLogFilterClear, icons.Close, 16, onClear)
					clearBtn.Style = clearBtn.Style.Merge(core.Style{CornerRadius: 3})
					return clearBtn
				}},
			},
		}
	}

	branchFilter := core.Show{
		When: func() bool { return st.tab.kind == gitLogTab },
		Then: func(cx *core.Scope) core.Node {
			return filterPill(
				"git-log.filter-branch", "git-log.clear-branch",
				func() bool { return g.logBranch.Get().ref != "" },
				func() string {
					if b := g.logBranch.Get(); b.ref != "" {
						return tr.GitLogFilterBranchValue(b.label)
					}
					return tr.GitLogFilterBranch()
				},
				180, false,
				func() []desktop.MenuItem {
					cur := g.logBranch.Get().ref
					items := []desktop.MenuItem{
						{Label: tr.GitLogFilterAll(), Checkable: true, Checked: cur == "", OnSelect: func() {
							w.selectGitLogBranch(tree, gitLogBranch{}, st.clear)
						}},
						{Label: tr.GitLogCurrentHead(), Checkable: true, Checked: cur == "HEAD", OnSelect: func() {
							w.selectGitLogBranch(tree, gitLogBranch{ref: "HEAD", label: "HEAD"}, st.clear)
						}},
					}
					allRefs := refs.Get()
					if len(allRefs) > 0 {
						items = append(items, desktop.MenuItem{Separator: true})
						for _, r := range allRefs {
							if r.Kind == workspace.GitTag {
								continue
							}
							ref := r
							items = append(items, desktop.MenuItem{
								Label: ref.Name, Checkable: true, Checked: cur == ref.FullName,
								OnSelect: func() {
									w.selectGitLogBranch(tree, gitLogBranch{ref: ref.FullName, label: ref.Name}, st.clear)
								},
							})
						}
					}
					return items
				},
				func() { w.selectGitLogBranch(tree, gitLogBranch{}, st.clear) },
			)
		},
	}

	userFilterBtn := filterPill(
		"git-log.filter-user", "git-log.clear-user",
		func() bool { return strings.TrimSpace(st.user.Get()) != "" },
		func() string {
			if u := strings.TrimSpace(st.user.Get()); u != "" {
				return tr.GitLogFilterUserValue(u)
			}
			return tr.GitLogFilterUser()
		},
		120, false,
		func() []desktop.MenuItem {
			cur := strings.TrimSpace(st.user.Get())
			items := []desktop.MenuItem{
				{Label: tr.GitLogFilterAll(), Checkable: true, Checked: cur == "", OnSelect: func() {
					cx.Batch(func() { st.user.Set(""); resetPageLimit() })
				}},
			}
			if me := strings.TrimSpace(st.selfName.Get()); me != "" {
				items = append(items, desktop.MenuItem{
					Label: tr.GitLogFilterMe(me), Checkable: true, Checked: cur == me,
					OnSelect: func() { cx.Batch(func() { st.user.Set(me); resetPageLimit() }) },
				})
			}
			if list := st.authors.Get(); len(list) > 0 {
				items = append(items, desktop.MenuItem{Separator: true})
				for _, a := range list[:min(15, len(list))] {
					author := a
					items = append(items, desktop.MenuItem{
						Label: author, Checkable: true, Checked: cur == author,
						OnSelect: func() { cx.Batch(func() { st.user.Set(author); resetPageLimit() }) },
					})
				}
			}
			items = append(items,
				desktop.MenuItem{Separator: true},
				desktop.MenuItem{Label: tr.GitLogFilterSelect(), OnSelect: func() {
					w.openGitLogPrompt(&gitLogPromptState{
						tree:    tree,
						kind:    gitLogPromptFilterUser,
						initial: st.user.Get(),
						onText: func(v string) {
							cx.Batch(func() { st.user.Set(v); resetPageLimit() })
						},
					})
				}},
			)
			return items
		},
		func() { cx.Batch(func() { st.user.Set(""); resetPageLimit() }) },
	)

	dateFilterBtn := filterPill(
		"git-log.filter-date", "git-log.clear-date",
		func() bool { return st.date.Get().active() },
		func() string {
			if df := st.date.Get(); df.active() {
				return tr.GitLogFilterDateValue(df.label(tr))
			}
			return tr.GitLogFilterDate()
		},
		120, false,
		func() []desktop.MenuItem {
			cur := st.date.Get()
			setPreset := func(preset string) {
				cx.Batch(func() { st.date.Set(gitLogDateFilter{preset: preset}); resetPageLimit() })
			}
			return []desktop.MenuItem{
				{Label: tr.GitLogFilterAll(), Checkable: true, Checked: !cur.active(), OnSelect: func() { setPreset("") }},
				{Separator: true},
				{Label: tr.GitLogDateLast24Hours(), Checkable: true, Checked: cur.preset == "24h", OnSelect: func() { setPreset("24h") }},
				{Label: tr.GitLogDateLast7Days(), Checkable: true, Checked: cur.preset == "7d", OnSelect: func() { setPreset("7d") }},
				{Label: tr.GitLogDateLast30Days(), Checkable: true, Checked: cur.preset == "30d", OnSelect: func() { setPreset("30d") }},
				{Label: tr.GitLogDateLastYear(), Checkable: true, Checked: cur.preset == "1y", OnSelect: func() { setPreset("1y") }},
				{Separator: true},
				{Label: tr.GitLogDateCustomRange(), Checkable: true, Checked: cur.preset == "custom", OnSelect: func() {
					w.openGitLogPrompt(&gitLogPromptState{
						tree:     tree,
						kind:     gitLogPromptFilterDate,
						initial:  cur.after,
						initial2: cur.before,
						onDate: func(after, before string) {
							preset := ""
							if after != "" || before != "" {
								preset = "custom"
							}
							cx.Batch(func() {
								st.date.Set(gitLogDateFilter{preset: preset, after: after, before: before})
								resetPageLimit()
							})
						},
					})
				}},
			}
		},
		func() { cx.Batch(func() { st.date.Set(gitLogDateFilter{}); resetPageLimit() }) },
	)

	pathsMenuItems := func() []desktop.MenuItem {
		ps := st.paths.Get()
		items := []desktop.MenuItem{
			{Label: tr.GitLogFilterAll(), Checkable: true, Checked: len(ps) == 0, OnSelect: func() {
				cx.Batch(func() { st.paths.Set(nil); resetPageLimit() })
			}},
			{Separator: true},
			{Label: tr.GitLogFilterSelect(), OnSelect: func() {
				w.openGitLogPrompt(&gitLogPromptState{
					tree:    tree,
					kind:    gitLogPromptFilterPaths,
					initial: strings.Join(ps, "\n"),
					onText: func(raw string) {
						var parsed []string
						for line := range strings.SplitSeq(raw, "\n") {
							if p := strings.TrimSpace(line); p != "" {
								parsed = append(parsed, p)
							}
						}
						cx.Batch(func() { st.paths.Set(parsed); resetPageLimit() })
					},
				})
			}},
		}
		if b := w.active.Get(); b != nil && b.disk != nil {
			activePath := b.path.Get()
			items = append(items, desktop.MenuItem{
				Label: activePath, Checkable: true, Checked: slices.Equal(ps, []string{activePath}),
				OnSelect: func() {
					cx.Batch(func() { st.paths.Set([]string{activePath}); resetPageLimit() })
				},
			})
		}
		return items
	}

	pathsLabel := func() string {
		ps := st.paths.Get()
		if len(ps) == 1 {
			return tr.GitLogFilterPathsValue(ps[0])
		}
		if len(ps) > 1 {
			return tr.GitLogFilterPathsValue(ps[0] + " (+" + strconv.Itoa(len(ps)-1) + ")")
		}
		return tr.GitLogFilterPaths()
	}

	pathsSupported := st.tab.kind != gitFileHistoryTab && st.tab.kind != gitSelectionHistoryTab
	pathsActivePill := core.Show{
		When: func() bool { return pathsSupported && len(st.paths.Get()) > 0 },
		Then: func(cx *core.Scope) core.Node {
			return filterPill(
				"git-log.filter-paths", "git-log.clear-paths",
				func() bool { return len(st.paths.Get()) > 0 },
				pathsLabel,
				120, false,
				pathsMenuItems,
				func() { cx.Batch(func() { st.paths.Set(nil); resetPageLimit() }) },
			)
		},
	}
	pathsOverflowBtn := core.Show{
		When: func() bool { return pathsSupported && len(st.paths.Get()) == 0 },
		Then: func(cx *core.Scope) core.Node {
			return filterPill(
				"git-log.filter-paths", "git-log.clear-paths",
				func() bool { return false },
				pathsLabel,
				120, true,
				pathsMenuItems,
				func() { cx.Batch(func() { st.paths.Set(nil); resetPageLimit() }) },
			)
		},
	}

	updateOpt := func(fn func(*gitLogViewOptions)) {
		w.storeSetting(g.logOptions.Update(func(p gitLogViewOptions) gitLogViewOptions {
			fn(&p)
			return p
		}))
	}

	updateGraphOpt := func(fn func(*gitLogViewOptions)) {
		cx.Batch(func() {
			updateOpt(fn)
			resetPageLimit()
		})
	}

	graphOptionsBtn := popupButton(iconButton(cx, "git-log.graph-options", tr.GitLogGraphOptions, icons.SortAlphabetically, 20, nil), func() []desktop.MenuItem {
		opts := g.logOptions.Get()
		return []desktop.MenuItem{
			{Label: tr.GitLogSortByCommitDate(), Checkable: true, Checked: opts.SortOrder == workspace.GitLogSortDate,
				OnSelect: func() { updateGraphOpt(func(p *gitLogViewOptions) { p.SortOrder = workspace.GitLogSortDate }) }},
			{Label: tr.GitLogSortTopologically(), Checkable: true, Checked: opts.SortOrder == workspace.GitLogSortTopo,
				OnSelect: func() { updateGraphOpt(func(p *gitLogViewOptions) { p.SortOrder = workspace.GitLogSortTopo }) }},
			{Label: tr.GitLogSortByAuthorDate(), Checkable: true, Checked: opts.SortOrder == workspace.GitLogSortAuthorDate,
				OnSelect: func() { updateGraphOpt(func(p *gitLogViewOptions) { p.SortOrder = workspace.GitLogSortAuthorDate }) }},
			{Separator: true},
			{Label: tr.GitLogFirstParent(), Checkable: true, Checked: opts.FirstParent,
				OnSelect: func() { updateGraphOpt(func(p *gitLogViewOptions) { p.FirstParent = !p.FirstParent }) }},
			{Label: tr.GitLogNoMerges(), Checkable: true, Checked: opts.NoMerges,
				OnSelect: func() { updateGraphOpt(func(p *gitLogViewOptions) { p.NoMerges = !p.NoMerges }) }},
			{Separator: true},
			{Label: tr.GitLogCompactRefs(), Checkable: true, Checked: opts.CompactRefs,
				OnSelect: func() { updateOpt(func(p *gitLogViewOptions) { p.CompactRefs = !p.CompactRefs }) }},
		}
	})

	sortOrderBtn := popupButton(iconButton(cx, "git-log.sort-order", tr.GitLogSortOrderMenu, icons.History, 20, nil), func() []desktop.MenuItem {
		opts := g.logOptions.Get()
		return []desktop.MenuItem{
			{Label: tr.GitLogSortByCommitDate(), Checkable: true, Checked: opts.SortOrder == workspace.GitLogSortDate,
				OnSelect: func() { updateGraphOpt(func(p *gitLogViewOptions) { p.SortOrder = workspace.GitLogSortDate }) }},
			{Label: tr.GitLogSortTopologically(), Checkable: true, Checked: opts.SortOrder == workspace.GitLogSortTopo,
				OnSelect: func() { updateGraphOpt(func(p *gitLogViewOptions) { p.SortOrder = workspace.GitLogSortTopo }) }},
			{Label: tr.GitLogSortByAuthorDate(), Checkable: true, Checked: opts.SortOrder == workspace.GitLogSortAuthorDate,
				OnSelect: func() { updateGraphOpt(func(p *gitLogViewOptions) { p.SortOrder = workspace.GitLogSortAuthorDate }) }},
		}
	})

	newLogTabBtn := iconButton(cx, "git-log.new-tab", tr.GitLogNewTab, icons.Plus, 20, func() {
		branch := g.logBranch.Get()
		target, label := branch.ref, branch.label
		if target == "" {
			if head := g.head.Get(); head != nil && head.Branch != "" {
				target, label = "refs/heads/"+head.Branch, head.Branch
			} else {
				target, label = "HEAD", "HEAD"
			}
		}
		w.showGitTab(tree, gitTab{kind: gitBranchHistoryTab, target: target, label: label})
	})

	viewOptionsBtn := popupButton(iconButton(cx, "git-log.view-options", tr.GitLogViewOptions, icons.Eye, 20, nil), func() []desktop.MenuItem {
		opts := g.logOptions.Get()
		return []desktop.MenuItem{
			{Label: tr.GitLogShowColumnHeaders(), Checkable: true, Checked: !opts.HideColumnHeaders,
				OnSelect: func() { updateOpt(func(p *gitLogViewOptions) { p.HideColumnHeaders = !p.HideColumnHeaders }) }},
			{Label: tr.GitLogShowColumnAuthor(), Checkable: true, Checked: !opts.HideAuthor,
				OnSelect: func() { updateOpt(func(p *gitLogViewOptions) { p.HideAuthor = !p.HideAuthor }) }},
			{Label: tr.GitLogShowColumnDate(), Checkable: true, Checked: !opts.HideDate,
				OnSelect: func() { updateOpt(func(p *gitLogViewOptions) { p.HideDate = !p.HideDate }) }},
			{Label: tr.GitLogShowColumnHash(), Checkable: true, Checked: !opts.HideHash,
				OnSelect: func() { updateOpt(func(p *gitLogViewOptions) { p.HideHash = !p.HideHash }) }},
			{Separator: true},
			{Label: tr.GitLogRefsOnLeft(), Checkable: true, Checked: opts.RefsOnLeft,
				OnSelect: func() { updateOpt(func(p *gitLogViewOptions) { p.RefsOnLeft = !p.RefsOnLeft }) }},
			{Label: tr.GitLogShowTagNames(), Checkable: true, Checked: !opts.HideTagNames,
				OnSelect: func() { updateOpt(func(p *gitLogViewOptions) { p.HideTagNames = !p.HideTagNames }) }},
			{Label: tr.GitLogCompactRefs(), Checkable: true, Checked: opts.CompactRefs,
				OnSelect: func() { updateOpt(func(p *gitLogViewOptions) { p.CompactRefs = !p.CompactRefs }) }},
			{Separator: true},
			{Label: tr.GitLogShowDetails(), Checkable: true, Checked: !opts.HideDetails,
				OnSelect: func() { updateOpt(func(p *gitLogViewOptions) { p.HideDetails = !p.HideDetails }) }},
			{Label: tr.GitLogShowDiffPreview(), Checkable: true, Checked: !opts.HideDiffPreview,
				OnSelect: func() { updateOpt(func(p *gitLogViewOptions) { p.HideDiffPreview = !p.HideDiffPreview }) }},
			{Label: tr.GitLogCompactMiddlePackages(), Checkable: true, Checked: !opts.DisableCompactFolders,
				OnSelect: func() { updateOpt(func(p *gitLogViewOptions) { p.DisableCompactFolders = !p.DisableCompactFolders }) }},
			{Label: tr.GitLogMergeFirstParentDiff(), Checkable: true, Checked: opts.MergeFirstParentDiff,
				OnSelect: func() { updateOpt(func(p *gitLogViewOptions) { p.MergeFirstParentDiff = !p.MergeFirstParentDiff }) }},
			{Separator: true},
			{Label: tr.GitLogHighlightMyCommits(), Checkable: true, Checked: opts.HighlightMyCommits,
				OnSelect: func() { updateOpt(func(p *gitLogViewOptions) { p.HighlightMyCommits = !p.HighlightMyCommits }) }},
			{Label: tr.GitLogHighlightMergeCommits(), Checkable: true, Checked: opts.HighlightMergeCommits,
				OnSelect: func() { updateOpt(func(p *gitLogViewOptions) { p.HighlightMergeCommits = !p.HighlightMergeCommits }) }},
		}
	})

	bookmarksBtn := popupButton(iconButton(cx, "git-log.bookmarks", tr.GitLogBookmarkedCommits, icons.Bookmark, 20, nil), func() []desktop.MenuItem {
		marks := g.logBookmarks.Get()
		if len(marks) == 0 {
			return []desktop.MenuItem{{Label: tr.NoGitCommits(), Disabled: true}}
		}
		items := make([]desktop.MenuItem, 0, len(marks))
		for _, h := range marks {
			hash := h
			short := hash[:min(7, len(hash))]
			items = append(items, desktop.MenuItem{
				Label:    short,
				OnSelect: func() { st.selectCommit(hash) },
			})
		}
		return items
	})

	cherryPickBtn := iconButton(cx, "git-log.cherry-pick", tr.GitCherryPickCommit, icons.CherryPick, 20, func() {
		w.applyGitLogCommits(tree, st.selected(), workspace.GitCherryPick)
	})
	cherryPickBtn.Disabled = func() bool { return !w.canApplyGitLogCommits(tree, st.selected()) }

	leftFilters := core.Scroll{
		TestID:        "git-log.filter-scroll",
		Horizontal:    true,
		HideIndicator: true,
		Style:         fill.Merge(core.Style{Height: core.Pt(32), MinWidth: core.Pt(0)}),
		Children: []core.Node{
			core.View{
				Style: row.Merge(core.Style{Gap: 4, Height: core.Pt(32), AlignItems: core.AlignCenter}),
				Children: []core.Node{
					core.Show{When: func() bool { return st.tab.kind == gitLogTab && !st.branchVisible.Get() }, Then: func(cx *core.Scope) core.Node {
						return iconButton(cx, "git-log.show-branches", tr.GitLogBranches, icons.Branch, 20, func() { st.branchVisible.Set(true) })
					}},
					searchBox,
					branchFilter,
					userFilterBtn,
					dateFilterBtn,
					pathsActivePill,
				},
			},
		},
	}
	rightActions := core.View{
		TestID: "git-log.toolbar-actions",
		Style:  row.Merge(core.Style{Gap: 2, FlexShrink: core.NoShrink, AlignItems: core.AlignCenter}),
		Children: []core.Node{
			pathsOverflowBtn,
			bookmarksBtn,
			newLogTabBtn,
			sortOrderBtn,
			iconButton(cx, "git-log.refresh", tr.RefreshGit, icons.Refresh, 20, func() { w.refreshGit(tree) }),
			cherryPickBtn,
			graphOptionsBtn,
			viewOptionsBtn,
			iconButton(cx, "git-log.go-to-ref", tr.GitLogGoToRef, icons.Search, 20, st.goToRef),
		},
	}
	return core.View{
		TestID:   "git-log.filter-bar",
		Style:    row.Merge(core.Style{Gap: 4, Height: core.Pt(32), Padding: core.Symmetric(0, 6), FlexShrink: core.NoShrink}),
		Children: []core.Node{leftFilters, rightActions},
	}
}
