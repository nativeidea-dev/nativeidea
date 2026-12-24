package workbench

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	endpointsPaneID = "endpoints"
	endpointsToolID = "toolwindow.endpoints"
)

type projectEndpoints struct {
	items           *core.Signal[[]workspace.Endpoint]
	loading         *core.Signal[bool]
	errorText       *core.Signal[string]
	query           *core.Signal[string]
	methodFilter    *core.Signal[string]
	frameworkFilter *core.Signal[string]
	selected        *core.Signal[string]
	loaded          bool
	requestID       uint64
	index           *workspace.EndpointIndex
	listRef         base.TreeRef
}

func newProjectEndpoints(cx *core.Scope) *projectEndpoints {
	return &projectEndpoints{
		items:           core.NewSignalFunc(cx, []workspace.Endpoint(nil), func(a, b []workspace.Endpoint) bool { return slices.EqualFunc(a, b, workspace.Endpoint.Equal) }),
		loading:         core.NewSignal(cx, false),
		errorText:       core.NewSignal(cx, ""),
		query:           core.NewSignal(cx, ""),
		methodFilter:    core.NewSignal(cx, "ALL"),
		frameworkFilter: core.NewSignal(cx, "ALL"),
		selected:        core.NewSignal(cx, ""),
		index:           workspace.NewEndpointIndex(),
	}
}

func (w *workbench) toggleEndpoints() {
	tree := w.project.Get()
	if tree == nil {
		return
	}
	if w.hideFocusedDock(tree, endpointsPaneID) {
		return
	}
	tree.docks.show(endpointsPaneID)
	if !tree.endpoints.loaded {
		w.refreshEndpoints(tree)
	}
	w.focusDock(tree, endpointsPaneID, tree.endpoints.listRef.Focus)
}

func (w *workbench) refreshEndpoints(tree *projectTree) {
	if tree == nil || tree.root == nil || tree.endpoints == nil {
		return
	}
	ep := tree.endpoints
	ep.loaded = true
	ep.requestID++
	reqID := ep.requestID
	ep.loading.Set(true)
	ep.errorText.Set("")
	overlays := w.draftOverlays()
	ctx := tree.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	root := tree.root
	idx := ep.index
	go func() {
		var (
			found []workspace.Endpoint
			err   error
		)
		if idx != nil {
			found, err = idx.Discover(ctx, root, overlays)
		} else {
			found, err = workspace.DiscoverEndpoints(ctx, root, overlays)
		}
		w.cx.Post(func() {
			if w.project.Get() != tree || ep.requestID != reqID {
				return
			}
			ep.loading.Set(false)
			if err != nil {
				ep.errorText.Set(w.reason(err))
				return
			}
			ep.items.Set(found)
			if cur := ep.selected.Get(); cur != "" {
				if !slices.ContainsFunc(found, func(item workspace.Endpoint) bool { return item.ID() == cur }) {
					ep.selected.Set("")
				}
			}
			if ep.selected.Get() == "" && len(found) > 0 {
				ep.selected.Set(found[0].ID())
			}
		})
	}()
}

func (w *workbench) jumpToEndpointSource(tree *projectTree, ep workspace.Endpoint) {
	if tree == nil || tree.root == nil || ep.File == "" {
		return
	}
	pos := editor.Position{Line: ep.Line, Column: ep.Column}
	w.openEditor(tree.root, ep.File, editorOpening{position: &pos})
}

func (w *workbench) openEndpointInHTTPClient(tree *projectTree, ep workspace.Endpoint) {
	if tree == nil {
		return
	}
	// Prefer an active Spring Boot service only when it matches this endpoint's module
	// (or when the endpoint has no explicit static BaseURL), avoiding cross-module clobbering.
	if tree.services != nil && strings.HasPrefix(ep.Framework, "Spring") && ep.Direction != workspace.EndpointDirectionClient {
		rootName := ""
		if tree.root != nil {
			rootName = filepath.Base(tree.root.Path)
		}
		if sb := tree.services.activeSpringBootBaseURLForModule(ep.Module, rootName, ep.BaseURL != ""); sb != "" {
			ep.BaseURL = sb
		}
	}
	content := workspace.FormatEndpointHTTPRequest(ep)
	w.createScratch("endpoints", "http", content, nil)
}

