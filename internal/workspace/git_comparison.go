package workspace

import (
	"context"
	"io/fs"
	"path/filepath"
	"strings"
)

type GitComparison struct {
	Branch, Current         string
	BranchHash, CurrentHash string
}

func (f *Folder) CompareGitBranch(ctx context.Context, branch GitRef) (GitComparison, error) {
	comparison, err := f.CompareGitWorkingTree(ctx, branch)
	if err != nil {
		return GitComparison{}, err
	}
	comparison.CurrentHash, err = f.gitCommitID(ctx, "HEAD")
	if err != nil {
		return GitComparison{}, err
	}
	comparison.Current = "HEAD"
	if head, err := f.GitHead(ctx); err == nil && head.Branch != "" {
		comparison.Current = head.Branch
	}
	return comparison, nil
}

func (f *Folder) CompareGitWorkingTree(ctx context.Context, branch GitRef) (GitComparison, error) {
	if err := f.checkGitRoot(ctx); err != nil {
		return GitComparison{}, err
	}
	branchHash, err := f.gitCommitID(ctx, branch.FullName)
	return GitComparison{Branch: branch.Name, BranchHash: branchHash}, err
}

func (f *Folder) gitCommitID(ctx context.Context, revision string) (string, error) {
	value, err := f.git(ctx, "", "rev-parse", "--verify", "--end-of-options", revision+"^{commit}")
	return strings.TrimSpace(value), err
}

func (c GitComparison) Range(incoming bool) string {
	if incoming {
		return c.CurrentHash + ".." + c.BranchHash
	}
	return c.BranchHash + ".." + c.CurrentHash
}

func (f *Folder) GitComparisonFiles(ctx context.Context, comparison GitComparison) ([]GitChange, error) {
	revs, ok := comparison.revisions()
	if !ok {
		return nil, fs.ErrInvalid
	}
	args := append([]string{"diff", "--name-status", "-z", "--find-renames", "--no-ext-diff", "--no-textconv"}, revs...)
	output, err := f.git(ctx, "", append(args, "--")...)
	if err != nil {
		return nil, err
	}
	return parseGitNameStatus(output), nil
}

func (f *Folder) GitComparisonPatch(ctx context.Context, comparison GitComparison, change GitChange, swapped bool) (string, error) {
	revs, ok := comparison.revisions()
	if !ok || !filepath.IsLocal(change.Path) || change.Original != "" && !filepath.IsLocal(change.Original) {
		return "", fs.ErrInvalid
	}
	args := []string{"diff", "--find-renames", "--no-ext-diff", "--no-textconv"}
	if swapped {
		args = append(args, "-R")
	}
	args = append(args, revs...)
	return f.git(ctx, "", append(args, gitPaths(change)...)...)
}

func (c GitComparison) revisions() ([]string, bool) {
	if c.CurrentHash == "" {
		return []string{c.BranchHash}, fullGitHash(c.BranchHash)
	}
	return []string{c.BranchHash, c.CurrentHash}, fullGitHash(c.BranchHash) && fullGitHash(c.CurrentHash)
}
