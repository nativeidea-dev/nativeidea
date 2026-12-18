package workspace

import (
	"context"
	"crypto/sha256"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
)

var (
	ErrSearchPattern   = errors.New("invalid regular expression")
	ErrSearchMask      = errors.New("invalid file mask")
	ErrSearchDirectory = errors.New("search directory is outside the project or missing")
	ErrSearchTimeout   = errors.New("search timed out")
)

type ProjectTextQuery struct {
	TextQuery
	Directory, Mask string
	// A nil Paths slice uses the directory scope. A non-nil one names the
	// exact files to search, including open buffers without a disk entry.
	Paths                   []string
	OnlyTests, ExcludeTests bool
}

type TextHit struct {
	Path, Line string
	Start, End Position
	Digest     [sha256.Size]byte
}

func (t TextIndex) Hit(name string, match TextMatch) TextHit {
	start, end := t.Position(match.Start), t.Position(match.End)
	lineStart := t.lines[start.Line]
	lineEnd := len(t.Text)
	if start.Line+1 < len(t.lines) {
		lineEnd = t.lines[start.Line+1] - 1
	}
	// Large generated lines could otherwise retain whole files in the UI.
	clipStart := max(lineStart, match.Start-160)
	clipEnd := min(lineEnd, clipStart+512)
	return TextHit{Path: name, Line: strings.Clone(strings.ToValidUTF8(t.Text[clipStart:clipEnd], "")), Start: start, End: end}
}

type fileMask struct {
	include, exclude []string
}

func parseFileMask(text string) (fileMask, error) {
	var mask fileMask
	for part := range strings.SplitSeq(text, ",") {
		pattern, negated := strings.CutPrefix(strings.TrimSpace(part), "!")
		pattern = strings.TrimLeft(strings.TrimPrefix(strings.TrimSpace(pattern), "./"), "/")
		if pattern == "" {
			continue
		}
		if !doublestar.ValidatePattern(pattern) {
			return fileMask{}, ErrSearchMask
		}
		if negated {
			mask.exclude = append(mask.exclude, pattern)
		} else {
			mask.include = append(mask.include, pattern)
		}
	}
	return mask, nil
}

func (m fileMask) matches(name string) bool {
	match := func(pattern string) bool {
		target := name
		if !strings.ContainsRune(pattern, '/') {
			target = path.Base(name)
		}
		if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
			pattern, target = strings.ToLower(pattern), strings.ToLower(target)
		}
		return doublestar.MatchUnvalidated(pattern, target)
	}
	return (len(m.include) == 0 || slices.ContainsFunc(m.include, match)) && !slices.ContainsFunc(m.exclude, match)
}

type ignoreDirectoryRule struct {
	base, pattern              string
	negated, relative, dirOnly bool
}

func loadIgnoreRules(root *os.Root, inherited []ignoreDirectoryRule, file, base string) []ignoreDirectoryRule {
	opened, info, err := openRegular(root, filepath.FromSlash(file), os.O_RDONLY)
	if err != nil {
		return inherited
	}
	defer opened.Close()
	if info.Size() > 1024*1024 {
		return inherited
	}
	text, err := readText(opened)
	if err != nil {
		return inherited
	}
	rules := slices.Clone(inherited)
	for line := range strings.SplitSeq(editorText(text), "\n") {
		line = strings.TrimRight(line, " ")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		pattern, negated := strings.CutPrefix(line, "!")
		pattern, dirOnly := strings.CutSuffix(pattern, "/")
		relative := strings.ContainsRune(pattern, '/')
		pattern = strings.TrimPrefix(pattern, "/")
		if pattern != "" && doublestar.ValidatePattern(pattern) {
			rules = append(rules, ignoreDirectoryRule{base: base, pattern: pattern, negated: negated, relative: relative, dirOnly: dirOnly})
		}
	}
	return rules
}

func ignoredSearchPath(name string, directory bool, rules []ignoreDirectoryRule) bool {
	for i := len(rules) - 1; i >= 0; i-- {
		rule := rules[i]
		if rule.dirOnly && !directory {
			continue
		}
		child := name
		if rule.base != "." {
			child = strings.TrimPrefix(name, rule.base+"/")
		}
		if !rule.relative {
			child = path.Base(child)
		}
		if doublestar.MatchUnvalidated(rule.pattern, child) {
			return !rule.negated
		}
	}
	return false
}

