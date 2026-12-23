package workbench

import (
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/docking"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func comparisonButton(cx *core.Scope, id string, label func() string, glyph icons.Name, run func()) base.Button {
	button := iconButton(cx, id, label, glyph, 20, run)
	button.Style.CornerRadius = 3
	button.Children = []core.Node{icons.View(glyph, 14, ui.Inherited)}
	return button
}

func comparisonToggle(cx *core.Scope, button base.Button, checked func() bool) base.Button {
	button.Selected = checked
	button.StyleFunc = func() core.Style {
		style := hoverStyle(cx)
		if checked() {
			style.Background = role(cx, "toolbarSelected")()
		}
		return style
	}
	return button
}

func (p *comparisonView) toolbar(cx *core.Scope) core.Node {
	tr := locales.For(cx)
	width := core.NewSignal(cx, core.Points(0))
	displayAt := func(minimum core.Points, child core.Node) core.Node {
		return core.Show{When: func() bool { return width.Get() > minimum }, Then: func(*core.Scope) core.Node { return child }}
	}
	button := func(id string, label func() string, glyph icons.Name, run func()) base.Button {
		return comparisonButton(cx, "comparison."+id, label, glyph, run)
	}
	toggle := func(id string, label func() string, glyph icons.Name, checked func() bool, run func()) core.Node {
		return comparisonToggle(cx, button(id, label, glyph, run), checked)
	}
	separator := func() core.Node {
		return core.View{Style: core.Style{Width: core.Pt(1), Height: core.Pt(14), Margin: core.Symmetric(0, 4)},
			StyleFunc: ui.Filled(role(cx, "border"))}
	}
	prev := button("previous", tr.GitDiffPrevious, icons.Up, func() { p.step(-1) })
	next := button("next", tr.GitDiffNext, icons.Down, func() { p.step(1) })
	jump := button("source", tr.GoToSource, icons.Edit, p.jump)
	revert := button("revert", tr.ComparisonRevert, icons.MergeRevert, func() { p.transfer(p.order()[0], p.current.Get()) })
	revert.Disabled = func() bool { return p.model() == nil || len(p.model().changes) == 0 }
	settings := contextMenuButton(button("settings", tr.Settings, icons.Settings, nil),
		func() []contextMenuItem { return p.settingsItems(tr) }, core.AlignEnd, nil)
	var maximize core.Node
	if p.host.tab != nil {
		docks := p.request.tree.docks
		maximize = core.Dynamic(func(cx *core.Scope) core.Node {
			if docks.layout.Get().Visible == (docking.Visible{}) && docks.stashed.Get() != nil {
				return comparisonButton(cx, "comparison.restore", tr.RestoreSize, icons.OpenInToolWindow, p.w.hideAllDocks)
			}
			return comparisonButton(cx, "comparison.maximize", tr.ComparisonMaximizeEditor, icons.FitImage, p.w.hideAllDocks)
		})
	}
	move := button("open-window", tr.ComparisonShowInWindow, icons.ExternalLink, p.host.move)
	if p.host.detached {
		move = button("open-tab", tr.ComparisonShowInTab, icons.EditorOnly, p.host.move)
	}
	externalDiff := core.Show{When: func() bool {
		preferences := normalizeExternalDiffPreferences(p.w.externalDiff.Get())
		return preferences.Enabled && preferences.Path != "" && p.request.tree.trusted.Get() && p.model() != nil
	}, Then: func(*core.Scope) core.Node {
		return button("externalDiff", tr.ShowDiffInExternalTool, icons.ExternalLink, p.showExternalDiffTool)
	}}
	return core.View{TestID: "comparison.toolbar", Role: core.RoleToolbar, LabelFunc: tr.ComparisonDiffToolbar,
		Style: row.Merge(core.Style{Padding: core.Symmetric(2, 6), Gap: 2, Wrap: core.Wrap, AlignContent: core.AlignCenter, FlexShrink: core.NoShrink}),
		StyleFunc: func() core.Style {
			return core.Style{MinHeight: core.Pt(p.w.metrics().header), Background: cx.Palette().Surface,
				Borders: core.Edges{Bottom: 1}, BorderColor: role(cx, "line")()}
		},
		OnLayout: func(bounds core.Bounds) { width.Set(bounds.Size.Width) },
		Children: []core.Node{
			prev, next, core.Show{When: func() bool { return p.sources.Get()[p.sourceAtCaret()].disk != nil },
				Then: func(*core.Scope) core.Node { return jump }},
			displayAt(520, separator()),
			button("swap", tr.SwapComparisonSides, icons.SwapPanels, p.swap),
			displayAt(520, toggle("split", tr.GitDiffSplitViewer, icons.DiffSideBySide, func() bool { return !p.options.Get().Unified }, func() { p.mode(false) })),
			displayAt(520, toggle("unified", tr.GitDiffUnifiedViewer, icons.DiffUnified, func() bool { return p.options.Get().Unified }, func() { p.mode(true) })),
			displayAt(520, separator()),
			displayAt(640, comparisonPicker(cx, tr.ComparisonIgnoreWhitespace, func() string { return comparisonWhitespaceLabels(tr)[p.options.Get().Whitespace] },
				func() []contextMenuItem { return p.whitespaceItems(tr) })),
			displayAt(640, comparisonPicker(cx, tr.ComparisonHighlighting, func() string { return comparisonHighlightLabels(tr)[p.options.Get().Highlight] },
				func() []contextMenuItem { return p.highlightItems(tr) })),
			displayAt(520, toggle("collapse", tr.ComparisonCollapseUnchanged, icons.CollapseAll, func() bool { return !p.options.Get().ExpandAll }, p.toggleCollapse)),
			displayAt(520, core.Show{When: func() bool { return !p.options.Get().Unified }, Then: func(*core.Scope) core.Node {
				return toggle("scroll", tr.ComparisonSynchronize, icons.Lock, func() bool { return !p.options.Get().Independent }, p.toggleScroll)
			}}),
			core.Show{When: func() bool { return p.editable(p.order()[1]) }, Then: func(*core.Scope) core.Node {
				return core.View{Style: row.Merge(core.Style{Gap: 2}), Children: []core.Node{separator(), revert}}
			}},
			displayAt(520, separator()), button("refresh", tr.ComparisonRefresh, icons.Refresh, p.refresh),
			core.View{Style: fill},
			core.Text{TestID: "comparison.count", ContentFunc: func() string { return p.count(tr) },
				Style:     core.Style{Margin: core.Symmetric(0, 6), FontSize: labelSize},
				StyleFunc: ui.Colored(role(cx, "textMuted"))},
			externalDiff, maximize, move, settings,
		},
	}
}

