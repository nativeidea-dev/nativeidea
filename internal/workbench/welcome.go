package workbench

import (
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const welcomeOpenShortcut = "alt+shift+mod+o"

func welcomeSidebarWidth(width core.Points) core.Points {
	if width <= 560 {
		return 160
	}
	return 240
}

func welcomeRecentSidebarWidth(width core.Points) core.Points {
	switch {
	case width <= 560:
		return 180
	case width <= 840:
		return 260
	default:
		return 316
	}
}

func (w *workbench) welcome(cx *core.Scope) core.Node {
	custom := core.NewSignal(cx, false)
	dragging := core.NewSignal(cx, false)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		cx.Env().Language()
		return core.Func(func(cx *core.Scope) core.Node { return w.welcomeView(cx, custom, dragging) })
	})
}

func (w *workbench) welcomeBrandHeader(cx *core.Scope, iconSize core.Points, padding core.Edges, borderBottom bool, trailing core.Node) core.Node {
	brand := []core.Node{
		core.Text{Content: "NativeIDEA", MaxLines: 1,
			Style: core.Style{FontWeight: ui.Semibold, LineHeight: 18},
			StyleFunc: func() core.Style {
				return w.interfaceStyle(bodySize).Merge(core.Style{Color: role(cx, "strong")()})
			}},
	}
	if version := w.appVersion; version != "" {
		brand = append(brand, core.Text{Content: version, MaxLines: 1,
			Style: core.Style{LineHeight: 16},
			StyleFunc: func() core.Style {
				return w.interfaceStyle(labelSize).Merge(core.Style{Color: role(cx, "textMuted")()})
			}})
	}
	children := []core.Node{
		core.View{Style: core.Style{FlexShrink: core.NoShrink}, Children: []core.Node{icons.View(icons.WelcomeMark, iconSize, nil)}},
		core.View{Style: core.Style{MinWidth: core.Pt(0), FlexShrink: core.Shrink(1), Gap: 1}, Children: brand},
	}
	if trailing != nil {
		children = append(children, core.View{Style: fill}, trailing)
	}
	style := row.Merge(core.Style{Gap: 10, Padding: padding, FlexShrink: core.NoShrink})
	if borderBottom {
		style.Borders = core.Edges{Bottom: 1}
	}
	return core.View{
		TestID: "welcome-brand",
		Style:  style,
		StyleFunc: func() core.Style {
			if borderBottom {
				return core.Style{BorderColor: role(cx, "line")()}
			}
			return core.Style{}
		},
		Children: children,
	}
}

func (w *workbench) welcomeDropOverlay(cx *core.Scope, dragging *core.Signal[bool]) core.Node {
	tr := locales.For(cx)
	return core.Show{When: dragging.Get, Then: func(cx *core.Scope) core.Node {
		return core.View{TestID: "welcome-drop", Role: core.RoleStatus, Style: row.Merge(center).Merge(core.Style{
			Position: core.Absolute, Top: core.Pt(8), Left: core.Pt(8), Bottom: core.Pt(8), Right: core.Pt(8), Gap: 8,
			BorderWidth: 2, CornerRadius: 10, Padding: core.All(12), PointerEvents: core.PointerEventsNone,
		}), StyleFunc: func() core.Style {
			return core.Style{Background: role(cx, "surface")().Faded(.9), BorderColor: cx.Palette().Accent}
		},
			Children: []core.Node{icons.View(icons.OpenFolder, 20, ui.Inherited), core.Text{ContentFunc: tr.WelcomeDropHint, Style: fill}}}
	}}
}

