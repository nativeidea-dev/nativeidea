package workbench

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	codeditor "github.com/nsgo-dev/nsgo/ui/editor"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) endpointsDetailPane(cx *core.Scope, tree *projectTree, state *projectEndpoints, activeSelection *core.Memo[endpointSelection]) core.Node {
	tr := locales.For(cx)

	detailTabBtn := func(testID string, iconName icons.Name, label func() string, idx int) core.Node {
		active := func() bool { return state.detailTab.Get() == idx }
		return base.Button{
			TestID:    testID,
			Role:      core.RoleTab,
			LabelFunc: label,
			Selected:  active,
			NoFocus:   true,
			Style:     row.Merge(core.Style{Gap: 4, Height: core.Pt(24), Padding: core.Symmetric(0, 6), Borders: core.Edges{Bottom: 2}}),
			StyleFunc: func() core.Style {
				p := cx.Palette()
				s := core.Style{
					BorderColor: core.Transparent,
					Hover:       &core.Style{Background: p.SurfaceHover},
				}
				if active() {
					s.BorderColor = p.Accent
				}
				return s
			},
			OnPress: func(core.PressEvent) {
				state.detailTab.Set(idx)
			},
			Children: []core.Node{
				icons.View(iconName, 13, func() core.Color {
					if active() {
						return role(cx, "strong")()
					}
					return role(cx, "textMuted")()
				}),
				core.Text{
					ContentFunc: label,
					MaxLines:    1,
					Style:       core.Style{FontSize: labelSize},
					StyleFunc: func() core.Style {
						if active() {
							return core.Style{Color: role(cx, "strong")(), FontWeight: ui.Semibold}
						}
						return core.Style{Color: role(cx, "textMuted")()}
					},
				},
			},
		}
	}

	tabBar := core.View{
		Role:  core.RoleTabList,
		Label: tr.Endpoints(),
		Style: row.Merge(core.Style{Wrap: core.Wrap, Gap: 2, Padding: core.Symmetric(0, 4), Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink}),
		StyleFunc: func() core.Style {
			return core.Style{BorderColor: role(cx, "line")()}
		},
		Children: []core.Node{
			detailTabBtn("endpoints.tab.doc", icons.EndpointDoc, tr.EndpointsTabDocumentation, endpointsTabDoc),
			detailTabBtn("endpoints.tab.http", icons.HTTPClient, tr.EndpointsTabHTTPClient, endpointsTabHTTP),
			detailTabBtn("endpoints.tab.openapi", icons.EndpointOpenAPI, tr.EndpointsTabOpenAPI, endpointsTabOpenAPI),
			detailTabBtn("endpoints.tab.examples", icons.EndpointExamples, tr.EndpointsTabExamples, endpointsTabExamples),
		},
	}

	// Only switch tab panels when (hasSelection, detailTab) changes — never unmount the
	// embedded HTTP/OpenAPI/Examples editors on background refreshes, filters, or grouping changes.
	hasSelection := core.NewMemo(cx, func() bool { return activeSelection.Get().ok })
	resolvedSelection := core.NewMemoFunc(cx, func() endpointSelection {
		sel := activeSelection.Get()
		if !sel.ok {
			return endpointSelection{}
		}
		return endpointSelection{ep: w.resolveEndpointEffective(tree, sel.ep), ok: true}
	}, endpointSelection.equal)

	content := core.Dynamic(func(cx *core.Scope) core.Node {
		if !hasSelection.Get() {
			return core.View{
				Style: fill.Merge(center).Merge(core.Style{Padding: core.All(16)}),
				Children: []core.Node{
					core.Text{
						TestID:      "endpoints.detail.empty",
						ContentFunc: tr.EndpointsSelectPrompt,
						StyleFunc:   ui.Colored(role(cx, "textMuted")),
					},
				},
			}
		}
		switch state.detailTab.Get() {
		case endpointsTabHTTP:
			return w.endpointsHTTPClientTab(cx, tree, state, resolvedSelection)
		case endpointsTabOpenAPI:
			return w.endpointsOpenAPITab(cx, tree, state, resolvedSelection)
		case endpointsTabExamples:
			return w.endpointsExamplesTab(cx, state, resolvedSelection)
		default:
			return core.Dynamic(func(cx *core.Scope) core.Node {
				sel := resolvedSelection.Get()
				if !sel.ok {
					return nil
				}
				return w.endpointsDocumentationTab(cx, tree, sel.ep)
			})
		}
	})

	return core.View{
		TestID: "endpoints.detail",
		Style:  fill.Merge(core.Style{Overflow: core.Hidden}),
		Children: []core.Node{
			tabBar,
			content,
		},
	}
}

// --- 1. Documentation Tab ---

