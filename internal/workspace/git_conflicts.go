package workspace

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

var ErrGitConflictChanged = errors.New("the Git conflict changed after review")

type GitConflictSide uint8

const (
	GitConflictYours GitConflictSide = iota
	GitConflictTheirs
)

type gitStage struct {
	mode, object string
}

type GitConflictFile struct {
	Path string
	// Index stages 1 (base), 2 (ours), and 3 (theirs).
	stages [3]gitStage
}

type GitConflicts struct {
	Files, Resolved []GitConflictFile
	GitConflictContext
}

type GitConflictContext struct {
	Operation, Yours, Theirs, Commit string
	Reversed                         bool
	head, stopped                    string
	detached                         bool
}

type GitConflict struct {
	File                GitConflictFile
	Base, Yours, Theirs string
	Text                bool
	Context             GitConflictContext
	disk                conflictDisk
	project             *project
}

type conflictDisk struct {
	info     fs.FileInfo
	hash     [32]byte
	document *Document
}

func (f *Folder) GitConflicts(ctx context.Context) (GitConflicts, error) {
	f.project.saves.Lock()
	defer f.project.saves.Unlock()

	if err := f.checkGitRoot(ctx); err != nil {
		return GitConflicts{}, err
	}
	files, err := f.gitConflictFiles(ctx, "--unmerged")
	if err != nil {
		return GitConflicts{}, err
	}
	f.retainGitPatchConflicts(files)
	operation, err := f.gitConflictContext(ctx, files)
	if err != nil {
		return GitConflicts{}, err
	}
	result := GitConflicts{Files: files, GitConflictContext: operation}
	if operation.InProgress() {
		result.Resolved, err = f.gitConflictFiles(ctx, "--resolve-undo")
		result.Resolved = slices.DeleteFunc(result.Resolved, func(saved GitConflictFile) bool {
			return slices.ContainsFunc(files, func(file GitConflictFile) bool { return file.Path == saved.Path })
		})
	}
	return result, err
}

func (c GitConflictContext) InProgress() bool {
	switch c.Operation {
	case "merge", "rebase", "cherry-pick", "revert", "am":
		return true
	}
	return false
}

func (f *Folder) gitConflictFiles(ctx context.Context, option string, paths ...string) ([]GitConflictFile, error) {
	out, err := f.git(ctx, "", append([]string{"ls-files", option, "-z", "--"}, paths...)...)
	if err != nil {
		return nil, err
	}
	return parseGitConflictFiles(out)
}

func parseGitConflictFiles(out string) ([]GitConflictFile, error) {
	var files []GitConflictFile
	for record := range strings.SplitSeq(strings.TrimSuffix(out, "\x00"), "\x00") {
		if record == "" {
			continue
		}
		metadata, path, _ := strings.Cut(record, "\t")
		fields := strings.Fields(metadata)
		if len(fields) != 3 || !fullGitHash(fields[1]) || !validConflictPath(path) {
			return nil, fs.ErrInvalid
		}
		n, err := strconv.Atoi(fields[2])
		if err != nil || n < 1 || n > 3 {
			return nil, fs.ErrInvalid
		}
		if len(files) == 0 || files[len(files)-1].Path != path {
			files = append(files, GitConflictFile{Path: path})
		}
		files[len(files)-1].stages[n-1] = gitStage{mode: fields[0], object: fields[1]}
	}
	return files, nil
}

func validConflictPath(path string) bool {
	return path != "." && filepath.IsLocal(path) && fs.ValidPath(filepath.ToSlash(path)) &&
		!slices.ContainsFunc(strings.Split(filepath.ToSlash(path), "/"), func(name string) bool {
			return strings.EqualFold(name, ".git")
		})
}

type gitManualStash struct {
	head  string
	files []GitConflictFile
}

func (f *Folder) gitConflictContext(ctx context.Context, files []GitConflictFile) (GitConflictContext, error) {
	result, err := f.readGitConflictContext(ctx)
	if err == nil && result.Operation == "" && len(files) != 0 {
		if !slices.ContainsFunc(files, func(file GitConflictFile) bool { return !slices.Contains(f.project.patchConflicts, file) }) {
			result.Operation = "patch"
			return result, nil
		}
		result.Operation = "unstash"
		manual := f.project.manualStash
		result.Reversed = manual == nil || manual.head != result.head ||
			slices.ContainsFunc(files, func(file GitConflictFile) bool { return !slices.Contains(manual.files, file) })
	}
	return result, err
}

