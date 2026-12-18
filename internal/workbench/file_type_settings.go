package workbench

import (
	"slices"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/filetypes"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func recognizedFileTypes(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	filter, choice := core.NewSignal(cx, ""), core.NewSignal(cx, "")
	shown := core.NewMemoFunc(cx, func() []filetypes.Language { return filterFileTypes(d.fileTypes.Get(), filter.Get()) }, nil)
	selected := core.NewMemo(cx, func() string {
		list := shown.Get()
		if len(list) == 0 {
			return ""
		}
		id := choice.Get()
		if slices.ContainsFunc(list, func(language filetypes.Language) bool { return language.ID == id }) {
			return id
		}
		return list[0].ID
	})
	return base.ResizablePanelGroup{Axis: base.Horizontal, TestID: "settings.recognized", HandleLabel: tr.ResizeFileTypes(),
		Style: core.Style{Height: core.Pt(285)}, Panels: []base.ResizablePanel{
			{MinSize: 130, Size: func() core.Points { return 195 }, Children: []core.Node{
				core.View{Style: fill.Merge(core.Style{Gap: 6}), Children: []core.Node{
					ui.Input{TestID: "settings.filetype.filter", Label: tr.FilterFileTypes(), Placeholder: tr.FilterFileTypes(),
						Value: filter.Get, OnChange: filter.Set},
					core.View{Role: core.RoleListbox, Label: tr.RecognizedFileTypes(), Style: fill.Merge(core.Style{Overflow: core.Hidden, MinHeight: core.Pt(0)}), Children: []core.Node{
						core.List{
							Style:         fill,
							EstimatedSize: 26,
							Count:         func() int { return len(shown.Get()) },
							Key: func(i int) any {
								list := shown.Get()
								if i < 0 || i >= len(list) {
									return i
								}
								return list[i].ID
							},
							Row: func(cx *core.Scope, listRow core.ListRow) core.Node {
								lang := func() filetypes.Language {
									list := shown.Get()
									i := listRow.Index()
									if i < 0 || i >= len(list) {
										return filetypes.Language{}
									}
									return list[i]
								}
								isSelected := core.NewMemo(cx, func() bool { return selected.Get() == lang().ID })
								return base.Button{TestID: "settings.filetype.language", Role: core.RoleOption, LabelFunc: func() string { return lang().Name },
									Selected: isSelected.Get,
									Style:    row.Merge(core.Style{Height: core.Pt(26), Padding: core.Symmetric(4, 6), Gap: 6, CornerRadius: 4}),
									StyleFunc: func() core.Style {
										s := hoverStyle(cx)
										if isSelected.Get() {
											s.Background = cx.Palette().Colors["inactiveRow"]
										}
										return s
									}, OnPress: func(core.PressEvent) { choice.Set(lang().ID) },
									Children: []core.Node{
										icons.ViewOf(func() icons.Name { return icons.File(lang().SampleName()) }, 16, ui.Inherited),
										core.Text{ContentFunc: func() string { return lang().Name }, MaxLines: 1},
									}}
							},
						},
					}},
				}},
			}},
			{MinSize: 180, Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
				if id := selected.Get(); id != "" {
					return fileTypePatterns(cx, d, filetypes.ByID(id))
				}
				return nil
			})}},
		}}
}

func fileTypePatterns(cx *core.Scope, d *settingsDialog, language filetypes.Language) core.Node {
	tr, id := locales.For(cx), language.ID
	return core.Scroll{Style: fill, Children: []core.Node{
		core.View{Style: core.Style{Gap: 8, Padding: core.Edges{Left: 6}}, Children: []core.Node{
			filePatternList(cx, d, "settings.filetype.pattern", tr.FileNamePatterns(), "*.ext",
				func() []string { return d.fileTypes.Get().Patterns(id) },
				func(next []string) {
					current := d.fileTypes.Get()
					before := current.Patterns(id)
					for _, pattern := range before {
						if !slices.Contains(next, pattern) {
							current = current.WithoutPattern(id, pattern)
						}
					}
					for _, pattern := range next {
						if !slices.Contains(before, pattern) {
							current = current.WithPattern(id, pattern)
						}
					}
					d.fileTypes.Set(current)
				}),
			filePatternList(cx, d, "settings.filetype.hashbang", tr.HashbangPatterns(), tr.Interpreter(),
				func() []string { return d.fileTypes.Get().Associations[id].Hashbangs },
				func(next []string) { d.fileTypes.Set(d.fileTypes.Get().WithHashbangs(id, next)) }),
			core.Show{When: func() bool { return language.FirstLine != "" }, Then: func(*core.Scope) core.Node {
				return core.Text{Content: tr.RecognizedFirstLine(language.FirstLine), Style: core.Style{FontSize: labelSize}}
			}},
		}},
	}}
}