func (w *workbench) endpointsDocumentationTab(cx *core.Scope, tree *projectTree, ep workspace.Endpoint) core.Node {
	tr := locales.For(cx)
	fullURL := endpointResolvedURL(ep)

	chip := func(text func() string, colors func() (fg, bg core.Color)) core.Node {
		return core.View{
			Style: center.Merge(core.Style{Height: core.Pt(18), Padding: core.Symmetric(0, 6), CornerRadius: 4, FlexShrink: core.NoShrink}),
			StyleFunc: func() core.Style {
				_, bg := colors()
				return core.Style{Background: bg}
			},
			Children: []core.Node{
				core.Text{
					ContentFunc: text,
					Style:       core.Style{FontSize: tinySize, FontWeight: ui.Semibold},
					StyleFunc: func() core.Style {
						fg, _ := colors()
						return core.Style{Color: fg}
					},
				},
			},
		}
	}

	sectionTitle := func(text func() string) core.Node {
		return core.Text{
			ContentFunc: text,
			Style:       core.Style{FontSize: labelSize, FontWeight: ui.Semibold, Margin: core.Edges{Top: 10, Bottom: 4}},
			StyleFunc: func() core.Style {
				return core.Style{Color: role(cx, "strong")()}
			},
		}
	}

	metaRow := func(label func() string, value core.Node) core.Node {
		return core.View{
			Style: row.Merge(core.Style{Gap: 8, AlignItems: core.AlignStart}),
			Children: []core.Node{
				core.Text{
					ContentFunc: label,
					Style:       core.Style{Width: core.Pt(82), FontSize: labelSize, FlexShrink: core.NoShrink},
					StyleFunc:   ui.Colored(role(cx, "textMuted")),
				},
				value,
			},
		}
	}

	var chips []core.Node
	chips = append(chips, chip(
		func() string { return ep.Method },
		func() (core.Color, core.Color) { return endpointMethodColors(cx.Dark(), ep.Method) },
	))
	if ep.Protocol != "" {
		proto := string(ep.Protocol)
		chips = append(chips, chip(
			func() string { return proto },
			func() (core.Color, core.Color) { return role(cx, "secondary")(), role(cx, "raised")() },
		))
	}
	if ep.Framework != "" {
		fw := ep.Framework
		chips = append(chips, chip(
			func() string { return fw },
			func() (core.Color, core.Color) { return role(cx, "secondary")(), role(cx, "raised")() },
		))
	}
	if ep.Direction != "" {
		dir := ep.Direction
		chips = append(chips, chip(
			func() string {
				t := locales.For(cx)
				if dir == workspace.EndpointDirectionClient {
					return t.EndpointsDirectionClient()
				}
				if dir == workspace.EndpointDirectionSpec {
					return t.EndpointsDirectionSpec()
				}
				return t.EndpointsDirectionServer()
			},
			func() (core.Color, core.Color) {
				c := role(cx, "info")()
				return c, c.Faded(0.14)
			},
		))
	}
	if ep.Deprecated {
		chips = append(chips, chip(
			tr.EndpointsDeprecated,
			func() (core.Color, core.Color) {
				c := role(cx, "danger")()
				return c, c.Faded(0.14)
			},
		))
	}

	var sections []core.Node
	sections = append(sections,
		core.View{
			Style: row.Merge(core.Style{Wrap: core.Wrap, Gap: 6}),
			Children: append(
				[]core.Node{icons.View(endpointNodeIcon(ep), 16, nil)},
				chips...,
			),
		},
		core.Text{
			TestID:     "endpoints.doc.path",
			Content:    ep.Path,
			Selectable: core.SelectableOn,
			Style:      core.Style{FontFamily: codeFont, FontSize: bodySize + 1, FontWeight: ui.Semibold, Margin: core.Edges{Top: 4, Bottom: 6}},
			StyleFunc: func() core.Style {
				s := core.Style{Color: role(cx, "strong")()}
				if ep.Deprecated {
					s.TextDecoration = core.TextDecorationLineThrough
				}
				return s
			},
		},
	)

	if ep.Summary != "" {
		sections = append(sections, core.Text{
			TestID:     "endpoints.doc.summary",
			Content:    ep.Summary,
			Selectable: core.SelectableOn,
			Style:      core.Style{FontSize: bodySize, Margin: core.Edges{Bottom: 4}},
		})
	}
	if ep.Description != "" && ep.Description != ep.Summary {
		sections = append(sections, core.Text{
			Content:    ep.Description,
			Selectable: core.SelectableOn,
			Style:      core.Style{FontSize: labelSize, Margin: core.Edges{Bottom: 6}},
			StyleFunc:  ui.Colored(role(cx, "secondary")),
		})
	}

	metaChildren := []core.Node{
		metaRow(tr.EndpointsBaseURL, core.Text{
			TestID:     "endpoints.doc.url",
			Content:    fullURL,
			Selectable: core.SelectableOn,
			Style:      core.Style{FontFamily: codeFont, FontSize: labelSize, FlexShrink: core.Shrink(1)},
		}),
	}
	if ep.File != "" {
		locText := fmt.Sprintf("%s:%d", ep.File, ep.Line+1)
		if ep.Handler != "" {
			locText = ep.Handler + " — " + locText
		}
		metaChildren = append(metaChildren, metaRow(tr.EndpointsSource, base.Button{
			TestID:    "endpoints.doc.source-link",
			Label:     locText,
			NoFocus:   true,
			OnPress:   func(core.PressEvent) { w.jumpToEndpointSource(tree, ep) },
			Style:     core.Style{Padding: core.All(0)},
			StyleFunc: func() core.Style { return core.Style{Cursor: core.CursorPointer} },
			Children: []core.Node{
				core.Text{
					Content: locText,
					Style:   core.Style{FontFamily: codeFont, FontSize: labelSize, TextDecoration: core.TextDecorationUnderline},
					StyleFunc: func() core.Style {
						return core.Style{Color: cx.Palette().Accent}
					},
				},
			},
		}))
	}
	if ep.Module != "" {
		metaChildren = append(metaChildren, metaRow(tr.EndpointsModuleFilter, core.Text{Content: ep.Module, Style: core.Style{FontSize: labelSize}}))
	}
	if len(ep.Consumes) > 0 {
		metaChildren = append(metaChildren, metaRow(tr.EndpointsConsumes, core.Text{Content: strings.Join(ep.Consumes, ", "), Style: core.Style{FontFamily: codeFont, FontSize: labelSize}}))
	}
	if len(ep.Produces) > 0 {
		metaChildren = append(metaChildren, metaRow(tr.EndpointsProduces, core.Text{Content: strings.Join(ep.Produces, ", "), Style: core.Style{FontFamily: codeFont, FontSize: labelSize}}))
	}
	if len(ep.Tags) > 0 {
		metaChildren = append(metaChildren, metaRow(tr.EndpointsTags, core.Text{Content: strings.Join(ep.Tags, ", "), Style: core.Style{FontSize: labelSize}}))
	}
	sections = append(sections, core.View{
		Style: core.Style{Gap: 4, Padding: core.All(8), CornerRadius: 6, BorderWidth: 1},
		StyleFunc: func() core.Style {
			return core.Style{Background: role(cx, "raised")(), BorderColor: role(cx, "line")()}
		},
		Children: metaChildren,
	})

	// Parameters table
	sections = append(sections, sectionTitle(tr.EndpointsParameters))
	if len(ep.Params) == 0 {
		sections = append(sections, core.Text{ContentFunc: tr.EndpointsNoParameters, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))})
	} else {
		rows := make([]core.Node, 0, len(ep.Params)+1)
		rows = append(rows, base.TableRow{
			Style:     core.Style{Gap: 8, Padding: core.Symmetric(3, 6), Borders: core.Edges{Bottom: 1}},
			StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} },
			Children: []core.Node{
				base.TableCell{Style: core.Style{Width: core.Pct(26)}, Children: []core.Node{core.Text{ContentFunc: tr.EndpointsParamName, Style: core.Style{FontSize: tinySize, FontWeight: ui.Semibold}, StyleFunc: ui.Colored(role(cx, "textMuted"))}}},
				base.TableCell{Style: core.Style{Width: core.Pct(16)}, Children: []core.Node{core.Text{ContentFunc: tr.EndpointsParamIn, Style: core.Style{FontSize: tinySize, FontWeight: ui.Semibold}, StyleFunc: ui.Colored(role(cx, "textMuted"))}}},
				base.TableCell{Style: core.Style{Width: core.Pct(24)}, Children: []core.Node{core.Text{ContentFunc: tr.EndpointsParamType, Style: core.Style{FontSize: tinySize, FontWeight: ui.Semibold}, StyleFunc: ui.Colored(role(cx, "textMuted"))}}},
				base.TableCell{Style: core.Style{Width: core.Pct(14)}, Children: []core.Node{core.Text{ContentFunc: tr.EndpointsParamRequired, Style: core.Style{FontSize: tinySize, FontWeight: ui.Semibold}, StyleFunc: ui.Colored(role(cx, "textMuted"))}}},
				base.TableCell{Style: fill, Children: []core.Node{core.Text{ContentFunc: tr.EndpointsParamDefault, Style: core.Style{FontSize: tinySize, FontWeight: ui.Semibold}, StyleFunc: ui.Colored(role(cx, "textMuted"))}}},
			},
		})
		for _, p := range ep.Params {
			param := p
			reqLabel := tr.EndpointsNo
			if param.Required {
				reqLabel = tr.EndpointsYes
			}
			rows = append(rows, base.TableRow{
				Style: core.Style{Gap: 8, Padding: core.Symmetric(3, 6)},
				Children: []core.Node{
					base.TableCell{Style: core.Style{Width: core.Pct(26)}, Children: []core.Node{core.Text{Content: param.Name, Style: core.Style{FontFamily: codeFont, FontSize: labelSize}}}},
					base.TableCell{Style: core.Style{Width: core.Pct(16)}, Children: []core.Node{core.Text{Content: param.In, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "secondary"))}}},
					base.TableCell{Style: core.Style{Width: core.Pct(24)}, Children: []core.Node{core.Text{Content: param.Type, Style: core.Style{FontFamily: codeFont, FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))}}},
					base.TableCell{Style: core.Style{Width: core.Pct(14)}, Children: []core.Node{core.Text{ContentFunc: reqLabel, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))}}},
					base.TableCell{Style: fill, Children: []core.Node{core.Text{Content: param.Default, Style: core.Style{FontFamily: codeFont, FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))}}},
				},
			})
		}
		sections = append(sections, core.View{
			Style: core.Style{BorderWidth: 1, CornerRadius: 6, Overflow: core.Hidden},
			StyleFunc: func() core.Style {
				return core.Style{BorderColor: role(cx, "line")()}
			},
			Children: []core.Node{
				base.Table{TestID: "endpoints.doc.params", Label: tr.EndpointsParameters(), Children: []core.Node{base.TableBody{Children: rows}}},
			},
		})
	}

	// Request Body
	if ep.RequestBody != nil {
		rb := ep.RequestBody
		sections = append(sections, sectionTitle(func() string {
			bodyTitle := locales.For(cx).EndpointsRequestBody()
			if rb.TypeName != "" {
				bodyTitle += " — " + rb.TypeName
			}
			if rb.ContentType != "" {
				bodyTitle += " (" + rb.ContentType + ")"
			}
			return bodyTitle
		}))
		if len(rb.Fields) > 0 {
			sections = append(sections, w.endpointFieldsTable(cx, tr, rb.Fields))
		}
		if strings.TrimSpace(rb.SampleJSON) != "" {
			sections = append(sections,
				core.Text{ContentFunc: tr.EndpointsSamplePayload, Style: core.Style{FontSize: tinySize, Margin: core.Edges{Top: 6, Bottom: 2}}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
				core.View{
					Style: core.Style{Padding: core.All(8), CornerRadius: 6, BorderWidth: 1},
					StyleFunc: func() core.Style {
						return core.Style{Background: role(cx, "raised")(), BorderColor: role(cx, "line")()}
					},
					Children: []core.Node{
						core.Text{
							TestID:     "endpoints.doc.sample-json",
							Content:    rb.SampleJSON,
							Selectable: core.SelectableOn,
							Style:      core.Style{FontFamily: codeFont, FontSize: labelSize},
						},
					},
				},
			)
		}
	}

	// Responses
	if len(ep.Responses) > 0 {
		sections = append(sections, sectionTitle(tr.EndpointsResponses))
		for _, resp := range ep.Responses {
			headerLine := resp.Status
			if resp.TypeName != "" {
				headerLine += "  " + resp.TypeName
			}
			if resp.ContentType != "" {
				headerLine += " (" + resp.ContentType + ")"
			}
			if resp.Description != "" {
				headerLine += " — " + resp.Description
			}
			respChildren := []core.Node{
				core.Text{Content: headerLine, Style: core.Style{FontFamily: codeFont, FontSize: labelSize, FontWeight: ui.Semibold}},
			}
			if len(resp.Fields) > 0 {
				respChildren = append(respChildren, w.endpointFieldsTable(cx, tr, resp.Fields))
			}
			sections = append(sections, core.View{
				Style: core.Style{Gap: 4, Padding: core.All(8), CornerRadius: 6, BorderWidth: 1, Margin: core.Edges{Bottom: 4}},
				StyleFunc: func() core.Style {
					return core.Style{Background: role(cx, "raised")(), BorderColor: role(cx, "line")()}
				},
				Children: respChildren,
			})
		}
	}

	return core.Scroll{
		TestID: "endpoints.detail.doc",
		Style:  fill,
		Children: []core.Node{
			core.View{
				Style:    core.Style{Padding: core.All(10), Gap: 2},
				Children: sections,
			},
		},
	}
}

