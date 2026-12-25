package workbench

import (
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/commitgraph"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	gitLogRowHeight  core.Points = 24
	gitLogLaneWidth  core.Points = 12
	gitLogGraphInset core.Points = 10
)

func gitLogGraphColor(cx *core.Scope, line int) core.Color {
	if cx.Env().Appearance() == core.AppearanceDark {
		dark := [...]core.Color{
			core.RGB(0x39ADB5), // teal-cyan (main/HEAD lane)
			core.RGB(0x5FAD65), // green
			core.RGB(0xD9A343), // warm amber/gold
			core.RGB(0x589DF6), // cornflower blue
			core.RGB(0xB07CE8), // lavender purple
			core.RGB(0xE06C75), // coral red
		}
		return dark[max(line, 0)%len(dark)]
	}
	light := [...]core.Color{
		core.RGB(0x0E8A91),
		core.RGB(0x2E8540),
		core.RGB(0xB57900),
		core.RGB(0x2B6FD6),
		core.RGB(0x7B4BC4),
		core.RGB(0xC93B48),
	}
	return light[max(line, 0)%len(light)]
}

func gitLogFormatDate(cx *core.Scope, prefs datePreferences, date, now time.Time) string {
	if date.IsZero() {
		return ""
	}
	formatted := prefs.format(cx, date, now)
	// Only zero-pad pure 24-hour H:MM tokens (e.g. "9:46" -> "09:46", "0:05" -> "00:05")
	// so 12-hour ICU strings such as "9:05\u202fAM" or "9:05 AM" are never malformed.
	if prefs.Override && !prefs.Use24Hour {
		return formatted
	}
	if space := strings.LastIndexByte(formatted, ' '); space >= 0 {
		clock := formatted[space+1:]
		if len(clock) == 4 &&
			clock[0] >= '0' && clock[0] <= '9' &&
			clock[1] == ':' &&
			clock[2] >= '0' && clock[2] <= '9' &&
			clock[3] >= '0' && clock[3] <= '9' {
			formatted = formatted[:space+1] + "0" + clock
		}
	}
	return formatted
}

func gitLogMergeButtonStyle(col int, rtl bool) core.Style {
	offset := gitLogGraphInset + core.Points(col)*gitLogLaneWidth - gitLogRowHeight/2
	s := core.Style{Top: core.Pt(0)}
	if rtl {
		s.Right = core.Pt(offset)
	} else {
		s.Left = core.Pt(offset)
	}
	return s
}

// gitLogCommitGraph draws IntelliJ-style solid filled circular commit nodes
// with crisp multi-color branch/merge curves at compact 22px row density.
// Uses no core.Dynamic so ui.List cell recycling stays intact while scrolling.
func gitLogCommitGraph(
	cx *core.Scope,
	history *commitgraph.History,
	item func() commitgraph.Item,
	isHead func() bool,
	rowBg func() core.Color,
) core.Node {
	env := cx.Env()
	return core.View{
		Style: core.Style{Height: core.Pt(gitLogRowHeight), FlexShrink: core.NoShrink, Overflow: core.Hidden},
		StyleFunc: func() core.Style {
			cols := max(item().Row.Columns-1, 0)
			return core.Style{Width: core.Pt(core.Points(cols)*gitLogLaneWidth + 2*gitLogGraphInset)}
		},
		Children: []core.Node{
			core.Canvas{
				Style: core.Style{Position: core.Absolute, Top: core.Pt(0), Right: core.Pt(0), Bottom: core.Pt(0), Left: core.Pt(0)},
				Draw: func(d *core.Drawing, size core.Size) {
					it := item()
					collapsed := it.Merge && history.Collapsed(it.Hash)
					drawGitLogGraphRow(d, size, it.Row, isHead(), collapsed, env.RTL(), rowBg(), func(line int) core.Color {
						return gitLogGraphColor(cx, line)
					})
				},
			},
			base.Button{
				NoFocus: true,
				LabelFunc: func() string {
					if history.Collapsed(item().Hash) {
						return locales.For(cx).GitLogExpandBranches()
					}
					return locales.For(cx).GitLogCollapseBranches()
				},
				OnPress: func(core.PressEvent) {
					if it := core.Untracked(cx, item); it.Merge && it.Hash != "" {
						history.Toggle(it.Hash)
					}
				},
				Style: core.Style{Position: core.Absolute, Width: core.Pt(gitLogRowHeight), Height: core.Pt(gitLogRowHeight), CornerRadius: gitLogRowHeight / 2},
				StyleFunc: func() core.Style {
					it := item()
					if !it.Merge || it.Row.Column < 0 {
						return core.Style{Display: core.DisplayNone}
					}
					return gitLogMergeButtonStyle(it.Row.Column, env.RTL())
				},
			},
		},
	}
}

