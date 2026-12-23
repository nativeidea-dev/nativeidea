package workbench

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nativeext"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/editor"

	"github.com/nativeidea-dev/nativeidea-plugin-sdk/pkg/pluginapi"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/plugins"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func normalizePluginLayoutMode(mode string) string {
	if strings.EqualFold(strings.TrimSpace(mode), pluginapi.LayoutModeFill) {
		return pluginapi.LayoutModeFill
	}
	return pluginapi.LayoutModeScroll
}

func newPluginViewSurface(
	cx *core.Scope,
	kind, id, pluginID, layoutMode string,
	toolbar []pluginapi.ViewToolbarItem,
	root pluginapi.ViewNode,
	cb *nativeext.Callback,
) *pluginViewSurface {
	s := &pluginViewSurface{
		kind:       kind,
		id:         id,
		pluginID:   pluginID,
		layoutMode: core.NewSignal(cx, normalizePluginLayoutMode(layoutMode)),
		toolbar:    core.NewSignalFunc(cx, slices.Clone(toolbar), nil),
		root:       core.NewSignalFunc(cx, root, nil),
		shape:      core.NewSignal(cx, computePluginViewShape(root)),
		tables:     make(map[string]*core.Signal[pluginapi.ViewDataTable]),
		cb:         cb,
	}
	s.syncTablesFromNode(cx, root)
	return s
}

func (s *pluginViewSurface) setRoot(cx *core.Scope, root pluginapi.ViewNode) {
	if s == nil {
		return
	}
	nextShape := computePluginViewShape(root)
	cx.Batch(func() {
		s.syncTablesFromNode(cx, root)
		s.root.Set(root)
		s.shape.Set(nextShape)
	})
}

func (s *pluginViewSurface) tableSignal(cx *core.Scope, nodeID string, initial *pluginapi.ViewDataTable) *core.Signal[pluginapi.ViewDataTable] {
	if s.tables == nil {
		s.tables = make(map[string]*core.Signal[pluginapi.ViewDataTable])
	}
	sig, ok := s.tables[nodeID]
	if !ok {
		var seed pluginapi.ViewDataTable
		if initial != nil {
			seed = *initial
		}
		sig = core.NewSignalFunc(cx, seed, nil)
		s.tables[nodeID] = sig
	}
	return sig
}

func (s *pluginViewSurface) setTable(cx *core.Scope, nodeID string, table pluginapi.ViewDataTable) {
	if s == nil || nodeID == "" {
		return
	}
	sig := s.tableSignal(cx, nodeID, nil)
	sig.Set(table)
}

func (s *pluginViewSurface) syncTablesFromNode(cx *core.Scope, node pluginapi.ViewNode) {
	if strings.EqualFold(strings.TrimSpace(node.Type), pluginapi.NodeDataTable) && node.Table != nil {
		key := strings.TrimSpace(node.ID)
		if key != "" {
			s.setTable(cx, key, *node.Table)
		}
	}
	for _, ch := range node.Children {
		s.syncTablesFromNode(cx, ch)
	}
	if node.First != nil {
		s.syncTablesFromNode(cx, *node.First)
	}
	if node.Second != nil {
		s.syncTablesFromNode(cx, *node.Second)
	}
	for _, tab := range node.Tabs {
		s.syncTablesFromNode(cx, tab.Root)
	}
}

type pluginViewPathStep struct {
	kind  uint8 // 0=child, 1=splitFirst, 2=splitSecond, 3=tab
	index int
}

func resolvePluginViewNode(root pluginapi.ViewNode, path []pluginViewPathStep) (pluginapi.ViewNode, bool) {
	cur := root
	for _, step := range path {
		switch step.kind {
		case 0:
			if step.index < 0 || step.index >= len(cur.Children) {
				return pluginapi.ViewNode{}, false
			}
			cur = cur.Children[step.index]
		case 1:
			if cur.First == nil {
				return pluginapi.ViewNode{}, false
			}
			cur = *cur.First
		case 2:
			if cur.Second == nil {
				return pluginapi.ViewNode{}, false
			}
			cur = *cur.Second
		case 3:
			if step.index < 0 || step.index >= len(cur.Tabs) {
				return pluginapi.ViewNode{}, false
			}
			cur = cur.Tabs[step.index].Root
		}
	}
	return cur, true
}

func computePluginViewShape(root pluginapi.ViewNode) string {
	var b strings.Builder
	writePluginViewNodeShape(&b, root)
	return b.String()
}

func writePluginViewNodeShape(b *strings.Builder, node pluginapi.ViewNode) {
	t := strings.ToLower(strings.TrimSpace(node.Type))
	if t == "" {
		t = pluginapi.NodeColumn
	}
	b.WriteString(t)
	b.WriteByte('#')
	b.WriteString(node.ID)
	switch t {
	case pluginapi.NodeColumn, pluginapi.NodeRow:
		b.WriteByte('[')
		b.WriteString(strconv.Itoa(len(node.Children)))
		for _, ch := range node.Children {
			b.WriteByte(',')
			writePluginViewNodeShape(b, ch)
		}
		b.WriteByte(']')
	case pluginapi.NodeSplit:
		b.WriteByte('(')
		b.WriteString(strings.ToLower(strings.TrimSpace(node.Direction)))
		b.WriteByte(':')
		if node.First != nil {
			writePluginViewNodeShape(b, *node.First)
		}
		b.WriteByte('|')
		if node.Second != nil {
			writePluginViewNodeShape(b, *node.Second)
		}
		b.WriteByte(')')
	case pluginapi.NodeTabs:
		b.WriteByte('{')
		b.WriteString(strconv.Itoa(len(node.Tabs)))
		for _, tab := range node.Tabs {
			b.WriteByte(',')
			b.WriteString(tab.ID)
			if tab.Closeable {
				b.WriteString(":x")
			}
			b.WriteByte('=')
			writePluginViewNodeShape(b, tab.Root)
		}
		b.WriteByte('}')
	case pluginapi.NodeToolbar:
		b.WriteByte('<')
		writePluginToolbarShape(b, node.ToolbarItems)
		b.WriteByte('>')
	case pluginapi.NodeInput:
		if node.ReadOnly {
			b.WriteString(":ro")
		}
	case pluginapi.NodeCode:
		b.WriteByte(':')
		b.WriteString(strings.ToLower(strings.TrimSpace(node.Language)))
	}
}

func computePluginToolbarShape(items []pluginapi.ViewToolbarItem) string {
	var b strings.Builder
	writePluginToolbarShape(&b, items)
	return b.String()
}

func writePluginToolbarShape(b *strings.Builder, items []pluginapi.ViewToolbarItem) {
	b.WriteString(strconv.Itoa(len(items)))
	for _, it := range items {
		b.WriteByte(',')
		b.WriteString(strings.ToLower(strings.TrimSpace(it.Kind)))
		b.WriteByte(':')
		b.WriteString(it.ID)
	}
}

func (ph *pluginHost) parsePluginIconSVGPair(lightRaw, darkRaw string) (*core.SVG, *core.SVG, error) {
	var lightSVG, darkSVG *core.SVG
	if strings.TrimSpace(lightRaw) != "" {
		svg, err := ph.editor.cachedSanitizedSVG(lightRaw)
		if err != nil {
			return nil, nil, fmt.Errorf("icon_svg: %w", err)
		}
		lightSVG = svg
	}
	if strings.TrimSpace(darkRaw) != "" {
		svg, err := ph.editor.cachedSanitizedSVG(darkRaw)
		if err != nil {
			return nil, nil, fmt.Errorf("icon_svg_dark: %w", err)
		}
		darkSVG = svg
		if lightSVG == nil {
			lightSVG = darkSVG
		}
	}
	return lightSVG, darkSVG, nil
}

func (ph *pluginHost) trySanitizedSVG(raw string) *core.SVG {
	if ph == nil || ph.editor == nil || strings.TrimSpace(raw) == "" {
		return nil
	}
	svg, err := ph.editor.cachedSanitizedSVG(raw)
	if err != nil {
		return nil
	}
	return svg
}

func (ph *pluginHost) buildPluginEditorTabInput(et *pluginEditorTab) *editorInput {
	return &editorInput{
		key:      et.key,
		icon:     et.icon.GetUntracked(),
		noReopen: true,
		title: func(locales.Messages) string {
			return et.title.Get()
		},
		dirty: func() bool {
			return et.dirty.Get()
		},
		tooltip: func() string {
			if sub := et.subtitle.Get(); sub != "" {
				return sub
			}
			return et.title.Get()
		},
		iconView: func(cx *core.Scope) core.Node {
			return ph.w.pluginResolvedIconNode(cx, 14, et.lightSVG.Get, et.darkSVG.Get, et.icon.Get, role(cx, "textMuted"))
		},
		onClose: func() {
			if et.closing {
				return
			}
			ph.closePluginEditorTabInternal(et, true)
		},
		view: func(cx *core.Scope, _ *buffer) core.Node {
			return ph.w.pluginEditorTabView(cx, et)
		},
	}
}

func (ph *pluginHost) closePluginEditorTabInternal(et *pluginEditorTab, fromUI bool) {
	if ph == nil || et == nil {
		return
	}
	if cur, ok := ph.editorTabs[et.id]; ok && cur == et {
		delete(ph.editorTabs, et.id)
	}
	wasClosing := et.closing
	et.closing = true
	if !fromUI && ph.w != nil {
		var matching []*buffer
		for _, b := range ph.w.allTabs() {
			if b.input != nil && b.input.key == et.key {
				matching = append(matching, b)
			}
		}
		if len(matching) > 0 {
			ph.w.removeTabs(matching)
		}
	}
	if fromUI && !wasClosing {
		ph.w.dispatchPluginSurfaceEvent(et.surface, pluginapi.ViewEvent{
			EventType: pluginapi.ViewEventClosed,
		})
	}
}