func (w *workbench) endpointFieldsTable(cx *core.Scope, tr locales.Messages, fields []workspace.EndpointField) core.Node {
	var rows []core.Node
	var appendFields func(list []workspace.EndpointField, prefix string)
	appendFields = func(list []workspace.EndpointField, prefix string) {
		for _, f := range list {
			name := prefix + f.Name
			ftype := f.Type
			required := f.Required
			rows = append(rows, base.TableRow{
				Style: core.Style{Gap: 8, Padding: core.Symmetric(2, 6)},
				Children: []core.Node{
					base.TableCell{Style: core.Style{Width: core.Pct(38)}, Children: []core.Node{core.Text{Content: name, Style: core.Style{FontFamily: codeFont, FontSize: labelSize}}}},
					base.TableCell{Style: core.Style{Width: core.Pct(34)}, Children: []core.Node{core.Text{Content: ftype, Style: core.Style{FontFamily: codeFont, FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))}}},
					base.TableCell{Style: fill, Children: []core.Node{core.Text{
						ContentFunc: func() string {
							if required {
								return locales.For(cx).EndpointsRequiredBadge()
							}
							return ""
						},
						Style:     core.Style{FontSize: tinySize},
						StyleFunc: ui.Colored(role(cx, "secondary")),
					}}},
				},
			})
			if len(f.Children) > 0 {
				appendFields(f.Children, name+".")
			}
		}
	}
	appendFields(fields, "")
	return core.View{
		Style: core.Style{BorderWidth: 1, CornerRadius: 6, Overflow: core.Hidden},
		StyleFunc: func() core.Style {
			return core.Style{BorderColor: role(cx, "line")()}
		},
		Children: []core.Node{
			base.Table{Label: tr.EndpointsRequestBody(), Children: []core.Node{base.TableBody{Children: rows}}},
		},
	}
}