func (w *workbench) welcomeView(cx *core.Scope, custom, dragging *core.Signal[bool]) core.Node {
	tr := locales.For(cx)
	nav := func(id string, label func() string, customPage, unavailable bool) core.Node {
		return base.Button{TestID: id, LabelFunc: label, Disabled: func() bool { return unavailable },
			Selected: func() bool { return !unavailable && custom.Get() == customPage }, OnPress: func(core.PressEvent) { custom.Set(customPage) },
			Style: core.Style{Height: core.Pt(34), Padding: core.Symmetric(0, 16), JustifyContent: core.JustifyCenter},
			StyleFunc: func() core.Style {
				s := hoverStyle(cx)
				s.Color = role(cx, "strong")()
				s.Hover = &core.Style{Background: role(cx, "treeHover")()}
				s.AriaSelected = &core.Style{Background: cx.Palette().Selection}
				return s
			}, Children: []core.Node{core.Text{ContentFunc: label}}}
	}
	return core.View{TestID: "welcome", Style: fill, StyleFunc: ui.Filled(role(cx, "raised")),
		OnFileDragEnter: func() { dragging.Set(true) }, OnFileDragLeave: func() { dragging.Set(false) },
		OnFileDrop: func(uris []string) { dragging.Set(false); w.openDroppedPaths(uris) }, Children: []core.Node{
			w.titlebar(cx, core.Text{ContentFunc: tr.Welcome,
				Style: core.Style{Margin: core.Edges{Left: 6}, FontWeight: ui.Semibold}, StyleFunc: ui.Colored(role(cx, "strong"))}),
			core.Show{
				When: func() bool { return len(w.recent.Get()) > 0 },
				Then: func(cx *core.Scope) core.Node {
					return core.View{Style: fill.Merge(core.Style{Direction: core.Row}), Children: []core.Node{
						core.View{TestID: "welcome-sidebar", StyleFunc: func() core.Style {
							width := welcomeRecentSidebarWidth(cx.Env().Window().Width)
							return core.Style{Width: core.Pt(width), FlexShrink: core.NoShrink,
								Borders: core.Edges{Right: 1}, BorderColor: role(cx, "line")()}
						}, Children: []core.Node{
							w.welcomeBrandHeader(cx, 32, core.Edges{Top: 12, Right: 10, Bottom: 12, Left: 14}, true,
								w.welcomeManageMenu(cx, core.PlaceBottom, core.AlignEnd)),
							w.recentPage(cx),
						}},
						core.View{TestID: "welcome-content", Role: core.RoleRegion, LabelFunc: tr.Projects,
							Style: fill.Merge(core.Style{Position: core.Relative}), StyleFunc: ui.Filled(role(cx, "surface")),
							Children: []core.Node{
								notice(cx, "folder-error", w.folderError),
								w.landingWithQuickBar(cx, true),
								w.welcomeDropOverlay(cx, dragging),
							}},
					}}
				},
				Else: func(cx *core.Scope) core.Node {
					manage := w.welcomeManageMenu(cx, core.PlaceTop, core.AlignStart)
					return core.View{Style: fill.Merge(core.Style{Direction: core.Row}), Children: []core.Node{
						core.View{TestID: "welcome-sidebar", StyleFunc: func() core.Style {
							width := welcomeSidebarWidth(cx.Env().Window().Width)
							return core.Style{Width: core.Pt(width), FlexShrink: core.NoShrink, Padding: core.Edges{Top: 28, Bottom: 14},
								Borders: core.Edges{Right: 1}, BorderColor: role(cx, "line")()}
						}, Children: []core.Node{
							w.welcomeBrandHeader(cx, 40, core.Edges{Left: 18, Right: 18, Bottom: 20}, false, nil),
							nav("welcome.projects", tr.Projects, false, false),
							nav("welcome.customize", tr.Customize, true, false),
							base.Button{TestID: "welcome.plugins", LabelFunc: tr.WelcomePlugins,
								OnPress: func(core.PressEvent) { w.showSettingsPage(fileIconThemesPage) },
								Style:   core.Style{Height: core.Pt(34), Padding: core.Symmetric(0, 16), JustifyContent: core.JustifyCenter},
								StyleFunc: func() core.Style {
									s := hoverStyle(cx)
									s.Color = role(cx, "strong")()
									s.Hover = &core.Style{Background: role(cx, "treeHover")()}
									return s
								}, Children: []core.Node{core.Text{ContentFunc: tr.WelcomePlugins}}},
							core.View{Style: fill},
							core.View{Style: core.Style{Padding: core.Symmetric(0, 16), AlignItems: core.AlignStart}, Children: []core.Node{manage}},
						}},
						core.View{TestID: "welcome-content", Role: core.RoleRegion, LabelFunc: func() string {
							if custom.Get() {
								return tr.Customize()
							}
							return tr.Projects()
						}, Style: fill.Merge(core.Style{Position: core.Relative}), StyleFunc: ui.Filled(role(cx, "surface")), Children: []core.Node{
							notice(cx, "folder-error", w.folderError),
							core.Show{When: custom.Get, Then: w.customizePage, Else: w.landing},
							w.welcomeDropOverlay(cx, dragging),
						}},
					}}
				},
			},
		}}
}

func welcomeOpenKeyLabel(cx *core.Scope) string {
	if cx.Env().OS() == core.OSMacOS {
		return "⌥⇧⌘O"
	}
	return cx.KeyLabel("mod+o")
}

func (w *workbench) landing(cx *core.Scope) core.Node {
	return w.landingWithQuickBar(cx, false)
}

