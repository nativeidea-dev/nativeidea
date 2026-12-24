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

func (w *workbench) endpointsDetailPane(cx *core.Scope, tree *projectTree, state *projectEndpoints, selectedEndpoint func() (workspace.Endpoint, bool)) core.Node {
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

	content := core.Dynamic(func(cx *core.Scope) core.Node {
		ep, ok := selectedEndpoint()
		if !ok {
			return core.View{
				Style: fill.Merge(center).Merge(core.Style{Padding: core.All(16)}),
				Children: []core.Node{
					core.Text{
						TestID:    "endpoints.detail.empty",
						Content:   tr.EndpointsSelectPrompt(),
						StyleFunc: ui.Colored(role(cx, "textMuted")),
					},
				},
			}
		}
		resolved := w.resolveEndpointEffective(tree, ep)
		switch state.detailTab.Get() {
		case endpointsTabHTTP:
			return w.endpointsHTTPClientTab(cx, tree, state, resolved)
		case endpointsTabOpenAPI:
			return w.endpointsOpenAPITab(cx, tree, state, resolved)
		case endpointsTabExamples:
			return w.endpointsExamplesTab(cx, state, resolved)
		default:
			return w.endpointsDocumentationTab(cx, tree, resolved)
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

	chip := func(text string, fg, bg core.Color) core.Node {
		return core.View{
			Style: center.Merge(core.Style{Height: core.Pt(18), Padding: core.Symmetric(0, 6), CornerRadius: 4, FlexShrink: core.NoShrink}),
			StyleFunc: func() core.Style {
				return core.Style{Background: bg}
			},
			Children: []core.Node{
				core.Text{
					Content: text,
					Style:   core.Style{FontSize: tinySize, FontWeight: ui.Semibold},
					StyleFunc: func() core.Style {
						return core.Style{Color: fg}
					},
				},
			},
		}
	}

	sectionTitle := func(text string) core.Node {
		return core.Text{
			Content: text,
			Style:   core.Style{FontSize: labelSize, FontWeight: ui.Semibold, Margin: core.Edges{Top: 10, Bottom: 4}},
			StyleFunc: func() core.Style {
				return core.Style{Color: role(cx, "strong")()}
			},
		}
	}

	metaRow := func(label string, value core.Node) core.Node {
		return core.View{
			Style: row.Merge(core.Style{Gap: 8, AlignItems: core.AlignStart}),
			Children: []core.Node{
				core.Text{
					Content:   label,
					Style:     core.Style{Width: core.Pt(82), FontSize: labelSize, FlexShrink: core.NoShrink},
					StyleFunc: ui.Colored(role(cx, "textMuted")),
				},
				value,
			},
		}
	}

	var chips []core.Node
	fg, bg := endpointMethodColors(cx.Dark(), ep.Method)
	chips = append(chips, chip(ep.Method, fg, bg))
	if ep.Protocol != "" {
		chips = append(chips, chip(string(ep.Protocol), role(cx, "secondary")(), role(cx, "raised")()))
	}
	if ep.Framework != "" {
		chips = append(chips, chip(ep.Framework, role(cx, "secondary")(), role(cx, "raised")()))
	}
	if ep.Direction != "" {
		dirLabel := tr.EndpointsDirectionServer()
		if ep.Direction == workspace.EndpointDirectionClient {
			dirLabel = tr.EndpointsDirectionClient()
		} else if ep.Direction == workspace.EndpointDirectionSpec {
			dirLabel = tr.EndpointsDirectionSpec()
		}
		chips = append(chips, chip(dirLabel, role(cx, "info")(), role(cx, "info")().Faded(0.14)))
	}
	if ep.Deprecated {
		chips = append(chips, chip(tr.EndpointsDeprecated(), role(cx, "danger")(), role(cx, "danger")().Faded(0.14)))
	}

	var sections []core.Node
	// Banner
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

	// Summary & Description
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

	// Metadata rows
	metaChildren := []core.Node{
		metaRow(tr.EndpointsBaseURL(), core.Text{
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
		metaChildren = append(metaChildren, metaRow(tr.EndpointsSource(), base.Button{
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
		metaChildren = append(metaChildren, metaRow(tr.EndpointsModuleFilter(), core.Text{Content: ep.Module, Style: core.Style{FontSize: labelSize}}))
	}
	if len(ep.Consumes) > 0 {
		metaChildren = append(metaChildren, metaRow(tr.EndpointsConsumes(), core.Text{Content: strings.Join(ep.Consumes, ", "), Style: core.Style{FontFamily: codeFont, FontSize: labelSize}}))
	}
	if len(ep.Produces) > 0 {
		metaChildren = append(metaChildren, metaRow(tr.EndpointsProduces(), core.Text{Content: strings.Join(ep.Produces, ", "), Style: core.Style{FontFamily: codeFont, FontSize: labelSize}}))
	}
	if len(ep.Tags) > 0 {
		metaChildren = append(metaChildren, metaRow(tr.EndpointsTags(), core.Text{Content: strings.Join(ep.Tags, ", "), Style: core.Style{FontSize: labelSize}}))
	}
	sections = append(sections, core.View{
		Style: core.Style{Gap: 4, Padding: core.All(8), CornerRadius: 6, BorderWidth: 1},
		StyleFunc: func() core.Style {
			return core.Style{Background: role(cx, "raised")(), BorderColor: role(cx, "line")()}
		},
		Children: metaChildren,
	})

	// Parameters table
	sections = append(sections, sectionTitle(tr.EndpointsParameters()))
	if len(ep.Params) == 0 {
		sections = append(sections, core.Text{Content: tr.EndpointsNoParameters(), Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))})
	} else {
		rows := make([]core.Node, 0, len(ep.Params)+1)
		rows = append(rows, base.TableRow{
			Style:     core.Style{Gap: 8, Padding: core.Symmetric(3, 6), Borders: core.Edges{Bottom: 1}},
			StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} },
			Children: []core.Node{
				base.TableCell{Style: core.Style{Width: core.Pct(26)}, Children: []core.Node{core.Text{Content: tr.EndpointsParamName(), Style: core.Style{FontSize: tinySize, FontWeight: ui.Semibold}, StyleFunc: ui.Colored(role(cx, "textMuted"))}}},
				base.TableCell{Style: core.Style{Width: core.Pct(16)}, Children: []core.Node{core.Text{Content: tr.EndpointsParamIn(), Style: core.Style{FontSize: tinySize, FontWeight: ui.Semibold}, StyleFunc: ui.Colored(role(cx, "textMuted"))}}},
				base.TableCell{Style: core.Style{Width: core.Pct(24)}, Children: []core.Node{core.Text{Content: tr.EndpointsParamType(), Style: core.Style{FontSize: tinySize, FontWeight: ui.Semibold}, StyleFunc: ui.Colored(role(cx, "textMuted"))}}},
				base.TableCell{Style: core.Style{Width: core.Pct(14)}, Children: []core.Node{core.Text{Content: tr.EndpointsParamRequired(), Style: core.Style{FontSize: tinySize, FontWeight: ui.Semibold}, StyleFunc: ui.Colored(role(cx, "textMuted"))}}},
				base.TableCell{Style: fill, Children: []core.Node{core.Text{Content: tr.EndpointsParamDefault(), Style: core.Style{FontSize: tinySize, FontWeight: ui.Semibold}, StyleFunc: ui.Colored(role(cx, "textMuted"))}}},
			},
		})
		for _, p := range ep.Params {
			reqText := "no"
			if p.Required {
				reqText = "yes"
			}
			rows = append(rows, base.TableRow{
				Style: core.Style{Gap: 8, Padding: core.Symmetric(3, 6)},
				Children: []core.Node{
					base.TableCell{Style: core.Style{Width: core.Pct(26)}, Children: []core.Node{core.Text{Content: p.Name, Style: core.Style{FontFamily: codeFont, FontSize: labelSize}}}},
					base.TableCell{Style: core.Style{Width: core.Pct(16)}, Children: []core.Node{core.Text{Content: p.In, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "secondary"))}}},
					base.TableCell{Style: core.Style{Width: core.Pct(24)}, Children: []core.Node{core.Text{Content: p.Type, Style: core.Style{FontFamily: codeFont, FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))}}},
					base.TableCell{Style: core.Style{Width: core.Pct(14)}, Children: []core.Node{core.Text{Content: reqText, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))}}},
					base.TableCell{Style: fill, Children: []core.Node{core.Text{Content: p.Default, Style: core.Style{FontFamily: codeFont, FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))}}},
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
		bodyTitle := tr.EndpointsRequestBody()
		if ep.RequestBody.TypeName != "" {
			bodyTitle += " — " + ep.RequestBody.TypeName
		}
		if ep.RequestBody.ContentType != "" {
			bodyTitle += " (" + ep.RequestBody.ContentType + ")"
		}
		sections = append(sections, sectionTitle(bodyTitle))
		if len(ep.RequestBody.Fields) > 0 {
			sections = append(sections, w.endpointFieldsTable(cx, tr, ep.RequestBody.Fields))
		}
		if strings.TrimSpace(ep.RequestBody.SampleJSON) != "" {
			sections = append(sections,
				core.Text{Content: tr.EndpointsSamplePayload(), Style: core.Style{FontSize: tinySize, Margin: core.Edges{Top: 6, Bottom: 2}}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
				core.View{
					Style: core.Style{Padding: core.All(8), CornerRadius: 6, BorderWidth: 1},
					StyleFunc: func() core.Style {
						return core.Style{Background: role(cx, "raised")(), BorderColor: role(cx, "line")()}
					},
					Children: []core.Node{
						core.Text{
							TestID:     "endpoints.doc.sample-json",
							Content:    ep.RequestBody.SampleJSON,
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
		sections = append(sections, sectionTitle(tr.EndpointsResponses()))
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
			req := ""
			if f.Required {
				req = "required"
			}
			rows = append(rows, base.TableRow{
				Style: core.Style{Gap: 8, Padding: core.Symmetric(2, 6)},
				Children: []core.Node{
					base.TableCell{Style: core.Style{Width: core.Pct(38)}, Children: []core.Node{core.Text{Content: name, Style: core.Style{FontFamily: codeFont, FontSize: labelSize}}}},
					base.TableCell{Style: core.Style{Width: core.Pct(34)}, Children: []core.Node{core.Text{Content: f.Type, Style: core.Style{FontFamily: codeFont, FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))}}},
					base.TableCell{Style: fill, Children: []core.Node{core.Text{Content: req, Style: core.Style{FontSize: tinySize}, StyleFunc: ui.Colored(role(cx, "secondary"))}}},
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
	if !tree.trusted.Get() || tree.tools == nil {
		state.httpMessage.Set(tr.EndpointsRestrictedRun())
		w.trustPromptFor(tree.canonical, nil)
		return
	}
	if before := state.httpRunning.Get(); before != nil {
		before.cancel()
	}
	ctx, cancel := context.WithCancel(tree.tools)
	run := &requestRun{cancel: cancel}
	state.httpRunning.Set(run)
	state.httpMessage.Set(tr.HttpSending())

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

	go func() {
		defer cancel()
		settings, err := folder.ReadHTTPEnvironments("endpoints.http", overlays)
		if !slices.Contains(settings.Names(), env) {
			env = ""
		}
		parsed := workspace.ParseHTTPFile(rawText)
		if err == nil && len(parsed.Requests) == 0 {
			w.cx.Post(func() {
				if w.project.Get() != tree || state.httpRunning.Get() != run {
					return
				}
				state.httpRunning.Set(nil)
				state.httpMessage.Set(tr.NoHTTPRequestAtCaret())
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
			if w.project.Get() != tree || state.httpRunning.Get() != run {
				return
			}
			state.httpRunning.Set(nil)
			switch {
			case stopped:
				state.httpMessage.Set(tr.HttpStopped())
			case err != nil:
				state.httpMessage.Set(tr.HttpFailed(w.reason(err)))
			case entry != nil:
				state.httpMessage.Set("")
				state.httpExchange.Set(entry)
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

func (w *workbench) endpointsHTTPClientTab(cx *core.Scope, tree *projectTree, state *projectEndpoints, ep workspace.Endpoint) core.Node {
	tr := locales.For(cx)
	epID := ep.ID()
	generated := workspace.FormatEndpointHTTPRequest(ep)

	draftValue := func() string {
		if d, ok := state.httpDrafts.Get()[epID]; ok {
			return d
		}
		return generated
	}
	setDraft := func(text string) {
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
		state.httpDrafts.Update(func(prev map[string]string) map[string]string {
			if _, ok := prev[epID]; !ok {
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
				w.runEndpointHTTPRequest(tree, ep, draftValue())
			}),
			stopBtn,
			ui.Select[string]{
				TestID: "endpoints.http.env",
				Label:  tr.HttpEnvironment(),
				Style:  core.Style{Width: core.Pt(118)},
				Value: func() string {
					cur := state.httpEnv.Get()
					if slices.Contains(state.httpEnvOptions.Get(), cur) {
						return cur
					}
					return ""
				},
				OnChange: state.httpEnv.Set,
				OptionsFunc: func() []ui.Option[string] {
					opts := []ui.Option[string]{{Value: "", Label: tr.HttpNoEnvironment()}}
					for _, name := range state.httpEnvOptions.Get() {
						opts = append(opts, ui.Option[string]{Value: name, Label: name})
					}
					return opts
				},
			},
			iconButton(cx, "endpoints.http.curl", tr.EndpointsCopyCurl, icons.Copy, 24, func() {
				raw := draftValue()
				parsed := workspace.ParseHTTPFile(raw)
				if len(parsed.Requests) > 0 {
					env := state.httpEnv.Get()
					overlays := w.draftOverlaysFor(tree)
					folder := tree.root
					go func() {
						settings, _ := folder.ReadHTTPEnvironments("endpoints.http", overlays)
						if !slices.Contains(settings.Names(), env) {
							env = ""
						}
						req, err := folder.ResolveHTTPRequest(tree.ctx, "endpoints.http", parsed.Requests[0], parsed.Variables, settings, env)
						w.cx.Post(func() {
							if w.project.Get() != tree {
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

	responsePane := core.View{
		Style: fill,
		Children: []core.Node{
			core.Show{
				When: func() bool { return state.httpMessage.Get() != "" },
				Then: func(cx *core.Scope) core.Node {
					return core.View{
						Style: core.Style{Padding: core.Symmetric(4, 8), Borders: core.Edges{Bottom: 1}},
						StyleFunc: func() core.Style {
							return core.Style{BorderColor: role(cx, "line")()}
						},
						Children: []core.Node{
							core.Text{
								TestID:      "endpoints.http.status",
								ContentFunc: state.httpMessage.Get,
								LiveRegion:  core.LiveRegionPolite,
								StyleFunc:   ui.Colored(role(cx, "textMuted")),
							},
						},
					}
				},
			},
			core.Dynamic(func(cx *core.Scope) core.Node {
				if ex := state.httpExchange.Get(); ex != nil {
					return w.httpExchangeView(cx, tree, ex)
				}
				return core.View{
					Style: fill.Merge(center).Merge(core.Style{Padding: core.All(12)}),
					Children: []core.Node{
						core.Text{Content: tr.NoHTTPResponses(), StyleFunc: ui.Colored(role(cx, "textMuted"))},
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
				HandleStyleFunc: func() core.Style {
					return core.Style{Background: role(cx, "line")()}
				},
				Panels: []base.ResizablePanel{
					{
						MinSize: 60,
						Size: func() core.Points {
							if h := splitHeight.Get(); h > 0 {
								return min(160, max(60, h*0.48))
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

func (w *workbench) endpointsOpenAPITab(cx *core.Scope, tree *projectTree, state *projectEndpoints, ep workspace.Endpoint) core.Node {
	tr := locales.For(cx)

	specText := core.NewMemo(cx, func() string {
		return workspace.GenerateEndpointOpenAPI(ep, state.openAPIFormat.Get())
	})

	fmtBtn := func(testID, val, label string) core.Node {
		return ui.Button{
			TestID: testID,
			Text:   label,
			Size:   ui.SizeSmall,
			Variant: func() ui.ButtonVariant {
				if state.openAPIFormat.Get() == val {
					return ui.ButtonPrimary
				}
				return ui.ButtonOutline
			}(),
			OnPress: func() { state.openAPIFormat.Set(val) },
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
			core.Dynamic(func(cx *core.Scope) core.Node {
				return core.View{
					Style: row.Merge(core.Style{Gap: 4}),
					Children: []core.Node{
						fmtBtn("endpoints.openapi.yaml", "yaml", "YAML"),
						fmtBtn("endpoints.openapi.json", "json", "JSON"),
					},
				}
			}),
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

	return core.View{
		TestID: "endpoints.detail.openapi",
		Style:  fill,
		Children: []core.Node{
			toolbar,
			core.Dynamic(func(cx *core.Scope) core.Node {
				lang := "yaml"
				if state.openAPIFormat.Get() == "json" {
					lang = "json"
				}
				return codeditor.Editor{
					TestID:               "endpoints.openapi.editor",
					Label:                tr.EndpointsTabOpenAPI(),
					Language:             lang,
					Value:                specText.Get,
					ReadOnly:             true,
					NoActiveLine:         true,
					NoFolding:            true,
					ScrollBeyondLastLine: -1,
					FontFamily:           codeFont,
					FontSize:             bodySize,
					LineHeight:           codeLine,
					Style:                fill,
				}
			}),
		},
	}
}

// --- 4. Examples Tab ---

func (w *workbench) endpointsExamplesTab(cx *core.Scope, state *projectEndpoints, ep workspace.Endpoint) core.Node {
	tr := locales.For(cx)

	exampleText := core.NewMemo(cx, func() string {
		return workspace.FormatEndpointExamples(ep, state.exampleLang.Get())
	})

	langOptions := []ui.Option[string]{
		{Value: "curl", Label: "cURL"},
		{Value: "http", Label: "HTTP"},
		{Value: "fetch", Label: "JavaScript (fetch)"},
		{Value: "go", Label: "Go (net/http)"},
		{Value: "python", Label: "Python (requests)"},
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
				Label:       tr.EndpointsExampleLanguage(),
				Style:       core.Style{Width: core.Pt(156)},
				Value:       state.exampleLang.Get,
				OnChange:    state.exampleLang.Set,
				OptionsFunc: func() []ui.Option[string] { return langOptions },
			},
			core.View{Style: fill},
			iconButton(cx, "endpoints.examples.copy", tr.EndpointsCopyExample, icons.Copy, 24, func() {
				w.cx.SetClipboard(exampleText.Get())
			}),
		},
	}

	return core.View{
		TestID: "endpoints.detail.examples",
		Style:  fill,
		Children: []core.Node{
			toolbar,
			core.Dynamic(func(cx *core.Scope) core.Node {
				lang := "bash"
				switch state.exampleLang.Get() {
				case "http":
					lang = "http"
				case "fetch":
					lang = "javascript"
				case "go":
					lang = "go"
				case "python":
					lang = "python"
				}
				ed := codeditor.Editor{
					TestID:               "endpoints.examples.editor",
					Label:                tr.EndpointsTabExamples(),
					Language:             lang,
					Value:                exampleText.Get,
					ReadOnly:             true,
					NoActiveLine:         true,
					NoFolding:            true,
					ScrollBeyondLastLine: -1,
					FontFamily:           codeFont,
					FontSize:             bodySize,
					LineHeight:           codeLine,
					Style:                fill,
				}
				if lang == "http" {
					ed.Highlighter = func(string) editor.Highlighter { return httpHighlighter{} }
				}
				return ed
			}),
		},
	}
}
