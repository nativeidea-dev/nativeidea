package workbench

import (
	"context"
	"errors"
	"slices"
	"strconv"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func gitCommitHashes(commits []workspace.GitCommit) []string {
	hashes := make([]string, 0, len(commits))
	for _, commit := range commits {
		hashes = append(hashes, commit.Hash)
	}
	return hashes
}

func (w *workbench) canApplyGitLogCommits(tree *projectTree, commits []workspace.GitCommit) bool {
	if w.project.Get() != tree || w.openDialog.Get() != "" || w.closing.Get() || !tree.trusted.Get() ||
		tree.git.busy.Get() || tree.git.head.Get() == nil || len(commits) == 0 || slices.ContainsFunc(commits, func(commit workspace.GitCommit) bool {
		return commit.Hash == "" || len(commit.Parents) > 1
	}) {
		return false
	}
	state := tree.git.conflicts.Get()
	return !state.context.InProgress() && state.unresolved == 0
}

func (w *workbench) applyGitLogCommits(tree *projectTree, commits []workspace.GitCommit, operation workspace.GitCommitOperation) {
	if !w.canApplyGitLogCommits(tree, commits) {
		return
	}
	hashes := gitCommitHashes(commits)
	if operation == workspace.GitCherryPick {
		slices.Reverse(hashes)
	}
	head := *tree.git.head.Get()
	w.saveBeforeClose(w.allTabs(), func(clean bool) {
		if !clean || !w.canApplyGitLogCommits(tree, commits) {
			return
		}
		var empty int
		createEmpty := tree.root.GitSettings().CreateEmptyCherryPick
		w.gitMutation(tree, func(ctx context.Context) error {
			var err error
			empty, err = tree.root.GitApplyCommits(ctx, head, hashes, operation)
			return err
		}, func(err error) {
			w.syncProject(tree)
			tr := locales.For(w.cx)
			title, failure := tr.GitCherryPickedCommits(strconv.Itoa(len(commits))), tr.GitCherryPickFailed()
			if operation == workspace.GitRevertCommit {
				title, failure = tr.GitRevertedCommits(strconv.Itoa(len(commits))), tr.GitRevertFailed()
			}
			if len(commits) == 1 {
				commit := commits[0]
				title = tr.GitCherryPicked(commit.Short, commit.Subject)
				if operation == workspace.GitRevertCommit {
					title = tr.GitReverted(commit.Short, commit.Subject)
				}
			}
			var conflict *workspace.GitOperationConflictError
			switch {
			case err == nil:
				detail := ""
				if empty > 0 {
					if createEmpty {
						detail = tr.SettingsGitEmptyCreated(strconv.Itoa(empty))
					} else {
						detail = tr.SettingsGitEmptySkipped(strconv.Itoa(empty))
						title = tr.SettingsGitCherryPickCompleted()
						if applied := len(commits) - empty; applied > 0 {
							title = tr.GitCherryPickedCommits(strconv.Itoa(applied))
						}
					}
				}
				w.notify(tree, icons.Info, title, detail)
			case errors.As(err, &conflict):
				tree.git.errorMessage.Set("")
				w.showGitConflicts(tree, "")
			default:
				w.notify(tree, icons.Warning, failure, w.gitError(err))
			}
		})
	})
}
