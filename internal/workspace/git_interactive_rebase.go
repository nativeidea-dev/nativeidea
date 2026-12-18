package workspace

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

var ErrGitInteractiveRebaseNotOnBranch = errors.New("the selected commit is not on the current branch")
var ErrGitInteractiveRebaseStopped = errors.New("the interactive rebase stopped for editing")

const gitInteractiveRebaseMessageDirectory = "nativeidea-rebase-messages"

type GitRebaseAction string

const (
	GitRebasePick         GitRebaseAction = "pick"
	GitRebaseReword       GitRebaseAction = "reword"
	GitRebaseEdit         GitRebaseAction = "edit"
	GitRebaseSquash       GitRebaseAction = "squash"
	GitRebaseFixup        GitRebaseAction = "fixup"
	GitRebaseFixupReplace GitRebaseAction = "fixup-replace"
	GitRebaseFixupEdit    GitRebaseAction = "fixup-edit"
	GitRebaseDrop         GitRebaseAction = "drop"
)

type GitInteractiveRebaseCommit struct {
	Hash, Short, Author, Subject, Message string
}

type GitInteractiveRebaseEntry struct {
	Commit  GitInteractiveRebaseCommit
	Action  GitRebaseAction
	Message string
}

type GitInteractiveRebaseReview struct {
	project   *project
	state     GitConflictContext
	oldest    string
	base      string
	published string
	commits   []GitInteractiveRebaseCommit
}

func (r GitInteractiveRebaseReview) PublishedBranch() string { return r.published }

func (r GitInteractiveRebaseReview) InitialPlan() []GitInteractiveRebaseEntry {
	entries := make([]GitInteractiveRebaseEntry, len(r.commits))
	for i, commit := range r.commits {
		entries[i] = GitInteractiveRebaseEntry{Commit: commit, Action: GitRebasePick, Message: commit.Message}
	}
	return gitAutosquashInteractivePlan(entries)
}

