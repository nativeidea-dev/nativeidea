package workspace

import (
	"context"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type GitCommit struct {
	Hash, Short, Author, Subject string
	Parents                      []string
	Date                         time.Time
	Refs                         []GitRef
	Head                         bool
}

func (f *Folder) GitLog(ctx context.Context, ref, path, message string, limit int) ([]GitCommit, error) {
	if limit < 1 || (path != "" && !filepath.IsLocal(path)) {
		return nil, fs.ErrInvalid
	}
	ctx = f.GitOperationContext(ctx)
	if err := f.checkGitRoot(ctx); err != nil {
		return nil, err
	}
	args := []string{"log", "--date-order", "--decorate=full", "--encoding=UTF-8", "-z",
		"--format=%H%x00%h%x00%P%x00%an%x00%at%x00%s%x00%D", "--max-count=" + strconv.Itoa(limit)}
	if message != "" {
		args = append(args, "--fixed-strings", "--regexp-ignore-case", "--grep="+message)
	}
	switch {
	case ref != "":
		args = append(args, "--end-of-options", ref, "--")
	case path != "":
		args = append(args, "--follow", "HEAD", "--", filepath.ToSlash(path))
	default:
		args = append(args, "--all", "--")
	}
	output, err := f.gitWithEnvironment(ctx, "", []string{"LC_ALL=C"}, args...)
	if err != nil {
		if ref == "HEAD" && strings.Contains(err.Error(), "bad revision 'HEAD'") {
			if branch, branchErr := f.GitHead(ctx); branchErr == nil && branch.Branch != "" {
				return nil, nil
			}
		}
		return nil, err
	}
	return parseGitLogOutput(output), nil
}

func parseGitLogOutput(output string) []GitCommit {
	fields := strings.Split(output, "\x00")
	commits := make([]GitCommit, 0, len(fields)/7)
	for i := 0; i+7 < len(fields); i += 7 {
		unix, _ := strconv.ParseInt(fields[i+4], 10, 64)
		commit := GitCommit{
			Hash: fields[i], Short: fields[i+1], Parents: strings.Fields(fields[i+2]),
			Author: fields[i+3], Date: time.Unix(unix, 0), Subject: fields[i+5],
		}
		for label := range strings.SplitSeq(fields[i+6], ", ") {
			if label == "HEAD" {
				commit.Head = true
				continue
			}
			current := strings.HasPrefix(label, "HEAD -> ")
			commit.Head = commit.Head || current
			label = strings.TrimPrefix(strings.TrimPrefix(label, "HEAD -> "), "tag: ")
			switch {
			case strings.HasPrefix(label, "refs/heads/"):
				commit.Refs = append(commit.Refs, GitRef{Name: strings.TrimPrefix(label, "refs/heads/"), Kind: GitLocalBranch, Current: current})
			case strings.HasPrefix(label, "refs/remotes/") && !strings.HasSuffix(label, "/HEAD"):
				commit.Refs = append(commit.Refs, GitRef{Name: strings.TrimPrefix(label, "refs/remotes/"), Kind: GitRemoteBranch})
			case strings.HasPrefix(label, "refs/tags/"):
				commit.Refs = append(commit.Refs, GitRef{Name: strings.TrimPrefix(label, "refs/tags/"), Kind: GitTag})
			}
		}
		commits = append(commits, commit)
	}
	return commits
}

type GitCommitDetails struct {
	AuthorName  string
	AuthorEmail string
	Message     string
	Changes     []GitChange
}

func fullGitHash(hash string) bool {
	return (len(hash) == 40 || len(hash) == 64) && strings.Trim(hash, "0123456789abcdef") == ""
}

func (f *Folder) GitCommitDetails(ctx context.Context, hash string) (GitCommitDetails, error) {
	if !fullGitHash(hash) {
		return GitCommitDetails{}, fs.ErrInvalid
	}
	if err := f.checkGitRoot(ctx); err != nil {
		return GitCommitDetails{}, err
	}
	raw, err := f.git(ctx, "", "show", "--no-patch", "--encoding=UTF-8", "--format=%an%x00%ae%x00%B", hash, "--")
	if err != nil {
		return GitCommitDetails{}, err
	}
	authorName, rest, ok := strings.Cut(raw, "\x00")
	var authorEmail, message string
	if ok {
		authorEmail, message, _ = strings.Cut(rest, "\x00")
	} else {
		message = raw
	}
	output, err := f.git(ctx, "", "diff-tree", "--root", "--first-parent", "-m", "--no-commit-id",
		"-r", "--name-status", "-z", "--find-renames", hash, "--")
	if err != nil {
		return GitCommitDetails{}, err
	}
	return GitCommitDetails{
		AuthorName:  strings.TrimSpace(authorName),
		AuthorEmail: strings.TrimSpace(authorEmail),
		Message:     strings.TrimRight(message, "\n"),
		Changes:     parseGitNameStatus(output),
	}, nil
}

func parseGitNameStatus(output string) []GitChange {
	var changes []GitChange
	fields := strings.Split(strings.TrimSuffix(output, "\x00"), "\x00")
	for i := 0; i+1 < len(fields); i += 2 {
		if len(fields[i]) == 0 {
			break
		}
		change := GitChange{Path: fields[i+1], Index: fields[i][0]}
		if (change.Index == 'R' || change.Index == 'C') && i+2 < len(fields) {
			change.Original, change.Path = change.Path, fields[i+2]
			i++
		}
		changes = append(changes, change)
	}
	return changes
}

func (f *Folder) GitCommitPatch(ctx context.Context, hash string, change GitChange) (string, error) {
	if !fullGitHash(hash) || !filepath.IsLocal(change.Path) || (change.Original != "" && !filepath.IsLocal(change.Original)) {
		return "", fs.ErrInvalid
	}
	if err := f.checkGitRoot(ctx); err != nil {
		return "", err
	}
	return f.git(ctx, "", append([]string{"show", "--format=", "--first-parent", "--diff-merges=first-parent",
		"--root", "--find-renames", "--no-ext-diff", "--no-textconv", hash}, gitPaths(change)...)...)
}

// GitCommitsChanges returns the combined changed files across one or more
// commits ordered newest-first (as returned by GitLog).
func (f *Folder) GitCommitsChanges(ctx context.Context, commits []GitCommit) ([]GitChange, error) {
	if len(commits) == 0 {
		return nil, nil
	}
	if len(commits) == 1 {
		details, err := f.GitCommitDetails(ctx, commits[0].Hash)
		return details.Changes, err
	}
	newest := commits[0].Hash
	oldest := commits[len(commits)-1]
	if !fullGitHash(newest) || !fullGitHash(oldest.Hash) {
		return nil, fs.ErrInvalid
	}
	if err := f.checkGitRoot(ctx); err != nil {
		return nil, err
	}
	var output string
	var err error
	if len(oldest.Parents) > 0 && fullGitHash(oldest.Parents[0]) {
		output, err = f.git(ctx, "", "diff", "--name-status", "-z", "--find-renames", oldest.Parents[0], newest, "--")
	} else {
		output, err = f.git(ctx, "", "diff-tree", "--root", "--no-commit-id", "-r", "--name-status", "-z", "--find-renames", newest, "--")
	}
	if err != nil {
		return nil, err
	}
	return parseGitNameStatus(output), nil
}

// GitCommitsPatch returns the unified diff of a file across a commit range
// ordered newest-first.
func (f *Folder) GitCommitsPatch(ctx context.Context, commits []GitCommit, change GitChange) (string, error) {
	if len(commits) == 0 {
		return "", fs.ErrInvalid
	}
	if len(commits) == 1 {
		return f.GitCommitPatch(ctx, commits[0].Hash, change)
	}
	newest := commits[0].Hash
	oldest := commits[len(commits)-1]
	if !fullGitHash(newest) || !fullGitHash(oldest.Hash) || !filepath.IsLocal(change.Path) || (change.Original != "" && !filepath.IsLocal(change.Original)) {
		return "", fs.ErrInvalid
	}
	if err := f.checkGitRoot(ctx); err != nil {
		return "", err
	}
	if len(oldest.Parents) > 0 && fullGitHash(oldest.Parents[0]) {
		return f.git(ctx, "", append([]string{"diff", "--find-renames", "--no-ext-diff", "--no-textconv", oldest.Parents[0], newest}, gitPaths(change)...)...)
	}
	return f.git(ctx, "", append([]string{"show", "--format=", "--root", "--find-renames", "--no-ext-diff", "--no-textconv", newest}, gitPaths(change)...)...)
}
