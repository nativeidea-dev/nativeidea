package workbench

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/docking"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	endpointsPaneID = "endpoints"
	endpointsToolID = "toolwindow.endpoints"

	endpointsTabDoc      = 0
	endpointsTabHTTP     = 1
	endpointsTabOpenAPI  = 2
	endpointsTabExamples = 3

	endpointsGroupNone      = "none"
	endpointsGroupModule    = "module"
	endpointsGroupFramework = "framework"
	endpointsGroupType      = "type"
	endpointsGroupFile      = "file"
	endpointsGroupPrefix    = "prefix"

	endpointsSplitAuto       = "auto"
	endpointsSplitHorizontal = "horizontal"
	endpointsSplitVertical   = "vertical"
)

type projectEndpoints struct {
	items              *core.Signal[[]workspace.Endpoint]
	loading            *core.Signal[bool]
	errorText          *core.Signal[string]
	statusText         *core.Signal[string]
	query              *core.Signal[string]
	moduleFilter       *core.Signal[string]
	typeFilter         *core.Signal[string]
	frameworkFilter    *core.Signal[string]
	methodFilter       *core.Signal[string]
	directionFilter    *core.Signal[string]
	groupBy            *core.Signal[string]
	expanded           *core.Signal[[]string]
	selected           *core.Signal[string]
	detailTab          *core.Signal[int]
	showDetail         *core.Signal[bool]
	splitMode          *core.Signal[string]
	autoscrollToSource *core.Signal[bool]
	openAPIFormat      *core.Signal[string]
	exampleLang        *core.Signal[string]
	httpDrafts         *core.Signal[map[string]string]
	httpEnv            *core.Signal[string]
	httpEnvOptions     *core.Signal[[]string]
	httpEnvReload      *core.Signal[uint64]
	httpRunning        *core.Signal[*requestRun]
	httpMessage        *core.Signal[string]
	httpExchange       *core.Signal[*httpExchange]
	refreshSeq         *core.Signal[uint64]
	loaded             bool
	requestID          uint64
	index              *workspace.EndpointIndex
	listRef            base.TreeRef
}

func newProjectEndpoints(cx *core.Scope) *projectEndpoints {
	return &projectEndpoints{
		items:              core.NewSignalFunc(cx, []workspace.Endpoint(nil), func(a, b []workspace.Endpoint) bool { return slices.EqualFunc(a, b, workspace.Endpoint.Equal) }),
		loading:            core.NewSignal(cx, false),
		errorText:          core.NewSignal(cx, ""),
		statusText:         core.NewSignal(cx, ""),
		query:              core.NewSignal(cx, ""),
		moduleFilter:       core.NewSignal(cx, "ALL"),
		typeFilter:         core.NewSignal(cx, "ALL"),
		frameworkFilter:    core.NewSignal(cx, "ALL"),
		methodFilter:       core.NewSignal(cx, "ALL"),
		directionFilter:    core.NewSignal(cx, "ALL"),
		groupBy:            core.NewSignal(cx, endpointsGroupNone),
		expanded:           core.NewSignalFunc(cx, []string(nil), slices.Equal),
		selected:           core.NewSignal(cx, ""),
		detailTab:          core.NewSignal(cx, endpointsTabDoc),
		showDetail:         core.NewSignal(cx, true),
		splitMode:          core.NewSignal(cx, endpointsSplitAuto),
		autoscrollToSource: core.NewSignal(cx, true),
		openAPIFormat:      core.NewSignal(cx, "yaml"),
		exampleLang:        core.NewSignal(cx, "curl"),
		httpDrafts:         core.NewSignalFunc(cx, map[string]string{}, maps.Equal),
		httpEnv:            core.NewSignal(cx, ""),
		httpEnvOptions:     core.NewSignalFunc(cx, []string(nil), slices.Equal),
		httpEnvReload:      core.NewSignal(cx, uint64(0)),
		httpRunning:        core.NewSignal(cx, (*requestRun)(nil)),
		httpMessage:        core.NewSignal(cx, ""),
		httpExchange:       core.NewSignal(cx, (*httpExchange)(nil)),
		refreshSeq:         core.NewSignal(cx, uint64(0)),
		index:              workspace.NewEndpointIndex(),
	}
}

