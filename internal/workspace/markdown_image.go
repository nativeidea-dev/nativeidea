package workspace

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const MaxMarkdownImageSize = 16 * 1024 * 1024

func ReadMarkdownImage(path string) ([]byte, error) {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	file, info, err := openRegular(root, filepath.Base(path), os.O_RDONLY)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if info.Size() > MaxMarkdownImageSize {
		return nil, ErrFileSize
	}
	return io.ReadAll(io.LimitReader(file, MaxMarkdownImageSize+1))
}

// SaveMarkdownImage stores an explicitly imported image beside its document.
// Every attempt reserves a new filename so imports never replace existing assets.
func (d *Document) SaveMarkdownImage(ctx context.Context, folder, name string, data []byte) (string, string, error) {
	if d.ReadOnly || d.Kind != TextFile {
		return "", "", ErrReadOnly
	}
	if len(data) == 0 || len(data) > MaxMarkdownImageSize {
		return "", "", ErrFileSize
	}
	folder = strings.ReplaceAll(strings.TrimSpace(folder), `\`, "/")
	if folder == "" {
		folder = "assets"
	}
	if filepath.IsAbs(folder) || strings.ContainsAny(folder, ":\x00") || !projectChildName(name) {
		return "", "", fs.ErrInvalid
	}
	parent := filepath.Dir(d.Path)
	directory := filepath.Join(parent, filepath.FromSlash(folder))
	if !filepath.IsLocal(directory) {
		return "", "", fs.ErrInvalid
	}
	parts := strings.Split(filepath.ToSlash(directory), "/")
	if directory != "." {
		for _, part := range parts {
			if !projectChildName(part) {
				return "", "", fs.ErrInvalid
			}
		}
	}
	p := d.project
	p.saves.Lock()
	defer p.saves.Unlock()
	if err := ctx.Err(); err != nil {
		return "", "", err
	}
	root, err := p.open()
	if err != nil {
		return "", "", err
	}
	defer root.Close()
	if directory != "." {
		current := "."
		for _, part := range parts {
			current = filepath.Join(current, part)
			if err := root.Mkdir(current, 0755); err != nil && !errors.Is(err, fs.ErrExist) {
				return "", "", err
			}
			info, err := root.Lstat(current)
			if err != nil {
				return "", "", err
			}
			if !info.IsDir() {
				return "", "", fs.ErrInvalid
			}
		}
	}
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return "", "", err
		}
		filename := name
		if attempt > 0 {
			filename = stem + "-" + strconv.Itoa(attempt) + ext
		}
		target := filepath.Join(directory, filename)
		file, err := root.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return "", "", err
		}
		_, err = file.Write(data)
		if err = errors.Join(err, file.Close()); err != nil {
			_ = root.Remove(target)
			return "", "", err
		}
		link, err := filepath.Rel(parent, target)
		if err != nil {
			return "", "", err
		}
		parts := strings.Split(filepath.ToSlash(link), "/")
		for i, part := range parts {
			parts[i] = url.PathEscape(part)
		}
		return target, strings.Join(parts, "/"), nil
	}
}
