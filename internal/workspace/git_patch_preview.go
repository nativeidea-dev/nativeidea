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

type GitPatchVersions struct {
	Local, Patched string
	Base           *string
}

func (f *Folder) GitPreviewPatchFile(ctx context.Context, review GitPatchReview, sourcePath string) (GitPatchVersions, error) {
	if review.project != f.project {
		return GitPatchVersions{}, fs.ErrInvalid
	}
	position := slices.IndexFunc(review.files, func(file GitPatchFile) bool { return file.Source == sourcePath })
	if position < 0 {
		return GitPatchVersions{}, fs.ErrNotExist
	}
	file := review.files[position]
	if file.Binary || file.Problem != "" {
		return GitPatchVersions{}, ErrText
	}
	path, source := file.Path, file.Path
	if file.Original != "" {
		source = file.Original
	}
	if !validConflictPath(source) || !validConflictPath(path) {
		return GitPatchVersions{}, fs.ErrInvalid
	}
	root, err := f.project.open()
	if err != nil {
		return GitPatchVersions{}, err
	}
	defer root.Close()
	local, mode, err := readPatchVersion(ctx, root, source)
	if err != nil {
		return GitPatchVersions{}, err
	}
	from := local
	versions := GitPatchVersions{}
	if local != nil {
		versions.Local = editorText(*local)
	}
	if file.NeedsMerge {
		base, err := f.gitPatchBase(ctx, file.Diff, review.options.Reverse)
		if err != nil {
			return GitPatchVersions{}, err
		}
		from = &base
		normalized := editorText(base)
		versions.Base = &normalized
	}

	// Replay the file patch in temporary storage to get the full text and
	// let Git handle line offsets, renames, empty files and final newlines.
	dir, err := os.MkdirTemp("", "nativeidea-patch-preview-")
	if err != nil {
		return GitPatchVersions{}, err
	}
	defer os.RemoveAll(dir)
	if from != nil {
		temporary := filepath.Join(dir, source)
		if err := os.MkdirAll(filepath.Dir(temporary), 0700); err != nil {
			return GitPatchVersions{}, err
		}
		if err := os.WriteFile(temporary, []byte(*from), mode); err != nil {
			return GitPatchVersions{}, err
		}
	}
	scratch, err := OpenFolder(dir)
	if err != nil {
		return GitPatchVersions{}, err
	}
	environment := []string{"GIT_CEILING_DIRECTORIES=" + filepath.Dir(scratch.Path)}
	if _, err := scratch.gitWithEnvironment(ctx, file.Diff, environment, append(gitPatchArgs(review.options), "-")...); err != nil {
		return GitPatchVersions{}, err
	}
	temporary, err := scratch.project.open()
	if err != nil {
		return GitPatchVersions{}, err
	}
	defer temporary.Close()
	patched, _, err := readPatchVersion(ctx, temporary, path)
	if patched != nil {
		versions.Patched = editorText(*patched)
	}
	return versions, err
}

func readPatchVersion(ctx context.Context, root *os.Root, path string) (*string, fs.FileMode, error) {
	file, info, err := openRegular(root, path, os.O_RDONLY)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, 0600, nil
	}
	if err != nil {
		return nil, 0, err
	}
	defer file.Close()
	if info.Size() > LargeFileThreshold {
		return nil, 0, ErrFileSize
	}
	content, err := readTextContext(ctx, file)
	return &content, 0600 | info.Mode()&0100, err
}

func (f *Folder) gitPatchBase(ctx context.Context, patch string, reverse bool) (string, error) {
	if len(splitGitPatch(patch)) != 1 {
		return "", fs.ErrInvalid
	}
	for line := range strings.SplitSeq(patch, "\n") {
		if strings.HasPrefix(line, "@@ ") {
			break
		}
		if index, ok := strings.CutPrefix(line, "index "); ok {
			ids, _, _ := strings.Cut(index, " ")
			before, after, _ := strings.Cut(ids, "..")
			object := before
			if reverse {
				object = after
			}
			if len(object) < 4 || len(object) > 64 || strings.Trim(object, "0123456789abcdef") != "" {
				return "", fs.ErrInvalid
			}
			base, err := f.git(ctx, "", "rev-parse", "--verify", "--end-of-options", object+"^{blob}")
			if err != nil {
				return "", err
			}
			raw, readable, err := f.gitBlob(ctx, strings.TrimSpace(base))
			if !readable && err == nil {
				err = ErrFileSize
			}
			return raw, err
		}
	}
	return "", fs.ErrInvalid
}