// --- 2. Embedded Runnable HTTP Client Tab ---

func (w *workbench) runEndpointHTTPRequest(tree *projectTree, ep workspace.Endpoint, rawText string) {
	if tree == nil || tree.endpoints == nil || tree.root == nil {
		return
	}
	tr := locales.For(w.cx)
	state := tree.endpoints
	epID := ep.ID()
	if !w.requireEndpointsTrust(tree, func(msg string) { state.setHTTPMessage(epID, msg) }) {
		return
	}
	if before := state.httpRunning.Get(); before != nil {
		before.cancel()
	}
	ctx, cancel := context.WithCancel(tree.tools)
	run := &requestRun{cancel: cancel}
	state.httpRunning.Set(run)
	state.setHTTPMessage(epID, tr.HttpSending())

	env := state.httpEnv.Get()
	overlays := w.draftOverlaysFor(tree)
	folder := tree.root
	send := w.httpRequestSender()
	history := tree.http
	sourceFile := ep.File
	if sourceFile == "" {
		sourceFile = "endpoints.http"
	}
	sourceLine := ep.Line
	treeCtx := tree.ctx

	go func() {
		defer cancel()
		settings, err := folder.ReadHTTPEnvironments("endpoints.http", overlays)
		if !slices.Contains(settings.Names(), env) {
			env = ""
		}
		parsed := workspace.ParseHTTPFile(rawText)
		if err == nil && len(parsed.Requests) == 0 {
			w.cx.Post(func() {
				if (treeCtx != nil && treeCtx.Err() != nil) || state.httpRunning.Get() != run {
					return
				}
				state.httpRunning.Set(nil)
				state.setHTTPMessage(epID, tr.NoHTTPRequestAtCaret())
			})
			return
		}
		var (
			entry    *httpExchange
			storeErr error
		)
		if err == nil {
			block := parsed.Requests[0]
			var req workspace.HTTPRequest
			req, err = folder.ResolveHTTPRequest(ctx, "endpoints.http", block, parsed.Variables, settings, env)
			if err == nil && ctx.Err() == nil {
				resp, sendErr := send(ctx, req)
				if ctx.Err() == nil {
					label := block.Name
					if label == "" {
						label = block.Method + " " + block.Target
					}
					exchange := workspace.NewHTTPExchange(sourceFile, label, sourceLine, req, resp, sendErr)
					if history != nil {
						storeErr = history.store.Append(exchange)
					}
					entry = &httpExchange{HTTPExchange: exchange, formatted: resp.FormattedBody()}
				}
			}
		}
		stopped := ctx.Err() != nil
		w.cx.Post(func() {
			// Guard by tree lifecycle and run handle (not w.project.Get() == tree)
			// so background project tabs never stay stuck in "Sending…".
			if (treeCtx != nil && treeCtx.Err() != nil) || state.httpRunning.Get() != run {
				return
			}
			state.httpRunning.Set(nil)
			switch {
			case stopped:
				state.setHTTPMessage(epID, tr.HttpStopped())
			case err != nil:
				state.setHTTPMessage(epID, tr.HttpFailed(w.reason(err)))
			case entry != nil:
				state.setHTTPMessage(epID, "")
				state.setHTTPExchange(epID, entry)
				if history != nil {
					history.add(entry)
					if storeErr != nil {
						w.showHTTPHistoryError(history, storeErr)
					} else {
						w.refreshHTTPHistory(tree)
					}
				}
			}
		})
	}()
}

