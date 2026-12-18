package workbench

import (
	"context"
	"errors"
	"fmt"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) gitTagMenuActions(cx *core.Scope, dialog *gitBranchDialog, ref workspace.GitRef) []contextMenuItem {
	tr, tree := locales.For(cx), dialog.tree
	disabled := !tree.trusted.Get() || tree.git.busy.Get()
	items := []contextMenuItem{
		{},
		{label: tr.GitDeleteTag(), disabled: disabled, icon: icons.Delete, run: func() { w.deleteGitTag(dialog, ref) }},
	}
	var destinations []contextMenuItem
	for _, remote := range dialog.tagRemotes.Get() {
		destinations = append(destinations, contextMenuItem{
			label: tr.GitPushTagTo(remote.Name), disabled: disabled, icon: icons.GitPush, run: func() { w.pushGitTag(dialog, ref, remote) },
		})
	}
	if len(destinations) != 0 {
		items = append(items, contextMenuItem{})
		if len(destinations) >= 6 {
			items = append(items, contextMenuItem{label: tr.GitPushTag(), children: destinations})
		} else {
			items = append(items, destinations...)
		}
	}
	return items
}

func (w *workbench) currentGitTagMenu(d *gitBranchDialog) bool {
	return w.project.Get() == d.tree && w.branchDialog == d && w.openDialog.Get() == gitBranchesID &&
		!w.closing.Get() && d.tree.trusted.Get() && !d.tree.git.busy.Get()
}

func (w *workbench) pushGitTag(d *gitBranchDialog, tag workspace.GitRef, remote workspace.GitTagRemote) {
	if !w.currentGitTagMenu(d) {
		return
	}
	tree, tr := d.tree, locales.For(w.cx)
	w.gitMutation(tree, func(ctx context.Context) error {
		return tree.root.GitPushTag(ctx, tag, remote)
	}, func(err error) {
		if err == nil {
			w.openDialog.Set("")
			w.notify(tree, icons.Info, tr.GitPushedTag(tag.Name, remote.Name), "")
		}
	})
}

func (w *workbench) deleteGitTag(d *gitBranchDialog, tag workspace.GitRef) {
	if !w.currentGitTagMenu(d) {
		return
	}
	tree, tr, remotes := d.tree, locales.For(w.cx), d.tagRemotes.Get()
	w.gitMutation(tree, func(ctx context.Context) error { return tree.root.GitDeleteTag(ctx, tag) }, func(err error) {
		if err != nil {
			return
		}
		w.openDialog.Set("")
		unavailable := func() bool {
			return w.project.Get() != tree || !tree.trusted.Get() || tree.git.busy.Get() || w.closing.Get()
		}
		var noticeID uint64
		actions := []notificationAction{{label: tr.GitRestoreTag(), disabled: unavailable, run: func() {
			if unavailable() {
				return
			}
			w.gitMutation(tree, func(ctx context.Context) error { return tree.root.GitRestoreTag(ctx, tag) }, func(err error) {
				if err != nil {
					w.notify(tree, icons.Warning, tr.GitRestoreTag(), w.gitError(err))
					return
				}
				tree.notifications.dismiss(noticeID, true)
				w.notify(tree, icons.Info, tr.GitRestoredTag(tag.Name), "")
			})
		}}}
		if len(remotes) > 0 {
			label := tr.GitDeleteTagOnRemotes()
			if len(remotes) == 1 {
				label = tr.GitDeleteTagOnRemote()
			}
			actions = append(actions, notificationAction{label: label, disabled: unavailable, run: func() {
				w.deleteTagOnRemotes(tree, tag, remotes, label, unavailable)
			}})
		}
		noticeID = w.notify(tree, icons.Info, tr.GitDeletedTag(tag.Name), "", actions...)
	})
}

func (w *workbench) deleteTagOnRemotes(tree *projectTree, tag workspace.GitRef, remotes []workspace.GitTagRemote, label string, unavailable func() bool) {
	if unavailable() {
		return
	}
	tr := locales.For(w.cx)
	w.gitMutation(tree, func(ctx context.Context) error {
		var failures []error
		for _, remote := range remotes {
			if ctx.Err() != nil {
				return errors.Join(append(failures, ctx.Err())...)
			}
			if err := tree.root.GitDeleteRemoteTag(ctx, tag, remote); err != nil {
				failures = append(failures, fmt.Errorf("%s: %w", remote.Name, err))
			}
		}
		return errors.Join(failures...)
	}, func(err error) {
		if err != nil {
			w.notify(tree, icons.Warning, label, w.gitError(err))
			return
		}
		w.notify(tree, icons.Info, tr.GitDeletedTagOnRemotes(tag.Name), "")
	})
}