func (ep *projectEndpoints) invalidate(paths ...string) {
	if ep == nil {
		return
	}
	if ep.index != nil {
		ep.index.Invalidate(paths...)
	}
	ep.refreshSeq.Update(func(n uint64) uint64 { return n + 1 })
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
			if ctx.Err() != nil || w.project.Get() != tree || ep.requestID != reqID {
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

func (w *workbench) resolveEndpointEffective(tree *projectTree, ep workspace.Endpoint) workspace.Endpoint {
	out := ep.Clone()
	if tree != nil && tree.services != nil && strings.HasPrefix(out.Framework, "Spring") && out.Direction != workspace.EndpointDirectionClient {
		rootName := ""
		if tree.root != nil {
			rootName = filepath.Base(tree.root.Path)
		}
		if sb := tree.services.activeSpringBootBaseURLForModule(out.Module, rootName, out.BaseURL != ""); sb != "" {
			out.BaseURL = sb
		}
	}
	return out
}

func endpointResolvedURL(ep workspace.Endpoint) string {
	baseURL := strings.TrimRight(strings.TrimSpace(ep.BaseURL), "/")
	if baseURL == "" {
		if ep.Protocol == workspace.EndpointProtocolWebSocket {
			baseURL = "ws://localhost:8080"
		} else if ep.Protocol == workspace.EndpointProtocolGRPC {
			baseURL = "localhost:50051"
		} else {
			baseURL = "http://localhost:8080"
		}
	}
	route := strings.TrimSpace(ep.Path)
	if ep.Protocol == workspace.EndpointProtocolGraphQL {
		if strings.Contains(baseURL, "graphql") {
			return baseURL
		}
		return baseURL + "/graphql"
	}
	if route == "" {
		route = "/"
	} else if !strings.HasPrefix(route, "/") && !strings.HasPrefix(route, "http://") && !strings.HasPrefix(route, "https://") && !strings.HasPrefix(route, "ws://") && !strings.HasPrefix(route, "wss://") {
		route = "/" + route
	}
	if strings.HasPrefix(route, "http://") || strings.HasPrefix(route, "https://") || strings.HasPrefix(route, "ws://") || strings.HasPrefix(route, "wss://") {
		return route
	}
	return baseURL + route
}

func (w *workbench) jumpToEndpointSource(tree *projectTree, ep workspace.Endpoint) {
	if tree == nil || tree.root == nil || ep.File == "" {
		return
	}
	pos := editor.Position{Line: ep.Line, Column: ep.Column}
	w.openEditor(tree.root, ep.File, editorOpening{position: &pos})
}

func (w *workbench) endpointRequestContent(tree *projectTree, ep workspace.Endpoint) string {
	if tree != nil && tree.endpoints != nil {
		if draft, ok := tree.endpoints.httpDrafts.GetUntracked()[ep.ID()]; ok && strings.TrimSpace(draft) != "" {
			return draft
		}
	}
	return workspace.FormatEndpointHTTPRequest(w.resolveEndpointEffective(tree, ep))
}

func (w *workbench) openEndpointInHTTPClient(tree *projectTree, ep workspace.Endpoint) {
	if tree == nil {
		return
	}
	content := w.endpointRequestContent(tree, ep)
	w.createScratch("endpoints", "http", content, nil)
}

func (w *workbench) openEndpointInBrowser(tree *projectTree, ep workspace.Endpoint) {
	if tree == nil || tree.endpoints == nil {
		return
	}
	tr := locales.For(w.cx)
	if !tree.trusted.Get() {
		tree.endpoints.errorText.Set(tr.EndpointsRestrictedRun())
		w.trustPromptFor(tree.canonical, nil)
		return
	}
	resolved := w.resolveEndpointEffective(tree, ep)
	target := endpointResolvedURL(resolved)
	u, err := url.Parse(target)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return
	}
	w.cx.OpenURL(target, nil)
}

func (w *workbench) exportFullOpenAPI(tree *projectTree, format string, mode string) {
	if tree == nil || tree.root == nil || tree.endpoints == nil {
		return
	}
	tr := locales.For(w.cx)
	title := filepath.Base(tree.root.Path)
	raw := tree.endpoints.items.GetUntracked()
	resolved := make([]workspace.Endpoint, 0, len(raw))
	for _, ep := range raw {
		resolved = append(resolved, w.resolveEndpointEffective(tree, ep))
	}
	ctx := tree.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	rootPath := tree.root.Path
	rootFolder := tree.root
	go func() {
		spec := workspace.GenerateProjectOpenAPI(title, resolved, format)
		if ctx.Err() != nil {
			return
		}
		switch mode {
		case "copy":
			w.cx.Post(func() {
				if w.project.Get() != tree {
					return
				}
				w.cx.SetClipboard(spec)
				tree.endpoints.statusText.Set(tr.EndpointsCopySpec())
			})
		case "save":
			filename := "openapi.yaml"
			if strings.EqualFold(format, "json") {
				filename = "openapi.json"
			}
			rootFS, err := os.OpenRoot(rootPath)
			if err == nil {
				func() {
					defer rootFS.Close()
					f, createErr := rootFS.OpenFile(filename, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
					if createErr != nil {
						err = createErr
						return
					}
					_, writeErr := f.WriteString(spec)
					closeErr := f.Close()
					if writeErr != nil {
						err = writeErr
					} else {
						err = closeErr
					}
				}()
			}
			w.cx.Post(func() {
				if w.project.Get() != tree {
					return
				}
				if err != nil {
					tree.endpoints.errorText.Set(w.reason(err))
					return
				}
				tree.read(".")
				tree.endpoints.statusText.Set(tr.EndpointsSavedSpec(filename))
				w.openFile(rootFolder, filename, false)
			})
		default:
			ext := "yaml"
			if strings.EqualFold(format, "json") {
				ext = "json"
			}
			w.cx.Post(func() {
				if w.project.Get() != tree {
					return
				}
				w.createScratch("openapi", ext, spec, nil)
			})
		}
	}()
}

// endpointMethodColors returns IntelliJ IDEA ExpUI foreground and background colors
// for HTTP method / protocol operation badges in both Dark and Light themes.
func endpointMethodColors(dark bool, method string) (fg, bg core.Color) {
	switch strings.ToUpper(strings.TrimSpace(method)) {
	case "GET", "HEAD":
		if dark {
			return core.RGB(0x57965C), core.RGB(0x253627)
		}
		return core.RGB(0x208A3C), core.RGB(0xE9F5E6)
	case "POST":
		if dark {
			return core.RGB(0x548AF7), core.RGB(0x25324D)
		}
		return core.RGB(0x3574F0), core.RGB(0xE7EFFD)
	case "PUT":
		if dark {
			return core.RGB(0xE0861F), core.RGB(0x45322B)
		}
		return core.RGB(0xC27D04), core.RGB(0xFFF4EB)
	case "PATCH":
		if dark {
			return core.RGB(0x36A8A8), core.RGB(0x1E3A3A)
		}
		return core.RGB(0x0E8A8A), core.RGB(0xE6F7F7)
	case "DELETE":
		if dark {
			return core.RGB(0xDB5C5C), core.RGB(0x402929)
		}
		return core.RGB(0xDB3B4B), core.RGB(0xFFF2F3)
	case "WS":
		if dark {
			return core.RGB(0xA571E6), core.RGB(0x372B47)
		}
		return core.RGB(0x834DF0), core.RGB(0xF5EDFF)
	case "RPC":
		if dark {
			return core.RGB(0x36A8A8), core.RGB(0x1E3A3A)
		}
		return core.RGB(0x0E8A8A), core.RGB(0xE6F7F7)
	case "QUERY", "MUTATION", "SUBSCRIPTION":
		if dark {
			return core.RGB(0xE645B5), core.RGB(0x3D2336)
		}
		return core.RGB(0xDF0098), core.RGB(0xFCEBF6)
	default:
		if dark {
			return core.RGB(0xCED0D6), core.RGB(0x43454A)
		}
		return core.RGB(0x6C707E), core.RGB(0xEBECF0)
	}
}

func endpointNodeIcon(ep workspace.Endpoint) icons.Name {
	switch ep.Protocol {
	case workspace.EndpointProtocolWebSocket:
		return icons.EndpointWebSocket
	case workspace.EndpointProtocolGRPC:
		return icons.EndpointGRPC
	case workspace.EndpointProtocolGraphQL:
		return icons.GraphQLFile
	case workspace.EndpointProtocolOpenAPI:
		return icons.EndpointOpenAPI
	}
	if ep.Direction == workspace.EndpointDirectionClient {
		return icons.EndpointClient
	}
	return icons.EndpointServer
}

func endpointGroupIcon(groupBy, key string) icons.Name {
	switch groupBy {
	case endpointsGroupModule:
		return icons.Module
	case endpointsGroupFile:
		return icons.File(key)
	case endpointsGroupType:
		switch workspace.EndpointProtocol(key) {
		case workspace.EndpointProtocolWebSocket:
			return icons.EndpointWebSocket
		case workspace.EndpointProtocolGRPC:
			return icons.EndpointGRPC
		case workspace.EndpointProtocolGraphQL:
			return icons.GraphQLFile
		case workspace.EndpointProtocolOpenAPI:
			return icons.EndpointOpenAPI
		default:
			return icons.EndpointServer
		}
	case endpointsGroupFramework:
		lower := strings.ToLower(key)
		switch {
		case strings.Contains(lower, "spring"):
			return icons.SpringBoot
		case strings.Contains(lower, "go"):
			return icons.Go
		case strings.Contains(lower, "graphql"):
			return icons.GraphQLFile
		case strings.Contains(lower, "grpc"):
			return icons.EndpointGRPC
		case strings.Contains(lower, "openapi") || strings.Contains(lower, "swagger"):
			return icons.EndpointOpenAPI
		case strings.Contains(lower, "fastapi") || strings.Contains(lower, "flask") || strings.Contains(lower, "django"):
			return icons.Python
		case strings.Contains(lower, "jax-rs") || strings.Contains(lower, "quarkus") || strings.Contains(lower, "micronaut"):
			return icons.Java
		default:
			return icons.Layers
		}
	default:
		return icons.Folder
	}
}

func endpointMethodBadgeLabel(method string) string {
	switch strings.ToUpper(strings.TrimSpace(method)) {
	case "SUBSCRIPTION":
		return "SUB"
	case "MUTATION":
		return "MUT"
	case "QUERY":
		return "QRY"
	case "OPTIONS":
		return "OPT"
	case "DELETE":
		return "DEL"
	default:
		return strings.ToUpper(strings.TrimSpace(method))
	}
}

func endpointPathPrefix(route string) string {
	route = strings.TrimSpace(route)
	if route == "" || route == "/" {
		return "/"
	}
	trimmed := strings.TrimPrefix(route, "/")
	if idx := strings.IndexByte(trimmed, '/'); idx > 0 {
		return "/" + trimmed[:idx]
	}
	if idx := strings.IndexByte(trimmed, '#'); idx > 0 {
		return "/" + trimmed[:idx]
	}
	return "/" + trimmed
}

func filterEndpoints(all []workspace.Endpoint, module, protoType, framework, method, direction, query string) []workspace.Endpoint {
	tokens := strings.Fields(strings.ToLower(strings.TrimSpace(query)))
	out := make([]workspace.Endpoint, 0, len(all))
	for _, ep := range all {
		if module != "" && module != "ALL" && !strings.EqualFold(ep.Module, module) {
			continue
		}
		if protoType != "" && protoType != "ALL" && !strings.EqualFold(string(ep.Protocol), protoType) {
			continue
		}
		if framework != "" && framework != "ALL" && !strings.EqualFold(ep.Framework, framework) {
			continue
		}
		if method != "" && method != "ALL" && !strings.EqualFold(ep.Method, method) {
			continue
		}
		if direction != "" && direction != "ALL" && !strings.EqualFold(string(ep.Direction), direction) {
			continue
		}
		if len(tokens) > 0 {
			haystack := strings.ToLower(strings.Join([]string{
				ep.Method, ep.Path, ep.Handler, ep.Framework, ep.Module,
				string(ep.Protocol), string(ep.Direction), ep.File, ep.Summary,
				strings.Join(ep.Tags, " "),
			}, " "))
			matched := true
			for _, tok := range tokens {
				if !strings.Contains(haystack, tok) {
					matched = false
					break
				}
			}
			if !matched {
				continue
			}
		}
		out = append(out, ep)
	}
	return out
}

type endpointsTreeSnapshot struct {
	items       []base.TreeItem
	byID        map[string]workspace.Endpoint
	groupCounts map[string]int
	groupKeys   map[string]string
	groupIDs    []string
}

func buildEndpointsTree(filtered []workspace.Endpoint, groupBy string) endpointsTreeSnapshot {
	snap := endpointsTreeSnapshot{
		byID:        make(map[string]workspace.Endpoint, len(filtered)),
		groupCounts: make(map[string]int),
		groupKeys:   make(map[string]string),
	}
	for _, ep := range filtered {
		snap.byID[ep.ID()] = ep
	}
	if groupBy == "" || groupBy == endpointsGroupNone {
		snap.items = make([]base.TreeItem, 0, len(filtered))
		for _, ep := range filtered {
			snap.items = append(snap.items, base.TreeItem{
				ID:    ep.ID(),
				Label: ep.Method + " " + ep.Path + " " + ep.Handler,
			})
		}
		return snap
	}

	buckets := make(map[string][]workspace.Endpoint)
	for _, ep := range filtered {
		var key string
		switch groupBy {
		case endpointsGroupModule:
			key = ep.Module
		case endpointsGroupFramework:
			key = ep.Framework
		case endpointsGroupType:
			key = string(ep.Protocol)
		case endpointsGroupFile:
			key = ep.File
		case endpointsGroupPrefix:
			key = endpointPathPrefix(ep.Path)
		}
		if strings.TrimSpace(key) == "" {
			key = "Other"
		}
		buckets[key] = append(buckets[key], ep)
	}

	keys := make([]string, 0, len(buckets))
	for k := range buckets {
		keys = append(keys, k)
	}
	slices.SortStableFunc(keys, cmp.Compare)

	snap.items = make([]base.TreeItem, 0, len(keys))
	snap.groupIDs = make([]string, 0, len(keys))
	for _, key := range keys {
		gid := "group:" + groupBy + ":" + key
		children := make([]base.TreeItem, 0, len(buckets[key]))
		for _, ep := range buckets[key] {
			children = append(children, base.TreeItem{
				ID:    ep.ID(),
				Label: ep.Method + " " + ep.Path + " " + ep.Handler,
			})
		}
		snap.groupCounts[gid] = len(children)
		snap.groupKeys[gid] = key
		snap.groupIDs = append(snap.groupIDs, gid)
		snap.items = append(snap.items, base.TreeItem{
			ID:       gid,
			Label:    key,
			Children: children,
		})
	}
	return snap
}

func (w *workbench) endpointContextMenuItems(tr locales.Messages, tree *projectTree, ep workspace.Endpoint) []desktop.MenuItem {
	icon := func(name icons.Name) desktop.MenuIcon { return desktop.MenuIcon{SVG: name.SVG(w.cx.Dark(), 14)} }
	resolved := w.resolveEndpointEffective(tree, ep)
	fullURL := endpointResolvedURL(resolved)
	canBrowser := (ep.Protocol == "" || ep.Protocol == workspace.EndpointProtocolHTTP || ep.Protocol == workspace.EndpointProtocolOpenAPI) &&
		(ep.Method == "GET" || ep.Method == "HEAD" || ep.Method == "ANY" || ep.Method == "")
	canRun := ep.Protocol != workspace.EndpointProtocolGRPC && ep.Protocol != workspace.EndpointProtocolWebSocket

	return []desktop.MenuItem{
		{Label: tr.EndpointsJumpToSource(), Icon: icon(icons.FileCode), Disabled: ep.File == "", OnSelect: func() { w.jumpToEndpointSource(tree, ep) }},
		{Label: tr.EndpointsGenerateHTTPRequest(), Icon: icon(icons.HTTPClient), OnSelect: func() { w.openEndpointInHTTPClient(tree, ep) }},
		{Label: tr.EndpointsRunRequest(), Icon: icon(icons.Run), Disabled: !canRun, OnSelect: func() {
			tree.endpoints.selected.Set(ep.ID())
			tree.endpoints.showDetail.Set(true)
			tree.endpoints.detailTab.Set(endpointsTabHTTP)
			w.runEndpointHTTPRequest(tree, ep, w.endpointRequestContent(tree, ep))
		}},
		{Separator: true},
		{Label: tr.EndpointsCopyURL(), Icon: icon(icons.Copy), OnSelect: func() { w.cx.SetClipboard(fullURL) }},
		{Label: tr.EndpointsCopyPath(), Icon: icon(icons.Copy), OnSelect: func() { w.cx.SetClipboard(ep.Path) }},
		{Label: tr.EndpointsCopyCurl(), Icon: icon(icons.Copy), OnSelect: func() { w.cx.SetClipboard(workspace.FormatEndpointExamples(resolved, "curl")) }},
		{Label: tr.EndpointsOpenInBrowser(), Icon: icon(icons.ExternalLink), Disabled: !canBrowser, OnSelect: func() { w.openEndpointInBrowser(tree, ep) }},
		{Separator: true},
		{Label: tr.EndpointsShowOpenAPI(), Icon: icon(icons.EndpointOpenAPI), OnSelect: func() {
			tree.endpoints.selected.Set(ep.ID())
			tree.endpoints.showDetail.Set(true)
			tree.endpoints.detailTab.Set(endpointsTabOpenAPI)
		}},
	}
}

func (w *workbench) endpointsView(cx *core.Scope, tree *projectTree) core.Node {
	tr := locales.For(cx)
	state := tree.endpoints

	// Initial lazy scan when tool window becomes visible.
	cx.Effect(func() {
		if tree.docks.visible(endpointsPaneID) && !state.loaded {
			w.refreshEndpoints(tree)
		}
	})

	// 400ms debounced incremental refresh on workspace file saves / syncProject.
	cx.Effect(func() {
		rev := state.refreshSeq.Get()
		if rev == 0 || !state.loaded {
			return
		}
		ctx := cx.Context()
		cx.AfterFunc(400*time.Millisecond, func() {
			if ctx.Err() != nil || w.project.Get() != tree {
				return
			}
			w.refreshEndpoints(tree)
		})
	})

	// Refresh HTTP environment list when HTTP Client tab or reload signal changes.
	cx.Effect(func() {
		state.httpEnvReload.Get()
		if !tree.docks.visible(endpointsPaneID) {
			return
		}
		overlays := core.Untracked(cx, func() map[string]string { return w.draftOverlaysFor(tree) })
		ctx := cx.Context()
		go func() {
			data, err := tree.root.ReadHTTPEnvironments("endpoints.http", overlays)
			cx.Post(func() {
				if ctx.Err() != nil || w.project.Get() != tree {
					return
				}
				if err == nil {
					state.httpEnvOptions.Set(data.Names())
				}
			})
		}()
	})

	filtered := core.NewMemoFunc(cx, func() []workspace.Endpoint {
		return filterEndpoints(
			state.items.Get(),
			state.moduleFilter.Get(),
			state.typeFilter.Get(),
			state.frameworkFilter.Get(),
			state.methodFilter.Get(),
			state.directionFilter.Get(),
			state.query.Get(),
		)
	}, func(a, b []workspace.Endpoint) bool { return slices.EqualFunc(a, b, workspace.Endpoint.Equal) })

	treeSnap := core.NewMemoFunc(cx, func() endpointsTreeSnapshot {
		return buildEndpointsTree(filtered.Get(), state.groupBy.Get())
	}, nil)

	// Automatically expand groups whenever grouping mode changes or search query is active.
	cx.Effect(func() {
		gb := state.groupBy.Get()
		_ = state.query.Get()
		snap := treeSnap.Get()
		if gb != endpointsGroupNone && len(snap.groupIDs) > 0 {
			state.expanded.Set(slices.Clone(snap.groupIDs))
		}
	})

	selectedEndpoint := func() (workspace.Endpoint, bool) {
		snap := treeSnap.Get()
		id := state.selected.Get()
		if ep, ok := snap.byID[id]; ok {
			return ep, true
		}
		if items := filtered.Get(); len(items) > 0 {
			return items[0], true
		}
		return workspace.Endpoint{}, false
	}

	// F4 jumps to selected endpoint source when Endpoints tool window has focus.
	cx.Effect(func() {
		if w.pane.Get() == endpointsPaneID && w.openDialog.Get() == "" {
			cx.OnKeyWith("f4", core.KeyOptions{When: core.KeyNotEditing}, func() {
				if ep, ok := selectedEndpoint(); ok {
					w.jumpToEndpointSource(tree, ep)
				}
			})
		}
	})

	moduleOptions := func() []ui.Option[string] {
		opts := []ui.Option[string]{{Value: "ALL", Label: tr.EndpointsAllModules()}}
		seen := make(map[string]bool)
		var mods []string
		for _, ep := range state.items.Get() {
			if ep.Module != "" && !seen[ep.Module] {
				seen[ep.Module] = true
				mods = append(mods, ep.Module)
			}
		}
		slices.Sort(mods)
		for _, m := range mods {
			opts = append(opts, ui.Option[string]{Value: m, Label: m})
		}
		return opts
	}

	typeOptions := []ui.Option[string]{
		{Value: "ALL", Label: tr.EndpointsAllTypes()},
		{Value: string(workspace.EndpointProtocolHTTP), Label: "HTTP"},
		{Value: string(workspace.EndpointProtocolWebSocket), Label: "WebSocket"},
		{Value: string(workspace.EndpointProtocolGraphQL), Label: "GraphQL"},
		{Value: string(workspace.EndpointProtocolGRPC), Label: "gRPC"},
		{Value: string(workspace.EndpointProtocolOpenAPI), Label: "OpenAPI"},
	}

	frameworkOptions := func() []ui.Option[string] {
		opts := []ui.Option[string]{{Value: "ALL", Label: tr.EndpointsAllFrameworks()}}
		seen := make(map[string]bool)
		var fws []string
		for _, ep := range state.items.Get() {
			if ep.Framework != "" && !seen[ep.Framework] {
				seen[ep.Framework] = true
				fws = append(fws, ep.Framework)
			}
		}
		slices.Sort(fws)
		for _, fw := range fws {
			opts = append(opts, ui.Option[string]{Value: fw, Label: fw})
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
		{Value: "HEAD", Label: "HEAD"},
		{Value: "OPTIONS", Label: "OPTIONS"},
		{Value: "WS", Label: "WS"},
		{Value: "RPC", Label: "RPC"},
		{Value: "QUERY", Label: "QUERY"},
		{Value: "MUTATION", Label: "MUTATION"},
		{Value: "ANY", Label: "ANY"},
	}

	directionOptions := []ui.Option[string]{
		{Value: "ALL", Label: tr.EndpointsDirectionAll()},
		{Value: string(workspace.EndpointDirectionServer), Label: tr.EndpointsDirectionServer()},
		{Value: string(workspace.EndpointDirectionClient), Label: tr.EndpointsDirectionClient()},
		{Value: string(workspace.EndpointDirectionSpec), Label: tr.EndpointsDirectionSpec()},
	}

	groupByBtn := menuButton(
		iconButton(cx, "endpoints.group-by", tr.EndpointsGroupBy, icons.GroupBy, 24, nil),
		func() []desktop.MenuItem {
			cur := state.groupBy.Get()
			opt := func(val, label string) desktop.MenuItem {
				return desktop.MenuItem{
					Label:     label,
					Checkable: true,
					Checked:   cur == val,
					OnSelect:  func() { state.groupBy.Set(val) },
				}
			}
			return []desktop.MenuItem{
				opt(endpointsGroupNone, tr.EndpointsGroupNone()),
				{Separator: true},
				opt(endpointsGroupModule, tr.EndpointsGroupModule()),
				opt(endpointsGroupFramework, tr.EndpointsGroupFramework()),
				opt(endpointsGroupType, tr.EndpointsGroupType()),
				opt(endpointsGroupFile, tr.EndpointsGroupFile()),
				opt(endpointsGroupPrefix, tr.EndpointsGroupPrefix()),
			}
		},
		core.AlignEnd,
		nil,
	)

	exportBtn := menuButton(
		iconButton(cx, "endpoints.export-openapi", tr.EndpointsExportOpenAPI, icons.Export, 24, nil),
		func() []desktop.MenuItem {
			return []desktop.MenuItem{
				{Label: tr.EndpointsExportOpenAPIYAML(), OnSelect: func() { w.exportFullOpenAPI(tree, "yaml", "scratch") }},
				{Label: tr.EndpointsExportOpenAPIJSON(), OnSelect: func() { w.exportFullOpenAPI(tree, "json", "scratch") }},
				{Separator: true},
				{Label: tr.EndpointsCopyFullOpenAPIYAML(), OnSelect: func() { w.exportFullOpenAPI(tree, "yaml", "copy") }},
				{Label: tr.EndpointsCopyFullOpenAPIJSON(), OnSelect: func() { w.exportFullOpenAPI(tree, "json", "copy") }},
				{Separator: true},
				{Label: tr.EndpointsSaveOpenAPIYAML(), OnSelect: func() { w.exportFullOpenAPI(tree, "yaml", "save") }},
				{Label: tr.EndpointsSaveOpenAPIJSON(), OnSelect: func() { w.exportFullOpenAPI(tree, "json", "save") }},
			}
		},
		core.AlignEnd,
		nil,
	)

	viewOptionsBtn := menuButton(
		iconButton(cx, "endpoints.view-options", tr.EndpointsViewOptions, icons.MoreVertical, 24, nil),
		func() []desktop.MenuItem {
			sm := state.splitMode.Get()
			return []desktop.MenuItem{
				{
					Label:     tr.EndpointsShowDetails(),
					Checkable: true,
					Checked:   state.showDetail.Get(),
					OnSelect:  func() { state.showDetail.Set(!state.showDetail.Get()) },
				},
				{Separator: true},
				{
					Label:     tr.EndpointsSplitSideBySide(),
					Checkable: true,
					Checked:   sm == endpointsSplitHorizontal,
					OnSelect:  func() { state.splitMode.Set(endpointsSplitHorizontal) },
				},
				{
					Label:     tr.EndpointsSplitTopBottom(),
					Checkable: true,
					Checked:   sm == endpointsSplitVertical,
					OnSelect:  func() { state.splitMode.Set(endpointsSplitVertical) },
				},
				{Separator: true},
				{
					Label:     tr.EndpointsAutoscrollToSource(),
					Checkable: true,
					Checked:   state.autoscrollToSource.Get(),
					OnSelect:  func() { state.autoscrollToSource.Set(!state.autoscrollToSource.Get()) },
				},
			}
		},
		core.AlignEnd,
		nil,
	)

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
				Style: row.Merge(core.Style{Gap: 4, Padding: core.Symmetric(2, 8)}),
				StyleFunc: func() core.Style {
					return core.Style{Height: core.Pt(w.metrics().header)}
				},
				Children: []core.Node{
					icons.View(icons.ToolEndpoints, 15, role(cx, "secondary")),
					core.Text{ContentFunc: tr.Endpoints, Style: core.Style{FontWeight: ui.Semibold}},
					core.Text{
						TestID: "endpoints.count",
						ContentFunc: func() string {
							if state.loading.Get() {
								return tr.EndpointsScanning()
							}
							all := len(state.items.Get())
							shown := len(filtered.Get())
							if shown != all {
								return fmt.Sprintf("(%d/%d)", shown, all)
							}
							return fmt.Sprintf("(%d)", all)
						},
						StyleFunc: func() core.Style { return w.textStyle(labelSize).Merge(core.Style{Color: role(cx, "textMuted")()}) },
					},
					core.View{Style: fill},
					groupByBtn,
					exportBtn,
					iconButton(cx, "endpoints.refresh", tr.EndpointsRefresh, icons.Refresh, 24, func() { w.refreshEndpoints(tree) }),
					viewOptionsBtn,
					w.dockControls(cx, tree, endpointsPaneID, "endpoints.hide", tr.HideToolWindow),
				},
			},
			core.View{
				Style: row.Merge(core.Style{
					Wrap:    core.Wrap,
					Gap:     5,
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
						Style:           core.Style{FlexGrow: 1, MinWidth: core.Pt(110), Height: core.Pt(24), Padding: core.Symmetric(0, 8), CornerRadius: 4, BorderWidth: 1},
						StyleFunc:       func() core.Style { return w.textStyle(labelSize).Merge(settingsFieldStyle(cx)) },
					},
					ui.Select[string]{
						TestID:      "endpoints.module",
						Label:       tr.EndpointsModuleFilter(),
						Style:       core.Style{Width: core.Pt(104)},
						Value:       state.moduleFilter.Get,
						OnChange:    state.moduleFilter.Set,
						OptionsFunc: moduleOptions,
					},
					ui.Select[string]{
						TestID:      "endpoints.type",
						Label:       tr.EndpointsTypeFilter(),
						Style:       core.Style{Width: core.Pt(92)},
						Value:       state.typeFilter.Get,
						OnChange:    state.typeFilter.Set,
						OptionsFunc: func() []ui.Option[string] { return typeOptions },
					},
					ui.Select[string]{
						TestID:      "endpoints.framework",
						Label:       tr.EndpointsFrameworkFilter(),
						Style:       core.Style{Width: core.Pt(110)},
						Value:       state.frameworkFilter.Get,
						OnChange:    state.frameworkFilter.Set,
						OptionsFunc: frameworkOptions,
					},
					ui.Select[string]{
						TestID:      "endpoints.method",
						Label:       tr.EndpointsMethodFilter(),
						Style:       core.Style{Width: core.Pt(86)},
						Value:       state.methodFilter.Get,
						OnChange:    state.methodFilter.Set,
						OptionsFunc: func() []ui.Option[string] { return methodOptions },
					},
					ui.Select[string]{
						TestID:      "endpoints.direction",
						Label:       tr.EndpointsDirectionFilter(),
						Style:       core.Style{Width: core.Pt(94)},
						Value:       state.directionFilter.Get,
						OnChange:    state.directionFilter.Set,
						OptionsFunc: func() []ui.Option[string] { return directionOptions },
					},
					openHTTPBtn,
				},
			},
		},
	}

	// Virtualized master tree using base.Tree.Row and Empty (ZERO core.Dynamic in rows!).
	list := base.Tree{
		TestID:           "endpoints.list",
		Ref:              &state.listRef,
		Label:            tr.Endpoints(),
		Style:            fill,
		EstimatedSize:    w.metrics().row,
		ListStyle:        core.Style{Padding: core.Symmetric(2, 4)},
		Items:            func() []base.TreeItem { return treeSnap.Get().items },
		Expanded:         state.expanded.Get,
		OnExpandedChange: state.expanded.Set,
		Selected: func() *string {
			if id := state.selected.Get(); id != "" {
				return &id
			}
			return nil
		},
		OnSelectedChange: func(id string) {
			if strings.HasPrefix(id, "group:") {
				return
			}
			state.selected.Set(id)
			if state.autoscrollToSource.Get() {
				if ep, ok := treeSnap.GetUntracked().byID[id]; ok {
					w.jumpToEndpointSource(tree, ep)
				}
			}
		},
		OnAction: func(id string) {
			if ep, ok := treeSnap.GetUntracked().byID[id]; ok {
				state.selected.Set(id)
				w.jumpToEndpointSource(tree, ep)
			}
		},
		Empty: core.View{
			Style: fill.Merge(center).Merge(core.Style{Padding: core.All(16)}),
			Children: []core.Node{
				core.Text{
					TestID: "endpoints.empty",
					ContentFunc: func() string {
						if state.loading.Get() {
							return tr.EndpointsScanning()
						}
						return tr.EndpointsEmpty()
					},
					StyleFunc: ui.Colored(role(cx, "textMuted")),
				},
			},
		},
		Row: func(cx *core.Scope, info base.TreeRow) core.Node {
			return w.endpointsTreeRow(cx, tree, state, treeSnap, info)
		},
	}

	paneBounds := core.NewSignal(cx, core.Size{})
	isHorizontal := core.NewMemo(cx, func() bool {
		switch state.splitMode.Get() {
		case endpointsSplitHorizontal:
			return true
		case endpointsSplitVertical:
			return false
		default:
			if tree.docks.layout.Get().Slot(endpointsPaneID, docking.RightTop).Side() == docking.Bottom {
				return true
			}
			return paneBounds.Get().Width >= 680
		}
	})

	splitBody := core.Dynamic(func(cx *core.Scope) core.Node {
		if !state.showDetail.Get() {
			return list
		}
		axis := base.Vertical
		if isHorizontal.Get() {
			axis = base.Horizontal
		}
		return base.ResizablePanelGroup{
			TestID:      "endpoints.split",
			Axis:        axis,
			Style:       fill,
			HandleLabel: tr.EndpointsResizeDetail(),
			HandleStyleFunc: func() core.Style {
				return core.Style{Background: role(cx, "line")()}
			},
			Panels: []base.ResizablePanel{
				{
					MinSize: 120,
					Size: func() core.Points {
						b := paneBounds.Get()
						if axis == base.Horizontal && b.Width > 0 {
							return max(180, b.Width*0.44)
						}
						if axis == base.Vertical && b.Height > 0 {
							return max(140, b.Height*0.44)
						}
						return 220
					},
					Children: []core.Node{list},
				},
				{
					MinSize:  120,
					Children: []core.Node{w.endpointsDetailPane(cx, tree, state, selectedEndpoint)},
				},
			},
		}
	})

	return core.View{
		TestID: "endpoints-tool-window",
		Role:   core.RoleRegion,
		Label:  tr.Endpoints(),
		Style:  fill.Merge(core.Style{Overflow: core.Hidden}),
		StyleFunc: func() core.Style {
			return core.Style{Background: w.toolWindowSurface(cx), CornerRadius: w.metrics().radius}
		},
		OnLayout: func(b core.Bounds) {
			paneBounds.Set(b.Size)
		},
		Children: []core.Node{
			header,
			notice(cx, "endpoints.error", state.errorText),
			core.Show{
				When: func() bool { return state.statusText.Get() != "" },
				Then: func(cx *core.Scope) core.Node {
					return core.View{
						TestID: "endpoints.status",
						Style:  row.Merge(core.Style{Padding: core.Symmetric(2, 8), Gap: 6}),
						Children: []core.Node{
							core.Text{ContentFunc: state.statusText.Get, StyleFunc: ui.Colored(role(cx, "textMuted"))},
							core.View{Style: fill},
							iconButton(cx, "endpoints.status.dismiss", tr.Close, icons.Close, 18, func() { state.statusText.Set("") }),
						},
					}
				},
			},
			splitBody,
		},
	}
}

