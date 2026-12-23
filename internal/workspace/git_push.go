package workspace

import (
	"context"
	"fmt"
	"io/fs"
	"slices"
	"strings"
)

type GitPushReview struct {
	Remote         GitRemote
	Source         GitRef
	SourceCommit   string
	Target         string
	RemoteTip      string
	UpstreamRemote string
	UpstreamBranch string
	ForceAllowed   bool
	Commits        []GitCommit
	pushURLs       string
}

func (r GitPushReview) Equal(other GitPushReview) bool {
	if r.Remote != other.Remote || r.Source != other.Source || r.SourceCommit != other.SourceCommit ||
		r.Target != other.Target || r.RemoteTip != other.RemoteTip || r.UpstreamRemote != other.UpstreamRemote ||
		r.UpstreamBranch != other.UpstreamBranch || r.ForceAllowed != other.ForceAllowed ||
		r.pushURLs != other.pushURLs || len(r.Commits) != len(other.Commits) {
		return false
	}
	for i := range r.Commits {
		a, b := r.Commits[i], other.Commits[i]
		if a.Hash != b.Hash || a.Short != b.Short || a.Author != b.Author || a.Subject != b.Subject ||
			a.Head != b.Head || !a.Date.Equal(b.Date) ||
			!slices.Equal(a.Parents, b.Parents) || !slices.Equal(a.Refs, b.Refs) {
			return false
		}
	}
	return true
}

func (f *Folder) GitReviewPush(ctx context.Context, remote GitRemote, source GitRef, target string) (GitPushReview, error) {
	return f.GitReviewPushCommit(ctx, remote, source, "", target)
}

func (f *Folder) GitReviewPushCommit(ctx context.Context, remote GitRemote, source GitRef, commitHash, target string) (GitPushReview, error) {
	if source.Kind != GitLocalBranch || !ValidGitBranchName(source.Name) || !ValidGitBranchName(target) ||
		source.FullName != "refs/heads/"+source.Name || !fullGitHash(source.Tip) {
		return GitPushReview{}, fs.ErrInvalid
	}
	if commitHash != "" && !fullGitHash(commitHash) {
		return GitPushReview{}, fs.ErrInvalid
	}
	remotes, err := f.GitRemotes(ctx)
	if err != nil {
		return GitPushReview{}, err
	}
	if !slices.Contains(remotes, remote) {
		return GitPushReview{}, ErrGitRemoteChanged
	}
	if err := f.checkGitRef(ctx, source); err != nil {
		return GitPushReview{}, err
	}
	tip := source.Tip
	if commitHash != "" {
		if _, err := f.git(ctx, "", "merge-base", "--is-ancestor", commitHash, source.Tip); err != nil {
			return GitPushReview{}, fs.ErrInvalid
		}
		tip = commitHash
	}
	urls, err := f.git(ctx, "", "remote", "get-url", "--push", "--all", "--", remote.Name)
	if err != nil {
		return GitPushReview{}, err
	}
	tracked, _ := f.gitCommitID(ctx, "refs/remotes/"+remote.Name+"/"+target)
	revision := tip
	if fullGitHash(tracked) {
		revision = tracked + ".." + tip
	}
	commits, err := f.GitLog(ctx, revision, "", "", 100)
	if err != nil {
		return GitPushReview{}, err
	}
	fetch, err := f.git(ctx, "", "remote", "get-url", "--", remote.Name)
	if err != nil {
		return GitPushReview{}, err
	}
	upstreamRaw, err := f.git(ctx, "", "for-each-ref", "--format=%(upstream:remotename)%00%(upstream:remoteref)", source.FullName)
	if err != nil {
		return GitPushReview{}, err
	}
	upstreamRemote, upstreamPath, _ := strings.Cut(strings.TrimRight(upstreamRaw, "\r\n"), "\x00")
	upstreamBranch := strings.TrimPrefix(upstreamPath, "refs/heads/")
	force := fullGitHash(tracked) && fetch == urls && !f.gitSettings(ctx).ProtectsBranch(target)
	return GitPushReview{
		Remote:         remote,
		Target:         target,
		Source:         source,
		SourceCommit:   commitHash,
		RemoteTip:      tracked,
		UpstreamRemote: upstreamRemote,
		UpstreamBranch: upstreamBranch,
		ForceAllowed:   force,
		Commits:        commits,
		pushURLs:       urls,
	}, nil
}

type GitPushTagsMode string

const (
	GitPushTagsNone          GitPushTagsMode = ""
	GitPushTagsAll           GitPushTagsMode = "all"
	GitPushTagsCurrentBranch GitPushTagsMode = "currentBranch"
)

type GitPushOptions struct {
	ForceWithLease, SetUpstream, IncludeTags, NoVerify bool
	TagsMode                                           GitPushTagsMode
}

func (f *Folder) GitPush(ctx context.Context, review GitPushReview, options GitPushOptions) error {
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	ctx = f.GitOperationContext(ctx)
	if err := f.RequireTrust(); err != nil {
		return err
	}
	if review.pushURLs == "" {
		return fs.ErrInvalid
	}
	current, err := f.GitReviewPushCommit(ctx, review.Remote, review.Source, review.SourceCommit, review.Target)
	if err != nil {
		return err
	}
	if current.pushURLs != review.pushURLs || current.RemoteTip != review.RemoteTip {
		return ErrGitRemoteChanged
	}
	// The lease is meaningful only when the reviewed tracking ref came
	// from the same endpoint the push will write to.
	branch := "refs/heads/" + review.Target
	tagsMode := options.TagsMode
	if tagsMode == GitPushTagsNone && options.IncludeTags {
		tagsMode = GitPushTagsAll
	}
	args := []string{"push", "--no-mirror", "--progress"}
	if tagsMode == GitPushTagsCurrentBranch {
		args = append(args, "--follow-tags")
	} else {
		args = append(args, "--no-follow-tags")
	}
	if options.ForceWithLease {
		if !current.ForceAllowed {
			return ErrGitRemoteChanged
		}
		args = append(args, "--force-with-lease="+branch+":"+review.RemoteTip)
	}
	if tagsMode == GitPushTagsAll {
		args = append(args, "--tags")
	}
	if options.NoVerify {
		args = append(args, "--no-verify")
	}
	source := review.Source.Tip
	if review.SourceCommit != "" {
		source = review.SourceCommit
	} else if options.SetUpstream {
		args = append(args, "--set-upstream")
		source = review.Source.FullName
	}
	_, err = f.gitStreamProgress(ctx, "push", nil, nil, append(args, "--", review.Remote.Name,
		fmt.Sprintf("%s:%s", source, branch))...)
	return classifyGitRemoteError("push", review.Remote.Name, review.Target, err)
}