func (f *Folder) GitReviewInteractiveRebase(ctx context.Context, target string) (GitInteractiveRebaseReview, error) {
	var review GitInteractiveRebaseReview
	if !fullGitHash(target) {
		return review, fs.ErrInvalid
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
	var newestFirst []string
	var base string
	found := false
	for line := range strings.SplitSeq(strings.TrimSpace(history), "\n") {
		parents := strings.Fields(line)
		if len(parents) == 0 || !fullGitHash(parents[0]) {
			return review, fs.ErrInvalid
		}
		if len(parents) > 2 {
			return review, ErrGitMergeMainline
		}
		newestFirst = append(newestFirst, parents[0])
		if parents[0] == target {
			found = true
			if len(parents) == 2 {
				base = parents[1]
				if !fullGitHash(base) {
					return review, fs.ErrInvalid
				}
			}
			break
		}
	}
	if !found {
		return review, ErrGitInteractiveRebaseNotOnBranch
	}
	slices.Reverse(newestFirst)
	commits, err := f.gitInteractiveRebaseCommits(ctx, newestFirst)
	if err != nil {
		return review, err
	}
	published, err := f.gitDropPublishedBranch(ctx, target)
	if err != nil {
		return review, err
	}
	return GitInteractiveRebaseReview{
		project: f.project, state: state, oldest: target, base: base, published: published, commits: commits,
	}, nil
}

func (f *Folder) gitInteractiveRebaseCommits(ctx context.Context, hashes []string) ([]GitInteractiveRebaseCommit, error) {
	args := []string{"log", "--no-walk=unsorted", "--encoding=UTF-8", "-z",
		"--format=%H%x00%h%x00%an%x00%s%x00%B%x00", "--end-of-options"}
	args = append(args, hashes...)
	args = append(args, "--")
	output, err := f.git(ctx, "", args...)
	if err != nil {
		return nil, err
	}
	fields := strings.Split(output, "\x00")
	commits := make([]GitInteractiveRebaseCommit, 0, len(hashes))
	for i := 0; i < len(fields); {
		if fields[i] == "" {
			i++
			continue
		}
		if i+4 >= len(fields) {
			return nil, fs.ErrInvalid
		}
		commit := GitInteractiveRebaseCommit{
			Hash: fields[i], Short: fields[i+1], Author: fields[i+2], Subject: fields[i+3],
			Message: strings.TrimRight(fields[i+4], "\n"),
		}
		if !fullGitHash(commit.Hash) {
			return nil, fs.ErrInvalid
		}
		commits = append(commits, commit)
		i += 5
	}
	if len(commits) != len(hashes) {
		return nil, fs.ErrInvalid
	}
	return commits, nil
}

func gitAutosquashInteractivePlan(entries []GitInteractiveRebaseEntry) []GitInteractiveRebaseEntry {
	if len(entries) < 2 {
		return entries
	}
	moved := make(map[string][]GitInteractiveRebaseEntry)
	rootOf := make(map[string]string)
	skipped := make(map[string]bool)
	for i, entry := range entries {
		marker, target, ok := strings.Cut(entry.Commit.Subject, "! ")
		if !ok || (marker != "fixup" && marker != "squash" && marker != "amend") {
			continue
		}
		var targetCommit GitInteractiveRebaseCommit
		for _, candidate := range entries[:i] {
			if candidate.Commit.Subject == target || len(target) >= 4 && strings.HasPrefix(candidate.Commit.Hash, target) {
				targetCommit = candidate.Commit
				break
			}
		}
		if targetCommit.Hash == "" {
			continue
		}
		root := rootOf[targetCommit.Hash]
		if root == "" {
			root = targetCommit.Hash
		}
		entry.Action = GitRebaseFixup
		if marker == "squash" {
			entry.Action = GitRebaseSquash
		} else if marker == "amend" {
			entry.Action = GitRebaseFixupReplace
		}
		moved[root] = append(moved[root], entry)
		rootOf[entry.Commit.Hash] = root
		skipped[entry.Commit.Hash] = true
	}
	ordered := make([]GitInteractiveRebaseEntry, 0, len(entries))
	for _, entry := range entries {
		if skipped[entry.Commit.Hash] {
			continue
		}
		ordered = append(ordered, entry)
		ordered = append(ordered, moved[entry.Commit.Hash]...)
	}
	return ordered
}

func (f *Folder) GitInteractiveRebase(ctx context.Context, review GitInteractiveRebaseReview, plan []GitInteractiveRebaseEntry) error {
	if review.project != f.project || len(plan) != len(review.commits) || !validGitInteractiveRebasePlan(plan, review.commits) {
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
	gitDirectory, err := f.git(ctx, "", "rev-parse", "--absolute-git-dir")
	if err != nil {
		return err
	}
	gitDirectory = strings.TrimSpace(gitDirectory)
	temporary, err := os.MkdirTemp("", "nativeidea-rebase-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(temporary)
	planPath := filepath.Join(temporary, "todo")
	var todo strings.Builder
	for _, entry := range plan {
		action := string(entry.Action)
		switch entry.Action {
		case GitRebaseFixupReplace:
			action = "fixup -C"
		case GitRebaseFixupEdit:
			action = "fixup -c"
		}
		todo.WriteString(action)
		todo.WriteByte(' ')
		todo.WriteString(entry.Commit.Hash)
		todo.WriteByte('\n')
	}
	if err = os.WriteFile(planPath, []byte(todo.String()), 0600); err != nil {
		return err
	}
	messageSource := ""
	for _, entry := range plan {
		if entry.Action != GitRebaseReword {
			continue
		}
		if messageSource == "" {
			messageSource = filepath.Join(temporary, "messages")
			if err = os.Mkdir(messageSource, 0700); err != nil {
				return err
			}
		}
		if err = os.WriteFile(filepath.Join(messageSource, entry.Commit.Hash), []byte(entry.Message+"\n"), 0600); err != nil {
			return err
		}
	}
	messageState := filepath.Join(gitDirectory, gitInteractiveRebaseMessageDirectory)
	args := []string{"rebase", "--interactive", "--no-autostash", "--no-autosquash", "--no-update-refs", "--no-rebase-merges", "--reapply-cherry-picks"}
	if review.base == "" {
		args = append(args, "--root")
	} else {
		args = append(args, review.base)
	}
	environment := []string{
		"GIT_EDITOR=" + gitInteractiveRebaseEditor,
		"GIT_SEQUENCE_EDITOR=" + gitInteractiveRebaseSequenceEditor,
		"NATIVEIDEA_GIT_DIR=" + filepath.ToSlash(gitDirectory),
		"NATIVEIDEA_REBASE_PLAN=" + filepath.ToSlash(planPath),
		"NATIVEIDEA_REBASE_MESSAGE_SOURCE=" + filepath.ToSlash(messageSource),
		"NATIVEIDEA_REBASE_MESSAGES=" + filepath.ToSlash(messageState),
	}
	err = f.runGitRebase(ctx, args, environment)
	f.cleanupGitInteractiveRebaseMessages(ctx)
	return err
}

func (f *Folder) cleanupGitInteractiveRebaseMessages(ctx context.Context) {
	state, err := f.readGitConflictContext(ctx)
	if err != nil || state.Operation == "rebase" {
		return
	}
	directory, err := f.git(ctx, "", "rev-parse", "--absolute-git-dir")
	if err != nil {
		return
	}
	_ = os.RemoveAll(filepath.Join(strings.TrimSpace(directory), gitInteractiveRebaseMessageDirectory))
}

func validGitInteractiveRebasePlan(plan []GitInteractiveRebaseEntry, original []GitInteractiveRebaseCommit) bool {
	if len(plan) == 0 {
		return false
	}
	known := make(map[string]GitInteractiveRebaseCommit, len(original))
	for _, commit := range original {
		known[commit.Hash] = commit
	}
	seen := make(map[string]bool, len(plan))
	var first GitRebaseAction
	previousKept := false
	for _, entry := range plan {
		commit, exists := known[entry.Commit.Hash]
		if !exists || seen[entry.Commit.Hash] || entry.Commit != commit {
			return false
		}
		seen[entry.Commit.Hash] = true
		switch entry.Action {
		case GitRebasePick, GitRebaseReword, GitRebaseEdit, GitRebaseSquash, GitRebaseFixup,
			GitRebaseFixupReplace, GitRebaseFixupEdit, GitRebaseDrop:
		default:
			return false
		}
		if entry.Action == GitRebaseDrop {
			continue
		}
		if first == "" {
			first = entry.Action
		}
		if (entry.Action == GitRebaseSquash || isGitInteractiveRebaseFixup(entry.Action)) && !previousKept {
			return false
		}
		if entry.Action == GitRebaseReword && strings.TrimSpace(entry.Message) == "" {
			return false
		}
		if entry.Action != GitRebaseReword && entry.Message != entry.Commit.Message {
			return false
		}
		previousKept = true
	}
	return len(seen) == len(known) && first != "" && first != GitRebaseSquash && !isGitInteractiveRebaseFixup(first)
}

func isGitInteractiveRebaseFixup(action GitRebaseAction) bool {
	return action == GitRebaseFixup || action == GitRebaseFixupReplace || action == GitRebaseFixupEdit
}

const gitInteractiveRebaseEditor = `sh -c 'action=""; commit=""; while IFS=" " read -r next_action next_commit rest; do action="$next_action"; commit="$next_commit"; done < "$NATIVEIDEA_GIT_DIR/rebase-merge/done"; [ "$action" = reword ] || exit 0; message="$NATIVEIDEA_REBASE_MESSAGES/$commit"; cat "$message" > "$1"' nativeidea`

const gitInteractiveRebaseSequenceEditor = `sh -c 'state_dir="$NATIVEIDEA_REBASE_MESSAGES"; rm -rf "$state_dir" || exit 1; if [ -n "$NATIVEIDEA_REBASE_MESSAGE_SOURCE" ]; then umask 077; mkdir -p "$state_dir" || exit 1; for message in "$NATIVEIDEA_REBASE_MESSAGE_SOURCE/"*; do [ -f "$message" ] || continue; cp "$message" "$state_dir/${message##*/}" || exit 1; done; fi; cat "$NATIVEIDEA_REBASE_PLAN" > "$1"' nativeidea`
