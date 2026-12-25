package workbench

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"net/url"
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

	endpointsHTTPResponseCap = 50
)

type endpointSelection struct {
	ep workspace.Endpoint
	ok bool
}

func (a endpointSelection) equal(b endpointSelection) bool {
	return a.ok == b.ok && (!a.ok || a.ep.Equal(b.ep))
}

type endpointsViewOptions struct {
	GroupByModule      bool `json:"groupByModule"`
	GroupByFramework   bool `json:"groupByFramework"`
	GroupByType        bool `json:"groupByType"`
	GroupByFile        bool `json:"groupByFile"`
	GroupByPrefix      bool `json:"groupByPrefix"`
	AutoscrollToSource bool `json:"autoscrollToSource"`
}

func defaultEndpointsViewOptions() endpointsViewOptions {
	return endpointsViewOptions{
		GroupByModule:      true,
		GroupByFramework:   true,
		GroupByFile:        true,
		AutoscrollToSource: true,
	}
}

func (o endpointsViewOptions) groupDimensions() []string {
	var dims []string
	if o.GroupByModule {
		dims = append(dims, endpointsGroupModule)
	}
	if o.GroupByFramework {
		dims = append(dims, endpointsGroupFramework)
	}
	if o.GroupByType {
		dims = append(dims, endpointsGroupType)
	}
	if o.GroupByFile {
		dims = append(dims, endpointsGroupFile)
	}
	if o.GroupByPrefix {
		dims = append(dims, endpointsGroupPrefix)
	}
	return dims
}

func (o endpointsViewOptions) isGrouped() bool {
	return o.GroupByModule || o.GroupByFramework || o.GroupByType || o.GroupByFile || o.GroupByPrefix
}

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
	expanded           *core.Signal[[]string]
	collapsedByUser    map[string]bool
	lastDimsKey        string
	filterExpanded     bool
	selected           *core.Signal[string]
	lastEndpointID     *core.Signal[string]
	detailTab          *core.Signal[int]
	showDetail         *core.Signal[bool]
	splitMode          *core.Signal[string]
	splitRatio         *core.Signal[float32]
	httpSplitRatio     *core.Signal[float32]
	openAPIFormat      *core.Signal[string]
	exampleLang        *core.Signal[string]
	httpDrafts         *core.Signal[map[string]string]
	httpEnv            *core.Signal[string]
	httpEnvOptions     *core.Signal[[]string]
	httpEnvReload      *core.Signal[uint64]
	httpRunning        *core.Signal[*requestRun]
	httpMessages       *core.Signal[map[string]string]
	httpExchanges      *core.Signal[map[string]*httpExchange]
	httpOrder          []string
	refreshSeq         *core.Signal[uint64]
	loaded             bool
	dirty              bool
	requestID          uint64
	inFlightCancel     context.CancelFunc
	inFlightSeq        uint64
	pendingCompletions map[*buffer]func([]workspace.Endpoint)
	index              *workspace.EndpointIndex
	listRef            base.TreeRef
}

func newProjectEndpoints(cx *core.Scope) *projectEndpoints {
	return &projectEndpoints{
		items:           core.NewSignalFunc(cx, []workspace.Endpoint(nil), func(a, b []workspace.Endpoint) bool { return slices.EqualFunc(a, b, workspace.Endpoint.Equal) }),
		loading:         core.NewSignal(cx, false),
		errorText:       core.NewSignal(cx, ""),
		statusText:      core.NewSignal(cx, ""),
		query:           core.NewSignal(cx, ""),
		moduleFilter:    core.NewSignal(cx, "ALL"),
		typeFilter:      core.NewSignal(cx, "ALL"),
		frameworkFilter: core.NewSignal(cx, "ALL"),
		methodFilter:    core.NewSignal(cx, "ALL"),
		directionFilter: core.NewSignal(cx, "ALL"),
		expanded:        core.NewSignalFunc(cx, []string(nil), slices.Equal),
		collapsedByUser: make(map[string]bool),
		selected:        core.NewSignal(cx, ""),
		lastEndpointID:  core.NewSignal(cx, ""),
		detailTab:       core.NewSignal(cx, endpointsTabDoc),
		showDetail:      core.NewSignal(cx, true),
		splitMode:       core.NewSignal(cx, endpointsSplitAuto),
		splitRatio:      core.NewSignal[float32](cx, 0.44),
		httpSplitRatio:  core.NewSignal[float32](cx, 0.48),
		openAPIFormat:   core.NewSignal(cx, "yaml"),
		exampleLang:     core.NewSignal(cx, "curl"),
		httpDrafts:      core.NewSignalFunc(cx, map[string]string{}, maps.Equal),
		httpEnv:         core.NewSignal(cx, ""),
		httpEnvOptions:  core.NewSignalFunc(cx, []string(nil), slices.Equal),
		httpEnvReload:   core.NewSignal(cx, uint64(0)),
		httpRunning:     core.NewSignal(cx, (*requestRun)(nil)),
		httpMessages:    core.NewSignalFunc(cx, map[string]string{}, maps.Equal),
		httpExchanges:   core.NewSignalFunc(cx, map[string]*httpExchange{}, maps.Equal),
		refreshSeq:      core.NewSignal(cx, uint64(0)),
		index:           workspace.NewEndpointIndex(),
	}
}

func (ep *projectEndpoints) expandAll(snap endpointsTreeSnapshot) {
	if ep == nil {
		return
	}
	if !ep.filterExpanded {
		clear(ep.collapsedByUser)
	}
	ep.expanded.Set(slices.Clone(snap.groupIDs))
}

