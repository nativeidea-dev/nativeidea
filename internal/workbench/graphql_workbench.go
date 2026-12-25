package workbench

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	graphqlPaneID       = "graphql"
	graphqlShowID       = "graphql.showToolWindow"
	graphqlAddConfigID  = "graphql.addConfiguration"
	graphqlOpenConfigID = "graphql.editConfiguration"
	graphqlRefreshID    = "graphql.restartDiscovery"
	graphqlEnvID        = "graphql.environment"
	graphqlRunID        = "graphql.runQuery"
	graphqlStopID       = "graphql.cancel"
)

type graphqlResult struct {
	path, endpoint, body, message string
	at                            editor.Position
	response                      workspace.HTTPResponse
	errors                        int
}

type graphqlVariables struct {
	shown bool
	text  string
}

type graphqlWorkbench struct {
	used, discovering, queryTab *core.Signal[bool]
	reload                      *core.Signal[uint64]

	schemas                      *core.Signal[[]workspace.GraphQLSchema]
	expanded                     *core.Signal[[]string]
	endpoints                    *core.Signal[map[string]string]
	variables                    *core.Signal[map[string]graphqlVariables]
	result                       *core.Signal[*graphqlResult]
	running                      *core.Signal[*requestRun]
	discoveryMessage, runMessage *core.Signal[string]
	treeRef                      base.TreeRef
	lastIntrospection            map[string]string
}

func newGraphQLWorkbench(cx *core.Scope) *graphqlWorkbench {
	return &graphqlWorkbench{
		used: core.NewSignal(cx, false), discovering: core.NewSignal(cx, false), queryTab: core.NewSignal(cx, false),
		reload:    core.NewSignal(cx, uint64(0)),
		schemas:   core.NewSignalFunc(cx, []workspace.GraphQLSchema(nil), nil),
		expanded:  core.NewSignalFunc(cx, []string(nil), slices.Equal),
		endpoints: core.NewSignalFunc(cx, map[string]string{}, nil),
		variables: core.NewSignalFunc(cx, map[string]graphqlVariables{}, nil),
		result:    core.NewSignal(cx, (*graphqlResult)(nil)), running: core.NewSignal(cx, (*requestRun)(nil)),
		discoveryMessage: core.NewSignal(cx, ""), runMessage: core.NewSignal(cx, ""),
		lastIntrospection: make(map[string]string),
	}
}

func (g *graphqlWorkbench) schema(path string) *workspace.GraphQLSchema {
	return workspace.GraphQLSchemaFor(g.schemas.Get(), path)
}

func (g *graphqlWorkbench) endpoint(path string) (workspace.GraphQLEndpoint, bool) {
	schema := g.schema(path)
	if schema == nil || len(schema.Endpoints) == 0 {
		return workspace.GraphQLEndpoint{}, false
	}
	name := g.endpoints.Get()[schema.Config]
	for _, endpoint := range schema.Endpoints {
		if endpoint.Name == name {
			return endpoint, true
		}
	}
	return schema.Endpoints[0], true
}

func (g *graphqlWorkbench) changeVariables(path string, change func(graphqlVariables) graphqlVariables) {
	values := maps.Clone(g.variables.Get())
	values[path] = change(values[path])
	g.variables.Set(values)
}

func (w *workbench) graphqlActions(projectRequired, editorRequired func(locales.Messages) string) actionCatalog {
	fileRequired := func(tr locales.Messages) string {
		if why := editorRequired(tr); why != "" {
			return why
		}
		if !workspace.IsGraphQLFile(w.active.Get().path.Get()) {
			return tr.RequiresGraphQLFile()
		}
		return ""
	}
	return actionCatalog{
		{id: graphqlShowID, label: locales.Messages.GraphQLTool, menu: locales.Messages.ToolsMenu, reason: projectRequired, run: w.toggleGraphQL},
		{id: graphqlAddConfigID, label: locales.Messages.GraphQLAddConfiguration, menu: locales.Messages.ToolsMenu,
			reason: projectRequired, run: func() { w.openGraphQLConfig(true) }},
		{id: graphqlOpenConfigID, label: locales.Messages.GraphQLOpenConfiguration, menu: locales.Messages.ToolsMenu,
			reason: projectRequired, run: func() { w.openGraphQLConfig(false) }},
		{id: graphqlRefreshID, label: locales.Messages.GraphQLRestartDiscovery, menu: locales.Messages.ToolsMenu,
			reason: projectRequired, run: func() { w.project.Get().graphql.reload.Update(func(n uint64) uint64 { return n + 1 }) }},
		{id: graphqlRunID, label: locales.Messages.GraphQLExecute, menu: locales.Messages.RunMenu, shortcut: "mod+enter",
			keyWhen: core.KeyAlways, editorOnly: true, reason: func(tr locales.Messages) string {
				if why := fileRequired(tr); why != "" {
					return why
				}
				if _, ok := w.project.Get().graphql.endpoint(w.active.Get().path.Get()); !ok {
					return tr.GraphQLNoEndpoints()
				}
				return ""
			}, run: func() { w.runGraphQL(w.active.Get()) }},
		{id: graphqlStopID, label: locales.Messages.StopHTTPRequest, menu: locales.Messages.RunMenu,
			reason: func(tr locales.Messages) string {
				if why := projectRequired(tr); why != "" {
					return why
				}
				if w.project.Get().graphql.running.Get() == nil {
					return tr.NoHTTPRequestRunning()
				}
				return ""
			}, run: func() { w.project.Get().graphql.running.Get().cancel() }},
	}
}

