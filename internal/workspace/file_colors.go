package workspace

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
)

var FileColorNames = []string{"blue", "green", "orange", "rose", "violet", "yellow", "gray"}

type FileColorRule struct {
	Scope string
	Color string
}

type FileColorPreferences struct {
	Enabled     bool
	EditorTabs  bool
	ProjectView bool
	Colors      []FileColorRule
}

func DefaultFileColors() FileColorPreferences {
	return FileColorPreferences{Enabled: true, EditorTabs: true, ProjectView: true,
		Colors: []FileColorRule{{Scope: "Non-Project Files", Color: "yellow"}, {Scope: "Tests", Color: "green"}}}
}

var fileColorHex = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

func ValidFileColor(value string) bool {
	return slices.Contains(FileColorNames, strings.ToLower(value)) || fileColorHex.MatchString(value)
}

// FileColor returns the first matching rule's color. An invalid color on a
// matching rule suppresses the rules after it, as an empty decoration does.
func (p FileColorPreferences) FileColor(path string, context ScopeContext, directory bool) string {
	if !p.Enabled {
		return ""
	}
	for _, rule := range p.Colors {
		if context.InScope(rule.Scope, path, directory) {
			if ValidFileColor(rule.Color) {
				return strings.ToLower(rule.Color)
			}
			return ""
		}
	}
	return ""
}

// FileColorPathPattern names exactly a file or a folder and its descendants.
// Empty paths and characters reserved by scope expressions cannot be named.
func FileColorPathPattern(relative string, directory bool) string {
	if relative == "" || strings.ContainsAny(relative, "()|&!*[]") || strings.ContainsFunc(relative, unicode.IsSpace) {
		return ""
	}
	if directory {
		return "file:" + relative + "//*"
	}
	return "file:" + relative
}

func (p FileColorPreferences) OwnFileColor(scopes []NamedScope, relative string, directory bool) string {
	pattern := FileColorPathPattern(relative, directory)
	if pattern == "" || !slices.ContainsFunc(scopes, func(s NamedScope) bool { return s.Name == relative && s.Pattern == pattern }) {
		return ""
	}
	for _, rule := range p.Colors {
		if rule.Scope == relative {
			return rule.Color
		}
	}
	return ""
}

func (p FileColorPreferences) WithOwnFileColor(scopes []NamedScope, relative string, directory bool, color string) (FileColorPreferences, []NamedScope) {
	pattern := FileColorPathPattern(relative, directory)
	if pattern == "" {
		return p, scopes
	}
	scopes = slices.DeleteFunc(slices.Clone(scopes), func(s NamedScope) bool { return s.Name == relative })
	p.Colors = slices.DeleteFunc(slices.Clone(p.Colors), func(rule FileColorRule) bool { return rule.Scope == relative })
	if color != "" {
		scopes = append(scopes, NamedScope{Name: relative, Pattern: pattern})
		p.Colors = append([]FileColorRule{{Scope: relative, Color: color}}, p.Colors...)
	}
	return p, scopes
}