// endpointsTreeRow renders a single virtualized group or endpoint row with ZERO core.Dynamic.
// Every field reads info.Entry() reactively so NSGo virtualized slot recycling stays 100% fresh.
func (w *workbench) endpointsTreeRow(cx *core.Scope, tree *projectTree, state *projectEndpoints, treeSnap *core.Memo[endpointsTreeSnapshot], info base.TreeRow) core.Node {
	lookup := func() (base.TreeEntry, endpointsTreeSnapshot, workspace.Endpoint, bool) {
		e := info.Entry()
		snap := treeSnap.Get()
		if e.Folder || e.ID == "" {
			return e, snap, workspace.Endpoint{}, false
		}
		ep, ok := snap.byID[e.ID]
		return e, snap, ep, ok
	}

	rowStyleFunc := func() core.Style {
		e := info.Entry()
		p := cx.Palette()
		selBg := p.Colors["inactiveRow"]
		if w.pane.Get() == endpointsPaneID {
			selBg = p.Selection
		}
		s := core.Style{
			Height:       core.Pt(w.metrics().row),
			Padding:      core.Edges{Left: core.Points(e.Depth)*14 + 4, Right: 6},
			CornerRadius: 4,
			Hover:        &core.Style{Background: p.SurfaceHover},
		}
		if !e.Folder && e.ID != "" && state.selected.Get() == e.ID {
			s.Background = selBg
			s.Hover = &core.Style{Background: selBg}
		}
		return s
	}

	disclosure := core.Show{
		When: func() bool { return info.Entry().Folder },
		Then: func(cx *core.Scope) core.Node {
			return base.Button{
				TestID:    "endpoints.group-disclosure",
				NoFocus:   true,
				LabelFunc: locales.For(cx).ToggleFolder,
				Expanded:  info.Expanded,
				Style:     center.Merge(core.Style{Width: core.Pt(16), Height: core.Pt(20), FlexShrink: core.NoShrink}),
				OnPress: func(core.PressEvent) {
					info.TakeKeys()
					info.Toggle()
				},
				Children: []core.Node{
					icons.ViewOf(func() icons.Name {
						if info.Expanded() {
							return icons.ChevronDown
						}
						return icons.ChevronRight
					}, 12, role(cx, "secondary")),
				},
			}
		},
	}

	nodeIcon := icons.ViewOf(func() icons.Name {
		e, snap, ep, ok := lookup()
		if e.Folder {
			return endpointGroupIcon(state.groupBy.Get(), snap.groupKeys[e.ID])
		}
		if ok {
			return endpointNodeIcon(ep)
		}
		return icons.EndpointServer
	}, 15, role(cx, "secondary"))

	methodBadge := core.Show{
		When: func() bool {
			e := info.Entry()
			return !e.Folder && e.ID != ""
		},
		Then: func(cx *core.Scope) core.Node {
			return core.View{
				Style: center.Merge(core.Style{
					MinWidth:     core.Pt(46),
					Height:       core.Pt(17),
					Padding:      core.Symmetric(0, 4),
					CornerRadius: 3,
					FlexShrink:   core.NoShrink,
				}),
				StyleFunc: func() core.Style {
					_, _, ep, ok := lookup()
					if !ok {
						return core.Style{}
					}
					_, bg := endpointMethodColors(cx.Dark(), ep.Method)
					return core.Style{Background: bg}
				},
				Children: []core.Node{
					core.Text{
						ContentFunc: func() string {
							_, _, ep, ok := lookup()
							if !ok {
								return ""
							}
							return endpointMethodBadgeLabel(ep.Method)
						},
						Style: core.Style{FontSize: tinySize, FontWeight: ui.Semibold, FontFamily: codeFont},
						StyleFunc: func() core.Style {
							_, _, ep, ok := lookup()
							if !ok {
								return core.Style{}
							}
							fg, _ := endpointMethodColors(cx.Dark(), ep.Method)
							s := core.Style{Color: fg}
							if ep.Deprecated {
								s.TextDecoration = core.TextDecorationLineThrough
							}
							return s
						},
					},
				},
			}
		},
	}

	return core.View{
		TestID:    "endpoints.row",
		Style:     row.Merge(fill).Merge(core.Style{Gap: 6, Overflow: core.Hidden}),
		StyleFunc: rowStyleFunc,
		NoFocus:   true,
		OnPress: func(event core.PressEvent) {
			e := info.Entry()
			if e.ID == "" {
				return
			}
			info.TakeKeys()
			if e.Folder {
				info.Toggle()
				return
			}
			state.selected.Set(e.ID)
			if ep, ok := treeSnap.GetUntracked().byID[e.ID]; ok {
				if event.Clicks >= 2 || state.autoscrollToSource.Get() {
					w.jumpToEndpointSource(tree, ep)
				}
			}
		},
		OnContextMenu: func(event core.ContextMenuEvent) {
			e := info.Entry()
			if e.Folder || e.ID == "" {
				return
			}
			if ep, ok := treeSnap.GetUntracked().byID[e.ID]; ok {
				state.selected.Set(ep.ID())
				showPopupMenu(cx, w.endpointContextMenuItems(locales.For(cx), tree, ep), event.PagePosition, nil)
			}
		},
		Children: []core.Node{
			disclosure,
			nodeIcon,
			methodBadge,
			core.Text{
				ContentFunc: func() string {
					e, snap, ep, ok := lookup()
					if e.Folder {
						if k := snap.groupKeys[e.ID]; k != "" {
							return k
						}
						return e.Label
					}
					if ok {
						return ep.Path
					}
					return e.Label
				},
				MaxLines: 1,
				Style:    core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(60), TextOverflow: core.EllipsizeTail},
				StyleFunc: func() core.Style {
					e, _, ep, ok := lookup()
					if e.Folder {
						return core.Style{FontWeight: ui.Semibold, FontSize: bodySize, Color: role(cx, "strong")()}
					}
					s := core.Style{FontFamily: codeFont, FontSize: bodySize, Color: role(cx, "strong")()}
					if ok && ep.Deprecated {
						s.Color = role(cx, "textMuted")()
						s.TextDecoration = core.TextDecorationLineThrough
					}
					return s
				},
			},
			core.Text{
				ContentFunc: func() string {
					e, snap, ep, ok := lookup()
					if e.Folder {
						return fmt.Sprintf("(%d)", snap.groupCounts[e.ID])
					}
					if !ok {
						return ""
					}
					if ep.Handler != "" {
						return ep.Handler
					}
					if ep.File != "" {
						return fmt.Sprintf("%s:%d", path.Base(ep.File), ep.Line+1)
					}
					return ""
				},
				MaxLines:  1,
				Style:     core.Style{FontSize: labelSize, FlexShrink: core.Shrink(1), MaxWidth: core.Pt(180), TextOverflow: core.EllipsizeTail},
				StyleFunc: ui.Colored(role(cx, "secondary")),
			},
			core.Text{
				ContentFunc: func() string {
					e, _, ep, ok := lookup()
					if e.Folder || !ok {
						return ""
					}
					meta := ep.Framework
					if ep.Module != "" && ep.Module != meta {
						if meta != "" {
							meta += " · " + ep.Module
						} else {
							meta = ep.Module
						}
					}
					return meta
				},
				MaxLines:  1,
				Style:     core.Style{FontSize: tinySize, FlexShrink: core.NoShrink, MaxWidth: core.Pt(150), TextOverflow: core.EllipsizeTail},
				StyleFunc: ui.Colored(role(cx, "textMuted")),
			},
		},
	}
}
