package workbench

import (
	"context"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const projectStructureActionID = "file.projectStructure"

func (w *workbench) projectStructureAction(projectRequired func(locales.Messages) string) workbenchAction {
	shortcut := "ctrl+alt+shift+s"
	if w.cx.Env().OS() == core.OSMacOS {
		shortcut = "mod+;"
	}
	return workbenchAction{
		id:       projectStructureActionID,
		label:    locales.Messages.ProjectStructureAction,
		menu:     locales.Messages.FileMenu,
		shortcut: shortcut,
		keyWhen:  core.KeyAlways,
		reason:   projectRequired,
		run:      func() { w.openDialog.Set(projectStructureActionID) },
	}
}

func (w *workbench) projectStructureConfig(root string) workspace.ProjectStructureConfig {
	if root == "" {
		return workspace.ProjectStructureConfig{}
	}
	if cfg, ok := w.projectStructureProjects.Get()[root]; ok {
		return workspace.CloneProjectStructureConfig(cfg)
	}
	return workspace.ProjectStructureConfig{}
}

type projectStructureDraft struct {
	Config        workspace.ProjectStructureConfig
	Encoding      string
	LineSeparator string
	CustomSDKs    []workspace.CustomSDK
}

func cloneProjectStructureDraft(d projectStructureDraft) projectStructureDraft {
	d.Config = workspace.CloneProjectStructureConfig(d.Config)
	d.CustomSDKs = slices.Clone(d.CustomSDKs)
	return d
}

func equalProjectStructureDraft(a, b projectStructureDraft) bool {
	return workspace.EqualProjectStructureConfig(a.Config, b.Config) &&
		a.Encoding == b.Encoding &&
		a.LineSeparator == b.LineSeparator &&
		slices.Equal(a.CustomSDKs, b.CustomSDKs)
}

type projectStructureNavItem struct {
	id           string
	group        string
	label        func(locales.Messages) string
	icon         glyph
	searchTokens []string
}

var projectStructureNavItems = []projectStructureNavItem{
	{
		id: "project", group: "project", label: locales.Messages.ProjectStructureProject, icon: icons.ToolProject,
		searchTokens: []string{"project", "name", "location", "sdk", "language level", "compiler", "encoding", "line separator", "项目", "编码", "行分隔符", "编译"},
	},
	{
		id: "modules", group: "project", label: locales.Messages.ProjectStructureModules, icon: icons.Module,
		searchTokens: []string{"modules", "sources", "tests", "resources", "excluded", "paths", "content root", "dependencies", "模块", "源码", "路径", "排除"},
	},
	{
		id: "dependencies", group: "project", label: locales.Messages.ProjectStructureDependenciesNav, icon: icons.ToolHierarchy,
		searchTokens: []string{"dependencies", "project dependencies", "依赖", "项目依赖"},
	},
	{
		id: "libraries", group: "project", label: locales.Messages.ProjectStructureLibraries, icon: icons.Library,
		searchTokens: []string{"libraries", "jar", "classes", "sources", "modules", "go.mod", "npm", "库", "外部库"},
	},
	{
		id: "facets", group: "project", label: locales.Messages.ProjectStructureFacets, icon: icons.Layers,
		searchTokens: []string{"facets", "web", "spring", "jpa", "framework", "框架特性", "特性"},
	},
	{
		id: "artifacts", group: "project", label: locales.Messages.ProjectStructureArtifacts, icon: icons.Archive,
		searchTokens: []string{"artifacts", "jar", "war", "output", "main class", "工件", "打包"},
	},
	{
		id: "sdks", group: "platform", label: locales.Messages.ProjectStructureSDKs, icon: icons.Settings,
		searchTokens: []string{"sdks", "sdk", "go", "jdk", "java", "python", "node", "rust", "swift", "dotnet", "toolchain", "工具链"},
	},
}

func matchProjectStructureNav(tr locales.Messages, query string) []projectStructureNavItem {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return projectStructureNavItems
	}
	terms := strings.Fields(q)
	var out []projectStructureNavItem
	for _, item := range projectStructureNavItems {
		haystack := strings.ToLower(item.label(tr) + " " + strings.Join(item.searchTokens, " "))
		matched := true
		for _, term := range terms {
			if !strings.Contains(haystack, term) {
				matched = false
				break
			}
		}
		if matched {
			out = append(out, item)
		}
	}
	return out
}

type projectStructureState struct {
	w                *workbench
	ctx              context.Context
	root             string
	section          *core.Signal[string]
	searchQuery      *core.Signal[string]
	draft            *core.Signal[projectStructureDraft]
	saved            *core.Signal[projectStructureDraft]
	snapshot         *core.Signal[workspace.ProjectStructureSnapshot]
	sdksLoading      *core.Signal[bool]
	statusMsg        *core.Signal[string]
	errorMsg         *core.Signal[string]
	selectedModIdx   *core.Signal[int]
	moduleTab        *core.Signal[string] // "sources", "paths", "dependencies"
	selectedFolder   *core.Signal[string]
	selectedLibIdx   *core.Signal[int]
	libFilter        *core.Signal[string]
	selectedFacetIdx *core.Signal[int]
	selectedArtIdx   *core.Signal[int]
	selectedSDKKey   *core.Signal[string]
	addSDKKind       *core.Signal[string]
	scanGen          atomic.Uint64
}

func (s *projectStructureState) isDirty() bool {
	return !equalProjectStructureDraft(s.draft.Get(), s.saved.Get())
}

func (s *projectStructureState) updateConfig(fn func(*workspace.ProjectStructureConfig)) {
	s.statusMsg.Set("")
	s.errorMsg.Set("")
	s.draft.Update(func(d projectStructureDraft) projectStructureDraft {
		d = cloneProjectStructureDraft(d)
		fn(&d.Config)
		d.Config = workspace.NormalizeProjectStructureConfig(d.Config)
		return d
	})
}

func (s *projectStructureState) updateDraft(fn func(*projectStructureDraft)) {
	s.statusMsg.Set("")
	s.errorMsg.Set("")
	s.draft.Update(func(d projectStructureDraft) projectStructureDraft {
		d = cloneProjectStructureDraft(d)
		fn(&d)
		d.Config = workspace.NormalizeProjectStructureConfig(d.Config)
		return d
	})
}

func (s *projectStructureState) startSDKScan(custom []workspace.CustomSDK) {
	gen := s.scanGen.Add(1)
	root := s.root
	customCopy := slices.Clone(custom)
	ctx := s.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	s.sdksLoading.Set(true)
	go func() {
		sdks := workspace.DetectInstalledSDKs(ctx, root, customCopy)
		if ctx.Err() != nil {
			return
		}
		s.w.cx.Post(func() {
			if ctx.Err() != nil || s.scanGen.Load() != gen {
				return
			}
			s.snapshot.Update(func(snap workspace.ProjectStructureSnapshot) workspace.ProjectStructureSnapshot {
				snap.SDKs = sdks
				return snap
			})
			s.sdksLoading.Set(false)
			if s.selectedSDKKey.GetUntracked() == "" && len(sdks) > 0 {
				s.selectedSDKKey.Set(sdks[0].Key)
			}
		})
	}()
}