func drawGitLogGraphRow(d *core.Drawing, size core.Size, row commitgraph.Row, head, collapsed, rtl bool, haloBg core.Color, color func(int) core.Color) {
	height := float32(size.Height)
	top, mid, bottom := float32(0), height/2, height
	lane := float32(gitLogLaneWidth)
	inset := float32(gitLogGraphInset)
	xAt := func(col int) float32 {
		x := inset + float32(col)*lane
		if rtl {
			return float32(size.Width) - x
		}
		return x
	}
	join := func(fromX, fromY, toX, toY float32) {
		d.MoveTo(fromX, fromY)
		if fromX == toX {
			d.LineTo(toX, toY)
			return
		}
		d.CubicTo(fromX, toY-4.5, toX, fromY+4.5, toX, toY)
	}
	bend := func(fromX, fromY, toX, toY, cornerX, cornerY float32) {
		if fromX == toX {
			join(fromX, fromY, toX, toY)
			return
		}
		d.MoveTo(fromX, fromY).QuadTo(cornerX, cornerY, toX, toY)
	}

	d.SetLineWidth(1.8)
	for _, l := range row.Lines {
		c := color(l.ID)
		d.SetStrokeColor(c).SetFillColor(c)
		d.BeginPath()
		switch {
		case l.Top < 0:
			bend(xAt(l.Column), mid, xAt(l.Bottom), bottom, xAt(l.Bottom), mid)
		case l.Bottom < 0:
			bend(xAt(l.Top), top, xAt(l.Column), mid, xAt(l.Top), mid)
		default:
			join(xAt(l.Top), top, xAt(l.Bottom), bottom)
		}
		d.Stroke()
	}
	if row.Column < 0 {
		return
	}
	cx := xAt(row.Column)
	c := color(row.Line)
	switch {
	case collapsed:
		d.SetFillColor(haloBg).BeginPath().Arc(cx, mid, 5.8, 0, 2*math.Pi, false).Fill()
		d.SetStrokeColor(c).SetLineWidth(1.5).BeginPath().Arc(cx, mid, 5.8, 0, 2*math.Pi, false).Stroke()
		d.SetFillColor(c).BeginPath().Arc(cx, mid, 2.9, 0, 2*math.Pi, false).Fill()
	case head:
		d.SetFillColor(haloBg).BeginPath().Arc(cx, mid, 5.5, 0, 2*math.Pi, false).Fill()
		d.SetStrokeColor(c).SetLineWidth(1.5).BeginPath().Arc(cx, mid, 5.5, 0, 2*math.Pi, false).Stroke()
		d.SetFillColor(c).BeginPath().Arc(cx, mid, 2.6, 0, 2*math.Pi, false).Fill()
	default:
		d.SetFillColor(c).BeginPath().Arc(cx, mid, 3.5, 0, 2*math.Pi, false).Fill()
	}
}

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
	loading func() bool,
	onLoadMore func(),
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
			return 82
		}
		return 110
	}
	colDateW := func() core.Points {
		if w := listWidth.Get(); w > 0 && w < 520 {
			return 100
		}
		return 132
	}
	const colHashW core.Points = 58
	showAuthor := func() bool {
		lw := listWidth.Get()
		return !g.logOptions.Get().HideAuthor && (lw == 0 || lw >= 420)
	}
	showDate := func() bool {
		lw := listWidth.Get()
		return !g.logOptions.Get().HideDate && (lw == 0 || lw >= 380)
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
						Style: row.Merge(core.Style{Gap: 6, Height: core.Pt(20), Padding: core.Symmetric(0, 6)}),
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

	loadingFooter := core.View{
		TestID: "git-log.loading-more",
		Style:  center.Merge(core.Style{Height: core.Pt(20), Padding: core.Symmetric(0, 6)}),
		StyleFunc: func() core.Style {
			if loading == nil || !loading() || len(commits()) == 0 {
				return core.Style{Display: core.DisplayNone}
			}
			return core.Style{}
		},
		Children: []core.Node{
			core.Text{
				ContentFunc: tr.GitLogLoadingMore,
				MaxLines:    1,
				Style:       core.Style{FontSize: tinySize},
				StyleFunc:   ui.Colored(role(cx, "textMuted")),
			},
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
				OnLoadMore: onLoadMore,
				Footer:     loadingFooter,
				Count:      history.Len, Empty: empty, EstimatedSize: gitLogRowHeight,
				Key: func(i int) any { return history.At(i).Hash }, RowLabel: func(i int) string { return at(i).Subject },
				RowStyle: core.Style{Height: core.Pt(gitLogRowHeight), MinHeight: core.Pt(gitLogRowHeight), Padding: core.Edges{Left: 6, Right: 10}, Gap: 0},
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
						isMerge := len(c.Parents) > 1
						var s core.Style
						if c.Head && !isMerge {
							s.FontWeight = ui.Semibold
						}
						if opts.HighlightMyCommits {
							if me := selfName(); me != "" && strings.EqualFold(c.Author, me) {
								s.FontWeight = ui.Semibold
								s.Color = role(cx, "accent")()
							}
						}
						if opts.HighlightMergeCommits && isMerge {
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
							if lw := listWidth.Get(); lw > 0 && lw < 480 {
								return 96
							}
							return 160
						})
					}

					return core.View{
						Style:         fill.Merge(row).Merge(core.Style{Gap: 8, Overflow: core.Hidden}),
						OnContextMenu: ctxMenu,
						Children: []core.Node{
							gitLogCommitGraph(cx, history, item, func() bool { return commit().Head }, func() core.Color {
								p := cx.Palette()
								if h := commit().Hash; h != "" && selection.Has(h) {
									if commitsFocused.Get() {
										return p.Selection
									}
									return p.Colors["inactiveRow"]
								}
								return w.toolWindowSurface(cx)
							}),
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
							core.View{
								TestID: "git-log.subject-cell",
								Style:  fill.Merge(row).Merge(core.Style{Gap: 6, MinWidth: core.Pt(0), Overflow: core.Hidden}),
								Children: []core.Node{
									refBadges(true),
									core.Text{
										TestID:    "git-log.subject",
										SpansFunc: w.gitIssueSpans(cx, tree, func() string { return commit().Subject }),
										MaxLines:  1,
										Style:     core.Style{FontSize: bodySize + 0.5, FlexShrink: core.Shrink(1), MinWidth: core.Pt(36), TextOverflow: core.EllipsizeTail},
										StyleFunc: subjectStyle,
									},
									refBadges(false),
								},
							},
							core.Show{When: showAuthor, Then: func(cx *core.Scope) core.Node {
								return core.Text{
									TestID:      "git-log.author",
									ContentFunc: func() string { return commit().Author }, MaxLines: 1,
									Style: core.Style{FlexShrink: core.NoShrink, TextOverflow: core.EllipsizeTail, FontSize: bodySize + 0.5},
									StyleFunc: func() core.Style {
										return core.Style{Width: core.Pt(colAuthorW()), Color: role(cx, "textMuted")()}
									},
								}
							}},
							core.Show{When: showDate, Then: func(cx *core.Scope) core.Node {
								return core.Text{
									TestID: "git-log.date",
									ContentFunc: func() string {
										return gitLogFormatDate(cx, w.datePreferences.Get(), commit().Date, cx.WallTime().Local())
									},
									MaxLines: 1,
									Style:    core.Style{FlexShrink: core.NoShrink, TextOverflow: core.EllipsizeTail, FontSize: bodySize + 0.5},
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

func gitLogCommitRefBadgeVisual(ref workspace.GitRef) (icon icons.Name, colorRole string) {
	switch ref.Kind {
	case workspace.GitRemoteBranch:
		return icons.Branch, "info"
	case workspace.GitTag:
		return icons.Tag, "warning"
	default:
		return icons.Tag, "vcsAdded"
	}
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
				Gap: 3, Padding: core.Symmetric(0, 5), Height: core.Pt(19), CornerRadius: 4, BorderWidth: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Overflow: core.Hidden,
			}),
			StyleFunc: func() core.Style {
				if _, ok := slotRef(s); !ok {
					return core.Style{Display: core.DisplayNone}
				}
				p := cx.Palette()
				return core.Style{
					Background:  p.Colors["badge"],
					BorderColor: p.Colors["line"],
				}
			},
			Children: []core.Node{
				icons.ViewOf(func() icons.Name {
					ref, ok := slotRef(s)
					if !ok {
						return ""
					}
					icon, _ := gitLogCommitRefBadgeVisual(ref)
					return icon
				}, 12, func() core.Color {
					ref, ok := slotRef(s)
					if !ok {
						var none core.Color
						return none
					}
					_, colorRole := gitLogCommitRefBadgeVisual(ref)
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
					Style:    core.Style{FontSize: bodySize, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), MaxWidth: core.Pt(130), TextOverflow: core.EllipsizeTail},
					StyleFunc: func() core.Style {
						if _, ok := slotRef(s); !ok {
							return core.Style{}
						}
						return core.Style{Color: role(cx, "textMuted")()}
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
		Style:    core.Style{FontSize: tinySize, FontFamily: codeFont, Padding: core.Symmetric(0, 4), CornerRadius: 3, FlexShrink: core.NoShrink},
		StyleFunc: func() core.Style {
			_, overflow := resolve()
			if overflow <= 0 {
				return core.Style{Display: core.DisplayNone}
			}
			return core.Style{Background: cx.Palette().Colors["badge"], Color: role(cx, "textMuted")()}
		},
	})
	return core.View{
		TestID: "git-log.refs",
		Style:  row.Merge(core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Gap: 3, Overflow: core.Hidden}),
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
