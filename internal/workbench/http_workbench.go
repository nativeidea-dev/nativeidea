package workbench

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	httpRunID        = "http.runRequest"
	httpRunAllID     = "http.runAll"
	httpShowID       = "http.showToolWindow"
	httpNewID        = "http.newRequest"
	httpCurlID       = "http.copyAsCurl"
	httpPublicID     = "http.addPublicEnvironment"
	httpPrivateID    = "http.addPrivateEnvironment"
	httpStopID       = "http.cancel"
	httpNewProjectID = "http.newProjectRequest"
	servicesPaneID   = "services"
)

type httpExchange struct {
	workspace.HTTPExchange
	formatted string
}

type requestRun struct {
	cancel context.CancelFunc
}

type httpWorkbench struct {
	entries      *core.Signal[[]workspace.HTTPHistoryEntry]
	selected     *core.Signal[string]
	active       *core.Signal[*httpExchange]
	running      *core.Signal[*requestRun]
	message      *core.Signal[string]
	used         *core.Signal[bool]
	clearing     *core.Signal[bool]
	historyError *core.Signal[string]

	reload       *core.Signal[uint64]
	ref          base.TreeRef
	store        workspace.HTTPHistory
	listRevision uint64
}

func newHTTPWorkbench(cx *core.Scope, projectPath string) *httpWorkbench {
	return &httpWorkbench{
		entries: core.NewSignalFunc(cx, []workspace.HTTPHistoryEntry(nil), slices.Equal), selected: core.NewSignal(cx, ""),
		active: core.NewSignal(cx, (*httpExchange)(nil)), running: core.NewSignal(cx, (*requestRun)(nil)),
		message: core.NewSignal(cx, ""), used: core.NewSignal(cx, false), clearing: core.NewSignal(cx, false),
		historyError: core.NewSignal(cx, ""), reload: core.NewSignal(cx, uint64(0)),
		store: workspace.NewHTTPHistory(cx.DataDir(), projectPath),
	}
}

func isHTTPRequestFile(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	return ext == ".http" || ext == ".rest"
}

func (w *workbench) httpActions(projectRequired, editorRequired func(locales.Messages) string) actionCatalog {
	file := func(tr locales.Messages) string {
		if why := editorRequired(tr); why != "" {
			return why
		}
		if !isHTTPRequestFile(w.active.Get().path.Get()) {
			return tr.RequiresHTTPFile()
		}
		return ""
	}
	return actionCatalog{
		{id: httpRunID, label: locales.Messages.RunHTTPRequest, menu: locales.Messages.ToolsMenu, shortcut: "mod+enter",
			keyWhen: core.KeyAlways, editorOnly: true, reason: file, run: func() { w.runHTTPRequests(w.active.Get(), false, -1) }},
		{id: httpRunAllID, label: locales.Messages.RunAllHTTPRequests, menu: locales.Messages.ToolsMenu,
			reason: file, run: func() { w.runHTTPRequests(w.active.Get(), true, -1) }},
		{id: httpShowID, label: locales.Messages.HttpClient, menu: locales.Messages.ToolsMenu,
			reason: projectRequired, run: w.toggleHTTPClient},
		{id: httpNewID, label: locales.Messages.NewHTTPRequest, menu: locales.Messages.ToolsMenu,
			reason: projectRequired, run: func() { w.createScratch("requests", "http", httpRequestTemplate(locales.For(w.cx)), nil) }},
		{id: httpNewProjectID, label: locales.Messages.NewHTTPRequest, menu: locales.Messages.FileMenu,
			reason: projectRequired, run: func() { w.showProjectEntry(httpNewProjectID) }},
		{id: httpCurlID, label: locales.Messages.CopyAsCurl, menu: locales.Messages.ToolsMenu,
			reason: file, run: w.copyHTTPRequest},
		{id: httpPublicID, label: locales.Messages.HttpPublicEnvironment, menu: locales.Messages.ToolsMenu, reason: file,
			run: func() { w.openHTTPEnvironment(workspace.HTTPPublicEnvironment) }},
		{id: httpPrivateID, label: locales.Messages.HttpPrivateEnvironment, menu: locales.Messages.ToolsMenu, reason: file,
			run: func() { w.openHTTPEnvironment(workspace.HTTPPrivateEnvironment) }},
		{id: httpStopID, label: locales.Messages.StopHTTPRequest, menu: locales.Messages.ToolsMenu, reason: func(tr locales.Messages) string {
			if why := projectRequired(tr); why != "" {
				return why
			}
			if w.project.Get().http.running.Get() == nil {
				return tr.NoHTTPRequestRunning()
			}
			return ""
		}, run: func() { w.project.Get().http.running.Get().cancel() }},
	}
}

