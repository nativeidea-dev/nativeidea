package workbench

import (
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const vcsMappingsSettingsPage = "vcs.mappings"

type vcsDirectoryMappings struct {
	Added    []string
	Excluded []string
}

func normalizeVCSMappings(m vcsDirectoryMappings) vcsDirectoryMappings {
	clean := func(items []string) []string {
		out := make([]string, 0, len(items))
		for _, item := range items {
			item = strings.TrimSpace(item)
			if item != "" && !slices.Contains(out, item) {
				out = append(out, item)
			}
		}
		slices.Sort(out)
		return out
	}
	return vcsDirectoryMappings{Added: clean(m.Added), Excluded: clean(m.Excluded)}
}

func equalVCSMappings(a, b vcsDirectoryMappings) bool {
	return slices.Equal(a.Added, b.Added) && slices.Equal(a.Excluded, b.Excluded)
}

func cloneVCSMappings(m vcsDirectoryMappings) vcsDirectoryMappings {
	return vcsDirectoryMappings{Added: slices.Clone(m.Added), Excluded: slices.Clone(m.Excluded)}
}

type vcsMappingsPreferences struct {
	Projects map[string]vcsDirectoryMappings
}

func vcsMappingKey(root, path string) string {
	cleanRoot := filepath.Clean(root)
	cleanPath := filepath.Clean(path)
	if cleanPath == cleanRoot {
		return "."
	}
	if rel, err := filepath.Rel(cleanRoot, cleanPath); err == nil && !strings.HasPrefix(rel, "..") {
		return filepath.ToSlash(rel)
	}
	return filepath.ToSlash(cleanPath)
}

func vcsMappingsSettingsSearchTerms(tr, en locales.Messages) []string {
	return []string{
		tr.SettingsVcsMappings(), en.SettingsVcsMappings(),
		tr.SettingsVcsMappingsDirectory(), en.SettingsVcsMappingsDirectory(),
		tr.SettingsVcsMappingsUnregistered(), en.SettingsVcsMappingsUnregistered(),
		"directory mappings", "vcs root", "repository", "git",
	}
}

func (w *workbench) applyVCSMappings(d *settingsDialog) error {
	if d.projectRoot == "" {
		return nil
	}
	next := normalizeVCSMappings(d.vcsMappings.Get())
	if equalVCSMappings(next, d.savedVCSMappings) {
		return nil
	}
	err := w.vcsMappingsPreferences.Update(func(p vcsMappingsPreferences) vcsMappingsPreferences {
		projects := make(map[string]vcsDirectoryMappings, len(p.Projects)+1)
		maps.Copy(projects, p.Projects)
		if len(next.Added) == 0 && len(next.Excluded) == 0 {
			delete(projects, d.projectRoot)
		} else {
			projects[d.projectRoot] = next
		}
		p.Projects = projects
		return p
	})
	if err == nil {
		d.savedVCSMappings = cloneVCSMappings(next)
		d.vcsMappings.Set(cloneVCSMappings(next))
	}
	return err
}

func (w *workbench) vcsMappingsSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	const prefix = "settings.vcsMappings"
	selected := core.NewSignal(cx, "")
	root := d.projectRoot
	detectedRoots := func() []string {
		if root == "" {
			return nil
		}
		tree := w.project.Get()
		if tree != nil && tree.root.Path == root && tree.git != nil {
			return []string{"."}
		}
		return nil
	}
	type mappingRow struct {
		key          string
		unregistered bool
		detected     bool
	}
	rowsFor := func() (active []mappingRow, unregistered []mappingRow) {
		if root == "" {
			return nil, nil
		}
		m := normalizeVCSMappings(d.vcsMappings.Get())
		detected := detectedRoots()
		keys := make([]string, 0, len(detected)+len(m.Added)+len(m.Excluded))
		addKey := func(k string) {
			if k != "" && !slices.Contains(keys, k) {
				keys = append(keys, k)
			}
		}
		for _, k := range detected {
			addKey(k)
		}
		for _, k := range m.Added {
			addKey(k)
		}
		for _, k := range m.Excluded {
			addKey(k)
		}
		slices.SortFunc(keys, func(a, b string) int {
			if a == "." {
				return -1
			}
			if b == "." {
				return 1
			}
			return strings.Compare(a, b)
		})
		for _, k := range keys {
			entry := mappingRow{
				key:          k,
				unregistered: slices.Contains(m.Excluded, k),
				detected:     slices.Contains(detected, k),
			}
			if entry.unregistered {
				unregistered = append(unregistered, entry)
			} else {
				active = append(active, entry)
			}
		}
		return active, unregistered
	}
	setVCS := func(key string, active bool) {
		d.vcsMappings.Update(func(m vcsDirectoryMappings) vcsDirectoryMappings {
			m = cloneVCSMappings(m)
			if active {
				m.Excluded = slices.DeleteFunc(m.Excluded, func(k string) bool { return k == key })
			} else if !slices.Contains(m.Excluded, key) {
				m.Excluded = append(m.Excluded, key)
			}
			return normalizeVCSMappings(m)
		})
	}
	addMapping := func() {
		if root == "" {
			return
		}
		if sel := selected.Get(); sel != "" && slices.Contains(d.vcsMappings.Get().Excluded, sel) {
			setVCS(sel, true)
			return
		}
		cx.PickDirectories(core.PickDirectoriesOptions{Title: tr.SettingsVcsMappingsChooseDir(), Start: root}, func(dirs []core.Directory, err error) {
			if err != nil || len(dirs) == 0 || dirs[0].Path == "" || w.settings != d {
				return
			}
			key := vcsMappingKey(root, dirs[0].Path)
			d.vcsMappings.Update(func(m vcsDirectoryMappings) vcsDirectoryMappings {
				m = cloneVCSMappings(m)
				if !slices.Contains(detectedRoots(), key) && !slices.Contains(m.Added, key) {
					m.Added = append(m.Added, key)
				}
				m.Excluded = slices.DeleteFunc(m.Excluded, func(k string) bool { return k == key })
				return normalizeVCSMappings(m)
			})
			selected.Set(key)
		})
	}
	removeMapping := func() {
		sel := selected.Get()
		if root == "" || sel == "" {
			return
		}
		d.vcsMappings.Update(func(m vcsDirectoryMappings) vcsDirectoryMappings {
			m = cloneVCSMappings(m)
			wasDetected := slices.Contains(detectedRoots(), sel)
			m.Added = slices.DeleteFunc(m.Added, func(k string) bool { return k == sel })
			if wasDetected && !slices.Contains(m.Excluded, sel) {
				m.Excluded = append(m.Excluded, sel)
			}
			return normalizeVCSMappings(m)
		})
	}
	canRemove := func() bool {
		sel := selected.Get()
		if root == "" || sel == "" {
			return false
		}
		return !slices.Contains(d.vcsMappings.Get().Excluded, sel)
	}
	renderRow := func(entry mappingRow) core.Node {
		label := entry.key
		if label == "." {
			label = tr.SettingsVcsMappingsProject()
		}
		isSelected := func() bool { return selected.Get() == entry.key }
		var vcsControl core.Node
		if entry.unregistered {
			vcsControl = core.Text{ContentFunc: tr.Git, StyleFunc: ui.Colored(role(cx, "textMuted"))}
		} else {
			vcsControl = w.welcomeSelect(cx, welcomePicker{
				id: prefix + ".vcs." + entry.key, label: tr.SettingsVcsMappingsVCS, minWidth: 110,
				options:  []func() string{tr.Git, tr.SettingsVcsMappingsNone},
				selected: func() int { return 0 },
				choose: func(idx int) {
					if idx == 1 {
						setVCS(entry.key, false)
					}
				},
			})
		}
		return core.View{
			TestID: prefix + ".row." + entry.key,
			Style:  row.Merge(core.Style{MinHeight: core.Pt(30), Padding: core.Symmetric(2, 8), Gap: 8, AlignSelf: core.AlignStretch}),
			StyleFunc: func() core.Style {
				p := cx.Palette()
				if isSelected() {
					return core.Style{Background: p.Selection}
				}
				return core.Style{Hover: &core.Style{Background: p.Colors["treeHover"]}}
			},
			OnPress: func(core.PressEvent) { selected.Set(entry.key) },
			Children: []core.Node{
				core.View{Style: row.Merge(core.Style{FlexGrow: 1, Gap: 6, MinWidth: core.Pt(0)}), Children: []core.Node{
					icons.View(icons.Folder, 15, role(cx, "textMuted")),
					core.Text{Content: label, MaxLines: 1, Style: core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}},
				}},
				core.View{Style: core.Style{Width: core.Pt(120), FlexShrink: core.NoShrink}, Children: []core.Node{vcsControl}},
			},
		}
	}
	return settingsPage(cx, prefix, []func() string{tr.VersionControlSettings, tr.SettingsVcsMappings},
		core.View{
			Style: core.Style{AlignSelf: core.AlignStretch, BorderWidth: 1, CornerRadius: 6, Overflow: core.Hidden},
			StyleFunc: func() core.Style {
				p := cx.Palette()
				return core.Style{BorderColor: p.Colors["fieldBorder"], Background: p.Colors["field"]}
			},
			Children: []core.Node{
				core.Show{When: func() bool { return root != "" }, Then: func(cx *core.Scope) core.Node {
					return core.View{
						Style: row.Merge(core.Style{Gap: 4, Padding: core.Symmetric(4, 6), Borders: core.Edges{Bottom: 1}}),
						StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} },
						Children: []core.Node{
							iconButton(cx, prefix+".add", tr.AddConfiguration, icons.Plus, 24, addMapping),
							ui.Button{TestID: prefix + ".remove", TextFunc: tr.RemoveConfiguration, Variant: ui.ButtonOutline,
								Style: core.Style{Height: core.Pt(24), Padding: core.Symmetric(0, 8), CornerRadius: 4},
								Disabled: func() bool { return !canRemove() }, OnPress: removeMapping},
						},
					}
				}},
				core.View{
					Style: row.Merge(core.Style{Padding: core.Symmetric(6, 8), Gap: 8, Borders: core.Edges{Bottom: 1}}),
					StyleFunc: func() core.Style {
						p := cx.Palette()
						return core.Style{Background: p.Surface, BorderColor: p.Colors["line"]}
					},
					Children: []core.Node{
						core.Text{ContentFunc: tr.SettingsVcsMappingsDirectory, Style: core.Style{FlexGrow: 1, FontWeight: ui.Medium}},
						core.Text{ContentFunc: tr.SettingsVcsMappingsVCS, Style: core.Style{Width: core.Pt(120), FontWeight: ui.Medium}},
					},
				},
				core.Dynamic(func(cx *core.Scope) core.Node {
					if root == "" {
						return core.View{Style: core.Style{Padding: core.All(12)}, Children: []core.Node{
							core.Text{ContentFunc: tr.SettingsVcsMappingsNoProject, StyleFunc: ui.Colored(role(cx, "textMuted"))},
						}}
					}
					active, unregistered := rowsFor()
					var children []core.Node
					for _, entry := range active {
						children = append(children, renderRow(entry))
					}
					if len(active) == 0 && len(unregistered) == 0 {
						children = append(children, core.View{Style: core.Style{Padding: core.All(12)}, Children: []core.Node{
							core.Text{ContentFunc: tr.SettingsVcsMappingsEmpty, StyleFunc: ui.Colored(role(cx, "textMuted"))},
						}})
					}
					if len(unregistered) > 0 {
						children = append(children, core.View{
							Style: core.Style{Padding: core.Symmetric(4, 8), Borders: core.Edges{Top: 1, Bottom: 1}},
							StyleFunc: func() core.Style {
								p := cx.Palette()
								return core.Style{Background: p.Surface, BorderColor: p.Colors["line"]}
							},
							Children: []core.Node{core.Text{ContentFunc: tr.SettingsVcsMappingsUnregistered, Style: core.Style{FontSize: labelSize, FontWeight: ui.Medium}, StyleFunc: ui.Colored(role(cx, "textMuted"))}},
						})
						for _, entry := range unregistered {
							children = append(children, renderRow(entry))
						}
					}
					return core.View{Style: core.Style{AlignSelf: core.AlignStretch}, Children: children}
				}),
			},
		},
	)
}