func (w *workbench) endpointsHTTPClientTab(cx *core.Scope, tree *projectTree, state *projectEndpoints, resolvedSelection *core.Memo[endpointSelection]) core.Node {
	tr := locales.For(cx)

	currentEp := func() (workspace.Endpoint, string, bool) {
		sel := resolvedSelection.Get()
		if !sel.ok {
			return workspace.Endpoint{}, "", false
		}
		return sel.ep, sel.ep.ID(), true
	}

	draftValue := func() string {
		ep, epID, ok := currentEp()
		if !ok {
			return ""
		}
		if d, exists := state.httpDrafts.Get()[epID]; exists {
			return d
		}
		return workspace.FormatEndpointHTTPRequest(ep)
	}
	setDraft := func(text string) {
		_, epID, ok := currentEp()
		if !ok {
			return
		}
		state.httpDrafts.Update(func(prev map[string]string) map[string]string {
			next := maps.Clone(prev)
			if next == nil {
				next = make(map[string]string)
			}
			next[epID] = text
			return next
		})
	}
	resetDraft := func() {
		_, epID, ok := currentEp()
		if !ok {
			return
		}
		state.httpDrafts.Update(func(prev map[string]string) map[string]string {
			if _, exists := prev[epID]; !exists {
				return prev
			}
			next := maps.Clone(prev)
			delete(next, epID)
			return next
		})
	}

	stopBtn := iconButton(cx, "endpoints.http.stop", tr.StopHTTPRequest, icons.Stop, 24, func() {
		if run := state.httpRunning.Get(); run != nil {
			run.cancel()
		}
	})
	stopBtn.Disabled = func() bool { return state.httpRunning.Get() == nil }

	toolbar := core.View{
		Role:  core.RoleToolbar,
		Label: tr.EndpointsTabHTTPClient(),
		Style: row.Merge(core.Style{Gap: 4, Padding: core.Symmetric(3, 6), Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink, Wrap: core.Wrap}),
		StyleFunc: func() core.Style {
			return core.Style{BorderColor: role(cx, "line")()}
		},
		Children: []core.Node{
			iconButton(cx, "endpoints.http.run", tr.RunHTTPRequest, icons.Run, 24, func() {
				if ep, _, ok := currentEp(); ok {
					w.runEndpointHTTPRequest(tree, ep, draftValue())
				}
			}),
			stopBtn,
			ui.Select[string]{
				TestID:    "endpoints.http.env",
				LabelFunc: func() string { return locales.For(cx).HttpEnvironment() },
				Style:     core.Style{Width: core.Pt(118)},
				Value: func() string {
					cur := state.httpEnv.Get()
					if slices.Contains(state.httpEnvOptions.Get(), cur) {
						return cur
					}
					return ""
				},
				OnChange: state.httpEnv.Set,
				OptionsFunc: func() []ui.Option[string] {
					opts := []ui.Option[string]{{Value: "", Label: locales.For(cx).HttpNoEnvironment()}}
					for _, name := range state.httpEnvOptions.Get() {
						opts = append(opts, ui.Option[string]{Value: name, Label: name})
					}
					return opts
				},
			},
			iconButton(cx, "endpoints.http.curl", tr.EndpointsCopyCurl, icons.Copy, 24, func() {
				ep, epID, ok := currentEp()
				if !ok {
					return
				}
				// Trust-gate environment & body-file resolution identically to runEndpointHTTPRequest / httpCurlID.
				if !w.requireEndpointsTrust(tree, func(msg string) { state.setHTTPMessage(epID, msg) }) {
					return
				}
				raw := draftValue()
				parsed := workspace.ParseHTTPFile(raw)
				if len(parsed.Requests) > 0 {
					env := state.httpEnv.Get()
					overlays := w.draftOverlaysFor(tree)
					folder := tree.root
					toolsCtx := tree.tools
					go func() {
						settings, _ := folder.ReadHTTPEnvironments("endpoints.http", overlays)
						if !slices.Contains(settings.Names(), env) {
							env = ""
						}
						req, err := folder.ResolveHTTPRequest(toolsCtx, "endpoints.http", parsed.Requests[0], parsed.Variables, settings, env)
						w.cx.Post(func() {
							if toolsCtx.Err() != nil || w.project.Get() != tree {
								return
							}
							if err != nil {
								w.cx.SetClipboard(workspace.FormatEndpointExamples(ep, "curl"))
								return
							}
							w.cx.SetClipboard(req.Curl())
						})
					}()
					return
				}
				w.cx.SetClipboard(workspace.FormatEndpointExamples(ep, "curl"))
			}),
			iconButton(cx, "endpoints.http.open-editor", tr.EndpointsOpenInHTTPClient, icons.OpenInToolWindow, 24, func() {
				w.createScratch("endpoints", "http", draftValue(), nil)
			}),
			iconButton(cx, "endpoints.http.reset", tr.EndpointsResetRequest, icons.Refresh, 24, resetDraft),
		},
	}

	reqEditor := codeditor.Editor{
		TestID:               "endpoints.http.editor",
		Label:                tr.EndpointsTabHTTPClient(),
		Value:                draftValue,
		OnChange:             setDraft,
		Highlighter:          func(string) editor.Highlighter { return httpHighlighter{} },
		FontFamily:           codeFont,
		FontSize:             bodySize,
		LineHeight:           codeLine,
		NoFolding:            true,
		NoAutoClose:          true,
		ScrollBeyondLastLine: -1,
		Style:                fill,
	}

	activeMessage := func() string {
		_, epID, ok := currentEp()
		if !ok {
			return ""
		}
		return state.httpMessages.Get()[epID]
	}
	activeExchange := core.NewMemo(cx, func() *httpExchange {
		_, epID, ok := currentEp()
		if !ok {
			return nil
		}
		return state.httpExchanges.Get()[epID]
	})

	responsePane := core.View{
		Style: fill,
		Children: []core.Node{
			core.Show{
				When: func() bool { return activeMessage() != "" },
				Then: func(cx *core.Scope) core.Node {
					return core.View{
						Style: core.Style{Padding: core.Symmetric(4, 8), Borders: core.Edges{Bottom: 1}},
						StyleFunc: func() core.Style {
							return core.Style{BorderColor: role(cx, "line")()}
						},
						Children: []core.Node{
							core.Text{
								TestID:      "endpoints.http.status",
								ContentFunc: activeMessage,
								LiveRegion:  core.LiveRegionPolite,
								StyleFunc:   ui.Colored(role(cx, "textMuted")),
							},
						},
					}
				},
			},
			core.Dynamic(func(cx *core.Scope) core.Node {
				if ex := activeExchange.Get(); ex != nil {
					return w.httpExchangeView(cx, tree, ex)
				}
				return core.View{
					Style: fill.Merge(center).Merge(core.Style{Padding: core.All(12)}),
					Children: []core.Node{
						core.Text{ContentFunc: tr.NoHTTPResponses, StyleFunc: ui.Colored(role(cx, "textMuted"))},
					},
				}
			}),
		},
	}

	splitHeight := core.NewSignal(cx, core.Points(0))
	return core.View{
		TestID: "endpoints.detail.http",
		Style:  fill,
		Children: []core.Node{
			toolbar,
			base.ResizablePanelGroup{
				Axis:        base.Vertical,
				Style:       fill,
				HandleLabel: tr.ResizeHTTPResponse(),
				OnLayout:    func(b core.Bounds) { splitHeight.Set(b.Size.Height) },
				OnResize: func(sizes []core.Points) {
					if len(sizes) == 2 && sizes[0]+sizes[1] > 0 {
						ratio := float32(sizes[0] / (sizes[0] + sizes[1]))
						if ratio >= 0.15 && ratio <= 0.85 {
							state.httpSplitRatio.Set(ratio)
						}
					}
				},
				HandleStyleFunc: func() core.Style {
					return core.Style{Background: role(cx, "line")()}
				},
				Panels: []base.ResizablePanel{
					{
						MinSize: 60,
						Size: func() core.Points {
							if h := splitHeight.Get(); h > 0 {
								return max(60, h*core.Points(state.httpSplitRatio.Get()))
							}
							return 110
						},
						Children: []core.Node{reqEditor},
					},
					{MinSize: 60, Children: []core.Node{responsePane}},
				},
			},
		},
	}
}

