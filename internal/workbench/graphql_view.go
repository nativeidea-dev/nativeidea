package workbench

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	codeditor "github.com/nsgo-dev/nsgo/ui/editor"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) graphqlEditorToolbar(cx *core.Scope, tree *projectTree, tab *buffer) core.Node {
	tr, g := locales.For(cx), tree.graphql
	path := tab.path.Get
	schema := func() *workspace.GraphQLSchema { return g.schema(path()) }
	activate := func() { w.activateTab(tab, false) }
	config := iconButton(cx, "graphql.open-config", tr.GraphQLOpenConfiguration, icons.Settings, 24, func() {
		activate()
		w.runAction(graphqlOpenConfigID)
	})
	config.Disabled = func() bool { s := schema(); return s == nil || s.Config == "" }
	env := iconButton(cx, "graphql.edit-environment", tr.GraphQLEditEnvironment, icons.Sliders, 24, func() {
		activate()
		if s := schema(); s != nil {
			w.openGraphQLEnvironment(tree, s.Config, s.Variables, nil)
		}
	})
	env.Disabled = func() bool { s := schema(); return s == nil || len(s.Variables) == 0 }
	variables := iconButton(cx, "graphql.toggle-variables", tr.GraphQLToggleVariables, icons.GraphQLVariables, 24, func() {
		g.changeVariables(path(), func(v graphqlVariables) graphqlVariables { v.shown = !v.shown; return v })
	})
	variables.Selected = func() bool { return g.variables.Get()[path()].shown }
	run := iconButton(cx, graphqlRunID, tr.GraphQLExecute, icons.Run, 24, func() {
		activate()
		w.runActionIn(graphqlRunID, "editor")
	})
	run.Disabled = func() bool { _, ok := g.endpoint(path()); return !ok || g.running.Get() != nil }
	introspect := iconButton(cx, graphqlIntrospectID, tr.GraphQLRerunIntrospection, icons.Refresh, 24, func() {
		activate()
		w.runAction(graphqlIntrospectID)
	})
	introspect.Disabled = run.Disabled
	openSchema := iconButton(cx, graphqlOpenSchemaID, tr.GraphQLOpenIntrospectionSchema, icons.ExternalLink, 24, func() {
		activate()
		w.runAction(graphqlOpenSchemaID)
	})
	openSchema.Disabled = func() bool { return schema() == nil }
	return core.View{Children: []core.Node{
		core.View{TestID: "graphql-toolbar", Role: core.RoleToolbar, Label: tr.GraphQLEditorActions(),
			Style: row.Merge(core.Style{Gap: 4, Padding: core.Symmetric(2, 6)}), Children: []core.Node{
				config, env, variables,
				ui.Select[string]{TestID: "graphql.endpoint", Label: tr.GraphQLEndpoint(), Placeholder: tr.GraphQLNoEndpoints(),
					Style: core.Style{Width: core.Pt(235), MaxWidth: core.Pct(65)},
					Value: func() string { endpoint, _ := g.endpoint(path()); return endpoint.Name },
					Disabled: func() bool {
						_, ok := g.endpoint(path())
						return !ok
					},
					OnChange: func(name string) {
						if s := schema(); s != nil {
							choices := maps.Clone(g.endpoints.Get())
							choices[s.Config] = name
							g.endpoints.Set(choices)
						}
					},
					OptionsFunc: func() []ui.Option[string] {
						var options []ui.Option[string]
						if s := schema(); s != nil {
							for _, endpoint := range s.Endpoints {
								options = append(options, ui.Option[string]{Value: endpoint.Name, Label: endpoint.Name + " - " + endpoint.URL})
							}
						}
						return options
					}},
				run, introspect, openSchema,
			}},
		core.Show{When: variables.Selected, Then: func(*core.Scope) core.Node {
			return codeditor.Editor{TestID: "graphql.variables", Label: tr.GraphQLVariables(), Placeholder: "{ \"code\": \"VN\" }",
				Language: "json", Value: func() string { return g.variables.Get()[path()].text },
				OnChange: func(text string) {
					g.changeVariables(path(), func(v graphqlVariables) graphqlVariables { v.text = text; return v })
				},
				FontFamily: codeFont, FontSize: bodySize, LineHeight: codeLine, NoLineNumbers: true, NoFolding: true,
				NoActiveLine: true, NoAutoClose: true, ScrollBeyondLastLine: -1,
				Style: core.Style{Height: core.Pt(78), Margin: core.Symmetric(3, 6)}}
		}},
	}}
}

