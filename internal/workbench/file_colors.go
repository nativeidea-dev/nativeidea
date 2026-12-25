package workbench

import (
	"bytes"
	"encoding/json"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

// Rules and named scopes share one storage
// entry so a failed write cannot leave a rule referring to a missing scope.
type fileColorSettings struct {
	Global        workspace.FileColorPreferences
	Projects      map[string]editorGeneralOverrides
	GlobalScopes  []workspace.NamedScope
	ProjectScopes map[string][]workspace.NamedScope
}

func (s fileColorSettings) prefs(root string) workspace.FileColorPreferences {
	return applyFileColorOverrides(s.Projects[root], s.Global)
}

func applyFileColorOverrides(overrides editorGeneralOverrides, prefs workspace.FileColorPreferences) workspace.FileColorPreferences {
	// JSON decoding reuses a destination slice's backing array. Project rules
	// must own that array so reading a draft cannot mutate global or saved rules.
	prefs.Colors = slices.Clone(prefs.Colors)
	return applyEditorOverrides(overrides, prefs)
}

func (s fileColorSettings) scopes(root string) []workspace.NamedScope {
	if scopes, ok := s.ProjectScopes[root]; ok {
		return scopes
	}
	return s.GlobalScopes
}

func (s fileColorSettings) draft(root string) fileColorsDraft {
	return fileColorsDraft{global: s.Global, inherited: s.Global, project: s.Projects[root], scoped: root != ""}
}

type fileColorsDraft struct {
	global    workspace.FileColorPreferences
	inherited workspace.FileColorPreferences // The global layer when Settings opened or last applied.
	project   editorGeneralOverrides
	scoped    bool
}

func (d fileColorsDraft) prefs() workspace.FileColorPreferences {
	if d.scoped {
		return applyFileColorOverrides(d.project, d.inherited)
	}
	return d.global
}

func sameFileColors(a, b workspace.FileColorPreferences) bool {
	return a.Enabled == b.Enabled && a.EditorTabs == b.EditorTabs && a.ProjectView == b.ProjectView && slices.Equal(a.Colors, b.Colors)
}

func (d fileColorsDraft) dirty(saved fileColorsDraft) bool {
	return !sameFileColors(d.global, saved.global) || !d.project.equal(saved.project)
}

func setFileColorPreference[T any](draft *core.Signal[fileColorsDraft], saved fileColorsDraft, key string, value T, field func(*workspace.FileColorPreferences) *T, equal func(T, T) bool) {
	draft.Update(func(d fileColorsDraft) fileColorsDraft {
		if !d.scoped {
			*field(&d.global) = value
			return d
		}
		next := maps.Clone(d.project)
		if next == nil {
			next = make(editorGeneralOverrides)
		}
		baseline := applyFileColorOverrides(saved.project, saved.inherited)
		if equal(*field(&baseline), value) {
			if original, ok := saved.project[key]; ok {
				next[key] = original
			} else {
				delete(next, key)
			}
		} else {
			next[key], _ = json.Marshal(value)
		}
		d.project = next
		if sameFileColors(d.prefs(), baseline) {
			d.project = saved.project
		}
		return d
	})
}

func fileColorOverrides(prefs workspace.FileColorPreferences) editorGeneralOverrides {
	data, _ := json.Marshal(prefs)
	var overrides editorGeneralOverrides
	_ = json.Unmarshal(data, &overrides)
	return overrides
}

func (w *workbench) applyFileColorsAndScopes(d *settingsDialog) error {
	next := d.fileColors.Get()
	saved := d.savedFileColors
	scopes := d.scopes.Get()
	if !next.dirty(saved) && !scopes.dirty(d.savedScopes) {
		return nil
	}
	if err := w.fileColors.Update(func(s fileColorSettings) fileColorSettings {
		// Settings and the project menu can be used in separate windows. Merge
		// only fields edited in this draft into the latest persisted settings.
		if next.global.Enabled != saved.global.Enabled {
			s.Global.Enabled = next.global.Enabled
		}
		if next.global.EditorTabs != saved.global.EditorTabs {
			s.Global.EditorTabs = next.global.EditorTabs
		}
		if next.global.ProjectView != saved.global.ProjectView {
			s.Global.ProjectView = next.global.ProjectView
		}
		if !slices.Equal(next.global.Colors, saved.global.Colors) {
			s.Global.Colors = next.global.Colors
		}
		if d.projectRoot != "" && !next.project.equal(saved.project) {
			overrides := make(editorGeneralOverrides)
			maps.Copy(overrides, s.Projects[d.projectRoot])
			for _, key := range []string{"Enabled", "EditorTabs", "ProjectView", "Colors"} {
				if bytes.Equal(next.project[key], saved.project[key]) {
					continue
				}
				if value, ok := next.project[key]; ok {
					overrides[key] = value
				} else {
					delete(overrides, key)
				}
			}
			s.Projects = maps.Clone(s.Projects)
			if s.Projects == nil {
				s.Projects = make(map[string]editorGeneralOverrides)
			}
			if len(overrides) == 0 {
				delete(s.Projects, d.projectRoot)
			} else {
				s.Projects[d.projectRoot] = overrides
			}
		}
		scopes.write(&s, d.savedScopes, d.projectRoot)
		return s
	}); err != nil {
		return err
	}
	settings := w.fileColors.Get()
	current := settings.draft(d.projectRoot)
	current.scoped = next.scoped
	d.savedFileColors = current
	d.fileColors.Set(current)
	currentScopes := settings.scopesDraft(d.projectRoot)
	currentScopes.scoped = scopes.scoped
	d.savedScopes = currentScopes
	d.scopes.Set(currentScopes)
	return nil
}

func fileColorValue(cx *core.Scope, value string) core.Color {
	if !workspace.ValidFileColor(value) {
		return core.Transparent
	}
	if strings.HasPrefix(value, "#") {
		color, _ := cssHexColor(value[1:])
		return color
	}
	return role(cx, "fileColor."+strings.ToLower(value))()
}

func fileColorLabel(tr locales.Messages, color string) string {
	switch strings.ToLower(color) {
	case "blue":
		return tr.WelcomeAccentBlue()
	case "green":
		return tr.ProjectColorGreen()
	case "orange":
		return tr.WelcomeAccentOrange()
	case "rose":
		return tr.ProjectColorRose()
	case "violet":
		return tr.ProjectColorViolet()
	case "yellow":
		return tr.ProjectColorYellow()
	case "gray":
		return tr.SettingsFileColorGray()
	}
	return color
}

func fileScopeLabel(tr locales.Messages, name string) string {
	switch name {
	case "Project Files":
		return tr.SearchProjectFiles()
	case "Production":
		return tr.SettingsScopeProduction()
	case "Tests":
		return tr.SettingsScopeTests()
	case "Non-Project Files":
		return tr.SettingsScopeNonProject()
	}
	return name
}

func (w *workbench) fileColor(cx *core.Scope, tree *projectTree, path string, directory, tabs bool) core.Color {
	s := w.fileColors.Get()
	var context workspace.ScopeContext
	if tree != nil {
		context = tree.scopeContext.Get()
		context.Scopes = s.scopes(tree.root.Path)
	}
	prefs := s.prefs(context.ProjectRoot)
	if tabs && !prefs.EditorTabs || !tabs && !prefs.ProjectView {
		return core.Transparent
	}
	return fileColorValue(cx, prefs.FileColor(path, context, directory))
}

func (w *workbench) fileColorMenu(tr locales.Messages, tree *projectTree, path string, directory bool) *desktop.MenuItem {
	relative := filepath.ToSlash(filepath.Clean(path))
	if filepath.IsAbs(path) || relative == "." || !filepath.IsLocal(path) || workspace.FileColorPathPattern(relative, directory) == "" {
		return nil
	}
	s := w.fileColors.Get()
	current := strings.ToLower(s.prefs(tree.root.Path).OwnFileColor(s.scopes(tree.root.Path), relative, directory))
	set := func(color string) {
		err := w.fileColors.Update(func(s fileColorSettings) fileColorSettings {
			prefs, scopes := s.prefs(tree.root.Path).WithOwnFileColor(s.scopes(tree.root.Path), relative, directory, color)
			overrides := fileColorOverrides(prefs)
			projects := make(map[string]editorGeneralOverrides, len(s.Projects)+1)
			maps.Copy(projects, s.Projects)
			s.Projects = projects
			projectScopes := make(map[string][]workspace.NamedScope, len(s.ProjectScopes)+1)
			maps.Copy(projectScopes, s.ProjectScopes)
			s.ProjectScopes = projectScopes
			s.Projects[tree.root.Path], s.ProjectScopes[tree.root.Path] = overrides, scopes
			return s
		})
		if err != nil {
			w.reportFolderError(tr.SettingsSaveFailed(w.reason(err)))
		}
	}
	items := make([]desktop.MenuItem, 0, 10)
	for _, color := range workspace.FileColorNames {
		items = append(items, desktop.MenuItem{Label: fileColorLabel(tr, color), Checkable: true, Checked: current == color,
			OnSelect: func() { set(color) }})
	}
	items = append(items, desktop.MenuItem{Separator: true})
	if current != "" {
		items = append(items, desktop.MenuItem{Label: tr.SettingsFileColorClear(), OnSelect: func() { set("") }})
	}
	items = append(items, desktop.MenuItem{Label: tr.SettingsFileColorsEdit(), OnSelect: func() { w.showSettingsPage(fileColorsSettingsPage) }})
	return &desktop.MenuItem{Label: tr.SettingsFileColor(), Items: items}
}

func (t *projectTree) refreshScopeContext() {
	t.scopeRequest++
	request := t.scopeRequest
	go func() {
		context, err := t.root.ScopeContext(t.ctx)
		t.w.cx.Post(func() {
			if err != nil || t.w.project.Get() != t || t.scopeRequest != request {
				return
			}
			context.OwnFolders = []string{t.scratchDir}
			t.scopeContext.Set(context)
		})
	}()
}
