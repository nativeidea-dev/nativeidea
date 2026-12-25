package workspace

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/nativeidea-dev/nativeidea/internal/merge"
)

const (
	// GitGutterMaxBytes caps file/blob size for live editor gutter hunk diffs.
	GitGutterMaxBytes = 2 << 20
	// GitGutterMaxLines caps line count for live editor gutter hunk diffs.
	GitGutterMaxLines = 50000
)

// GitGutterKind classifies a line-level Git change shown in the editor gutter.
type GitGutterKind uint8

const (
	GitGutterAdded GitGutterKind = iota + 1
	GitGutterModified
	GitGutterDeleted
)

// GitGutterStage indicates whether a gutter hunk is unstaged, staged, or both.
type GitGutterStage uint8

const (
	GitGutterUnstaged GitGutterStage = iota
	GitGutterStaged
	GitGutterPartiallyStaged
)

// GitGutterHunk describes one contiguous line-level change in an editor buffer
// relative to HEAD / Index.
type GitGutterHunk struct {
	Kind          GitGutterKind
	Stage         GitGutterStage
	StartLine     int // 0-based inclusive start line in current buffer
	EndLine       int // 0-based exclusive end line in current buffer (== StartLine for Deleted)
	ByteStart     int // UTF-8 byte start in current buffer
	ByteEnd       int // UTF-8 byte end in current buffer
	HeadByteStart int // UTF-8 byte start in HEAD baseline
	HeadByteEnd   int // UTF-8 byte end in HEAD baseline
	OldStartLine  int // 0-based inclusive start line in HEAD baseline
	OldEndLine    int // 0-based exclusive end line in HEAD baseline
	OldText       string
	NewText       string
}

// GitGutterBase holds the HEAD and Index baselines of a tracked file for
// computing editor gutter hunks and staging/unstaging individual hunks.
type GitGutterBase struct {
	Path     string
	HasHead  bool
	Head     string
	HasIndex bool
	Index    string
	Staging  GitStaging
}

// ExceedsGitGutterLimit reports whether text is too large for live gutter diffs.
func ExceedsGitGutterLimit(text string) bool {
	return len(text) > GitGutterMaxBytes || strings.Count(text, "\n") >= GitGutterMaxLines
}

func checkNoSymlinkPathInRoot(root *os.Root, rel string) error {
	clean := path.Clean(filepath.ToSlash(strings.TrimSpace(rel)))
	if clean == "" || clean == "." || strings.HasPrefix(clean, "/") || strings.HasPrefix(clean, "../") || clean == ".." {
		return fs.ErrInvalid
	}
	parts := strings.Split(clean, "/")
	for i := 1; i <= len(parts); i++ {
		sub := strings.Join(parts[:i], "/")
		info, err := root.Lstat(sub)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fs.ErrPermission
		}
	}
	return nil
}

// GitGutterBase loads HEAD and Index text blobs for relPath within a Git root,
// rejecting symlinks via os.Root/Lstat and returning an empty baseline for
// untracked or oversized files.
func (f *Folder) GitGutterBase(ctx context.Context, relPath, originalPath string) (GitGutterBase, error) {
	if err := f.checkGitRoot(ctx); err != nil {
		return GitGutterBase{}, err
	}
	relPath = path.Clean(filepath.ToSlash(strings.TrimSpace(relPath)))
	if !validConflictPath(relPath) {
		return GitGutterBase{}, fs.ErrInvalid
	}
	if originalPath != "" {
		originalPath = path.Clean(filepath.ToSlash(strings.TrimSpace(originalPath)))
		if !validConflictPath(originalPath) {
			return GitGutterBase{}, fs.ErrInvalid
		}
	}
	root, err := os.OpenRoot(f.Path)
	if err != nil {
		return GitGutterBase{}, err
	}
	defer root.Close()
	if err := checkNoSymlinkPathInRoot(root, relPath); err != nil {
		return GitGutterBase{}, err
	}

	staging := GitStaging{Path: relPath, project: f.project}
	entry, err := f.gitStageZero(ctx, relPath)
	if err != nil {
		return GitGutterBase{}, err
	}
	staging.entry = entry
	if entry.object != "" {
		raw, blobErr := f.gitTextBlob(ctx, entry)
		if blobErr != nil {
			return GitGutterBase{}, blobErr
		}
		if ExceedsGitGutterLimit(raw) {
			return GitGutterBase{}, nil
		}
		staging.raw = raw
		staging.Index = editorText(raw)
	}
	gitHead, err := f.gitCommitID(ctx, "HEAD")
	if err != nil && ctx.Err() != nil {
		return GitGutterBase{}, err
	}
	staging.gitHead = gitHead
	if gitHead != "" {
		headPath := relPath
		if originalPath != "" {
			headPath = originalPath
		}
		record, treeErr := f.git(ctx, "", "ls-tree", "-z", gitHead, "--", headPath)
		if treeErr != nil {
			return GitGutterBase{}, treeErr
		}
		if record != "" {
			meta, name, _ := strings.Cut(strings.TrimSuffix(record, "\x00"), "\t")
			fields := strings.Fields(meta)
			if name != headPath || len(fields) != 3 || fields[1] != "blob" || !fullGitHash(fields[2]) {
				return GitGutterBase{}, ErrText
			}
			raw, blobErr := f.gitTextBlob(ctx, gitStage{mode: fields[0], object: fields[2]})
			if blobErr != nil {
				return GitGutterBase{}, blobErr
			}
			if ExceedsGitGutterLimit(raw) {
				return GitGutterBase{}, nil
			}
			staging.Head = editorText(raw)
			staging.headRaw = raw
			staging.headMode = fields[0]
			staging.hasHead = true
		}
	}
	return GitGutterBase{
		Path:     relPath,
		HasHead:  staging.hasHead,
		Head:     staging.Head,
		HasIndex: staging.HasIndex(),
		Index:    staging.Index,
		Staging:  staging,
	}, nil
}