func (w *workbench) toggleHTTPClient() {
	tree := w.project.Get()
	if tree == nil {
		return
	}
	if tree.services != nil && tree.docks.visible(servicesPaneID) && w.pane.Get() == servicesPaneID &&
		(tree.services.selectedNode.Get() == servicesGroupHTTP || strings.HasPrefix(tree.services.selectedNode.Get(), servicesHTTPPrefix)) {
		w.hideDock(tree, servicesPaneID)
		return
	}
	tree.http.used.Set(true)
	if tree.services != nil {
		tree.services.showGroup(servicesGroupHTTP)
		tree.services.selectNode(servicesGroupHTTP)
	}
	tree.docks.show(servicesPaneID)
	w.refreshHTTPHistory(tree)
	w.cx.Post(tree.http.ref.Focus)
}

func (w *workbench) createHTTPRequestFile(tree *projectTree, work func() (string, error)) {
	go func() {
		path, err := work()
		w.cx.Post(func() {
			if tree.ctx != nil && tree.ctx.Err() != nil {
				return
			}
			if err != nil {
				w.showWorkbenchError("", locales.HttpFailed(w.cx, w.reason(err)))
				return
			}
			tree.read(filepath.Dir(path))
			tree.todo.invalidate()
			tree.http.reload.Update(func(n uint64) uint64 { return n + 1 })
			w.openFile(tree.root, path, false)
		})
	}()
}

func httpRequestTemplate(tr locales.Messages) string {
	return "### " + tr.HttpExampleRequest() + "\n# " + tr.HttpTemplateEnvironmentFiles() + "\n# " + tr.HttpTemplateVariableUsage("{{host}}") +
		"\nGET https://example.com/\nAccept: application/json\n\n###\n"
}

func (w *workbench) openHTTPEnvironment(filename string) {
	tree, name := w.project.Get(), w.active.Get().path.Get()
	if filepath.IsAbs(name) {
		name = filepath.Base(name)
	}
	w.createHTTPRequestFile(tree, func() (string, error) {
		path, err := tree.root.HTTPEnvironmentPath(name, filename)
		if !errors.Is(err, fs.ErrNotExist) {
			return path, err
		}
		mode := fs.FileMode(0644)
		if filename == workspace.HTTPPrivateEnvironment {
			mode = 0600
		}
		path, err = tree.root.CreateTextFile(filepath.Dir(path), filename, "{\n  \"dev\": {\n    \"host\": \"http://localhost:8080\"\n  }\n}\n", mode)
		if errors.Is(err, fs.ErrExist) {
			return tree.root.HTTPEnvironmentPath(name, filename)
		}
		return path, err
	})
}

func httpBlockAt(file workspace.HTTPFile, line int) (workspace.HTTPRequestBlock, bool) {
	if len(file.Requests) == 0 {
		return workspace.HTTPRequestBlock{}, false
	}
	nearest := file.Requests[0]
	for _, block := range file.Requests {
		if line >= block.Start && line <= block.End {
			return block, true
		}
		if block.Line > line {
			break
		}
		nearest = block
	}
	return nearest, true
}