func (f *Folder) readGitConflictContext(ctx context.Context) (GitConflictContext, error) {
	root, err := f.openGitDirectory(ctx)
	if err != nil {
		return GitConflictContext{}, err
	}
	defer root.Close()
	read := func(path string) string {
		file, _, err := openRegular(root, path, os.O_RDONLY)
		if err != nil {
			return ""
		}
		defer file.Close()
		data, _ := io.ReadAll(io.LimitReader(file, 4096))
		line, _, _ := strings.Cut(string(data), "\n")
		return strings.TrimSpace(line)
	}
	headRef := read("HEAD")
	head, err := f.gitCommitID(ctx, "HEAD")
	if err != nil && (!strings.HasPrefix(headRef, "ref: refs/heads/") || ctx.Err() != nil) {
		return GitConflictContext{}, err
	}
	result := GitConflictContext{Yours: strings.TrimPrefix(headRef, "ref: refs/heads/"), head: head, detached: fullGitHash(headRef)}
	for _, dir := range []string{"rebase-merge", "rebase-apply"} {
		if name := read(dir + "/head-name"); name != "" {
			result.Operation, result.Reversed = "rebase", true
			result.Yours = strings.TrimPrefix(name, "refs/heads/")
			result.Theirs, result.stopped = read(dir+"/onto"), read("REBASE_HEAD")
			result.Commit = result.stopped
			return result, nil
		}
	}
	for _, item := range []struct{ ref, operation string }{
		{"MERGE_HEAD", "merge"}, {"CHERRY_PICK_HEAD", "cherry-pick"}, {"REVERT_HEAD", "revert"}, {"rebase-apply/applying", "am"},
	} {
		value := read(item.ref)
		info, statError := root.Lstat(item.ref)
		if value == "" && (statError != nil || !info.Mode().IsRegular()) {
			continue
		}
		result.Operation, result.stopped = item.operation, value
		result.Theirs, result.Commit = value, value
		if item.operation == "merge" {
			_, branch, quoted := strings.Cut(read("MERGE_MSG"), "'")
			if name, _, found := strings.Cut(branch, "'"); quoted && found {
				result.Theirs = name
			}
		}
		break
	}
	return result, nil
}

func (f *Folder) openGitDirectory(ctx context.Context) (*os.Root, error) {
	dir, err := f.git(ctx, "", "rev-parse", "--absolute-git-dir")
	if err != nil {
		return nil, err
	}
	return os.OpenRoot(strings.TrimRight(dir, "\r\n"))
}

func (f *Folder) GitReadConflict(ctx context.Context, path string) (GitConflict, error) {
	f.project.saves.Lock()
	defer f.project.saves.Unlock()

	if !validConflictPath(path) {
		return GitConflict{}, fs.ErrInvalid
	}
	if err := f.checkGitRoot(ctx); err != nil {
		return GitConflict{}, err
	}
	files, err := f.gitConflictFiles(ctx, "--unmerged", path)
	if err != nil {
		return GitConflict{}, err
	}
	if len(files) != 1 || files[0].Path != path {
		return GitConflict{}, ErrGitConflictChanged
	}
	file := files[0]
	result, err := f.gitConflictSnapshot(ctx, file)
	if err != nil {
		return GitConflict{}, err
	}
	if result.disk.document == nil {
		return result, nil
	}
	left, right := result.sideStages()
	stages := [3]gitStage{file.stages[0], file.stages[left], file.stages[right]}
	for i, value := range []*string{&result.Base, &result.Yours, &result.Theirs} {
		text, editable, err := f.gitConflictText(ctx, stages[i])
		if err != nil {
			return GitConflict{}, err
		}
		if !editable {
			return result, nil
		}
		*value = text
	}
	result.Text = true
	return result, nil
}

func (c GitConflict) sideStages() (int, int) {
	if c.Context.Reversed {
		return 2, 1
	}
	return 1, 2
}

func (f *Folder) gitConflictText(ctx context.Context, stage gitStage) (string, bool, error) {
	switch stage.mode {
	case "":
		return "", true, nil
	case "100644", "100755":
	default:
		return "", false, nil
	}
	raw, read, err := f.gitBlob(ctx, stage.object)
	return editorText(raw), read && utf8.ValidString(raw) && !strings.ContainsRune(raw, 0), err
}

func (f *Folder) gitBlob(ctx context.Context, object string) (string, bool, error) {
	return f.gitBlobWithin(ctx, object, LargeFileThreshold)
}