// SearchText emits each matching file in source order. Windows and editors
// can supply draft overlays without letting the scan read from their state.
func (f *Folder) SearchText(ctx context.Context, q ProjectTextQuery, overlays map[string]string, limit int, emit func([]TextHit)) (bool, error) {
	if q.Text == "" {
		return false, nil
	}
	matcher, err := CompileTextQuery(q.TextQuery)
	if err != nil {
		return false, ErrSearchPattern
	}
	mask, err := parseFileMask(q.Mask)
	if err != nil {
		return false, err
	}
	root, err := f.project.open()
	if err != nil {
		return false, err
	}
	defer root.Close()

	total := 0
	files := f.project.fileRules()
	scan := func(name string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		name = filepath.Clean(name)
		if !filepath.IsLocal(name) || name == "." || files.hiddenPath(name) || !mask.matches(filepath.ToSlash(name)) {
			return nil
		}
		isTest := strings.HasSuffix(name, "_test.go")
		if (q.OnlyTests && !isTest) || (q.ExcludeTests && isTest) {
			return nil
		}
		text, overlay := overlays[name]
		if !overlay {
			file, _, err := openRegular(root, name, os.O_RDONLY)
			if err != nil {
				return nil
			}
			raw, err := readTextContext(ctx, file)
			file.Close()
			if err != nil {
				return ctx.Err()
			}
			text = editorText(raw)
		}
		budget := 0
		if limit > 0 {
			budget = limit - total + 1
		}
		matches, err := matcher.FindFile(ctx, text, name, nil, budget)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return ErrSearchTimeout
		}
		if len(matches) == 0 {
			return nil
		}
		limited := budget > 0 && len(matches) == budget
		if limited {
			matches = matches[:budget-1]
		}
		if len(matches) > 0 {
			index := IndexText(text)
			hits := make([]TextHit, 0, len(matches))
			digest := TextDigest(text)
			for _, match := range matches {
				hit := index.Hit(name, match)
				hit.Digest = digest
				hits = append(hits, hit)
			}
			total += len(hits)
			emit(hits)
		}
		if limited {
			return errSearchLimit
		}
		return nil
	}
	if q.Paths != nil {
		for _, name := range q.Paths {
			if err = scan(name); err != nil {
				break
			}
		}
	} else {
		err = walkSearchFiles(ctx, root, q.Directory, files, false, scan)
	}
	if errors.Is(err, errSearchLimit) {
		return true, nil
	}
	return false, err
}

func TextDigest(text string) [sha256.Size]byte {
	return sha256.Sum256([]byte(text))
}

var errSearchLimit = errors.New("search match limit reached")

func walkSearchFiles(ctx context.Context, root *os.Root, directory string, files *fileRules, ignoreFiles bool, scan func(string) error) error {
	dir := filepath.ToSlash(filepath.Clean(directory))
	if !fs.ValidPath(dir) || slices.Contains(strings.Split(dir, "/"), ".git") {
		return ErrSearchDirectory
	}
	if files.hiddenPath(dir) {
		return nil
	}
	rules := loadIgnoreRules(root, nil, ".git/info/exclude", ".")
	// A selected subdirectory is itself the search root, while rules from
	// project ancestors still apply to directories below it.
	if dir != "." {
		parent := "."
		for segment := range strings.SplitSeq(dir, "/") {
			rules = loadIgnoreRules(root, rules, path.Join(parent, ".gitignore"), parent)
			rules = loadIgnoreRules(root, rules, path.Join(parent, ".ignore"), parent)
			parent = path.Join(parent, segment)
			info, err := root.Lstat(filepath.FromSlash(parent))
			if err != nil || !info.IsDir() {
				return ErrSearchDirectory
			}
		}
	}
	var walk func(string, []ignoreDirectoryRule) error
	walk = func(dir string, rules []ignoreDirectoryRule) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		children, err := fs.ReadDir(root.FS(), dir)
		if err != nil {
			if errors.Is(err, fs.ErrPermission) || errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		rules = loadIgnoreRules(root, rules, path.Join(dir, ".gitignore"), dir)
		rules = loadIgnoreRules(root, rules, path.Join(dir, ".ignore"), dir)
		for _, child := range children {
			if child.Name() == ".git" {
				continue
			}
			name := path.Join(dir, child.Name())
			if files.hiddenEntry(name) {
				continue
			}
			switch {
			case child.IsDir():
				if ignoredSearchPath(name, true, rules) {
					continue
				}
				err = walk(name, rules)
			case child.Type().IsRegular() && (!ignoreFiles || !ignoredSearchPath(name, false, rules)):
				err = scan(filepath.FromSlash(name))
			}
			if err != nil {
				return err
			}
		}
		return nil
	}
	return walk(dir, rules)
}