func (ph *pluginHost) closeAllPluginEditorTabs() {
	if ph == nil || len(ph.editorTabs) == 0 {
		return
	}
	tabs := make([]*pluginEditorTab, 0, len(ph.editorTabs))
	for _, et := range ph.editorTabs {
		tabs = append(tabs, et)
	}
	for _, et := range tabs {
		ph.closePluginEditorTabInternal(et, false)
	}
}

func (w *workbench) dockStripeIcon(cx *core.Scope, window toolWindow) core.Node {
	if !strings.HasPrefix(window.id, pluginPanePrefix) || w.plugins == nil {
		return w.chromeIcon(window.icon)
	}
	twID := strings.TrimPrefix(window.id, pluginPanePrefix)
	twMemo := core.NewMemo(cx, func() *pluginToolWindow {
		w.plugins.revision.Get()
		return w.plugins.toolWindows[twID]
	})
	return core.Dynamic(func(cx *core.Scope) core.Node {
		tw := twMemo.Get()
		if tw == nil {
			return w.chromeIcon(window.icon)
		}
		size := core.Points(20)
		if w.compact.Get() {
			size = 16
		}
		return w.pluginResolvedIconNode(cx, size, tw.lightSVG.Get, tw.darkSVG.Get, tw.iconSig.Get, ui.Inherited)
	})
}

func (w *workbench) pluginResolvedIconNode(
	cx *core.Scope,
	size core.Points,
	lightFn func() *core.SVG,
	darkFn func() *core.SVG,
	nameFn func() icons.Name,
	tint func() core.Color,
) core.Node {
	return core.Icon{
		SVGFunc: func() *core.SVG {
			if cx.Dark() && darkFn != nil {
				if svg := darkFn(); svg != nil {
					return svg
				}
			}
			if lightFn != nil {
				if svg := lightFn(); svg != nil {
					return svg
				}
			}
			if nameFn != nil {
				if name := nameFn(); name != "" {
					return icons.ThemedSVG(cx, name, size)
				}
			}
			return nil
		},
		Style: core.Style{Width: core.Pt(size), Height: core.Pt(size), FlexShrink: core.NoShrink},
		StyleFunc: func() core.Style {
			if tint == nil {
				return core.Style{}
			}
			return core.Style{Color: tint()}
		},
	}
}

func (w *workbench) pluginToolWindowWrapper(cx *core.Scope, tree *projectTree, paneID string) core.Node {
	ref := new(core.Ref)
	tree.docks.contentRefs[paneID] = ref
	return core.View{
		Ref:       ref,
		Style:     fill,
		Focusable: func() bool { return true },
		OnFocusIn: func() { w.focusDockContent(tree, paneID) },
		OnFocusOut: func() {
			if w.pane.Get() == paneID {
				w.pane.Set("")
			}
		},
		Children: []core.Node{w.pluginToolWindowView(cx, tree, paneID)},
	}
}

func (w *workbench) pluginToolWindowView(cx *core.Scope, tree *projectTree, paneID string) core.Node {
	tr := locales.For(cx)
	twID := strings.TrimPrefix(paneID, pluginPanePrefix)
	twMemo := core.NewMemo(cx, func() *pluginToolWindow {
		if w.plugins == nil {
			return nil
		}
		w.plugins.revision.Get()
		return w.plugins.toolWindows[twID]
	})
	return core.Dynamic(func(cx *core.Scope) core.Node {
		tw := twMemo.Get()
		if tw == nil || tw.surface == nil {
			return nil
		}
		popupHost := popupMenuKey.Use(cx)
		header := core.View{
			Role:  core.RoleToolbar,
			Style: row.Merge(core.Style{Padding: core.Symmetric(0, 10), Gap: 6, FlexShrink: core.NoShrink}),
			StyleFunc: func() core.Style {
				return core.Style{
					Height:      core.Pt(w.metrics().header),
					Borders:     core.Edges{Bottom: 1},
					BorderColor: role(cx, "line")(),
				}
			},
			Children: []core.Node{
				w.pluginResolvedIconNode(cx, 15, tw.lightSVG.Get, tw.darkSVG.Get, tw.iconSig.Get, role(cx, "icon")),
				core.Text{
					TestID:      "plugin-tool-window.title." + tw.id,
					ContentFunc: tw.titleSig.Get,
					MaxLines:    1,
					Style:       core.Style{FontWeight: ui.Semibold, TextOverflow: core.EllipsizeTail, FlexShrink: core.NoShrink},
					StyleFunc: func() core.Style {
						return w.textStyle(bodySize)
					},
				},
				core.View{Style: core.Style{FlexGrow: 1, MinWidth: core.Pt(4)}},
				w.renderPluginToolbarGroup(cx, tw.surface, "", tw.surface.toolbar.Get, "plugin-tool-window.toolbar."+tw.id+"."),
				w.dockControls(cx, tree, paneID, "plugin-tool-window.hide."+tw.id, tr.HideToolWindow),
			},
		}

		body := w.renderPluginSurfaceBody(cx, tw.surface, popupHost)

		return core.View{
			TestID:    "plugin-tool-window." + tw.id,
			Role:      core.RoleRegion,
			LabelFunc: tw.titleSig.Get,
			Style:     fill.Merge(core.Style{Overflow: core.Hidden}),
			StyleFunc: func() core.Style {
				return core.Style{CornerRadius: w.metrics().radius, Background: w.toolWindowSurface(cx)}
			},
			Children: []core.Node{header, body},
		}
	})
}

func (w *workbench) pluginEditorTabView(cx *core.Scope, et *pluginEditorTab) core.Node {
	if et == nil || et.surface == nil {
		return nil
	}
	popupHost := popupMenuKey.Use(cx)
	hasHeader := core.NewMemo(cx, func() bool {
		return et.subtitle.Get() != "" || len(et.surface.toolbar.Get()) > 0
	})
	header := core.Show{
		When: hasHeader.Get,
		Then: func(cx *core.Scope) core.Node {
			return core.View{
				TestID: "plugin-editor-tab.header." + et.id,
				Role:   core.RoleToolbar,
				Style:  row.Merge(core.Style{Padding: core.Symmetric(0, 10), Gap: 6, FlexShrink: core.NoShrink}),
				StyleFunc: func() core.Style {
					return core.Style{
						Height:      core.Pt(w.metrics().header),
						Background:  role(cx, "raised")(),
						Borders:     core.Edges{Bottom: 1},
						BorderColor: role(cx, "line")(),
					}
				},
				Children: []core.Node{
					core.Show{
						When: func() bool { return et.subtitle.Get() != "" },
						Then: func(cx *core.Scope) core.Node {
							return core.Text{
								TestID:      "plugin-editor-tab.subtitle." + et.id,
								ContentFunc: et.subtitle.Get,
								MaxLines:    1,
								Style:       core.Style{TextOverflow: core.EllipsizeTail, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
								StyleFunc: func() core.Style {
									return w.textStyle(labelSize).Merge(core.Style{Color: role(cx, "textMuted")()})
								},
							}
						},
					},
					core.View{Style: core.Style{FlexGrow: 1, MinWidth: core.Pt(4)}},
					w.renderPluginToolbarGroup(cx, et.surface, "", et.surface.toolbar.Get, "plugin-editor-tab.toolbar."+et.id+"."),
				},
			}
		},
	}

	body := w.renderPluginSurfaceBody(cx, et.surface, popupHost)
	return core.View{
		TestID:    "plugin-editor-tab." + et.id,
		Role:      core.RoleRegion,
		LabelFunc: et.title.Get,
		Style:     fill.Merge(core.Style{Overflow: core.Hidden}),
		Children:  []core.Node{header, body},
	}
}

func (w *workbench) renderPluginSurfaceBody(cx *core.Scope, surface *pluginViewSurface, popupHost *popupMenu) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		mode := surface.layoutMode.Get()
		surface.shape.Get()
		initial := surface.root.GetUntracked()
		inFill := mode == pluginapi.LayoutModeFill
		content := w.renderPluginViewNode(cx, surface, popupHost, nil, initial, inFill)
		if inFill {
			return core.View{
				TestID:   "plugin-surface.body." + surface.id,
				Style:    fill.Merge(core.Style{Overflow: core.Hidden}),
				Children: []core.Node{content},
			}
		}
		return core.Scroll{
			TestID: "plugin-surface.body." + surface.id,
			Style:  fill,
			Children: []core.Node{
				core.View{
					Style:    core.Style{Padding: core.All(10), Gap: 8},
					Children: []core.Node{content},
				},
			},
		}
	})
}

func (w *workbench) dispatchPluginSurfaceEvent(surface *pluginViewSurface, ev pluginapi.ViewEvent) {
	if surface == nil {
		return
	}
	if surface.kind == pluginapi.SurfaceKindEditorTab {
		ev.EditorTabID = surface.id
	} else {
		ev.ToolWindowID = surface.id
	}
	if surface.cb != nil {
		payload, _ := json.Marshal(ev)
		_, _ = surface.cb.InvokeOnce(payload, pluginEventReplyLimit)
		return
	}
	if ev.ActionID != "" {
		w.runAction(ev.ActionID)
	}
}

func pluginViewNodeFillable(node pluginapi.ViewNode) bool {
	switch strings.ToLower(strings.TrimSpace(node.Type)) {
	case "", pluginapi.NodeColumn, pluginapi.NodeDataTable, pluginapi.NodeSplit, pluginapi.NodeTabs, pluginapi.NodeTree, pluginapi.NodeList:
		return true
	case pluginapi.NodeCode:
		return node.MaxLines <= 0
	default:
		return false
	}
}