func (w *workbench) runHTTPRequests(b *buffer, all bool, line int) {
	tree := w.project.Get()
	if tree == nil || tree.tools == nil || b.composing.Get() || !isHTTPRequestFile(b.path.Get()) {
		return
	}
	if line < 0 {
		line = b.caret.Get().Line
	}
	path, text, overlays := b.path.Get(), b.text, w.draftOverlays()
	folder, relative := b.disk.Folder(), b.disk.Path
	send := w.httpRequestSender()
	env := w.httpEnvironments.Get()[absoluteDocumentPath(tree, path)]
	history := tree.http
	if before := history.running.Get(); before != nil {
		before.cancel()
	}
	ctx, done := context.WithCancel(tree.tools)
	run := &requestRun{cancel: done}
	tree.http.used.Set(true)
	if tree.services != nil {
		tree.services.showGroup(servicesGroupHTTP)
		tree.services.selectNode(servicesGroupHTTP)
	}
	tree.docks.show(servicesPaneID)
	history.message.Set(locales.HttpSending(w.cx))
	history.running.Set(run)
	go func() {
		defer done()
		settings, err := tree.root.ReadHTTPEnvironments(relative, overlays)
		if !slices.Contains(settings.Names(), env) {
			env = ""
		}
		file := workspace.ParseHTTPFile(text)
		blocks := file.Requests
		if !all {
			if block, found := httpBlockAt(file, line); found {
				blocks = []workspace.HTTPRequestBlock{block}
			} else {
				blocks = nil
			}
		}
		for _, block := range blocks {
			if err != nil || ctx.Err() != nil {
				break
			}
			request, prepareErr := folder.ResolveHTTPRequest(ctx, relative, block, file.Variables, settings, env)
			if prepareErr != nil {
				err = prepareErr
				break
			}
			response, sendErr := send(ctx, request)
			if ctx.Err() != nil {
				break
			}
			label := block.Name
			if label == "" {
				label = block.Method + " " + block.Target
			}
			exchange := workspace.NewHTTPExchange(path, label, block.Line, request, response, sendErr)
			storeErr := history.store.Append(exchange)
			entry := &httpExchange{HTTPExchange: exchange, formatted: response.FormattedBody()}
			w.cx.Post(func() {
				if w.project.Get() == tree && history.running.Get() == run {
					history.add(entry)
					if storeErr != nil {
						w.showHTTPHistoryError(history, storeErr)
					} else {
						w.refreshHTTPHistory(tree)
					}
				}
			})
		}
		stopped := ctx.Err() != nil
		w.cx.Post(func() {
			if w.project.Get() != tree || history.running.Get() != run {
				return
			}
			tr := locales.For(w.cx)
			history.running.Set(nil)
			switch {
			case stopped:
				history.message.Set(tr.HttpStopped())
			case err != nil:
				history.message.Set(tr.HttpFailed(w.reason(err)))
			case len(blocks) == 0:
				history.message.Set(tr.NoHTTPRequestAtCaret())
			default:
				history.message.Set("")
			}
		})
	}()
}

func (h *httpWorkbench) add(exchange *httpExchange) {
	h.entries.Update(func(entries []workspace.HTTPHistoryEntry) []workspace.HTTPHistoryEntry {
		next := []workspace.HTTPHistoryEntry{exchange.Entry}
		for _, entry := range entries {
			if entry.ID != exchange.Entry.ID {
				next = append(next, entry)
			}
			if len(next) == workspace.HTTPHistoryLimit {
				break
			}
		}
		return next
	})
	h.selected.Set(exchange.Entry.ID)
	h.active.Set(exchange)
}

func (w *workbench) showHTTPHistoryError(h *httpWorkbench, err error) {
	h.historyError.Set(locales.HttpHistoryFailed(w.cx, w.reason(err)))
}

func (w *workbench) refreshHTTPHistory(tree *projectTree) {
	h := tree.http
	if h.clearing.Get() {
		return
	}
	h.listRevision++
	revision := h.listRevision
	go func() {
		entries, err := h.store.List()
		w.cx.Post(func() {
			if (tree.ctx != nil && tree.ctx.Err() != nil) || revision != h.listRevision {
				return
			}
			if err != nil {
				w.showHTTPHistoryError(h, err)
				return
			}
			h.historyError.Set("")
			h.entries.Set(entries)
			if len(entries) == 0 {
				h.selected.Set("")
				h.active.Set(nil)
			} else {
				if !slices.ContainsFunc(entries, func(entry workspace.HTTPHistoryEntry) bool { return entry.ID == h.selected.Get() }) {
					w.selectHTTPExchange(tree, entries[0].ID)
				}
				if tree.services != nil {
					w.selectDefaultServiceIfEmpty(tree)
				}
			}
		})
	}()
}

