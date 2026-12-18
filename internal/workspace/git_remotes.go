package workspace

import (
	"context"
	"errors"
	"io/fs"
	"slices"
	"strings"
	"time"
	"unicode"
)

var ErrGitRemoteChanged = errors.New("the Git remote changed after review")

type GitRemote struct {
	Name, URL string
}

func ValidGitRemoteName(name string) bool {
	return ValidGitBranchName(name) && !strings.HasSuffix(name, "/HEAD")
}

func ValidGitRemoteURL(url string) bool {
	return url != "" && !strings.HasPrefix(url, "-") && !strings.ContainsFunc(url, unicode.IsControl)
}

func (f *Folder) GitRemotes(ctx context.Context) ([]GitRemote, error) {
	if err := f.checkGitRoot(ctx); err != nil {
		return nil, err
	}
	names, err := f.git(ctx, "", "remote")
	if err != nil {
		return nil, err
	}
	var remotes []GitRemote
	for name := range strings.SplitSeq(strings.TrimRight(names, "\r\n"), "\n") {
		name = strings.TrimRight(name, "\r")
		if name == "" {
			continue
		}
		values, err := f.git(ctx, "", "config", "--null", "--get-all", "remote."+name+".url")
		if err != nil {
			// Git allows remotes with only a push URL or fetch configuration.
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
		}
		url, _, _ := strings.Cut(values, "\x00")
		remotes = append(remotes, GitRemote{Name: name, URL: url})
	}
	return remotes, nil
}

func (f *Folder) EditGitRemote(ctx context.Context, before, after GitRemote) error {
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	if err := f.RequireTrust(); err != nil {
		return err
	}
	remotes, err := f.GitRemotes(ctx)
	if err != nil {
		return err
	}
	if before.Name != "" && !slices.Contains(remotes, before) {
		return ErrGitRemoteChanged
	}
	if after.Name == "" && before.Name != "" {
		_, err := f.git(ctx, "", "remote", "remove", "--", before.Name)
		return err
	}
	if !ValidGitRemoteName(after.Name) || !ValidGitRemoteURL(after.URL) {
		return fs.ErrInvalid
	}
	if before.Name != after.Name && slices.ContainsFunc(remotes, func(remote GitRemote) bool { return remote.Name == after.Name }) {
		return ErrGitRemoteChanged
	}
	if before.Name == "" {
		_, err := f.git(ctx, "", "remote", "add", "--", after.Name, after.URL)
		return err
	}
	if before.Name != after.Name {
		if _, err := f.git(ctx, "", "remote", "rename", "--", before.Name, after.Name); err != nil {
			return err
		}
	}
	if before.URL == after.URL {
		return nil
	}
	_, err = f.git(ctx, "", "remote", "set-url", "--", after.Name, after.URL)
	return err
}

type GitRemoteState struct {
	Head       GitHead
	Tip        string
	Upstream   GitRemote
	Branch     string
	Remotes    []GitRemote
	References []GitRef
}

func (f *Folder) GitRemoteState(ctx context.Context) (GitRemoteState, error) {
	remotes, err := f.GitRemotes(ctx)
	if err != nil {
		return GitRemoteState{}, err
	}
	head, err := f.GitHead(ctx)
	if err != nil {
		return GitRemoteState{}, err
	}
	refs, err := f.GitRefs(ctx)
	if err != nil {
		return GitRemoteState{}, err
	}
	state := GitRemoteState{Head: head, Remotes: remotes, References: refs}
	if head.Branch == "" {
		state.Tip = head.Commit
		return state, nil
	}
	for _, ref := range refs {
		if ref.Current && ref.Kind == GitLocalBranch {
			state.Tip = ref.Tip
			break
		}
	}
	result, err := f.git(ctx, "", "for-each-ref", "--format=%(upstream:remotename)%00%(upstream:remoteref)", "refs/heads/"+head.Branch)
	if err != nil {
		return state, err
	}
	name, path, _ := strings.Cut(strings.TrimRight(result, "\r\n"), "\x00")
	if i := slices.IndexFunc(remotes, func(remote GitRemote) bool { return remote.Name == name }); i >= 0 {
		state.Upstream = remotes[i]
		state.Branch = strings.TrimPrefix(path, "refs/heads/")
	}
	return state, nil
}

func (s GitRemoteState) Branches(remote string) []string {
	prefix := "refs/remotes/" + remote + "/"
	var names []string
	for _, ref := range s.References {
		if name, ok := strings.CutPrefix(ref.FullName, prefix); ok && !slices.ContainsFunc(s.Remotes, func(other GitRemote) bool {
			return len(other.Name) > len(remote) && strings.HasPrefix(ref.FullName, "refs/remotes/"+other.Name+"/")
		}) {
			names = append(names, name)
		}
	}
	return names
}

