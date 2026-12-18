package workspace

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

var ErrGitShelfChanged = errors.New("the shelf changed after review")

type GitShelfFile struct {
	Path, Original string
	Patch          []byte
	staged, local  string
}

type GitShelf struct {
	ID, Name, Head string
	Created        time.Time
	Files          []GitShelfFile
}

func (s GitShelf) Patch(paths []string) string {
	var patch strings.Builder
	for _, file := range s.Files {
		if paths == nil || slices.Contains(paths, file.Path) {
			patch.Write(file.Patch)
		}
	}
	return patch.String()
}

type GitShelfStore struct{ dir string }

var gitShelfDisk sync.Mutex

func NewGitShelfStore(data, project string) GitShelfStore {
	if data == "" {
		return GitShelfStore{}
	}
	return GitShelfStore{dir: filepath.Join(data, "git-shelf", fmt.Sprintf("%x", sha256.Sum256([]byte(project))))}
}

func (s GitShelfStore) List() ([]GitShelf, error) {
	gitShelfDisk.Lock()
	defer gitShelfDisk.Unlock()
	if s.dir == "" {
		return nil, nil
	}
	files, err := os.ReadDir(s.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []GitShelf
	for _, file := range files {
		id, ok := strings.CutSuffix(file.Name(), ".json")
		if !ok || !file.Type().IsRegular() || !validGitShelfID(id) {
			continue
		}
		shelf, err := s.read(id)
		if err != nil {
			return nil, err
		}
		out = append(out, shelf)
	}
	slices.SortFunc(out, func(a, b GitShelf) int { return b.Created.Compare(a.Created) })
	return out, nil
}

func validGitShelfID(id string) bool {
	return len(id) >= 26 && len(id) <= 64 && strings.Trim(id, "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567") == ""
}

func (s GitShelfStore) read(id string) (GitShelf, error) {
	if s.dir == "" || !validGitShelfID(id) {
		return GitShelf{}, fs.ErrInvalid
	}
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return GitShelf{}, err
	}
	defer root.Close()
	file, _, err := openRegular(root, id+".json", os.O_RDONLY)
	if err != nil {
		return GitShelf{}, err
	}
	defer file.Close()
	var shelf GitShelf
	err = json.NewDecoder(file).Decode(&shelf)
	if err == nil && shelf.ID != id {
		err = ErrGitShelfChanged
	}
	return shelf, err
}

