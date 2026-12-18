package workbench

import (
	"path/filepath"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func projectWizardInput(cx *core.Scope, id string, label func() string, value func() string, change func(string)) core.Input {
	return core.Input{TestID: id, LabelFunc: label, Value: value, OnChange: change, NoAutoCorrect: true,
		Style:     core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 8), CornerRadius: 4, BorderWidth: 1, MinWidth: core.Pt(0)},
		StyleFunc: func() core.Style { return settingsFieldStyle(cx) }}
}

func (w *workbench) projectWizardSplit(cx *core.Scope, d *projectWizard, width, height func() core.Points, submit func()) core.Node {
	tr := locales.For(cx)
	sidebar := core.NewHolder(cx, func(cx *core.Scope) core.Node { return w.projectWizardSidebar(cx, d) })
	form := core.NewHolder(cx, func(cx *core.Scope) core.Node { return w.projectWizardForm(cx, d, submit) })
	stacked := core.NewMemo(cx, func() bool { return width()-2 < 580 })
	ratios := core.NewSignal(cx, w.newProjectPreferences.Get().Split)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		axis, orientation := base.Horizontal, 0
		minimum := core.Points(148)
		length := func() core.Points { return width() - 2 }
		if stacked.Get() {
			axis, orientation = base.Vertical, 1
			length = func() core.Points { return max(0, height()-84) }
			minimum = length() * .28
		}
		maximum := length() * .45
		size := func() core.Points {
			ratio := ratios.Get()[orientation]
			if ratio == 0 {
				ratio = .25
			}
			return min(length()*.45, max(minimum, length()*core.Points(ratio)))
		}
		return base.ResizablePanelGroup{TestID: "new-project.split", Axis: axis, Style: fill,
			HandleLabel: tr.NewProjectGenerators(), HandleStyleFunc: func() core.Style {
				return core.Style{Background: role(cx, "line")()}
			}, OnResize: func(sizes []core.Points) {
				if len(sizes) != 2 || sizes[0]+sizes[1] == 0 {
					return
				}
				next := ratios.Get()
				next[orientation] = float32(sizes[0] / (sizes[0] + sizes[1]))
				ratios.Set(next)
				w.storeSetting(w.newProjectPreferences.Update(func(p projectWizardPreferences) projectWizardPreferences {
					p.Split = next
					return p
				}))
			},
			Panels: []base.ResizablePanel{
				{TestID: "new-project.sidebar", Size: size, MinSize: minimum, MaxSize: maximum, Children: []core.Node{sidebar.Place()}},
				{TestID: "new-project.form-panel", MinSize: 100, Children: []core.Node{form.Place()}},
			}}
	})
}

func (w *workbench) projectWizardSidebar(cx *core.Scope, d *projectWizard) core.Node {
	tr := locales.For(cx)
	query := core.NewSignal(cx, "")
	options := make(map[workspace.ProjectTemplate]*core.Ref)
	search := projectWizardInput(cx, "new-project.search", tr.NewProjectSearchGenerators, query.Get, query.Set)
	search.Role, search.PlaceholderFunc = core.RoleSearchField, tr.NewProjectSearch
	search.Style.Margin = core.All(8)
	return core.View{Style: fill, StyleFunc: ui.Filled(role(cx, "surface")), Children: []core.Node{
		search,
		core.Scroll{TestID: "new-project.generators", Role: core.RoleListbox, LabelFunc: tr.NewProjectGenerators,
			Style: fill, OnLayout: func(core.Bounds) {
				cx.Post(func() {
					if active := options[d.selected.Get()]; active != nil {
						active.Reveal(core.RevealOptions{Vertical: core.ScrollAlignNearest})
					}
				})
			}, Children: []core.Node{
				core.View{Style: core.Style{Padding: core.Edges{Left: 4, Right: 14, Bottom: 8}}, Children: []core.Node{
					core.Each(func() []generatorGroup { return filterProjectGenerators(tr, query.Get()) }, func(g generatorGroup) string { return g.name },
						func(cx *core.Scope, group func() generatorGroup, _ func() int) core.Node {
							return core.View{Role: core.RoleGroup, LabelFunc: func() string { return group().label(tr) }, Children: []core.Node{
								core.Text{ContentFunc: func() string { return group().label(tr) },
									Style: core.Style{Padding: core.Edges{Top: 8, Left: 8, Right: 8, Bottom: 4}, FontWeight: ui.Semibold},
									StyleFunc: func() core.Style {
										style := w.textStyle(labelSize)
										return style.Merge(core.Style{LineHeight: style.FontSize * 1.4, Color: role(cx, "textMuted")()})
									}},
								core.Each(func() []projectGenerator { return group().generators }, func(g projectGenerator) workspace.ProjectTemplate { return g.id },
									func(cx *core.Scope, item func() projectGenerator, _ func() int) core.Node {
										g := item()
										label := func() string { return g.label(tr) }
										ref := new(core.Ref)
										options[g.id] = ref
										cx.Cleanup(func() {
											if options[g.id] == ref {
												delete(options, g.id)
											}
										})
										return base.Button{TestID: "new-project.template." + string(g.id), Ref: ref, Role: core.RoleOption, LabelFunc: label,
											Selected: func() bool { return d.selected.Get() == g.id }, OnPress: func(core.PressEvent) { d.selected.Set(g.id) },
											Style: row.Merge(core.Style{Gap: 8, Padding: core.Symmetric(0, 8), CornerRadius: 4}),
											StyleFunc: func() core.Style {
												style := hoverStyle(cx).Merge(core.Style{Height: core.Pt(w.metrics().row), Color: cx.Palette().Text,
													FocusVisible: &core.Style{OutlineWidth: 2, OutlineOffset: -2, OutlineColor: cx.Palette().Focus}})
												if d.selected.Get() == g.id {
													style.Background, style.Color = cx.Palette().Selection, role(cx, "strong")()
													style.Hover = &core.Style{Background: style.Background, Color: style.Color}
												}
												return style
											},
											Children: []core.Node{icons.View(g.icon, 16, ui.Inherited), core.Text{ContentFunc: label, MaxLines: 1, Style: fill}}}
									}),
							}}
						}),
				}},
			}},
	}}
}

