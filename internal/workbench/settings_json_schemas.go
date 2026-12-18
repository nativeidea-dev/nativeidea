package workbench

import (
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/lsp"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	schemasAndDTDsSettingsPage     = "languages.schemas"
	jsonSchemaMappingsSettingsPage = "languages.schemas.json"
)

var jsonSchemaVersions = []string{
	"draft-07",
	"draft-2019-09",
	"draft-2020-12",
	"draft-04",
}

type jsonSchemaMapping struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	SchemaPath    string   `json:"schemaPath"`
	SchemaVersion string   `json:"schemaVersion,omitempty"`
	Patterns      []string `json:"patterns,omitempty"`
}

type jsonSchemaMappingsStore struct {
	Global   []jsonSchemaMapping            `json:"global,omitempty"`
	Projects map[string][]jsonSchemaMapping `json:"projects,omitempty"`
}

type jsonSchemaMappingsDraft struct {
	Global       []jsonSchemaMapping
	Project      []jsonSchemaMapping
	ProjectScope bool
}

func cloneJSONSchemaMappings(items []jsonSchemaMapping) []jsonSchemaMapping {
	if len(items) == 0 {
		return nil
	}
	out := make([]jsonSchemaMapping, len(items))
	for i, item := range items {
		item.Patterns = slices.Clone(item.Patterns)
		out[i] = item
	}
	return out
}

func normalizeJSONSchemaMapping(m jsonSchemaMapping, fallbackIndex int) jsonSchemaMapping {
	m.ID = strings.TrimSpace(m.ID)
	m.Name = strings.TrimSpace(m.Name)
	m.SchemaPath = strings.TrimSpace(m.SchemaPath)
	m.SchemaVersion = strings.TrimSpace(m.SchemaVersion)
	if !slices.Contains(jsonSchemaVersions, m.SchemaVersion) {
		m.SchemaVersion = "draft-07"
	}
	if m.ID == "" {
		m.ID = fmt.Sprintf("schema-%d", fallbackIndex+1)
	}
	if m.Name == "" {
		if m.SchemaPath != "" {
			m.Name = filepath.Base(m.SchemaPath)
		} else {
			m.Name = fmt.Sprintf("Schema %d", fallbackIndex+1)
		}
	}
	var patterns []string
	for _, raw := range m.Patterns {
		p := strings.TrimSpace(raw)
		if p != "" && !slices.Contains(patterns, p) {
			patterns = append(patterns, p)
		}
	}
	m.Patterns = patterns
	return m
}

func normalizeJSONSchemaMappings(items []jsonSchemaMapping) []jsonSchemaMapping {
	if len(items) == 0 {
		return nil
	}
	out := make([]jsonSchemaMapping, 0, len(items))
	for i, item := range items {
		out = append(out, normalizeJSONSchemaMapping(item, i))
	}
	return out
}

func cloneJSONSchemaMappingsStore(s jsonSchemaMappingsStore) jsonSchemaMappingsStore {
	out := jsonSchemaMappingsStore{Global: cloneJSONSchemaMappings(s.Global)}
	if len(s.Projects) > 0 {
		out.Projects = make(map[string][]jsonSchemaMapping, len(s.Projects))
		for k, v := range s.Projects {
			out.Projects[k] = cloneJSONSchemaMappings(v)
		}
	}
	return out
}

func cloneJSONSchemaMappingsDraft(d jsonSchemaMappingsDraft) jsonSchemaMappingsDraft {
	return jsonSchemaMappingsDraft{
		Global:       cloneJSONSchemaMappings(d.Global),
		Project:      cloneJSONSchemaMappings(d.Project),
		ProjectScope: d.ProjectScope,
	}
}

func equalJSONSchemaMappingsDraft(a, b jsonSchemaMappingsDraft) bool {
	return reflect.DeepEqual(normalizeJSONSchemaMappings(a.Global), normalizeJSONSchemaMappings(b.Global)) &&
		reflect.DeepEqual(normalizeJSONSchemaMappings(a.Project), normalizeJSONSchemaMappings(b.Project))
}

func (d jsonSchemaMappingsDraft) active() []jsonSchemaMapping {
	if d.ProjectScope {
		return d.Project
	}
	return d.Global
}

func (d *jsonSchemaMappingsDraft) setActive(items []jsonSchemaMapping) {
	if d.ProjectScope {
		d.Project = cloneJSONSchemaMappings(items)
	} else {
		d.Global = cloneJSONSchemaMappings(items)
	}
}