func (w *workbench) renderPluginViewNode(
	cx *core.Scope,
	surface *pluginViewSurface,
	popupHost *popupMenu,
	path []pluginViewPathStep,
	initial pluginapi.ViewNode,
	inFill bool,
) core.Node {
	nodePath := slices.Clone(path)
	nodeAt := func() pluginapi.ViewNode {
		if resolved, ok := resolvePluginViewNode(surface.root.Get(), nodePath); ok {
			return resolved
		}
		return initial
	}
	nodeAtUntracked := func() pluginapi.ViewNode {
		if resolved, ok := resolvePluginViewNode(surface.root.GetUntracked(), nodePath); ok {
			return resolved
		}
		return initial
	}

	testID := ""
	if initial.ID != "" {
		testID = "plugin-view." + surface.id + "." + initial.ID
	}

	switch strings.ToLower(strings.TrimSpace(initial.Type)) {
	case "", pluginapi.NodeColumn:
		children := make([]core.Node, 0, len(initial.Children))
		hasFillChild := false
		if inFill {
			for _, ch := range initial.Children {
				if pluginViewNodeFillable(ch) {
					hasFillChild = true
					break
				}
			}
		}
		for i, ch := range initial.Children {
			childPath := append(slices.Clone(nodePath), pluginViewPathStep{kind: 0, index: i})
			childFill := inFill && pluginViewNodeFillable(ch)
			children = append(children, w.renderPluginViewNode(cx, surface, popupHost, childPath, ch, childFill))
		}
		style := core.Style{Gap: 8}
		if inFill {
			style = fill.Merge(core.Style{MinHeight: core.Pt(0), MinWidth: core.Pt(0)})
			if !hasFillChild {
				style.Gap = 8
				style.Padding = core.All(10)
			}
		}
		return core.View{TestID: testID, Style: style, Children: children}

	case pluginapi.NodeRow:
		children := make([]core.Node, 0, len(initial.Children))
		for i, ch := range initial.Children {
			childPath := append(slices.Clone(nodePath), pluginViewPathStep{kind: 0, index: i})
			children = append(children, w.renderPluginViewNode(cx, surface, popupHost, childPath, ch, false))
		}
		return core.View{TestID: testID, Style: row.Merge(core.Style{Gap: 8, Wrap: core.Wrap, FlexShrink: core.NoShrink}), Children: children}

	case pluginapi.NodeHeading:
		return core.Text{
			TestID:      testID,
			Role:        core.RoleHeader,
			ContentFunc: func() string { return nodeAt().Text },
			Style:       core.Style{FontWeight: ui.Semibold, LineHeight: 18, FlexShrink: core.NoShrink},
			StyleFunc: func() core.Style {
				return w.textStyle(bodySize).Merge(core.Style{Color: role(cx, "strong")()})
			},
		}

	case pluginapi.NodeText:
		return core.Text{
			TestID:      testID,
			ContentFunc: func() string { return nodeAt().Text },
			Style:       core.Style{LineHeight: 18, FlexShrink: core.NoShrink},
			StyleFunc: func() core.Style {
				v := strings.ToLower(strings.TrimSpace(nodeAt().Variant))
				colorRole := "text"
				if v == "muted" || v == "secondary" {
					colorRole = "textMuted"
				}
				return w.textStyle(bodySize).Merge(core.Style{Color: role(cx, colorRole)()})
			},
		}

	case pluginapi.NodeKV:
		return core.View{
			TestID: testID,
			Style:  row.Merge(core.Style{Gap: 8, MinHeight: core.Pt(22), FlexShrink: core.NoShrink}),
			Children: []core.Node{
				core.Text{
					ContentFunc: func() string { return nodeAt().Key },
					Style:       core.Style{MinWidth: core.Pt(84), FlexShrink: core.NoShrink},
					StyleFunc: func() core.Style {
						return w.textStyle(labelSize).Merge(core.Style{Color: role(cx, "textMuted")()})
					},
				},
				core.Text{
					ContentFunc: func() string { return nodeAt().Value },
					Style:       core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
					StyleFunc: func() core.Style {
						return w.textStyle(bodySize).Merge(core.Style{Color: role(cx, "strong")()})
					},
				},
			},
		}

	case pluginapi.NodeBadge:
		return pluginReactiveBadgeChip(cx, testID, func() string { return nodeAt().Text }, func() string { return nodeAt().Variant })

	case pluginapi.NodeDivider:
		return core.View{
			TestID: testID,
			Style:  core.Style{Height: core.Pt(1), AlignSelf: core.AlignStretch, FlexShrink: core.NoShrink},
			StyleFunc: func() core.Style {
				return core.Style{Background: role(cx, "line")()}
			},
		}

	case pluginapi.NodeButton:
		variant := ui.ButtonOutline
		switch strings.ToLower(strings.TrimSpace(initial.Variant)) {
		case "primary":
			variant = ui.ButtonPrimary
		case "ghost":
			variant = ui.ButtonGhost
		case "danger":
			variant = ui.ButtonDanger
		}
		return ui.Button{
			TestID:   testID,
			TextFunc: func() string { return nodeAt().Text },
			Variant:  variant,
			Disabled: func() bool { return nodeAt().Disabled },
			Style:    core.Style{Height: core.Pt(26), Padding: core.Symmetric(0, 10), CornerRadius: 4, FlexShrink: core.NoShrink},
			OnPress: func() {
				cur := nodeAtUntracked()
				w.dispatchPluginSurfaceEvent(surface, pluginapi.ViewEvent{
					NodeID:    cur.ID,
					EventType: pluginapi.ViewEventClick,
					ActionID:  cur.ActionID,
					Payload:   cur.Payload,
				})
			},
		}

	case pluginapi.NodeList, pluginapi.NodeTree:
		isTree := strings.EqualFold(strings.TrimSpace(initial.Type), pluginapi.NodeTree)
		return w.renderPluginTreeOrList(cx, surface, popupHost, testID, initial.ID, nodeAt, isTree, inFill)

	case pluginapi.NodeDataTable:
		return w.renderPluginDataTable(cx, surface, popupHost, testID, initial.ID, initial.Table, inFill)

	case pluginapi.NodeTabs:
		return w.renderPluginTabs(cx, surface, popupHost, nodePath, testID, initial, nodeAt, inFill)

	case pluginapi.NodeSplit:
		return w.renderPluginSplit(cx, surface, popupHost, nodePath, testID, initial, nodeAt, inFill)

	case pluginapi.NodeToolbar:
		return w.renderPluginToolbarNode(cx, surface, testID, initial.ID, func() []pluginapi.ViewToolbarItem {
			return nodeAt().ToolbarItems
		})

	case pluginapi.NodeInput:
		return w.renderPluginInputNode(cx, surface, testID, initial, nodeAt, nodeAtUntracked)

	case pluginapi.NodeSelect:
		return w.renderPluginSelectNode(cx, surface, testID, initial, nodeAt, nodeAtUntracked)

	case pluginapi.NodeCheckbox:
		return w.renderPluginCheckboxNode(cx, surface, testID, initial, nodeAt, nodeAtUntracked)

	case pluginapi.NodeCode:
		return w.renderPluginCodeNode(cx, testID, initial, nodeAt, inFill)

	case pluginapi.NodeSpinner:
		return w.renderPluginSpinnerNode(cx, testID, nodeAt)

	case pluginapi.NodeProgress:
		return w.renderPluginProgressNode(cx, testID, nodeAt)

	default:
		return core.Text{TestID: testID, ContentFunc: func() string { return nodeAt().Text }}
	}
}

// --- Tree & List (v0.4.0 upgraded, NSGo v0.7.0 cell-hygiene compliant) ---

type flatPluginListItem struct {
	key     string
	item    pluginapi.ViewListItem
	depth   int
	isTree  bool
	hasKids bool
}

func flattenPluginListItems(items []pluginapi.ViewListItem, isTree bool) []flatPluginListItem {
	var out []flatPluginListItem
	seen := make(map[string]int, len(items))
	var walk func(list []pluginapi.ViewListItem, depth int)
	walk = func(list []pluginapi.ViewListItem, depth int) {
		for _, it := range list {
			baseKey := it.ID
			if baseKey == "" {
				baseKey = fmt.Sprintf("idx-%d-%d", depth, len(out))
			}
			key := baseKey
			if n := seen[baseKey]; n > 0 {
				key = fmt.Sprintf("%s#%d", baseKey, n)
			}
			seen[baseKey]++
			hasKids := isTree && (it.HasChildren || len(it.Children) > 0)
			out = append(out, flatPluginListItem{
				key:     key,
				item:    it,
				depth:   depth,
				isTree:  isTree,
				hasKids: hasKids,
			})
			if isTree && it.Expanded && len(it.Children) > 0 {
				walk(it.Children, depth+1)
			}
		}
	}
	walk(items, 0)
	return out
}

func (w *workbench) renderPluginTreeOrList(
	cx *core.Scope,
	surface *pluginViewSurface,
	popupHost *popupMenu,
	testID, nodeID string,
	nodeAt func() pluginapi.ViewNode,
	isTree, inFill bool,
) core.Node {
	flatRows := core.NewMemoFunc(cx, func() []flatPluginListItem {
		return flattenPluginListItems(nodeAt().Items, isTree)
	}, nil)
	roleKind := core.RoleGroup
	if isTree {
		roleKind = core.RoleTree
	}
	listBody := core.View{
		TestID: testID,
		Role:   roleKind,
		Style:  core.Style{Gap: 2, AlignSelf: core.AlignStretch},
		Children: []core.Node{
			core.Each(flatRows.Get, func(r flatPluginListItem) string { return r.key },
				func(cx *core.Scope, rowFn func() flatPluginListItem, _ func() int) core.Node {
					return w.renderPluginFlatListItem(cx, surface, popupHost, nodeID, rowFn)
				}),
		},
	}
	if inFill {
		return core.Scroll{
			Style: fill,
			Children: []core.Node{
				core.View{
					Style:    core.Style{Padding: core.All(4)},
					Children: []core.Node{listBody},
				},
			},
		}
	}
	return listBody
}

