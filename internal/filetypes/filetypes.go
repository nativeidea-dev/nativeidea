// Package filetypes resolves the file types configured for a project.
package filetypes

import (
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

type Language struct {
	ID, Name, FirstLine string
	Patterns            []string
}

type Association struct {
	Patterns, Removed, Hashbangs []string
}

type Settings struct {
	Associations map[string]Association
	Overrides    map[string]string
	IgnoredNames []string
	Exclude      []string
}

const (
	PlainText = "plaintext"
	Markdown  = "markdown"
)

var (
	byID = func() map[string]Language {
		out := make(map[string]Language, len(languages))
		for _, language := range languages {
			out[language.ID] = language
		}
		return out
	}()
	firstLines = func() map[string]*regexp.Regexp {
		out := make(map[string]*regexp.Regexp)
		for _, language := range languages {
			if language.FirstLine != "" {
				out[language.ID] = regexp.MustCompile(language.FirstLine)
			}
		}
		return out
	}()
	wildcards = strings.NewReplacer(`\*`, ".*", `\?`, ".")
)

func (s Settings) IgnoredPatterns() []string {
	if s.IgnoredNames != nil {
		return s.IgnoredNames
	}
	return []string{"*.pyc", "*.pyo", "*.rbc", "*.yarb", "*~", ".DS_Store", ".git", ".hg", ".jj",
		".ropeproject", ".svn", "CVS", "__pycache__", "_svn", "vssver.scc", "vssver2.scc", "Thumbs.db", "desktop.ini"}
}

func (s Settings) ExcludePatterns() []string {
	if s.Exclude != nil {
		return s.Exclude
	}
	return []string{"**/.git", "**/node_modules", "**/target"}
}

func Languages() []Language { return languages }

func ByID(id string) Language { return byID[id] }

func MatchName(pattern, name string) bool {
	if !strings.ContainsAny(pattern, "*?") {
		return name == pattern
	}
	expression := wildcards.Replace(regexp.QuoteMeta(pattern))
	matched, _ := regexp.MatchString("(?s)^(?:"+expression+")$", name)
	return matched
}

func (l Language) SampleName() string {
	for _, pattern := range l.Patterns {
		if extension, ok := extensionPattern(pattern); ok {
			return "file." + extension
		}
		if !strings.ContainsAny(pattern, "*?") {
			return pattern
		}
	}
	return ""
}

func extensionPattern(pattern string) (string, bool) {
	ext, ok := strings.CutPrefix(pattern, "*.")
	return ext, ok && ext != "" && !strings.ContainsAny(ext, "*?")
}

func matchesPattern(choices []string, pattern string) bool {
	return slices.ContainsFunc(choices, func(value string) bool { return strings.EqualFold(pattern, value) })
}

func (s Settings) Patterns(id string) []string {
	language, assoc := ByID(id), s.Associations[id]
	out := slices.DeleteFunc(slices.Clone(language.Patterns), func(pattern string) bool {
		return matchesPattern(assoc.Removed, pattern)
	})
	return append(out, assoc.Patterns...)
}

func (s Settings) WithPattern(id, pattern string) Settings {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" || ByID(id).ID == "" {
		return s
	}
	s.Associations = cloneMap(s.Associations)
	for _, language := range languages {
		if language.ID != id && matchesPattern(s.Patterns(language.ID), pattern) {
			s.removePattern(language.ID, pattern)
		}
	}
	assoc := s.Associations[id]
	if matchesPattern(ByID(id).Patterns, pattern) {
		assoc.Removed = withoutPattern(assoc.Removed, pattern)
	} else if !matchesPattern(assoc.Patterns, pattern) {
		assoc.Patterns = append(slices.Clone(assoc.Patterns), pattern)
	}
	s.setAssociation(id, assoc)
	return s
}

func (s Settings) WithoutPattern(id, pattern string) Settings {
	s.Associations = cloneMap(s.Associations)
	s.removePattern(id, pattern)
	return s
}

func (s Settings) removePattern(id, pattern string) {
	assoc := s.Associations[id]
	assoc.Patterns = withoutPattern(assoc.Patterns, pattern)
	if matchesPattern(ByID(id).Patterns, pattern) && !matchesPattern(assoc.Removed, pattern) {
		assoc.Removed = append(slices.Clone(assoc.Removed), pattern)
	}
	s.setAssociation(id, assoc)
}

