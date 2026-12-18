package workbench

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const scopesSettingsPage = "scopes"

func (w *workbench) scopesView(cx *core.Scope, d *settingsDialog) core.Node {
	const prefix = "settings.scopes."
	tr := locales.For(cx)
	draft := d.scopes
	values := core.NewMemoFunc(cx, func() []workspace.NamedScope {
		p := draft.Get()
		return p.values(p.scoped)
	}, slices.Equal)
	count := func() int { return len(values.Get()) }
	scopeAt := func(i int) workspace.NamedScope {
		all := values.Get()
		if i >= 0 && i < len(all) {
			return all[i]
		}
		return workspace.NamedScope{}
	}
	selection := base.NewSelection(cx, false)
	selection.Set(0)
	index := func() int {
		at, _ := selection.Cursor().(int)
		return min(at, count()-1)
	}
	cx.Effect(func() {
		if at := index(); at >= 0 && selection.Cursor() != at {
			selection.Set(at)
		}
	})
	current := func() workspace.NamedScope { return scopeAt(index()) }
	set := func(next []workspace.NamedScope) {
		draft.Update(func(p scopesDraft) scopesDraft { return p.withValues(next, d.savedScopes) })
	}
	update := func(change func(*workspace.NamedScope)) {
		if at := index(); at >= 0 {
			next := slices.Clone(values.Get())
			change(&next[at])
			set(next)
		}
	}
	list, nameInput := new(core.Ref), new(core.Ref)
	add := iconButton(cx, prefix+"add", tr.AddConfiguration, icons.Plus, 20, func() {
		next := slices.Clone(values.Get())
		name := freshScopeName(tr.SettingsFileColorScope(), next)
		cx.Batch(func() {
			set(append(next, workspace.NamedScope{Name: name}))
			selection.Set(len(next))
		})
		cx.Post(func() {
			if at := index(); at >= 0 {
				list.ScrollToIndexAt(at, 1, 0, false)
			}
			nameInput.Focus()
			nameInput.SetSelection(0, len(utf16.Encode([]rune(name))))
		})
	})
	remove := iconButton(cx, prefix+"remove", tr.RemoveConfiguration, icons.Minus, 20, func() {
		if at := index(); at >= 0 {
			set(slices.Delete(slices.Clone(values.Get()), at, at+1))
		}
	})
	remove.Disabled = func() bool { return index() < 0 }
	move := func(id string, label func() string, icon icons.Name, direction int) base.Button {
		disabled := func() bool { at := index(); return at < 0 || at+direction < 0 || at+direction >= count() }
		button := iconButton(cx, prefix+id, label, icon, 20, func() {
			if disabled() {
				return
			}
			at := index()
			to := at + direction
			next := slices.Clone(values.Get())
			next[at], next[to] = next[to], next[at]
			cx.Batch(func() { set(next); selection.Set(to) })
			list.ScrollToIndex(to, false)
		})
		button.Disabled = disabled
		return button
	}
	border := func() core.Style { return core.Style{BorderColor: role(cx, "border")()} }
	toolbar := core.View{Role: core.RoleToolbar, LabelFunc: tr.SettingsScopesActions,
		Style:     row.Merge(core.Style{Gap: 2, Padding: core.Symmetric(2, 4), Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink}),
		StyleFunc: border, Children: []core.Node{add, remove, move("up", tr.MoveUp, icons.Up, -1), move("down", tr.MoveDown, icons.Down, 1)}}
	listFocused := core.NewSignal(cx, false)
	scopeList := core.Show{When: func() bool { return count() > 0 }, Then: func(cx *core.Scope) core.Node {
		return core.View{Style: fill, OnFocusIn: func() { listFocused.Set(true) }, OnFocusOut: func() { listFocused.Set(false) },
			Children: []core.Node{base.List{
				TestID: prefix + "list", Label: tr.SettingsScopes(), Ref: list, Style: fill, EstimatedSize: 24,
				Count: count, Selection: selection, RowLabel: func(i int) string { return scopeAt(i).Name },
				ListStyle: core.Style{Padding: core.Symmetric(0, 6)},
				ItemStyle: row.Merge(core.Style{Height: core.Pt(24), Padding: core.Symmetric(0, 8), CornerRadius: 5}),
				ItemStyleFunc: func() core.Style {
					p := cx.Palette()
					selected := p.Colors["inactiveRow"]
					if listFocused.Get() {
						selected = p.Selection
					}
					return core.Style{Hover: &core.Style{Background: p.Colors["treeHover"]}, AriaSelected: &core.Style{Background: selected}}
				},
				Row: func(cx *core.Scope, r core.ListRow) core.Node {
					scope := func() workspace.NamedScope { return scopeAt(r.Index()) }
					return core.View{Style: fill.Merge(core.Style{MinWidth: core.Pt(0), JustifyContent: core.JustifyCenter}),
						Tooltip: core.Text{ContentFunc: func() string {
							s := scope()
							if s.Pattern == "" {
								return s.Name
							}
							return s.Name + "\n" + s.Pattern
						}}, Children: []core.Node{core.Text{ContentFunc: func() string { return scope().Name },
							MaxLines: 1, Style: core.Style{TextOverflow: core.EllipsizeTail}, StyleFunc: ui.Colored(role(cx, "strong"))}}}
				},
			}}}
	}, Else: func(cx *core.Scope) core.Node {
		return core.View{Style: fill.Merge(core.Style{JustifyContent: core.JustifyCenter, Padding: core.All(12)}),
			Children: []core.Node{core.Text{TestID: prefix + "empty", ContentFunc: tr.SettingsScopesEmpty,
				StyleFunc: ui.Colored(role(cx, "textMuted"))}}}
	}}
	narrow := core.NewSignal(cx, false)
	pane := core.View{TestID: prefix + "pane", Style: core.Style{FlexShrink: core.NoShrink, BorderWidth: 1, CornerRadius: 4, Overflow: core.Hidden},
		StyleFunc: func() core.Style {
			height := cx.Env().Window().Height
			width := core.Pct(31)
			minWidth := core.Pt(160)
			paneHeight := min(360, max(240, height*.42))
			if narrow.Get() {
				width, minWidth = core.Pct(100), core.Pt(0)
				paneHeight = min(200, max(148, height*.28))
			}
			return border().Merge(core.Style{Width: width, MinWidth: minWidth, Height: core.Pt(paneHeight)})
		}, Children: []core.Node{toolbar, scopeList}}
	detail := core.Show{When: func() bool { return count() > 0 }, Then: func(cx *core.Scope) core.Node {
		return scopeDetails(cx, prefix, nameInput, values.Get, current, update)
	}}
	project := func() bool { return draft.Get().scoped }
	var scopeSwitch core.Node
	if d.projectRoot != "" {
		scopeSwitch = settingsScopeButtons(cx, "settings.scopes", project, func(project bool) {
			draft.Update(func(p scopesDraft) scopesDraft { p.scoped = project; return p })
		})
	}
	header := core.View{Children: []core.Node{
		settingsBreadcrumbWithActions(cx, scopeSwitch, tr.AppearanceAndBehavior, tr.SettingsScopes),
		settingsStorageNote(cx, prefix+"scopeNote", project),
	}}
	padding := core.Edges{Top: 4, Left: 38, Right: 58, Bottom: 20}
	return paddedSettingsPage("settings.scopes", header, padding,
		core.View{TestID: prefix + "layout", Style: row.Merge(core.Style{AlignSelf: core.AlignStretch, AlignItems: core.AlignStart, Gap: 16}),
			StyleFunc: func() core.Style {
				if narrow.Get() {
					return core.Style{Direction: core.Column, AlignItems: core.AlignStretch}
				}
				return core.Style{}
			}, OnLayout: func(b core.Bounds) { narrow.Set(b.Size.Width+padding.Left+padding.Right <= 580) }, Children: []core.Node{pane, detail}},
	)
}

