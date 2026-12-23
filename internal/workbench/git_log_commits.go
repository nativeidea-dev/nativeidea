package workbench

import (
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base/commitgraph"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) gitLogCommitList(
	cx *core.Scope,
	tree *projectTree,
	commits func() []workspace.GitCommit,
	selection *ui.Selection,
	listRef *core.Ref,
	commitsFocused *core.Signal[bool],
	empty core.Node,
	selfName func() string,
	selectCommit func(string),
	toggleBookmark func(),
) core.Node {
	tr, g := locales.For(cx), tree.git
	history := commitgraph.NewHistory(cx, func() []commitgraph.Commit {
		all := commits()
		graph := make([]commitgraph.Commit, len(all))
		for i, commit := range all {
			graph[i] = commitgraph.Commit{Hash: commit.Hash, Parents: commit.Parents}
		}
		return graph
	}, selection)
	at := func(row int) workspace.GitCommit {
		index, all := history.At(row).Index, commits()
		if index >= 0 && index < len(all) {
			return all[index]
		}
		return workspace.GitCommit{}
	}
	listWidth := core.NewSignal[core.Points](cx, 0)
	colAuthorW := func() core.Points {
		if w := listWidth.Get(); w > 0 && w < 520 {
			return 76
		}
		return 104
	}
	colDateW := func() core.Points {
		if w := listWidth.Get(); w > 0 && w < 520 {
			return 92
		}
		return 118
	}
	const colHashW core.Points = 58
	showAuthor := func() bool {
		lw := listWidth.Get()
		return !g.logOptions.Get().HideAuthor && (lw == 0 || lw >= 460)
	}
	showDate := func() bool {
		lw := listWidth.Get()
		return !g.logOptions.Get().HideDate && (lw == 0 || lw >= 430)
	}
	showHash := func() bool {
		lw := listWidth.Get()
		return !g.logOptions.Get().HideHash && (lw == 0 || lw >= 300)
	}
	showHeaders := func() bool { return !g.logOptions.Get().HideColumnHeaders }

	headerCell := func(label func() string, width func() core.Points, grow bool) core.Node {
		style := core.Style{
			FontSize:     labelSize,
			FontWeight:   ui.Semibold,
			FlexShrink:   core.NoShrink,
			TextOverflow: core.EllipsizeTail,
		}
		if grow {
			style.FlexGrow = 1
			style.FlexShrink = core.Shrink(1)
			style.MinWidth = core.Pt(60)
		}
		return core.Text{
			ContentFunc: label,
			MaxLines:    1,
			Style:       style,
			StyleFunc: func() core.Style {
				s := core.Style{Color: role(cx, "textMuted")()}
				if width != nil {
					s.Width = core.Pt(width())
				}
				return s
			},
		}
	}

	headers := core.Show{
		When: showHeaders,
		Then: func(cx *core.Scope) core.Node {
			return core.View{
				TestID: "git-log.headers",
				Style:  core.Style{FlexShrink: core.NoShrink},
				Children: []core.Node{
					core.View{
						Style: row.Merge(core.Style{Gap: 5, Height: core.Pt(22), Padding: core.Symmetric(0, 8)}),
						Children: []core.Node{
							headerCell(tr.GitLogColumnSubject, nil, true),
							core.Show{When: showAuthor, Then: func(*core.Scope) core.Node { return headerCell(tr.GitLogColumnAuthor, colAuthorW, false) }},
							core.Show{When: showDate, Then: func(*core.Scope) core.Node { return headerCell(tr.GitLogColumnDate, colDateW, false) }},
							core.Show{When: showHash, Then: func(*core.Scope) core.Node {
								return headerCell(tr.GitLogColumnHash, func() core.Points { return colHashW }, false)
							}},
						},
					},
					core.View{Style: core.Style{Height: core.Pt(1)}, StyleFunc: ui.Filled(role(cx, "line"))},
				},
			}
		},
	}

	return core.View{
		Style:      fill,
		OnLayout:   func(b core.Bounds) { listWidth.Set(b.Size.Width) },
		OnFocusIn:  func() { commitsFocused.Set(true) },
		OnFocusOut: func() { commitsFocused.Set(false) },
		OnPressDown: func(core.PressEvent) {
			if listRef != nil {
				cx.Post(listRef.Focus)
			}
		},
		Children: []core.Node{
			headers,
			ui.List{
				Ref: listRef, TestID: "git-log-commits", Label: tr.GitCommits(), Style: fill, Selection: selection,
				OnSelectionChange: func(*ui.Selection) {
					if listRef != nil {
						listRef.Focus()
					}
				},
				Count: history.Len, Empty: empty, EstimatedSize: commitgraph.RowHeight,
				Key: func(i int) any { return history.At(i).Hash }, RowLabel: func(i int) string { return at(i).Subject },
				RowStyle: core.Style{Height: core.Pt(commitgraph.RowHeight), MinHeight: core.Pt(commitgraph.RowHeight), Padding: core.Symmetric(0, 4), Gap: 0},
				Row: func(cx *core.Scope, cell core.ListRow) core.Node {
					item := func() commitgraph.Item { return history.At(cell.Index()) }
					commit := func() workspace.GitCommit { return at(cell.Index()) }
					ctxMenu := func(event core.ContextMenuEvent) {
						selected := commit()
						if selected.Hash == "" {
							return
						}
						if selection.Has(selected.Hash) {
							selection.SetCursor(selected.Hash)
						} else {
							selection.Set(selected.Hash)
						}
						var chosen []workspace.GitCommit
						for _, candidate := range commits() {
							if selection.Has(candidate.Hash) {
								chosen = append(chosen, candidate)
							}
						}
						applyUnavailable := !w.canApplyGitLogCommits(tree, chosen)
						writeDisabled := w.gitWriteReason(tr) != ""
						onBranch := tree.git.head.Get() != nil && tree.git.head.Get().Branch != ""
						dropLabel := tr.GitDropCommit()
						if len(chosen) > 1 {
							dropLabel = tr.GitDropCommits()
						}
						items := []desktop.MenuItem{
							{Label: tr.GitLogCheckoutRevision(selected.Short), Disabled: len(chosen) != 1 || writeDisabled,
								OnSelect: func() { w.checkoutGitCommitDirect(tree, selected) }},
							{Label: tr.GitLogNewBranchHere(), Disabled: len(chosen) != 1 || writeDisabled,
								OnSelect: func() { w.openGitNewBranchFromCommit(tree, selected) }},
							{Label: tr.GitNewTag(), Disabled: len(chosen) != 1 || writeDisabled,
								OnSelect: func() { w.openGitTag(tree, selected) }},
							{Separator: true},
							{Label: tr.GitCopyRevision(), OnSelect: func() { cx.SetClipboard(strings.Join(gitCommitHashes(chosen), " ")) }},
							{Label: tr.GitLogCopyCommitSubject(), OnSelect: func() {
								var subjects []string
								for _, c := range chosen {
									subjects = append(subjects, c.Subject)
								}
								cx.SetClipboard(strings.Join(subjects, "\n"))
							}},
							{Label: tr.GitLogToggleBookmark(), Disabled: len(chosen) != 1, OnSelect: toggleBookmark},
							{Separator: true},
							{Label: tr.GitCreatePatch(), OnSelect: func() { w.openGitPatch(tree, gitPatchOrigin{commits: chosen}) }},
							{Label: tr.GitCherryPickCommit(), Disabled: applyUnavailable,
								OnSelect: func() { w.applyGitLogCommits(tree, chosen, workspace.GitCherryPick) }},
							{Label: tr.GitLogCompareWithLocal(), Disabled: len(chosen) != 1,
								OnSelect: func() { w.openGitCompareCommitWithLocal(tree, selected, "") }},
							{Separator: true},
							{Label: tr.GitLogEditCommitMessage(), Disabled: len(chosen) != 1 || writeDisabled || !onBranch,
								OnSelect: func() { w.openGitEditCommitMessage(tree, selected) }},
							{Label: tr.GitLogUndoCommit(), Disabled: len(chosen) != 1 || !selected.Head || len(selected.Parents) != 1 || writeDisabled || !onBranch,
								OnSelect: func() { w.undoGitCommit(tree, selected) }},
							{Label: tr.GitLogFixupCommit(), Disabled: applyUnavailable || !onBranch || (len(chosen) == 1 && len(selected.Parents) == 0),
								OnSelect: func() { w.fixupGitCommits(tree, chosen) }},
							{Label: tr.GitLogSquashCommits(), Disabled: applyUnavailable || !onBranch || (len(chosen) == 1 && len(selected.Parents) == 0),
								OnSelect: func() { w.openGitSquashCommits(tree, chosen) }},
							{Label: tr.GitLogPushAllUpToHere(), Disabled: len(chosen) != 1 || w.gitMultiRootWriteReason(tr) != "" || !onBranch,
								OnSelect: func() { w.openGitPushUpToCommit(tree, selected) }},
							{Separator: true},
							{Label: tr.GitResetToHere(), Disabled: len(chosen) != 1 || w.gitResetReason(tr) != "",
								OnSelect: func() { w.openGitReset(tree, selected) }},
							{Label: tr.GitRevertCommit(), Disabled: applyUnavailable,
								OnSelect: func() { w.applyGitLogCommits(tree, chosen, workspace.GitRevertCommit) }},
							{Label: dropLabel, Disabled: applyUnavailable || !onBranch,
								OnSelect: func() { w.dropGitLogCommits(tree, chosen) }},
						}
						if len(chosen) == 1 {
							items = append(items, desktop.MenuItem{
								Label: tr.GitInteractiveRebaseAction(), Disabled: applyUnavailable || !onBranch,
								OnSelect: func() { w.openGitInteractiveRebase(tree, selected) },
							})
							if len(selected.Parents) > 0 {
								parent := selected.Parents[0]
								items = append(items, desktop.MenuItem{
									Label:    tr.GitLogGoToParent(),
									OnSelect: func() { selectCommit(parent) },
								})
							}
						}
						showPopupMenu(cx, items, event.PagePosition, nil)
					}

					isBookmarked := func() bool {
						h := commit().Hash
						return h != "" && slices.Contains(g.logBookmarks.Get(), h)
					}

					subjectStyle := func() core.Style {
						c := commit()
						opts := g.logOptions.Get()
						var s core.Style
						if c.Head {
							s.FontWeight = ui.Semibold
						}
						if opts.HighlightMyCommits {
							if me := selfName(); me != "" && strings.EqualFold(c.Author, me) {
								s.FontWeight = ui.Semibold
								s.Color = role(cx, "accent")()
							}
						}
						if opts.HighlightMergeCommits && len(c.Parents) > 1 {
							s.Color = role(cx, "textMuted")()
						}
						return s
					}

					refBadges := func(leftSide bool) core.Node {
						return gitLogRefPills(cx, func() []workspace.GitRef {
							opts := g.logOptions.Get()
							if opts.RefsOnLeft != leftSide {
								return nil
							}
							return commit().Refs
						}, func() bool {
							lw := listWidth.Get()
							return g.logOptions.Get().CompactRefs || (lw > 0 && lw < 460)
						}, func() bool {
							return !g.logOptions.Get().HideTagNames
						}, func() core.Points {
							if lw := listWidth.Get(); lw > 0 && lw < 460 {
								return 110
							}
							return 210
						})
					}

					return core.View{
						Style:         fill.Merge(row).Merge(core.Style{Gap: 5, Overflow: core.Hidden}),
						OnContextMenu: ctxMenu,
						Children: []core.Node{
							commitgraph.Graph{History: history, Item: item, Color: func(line int) core.Color {
								roles := [...]string{"link", "vcsAdded", "warning", "info", "danger"}
								return role(cx, roles[max(line, 0)%len(roles)])()
							}},
							core.View{
								Style: core.Style{FlexShrink: core.NoShrink},
								StyleFunc: func() core.Style {
									if !isBookmarked() {
										return core.Style{Display: core.DisplayNone}
									}
									return core.Style{}
								},
								Children: []core.Node{icons.View(icons.Bookmark, 12, role(cx, "warning"))},
							},
							refBadges(true),
							core.Text{
								SpansFunc: w.gitIssueSpans(cx, tree, func() string { return commit().Subject }),
								MaxLines:  1,
								Style:     fill.Merge(core.Style{MinWidth: core.Pt(96), TextOverflow: core.EllipsizeTail}),
								StyleFunc: subjectStyle,
							},
							refBadges(false),
							core.Show{When: showAuthor, Then: func(cx *core.Scope) core.Node {
								return core.Text{
									ContentFunc: func() string { return commit().Author }, MaxLines: 1,
									Style: core.Style{FlexShrink: core.NoShrink, TextOverflow: core.EllipsizeTail, FontSize: labelSize},
									StyleFunc: func() core.Style {
										return core.Style{Width: core.Pt(colAuthorW()), Color: role(cx, "textMuted")()}
									},
								}
							}},
							core.Show{When: showDate, Then: func(cx *core.Scope) core.Node {
								return core.Text{
									TestID: "git-log.date",
									ContentFunc: func() string {
										return w.datePreferences.Get().format(cx, commit().Date, cx.WallTime().Local())
									},
									MaxLines: 1,
									Style:    core.Style{FlexShrink: core.NoShrink, TextOverflow: core.EllipsizeTail, FontSize: labelSize},
									StyleFunc: func() core.Style {
										return core.Style{Width: core.Pt(colDateW()), Color: role(cx, "textMuted")()}
									},
								}
							}},
							core.Show{When: showHash, Then: func(cx *core.Scope) core.Node {
								return core.Text{
									TestID:      "git-log.hash",
									ContentFunc: func() string { return commit().Short },
									MaxLines:    1,
									Style:       core.Style{Width: core.Pt(colHashW), FlexShrink: core.NoShrink, TextOverflow: core.EllipsizeTail, FontFamily: codeFont, FontSize: labelSize},
									StyleFunc:   ui.Colored(role(cx, "textMuted")),
								}
							}},
						},
					}
				},
			},
		},
	}
}

