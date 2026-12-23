package workbench

import (
	"context"
	"errors"
	"slices"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const gitInteractiveRebaseID = "git-interactive-rebase"

type gitInteractiveRebaseDialog struct {
	tree    *projectTree
	invoker *core.Ref
	target  workspace.GitCommit
	review  workspace.GitInteractiveRebaseReview
}

func (w *workbench) openGitInteractiveRebase(tree *projectTree, target workspace.GitCommit) {
	if !w.canApplyGitLogCommits(tree, []workspace.GitCommit{target}) || tree.git.head.Get().Branch == "" {
		return
	}
	ctx := tree.tools
	invoker := core.FocusedRef(w.cx)
	go func() {
		review, err := tree.root.GitReviewInteractiveRebase(ctx, target.Hash)
		w.cx.Post(func() {
			if ctx.Err() != nil || !w.canApplyGitLogCommits(tree, []workspace.GitCommit{target}) {
				return
			}
			tr := locales.For(w.cx)
			if err != nil {
				w.notify(tree, icons.Warning, tr.GitInteractiveRebaseAction(), w.gitDropError(err))
				return
			}
			w.gitInteractiveRebaseDialog = &gitInteractiveRebaseDialog{tree: tree, invoker: invoker, target: target, review: review}
			w.openDialog.Set(gitInteractiveRebaseID)
		})
	}()
}

func (w *workbench) closeGitInteractiveRebase(d *gitInteractiveRebaseDialog) {
	if w.gitInteractiveRebaseDialog != d || w.openDialog.Get() != gitInteractiveRebaseID {
		return
	}
	w.gitInteractiveRebaseDialog = nil
	w.openDialog.Set("")
	w.cx.Post(func() {
		if w.project.Get() == d.tree && w.openDialog.Get() == "" && d.invoker != nil {
			d.invoker.Focus()
		}
	})
}

func (w *workbench) gitInteractiveRebaseView(cx *core.Scope) core.Node {
	return core.Show{When: func() bool {
		return w.openDialog.Get() == gitInteractiveRebaseID && w.gitInteractiveRebaseDialog != nil
	}, Then: func(cx *core.Scope) core.Node {
		d, tr := w.gitInteractiveRebaseDialog, locales.For(cx)
		if d == nil {
			return nil
		}
		entries := core.NewSignalFunc(cx, d.review.InitialPlan(), func(a, b []workspace.GitInteractiveRebaseEntry) bool { return slices.Equal(a, b) })
		messages := make(map[string]*core.Signal[string])
		pending := core.NewSignal(cx, false)
		problem := core.NewSignal(cx, "")
		validationMessage := core.NewSignal(cx, "")
		valid := func() bool {
			return w.gitInteractiveRebaseDialog == d && w.project.Get() == d.tree && d.tree.trusted.Get() && !w.closing.Get()
		}
		busy := func() bool { return pending.Get() || d.tree.git.busy.Get() }
		setEntry := func(hash string, update func(*workspace.GitInteractiveRebaseEntry)) {
			plan := slices.Clone(entries.Get())
			for i := range plan {
				if plan[i].Commit.Hash == hash {
					update(&plan[i])
					entries.Set(plan)
					return
				}
			}
		}
		moveEntry := func(hash string, delta int) {
			plan := slices.Clone(entries.Get())
			for i := range plan {
				if plan[i].Commit.Hash == hash && i+delta >= 0 && i+delta < len(plan) {
					plan[i], plan[i+delta] = plan[i+delta], plan[i]
					entries.Set(plan)
					return
				}
			}
		}
		currentPlan := func() []workspace.GitInteractiveRebaseEntry {
			plan := slices.Clone(entries.Get())
			for i := range plan {
				if plan[i].Action == workspace.GitRebaseReword {
					if message := messages[plan[i].Commit.Hash]; message != nil {
						plan[i].Message = message.Get()
					}
				}
			}
			return plan
		}
		validation := func() string {
			plan := currentPlan()
			firstKept := workspace.GitRebaseAction("")
			previousKept := false
			for _, entry := range plan {
				if entry.Action == workspace.GitRebaseDrop {
					continue
				}
				if firstKept == "" {
					firstKept = entry.Action
				}
				if entry.Action == workspace.GitRebaseSquash && !previousKept {
					return tr.GitInteractiveRebaseSquashFirst()
				}
				if (entry.Action == workspace.GitRebaseFixup || entry.Action == workspace.GitRebaseFixupReplace ||
					entry.Action == workspace.GitRebaseFixupEdit) && !previousKept {
					return tr.GitInteractiveRebaseFixupFirst()
				}
				if entry.Action == workspace.GitRebaseReword && entry.Message == "" {
					return tr.GitInteractiveRebaseRewordMessageRequired()
				}
				previousKept = true
			}
			if firstKept == "" {
				return tr.GitInteractiveRebaseKeptCommitRequired()
			}
			return ""
		}
		cx.Effect(func() {
			entries.Get()
			for _, message := range messages {
				message.Get()
			}
			validationMessage.Set(validation())
		})
		close := func() { w.closeGitInteractiveRebase(d) }
		start := func() {
			if busy() || !valid() || validation() != "" {
				return
			}
			plan := currentPlan()
			pending.Set(true)
			w.saveBeforeClose(w.allTabs(), func(clean bool) {
				pending.Set(false)
				if !clean || !valid() || busy() {
					return
				}
				problem.Set("")
				w.gitMutation(d.tree, func(ctx context.Context) error {
					return d.tree.root.GitInteractiveRebase(ctx, d.review, plan)
				}, func(err error) {
					w.syncProject(d.tree)
					var stash *workspace.GitUpdateStashError
					var conflict *workspace.GitOperationConflictError
					switch {
					case err == nil:
						close()
						w.notify(d.tree, icons.Info, tr.GitInteractiveRebaseFinished(), "")
					case errors.As(err, &stash):
						close()
						w.notify(d.tree, icons.Warning, tr.GitRebase(), w.gitError(stash.Cause))
						if stash.Conflicts || errors.As(stash.Cause, &conflict) {
							w.showGitConflicts(d.tree, "")
						}
					case errors.As(err, &conflict):
						close()
						w.showGitConflicts(d.tree, "")
					default:
						problem.Set(w.gitError(err))
					}
				})
			})
		}
		options := []ui.Option[workspace.GitRebaseAction]{
			{Value: workspace.GitRebasePick, Label: tr.GitRebasePick()},
			{Value: workspace.GitRebaseReword, Label: tr.GitRebaseReword()},
			{Value: workspace.GitRebaseEdit, Label: tr.GitRebaseEdit()},
			{Value: workspace.GitRebaseSquash, Label: tr.GitRebaseSquash()},
			{Value: workspace.GitRebaseFixup, Label: tr.GitRebaseFixup()},
			{Value: workspace.GitRebaseFixupReplace, Label: tr.GitRebaseFixupReplace()},
			{Value: workspace.GitRebaseFixupEdit, Label: tr.GitRebaseFixupEdit()},
			{Value: workspace.GitRebaseDrop, Label: tr.GitRebaseDrop()},
		}
		type rebaseRowKind struct {
			hash   string
			reword bool
		}
		innerList := core.List{
			Style:         core.Style{FlexGrow: 1, MinHeight: core.Pt(0), Padding: core.All(4)},
			EstimatedSize: 84, MaxCells: 64,
			Count: func() int { return len(entries.Get()) },
			Key:   func(i int) any { return entries.Get()[i].Commit.Hash },
			RowType: func(i int) any {
				plan := entries.Get()
				if i < 0 || i >= len(plan) {
					return rebaseRowKind{}
				}
				return rebaseRowKind{hash: plan[i].Commit.Hash, reword: plan[i].Action == workspace.GitRebaseReword}
			},
			Row: func(rowScope *core.Scope, listRow core.ListRow) core.Node {
				kind, _ := listRow.Type().(rebaseRowKind)
				entryAt := func() (workspace.GitInteractiveRebaseEntry, int, bool) {
					idx := listRow.Index()
					plan := entries.Get()
					if idx < 0 || idx >= len(plan) {
						return workspace.GitInteractiveRebaseEntry{}, -1, false
					}
					return plan[idx], idx, true
				}
				id := kind.hash
				if id == "" {
					if e, _, ok := entryAt(); ok {
						id = e.Commit.Hash
					}
				}
				selectAction := ui.Select[workspace.GitRebaseAction]{TestID: "git-rebase-plan.action." + id,
					LabelFunc: func() string {
						if e, _, ok := entryAt(); ok {
							return tr.GitInteractiveRebaseActionFor(e.Commit.Short)
						}
						return ""
					},
					Options: options,
					Value: func() workspace.GitRebaseAction {
						if e, _, ok := entryAt(); ok {
							return e.Action
						}
						return workspace.GitRebasePick
					},
					Disabled: busy,
					OnChange: func(action workspace.GitRebaseAction) {
						e, _, ok := entryAt()
						if !ok {
							return
						}
						hash := e.Commit.Hash
						if action == workspace.GitRebaseReword {
							if messages[hash] == nil {
								messages[hash] = core.NewSignal(cx, e.Commit.Message)
							} else {
								messages[hash].Set(e.Commit.Message)
							}
						}
						setEntry(hash, func(current *workspace.GitInteractiveRebaseEntry) {
							current.Action = action
							if action != workspace.GitRebaseReword {
								current.Message = current.Commit.Message
							}
						})
					}}
				controls := core.View{Style: row.Merge(core.Style{Gap: 4, FlexShrink: core.NoShrink}), Children: []core.Node{
					selectAction,
					ui.Button{TestID: "git-rebase-plan.move-up." + id, TextFunc: tr.GitInteractiveRebaseMoveUp, Size: ui.SizeSmall, Variant: ui.ButtonOutline,
						Disabled: func() bool { return busy() || listRow.Index() == 0 },
						OnPress: func() {
							if e, _, ok := entryAt(); ok {
								moveEntry(e.Commit.Hash, -1)
							}
						}},
					ui.Button{TestID: "git-rebase-plan.move-down." + id, TextFunc: tr.GitInteractiveRebaseMoveDown, Size: ui.SizeSmall, Variant: ui.ButtonOutline,
						Disabled: func() bool { return busy() || listRow.Index() >= len(entries.Get())-1 },
						OnPress: func() {
							if e, _, ok := entryAt(); ok {
								moveEntry(e.Commit.Hash, 1)
							}
						}},
				}}
				children := []core.Node{
					core.View{Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{
						core.Text{
							ContentFunc: func() string {
								if e, _, ok := entryAt(); ok {
									return e.Commit.Short
								}
								return ""
							},
							Style:     core.Style{FontFamily: "monospace", FlexShrink: core.NoShrink},
							StyleFunc: ui.Colored(role(rowScope, "textMuted")),
						},
						core.Text{
							ContentFunc: func() string {
								if e, _, ok := entryAt(); ok {
									return e.Commit.Subject
								}
								return ""
							},
							MaxLines: 1,
							Style:    core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1)},
						},
						controls,
					}},
				}
				if kind.reword {
					children = append(children, ui.Input{TestID: "git-rebase-plan.message." + id,
						LabelFunc: func() string {
							if e, _, ok := entryAt(); ok {
								return tr.GitInteractiveRebaseMessageFor(e.Commit.Short)
							}
							return ""
						},
						Value: func() string {
							if e, _, ok := entryAt(); ok {
								if msg := messages[e.Commit.Hash]; msg != nil {
									return msg.Get()
								}
								return e.Commit.Message
							}
							return ""
						},
						OnChange: func(v string) {
							if e, _, ok := entryAt(); ok {
								if msg := messages[e.Commit.Hash]; msg != nil {
									msg.Set(v)
								}
							}
						},
						Multiline: true, Disabled: busy, Style: core.Style{Height: core.Pt(78), MinWidth: core.Pt(0)}})
				}
				return core.View{
					TestIDFunc: func() string {
						if e, _, ok := entryAt(); ok {
							return "git-rebase-plan-row." + e.Commit.Hash
						}
						return "git-rebase-plan-row." + id
					},
					Style:     core.Style{Gap: 5, MinWidth: core.Pt(0), Padding: core.Symmetric(5, 8)},
					StyleFunc: func() core.Style { return core.Style{Color: ui.ColorsOf(rowScope).Now().Text} },
					Children:  children,
				}
			},
		}
		list := core.View{
			TestID:    "git-rebase-plan",
			LabelFunc: tr.GitInteractiveRebasePlan,
			Style:     core.Style{Height: core.Pt(420), MinHeight: core.Pt(140), CornerRadius: ui.RadiusControl},
			Children:  []core.Node{innerList},
		}
		dialog := ui.Dialog{TestID: gitInteractiveRebaseID, Open: func() bool { return true },
			TitleFunc:              func() string { return tr.GitInteractiveRebaseTitle(d.target.Short) },
			NoCloseOnBackdropPress: true,
			OnOpenChange: func(open bool, _ base.Reason) {
				if !open && !busy() {
					close()
				}
			},
			StyleFunc: func() core.Style {
				window := cx.Env().Window()
				return core.Style{Width: core.Pt(max(0, min(840, window.Width-32))), MaxHeight: core.Pt(max(0, window.Height-32)), Gap: 10}
			},
			Children: []core.Node{
				core.Text{Content: tr.GitInteractiveRebasePlan(), StyleFunc: ui.Colored(role(cx, "textMuted"))},
				core.Show{When: func() bool { return d.review.PublishedBranch() != "" }, Then: func(cx *core.Scope) core.Node {
					return core.Text{Content: tr.GitInteractiveRebasePublished(d.review.PublishedBranch()),
						StyleFunc: ui.Colored(role(cx, "warning"))}
				}},
				list,
				notice(cx, "git-rebase-plan.error", problem),
				notice(cx, "git-rebase-plan.validation", validationMessage),
			},
			Footer: []core.Node{
				ui.Button{Text: tr.Cancel(), Variant: ui.ButtonOutline, Disabled: busy, OnPress: close},
				ui.Button{TestID: "git-rebase-plan.start", Text: tr.GitInteractiveRebaseStart(),
					Disabled: func() bool { return busy() || !valid() || validation() != "" }, Busy: pending.Get,
					OnPress: start},
			},
		}
		return dialog
	}}
}
