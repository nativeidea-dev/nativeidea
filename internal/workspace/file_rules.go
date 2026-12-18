package workspace

import (
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bmatcuk/doublestar/v4"

	"github.com/nativeidea-dev/nativeidea/internal/filetypes"
)

type fileRules struct {
	names   []string
	exclude []string
}

var defaultFileRules = newFileRules(filetypes.Settings{})

func newFileRules(settings filetypes.Settings) *fileRules {
	return &fileRules{names: slices.Clone(settings.IgnoredPatterns()), exclude: slices.Clone(settings.ExcludePatterns())}
}

func (f *Folder) SetFileRules(settings filetypes.Settings) {
	f.project.rules.Store(newFileRules(settings))
}

func (p *project) fileRules() *fileRules {
	if rules := p.rootOwner().rules.Load(); rules != nil {
		return rules
	}
	return defaultFileRules
}

func (rules *fileRules) ignored(name string) bool {
	return slices.ContainsFunc(rules.names, func(pattern string) bool {
		if strings.HasPrefix(pattern, "*") && !strings.ContainsAny(pattern[1:], "*?") {
			return strings.HasSuffix(name, pattern[1:])
		}
		return filetypes.MatchName(pattern, name)
	})
}

func (rules *fileRules) hiddenEntry(name string) bool {
	if rules.ignored(path.Base(name)) {
		return true
	}
	return slices.ContainsFunc(rules.exclude, func(pattern string) bool {
		target := name
		if !strings.Contains(pattern, "/") && !strings.Contains(pattern, "**") {
			target = path.Base(name)
		}
		ok, _ := doublestar.Match(pattern, target)
		return ok
	})
}

func (rules *fileRules) hiddenPath(name string) bool {
	for name = filepath.ToSlash(filepath.Clean(name)); name != "." && name != "/"; name = path.Dir(name) {
		if rules.hiddenEntry(name) {
			return true
		}
	}
	return false
}

func (f *Folder) HiddenPath(name string) bool { return f.project.fileRules().hiddenPath(name) }

func (f *Folder) IgnoredName(name string) bool { return f.project.fileRules().ignored(name) }