type graphqlEnvironmentDialog struct {
	tree    *projectTree
	config  string
	names   []string
	invoker *core.Ref
	resume  func()
	saved   bool
}

func (w *workbench) openGraphQLEnvironment(tree *projectTree, config string, names []string, resume func()) {
	if len(names) == 0 || w.openDialog.Get() != "" {
		return
	}
	w.graphqlEnvironmentDialog = &graphqlEnvironmentDialog{
		tree: tree, config: config, names: names, invoker: core.FocusedRef(w.cx), resume: resume,
	}
	w.openDialog.Set(graphqlEnvID)
}

func (w *workbench) graphqlEnvironmentView(cx *core.Scope) core.Node {
	tr := locales.For(cx)
	return base.Dialog{Animation: core.ModalNone, TestID: "graphql-environment", Label: tr.GraphQLEditEnvironment(),
		Open: func() bool { return w.openDialog.Get() == graphqlEnvID },
		OnOpenChange: func(open bool, _ base.Reason) {
			if !open {
				w.openDialog.Set("")
			}
		},
		OnClose: func() {
			d := w.graphqlEnvironmentDialog
			w.graphqlEnvironmentDialog = nil
			if d == nil || w.project.Get() != d.tree {
				return
			}
			if d.invoker != nil {
				d.invoker.Focus()
			}
			if d.saved && d.resume != nil {
				w.cx.Post(d.resume)
			}
		},
		LayerStyle: core.Style{JustifyContent: core.JustifyStart}, BackdropStyle: core.Style{Background: core.Transparent},
		PopupStyle: core.Style{Width: core.Pt(450), MaxWidth: core.Pct(92), BorderWidth: 1, CornerRadius: 10, Padding: core.All(16)},
		PopupStyleFunc: func() core.Style {
			p := cx.Palette()
			return core.Style{Margin: core.Edges{Top: max(w.metrics().header, cx.Env().Window().Height*.1)},
				Background: p.Colors["raised"], BorderColor: p.Colors["popupBorder"], Shadows: dialogShadows(p)}
		},
		Children: []core.Node{core.Dynamic(w.graphqlEnvironmentForm)},
	}
}

func (w *workbench) graphqlEnvironmentForm(cx *core.Scope) core.Node {
	d := w.graphqlEnvironmentDialog
	if d == nil {
		return nil
	}
	tr := locales.For(cx)
	key := filepath.Join(d.tree.root.Path, d.config)
	saved := core.Untracked(cx, w.graphQLEnvironment.Get)[key]
	lines := make([]string, 0, len(d.names))
	for _, name := range d.names {
		lines = append(lines, name+"="+saved[name])
	}
	text := core.NewSignal(cx, strings.Join(lines, "\n"))
	composing := core.NewSignal(cx, false)
	submit := func() {
		if composing.Get() || w.project.Get() != d.tree {
			return
		}
		values := make(map[string]string)
		for line := range strings.SplitSeq(text.Get(), "\n") {
			name, value, ok := strings.Cut(line, "=")
			if name = strings.TrimSpace(name); ok && slices.Contains(d.names, name) {
				values[name] = strings.TrimSpace(value)
			}
		}
		all := maps.Clone(w.graphQLEnvironment.Get())
		all[key] = values
		if err := w.graphQLEnvironment.Set(all); err != nil {
			w.storeSetting(err)
			return
		}
		d.saved = true
		w.openDialog.Set("")
	}
	return core.View{Style: core.Style{Gap: 10}, Children: []core.Node{
		core.Text{Role: core.RoleHeader, Content: tr.GraphQLEditEnvironment(), Style: core.Style{FontWeight: ui.Semibold}},
		core.Text{Content: d.config, Style: core.Style{Color: core.ColorTextMuted}},
		ui.Input{TestID: "graphql-environment.values", Label: tr.GraphQLEnvironmentValues(), AutoFocus: true,
			Value: text.Get, OnChange: text.Set, Multiline: true, NoAutoCorrect: true,
			OnCompositionChange: func(e core.Composition) { composing.Set(e.Composing) },
			Style:               core.Style{Height: core.Pt(105), FontFamily: codeFont}},
		core.View{Style: row.Merge(core.Style{Gap: 8, JustifyContent: core.JustifyEnd}), Children: []core.Node{
			ui.Button{Text: tr.Cancel(), Variant: ui.ButtonOutline, OnPress: func() { w.openDialog.Set("") }},
			ui.Button{TestID: "graphql-environment.save", Text: tr.Ok(), OnPress: submit},
		}},
	}}
}

func graphqlSchemaID(schema workspace.GraphQLSchema) string {
	if schema.Config == "" {
		return "."
	}
	return "config:" + filepath.ToSlash(schema.Config)
}