func (w *workbench) landingWithQuickBar(cx *core.Scope, showQuickBar bool) core.Node {
	tr := locales.For(cx)
	height := core.NewSignal(cx, core.Points(0))
	bottomPad := core.Points(40)
	if showQuickBar {
		bottomPad = 12
	}
	hero := core.Scroll{Style: fill, OnLayout: func(bounds core.Bounds) { height.Set(bounds.Size.Height) },
		Children: []core.Node{core.View{Style: core.Style{AlignItems: core.AlignCenter, Gap: 12,
			Padding: core.Edges{Top: 16, Left: 16, Right: 16, Bottom: bottomPad}}, StyleFunc: func() core.Style {
			return core.Style{MinHeight: core.Pt(height.Get())}
		}, Children: []core.Node{
			core.View{Style: fill},
			core.Text{TestID: "welcome-title", Role: core.RoleHeader, ContentFunc: tr.Welcome,
				Style: core.Style{FontWeight: ui.Semibold, TextAlign: core.TextAlignCenter}, StyleFunc: func() core.Style {
					return w.interfaceStyle(18).Merge(core.Style{Color: role(cx, "strong")()})
				}},
			core.Text{ContentFunc: tr.WelcomeHint, Style: core.Style{LineHeight: 20, TextAlign: core.TextAlignCenter},
				StyleFunc: ui.Colored(role(cx, "textMuted"))},
			core.View{TestID: "welcome-actions", Role: core.RoleGroup, Label: tr.WelcomeProjectActions(),
				Style: row.Merge(core.Style{AlignItems: core.AlignStart, Gap: 16, Wrap: core.Wrap,
					JustifyContent: core.JustifyCenter, Margin: core.Edges{Top: 16}}),
				StyleFunc: func() core.Style {
					// Use a 24pt column gap at standard widths; tighten slightly at
					// intermediate widths so all 6 buttons stay on a single horizontal row.
					winW := cx.Env().Window().Width
					contentW := winW - welcomeSidebarWidth(winW) - 32
					colGap := core.Points(24)
					if contentW < 760 && contentW >= 620 {
						colGap = 14
					}
					return core.Style{ColumnGap: colGap}
				}, Children: []core.Node{
					w.welcomeProjectButton(cx, lightNewFileID, tr.WelcomeNewFile, icons.NewFile, false),
					w.welcomeProjectButton(cx, newProjectID, tr.WelcomeNewProject, icons.Plus, false),
					w.welcomeProjectButton(cx, "project.openFolder", tr.OpenAction, icons.OpenFolder, false),
					w.welcomeProjectButton(cx, lightOpenFileID, tr.WelcomeOpenFile, icons.FileText, false),
					w.welcomeProjectButton(cx, cloneProjectID, tr.WelcomeCloneRepository, icons.Branch, false),
					w.welcomeProjectButton(cx, "welcome.remote", tr.WelcomeRemoteDevelopment, icons.Remote, false),
				}},
			core.View{Style: row.Merge(core.Style{Gap: 8, Margin: core.Edges{Top: 8}}), Children: []core.Node{
				core.Text{ContentFunc: tr.WelcomeOpenFolderHint, Style: core.Style{LineHeight: 18}, StyleFunc: ui.Colored(role(cx, "faint"))},
				core.Text{Content: welcomeOpenKeyLabel(cx), Style: core.Style{FontSize: labelSize, LetterSpacingEm: .02},
					StyleFunc: ui.Colored(role(cx, "textMuted"))},
			}},
			core.View{Style: fill},
		}}}}
	if !showQuickBar {
		return hero
	}
	return core.View{Style: fill, Children: []core.Node{hero, w.welcomeQuickBar(cx)}}
}

func (w *workbench) welcomeProjectButton(cx *core.Scope, id string, label func() string, icon glyph, unavailable bool) core.Node {
	b := base.Button{TestID: id, LabelFunc: label, Disabled: func() bool { return unavailable },
		Style: core.Style{FlexShrink: core.NoShrink, AlignItems: core.AlignCenter, Gap: 8, Group: "welcome-action"},
		StyleFunc: func() core.Style {
			winW := cx.Env().Window().Width
			contentW := winW - welcomeSidebarWidth(winW) - 32
			cardW := core.Points(104)
			if contentW < 760 && contentW >= 620 {
				cardW = 92
			}
			return core.Style{Width: core.Pt(cardW), Color: cx.Palette().Text, Disabled: &core.Style{Color: role(cx, "faint")()}}
		},
		Children: []core.Node{
			core.View{Style: center.Merge(core.Style{Width: core.Pt(48), Height: core.Pt(48), CornerRadius: 10, BorderWidth: 1}),
				StyleFunc: func() core.Style {
					p := cx.Palette()
					return core.Style{Background: role(cx, "raised")(), BorderColor: p.Border,
						GroupStyle: &core.GroupStyle{Name: "welcome-action",
							Hover:        &core.Style{Background: ui.Mix(role(cx, "raised")(), p.Text, .07)},
							FocusVisible: &core.Style{OutlineWidth: 2, OutlineOffset: 1, OutlineColor: p.Focus}}}
				},
				Children: []core.Node{icons.View(icon, 20, func() core.Color {
					if unavailable {
						return role(cx, "faint")()
					}
					return role(cx, "icon")()
				})}},
			core.Text{ContentFunc: label, Style: core.Style{TextAlign: core.TextAlignCenter, LineHeight: 18}},
		},
	}
	if !unavailable {
		actionID := id
		if id == "welcome.remote" {
			actionID = "remote.connect"
		}
		b.OnPress = func(core.PressEvent) { w.runAction(actionID) }
	}
	return b
}
