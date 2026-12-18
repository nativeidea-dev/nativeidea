package workspace

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"strings"
)

var ErrGitDropNotOnBranch = errors.New("all selected commits must be on the current branch")
var ErrGitDropLastCommit = errors.New("at least one commit of the branch must be kept")
var ErrGitDropDetached = errors.New("check out a branch before dropping commits")

type GitProtectedHistoryError struct{ Branch string }

func (e *GitProtectedHistoryError) Error() string {
	return "the commit has already been pushed to " + e.Branch
}

type GitDropReview struct {
	project            *project
	state              GitConflictContext
	oldest, base, plan string
	published          string
}

func (r GitDropReview) PublishedBranch() string { return r.published }

func (f *Folder) GitReviewDropCommits(ctx context.Context, commits []string) (GitDropReview, error) {
	var review GitDropReview
	if len(commits) == 0 {
		return review, fs.ErrInvalid
	}
	wanted := make(map[string]bool, len(commits))
	for _, hash := range commits {
		if !fullGitHash(hash) || wanted[hash] {
			return review, fs.ErrInvalid
		}
		wanted[hash] = true
	}
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	if err := f.RequireTrust(); err != nil {
		return review, err
	}
	if err := f.checkGitRoot(ctx); err != nil {
		return review, err
	}
	head, err := f.GitHead(ctx)
	if err != nil {
		return review, err
	}
	if head.Branch == "" {
		return review, ErrGitDropDetached
	}
	state, err := f.readGitConflictContext(ctx)
	if err != nil {
		return review, err
	}
	if err = f.checkGitIntegration(ctx, state); err != nil {
		return review, err
	}
	if !fullGitHash(state.head) || head.Branch != state.Yours {
		return review, ErrGitRefChanged
	}
	history, err := f.git(ctx, "", "rev-list", "--first-parent", "--parents", state.head, "--")
	if err != nil {
		return review, err
	}
	var entries []string
	var oldest, base string
	for line := range strings.SplitSeq(strings.TrimSpace(history), "\n") {
		parents := strings.Fields(line)
		if len(parents) == 0 || !fullGitHash(parents[0]) {
			return review, fs.ErrInvalid
		}
		if len(parents) > 2 {
			return review, ErrGitMergeMainline
		}
		hash := parents[0]
		action := "pick"
		if wanted[hash] {
			action = "drop"
			delete(wanted, hash)
		}
		entries = append(entries, action+" "+hash)
		if len(wanted) == 0 {
			oldest = hash
			if len(parents) == 2 {
				base = parents[1]
				if !fullGitHash(base) {
					return review, fs.ErrInvalid
				}
			}
			break
		}
	}
	if oldest == "" {
		return review, ErrGitDropNotOnBranch
	}
	if base == "" && len(entries) == len(commits) {
		return review, ErrGitDropLastCommit
	}
	published, err := f.gitDropPublishedBranch(ctx, oldest)
	if err != nil {
		return review, err
	}
	var plan strings.Builder
	for i := len(entries) - 1; i >= 0; i-- {
		plan.WriteString(entries[i])
		plan.WriteByte('\n')
	}
	return GitDropReview{project: f.project, state: state, oldest: oldest, base: base, plan: plan.String(), published: published}, nil
}

func (f *Folder) gitDropPublishedBranch(ctx context.Context, oldest string) (string, error) {
	refs, err := f.git(ctx, "", "for-each-ref", "--contains="+oldest, "--format=%(refname)", "refs/remotes")
	if err != nil {
		return "", err
	}
	settings := f.gitSettings(ctx)
	for ref := range strings.SplitSeq(strings.TrimSpace(refs), "\n") {
		name := strings.TrimPrefix(ref, "refs/remotes/")
		_, branch, remote := strings.Cut(name, "/")
		if remote && settings.ProtectsBranch(branch) {
			return "", &GitProtectedHistoryError{Branch: name}
		}
	}
	upstream, err := f.git(ctx, "", "rev-parse", "--symbolic-full-name", "@{upstream}")
	if err != nil {
		return "", ctx.Err()
	}
	upstream = strings.TrimSpace(upstream)
	for ref := range strings.SplitSeq(strings.TrimSpace(refs), "\n") {
		if ref != "" && ref == upstream {
			return strings.TrimPrefix(upstream, "refs/remotes/"), nil
		}
	}
	return "", nil
}

func (f *Folder) GitDropCommits(ctx context.Context, review GitDropReview) error {
	if review.project != f.project || review.plan == "" {
		return fs.ErrInvalid
	}
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	if err := f.checkGitIntegration(ctx, review.state); err != nil {
		return err
	}
	if published, err := f.gitDropPublishedBranch(ctx, review.oldest); err != nil || published != review.published {
		return errors.Join(ErrGitRefChanged, err)
	}
	plan, err := os.CreateTemp("", "nativeidea-rebase-")
	if err != nil {
		return err
	}
	defer os.Remove(plan.Name())
	_, writeErr := plan.WriteString(review.plan)
	if err = errors.Join(writeErr, plan.Close()); err != nil {
		return err
	}
	args := []string{"rebase", "--interactive", "--no-autostash", "--no-autosquash", "--no-update-refs", "--no-rebase-merges", "--reapply-cherry-picks"}
	if review.base == "" {
		args = append(args, "--root")
	} else {
		args = append(args, review.base)
	}
	// Git passes the todo path as the editor's argument. The shell command
	// stays fixed, and the plan contains only validated object IDs and verbs.
	env := []string{"GIT_EDITOR=true", `GIT_SEQUENCE_EDITOR=sh -c 'cat "$NATIVEIDEA_REBASE_PLAN" > "$1"' nativeidea`,
		"NATIVEIDEA_REBASE_PLAN=" + plan.Name()}
	return f.runGitRebase(ctx, args, env)
}