func (f *Folder) GitFetch(ctx context.Context, selection *GitRemote) error {
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	ctx = f.GitOperationContext(ctx)
	if err := f.RequireTrust(); err != nil {
		return err
	}
	remotes, err := f.GitRemotes(ctx)
	if err != nil {
		return err
	}
	args := appendGitFetchTags([]string{"fetch", "--progress"}, f.gitSettings(ctx).FetchTags)
	remoteName := ""
	if selection != nil {
		if !slices.Contains(remotes, *selection) {
			return ErrGitRemoteChanged
		}
		remoteName = selection.Name
		args = append(args, "--", selection.Name)
	} else {
		args = append(args, "--all")
	}
	_, err = f.gitStreamProgress(ctx, "fetch", nil, nil, args...)
	return classifyGitRemoteError("fetch", remoteName, "", err)
}

func appendGitFetchTags(args []string, mode GitFetchTagsMode) []string {
	switch mode {
	case GitFetchTagsSync:
		return append(args, "--prune", "--prune-tags")
	case GitFetchTagsAlways:
		return append(args, "--tags", "--no-prune-tags")
	case GitFetchTagsNever:
		return append(args, "--no-tags", "--no-prune-tags")
	default:
		return args
	}
}

type GitPullFlags uint8

const (
	GitPullRebase GitPullFlags = 1 << iota
	GitPullNoFF
	GitPullFFOnly
	GitPullSquash
	GitPullNoCommit
	GitPullNoVerify
)

func (o GitPullFlags) Valid() bool {
	return o&^(GitPullRebase|GitPullNoFF|GitPullFFOnly|GitPullSquash|GitPullNoCommit|GitPullNoVerify) == 0 &&
		(o&GitPullRebase == 0 || o&(GitPullNoFF|GitPullFFOnly|GitPullSquash|GitPullNoCommit) == 0) &&
		(o&GitPullFFOnly == 0 || o&(GitPullNoFF|GitPullSquash) == 0) &&
		(o&GitPullSquash == 0 || o&GitPullNoFF == 0)
}

type GitPullOptions struct {
	Flags       GitPullFlags
	SetUpstream bool
}

func (f *Folder) GitPull(ctx context.Context, state GitRemoteState, remote GitRemote, branch string, options GitPullFlags) error {
	return f.GitPullWithOptions(ctx, state, remote, branch, GitPullOptions{Flags: options})
}

func (f *Folder) GitPullWithOptions(ctx context.Context, state GitRemoteState, remote GitRemote, branch string, options GitPullOptions) error {
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	return f.pullGitRemote(ctx, state, remote, branch, options, false)
}

type GitUpdateStashError struct {
	Stash     string
	Conflicts bool
	Cause     error
}

func (e *GitUpdateStashError) Error() string { return e.Cause.Error() }
func (e *GitUpdateStashError) Unwrap() error { return e.Cause }

func (f *Folder) GitUpdate(ctx context.Context, state GitRemoteState, rebase bool) error {
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	var flags GitPullFlags
	if rebase {
		flags = GitPullRebase
	}
	return f.pullGitRemote(ctx, state, state.Upstream, state.Branch, GitPullOptions{Flags: flags}, true)
}

func (f *Folder) GitResetUpstream(ctx context.Context, state GitRemoteState) error {
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	ctx = f.GitOperationContext(ctx)
	if err := f.checkGitRemoteUpdate(ctx, state); err != nil {
		return err
	}
	args := appendGitFetchTags([]string{"fetch", "--progress"}, f.gitSettings(ctx).FetchTags)
	if _, err := f.gitStreamProgress(ctx, "fetch", nil, nil, append(args, "--", state.Upstream.Name)...); err != nil {
		return classifyGitRemoteError("fetch", state.Upstream.Name, state.Branch, err)
	}
	target, err := f.gitCommitID(ctx, "refs/remotes/"+state.Upstream.Name+"/"+state.Branch)
	if err != nil {
		return err
	}
	return f.withGitUpdateStash(ctx, "Reset to Remote Branch", func() error {
		if err := f.checkGitRemoteUpdate(ctx, state); err != nil {
			return err
		}
		_, err := f.git(ctx, "", "reset", "--keep", target, "--")
		return err
	})
}

func (f *Folder) checkGitRemoteUpdate(ctx context.Context, state GitRemoteState) error {
	if err := f.RequireTrust(); err != nil {
		return err
	}
	if state.Head.Branch == "" || state.Upstream.Name == "" || !ValidGitBranchName(state.Branch) {
		return fs.ErrInvalid
	}
	current, err := f.GitRemoteState(ctx)
	if err != nil {
		return err
	}
	if current.Head != state.Head || current.Tip != state.Tip {
		return ErrGitRefChanged
	}
	if current.Upstream != state.Upstream || current.Branch != state.Branch {
		return ErrGitRemoteChanged
	}
	if op, err := f.readGitConflictContext(ctx); err != nil {
		return err
	} else if op.InProgress() {
		return ErrGitConflictChanged
	}
	return nil
}

