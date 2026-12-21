package workbench

import (
	"context"
	"errors"
	"maps"
	"slices"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type gitCheckoutReview struct {
	target        workspace.GitRef
	revision      string
	revisionLabel string
	problem       *workspace.GitLocalChangesProblem
	updated       bool
}

func (w *workbench) checkoutGitBranch(d *gitBranchDialog, target workspace.GitRef, mode workspace.GitCheckoutMode) {
	tree := d.tree
	current := func() bool {
		return w.branchDialog == d && w.project.Get() == tree && tree.trusted.Get() &&
			!tree.git.busy.Get() && !w.closing.Get()
	}
	if !current() || d.saving {
		return
	}
	prior := d.checkout.Get()
	d.saving = true
	w.saveBeforeClose(w.allTabs(), func(clean bool) {
		d.saving = false
		if !clean || !current() {
			return
		}
		previousBranch := ""
		if head := tree.git.head.Get(); head != nil {
			previousBranch = head.Branch
		}
		w.gitMutation(tree, func(ctx context.Context) error {
			if prior == nil {
				return tree.root.GitCheckout(ctx, target)
			}
			return tree.root.GitCheckoutReviewed(ctx, target, mode, prior.problem)
		}, func(err error) {
			if w.branchDialog != d {
				return
			}
			var review *workspace.GitLocalChangesProblem
			var restore *workspace.GitCheckoutRestoreError
			tr := locales.For(w.cx)
			switch {
			case err == nil:
				if previousBranch != "" && previousBranch != target.Name {
					w.recordRecentGitBranch(tree.root.Path, previousBranch)
				}
				w.openDialog.Set("")
				w.syncProject(tree)
				w.notify(tree, icons.Info, tr.GitCheckedOut(target.Name), "")
			case errors.As(err, &review):
				tree.git.errorMessage.Set("")
				d.checkout.Set(&gitCheckoutReview{target: target, problem: review, updated: prior != nil})
			case errors.As(err, &restore):
				if previousBranch != "" && previousBranch != target.Name {
					w.recordRecentGitBranch(tree.root.Path, previousBranch)
				}
				d.checkout.Set(nil)
				tree.git.errorMessage.Set("")
				w.openDialog.Set("")
				w.syncProject(tree)
				w.notify(tree, icons.Warning, tr.GitCheckoutStashSaved(restore.Stash), w.reason(restore.Cause))
				if restore.Conflicts {
					w.showGitConflicts(tree, restore.Stash)
				}
			}
		})
	})
}

func (w *workbench) checkoutGitRevision(d *gitBranchDialog, rev, label string, mode workspace.GitCheckoutMode) {
	tree := d.tree
	current := func() bool {
		return w.branchDialog == d && w.project.Get() == tree && tree.trusted.Get() &&
			!tree.git.busy.Get() && !w.closing.Get()
	}
	if !current() || d.saving {
		return
	}
	prior := d.checkout.Get()
	d.saving = true
	w.saveBeforeClose(w.allTabs(), func(clean bool) {
		d.saving = false
		if !clean || !current() {
			return
		}
		previousBranch := ""
		if head := tree.git.head.Get(); head != nil {
			previousBranch = head.Branch
		}
		var reviewed *workspace.GitLocalChangesProblem
		if prior != nil {
			reviewed = prior.problem
		}
		w.gitMutation(tree, func(ctx context.Context) error {
			return tree.root.GitCheckoutRevision(ctx, rev, mode, reviewed)
		}, func(err error) {
			if w.branchDialog != d {
				return
			}
			var review *workspace.GitLocalChangesProblem
			var restore *workspace.GitCheckoutRestoreError
			tr := locales.For(w.cx)
			switch {
			case err == nil:
				if previousBranch != "" {
					w.recordRecentGitBranch(tree.root.Path, previousBranch)
				}
				w.openDialog.Set("")
				w.syncProject(tree)
				w.notify(tree, icons.Info, tr.GitCheckedOutDetached(label), "")
			case errors.Is(err, workspace.ErrGitRevisionNotFound):
				tree.git.errorMessage.Set(tr.GitRevisionNotFound())
			case errors.As(err, &review):
				tree.git.errorMessage.Set("")
				d.checkout.Set(&gitCheckoutReview{revision: rev, revisionLabel: label, problem: review, updated: prior != nil})
			case errors.As(err, &restore):
				if previousBranch != "" {
					w.recordRecentGitBranch(tree.root.Path, previousBranch)
				}
				d.checkout.Set(nil)
				tree.git.errorMessage.Set("")
				w.openDialog.Set("")
				w.syncProject(tree)
				w.notify(tree, icons.Warning, tr.GitCheckoutStashSaved(restore.Stash), w.reason(restore.Cause))
				if restore.Conflicts {
					w.showGitConflicts(tree, restore.Stash)
				}
			}
		})
	})
}

func (w *workbench) gitCheckoutReviewView(cx *core.Scope, d *gitBranchDialog, review *gitCheckoutReview, cancel func()) core.Node {
	tr := locales.For(cx)
	problem, tree := review.problem, d.tree
	files := make(map[string]workspace.GitChange)
	for _, change := range problem.Changes {
		files[change.Path] = change
	}
	rowFiles := slices.Clone(problem.Files)
	for _, name := range slices.Sorted(maps.Keys(files)) {
		if !slices.Contains(problem.Files, name) {
			rowFiles = append(rowFiles, name)
		}
	}
	busy := func() bool { return tree.git.busy.Get() || !tree.trusted.Get() }
	return core.View{TestID: "git-checkout-review", Style: core.Style{Height: core.Pt(450), MaxHeight: core.Pct(100), Padding: core.All(14), Gap: 8}, Children: []core.Node{
		core.Text{Role: core.RoleHeader, Content: tr.GitCheckoutProblem(), Style: core.Style{FontWeight: ui.Semibold}},
		core.Text{TestID: "git-checkout-overwrite", Content: tr.GitCheckoutWouldOverwrite()},
		core.Text{Content: tr.GitSmartCheckoutHelp(), StyleFunc: ui.Colored(role(cx, "textMuted"))},
		core.Show{When: func() bool { return review.updated }, Then: func(*core.Scope) core.Node {
			return core.Text{Role: core.RoleStatus, TestID: "git-checkout.updated", Content: tr.GitCheckoutReviewUpdated()}
		}},
		w.gitLocalChangesPreview(cx, tree, "git-checkout", problem.Head, rowFiles, files),
		core.View{Style: row.Merge(core.Style{Gap: 8, Wrap: core.Wrap}), Children: []core.Node{
			base.Button{TestID: "git-checkout.force", Label: tr.GitForceCheckout(), Disabled: busy,
				Tooltip:   core.Text{Content: tr.GitForceCheckoutHelp()},
				Style:     row.Merge(core.Style{Height: core.Pt(28), CornerRadius: 4, Padding: core.Symmetric(0, 10)}),
				StyleFunc: func() core.Style { return hoverStyle(cx).Merge(core.Style{Color: cx.Palette().Danger}) },
				OnPress: func(core.PressEvent) {
					if review.revision != "" {
						w.checkoutGitRevision(d, review.revision, review.revisionLabel, workspace.GitCheckoutForce)
						return
					}
					w.checkoutGitBranch(d, review.target, workspace.GitCheckoutForce)
				},
				Children:  []core.Node{core.Text{Content: tr.GitForceCheckout()}}},
			core.View{Style: fill},
			ui.Button{TestID: "git-checkout.cancel", Text: tr.DontGitCheckout(), Variant: ui.ButtonOutline,
				Disabled: tree.git.busy.Get, OnPress: cancel},
			ui.Button{TestID: "git-checkout.smart", Text: tr.GitSmartCheckout(), Variant: ui.ButtonPrimary,
				Disabled: busy, OnPress: func() {
					if review.revision != "" {
						w.checkoutGitRevision(d, review.revision, review.revisionLabel, workspace.GitCheckoutSmart)
						return
					}
					w.checkoutGitBranch(d, review.target, workspace.GitCheckoutSmart)
				}},
		}},
	}}
}
