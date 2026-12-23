package workspace

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// GitStashLocalDiff compares exactly the files changed by the stash with the
// current checkout. The caller can supply unsaved editor text for those paths.
func (f *Folder) GitStashLocalDiff(ctx context.Context, stash GitStash, drafts map[string]string) (string, error) {
	return f.gitStashLocalDiffFor(ctx, stash, drafts, "", GitDiffOptions{})
}

// GitStashFileDiff returns the unified diff for a single file in a stash,
// compared either against its parent commit (withParent=true) or against the
// current working tree with optional unsaved drafts.
func (f *Folder) GitStashFileDiff(ctx context.Context, stash GitStash, file GitChange, withParent bool, drafts map[string]string, opts GitDiffOptions) (string, error) {
	if !fullGitHash(stash.Hash) || !validConflictPath(file.Path) || (file.Original != "" && !validConflictPath(file.Original)) {
		return "", fs.ErrInvalid
	}
	ctx = f.GitOperationContext(ctx)
	if err := f.checkGitRoot(ctx); err != nil {
		return "", err
	}
	if !withParent {
		return f.gitStashLocalDiffFor(ctx, stash, drafts, file.Path, opts)
	}
	parentsRaw, err := f.git(ctx, "", "show", "--no-patch", "--format=%P", stash.Hash, "--")
	if err != nil {
		return "", err
	}
	parents := strings.Fields(parentsRaw)
	if len(parents) < 2 || !fullGitHash(parents[0]) {
		return "", ErrGitStashChanged
	}
	if file.Untracked() && len(parents) >= 3 && fullGitHash(parents[2]) {
		stored, err := f.gitStashStoredFile(ctx, parents[2], file.Path)
		if err != nil {
			return "", err
		}
		return gitAddedFileDiff(file.Path, stored.text), nil
	}
	args := []string{"diff", "--no-ext-diff", "--no-textconv", "--find-renames"}
	args = append(args, opts.gitArgs()...)
	args = append(args, parents[0], stash.Hash)
	return f.git(ctx, "", append(args, gitPaths(file)...)...)
}