func (s *projectStructureState) apply(tr locales.Messages) error {
	d := cloneProjectStructureDraft(s.draft.Get())
	saved := s.saved.Get()
	if equalProjectStructureDraft(d, saved) {
		return nil
	}
	if s.root != "" {
		if err := s.w.projectStructureProjects.Update(func(old map[string]workspace.ProjectStructureConfig) map[string]workspace.ProjectStructureConfig {
			next := maps.Clone(old)
			if next == nil {
				next = map[string]workspace.ProjectStructureConfig{}
			}
			if workspace.EqualProjectStructureConfig(d.Config, workspace.ProjectStructureConfig{}) {
				delete(next, s.root)
			} else {
				next[s.root] = d.Config
			}
			return next
		}); err != nil {
			s.errorMsg.Set(err.Error())
			return err
		}
		if tree := s.w.project.Get(); tree != nil && tree.root != nil && tree.root.Path == s.root {
			tree.refreshJVMLayout()
		}

		// Persist Default Encoding into project fileEncodingProjects.
		if d.Encoding != saved.Encoding && d.Encoding != "" {
			if err := s.w.fileEncodingProjects.Update(func(old map[string]fileEncodingPreferences) map[string]fileEncodingPreferences {
				next := maps.Clone(old)
				if next == nil {
					next = map[string]fileEncodingPreferences{}
				}
				prefs := s.w.effectiveFileEncodingPreferences(s.root)
				prefs.Project = d.Encoding
				next[s.root] = normalizeFileEncodingPreferences(prefs)
				return next
			}); err != nil {
				s.errorMsg.Set(err.Error())
				return err
			}
		}

		// Persist Line Separator into project codeStyleProjects.
		if d.LineSeparator != saved.LineSeparator && d.LineSeparator != "" {
			if err := s.w.codeStyleProjects.Update(func(old map[string]codeStylePreferences) map[string]codeStylePreferences {
				next := maps.Clone(old)
				if next == nil {
					next = map[string]codeStylePreferences{}
				}
				cs := cloneCodeStyle(s.w.effectiveCodeStyle())
				cs.General.LineSeparator = d.LineSeparator
				next[s.root] = cs
				return next
			}); err != nil {
				s.errorMsg.Set(err.Error())
				return err
			}
		}
	}

	// Persist global custom SDKs.
	if !slices.Equal(d.CustomSDKs, saved.CustomSDKs) {
		if err := s.w.projectStructureCustomSDKs.Set(slices.Clone(d.CustomSDKs)); err != nil {
			s.errorMsg.Set(err.Error())
			return err
		}
	}

	s.saved.Set(cloneProjectStructureDraft(d))
	s.errorMsg.Set("")
	s.statusMsg.Set(tr.ProjectStructureSaved())
	return nil
}

func (w *workbench) loadProjectStructureDraft(root string) projectStructureDraft {
	cfg := w.projectStructureConfig(root)
	if cfg.DisplayName == "" && root != "" {
		cfg.DisplayName = filepath.Base(root)
	}
	encPrefs := w.effectiveFileEncodingPreferences(root)
	enc := encPrefs.Project
	if enc == "" {
		enc = encPrefs.Global
	}
	if enc == "" {
		enc = "utf-8"
	}
	sep := w.effectiveCodeStyle().General.LineSeparator
	if sep == "" {
		sep = "Auto"
	}
	return projectStructureDraft{
		Config:        cfg,
		Encoding:      enc,
		LineSeparator: sep,
		CustomSDKs:    slices.Clone(w.projectStructureCustomSDKs.Get()),
	}
}

func (w *workbench) projectStructureDialog(cx *core.Scope) core.Node {
	tr := locales.For(cx)
	closeDialog := func() {
		w.openDialog.Set("")
		w.cx.Post(w.focusActiveEditor)
	}

	return base.Dialog{
		Animation:              core.ModalNone,
		TestID:                 "project-structure.dialog",
		LabelFunc:              tr.ProjectStructureTitle,
		Open:                   func() bool { return w.openDialog.Get() == projectStructureActionID },
		NoCloseOnBackdropPress: true,
		OnOpenChange: func(open bool, _ base.Reason) {
			if !open {
				closeDialog()
			}
		},
		OnCancel: closeDialog,
		PopupStyle: core.Style{
			Width: core.Pt(940), Height: core.Pt(600),
			MaxWidth: core.Pct(94), MaxHeight: core.Pct(88),
			CornerRadius: 10, BorderWidth: 1, Overflow: core.Hidden,
		},
		PopupStyleFunc: func() core.Style {
			p := cx.Palette()
			return core.Style{
				Background:  p.Colors["dialog"],
				BorderColor: p.Colors["popupBorder"],
				Shadows:     dialogShadows(p),
			}
		},
		Children: []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node {
				if w.openDialog.Get() != projectStructureActionID {
					return nil
				}
				return core.Untracked(cx, func() core.Node {
					return w.projectStructureDialogBody(cx, closeDialog)
				})
			}),
		},
	}
}