func (w *workbench) renderPluginFlatListItem(
	cx *core.Scope,
	surface *pluginViewSurface,
	popupHost *popupMenu,
	nodeID string,
	rowFn func() flatPluginListItem,
) core.Node {
	initial := core.Untracked(cx, rowFn)
	itemTestID := "plugin-view." + surface.id + ".item." + initial.item.ID
	toggleTestID := itemTestID + ".toggle"
	rowRef := new(core.Ref)

	var chevronNode core.Node
	if initial.isTree {
		chevronNode = base.Button{
			TestID:    toggleTestID,
			NoFocus:   true,
			LabelFunc: locales.For(cx).ToggleFolder,
			Expanded:  func() bool { return rowFn().item.Expanded },
			Style:     center.Merge(core.Style{Width: core.Pt(18), Height: core.Pt(20), FlexShrink: core.NoShrink}),
			StyleFunc: func() core.Style {
				if !rowFn().hasKids {
					return core.Style{Visibility: core.VisibilityHidden, PointerEvents: core.PointerEventsNone}
				}
				return core.Style{}
			},
			OnPress: func(core.PressEvent) {
				cur := core.Untracked(cx, rowFn)
				if !cur.hasKids {
					return
				}
				evType := pluginapi.ViewEventExpand
				if cur.item.Expanded {
					evType = pluginapi.ViewEventCollapse
				}
				w.dispatchPluginSurfaceEvent(surface, pluginapi.ViewEvent{
					NodeID:    nodeID,
					ItemID:    cur.item.ID,
					EventType: evType,
					ActionID:  cur.item.ActionID,
					Payload:   cur.item.Payload,
				})
			},
			Children: []core.Node{
				icons.ViewOf(func() icons.Name {
					if rowFn().item.Expanded {
						return icons.ChevronDown
					}
					return icons.ChevronRight
				}, 11, role(cx, "secondary")),
			},
		}
	}

	statusDot := core.Show{
		When: func() bool { return strings.TrimSpace(rowFn().item.StatusDot) != "" },
		Then: func(cx *core.Scope) core.Node {
			return core.View{
				TestID: itemTestID + ".dot",
				Style:  core.Style{Width: core.Pt(7), Height: core.Pt(7), CornerRadius: 4, FlexShrink: core.NoShrink},
				StyleFunc: func() core.Style {
					p := cx.Palette()
					c := p.Colors["textMuted"]
					switch strings.ToLower(strings.TrimSpace(rowFn().item.StatusDot)) {
					case pluginapi.StatusDotConnected:
						c = p.Success
					case pluginapi.StatusDotError:
						c = p.Danger
					case pluginapi.StatusDotReadOnly:
						c = p.Warning
					}
					return core.Style{Background: c}
				},
			}
		},
	}

	leadingIcon := core.Show{
		When: func() bool {
			it := rowFn().item
			return strings.TrimSpace(it.IconSVG) != "" || parsePluginIconOptional(it.Icon) != ""
		},
		Then: func(cx *core.Scope) core.Node {
			return core.Icon{
				SVGFunc: func() *core.SVG {
					it := rowFn().item
					if raw := strings.TrimSpace(it.IconSVG); raw != "" && w.plugins != nil {
						if svg := w.plugins.trySanitizedSVG(raw); svg != nil {
							return svg
						}
					}
					if name := parsePluginIconOptional(it.Icon); name != "" {
						return icons.ThemedSVG(cx, name, 14)
					}
					return nil
				},
				Style:     core.Style{Width: core.Pt(14), Height: core.Pt(14), FlexShrink: core.NoShrink},
				StyleFunc: func() core.Style { return core.Style{Color: role(cx, "icon")()} },
			}
		},
	}

	rowText := core.View{
		Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Gap: 1},
		Children: []core.Node{
			core.Text{
				ContentFunc: func() string { return rowFn().item.Title },
				MaxLines:    1,
				Style:       core.Style{TextOverflow: core.EllipsizeTail},
				StyleFunc: func() core.Style {
					return w.textStyle(bodySize).Merge(core.Style{Color: role(cx, "strong")()})
				},
			},
			core.Show{
				When: func() bool { return rowFn().item.Subtitle != "" },
				Then: func(cx *core.Scope) core.Node {
					return core.Text{
						ContentFunc: func() string { return rowFn().item.Subtitle },
						MaxLines:    1,
						Style:       core.Style{TextOverflow: core.EllipsizeTail},
						StyleFunc: func() core.Style {
							return w.textStyle(labelSize).Merge(core.Style{Color: role(cx, "textMuted")()})
						},
					}
				},
			},
		},
	}

	badge := core.Show{
		When: func() bool { return rowFn().item.Badge != "" },
		Then: func(cx *core.Scope) core.Node {
			return pluginReactiveBadgeChip(cx, "", func() string { return rowFn().item.Badge }, func() string { return "" })
		},
	}

	itemRole := core.RoleOption
	if initial.isTree {
		itemRole = core.RoleTreeItem
	}

	mainBtn := core.View{
		Ref:       rowRef,
		TestID:    itemTestID,
		Role:      itemRole,
		Focusable: func() bool { return true },
		LabelFunc: func() string { return rowFn().item.Title },
		Selected:  func() bool { return rowFn().item.Selected },
		Style:     row.Merge(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Gap: 6, Padding: core.Symmetric(3, 4)}),
		StyleFunc: func() core.Style {
			return core.Style{FocusVisible: hoverStyle(cx).FocusVisible}
		},
		OnPress: func(e core.PressEvent) {
			rowRef.Focus()
			cur := core.Untracked(cx, rowFn)
			evType := pluginapi.ViewEventSelect
			if e.Clicks >= 2 {
				evType = pluginapi.ViewEventActivate
			}
			w.dispatchPluginSurfaceEvent(surface, pluginapi.ViewEvent{
				NodeID:    nodeID,
				ItemID:    cur.item.ID,
				EventType: evType,
				ActionID:  cur.item.ActionID,
				Payload:   cur.item.Payload,
			})
		},
		OnKeyDown: func(e core.KeyEvent) bool {
			if e.Modifiers.Control || e.Modifiers.Alt || e.Modifiers.Platform {
				return false
			}
			cur := core.Untracked(cx, rowFn)
			switch e.Key {
			case "enter":
				w.dispatchPluginSurfaceEvent(surface, pluginapi.ViewEvent{
					NodeID:    nodeID,
					ItemID:    cur.item.ID,
					EventType: pluginapi.ViewEventActivate,
					ActionID:  cur.item.ActionID,
					Payload:   cur.item.Payload,
				})
				return true
			case "space":
				w.dispatchPluginSurfaceEvent(surface, pluginapi.ViewEvent{
					NodeID:    nodeID,
					ItemID:    cur.item.ID,
					EventType: pluginapi.ViewEventSelect,
					ActionID:  cur.item.ActionID,
					Payload:   cur.item.Payload,
				})
				return true
			case "right":
				if cur.hasKids && !cur.item.Expanded {
					w.dispatchPluginSurfaceEvent(surface, pluginapi.ViewEvent{
						NodeID:    nodeID,
						ItemID:    cur.item.ID,
						EventType: pluginapi.ViewEventExpand,
						ActionID:  cur.item.ActionID,
						Payload:   cur.item.Payload,
					})
					return true
				}
			case "left":
				if cur.hasKids && cur.item.Expanded {
					w.dispatchPluginSurfaceEvent(surface, pluginapi.ViewEvent{
						NodeID:    nodeID,
						ItemID:    cur.item.ID,
						EventType: pluginapi.ViewEventCollapse,
						ActionID:  cur.item.ActionID,
						Payload:   cur.item.Payload,
					})
					return true
				}
			}
			return false
		},
		Children: []core.Node{statusDot, leadingIcon, rowText, badge},
	}

	rowChildren := make([]core.Node, 0, 2)
	if chevronNode != nil {
		rowChildren = append(rowChildren, chevronNode)
	}
	rowChildren = append(rowChildren, mainBtn)

	return core.View{
		Style: row.Merge(core.Style{CornerRadius: 4, Gap: 2}),
		StyleFunc: func() core.Style {
			cur := rowFn()
			p := cx.Palette()
			indent := core.Points(cur.depth * 14)
			bg := core.Transparent
			if cur.item.Selected {
				bg = p.Colors["treeSelected"]
				if bg == core.Transparent {
					bg = p.Selection
				}
			}
			hoverBG := p.Colors["treeHover"]
			if cur.item.Selected {
				hoverBG = bg
			}
			return core.Style{
				MinHeight:  core.Pt(w.metrics().row),
				Padding:    core.Edges{Left: 6 + indent, Right: 6},
				Background: bg,
				Hover:      &core.Style{Background: hoverBG},
			}
		},
		OnContextMenu: func(e core.ContextMenuEvent) {
			cur := core.Untracked(cx, rowFn)
			if len(cur.item.ContextMenu) == 0 || popupHost == nil {
				return
			}
			menuItems := buildPluginContextMenuItems(cur.item.ContextMenu, func(mi pluginapi.ViewMenuItem) {
				w.dispatchPluginSurfaceEvent(surface, pluginapi.ViewEvent{
					NodeID:     nodeID,
					ItemID:     cur.item.ID,
					MenuItemID: mi.ID,
					EventType:  pluginapi.ViewEventContextMenu,
					ActionID:   cur.item.ActionID,
					Payload:    cur.item.Payload,
				})
			})
			openPluginPopupMenu(popupHost, menuItems, e.PagePosition, rowRef.Focus)
		},
		Children: rowChildren,
	}
}

func buildPluginContextMenuItems(items []pluginapi.ViewMenuItem, onSelect func(pluginapi.ViewMenuItem)) []contextMenuItem {
	out := make([]contextMenuItem, 0, len(items))
	for _, it := range items {
		if it.Separator {
			out = append(out, contextMenuItem{})
			continue
		}
		captured := it
		var run func()
		if !captured.Disabled && onSelect != nil {
			run = func() { onSelect(captured) }
		}
		out = append(out, contextMenuItem{
			label:    captured.Label,
			icon:     parsePluginIconOptional(captured.Icon),
			disabled: captured.Disabled,
			danger:   captured.Danger,
			run:      run,
		})
	}
	return out
}

