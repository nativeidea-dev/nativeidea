package workbench

import (
	"context"
	"strconv"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const gitSyncCommitsDialogID = "vcs.syncCommits"

type gitSyncCommitsDialog struct {
	tree      *projectTree
	invoker   *core.Ref
	anchor    *core.Ref
	direction string // "", "incoming", or "outgoing"
}

type gitSyncCommitsRow struct {
	key       string
	section   bool
	direction string
	count     int
	commit    workspace.GitCommit
}

func (w *workbench) showGitSyncCommits(direction string) {
	tree := w.project.Get()
	if tree == nil || tree.git.head.Get() == nil {
		return
	}
	invoker, anchor := core.FocusedRef(w.cx), tree.branchWidgetAnchor
	if anchor != nil {
		invoker = anchor
	}
	tree.git.errorMessage.Set("")
	w.syncCommitsDialog = &gitSyncCommitsDialog{
		tree:      tree,
		invoker:   invoker,
		anchor:    anchor,
		direction: direction,
	}
	w.openDialog.Set(gitSyncCommitsDialogID)
}

func (w *workbench) gitSyncCommitsView(cx *core.Scope) core.Node {
	return core.Show{When: func() bool { return w.openDialog.Get() == gitSyncCommitsDialogID },
		Then: func(cx *core.Scope) core.Node {
			d := w.syncCommitsDialog
			if d == nil {
				return nil
			}
			tr := locales.For(cx)
			dismiss := func() {
				if w.openDialog.Get() == gitSyncCommitsDialogID {
					w.openDialog.Set("")
				}
			}
			cx.Cleanup(func() {
				if w.syncCommitsDialog != d {
					return
				}
				w.syncCommitsDialog = nil
				w.cx.Post(func() {
					if w.project.Get() == d.tree && w.openDialog.Get() == "" && d.invoker != nil {
						d.invoker.Focus()
					}
				})
			})
			cx.OnKeyWith("escape", core.KeyOptions{When: core.KeyAlways}, dismiss)

			title := func() string {
				switch d.direction {
				case "incoming":
					return tr.GitIncomingCommitsTitle()
				case "outgoing":
					return tr.GitOutgoingCommitsTitle()
				default:
					return tr.GitIncomingOutgoingTitle()
				}
			}

			incoming := core.NewSignalFunc(cx, []workspace.GitCommit(nil), nil)
			outgoing := core.NewSignalFunc(cx, []workspace.GitCommit(nil), nil)
			loaded := core.NewSignal(cx, false)
			loadErr := core.NewSignal(cx, "")
			activeIdx := core.NewSignal(cx, 0)
			currentStatus := func() (*workspace.GitStatus, bool) {
				head := d.tree.git.head.Get()
				status := d.tree.git.status.Get()
				if head == nil || head.Branch == "" {
					return nil, false
				}
				if status != nil && status.Branch != "" && status.Branch != head.Branch {
					return nil, true
				}
				return status, false
			}

			cx.Effect(func() {
				if w.project.Get() != d.tree {
					dismiss()
					return
				}
				d.tree.git.refresh.Get()
				head := d.tree.git.head.Get()
				status, stale := currentStatus()
				if stale {
					loaded.Set(false)
					loadErr.Set("")
					return
				}
				if head == nil || head.Branch == "" || status == nil || status.Upstream == "" {
					cx.Batch(func() {
						incoming.Set(nil)
						outgoing.Set(nil)
						loadErr.Set("")
						loaded.Set(true)
					})
					return
				}
				branch, upstream := head.Branch, status.Upstream
				ctx, cancel := context.WithCancel(cx.Context())
				cx.Cleanup(cancel)
				loaded.Set(false)
				loadErr.Set("")
				go func() {
					var inList, outList []workspace.GitCommit
					var err error
					if d.direction != "outgoing" {
						inList, err = d.tree.root.GitLog(ctx, "refs/heads/"+branch+".."+upstream, "", "", 200)
					}
					if err == nil && d.direction != "incoming" {
						outList, err = d.tree.root.GitLog(ctx, upstream+"..refs/heads/"+branch, "", "", 200)
					}
					cx.Post(func() {
						if ctx.Err() != nil || w.syncCommitsDialog != d || w.project.Get() != d.tree {
							return
						}
						cx.Batch(func() {
							if err != nil {
								loadErr.Set(w.gitError(err))
								incoming.Set(nil)
								outgoing.Set(nil)
							} else {
								loadErr.Set("")
								incoming.Set(inList)
								outgoing.Set(outList)
							}
							loaded.Set(true)
						})
					})
				}()
			})

			rows := core.NewMemoFunc(cx, func() []gitSyncCommitsRow {
				inList, outList := incoming.Get(), outgoing.Get()
				var list []gitSyncCommitsRow
				showSections := len(inList) > 0 && len(outList) > 0 || d.direction == ""
				if len(inList) > 0 {
					if showSections {
						list = append(list, gitSyncCommitsRow{key: "section:incoming", section: true, direction: "incoming", count: len(inList)})
					}
					for _, c := range inList {
						list = append(list, gitSyncCommitsRow{key: "in:" + c.Hash, direction: "incoming", commit: c})
					}
				}
				if len(outList) > 0 {
					if showSections {
						list = append(list, gitSyncCommitsRow{key: "section:outgoing", section: true, direction: "outgoing", count: len(outList)})
					}
					for _, c := range outList {
						list = append(list, gitSyncCommitsRow{key: "out:" + c.Hash, direction: "outgoing", commit: c})
					}
				}
				return list
			}, nil)

			selectedCommit := func() workspace.GitCommit {
				list := rows.Get()
				idx := activeIdx.Get()
				if idx >= 0 && idx < len(list) && !list[idx].section {
					return list[idx].commit
				}
				for _, r := range list {
					if !r.section {
						return r.commit
					}
				}
				return workspace.GitCommit{}
			}

			step := func(delta int) {
				list := rows.Get()
				if len(list) == 0 {
					return
				}
				cur := activeIdx.Get()
				if cur < 0 || cur >= len(list) || list[cur].section {
					for i, r := range list {
						if !r.section {
							activeIdx.Set(i)
							return
						}
					}
					return
				}
				for stepCount := 1; stepCount <= len(list); stepCount++ {
					next := (cur + delta*stepCount + len(list)*stepCount) % len(list)
					if !list[next].section {
						activeIdx.Set(next)
						return
					}
				}
			}

			openCommitInLog := func(commit workspace.GitCommit) {
				dismiss()
				if commit.Hash != "" {
					w.showGitCommitInLog(d.tree, commit.Hash)
					return
				}
				d.tree.git.logBranch.Set(gitLogBranch{})
				d.tree.git.logSelectFirst.Set(true)
				w.showGitTab(d.tree, gitTab{kind: gitLogTab})
			}

			cx.Effect(func() {
				bindings := core.KeyOptions{When: core.KeyAlways, Repeat: true}
				cx.OnKeyWith("down", bindings, func() { step(1) })
				cx.OnKeyWith("up", bindings, func() { step(-1) })
				cx.OnKeyWith("enter", core.KeyOptions{When: core.KeyAlways}, func() {
					if c := selectedCommit(); c.Hash != "" {
						openCommitInLog(c)
					}
				})
			})

			popup := core.Overlay{
				TestID: "git-sync-commits", Role: core.RoleDialog, LabelFunc: title,
				Anchor: d.anchor, Placement: core.PlaceBottom, Align: core.AlignStart, Offset: 4, Margin: 6, HoldToRoom: true,
				OnCancel: dismiss,
				OnPressOutside: func(core.Point) {
					d.invoker = nil
					dismiss()
				},
				StyleFunc: func() core.Style {
					width := min(560, max(0, cx.Env().Window().Width-12))
					surface := welcomeMenuSurface(cx)
					surface.Width, surface.MinWidth = core.Pt(width), core.Pt(0)
					return surface
				},
				Children: []core.Node{
					core.View{
						Style: core.Style{Padding: core.Symmetric(8, 12), Borders: core.Edges{Bottom: 1}},
						StyleFunc: func() core.Style {
							return core.Style{BorderColor: role(cx, "popupBorder")()}
						},
						Children: []core.Node{
							core.Text{ContentFunc: title, Role: core.RoleHeader, Style: core.Style{FontWeight: ui.Semibold},
								StyleFunc: ui.Colored(role(cx, "strong"))},
						},
					},
					core.Dynamic(func(cx *core.Scope) core.Node {
						if !loaded.Get() {
							return core.Text{TestID: "git-sync-commits.loading", ContentFunc: tr.Loading,
								Style: core.Style{Padding: core.Symmetric(14, 12)}, StyleFunc: ui.Colored(role(cx, "subtle"))}
						}
						if msg := loadErr.Get(); msg != "" {
							return core.Text{TestID: "git-sync-commits.error", Content: msg,
								Style: core.Style{Padding: core.Symmetric(14, 12)}, StyleFunc: ui.Colored(role(cx, "danger"))}
						}
						head := d.tree.git.head.Get()
						status, stale := currentStatus()
						if stale {
							return core.Text{TestID: "git-sync-commits.loading", ContentFunc: tr.Loading,
								Style: core.Style{Padding: core.Symmetric(14, 12)}, StyleFunc: ui.Colored(role(cx, "subtle"))}
						}
						if head == nil || head.Branch == "" || status == nil || status.Upstream == "" {
							return core.Text{TestID: "git-sync-commits.no-upstream", ContentFunc: tr.GitNoUpstreamBranch,
								Style: core.Style{Padding: core.Symmetric(14, 12)}, StyleFunc: ui.Colored(role(cx, "subtle"))}
						}
						list := rows.Get()
						if len(list) == 0 {
							return core.Text{TestID: "git-sync-commits.up-to-date", Content: tr.GitUpToDateWith(status.Upstream),
								Style: core.Style{Padding: core.Symmetric(14, 12)}, StyleFunc: ui.Colored(role(cx, "subtle"))}
						}
						return core.Scroll{
							TestID: "git-sync-commits.list", Role: core.RoleListbox, LabelFunc: title,
							Style: core.Style{MaxHeight: core.Pt(320), Padding: core.Symmetric(4, 0)},
							Children: []core.Node{
								core.Each(rows.Get, func(r gitSyncCommitsRow) string { return r.key }, func(cx *core.Scope, item func() gitSyncCommitsRow, index func() int) core.Node {
									return core.Dynamic(func(cx *core.Scope) core.Node {
										r := item()
										if r.section {
											icon := icons.GitIncoming
											label := tr.GitIncomingCommitsTitle()
											if r.direction == "outgoing" {
												icon = icons.GitOutgoing
												label = tr.GitOutgoingCommitsTitle()
											}
											return core.View{
												TestID: "git-sync-commits.section." + r.direction,
												Style:  row.Merge(core.Style{Gap: 6, Height: core.Pt(24), Padding: core.Symmetric(0, 12)}),
												Children: []core.Node{
													icons.View(icon, 12, ui.Inherited),
													core.Text{Content: label, Style: core.Style{FontSize: labelSize, FontWeight: ui.Semibold},
														StyleFunc: ui.Colored(role(cx, "secondary"))},
													core.View{Style: fill},
													core.Text{Content: strconv.Itoa(r.count), Style: core.Style{FontFamily: codeFont, FontSize: tinySize},
														StyleFunc: ui.Colored(role(cx, "subtle"))},
												},
											}
										}
										commit := r.commit
										isSelected := func() bool {
											cur := activeIdx.Get()
											all := rows.Get()
											if cur >= 0 && cur < len(all) && !all[cur].section {
												return cur == index()
											}
											for i, candidate := range all {
												if !candidate.section {
													return i == index()
												}
											}
											return false
										}
										return core.View{
											TestID:   "git-sync-commits.commit." + commit.Short,
											Role:     core.RoleOption,
											Label:    commit.Subject,
											NoFocus:  true,
											Selected: isSelected,
											Style:    row.Merge(core.Style{Gap: 8, Height: core.Pt(24), Padding: core.Symmetric(0, 10), Margin: core.Symmetric(0, 6), CornerRadius: 4}),
											StyleFunc: func() core.Style {
												style := core.Style{Hover: &core.Style{Background: cx.Palette().SurfaceHover}}
												if isSelected() {
													style.Background = cx.Palette().Selection
												}
												return style
											},
											OnMouseEnter: func(core.MouseEvent) { activeIdx.Set(index()) },
											OnPress:      func(core.PressEvent) { openCommitInLog(commit) },
											Children: []core.Node{
												core.Text{Content: commit.Short, MaxLines: 1,
													Style:     core.Style{FontFamily: codeFont, FontSize: labelSize, FlexShrink: core.NoShrink},
													StyleFunc: ui.Colored(role(cx, "subtle"))},
												core.Text{Content: commit.Subject, MaxLines: 1,
													Style:     fill.Merge(core.Style{TextOverflow: core.EllipsizeTail}),
													StyleFunc: ui.Colored(role(cx, "strong"))},
												core.Text{Content: commit.Author, MaxLines: 1,
													Style:     core.Style{MaxWidth: core.Pt(110), FlexShrink: core.NoShrink, FontSize: labelSize, TextOverflow: core.EllipsizeTail},
													StyleFunc: ui.Colored(role(cx, "textMuted"))},
												core.Text{ContentFunc: func() string {
													return w.datePreferences.Get().format(cx, commit.Date, cx.WallTime().Local())
												}, MaxLines: 1, Style: core.Style{FlexShrink: core.NoShrink, FontSize: labelSize},
													StyleFunc: ui.Colored(role(cx, "textMuted"))},
											},
										}
									})
								}),
							},
						}
					}),
					core.View{
						Style: row.Merge(core.Style{Gap: 8, JustifyContent: core.JustifyEnd, Padding: core.Symmetric(8, 12), Borders: core.Edges{Top: 1}}),
						StyleFunc: func() core.Style {
							return core.Style{BorderColor: role(cx, "popupBorder")()}
						},
						Children: []core.Node{
							core.Show{When: func() bool {
								status, stale := currentStatus()
								return !stale && d.tree.trusted.Get() && status != nil && status.Upstream != ""
							}, Then: func(*core.Scope) core.Node {
								return ui.Button{
									TestID:   "git-sync-commits.fetch",
									Text:     tr.GitFetch(),
									Variant:  ui.ButtonOutline,
									Disabled: d.tree.git.busy.Get,
									OnPress:  func() { w.fetchGitRemotes(d.tree, nil, nil) },
								}
							}},
							ui.Button{
								TestID:  "git-sync-commits.open-log",
								Text:    tr.GitOpenInLog(),
								Variant: ui.ButtonPrimary,
								OnPress: func() { openCommitInLog(selectedCommit()) },
							},
						},
					},
					notice(cx, "git-sync-commits-error", d.tree.git.errorMessage),
				},
			}
			if d.anchor == nil {
				popup.AnchorBounds = func() core.Bounds {
					return core.Bounds{Origin: core.Point{X: max(6, (cx.Env().Window().Width-560)/2), Y: w.metrics().header}}
				}
			}
			return popup
		}}
}