func (w *workbench) toggleGraphQL() {
	tree := w.project.Get()
	g := tree.graphql
	if w.hideFocusedDock(tree, graphqlPaneID) {
		return
	}
	g.used.Set(true)
	tree.docks.show(graphqlPaneID)
	w.cx.Post(g.treeRef.Focus)
}

func (w *workbench) watchGraphQL(cx *core.Scope, tree *projectTree) {
	g := tree.graphql
	activeBuf := w.activeBufferFor(cx, tree)
	cx.Effect(func() {
		b := activeBuf.Get()
		active := b != nil && (workspace.IsGraphQLFile(b.path.Get()) || workspace.IsGraphQLConfig(b.path.Get()))
		if !g.used.Get() && g.reload.Get() == 0 && !active {
			g.discovering.Set(false)
			return
		}
		g.reload.Get()
		tree.revision.Get()
		drafts := make(map[string]string)
		for _, tab := range w.projectTreeBuffers(tree) {
			path := tab.path.Get()
			if tab.disk != nil && !tab.disk.ReadOnly && (workspace.IsGraphQLConfig(path) || workspace.IsGraphQLFile(path)) {
				tab.version.Get()
				drafts[path] = tab.text
			}
		}
		ctx := cx.Context()
		g.discovering.Set(true)
		go func() {
			timer := time.NewTimer(150 * time.Millisecond)
			defer timer.Stop()
			select {
			case <-timer.C:
			case <-ctx.Done():
				return
			}
			schemas, err := tree.root.DiscoverGraphQL(ctx, drafts)
			cx.Post(func() {
				if ctx.Err() != nil {
					return
				}
				g.discovering.Set(false)
				if err != nil {
					g.discoveryMessage.Set(locales.GraphQLFailed(cx, w.reason(err)))
					return
				}
				previous := g.schemas.Get()
				expanded := slices.Clone(g.expanded.Get())
				for _, schema := range schemas {
					if !slices.ContainsFunc(previous, func(s workspace.GraphQLSchema) bool { return s.Config == schema.Config }) {
						id := graphqlSchemaID(schema)
						expanded = append(expanded, id, id+"/files", id+"/errors", id+"/endpoints")
					}
				}
				g.expanded.Set(expanded)
				g.discoveryMessage.Set("")
				g.schemas.Set(schemas)
			})
		}()
	})
}

func (w *workbench) openGraphQLConfig(create bool) {
	tree := w.project.Get()
	path := ""
	if b := w.active.Get(); b != nil && !create {
		path = b.path.Get()
	}
	drafts := w.draftOverlays()
	go func() {
		schemas, err := tree.root.DiscoverGraphQL(tree.ctx, drafts)
		config := ""
		if err == nil {
			if schema := workspace.GraphQLSchemaFor(schemas, path); schema != nil {
				config = schema.Config
			}
			if config == "" {
				for _, schema := range schemas {
					if config = schema.Config; config != "" {
						break
					}
				}
			}
		}
		created := err == nil && config == "" && create && tree.ctx.Err() == nil
		if created {
			config, err = tree.root.CreateTextFile(".", workspace.GraphQLConfigName, workspace.GraphQLConfigTemplate, 0644)
			if errors.Is(err, fs.ErrExist) {
				err = nil
			}
		}
		w.cx.Post(func() {
			if w.project.Get() != tree {
				return
			}
			if err != nil {
				w.showWorkbenchError("", locales.GraphQLFailed(w.cx, w.reason(err)))
			} else if config != "" {
				if created {
					tree.read(".")
					tree.graphql.reload.Update(func(n uint64) uint64 { return n + 1 })
				}
				w.openFile(tree.root, config, false)
			} else {
				w.showStatusMessage(locales.GraphQLNoConfiguration(w.cx))
			}
		})
	}()
}