func withoutPattern(patterns []string, removed string) []string {
	return slices.DeleteFunc(slices.Clone(patterns), func(value string) bool { return strings.EqualFold(value, removed) })
}

func (s Settings) WithHashbangs(id string, interpreters []string) Settings {
	s.Associations = cloneMap(s.Associations)
	assoc := s.Associations[id]
	assoc.Hashbangs = interpreters
	s.setAssociation(id, assoc)
	return s
}

func (s Settings) setAssociation(id string, assoc Association) {
	if len(assoc.Patterns)+len(assoc.Removed)+len(assoc.Hashbangs) == 0 {
		delete(s.Associations, id)
	} else {
		s.Associations[id] = assoc
	}
}

func (s Settings) WithOverride(path, id string) Settings {
	s.Overrides = cloneMap(s.Overrides)
	if id == "" {
		delete(s.Overrides, path)
	} else {
		s.Overrides[path] = id
	}
	return s
}

func cloneMap[V any](values map[string]V) map[string]V {
	next := make(map[string]V, len(values)+1)
	maps.Copy(next, values)
	return next
}

type nameMatches struct {
	literal, glob, ext string
	globSize, extSize  int
}

func (m *nameMatches) add(id, pattern, name, lower string) {
	switch extension, simple := extensionPattern(pattern); {
	case simple:
		if len(extension) >= m.extSize && strings.HasSuffix(lower, "."+strings.ToLower(extension)) {
			m.ext, m.extSize = id, len(extension)
		}
	case strings.ContainsAny(pattern, "*?"):
		if len(pattern) >= m.globSize && MatchName(pattern, name) {
			m.glob, m.globSize = id, len(pattern)
		}
	case name == pattern:
		m.literal = id
	}
}

// Assigned returns a file type supplied by a per-file override or added name pattern.
func (s Settings) Assigned(path string) string {
	if id := s.Overrides[path]; ByID(id).ID != "" {
		return id
	}
	name := filepath.Base(path)
	matches := s.customNames(name, strings.ToLower(name))
	for _, id := range []string{matches.literal, matches.glob, matches.ext} {
		if id != "" {
			return id
		}
	}
	return ""
}

func (s Settings) customNames(name, lower string) nameMatches {
	var matches nameMatches
	for _, id := range slices.Sorted(maps.Keys(s.Associations)) {
		if ByID(id).ID != "" {
			for _, pattern := range s.Associations[id].Patterns {
				matches.add(id, pattern, name, lower)
			}
		}
	}
	return matches
}

// Detect classifies a file without executing the interpreter named in its first line.
func (s Settings) Detect(path, source string) string {
	if id := s.Overrides[path]; ByID(id).ID != "" {
		return id
	}
	name := filepath.Base(path)
	lower := strings.ToLower(name)
	custom := s.customNames(name, lower)
	if custom.literal != "" {
		return custom.literal
	}
	var builtIn nameMatches
	for _, language := range languages {
		removed := s.Associations[language.ID].Removed
		for _, pattern := range language.Patterns {
			if !matchesPattern(removed, pattern) {
				builtIn.add(language.ID, pattern, name, lower)
			}
		}
	}
	extension := builtIn.ext
	if custom.ext != "" && custom.extSize >= builtIn.extSize {
		extension = custom.ext
	}
	for _, id := range []string{builtIn.literal, custom.glob, builtIn.glob, extension} {
		if id != "" {
			return id
		}
	}
	line, _, _ := strings.Cut(source, "\n")
	if command, ok := strings.CutPrefix(line, "#!"); ok {
		tokens := strings.FieldsFunc(command, func(r rune) bool { return unicode.IsSpace(r) || r == '/' })
		for _, id := range slices.Sorted(maps.Keys(s.Associations)) {
			for _, interpreter := range s.Associations[id].Hashbangs {
				if ByID(id).ID != "" && slices.Contains(tokens, interpreter) {
					return id
				}
			}
		}
	}
	for _, language := range languages {
		if expression := firstLines[language.ID]; expression != nil && expression.MatchString(line) {
			return language.ID
		}
	}
	return PlainText
}