func comparisonPicker(cx *core.Scope, label, value func() string, items func() []contextMenuItem) core.Node {
	button := base.Button{LabelFunc: label, Style: row.Merge(core.Style{
		Height: core.Pt(20), Padding: core.Symmetric(0, 6), CornerRadius: 3, BorderWidth: 1, Gap: 6,
	}), StyleFunc: func() core.Style {
		return hoverStyle(cx).Merge(core.Style{BorderColor: role(cx, "border")()})
	}, Children: []core.Node{
		core.Text{ContentFunc: value, Style: core.Style{FontSize: labelSize}},
		icons.View(icons.ChevronDown, 12, ui.Inherited),
	}}
	return contextMenuButton(button, items, core.AlignStart, nil)
}

func (p *comparisonView) settingsItems(tr locales.Messages) []contextMenuItem {
	options := p.options.Get()
	items := []contextMenuItem{
		{label: tr.ComparisonViewer(), header: true},
		{label: tr.GitDiffSplitViewer(), checkable: true, checked: !options.Unified, run: func() { p.mode(false) }},
		{label: tr.GitDiffUnifiedViewer(), checkable: true, checked: options.Unified, run: func() { p.mode(true) }},
		{},
		{label: tr.ComparisonIgnoreWhitespace(), children: p.whitespaceItems(tr)},
		{label: tr.ComparisonHighlighting(), children: p.highlightItems(tr)},
		{},
		{label: tr.ComparisonCollapseUnchanged(), checkable: true, checked: !options.ExpandAll, run: p.toggleCollapse},
		{label: tr.ComparisonUseSoftWraps(), checkable: true, checked: p.softWrap(), run: func() {
			p.rememberView()
			wrap := !p.softWrap()
			p.option(func(o *comparisonPreferences) { o.SoftWrap = &wrap })
			p.cx.Post(p.focusEditor)
		}},
	}
	if !options.Unified {
		items = append(items,
			contextMenuItem{label: tr.ComparisonSynchronize(), checkable: true, checked: !options.Independent, run: p.toggleScroll},
			contextMenuItem{label: tr.ComparisonAlign(), checkable: true, checked: options.Align, run: func() {
				p.option(func(o *comparisonPreferences) { o.Align = !o.Align })
			}})
	}
	return items
}