func (w *workbench) runGraphQL(b *buffer) {
	tree := w.project.Get()
	if tree == nil || tree.tools == nil {
		return
	}
	g := tree.graphql
	path := b.path.Get()
	endpoint, ok := g.endpoint(path)
	if !ok {
		return
	}
	config := g.schema(path).Config
	values := w.graphQLEnvironment.Get()[filepath.Join(tree.root.Path, config)]
	resolved, missing := endpoint.Resolve(values)
	if len(missing) > 0 {
		version, selections := b.version.Get(), b.ref.Selections()
		w.openGraphQLEnvironment(tree, config, g.schema(path).Variables, func() {
			if w.project.Get() == tree && b == w.active.Get() && b.version.Get() == version && slices.Equal(b.ref.Selections(), selections) {
				w.runGraphQL(b)
			}
		})
		return
	}
	if running := g.running.Get(); running != nil {
		running.cancel()
	}
	ctx, stop := context.WithCancel(tree.tools)
	run := &requestRun{cancel: stop}
	selection := editorSelection(b)
	text, variables := b.text, g.variables.Get()[path].text
	send := w.httpRequestSender()
	version, view := b.version.Get(), b.viewChanged.Get()
	g.used.Set(true)
	g.queryTab.Set(true)
	g.running.Set(run)
	g.runMessage.Set(locales.GraphQLRunning(w.cx))
	tree.docks.show(graphqlPaneID)
	go func() {
		defer stop()
		query := workspace.GraphQLQueryAt(text, workspace.Position(selection.Start), workspace.Position(selection.End))
		request, err := resolved.Request(query.Text, variables)
		result := &graphqlResult{path: path, endpoint: endpoint.Name + " - " + endpoint.URL, at: selection.Start}
		if err == nil && strings.TrimSpace(query.Text) != "" {
			result.response, err = send(ctx, request)
			result.errors = workspace.GraphQLResponseErrors(result.response.Body)
			result.body = result.response.FormattedBody()
		}
		cancelled := ctx.Err() != nil
		w.cx.Post(func() {
			if w.project.Get() != tree || g.running.Get() != run {
				return
			}
			g.running.Set(nil)
			switch {
			case cancelled:
				g.runMessage.Set(locales.HttpStopped(w.cx))
			case query.Text == "":
				g.runMessage.Set(locales.GraphQLEmptyQuery(w.cx))
			default:
				g.runMessage.Set("")
				if err != nil {
					result.message, result.body = locales.GraphQLFailed(w.cx, w.reason(err)), w.reason(err)
				}
				g.result.Set(result)
				if b.version.Get() == version && b.viewChanged.Get() == view {
					b.graphqlSent.Set(query.Ranges)
				}
			}
		})
	}()
}

func (w *workbench) graphqlSentDecorations(cx *core.Scope, b *buffer) []editor.Decoration {
	ranges := b.graphqlSent.Get()
	if len(ranges) == 0 {
		return nil
	}
	index := workspace.IndexText(b.text)
	var decorations []editor.Decoration
	last := 0
	plain := core.Style{Color: cx.Palette().TextMuted}
	mark := func(end int) {
		if end > last {
			decorations = append(decorations, editor.Decoration{Range: editor.Range{
				Start: editor.Position(index.Position(last)), End: editor.Position(index.Position(end)),
			}, Style: plain})
		}
	}
	for _, span := range ranges {
		mark(span.Start)
		last = span.End
	}
	mark(len(index.Text))
	return decorations
}

func (w *workbench) graphqlDiagnostics(b *buffer) []editor.Diagnostic {
	path := b.path.Get()
	if !workspace.IsGraphQLFile(path) && !workspace.IsGraphQLConfig(path) {
		return nil
	}
	tree := w.bufferProjectTree(b)
	if tree == nil {
		return nil
	}
	schema := tree.graphql.schema(path)
	if schema == nil {
		return nil
	}
	var diagnostics []editor.Diagnostic
	for _, problem := range schema.Problems {
		if problem.Path == path {
			at := editor.Position(problem.At)
			diagnostics = append(diagnostics, editor.Diagnostic{Range: editor.Range{Start: at, End: editor.Position{Line: at.Line, Column: at.Column + 1}},
				Severity: editor.SeverityError, Message: problem.Message, Source: "GraphQL"})
		}
	}
	return w.filteredInspectionsFor(tree, "syntax", diagnostics)
}

func (w *workbench) graphqlComplete(b *buffer, request editor.CompletionRequest) {
	tree := w.project.Get()
	if tree == nil || w.active.Get() != b || b.composing.Get() || w.openDialog.Get() != "" {
		return
	}
	path, text, version := b.path.Get(), b.text, b.version.Get()
	sequence, prefs, enabled := w.beginCompletion(b, request)
	if !enabled {
		return
	}
	liveTemplates := w.liveTemplateCompletionItems(b, request)
	schema := tree.graphql.schema(path)
	if schema == nil {
		w.showCompletions(b, request, sequence, prefs, liveTemplates)
		return
	}
	go func() {
		word, fields := schema.CompleteFields(path, text, workspace.Position(request.Position))
		items := make([]editor.CompletionItem, 0, len(fields))
		span := editor.Range{Start: editor.Position(word.Start), End: editor.Position(word.End)}
		for _, field := range fields {
			items = append(items, editor.CompletionItem{Label: field.Name, Detail: field.Type, Range: &span,
				Kind: "field", Documentation: field.Documentation})
		}
		w.cx.Post(func() {
			if w.project.Get() == tree && w.active.Get() == b && b.version.Get() == version && b.path.Get() == path &&
				tree.graphql.schema(path) == schema && w.openDialog.Get() == "" && !b.composing.Get() {
				w.showCompletions(b, request, sequence, prefs, append(items, liveTemplates...))
			}
		})
	}()
}