func (w *workbench) projectWizardForm(cx *core.Scope, d *projectWizard, submit func()) core.Node {
	tr := locales.For(cx)
	isGo := func() bool { return d.selected.Get() == workspace.GoProjectTemplate }
	name := projectWizardInput(cx, "new-project.name", tr.NewProjectNameLabel, d.name.Get, func(value string) {
		d.nameEdited.Set(true)
		d.name.Set(value)
	})
	name.AutoFocus, name.SubmitBehavior = true, core.SubmitBehaviorSubmit
	name.OnSubmit = func(string) { submit() }
	name.Invalid = func() bool { return d.targetError(tr) != "" }
	location := projectWizardInput(cx, "new-project.parent", tr.NewProjectLocationLabel, d.location.Get, d.location.Set)
	location.Style = fill.Merge(core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 8)})
	location.StyleFunc = nil
	location.SubmitBehavior, location.OnSubmit = core.SubmitBehaviorSubmit, func(string) { submit() }
	browse := iconButton(cx, "new-project.browse", tr.RunBrowse, icons.OpenFolder, 20, func() {
		cx.PickDirectories(core.PickDirectoriesOptions{Title: tr.NewProjectLocation(), Start: d.location.Get()}, func(dirs []core.Directory, err error) {
			if w.newProject == d && d.job.Get() == nil && err == nil && len(dirs) > 0 {
				d.location.Set(dirs[0].Path)
			}
		})
	})
	browse.Children = []core.Node{icons.View(icons.OpenFolder, 16, ui.Inherited)}
	locationBox := core.View{Style: row.Merge(core.Style{Padding: core.Edges{Right: 4}, BorderWidth: 1, CornerRadius: 4, Height: core.Pt(28)}),
		StyleFunc: func() core.Style {
			style := settingsFieldStyle(cx)
			style.FocusWithin = &core.Style{BorderColor: cx.Palette().Focus, OutlineColor: cx.Palette().Focus, OutlineWidth: 1}
			return style
		}, Children: []core.Node{location, browse}}
	git := welcomeCheckbox(cx, "new-project.git", tr.NewProjectCreateGit, d.git.Get, d.git.Set)
	git.Style = git.Style.Merge(core.Style{MinHeight: core.Pt(18), AlignSelf: core.AlignStart})
	module := projectWizardInput(cx, "new-project.module", tr.NewProjectModuleLabel, d.modulePath, func(value string) {
		d.moduleEdited.Set(true)
		d.module.Set(value)
	})
	module.Style.Width, module.Style.MaxWidth = core.Pt(206), core.Pct(100)
	module.SubmitBehavior, module.OnSubmit = core.SubmitBehaviorSubmit, func(string) { submit() }
	module.Invalid = func() bool { return strings.TrimSpace(d.modulePath()) == "" }

	width := core.NewSignal(cx, core.Points(640))
	labelWidth := func() core.Points {
		style := w.textStyle(bodySize)
		font := core.Font{Family: style.FontFamily, Size: style.FontSize}
		labels := []string{tr.NewProjectNameLabel(), tr.NewProjectLocationLabel()}
		if isGo() {
			labels = append(labels, tr.NewProjectModuleLabel())
		}
		fields := projectGeneratorFormFields(d.selected.Get(), tr)
		values := d.generatorFieldValues(d.selected.Get(), fields)
		for _, field := range fields {
			if field.Kind != projectGeneratorCheckbox && projectGeneratorFieldVisible(field, values) {
				labels = append(labels, field.Label)
			}
		}
		measured := 3 * style.FontSize
		for _, label := range labels {
			measured = max(measured, core.Points(cx.MeasureText(label, font).Width))
		}
		return min(measured, max(0, width.Get()-32)*.38)
	}
	field := func(label func() string, value core.Node) core.Node {
		left := core.View{StyleFunc: func() core.Style { return core.Style{Width: core.Pt(labelWidth()), FlexShrink: core.NoShrink} }}
		if label != nil {
			left.Children = []core.Node{core.Text{ContentFunc: label, Style: core.Style{LineHeight: 18}}}
		}
		return core.View{Style: row.Merge(core.Style{Gap: 12}), Children: []core.Node{left, core.View{Style: fill, Children: []core.Node{value}}}}
	}
	hint := core.Text{TestID: "new-project.destination", ContentFunc: func() string {
		if err := d.targetError(tr); err != "" {
			return err
		}
		location, name := d.target()
		if location == "" {
			return ""
		}
		return tr.NewProjectDestination(filepath.Join(location, name))
	}, Style: core.Style{MinHeight: core.Pt(18), LineHeight: 18}, StyleFunc: func() core.Style {
		tint := "textMuted"
		if d.targetError(tr) != "" {
			tint = "danger"
		}
		return w.textStyle(labelSize).Merge(core.Style{Color: role(cx, tint)()})
	}}
	return core.Scroll{TestID: "new-project.form", Style: fill, OnLayout: func(bounds core.Bounds) { width.Set(bounds.Size.Width) },
		Children: []core.Node{core.View{Style: core.Style{Padding: core.All(16), Gap: 12}, Children: []core.Node{
			core.Text{TestID: "new-project.description", ContentFunc: func() string {
				return projectGeneratorDescription(d.selected.Get(), tr)
			}, Style: core.Style{LineHeight: 18}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
			core.View{Style: core.Style{Gap: 8}, Children: []core.Node{
				field(tr.NewProjectNameLabel, name),
				field(tr.NewProjectLocationLabel, locationBox),
				field(nil, hint),
				core.Show{When: func() bool {
					return projectGeneratorCatalog[d.selected.Get()].Git
				}, Then: func(*core.Scope) core.Node { return field(nil, git) }},
				core.Dynamic(func(cx *core.Scope) core.Node {
					template := d.selected.Get()
					fields := projectGeneratorFormFields(template, tr)
					values := func() map[string]string { return d.generatorFieldValues(template, fields) }
					var rows []core.Node
					for _, generatorField := range fields {
						generatorField := generatorField
						if !projectGeneratorFieldVisible(generatorField, values()) {
							continue
						}
						label := func() string { return generatorField.Label }
						value := func() string {
							return values()[generatorField.ID]
						}
						change := func(value string) {
							d.setGeneratorFieldValue(template, generatorField.ID, value)
						}
						if generatorField.Kind == projectGeneratorCheckbox {
							check := welcomeCheckbox(cx, "new-project.field."+generatorField.ID, label,
								func() bool { return value() == "true" }, func(checked bool) {
									if checked {
										change("true")
									} else {
										change("false")
									}
								})
							rows = append(rows, field(nil, check))
							continue
						}
						control := projectWizardGeneratorField(cx, generatorField, value, change)
						rows = append(rows, field(label, control))
						if generatorField.Hint != "" {
							hint := core.Text{Content: generatorField.Hint, Style: core.Style{LineHeight: 16},
								StyleFunc: func() core.Style { return w.textStyle(labelSize).Merge(core.Style{Color: role(cx, "textMuted")()}) }}
							rows = append(rows, field(nil, hint))
						}
					}
					return core.Group(rows)
				}),
				core.Show{When: isGo, Then: func(*core.Scope) core.Node { return field(tr.NewProjectModuleLabel, module) }},
			}},
		}}}}
}