func (f *Folder) gitBlobWithin(ctx context.Context, object string, limit int64) (string, bool, error) {
	size, err := f.git(ctx, "", "cat-file", "-s", object)
	if err != nil {
		return "", false, err
	}
	n, err := strconv.ParseInt(strings.TrimSpace(size), 10, 64)
	if err != nil || n < 0 || n > limit {
		return "", false, nil
	}
	raw, err := f.git(ctx, "", "cat-file", "blob", object)
	return raw, err == nil, err
}

func (f *Folder) gitConflictSnapshot(ctx context.Context, reviewed GitConflictFile) (GitConflict, error) {
	if !validConflictPath(reviewed.Path) {
		return GitConflict{}, fs.ErrInvalid
	}
	files, err := f.gitConflictFiles(ctx, "--unmerged", reviewed.Path)
	if err != nil {
		return GitConflict{}, err
	}
	if len(files) != 1 || files[0] != reviewed {
		return GitConflict{}, ErrGitConflictChanged
	}
	state, err := f.gitConflictContext(ctx, files)
	if err != nil {
		return GitConflict{}, err
	}
	disk, err := f.readConflictDisk(ctx, reviewed.Path)
	return GitConflict{File: reviewed, Context: state, disk: disk, project: f.project}, err
}

func (f *Folder) readConflictDisk(ctx context.Context, path string) (conflictDisk, error) {
	root, err := f.project.open()
	if err != nil {
		return conflictDisk{}, err
	}
	defer root.Close()
	info, err := root.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return conflictDisk{}, nil
	}
	if err != nil {
		return conflictDisk{}, err
	}
	disk := conflictDisk{info: info}
	switch {
	case info.Mode()&fs.ModeSymlink != 0:
		target, err := root.Readlink(path)
		disk.hash = sha256.Sum256([]byte(target))
		return disk, err
	case !info.Mode().IsRegular():
		return disk, nil
	}
	file, opened, err := openRegular(root, path, os.O_RDONLY)
	if err != nil {
		return conflictDisk{}, err
	}
	defer file.Close()
	if !sameConflictEntry(info, opened) {
		return conflictDisk{}, ErrChanged
	}
	if opened.Size() <= LargeFileThreshold {
		raw, err := io.ReadAll(io.LimitReader(file, LargeFileThreshold+1))
		if err != nil {
			return conflictDisk{}, err
		}
		if int64(len(raw)) != opened.Size() {
			return conflictDisk{}, ErrChanged
		}
		disk.hash = sha256.Sum256(raw)
		if utf8.Valid(raw) && !strings.ContainsRune(string(raw), 0) {
			text := string(raw)
			disk.document = &Document{Path: path, Text: editorText(text), LineEndings: lineEndings(text),
				project: f.project, raw: text, info: opened}
		}
	} else {
		sum := sha256.New()
		for {
			if err := ctx.Err(); err != nil {
				return conflictDisk{}, err
			}
			if _, err := io.CopyN(sum, file, 256<<10); err != nil {
				if err != io.EOF {
					return conflictDisk{}, err
				}
				break
			}
		}
		disk.hash = [32]byte(sum.Sum(nil))
	}
	entry, err := root.Lstat(path)
	if err != nil || !sameConflictEntry(info, entry) {
		return conflictDisk{}, ErrChanged
	}
	return disk, nil
}