func (w *workbench) selectHTTPExchange(tree *projectTree, id string) {
	h := tree.http
	if h.selected.Get() == id {
		return
	}
	h.selected.Set(id)
	h.active.Set(nil)
	go func() {
		exchange, err := h.store.Load(id)
		var entry *httpExchange
		if err == nil {
			entry = &httpExchange{HTTPExchange: exchange, formatted: exchange.Response.FormattedBody()}
		}
		w.cx.Post(func() {
			if (tree.ctx != nil && tree.ctx.Err() != nil) || h.selected.Get() != id {
				return
			}
			if err != nil {
				w.showHTTPHistoryError(h, err)
				h.selected.Set("")
				return
			}
			h.historyError.Set("")
			h.active.Set(entry)
		})
	}()
}

func (w *workbench) clearHTTPHistory(tree *projectTree) {
	h := tree.http
	h.listRevision++
	h.clearing.Set(true)
	go func() {
		err := h.store.Clear()
		w.cx.Post(func() {
			if tree.ctx != nil && tree.ctx.Err() != nil {
				return
			}
			h.clearing.Set(false)
			if err != nil {
				w.showHTTPHistoryError(h, err)
				return
			}
			h.selected.Set("")
			h.active.Set(nil)
			h.entries.Set(nil)
			w.refreshHTTPHistory(tree)
		})
	}()
}

func (w *workbench) copyHTTPRequest() {
	tree, tab := w.project.Get(), w.active.Get()
	path, text, line, version := tab.path.Get(), tab.text, tab.caret.Get().Line, tab.version.Get()
	overlay := w.draftOverlays()
	folder, relative := tab.disk.Folder(), tab.disk.Path
	env := w.httpEnvironments.Get()[absoluteDocumentPath(tree, path)]
	go func() {
		settings, err := tree.root.ReadHTTPEnvironments(relative, overlay)
		if !slices.Contains(settings.Names(), env) {
			env = ""
		}
		file := workspace.ParseHTTPFile(text)
		block, found := httpBlockAt(file, line)
		var req workspace.HTTPRequest
		if err == nil && found {
			req, err = folder.ResolveHTTPRequest(tree.ctx, relative, block, file.Variables, settings, env)
		}
		w.cx.Post(func() {
			if w.project.Get() != tree || w.active.Get() != tab || tab.version.Get() != version {
				return
			}
			tr := locales.For(w.cx)
			switch {
			case err != nil:
				w.showWorkbenchError("", tr.HttpFailed(w.reason(err)))
			case !found:
				w.showStatusMessage(tr.NoHTTPRequestAtCaret())
			default:
				w.cx.SetClipboard(req.Curl())
			}
		})
	}()
}

func (w *workbench) watchHTTPBlocks(cx *core.Scope, b *buffer) {
	cx.Effect(func() {
		if !isHTTPRequestFile(b.path.Get()) {
			b.httpBlocks.Set(nil)
			return
		}
		b.version.Get()
		ctx, text := cx.Context(), b.text
		go func() {
			blocks := workspace.ParseHTTPFile(text).Requests
			cx.Post(func() {
				if ctx.Err() == nil {
					b.httpBlocks.Set(blocks)
				}
			})
		}()
	})
}