func projectWizardGeneratorField(cx *core.Scope, field projectGeneratorField, value func() string, change func(string)) core.Node {
	id := "new-project.field." + field.ID
	if field.Kind == projectGeneratorChoice && field.Segmented {
		return projectWizardSegmentedChoice(cx, id, field.Label, field.Options, value, change)
	}
	if field.Kind == projectGeneratorChoice || field.Kind == projectGeneratorSDK {
		options := make([]ui.Option[string], 0, len(field.Options))
		if field.Kind == projectGeneratorSDK {
			options = append(options, ui.Option[string]{Value: "", Label: locales.For(cx).NewProjectAutomatic(), TestID: id + ".option.automatic"})
		}
		for _, option := range field.Options {
			options = append(options, ui.Option[string]{Value: option.Value, Label: option.Label, TestID: id + ".option." + option.Value})
		}
		return ui.Select[string]{TestID: id, Label: field.Label, Placeholder: field.Label, Options: options, Value: value, OnChange: change}
	}
	input := projectWizardInput(cx, id, func() string { return field.Label }, value, change)
	input.PlaceholderFunc = func() string { return field.Placeholder }
	return input
}

func projectWizardSegmentedChoice(cx *core.Scope, id, label string, options []projectGeneratorOption, value func() string, change func(string)) core.Node {
	children := make([]core.Node, 0, len(options))
	for _, option := range options {
		option := option
		children = append(children, base.Button{TestID: id + "." + option.Value, Label: option.Label,
			Selected: func() bool { return value() == option.Value },
			OnPress:  func(core.PressEvent) { change(option.Value) },
			Style: core.Style{MinHeight: core.Pt(28), MinWidth: core.Pt(0), MaxWidth: core.Pct(100),
				Padding: core.Symmetric(4, 12), CornerRadius: 4},
			StyleFunc: func() core.Style {
				colors := cx.Palette().Colors
				style := core.Style{Background: core.Transparent, Color: colors["text"]}
				if value() == option.Value {
					style.Background = colors["tabFill"]
					style.Color = colors["strong"]
					style.Shadows = []core.BoxShadow{{Spread: 1, Color: colors["tabEdge"], Inset: true}}
				}
				return style
			}, Children: []core.Node{core.Text{Content: option.Label}}})
	}
	return core.View{TestID: id, Role: core.RoleGroup, Label: label,
		Style: row.Merge(core.Style{Gap: 0, Wrap: core.Wrap, MaxWidth: core.Pct(100), CornerRadius: 4, AlignSelf: core.AlignStart}),
		StyleFunc: func() core.Style {
			return core.Style{Background: core.Transparent,
				Shadows: []core.BoxShadow{{Spread: 1, Color: role(cx, "fieldBorder")(), Inset: true}}}
		},
		Children: children}
}