func sameConflictEntry(a, b fs.FileInfo) bool {
	if a == nil || b == nil {
		return a == b
	}
	return os.SameFile(a, b) && a.Mode() == b.Mode() && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

func (f *Folder) recheckGitConflict(ctx context.Context, review GitConflict) (GitConflict, error) {
	if err := f.RequireTrust(); err != nil {
		return GitConflict{}, err
	}
	if review.project != f.project || ctx.Err() != nil {
		return GitConflict{}, ErrGitConflictChanged
	}
	current, err := f.gitConflictSnapshot(ctx, review.File)
	if err != nil {
		return GitConflict{}, err
	}
	if current.Context != review.Context || current.disk.hash != review.disk.hash || !sameConflictEntry(current.disk.info, review.disk.info) {
		return GitConflict{}, ErrGitConflictChanged
	}
	return current, nil
}

// GitApplyConflict returns a new review when the worktree write succeeds and
// staging fails, so the caller can preserve the result and retry staging.
func (f *Folder) GitApplyConflict(ctx context.Context, review GitConflict, text string) (GitConflict, error) {
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	current, err := f.recheckGitConflict(ctx, review)
	if err != nil {
		return review, err
	}
	if !review.Text || current.disk.document == nil {
		return review, ErrText
	}
	document := current.disk.document
	if text != document.Text {
		raw, sourceText, err := document.encoded(text)
		if err != nil {
			return review, err
		}
		saved, err := document.saveLocked(text, raw, sourceText)
		if err != nil {
			return review, err
		}
		review.disk = conflictDisk{info: saved.info, document: saved, hash: sha256.Sum256([]byte(saved.raw))}
	}
	_, err = f.git(ctx, "", "add", "--", review.File.Path)
	return review, err
}

func (f *Folder) GitAcceptConflict(ctx context.Context, review GitConflict, side GitConflictSide) error {
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	if _, err := f.recheckGitConflict(ctx, review); err != nil {
		return err
	}
	return f.acceptGitConflict(ctx, review, side)
}

func (f *Folder) GitAcceptConflicts(ctx context.Context, reviewed GitConflicts, files []GitConflictFile, side GitConflictSide) error {
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	if err := f.RequireTrust(); err != nil {
		return err
	}
	var reviews []GitConflict
	for _, file := range files {
		current, err := f.gitConflictSnapshot(ctx, file)
		if err != nil {
			return err
		}
		if current.Context != reviewed.GitConflictContext {
			return ErrGitConflictChanged
		}
		reviews = append(reviews, current)
	}
	for _, review := range reviews {
		if _, err := f.recheckGitConflict(ctx, review); err != nil {
			return err
		}
		if err := f.acceptGitConflict(ctx, review, side); err != nil {
			return err
		}
	}
	return nil
}

func (f *Folder) acceptGitConflict(ctx context.Context, review GitConflict, side GitConflictSide) error {
	stage, right := review.sideStages()
	switch side {
	case GitConflictYours:
	case GitConflictTheirs:
		stage = right
	default:
		return fs.ErrInvalid
	}
	path, entry := review.File.Path, review.File.stages[stage]
	if entry == (gitStage{}) {
		_, err := f.git(ctx, "", "rm", "-f", "--sparse", "--ignore-unmatch", "--", path)
		return err
	}
	if entry.mode != "160000" {
		option := "--ours"
		if stage == 2 {
			option = "--theirs"
		}
		if _, err := f.git(ctx, "", "checkout", option, "--no-recurse-submodules", "--ignore-skip-worktree-bits", "--", path); err != nil {
			return err
		}
	}
	current, err := f.gitConflictFiles(ctx, "--unmerged", path)
	if err != nil {
		return err
	}
	if len(current) != 1 || current[0] != review.File {
		return ErrGitConflictChanged
	}
	_, err = f.git(ctx, fmt.Sprintf("%s %s\t%s\x00", entry.mode, entry.object, path), "update-index", "-z", "--index-info")
	return err
}

func (f *Folder) GitRevertResolved(ctx context.Context, reviewed GitConflicts, file GitConflictFile) error {
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	if err := f.RequireTrust(); err != nil {
		return err
	}
	if !validConflictPath(file.Path) || !reviewed.InProgress() || !slices.Contains(reviewed.Resolved, file) {
		return fs.ErrInvalid
	}
	current, err := f.readGitConflictContext(ctx)
	if err != nil {
		return err
	}
	resolved, err := f.gitConflictFiles(ctx, "--resolve-undo", file.Path)
	if err != nil {
		return err
	}
	if current != reviewed.GitConflictContext || len(resolved) != 1 || resolved[0] != file {
		return ErrGitConflictChanged
	}
	if unmerged, err := f.gitConflictFiles(ctx, "--unmerged", file.Path); err != nil {
		return err
	} else if len(unmerged) != 0 {
		return ErrGitConflictChanged
	}
	// Git protects a resolved file with unstaged changes during checkout
	// --merge. Check it explicitly for the modify/delete form as well.
	patch, err := f.git(ctx, "", "diff", "--no-ext-diff", "--no-textconv", "--", file.Path)
	if err != nil {
		return err
	}
	if patch != "" {
		return ErrGitConflictChanged
	}
	args := []string{"checkout", "--no-recurse-submodules", "--ignore-skip-worktree-bits"}
	if file.stages[1].object != "" && file.stages[2].object != "" {
		_, err := f.git(ctx, "", append(args, "--merge", "--", file.Path)...)
		return err
	}
	var index strings.Builder
	writeGitConflictStages(&index, file)
	if _, err := f.git(ctx, index.String(), "update-index", "-z", "--index-info"); err != nil {
		return err
	}
	choose := "--ours"
	if file.stages[1].object == "" {
		choose = "--theirs"
	}
	_, err = f.git(ctx, "", append(args, choose, "--", file.Path)...)
	return err
}