func (w *workbench) projectStructureDialogBody(cx *core.Scope, closeDialog func()) core.Node {
	tr := locales.For(cx)
	tree := w.project.Get()
	root := ""
	if tree != nil {
		root = tree.root.Path
	}

	initialDraft := w.loadProjectStructureDraft(root)
	// Fast synchronous workspace scan (filesystem manifests & folders); SDK probing runs asynchronously off the UI thread.
	initialSnap := workspace.ProjectStructureSnapshot{
		Root:          root,
		DetectedRoles: map[string]workspace.FolderRole{},
	}
	if root != "" {
		initialSnap.Modules = workspace.DetectProjectModules(root)
		initialSnap.Folders = workspace.ListProjectFolders(root, 2, 120)
		initialSnap.DetectedRoles = workspace.DetectDefaultFolderRoles(root, initialSnap.Folders)
		initialSnap.Libraries = workspace.DetectResolvedLibraries(root, initialSnap.Modules)
		initialSnap.DetectedFacets = workspace.DetectFrameworkFacets(root, initialSnap.Modules)
		for _, m := range initialSnap.Modules {
			if m.LanguageVer != "" {
				initialSnap.DetectedLangVer = m.LanguageVer
				break
			}
		}
	}
	// Seed initial SDK list from custom SDKs immediately so UI renders without waiting.
	for _, c := range initialDraft.CustomSDKs {
		initialSnap.SDKs = append(initialSnap.SDKs, workspace.DetectedSDK{
			Key: c.Kind + ":" + c.Home, Kind: c.Kind, KindLabel: strings.ToUpper(c.Kind),
			Name: c.Name, Version: c.Version, Home: c.Home, Binary: c.Binary, Added: true,
		})
	}

	initialFolder := ""
	if len(initialSnap.Folders) > 0 {
		initialFolder = initialSnap.Folders[0].RelPath
	}

	st := &projectStructureState{
		w:                w,
		ctx:              cx.Context(),
		root:             root,
		section:          core.NewSignal(cx, "project"),
		searchQuery:      core.NewSignal(cx, ""),
		draft:            core.NewSignalFunc(cx, cloneProjectStructureDraft(initialDraft), equalProjectStructureDraft),
		saved:            core.NewSignalFunc(cx, cloneProjectStructureDraft(initialDraft), equalProjectStructureDraft),
		snapshot:         core.NewSignalFunc(cx, initialSnap, func(a, b workspace.ProjectStructureSnapshot) bool { return false }),
		sdksLoading:      core.NewSignal(cx, true),
		statusMsg:        core.NewSignal(cx, ""),
		errorMsg:         core.NewSignal(cx, ""),
		selectedModIdx:   core.NewSignal(cx, 0),
		moduleTab:        core.NewSignal(cx, "sources"),
		selectedFolder:   core.NewSignal(cx, initialFolder),
		selectedLibIdx:   core.NewSignal(cx, 0),
		libFilter:        core.NewSignal(cx, ""),
		selectedFacetIdx: core.NewSignal(cx, 0),
		selectedArtIdx:   core.NewSignal(cx, 0),
		selectedSDKKey:   core.NewSignal(cx, ""),
		addSDKKind:       core.NewSignal(cx, "go"),
	}
	cx.Cleanup(func() { st.scanGen.Add(1) })
	st.startSDKScan(initialDraft.CustomSDKs)

	navButton := func(item projectStructureNavItem) core.Node {
		active := func() bool { return st.section.Get() == item.id }
		label := func() string { return item.label(tr) }
		return base.Button{
			TestID:    "project-structure.nav." + item.id,
			LabelFunc: label,
			OnPress:   func(core.PressEvent) { st.section.Set(item.id) },
			Style:     row.Merge(core.Style{Gap: 8, Padding: core.Symmetric(6, 10), CornerRadius: 6, Width: core.Pct(100), AlignItems: core.AlignCenter}),
			StyleFunc: func() core.Style {
				p := cx.Palette()
				if active() {
					return core.Style{Background: p.Selection, Color: role(cx, "strong")()}
				}
				return core.Style{
					Color: role(cx, "secondary")(),
					Hover: &core.Style{Background: p.Colors["treeHover"], Color: role(cx, "strong")()},
				}
			},
			Children: []core.Node{
				icons.View(item.icon, 14, ui.Inherited),
				core.Text{ContentFunc: label, MaxLines: 1, Style: core.Style{FontWeight: ui.Medium, FontSize: bodySize}},
			},
		}
	}

	groupHeader := func(label func() string, topMargin core.Points) core.Node {
		return core.Text{
			ContentFunc: label,
			MaxLines:    1,
			Style: core.Style{
				FontSize:   11,
				FontWeight: ui.Semibold,
				Padding:    core.Edges{Top: topMargin, Bottom: 2, Left: 8, Right: 6},
			},
			StyleFunc: ui.Colored(role(cx, "textMuted")),
		}
	}

	sidebar := core.View{
		TestID: "project-structure.sidebar",
		Style: core.Style{
			Width:      core.Pt(208),
			FlexShrink: core.NoShrink,
			AlignSelf:  core.AlignStretch,
			Direction:  core.Column,
			AlignItems: core.AlignStretch,
			Padding:    core.All(10),
			Gap:        6,
		},
		StyleFunc: func() core.Style {
			return core.Style{Background: cx.Palette().Colors["raised"]}
		},
		Children: []core.Node{
			ui.Input{
				TestID:          "project-structure.search",
				LabelFunc:       tr.ProjectStructureSearchPlaceholder,
				PlaceholderFunc: tr.ProjectStructureSearchPlaceholder,
				Value:           st.searchQuery.Get,
				OnChange: func(q string) {
					st.searchQuery.Set(q)
					matched := matchProjectStructureNav(tr, q)
					if len(matched) > 0 && !slices.ContainsFunc(matched, func(it projectStructureNavItem) bool { return it.id == st.section.GetUntracked() }) {
						st.section.Set(matched[0].id)
					}
				},
				Style: core.Style{Height: core.Pt(28), AlignSelf: core.AlignStretch, FlexShrink: core.NoShrink},
			},
			core.Scroll{
				Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinHeight: core.Pt(0), AlignSelf: core.AlignStretch},
				Children: []core.Node{
					core.Dynamic(func(cx *core.Scope) core.Node {
						matched := matchProjectStructureNav(tr, st.searchQuery.Get())
						if len(matched) == 0 {
							return core.Text{
								ContentFunc: tr.ProjectStructureNoMatches,
								Style:       core.Style{Padding: core.All(8), FontSize: labelSize},
								StyleFunc:   ui.Colored(role(cx, "textMuted")),
							}
						}
						var projectItems, platformItems []core.Node
						for _, it := range matched {
							if it.group == "platform" {
								platformItems = append(platformItems, navButton(it))
							} else {
								projectItems = append(projectItems, navButton(it))
							}
						}
						var nodes []core.Node
						if len(projectItems) > 0 {
							nodes = append(nodes, groupHeader(tr.ProjectStructureGroupProject, 2))
							nodes = append(nodes, projectItems...)
						}
						if len(platformItems) > 0 {
							top := core.Points(10)
							if len(projectItems) == 0 {
								top = 2
							}
							nodes = append(nodes, groupHeader(tr.ProjectStructureGroupPlatform, top))
							nodes = append(nodes, platformItems...)
						}
						return core.View{
							Style:    core.Style{Direction: core.Column, AlignItems: core.AlignStretch, Gap: 2},
							Children: nodes,
						}
					}),
				},
			},
		},
	}

	breadcrumbHeader := core.View{
		TestID: "project-structure.breadcrumb",
		Style: row.Merge(core.Style{
			Height:         core.Pt(38),
			Padding:        core.Symmetric(0, 18),
			AlignSelf:      core.AlignStretch,
			FlexShrink:     core.NoShrink,
			JustifyContent: core.JustifySpaceBetween,
		}),
		Children: []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node {
				sec := st.section.Get()
				groupLabel := tr.ProjectStructureGroupProject
				itemLabel := tr.ProjectStructureProject
				for _, it := range projectStructureNavItems {
					if it.id == sec {
						if it.group == "platform" {
							groupLabel = tr.ProjectStructureGroupPlatform
						}
						lbl := it.label
						itemLabel = func() string { return lbl(tr) }
						break
					}
				}
				return core.View{
					Style: row.Merge(core.Style{Gap: 6}),
					Children: []core.Node{
						core.Text{ContentFunc: groupLabel, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
						icons.View(icons.ChevronRight, 11, role(cx, "textMuted")),
						core.Text{ContentFunc: itemLabel, Style: core.Style{FontSize: bodySize, FontWeight: ui.Semibold}, StyleFunc: ui.Colored(role(cx, "strong"))},
					},
				}
			}),
			core.Show{
				When: st.isDirty,
				Then: func(cx *core.Scope) core.Node {
					return ui.Button{
						TestID:   "project-structure.reset",
						TextFunc: tr.ProjectStructureReset,
						Variant:  ui.ButtonGhost,
						Size:     ui.SizeSmall,
						OnPress: func() {
							st.draft.Set(cloneProjectStructureDraft(st.saved.Get()))
							st.statusMsg.Set("")
							st.errorMsg.Set("")
						},
					}
				},
			},
		},
	}

	rightPane := core.View{
		TestID: "project-structure.content",
		Style: core.Style{
			FlexGrow:   1,
			FlexShrink: core.Shrink(1),
			MinWidth:   core.Pt(0),
			MinHeight:  core.Pt(0),
			AlignSelf:  core.AlignStretch,
			Direction:  core.Column,
			AlignItems: core.AlignStretch,
		},
		Children: []core.Node{
			breadcrumbHeader,
			core.View{Style: core.Style{Height: core.Pt(1), AlignSelf: core.AlignStretch, FlexShrink: core.NoShrink}, StyleFunc: ui.Filled(role(cx, "line"))},
			core.Scroll{
				Style: core.Style{
					FlexGrow:   1,
					FlexShrink: core.Shrink(1),
					MinHeight:  core.Pt(0),
					AlignSelf:  core.AlignStretch,
				},
				Children: []core.Node{
					core.View{
						Style: core.Style{
							Padding:    core.All(18),
							Gap:        14,
							Direction:  core.Column,
							AlignItems: core.AlignStretch,
							AlignSelf:  core.AlignStretch,
						},
						Children: []core.Node{
							core.Dynamic(func(cx *core.Scope) core.Node {
								switch st.section.Get() {
								case "modules":
									return w.projectStructureModulesView(cx, st)
								case "dependencies":
									return w.projectStructureDependenciesView(cx, st)
								case "libraries":
									return w.projectStructureLibrariesView(cx, st)
								case "facets":
									return w.projectStructureFacetsView(cx, st)
								case "artifacts":
									return w.projectStructureArtifactsView(cx, st)
								case "sdks":
									return w.projectStructureSDKsView(cx, st)
								default:
									return w.projectStructureProjectView(cx, st)
								}
							}),
						},
					},
				},
			},
		},
	}

	headerBar := core.View{
		TestID: "project-structure.header",
		Style: row.Merge(core.Style{
			Height:         core.Pt(40),
			Padding:        core.Edges{Left: 16, Right: 10},
			AlignSelf:      core.AlignStretch,
			FlexShrink:     core.NoShrink,
			JustifyContent: core.JustifySpaceBetween,
		}),
		Children: []core.Node{
			core.Text{
				Role:        core.RoleHeader,
				ContentFunc: tr.ProjectStructureTitle,
				Style:       core.Style{FontWeight: ui.Semibold, FontSize: 14},
				StyleFunc:   ui.Colored(role(cx, "strong")),
			},
			iconButton(cx, "project-structure.close", tr.Close, icons.Close, 24, closeDialog),
		},
	}

	footerBar := core.View{
		TestID: "project-structure.footer",
		Style: row.Merge(core.Style{
			Height:         core.Pt(48),
			Padding:        core.Symmetric(0, 16),
			Gap:            8,
			AlignSelf:      core.AlignStretch,
			FlexShrink:     core.NoShrink,
			JustifyContent: core.JustifySpaceBetween,
		}),
		Children: []core.Node{
			core.View{
				Style: row.Merge(core.Style{FlexGrow: 1, MinWidth: core.Pt(0), Gap: 6}),
				Children: []core.Node{
					core.Dynamic(func(cx *core.Scope) core.Node {
						if errMsg := st.errorMsg.Get(); errMsg != "" {
							return core.Text{
								Content:   errMsg,
								MaxLines:  1,
								Style:     core.Style{FontSize: labelSize},
								StyleFunc: ui.Colored(role(cx, "danger")),
							}
						}
						if st.isDirty() {
							return core.Text{
								TestID:      "project-structure.dirty-indicator",
								ContentFunc: tr.ProjectStructureUnsavedChanges,
								MaxLines:    1,
								Style:       core.Style{FontSize: labelSize},
								StyleFunc:   ui.Colored(role(cx, "textMuted")),
							}
						}
						if msg := st.statusMsg.Get(); msg != "" {
							return core.Text{
								TestID:    "project-structure.status",
								Content:   msg,
								MaxLines:  1,
								Style:     core.Style{FontSize: labelSize},
								StyleFunc: ui.Colored(role(cx, "success")),
							}
						}
						return nil
					}),
				},
			},
			core.View{
				Style: row.Merge(core.Style{Gap: 8, FlexShrink: core.NoShrink}),
				Children: []core.Node{
					ui.Button{
						TestID:   "project-structure.cancel",
						TextFunc: tr.Cancel,
						Variant:  ui.ButtonOutline,
						Style:    core.Style{MinWidth: core.Pt(72)},
						OnPress:  closeDialog,
					},
					ui.Button{
						TestID:   "project-structure.apply",
						TextFunc: tr.Apply,
						Variant:  ui.ButtonOutline,
						Style:    core.Style{MinWidth: core.Pt(72)},
						Disabled: func() bool { return !st.isDirty() },
						OnPress: func() {
							_ = st.apply(tr)
						},
					},
					ui.Button{
						TestID:   "project-structure.ok",
						TextFunc: tr.Ok,
						Variant:  ui.ButtonPrimary,
						Style:    core.Style{MinWidth: core.Pt(72)},
						OnPress: func() {
							if err := st.apply(tr); err == nil {
								closeDialog()
							}
						},
					},
				},
			},
		},
	}

	return core.View{
		Style: core.Style{
			Width:      core.Pct(100),
			Height:     core.Pct(100),
			Direction:  core.Column,
			AlignItems: core.AlignStretch,
		},
		Children: []core.Node{
			headerBar,
			core.View{Style: core.Style{Height: core.Pt(1), AlignSelf: core.AlignStretch, FlexShrink: core.NoShrink}, StyleFunc: ui.Filled(role(cx, "line"))},
			core.View{
				// CRITICAL: explicit Direction: core.Row + AlignItems: core.AlignStretch so
				// sidebar and content pane stretch full height and stay top-aligned.
				Style: core.Style{
					Direction:  core.Row,
					FlexGrow:   1,
					FlexShrink: core.Shrink(1),
					MinHeight:  core.Pt(0),
					AlignItems: core.AlignStretch,
					AlignSelf:  core.AlignStretch,
				},
				Children: []core.Node{
					sidebar,
					core.View{Style: core.Style{Width: core.Pt(1), AlignSelf: core.AlignStretch, FlexShrink: core.NoShrink}, StyleFunc: ui.Filled(role(cx, "line"))},
					rightPane,
				},
			},
			core.View{Style: core.Style{Height: core.Pt(1), AlignSelf: core.AlignStretch, FlexShrink: core.NoShrink}, StyleFunc: ui.Filled(role(cx, "line"))},
			footerBar,
		},
	}
}