const gitLogMaxRefPillSlots = 3

func gitLogRefVisual(ref workspace.GitRef) (icon icons.Name, colorRole string, weight core.FontWeight) {
	icon = icons.Branch
	colorRole = "vcsAdded"
	switch {
	case ref.Current:
		icon = icons.CurrentBranch
		colorRole = "accent"
		weight = ui.Semibold
	case ref.Kind == workspace.GitRemoteBranch:
		icon = icons.Branch
		colorRole = "info"
	case ref.Kind == workspace.GitTag:
		icon = icons.Tag
		colorRole = "warning"
	}
	return icon, colorRole, weight
}

// gitLogRefPills renders commit ref pills using a fixed pool of recycled nodes
// (no core.Dynamic) so ui.List cell recycling stays intact while scrolling.
func gitLogRefPills(
	cx *core.Scope,
	refs func() []workspace.GitRef,
	compact func() bool,
	showTags func() bool,
	maxWidth func() core.Points,
) core.Node {
	resolve := func() (visible []workspace.GitRef, overflow int) {
		all := refs()
		if len(all) == 0 {
			return nil, 0
		}
		tags := showTags()
		filtered := make([]workspace.GitRef, 0, len(all))
		for _, r := range all {
			if r.Kind == workspace.GitTag && !tags {
				continue
			}
			filtered = append(filtered, r)
		}
		if len(filtered) == 0 {
			return nil, 0
		}
		capPills := gitLogMaxRefPillSlots
		if compact() {
			capPills = 1
		}
		if len(filtered) > capPills {
			return filtered[:capPills], len(filtered) - capPills
		}
		return filtered, 0
	}

	slotRef := func(slot int) (workspace.GitRef, bool) {
		vis, _ := resolve()
		if slot < len(vis) {
			return vis[slot], true
		}
		return workspace.GitRef{}, false
	}

	children := make([]core.Node, 0, gitLogMaxRefPillSlots+1)
	for slot := range gitLogMaxRefPillSlots {
		s := slot
		children = append(children, core.View{
			Style: row.Merge(core.Style{
				Gap: 3, Padding: core.Symmetric(1, 5), CornerRadius: 4, BorderWidth: 1, FlexShrink: core.NoShrink,
			}),
			StyleFunc: func() core.Style {
				ref, ok := slotRef(s)
				if !ok {
					return core.Style{Display: core.DisplayNone}
				}
				_, colorRole, _ := gitLogRefVisual(ref)
				c := role(cx, colorRole)()
				return core.Style{
					Background:  c.Faded(.14),
					BorderColor: c.Faded(.38),
				}
			},
			Children: []core.Node{
				icons.ViewOf(func() icons.Name {
					ref, ok := slotRef(s)
					if !ok {
						return ""
					}
					icon, _, _ := gitLogRefVisual(ref)
					return icon
				}, 11, func() core.Color {
					ref, ok := slotRef(s)
					if !ok || ref.Current {
						var none core.Color
						return none
					}
					_, colorRole, _ := gitLogRefVisual(ref)
					return role(cx, colorRole)()
				}),
				core.Text{
					ContentFunc: func() string {
						if ref, ok := slotRef(s); ok {
							return ref.Name
						}
						return ""
					},
					MaxLines: 1,
					Style:    core.Style{FontSize: tinySize, MaxWidth: core.Pt(92), TextOverflow: core.EllipsizeTail},
					StyleFunc: func() core.Style {
						ref, ok := slotRef(s)
						if !ok {
							return core.Style{}
						}
						_, colorRole, weight := gitLogRefVisual(ref)
						return core.Style{Color: role(cx, colorRole)(), FontWeight: weight}
					},
				},
			},
		})
	}
	children = append(children, core.Text{
		ContentFunc: func() string {
			_, overflow := resolve()
			if overflow <= 0 {
				return ""
			}
			return "+" + strconv.Itoa(overflow)
		},
		MaxLines: 1,
		Style:    core.Style{FontSize: tinySize, FontFamily: codeFont, Padding: core.Symmetric(1, 4), CornerRadius: 4, FlexShrink: core.NoShrink},
		StyleFunc: func() core.Style {
			_, overflow := resolve()
			if overflow <= 0 {
				return core.Style{Display: core.DisplayNone}
			}
			return core.Style{Background: cx.Palette().Colors["badge"], Color: role(cx, "textMuted")()}
		},
	})
	return core.View{
		Style: row.Merge(core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Gap: 3, Overflow: core.Hidden}),
		StyleFunc: func() core.Style {
			vis, _ := resolve()
			if len(vis) == 0 {
				return core.Style{Display: core.DisplayNone}
			}
			return core.Style{MaxWidth: core.Pt(maxWidth())}
		},
		Children: children,
	}
}