type graphqlSource struct {
	path string
	at   editor.Position
}

func (w *workbench) graphqlWindow(cx *core.Scope, tree *projectTree) core.Node {
	tr, g := locales.For(cx), tree.graphql
	stop := iconButton(cx, graphqlStopID, tr.StopHTTPRequest, icons.Stop, 24, func() { w.runAction(graphqlStopID) })
	stop.Disabled = func() bool { return g.running.Get() == nil }
	return core.View{TestID: "graphql-tool-window", Role: core.RoleRegion, Label: tr.GraphQLTool(),
		Style: fill.Merge(core.Style{Overflow: core.Hidden}), StyleFunc: func() core.Style {
			return core.Style{Background: w.toolWindowSurface(cx), CornerRadius: w.metrics().radius}
		}, Children: []core.Node{
			core.View{Role: core.RoleToolbar, Label: tr.GraphQLTool(), Style: row.Merge(core.Style{Gap: 4, Padding: core.Symmetric(2, 8)}),
				StyleFunc: func() core.Style { return core.Style{Height: core.Pt(w.metrics().header)} },
				Children: []core.Node{
					core.Text{Content: tr.GraphQLTool(), Style: core.Style{FontWeight: ui.Semibold}},
					w.findTab(cx, tr.GraphQLSchemas(), func() bool { return !g.queryTab.Get() }, func() { g.queryTab.Set(false) }),
					w.findTab(cx, tr.GraphQLQueryResult(), g.queryTab.Get, func() { g.queryTab.Set(true) }),
					core.View{Style: fill},
					core.Show{When: func() bool { return !g.queryTab.Get() }, Then: func(*core.Scope) core.Node {
						return core.View{Style: row, Children: []core.Node{
							iconButton(cx, graphqlAddConfigID, tr.GraphQLAddConfiguration, icons.Plus, 24, func() { w.runAction(graphqlAddConfigID) }),
							iconButton(cx, graphqlRefreshID, tr.GraphQLRestartDiscovery, icons.Refresh, 24, func() { w.runAction(graphqlRefreshID) }),
						}}
					}},
					core.Show{When: func() bool { return g.queryTab.Get() || g.running.Get() != nil }, Then: func(*core.Scope) core.Node { return stop }},
					w.dockControls(cx, tree, graphqlPaneID, "graphql.hide", tr.HideToolWindow),
				}},
			core.Dynamic(func(cx *core.Scope) core.Node {
				if g.queryTab.Get() {
					return w.graphqlResultView(cx, tree)
				}
				return w.graphqlSchemasView(cx, tree)
			}),
		}}
}

