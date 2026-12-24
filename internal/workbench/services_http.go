package workbench

import (
	"context"
	"strconv"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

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
// preserving id:request-history and id:http-result while surfacing summary counts and quick actions.
func (w *workbench) servicesHTTPHistoryDashboard(cx *core.Scope, tree *projectTree) core.Node {
	tr := locales.For(cx)
	if tree == nil || tree.http == nil {
		return core.View{Style: fill}
	}
	history := tree.http

	header := core.View{
		TestID: "services.http.dashboard.header",
		Role:   core.RoleToolbar,
		Style:  row.Merge(core.Style{Height: core.Pt(30), Gap: 8, Padding: core.Symmetric(0, 10), Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink}),
		StyleFunc: func() core.Style {
			return core.Style{Background: role(cx, "raised")(), BorderColor: role(cx, "line")()}
		},
		Children: []core.Node{
			icons.View(icons.HTTP, 15, nil),
			core.Text{Content: tr.ServicesHTTPRequests() + " · " + tr.ServicesDashboard(), Style: core.Style{FontWeight: ui.Semibold}},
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
				Style:     core.Style{FontSize: labelSize},
				StyleFunc: ui.Colored(role(cx, "textMuted")),
			},
			core.View{Style: fill},
			ui.Button{
				TestID:   "services.http.dashboard.new",
				TextFunc: tr.ServicesAddHTTPRequest,
				Variant:  ui.ButtonOutline,
				Size:     ui.SizeSmall,
				OnPress:  func() { w.runAction(httpNewID) },
			},
		},
	}

	return core.View{
		TestID: "services.http.dashboard.panel",
		Style:  fill,
		Children: []core.Node{
			header,
			w.httpHistoryView(cx, tree),
		},
	}
}

// servicesHTTPExchangeDetailView renders a single HTTP Request node selected in the Services tree:
// dedicated top toolbar (Rerun [trusted], Stop, Open Source .http, Copy as cURL [trusted], Clear History)
// directly above w.httpExchangeView(cx, tree, exchange).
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

	rerunBtn := iconButton(cx, "services.http.rerun", tr.ServicesHTTPRerun, icons.Rerun, 24, func() {
		if ex := currentExchange(); ex != nil {
			w.rerunHTTPExchange(tree, ex)
		}
	})
	rerunBtn.Disabled = func() bool { return currentExchange() == nil }

	stopBtn := iconButton(cx, "services.http.stop", tr.StopHTTPRequest, icons.Stop, 24, func() {
		if run := history.running.Get(); run != nil {
			run.cancel()
		}
	})
	stopBtn.Disabled = func() bool { return history.running.Get() == nil }

	openSourceBtn := iconButton(cx, "services.http.open-source", tr.ServicesHTTPOpenSource, icons.FileCode, 24, func() {
		if ex := currentExchange(); ex != nil && ex.Entry.Path != "" {
			at := editor.Position{Line: ex.Entry.Line}
			w.openEditor(tree.root, ex.Entry.Path, editorOpening{position: &at})
		}
	})
	openSourceBtn.Disabled = func() bool {
		ex := currentExchange()
		return ex == nil || ex.Entry.Path == ""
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

	clearBtn := iconButton(cx, "services.http.clear", tr.ServicesHTTPClearHistory, icons.Delete, 24, func() {
		w.clearHTTPHistory(tree)
		if tree.services != nil {
			tree.services.selectNode(servicesGroupHTTP)
		}
	})
	clearBtn.Disabled = func() bool { return history.clearing.Get() }

	toolbar := core.View{
		TestID: "services.http.toolbar",
		Role:   core.RoleToolbar,
		Style:  row.Merge(core.Style{Height: core.Pt(30), Gap: 4, Padding: core.Symmetric(0, 8), Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink}),
		StyleFunc: func() core.Style {
			return core.Style{BorderColor: role(cx, "line")()}
		},
		Children: []core.Node{
			rerunBtn,
			stopBtn,
			openSourceBtn,
			copyCurlBtn,
			clearBtn,
			core.View{Style: fill},
			core.Text{
				TestID:      "services.http.status",
				ContentFunc: history.message.Get,
				MaxLines:    1,
				Style:       core.Style{FontSize: labelSize},
				StyleFunc:   ui.Colored(role(cx, "textMuted")),
			},
		},
	}

	body := core.Dynamic(func(cx *core.Scope) core.Node {
		if ex := currentExchange(); ex != nil {
			return w.httpExchangeView(cx, tree, ex)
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
					StyleFunc: ui.Colored(role(cx, "textMuted")),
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