func openPluginPopupMenu(popupHost *popupMenu, items []contextMenuItem, at core.Point, restore func()) {
	if popupHost == nil || len(items) == 0 {
		return
	}
	popupHost.open(items, core.Overlay{
		Placement:    core.PlaceBottom,
		Align:        core.AlignStart,
		Offset:       2,
		AnchorBounds: func() core.Bounds { return core.Bounds{Origin: at} },
	}, restore)
}

// --- NodeTabs ---

func (w *workbench) renderPluginTabs(
	cx *core.Scope,
	surface *pluginViewSurface,
	popupHost *popupMenu,
	nodePath []pluginViewPathStep,
	testID string,
	initial pluginapi.ViewNode,
	nodeAt func() pluginapi.ViewNode,
	inFill bool,
) core.Node {
	defaultActive := func(n pluginapi.ViewNode) string {
		if n.ActiveTab != "" {
			for _, t := range n.Tabs {
				if t.ID == n.ActiveTab {
					return t.ID
				}
			}
		}
		if len(n.Tabs) > 0 {
			return n.Tabs[0].ID
		}
		return ""
	}
	lastPluginActive := initial.ActiveTab
	activeTab := core.NewSignal(cx, defaultActive(initial))
	cx.Effect(func() {
		n := nodeAt()
		if n.ActiveTab != lastPluginActive {
			lastPluginActive = n.ActiveTab
			if next := defaultActive(n); next != "" {
				activeTab.Set(next)
			}
		}
	})

	tabButtons := make([]core.Node, 0, len(initial.Tabs))
	for idx, tab := range initial.Tabs {
		i := idx
		tabID := tab.ID
		tabTestID := "plugin-view." + surface.id + "." + initial.ID + ".tab." + tabID
		tabMeta := func() pluginapi.ViewTab {
			n := nodeAt()
			if i >= 0 && i < len(n.Tabs) {
				return n.Tabs[i]
			}
			return tab
		}
		selected := func() bool { return activeTab.Get() == tabID }

		btnChildren := []core.Node{
			core.Text{
				ContentFunc: func() string { return tabMeta().Title },
				MaxLines:    1,
				StyleFunc: func() core.Style {
					s := w.textStyle(labelSize)
					if selected() {
						s.FontWeight = ui.Semibold
						s.Color = role(cx, "strong")()
					} else {
						s.Color = role(cx, "secondary")()
					}
					return s
				},
			},
			core.Show{
				When: func() bool { return tabMeta().Badge != "" },
				Then: func(cx *core.Scope) core.Node {
					return pluginReactiveBadgeChip(cx, "", func() string { return tabMeta().Badge }, func() string { return "" })
				},
			},
		}

		btn := base.Button{
			TestID:    tabTestID,
			Role:      core.RoleTab,
			LabelFunc: func() string { return tabMeta().Title },
			Selected:  selected,
			Style:     row.Merge(core.Style{Height: core.Pt(26), Padding: core.Symmetric(0, 8), Gap: 5, CornerRadius: 4}),
			StyleFunc: func() core.Style {
				p := cx.Palette()
				s := core.Style{Hover: &core.Style{Background: p.SurfaceHover}}
				if selected() {
					s.Background = p.Colors["tabFill"]
					if s.Background == core.Transparent {
						s.Background = p.Selection
					}
					s.Borders = core.Edges{Bottom: 2}
					s.BorderColor = p.Accent
				}
				return s
			},
			OnPress: func(core.PressEvent) {
				activeTab.Set(tabID)
				w.dispatchPluginSurfaceEvent(surface, pluginapi.ViewEvent{
					NodeID:    initial.ID,
					EventType: pluginapi.ViewEventTabSelect,
					TabID:     tabID,
				})
			},
			Children: btnChildren,
		}

		if tab.Closeable {
			closeBtn := iconButton(cx, tabTestID+".close", locales.For(cx).Close, icons.Close, 18, func() {
				w.dispatchPluginSurfaceEvent(surface, pluginapi.ViewEvent{
					NodeID:    initial.ID,
					EventType: pluginapi.ViewEventTabClose,
					TabID:     tabID,
				})
			})
			closeBtn.Children = []core.Node{icons.View(icons.Close, 10, role(cx, "textMuted"))}
			tabButtons = append(tabButtons, core.View{
				Style:    row.Merge(core.Style{Gap: 1, FlexShrink: core.NoShrink}),
				Children: []core.Node{btn, closeBtn},
			})
		} else {
			tabButtons = append(tabButtons, btn)
		}
	}

	strip := core.View{
		Role:  core.RoleTabList,
		Style: row.Merge(core.Style{Gap: 4, Padding: core.Symmetric(2, 6), FlexShrink: core.NoShrink}),
		StyleFunc: func() core.Style {
			return core.Style{
				Borders:     core.Edges{Bottom: 1},
				BorderColor: role(cx, "line")(),
			}
		},
		Children: tabButtons,
	}

	body := core.Dynamic(func(cx *core.Scope) core.Node {
		curID := activeTab.Get()
		for i, tab := range initial.Tabs {
			if tab.ID == curID {
				tabPath := append(slices.Clone(nodePath), pluginViewPathStep{kind: 3, index: i})
				curTabRoot := tab.Root
				if resolved, ok := resolvePluginViewNode(surface.root.GetUntracked(), tabPath); ok {
					curTabRoot = resolved
				}
				return w.renderPluginViewNode(cx, surface, popupHost, tabPath, curTabRoot, inFill)
			}
		}
		return nil
	})

	containerStyle := core.Style{Gap: 0}
	if inFill {
		containerStyle = fill.Merge(core.Style{Overflow: core.Hidden})
	}
	return core.View{
		TestID:   testID,
		Style:    containerStyle,
		Children: []core.Node{strip, core.View{Style: fill.Merge(core.Style{Overflow: core.Hidden}), Children: []core.Node{body}}},
	}
}

// --- NodeSplit ---

func (w *workbench) renderPluginSplit(
	cx *core.Scope,
	surface *pluginViewSurface,
	popupHost *popupMenu,
	nodePath []pluginViewPathStep,
	testID string,
	initial pluginapi.ViewNode,
	nodeAt func() pluginapi.ViewNode,
	inFill bool,
) core.Node {
	axis := base.Horizontal
	if strings.EqualFold(strings.TrimSpace(initial.Direction), pluginapi.SplitVertical) {
		axis = base.Vertical
	}
	clampRatio := func(r float64) float64 {
		if r <= 0 || r >= 1 {
			return 0.5
		}
		return min(0.95, max(0.05, r))
	}
	lastPluginRatio := initial.Ratio
	ratio := core.NewSignal(cx, clampRatio(initial.Ratio))
	cx.Effect(func() {
		r := nodeAt().Ratio
		if r != lastPluginRatio {
			lastPluginRatio = r
			if r > 0 && r < 1 {
				ratio.Set(clampRatio(r))
			}
		}
	})
	sizeSig := core.NewSignal(cx, core.Points(0))

	var firstNode, secondNode core.Node
	if initial.First != nil {
		firstPath := append(slices.Clone(nodePath), pluginViewPathStep{kind: 1})
		firstNode = w.renderPluginViewNode(cx, surface, popupHost, firstPath, *initial.First, true)
	}
	if initial.Second != nil {
		secondPath := append(slices.Clone(nodePath), pluginViewPathStep{kind: 2})
		secondNode = w.renderPluginViewNode(cx, surface, popupHost, secondPath, *initial.Second, true)
	}

	groupStyle := fill
	if !inFill {
		groupStyle = core.Style{Height: core.Pt(320), MinHeight: core.Pt(160), AlignSelf: core.AlignStretch}
	}

	return base.ResizablePanelGroup{
		TestID:          testID,
		Axis:            axis,
		Style:           groupStyle,
		HandleLabel:     locales.ResizeToolWindow(cx),
		HandleStyleFunc: ui.Filled(role(cx, "line")),
		OnLayout: func(b core.Bounds) {
			if axis == base.Vertical {
				sizeSig.Set(b.Size.Height)
			} else {
				sizeSig.Set(b.Size.Width)
			}
		},
		OnResize: func(sizes []core.Points) {
			if len(sizes) == 2 && sizes[0]+sizes[1] > 0 {
				ratio.Set(clampRatio(float64(sizes[0] / (sizes[0] + sizes[1]))))
			}
		},
		Panels: []base.ResizablePanel{
			{
				MinSize: 60,
				Size: func() core.Points {
					total := sizeSig.Get()
					if total <= 0 {
						return 0
					}
					return total * core.Points(ratio.Get())
				},
				Children: []core.Node{firstNode},
			},
			{
				MinSize:  60,
				Children: []core.Node{secondNode},
			},
		},
	}
}

// --- NodeToolbar & Surface Header Toolbar ---

func (w *workbench) renderPluginToolbarNode(
	cx *core.Scope,
	surface *pluginViewSurface,
	testID, nodeID string,
	itemsFn func() []pluginapi.ViewToolbarItem,
) core.Node {
	prefix := "plugin-view." + surface.id + "."
	if nodeID != "" {
		prefix += nodeID + "."
	}
	return core.View{
		TestID: testID,
		Role:   core.RoleToolbar,
		Style:  row.Merge(core.Style{Height: core.Pt(30), Padding: core.Symmetric(0, 8), Gap: 4, FlexShrink: core.NoShrink}),
		StyleFunc: func() core.Style {
			return core.Style{
				Borders:     core.Edges{Bottom: 1},
				BorderColor: role(cx, "line")(),
			}
		},
		Children: []core.Node{
			w.renderPluginToolbarGroup(cx, surface, nodeID, itemsFn, prefix),
		},
	}
}