func projectWizardResize(cx *core.Scope, id string, label func() string, width, height func() core.Points, update func(core.Size, bool)) core.Node {
	var initial core.Size
	resize := func(dx, dy core.Points, finished bool) {
		window := cx.Env().Window()
		update(core.Size{Width: max(0, min(max(720, initial.Width+dx), window.Width-48)),
			Height: max(0, min(max(480, initial.Height+dy), window.Height-48))}, finished)
	}
	grip := core.Canvas{Style: core.Style{Width: core.Pt(14), Height: core.Pt(14), PointerEvents: core.PointerEventsNone},
		Draw: func(d *core.Drawing, _ core.Size) {
			d.SetStrokeColor(role(cx, "faint")().Faded(.55)).SetLineWidth(1).BeginPath().
				MoveTo(0, 14).LineTo(14, 0).MoveTo(5, 14).LineTo(14, 5).Stroke()
		}}
	return core.View{TestID: id, Role: core.RoleAdjustable, LabelFunc: label,
		Style: core.Style{Position: core.Absolute, Right: core.Pt(0), Bottom: core.Pt(0), Width: core.Pt(14), Height: core.Pt(14),
			Cursor: core.CursorNwseResize, ZIndex: 1},
		Children:  []core.Node{grip},
		Focusable: func() bool { return true }, OnPan: func(event core.PanEvent) {
			switch event.Phase {
			case core.GestureBegan:
				initial = core.Size{Width: width(), Height: height()}
			case core.GestureChanged, core.GestureEnded:
				resize(event.Translation.X, event.Translation.Y, event.Phase == core.GestureEnded)
			}
		}, OnKeyDown: func(event core.KeyEvent) bool {
			initial = core.Size{Width: width(), Height: height()}
			switch event.Key {
			case "left":
				resize(-12, 0, true)
			case "right":
				resize(12, 0, true)
			case "up":
				resize(0, -12, true)
			case "down":
				resize(0, 12, true)
			default:
				return false
			}
			return true
		}}
}
