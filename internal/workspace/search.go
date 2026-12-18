package workspace

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

type FileEntry struct {
	Path      string
	Directory bool
}

// FileIndex reads names through the project root. A Git-ignored file may
// still be found by name, as in the reference file chooser.
func (f *Folder) FileIndex(ctx context.Context) ([]FileEntry, error) {
	root, err := f.project.open()
	if err != nil {
		return nil, err
	}
	defer root.Close()
	rules := f.project.fileRules()
	var files []FileEntry
	err = fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			if name != "." && (errors.Is(err, fs.ErrPermission) || errors.Is(err, fs.ErrNotExist)) {
				return nil
			}
			return err
		}
		if name == "." {
			return nil
		}
		if rules.hiddenEntry(name) {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if entry.IsDir() || entry.Type().IsRegular() {
			files = append(files, FileEntry{Path: filepath.FromSlash(name), Directory: entry.IsDir()})
		}
		return nil
	})
	return files, err
}

type fileMatch struct {
	entry FileEntry
	score int
}

// FindFiles ranks name matches above path-only matches and returns a
// deterministic order for equal scores.
func FindFiles(ctx context.Context, index []FileEntry, query string, limit int) ([]FileEntry, error) {
	query = strings.TrimPrefix(strings.ToLower(strings.ReplaceAll(strings.TrimSpace(query), "\\", "/")), "./")
	onlyFolders := strings.HasSuffix(query, "/")
	query = strings.Trim(query, "/")
	if query == "" || limit <= 0 {
		return nil, nil
	}
	byPath := strings.Contains(query, "/")
	needle := []rune(query)
	var matches []fileMatch
	for _, entry := range index {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if onlyFolders && !entry.Directory {
			continue
		}
		name := strings.ToLower(filepath.Base(entry.Path))
		if !byPath {
			if score, ok := fuzzyScore(name, needle); ok {
				matches = append(matches, fileMatch{entry, score + 10000 + nameScore(name, query)})
				continue
			}
		}
		if score, ok := fuzzyScore(strings.ToLower(filepath.ToSlash(entry.Path)), needle); ok {
			matches = append(matches, fileMatch{entry, score + nameScore(name, path.Base(query))})
		}
	}
	slices.SortFunc(matches, func(a, b fileMatch) int {
		if a.score != b.score {
			return cmp.Compare(b.score, a.score)
		}
		if len(a.entry.Path) != len(b.entry.Path) {
			return cmp.Compare(len(a.entry.Path), len(b.entry.Path))
		}
		return strings.Compare(a.entry.Path, b.entry.Path)
	})
	out := make([]FileEntry, 0, min(len(matches), limit))
	for _, match := range matches[:cap(out)] {
		out = append(out, match.entry)
	}
	return out, ctx.Err()
}

func nameScore(name, query string) int {
	stem, _, _ := strings.Cut(name, ".")
	switch {
	case name == query:
		return 4000
	case stem == query:
		return 3000
	case strings.HasPrefix(name, query):
		return 600
	}
	return 0
}

// SymbolMatch ranks a folded subsequence in a declaration name.
func SymbolMatch(name string, folded []rune) (int, bool) {
	name = strings.ToLower(name)
	score, ok := fuzzyScore(name, folded)
	if !ok {
		return 0, false
	}
	return score + nameScore(name, string(folded)), true
}

func fuzzyScore(text string, query []rune) (int, bool) {
	at, score, last := 0, 0, -2
	boundary := true
	for i, r := range []rune(text) {
		if r == query[at] {
			score += 3
			if boundary {
				score += 10
			}
			if i == last+1 {
				score += 14
			}
			at++
			if at == len(query) {
				return score, true
			}
			last = i
		}
		boundary = strings.ContainsRune("/_ .-", r)
	}
	return 0, false
}