func psFormRow(cx *core.Scope, label func() string, hint func() string, control core.Node) core.Node {
	var right []core.Node
	right = append(right, control)
	if hint != nil {
		right = append(right, core.Text{
			ContentFunc: hint,
			Style:       core.Style{FontSize: 11, LineHeight: 15},
			StyleFunc:   ui.Colored(role(cx, "textMuted")),
		})
	}
	return core.View{
		Style: core.Style{
			Direction:  core.Row,
			Gap:        12,
			AlignItems: core.AlignStart,
			AlignSelf:  core.AlignStretch,
		},
		Children: []core.Node{
			core.Text{
				ContentFunc: label,
				Style:       core.Style{Width: core.Pt(136), FlexShrink: core.NoShrink, Padding: core.Edges{Top: 6}, FontSize: bodySize},
				StyleFunc:   ui.Colored(role(cx, "secondary")),
			},
			core.View{
				Style:    core.Style{FlexGrow: 1, MinWidth: core.Pt(0), Direction: core.Column, AlignItems: core.AlignStretch, Gap: 4},
				Children: right,
			},
		},
	}
}

func psSDKOptions(tr locales.Messages, sdks []workspace.DetectedSDK, includeInherit bool) []ui.Option[string] {
	opts := make([]ui.Option[string], 0, len(sdks)+2)
	if includeInherit {
		opts = append(opts, ui.Option[string]{Value: "", Label: tr.ProjectStructureModuleSDKInherit()})
	} else {
		opts = append(opts, ui.Option[string]{Value: "", Label: tr.ProjectStructureSDKAuto()})
		opts = append(opts, ui.Option[string]{Value: "none", Label: tr.ProjectStructureSDKNone()})
	}
	for _, sdk := range sdks {
		label := sdk.Name
		if sdk.Home != "" {
			label = fmt.Sprintf("%s (%s)", sdk.Name, sdk.KindLabel)
		}
		opts = append(opts, ui.Option[string]{Value: sdk.Key, Label: label})
	}
	return opts
}

func psLanguageLevelOptions(tr locales.Messages, detected string, forModule bool) []ui.Option[string] {
	defaultLabel := tr.ProjectStructureLanguageLevelDefault()
	if forModule {
		defaultLabel = tr.ProjectStructureLanguageLevelProject()
	} else if detected != "" {
		defaultLabel = fmt.Sprintf("%s (%s)", tr.ProjectStructureLanguageLevelDefault(), detected)
	}
	opts := []ui.Option[string]{
		{Value: "", Label: defaultLabel},
	}
	levels := []string{
		"Go 1.24", "Go 1.23", "Go 1.22",
		"Java 25", "Java 21", "Java 17", "Java 11", "Java 8",
		"Python 3.13", "Python 3.12", "Python 3.11", "Python 3.10",
		"TypeScript 5.x", "ECMAScript 2024", "Rust 2024", "Rust 2021",
	}
	if detected != "" && !slices.Contains(levels, detected) {
		opts = append(opts, ui.Option[string]{Value: detected, Label: detected})
	}
	for _, lv := range levels {
		opts = append(opts, ui.Option[string]{Value: lv, Label: lv})
	}
	return opts
}