func endpointMethodRole(method string) string {
	switch strings.ToUpper(method) {
	case "GET", "HEAD":
		return "success"
	case "POST":
		return "info"
	case "PUT", "PATCH":
		return "warning"
	case "DELETE":
		return "danger"
	default:
		return "textMuted"
	}
}

func filterEndpoints(all []workspace.Endpoint, method, framework, query string) []workspace.Endpoint {
	q := strings.ToLower(strings.TrimSpace(query))
	out := make([]workspace.Endpoint, 0, len(all))
	for _, ep := range all {
		if method != "" && method != "ALL" && !strings.EqualFold(ep.Method, method) {
			continue
		}
		if framework != "" && framework != "ALL" && !strings.EqualFold(ep.Framework, framework) {
			continue
		}
		if q != "" {
			haystack := strings.ToLower(ep.Method + " " + ep.Path + " " + ep.Handler + " " + ep.Framework + " " + ep.File)
			if !strings.Contains(haystack, q) {
				continue
			}
		}
		out = append(out, ep)
	}
	return out
}

func (w *workbench) endpointsView(cx *core.Scope, tree *projectTree) core.Node {
	tr := locales.For(cx)
	state := tree.endpoints

	cx.Effect(func() {
		if tree.docks.visible(endpointsPaneID) && !state.loaded {
			w.refreshEndpoints(tree)
		}
	})

	filtered := core.NewMemoFunc(cx, func() []workspace.Endpoint {
		return filterEndpoints(state.items.Get(), state.methodFilter.Get(), state.frameworkFilter.Get(), state.query.Get())
	}, func(a, b []workspace.Endpoint) bool { return slices.EqualFunc(a, b, workspace.Endpoint.Equal) })

	selectedEndpoint := func() (workspace.Endpoint, bool) {
		id := state.selected.Get()
		for _, ep := range filtered.Get() {
			if ep.ID() == id {
				return ep, true
			}
		}
		if items := filtered.Get(); len(items) > 0 {
			return items[0], true
		}
		return workspace.Endpoint{}, false
	}

	frameworkOptions := func() []ui.Option[string] {
		opts := []ui.Option[string]{{Value: "ALL", Label: tr.EndpointsAllFrameworks()}}
		seen := make(map[string]bool)
		for _, ep := range state.items.Get() {
			if ep.Framework != "" && !seen[ep.Framework] {
				seen[ep.Framework] = true
				opts = append(opts, ui.Option[string]{Value: ep.Framework, Label: ep.Framework})
			}
		}
		return opts
	}

	methodOptions := []ui.Option[string]{
		{Value: "ALL", Label: tr.EndpointsAllMethods()},
		{Value: "GET", Label: "GET"},
		{Value: "POST", Label: "POST"},
		{Value: "PUT", Label: "PUT"},
		{Value: "DELETE", Label: "DELETE"},
		{Value: "PATCH", Label: "PATCH"},
		{Value: "ANY", Label: "ANY"},
	}

	openHTTPBtn := ui.Button{
		TestID:   "endpoints.open-http",
		TextFunc: tr.EndpointsOpenInHTTPClient,
		Variant:  ui.ButtonOutline,
		Size:     ui.SizeSmall,
		Disabled: func() bool { _, ok := selectedEndpoint(); return !ok },
		OnPress: func() {
			if ep, ok := selectedEndpoint(); ok {
				w.openEndpointInHTTPClient(tree, ep)
			}
		},
	}

	header := core.View{
		Style: core.Style{Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink},
		StyleFunc: func() core.Style {
			return core.Style{BorderColor: role(cx, "line")()}
		},
		Children: []core.Node{
			core.View{
				Role:  core.RoleToolbar,
				Style: row.Merge(core.Style{Gap: 6, Padding: core.Symmetric(2, 8)}),
				StyleFunc: func() core.Style {
					return core.Style{Height: core.Pt(w.metrics().header)}
				},
				Children: []core.Node{
					core.Text{ContentFunc: tr.Endpoints, Style: core.Style{FontWeight: ui.Semibold}},
					core.Text{
						TestID: "endpoints.count",
						ContentFunc: func() string {
							if state.loading.Get() {
								return tr.EndpointsScanning()
							}
							return fmt.Sprintf("(%d)", len(filtered.Get()))
						},
						StyleFunc: func() core.Style { return w.textStyle(labelSize).Merge(core.Style{Color: role(cx, "textMuted")()}) },
					},
					core.View{Style: fill},
					iconButton(cx, "endpoints.refresh", tr.EndpointsRefresh, icons.Refresh, 24, func() { w.refreshEndpoints(tree) }),
					w.dockControls(cx, tree, endpointsPaneID, "endpoints.hide", tr.HideToolWindow),
				},
			},
			core.View{
				Style: row.Merge(core.Style{
					Wrap:    core.Wrap,
					Gap:     6,
					Padding: core.Edges{Left: 8, Right: 8, Bottom: 6},
				}),
				Children: []core.Node{
					core.Input{
						TestID:          "endpoints.query",
						Role:            core.RoleSearchField,
						LabelFunc:       tr.EndpointsFilterPlaceholder,
						PlaceholderFunc: tr.EndpointsFilterPlaceholder,
						Value:           state.query.Get,
						OnChange:        state.query.Set,
						NoAutoCorrect:   true,
						Style:           core.Style{FlexGrow: 1, MinWidth: core.Pt(120), Height: core.Pt(24), Padding: core.Symmetric(0, 8), CornerRadius: 4, BorderWidth: 1},
						StyleFunc:       func() core.Style { return w.textStyle(labelSize).Merge(settingsFieldStyle(cx)) },
					},
					ui.Select[string]{
						TestID:      "endpoints.method",
						Label:       tr.EndpointsMethodFilter(),
						Style:       core.Style{Width: core.Pt(88)},
						Value:       state.methodFilter.Get,
						OnChange:    state.methodFilter.Set,
						OptionsFunc: func() []ui.Option[string] { return methodOptions },
					},
					ui.Select[string]{
						TestID:      "endpoints.framework",
						Label:       tr.EndpointsFrameworkFilter(),
						Style:       core.Style{Width: core.Pt(116)},
						Value:       state.frameworkFilter.Get,
						OnChange:    state.frameworkFilter.Set,
						OptionsFunc: frameworkOptions,
					},
					openHTTPBtn,
				},
			},
		},
	}

	byID := func(id string) (workspace.Endpoint, bool) {
		for _, ep := range filtered.GetUntracked() {
			if ep.ID() == id {
				return ep, true
			}
		}
		return workspace.Endpoint{}, false
	}

	list := base.Tree{
		TestID:        "endpoints.list",
		Ref:           &state.listRef,
		Label:         tr.Endpoints(),
		Style:         fill,
		EstimatedSize: w.metrics().row,
		Items: func() []base.TreeItem {
			items := filtered.Get()
			out := make([]base.TreeItem, 0, len(items))
			for _, ep := range items {
				out = append(out, base.TreeItem{
					ID:    ep.ID(),
					Label: ep.Method + " " + ep.Path + " " + ep.Handler,
				})
			}
			return out
		},
		Selected: func() *string {
			if id := state.selected.Get(); id != "" {
				return &id
			}
			return nil
		},
		OnSelectedChange: func(id string) {
			state.selected.Set(id)
			if ep, ok := byID(id); ok {
				w.jumpToEndpointSource(tree, ep)
			}
		},
		ItemStyleFunc: func() core.Style {
			p := cx.Palette()
			return core.Style{
				Height:       core.Pt(w.metrics().row),
				Padding:      core.Symmetric(0, 8),
				CornerRadius: 4,
				AriaSelected: &core.Style{Background: p.Selection},
				Hover:        &core.Style{Background: p.SurfaceHover},
			}
		},
		RenderItem: func(e base.TreeEntry) core.Node {
			ep, ok := byID(e.ID)
			if !ok {
				return core.Text{Content: e.Label}
			}
			methodTone := endpointMethodRole(ep.Method)
			location := fmt.Sprintf("%s:%d", ep.File, ep.Line+1)
			return core.View{
				Style: row.Merge(fill).Merge(core.Style{Gap: 8}),
				OnPress: func(core.PressEvent) {
					state.selected.Set(ep.ID())
					w.jumpToEndpointSource(tree, ep)
				},
				Children: []core.Node{
					core.View{
						Style: center.Merge(core.Style{
							MinWidth:     core.Pt(52),
							Height:       core.Pt(18),
							Padding:      core.Symmetric(0, 5),
							CornerRadius: 4,
							FlexShrink:   core.NoShrink,
						}),
						StyleFunc: func() core.Style {
							return core.Style{Background: role(cx, methodTone)().Faded(0.14)}
						},
						Children: []core.Node{
							core.Text{
								Content:   ep.Method,
								Style:     core.Style{FontSize: tinySize, FontWeight: ui.Semibold, FontFamily: codeFont},
								StyleFunc: ui.Colored(role(cx, methodTone)),
							},
						},
					},
					core.Text{
						Content:  ep.Path,
						MaxLines: 1,
						Style:    core.Style{FontFamily: codeFont, FontSize: bodySize, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(80), TextOverflow: core.EllipsizeTail},
						StyleFunc: func() core.Style {
							return core.Style{Color: role(cx, "strong")()}
						},
					},
					core.Text{
						Content:   ep.Handler,
						MaxLines:  1,
						Style:     core.Style{FontSize: labelSize, FlexShrink: core.Shrink(1), MaxWidth: core.Pt(220), TextOverflow: core.EllipsizeTail},
						StyleFunc: ui.Colored(role(cx, "secondary")),
					},
					core.View{
						Style: center.Merge(core.Style{Height: core.Pt(18), Padding: core.Symmetric(0, 6), CornerRadius: 4, FlexShrink: core.NoShrink}),
						StyleFunc: func() core.Style {
							return core.Style{Background: role(cx, "raised")(), BorderWidth: 1, BorderColor: role(cx, "line")()}
						},
						Children: []core.Node{
							core.Text{Content: ep.Framework, Style: core.Style{FontSize: tinySize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
						},
					},
					core.Text{
						Content:   location,
						MaxLines:  1,
						Style:     core.Style{FontFamily: codeFont, FontSize: labelSize, FlexShrink: core.NoShrink},
						StyleFunc: ui.Colored(role(cx, "textMuted")),
					},
				},
			}
		},
	}

	body := core.Dynamic(func(cx *core.Scope) core.Node {
		if len(filtered.Get()) == 0 {
			msg := tr.EndpointsEmpty()
			if state.loading.Get() {
				msg = tr.EndpointsScanning()
			}
			return core.View{
				Style: fill.Merge(center).Merge(core.Style{Padding: core.All(16)}),
				Children: []core.Node{
					core.Text{TestID: "endpoints.empty", Content: msg, StyleFunc: ui.Colored(role(cx, "textMuted"))},
				},
			}
		}
		return list
	})

	return core.View{
		TestID: "endpoints-tool-window",
		Role:   core.RoleRegion,
		Label:  tr.Endpoints(),
		Style:  fill.Merge(core.Style{Overflow: core.Hidden}),
		StyleFunc: func() core.Style {
			return core.Style{Background: w.toolWindowSurface(cx), CornerRadius: w.metrics().radius}
		},
		Children: []core.Node{
			header,
			notice(cx, "endpoints.error", state.errorText),
			body,
		},
	}
}