func (w *workbench) jsonSchemaMappingsDraftFor(root string) jsonSchemaMappingsDraft {
	store := cloneJSONSchemaMappingsStore(w.jsonSchemaMappings.Get())
	d := jsonSchemaMappingsDraft{
		Global:       normalizeJSONSchemaMappings(store.Global),
		ProjectScope: root != "",
	}
	if root != "" {
		d.Project = normalizeJSONSchemaMappings(store.Projects[root])
	}
	return d
}

func (w *workbench) effectiveJSONSchemaMappings(root string) []jsonSchemaMapping {
	store := w.jsonSchemaMappings.Get()
	var merged []jsonSchemaMapping
	merged = append(merged, normalizeJSONSchemaMappings(store.Global)...)
	if root != "" {
		merged = append(merged, normalizeJSONSchemaMappings(store.Projects[root])...)
	}
	return merged
}

func (w *workbench) applyJSONSchemaMappings(d *settingsDialog) error {
	draft := d.jsonSchemas.Get()
	next := cloneJSONSchemaMappingsStore(w.jsonSchemaMappings.Get())
	next.Global = normalizeJSONSchemaMappings(draft.Global)
	if d.projectRoot != "" {
		if next.Projects == nil {
			next.Projects = make(map[string][]jsonSchemaMapping)
		}
		proj := normalizeJSONSchemaMappings(draft.Project)
		if len(proj) == 0 {
			delete(next.Projects, d.projectRoot)
		} else {
			next.Projects[d.projectRoot] = proj
		}
	}
	if len(next.Projects) == 0 {
		next.Projects = nil
	}
	if err := w.jsonSchemaMappings.Set(next); err != nil {
		return err
	}
	d.savedJSONSchemas = cloneJSONSchemaMappingsDraft(draft)
	if tree := w.project.Get(); tree != nil && tree.lsp != nil {
		tree.lsp.revision.Update(func(n uint64) uint64 { return n + 1 })
	}
	return nil
}

// resolveJSONSchemaURL converts a local schema path (relative to root or absolute)
// into a file:// URI, or preserves http(s):// / file:// URLs unchanged.
func resolveJSONSchemaURL(root, schemaPath string) string {
	s := strings.TrimSpace(schemaPath)
	if s == "" {
		return ""
	}
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "file://") {
		return s
	}
	if !filepath.IsAbs(s) && root != "" {
		s = filepath.Join(root, filepath.FromSlash(s))
	}
	return lsp.FileURI(s)
}

// matchJSONSchemaGlob matches a relative project path against a glob pattern
// supporting *, ?, and ** directory wildcards.
func matchJSONSchemaGlob(pattern, relPath string) bool {
	pattern = strings.TrimSpace(filepath.ToSlash(pattern))
	relPath = strings.TrimPrefix(filepath.ToSlash(filepath.Clean(relPath)), "./")
	if pattern == "" || relPath == "" {
		return false
	}
	if strings.HasPrefix(pattern, "**/") {
		sub := strings.TrimPrefix(pattern, "**/")
		if matchJSONSchemaGlob(sub, relPath) {
			return true
		}
		parts := strings.Split(relPath, "/")
		for i := 1; i < len(parts); i++ {
			if matchJSONSchemaGlob(sub, strings.Join(parts[i:], "/")) {
				return true
			}
		}
		return false
	}
	if !strings.Contains(pattern, "/") {
		ok, _ := filepath.Match(pattern, filepath.Base(relPath))
		return ok
	}
	if strings.Contains(pattern, "**") {
		prefix, suffix, _ := strings.Cut(pattern, "**")
		prefix = strings.TrimSuffix(prefix, "/")
		suffix = strings.TrimPrefix(suffix, "/")
		if prefix != "" && !strings.HasPrefix(relPath, prefix+"/") && relPath != prefix {
			return false
		}
		rest := relPath
		if prefix != "" {
			rest = strings.TrimPrefix(relPath, prefix+"/")
		}
		if suffix == "" {
			return true
		}
		return matchJSONSchemaGlob("**/"+suffix, rest)
	}
	ok, _ := filepath.Match(pattern, relPath)
	return ok
}