func (s GitShelfStore) write(shelf GitShelf) error {
	if s.dir == "" || !validGitShelfID(shelf.ID) {
		return fs.ErrInvalid
	}
	if err := os.MkdirAll(s.dir, 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(s.dir, ".shelf-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	err = json.NewEncoder(file).Encode(shelf)
	if err == nil {
		err = file.Sync()
	}
	if err := errors.Join(err, file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), filepath.Join(s.dir, shelf.ID+".json"))
}

func (s GitShelfStore) reviewed(shelf GitShelf) (GitShelf, error) {
	current, err := s.read(shelf.ID)
	if err != nil {
		return GitShelf{}, err
	}
	if current.Name != shelf.Name || current.Head != shelf.Head || !current.Created.Equal(shelf.Created) ||
		len(current.Files) != len(shelf.Files) || current.Patch(nil) != shelf.Patch(nil) {
		return GitShelf{}, ErrGitShelfChanged
	}
	return current, nil
}

func (s GitShelfStore) Rename(review GitShelf, name string) error {
	gitShelfDisk.Lock()
	defer gitShelfDisk.Unlock()
	shelf, err := s.reviewed(review)
	if err != nil {
		return err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return fs.ErrInvalid
	}
	shelf.Name = name
	return s.write(shelf)
}

func (s GitShelfStore) Remove(review GitShelf) error {
	gitShelfDisk.Lock()
	defer gitShelfDisk.Unlock()
	if _, err := s.reviewed(review); err != nil {
		return err
	}
	return os.Remove(filepath.Join(s.dir, review.ID+".json"))
}

func (c GitChange) CanShelve() bool {
	return !c.Untracked() && c.Index != 'U' && c.Worktree != 'U' &&
		!(c.Index == 'A' && c.Worktree == 'A') && !(c.Index == 'D' && c.Worktree == 'D')
}

func (f *Folder) GitReviewShelf(ctx context.Context, changes []GitChange) (GitShelf, error) {
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	return f.captureShelf(ctx, changes)
}

func (f *Folder) captureShelf(ctx context.Context, changes []GitChange) (GitShelf, error) {
	var result GitShelf
	if err := f.checkGitRoot(ctx); err != nil {
		return result, err
	}
	head, err := f.gitCommitID(ctx, "HEAD")
	if err != nil {
		return result, err
	}
	result.Head = head
	for _, change := range changes {
		if !change.CanShelve() || !validConflictPath(change.Path) || change.Original != "" && !validConflictPath(change.Original) {
			return result, fs.ErrInvalid
		}
		if files, err := f.gitConflictFiles(ctx, "--unmerged", gitPaths(change)[1:]...); err != nil {
			return result, err
		} else if len(files) != 0 {
			return result, ErrGitConflictChanged
		}
		paths := gitPaths(change)
		args := []string{"diff", "--binary", "--full-index", "--find-renames", "--no-ext-diff", "--no-textconv", "--src-prefix=a/", "--dst-prefix=b/"}
		diff := func(revs ...string) (string, error) {
			return f.git(ctx, "", append(append(slices.Clone(args), revs...), paths...)...)
		}
		all, err := diff(head)
		if err != nil {
			return result, err
		}
		staged, err := diff("--cached", head)
		if err != nil {
			return result, err
		}
		local, err := diff()
		if err != nil {
			return result, err
		}
		if all == "" {
			all = staged
		}
		if all != "" {
			result.Files = append(result.Files, GitShelfFile{Path: change.Path, Original: change.Original, Patch: []byte(all),
				staged: staged, local: local})
		}
	}
	return result, nil
}

func (f *Folder) GitShelve(ctx context.Context, store GitShelfStore, reviewed GitShelf, name string, changes []GitChange) (GitShelf, error) {
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	if err := f.RequireTrust(); err != nil {
		return GitShelf{}, err
	}
	if name = strings.TrimSpace(name); name == "" {
		return GitShelf{}, fs.ErrInvalid
	}
	current, err := f.captureShelf(ctx, changes)
	if err != nil {
		return GitShelf{}, err
	}
	if current.Head != reviewed.Head || len(current.Files) == 0 || !slices.EqualFunc(current.Files, reviewed.Files,
		func(a, b GitShelfFile) bool {
			return a.Path == b.Path && a.Original == b.Original && a.staged == b.staged && a.local == b.local &&
				slices.Equal(a.Patch, b.Patch)
		}) {
		return GitShelf{}, ErrGitShelfChanged
	}
	current.ID, current.Name, current.Created = rand.Text(), name, time.Now()
	gitShelfDisk.Lock()
	err = store.write(current)
	gitShelfDisk.Unlock()
	if err != nil {
		return GitShelf{}, err
	}
	args := []string{"restore", "--source", current.Head, "--staged", "--worktree", "--"}
	for _, file := range current.Files {
		args = append(args, file.Path)
		if file.Original != "" {
			args = append(args, file.Original)
		}
	}
	_, err = f.git(ctx, "", args...)
	return current, err
}

func (f *Folder) GitUnshelve(ctx context.Context, store GitShelfStore, reviewed GitShelf, selected []string, remove bool) ([]string, error) {
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	if err := f.RequireTrust(); err != nil {
		return nil, err
	}
	if err := f.checkGitRoot(ctx); err != nil {
		return nil, err
	}
	gitShelfDisk.Lock()
	defer gitShelfDisk.Unlock()
	shelf, err := store.reviewed(reviewed)
	if err != nil {
		return nil, err
	}
	patch := shelf.Patch(selected)
	if patch == "" {
		return nil, fs.ErrInvalid
	}
	args := []string{"apply", "--whitespace=nowarn", "-"}
	if _, err = f.git(ctx, patch, args...); err != nil {
		return nil, err
	}
	matched := func(file GitShelfFile) bool { return selected == nil || slices.Contains(selected, file.Path) }
	var applied []string
	for _, file := range shelf.Files {
		if matched(file) {
			applied = append(applied, file.Path)
			if file.Original != "" {
				applied = append(applied, file.Original)
			}
		}
	}
	if !remove {
		return applied, nil
	}
	shelf.Files = slices.DeleteFunc(shelf.Files, matched)
	if len(shelf.Files) == 0 {
		return applied, os.Remove(filepath.Join(store.dir, shelf.ID+".json"))
	}
	return applied, store.write(shelf)
}