func (w *workbench) httpToolbar(cx *core.Scope, tree *projectTree, tab *buffer) core.Node {
	tr, h := locales.For(cx), tree.http
	options := core.NewSignalFunc(cx, []string(nil), slices.Equal)
	key := func() string { return absoluteDocumentPath(tree, tab.path.Get()) }
	cx.Effect(func() {
		h.reload.Get()
		path := tab.path.Get()
		if filepath.IsAbs(path) {
			path = filepath.Base(path)
		}
		overlays := core.Untracked(cx, func() map[string]string { return w.draftOverlaysFor(tree) })
		ctx := cx.Context()
		go func() {
			data, err := tree.root.ReadHTTPEnvironments(path, overlays)
			cx.Post(func() {
				if ctx.Err() == nil {
					if err != nil && w.project.GetUntracked() == tree {
						w.showWorkbenchError("", tr.HttpFailed(w.reason(err)))
					}
					options.Set(data.Names())
				}
			})
		}()
	})
	play := iconButton(cx, "http.run", tr.RunHTTPRequest, icons.Run, 24, func() { w.runActionIn(httpRunID, "editor") })
	stop := iconButton(cx, "http.stop", tr.StopHTTPRequest, icons.Stop, 24, func() { w.runAction(httpStopID) })
	stop.Disabled = func() bool { return h.running.Get() == nil }
	return core.View{TestID: "http-toolbar", Role: core.RoleToolbar, Label: tr.HttpClient(),
		Style: row.Merge(core.Style{Gap: 5, Padding: core.Symmetric(2, 6)}), Children: []core.Node{
			play,
			iconButton(cx, "http.runAll", tr.RunAllHTTPRequests, icons.RunAll, 24, func() { w.runAction(httpRunAllID) }),
			stop,
			core.Text{Content: tr.HttpRunWith(), StyleFunc: func() core.Style { return w.textStyle(labelSize) }},
			ui.Select[string]{TestID: "http.environment", Label: tr.HttpEnvironment(), Style: core.Style{Width: core.Pt(130)},
				Value: func() string {
					if selected := w.httpEnvironments.Get()[key()]; slices.Contains(options.Get(), selected) {
						return selected
					}
					return ""
				},
				OnChange: func(name string) {
					w.storeSetting(w.httpEnvironments.Update(func(previous map[string]string) map[string]string {
						next := maps.Clone(previous)
						next[key()] = name
						return next
					}))
				},
				OptionsFunc: func() []ui.Option[string] {
					values := []ui.Option[string]{{Label: tr.HttpNoEnvironment()}}
					for _, name := range options.Get() {
						values = append(values, ui.Option[string]{Value: name, Label: name})
					}
					return values
				}},
			iconButton(cx, "http.reload", tr.HttpReloadEnvironments, icons.Refresh, 24, func() { h.reload.Update(func(n uint64) uint64 { return n + 1 }) }),
			popupButton(iconButton(cx, "http.add-environment", tr.HttpAddEnvironment, icons.Plus, 24, nil), func() []desktop.MenuItem {
				return []desktop.MenuItem{w.menuAction(tr, httpPublicID), w.menuAction(tr, httpPrivateID)}
			}),
			iconButton(cx, "http.curl", tr.CopyAsCurl, icons.Copy, 24, func() { w.runAction(httpCurlID) }),
		}}
}

func absoluteDocumentPath(tree *projectTree, path string) string {
	if tree == nil || filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(tree.root.Path, path)
}

func (w *workbench) httpHistoryView(cx *core.Scope, tree *projectTree) core.Node {
	return w.httpHistoryViewWithHeader(cx, tree, true)
}