func (f *Folder) gitStashLocalDiffFor(ctx context.Context, stash GitStash, drafts map[string]string, onlyPath string, opts GitDiffOptions) (string, error) {
	if !fullGitHash(stash.Hash) {
		return "", fs.ErrInvalid
	}
	ctx = f.GitOperationContext(ctx)
	if err := f.checkGitRoot(ctx); err != nil {
		return "", err
	}
	output, err := f.git(ctx, "", "rev-list", "--parents", "-1", stash.Hash, "--")
	if err != nil {
		return "", err
	}
	refs := strings.Fields(output)
	if (len(refs) != 3 && len(refs) != 4) || refs[0] != stash.Hash || !fullGitHash(refs[1]) {
		return "", ErrGitStashChanged
	}
	root, err := f.project.open()
	if err != nil {
		return "", err
	}
	defer root.Close()
	temp, err := os.MkdirTemp("", "nativeidea-stash-diff-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(temp)
	comparison := GitComparison{BranchHash: refs[1], CurrentHash: stash.Hash}
	changes, err := f.GitComparisonFiles(ctx, comparison)
	if err != nil {
		return "", err
	}
	var patch strings.Builder
	add := func(change GitChange, saved string) error {
		if onlyPath != "" && change.Path != onlyPath {
			return nil
		}
		if !validConflictPath(change.Path) || change.Original != "" && !validConflictPath(change.Original) {
			return fs.ErrInvalid
		}
		oldPath := change.Path
		local, err := gitStashWorkingFile(root, oldPath, drafts)
		if err != nil {
			return err
		}
		if local.mode == 0 && change.Original != "" {
			oldPath = change.Original
			local, err = gitStashWorkingFile(root, oldPath, drafts)
			if err != nil {
				return err
			}
		}
		stashed, err := f.gitStashStoredFile(ctx, saved, change.Path)
		if err != nil {
			return err
		}
		left, err := local.write(filepath.Join(temp, "local"))
		if err != nil {
			return err
		}
		right, err := stashed.write(filepath.Join(temp, "stash"))
		if err != nil {
			return err
		}
		if left == right {
			return nil
		}
		diffArgs := []string{"diff", "--no-index", "--no-ext-diff", "--no-textconv"}
		diffArgs = append(diffArgs, opts.gitArgs()...)
		diffArgs = append(diffArgs, "--", left, right)
		raw, diffErr := f.git(ctx, "", diffArgs...)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if diffErr != nil && !strings.HasPrefix(raw, "diff --git ") {
			return diffErr
		}
		patch.WriteString(replaceGitPatchPaths(raw, oldPath, change.Path))
		if patch.Len() > GitPatchSizeLimit {
			return ErrFileSize
		}
		return nil
	}
	for _, change := range changes {
		if err := add(change, stash.Hash); err != nil {
			return "", err
		}
	}
	if len(refs) == 4 {
		if !fullGitHash(refs[3]) {
			return "", ErrGitStashChanged
		}
		untracked, err := f.git(ctx, "", "ls-tree", "-r", "--name-only", "-z", refs[3])
		if err != nil {
			return "", err
		}
		for path := range strings.SplitSeq(untracked, "\x00") {
			if path != "" {
				if err := add(GitChange{Path: path}, refs[3]); err != nil {
					return "", err
				}
			}
		}
	}
	return patch.String(), nil
}

type gitStashFile struct {
	text string
	mode fs.FileMode
}

func (file gitStashFile) write(path string) (string, error) {
	if file.mode == 0 {
		return os.DevNull, nil
	}
	if len(file.text) > GitPatchSizeLimit {
		return "", ErrFileSize
	}
	if err := os.WriteFile(path, []byte(file.text), 0600); err != nil {
		return "", err
	}
	return path, os.Chmod(path, file.mode)
}

func gitStashWorkingFile(root *os.Root, path string, drafts map[string]string) (gitStashFile, error) {
	info, err := root.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) || err == nil && info.IsDir() {
		if draft, ok := drafts[path]; ok {
			return gitStashFile{draft, 0600}, nil
		}
		return gitStashFile{}, nil
	}
	if err != nil {
		return gitStashFile{}, err
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		value, err := root.Readlink(path)
		return gitStashFile{value, 0600}, err
	}
	if !info.Mode().IsRegular() {
		return gitStashFile{}, ErrRegular
	}
	mode := fs.FileMode(0600) | info.Mode().Perm()&0100
	if draft, ok := drafts[path]; ok {
		return gitStashFile{draft, mode}, nil
	}
	file, _, err := openRegular(root, path, os.O_RDONLY)
	if err != nil {
		return gitStashFile{}, err
	}
	defer file.Close()
	value, err := io.ReadAll(io.LimitReader(file, GitPatchSizeLimit+1))
	if len(value) > GitPatchSizeLimit {
		return gitStashFile{}, ErrFileSize
	}
	return gitStashFile{string(value), mode}, err
}

func (f *Folder) gitStashStoredFile(ctx context.Context, revision, path string) (gitStashFile, error) {
	output, err := f.git(ctx, "", "ls-tree", "-z", revision, "--", path)
	if err != nil || output == "" {
		return gitStashFile{}, err
	}
	header, name, ok := strings.Cut(strings.TrimSuffix(output, "\x00"), "\t")
	fields := strings.Fields(header)
	if !ok || name != path || len(fields) != 3 || !fullGitHash(fields[2]) {
		return gitStashFile{}, fs.ErrInvalid
	}
	if fields[1] == "commit" {
		return gitStashFile{"Subproject commit " + fields[2] + "\n", 0600}, nil
	}
	if fields[1] != "blob" {
		return gitStashFile{}, nil
	}
	value, read, err := f.gitBlobWithin(ctx, fields[2], GitPatchSizeLimit)
	if err != nil {
		return gitStashFile{}, err
	}
	if !read {
		return gitStashFile{}, ErrFileSize
	}
	mode := fs.FileMode(0600)
	if fields[0] == "100755" {
		mode |= 0100
	}
	return gitStashFile{value, mode}, nil
}
