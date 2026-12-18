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
		list := ui.List{TestID: "git-rebase-plan", Label: tr.GitInteractiveRebasePlan(), Style: core.Style{Height: core.Pt(420), MinHeight: core.Pt(140)},
			EstimatedSize: 84, Count: func() int { return len(entries.Get()) },
			Key:      func(i int) any { return entries.Get()[i].Commit.Hash },
			RowLabel: func(i int) string { return entries.Get()[i].Commit.Subject },
			RowStyle: core.Style{Padding: core.Symmetric(5, 8), AlignItems: core.AlignStart},
			Row: func(rowScope *core.Scope, listRow core.ListRow) core.Node {
				return core.Dynamic(func(rowScope *core.Scope) core.Node {
					index := listRow.Index()
					plan := entries.Get()
					if index < 0 || index >= len(plan) {
						return nil
					}
					entry := plan[index]
					id := entry.Commit.Hash
					selectAction := ui.Select[workspace.GitRebaseAction]{TestID: "git-rebase-plan.action." + id,
						LabelFunc: func() string { return tr.GitInteractiveRebaseActionFor(entry.Commit.Short) }, Options: options,
						Value: func() workspace.GitRebaseAction { return entry.Action }, Disabled: busy,
						OnChange: func(action workspace.GitRebaseAction) {
							if action == workspace.GitRebaseReword {
								if messages[id] == nil {
									messages[id] = core.NewSignal(cx, entry.Commit.Message)
								} else {
									messages[id].Set(entry.Commit.Message)
								}
							}
							setEntry(id, func(current *workspace.GitInteractiveRebaseEntry) {
								current.Action = action
								if action != workspace.GitRebaseReword {
									current.Message = current.Commit.Message
								}
							})
						}}
					controls := core.View{Style: row.Merge(core.Style{Gap: 4, FlexShrink: core.NoShrink}), Children: []core.Node{
						selectAction,
						ui.Button{TestID: "git-rebase-plan.move-up." + id, Text: tr.GitInteractiveRebaseMoveUp(), Size: ui.SizeSmall, Variant: ui.ButtonOutline,
							Disabled: func() bool { return busy() || index == 0 }, OnPress: func() { moveEntry(id, -1) }},
						ui.Button{TestID: "git-rebase-plan.move-down." + id, Text: tr.GitInteractiveRebaseMoveDown(), Size: ui.SizeSmall, Variant: ui.ButtonOutline,
							Disabled: func() bool { return busy() || index == len(entries.Get())-1 }, OnPress: func() { moveEntry(id, 1) }},
					}}
					children := []core.Node{
						core.View{Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{
							core.Text{Content: entry.Commit.Short, Style: core.Style{FontFamily: "monospace", FlexShrink: core.NoShrink},
								StyleFunc: ui.Colored(role(rowScope, "textMuted"))},
							core.Text{Content: entry.Commit.Subject, MaxLines: 1, Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1)}},
							controls,
						}},
					}
					if entry.Action == workspace.GitRebaseReword {
						message := messages[id]
						children = append(children, ui.Input{TestID: "git-rebase-plan.message." + id,
							LabelFunc: func() string { return tr.GitInteractiveRebaseMessageFor(entry.Commit.Short) },
							Value:     message.Get, OnChange: message.Set,
							Multiline: true, Disabled: busy, Style: core.Style{Height: core.Pt(78), MinWidth: core.Pt(0)}})
					}
					return core.View{TestID: "git-rebase-plan-row." + id, Style: core.Style{Gap: 5, MinWidth: core.Pt(0)}, Children: children}
				})
			},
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