func comparisonWhitespaceLabels(tr locales.Messages) [4]string {
	return [4]string{tr.ComparisonDoNotIgnore(), tr.ComparisonTrimWhitespace(), tr.ComparisonIgnoreSpaces(), tr.ComparisonIgnoreWhitespaceAndLines()}
}

func comparisonHighlightLabels(tr locales.Messages) [3]string {
	return [3]string{tr.ComparisonHighlightWords(), tr.ComparisonHighlightLines(), tr.ComparisonDoNotHighlight()}
}

func (p *comparisonView) whitespaceItems(tr locales.Messages) []contextMenuItem {
	current := p.options.Get().Whitespace
	var items []contextMenuItem
	for index, label := range comparisonWhitespaceLabels(tr) {
		policy := comparisonWhitespace(index)
		items = append(items, contextMenuItem{label: label, checkable: true, checked: policy == current,
			run: func() { p.option(func(o *comparisonPreferences) { o.Whitespace = policy }) }})
	}
	return items
}

func (p *comparisonView) highlightItems(tr locales.Messages) []contextMenuItem {
	current := p.options.Get().Highlight
	var items []contextMenuItem
	for index, label := range comparisonHighlightLabels(tr) {
		policy := comparisonHighlight(index)
		items = append(items, contextMenuItem{label: label, checkable: true, checked: policy == current,
			run: func() { p.option(func(o *comparisonPreferences) { o.Highlight = policy }) }})
	}
	return items
}

func (p *comparisonView) rememberView() {
	for i := range p.refs {
		if selections := p.refs[i].Selections(); len(selections) != 0 {
			p.positions[i] = selections
			p.offsets[i] = p.refs[i].ScrollOffset()
		}
	}
}

func (p *comparisonView) mode(unified bool) {
	if p.options.Get().Unified != unified {
		p.rememberView()
		p.option(func(o *comparisonPreferences) { o.Unified = unified })
		p.cx.Post(p.focusEditor)
	}
}

func (p *comparisonView) swap() {
	p.rememberView()
	p.swapped.Update(func(old bool) bool { return !old })
	p.cx.Post(p.focusEditor)
}

func (p *comparisonView) toggleCollapse() {
	p.expanded.Set(nil)
	p.option(func(o *comparisonPreferences) { o.ExpandAll = !o.ExpandAll })
}

func (p *comparisonView) toggleScroll() {
	p.option(func(o *comparisonPreferences) { o.Independent = !o.Independent })
}

func (p *comparisonView) showContextMenu(cx *core.Scope, side int, at core.Point) {
	tr := locales.For(cx)
	ref := &p.refs[side]
	p.focused.Set(side)
	menu := []desktop.MenuItem{
		{Label: tr.EditorCopy(), Disabled: ref.SelectedText() == "", OnSelect: func() { ref.Run(editor.Copy) }},
		{Label: tr.EditorPaste(), Disabled: !p.editable(side), OnSelect: func() { ref.Run(editor.Paste) }},
		{Separator: true},
		{Label: tr.GoToSource(), Disabled: p.sources.Get()[p.sourceAtCaret()].disk == nil, OnSelect: p.jump},
		{Label: tr.GitDiffPrevious(), OnSelect: func() { p.step(-1) }},
		{Label: tr.GitDiffNext(), OnSelect: func() { p.step(1) }},
	}
	if _, _, ok := p.gitBlameTarget(side); ok {
		checked := p.annotate[side].Get()
		menu = append(menu,
			desktop.MenuItem{Separator: true},
			desktop.MenuItem{
				Label:     tr.AnnotateWithGitBlame(),
				Checkable: true,
				Checked:   checked,
				OnSelect: func() {
					p.annotate[side].Set(!checked)
				},
			},
		)
	}
	showPopupMenu(cx, menu, at, ref.Focus)
}
