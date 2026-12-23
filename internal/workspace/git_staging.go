package workspace

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"unicode/utf8"
)

type GitStaging struct {
	Path, Head, Index string
	Worktree          *Document
	gitHead           string
	entry             gitStage
	raw               string
	headRaw           string
	headMode          string
	hasHead           bool
	project           *project
}

func (s GitStaging) HasIndex() bool { return s.entry.object != "" }
func (s GitStaging) HasHead() bool  { return s.hasHead }

// RevisionKey returns the compact Git HEAD commit and stage-zero blob object
// IDs identifying this baseline without comparing full file contents.
func (s GitStaging) RevisionKey() [2]string { return [2]string{s.gitHead, s.entry.object} }

func (f *Folder) GitStaging(ctx context.Context, change GitChange) (GitStaging, error) {
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	return f.readGitStaging(ctx, change)
}

func (f *Folder) readGitStaging(ctx context.Context, change GitChange) (GitStaging, error) {
	if err := f.checkGitRoot(ctx); err != nil {
		return GitStaging{}, err
	}
	if !validConflictPath(change.Path) || change.Original != "" && !validConflictPath(change.Original) {
		return GitStaging{}, fs.ErrInvalid
	}
	result := GitStaging{Path: change.Path, project: f.project}
	entry, err := f.gitStageZero(ctx, change.Path)
	if err != nil {
		return result, err
	}
	result.entry = entry
	if entry.object != "" {
		result.raw, err = f.gitTextBlob(ctx, entry)
		if err != nil {
			return result, err
		}
		result.Index = editorText(result.raw)
	}
	result.gitHead, err = f.gitCommitID(ctx, "HEAD")
	if err != nil && ctx.Err() != nil {
		return result, err
	}
	if result.gitHead != "" {
		path := change.Path
		if change.Original != "" {
			path = change.Original
		}
		record, err := f.git(ctx, "", "ls-tree", "-z", result.gitHead, "--", path)
		if err != nil {
			return result, err
		}
		if record != "" {
			meta, name, _ := strings.Cut(strings.TrimSuffix(record, "\x00"), "\t")
			fields := strings.Fields(meta)
			if name != path || len(fields) != 3 || fields[1] != "blob" || !fullGitHash(fields[2]) {
				return result, ErrText
			}
			raw, err := f.gitTextBlob(ctx, gitStage{mode: fields[0], object: fields[2]})
			if err != nil {
				return result, err
			}
			result.Head = editorText(raw)
			result.headRaw = raw
			result.headMode = fields[0]
			result.hasHead = true
		}
	}
	worktree, err := f.OpenEditorDocument(change.Path, false)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return result, nil
		}
		return result, err
	}
	if worktree.Kind != TextFile || worktree.ReadOnly {
		return result, ErrText
	}
	result.Worktree = worktree
	return result, nil
}

func (f *Folder) gitStageZero(ctx context.Context, path string) (gitStage, error) {
	out, err := f.git(ctx, "", "ls-files", "--stage", "-z", "--", path)
	if err != nil || out == "" {
		return gitStage{}, err
	}
	meta, name, _ := strings.Cut(strings.TrimSuffix(out, "\x00"), "\t")
	fields := strings.Fields(meta)
	if name != path || len(fields) != 3 || fields[2] != "0" || !fullGitHash(fields[1]) {
		return gitStage{}, ErrGitIndexChanged
	}
	return gitStage{mode: fields[0], object: fields[1]}, nil
}

func (f *Folder) gitTextBlob(ctx context.Context, entry gitStage) (string, error) {
	if entry.mode != "100644" && entry.mode != "100755" {
		return "", ErrText
	}
	raw, read, err := f.gitBlob(ctx, entry.object)
	if err == nil && (!read || !utf8.ValidString(raw) || strings.ContainsRune(raw, 0)) {
		err = ErrText
	}
	return raw, err
}

// GitWriteIndex replaces only the reviewed stage-zero entry. The optional
// worktree check is used when copying a change from Local Version.
func (f *Folder) GitWriteIndex(ctx context.Context, seen GitStaging, text string, checkWorktree bool) error {
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	if err := f.RequireTrust(); err != nil {
		return err
	}
	if seen.project != f.project || !validConflictPath(seen.Path) || !utf8.ValidString(text) ||
		strings.ContainsRune(text, 0) || len(text) > LargeFileThreshold {
		return fs.ErrInvalid
	}
	if err := f.checkGitRoot(ctx); err != nil {
		return err
	}
	head, err := f.gitCommitID(ctx, "HEAD")
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if head != seen.gitHead || err != nil && seen.gitHead != "" {
		return ErrGitIndexChanged
	}
	entry, err := f.gitStageZero(ctx, seen.Path)
	if err != nil {
		return err
	}
	if entry != seen.entry {
		return ErrGitIndexChanged
	}
	if checkWorktree {
		if seen.Worktree == nil {
			return ErrGitDiffChanged
		}
		worktree, err := seen.Worktree.ReadEditorCurrent()
		if err != nil || !seen.Worktree.SameDiskVersion(worktree) {
			return ErrGitDiffChanged
		}
	}
	mode := entry.mode
	if mode == "" {
		switch {
		case seen.Worktree != nil:
			mode = "100644"
			if seen.Worktree.info.Mode().Perm()&0100 != 0 {
				mode = "100755"
			}
		case seen.headMode != "":
			mode = seen.headMode
		default:
			return fs.ErrInvalid
		}
	}
	// Stage zero is a blob from Git. Preserve its UTF-8 BOM and line endings,
	// avoiding reapplying a worktree clean filter to bytes already in the index.
	rawBaseline := seen.raw
	baseText := seen.Index
	if rawBaseline == "" && seen.Worktree != nil {
		rawBaseline = seen.Worktree.raw
		baseText = seen.Worktree.Text
	}
	if rawBaseline == "" && seen.headRaw != "" {
		rawBaseline = seen.headRaw
		baseText = seen.Head
	}
	hasBOM := strings.HasPrefix(rawBaseline, bom)
	sourceText := strings.TrimPrefix(rawBaseline, bom)
	original := &Document{Text: baseText, sourceText: sourceText, raw: rawBaseline}
	encoded := original.diskText(text)
	if hasBOM && !strings.HasPrefix(encoded, bom) {
		encoded = bom + encoded
	}
	hash, err := f.git(ctx, encoded, "hash-object", "-w", "--stdin")
	if err != nil {
		return err
	}
	current, err := f.gitStageZero(ctx, seen.Path)
	if err != nil || current != entry {
		return ErrGitIndexChanged
	}
	_, err = f.git(ctx, fmt.Sprintf("%s %s\t%s\x00", mode, strings.TrimSpace(hash), seen.Path), "update-index", "-z", "--index-info")
	return err
}