func (w *workbench) renderPluginToolbarGroup(
	cx *core.Scope,
	surface *pluginViewSurface,
	parentNodeID string,
	itemsFn func() []pluginapi.ViewToolbarItem,
	testIDPrefix string,
) core.Node {
	shapeMemo := core.NewMemo(cx, func() string {
		return computePluginToolbarShape(itemsFn())
	})
	return core.Dynamic(func(cx *core.Scope) core.Node {
		shapeMemo.Get()
		initial := core.Untracked(cx, itemsFn)
		if len(initial) == 0 {
			return nil
		}
		children := make([]core.Node, 0, len(initial))
		for idx, item := range initial {
			i := idx
			itemAt := func() pluginapi.ViewToolbarItem {
				cur := itemsFn()
				if i >= 0 && i < len(cur) {
					return cur[i]
				}
				return item
			}
			itemAtUntracked := func() pluginapi.ViewToolbarItem {
				cur := core.Untracked(cx, itemsFn)
				if i >= 0 && i < len(cur) {
					return cur[i]
				}
				return item
			}
			children = append(children, w.renderPluginToolbarItem(cx, surface, parentNodeID, testIDPrefix, item, itemAt, itemAtUntracked))
		}
		return core.View{
			Style:    row.Merge(core.Style{Gap: 4, AlignItems: core.AlignCenter, FlexShrink: core.NoShrink}),
			Children: children,
		}
	})
}

func (w *workbench) renderPluginToolbarItem(
	cx *core.Scope,
	surface *pluginViewSurface,
	parentNodeID, testIDPrefix string,
	initial pluginapi.ViewToolbarItem,
	itemAt func() pluginapi.ViewToolbarItem,
	itemAtUntracked func() pluginapi.ViewToolbarItem,
) core.Node {
	itemTestID := ""
	if initial.ID != "" {
		itemTestID = testIDPrefix + initial.ID
	}
	targetNodeID := func(cur pluginapi.ViewToolbarItem) string {
		if cur.ID != "" {
			return cur.ID
		}
		return parentNodeID
	}
	targetItemID := func(cur pluginapi.ViewToolbarItem) string {
		if parentNodeID != "" {
			return cur.ID
		}
		return ""
	}

	switch strings.ToLower(strings.TrimSpace(initial.Kind)) {
	case pluginapi.ToolbarItemSeparator:
		return core.View{
			Style: core.Style{Width: core.Pt(1), Height: core.Pt(16), Margin: core.Symmetric(0, 2), FlexShrink: core.NoShrink},
			StyleFunc: func() core.Style {
				return core.Style{Background: role(cx, "line")()}
			},
		}

	case pluginapi.ToolbarItemSpacer:
		return core.View{Style: core.Style{FlexGrow: 1, MinWidth: core.Pt(4)}}

	case pluginapi.ToolbarItemBadge:
		return pluginReactiveBadgeChip(cx, itemTestID, func() string {
			cur := itemAt()
			if cur.Label != "" {
				return cur.Label
			}
			return cur.Value
		}, func() string {
			cur := itemAt()
			if cur.Danger {
				return "danger"
			}
			if cur.Primary {
				return "primary"
			}
			if cur.Active {
				return "success"
			}
			return ""
		})

	case pluginapi.ToolbarItemInput:
		lastPluginVal := initial.Value
		localVal := core.NewSignal(cx, initial.Value)
		cx.Effect(func() {
			next := itemAt().Value
			if next != lastPluginVal {
				lastPluginVal = next
				if next != localVal.GetUntracked() {
					localVal.Set(next)
				}
			}
		})
		return ui.Input{
			TestID:          itemTestID,
			LabelFunc:       func() string { return pluginFirstNonEmpty(itemAt().Label, itemAt().Placeholder, itemAt().ID) },
			PlaceholderFunc: func() string { return itemAt().Placeholder },
			Value:           localVal.Get,
			Disabled:        func() bool { return itemAt().Disabled },
			Style:           core.Style{Width: core.Pt(140), Height: core.Pt(24), Padding: core.Symmetric(0, 6), FontSize: labelSize, FlexShrink: core.NoShrink},
			OnChange: func(s string) {
				localVal.Set(s)
				cur := itemAtUntracked()
				w.dispatchPluginSurfaceEvent(surface, pluginapi.ViewEvent{
					NodeID:    targetNodeID(cur),
					ItemID:    targetItemID(cur),
					ActionID:  cur.ID,
					EventType: pluginapi.ViewEventChange,
					Value:     s,
				})
			},
			OnSubmit: func(s string) {
				cur := itemAtUntracked()
				w.dispatchPluginSurfaceEvent(surface, pluginapi.ViewEvent{
					NodeID:    targetNodeID(cur),
					ItemID:    targetItemID(cur),
					ActionID:  cur.ID,
					EventType: pluginapi.ViewEventSubmit,
					Value:     s,
				})
			},
		}

	case pluginapi.ToolbarItemSelect:
		lastPluginVal := initial.Value
		localVal := core.NewSignal(cx, initial.Value)
		cx.Effect(func() {
			next := itemAt().Value
			if next != lastPluginVal {
				lastPluginVal = next
				if next != localVal.GetUntracked() {
					localVal.Set(next)
				}
			}
		})
		return ui.Select[string]{
			TestID:          itemTestID,
			LabelFunc:       func() string { return pluginFirstNonEmpty(itemAt().Label, itemAt().Placeholder, itemAt().ID) },
			PlaceholderFunc: func() string { return itemAt().Placeholder },
			OptionsFunc: func() []ui.Option[string] {
				return pluginStringOptions(itemAt().Options)
			},
			Value:    localVal.Get,
			Disabled: func() bool { return itemAt().Disabled },
			Style:    core.Style{Width: core.Pt(120), Height: core.Pt(24), Padding: core.Symmetric(0, 6), FontSize: labelSize, FlexShrink: core.NoShrink},
			OnChange: func(val string) {
				localVal.Set(val)
				cur := itemAtUntracked()
				w.dispatchPluginSurfaceEvent(surface, pluginapi.ViewEvent{
					NodeID:    targetNodeID(cur),
					ItemID:    targetItemID(cur),
					ActionID:  cur.ID,
					EventType: pluginapi.ViewEventChange,
					Value:     val,
				})
			},
		}

	case pluginapi.ToolbarItemToggle:
		lastPluginActive := initial.Active
		activeSig := core.NewSignal(cx, initial.Active)
		cx.Effect(func() {
			next := itemAt().Active
			if next != lastPluginActive {
				lastPluginActive = next
				activeSig.Set(next)
			}
		})
		return w.renderPluginToolbarButton(cx, itemTestID, itemAt, activeSig.Get, func() {
			next := !activeSig.GetUntracked()
			activeSig.Set(next)
			cur := itemAtUntracked()
			w.dispatchPluginSurfaceEvent(surface, pluginapi.ViewEvent{
				NodeID:    targetNodeID(cur),
				ItemID:    targetItemID(cur),
				ActionID:  cur.ID,
				EventType: pluginapi.ViewEventToolbar,
				Value:     cur.Value,
				BoolValue: next,
			})
		})

	default: // ToolbarItemButton
		return w.renderPluginToolbarButton(cx, itemTestID, itemAt, nil, func() {
			cur := itemAtUntracked()
			w.dispatchPluginSurfaceEvent(surface, pluginapi.ViewEvent{
				NodeID:    targetNodeID(cur),
				ItemID:    targetItemID(cur),
				ActionID:  cur.ID,
				EventType: pluginapi.ViewEventToolbar,
				Value:     cur.Value,
			})
		})
	}
}

func (w *workbench) renderPluginToolbarButton(
	cx *core.Scope,
	testID string,
	itemAt func() pluginapi.ViewToolbarItem,
	selected func() bool,
	onPress func(),
) core.Node {
	iconNode := core.Show{
		When: func() bool {
			cur := itemAt()
			return strings.TrimSpace(cur.IconSVG) != "" || parsePluginIconOptional(cur.Icon) != ""
		},
		Then: func(cx *core.Scope) core.Node {
			return core.Icon{
				SVGFunc: func() *core.SVG {
					cur := itemAt()
					if raw := strings.TrimSpace(cur.IconSVG); raw != "" && w.plugins != nil {
						if svg := w.plugins.trySanitizedSVG(raw); svg != nil {
							return svg
						}
					}
					if name := parsePluginIconOptional(cur.Icon); name != "" {
						return icons.ThemedSVG(cx, name, 13)
					}
					return nil
				},
				Style:     core.Style{Width: core.Pt(13), Height: core.Pt(13), FlexShrink: core.NoShrink},
				StyleFunc: func() core.Style { return core.Style{Color: ui.Inherited()} },
			}
		},
	}
	labelNode := core.Show{
		When: func() bool { return itemAt().Label != "" },
		Then: func(cx *core.Scope) core.Node {
			return core.Text{
				ContentFunc: func() string { return itemAt().Label },
				MaxLines:    1,
				StyleFunc: func() core.Style {
					return w.textStyle(labelSize).Merge(core.Style{Color: ui.Inherited()})
				},
			}
		},
	}
	var tooltipNode core.Node
	if core.Untracked(cx, itemAt).Tooltip != "" {
		tooltipNode = core.Text{ContentFunc: func() string { return itemAt().Tooltip }}
	}
	return base.Button{
		TestID:    testID,
		LabelFunc: func() string { return pluginFirstNonEmpty(itemAt().Tooltip, itemAt().Label, itemAt().ID) },
		Tooltip:   tooltipNode,
		Selected:  selected,
		Disabled:  func() bool { return itemAt().Disabled },
		Style:     row.Merge(core.Style{Height: core.Pt(22), MinWidth: core.Pt(22), Padding: core.Symmetric(0, 6), Gap: 4, CornerRadius: 4, JustifyContent: core.JustifyCenter, FlexShrink: core.NoShrink}),
		StyleFunc: func() core.Style {
			cur := itemAt()
			p := cx.Palette()
			isSelected := selected != nil && selected()
			s := core.Style{
				Color:        role(cx, "icon")(),
				Hover:        &core.Style{Background: p.SurfaceHover, Color: role(cx, "strong")()},
				Active:       &core.Style{Background: p.SurfacePressed},
				FocusVisible: hoverStyle(cx).FocusVisible,
				Disabled:     &core.Style{Opacity: core.Alpha(0.45)},
			}
			switch {
			case cur.Danger:
				s.Color = p.Danger
				s.Hover = &core.Style{Background: p.Danger.Faded(0.14), Color: p.Danger}
			case cur.Primary:
				onAccent := ui.ColorsOf(cx).OnAccent()
				s.Background = p.Accent
				s.Color = onAccent
				s.Hover = &core.Style{Background: p.AccentHover, Color: onAccent}
			case isSelected:
				s.Background = p.Selection
				s.Color = p.Accent
				s.Hover = &core.Style{Background: p.Selection, Color: p.Accent}
			}
			return s
		},
		OnPress: func(core.PressEvent) {
			if onPress != nil {
				onPress()
			}
		},
		Children: []core.Node{iconNode, labelNode},
	}
}

