package workbench

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) projectStructureDependenciesView(cx *core.Scope, st *projectStructureState) core.Node {
	tr := locales.For(cx)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		cfg := st.draft.Get().Config
		snap := st.snapshot.Get()

		var projectDepRows []core.Node
		if len(cfg.Dependencies) == 0 {
			projectDepRows = append(projectDepRows, core.Text{
				ContentFunc: tr.ProjectStructureNoProjectDeps,
				Style:       core.Style{Padding: core.All(10), FontSize: labelSize},
				StyleFunc:   ui.Colored(role(cx, "textMuted")),
			})
		} else {
			for _, depPath := range cfg.Dependencies {
				p := depPath
				projectDepRows = append(projectDepRows, core.View{
					Style: row.Merge(core.Style{Gap: 8, Padding: core.Symmetric(6, 10), AlignSelf: core.AlignStretch}),
					Children: []core.Node{
						icons.View(icons.Folder, 14, role(cx, "textMuted")),
						core.Text{Content: p, MaxLines: 1, Style: core.Style{FlexGrow: 1, MinWidth: core.Pt(0), FontFamily: "monospace", FontSize: labelSize, TextOverflow: core.EllipsizeMiddle}},
						ui.Button{
							TextFunc: tr.ProjectStructureRemove,
							Variant:  ui.ButtonGhost,
							Size:     ui.SizeSmall,
							OnPress: func() {
								st.updateConfig(func(c *workspace.ProjectStructureConfig) {
									c.Dependencies = slices.DeleteFunc(c.Dependencies, func(x string) bool { return x == p })
								})
							},
						},
					},
				})
			}
		}

		// Summary of resolved module dependencies.
		var resolvedRows []core.Node
		for i, dep := range snap.Libraries {
			if i >= 40 {
				break
			}
			resolvedRows = append(resolvedRows, core.View{
				Style: row.Merge(core.Style{Gap: 8, Padding: core.Symmetric(4, 10), AlignSelf: core.AlignStretch}),
				Children: []core.Node{
					core.Text{Content: dep.Group, MaxLines: 1, Style: core.Style{Width: core.Pt(86), FontSize: 11}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
					core.Text{Content: dep.Name, MaxLines: 1, Style: core.Style{FlexGrow: 1, MinWidth: core.Pt(0), FontFamily: "monospace", FontSize: labelSize, TextOverflow: core.EllipsizeTail}},
					core.Text{Content: dep.Version, MaxLines: 1, Style: core.Style{Width: core.Pt(104), FontFamily: "monospace", FontSize: labelSize, TextOverflow: core.EllipsizeTail}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
					core.Text{Content: psScopeLabel(tr, dep.Scope), MaxLines: 1, Style: core.Style{Width: core.Pt(64), FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
				},
			})
		}

		children := []core.Node{
			core.View{
				Style: row.Merge(core.Style{JustifyContent: core.JustifySpaceBetween, AlignSelf: core.AlignStretch}),
				Children: []core.Node{
					core.View{
						Style: core.Style{Direction: core.Column, AlignItems: core.AlignStart, Gap: 2, FlexGrow: 1, MinWidth: core.Pt(0)},
						Children: []core.Node{
							core.Text{ContentFunc: tr.ProjectStructureProjectDepsTitle, Style: core.Style{FontWeight: ui.Semibold, FontSize: bodySize}, StyleFunc: ui.Colored(role(cx, "strong"))},
							core.Text{ContentFunc: tr.ProjectStructureProjectDepsHint, Style: core.Style{FontSize: 11}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
						},
					},
					ui.Button{
						TestID:   "project-structure.deps.addProject",
						TextFunc: tr.ProjectStructureAddProjectDep,
						Variant:  ui.ButtonOutline,
						Size:     ui.SizeSmall,
						OnPress: func() {
							cx.PickDirectories(core.PickDirectoriesOptions{Title: tr.ProjectStructureAddProjectDep(), Start: filepath.Dir(st.root)}, func(dirs []core.Directory, err error) {
								if err != nil || len(dirs) == 0 {
									return
								}
								picked := dirs[0].Path
								if picked == st.root {
									return
								}
								st.updateConfig(func(c *workspace.ProjectStructureConfig) {
									if !slices.Contains(c.Dependencies, picked) {
										c.Dependencies = append(c.Dependencies, picked)
									}
								})
							})
						},
					},
				},
			},
			core.View{
				Style: core.Style{BorderWidth: 1, CornerRadius: 6, Direction: core.Column, AlignItems: core.AlignStretch},
				StyleFunc: func() core.Style {
					p := cx.Palette()
					return core.Style{Background: p.Surface, BorderColor: p.Colors["fieldBorder"]}
				},
				Children: projectDepRows,
			},
		}

		if len(resolvedRows) > 0 {
			children = append(children,
				core.Text{ContentFunc: tr.ProjectStructureResolvedLibraries, Style: core.Style{FontWeight: ui.Semibold, FontSize: bodySize, Margin: core.Edges{Top: 6}}, StyleFunc: ui.Colored(role(cx, "strong"))},
				core.View{
					Style: core.Style{BorderWidth: 1, CornerRadius: 6, Direction: core.Column, AlignItems: core.AlignStretch, Padding: core.Symmetric(4, 0)},
					StyleFunc: func() core.Style {
						p := cx.Palette()
						return core.Style{Background: p.Surface, BorderColor: p.Colors["fieldBorder"]}
					},
					Children: resolvedRows,
				},
			)
		}

		return core.View{
			TestID:   "project-structure.section.dependencies",
			Style:    core.Style{Direction: core.Column, AlignItems: core.AlignStretch, Gap: 12},
			Children: children,
		}
	})
}

func (w *workbench) projectStructureLibrariesView(cx *core.Scope, st *projectStructureState) core.Node {
	tr := locales.For(cx)

	addLibrary := func(directory bool) {
		addPath := func(picked string) {
			rel := picked
			if st.root != "" {
				if r, err := filepath.Rel(st.root, picked); err == nil && !strings.HasPrefix(r, "..") {
					rel = filepath.ToSlash(r)
				}
			}
			baseName := strings.TrimSuffix(filepath.Base(picked), filepath.Ext(picked))
			if baseName == "" {
				baseName = "Library"
			}
			st.updateConfig(func(c *workspace.ProjectStructureConfig) {
				c.Libraries = append(c.Libraries, workspace.ProjectLibraryConfig{
					Name:    baseName,
					Scope:   "compile",
					Classes: []string{rel},
				})
				st.selectedLibIdx.Set(len(c.Libraries) - 1)
			})
		}
		if directory {
			cx.PickDirectories(core.PickDirectoriesOptions{Title: tr.ProjectStructureAddLibraryDir(), Start: st.root}, func(dirs []core.Directory, err error) {
				if err == nil && len(dirs) > 0 {
					addPath(dirs[0].Path)
				}
			})
			return
		}
		cx.PickFiles(core.PickFilesOptions{Title: tr.ProjectStructureAddLibraryJar(), Start: st.root}, func(files []core.File, err error) {
			if err == nil && len(files) > 0 {
				addPath(files[0].Path)
			}
		})
	}

	searchInput := ui.Input{
		TestID:          "project-structure.libraries.search",
		LabelFunc:       tr.ProjectStructureLibrarySearch,
		PlaceholderFunc: tr.ProjectStructureLibrarySearch,
		Value:           st.libFilter.Get,
		OnChange:        st.libFilter.Set,
		Style:           core.Style{Width: core.Pt(200), Height: core.Pt(28)},
	}

	return core.View{
		TestID: "project-structure.section.libraries",
		Style:  core.Style{Direction: core.Column, AlignItems: core.AlignStretch, Gap: 12},
		Children: []core.Node{
			core.View{
				Style: row.Merge(core.Style{Gap: 6, Wrap: core.Wrap, AlignSelf: core.AlignStretch, JustifyContent: core.JustifySpaceBetween}),
				Children: []core.Node{
					core.View{
						Style: row.Merge(core.Style{Gap: 6}),
						Children: []core.Node{
							ui.Button{TestID: "project-structure.libraries.addJar", TextFunc: tr.ProjectStructureAddLibraryJar, Variant: ui.ButtonOutline, Size: ui.SizeSmall, OnPress: func() { addLibrary(false) }},
							ui.Button{TestID: "project-structure.libraries.addDir", TextFunc: tr.ProjectStructureAddLibraryDir, Variant: ui.ButtonOutline, Size: ui.SizeSmall, OnPress: func() { addLibrary(true) }},
							ui.Button{
								TestID:   "project-structure.libraries.copy",
								TextFunc: tr.ProjectStructureCopyLibrary,
								Variant:  ui.ButtonOutline,
								Size:     ui.SizeSmall,
								Disabled: func() bool { return len(st.draft.Get().Config.Libraries) == 0 },
								OnPress: func() {
									libs := st.draft.Get().Config.Libraries
									selIdx := st.selectedLibIdx.Get()
									if selIdx < 0 || selIdx >= len(libs) {
										selIdx = 0
									}
									if len(libs) == 0 {
										return
									}
									orig := libs[selIdx]
									orig.Name = orig.Name + " (copy)"
									st.updateConfig(func(c *workspace.ProjectStructureConfig) {
										c.Libraries = append(c.Libraries, orig)
										st.selectedLibIdx.Set(len(c.Libraries) - 1)
									})
								},
							},
							ui.Button{
								TestID:   "project-structure.libraries.remove",
								TextFunc: tr.ProjectStructureRemove,
								Variant:  ui.ButtonOutline,
								Size:     ui.SizeSmall,
								Disabled: func() bool { return len(st.draft.Get().Config.Libraries) == 0 },
								OnPress: func() {
									libs := st.draft.Get().Config.Libraries
									selIdx := st.selectedLibIdx.Get()
									if selIdx < 0 || selIdx >= len(libs) {
										selIdx = 0
									}
									if len(libs) == 0 {
										return
									}
									st.updateConfig(func(c *workspace.ProjectStructureConfig) {
										c.Libraries = slices.Delete(c.Libraries, selIdx, selIdx+1)
										if selIdx >= len(c.Libraries) {
											st.selectedLibIdx.Set(max(0, len(c.Libraries)-1))
										}
									})
								},
							},
						},
					},
					searchInput,
				},
			},
			core.Dynamic(func(cx *core.Scope) core.Node {
				cfg := st.draft.Get().Config
				snap := st.snapshot.Get()
				filter := strings.ToLower(strings.TrimSpace(st.libFilter.Get()))

				libs := cfg.Libraries
				selIdx := st.selectedLibIdx.Get()
				if selIdx < 0 || selIdx >= len(libs) {
					if len(libs) > 0 {
						selIdx = 0
					} else {
						selIdx = -1
					}
				}

		// Custom Project Libraries master-detail card.
		var customSection core.Node
		if len(libs) == 0 {
			customSection = core.View{
				Style: core.Style{Padding: core.All(12), BorderWidth: 1, CornerRadius: 6, AlignSelf: core.AlignStretch},
				StyleFunc: func() core.Style {
					p := cx.Palette()
					return core.Style{Background: p.Surface, BorderColor: p.Colors["fieldBorder"]}
				},
				Children: []core.Node{
					core.Text{ContentFunc: tr.ProjectStructureNoCustomLibraries, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
				},
			}
		} else {
			var libList []core.Node
			for i, l := range libs {
				i := i
				lib := l
				selected := i == selIdx
				libList = append(libList, base.Button{
					Label:   lib.Name,
					OnPress: func(core.PressEvent) { st.selectedLibIdx.Set(i) },
					Style:   row.Merge(core.Style{Gap: 6, Padding: core.Symmetric(6, 8), CornerRadius: 5, Width: core.Pct(100)}),
					StyleFunc: func() core.Style {
						p := cx.Palette()
						if selected {
							return core.Style{Background: p.Selection, Color: role(cx, "strong")()}
						}
						return core.Style{Color: role(cx, "secondary")(), Hover: &core.Style{Background: p.Colors["treeHover"]}}
					},
					Children: []core.Node{
						icons.View(icons.Library, 14, ui.Inherited),
						core.Text{Content: lib.Name, MaxLines: 1, Style: core.Style{FlexGrow: 1, MinWidth: core.Pt(0), FontSize: labelSize, TextOverflow: core.EllipsizeTail}},
					},
				})
			}

			cur := libs[selIdx]
			updateLib := func(fn func(*workspace.ProjectLibraryConfig)) {
				st.updateConfig(func(c *workspace.ProjectStructureConfig) {
					if selIdx >= 0 && selIdx < len(c.Libraries) {
						fn(&c.Libraries[selIdx])
					}
				})
			}
			scopeOpts := []ui.Option[string]{
				{Value: "compile", Label: tr.ProjectStructureScopeCompile()},
				{Value: "test", Label: tr.ProjectStructureScopeTest()},
				{Value: "runtime", Label: tr.ProjectStructureScopeRuntime()},
				{Value: "provided", Label: tr.ProjectStructureScopeProvided()},
			}
			pathsBox := func(title func() string, paths []string, onAdd func(string), onRemove func(string)) core.Node {
				var items []core.Node
				for _, p := range paths {
					p := p
					items = append(items, core.View{
						Style: row.Merge(core.Style{Gap: 6, AlignSelf: core.AlignStretch}),
						Children: []core.Node{
							core.Text{Content: p, MaxLines: 1, Style: core.Style{FlexGrow: 1, MinWidth: core.Pt(0), FontFamily: "monospace", FontSize: 11, TextOverflow: core.EllipsizeMiddle}},
							iconButton(cx, "", tr.ProjectStructureRemove, icons.Close, 18, func() { onRemove(p) }),
						},
					})
				}
				return core.View{
					Style: core.Style{Direction: core.Column, AlignItems: core.AlignStretch, Gap: 4},
					Children: append([]core.Node{
						core.View{
							Style: row.Merge(core.Style{JustifyContent: core.JustifySpaceBetween, AlignSelf: core.AlignStretch}),
							Children: []core.Node{
								core.Text{ContentFunc: title, Style: core.Style{FontSize: 11, FontWeight: ui.Semibold}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
								ui.Button{
									TextFunc: tr.ProjectStructureAddPath,
									Variant:  ui.ButtonGhost,
									Size:     ui.SizeSmall,
									OnPress: func() {
										cx.PickFiles(core.PickFilesOptions{Title: title(), Start: st.root}, func(files []core.File, err error) {
											if err == nil && len(files) > 0 {
												onAdd(files[0].Path)
											}
										})
									},
								},
							},
						},
					}, items...),
				}
			}

			detail := core.View{
				Style: core.Style{FlexGrow: 1, MinWidth: core.Pt(0), Direction: core.Column, AlignItems: core.AlignStretch, Gap: 8, Padding: core.All(10), BorderWidth: 1, CornerRadius: 6},
				StyleFunc: func() core.Style {
					p := cx.Palette()
					return core.Style{Background: p.Surface, BorderColor: p.Colors["fieldBorder"]}
				},
				Children: []core.Node{
					psFormRow(cx, tr.ProjectStructureLibraryName, nil, ui.Input{
						LabelFunc:     tr.ProjectStructureLibraryName,
						Value:         func() string { return cur.Name },
						OnChange:      func(v string) { updateLib(func(l *workspace.ProjectLibraryConfig) { l.Name = v }) },
						NoAutoCorrect: true,
						Style:         core.Style{Height: core.Pt(28), AlignSelf: core.AlignStretch},
					}),
					psFormRow(cx, tr.ProjectStructureLibraryScope, nil, ui.Select[string]{
						LabelFunc:   tr.ProjectStructureLibraryScope,
						Value:       func() string { return cur.Scope },
						OnChange:    func(v string) { updateLib(func(l *workspace.ProjectLibraryConfig) { l.Scope = v }) },
						OptionsFunc: func() []ui.Option[string] { return scopeOpts },
						Style:       core.Style{Width: core.Pt(180)},
					}),
					pathsBox(tr.ProjectStructureLibraryClasses, cur.Classes,
						func(p string) { updateLib(func(l *workspace.ProjectLibraryConfig) { l.Classes = append(l.Classes, p) }) },
						func(p string) {
							updateLib(func(l *workspace.ProjectLibraryConfig) {
								l.Classes = slices.DeleteFunc(l.Classes, func(x string) bool { return x == p })
							})
						}),
					pathsBox(tr.ProjectStructureLibrarySources, cur.Sources,
						func(p string) { updateLib(func(l *workspace.ProjectLibraryConfig) { l.Sources = append(l.Sources, p) }) },
						func(p string) {
							updateLib(func(l *workspace.ProjectLibraryConfig) {
								l.Sources = slices.DeleteFunc(l.Sources, func(x string) bool { return x == p })
							})
						}),
				},
			}

			customSection = core.View{
				Style: core.Style{Direction: core.Row, Gap: 10, AlignItems: core.AlignStart, AlignSelf: core.AlignStretch},
				Children: []core.Node{
					core.View{
						Style: core.Style{Width: core.Pt(180), FlexShrink: core.NoShrink, Direction: core.Column, AlignItems: core.AlignStretch, Padding: core.All(6), Gap: 2, BorderWidth: 1, CornerRadius: 6},
						StyleFunc: func() core.Style {
							p := cx.Palette()
							return core.Style{Background: p.Colors["raised"], BorderColor: p.Colors["fieldBorder"]}
						},
						Children: libList,
					},
					detail,
				},
			}
		}

		// Resolved build & SDK libraries list (filtered).
		var filtered []workspace.ModuleDependency
		for _, dep := range snap.Libraries {
			if filter == "" || strings.Contains(strings.ToLower(dep.Name+" "+dep.Version+" "+dep.Group+" "+dep.Location), filter) {
				filtered = append(filtered, dep)
			}
		}

		var resolvedNodes []core.Node
		if len(filtered) == 0 {
			resolvedNodes = append(resolvedNodes, core.Text{
				TestID:      "project-structure.libraries.empty",
				ContentFunc: tr.ProjectStructureNoLibraries,
				Style:       core.Style{Padding: core.All(12), FontSize: labelSize},
				StyleFunc:   ui.Colored(role(cx, "textMuted")),
			})
		} else {
			resolvedNodes = append(resolvedNodes, core.View{
				Style: row.Merge(core.Style{Gap: 8, Padding: core.Symmetric(6, 10), Borders: core.Edges{Bottom: 1}, AlignSelf: core.AlignStretch}),
				StyleFunc: func() core.Style {
					p := cx.Palette()
					return core.Style{Background: p.Colors["raised"], BorderColor: p.Colors["fieldBorder"]}
				},
				Children: []core.Node{
					core.Text{ContentFunc: tr.ProjectStructureDepName, Style: core.Style{FlexGrow: 1, FontWeight: ui.Semibold, FontSize: labelSize}},
					core.Text{ContentFunc: tr.ProjectStructureDepVersion, Style: core.Style{Width: core.Pt(110), FontWeight: ui.Semibold, FontSize: labelSize}},
					core.Text{ContentFunc: tr.ProjectStructureDepScope, Style: core.Style{Width: core.Pt(70), FontWeight: ui.Semibold, FontSize: labelSize}},
				},
			})
			limit := min(len(filtered), 60)
			for _, dep := range filtered[:limit] {
				sub := dep.Group
				if dep.Location != "" {
					sub = dep.Group + " · " + dep.Location
				}
				resolvedNodes = append(resolvedNodes, core.View{
					Style: row.Merge(core.Style{Gap: 8, Padding: core.Symmetric(5, 10), AlignSelf: core.AlignStretch}),
					Children: []core.Node{
						icons.View(icons.Library, 14, role(cx, "textMuted")),
						core.View{
							Style: core.Style{FlexGrow: 1, MinWidth: core.Pt(0), Direction: core.Column, AlignItems: core.AlignStart, Gap: 1},
							Children: []core.Node{
								core.Text{Content: dep.Name, MaxLines: 1, Style: core.Style{FontFamily: "monospace", FontSize: labelSize, TextOverflow: core.EllipsizeTail}},
								core.Text{Content: sub, MaxLines: 1, Style: core.Style{FontSize: 10, TextOverflow: core.EllipsizeMiddle}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
							},
						},
						core.Text{Content: dep.Version, MaxLines: 1, Style: core.Style{Width: core.Pt(110), FontFamily: "monospace", FontSize: labelSize, TextOverflow: core.EllipsizeTail}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
						core.Text{Content: psScopeLabel(tr, dep.Scope), MaxLines: 1, Style: core.Style{Width: core.Pt(70), FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
					},
				})
			}
		}

		return core.View{
			Style: core.Style{Direction: core.Column, AlignItems: core.AlignStretch, Gap: 12},
			Children: []core.Node{
				core.Text{ContentFunc: tr.ProjectStructureCustomLibraries, Style: core.Style{FontWeight: ui.Semibold, FontSize: bodySize}, StyleFunc: ui.Colored(role(cx, "strong"))},
				customSection,
				core.Text{
					Content:   fmt.Sprintf("%s (%d)", tr.ProjectStructureResolvedLibraries(), len(filtered)),
					Style:     core.Style{FontWeight: ui.Semibold, FontSize: bodySize, Margin: core.Edges{Top: 4}},
					StyleFunc: ui.Colored(role(cx, "strong")),
				},
				core.View{
					TestID: "project-structure.libraries.resolved",
					Style:  core.Style{BorderWidth: 1, CornerRadius: 6, Overflow: core.Hidden, Direction: core.Column, AlignItems: core.AlignStretch},
					StyleFunc: func() core.Style {
						p := cx.Palette()
						return core.Style{Background: p.Surface, BorderColor: p.Colors["fieldBorder"]}
					},
					Children: resolvedNodes,
				},
			},
		}
			}),
		},
	}
}

func (w *workbench) projectStructureFacetsView(cx *core.Scope, st *projectStructureState) core.Node {
	tr := locales.For(cx)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		cfg := st.draft.Get().Config
		snap := st.snapshot.Get()
		facets := cfg.Facets
		selIdx := st.selectedFacetIdx.Get()
		if selIdx < 0 || selIdx >= len(facets) {
			if len(facets) > 0 {
				selIdx = 0
			} else {
				selIdx = -1
			}
		}

		addFacet := func(kind, name string) {
			st.updateConfig(func(c *workspace.ProjectStructureConfig) {
				f := workspace.FacetConfig{Kind: kind, Name: name, Module: "."}
				if kind == "web" {
					f.DeploymentDescriptor = "src/main/webapp/WEB-INF/web.xml"
					f.WebResourceDir = "src/main/webapp"
				}
				c.Facets = append(c.Facets, f)
				st.selectedFacetIdx.Set(len(c.Facets) - 1)
			})
		}

		toolbar := core.View{
			Style: row.Merge(core.Style{Gap: 6, AlignSelf: core.AlignStretch}),
			Children: []core.Node{
				ui.Button{TestID: "project-structure.facets.addWeb", Text: "+ Web", Variant: ui.ButtonOutline, Size: ui.SizeSmall, OnPress: func() { addFacet("web", "Web") }},
				ui.Button{TestID: "project-structure.facets.addSpring", Text: "+ Spring", Variant: ui.ButtonOutline, Size: ui.SizeSmall, OnPress: func() { addFacet("spring", "Spring") }},
				ui.Button{TestID: "project-structure.facets.addJPA", Text: "+ JPA", Variant: ui.ButtonOutline, Size: ui.SizeSmall, OnPress: func() { addFacet("jpa", "JPA") }},
				ui.Button{
					TestID:   "project-structure.facets.remove",
					TextFunc: tr.ProjectStructureRemove,
					Variant:  ui.ButtonOutline,
					Size:     ui.SizeSmall,
					Disabled: func() bool { return selIdx < 0 },
					OnPress: func() {
						if selIdx < 0 || selIdx >= len(facets) {
							return
						}
						st.updateConfig(func(c *workspace.ProjectStructureConfig) {
							c.Facets = slices.Delete(c.Facets, selIdx, selIdx+1)
							st.selectedFacetIdx.Set(max(0, selIdx-1))
						})
					},
				},
			},
		}

		var configuredNode core.Node
		if len(facets) == 0 {
			configuredNode = core.View{
				Style: core.Style{Padding: core.All(12), BorderWidth: 1, CornerRadius: 6, AlignSelf: core.AlignStretch},
				StyleFunc: func() core.Style {
					p := cx.Palette()
					return core.Style{Background: p.Surface, BorderColor: p.Colors["fieldBorder"]}
				},
				Children: []core.Node{
					core.Text{ContentFunc: tr.ProjectStructureNoCustomFacets, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
				},
			}
		} else {
			var list []core.Node
			for i, f := range facets {
				i := i
				fc := f
				selected := i == selIdx
				list = append(list, base.Button{
					Label:   fc.Name,
					OnPress: func(core.PressEvent) { st.selectedFacetIdx.Set(i) },
					Style:   row.Merge(core.Style{Gap: 6, Padding: core.Symmetric(6, 8), CornerRadius: 5, Width: core.Pct(100)}),
					StyleFunc: func() core.Style {
						p := cx.Palette()
						if selected {
							return core.Style{Background: p.Selection, Color: role(cx, "strong")()}
						}
						return core.Style{Color: role(cx, "secondary")(), Hover: &core.Style{Background: p.Colors["treeHover"]}}
					},
					Children: []core.Node{
						icons.View(icons.Layers, 14, ui.Inherited),
						core.Text{Content: fc.Name, MaxLines: 1, Style: core.Style{FlexGrow: 1, FontSize: labelSize}},
						core.Text{Content: fc.Module, MaxLines: 1, Style: core.Style{FontSize: 11, FontFamily: "monospace"}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
					},
				})
			}
			cur := facets[selIdx]
			updateFacet := func(fn func(*workspace.FacetConfig)) {
				st.updateConfig(func(c *workspace.ProjectStructureConfig) {
					if selIdx >= 0 && selIdx < len(c.Facets) {
						fn(&c.Facets[selIdx])
					}
				})
			}
			detailFields := []core.Node{
				psFormRow(cx, tr.ProjectStructureFacetModule, nil, ui.Input{
					LabelFunc:     tr.ProjectStructureFacetModule,
					Value:         func() string { return cur.Module },
					OnChange:      func(v string) { updateFacet(func(f *workspace.FacetConfig) { f.Module = v }) },
					NoAutoCorrect: true,
					Style:         core.Style{Height: core.Pt(28), AlignSelf: core.AlignStretch},
				}),
			}
			if cur.Kind == "web" {
				detailFields = append(detailFields,
					psFormRow(cx, tr.ProjectStructureFacetDescriptor, nil, ui.Input{
						LabelFunc:     tr.ProjectStructureFacetDescriptor,
						Value:         func() string { return cur.DeploymentDescriptor },
						OnChange:      func(v string) { updateFacet(func(f *workspace.FacetConfig) { f.DeploymentDescriptor = v }) },
						NoAutoCorrect: true,
						Style:         core.Style{Height: core.Pt(28), AlignSelf: core.AlignStretch},
					}),
					psFormRow(cx, tr.ProjectStructureFacetWebRoot, nil, ui.Input{
						LabelFunc:     tr.ProjectStructureFacetWebRoot,
						Value:         func() string { return cur.WebResourceDir },
						OnChange:      func(v string) { updateFacet(func(f *workspace.FacetConfig) { f.WebResourceDir = v }) },
						NoAutoCorrect: true,
						Style:         core.Style{Height: core.Pt(28), AlignSelf: core.AlignStretch},
					}),
				)
			}
			configuredNode = core.View{
				Style: core.Style{Direction: core.Row, Gap: 10, AlignItems: core.AlignStart, AlignSelf: core.AlignStretch},
				Children: []core.Node{
					core.View{
						Style: core.Style{Width: core.Pt(180), FlexShrink: core.NoShrink, Direction: core.Column, AlignItems: core.AlignStretch, Padding: core.All(6), Gap: 2, BorderWidth: 1, CornerRadius: 6},
						StyleFunc: func() core.Style {
							p := cx.Palette()
							return core.Style{Background: p.Colors["raised"], BorderColor: p.Colors["fieldBorder"]}
						},
						Children: list,
					},
					core.View{
						Style: core.Style{FlexGrow: 1, MinWidth: core.Pt(0), Direction: core.Column, AlignItems: core.AlignStretch, Gap: 10, Padding: core.All(10), BorderWidth: 1, CornerRadius: 6},
						StyleFunc: func() core.Style {
							p := cx.Palette()
							return core.Style{Background: p.Surface, BorderColor: p.Colors["fieldBorder"]}
						},
						Children: detailFields,
					},
				},
			}
		}

		var detectedNodes []core.Node
		if len(snap.DetectedFacets) == 0 {
			detectedNodes = append(detectedNodes, core.Text{
				ContentFunc: tr.ProjectStructureNoDetectedFacets,
				Style:       core.Style{Padding: core.All(10), FontSize: labelSize},
				StyleFunc:   ui.Colored(role(cx, "textMuted")),
			})
		} else {
			for _, df := range snap.DetectedFacets {
				detectedNodes = append(detectedNodes, core.View{
					Style: row.Merge(core.Style{Gap: 10, Padding: core.Symmetric(6, 10), AlignSelf: core.AlignStretch}),
					Children: []core.Node{
						icons.View(icons.Layers, 14, role(cx, "accent")),
						core.Text{Content: df.Kind, Style: core.Style{Width: core.Pt(70), FontWeight: ui.Medium, FontSize: labelSize}},
						core.Text{Content: df.Module, Style: core.Style{Width: core.Pt(100), FontFamily: "monospace", FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
						core.Text{Content: df.Detail, MaxLines: 1, Style: core.Style{FlexGrow: 1, MinWidth: core.Pt(0), FontSize: labelSize, TextOverflow: core.EllipsizeTail}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
					},
				})
			}
		}

		return core.View{
			TestID: "project-structure.section.facets",
			Style:  core.Style{Direction: core.Column, AlignItems: core.AlignStretch, Gap: 12},
			Children: []core.Node{
				toolbar,
				core.Text{ContentFunc: tr.ProjectStructureCustomFacets, Style: core.Style{FontWeight: ui.Semibold, FontSize: bodySize}, StyleFunc: ui.Colored(role(cx, "strong"))},
				configuredNode,
				core.Text{ContentFunc: tr.ProjectStructureDetectedFacets, Style: core.Style{FontWeight: ui.Semibold, FontSize: bodySize, Margin: core.Edges{Top: 4}}, StyleFunc: ui.Colored(role(cx, "strong"))},
				core.View{
					Style: core.Style{BorderWidth: 1, CornerRadius: 6, Direction: core.Column, AlignItems: core.AlignStretch},
					StyleFunc: func() core.Style {
						p := cx.Palette()
						return core.Style{Background: p.Surface, BorderColor: p.Colors["fieldBorder"]}
					},
					Children: detectedNodes,
				},
			},
		}
	})
}

func (w *workbench) projectStructureArtifactsView(cx *core.Scope, st *projectStructureState) core.Node {
	tr := locales.For(cx)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		cfg := st.draft.Get().Config
		arts := cfg.Artifacts
		selIdx := st.selectedArtIdx.Get()
		if selIdx < 0 || selIdx >= len(arts) {
			if len(arts) > 0 {
				selIdx = 0
			} else {
				selIdx = -1
			}
		}

		baseName := cfg.DisplayName
		if baseName == "" {
			baseName = "app"
		}
		addArt := func(kind string) {
			suffix := kind
			if kind == "warExploded" {
				suffix = "war exploded"
			}
			st.updateConfig(func(c *workspace.ProjectStructureConfig) {
				c.Artifacts = append(c.Artifacts, workspace.ArtifactConfig{
					Name:            baseName + ":" + suffix,
					Kind:            kind,
					Module:          ".",
					OutputDirectory: "out/artifacts/" + baseName + "_" + strings.ReplaceAll(suffix, " ", "_"),
				})
				st.selectedArtIdx.Set(len(c.Artifacts) - 1)
			})
		}

		toolbar := core.View{
			Style: row.Merge(core.Style{Gap: 6, AlignSelf: core.AlignStretch}),
			Children: []core.Node{
				ui.Button{TestID: "project-structure.artifacts.addJar", Text: "+ JAR", Variant: ui.ButtonOutline, Size: ui.SizeSmall, OnPress: func() { addArt("jar") }},
				ui.Button{TestID: "project-structure.artifacts.addWarExploded", Text: "+ WAR Exploded", Variant: ui.ButtonOutline, Size: ui.SizeSmall, OnPress: func() { addArt("warExploded") }},
				ui.Button{TestID: "project-structure.artifacts.addWar", Text: "+ WAR", Variant: ui.ButtonOutline, Size: ui.SizeSmall, OnPress: func() { addArt("war") }},
				ui.Button{
					TestID:   "project-structure.artifacts.remove",
					TextFunc: tr.ProjectStructureRemove,
					Variant:  ui.ButtonOutline,
					Size:     ui.SizeSmall,
					Disabled: func() bool { return selIdx < 0 },
					OnPress: func() {
						if selIdx < 0 || selIdx >= len(arts) {
							return
						}
						st.updateConfig(func(c *workspace.ProjectStructureConfig) {
							c.Artifacts = slices.Delete(c.Artifacts, selIdx, selIdx+1)
							st.selectedArtIdx.Set(max(0, selIdx-1))
						})
					},
				},
			},
		}

		var body core.Node
		if len(arts) == 0 {
			body = core.View{
				Style: core.Style{Padding: core.All(12), BorderWidth: 1, CornerRadius: 6, AlignSelf: core.AlignStretch},
				StyleFunc: func() core.Style {
					p := cx.Palette()
					return core.Style{Background: p.Surface, BorderColor: p.Colors["fieldBorder"]}
				},
				Children: []core.Node{
					core.Text{ContentFunc: tr.ProjectStructureNoArtifacts, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
				},
			}
		} else {
			var list []core.Node
			for i, a := range arts {
				i := i
				art := a
				selected := i == selIdx
				list = append(list, base.Button{
					Label:   art.Name,
					OnPress: func(core.PressEvent) { st.selectedArtIdx.Set(i) },
					Style:   row.Merge(core.Style{Gap: 6, Padding: core.Symmetric(6, 8), CornerRadius: 5, Width: core.Pct(100)}),
					StyleFunc: func() core.Style {
						p := cx.Palette()
						if selected {
							return core.Style{Background: p.Selection, Color: role(cx, "strong")()}
						}
						return core.Style{Color: role(cx, "secondary")(), Hover: &core.Style{Background: p.Colors["treeHover"]}}
					},
					Children: []core.Node{
						icons.View(icons.Archive, 14, ui.Inherited),
						core.Text{Content: art.Name, MaxLines: 1, Style: core.Style{FlexGrow: 1, MinWidth: core.Pt(0), FontSize: labelSize, TextOverflow: core.EllipsizeTail}},
					},
				})
			}
			cur := arts[selIdx]
			updateArt := func(fn func(*workspace.ArtifactConfig)) {
				st.updateConfig(func(c *workspace.ProjectStructureConfig) {
					if selIdx >= 0 && selIdx < len(c.Artifacts) {
						fn(&c.Artifacts[selIdx])
					}
				})
			}
			kindOpts := []ui.Option[string]{
				{Value: "jar", Label: "JAR"},
				{Value: "war", Label: "WAR"},
				{Value: "warExploded", Label: "WAR (exploded)"},
			}
			detail := core.View{
				Style: core.Style{FlexGrow: 1, MinWidth: core.Pt(0), Direction: core.Column, AlignItems: core.AlignStretch, Gap: 10, Padding: core.All(10), BorderWidth: 1, CornerRadius: 6},
				StyleFunc: func() core.Style {
					p := cx.Palette()
					return core.Style{Background: p.Surface, BorderColor: p.Colors["fieldBorder"]}
				},
				Children: []core.Node{
					psFormRow(cx, tr.ProjectStructureArtifactName, nil, ui.Input{
						LabelFunc:     tr.ProjectStructureArtifactName,
						Value:         func() string { return cur.Name },
						OnChange:      func(v string) { updateArt(func(a *workspace.ArtifactConfig) { a.Name = v }) },
						NoAutoCorrect: true,
						Style:         core.Style{Height: core.Pt(28), AlignSelf: core.AlignStretch},
					}),
					psFormRow(cx, tr.ProjectStructureArtifactType, nil, ui.Select[string]{
						LabelFunc:   tr.ProjectStructureArtifactType,
						Value:       func() string { return cur.Kind },
						OnChange:    func(v string) { updateArt(func(a *workspace.ArtifactConfig) { a.Kind = v }) },
						OptionsFunc: func() []ui.Option[string] { return kindOpts },
						Style:       core.Style{Width: core.Pt(180)},
					}),
					psFormRow(cx, tr.ProjectStructureArtifactOutputDir, nil, core.View{
						Style: row.Merge(core.Style{Gap: 6, AlignSelf: core.AlignStretch}),
						Children: []core.Node{
							ui.Input{
								LabelFunc:     tr.ProjectStructureArtifactOutputDir,
								Value:         func() string { return cur.OutputDirectory },
								OnChange:      func(v string) { updateArt(func(a *workspace.ArtifactConfig) { a.OutputDirectory = v }) },
								NoAutoCorrect: true,
								Style:         core.Style{FlexGrow: 1, MinWidth: core.Pt(0), Height: core.Pt(28)},
							},
							ui.Button{
								TextFunc: tr.ProjectStructureBrowse,
								Variant:  ui.ButtonOutline,
								Size:     ui.SizeSmall,
								OnPress: func() {
									cx.PickDirectories(core.PickDirectoriesOptions{Title: tr.ProjectStructureArtifactOutputDir(), Start: st.root}, func(dirs []core.Directory, err error) {
										if err == nil && len(dirs) > 0 {
											updateArt(func(a *workspace.ArtifactConfig) { a.OutputDirectory = dirs[0].Path })
										}
									})
								},
							},
						},
					}),
					psFormRow(cx, tr.ProjectStructureArtifactMainClass, nil, ui.Input{
						LabelFunc:     tr.ProjectStructureArtifactMainClass,
						Placeholder:   "com.example.Main",
						Value:         func() string { return cur.MainClass },
						OnChange:      func(v string) { updateArt(func(a *workspace.ArtifactConfig) { a.MainClass = v }) },
						NoAutoCorrect: true,
						Style:         core.Style{Height: core.Pt(28), AlignSelf: core.AlignStretch},
					}),
				},
			}
			body = core.View{
				Style: core.Style{Direction: core.Row, Gap: 10, AlignItems: core.AlignStart, AlignSelf: core.AlignStretch},
				Children: []core.Node{
					core.View{
						Style: core.Style{Width: core.Pt(180), FlexShrink: core.NoShrink, Direction: core.Column, AlignItems: core.AlignStretch, Padding: core.All(6), Gap: 2, BorderWidth: 1, CornerRadius: 6},
						StyleFunc: func() core.Style {
							p := cx.Palette()
							return core.Style{Background: p.Colors["raised"], BorderColor: p.Colors["fieldBorder"]}
						},
						Children: list,
					},
					detail,
				},
			}
		}

		return core.View{
			TestID: "project-structure.section.artifacts",
			Style:  core.Style{Direction: core.Column, AlignItems: core.AlignStretch, Gap: 12},
			Children: []core.Node{
				toolbar,
				core.Text{ContentFunc: tr.ProjectStructureArtifactsTitle, Style: core.Style{FontWeight: ui.Semibold, FontSize: bodySize}, StyleFunc: ui.Colored(role(cx, "strong"))},
				body,
			},
		}
	})
}

func (w *workbench) projectStructureSDKsView(cx *core.Scope, st *projectStructureState) core.Node {
	tr := locales.For(cx)

	kindOpts := func() []ui.Option[string] {
		kinds := workspace.SupportedSDKKinds()
		opts := make([]ui.Option[string], 0, len(kinds))
		for _, k := range kinds {
			opts = append(opts, ui.Option[string]{Value: k.Kind, Label: k.Label})
		}
		return opts
	}

	addCustomSDK := func() {
		kind := st.addSDKKind.Get()
		cx.PickDirectories(core.PickDirectoriesOptions{Title: tr.ProjectStructureAddSDK()}, func(dirs []core.Directory, err error) {
			if err != nil || len(dirs) == 0 {
				return
			}
			picked := dirs[0].Path
			go func() {
				sdk, verr := workspace.ValidateCustomSDK(context.Background(), kind, picked)
				w.cx.Post(func() {
					if verr != nil {
						st.errorMsg.Set(verr.Error())
						return
					}
					st.errorMsg.Set("")
					st.updateDraft(func(d *projectStructureDraft) {
						entry := workspace.CustomSDK{
							Kind: sdk.Kind, Name: sdk.Name, Version: sdk.Version, Home: sdk.Home, Binary: sdk.Binary,
						}
						if !slices.ContainsFunc(d.CustomSDKs, func(x workspace.CustomSDK) bool { return x.Kind == entry.Kind && x.Home == entry.Home }) {
							d.CustomSDKs = append(d.CustomSDKs, entry)
						}
					})
					st.snapshot.Update(func(snap workspace.ProjectStructureSnapshot) workspace.ProjectStructureSnapshot {
						if !slices.ContainsFunc(snap.SDKs, func(x workspace.DetectedSDK) bool { return x.Key == sdk.Key }) {
							snap.SDKs = append([]workspace.DetectedSDK{sdk}, snap.SDKs...)
						}
						return snap
					})
					st.selectedSDKKey.Set(sdk.Key)
				})
			}()
		})
	}

	return core.Dynamic(func(cx *core.Scope) core.Node {
		snap := st.snapshot.Get()
		sdks := snap.SDKs
		loading := st.sdksLoading.Get()
		selKey := st.selectedSDKKey.Get()
		var activeSDK *workspace.DetectedSDK
		for i := range sdks {
			if sdks[i].Key == selKey {
				activeSDK = &sdks[i]
				break
			}
		}
		if activeSDK == nil && len(sdks) > 0 {
			activeSDK = &sdks[0]
		}

		toolbar := core.View{
			Style: row.Merge(core.Style{Gap: 6, Wrap: core.Wrap, AlignSelf: core.AlignStretch, JustifyContent: core.JustifySpaceBetween}),
			Children: []core.Node{
				core.View{
					Style: row.Merge(core.Style{Gap: 6}),
					Children: []core.Node{
						ui.Select[string]{
							TestID:      "project-structure.sdks.addKind",
							LabelFunc:   tr.ProjectStructureAddSDKType,
							Value:       st.addSDKKind.Get,
							OnChange:    st.addSDKKind.Set,
							OptionsFunc: kindOpts,
							Style:       core.Style{Width: core.Pt(120)},
						},
						ui.Button{
							TestID:   "project-structure.sdks.add",
							TextFunc: tr.ProjectStructureAddSDK,
							Variant:  ui.ButtonOutline,
							Size:     ui.SizeSmall,
							OnPress:  addCustomSDK,
						},
						ui.Button{
							TestID:   "project-structure.sdks.remove",
							TextFunc: tr.ProjectStructureRemoveSDK,
							Variant:  ui.ButtonOutline,
							Size:     ui.SizeSmall,
							Disabled: func() bool { return activeSDK == nil || !activeSDK.Added },
							OnPress: func() {
								if activeSDK == nil || !activeSDK.Added {
									return
								}
								rem := *activeSDK
								st.updateDraft(func(d *projectStructureDraft) {
									d.CustomSDKs = slices.DeleteFunc(d.CustomSDKs, func(x workspace.CustomSDK) bool {
										return x.Kind == rem.Kind && x.Home == rem.Home
									})
								})
								st.snapshot.Update(func(snap workspace.ProjectStructureSnapshot) workspace.ProjectStructureSnapshot {
									snap.SDKs = slices.DeleteFunc(snap.SDKs, func(x workspace.DetectedSDK) bool {
										return x.Key == rem.Key
									})
									return snap
								})
								st.selectedSDKKey.Set("")
							},
						},
					},
				},
				ui.Button{
					TestID:   "project-structure.sdks.rescan",
					TextFunc: tr.ProjectStructureRescanSDKs,
					Variant:  ui.ButtonOutline,
					Size:     ui.SizeSmall,
					Disabled: func() bool { return loading },
					OnPress:  func() { st.startSDKScan(st.draft.Get().CustomSDKs) },
				},
			},
		}

		// Left list of detected + custom SDKs.
		var sdkRows []core.Node
		if len(sdks) == 0 {
			msg := tr.ProjectStructureNoSDKs
			if loading {
				msg = tr.ProjectStructureScanningSDKs
			}
			sdkRows = append(sdkRows, core.Text{
				ContentFunc: msg,
				Style:       core.Style{Padding: core.All(10), FontSize: labelSize},
				StyleFunc:   ui.Colored(role(cx, "textMuted")),
			})
		} else {
			for i, item := range sdks {
				sdk := item
				selected := activeSDK != nil && activeSDK.Key == sdk.Key
				sdkRows = append(sdkRows, base.Button{
					TestID:  fmt.Sprintf("project-structure.sdks.item.%d", i),
					Label:   sdk.Name,
					OnPress: func(core.PressEvent) { st.selectedSDKKey.Set(sdk.Key) },
					Style:   row.Merge(core.Style{Gap: 8, Padding: core.Symmetric(7, 8), CornerRadius: 6, Width: core.Pct(100), AlignItems: core.AlignCenter}),
					StyleFunc: func() core.Style {
						p := cx.Palette()
						if selected {
							return core.Style{Background: p.Selection, Color: role(cx, "strong")()}
						}
						return core.Style{
							Color: role(cx, "secondary")(),
							Hover: &core.Style{Background: p.Colors["treeHover"], Color: role(cx, "strong")()},
						}
					},
					Children: []core.Node{
						core.View{
							Style: core.Style{FlexGrow: 1, MinWidth: core.Pt(0), Direction: core.Column, AlignItems: core.AlignStart, Gap: 1},
							Children: []core.Node{
								core.Text{Content: sdk.Name, MaxLines: 1, Style: core.Style{FontWeight: ui.Medium, FontSize: bodySize, TextOverflow: core.EllipsizeTail}},
								core.Text{Content: sdk.Home, MaxLines: 1, Style: core.Style{FontSize: 10, FontFamily: "monospace", TextOverflow: core.EllipsizeMiddle}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
							},
						},
						core.View{
							Style: core.Style{Padding: core.Symmetric(1, 5), CornerRadius: 4, BorderWidth: 1, FlexShrink: core.NoShrink},
							StyleFunc: func() core.Style {
								p := cx.Palette()
								return core.Style{BorderColor: p.Colors["fieldBorder"], Background: p.Surface}
							},
							Children: []core.Node{
								core.Text{Content: sdk.KindLabel, MaxLines: 1, Style: core.Style{FontSize: 10}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
							},
						},
					},
				})
			}
		}

		leftList := core.View{
			Style: core.Style{
				Width:        core.Pt(236),
				FlexShrink:   core.NoShrink,
				Direction:    core.Column,
				AlignItems:   core.AlignStretch,
				BorderWidth:  1,
				CornerRadius: 6,
				Padding:      core.All(6),
				Gap:          2,
			},
			StyleFunc: func() core.Style {
				p := cx.Palette()
				return core.Style{Background: p.Colors["raised"], BorderColor: p.Colors["fieldBorder"]}
			},
			Children: sdkRows,
		}

		// Right detail pane for selected SDK.
		var detailPane core.Node
		if activeSDK == nil {
			detailPane = core.View{
				Style: core.Style{FlexGrow: 1, MinWidth: core.Pt(0), Padding: core.All(14), BorderWidth: 1, CornerRadius: 6},
				StyleFunc: func() core.Style {
					p := cx.Palette()
					return core.Style{Background: p.Surface, BorderColor: p.Colors["fieldBorder"]}
				},
				Children: []core.Node{
					core.Text{ContentFunc: tr.ProjectStructureNoSDKs, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
				},
			}
		} else {
			cur := *activeSDK
			isProjectSDK := st.draft.Get().Config.ProjectSDK == cur.Key
			kvRow := func(label func() string, value string, mono bool) core.Node {
				valStyle := core.Style{FlexGrow: 1, MinWidth: core.Pt(0), FontSize: labelSize, TextOverflow: core.EllipsizeMiddle}
				if mono {
					valStyle.FontFamily = "monospace"
				}
				return core.View{
					Style: row.Merge(core.Style{Gap: 10, AlignSelf: core.AlignStretch}),
					Children: []core.Node{
						core.Text{ContentFunc: label, Style: core.Style{Width: core.Pt(108), FlexShrink: core.NoShrink, FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
						core.Text{Content: value, MaxLines: 1, Style: valStyle, StyleFunc: ui.Colored(role(cx, "strong"))},
					},
				}
			}

			var cpNodes []core.Node
			for _, cp := range cur.Classpaths {
				cpNodes = append(cpNodes, core.View{
					Style: row.Merge(core.Style{Gap: 6, Padding: core.Symmetric(3, 6), AlignSelf: core.AlignStretch}),
					Children: []core.Node{
						icons.View(icons.LibraryFolder, 13, role(cx, "textMuted")),
						core.Text{Content: cp, MaxLines: 1, Style: core.Style{FlexGrow: 1, MinWidth: core.Pt(0), FontFamily: "monospace", FontSize: 11, TextOverflow: core.EllipsizeMiddle}},
					},
				})
			}

			detailChildren := []core.Node{
				core.View{
					Style: row.Merge(core.Style{JustifyContent: core.JustifySpaceBetween, Gap: 8, AlignSelf: core.AlignStretch}),
					Children: []core.Node{
						core.View{
							Style: row.Merge(core.Style{Gap: 8, FlexGrow: 1, MinWidth: core.Pt(0)}),
							Children: []core.Node{
								core.Text{TestID: "project-structure.sdks.detailName", Content: cur.Name, MaxLines: 1, Style: core.Style{FontWeight: ui.Semibold, FontSize: 14}, StyleFunc: ui.Colored(role(cx, "strong"))},
								core.View{
									Style: core.Style{Padding: core.Symmetric(1, 6), CornerRadius: 4, BorderWidth: 1},
									StyleFunc: func() core.Style {
										p := cx.Palette()
										return core.Style{BorderColor: p.Colors["fieldBorder"], Background: p.Colors["raised"]}
									},
									Children: []core.Node{
										core.Text{Content: cur.KindLabel, Style: core.Style{FontSize: 11}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
									},
								},
							},
						},
						ui.Button{
							TestID:   "project-structure.sdks.useAsProject",
							TextFunc: tr.ProjectStructureUseAsProjectSDK,
							Variant:  ui.ButtonOutline,
							Size:     ui.SizeSmall,
							Disabled: func() bool { return isProjectSDK },
							OnPress: func() {
								st.updateConfig(func(c *workspace.ProjectStructureConfig) {
									c.ProjectSDK = cur.Key
								})
							},
						},
					},
				},
				core.View{Style: core.Style{Height: core.Pt(1), AlignSelf: core.AlignStretch}, StyleFunc: ui.Filled(role(cx, "line"))},
				kvRow(tr.ProjectStructureSDKKind, cur.KindLabel, false),
				kvRow(tr.ProjectStructureSDKVersion, cur.Version, true),
				kvRow(tr.ProjectStructureSDKHome, cur.Home, true),
			}
			if cur.Binary != "" {
				detailChildren = append(detailChildren, kvRow(tr.ProjectStructureSDKBinary, cur.Binary, true))
			}
			if len(cpNodes) > 0 {
				detailChildren = append(detailChildren,
					core.View{Style: core.Style{Height: core.Pt(1), AlignSelf: core.AlignStretch, Margin: core.Edges{Top: 2}}, StyleFunc: ui.Filled(role(cx, "line"))},
					core.Text{ContentFunc: tr.ProjectStructureSDKClasspaths, Style: core.Style{FontWeight: ui.Medium, FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
					core.View{
						Style: core.Style{BorderWidth: 1, CornerRadius: 5, Padding: core.All(4), Direction: core.Column, AlignItems: core.AlignStretch},
						StyleFunc: func() core.Style {
							p := cx.Palette()
							return core.Style{Background: p.Colors["raised"], BorderColor: p.Colors["fieldBorder"]}
						},
						Children: cpNodes,
					},
				)
			}

			detailPane = core.View{
				TestID: "project-structure.sdks.detail",
				Style: core.Style{
					FlexGrow:     1,
					MinWidth:     core.Pt(0),
					Direction:    core.Column,
					AlignItems:   core.AlignStretch,
					Gap:          10,
					Padding:      core.All(14),
					BorderWidth:  1,
					CornerRadius: 6,
				},
				StyleFunc: func() core.Style {
					p := cx.Palette()
					return core.Style{Background: p.Surface, BorderColor: p.Colors["fieldBorder"]}
				},
				Children: detailChildren,
			}
		}

		return core.View{
			TestID: "project-structure.section.sdks",
			Style:  core.Style{Direction: core.Column, AlignItems: core.AlignStretch, Gap: 12},
			Children: []core.Node{
				toolbar,
				core.View{
					Style:    core.Style{Direction: core.Row, Gap: 12, AlignItems: core.AlignStart, AlignSelf: core.AlignStretch},
					Children: []core.Node{leftList, detailPane},
				},
			},
		}
	})
}
