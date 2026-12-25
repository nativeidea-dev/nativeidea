package workspace

import (
	"context"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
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

func (r GitPushReview) pushTip() string {
	if r.SourceCommit != "" {
		return r.SourceCommit
	}
	return r.Source.Tip
}

// gitPushDiffBase resolves the tree or commit against which the net outgoing
// push diff should be computed. When the remote target ref exists, it is
// RemoteTip directly (so pull-merge commits never surface remote-only files).
// For a brand-new remote branch, it prefers the merge-base with an existing
// remote branch on the same remote (e.g. origin/HEAD or origin/main) before
// falling back to the oldest commit's first parent or the empty tree.
func (f *Folder) gitPushDiffBase(ctx context.Context, review GitPushReview, tip string) (string, error) {
	if fullGitHash(review.RemoteTip) {
		return review.RemoteTip, nil
	}
	var candidates []string
	if review.Remote.Name != "" {
		candidates = append(candidates,
			"refs/remotes/"+review.Remote.Name+"/HEAD",
			"refs/remotes/"+review.Remote.Name+"/main",
			"refs/remotes/"+review.Remote.Name+"/master",
		)
	}
	if review.UpstreamRemote != "" && review.UpstreamBranch != "" {
		candidates = append(candidates, "refs/remotes/"+review.UpstreamRemote+"/"+review.UpstreamBranch)
	}
	for _, ref := range candidates {
		id, err := f.gitCommitID(ctx, ref)
		if err != nil || !fullGitHash(id) {
			continue
		}
		if mb, err := f.git(ctx, "", "merge-base", id, tip); err == nil {
			if base := strings.TrimSpace(mb); fullGitHash(base) {
				return base, nil
			}
		}
	}
	if review.Remote.Name != "" {
		if raw, err := f.git(ctx, "", "for-each-ref", "--format=%(objectname)", "refs/remotes/"+review.Remote.Name+"/"); err == nil {
			for line := range strings.SplitSeq(raw, "\n") {
				id := strings.TrimSpace(line)
				if !fullGitHash(id) {
					continue
				}
				if mb, err := f.git(ctx, "", "merge-base", id, tip); err == nil {
					if base := strings.TrimSpace(mb); fullGitHash(base) {
						return base, nil
					}
				}
			}
		}
	}
	if len(review.Commits) > 0 {
		oldest := review.Commits[len(review.Commits)-1]
		if len(oldest.Parents) > 0 && fullGitHash(oldest.Parents[0]) {
			return oldest.Parents[0], nil
		}
	}
	emptyTree, err := f.git(ctx, "", "hash-object", "-t", "tree", "--stdin")
	if err != nil {
		return "", err
	}
	base := strings.TrimSpace(emptyTree)
	if !fullGitHash(base) {
		return "", fs.ErrInvalid
	}
	return base, nil
}

// GitPushReviewChanges returns the net changed files that would be pushed by
// review, diffing against the remote target ref when present so merge commits
// pulling remote changes never report remote-only files.
func (f *Folder) GitPushReviewChanges(ctx context.Context, review GitPushReview) ([]GitChange, error) {
	tip := review.pushTip()
	if !fullGitHash(tip) {
		return nil, fs.ErrInvalid
	}
	if len(review.Commits) == 0 {
		return nil, nil
	}
	if err := f.checkGitRoot(ctx); err != nil {
		return nil, err
	}
	base, err := f.gitPushDiffBase(ctx, review, tip)
	if err != nil {
		return nil, err
	}
	output, err := f.git(ctx, "", "diff", "--name-status", "-z", "--find-renames", base, tip, "--")
	if err != nil {
		return nil, err
	}
	return parseGitNameStatus(output), nil
}

// GitPushReviewPatch returns the unified diff of a single file in the net
// outgoing push set (remote target ref .. push tip).
func (f *Folder) GitPushReviewPatch(ctx context.Context, review GitPushReview, change GitChange) (string, error) {
	tip := review.pushTip()
	if !fullGitHash(tip) || !filepath.IsLocal(change.Path) || (change.Original != "" && !filepath.IsLocal(change.Original)) {
		return "", fs.ErrInvalid
	}
	if err := f.checkGitRoot(ctx); err != nil {
		return "", err
	}
	base, err := f.gitPushDiffBase(ctx, review, tip)
	if err != nil {
		return "", err
	}
	return f.git(ctx, "", append([]string{"diff", "--find-renames", "--no-ext-diff", "--no-textconv", base, tip}, gitPaths(change)...)...)
}

// GitPushCommitDetails returns commit metadata and changed files for a single
// outgoing commit in the Push dialog. For merge commits (2+ parents), it uses
// a combined diff (--cc) so only conflict resolutions or manual merge edits
// relative to all parents are listed, never remote-only changes.
func (f *Folder) GitPushCommitDetails(ctx context.Context, hash string) (GitCommitDetails, error) {
	if !fullGitHash(hash) {
		return GitCommitDetails{}, fs.ErrInvalid
	}
	if err := f.checkGitRoot(ctx); err != nil {
		return GitCommitDetails{}, err
	}
	raw, err := f.git(ctx, "", "show", "--no-patch", "--encoding=UTF-8",
		"--format=%H%x00%h%x00%P%x00%an%x00%ae%x00%at%x00%cn%x00%ce%x00%ct%x00%B", hash, "--")
	if err != nil {
		return GitCommitDetails{}, err
	}
	parts := strings.SplitN(raw, "\x00", 10)
	details := GitCommitDetails{Hash: hash}
	if len(parts) == 10 {
		details.Hash = strings.TrimSpace(parts[0])
		details.Short = strings.TrimSpace(parts[1])
		details.Parents = strings.Fields(parts[2])
		details.AuthorName = strings.TrimSpace(parts[3])
		details.AuthorEmail = strings.TrimSpace(parts[4])
		if unix, parseErr := strconv.ParseInt(strings.TrimSpace(parts[5]), 10, 64); parseErr == nil && unix > 0 {
			details.AuthorDate = time.Unix(unix, 0).UTC()
		}
		details.CommitterName = strings.TrimSpace(parts[6])
		details.CommitterEmail = strings.TrimSpace(parts[7])
		if unix, parseErr := strconv.ParseInt(strings.TrimSpace(parts[8]), 10, 64); parseErr == nil && unix > 0 {
			details.CommitterDate = time.Unix(unix, 0).UTC()
		}
		details.Message = strings.TrimRight(parts[9], "\n")
	} else {
		details.Message = strings.TrimRight(raw, "\n")
	}
	if len(details.Parents) > 1 {
		output, err := f.git(ctx, "", "diff-tree", "--cc", "--no-commit-id", "--name-status", "-r", "-z", hash, "--")
		if err != nil {
			return GitCommitDetails{}, err
		}
		details.Changes = parseGitCombinedNameStatus(output)
		return details, nil
	}
	output, err := f.git(ctx, "", "diff-tree", "--root", "--no-commit-id", "-r", "--name-status", "-z", "--find-renames", hash, "--")
	if err != nil {
		return GitCommitDetails{}, err
	}
	details.Changes = parseGitNameStatus(output)
	return details, nil
}

// GitPushCommitPatch returns a unified diff for a single file within an
// individually selected outgoing commit.
func (f *Folder) GitPushCommitPatch(ctx context.Context, hash string, change GitChange) (string, error) {
	return f.GitCommitPatch(ctx, hash, change)
}

func parseGitCombinedNameStatus(output string) []GitChange {
	var changes []GitChange
	fields := strings.Split(strings.TrimSuffix(output, "\x00"), "\x00")
	for i := 0; i+1 < len(fields); i += 2 {
		status := fields[i]
		path := fields[i+1]
		if len(status) == 0 || path == "" {
			continue
		}
		var kind byte = 'M'
		switch {
		case strings.Trim(status, "A") == "":
			kind = 'A'
		case strings.Trim(status, "D") == "":
			kind = 'D'
		}
		changes = append(changes, GitChange{Path: path, Index: kind})
	}
	return changes
}