func (w *workbench) httpHistoryViewWithHeader(cx *core.Scope, tree *projectTree, showHeader bool) core.Node {
	tr := locales.For(cx)
	history := tree.http
	var children []core.Node
	if showHeader {
		stop := iconButton(cx, "request.stop", tr.StopHTTPRequest, icons.Stop, 24, func() {
			if run := history.running.Get(); run != nil {
				run.cancel()
			}
		})
		stop.Disabled = func() bool { return history.running.Get() == nil }
		clear := iconButton(cx, "request.clear", tr.ClearCommandHistory, icons.Delete, 24, func() { w.clearHTTPHistory(tree) })
		clear.Disabled = func() bool { return history.clearing.Get() }
		children = append(children, core.View{Style: row.Merge(core.Style{Gap: 4, Padding: core.Symmetric(1, 8)}), Children: []core.Node{
			core.Text{TestID: "request-status", ContentFunc: history.message.Get, LiveRegion: core.LiveRegionPolite, Style: fill},
			stop,
			iconButton(cx, "request.reload", tr.ReloadHTTPHistory, icons.Refresh, 24, func() { w.refreshHTTPHistory(tree) }),
			clear,
		}})
	}
	children = append(children,
		notice(cx, "http-history-error", history.historyError),
		base.ResizablePanelGroup{Axis: base.Horizontal, Style: fill, HandleLabel: tr.ResizeHTTPResponse(), HandleStyleOf: splitHandleStyle, Panels: []base.ResizablePanel{
			{Size: func() core.Points { return 210 }, MinSize: 120, Children: []core.Node{
				base.Tree{TestID: "request-history", Ref: &history.ref, Label: tr.HttpResponseHistory(), Style: fill, EstimatedSize: w.metrics().row,
					Items: func() []base.TreeItem {
						entries := history.entries.Get()
						result := make([]base.TreeItem, 0, len(entries))
						for _, item := range entries {
							result = append(result, base.TreeItem{ID: item.ID, Label: httpDisplayTarget(item.Method, item.Label)})
						}
						return result
					},
					Selected: func() *string {
						if id := history.selected.Get(); id != "" {
							return &id
						}
						return nil
					},
					OnSelectedChange: func(id string) { w.selectHTTPExchange(tree, id) },
					ListStyle:        core.Style{Padding: core.Symmetric(4, 6)},
					ItemStyleFunc: func() core.Style {
						p := cx.Palette()
						return core.Style{Height: core.Pt(max(w.metrics().row, 26)), Padding: core.Symmetric(0, 6), CornerRadius: 6,
							AriaSelected: &core.Style{Background: p.Selection}, Hover: &core.Style{Background: p.Colors["treeHover"]}}
					},
					RenderItem: func(e base.TreeEntry) core.Node {
						for _, entry := range history.entries.GetUntracked() {
							if entry.ID == e.ID {
								return w.httpHistoryRow(cx, entry)
							}
						}
						return core.Text{Content: e.Label}
					}},
			}},
			{Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
				if exchange := history.active.Get(); exchange != nil {
					return w.httpExchangeViewWithOptions(cx, tree, exchange, httpExchangeViewOptions{hideSourceBtn: false, pillTabs: !showHeader})
				}
				return core.View{
					Style: fill.Merge(center).Merge(core.Style{Padding: core.All(16)}),
					Children: []core.Node{
						core.Text{ContentFunc: func() string {
							if history.selected.Get() != "" {
								return tr.LoadingHTTPResponse()
							}
							return tr.NoHTTPResponses()
						}, Style: core.Style{Color: core.ColorTextMuted}},
					},
				}
			})}},
		}},
	)
	return core.View{Style: fill, Children: children}
}

func (w *workbench) httpHistoryRow(cx *core.Scope, entry workspace.HTTPHistoryEntry) core.Node {
	status := strconv.Itoa(entry.Code)
	if entry.Code == 0 {
		status = locales.For(cx).HttpHistoryErrorStatus()
	}
	method := strings.ToUpper(strings.TrimSpace(entry.Method))
	target := httpDisplayTarget(method, entry.Label)
	c := role(cx, httpStatusRole(entry.Code))()
	badge := core.View{
		Style: core.Style{
			Padding:      core.Symmetric(1, 5),
			CornerRadius: 4,
			BorderWidth:  1,
			FlexShrink:   core.NoShrink,
			Background:   ui.Mix(cx.Palette().Surface, c, 0.14),
			BorderColor:  ui.Mix(cx.Palette().Surface, c, 0.34),
		},
		Children: []core.Node{
			core.Text{Content: status, Style: core.Style{FontFamily: codeFont, FontSize: labelSize - 1, FontWeight: ui.Semibold, Color: c}},
		},
	}
	children := []core.Node{badge}
	if method != "" {
		children = append(children, core.Text{
			Content: method,
			Style:   core.Style{FontFamily: codeFont, FontSize: labelSize - 1, FontWeight: ui.Semibold, Color: core.ThemeColor(httpMethodColorRole(method)), FlexShrink: core.NoShrink},
		})
	}
	children = append(children,
		core.Text{Content: target, MaxLines: 1, Style: core.Style{FlexGrow: 1, MinWidth: core.Pt(0), TextOverflow: core.EllipsizeTail}, StyleFunc: func() core.Style { return w.textStyle(bodySize) }},
		core.Text{Content: entry.Time.Local().Format("15:04:05"), Style: core.Style{FontFamily: codeFont, FontSize: labelSize - 1, Color: core.ColorTextMuted, FlexShrink: core.NoShrink}},
	)
	return core.View{Style: row.Merge(fill).Merge(core.Style{Gap: 5}), Children: children}
}