func (w *workbench) projectStructureProjectView(cx *core.Scope, st *projectStructureState) core.Node {
	tr := locales.For(cx)

	encodingOptions := func() []ui.Option[string] {
		encs := workspace.FileEncodings()
		opts := make([]ui.Option[string], 0, len(encs))
		for _, e := range encs {
			opts = append(opts, ui.Option[string]{Value: e.ID, Label: e.Label})
		}
		return opts
	}

	lineSepOptions := func() []ui.Option[string] {
		return []ui.Option[string]{
			{Value: "Auto", Label: tr.SettingsCodeStyleAuto()},
			{Value: "LF", Label: tr.SettingsCodeStyleLF()},
			{Value: "CRLF", Label: tr.SettingsCodeStyleCRLF()},
			{Value: "CR", Label: tr.SettingsCodeStyleCR()},
		}
	}

	locationControl := core.View{
		Style: row.Merge(core.Style{Gap: 8, AlignSelf: core.AlignStretch}),
		Children: []core.Node{
			core.View{
				Style: core.Style{
					FlexGrow:       1,
					MinWidth:       core.Pt(0),
					Height:         core.Pt(30),
					Padding:        core.Symmetric(0, 10),
					CornerRadius:   5,
					BorderWidth:    1,
					JustifyContent: core.JustifyCenter,
				},
				StyleFunc: func() core.Style {
					p := cx.Palette()
					return core.Style{Background: p.Colors["raised"], BorderColor: p.Colors["fieldBorder"]}
				},
				Children: []core.Node{
					core.Text{
						TestID:    "project-structure.project.location",
						Content:   st.root,
						MaxLines:  1,
						Style:     core.Style{FontFamily: "monospace", FontSize: labelSize, TextOverflow: core.EllipsizeMiddle},
						StyleFunc: ui.Colored(role(cx, "strong")),
					},
				},
			},
			ui.Button{
				TestID:   "project-structure.project.copyPath",
				TextFunc: tr.ProjectStructureCopyPath,
				Variant:  ui.ButtonOutline,
				Size:     ui.SizeSmall,
				Disabled: func() bool { return st.root == "" },
				OnPress: func() {
					if st.root != "" {
						cx.SetClipboard(st.root)
					}
				},
			},
			ui.Button{
				TestID:   "project-structure.project.reveal",
				TextFunc: tr.ProjectStructureReveal,
				Variant:  ui.ButtonOutline,
				Size:     ui.SizeSmall,
				Disabled: func() bool { return st.root == "" },
				OnPress: func() {
					if st.root != "" {
						cx.RevealFile(st.root, func(error) {})
					}
				},
			},
		},
	}

	sdkControl := core.View{
		Style: row.Merge(core.Style{Gap: 8, AlignSelf: core.AlignStretch}),
		Children: []core.Node{
			ui.Select[string]{
				TestID:    "project-structure.project.sdk",
				LabelFunc: tr.ProjectStructureSDKLabel,
				Style:     core.Style{FlexGrow: 1, MinWidth: core.Pt(0)},
				Value:     func() string { return st.draft.Get().Config.ProjectSDK },
				OnChange: func(v string) {
					st.updateConfig(func(c *workspace.ProjectStructureConfig) { c.ProjectSDK = v })
				},
				OptionsFunc: func() []ui.Option[string] {
					return psSDKOptions(tr, st.snapshot.Get().SDKs, false)
				},
			},
			ui.Button{
				TestID:   "project-structure.project.manageSDKs",
				TextFunc: tr.ProjectStructureAddSDK,
				Variant:  ui.ButtonOutline,
				Size:     ui.SizeSmall,
				OnPress:  func() { st.section.Set("sdks") },
			},
		},
	}

	compilerOutputControl := core.View{
		Style: row.Merge(core.Style{Gap: 8, AlignSelf: core.AlignStretch}),
		Children: []core.Node{
			ui.Input{
				TestID:          "project-structure.project.compilerOutput",
				LabelFunc:       tr.ProjectStructureCompilerOutput,
				PlaceholderFunc: tr.ProjectStructureCompilerOutputPlaceholder,
				Value:           func() string { return st.draft.Get().Config.CompilerOutput },
				OnChange: func(v string) {
					st.updateConfig(func(c *workspace.ProjectStructureConfig) { c.CompilerOutput = v })
				},
				NoAutoCorrect: true,
				Style:         core.Style{FlexGrow: 1, MinWidth: core.Pt(0), Height: core.Pt(30)},
			},
			ui.Button{
				TestID:   "project-structure.project.browseOutput",
				TextFunc: tr.ProjectStructureBrowse,
				Variant:  ui.ButtonOutline,
				Size:     ui.SizeSmall,
				OnPress: func() {
					start := st.root
					cx.PickDirectories(core.PickDirectoriesOptions{Title: tr.ProjectStructureCompilerOutput(), Start: start}, func(dirs []core.Directory, err error) {
						if err != nil || len(dirs) == 0 {
							return
						}
						picked := dirs[0].Path
						if rel, rerr := filepath.Rel(st.root, picked); rerr == nil && !strings.HasPrefix(rel, "..") {
							picked = filepath.ToSlash(rel)
						}
						st.updateConfig(func(c *workspace.ProjectStructureConfig) { c.CompilerOutput = picked })
					})
				},
			},
		},
	}

	return core.View{
		TestID: "project-structure.section.project",
		Style:  core.Style{Direction: core.Column, AlignItems: core.AlignStretch, Gap: 14},
		Children: []core.Node{
			psFormRow(cx, tr.ProjectStructureName, nil, ui.Input{
				TestID:        "project-structure.project.name",
				LabelFunc:     tr.ProjectStructureName,
				Value:         func() string { return st.draft.Get().Config.DisplayName },
				OnChange:      func(v string) { st.updateConfig(func(c *workspace.ProjectStructureConfig) { c.DisplayName = v }) },
				NoAutoCorrect: true,
				Style:         core.Style{Height: core.Pt(30), AlignSelf: core.AlignStretch},
			}),
			psFormRow(cx, tr.ProjectStructureLocation, nil, locationControl),
			core.View{Style: core.Style{Height: core.Pt(1), AlignSelf: core.AlignStretch}, StyleFunc: ui.Filled(role(cx, "line"))},
			psFormRow(cx, tr.ProjectStructureSDKLabel, tr.ProjectStructureSDKHint, sdkControl),
			psFormRow(cx, tr.ProjectStructureLanguageLevel, tr.ProjectStructureLanguageLevelHint, ui.Select[string]{
				TestID:    "project-structure.project.langLevel",
				LabelFunc: tr.ProjectStructureLanguageLevel,
				Style:     core.Style{AlignSelf: core.AlignStretch},
				Value:     func() string { return st.draft.Get().Config.LanguageLevel },
				OnChange: func(v string) {
					st.updateConfig(func(c *workspace.ProjectStructureConfig) { c.LanguageLevel = v })
				},
				OptionsFunc: func() []ui.Option[string] {
					return psLanguageLevelOptions(tr, st.snapshot.Get().DetectedLangVer, false)
				},
			}),
			psFormRow(cx, tr.ProjectStructureCompilerOutput, tr.ProjectStructureCompilerOutputHint, compilerOutputControl),
			core.View{Style: core.Style{Height: core.Pt(1), AlignSelf: core.AlignStretch}, StyleFunc: ui.Filled(role(cx, "line"))},
			psFormRow(cx, tr.ProjectStructureEncoding, nil, ui.Select[string]{
				TestID:      "project-structure.project.encoding",
				LabelFunc:   tr.ProjectStructureEncoding,
				Style:       core.Style{Width: core.Pt(240)},
				Value:       func() string { return st.draft.Get().Encoding },
				OnChange:    func(v string) { st.updateDraft(func(d *projectStructureDraft) { d.Encoding = v }) },
				OptionsFunc: encodingOptions,
			}),
			psFormRow(cx, tr.ProjectStructureLineSeparator, nil, ui.Select[string]{
				TestID:      "project-structure.project.lineSeparator",
				LabelFunc:   tr.ProjectStructureLineSeparator,
				Style:       core.Style{Width: core.Pt(240)},
				Value:       func() string { return st.draft.Get().LineSeparator },
				OnChange:    func(v string) { st.updateDraft(func(d *projectStructureDraft) { d.LineSeparator = v }) },
				OptionsFunc: lineSepOptions,
			}),
		},
	}
}