func gutterRangeTouches(a, b merge.Range) bool {
	if a.Start == a.End && b.Start == b.End {
		return a.Start == b.Start
	}
	if a.Start == a.End {
		return b.Start <= a.Start && a.Start <= b.End
	}
	if b.Start == b.End {
		return a.Start <= b.Start && b.Start <= a.End
	}
	return a.Start < b.End && b.Start < a.End
}

func offsetToLineSpan(text string, start, end int) (startLine, endLine int) {
	if start < 0 {
		start = 0
	}
	if start > len(text) {
		start = len(text)
	}
	if end < start {
		end = start
	}
	if end > len(text) {
		end = len(text)
	}
	startLine = strings.Count(text[:start], "\n")
	if start == end {
		return startLine, startLine
	}
	slice := text[start:end]
	lines := strings.Count(slice, "\n")
	if !strings.HasSuffix(slice, "\n") {
		lines++
	}
	if lines < 1 {
		lines = 1
	}
	return startLine, startLine + lines
}

// ComputeGitGutterHunks calculates line-level added, modified, and deleted hunks
// for bufferText against base.Head / base.Index, classifying each hunk as
// Unstaged, Staged, or PartiallyStaged.
func ComputeGitGutterHunks(base GitGutterBase, bufferText string) []GitGutterHunk {
	if !base.HasHead && !base.HasIndex {
		return nil
	}
	if ExceedsGitGutterLimit(bufferText) || ExceedsGitGutterLimit(base.Head) || ExceedsGitGutterLimit(base.Index) {
		return nil
	}
	head := ""
	if base.HasHead {
		head = base.Head
	}
	// When HasHead && !HasIndex (e.g. git rm --cached), the index entry is empty.
	index := ""
	if base.HasIndex {
		index = base.Index
	}

	if head == bufferText && (!base.HasIndex || index == bufferText) {
		return nil
	}

	headToBuf := merge.LineEdits(head, bufferText)
	if len(headToBuf) == 0 {
		return nil
	}

	var unstagedBufRanges []merge.Range
	var stagedHeadRanges []merge.Range
	if base.HasIndex && index == head {
		// Fast path: index matches HEAD (no staged changes at all).
		unstagedBufRanges = make([]merge.Range, 0, len(headToBuf))
		shift := 0
		for _, edit := range headToBuf {
			bStart := edit.Start + shift
			bEnd := bStart + len(edit.Text)
			unstagedBufRanges = append(unstagedBufRanges, merge.Range{Start: bStart, End: bEnd})
			shift += len(edit.Text) - (edit.End - edit.Start)
		}
	} else {
		if index != bufferText {
			indexToBuf := merge.LineEdits(index, bufferText)
			unstagedBufRanges = make([]merge.Range, 0, len(indexToBuf))
			unstagedShift := 0
			for _, edit := range indexToBuf {
				bStart := edit.Start + unstagedShift
				bEnd := bStart + len(edit.Text)
				unstagedBufRanges = append(unstagedBufRanges, merge.Range{Start: bStart, End: bEnd})
				unstagedShift += len(edit.Text) - (edit.End - edit.Start)
			}
		}
		if head != index {
			headToIndex := merge.LineEdits(head, index)
			stagedHeadRanges = make([]merge.Range, 0, len(headToIndex))
			for _, edit := range headToIndex {
				stagedHeadRanges = append(stagedHeadRanges, edit.Range)
			}
		}
	}

	hunks := make([]GitGutterHunk, 0, len(headToBuf))
	shift := 0
	for _, edit := range headToBuf {
		bufStart := edit.Start + shift
		bufEnd := bufStart + len(edit.Text)
		shift += len(edit.Text) - (edit.End - edit.Start)

		oldText := head[edit.Start:edit.End]
		newText := edit.Text
		var kind GitGutterKind
		switch {
		case oldText == "" && newText != "":
			kind = GitGutterAdded
		case oldText != "" && newText == "":
			kind = GitGutterDeleted
		default:
			kind = GitGutterModified
		}

		startLine, endLine := offsetToLineSpan(bufferText, bufStart, bufEnd)
		oldStartLine, oldEndLine := offsetToLineSpan(head, edit.Start, edit.End)

		bufSpan := merge.Range{Start: bufStart, End: bufEnd}
		headSpan := edit.Range
		hasUnstaged := false
		for _, r := range unstagedBufRanges {
			if gutterRangeTouches(bufSpan, r) {
				hasUnstaged = true
				break
			}
		}
		hasStaged := false
		for _, r := range stagedHeadRanges {
			if gutterRangeTouches(headSpan, r) {
				hasStaged = true
				break
			}
		}
		stage := GitGutterUnstaged
		switch {
		case hasStaged && hasUnstaged:
			stage = GitGutterPartiallyStaged
		case hasStaged:
			stage = GitGutterStaged
		}

		hunks = append(hunks, GitGutterHunk{
			Kind:          kind,
			Stage:         stage,
			StartLine:     startLine,
			EndLine:       endLine,
			ByteStart:     bufStart,
			ByteEnd:       bufEnd,
			HeadByteStart: edit.Start,
			HeadByteEnd:   edit.End,
			OldStartLine:  oldStartLine,
			OldEndLine:    oldEndLine,
			OldText:       oldText,
			NewText:       newText,
		})
	}
	return hunks
}

