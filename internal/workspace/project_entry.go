package workspace

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// CreateTextFile writes the initial text of a new, exclusively allocated project file.
func (f *Folder) CreateTextFile(dir, name, text string, mode fs.FileMode) (string, error) {
	if (!projectEntry(dir) && dir != ".") || !projectChildName(name) {
		return "", fs.ErrInvalid
	}
	target := filepath.Join(dir, name)
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	root, err := f.project.open()
	if err != nil {
		return "", err
	}
	defer root.Close()
	file, err := root.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return "", err
	}
	_, err = io.WriteString(file, text)
	err = errors.Join(err, file.Close())
	if err != nil {
		_ = root.Remove(target)
	}
	return target, err
}

// CreateFileBytes creates a project file from already encoded bytes. The file
// is allocated exclusively and is removed when writing fails.
func (f *Folder) CreateFileBytes(dir, name string, data []byte, mode fs.FileMode) (string, error) {
	if !projectEntry(dir) && dir != "." || !projectChildName(name) {
		return "", fs.ErrInvalid
	}
	target := filepath.Join(dir, name)
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	root, err := f.project.open()
	if err != nil {
		return "", err
	}
	defer root.Close()
	file, err := root.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return "", err
	}
	if _, err = file.Write(data); err != nil {
		_ = file.Close()
		_ = root.Remove(target)
		return "", err
	}
	if err = file.Close(); err != nil {
		_ = root.Remove(target)
		return "", err
	}
	return target, nil
}

// CreatePathFileBytes creates a file below the project root, making missing
// parent directories as needed. The file is allocated exclusively and is
// removed when writing fails.
func (f *Folder) CreatePathFileBytes(name string, data []byte, mode fs.FileMode) (string, error) {
	name = filepath.ToSlash(name)
	if f == nil || f.project == nil || !projectEntry(name) {
		return "", fs.ErrInvalid
	}
	parts := strings.Split(name, "/")
	for _, part := range parts {
		if !projectChildName(part) {
			return "", fs.ErrInvalid
		}
	}
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	root, err := f.project.open()
	if err != nil {
		return "", err
	}
	defer root.Close()
	for index := 1; index < len(parts); index++ {
		directory := strings.Join(parts[:index], "/")
		if err := root.Mkdir(directory, 0755); err != nil && !errors.Is(err, fs.ErrExist) {
			return "", err
		}
		info, err := root.Stat(directory)
		if err != nil {
			return "", err
		}
		if !info.IsDir() {
			return "", fs.ErrInvalid
		}
	}
	file, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return "", err
	}
	if _, err = file.Write(data); err != nil {
		_ = file.Close()
		_ = root.Remove(name)
		return "", err
	}
	if err = file.Close(); err != nil {
		_ = root.Remove(name)
		return "", err
	}
	return name, nil
}

func projectChildName(name string) bool {
	return filepath.IsLocal(name) && name != "." && name == filepath.Base(name) &&
		!strings.ContainsAny(name, "/\\\x00") && !strings.EqualFold(name, ".git")
}

func projectEntry(name string) bool {
	return filepath.IsLocal(name) && name != "." && fs.ValidPath(filepath.ToSlash(name)) &&
		!strings.EqualFold(strings.Split(filepath.ToSlash(name), "/")[0], ".git")
}

func (f *Folder) CreateEntry(dir, name string, directory bool) (string, error) {
	if (!projectEntry(dir) && dir != ".") || !projectChildName(name) {
		return "", fs.ErrInvalid
	}
	target := filepath.Join(dir, name)
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	root, err := f.project.open()
	if err != nil {
		return "", err
	}
	defer root.Close()
	if directory {
		err = root.Mkdir(target, 0755)
	} else {
		var file *os.File
		file, err = root.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
		if err == nil {
			err = file.Close()
		}
	}
	return target, err
}

func (f *Folder) RenameEntry(name, newName string) (string, error) {
	if !projectEntry(name) || !projectChildName(newName) {
		return "", fs.ErrInvalid
	}
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	root, err := f.project.open()
	if err != nil {
		return "", err
	}
	defer root.Close()
	parent := filepath.Dir(name)
	target := filepath.Join(parent, newName)
	if target == name {
		return name, nil
	}
	if err := renameEntry(root, parent, filepath.Base(name), newName); err != nil {
		return "", err
	}
	return target, nil
}

// renameEntryInRoot performs a rooted rename without overwriting a distinct
// existing entry while permitting case-only renames on case-insensitive volumes.
func renameEntryInRoot(root *os.Root, parent, from, to string) error {
	dir, err := root.OpenRoot(parent)
	if err != nil {
		return err
	}
	defer dir.Close()
	fromInfo, err := dir.Lstat(from)
	if err != nil {
		return err
	}
	if toInfo, err := dir.Lstat(to); err == nil {
		if !os.SameFile(fromInfo, toInfo) {
			return fs.ErrExist
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return dir.Rename(from, to)
}

func (d *Document) Moved(path string) *Document {
	next := *d
	next.Path = path
	return &next
}

// TrashPath validates the selected entry and resolves its containing
// directory. The platform moves the entry itself to its recoverable trash.
func (f *Folder) TrashPath(name string) (string, error) {
	if !projectEntry(name) {
		return "", fs.ErrInvalid
	}
	root, err := f.project.open()
	if err != nil {
		return "", err
	}
	defer root.Close()
	if _, err := root.Lstat(name); err != nil {
		return "", err
	}
	parent, err := f.taskDirectory(filepath.Dir(name))
	if err != nil {
		return "", err
	}
	return filepath.Join(parent, filepath.Base(name)), nil
}