// --- 3. Live OpenAPI Tab ---

func (w *workbench) endpointsOpenAPITab(cx *core.Scope, tree *projectTree, state *projectEndpoints, resolvedSelection *core.Memo[endpointSelection]) core.Node {
	tr := locales.For(cx)

	specText := core.NewMemo(cx, func() string {
		sel := resolvedSelection.Get()
		if !sel.ok {
			return ""
		}
		return workspace.GenerateEndpointOpenAPI(sel.ep, state.openAPIFormat.Get())
	})

	fmtBtn := func(testID, val, label string) core.Node {
		selected := func() bool { return state.openAPIFormat.Get() == val }
		return base.Button{
			TestID:   testID,
			Label:    label,
			Selected: selected,
			NoFocus:  true,
			Style:    center.Merge(core.Style{Height: core.Pt(22), Padding: core.Symmetric(0, 8), CornerRadius: 4, BorderWidth: 1}),
			StyleFunc: func() core.Style {
				p := cx.Palette()
				if selected() {
					return core.Style{Background: p.Accent, BorderColor: p.Accent}
				}
				return core.Style{
					Background:  core.Transparent,
					BorderColor: role(cx, "line")(),
					Hover:       &core.Style{Background: p.SurfaceHover},
				}
			},
			OnPress: func(core.PressEvent) { state.openAPIFormat.Set(val) },
			Children: []core.Node{
				core.Text{
					Content: label,
					Style:   core.Style{FontSize: tinySize, FontWeight: ui.Semibold},
					StyleFunc: func() core.Style {
						if selected() {
							return core.Style{Color: cx.Palette().AccentText}
						}
						return core.Style{Color: role(cx, "strong")()}
					},
				},
			},
		}
	}

	toolbar := core.View{
		Role:  core.RoleToolbar,
		Label: tr.EndpointsTabOpenAPI(),
		Style: row.Merge(core.Style{Gap: 5, Padding: core.Symmetric(3, 6), Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink}),
		StyleFunc: func() core.Style {
			return core.Style{BorderColor: role(cx, "line")()}
		},
		Children: []core.Node{
			fmtBtn("endpoints.openapi.yaml", "yaml", "YAML"),
			fmtBtn("endpoints.openapi.json", "json", "JSON"),
			core.View{Style: fill},
			iconButton(cx, "endpoints.openapi.copy", tr.EndpointsCopySpec, icons.Copy, 24, func() {
				w.cx.SetClipboard(specText.Get())
			}),
			iconButton(cx, "endpoints.openapi.open", tr.EndpointsOpenSpecInEditor, icons.OpenInToolWindow, 24, func() {
				ext := state.openAPIFormat.Get()
				if ext != "json" {
					ext = "yaml"
				}
				w.createScratch("endpoint-openapi", ext, specText.Get(), nil)
			}),
			iconButton(cx, "endpoints.openapi.export", tr.EndpointsExportOpenAPI, icons.Export, 24, func() {
				w.exportFullOpenAPI(tree, state.openAPIFormat.Get(), "scratch")
			}),
		},
	}

	// Reactive LanguageFunc without outer core.Dynamic — zero editor remounting on YAML/JSON toggle.
	return core.View{
		TestID: "endpoints.detail.openapi",
		Style:  fill,
		Children: []core.Node{
			toolbar,
			codeditor.Editor{
				TestID: "endpoints.openapi.editor",
				Label:  tr.EndpointsTabOpenAPI(),
				LanguageFunc: func() string {
					if state.openAPIFormat.Get() == "json" {
						return "json"
					}
					return "yaml"
				},
				Value:                specText.Get,
				ReadOnly:             true,
				NoActiveLine:         true,
				NoFolding:            true,
				ScrollBeyondLastLine: -1,
				FontFamily:           codeFont,
				FontSize:             bodySize,
				LineHeight:           codeLine,
				Style:                fill,
			},
		},
	}
}

