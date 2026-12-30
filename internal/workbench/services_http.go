package workbench

import (
	"context"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

// withHTTPExchange resolves exchangeID either immediately from the active in-memory cache
// or asynchronously from disk via tree.http.store.Load without depending on h.active being preloaded.
func (w *workbench) withHTTPExchange(tree *projectTree, exchangeID string, fn func(*httpExchange)) {
	if tree == nil || tree.http == nil || exchangeID == "" || fn == nil {
		return
	}
	history := tree.http
	if ex := history.active.GetUntracked(); ex != nil && ex.Entry.ID == exchangeID {
		fn(ex)
		return
	}
	go func() {
		raw, err := history.store.Load(exchangeID)
		var loaded *httpExchange
		if err == nil {
			loaded = &httpExchange{HTTPExchange: raw, formatted: raw.Response.FormattedBody()}
		}
		w.cx.Post(func() {
			if tree.ctx != nil && tree.ctx.Err() != nil {
				return
			}
			if err != nil {
				w.showHTTPHistoryError(history, err)
				return
			}
			fn(loaded)
		})
	}()
}

// openHTTPExchangeSource jumps directly to the recorded .http file and request line for exchangeID.
func (w *workbench) openHTTPExchangeSource(tree *projectTree, exchangeID string) {
	if tree == nil || tree.http == nil || exchangeID == "" {
		return
	}
	for _, entry := range tree.http.entries.GetUntracked() {
		if entry.ID == exchangeID && entry.Path != "" {
			at := editor.Position{Line: entry.Line}
			w.openEditor(tree.root, entry.Path, editorOpening{position: &at})
			return
		}
	}
	w.withHTTPExchange(tree, exchangeID, func(ex *httpExchange) {
		if ex != nil && ex.Entry.Path != "" {
			at := editor.Position{Line: ex.Entry.Line}
			w.openEditor(tree.root, ex.Entry.Path, editorOpening{position: &at})
		}
	})
}

// rerunHTTPExchange re-executes a recorded HTTP exchange off the engine goroutine,
// enforcing Restricted Mode trust gating before sending any network traffic.
func (w *workbench) rerunHTTPExchange(tree *projectTree, exchange *httpExchange) {
	if tree == nil || tree.http == nil || exchange == nil {
		return
	}
	if err := w.checkServiceTrust(tree, tree.trusted.GetUntracked()); err != nil {
		tree.http.historyError.Set(err.Error())
		return
	}
	history := tree.http
	if before := history.running.Get(); before != nil {
		before.cancel()
	}
	ctx, done := context.WithCancel(tree.tools)
	run := &requestRun{cancel: done}
	history.historyError.Set("")
	history.message.Set(locales.HttpSending(w.cx))
	history.running.Set(run)
	req := exchange.Request
	entryMeta := exchange.Entry
	send := w.httpRequestSender()

	go func() {
		defer done()
		response, sendErr := send(ctx, req)
		if ctx.Err() != nil {
			w.cx.Post(func() {
				if (tree.ctx == nil || tree.ctx.Err() == nil) && history.running.Get() == run {
					history.running.Set(nil)
					history.message.Set(locales.For(w.cx).HttpStopped())
				}
			})
			return
		}
		nextExchange := workspace.NewHTTPExchange(entryMeta.Path, entryMeta.Label, entryMeta.Line, req, response, sendErr)
		storeErr := history.store.Append(nextExchange)
		wrapped := &httpExchange{HTTPExchange: nextExchange, formatted: response.FormattedBody()}
		w.cx.Post(func() {
			if (tree.ctx != nil && tree.ctx.Err() != nil) || history.running.Get() != run {
				return
			}
			history.running.Set(nil)
			history.message.Set("")
			history.add(wrapped)
			if tree.services != nil {
				tree.services.selectNode(servicesHTTPPrefix + nextExchange.Entry.ID)
			}
			if storeErr != nil {
				w.showHTTPHistoryError(history, storeErr)
			} else {
				w.refreshHTTPHistory(tree)
			}
		})
	}()
}

// servicesHTTPHistoryDashboard renders the HTTP Requests group dashboard in the Services detail pane,
// preserving id:request-history and id:http-result inside a single IDEA-aligned toolbar layout.
func (w *workbench) servicesHTTPHistoryDashboard(cx *core.Scope, tree *projectTree) core.Node {
	tr := locales.For(cx)
	if tree == nil || tree.http == nil {
		return core.View{Style: fill}
	}
	history := tree.http
	isRunning := func() bool { return history.running.Get() != nil }

	newBtn := iconButton(cx, "services.http.dashboard.new", tr.ServicesAddHTTPRequest, icons.Plus, 24, func() {
		w.runAction(httpNewID)
	})

	stopBtn := base.Button{
		TestID:    "request.stop",
		LabelFunc: tr.StopHTTPRequest,
		Disabled:  func() bool { return !isRunning() },
		OnPress: func(core.PressEvent) {
			if run := history.running.Get(); run != nil {
				run.cancel()
			}
		},
		Style:     center.Merge(core.Style{Width: core.Pt(24), Height: core.Pt(24), CornerRadius: 4, FlexShrink: core.NoShrink}),
		StyleFunc: func() core.Style { return hoverStyle(cx) },
		Children:  []core.Node{serviceStopGlyph(cx, isRunning, 16)},
	}

	reloadBtn := iconButton(cx, "request.reload", tr.ReloadHTTPHistory, icons.Refresh, 24, func() {
		w.refreshHTTPHistory(tree)
	})

	clearBtn := iconButton(cx, "request.clear", tr.ClearCommandHistory, icons.Delete, 24, func() {
		w.clearHTTPHistory(tree)
	})
	clearBtn.Disabled = func() bool { return history.clearing.Get() }
	clearBtn.StyleFunc = func() core.Style {
		st := hoverStyle(cx)
		if history.clearing.Get() {
			st.Opacity = core.Alpha(.42)
		}
		return st
	}

	sep := core.View{
		Style:     core.Style{Width: core.Pt(1), Height: core.Pt(16), Margin: core.Symmetric(0, 4), FlexShrink: core.NoShrink},
		StyleFunc: func() core.Style { return core.Style{Background: role(cx, "border")().Faded(0.75)} },
	}

	header := core.View{
		TestID: "services.http.dashboard.header",
		Role:   core.RoleToolbar,
		Style:  row.Merge(core.Style{Height: core.Pt(32), Gap: 3, Padding: core.Symmetric(0, 8), Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink}),
		StyleFunc: func() core.Style {
			return core.Style{BorderColor: role(cx, "line")()}
		},
		Children: []core.Node{
			newBtn,
			stopBtn,
			sep,
			reloadBtn,
			clearBtn,
			core.Text{
				TestID:      "request-status",
				ContentFunc: history.message.Get,
				LiveRegion:  core.LiveRegionPolite,
				MaxLines:    1,
				Style:       core.Style{FontSize: labelSize, Color: core.ColorTextMuted, Margin: core.Edges{Left: 6}},
			},
			core.View{Style: fill},
			core.Text{
				TestID: "services.http.dashboard.summary",
				ContentFunc: func() string {
					entries := history.entries.Get()
					errCount := 0
					for _, e := range entries {
						if e.Code == 0 || e.Code >= 400 {
							errCount++
						}
					}
					return tr.ServicesHTTPHistorySummary(strconv.Itoa(len(entries)), strconv.Itoa(errCount))
				},
				Style: core.Style{FontSize: labelSize, Color: core.ColorTextMuted},
			},
		},
	}

	return core.View{
		TestID: "services.http.dashboard.panel",
		Style:  fill,
		Children: []core.Node{
			header,
			w.httpHistoryViewWithHeader(cx, tree, false),
		},
	}
}

// servicesHTTPExchangeDetailView renders a single HTTP Request node selected in the Services tree:
// IDEA-aligned top toolbar (Rerun [trusted], Stop, Open Source .http, Copy as cURL [trusted], Clear History)
// with deduplicated single-method request summary directly above httpExchangeView.
func (w *workbench) servicesHTTPExchangeDetailView(cx *core.Scope, tree *projectTree, exchangeID string) core.Node {
	tr := locales.For(cx)
	if tree == nil || tree.http == nil {
		return core.View{Style: fill}
	}
	history := tree.http

	cx.Effect(func() {
		if exchangeID != "" && history.selected.GetUntracked() != exchangeID {
			w.selectHTTPExchange(tree, exchangeID)
		}
	})

	currentExchange := func() *httpExchange {
		ex := history.active.Get()
		if ex != nil && (exchangeID == "" || ex.Entry.ID == exchangeID) {
			return ex
		}
		return nil
	}
	isRunning := func() bool { return history.running.Get() != nil }

	rerunBtn := iconButton(cx, "services.http.rerun", tr.ServicesHTTPRerun, icons.ServiceRerun, 24, func() {
		if ex := currentExchange(); ex != nil {
			w.rerunHTTPExchange(tree, ex)
		}
	})
	rerunBtn.Disabled = func() bool { return currentExchange() == nil }
	rerunBtn.StyleFunc = func() core.Style {
		st := hoverStyle(cx)
		if currentExchange() == nil {
			st.Opacity = core.Alpha(.42)
		}
		return st
	}

	stopBtn := base.Button{
		TestID:    "services.http.stop",
		LabelFunc: tr.StopHTTPRequest,
		Disabled:  func() bool { return !isRunning() },
		OnPress: func(core.PressEvent) {
			if run := history.running.Get(); run != nil {
				run.cancel()
			}
		},
		Style:     center.Merge(core.Style{Width: core.Pt(24), Height: core.Pt(24), CornerRadius: 4, FlexShrink: core.NoShrink}),
		StyleFunc: func() core.Style { return hoverStyle(cx) },
		Children:  []core.Node{serviceStopGlyph(cx, isRunning, 16)},
	}

	openSourceBtn := iconButton(cx, "services.http.open-source", tr.ServicesHTTPOpenSource, icons.FileCode, 24, func() {
		if ex := currentExchange(); ex != nil && ex.Entry.Path != "" {
			at := editor.Position{Line: ex.Entry.Line}
			w.openEditor(tree.root, ex.Entry.Path, editorOpening{position: &at})
		}
	})
	openSourceDisabled := func() bool {
		ex := currentExchange()
		return ex == nil || ex.Entry.Path == ""
	}
	openSourceBtn.Disabled = openSourceDisabled
	openSourceBtn.StyleFunc = func() core.Style {
		st := hoverStyle(cx)
		if openSourceDisabled() {
			st.Opacity = core.Alpha(.42)
		}
		return st
	}

	copyCurlBtn := iconButton(cx, "services.http.copy-curl", tr.ServicesHTTPCopyCurl, icons.Copy, 24, func() {
		if err := w.checkServiceTrust(tree, tree.trusted.GetUntracked()); err != nil {
			history.historyError.Set(err.Error())
			return
		}
		if ex := currentExchange(); ex != nil {
			w.cx.SetClipboard(ex.Request.Curl())
		}
	})
	copyCurlBtn.Disabled = func() bool { return currentExchange() == nil }
	copyCurlBtn.StyleFunc = func() core.Style {
		st := hoverStyle(cx)
		if currentExchange() == nil {
			st.Opacity = core.Alpha(.42)
		}
		return st
	}

	clearBtn := iconButton(cx, "services.http.clear", tr.ServicesHTTPClearHistory, icons.Delete, 24, func() {
		w.clearHTTPHistory(tree)
		if tree.services != nil {
			tree.services.selectNode(servicesGroupHTTP)
		}
	})
	clearBtn.Disabled = func() bool { return history.clearing.Get() }
	clearBtn.StyleFunc = func() core.Style {
		st := hoverStyle(cx)
		if history.clearing.Get() {
			st.Opacity = core.Alpha(.42)
		}
		return st
	}

	sep := func() core.Node {
		return core.View{
			Style:     core.Style{Width: core.Pt(1), Height: core.Pt(16), Margin: core.Symmetric(0, 4), FlexShrink: core.NoShrink},
			StyleFunc: func() core.Style { return core.Style{Background: role(cx, "border")().Faded(0.75)} },
		}
	}

	requestSummary := core.Dynamic(func(cx *core.Scope) core.Node {
		ex := currentExchange()
		if ex == nil {
			return nil
		}
		method := strings.ToUpper(strings.TrimSpace(ex.Entry.Method))
		if method == "" {
			method = strings.ToUpper(strings.TrimSpace(ex.Request.Method))
		}
		target := httpDisplayTarget(method, firstNonEmpty(ex.Entry.Label, ex.Request.URL))
		var parts []core.Node
		if method != "" {
			parts = append(parts, core.Text{
				TestID:  "services.http.detail.method",
				Content: method,
				Style:   core.Style{FontFamily: codeFont, FontSize: labelSize, FontWeight: ui.Semibold, Color: core.ThemeColor(httpMethodColorRole(method)), FlexShrink: core.NoShrink},
			})
		}
		if target != "" {
			parts = append(parts, core.Text{
				TestID:   "services.http.detail.target",
				Content:  target,
				MaxLines: 1,
				Style:    core.Style{FontFamily: codeFont, FontSize: labelSize, Color: core.ColorText, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), TextOverflow: core.EllipsizeTail},
			})
		}
		return core.View{
			Style:    row.Merge(core.Style{Gap: 6, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}),
			Children: parts,
		}
	})

	toolbar := core.View{
		TestID: "services.http.toolbar",
		Role:   core.RoleToolbar,
		Style:  row.Merge(core.Style{Height: core.Pt(32), Gap: 3, Padding: core.Symmetric(0, 8), Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink}),
		StyleFunc: func() core.Style {
			return core.Style{BorderColor: role(cx, "line")()}
		},
		Children: []core.Node{
			rerunBtn,
			stopBtn,
			sep(),
			openSourceBtn,
			copyCurlBtn,
			clearBtn,
			sep(),
			requestSummary,
			core.View{Style: fill},
			core.Text{
				TestID:      "services.http.status",
				ContentFunc: history.message.Get,
				MaxLines:    1,
				Style:       core.Style{FontSize: labelSize, Color: core.ColorTextMuted, FlexShrink: core.NoShrink},
			},
		},
	}

	body := core.Dynamic(func(cx *core.Scope) core.Node {
		if ex := currentExchange(); ex != nil {
			return w.httpExchangeViewWithOptions(cx, tree, ex, httpExchangeViewOptions{hideSourceBtn: true, pillTabs: true})
		}
		return core.View{
			Style: fill.Merge(center),
			Children: []core.Node{
				core.Text{
					ContentFunc: func() string {
						if history.selected.Get() != "" {
							return tr.LoadingHTTPResponse()
						}
						return tr.NoHTTPResponses()
					},
					Style: core.Style{Color: core.ColorTextMuted},
				},
			},
		}
	})

	return core.View{
		TestID: "services.http.detail.panel",
		Style:  fill,
		Children: []core.Node{
			toolbar,
			notice(cx, "services.http.error", history.historyError),
			w.actuatorTrustBar(cx, tree, tr, "services.http.trust", nil),
			body,
		},
	}
}