// --- Controlled Native Controls: Input, Select, Checkbox ---

func (w *workbench) renderPluginInputNode(
	cx *core.Scope,
	surface *pluginViewSurface,
	testID string,
	initial pluginapi.ViewNode,
	nodeAt func() pluginapi.ViewNode,
	nodeAtUntracked func() pluginapi.ViewNode,
) core.Node {
	lastPluginVal := initial.Value
	localVal := core.NewSignal(cx, initial.Value)
	cx.Effect(func() {
		next := nodeAt().Value
		if next != lastPluginVal {
			lastPluginVal = next
			if next != localVal.GetUntracked() {
				localVal.Set(next)
			}
		}
	})
	return ui.Input{
		TestID:          testID,
		LabelFunc:       func() string { return pluginFirstNonEmpty(nodeAt().Label, nodeAt().Placeholder, nodeAt().ID) },
		PlaceholderFunc: func() string { return nodeAt().Placeholder },
		Value:           localVal.Get,
		Readonly:        initial.ReadOnly,
		Disabled:        func() bool { return nodeAt().Disabled },
		Style:           core.Style{Height: core.Pt(26), AlignSelf: core.AlignStretch, FlexShrink: core.NoShrink},
		OnChange: func(s string) {
			localVal.Set(s)
			cur := nodeAtUntracked()
			w.dispatchPluginSurfaceEvent(surface, pluginapi.ViewEvent{
				NodeID:    cur.ID,
				EventType: pluginapi.ViewEventChange,
				ActionID:  cur.ActionID,
				Payload:   cur.Payload,
				Value:     s,
			})
		},
		OnSubmit: func(s string) {
			cur := nodeAtUntracked()
			w.dispatchPluginSurfaceEvent(surface, pluginapi.ViewEvent{
				NodeID:    cur.ID,
				EventType: pluginapi.ViewEventSubmit,
				ActionID:  cur.ActionID,
				Payload:   cur.Payload,
				Value:     s,
			})
		},
	}
}

func (w *workbench) renderPluginSelectNode(
	cx *core.Scope,
	surface *pluginViewSurface,
	testID string,
	initial pluginapi.ViewNode,
	nodeAt func() pluginapi.ViewNode,
	nodeAtUntracked func() pluginapi.ViewNode,
) core.Node {
	lastPluginVal := initial.Value
	localVal := core.NewSignal(cx, initial.Value)
	cx.Effect(func() {
		next := nodeAt().Value
		if next != lastPluginVal {
			lastPluginVal = next
			if next != localVal.GetUntracked() {
				localVal.Set(next)
			}
		}
	})
	return ui.Select[string]{
		TestID:          testID,
		LabelFunc:       func() string { return pluginFirstNonEmpty(nodeAt().Label, nodeAt().Placeholder, nodeAt().ID) },
		PlaceholderFunc: func() string { return nodeAt().Placeholder },
		OptionsFunc:     func() []ui.Option[string] { return pluginStringOptions(nodeAt().Options) },
		Value:           localVal.Get,
		Disabled:        func() bool { return nodeAt().Disabled },
		Style:           core.Style{Height: core.Pt(26), FlexShrink: core.NoShrink},
		OnChange: func(val string) {
			localVal.Set(val)
			cur := nodeAtUntracked()
			w.dispatchPluginSurfaceEvent(surface, pluginapi.ViewEvent{
				NodeID:    cur.ID,
				EventType: pluginapi.ViewEventChange,
				ActionID:  cur.ActionID,
				Payload:   cur.Payload,
				Value:     val,
			})
		},
	}
}

func (w *workbench) renderPluginCheckboxNode(
	cx *core.Scope,
	surface *pluginViewSurface,
	testID string,
	initial pluginapi.ViewNode,
	nodeAt func() pluginapi.ViewNode,
	nodeAtUntracked func() pluginapi.ViewNode,
) core.Node {
	lastPluginChecked := initial.Checked
	localChecked := core.NewSignal(cx, initial.Checked)
	cx.Effect(func() {
		next := nodeAt().Checked
		if next != lastPluginChecked {
			lastPluginChecked = next
			localChecked.Set(next)
		}
	})
	return ui.Checkbox{
		TestID:   testID,
		TextFunc: func() string { return pluginFirstNonEmpty(nodeAt().Label, nodeAt().Text) },
		Checked:  localChecked.Get,
		Disabled: func() bool { return nodeAt().Disabled },
		Style:    core.Style{FlexShrink: core.NoShrink},
		OnChange: func(v bool) {
			localChecked.Set(v)
			cur := nodeAtUntracked()
			w.dispatchPluginSurfaceEvent(surface, pluginapi.ViewEvent{
				NodeID:    cur.ID,
				EventType: pluginapi.ViewEventChange,
				ActionID:  cur.ActionID,
				Payload:   cur.Payload,
				BoolValue: v,
			})
		},
	}
}

// --- NodeCode, NodeSpinner, NodeProgress ---

func (w *workbench) renderPluginCodeNode(
	cx *core.Scope,
	testID string,
	initial pluginapi.ViewNode,
	nodeAt func() pluginapi.ViewNode,
	inFill bool,
) core.Node {
	font := core.Untracked(cx, w.currentEditorFont.Get)
	const lineHeight core.Points = 18
	boxStyle := core.Style{
		BorderWidth:  1,
		CornerRadius: 4,
		Overflow:     core.Hidden,
	}
	if inFill && initial.MaxLines <= 0 {
		boxStyle = fill.Merge(boxStyle)
	}
	return core.View{
		TestID: testID,
		Style:  boxStyle,
		StyleFunc: func() core.Style {
			p := cx.Palette()
			s := core.Style{
				Background:  p.Colors["editorSurface"],
				BorderColor: role(cx, "line")(),
			}
			if s.Background == core.Transparent {
				s.Background = p.Surface
			}
			n := nodeAt()
			if n.MaxLines > 0 {
				s.Height = core.Pt(core.Points(n.MaxLines)*lineHeight + 12)
				s.FlexShrink = core.NoShrink
			} else if !inFill {
				lines := max(3, min(14, strings.Count(n.Text, "\n")+1))
				s.Height = core.Pt(core.Points(lines)*lineHeight + 12)
				s.FlexShrink = core.NoShrink
			}
			return s
		},
		Children: []core.Node{
			editor.Editor{
				TestID:     testID + ".editor",
				Label:      pluginFirstNonEmpty(initial.Label, initial.Language, "Code"),
				Language:   strings.TrimSpace(initial.Language),
				ReadOnly:   true,
				NoFolding:  true,
				FontFamily: font.fontFamily(),
				FontSize:   12,
				LineHeight: lineHeight,
				Value:      func() string { return nodeAt().Text },
				Style:      fill,
			},
		},
	}
}

func (w *workbench) renderPluginSpinnerNode(cx *core.Scope, testID string, nodeAt func() pluginapi.ViewNode) core.Node {
	return core.View{
		TestID: testID,
		Style:  row.Merge(core.Style{Gap: 8, AlignItems: core.AlignCenter, FlexShrink: core.NoShrink}),
		Children: []core.Node{
			ui.Spinner{
				Size:      16,
				LabelFunc: func() string { return pluginFirstNonEmpty(nodeAt().Text, locales.For(cx).PluginStageResolving()) },
			},
			core.Show{
				When: func() bool { return nodeAt().Text != "" },
				Then: func(cx *core.Scope) core.Node {
					return core.Text{
						ContentFunc: func() string { return nodeAt().Text },
						StyleFunc: func() core.Style {
							return w.textStyle(labelSize).Merge(core.Style{Color: role(cx, "textMuted")()})
						},
					}
				},
			},
		},
	}
}

func (w *workbench) renderPluginProgressNode(cx *core.Scope, testID string, nodeAt func() pluginapi.ViewNode) core.Node {
	progressPct := func() float32 {
		v := nodeAt().Progress
		if v <= 0 {
			return 0
		}
		if v <= 1.0 {
			v *= 100
		}
		if v > 100 {
			v = 100
		}
		return float32(v)
	}
	return core.View{
		TestID: testID,
		Style:  core.Style{Gap: 4, AlignSelf: core.AlignStretch, FlexShrink: core.NoShrink},
		Children: []core.Node{
			core.Show{
				When: func() bool { return nodeAt().Text != "" },
				Then: func(cx *core.Scope) core.Node {
					return core.Text{
						ContentFunc: func() string { return nodeAt().Text },
						StyleFunc: func() core.Style {
							return w.textStyle(labelSize).Merge(core.Style{Color: role(cx, "textMuted")()})
						},
					}
				},
			},
			ui.Progress{
				TestID:        testID + ".bar",
				LabelFunc:     func() string { return pluginFirstNonEmpty(nodeAt().Text, "Progress") },
				Value:         progressPct,
				Indeterminate: func() bool { return nodeAt().Indeterminate },
				Style:         core.Style{AlignSelf: core.AlignStretch},
			},
		},
	}
}

