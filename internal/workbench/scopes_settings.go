package workbench

import (
	"maps"
	"slices"
	"strings"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

type scopesDraft struct {
	global    []workspace.NamedScope
	inherited []workspace.NamedScope
	project   []workspace.NamedScope // A non-nil empty list overrides the global scopes.
	scoped    bool
}

func (s fileColorSettings) scopesDraft(root string) scopesDraft {
	project, overridden := s.ProjectScopes[root]
	if overridden && project == nil {
		project = []workspace.NamedScope{}
	}
	global := validScopes(s.GlobalScopes)
	return scopesDraft{global: global, inherited: global, project: validScopes(project), scoped: root != ""}
}

// Settings only displays and consumes named entries. Leave the raw name and
// pattern intact so editing a pattern never changes its error offsets.
func validScopes(scopes []workspace.NamedScope) []workspace.NamedScope {
	blank := func(s workspace.NamedScope) bool { return strings.TrimSpace(s.Name) == "" }
	if slices.ContainsFunc(scopes, blank) {
		return slices.DeleteFunc(slices.Clone(scopes), blank)
	}
	return scopes
}

func (d scopesDraft) values(project bool) []workspace.NamedScope {
	if !project {
		return d.global
	}
	if d.project != nil {
		return d.project
	}
	return d.inherited
}

func (d scopesDraft) dirty(saved scopesDraft) bool {
	return !slices.Equal(d.global, saved.global) || d.projectChanged(saved)
}

func (d scopesDraft) projectChanged(saved scopesDraft) bool {
	return (d.project == nil) != (saved.project == nil) || !slices.Equal(d.project, saved.project)
}

func (d scopesDraft) withValues(next []workspace.NamedScope, saved scopesDraft) scopesDraft {
	if !d.scoped {
		d.global = next
	} else if slices.Equal(next, saved.values(true)) {
		d.project = saved.project
	} else {
		d.project = next
	}
	return d
}

func (d scopesDraft) write(s *fileColorSettings, saved scopesDraft, root string) {
	if root != "" && d.projectChanged(saved) {
		next := mergeProjectScopes(saved.values(true), validScopes(d.project), validScopes(s.scopes(root)))
		s.ProjectScopes = maps.Clone(s.ProjectScopes)
		if s.ProjectScopes == nil {
			s.ProjectScopes = make(map[string][]workspace.NamedScope)
		}
		s.ProjectScopes[root] = next
	}
	if !slices.Equal(d.global, saved.global) {
		s.GlobalScopes = validScopes(d.global)
	}
}

// File Color in the project window can change the list while Settings is
// open. Keep those entries unless the draft also changed their name or pattern.
func mergeProjectScopes(saved, edited, current []workspace.NamedScope) []workspace.NamedScope {
	if slices.Equal(saved, current) {
		return edited
	}
	byName := func(scopes []workspace.NamedScope) map[string][]workspace.NamedScope {
		names := make(map[string][]workspace.NamedScope, len(scopes))
		for _, s := range scopes {
			names[s.Name] = append(names[s.Name], s)
		}
		return names
	}
	before, after, latest := byName(saved), byName(edited), byName(current)
	next := make([]workspace.NamedScope, 0, len(edited))
	for _, scope := range edited {
		name := scope.Name
		if !slices.Equal(before[name], after[name]) || slices.Equal(before[name], latest[name]) {
			next = append(next, scope)
		} else if values, ok := latest[name]; ok {
			next = append(next, values...)
			delete(latest, name)
		}
	}
	for _, scope := range current {
		if len(before[scope.Name]) == 0 && len(after[scope.Name]) == 0 {
			next = append(next, scope)
		}
	}
	return next
}