func freshScopeName(base string, values []workspace.NamedScope) string {
	for n := 1; ; n++ {
		name := base
		if n > 1 {
			name += " " + strconv.Itoa(n)
		}
		if !slices.Contains(workspace.BuiltinScopes, name) && !slices.ContainsFunc(values, func(s workspace.NamedScope) bool {
			return s.Name == name
		}) {
			return name
		}
	}
}

func scopeDetails(cx *core.Scope, prefix string, ref *core.Ref, values func() []workspace.NamedScope, current func() workspace.NamedScope, update func(func(*workspace.NamedScope))) core.Node {
	tr := locales.For(cx)
	nameInvalid := func() bool {
		name := current().Name
		if strings.TrimSpace(name) == "" || slices.Contains(workspace.BuiltinScopes, name) {
			return true
		}
		count := 0
		for _, scope := range values() {
			if scope.Name == name {
				count++
			}
		}
		return count > 1
	}
	pattern := core.NewMemo(cx, func() string { return current().Pattern })
	syntaxError := core.NewMemo(cx, func() *workspace.ScopeSyntaxError {
		if strings.TrimSpace(pattern.Get()) == "" {
			return nil
		}
		_, err := workspace.ParseScope(pattern.Get())
		var syntax *workspace.ScopeSyntaxError
		errors.As(err, &syntax)
		return syntax
	})
	fieldStyle := func() core.Style {
		return settingsFieldStyle(cx).Merge(core.Style{
			PlaceholderColor: role(cx, "faint")(),
			AriaInvalid:      &core.Style{BorderColor: role(cx, "danger")()},
		})
	}
	input := core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 7), BorderWidth: 1, CornerRadius: 4, FlexGrow: 1, MinWidth: core.Pt(0)}
	const labelWidth, labelGap = 48, 8
	field := func(label func() string, control core.Node) core.Node {
		text := settingsLabel(cx, settingsLabelWithColon(cx, label))
		text.Style = text.Style.Merge(core.Style{Width: core.Pt(labelWidth), FlexShrink: core.NoShrink})
		return core.View{Style: row.Merge(core.Style{Gap: labelGap}), Children: []core.Node{text, control}}
	}
	name := core.Input{TestID: prefix + "name", Ref: ref, LabelFunc: tr.ConfigurationName, NoAutoCorrect: true,
		Value: func() string { return current().Name }, Invalid: nameInvalid,
		OnChange: func(value string) { update(func(s *workspace.NamedScope) { s.Name = value }) }, Style: input, StyleFunc: fieldStyle}
	expression := core.Input{TestID: prefix + "pattern", LabelFunc: tr.SettingsScopePattern, Placeholder: "file:src//*", NoAutoCorrect: true,
		Value: pattern.Get, Invalid: func() bool { return syntaxError.Get() != nil },
		OnChange: func(value string) { update(func(s *workspace.NamedScope) { s.Pattern = value }) },
		Style:    input.Merge(core.Style{FontFamily: codeFont}), StyleFunc: fieldStyle}
	title := settingsSectionTitle(cx, tr.SettingsFileColorScope)
	title.Style.Margin = core.Edges{Bottom: 8}
	title.Style.Height = core.Pt(22)
	return core.View{TestID: prefix + "detail", Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
		Children: []core.Node{title, core.View{Style: core.Style{Margin: core.Edges{Left: 18}, Gap: 4}, Children: []core.Node{
			field(tr.ConfigurationName, name), field(tr.SettingsScopePattern, expression),
			core.Dynamic(func(cx *core.Scope) core.Node {
				style := core.Style{Margin: core.Edges{Left: labelWidth + labelGap}, FontSize: labelSize, LineHeightMultiple: 1.4}
				if err := syntaxError.Get(); err != nil {
					return core.Text{TestID: prefix + "error", Role: core.RoleAlert, LiveRegion: core.LiveRegionPolite,
						Content: scopeErrorText(tr, err), Style: style, StyleFunc: ui.Colored(role(cx, "danger"))}
				}
				return core.Text{TestID: prefix + "hint", ContentFunc: tr.SettingsScopeHint, Style: style, StyleFunc: ui.Colored(role(cx, "subtle"))}
			}),
		}}},
	}
}

func scopeErrorText(tr locales.Messages, err *workspace.ScopeSyntaxError) string {
	message := err.Message
	switch message {
	case "')' expected":
		message = tr.SettingsScopeCloseParen()
	case "'file:' expected":
		message = tr.SettingsScopeFileExpected()
	case "':' expected":
		message = tr.SettingsScopeColonExpected()
	case "']' expected":
		message = tr.SettingsScopeCloseBracket()
	case "Pattern expected":
		message = tr.SettingsScopePatternExpected()
	case "Unexpected text":
		message = tr.SettingsScopeUnexpectedText()
	}
	return tr.SettingsScopeSyntaxError(message, strconv.Itoa(err.At+1))
}