func pluginStringOptions(options []string) []ui.Option[string] {
	out := make([]ui.Option[string], len(options))
	for i, opt := range options {
		out[i] = ui.Option[string]{Value: opt, Label: opt}
	}
	return out
}

func pluginFirstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func pluginBadgeChip(cx *core.Scope, testID, text, variant string) core.Node {
	return pluginReactiveBadgeChip(cx, testID, func() string { return text }, func() string { return variant })
}

func pluginReactiveBadgeChip(cx *core.Scope, testID string, textFn, variantFn func() string) core.Node {
	return core.View{
		TestID: testID,
		Style: center.Merge(core.Style{
			Height:       core.Pt(20),
			Padding:      core.Symmetric(0, 6),
			CornerRadius: 6,
			FlexShrink:   core.NoShrink,
		}),
		StyleFunc: func() core.Style {
			p := cx.Palette()
			bg := p.Colors["inactiveRow"]
			fg := p.Colors["secondary"]
			variant := ""
			if variantFn != nil {
				variant = variantFn()
			}
			switch strings.ToLower(strings.TrimSpace(variant)) {
			case "official", "primary", "info":
				bg = p.Selection
				fg = p.Accent
			case "verified", "success":
				bg = p.Success.Faded(0.16)
				fg = p.Success
			case "warning":
				bg = p.Warning.Faded(0.16)
				fg = p.Warning
			case "danger", "error":
				bg = p.Danger.Faded(0.16)
				fg = p.Danger
			}
			return core.Style{Background: bg, Color: fg}
		},
		Children: []core.Node{
			core.Text{
				ContentFunc: textFn,
				Style:       core.Style{FontSize: tinySize, FontWeight: ui.Semibold},
			},
		},
	}
}

// pluginInstallStatusBar renders an active background plugin install/update
// progress indicator in the bottom status bar with click-to-open and cancel.
func (w *workbench) pluginInstallStatusBar(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		if w.plugins == nil {
			return nil
		}
		jobs := w.plugins.activeInstallJobs()
		if len(jobs) == 0 {
			return nil
		}
		tr := locales.For(cx)
		primary := jobs[0]
		primaryID := primary.pluginID
		totalCount := len(jobs)

		var summaryFn func() string
		var indeterminateFn func() bool
		var valueFn func() float32
		if totalCount == 1 {
			sig := w.plugins.installJobSignal(primaryID)
			summaryFn = func() string {
				snap := sig.Get()
				stageText := pluginInstallStageSummary(tr, snap, false)
				if snap.isUpdate {
					return tr.PluginStatusBarUpdating(snap.pluginName, stageText)
				}
				return tr.PluginStatusBarInstalling(snap.pluginName, stageText)
			}
			indeterminateFn = func() bool {
				_, ind := pluginInstallProgressPercent(sig.Get())
				return ind
			}
			valueFn = func() float32 {
				pct, _ := pluginInstallProgressPercent(sig.Get())
				return pct
			}
		} else {
			summaryFn = func() string {
				return tr.PluginStatusBarInstallingMultiple(fmt.Sprintf("%d", totalCount))
			}
			indeterminateFn = func() bool { return true }
			valueFn = func() float32 { return 0 }
		}

		children := []core.Node{
			base.Button{
				TestID:    "status-bar.plugin-install.open",
				LabelFunc: summaryFn,
				Tooltip:   core.Text{ContentFunc: tr.PluginStatusBarTooltip},
				OnPress:   func(core.PressEvent) { w.showSettingsPage(fileIconThemesPage) },
				StyleFunc: func() core.Style {
					return statusBarButtonStyle(cx, w.metrics().status).Merge(core.Style{Gap: 6})
				},
				Children: []core.Node{
					w.busySpinner(cx, 12, summaryFn),
					core.Text{
						TestID:      "status-bar.plugin-install.text",
						ContentFunc: summaryFn,
						MaxLines:    1,
						Style:       core.Style{FontSize: labelSize, TextOverflow: core.EllipsizeTail},
					},
					ui.Progress{
						TestID:        "status-bar.plugin-install.progress",
						LabelFunc:     summaryFn,
						Indeterminate: indeterminateFn,
						Value:         valueFn,
						Style:         core.Style{Width: core.Pt(64), Height: core.Pt(4), FlexShrink: core.NoShrink},
					},
				},
			},
		}
		if totalCount == 1 {
			children = append(children, iconButton(cx, "status-bar.plugin-install.cancel", tr.PluginCancelInstall, icons.Close, 18, func() {
				if w.plugins != nil {
					w.plugins.cancelInstall(primaryID)
				}
			}))
		}

		return core.View{
			TestID:   "status-bar.plugin-install",
			Role:     core.RoleStatus,
			Style:    row.Merge(core.Style{Gap: 4, AlignItems: core.AlignCenter, Height: core.Pct(100), FlexShrink: core.NoShrink}),
			Children: children,
		}
	})
}

func pluginInstallProgressPercent(snap pluginInstallSnapshot) (float32, bool) {
	if snap.stage != plugins.InstallStageDownloading || snap.totalBytes <= 0 {
		return 0, true
	}
	pct := float32(snap.bytesDownloaded) * 100 / float32(snap.totalBytes)
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	return pct, false
}

func pluginInstallStageSummary(tr locales.Messages, snap pluginInstallSnapshot, detailed bool) string {
	switch snap.stage {
	case plugins.InstallStageResolving, "":
		return tr.PluginStageResolving()
	case plugins.InstallStageDownloading:
		if snap.totalBytes > 0 {
			pct := min(max(int(snap.bytesDownloaded*100/snap.totalBytes), 0), 100)
			if detailed {
				return tr.PluginStageDownloadingDetail(
					fmt.Sprintf("%d", pct),
					formatByteCount(snap.bytesDownloaded),
					formatByteCount(snap.totalBytes),
				)
			}
			return tr.PluginStageDownloadingPercent(fmt.Sprintf("%d", pct))
		}
		if snap.bytesDownloaded > 0 {
			return tr.PluginStageDownloadingBytes(formatByteCount(snap.bytesDownloaded))
		}
		return tr.PluginStageDownloading()
	case plugins.InstallStageVerifying:
		return tr.PluginStageVerifying()
	case plugins.InstallStageExtracting:
		return tr.PluginStageExtracting()
	case plugins.InstallStageInstalling:
		return tr.PluginStageInstalling()
	case plugins.InstallStageRollingBack:
		return tr.PluginStageRollingBack()
	default:
		return tr.PluginStageInstalling()
	}
}

// pluginStatusBarItems renders status bar widgets registered via
// nativeidea.views.v1 setStatusBarItem.
func (w *workbench) pluginStatusBarItems(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		if w.plugins == nil {
			return nil
		}
		items := w.plugins.sortedStatusItems()
		if len(items) == 0 {
			return nil
		}
		nodes := make([]core.Node, 0, len(items))
		for _, it := range items {
			captured := it.req
			if captured.ActionID != "" {
				nodes = append(nodes, base.Button{
					TestID:    "plugin-status." + captured.ID,
					Label:     captured.Text,
					Tooltip:   core.Text{Content: captured.Tooltip},
					OnPress:   func(core.PressEvent) { w.runAction(captured.ActionID) },
					StyleFunc: func() core.Style { return statusBarButtonStyle(cx, w.metrics().status) },
					Children:  []core.Node{core.Text{Content: captured.Text}},
				})
			} else {
				nodes = append(nodes, core.Text{
					TestID:  "plugin-status." + captured.ID,
					Content: captured.Text,
				})
			}
		}
		return core.View{Style: row.Merge(core.Style{Gap: 10, Height: core.Pct(100)}), Children: nodes}
	})
}

// pluginSettingsPageView renders a declarative settings subpage registered via
// nativeidea.settings.v1 or static settings_schema.
func (w *workbench) pluginSettingsPageView(cx *core.Scope, d *settingsDialog, pageID string) core.Node {
	tr := locales.For(cx)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		if w.plugins == nil {
			return w.pluginsSettingsView(cx, d)
		}
		w.plugins.revision.Get()
		entry, ok := w.plugins.settingsPages[pageID]
		if !ok {
			return w.pluginsSettingsView(cx, d)
		}
		nodes := []core.Node{}
		if entry.req.Description != "" {
			nodes = append(nodes, core.Text{
				Content:   entry.req.Description,
				Style:     core.Style{LineHeight: 18},
				StyleFunc: ui.Colored(role(cx, "textMuted")),
			})
		}
		lastSection := ""
		for _, field := range entry.req.Fields {
			f := field
			if sec := strings.TrimSpace(f.Section); sec != "" && sec != lastSection {
				lastSection = sec
				secTitle := sec
				nodes = append(nodes, settingsSectionTitle(cx, func() string { return secTitle }))
			}
			fieldID := "settings.plugin." + entry.pluginID + "." + f.Key
			readVal := func() any {
				all := w.pluginPreferences.Get()
				if scoped, exists := all[entry.pluginID]; exists {
					if v, ok := scoped[f.Key]; ok {
						return v
					}
				}
				return f.Default
			}
			writeVal := func(v any) {
				_ = w.plugins.setScopedPreference(entry.pluginID, f.Key, v)
			}
			nodes = append(nodes, w.renderPluginSettingsFieldControl(cx, fieldID, f, readVal, writeVal))
			if f.Description != "" {
				nodes = append(nodes, core.Text{
					Content:   f.Description,
					Style:     core.Style{FontSize: labelSize, Margin: core.Edges{Left: 4}},
					StyleFunc: ui.Colored(role(cx, "textMuted")),
				})
			}
		}
		return settingsPage(cx, pageID, []func() string{tr.WelcomePlugins, func() string { return entry.req.Title }}, nodes...)
	})
}