// StageGitGutterHunk returns the next Index content with only the unstaged
// edits belonging to hunk applied from bufferText.
func StageGitGutterHunk(base GitGutterBase, bufferText string, hunk GitGutterHunk) (string, bool) {
	if !base.HasIndex {
		return "", false
	}
	index := base.Index
	edits := merge.LineEdits(index, bufferText)
	if len(edits) == 0 {
		return index, false
	}
	target := merge.Range{Start: hunk.ByteStart, End: hunk.ByteEnd}
	var out strings.Builder
	cursor := 0
	shift := 0
	applied := false
	for _, edit := range edits {
		bStart := edit.Start + shift
		bEnd := bStart + len(edit.Text)
		shift += len(edit.Text) - (edit.End - edit.Start)
		if !gutterRangeTouches(merge.Range{Start: bStart, End: bEnd}, target) {
			continue
		}
		out.WriteString(index[cursor:edit.Start])
		out.WriteString(edit.Text)
		cursor = edit.End
		applied = true
	}
	if !applied {
		return index, false
	}
	out.WriteString(index[cursor:])
	next := out.String()
	return next, next != index
}

// UnstageGitGutterHunk returns the next Index content with only the staged
// edits belonging to hunk reverted back to base.Head.
func UnstageGitGutterHunk(base GitGutterBase, hunk GitGutterHunk) (nextIndex string, removeFromIndex bool, changed bool) {
	if !base.HasIndex {
		return "", false, false
	}
	head := ""
	if base.HasHead {
		head = base.Head
	}
	index := base.Index
	edits := merge.LineEdits(head, index)
	if len(edits) == 0 {
		return index, false, false
	}
	target := merge.Range{Start: hunk.HeadByteStart, End: hunk.HeadByteEnd}
	var out strings.Builder
	cursor := 0
	shift := 0
	reverted := false
	for _, edit := range edits {
		idxStart := edit.Start + shift
		idxEnd := idxStart + len(edit.Text)
		shift += len(edit.Text) - (edit.End - edit.Start)
		if !gutterRangeTouches(edit.Range, target) {
			continue
		}
		out.WriteString(index[cursor:idxStart])
		out.WriteString(head[edit.Start:edit.End])
		cursor = idxEnd
		reverted = true
	}
	if !reverted {
		return index, false, false
	}
	out.WriteString(index[cursor:])
	next := out.String()
	if !base.HasHead && next == "" {
		return "", true, true
	}
	return next, false, next != index
}

// GitStageGutterHunk stages or unstages a single editor gutter hunk into the
// repository index while verifying index integrity and symlink safety.
func (f *Folder) GitStageGutterHunk(ctx context.Context, base GitGutterBase, bufferText string, hunk GitGutterHunk, unstage bool) error {
	if !base.HasIndex {
		return ErrGitIndexChanged
	}
	if unstage {
		nextIndex, removeFromIndex, changed := UnstageGitGutterHunk(base, hunk)
		if !changed {
			return nil
		}
		if removeFromIndex {
			f.project.saves.Lock()
			defer f.project.saves.Unlock()
			if err := f.RequireTrust(); err != nil {
				return err
			}
			if base.Staging.project != f.project || !validConflictPath(base.Path) {
				return fs.ErrInvalid
			}
			if err := f.checkGitRoot(ctx); err != nil {
				return err
			}
			current, err := f.gitStageZero(ctx, base.Path)
			if err != nil {
				return err
			}
			if current != base.Staging.entry {
				return ErrGitIndexChanged
			}
			_, err = f.git(ctx, "", "rm", "--cached", "--", base.Path)
			return err
		}
		return f.GitWriteIndex(ctx, base.Staging, nextIndex, false)
	}
	nextIndex, changed := StageGitGutterHunk(base, bufferText, hunk)
	if !changed {
		return nil
	}
	return f.GitWriteIndex(ctx, base.Staging, nextIndex, false)
}