// --- 4. Examples Tab ---

func (w *workbench) endpointsExamplesTab(cx *core.Scope, state *projectEndpoints, resolvedSelection *core.Memo[endpointSelection]) core.Node {
	tr := locales.For(cx)

	exampleText := core.NewMemo(cx, func() string {
		sel := resolvedSelection.Get()
		if !sel.ok {
			return ""
		}
		return workspace.FormatEndpointExamples(sel.ep, state.exampleLang.Get())
	})

	langOptions := func() []ui.Option[string] {
		return []ui.Option[string]{
			{Value: "curl", Label: "cURL"},
			{Value: "http", Label: "HTTP"},
			{Value: "fetch", Label: "JavaScript (fetch)"},
			{Value: "go", Label: "Go (net/http)"},
			{Value: "python", Label: "Python (requests)"},
		}
	}

	toolbar := core.View{
		Role:  core.RoleToolbar,
		Label: tr.EndpointsTabExamples(),
		Style: row.Merge(core.Style{Gap: 6, Padding: core.Symmetric(3, 6), Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink}),
		StyleFunc: func() core.Style {
			return core.Style{BorderColor: role(cx, "line")()}
		},
		Children: []core.Node{
			ui.Select[string]{
				TestID:      "endpoints.examples.lang",
				LabelFunc:   func() string { return locales.For(cx).EndpointsExampleLanguage() },
				Style:       core.Style{Width: core.Pt(156)},
				Value:       state.exampleLang.Get,
				OnChange:    state.exampleLang.Set,
				OptionsFunc: langOptions,
			},
			core.View{Style: fill},
			iconButton(cx, "endpoints.examples.copy", tr.EndpointsCopyExample, icons.Copy, 24, func() {
				w.cx.SetClipboard(exampleText.Get())
			}),
		},
	}

	// Reactive LanguageFunc + dynamic Highlighter without outer core.Dynamic.
	return core.View{
		TestID: "endpoints.detail.examples",
		Style:  fill,
		Children: []core.Node{
			toolbar,
			codeditor.Editor{
				TestID: "endpoints.examples.editor",
				Label:  tr.EndpointsTabExamples(),
				LanguageFunc: func() string {
					switch state.exampleLang.Get() {
					case "http":
						return "http"
					case "fetch":
						return "javascript"
					case "go":
						return "go"
					case "python":
						return "python"
					default:
						return "bash"
					}
				},
				Highlighter: func(lang string) editor.Highlighter {
					if lang == "http" {
						return httpHighlighter{}
					}
					return nil
				},
				Value:                exampleText.Get,
				ReadOnly:             true,
				NoActiveLine:         true,
				NoFolding:            true,
				ScrollBeyondLastLine: -1,
				FontFamily:           codeFont,
				FontSize:             bodySize,
				LineHeight:           codeLine,
				Style:                fill,
			},
		},
	}
}