func (f *Folder) pullGitRemote(ctx context.Context, state GitRemoteState, remote GitRemote, branch string, options GitPullOptions, update bool) error {
	ctx = f.GitOperationContext(ctx)
	if err := f.RequireTrust(); err != nil {
		return err
	}
	flags := options.Flags
	if !ValidGitBranchName(branch) || !flags.Valid() {
		return fs.ErrInvalid
	}
	remotes, err := f.GitRemotes(ctx)
	if err != nil {
		return err
	}
	if !slices.Contains(remotes, remote) {
		return ErrGitRemoteChanged
	}
	head, err := f.GitHead(ctx)
	if err != nil {
		return err
	}
	if head != state.Head {
		return ErrGitRefChanged
	}
	if update {
		if err := f.checkGitRemoteUpdate(ctx, state); err != nil {
			return err
		}
	}
	args := []string{"pull", "--no-rebase", "--no-autostash", "--progress"}
	if flags&GitPullRebase != 0 {
		args[1] = "--rebase"
	} else if update {
		args = append(args, "--ff")
	}
	args = appendGitMergeFlags(args, flags)
	var config []string
	tags := f.gitSettings(ctx).FetchTags
	if tags != GitFetchTagsAuto {
		prune := "false"
		switch tags {
		case GitFetchTagsSync:
			prune = "true"
			args = append(args, "--prune")
		case GitFetchTagsAlways:
			args = append(args, "--tags")
		case GitFetchTagsNever:
			args = append(args, "--no-tags")
		}
		config = []string{"fetch.pruneTags=" + prune, "remote." + remote.Name + ".pruneTags=" + prune}
	}
	operation := "pull"
	label := "Pull"
	if update {
		operation = "update"
		label = "Update Project"
	}
	pull := func() error {
		_, err := f.gitStreamProgress(ctx, operation, []string{"GIT_EDITOR=true"}, config,
			append(args, "--", remote.Name, "refs/heads/"+branch)...)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			outcome := f.gitConflictOutcome(ctx, err)
			return classifyGitRemoteError(operation, remote.Name, branch, outcome)
		}
		if options.SetUpstream && state.Head.Branch != "" {
			if setErr := f.setGitBranchUpstream(ctx, state.Head.Branch, remote, branch); setErr != nil {
				return setErr
			}
		}
		return nil
	}
	err = f.withGitUpdateStash(ctx, label, pull)
	var saved *GitUpdateStashError
	var conflict *GitOperationConflictError
	if flags&GitPullRebase != 0 && errors.As(err, &saved) && errors.As(saved.Cause, &conflict) {
		if recordErr := f.recordRebaseStash(ctx, saved.Stash); recordErr != nil {
			return errors.Join(err, recordErr)
		}
	}
	return err
}

func (f *Folder) setGitBranchUpstream(ctx context.Context, localBranch string, remote GitRemote, remoteBranch string) error {
	if !ValidGitBranchName(localBranch) || !ValidGitBranchName(remoteBranch) {
		return fs.ErrInvalid
	}
	trackingRef := "refs/remotes/" + remote.Name + "/" + remoteBranch
	if _, err := f.git(ctx, "", "rev-parse", "--verify", trackingRef); err != nil {
		if _, fetchErr := f.gitStreamProgress(ctx, "fetch", nil, nil,
			"fetch", "--progress", "--", remote.Name, "refs/heads/"+remoteBranch+":"+trackingRef); fetchErr != nil {
			return classifyGitRemoteError("fetch", remote.Name, remoteBranch, fetchErr)
		}
	}
	_, err := f.git(ctx, "", "branch", "--set-upstream-to="+remote.Name+"/"+remoteBranch, "--", localBranch)
	return err
}

func (f *Folder) withGitUpdateStash(ctx context.Context, label string, run func() error) error {
	stash, err := f.gitSaveChanges(ctx, label)
	if err != nil {
		return err
	}
	result := run()
	if stash.Hash == "" {
		return result
	}
	restoreCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	var conflict *GitOperationConflictError
	if errors.As(result, &conflict) {
		return &GitUpdateStashError{Stash: stash.Hash, Conflicts: true, Cause: result}
	}
	if op, opErr := f.readGitConflictContext(restoreCtx); opErr == nil && op.InProgress() {
		unmerged, _ := f.gitConflictFiles(restoreCtx, "--unmerged")
		return &GitUpdateStashError{Stash: stash.Hash, Conflicts: len(unmerged) > 0, Cause: result}
	}
	f.project.manualStash = nil
	if restore := f.gitRestoreChanges(restoreCtx, stash); restore != nil {
		unmerged, _ := f.gitConflictFiles(restoreCtx, "--unmerged")
		return &GitUpdateStashError{Stash: stash.Hash, Conflicts: len(unmerged) > 0, Cause: errors.Join(result, restore)}
	}
	return result
}
