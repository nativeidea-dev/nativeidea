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

func (w *workbench) gitLogBranches(cx *core.Scope, tree *projectTree, visible *core.Signal[bool], clear func()) core.Node {
	tr := locales.For(cx)
	query := core.NewSignal(cx, "")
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
				if ctx.Err() == nil && w.project.Get() == tree {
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
	group := func(id string, label func() string, kind workspace.GitRefKind) base.TreeItem {
		item := base.TreeItem{ID: id, Label: label()}
		filter := strings.ToLower(strings.TrimSpace(query.Get()))
		for _, ref := range refs.Get() {
			if ref.Kind == kind && strings.Contains(strings.ToLower(ref.Name), filter) {
				item.Children = append(item.Children, base.TreeItem{ID: ref.FullName, Label: ref.Name})
			}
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
	expanded := core.NewSignalFunc(cx, []string{"local", "remote", "tags", "submodules"}, slices.Equal)
	pick := func(id string) {
		if id == "HEAD" {
			w.selectGitLogBranch(tree, gitLogBranch{ref: id, label: id}, clear)
			return
		}
		if strings.HasPrefix(id, gitSubmoduleRowPrefix) {
			return
		}
		if ref, ok := refByID.Get()[id]; ok {
			w.selectGitLogBranch(tree, gitLogBranch{ref: id, label: ref.Name}, clear)
		}
	}
	add := iconButton(cx, "git-log.new-branch", tr.NewGitBranch, icons.Plus, 22, func() { w.runAction(gitNewBranchID) })
	add.Disabled = func() bool { return w.gitWriteReason(tr) != "" }
	expandAll := iconButton(cx, "git-log.expand-branches", tr.GitLogExpandBranches, icons.ExpandAll, 22, func() {
		expanded.Set([]string{"local", "remote", "tags", "submodules"})
	})
	collapseAll := iconButton(cx, "git-log.collapse-branches", tr.GitLogCollapseBranches, icons.CollapseAll, 22, func() {
		expanded.Set(nil)
	})
	return core.View{Style: row.Merge(fill), Children: []core.Node{
		core.View{Style: core.Style{Width: core.Pt(24), Padding: core.Edges{Top: 3}, AlignItems: core.AlignCenter, AlignSelf: core.AlignStretch},
			Children: []core.Node{
				iconButton(cx, "git-log.hide-branches", tr.GitLogHideBranches, icons.Left, 22, func() {
					visible.Set(false)
					cx.Post(tree.git.logRef.Focus)
				}),
				add,
				expandAll,
				collapseAll,
				iconButton(cx, "git-log.refresh-branches", tr.RefreshGit, icons.Refresh, 22, func() { w.refreshGit(tree) }),
			}},
		core.View{Style: core.Style{Width: core.Pt(1), AlignSelf: core.AlignStretch}, StyleFunc: ui.Filled(role(cx, "line"))},
		core.View{Style: fill.Merge(core.Style{Padding: core.Symmetric(2, 6), Gap: 2, AlignSelf: core.AlignStretch}), Children: []core.Node{
			ui.Input{Ref: &tree.git.branchSearchRef, TestID: "git-log.branch-search", LabelFunc: tr.GitLogBranchSearch, PlaceholderFunc: tr.GitLogBranchSearch,
				Value: query.Get, OnChange: query.Set, NoAutoCorrect: true, Style: core.Style{Height: core.Pt(28)}},
			base.Tree{TestID: "git-log.branches", Label: tr.GitLogBranches(), Style: fill, EstimatedSize: w.metrics().row,
				Expanded: expanded.Get, OnExpandedChange: expanded.Set,
				Selected: func() *string { ref := tree.git.logBranch.Get().ref; return &ref }, OnSelectedChange: pick, OnAction: pick,
				Items: func() []base.TreeItem {
					var items []base.TreeItem
					if strings.Contains(strings.ToLower(tr.GitLogCurrentHead()), strings.ToLower(query.Get())) {
						items = append(items, base.TreeItem{ID: "HEAD", Label: tr.GitLogCurrentHead()})
					}
					for _, item := range []base.TreeItem{
						group("local", tr.GitLogLocal, workspace.GitLocalBranch),
						group("remote", tr.GitLogRemote, workspace.GitRemoteBranch),
						group("tags", tr.GitTags, workspace.GitTag),
						submodulesGroup(),
					} {
						if len(item.Children) > 0 {
							items = append(items, item)
						}
					}
					return items
				},
				ItemStyleFunc: func() core.Style {
					p := cx.Palette()
					return core.Style{Height: core.Pt(w.metrics().row), CornerRadius: 4,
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
						Style:     core.Style{Width: core.Pt(16), Height: core.Pt(16), AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, CornerRadius: 3, FlexShrink: core.NoShrink},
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
							}, 12, role(cx, "textMuted")),
						},
					}
					return core.View{
						Style: row.Merge(core.Style{Gap: 5}),
						StyleFunc: func() core.Style {
							return core.Style{Padding: core.Edges{Left: 4 + 16*core.Points(rowInfo.Entry().Depth), Right: 4}}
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
									}
								}
								return icons.Branch
							}, 14, func() core.Color {
								entry := rowInfo.Entry()
								if entry.ID != "HEAD" && !strings.HasPrefix(entry.ID, gitSubmoduleRowPrefix) && !entry.Folder {
									if ref, isRef := lookupRef(); isRef {
										switch {
										case ref.Current:
											var none core.Color
											return none
										case ref.Kind == workspace.GitTag:
											return role(cx, "warning")()
										case ref.Kind == workspace.GitRemoteBranch:
											return role(cx, "info")()
										default:
											return role(cx, "vcsAdded")()
										}
									}
								}
								return role(cx, "textMuted")()
							}),
							core.Text{
								ContentFunc: func() string { return rowInfo.Entry().Label },
								MaxLines:    1,
								Style:       fill.Merge(core.Style{TextOverflow: core.EllipsizeTail}),
								StyleFunc: func() core.Style {
									if ref, isRef := lookupRef(); isRef && ref.Current {
										return core.Style{FontWeight: ui.Semibold}
									}
									return core.Style{}
								},
							},
							core.Text{
								ContentFunc: func() string {
									if ref, isRef := lookupRef(); isRef && ref.Kind == workspace.GitLocalBranch && ref.Behind > 0 {
										return "↓" + formatGitCommitCount(ref.Behind)
									}
									return ""
								},
								MaxLines: 1,
								Style:    core.Style{FontSize: tinySize, FontFamily: codeFont, FlexShrink: core.NoShrink},
								StyleFunc: func() core.Style {
									if ref, isRef := lookupRef(); isRef && ref.Kind == workspace.GitLocalBranch && ref.Behind > 0 {
										return core.Style{Color: role(cx, "accent")()}
									}
									return core.Style{Display: core.DisplayNone}
								},
							},
							core.Text{
								ContentFunc: func() string {
									if ref, isRef := lookupRef(); isRef && ref.Kind == workspace.GitLocalBranch && ref.Ahead > 0 {
										return "↑" + formatGitCommitCount(ref.Ahead)
									}
									return ""
								},
								MaxLines: 1,
								Style:    core.Style{FontSize: tinySize, FontFamily: codeFont, FlexShrink: core.NoShrink},
								StyleFunc: func() core.Style {
									if ref, isRef := lookupRef(); isRef && ref.Kind == workspace.GitLocalBranch && ref.Ahead > 0 {
										return core.Style{Color: role(cx, "vcsAdded")()}
									}
									return core.Style{Display: core.DisplayNone}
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
	refs := core.NewSignalFunc(cx, []workspace.GitRef(nil), slices.Equal)
	cx.Effect(func() {
		g.refresh.Get()
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		go func() {
			list, err := tree.root.GitRefs(ctx)
			cx.Post(func() {
				if ctx.Err() == nil && w.project.Get() == tree && err == nil {
					refs.Set(list)
				}
			})
		}()
	})

	search := ui.Input{
		Ref: st.searchRef, TestID: "git-log.search", LabelFunc: tr.SearchGitLog, PlaceholderFunc: tr.SearchGitLog,
		NoAutoCorrect: true, Value: st.query.Get, Style: core.Style{Height: core.Pt(26), FlexGrow: 1, MinWidth: core.Pt(110), MaxWidth: core.Pt(190)},
		OnFocus: func() { st.searchFocused.Set(true) },
		OnBlur:  func() { st.searchFocused.Set(false) },
		OnChange: func(value string) {
			g.logQueries[st.tab] = value
			cx.Batch(func() { st.query.Set(value); st.limit.Set(gitLogPage) })
		},
	}

	toggleBtn := func(testID string, label func() string, icon icons.Name, active func() bool, toggle func()) core.Node {
		b := iconButton(cx, testID, label, icon, 22, toggle)
		b.Selected = active
		b.StyleFunc = func() core.Style {
			s := hoverStyle(cx)
			if active() {
				s.Background = role(cx, "selection")()
			}
			return s
		}
		return b
	}

	filterPill := func(testID, clearID string, active func() bool, label func() string, items func() []desktop.MenuItem, onClear func()) core.Node {
		btn := base.Button{
			TestID:    testID,
			LabelFunc: label,
			Style: row.Merge(core.Style{
				Gap: 3, Height: core.Pt(24), Padding: core.Symmetric(0, 7), CornerRadius: 4, BorderWidth: 1, FlexShrink: core.NoShrink,
			}),
			StyleFunc: func() core.Style {
				p := cx.Palette()
				s := hoverStyle(cx)
				s.BorderColor = p.Colors["line"]
				s.Color = role(cx, "strong")()
				if active() {
					s.Background = p.Selection
					s.BorderColor = p.Accent.Faded(.45)
				}
				return s
			},
			Children: []core.Node{
				core.Text{ContentFunc: label, MaxLines: 1, Style: core.Style{FontSize: labelSize, MaxWidth: core.Pt(130), TextOverflow: core.EllipsizeTail}},
				icons.View(icons.ChevronDown, 10, role(cx, "textMuted")),
			},
		}
		pill := popupButton(btn, items)
		return core.View{
			Style: row.Merge(core.Style{Gap: 1, FlexShrink: core.NoShrink}),
			Children: []core.Node{
				pill,
				core.Show{When: active, Then: func(cx *core.Scope) core.Node {
					return iconButton(cx, clearID, tr.GitLogFilterClear, icons.Close, 18, onClear)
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
		func() []desktop.MenuItem {
			cur := strings.TrimSpace(st.user.Get())
			items := []desktop.MenuItem{
				{Label: tr.GitLogFilterAll(), Checkable: true, Checked: cur == "", OnSelect: func() {
					cx.Batch(func() { st.user.Set(""); st.limit.Set(gitLogPage) })
				}},
			}
			if me := strings.TrimSpace(st.selfName.Get()); me != "" {
				items = append(items, desktop.MenuItem{
					Label: tr.GitLogFilterMe(me), Checkable: true, Checked: cur == me,
					OnSelect: func() { cx.Batch(func() { st.user.Set(me); st.limit.Set(gitLogPage) }) },
				})
			}
			if list := st.authors.Get(); len(list) > 0 {
				items = append(items, desktop.MenuItem{Separator: true})
				for _, a := range list[:min(15, len(list))] {
					author := a
					items = append(items, desktop.MenuItem{
						Label: author, Checkable: true, Checked: cur == author,
						OnSelect: func() { cx.Batch(func() { st.user.Set(author); st.limit.Set(gitLogPage) }) },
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
							cx.Batch(func() { st.user.Set(v); st.limit.Set(gitLogPage) })
						},
					})
				}},
			)
			return items
		},
		func() { cx.Batch(func() { st.user.Set(""); st.limit.Set(gitLogPage) }) },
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
		func() []desktop.MenuItem {
			cur := st.date.Get()
			setPreset := func(preset string) {
				cx.Batch(func() { st.date.Set(gitLogDateFilter{preset: preset}); st.limit.Set(gitLogPage) })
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
								st.limit.Set(gitLogPage)
							})
						},
					})
				}},
			}
		},
		func() { cx.Batch(func() { st.date.Set(gitLogDateFilter{}); st.limit.Set(gitLogPage) }) },
	)

	pathsFilterBtn := core.Show{
		When: func() bool { return st.tab.kind != gitFileHistoryTab && st.tab.kind != gitSelectionHistoryTab },
		Then: func(cx *core.Scope) core.Node {
			return filterPill(
				"git-log.filter-paths", "git-log.clear-paths",
				func() bool { return len(st.paths.Get()) > 0 },
				func() string {
					ps := st.paths.Get()
					if len(ps) == 1 {
						return tr.GitLogFilterPathsValue(ps[0])
					}
					if len(ps) > 1 {
						return tr.GitLogFilterPathsValue(ps[0] + " (+" + strconv.Itoa(len(ps)-1) + ")")
					}
					return tr.GitLogFilterPaths()
				},
				func() []desktop.MenuItem {
					ps := st.paths.Get()
					items := []desktop.MenuItem{
						{Label: tr.GitLogFilterAll(), Checkable: true, Checked: len(ps) == 0, OnSelect: func() {
							cx.Batch(func() { st.paths.Set(nil); st.limit.Set(gitLogPage) })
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
									cx.Batch(func() { st.paths.Set(parsed); st.limit.Set(gitLogPage) })
								},
							})
						}},
					}
					if b := w.active.Get(); b != nil && b.disk != nil {
						activePath := b.path.Get()
						items = append(items, desktop.MenuItem{
							Label: activePath, Checkable: true, Checked: slices.Equal(ps, []string{activePath}),
							OnSelect: func() {
								cx.Batch(func() { st.paths.Set([]string{activePath}); st.limit.Set(gitLogPage) })
							},
						})
					}
					return items
				},
				func() { cx.Batch(func() { st.paths.Set(nil); st.limit.Set(gitLogPage) }) },
			)
		},
	}

	updateOpt := func(fn func(*gitLogViewOptions)) {
		w.storeSetting(g.logOptions.Update(func(p gitLogViewOptions) gitLogViewOptions {
			fn(&p)
			return p
		}))
	}

	graphOptionsBtn := popupButton(iconButton(cx, "git-log.graph-options", tr.GitLogGraphOptions, icons.Sliders, 22, nil), func() []desktop.MenuItem {
		opts := g.logOptions.Get()
		return []desktop.MenuItem{
			{Label: tr.GitLogSortByCommitDate(), Checkable: true, Checked: opts.SortOrder == workspace.GitLogSortDate,
				OnSelect: func() { updateOpt(func(p *gitLogViewOptions) { p.SortOrder = workspace.GitLogSortDate }) }},
			{Label: tr.GitLogSortTopologically(), Checkable: true, Checked: opts.SortOrder == workspace.GitLogSortTopo,
				OnSelect: func() { updateOpt(func(p *gitLogViewOptions) { p.SortOrder = workspace.GitLogSortTopo }) }},
			{Label: tr.GitLogSortByAuthorDate(), Checkable: true, Checked: opts.SortOrder == workspace.GitLogSortAuthorDate,
				OnSelect: func() { updateOpt(func(p *gitLogViewOptions) { p.SortOrder = workspace.GitLogSortAuthorDate }) }},
			{Separator: true},
			{Label: tr.GitLogFirstParent(), Checkable: true, Checked: opts.FirstParent,
				OnSelect: func() { updateOpt(func(p *gitLogViewOptions) { p.FirstParent = !p.FirstParent }) }},
			{Label: tr.GitLogNoMerges(), Checkable: true, Checked: opts.NoMerges,
				OnSelect: func() { updateOpt(func(p *gitLogViewOptions) { p.NoMerges = !p.NoMerges }) }},
			{Separator: true},
			{Label: tr.GitLogCompactRefs(), Checkable: true, Checked: opts.CompactRefs,
				OnSelect: func() { updateOpt(func(p *gitLogViewOptions) { p.CompactRefs = !p.CompactRefs }) }},
		}
	})

	viewOptionsBtn := popupButton(iconButton(cx, "git-log.view-options", tr.GitLogViewOptions, icons.Eye, 22, nil), func() []desktop.MenuItem {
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
			{Separator: true},
			{Label: tr.GitLogHighlightMyCommits(), Checkable: true, Checked: opts.HighlightMyCommits,
				OnSelect: func() { updateOpt(func(p *gitLogViewOptions) { p.HighlightMyCommits = !p.HighlightMyCommits }) }},
			{Label: tr.GitLogHighlightMergeCommits(), Checkable: true, Checked: opts.HighlightMergeCommits,
				OnSelect: func() { updateOpt(func(p *gitLogViewOptions) { p.HighlightMergeCommits = !p.HighlightMergeCommits }) }},
		}
	})

	bookmarksBtn := popupButton(iconButton(cx, "git-log.bookmarks", tr.GitLogBookmarkedCommits, icons.Bookmark, 22, nil), func() []desktop.MenuItem {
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

	cherryPickBtn := iconButton(cx, "git-log.cherry-pick", tr.GitCherryPickCommit, icons.GitResolve, 22, func() {
		w.applyGitLogCommits(tree, st.selected(), workspace.GitCherryPick)
	})
	cherryPickBtn.Disabled = func() bool { return !w.canApplyGitLogCommits(tree, st.selected()) }

	controls := []core.Node{
		search,
		toggleBtn("git-log.match-case", tr.GitLogMatchCase, icons.MatchCase, st.matchCase.Get, func() {
			cx.Batch(func() { st.matchCase.Set(!st.matchCase.Get()); st.limit.Set(gitLogPage) })
		}),
		toggleBtn("git-log.regex", tr.GitLogRegex, icons.Regex, st.regex.Get, func() {
			cx.Batch(func() { st.regex.Set(!st.regex.Get()); st.limit.Set(gitLogPage) })
		}),
		branchFilter,
		userFilterBtn,
		dateFilterBtn,
		pathsFilterBtn,
		core.Show{When: func() bool { return st.tab.kind == gitLogTab && !st.branchVisible.Get() }, Then: func(cx *core.Scope) core.Node {
			return iconButton(cx, "git-log.show-branches", tr.GitLogBranches, icons.Branch, 22, func() { st.branchVisible.Set(true) })
		}},
		iconButton(cx, "git-log.go-to-ref", tr.GitLogGoToRef, icons.Search, 22, st.goToRef),
		bookmarksBtn,
		cherryPickBtn,
		graphOptionsBtn,
		viewOptionsBtn,
		iconButton(cx, "git-log.refresh", tr.RefreshGit, icons.Refresh, 22, func() { w.refreshGit(tree) }),
	}
	return core.View{
		TestID:   "git-log.filter-bar",
		Style:    row.Merge(core.Style{Gap: 4, MinHeight: core.Pt(30), Wrap: core.Wrap, AlignContent: core.AlignCenter, FlexShrink: core.NoShrink}),
		Children: controls,
	}
}
