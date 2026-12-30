package workbench

import (
	"fmt"
	"strings"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	codedisplay "github.com/nsgo-dev/nsgo/ui/editor"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type httpExchangeViewOptions struct {
	hideSourceBtn bool
	pillTabs      bool
}

func (w *workbench) httpExchangeView(cx *core.Scope, tree *projectTree, exchange *httpExchange) core.Node {
	return w.httpExchangeViewWithOptions(cx, tree, exchange, httpExchangeViewOptions{})
}

func (w *workbench) httpExchangeViewWithOptions(cx *core.Scope, tree *projectTree, exchange *httpExchange, opts httpExchangeViewOptions) core.Node {
	tr, response := locales.For(cx), exchange.Response
	tab, raw, focused := core.NewSignal(cx, 0), core.NewSignal(cx, false), core.NewSignal(cx, false)
	isBody := func() bool { return tab.Get() == 0 }
	text := func() string {
		if exchange.Entry.Failure != "" {
			return exchange.Entry.Failure
		}
		if raw.Get() {
			return response.Body
		}
		return exchange.formatted
	}
	find := newResponseFind(cx, text, func() bool {
		return isBody() && !response.Binary && focused.Get() && w.openDialog.Get() == ""
	})
	labelFuncs := []func() string{
		func() string { return locales.HttpResponse(cx) },
		func() string { return locales.HttpHeaders(cx) },
		func() string { return locales.HttpRequest(cx) },
	}
	var tabs []core.Node
	for i, labelFn := range labelFuncs {
		idx := i
		lblFn := labelFn
		if opts.pillTabs {
			selected := func() bool { return tab.Get() == idx }
			tabs = append(tabs, base.Tab{
				LabelFunc: lblFn,
				Selected:  selected,
				OnPress:   func(core.PressEvent) { tab.Set(idx) },
				Style:     row.Merge(core.Style{Height: core.Pt(24), Padding: core.Symmetric(0, 9), CornerRadius: 6, BorderWidth: 1}),
				StyleFunc: func() core.Style {
					st := hoverStyle(cx)
					st.BorderColor = core.Transparent
					st.Color = role(cx, "text")()
					if selected() {
						bg := role(cx, "editorInlayBackground")()
						border := role(cx, "border")().Faded(0.65)
						st.Background = bg
						st.BorderColor = border
						st.Color = role(cx, "strong")()
						st.Hover = &core.Style{Background: bg, BorderColor: border}
					}
					return st
				},
				Children: []core.Node{core.Text{ContentFunc: lblFn, MaxLines: 1, Style: core.Style{FontSize: labelSize}}},
			})
		} else {
			tabs = append(tabs, w.findTab(cx, lblFn(), func() bool { return tab.Get() == idx }, func() { tab.Set(idx) }))
		}
	}
	findButton := iconButton(cx, "http-response.find", tr.FindInHTTPResponse, icons.Search, 24, find.toggle)
	findButton.Selected = find.open.Get
	size := httpResponseSize(tr, response.Size)
	status := response.Status
	if exchange.Entry.Failure != "" {
		status = tr.HttpFailed(exchange.Entry.Failure)
	}
	statusRowChildren := []core.Node{
		core.Text{TestID: "http-status", Content: status, MaxLines: 1, Style: core.Style{FontWeight: ui.Semibold, FlexShrink: core.Shrink(1), Color: core.ThemeColor(httpStatusRole(response.StatusCode))}},
		core.Show{When: func() bool { return response.StatusCode != 0 }, Then: func(*core.Scope) core.Node {
			return core.View{Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{
				core.Text{Content: response.Protocol, Style: core.Style{Color: core.ColorTextMuted}},
				core.View{Tooltip: core.Text{Content: tr.HttpHeaderTime(response.HeaderTime.Round(time.Millisecond).String())}, Children: []core.Node{
					core.Text{Content: response.Elapsed.Round(time.Millisecond).String(), Style: core.Style{Color: core.ColorTextMuted}},
				}},
				core.Text{TestID: "http-response.size", Content: size, Style: core.Style{Color: core.ColorTextMuted}},
			}}
		}},
		core.View{Style: fill},
	}
	if !opts.hideSourceBtn {
		statusRowChildren = append(statusRowChildren, iconButton(cx, "http-response.source", tr.OpenRequestSource, icons.FileCode, 24, func() {
			at := editor.Position{Line: exchange.Entry.Line}
			w.openEditor(tree.root, exchange.Entry.Path, editorOpening{position: &at})
		}))
	}
	readout := core.Style{FontFamily: codeFont, FontSize: bodySize, Padding: core.All(6)}
	return core.View{Style: fill, OnFocusIn: func() { focused.Set(true) }, OnFocusOut: func() { focused.Set(false) }, Children: []core.Node{
		core.View{Style: row.Merge(core.Style{Gap: 6, Padding: core.Symmetric(4, 10)}), Children: statusRowChildren},
		core.Show{When: func() bool { return len(response.Redirects) > 0 }, Then: func(*core.Scope) core.Node {
			children := make([]core.Node, 0, len(response.Redirects))
			for _, hop := range response.Redirects {
				children = append(children, core.Text{Content: hop.Status + " → " + hop.Location, MaxLines: 1,
					Style: core.Style{Color: core.ColorTextMuted}})
			}
			return core.Scroll{Style: core.Style{MaxHeight: core.Pt(54), Padding: core.Symmetric(2, 6)}, Children: children}
		}},
		core.View{Style: row.Merge(core.Style{Gap: 4, Padding: core.Symmetric(1, 6)}), Children: []core.Node{
			core.View{Role: core.RoleTabList, LabelFunc: func() string { return locales.HttpClient(cx) }, Style: row.Merge(fill).Merge(core.Style{Gap: 4}), Children: tabs},
			core.Show{When: func() bool { return isBody() && !response.Binary }, Then: func(*core.Scope) core.Node {
				return core.View{Style: row, Children: []core.Node{
					findButton,
					core.Show{When: func() bool { return response.Body != exchange.formatted }, Then: func(*core.Scope) core.Node {
						return ui.Checkbox{TestID: "http-response.raw", Text: tr.HttpRaw(), Checked: raw.Get, OnChange: raw.Set}
					}},
				}}
			}},
		}},
		core.Show{When: isBody, Then: func(cx *core.Scope) core.Node {
			if response.Binary {
				return core.Text{TestID: "http-result", Content: tr.HttpBinaryResponse(), Style: readout}
			}
			return core.View{TestID: "http-result", Style: fill, Children: []core.Node{
				core.Show{When: find.open.Get, Then: func(cx *core.Scope) core.Node { return w.responseFindBar(cx, find) }},
				codedisplay.Editor{Ref: &find.editor, Label: tr.HttpResponseBody(), Value: text, ReadOnly: true,
					NoActiveLine: true, NoLineNumbers: true, NoFolding: true, NoHighlighting: true, ScrollBeyondLastLine: -1,
					FontFamily: codeFont, FontSize: bodySize, LineHeight: codeLine, Style: fill,
					Decorations: func() []editor.Decoration { return find.decorations(cx) }},
				core.Show{When: func() bool { return response.Truncated }, Then: func(*core.Scope) core.Node {
					return core.Text{Content: tr.HttpBodyTruncated(), Style: core.Style{Color: core.ColorTextMuted}}
				}},
			}}
		}},
		core.Show{When: func() bool { return tab.Get() == 1 }, Then: func(cx *core.Scope) core.Node {
			return w.httpHeaderTable(cx, response.Headers)
		}},
		core.Show{When: func() bool { return tab.Get() == 2 }, Then: func(*core.Scope) core.Node {
			return core.Scroll{TestID: "http-result", Style: fill, Children: []core.Node{
				core.Text{Content: exchange.requestText(), Style: readout, Selectable: core.SelectableOn},
			}}
		}},
	}}
}

func httpResponseSize(tr locales.Messages, bytes int64) string {
	switch {
	case bytes >= 1<<20:
		return tr.HttpResponseMegabytes(fmt.Sprintf("%.1f", float64(bytes)/(1<<20)))
	case bytes >= 1<<10:
		return tr.HttpResponseKilobytes(fmt.Sprintf("%.1f", float64(bytes)/(1<<10)))
	default:
		return tr.HttpResponseBytes(fmt.Sprint(bytes))
	}
}

func httpStatusRole(status int) string {
	switch {
	case status == 0 || status >= 400:
		return "danger"
	case status >= 300:
		return "warning"
	default:
		return "success"
	}
}

func (w *workbench) httpHeaderTable(cx *core.Scope, headers []workspace.HTTPHeader) core.Node {
	var rows []core.Node
	for _, header := range headers {
		rows = append(rows, base.TableRow{Style: core.Style{AlignItems: core.AlignStart, Gap: 10, Padding: core.Symmetric(2, 4)},
			StyleFunc: func() core.Style { return core.Style{MinHeight: core.Pt(w.metrics().row)} },
			Children: []core.Node{
				base.TableCell{Style: core.Style{Width: core.Pct(34)}, Children: []core.Node{
					core.Text{Content: header.Name, StyleFunc: func() core.Style {
						return w.textStyle(bodySize).Merge(core.Style{Color: cx.Palette().TextMuted})
					}},
				}},
				base.TableCell{Style: fill, Children: []core.Node{
					core.Text{Content: header.Value, Style: core.Style{FontFamily: codeFont, FontSize: bodySize}},
				}},
			},
		})
	}
	return core.Scroll{TestID: "http-result", Style: fill, Children: []core.Node{
		core.View{Selectable: true, Children: []core.Node{
			base.Table{TestID: "http-response.headers-table", Label: locales.HttpHeaders(cx), Style: core.Style{Padding: core.Symmetric(3, 5)},
				Children: []core.Node{base.TableBody{Children: rows}}},
		}},
	}}
}

func (exchange *httpExchange) requestText() string {
	var out strings.Builder
	out.WriteString(exchange.Request.Method + " " + exchange.Request.URL + "\n")
	for _, h := range exchange.Request.Headers {
		out.WriteString(h.Name + ": " + h.Value + "\n")
	}
	out.WriteString("\n" + exchange.Request.Body)
	return out.String()
}

const responseMatchLimit = 2000

type responseMatches struct {
	ranges   []editor.Range
	invalid  bool
	timedOut bool
}

type responseFind struct {
	cx              *core.Scope
	open, composing *core.Signal[bool]
	query           *core.Signal[workspace.TextQuery]
	matches         *core.Signal[*responseMatches]
	current         *core.Signal[int]
	field           core.Ref
	editor          editor.Ref
}

func newResponseFind(cx *core.Scope, body func() string, focused func() bool) *responseFind {
	find := &responseFind{
		cx: cx, open: core.NewSignal(cx, false), composing: core.NewSignal(cx, false),
		query: core.NewSignal(cx, workspace.TextQuery{}), matches: core.NewSignal(cx, (*responseMatches)(nil)),
		current: core.NewSignal(cx, 0),
	}
	cx.Effect(func() {
		query, text := find.query.Get(), body()
		find.matches.Set(nil)
		find.current.Set(0)
		if !find.open.Get() || query.Text == "" {
			return
		}
		ctx := cx.Context()
		go func() {
			result := new(responseMatches)
			matcher, err := workspace.CompileTextQuery(query)
			result.invalid = err != nil
			if err == nil {
				var matches []workspace.TextMatch
				matches, err = matcher.Find(ctx, text, nil, responseMatchLimit+1)
				result.timedOut = err != nil
				var position editor.Position
				offset := 0
				advance := func(to int) editor.Position {
					part := text[offset:to]
					if last := strings.LastIndexByte(part, '\n'); last >= 0 {
						position.Line += strings.Count(part, "\n")
						position.Column = core.UTF16Len(part[last+1:])
					} else {
						position.Column += core.UTF16Len(part)
					}
					offset = to
					return position
				}
				for _, match := range matches {
					result.ranges = append(result.ranges, editor.Range{Start: advance(match.Start), End: advance(match.End)})
				}
			}
			cx.Post(func() {
				if ctx.Err() != nil {
					return
				}
				find.matches.Set(result)
				if len(result.ranges) > 0 {
					find.editor.RevealPosition(result.ranges[0].Start, true)
				}
			})
		}()
	})
	cx.Effect(func() {
		if !focused() || find.composing.Get() {
			return
		}
		key := func(chord string, run func()) { cx.OnKeyWith(chord, core.KeyOptions{When: core.KeyAlways}, run) }
		key("mod+f", find.show)
		if find.open.Get() {
			key("escape", find.toggle)
			key("f3", func() { find.step(1) })
			key("shift+f3", func() { find.step(-1) })
			key("mod+g", func() { find.step(1) })
			key("mod+shift+g", func() { find.step(-1) })
			key("shift+enter", func() { find.step(-1) })
		}
	})
	return find
}

func (find *responseFind) show() {
	find.open.Set(true)
	find.cx.Post(func() {
		find.field.Focus()
		find.field.SetSelection(0, core.UTF16Len(find.query.Get().Text))
	})
}

func (find *responseFind) toggle() {
	if !find.open.Get() {
		find.show()
		return
	}
	find.open.Set(false)
	find.composing.Set(false)
	find.editor.Focus()
}

func (find *responseFind) step(delta int) {
	result := find.matches.Get()
	if result == nil || len(result.ranges) == 0 || find.composing.Get() {
		return
	}
	n := min(len(result.ranges), responseMatchLimit)
	i := (find.current.Get() + delta + n) % n
	find.current.Set(i)
	find.editor.RevealPosition(result.ranges[i].Start, true)
}

func (find *responseFind) decorations(cx *core.Scope) []editor.Decoration {
	result := find.matches.Get()
	if result == nil || !find.open.Get() {
		return nil
	}
	current, palette := find.current.Get(), cx.Palette()
	ranges := result.ranges[:min(len(result.ranges), responseMatchLimit)]
	decorations := make([]editor.Decoration, 0, len(ranges))
	for i, span := range ranges {
		color := "searchMatch"
		if i == current {
			color = "currentSearchMatch"
		}
		decorations = append(decorations, editor.Decoration{Range: span, Style: core.Style{Background: palette.Colors[color]}})
	}
	return decorations
}

func (w *workbench) responseFindBar(cx *core.Scope, find *responseFind) core.Node {
	tr := locales.For(cx)
	change := func(update func(*workspace.TextQuery)) {
		q := find.query.Get()
		update(&q)
		find.query.Set(q)
	}
	option := func(id string, label func() string, icon glyph, enabled func(*workspace.TextQuery) *bool) core.Node {
		button := iconButton(cx, "http-find."+id, label, icon, 24, func() {
			change(func(q *workspace.TextQuery) { v := enabled(q); *v = !*v })
			find.field.Focus()
		})
		button.Selected = func() bool { q := find.query.Get(); return *enabled(&q) }
		button.StyleFunc = func() core.Style {
			style := hoverStyle(cx)
			style.AriaSelected = &core.Style{Background: cx.Palette().Selection}
			return style
		}
		return button
	}
	return core.View{Role: core.RoleToolbar, Label: tr.FindInHTTPResponse(), Style: row.Merge(core.Style{Gap: 4, Padding: core.Symmetric(2, 6)}),
		Children: []core.Node{
			ui.Input{Ref: &find.field, TestID: "http-find.query", Label: tr.FindInHTTPResponse(), Placeholder: tr.FindText(),
				Value: func() string { return find.query.Get().Text }, OnChange: func(text string) { change(func(q *workspace.TextQuery) { q.Text = text }) },
				OnCompositionChange: func(event core.Composition) { find.composing.Set(event.Composing) },
				OnBlur:              func() { find.composing.Set(false) },
				SubmitBehavior:      core.SubmitBehaviorSubmit, OnSubmit: func(string) { find.step(1) },
				Style: fill.Merge(core.Style{MinWidth: core.Pt(50)}),
			},
			option("case", tr.MatchCase, icons.MatchCase, func(q *workspace.TextQuery) *bool { return &q.Case }),
			option("words", tr.WholeWords, icons.WholeWord, func(q *workspace.TextQuery) *bool { return &q.Words }),
			option("regex", tr.RegularExpression, icons.Regex, func(q *workspace.TextQuery) *bool { return &q.Regex }),
			core.Text{TestID: "http-find.count", LiveRegion: core.LiveRegionPolite, ContentFunc: func() string {
				result := find.matches.Get()
				switch {
				case result == nil:
					return ""
				case result.invalid:
					return tr.InvalidRegularExpression()
				case result.timedOut:
					return tr.SearchTimedOut()
				case len(result.ranges) == 0:
					return tr.NoTextMatches()
				case len(result.ranges) > responseMatchLimit:
					return fmt.Sprintf("%d/%d+", find.current.Get()+1, responseMatchLimit)
				default:
					return fmt.Sprintf("%d/%d", find.current.Get()+1, len(result.ranges))
				}
			}, Style: core.Style{Color: core.ColorTextMuted}},
			iconButton(cx, "http-find.previous", tr.FindPreviousOccurrence, icons.ChevronUp, 24, func() { find.step(-1) }),
			iconButton(cx, "http-find.next", tr.FindNextOccurrence, icons.ChevronDown, 24, func() { find.step(1) }),
			iconButton(cx, "http-find.close", tr.Close, icons.Close, 24, find.toggle),
		}}
}