func psModuleIcon(kindID string) glyph {
	switch kindID {
	case "go":
		return icons.GoMod
	case "python":
		return icons.Python
	case "maven":
		return icons.Maven
	case "gradle":
		return icons.GradleProject
	case "cmake":
		return icons.FileConfig
	default:
		return icons.Module
	}
}

func psFolderRoleBadge(cx *core.Scope, tr locales.Messages, roleVal workspace.FolderRole) core.Node {
	var label string
	var fgRole string
	switch roleVal {
	case workspace.FolderRoleSource:
		label, fgRole = tr.ProjectStructureRoleSource(), "accent"
	case workspace.FolderRoleTest:
		label, fgRole = tr.ProjectStructureRoleTest(), "success"
	case workspace.FolderRoleResources:
		label, fgRole = tr.ProjectStructureRoleResources(), "accent"
	case workspace.FolderRoleTestResources:
		label, fgRole = tr.ProjectStructureRoleTestResources(), "success"
	case workspace.FolderRoleExcluded:
		label, fgRole = tr.ProjectStructureRoleExcluded(), "warning"
	default:
		return nil
	}
	return core.View{
		Style: core.Style{
			Padding:      core.Symmetric(1, 6),
			CornerRadius: 4,
			BorderWidth:  1,
			FlexShrink:   core.NoShrink,
		},
		StyleFunc: func() core.Style {
			c := role(cx, fgRole)()
			return core.Style{BorderColor: c, Background: cx.Palette().Colors["raised"]}
		},
		Children: []core.Node{
			core.Text{Content: label, MaxLines: 1, Style: core.Style{FontSize: 10, FontWeight: ui.Medium}, StyleFunc: ui.Colored(role(cx, fgRole))},
		},
	}
}

func (w *workbench) projectStructureModulesView(cx *core.Scope, st *projectStructureState) core.Node {
	tr := locales.For(cx)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		snap := st.snapshot.Get()
		modules := snap.Modules
		if len(modules) == 0 {
			return core.Text{
				ContentFunc: tr.ProjectStructureNoModules,
				Style:       core.Style{FontSize: bodySize},
				StyleFunc:   ui.Colored(role(cx, "textMuted")),
			}
		}
		idx := st.selectedModIdx.Get()
		if idx < 0 || idx >= len(modules) {
			idx = 0
		}
		activeMod := modules[idx]

		// Left list of detected modules.
		var modRows []core.Node
		for i, m := range modules {
			i := i
			mod := m
			selected := i == idx
			modRows = append(modRows, base.Button{
				TestID: fmt.Sprintf("project-structure.module.%d", i),
				Label:  mod.Name,
				OnPress: func(core.PressEvent) {
					st.selectedModIdx.Set(i)
				},
				Style: row.Merge(core.Style{
					Gap:          8,
					Padding:      core.Symmetric(7, 8),
					CornerRadius: 6,
					Width:        core.Pct(100),
					AlignItems:   core.AlignCenter,
				}),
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
					icons.View(psModuleIcon(mod.KindID), 15, role(cx, "icon")),
					core.View{
						Style: core.Style{FlexGrow: 1, MinWidth: core.Pt(0), Direction: core.Column, AlignItems: core.AlignStart, Gap: 1},
						Children: []core.Node{
							core.Text{Content: mod.Name, MaxLines: 1, Style: core.Style{FontWeight: ui.Medium, FontSize: bodySize, TextOverflow: core.EllipsizeTail}},
							core.Text{Content: mod.Kind, MaxLines: 1, Style: core.Style{FontSize: 11, TextOverflow: core.EllipsizeTail}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
						},
					},
				},
			})
		}

		leftList := core.View{
			Style: core.Style{
				Width:        core.Pt(200),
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
			Children: modRows,
		}

		// Module sub-tabs: Sources / Paths / Dependencies.
		tabPill := func(id string, label func() string) core.Node {
			active := func() bool { return st.moduleTab.Get() == id }
			return base.Button{
				TestID:    "project-structure.module.tab." + id,
				LabelFunc: label,
				OnPress:   func(core.PressEvent) { st.moduleTab.Set(id) },
				Style:     core.Style{Padding: core.Symmetric(5, 12), CornerRadius: 5},
				StyleFunc: func() core.Style {
					p := cx.Palette()
					if active() {
						return core.Style{Background: p.Selection, Color: role(cx, "strong")()}
					}
					return core.Style{Color: role(cx, "textMuted")(), Hover: &core.Style{Background: p.Colors["treeHover"], Color: role(cx, "strong")()}}
				},
				Children: []core.Node{
					core.Text{ContentFunc: label, MaxLines: 1, Style: core.Style{FontWeight: ui.Medium, FontSize: labelSize}},
				},
			}
		}

		modHeader := core.View{
			Style: core.Style{Direction: core.Column, AlignItems: core.AlignStretch, Gap: 8},
			Children: []core.Node{
				core.View{
					Style: row.Merge(core.Style{Gap: 8, JustifyContent: core.JustifySpaceBetween, AlignSelf: core.AlignStretch}),
					Children: []core.Node{
						core.View{
							Style: row.Merge(core.Style{Gap: 6}),
							Children: []core.Node{
								icons.View(psModuleIcon(activeMod.KindID), 16, role(cx, "icon")),
								core.Text{Content: activeMod.Name, Style: core.Style{FontWeight: ui.Semibold, FontSize: 14}, StyleFunc: ui.Colored(role(cx, "strong"))},
								core.Text{Content: activeMod.Manifest, Style: core.Style{FontSize: labelSize, FontFamily: "monospace"}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
							},
						},
						core.View{
							Style: row.Merge(core.Style{Gap: 4}),
							Children: []core.Node{
								tabPill("sources", tr.ProjectStructureModuleSources),
								tabPill("paths", tr.ProjectStructureModulePaths),
								tabPill("dependencies", tr.ProjectStructureModuleDependencies),
							},
						},
					},
				},
				core.View{Style: core.Style{Height: core.Pt(1), AlignSelf: core.AlignStretch}, StyleFunc: ui.Filled(role(cx, "line"))},
			},
		}

		tabContent := core.Dynamic(func(cx *core.Scope) core.Node {
			switch st.moduleTab.Get() {
			case "paths":
				return w.projectStructureModulePathsTab(cx, st, activeMod)
			case "dependencies":
				return w.projectStructureModuleDepsTab(cx, st, activeMod)
			default:
				return w.projectStructureModuleSourcesTab(cx, st, activeMod)
			}
		})

		rightInspector := core.View{
			Style: core.Style{
				FlexGrow:   1,
				MinWidth:   core.Pt(0),
				Direction:  core.Column,
				AlignItems: core.AlignStretch,
				Gap:        12,
			},
			Children: []core.Node{modHeader, tabContent},
		}

		return core.View{
			TestID: "project-structure.section.modules",
			Style: core.Style{
				Direction:  core.Row,
				Gap:        14,
				AlignItems: core.AlignStart,
				AlignSelf:  core.AlignStretch,
			},
			Children: []core.Node{leftList, rightInspector},
		}
	})
}