func (ep *projectEndpoints) collapseAll(snap endpointsTreeSnapshot) {
	if ep == nil {
		return
	}
	if !ep.filterExpanded {
		if ep.collapsedByUser == nil {
			ep.collapsedByUser = make(map[string]bool)
		}
		for _, gid := range snap.groupIDs {
			ep.collapsedByUser[gid] = true
		}
	}
	ep.expanded.Set(nil)
}

func (ep *projectEndpoints) expandAncestorsFor(snap endpointsTreeSnapshot, itemID string) {
	if ep == nil || itemID == "" {
		return
	}
	var ancestors []string
	for cur := snap.parentByID[itemID]; cur != ""; cur = snap.parentByID[cur] {
		ancestors = append(ancestors, cur)
	}
	if len(ancestors) == 0 {
		return
	}
	next := slices.Clone(ep.expanded.GetUntracked())
	changed := false
	for _, gid := range ancestors {
		delete(ep.collapsedByUser, gid)
		if !slices.Contains(next, gid) {
			next = append(next, gid)
			changed = true
		}
	}
	if changed {
		ep.expanded.Set(next)
	}
}

func (ep *projectEndpoints) invalidate(paths ...string) {
	if ep == nil {
		return
	}
	if ep.index != nil {
		ep.index.Invalidate(paths...)
	}
	ep.dirty = true
	ep.refreshSeq.Update(func(n uint64) uint64 { return n + 1 })
}

func (ep *projectEndpoints) hasCurrentInFlight() bool {
	return ep != nil && ep.inFlightCancel != nil && ep.inFlightSeq == ep.refreshSeq.GetUntracked()
}

func (ep *projectEndpoints) touchHTTPKey(epID string) {
	if epID == "" {
		return
	}
	if idx := slices.Index(ep.httpOrder, epID); idx >= 0 {
		ep.httpOrder = slices.Delete(ep.httpOrder, idx, idx+1)
	}
	ep.httpOrder = append(ep.httpOrder, epID)
	for len(ep.httpOrder) > endpointsHTTPResponseCap {
		evict := ep.httpOrder[0]
		ep.httpOrder = ep.httpOrder[1:]
		ep.httpExchanges.Update(func(prev map[string]*httpExchange) map[string]*httpExchange {
			if _, ok := prev[evict]; !ok {
				return prev
			}
			next := maps.Clone(prev)
			delete(next, evict)
			return next
		})
		ep.httpMessages.Update(func(prev map[string]string) map[string]string {
			if _, ok := prev[evict]; !ok {
				return prev
			}
			next := maps.Clone(prev)
			delete(next, evict)
			return next
		})
	}
}

func (ep *projectEndpoints) setHTTPMessage(epID, msg string) {
	if ep == nil || epID == "" {
		return
	}
	ep.touchHTTPKey(epID)
	ep.httpMessages.Update(func(prev map[string]string) map[string]string {
		next := maps.Clone(prev)
		if next == nil {
			next = make(map[string]string)
		}
		if msg == "" {
			delete(next, epID)
		} else {
			next[epID] = msg
		}
		return next
	})
}

func (ep *projectEndpoints) setHTTPExchange(epID string, ex *httpExchange) {
	if ep == nil || epID == "" {
		return
	}
	ep.touchHTTPKey(epID)
	ep.httpExchanges.Update(func(prev map[string]*httpExchange) map[string]*httpExchange {
		next := maps.Clone(prev)
		if next == nil {
			next = make(map[string]*httpExchange)
		}
		if ex == nil {
			delete(next, epID)
		} else {
			next[epID] = ex
		}
		return next
	})
}

func (w *workbench) requireEndpointsTrust(tree *projectTree, setMsg func(string)) bool {
	if tree == nil || tree.root == nil {
		return false
	}
	if tree.trusted.Get() && tree.tools != nil && tree.root.RequireTrust() == nil {
		return true
	}
	if setMsg != nil {
		setMsg(locales.For(w.cx).EndpointsRestrictedRun())
	}
	if tree.remote != nil {
		w.trustPromptForRemote(tree.canonical, nil, nil)
	} else {
		w.trustPromptFor(tree.canonical, nil)
	}
	return false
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
	if (!tree.endpoints.loaded || tree.endpoints.dirty) && !tree.endpoints.hasCurrentInFlight() {
		w.refreshEndpoints(tree)
	}
	w.focusDock(tree, endpointsPaneID, tree.endpoints.listRef.Focus)
}

