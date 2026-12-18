// Package workspace browses local projects and saves their text documents.
package workspace

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
)

var ErrChanged = errors.New("file or project changed on disk")

type project struct {
	path           string
	info           fs.FileInfo
	owner          *project
	saves          sync.Mutex
	subrootsMu     sync.Mutex
	subroots       map[string]*Folder
	rules          atomic.Pointer[fileRules]
	restricted     atomic.Bool
	goCache        string
	goSettings     atomic.Pointer[GoSettings]
	gitSettings    atomic.Pointer[GitSettings]
	svnSettings    atomic.Pointer[SVNSettings]
	manualStash    *gitManualStash   // Protected by saves.
	patchConflicts []GitConflictFile // Protected by saves.
}

func (p *project) rootOwner() *project {
	if p != nil && p.owner != nil {
		return p.owner
	}
	return p
}

func (f *Folder) SetGoCache(path string) { f.project.goCache = path }

// Folder is one directory listing within the project at Path.
type Folder struct {
	Path    string
	Dir     string // Project-relative directory, "." at the root.
	Entries []fs.DirEntry
	project *project
}

// SameProject checks the path and its directory identity across two opens.
func (f *Folder) SameProject(other *Folder) bool {
	return f.Path == other.Path && os.SameFile(f.project.info, other.project.info)
}

// OpenFolder lists the selected directory. Opening a project does not execute its contents.
func OpenFolder(path string) (*Folder, error) {
	if path == "" {
		return nil, &os.PathError{Op: "open", Path: path, Err: fs.ErrInvalid}
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(abs)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	info, err := root.Stat(".")
	if err != nil {
		return nil, err
	}
	p := &project{path: abs, info: info}
	return p.list(root, ".")
}

// open checks that the selected path still names the same project directory.
func (p *project) open() (*os.Root, error) {
	root, err := os.OpenRoot(p.path)
	if err != nil {
		return nil, err
	}
	info, err := root.Stat(".")
	if err == nil && os.SameFile(p.info, info) {
		return root, nil
	}
	root.Close()
	if err != nil {
		return nil, err
	}
	return nil, ErrChanged
}

// List reads a project-relative directory without changing the project root.
func (f *Folder) List(dir string) (*Folder, error) {
	root, err := f.project.open()
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return f.project.list(root, dir)
}

func (p *project) list(root *os.Root, dir string) (*Folder, error) {
	entries, err := fs.ReadDir(root.FS(), filepath.ToSlash(dir))
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(entries, func(a, b fs.DirEntry) int {
		if a.IsDir() != b.IsDir() {
			if a.IsDir() {
				return -1
			}
			return 1
		}
		return strings.Compare(strings.ToLower(a.Name()), strings.ToLower(b.Name()))
	})
	return &Folder{Path: p.path, Dir: dir, Entries: entries, project: p}, nil
}