// matchJSONSchemaMappingsForFile returns all configured mappings matching relPath.
func (w *workbench) matchJSONSchemaMappingsForFile(root, relPath string) []jsonSchemaMapping {
	mappings := w.effectiveJSONSchemaMappings(root)
	var matched []jsonSchemaMapping
	for _, m := range mappings {
		if m.SchemaPath == "" {
			continue
		}
		for _, pat := range m.Patterns {
			if matchJSONSchemaGlob(pat, relPath) {
				matched = append(matched, m)
				break
			}
		}
	}
	return matched
}

// jsonLSPSchemaSettings builds the `json.schemas` payload for vscode-json-language-server,
// combining user/project schema mappings with built-in .NET launchSettings.json and global.json schemas.
func (w *workbench) jsonLSPSchemaSettings(root string) []map[string]any {
	mappings := w.effectiveJSONSchemaMappings(root)
	var schemas []map[string]any
	for _, m := range mappings {
		u := resolveJSONSchemaURL(root, m.SchemaPath)
		if u == "" || len(m.Patterns) == 0 {
			continue
		}
		schemas = append(schemas, map[string]any{
			"fileMatch": slices.Clone(m.Patterns),
			"url":       u,
		})
	}
	schemas = append(schemas, builtinDotnetJSONSchemas()...)
	return schemas
}

func builtinDotnetJSONSchemas() []map[string]any {
	return []map[string]any{
		{
			"fileMatch": []string{"**/Properties/launchSettings.json", "launchSettings.json"},
			"url":       "https://json.schemastore.org/launchsettings.json",
			"schema": map[string]any{
				"$schema": "http://json-schema.org/draft-07/schema#",
				"title":   ".NET launchSettings.json",
				"type":    "object",
				"properties": map[string]any{
					"iisSettings": map[string]any{"type": "object"},
					"profiles": map[string]any{
						"type": "object",
						"additionalProperties": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"commandName":          map[string]any{"type": "string", "enum": []string{"Project", "IISExpress", "Executable", "Docker"}},
								"commandLineArgs":      map[string]any{"type": "string"},
								"launchBrowser":        map[string]any{"type": "boolean"},
								"launchUrl":            map[string]any{"type": "string"},
								"applicationUrl":       map[string]any{"type": "string"},
								"dotnetRunMessages":    map[string]any{"type": "boolean"},
								"environmentVariables": map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}},
							},
						},
					},
				},
			},
		},
		{
			"fileMatch": []string{"global.json"},
			"url":       "https://json.schemastore.org/global.json",
			"schema": map[string]any{
				"$schema": "http://json-schema.org/draft-07/schema#",
				"title":   ".NET global.json",
				"type":    "object",
				"properties": map[string]any{
					"sdk": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"version":          map[string]any{"type": "string"},
							"rollForward":      map[string]any{"type": "string", "enum": []string{"patch", "feature", "minor", "major", "latestPatch", "latestFeature", "latestMinor", "latestMajor", "disable"}},
							"allowPrerelease":  map[string]any{"type": "boolean"},
						},
					},
					"msbuild-sdks": map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}},
				},
			},
		},
	}
}