func (w *workbench) projectStructureModuleSourcesTab(cx *core.Scope, st *projectStructureState, mod workspace.ProjectModule) core.Node {
	tr := locales.For(cx)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		cfg := st.draft.Get().Config
		snap := st.snapshot.Get()
		selFolder := st.selectedFolder.Get()

		markBtn := func(id string, label func() string, targetRole workspace.FolderRole) core.Node {
			return ui.Button{
				TestID:   "project-structure.mark." + id,
				TextFunc: label,
				Variant:  ui.ButtonOutline,
				Size:     ui.SizeSmall,
				Disabled: func() bool { return selFolder == "" },
				OnPress: func() {
					if selFolder == "" {
						return
					}
					st.updateConfig(func(c *workspace.ProjectStructureConfig) {
						*c = workspace.MarkProjectFolder(*c, snap.DetectedRoles, selFolder, targetRole)
					})
				},
			}
		}

		var folderNodes []core.Node
		if len(snap.Folders) == 0 {
			folderNodes = append(folderNodes, core.Text{
				ContentFunc: tr.ProjectStructureNoFolders,
				Style:       core.Style{Padding: core.All(10), FontSize: labelSize},
				StyleFunc:   ui.Colored(role(cx, "textMuted")),
			})
		} else {
			for _, f := range snap.Folders {
				folder := f
				r := workspace.EffectiveFolderRole(cfg, snap.DetectedRoles, folder.RelPath)
				selected := selFolder == folder.RelPath
				children := []core.Node{
					icons.View(icons.Folder, 14, role(cx, "textMuted")),
					core.Text{
						Content:  folder.RelPath,
						MaxLines: 1,
						Style:    core.Style{FlexGrow: 1, MinWidth: core.Pt(0), FontFamily: "monospace", FontSize: labelSize, TextOverflow: core.EllipsizeTail},
					},
				}
				if badge := psFolderRoleBadge(cx, tr, r); badge != nil {
					children = append(children, badge)
				}
				folderNodes = append(folderNodes, base.Button{
					TestID: "project-structure.folder." + strings.ReplaceAll(folder.RelPath, "/", "."),
					Label:  folder.RelPath,
					OnPress: func(core.PressEvent) {
						st.selectedFolder.Set(folder.RelPath)
					},
					Style: row.Merge(core.Style{
						Gap:          6,
						Padding:      core.Edges{Top: 4, Bottom: 4, Left: 8 + core.Points(folder.Depth*14), Right: 8},
						CornerRadius: 4,
						Width:        core.Pct(100),
						AlignItems:   core.AlignCenter,
					}),
					StyleFunc: func() core.Style {
						p := cx.Palette()
						if selected {
							return core.Style{Background: p.Selection, Color: role(cx, "strong")()}
						}
						return core.Style{Color: role(cx, "strong")(), Hover: &core.Style{Background: p.Colors["treeHover"]}}
					},
					Children: children,
				})
			}
		}

		// Extra content roots list.
		var extraRoots []core.Node
		for _, cr := range cfg.ContentRoots {
			crPath := cr
			extraRoots = append(extraRoots, core.View{
				Style: row.Merge(core.Style{Gap: 6, Padding: core.Symmetric(4, 8), CornerRadius: 4, BorderWidth: 1, AlignSelf: core.AlignStretch}),
				StyleFunc: func() core.Style {
					p := cx.Palette()
					return core.Style{Background: p.Colors["raised"], BorderColor: p.Colors["fieldBorder"]}
				},
				Children: []core.Node{
					icons.View(icons.Module, 13, role(cx, "textMuted")),
					core.Text{Content: crPath, MaxLines: 1, Style: core.Style{FlexGrow: 1, MinWidth: core.Pt(0), FontFamily: "monospace", FontSize: labelSize}},
					iconButton(cx, "", tr.ProjectStructureRemove, icons.Close, 20, func() {
						st.updateConfig(func(c *workspace.ProjectStructureConfig) {
							c.ContentRoots = slices.DeleteFunc(c.ContentRoots, func(s string) bool { return s == crPath })
						})
					}),
				},
			})
		}

		return core.View{
			Style: core.Style{Direction: core.Column, AlignItems: core.AlignStretch, Gap: 10},
			Children: append([]core.Node{
				core.View{
					Style: row.Merge(core.Style{Gap: 8, JustifyContent: core.JustifySpaceBetween, AlignSelf: core.AlignStretch}),
					Children: []core.Node{
						core.View{
							Style: row.Merge(core.Style{Gap: 6, FlexGrow: 1, MinWidth: core.Pt(0)}),
							Children: []core.Node{
								core.Text{ContentFunc: tr.ProjectStructureContentRoot, Style: core.Style{FontWeight: ui.Medium, FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
								core.Text{Content: mod.RootPath, MaxLines: 1, Style: core.Style{FlexGrow: 1, MinWidth: core.Pt(0), FontFamily: "monospace", FontSize: labelSize, TextOverflow: core.EllipsizeMiddle}, StyleFunc: ui.Colored(role(cx, "strong"))},
							},
						},
						ui.Button{
							TestID:   "project-structure.addContentRoot",
							TextFunc: tr.ProjectStructureAddContentRoot,
							Variant:  ui.ButtonOutline,
							Size:     ui.SizeSmall,
							OnPress: func() {
								cx.PickDirectories(core.PickDirectoriesOptions{Title: tr.ProjectStructureAddContentRoot(), Start: st.root}, func(dirs []core.Directory, err error) {
									if err != nil || len(dirs) == 0 {
										return
									}
									picked := dirs[0].Path
									if picked == st.root {
										return
									}
									st.updateConfig(func(c *workspace.ProjectStructureConfig) {
										if !slices.Contains(c.ContentRoots, picked) {
											c.ContentRoots = append(c.ContentRoots, picked)
										}
									})
								})
							},
						},
					},
				},
			}, append(extraRoots,
				core.View{
					Style: row.Merge(core.Style{Gap: 6, Wrap: core.Wrap, AlignSelf: core.AlignStretch}),
					Children: []core.Node{
						core.Text{ContentFunc: tr.ProjectStructureMarkAs, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
						markBtn("source", tr.ProjectStructureRoleSource, workspace.FolderRoleSource),
						markBtn("test", tr.ProjectStructureRoleTest, workspace.FolderRoleTest),
						markBtn("resources", tr.ProjectStructureRoleResources, workspace.FolderRoleResources),
						markBtn("excluded", tr.ProjectStructureRoleExcluded, workspace.FolderRoleExcluded),
						markBtn("clear", tr.ProjectStructureRoleClear, workspace.FolderRoleNone),
						ui.Button{
							TestID:   "project-structure.restoreDetected",
							TextFunc: tr.ProjectStructureRestoreDetected,
							Variant:  ui.ButtonGhost,
							Size:     ui.SizeSmall,
							OnPress: func() {
								st.updateConfig(func(c *workspace.ProjectStructureConfig) {
									*c = workspace.RestoreDetectedProjectFolders(*c)
								})
							},
						},
					},
				},
				core.Scroll{
					TestID: "project-structure.folder-list",
					Style:  core.Style{Height: core.Pt(210), BorderWidth: 1, CornerRadius: 6, AlignSelf: core.AlignStretch},
					StyleFunc: func() core.Style {
						p := cx.Palette()
						return core.Style{Background: p.Surface, BorderColor: p.Colors["fieldBorder"]}
					},
					Children: []core.Node{
						core.View{
							Style:    core.Style{Direction: core.Column, AlignItems: core.AlignStretch, Padding: core.All(4), Gap: 2},
							Children: folderNodes,
						},
					},
				},
				psFormRow(cx, tr.ProjectStructureExcludeFiles, tr.ProjectStructureExcludeFilesHint, ui.Input{
					TestID:        "project-structure.excludeFiles",
					LabelFunc:     tr.ProjectStructureExcludeFiles,
					Placeholder:   "*.log;tmp*",
					Value:         func() string { return st.draft.Get().Config.ExcludeFiles },
					OnChange:      func(v string) { st.updateConfig(func(c *workspace.ProjectStructureConfig) { c.ExcludeFiles = v }) },
					NoAutoCorrect: true,
					Style:         core.Style{Height: core.Pt(28), AlignSelf: core.AlignStretch},
				}),
			)...),
		}
	})
}

func (w *workbench) projectStructureModulePathsTab(cx *core.Scope, st *projectStructureState, mod workspace.ProjectModule) core.Node {
	tr := locales.For(cx)
	modKey := mod.Key
	readMod := func() workspace.ModuleStructureConfig {
		if m, ok := st.draft.Get().Config.Modules[modKey]; ok {
			return m
		}
		return workspace.ModuleStructureConfig{}
	}
	updateMod := func(fn func(*workspace.ModuleStructureConfig)) {
		st.updateConfig(func(c *workspace.ProjectStructureConfig) {
			if c.Modules == nil {
				c.Modules = map[string]workspace.ModuleStructureConfig{}
			}
			m := c.Modules[modKey]
			fn(&m)
			c.Modules[modKey] = m
		})
	}
	return core.View{
		TestID: "project-structure.module.paths",
		Style:  core.Style{Direction: core.Column, AlignItems: core.AlignStretch, Gap: 12},
		Children: []core.Node{
			psFormRow(cx, tr.ProjectStructureModuleSDK, nil, ui.Select[string]{
				TestID:    "project-structure.module.sdk",
				LabelFunc: tr.ProjectStructureModuleSDK,
				Style:     core.Style{AlignSelf: core.AlignStretch},
				Value:     func() string { return readMod().SDK },
				OnChange:  func(v string) { updateMod(func(m *workspace.ModuleStructureConfig) { m.SDK = v }) },
				OptionsFunc: func() []ui.Option[string] {
					return psSDKOptions(tr, st.snapshot.Get().SDKs, true)
				},
			}),
			psFormRow(cx, tr.ProjectStructureLanguageLevel, nil, ui.Select[string]{
				TestID:    "project-structure.module.langLevel",
				LabelFunc: tr.ProjectStructureLanguageLevel,
				Style:     core.Style{AlignSelf: core.AlignStretch},
				Value:     func() string { return readMod().LanguageLevel },
				OnChange:  func(v string) { updateMod(func(m *workspace.ModuleStructureConfig) { m.LanguageLevel = v }) },
				OptionsFunc: func() []ui.Option[string] {
					return psLanguageLevelOptions(tr, mod.LanguageVer, true)
				},
			}),
			psFormRow(cx, tr.ProjectStructureModuleOutputPath, nil, ui.Input{
				TestID:        "project-structure.module.outputPath",
				LabelFunc:     tr.ProjectStructureModuleOutputPath,
				Placeholder:   "out/production",
				Value:         func() string { return readMod().OutputPath },
				OnChange:      func(v string) { updateMod(func(m *workspace.ModuleStructureConfig) { m.OutputPath = v }) },
				NoAutoCorrect: true,
				Style:         core.Style{Height: core.Pt(28), AlignSelf: core.AlignStretch},
			}),
			psFormRow(cx, tr.ProjectStructureModuleTestOutputPath, nil, ui.Input{
				TestID:        "project-structure.module.testOutputPath",
				LabelFunc:     tr.ProjectStructureModuleTestOutputPath,
				Placeholder:   "out/test",
				Value:         func() string { return readMod().TestOutputPath },
				OnChange:      func(v string) { updateMod(func(m *workspace.ModuleStructureConfig) { m.TestOutputPath = v }) },
				NoAutoCorrect: true,
				Style:         core.Style{Height: core.Pt(28), AlignSelf: core.AlignStretch},
			}),
			psFormRow(cx, tr.ProjectStructureModuleWorkingDir, nil, ui.Input{
				TestID:        "project-structure.module.workingDir",
				LabelFunc:     tr.ProjectStructureModuleWorkingDir,
				Placeholder:   mod.RootPath,
				Value:         func() string { return readMod().WorkingDir },
				OnChange:      func(v string) { updateMod(func(m *workspace.ModuleStructureConfig) { m.WorkingDir = v }) },
				NoAutoCorrect: true,
				Style:         core.Style{Height: core.Pt(28), AlignSelf: core.AlignStretch},
			}),
		},
	}
}

func (w *workbench) projectStructureModuleDepsTab(cx *core.Scope, st *projectStructureState, mod workspace.ProjectModule) core.Node {
	tr := locales.For(cx)
	if len(mod.Dependencies) == 0 {
		return core.Text{
			TestID:      "project-structure.module.noDeps",
			ContentFunc: tr.ProjectStructureNoModuleDeps,
			Style:       core.Style{FontSize: bodySize},
			StyleFunc:   ui.Colored(role(cx, "textMuted")),
		}
	}
	rows := []core.Node{
		core.View{
			Style: row.Merge(core.Style{Gap: 8, Padding: core.Symmetric(6, 10), Borders: core.Edges{Bottom: 1}, AlignSelf: core.AlignStretch}),
			StyleFunc: func() core.Style {
				p := cx.Palette()
				return core.Style{Background: p.Colors["raised"], BorderColor: p.Colors["fieldBorder"]}
			},
			Children: []core.Node{
				core.Text{ContentFunc: tr.ProjectStructureDepName, Style: core.Style{FlexGrow: 1, FontWeight: ui.Semibold, FontSize: labelSize}},
				core.Text{ContentFunc: tr.ProjectStructureDepVersion, Style: core.Style{Width: core.Pt(110), FontWeight: ui.Semibold, FontSize: labelSize}},
				core.Text{ContentFunc: tr.ProjectStructureDepScope, Style: core.Style{Width: core.Pt(78), FontWeight: ui.Semibold, FontSize: labelSize}},
			},
		},
	}
	for _, dep := range mod.Dependencies {
		rows = append(rows, core.View{
			Style: row.Merge(core.Style{Gap: 8, Padding: core.Symmetric(5, 10), AlignSelf: core.AlignStretch}),
			Children: []core.Node{
				core.Text{Content: dep.Name, MaxLines: 1, Style: core.Style{FlexGrow: 1, MinWidth: core.Pt(0), FontFamily: "monospace", FontSize: labelSize, TextOverflow: core.EllipsizeTail}},
				core.Text{Content: dep.Version, MaxLines: 1, Style: core.Style{Width: core.Pt(110), FontFamily: "monospace", FontSize: labelSize, TextOverflow: core.EllipsizeTail}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
				core.Text{Content: psScopeLabel(tr, dep.Scope), MaxLines: 1, Style: core.Style{Width: core.Pt(78), FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
			},
		})
	}
	return core.View{
		TestID: "project-structure.module.deps",
		Style:  core.Style{BorderWidth: 1, CornerRadius: 6, Overflow: core.Hidden, Direction: core.Column, AlignItems: core.AlignStretch},
		StyleFunc: func() core.Style {
			p := cx.Palette()
			return core.Style{Background: p.Surface, BorderColor: p.Colors["fieldBorder"]}
		},
		Children: rows,
	}
}

func psScopeLabel(tr locales.Messages, scope string) string {
	switch strings.ToLower(strings.TrimSpace(scope)) {
	case "test":
		return tr.ProjectStructureScopeTest()
	case "runtime":
		return tr.ProjectStructureScopeRuntime()
	case "provided":
		return tr.ProjectStructureScopeProvided()
	default:
		return tr.ProjectStructureScopeCompile()
	}
}
