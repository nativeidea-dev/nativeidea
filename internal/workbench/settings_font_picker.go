package workbench

import (
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func newSettingsFontCatalog(cx *core.Scope) (*core.Signal[[]editorFontFamily], *core.Signal[bool], func()) {
	families := core.NewSignalFunc(cx, []editorFontFamily{{name: uiFont}, {name: codeFont, fixed: true}}, slices.Equal)
	loading := core.NewSignal(cx, false)
	refresh := func() {
		if loading.GetUntracked() {
			return
		}
		loading.Set(true)
		go func() {
			found := installedEditorFonts()
			cx.Post(func() { families.Set(found); loading.Set(false) })
		}()
	}
	refresh()
	return families, loading, refresh
}

func settingsFontFamilyControl(cx *core.Scope, fieldID string, label func() string, value func() string, change func(string),
	families func() []editorFontFamily, optional bool, disabled, loading func() bool, refresh func()) core.Node {
	var placeholder func() string
	if optional {
		placeholder = locales.For(cx).SettingsNoFallbackFont
	}
	return settingsFontFamilyControlWithPlaceholder(cx, fieldID, label, placeholder, value, change, families, disabled, loading, refresh)
}

func settingsFontFamilyControlWithPlaceholder(cx *core.Scope, fieldID string, label, placeholder func() string, value func() string, change func(string),
	families func() []editorFontFamily, disabled, loading func() bool, refresh func()) core.Node {
	const (
		rowHeight = 24
		rowInset  = 6
		rowPad    = 8
		rowGap    = 6
		checkSize = 12
	)
	tr := locales.For(cx)
	fieldBox, input, list := new(core.Ref), new(core.Ref), new(core.Ref)
	open, focused := core.NewSignal(cx, false), core.NewSignal(cx, false)
	query := core.NewSignal(cx, "")
	active := core.NewSignal(cx, -1)
	suggestions := core.NewMemoFunc(cx, func() []editorFontFamily {
		if !open.Get() {
			return nil
		}
		filter := strings.ToLower(strings.TrimSpace(query.Get()))
		return slices.DeleteFunc(slices.Clone(families()), func(f editorFontFamily) bool {
			return !strings.Contains(strings.ToLower(f.name), filter)
		})
	}, slices.Equal)
	closeList := func() { open.Set(false) }
	openList := func() {
		if disabled() {
			return
		}
		query.Set("")
		active.Set(-1)
		open.Set(true)
	}
	choose := func(name string) {
		closeList()
		change(name)
		input.Focus()
	}
	cx.Effect(func() {
		if !focused.Get() || disabled() {
			return
		}
		if !open.Get() {
			for _, key := range []string{"up", "down"} {
				cx.OnKeyWith(key, core.KeyOptions{When: core.KeyAlways}, openList)
			}
			return
		}
		for _, key := range []string{"up", "down"} {
			cx.OnKeyWith(key, core.KeyOptions{When: core.KeyAlways}, func() {
				n := len(suggestions.Get())
				if n == 0 {
					return
				}
				next := active.Get() + 1
				if key == "up" {
					next = active.Get() - 1
				}
				if next < 0 || next >= n {
					if key == "up" {
						next = n - 1
					} else {
						next = 0
					}
				}
				active.Set(next)
				list.ScrollTo(core.Point{Y: core.Points(max(0, next-3) * rowHeight)}, false)
			})
		}
		cx.OnKeyWith("escape", core.KeyOptions{When: core.KeyAlways}, closeList)
	})
	if placeholder == nil {
		placeholder = func() string { return "" }
	}
	toggleButton := core.View{TestID: fieldID + ".toggle", Role: core.RoleButton, LabelFunc: label, NoFocus: true,
		Disabled: disabled, Expanded: open.Get, ShowsExpanded: true,
		OnPress: func(core.PressEvent) {
			if disabled() {
				return
			}
			if open.Get() {
				closeList()
			} else {
				openList()
				input.Focus()
			}
		},
		Style: center.Merge(core.Style{Position: core.Absolute, Right: core.Pt(2), Width: core.Pt(22), Height: core.Pt(22), CornerRadius: 4}),
		StyleFunc: func() core.Style {
			return core.Style{Hover: &core.Style{Background: role(cx, "hover")()}}
		},
		Children: []core.Node{icons.View(icons.ChevronDown, 14, func() core.Color {
			if disabled() {
				return role(cx, "faint")()
			}
			return role(cx, "textMuted")()
		})},
	}
	refreshButton := iconButton(cx, fieldID+".refresh", tr.SettingsEditorRefreshFonts, icons.Refresh, 26, refresh)
	refreshButton.Disabled = func() bool { return disabled() || loading() }
	listboxRef := new(core.Ref)
	optionRefs := newActiveRefTracker(cx)
	popupOpen := func() bool { return open.Get() && !disabled() && len(suggestions.Get()) > 0 }
	return core.View{Style: core.Style{Gap: 4}, Children: []core.Node{
		core.View{Style: row.Merge(core.Style{Gap: 4}), Children: []core.Node{
			core.View{Ref: fieldBox, Style: core.Style{Width: core.Pt(210), MinWidth: core.Pt(0), FlexShrink: core.Shrink(1), JustifyContent: core.JustifyCenter}, Children: []core.Node{
				core.Input{Ref: input, TestID: fieldID, Role: core.RoleCombobox, LabelFunc: label, Disabled: disabled,
					ControlsFunc: func() []*core.Ref {
						if popupOpen() {
							return []*core.Ref{listboxRef}
						}
						return nil
					},
					ActiveDescendantFunc: func() *core.Ref {
						if !popupOpen() {
							return nil
						}
						names := suggestions.Get()
						if i := active.Get(); i >= 0 && i < len(names) {
							return optionRefs.ref(names[i].name)
						}
						return nil
					},
					PlaceholderFunc: placeholder, Value: value, NoAutoCorrect: true,
					OnFocus:  func() { focused.Set(true); openList() },
					OnBlur:   func() { focused.Set(false); closeList() },
					OnChange: func(s string) { query.Set(s); active.Set(-1); change(s); open.Set(true) },
					OnSubmit: func(text string) {
						names := suggestions.Get()
						if i := active.Get(); i >= 0 && i < len(names) {
							choose(names[i].name)
						} else {
							choose(strings.TrimSpace(text))
						}
					},
					Style: core.Style{Height: core.Pt(28), Width: core.Pct(100), MinWidth: core.Pt(0),
						BorderWidth: 1, CornerRadius: 4, Padding: core.Edges{Left: 8, Right: 26}},
					StyleFunc: func() core.Style { return settingsFieldStyle(cx) }},
				toggleButton,
			}},
			refreshButton,
		}},
		core.Text{ContentFunc: func() string {
			if loading() {
				return tr.SettingsEditorLoadingFonts()
			}
			return tr.SettingsEditorFontPickerHint()
		}, Style: core.Style{FontSize: tinySize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
		core.Show{When: popupOpen, Then: func(cx *core.Scope) core.Node {
			return core.Overlay{Ref: listboxRef, Anchor: fieldBox, Placement: core.PlaceBottom, Align: core.AlignStart, Offset: 4, Margin: 6, HoldToRoom: true,
				TestID: fieldID + ".options", Role: core.RoleListbox, LabelFunc: label, OnCancel: closeList,
				OnPressOutside: func(core.Point) { closeList() },
				Style:          core.Style{Width: core.Pt(260), MaxHeight: core.Pt(240), CornerRadius: 10, BorderWidth: 1, Padding: core.Symmetric(6, 0)},
				StyleFunc: func() core.Style {
					p := cx.Palette()
					return core.Style{
						MaxWidth:    core.Pt(max(0, cx.Env().Window().Width-12)),
						Color:       p.Colors["strong"],
						Background:  p.Colors["popup"],
						BorderColor: p.Colors["popupBorder"],
						Shadows:     []core.BoxShadow{ui.Shadow(0, 6, 20, 0, p.Colors["popupShadow"])},
					}
				},
				Children: []core.Node{core.Scroll{Ref: list,
					Style: core.Style{MaxHeight: core.Pt(226), MinHeight: core.Pt(0), FlexShrink: core.Shrink(1), Overflow: core.Hidden},
					Children: []core.Node{
						core.Each(suggestions.Get, func(f editorFontFamily) string { return f.name }, func(cx *core.Scope, family func() editorFontFamily, index func() int) core.Node {
							display := func() string { return family().name }
							checked := func() bool { return strings.EqualFold(strings.TrimSpace(value()), display()) }
							optRef := new(core.Ref)
							optionRefs.bind(cx, display, optRef)
							return core.View{Ref: optRef, Role: core.RoleOption, LabelFunc: display, NoFocus: true, Selected: checked,
								Style: row.Merge(core.Style{Height: core.Pt(rowHeight), FlexShrink: core.NoShrink, CornerRadius: 5, Gap: rowGap,
									Margin: core.Symmetric(0, rowInset), Padding: core.Symmetric(0, rowPad)}),
								OnMouseEnter: func(core.MouseEvent) { active.Set(index()) },
								OnPress:      func(core.PressEvent) { choose(display()) },
								StyleFunc: func() core.Style {
									if index() == active.Get() {
										return core.Style{Background: cx.Palette().Selection}
									}
									return core.Style{}
								}, Children: []core.Node{
									core.View{Style: center.Merge(core.Style{Width: core.Pt(checkSize), Height: core.Pt(checkSize), FlexShrink: core.NoShrink}),
										Children: []core.Node{core.Show{When: checked, Then: func(cx *core.Scope) core.Node {
											return icons.View(icons.Check, checkSize, role(cx, "icon"))
										}}}},
									core.Text{ContentFunc: display, MaxLines: 1, Style: core.Style{MinWidth: core.Pt(0), FlexShrink: core.Shrink(1)}},
								}}
						}),
					}}},
			}
		}},
	}}
}