// yamlLSPSchemaSettings builds the `yaml.schemas` payload for yaml-language-server.
func (w *workbench) yamlLSPSchemaSettings(root string) map[string][]string {
	mappings := w.effectiveJSONSchemaMappings(root)
	if len(mappings) == 0 {
		return nil
	}
	out := make(map[string][]string)
	for _, m := range mappings {
		u := resolveJSONSchemaURL(root, m.SchemaPath)
		if u == "" || len(m.Patterns) == 0 {
			continue
		}
		out[u] = append(out[u], m.Patterns...)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func parseCommaPatterns(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		p := strings.TrimSpace(part)
		if p != "" && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out
}

func (w *workbench) jsonSchemaMappingsSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	selectedIdx := core.NewSignal(cx, 0)
	patternsText := core.NewSignal(cx, "")
	lastSelectionKey := ""

	activeItems := func() []jsonSchemaMapping {
		return d.jsonSchemas.Get().active()
	}
	syncPatternsText := func() {
		items := activeItems()
		idx := selectedIdx.Get()
		if idx >= 0 && idx < len(items) {
			patternsText.Set(strings.Join(items[idx].Patterns, ", "))
		} else {
			patternsText.Set("")
		}
	}
	cx.Effect(func() {
		draft := d.jsonSchemas.Get()
		idx := selectedIdx.Get()
		items := draft.active()
		id := ""
		if idx >= 0 && idx < len(items) {
			id = items[idx].ID
		}
		key := fmt.Sprintf("%t:%d:%s", draft.ProjectScope, idx, id)
		if key != lastSelectionKey {
			lastSelectionKey = key
			syncPatternsText()
		}
	})
	updateActive := func(fn func([]jsonSchemaMapping) []jsonSchemaMapping) {
		d.jsonSchemas.Update(func(cur jsonSchemaMappingsDraft) jsonSchemaMappingsDraft {
			cur = cloneJSONSchemaMappingsDraft(cur)
			cur.setActive(fn(cur.active()))
			return cur
		})
	}
	updateSelected := func(fn func(*jsonSchemaMapping)) {
		idx := selectedIdx.Get()
		updateActive(func(items []jsonSchemaMapping) []jsonSchemaMapping {
			if idx < 0 || idx >= len(items) {
				return items
			}
			fn(&items[idx])
			return items
		})
	}

	var scope core.Node
	if d.projectRoot != "" {
		scope = settingsScopeButtons(cx, "settings.jsonSchemas",
			func() bool { return d.jsonSchemas.Get().ProjectScope },
			func(project bool) {
				d.jsonSchemas.Update(func(cur jsonSchemaMappingsDraft) jsonSchemaMappingsDraft {
					cur.ProjectScope = project
					return cur
				})
				selectedIdx.Set(0)
			})
	}

	addBtn := ui.Button{
		TestID:   "settings.jsonSchemas.add",
		TextFunc: tr.SettingsJSONSchemaAdd,
		Variant:  ui.ButtonOutline,
		OnPress: func() {
			var nextIdx int
			updateActive(func(items []jsonSchemaMapping) []jsonSchemaMapping {
				nextIdx = len(items)
				items = append(items, jsonSchemaMapping{
					ID:            fmt.Sprintf("schema-%d", nextIdx+1),
					Name:          fmt.Sprintf("Schema %d", nextIdx+1),
					SchemaVersion: "draft-07",
					Patterns:      []string{"*.config.json"},
				})
				return items
			})
			selectedIdx.Set(nextIdx)
		},
	}
	removeBtn := ui.Button{
		TestID:   "settings.jsonSchemas.remove",
		TextFunc: tr.SettingsJSONSchemaRemove,
		Variant:  ui.ButtonOutline,
		Disabled: func() bool { return len(activeItems()) == 0 },
		OnPress: func() {
			idx := selectedIdx.Get()
			updateActive(func(items []jsonSchemaMapping) []jsonSchemaMapping {
				if idx < 0 || idx >= len(items) {
					return items
				}
				return slices.Delete(items, idx, idx+1)
			})
			if items := activeItems(); idx >= len(items) && len(items) > 0 {
				selectedIdx.Set(len(items) - 1)
			} else if len(items) == 0 {
				selectedIdx.Set(0)
			}
		},
	}

	listPane := core.View{
		TestID: "settings.jsonSchemas.list",
		Style:  core.Style{Width: core.Pt(200), MinHeight: core.Pt(220), BorderWidth: 1, CornerRadius: 4, Padding: core.All(4), Gap: 2},
		StyleFunc: func() core.Style {
			return core.Style{Background: role(cx, "field")(), BorderColor: role(cx, "fieldBorder")()}
		},
		Children: []core.Node{
			core.Show{
				When: func() bool { return len(activeItems()) == 0 },
				Then: func(cx *core.Scope) core.Node {
					return core.Text{TestID: "settings.jsonSchemas.empty", ContentFunc: tr.SettingsJSONSchemaEmpty,
						Style: core.Style{Padding: core.All(8), FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))}
				},
				Else: func(cx *core.Scope) core.Node {
					return core.Each(func() []int {
						n := len(activeItems())
						ids := make([]int, n)
						for i := range n {
							ids[i] = i
						}
						return ids
					}, func(i int) int { return i }, func(cx *core.Scope, idx func() int, _ func() int) core.Node {
						return base.Button{
							TestID: fmt.Sprintf("settings.jsonSchemas.item.%d", idx()),
							LabelFunc: func() string {
								items := activeItems()
								if i := idx(); i < len(items) {
									return items[i].Name
								}
								return ""
							},
							OnPress: func(core.PressEvent) { selectedIdx.Set(idx()) },
							Style:   row.Merge(core.Style{Width: core.Pct(100), Height: core.Pt(26), Padding: core.Symmetric(0, 8), CornerRadius: 4}),
							StyleFunc: func() core.Style {
								if selectedIdx.Get() == idx() {
									return core.Style{Background: role(cx, "selection")(), Color: role(cx, "strong")()}
								}
								return hoverStyle(cx)
							},
							Children: []core.Node{
								core.Text{MaxLines: 1, ContentFunc: func() string {
									items := activeItems()
									if i := idx(); i < len(items) {
										return items[i].Name
									}
									return ""
								}},
							},
						}
					})
				},
			},
		},
	}

	versionOptions := []func() string{
		func() string { return "JSON Schema version 7 (draft-07)" },
		func() string { return "JSON Schema 2019-09" },
		func() string { return "JSON Schema 2020-12" },
		func() string { return "JSON Schema version 4 (draft-04)" },
	}

	detailPane := core.Show{
		When: func() bool {
			items := activeItems()
			idx := selectedIdx.Get()
			return idx >= 0 && idx < len(items)
		},
		Then: func(cx *core.Scope) core.Node {
			cur := func() jsonSchemaMapping {
				items := activeItems()
				if i := selectedIdx.Get(); i >= 0 && i < len(items) {
					return items[i]
				}
				return jsonSchemaMapping{}
			}
			inputStyle := core.Style{FlexGrow: 1, Height: core.Pt(28), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4}
			inputStyleFn := func() core.Style {
				p := cx.Palette()
				return core.Style{Background: p.Colors["field"], BorderColor: p.Colors["fieldBorder"], Color: p.Colors["strong"]}
			}
			return core.View{
				TestID: "settings.jsonSchemas.detail",
				Style:  core.Style{FlexGrow: 1, MinWidth: core.Pt(260), Gap: 10},
				Children: []core.Node{
					labeledField(140, tr.SettingsJSONSchemaName, core.Input{
						TestID: "settings.jsonSchemas.name", Value: func() string { return cur().Name },
						OnChange:  func(v string) { updateSelected(func(m *jsonSchemaMapping) { m.Name = v }) },
						Style:     inputStyle,
						StyleFunc: inputStyleFn,
					}),
					labeledField(140, tr.SettingsJSONSchemaFileOrURL, core.Input{
						TestID: "settings.jsonSchemas.schemaPath", Value: func() string { return cur().SchemaPath },
						OnChange:  func(v string) { updateSelected(func(m *jsonSchemaMapping) { m.SchemaPath = v }) },
						Style:     inputStyle,
						StyleFunc: inputStyleFn,
					}),
					labeledField(140, tr.SettingsJSONSchemaVersion, w.welcomeSelect(cx, welcomePicker{
						id: "settings.jsonSchemas.version", label: tr.SettingsJSONSchemaVersion, minWidth: 220,
						options: versionOptions,
						selected: func() int {
							if idx := slices.Index(jsonSchemaVersions, cur().SchemaVersion); idx >= 0 {
								return idx
							}
							return 0
						},
						choose: func(idx int) {
							if idx >= 0 && idx < len(jsonSchemaVersions) {
								updateSelected(func(m *jsonSchemaMapping) { m.SchemaVersion = jsonSchemaVersions[idx] })
							}
						},
					})),
					labeledField(140, tr.SettingsJSONSchemaPatterns, core.Input{
						TestID: "settings.jsonSchemas.patterns",
						Value:  patternsText.Get,
						OnChange: func(v string) {
							patternsText.Set(v)
							updateSelected(func(m *jsonSchemaMapping) { m.Patterns = parseCommaPatterns(v) })
						},
						Style:     inputStyle,
						StyleFunc: inputStyleFn,
					}),
				},
			}
		},
	}

	toolbar := core.View{Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{addBtn, removeBtn}}
	body := core.View{Style: row.Merge(core.Style{Width: core.Pct(100), Gap: 14, AlignItems: core.AlignStart, Wrap: core.Wrap}), Children: []core.Node{
		listPane, detailPane,
	}}
	content := core.View{Style: core.Style{Width: core.Pct(100), Gap: 10}, Children: []core.Node{
		core.Text{ContentFunc: tr.SettingsJSONSchemaMappingsHint, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
		toolbar,
		body,
	}}
	return settingsPageWithHeader("settings.jsonSchemas",
		settingsBreadcrumbWithActions(cx, scope, tr.LanguagesFrameworks, tr.SettingsJSONSchemaMappings),
		content)
}

func mergeJSONSchemaConfigMap(dst, src map[string]any) map[string]any {
	if dst == nil {
		dst = make(map[string]any, len(src))
	}
	maps.Copy(dst, src)
	return dst
}