func (w *workbench) graphqlSchemasView(cx *core.Scope, tree *projectTree) core.Node {
	tr, g := locales.For(cx), tree.graphql
	var sources map[string]graphqlSource
	return core.View{Style: fill, Children: []core.Node{
		notice(cx, "graphql-discovery-error", g.discoveryMessage),
		notice(cx, "graphql-schema-status", g.runMessage),
		core.Show{When: g.discovering.Get, Then: func(*core.Scope) core.Node {
			return core.Text{Content: tr.GraphQLDiscovering(), Style: core.Style{Padding: core.Symmetric(3, 8), Color: core.ColorTextMuted}}
		}},
		base.Tree{TestID: "graphql-schema-tree", Label: tr.GraphQLSchemas(), Ref: &g.treeRef, Style: fill,
			Items: func() []base.TreeItem {
				sources = make(map[string]graphqlSource)
				var roots []base.TreeItem
				for _, schema := range g.schemas.Get() {
					id := graphqlSchemaID(schema)
					label := tr.GraphQLDefaultSchema()
					if schema.Config != "" {
						label = filepath.Base(schema.Config)
						sources[id] = graphqlSource{path: schema.Config}
					}
					stats := schema.Stats
					summary := tr.GraphQLSchemaStats(strconv.Itoa(stats.Types), strconv.Itoa(stats.Inputs), strconv.Itoa(stats.Enums), strconv.Itoa(stats.Directives))
					if schema.Dynamic {
						summary = tr.GraphQLDynamicConfiguration()
					}
					children := []base.TreeItem{{ID: id + "/summary", Label: summary}}
					if len(schema.Files)+len(schema.Remote) > 0 {
						files := base.TreeItem{ID: id + "/files", Label: tr.GraphQLSchemaFiles()}
						for i, path := range schema.Files {
							key := id + "/file/" + strconv.Itoa(i)
							files.Children = append(files.Children, base.TreeItem{ID: key, Label: filepath.ToSlash(path)})
							sources[key] = graphqlSource{path: path}
						}
						for i, url := range schema.Remote {
							files.Children = append(files.Children, base.TreeItem{ID: id + "/remote/" + strconv.Itoa(i), Label: url})
						}
						children = append(children, files)
					}
					errors := base.TreeItem{ID: id + "/errors", Label: tr.GraphQLSchemaErrors()}
					for i, problem := range schema.Problems {
						key := id + "/error/" + strconv.Itoa(i)
						errors.Children = append(errors.Children, base.TreeItem{ID: key, Label: problem.Message})
						sources[key] = graphqlSource{path: problem.Path, at: editor.Position(problem.At)}
					}
					if len(errors.Children) == 0 {
						errors.Children = []base.TreeItem{{ID: id + "/no-errors", Label: tr.GraphQLNoSchemaErrors()}}
					}
					endpoints := base.TreeItem{ID: id + "/endpoints", Label: tr.GraphQLEndpoints()}
					for i, endpoint := range schema.Endpoints {
						key := id + "/endpoint/" + strconv.Itoa(i)
						endpoints.Children = append(endpoints.Children, base.TreeItem{ID: key, Label: endpoint.Name + " - " + endpoint.URL})
						sources[key] = graphqlSource{path: schema.Config, at: editor.Position{Line: endpoint.Line}}
					}
					if len(endpoints.Children) == 0 {
						endpoints.Children = []base.TreeItem{{ID: id + "/no-endpoints", Label: tr.GraphQLNoEndpoints()}}
					}
					children = append(children, errors, endpoints)
					roots = append(roots, base.TreeItem{ID: id, Label: label, Children: children})
				}
				return roots
			},
			Expanded: g.expanded.Get, OnExpandedChange: g.expanded.Set,
			OnAction: func(id string) {
				if source, ok := sources[id]; ok {
					w.openEditor(tree.root, source.path, editorOpening{position: &source.at})
				}
			},
			EstimatedSize: w.metrics().row, ItemStyleFunc: func() core.Style {
				p := cx.Palette()
				return core.Style{Height: core.Pt(w.metrics().row), CornerRadius: 4, Padding: core.Symmetric(0, 6),
					Hover: &core.Style{Background: p.SurfaceHover}, AriaSelected: &core.Style{Background: p.Selection}}
			}},
	}}
}

func (w *workbench) graphqlResultView(cx *core.Scope, tree *projectTree) core.Node {
	tr, g := locales.For(cx), tree.graphql
	return core.View{Style: fill, Children: []core.Node{
		notice(cx, "graphql-request-status", g.runMessage),
		core.Dynamic(func(cx *core.Scope) core.Node {
			result := g.result.Get()
			if result == nil {
				return core.Show{When: func() bool { return g.runMessage.Get() == "" }, Then: func(*core.Scope) core.Node {
					return core.Text{Content: tr.GraphQLNoResults(), Style: core.Style{Padding: core.All(8), Color: core.ColorTextMuted}}
				}}
			}
			response := result.response
			title, color := result.message, "danger"
			if title == "" {
				size := httpResponseSize(tr, response.Size)
				title = tr.GraphQLResultDetails(filepath.Base(result.path), response.Elapsed.Round(time.Millisecond).String(), size)
				if result.errors > 0 {
					title += " · " + tr.GraphQLResponseErrors(strconv.Itoa(result.errors))
				} else {
					color = httpStatusRole(response.StatusCode)
				}
			}
			return core.View{TestID: "graphql-result", Style: fill, Children: []core.Node{
				core.View{Style: row.Merge(core.Style{Gap: 6, Padding: core.Symmetric(2, 6)}), Children: []core.Node{
					core.View{Style: fill, Tooltip: core.Text{Content: result.endpoint}, Children: []core.Node{
						core.Text{TestID: "graphql-result-summary", Content: title, MaxLines: 1, Style: core.Style{Color: core.ThemeColor(color)}},
					}},
					iconButton(cx, "graphql-result.source", tr.OpenRequestSource, icons.FileCode, 24, func() {
						w.openEditor(tree.root, result.path, editorOpening{position: &result.at})
					}),
				}},
				codeditor.Editor{TestID: "graphql-result-body", Label: tr.GraphQLQueryResult(), DefaultValue: result.body, ReadOnly: true,
					Language: "json", NoActiveLine: true, NoFolding: true, ScrollBeyondLastLine: -1,
					FontFamily: codeFont, FontSize: bodySize, LineHeight: codeLine, Style: fill},
			}}
		}),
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