func (w *workbench) refreshEndpoints(tree *projectTree) {
	if tree == nil || tree.root == nil || tree.endpoints == nil {
		return
	}
	ep := tree.endpoints
	if ep.inFlightCancel != nil {
		ep.inFlightCancel()
		ep.inFlightCancel = nil
	}
	seq := ep.refreshSeq.GetUntracked()
	ep.requestID++
	reqID := ep.requestID
	ep.inFlightSeq = seq
	ep.loading.Set(true)
	ep.errorText.Set("")
	// Always snapshot overlays belonging exclusively to this project tree (multi-project safe).
	overlays := w.draftOverlaysFor(tree)
	parentCtx := tree.ctx
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	runCtx, cancel := context.WithCancel(parentCtx)
	ep.inFlightCancel = cancel
	root := tree.root
	idx := ep.index
	go func() {
		defer cancel()
		var (
			found []workspace.Endpoint
			err   error
		)
		if idx != nil {
			found, err = idx.Discover(runCtx, root, overlays)
		} else {
			found, err = workspace.DiscoverEndpoints(runCtx, root, overlays)
		}
		w.cx.Post(func() {
			// Guard by project lifecycle ctx and requestID only (not w.project.Get() == tree)
			// so background project tabs never stay stuck in "Scanning…".
			if parentCtx.Err() != nil || ep.requestID != reqID {
				return
			}
			ep.inFlightCancel = nil
			ep.loading.Set(false)
			if err != nil {
				if runCtx.Err() == nil {
					ep.errorText.Set(w.reason(err))
				}
				ep.pendingCompletions = nil
				return
			}
			if ep.refreshSeq.GetUntracked() != seq {
				// A newer invalidation happened while discovery was in flight:
				// preserve dirty and avoid overwriting items with stale results.
				ep.pendingCompletions = nil
				return
			}
			ep.loaded = true
			ep.dirty = false
			ep.items.Set(found)
			if cur := ep.selected.Get(); cur != "" && !strings.HasPrefix(cur, "group:") {
				if !slices.ContainsFunc(found, func(item workspace.Endpoint) bool { return item.ID() == cur }) {
					ep.selected.Set("")
				}
			}
			if last := ep.lastEndpointID.Get(); last != "" {
				if !slices.ContainsFunc(found, func(item workspace.Endpoint) bool { return item.ID() == last }) {
					ep.lastEndpointID.Set("")
				}
			}
			if ep.selected.Get() == "" && len(found) > 0 {
				ep.selected.Set(found[0].ID())
				ep.lastEndpointID.Set(found[0].ID())
			}
			if len(ep.pendingCompletions) > 0 {
				waiters := ep.pendingCompletions
				ep.pendingCompletions = nil
				for _, fn := range waiters {
					fn(found)
				}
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

func (w *workbench) updateEndpointsOptions(fn func(*endpointsViewOptions)) {
	w.storeSetting(w.endpointsOptions.Update(func(next endpointsViewOptions) endpointsViewOptions {
		fn(&next)
		return next
	}))
}

func (w *workbench) navigateToEndpointSource(tree *projectTree, ep workspace.Endpoint, focus bool) {
	if tree == nil || tree.root == nil || ep.File == "" || w.project.Get() != tree {
		return
	}
	pos := editor.Position{Line: max(0, ep.Line), Column: max(0, ep.Column)}
	w.openEditor(tree.root, filepath.FromSlash(ep.File), editorOpening{
		position:  &pos,
		preview:   !focus,
		keepFocus: !focus,
	})
}

func (w *workbench) revealEndpointSource(tree *projectTree, ep workspace.Endpoint) {
	w.navigateToEndpointSource(tree, ep, false)
}

func (w *workbench) jumpToEndpointSource(tree *projectTree, ep workspace.Endpoint) {
	w.navigateToEndpointSource(tree, ep, true)
}

func (w *workbench) endpointRequestContent(tree *projectTree, ep workspace.Endpoint) string {
	if tree != nil && tree.endpoints != nil {
		if draft, ok := tree.endpoints.httpDrafts.GetUntracked()[ep.ID()]; ok && strings.TrimSpace(draft) != "" {
			return draft
		}
	}
	return workspace.FormatEndpointHTTPRequest(w.resolveEndpointEffective(tree, ep))
}

func endpointCanOpenInBrowser(ep workspace.Endpoint) bool {
	if ep.Protocol != "" && ep.Protocol != workspace.EndpointProtocolHTTP && ep.Protocol != workspace.EndpointProtocolOpenAPI {
		return false
	}
	switch strings.ToUpper(strings.TrimSpace(ep.Method)) {
	case "", "GET", "HEAD", "ANY":
		return true
	default:
		return false
	}
}

func (w *workbench) openEndpointInHTTPClient(tree *projectTree, ep workspace.Endpoint) {
	if tree == nil || w.project.Get() != tree {
		return
	}
	content := w.endpointRequestContent(tree, ep)
	w.createScratch("endpoints", "http", content, nil)
}

func (w *workbench) openEndpointInBrowser(tree *projectTree, ep workspace.Endpoint) {
	if tree == nil || tree.endpoints == nil || w.project.Get() != tree || !endpointCanOpenInBrowser(ep) {
		return
	}
	if !w.requireEndpointsTrust(tree, tree.endpoints.errorText.Set) {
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
	if mode == "save" && !w.requireEndpointsTrust(tree, tree.endpoints.errorText.Set) {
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
	isRemote := tree.remote != nil
	go func() {
		spec := workspace.GenerateProjectOpenAPI(title, resolved, format)
		if ctx.Err() != nil {
			return
		}
		switch mode {
		case "copy":
			w.cx.Post(func() {
				if ctx.Err() != nil || w.project.Get() != tree {
					return
				}
				w.cx.SetClipboard(spec)
				tree.endpoints.statusText.Set(tr.EndpointsCopySpec())
			})
		case "save":
			filename := "openapi.yaml"
			mimeType := "application/yaml"
			if strings.EqualFold(format, "json") {
				filename = "openapi.json"
				mimeType = "application/json"
			}
			startDir := rootPath
			if isRemote {
				startDir = ""
			}
			w.cx.Post(func() {
				if ctx.Err() != nil || w.project.Get() != tree {
					return
				}
				if !w.requireEndpointsTrust(tree, tree.endpoints.errorText.Set) {
					return
				}
				w.cx.SaveFile(core.SaveOptions{
					Name:  filename,
					MIME:  mimeType,
					Start: startDir,
					Data:  []byte(spec),
				}, func(saved bool, savedPath string, saveErr error) {
					if ctx.Err() != nil {
						return
					}
					if saveErr != nil {
						tree.endpoints.errorText.Set(w.reason(saveErr))
						return
					}
					if !saved {
						return
					}
					baseName := filepath.Base(savedPath)
					if baseName == "" || baseName == "." {
						baseName = filename
					}
					tree.endpoints.statusText.Set(tr.EndpointsSavedSpec(baseName))
					if !isRemote && savedPath != "" {
						if rel, err := filepath.Rel(rootPath, savedPath); err == nil && rel != "." && filepath.IsLocal(rel) {
							tree.read(filepath.Dir(rel))
							if w.project.Get() == tree {
								w.openFile(rootFolder, rel, false)
							}
						}
					}
				})
			})
		default:
			ext := "yaml"
			if strings.EqualFold(format, "json") {
				ext = "json"
			}
			w.cx.Post(func() {
				if ctx.Err() != nil || w.project.Get() != tree {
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
		case strings.Contains(lower, "websocket"):
			return icons.EndpointWebSocket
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
		case strings.Contains(lower, "http client"):
			return icons.EndpointClient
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

type endpointGroupMeta struct {
	dim       string
	key       string
	label     string
	secondary string
	count     int
}

type endpointsTreeSnapshot struct {
	items      []base.TreeItem
	byID       map[string]workspace.Endpoint
	groups     map[string]endpointGroupMeta
	groupFirst map[string]workspace.Endpoint
	parentByID map[string]string
	groupIDs   []string
	dimsKey    string
}

func endpointGroupBucketKey(dim string, ep workspace.Endpoint) string {
	var key string
	switch dim {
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
		return "Other"
	}
	return key
}

func buildEndpointsTree(filtered []workspace.Endpoint, opts endpointsViewOptions) endpointsTreeSnapshot {
	dims := opts.groupDimensions()
	snap := endpointsTreeSnapshot{
		byID:       make(map[string]workspace.Endpoint, len(filtered)),
		groups:     make(map[string]endpointGroupMeta),
		groupFirst: make(map[string]workspace.Endpoint),
		parentByID: make(map[string]string, len(filtered)),
		dimsKey:    strings.Join(dims, ","),
	}
	for _, ep := range filtered {
		snap.byID[ep.ID()] = ep
	}
	if len(dims) == 0 {
		snap.items = make([]base.TreeItem, 0, len(filtered))
		for _, ep := range filtered {
			snap.items = append(snap.items, base.TreeItem{
				ID:    ep.ID(),
				Label: ep.Method + " " + ep.Path + " " + ep.Handler,
			})
		}
		return snap
	}

	var buildLevel func(eps []workspace.Endpoint, depth int, parentID string) []base.TreeItem
	buildLevel = func(eps []workspace.Endpoint, depth int, parentID string) []base.TreeItem {
		dim := dims[depth]
		buckets := make(map[string][]workspace.Endpoint)
		for _, ep := range eps {
			key := endpointGroupBucketKey(dim, ep)
			buckets[key] = append(buckets[key], ep)
		}
		keys := make([]string, 0, len(buckets))
		for k := range buckets {
			keys = append(keys, k)
		}
		if dim == endpointsGroupFile {
			slices.SortStableFunc(keys, func(a, b string) int {
				if c := cmp.Compare(strings.ToLower(path.Base(a)), strings.ToLower(path.Base(b))); c != 0 {
					return c
				}
				return cmp.Compare(a, b)
			})
		} else {
			slices.SortStableFunc(keys, cmp.Compare)
		}

		items := make([]base.TreeItem, 0, len(keys))
		for _, key := range keys {
			bucket := buckets[key]
			gid := "group:" + dim + ":" + key
			if parentID != "" {
				gid = parentID + "\x1f" + dim + ":" + key
				snap.parentByID[gid] = parentID
			}
			label := key
			secondary := ""
			if dim == endpointsGroupFile && key != "Other" {
				label = path.Base(key)
				if dir := path.Dir(key); dir != "." && dir != "/" {
					if opts.GroupByModule && len(bucket) > 0 && bucket[0].Module != "" {
						mod := bucket[0].Module
						if dir == mod {
							dir = ""
						} else if strings.HasPrefix(dir, mod+"/") {
							dir = strings.TrimPrefix(dir, mod+"/")
						}
					}
					secondary = dir
				}
			}
			snap.groups[gid] = endpointGroupMeta{
				dim:       dim,
				key:       key,
				label:     label,
				secondary: secondary,
				count:     len(bucket),
			}
			if len(bucket) > 0 {
				snap.groupFirst[gid] = bucket[0]
			}
			snap.groupIDs = append(snap.groupIDs, gid)

			var children []base.TreeItem
			if depth+1 < len(dims) {
				children = buildLevel(bucket, depth+1, gid)
			} else {
				children = make([]base.TreeItem, 0, len(bucket))
				for _, ep := range bucket {
					epID := ep.ID()
					snap.parentByID[epID] = gid
					children = append(children, base.TreeItem{
						ID:    epID,
						Label: ep.Method + " " + ep.Path + " " + ep.Handler,
					})
				}
			}
			items = append(items, base.TreeItem{
				ID:       gid,
				Label:    label,
				Children: children,
			})
		}
		return items
	}

	snap.items = buildLevel(filtered, 0, "")
	return snap
}

func (w *workbench) endpointContextMenuItems(tr locales.Messages, tree *projectTree, ep workspace.Endpoint) []desktop.MenuItem {
	icon := func(name icons.Name) desktop.MenuIcon { return desktop.MenuIcon{SVG: name.SVG(w.cx.Dark(), 14)} }
	resolved := w.resolveEndpointEffective(tree, ep)
	fullURL := endpointResolvedURL(resolved)
	canBrowser := endpointCanOpenInBrowser(ep)
	canRun := ep.Protocol != workspace.EndpointProtocolGRPC && ep.Protocol != workspace.EndpointProtocolWebSocket

	return []desktop.MenuItem{
		{Label: tr.EndpointsJumpToSource(), Icon: icon(icons.FileCode), Disabled: ep.File == "", OnSelect: func() { w.jumpToEndpointSource(tree, ep) }},
		{Label: tr.EndpointsGenerateHTTPRequest(), Icon: icon(icons.HTTPClient), OnSelect: func() { w.openEndpointInHTTPClient(tree, ep) }},
		{Label: tr.EndpointsRunRequest(), Icon: icon(icons.Run), Disabled: !canRun, OnSelect: func() {
			tree.endpoints.selected.Set(ep.ID())
			tree.endpoints.lastEndpointID.Set(ep.ID())
			tree.endpoints.showDetail.Set(true)
			tree.endpoints.detailTab.Set(endpointsTabHTTP)
			w.runEndpointHTTPRequest(tree, ep, w.endpointRequestContent(tree, ep))
		}},
		{Separator: true},
		{Label: tr.EndpointsCopyURL(), Icon: icon(icons.Copy), OnSelect: func() { w.cx.SetClipboard(fullURL) }},
		{Label: tr.EndpointsCopyPath(), Icon: icon(icons.Copy), OnSelect: func() { w.cx.SetClipboard(ep.Path) }},
		{Label: tr.EndpointsCopyCurl(), Icon: icon(icons.Copy), OnSelect: func() { w.copyEndpointAsCurl(tree, ep) }},
		{Label: tr.EndpointsFindUsages(), Icon: icon(icons.ToolUsages), OnSelect: func() { w.findEndpointUsages(tree, ep) }},
		{Label: tr.EndpointsOpenInBrowser(), Icon: icon(icons.ExternalLink), Disabled: !canBrowser, OnSelect: func() { w.openEndpointInBrowser(tree, ep) }},
		{Separator: true},
		{Label: tr.EndpointsShowOpenAPI(), Icon: icon(icons.EndpointOpenAPI), OnSelect: func() {
			tree.endpoints.selected.Set(ep.ID())
			tree.endpoints.lastEndpointID.Set(ep.ID())
			tree.endpoints.showDetail.Set(true)
			tree.endpoints.detailTab.Set(endpointsTabOpenAPI)
		}},
	}
}

func (w *workbench) endpointsView(cx *core.Scope, tree *projectTree) core.Node {
	viewCx := cx
	tr := locales.For(cx)
	state := tree.endpoints

	// Initial lazy scan or deferred dirty rescan when tool window becomes visible.
	cx.Effect(func() {
		if tree.docks.visible(endpointsPaneID) && (!state.loaded || state.dirty) && !state.hasCurrentInFlight() {
			w.refreshEndpoints(tree)
		}
	})

	// 400ms debounced incremental refresh on workspace file saves / syncProject.
	// When the tool window is hidden, keep dirty=true and defer scanning until opened.
	cx.Effect(func() {
		rev := state.refreshSeq.Get()
		if rev == 0 || !state.loaded {
			return
		}
		if !tree.docks.visible(endpointsPaneID) {
			state.dirty = true
			return
		}
		ctx := cx.Context()
		cx.AfterFunc(400*time.Millisecond, func() {
			if ctx.Err() != nil || (tree.ctx != nil && tree.ctx.Err() != nil) {
				return
			}
			w.refreshEndpoints(tree)
		})
	})

	// Refresh HTTP environment list when http-client.env.json reloads, project syncs, or reload triggers.
	cx.Effect(func() {
		state.httpEnvReload.Get()
		state.refreshSeq.Get()
		if tree.http != nil {
			tree.http.reload.Get()
		}
		if !tree.docks.visible(endpointsPaneID) {
			return
		}
		overlays := core.Untracked(cx, func() map[string]string { return w.draftOverlaysFor(tree) })
		ctx := cx.Context()
		go func() {
			data, err := tree.root.ReadHTTPEnvironments("endpoints.http", overlays)
			cx.Post(func() {
				if ctx.Err() != nil || (tree.ctx != nil && tree.ctx.Err() != nil) {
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
		return buildEndpointsTree(filtered.Get(), w.endpointsOptions.Get())
	}, nil)

	// Reconcile group expansion when endpoints load, filters change, or grouping dimensions change:
	// newly discovered groups auto-expand, active filters temporarily expand matching groups,
	// and manual user collapses are preserved across refreshes and filter-then-clear cycles.
	cx.Effect(func() {
		snap := treeSnap.Get()
		filterActive := strings.TrimSpace(state.query.Get()) != "" ||
			state.moduleFilter.Get() != "ALL" ||
			state.typeFilter.Get() != "ALL" ||
			state.frameworkFilter.Get() != "ALL" ||
			state.methodFilter.Get() != "ALL" ||
			state.directionFilter.Get() != "ALL"

		cx.Untrack(func() {
			if snap.dimsKey != state.lastDimsKey {
				state.lastDimsKey = snap.dimsKey
				clear(state.collapsedByUser)
			}
			if len(snap.groupIDs) == 0 {
				state.filterExpanded = filterActive
				if len(state.expanded.GetUntracked()) > 0 {
					state.expanded.Set(nil)
				}
				return
			}
			if filterActive {
				state.filterExpanded = true
				state.expanded.Set(slices.Clone(snap.groupIDs))
				return
			}
			state.filterExpanded = false
			next := make([]string, 0, len(snap.groupIDs))
			for _, gid := range snap.groupIDs {
				if !state.collapsedByUser[gid] {
					next = append(next, gid)
				}
			}
			state.expanded.Set(next)
		})
	})

	// Stable memoized selection using Endpoint.Equal so background refreshes/re-groupings
	// do not tear down or reset the Detail Pane / embedded HTTP editor.
	activeSelection := core.NewMemoFunc(cx, func() endpointSelection {
		snap := treeSnap.Get()
		selID := state.selected.Get()
		if ep, ok := snap.byID[selID]; ok {
			return endpointSelection{ep: ep, ok: true}
		}
		if ep, ok := snap.groupFirst[selID]; ok {
			return endpointSelection{ep: ep, ok: true}
		}
		if lastID := state.lastEndpointID.Get(); lastID != "" {
			if ep, ok := snap.byID[lastID]; ok {
				return endpointSelection{ep: ep, ok: true}
			}
		}
		if items := filtered.Get(); len(items) > 0 {
			return endpointSelection{ep: items[0], ok: true}
		}
		return endpointSelection{}
	}, endpointSelection.equal)

	// F4 jumps to selected endpoint source only when THIS project is active and Endpoints is focused.
	cx.Effect(func() {
		if w.project.Get() == tree && w.pane.Get() == endpointsPaneID && w.openDialog.Get() == "" {
			cx.OnKeyWith("f4", core.KeyOptions{When: core.KeyNotEditing}, func() {
				snap := treeSnap.GetUntracked()
				if selID := state.selected.GetUntracked(); selID != "" {
					if ep, ok := snap.byID[selID]; ok {
						w.jumpToEndpointSource(tree, ep)
						return
					}
					if strings.HasPrefix(selID, "group:") {
						return
					}
				}
				if sel := activeSelection.GetUntracked(); sel.ok {
					w.jumpToEndpointSource(tree, sel.ep)
				}
			})
		}
	})

	sameSelectOptions := func(a, b []ui.Option[string]) bool {
		return slices.EqualFunc(a, b, func(x, y ui.Option[string]) bool {
			return x.Value == y.Value && x.Label == y.Label
		})
	}
	moduleOptionsMemo := core.NewMemoFunc(cx, func() []ui.Option[string] {
		t := locales.For(cx)
		opts := []ui.Option[string]{{Value: "ALL", Label: t.EndpointsAllModules()}}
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
	}, sameSelectOptions)
	moduleOptions := moduleOptionsMemo.Get

	typeOptions := func() []ui.Option[string] {
		t := locales.For(cx)
		return []ui.Option[string]{
			{Value: "ALL", Label: t.EndpointsAllTypes()},
			{Value: string(workspace.EndpointProtocolHTTP), Label: "HTTP"},
			{Value: string(workspace.EndpointProtocolWebSocket), Label: "WebSocket"},
			{Value: string(workspace.EndpointProtocolGraphQL), Label: "GraphQL"},
			{Value: string(workspace.EndpointProtocolGRPC), Label: "gRPC"},
			{Value: string(workspace.EndpointProtocolOpenAPI), Label: "OpenAPI"},
		}
	}

	frameworkOptionsMemo := core.NewMemoFunc(cx, func() []ui.Option[string] {
		t := locales.For(cx)
		opts := []ui.Option[string]{{Value: "ALL", Label: t.EndpointsAllFrameworks()}}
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
	}, sameSelectOptions)
	frameworkOptions := frameworkOptionsMemo.Get

	methodOptions := func() []ui.Option[string] {
		t := locales.For(cx)
		return []ui.Option[string]{
			{Value: "ALL", Label: t.EndpointsAllMethods()},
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
	}

	directionOptions := func() []ui.Option[string] {
		t := locales.For(cx)
		return []ui.Option[string]{
			{Value: "ALL", Label: t.EndpointsDirectionAll()},
			{Value: string(workspace.EndpointDirectionServer), Label: t.EndpointsDirectionServer()},
			{Value: string(workspace.EndpointDirectionClient), Label: t.EndpointsDirectionClient()},
			{Value: string(workspace.EndpointDirectionSpec), Label: t.EndpointsDirectionSpec()},
		}
	}

	groupByBtn := menuButton(
		iconButton(cx, "endpoints.group-by", tr.EndpointsGroupBy, icons.GroupBy, 24, nil),
		func() []desktop.MenuItem {
			t := locales.For(cx)
			opts := w.endpointsOptions.Get()
			toggle := func(label string, checked bool, apply func(*endpointsViewOptions)) desktop.MenuItem {
				return desktop.MenuItem{
					Label:     label,
					Checkable: true,
					Checked:   checked,
					OnSelect:  func() { w.updateEndpointsOptions(apply) },
				}
			}
			return []desktop.MenuItem{
				{
					Label:     t.EndpointsGroupNone(),
					Checkable: true,
					Checked:   !opts.isGrouped(),
					OnSelect: func() {
						w.updateEndpointsOptions(func(o *endpointsViewOptions) {
							o.GroupByModule = false
							o.GroupByFramework = false
							o.GroupByType = false
							o.GroupByFile = false
							o.GroupByPrefix = false
						})
					},
				},
				{Separator: true},
				toggle(t.EndpointsGroupModule(), opts.GroupByModule, func(o *endpointsViewOptions) { o.GroupByModule = !o.GroupByModule }),
				toggle(t.EndpointsGroupFramework(), opts.GroupByFramework, func(o *endpointsViewOptions) { o.GroupByFramework = !o.GroupByFramework }),
				toggle(t.EndpointsGroupType(), opts.GroupByType, func(o *endpointsViewOptions) { o.GroupByType = !o.GroupByType }),
				toggle(t.EndpointsGroupFile(), opts.GroupByFile, func(o *endpointsViewOptions) { o.GroupByFile = !o.GroupByFile }),
				toggle(t.EndpointsGroupPrefix(), opts.GroupByPrefix, func(o *endpointsViewOptions) { o.GroupByPrefix = !o.GroupByPrefix }),
				{Separator: true},
				{
					Label:    t.EndpointsExpandAll(),
					Disabled: !opts.isGrouped(),
					OnSelect: func() { state.expandAll(treeSnap.GetUntracked()) },
				},
				{
					Label:    t.EndpointsCollapseAll(),
					Disabled: !opts.isGrouped(),
					OnSelect: func() { state.collapseAll(treeSnap.GetUntracked()) },
				},
			}
		},
		core.AlignEnd,
		nil,
	)

	exportBtn := menuButton(
		iconButton(cx, "endpoints.export-openapi", tr.EndpointsExportOpenAPI, icons.Export, 24, nil),
		func() []desktop.MenuItem {
			t := locales.For(cx)
			return []desktop.MenuItem{
				{Label: t.EndpointsExportOpenAPIYAML(), OnSelect: func() { w.exportFullOpenAPI(tree, "yaml", "scratch") }},
				{Label: t.EndpointsExportOpenAPIJSON(), OnSelect: func() { w.exportFullOpenAPI(tree, "json", "scratch") }},
				{Separator: true},
				{Label: t.EndpointsCopyFullOpenAPIYAML(), OnSelect: func() { w.exportFullOpenAPI(tree, "yaml", "copy") }},
				{Label: t.EndpointsCopyFullOpenAPIJSON(), OnSelect: func() { w.exportFullOpenAPI(tree, "json", "copy") }},
				{Separator: true},
				{Label: t.EndpointsSaveOpenAPIYAML(), OnSelect: func() { w.exportFullOpenAPI(tree, "yaml", "save") }},
				{Label: t.EndpointsSaveOpenAPIJSON(), OnSelect: func() { w.exportFullOpenAPI(tree, "json", "save") }},
			}
		},
		core.AlignEnd,
		nil,
	)

	viewOptionsBtn := menuButton(
		iconButton(cx, "endpoints.view-options", tr.EndpointsViewOptions, icons.MoreVertical, 24, nil),
		func() []desktop.MenuItem {
			t := locales.For(cx)
			sm := state.splitMode.Get()
			return []desktop.MenuItem{
				{
					Label:     t.EndpointsShowDetails(),
					Checkable: true,
					Checked:   state.showDetail.Get(),
					OnSelect:  func() { state.showDetail.Set(!state.showDetail.Get()) },
				},
				{Separator: true},
				{
					Label:     t.EndpointsSplitSideBySide(),
					Checkable: true,
					Checked:   sm == endpointsSplitHorizontal,
					OnSelect:  func() { state.splitMode.Set(endpointsSplitHorizontal) },
				},
				{
					Label:     t.EndpointsSplitTopBottom(),
					Checkable: true,
					Checked:   sm == endpointsSplitVertical,
					OnSelect:  func() { state.splitMode.Set(endpointsSplitVertical) },
				},
				{Separator: true},
				{
					Label:     t.EndpointsAutoscrollToSource(),
					Checkable: true,
					Checked:   w.endpointsOptions.Get().AutoscrollToSource,
					OnSelect: func() {
						w.updateEndpointsOptions(func(o *endpointsViewOptions) {
							o.AutoscrollToSource = !o.AutoscrollToSource
						})
					},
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
		Disabled: func() bool { return !activeSelection.Get().ok },
		OnPress: func() {
			if sel := activeSelection.Get(); sel.ok {
				w.openEndpointInHTTPClient(tree, sel.ep)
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
								return locales.For(cx).EndpointsScanning()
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
						LabelFunc:   func() string { return locales.For(cx).EndpointsModuleFilter() },
						Style:       core.Style{Width: core.Pt(104)},
						Value:       state.moduleFilter.Get,
						OnChange:    state.moduleFilter.Set,
						OptionsFunc: moduleOptions,
					},
					ui.Select[string]{
						TestID:      "endpoints.type",
						LabelFunc:   func() string { return locales.For(cx).EndpointsTypeFilter() },
						Style:       core.Style{Width: core.Pt(92)},
						Value:       state.typeFilter.Get,
						OnChange:    state.typeFilter.Set,
						OptionsFunc: typeOptions,
					},
					ui.Select[string]{
						TestID:      "endpoints.framework",
						LabelFunc:   func() string { return locales.For(cx).EndpointsFrameworkFilter() },
						Style:       core.Style{Width: core.Pt(110)},
						Value:       state.frameworkFilter.Get,
						OnChange:    state.frameworkFilter.Set,
						OptionsFunc: frameworkOptions,
					},
					ui.Select[string]{
						TestID:      "endpoints.method",
						LabelFunc:   func() string { return locales.For(cx).EndpointsMethodFilter() },
						Style:       core.Style{Width: core.Pt(86)},
						Value:       state.methodFilter.Get,
						OnChange:    state.methodFilter.Set,
						OptionsFunc: methodOptions,
					},
					ui.Select[string]{
						TestID:      "endpoints.direction",
						LabelFunc:   func() string { return locales.For(cx).EndpointsDirectionFilter() },
						Style:       core.Style{Width: core.Pt(94)},
						Value:       state.directionFilter.Get,
						OnChange:    state.directionFilter.Set,
						OptionsFunc: directionOptions,
					},
					openHTTPBtn,
				},
			},
		},
	}

	// Virtualized master tree using base.Tree.Row and Empty (ZERO core.Dynamic in rows!).
	// Allows selecting group: nodes so Up/Down arrow navigation flows smoothly through grouped trees.
	list := base.Tree{
		TestID:        "endpoints.list",
		Ref:           &state.listRef,
		Label:         tr.Endpoints(),
		Style:         fill,
		EstimatedSize: w.metrics().row,
		ListStyle:     core.Style{Padding: core.Symmetric(2, 4)},
		Items:         func() []base.TreeItem { return treeSnap.Get().items },
		Expanded:      state.expanded.Get,
		OnExpandedChange: func(ids []string) {
			state.expanded.Set(ids)
			if state.filterExpanded {
				return
			}
			snap := treeSnap.GetUntracked()
			if state.collapsedByUser == nil {
				state.collapsedByUser = make(map[string]bool)
			}
			openSet := make(map[string]bool, len(ids))
			for _, id := range ids {
				openSet[id] = true
			}
			for _, gid := range snap.groupIDs {
				if openSet[gid] {
					delete(state.collapsedByUser, gid)
				} else {
					state.collapsedByUser[gid] = true
				}
			}
		},
		Selected: func() *string {
			if id := state.selected.Get(); id != "" {
				return &id
			}
			return nil
		},
		OnSelectedChange: func(id string) {
			state.selected.Set(id)
			snap := treeSnap.GetUntracked()
			if ep, ok := snap.byID[id]; ok {
				state.lastEndpointID.Set(id)
				if w.endpointsOptions.GetUntracked().AutoscrollToSource {
					w.revealEndpointSource(tree, ep)
				}
			}
		},
		OnAction: func(id string) {
			snap := treeSnap.GetUntracked()
			if ep, ok := snap.byID[id]; ok {
				state.selected.Set(id)
				state.lastEndpointID.Set(id)
				w.jumpToEndpointSource(tree, ep)
			}
		},
		Empty: core.View{
			Style: fill.Merge(center).Merge(core.Style{Padding: core.All(16)}),
			Children: []core.Node{
				core.Text{
					TestID: "endpoints.empty",
					ContentFunc: func() string {
						t := locales.For(cx)
						if state.loading.Get() {
							return t.EndpointsScanning()
						}
						return t.EndpointsEmpty()
					},
					StyleFunc: ui.Colored(role(cx, "textMuted")),
				},
			},
		},
		Row: func(rowCx *core.Scope, info base.TreeRow) core.Node {
			return w.endpointsTreeRow(viewCx, rowCx, tree, state, treeSnap, info)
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
			OnResize: func(sizes []core.Points) {
				if len(sizes) == 2 && sizes[0]+sizes[1] > 0 {
					ratio := float32(sizes[0] / (sizes[0] + sizes[1]))
					if ratio >= 0.15 && ratio <= 0.85 {
						state.splitRatio.Set(ratio)
					}
				}
			},
			Panels: []base.ResizablePanel{
				{
					MinSize: 120,
					Size: func() core.Points {
						b := paneBounds.Get()
						r := core.Points(state.splitRatio.Get())
						if axis == base.Horizontal && b.Width > 0 {
							return max(140, b.Width*r)
						}
						if axis == base.Vertical && b.Height > 0 {
							return max(120, b.Height*r)
						}
						return 220
					},
					Children: []core.Node{list},
				},
				{
					MinSize:  120,
					Children: []core.Node{w.endpointsDetailPane(cx, tree, state, activeSelection)},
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
func (w *workbench) endpointsTreeRow(viewCx, cx *core.Scope, tree *projectTree, state *projectEndpoints, treeSnap *core.Memo[endpointsTreeSnapshot], info base.TreeRow) core.Node {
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
		if e.ID != "" && state.selected.Get() == e.ID {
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
			if g, exists := snap.groups[e.ID]; exists {
				return endpointGroupIcon(g.dim, g.key)
			}
			return icons.Folder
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
			state.selected.Set(e.ID)
			if e.Folder {
				info.Toggle()
				return
			}
			state.lastEndpointID.Set(e.ID)
			if ep, ok := treeSnap.GetUntracked().byID[e.ID]; ok {
				if event.Clicks >= 2 {
					w.jumpToEndpointSource(tree, ep)
				} else if w.endpointsOptions.GetUntracked().AutoscrollToSource {
					w.revealEndpointSource(tree, ep)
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
				state.lastEndpointID.Set(ep.ID())
				// Use outer persistent viewCx so popup menu survives transient virtualized row recycling.
				showPopupMenu(viewCx, w.endpointContextMenuItems(locales.For(viewCx), tree, ep), event.PagePosition, nil)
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
						if g, exists := snap.groups[e.ID]; exists && g.label != "" {
							return g.label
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
						return fmt.Sprintf("(%d)", snap.groups[e.ID].count)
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
				MaxLines: 1,
				Style:    core.Style{FontSize: labelSize, MaxWidth: core.Pt(180), TextOverflow: core.EllipsizeTail},
				StyleFunc: func() core.Style {
					e := info.Entry()
					s := core.Style{Color: role(cx, "secondary")(), FlexShrink: core.Shrink(1)}
					if e.Folder {
						s.Color = role(cx, "textMuted")()
						s.FlexShrink = core.NoShrink
					}
					return s
				},
			},
			core.Text{
				ContentFunc: func() string {
					e, snap, ep, ok := lookup()
					if e.Folder {
						return snap.groups[e.ID].secondary
					}
					if !ok {
						return ""
					}
					opts := w.endpointsOptions.Get()
					var meta string
					if !opts.GroupByFramework {
						meta = ep.Framework
					}
					if !opts.GroupByModule && ep.Module != "" && ep.Module != meta {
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
