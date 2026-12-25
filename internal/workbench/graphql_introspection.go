package workbench

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	graphqlIntrospectID = "graphql.introspect"
	graphqlOpenSchemaID = "graphql.openIntrospectionSchema"
)

func (w *workbench) graphqlConfigEndpoints(b *buffer) []workspace.GraphQLEndpoint {
	path := b.path.Get()
	if !workspace.IsGraphQLConfig(path) {
		return nil
	}
	if tree := w.bufferProjectTree(b); tree != nil {
		if schema := tree.graphql.schema(path); schema != nil && schema.Config == path {
			return schema.Endpoints
		}
	}
	return nil
}

func (w *workbench) graphqlIntrospectionActions(editorRequired func(locales.Messages) string) actionCatalog {
	schemaRequired := func(tr locales.Messages) string {
		if why := editorRequired(tr); why != "" {
			return why
		}
		path := w.active.Get().path.Get()
		if !workspace.IsGraphQLFile(path) && !workspace.IsGraphQLConfig(path) {
			return tr.RequiresGraphQLFile()
		}
		if w.project.Get().graphql.schema(path) == nil {
			return tr.GraphQLNoConfiguration()
		}
		return ""
	}
	return actionCatalog{
		{id: graphqlIntrospectID, label: locales.Messages.GraphQLRerunIntrospection, menu: locales.Messages.ToolsMenu,
			reason: func(tr locales.Messages) string {
				if why := schemaRequired(tr); why != "" {
					return why
				}
				if _, ok := w.project.Get().graphql.endpoint(w.active.Get().path.Get()); !ok {
					return tr.GraphQLNoEndpoints()
				}
				return ""
			}, run: func() { w.introspectGraphQL(w.active.Get(), "") }},
		{id: graphqlOpenSchemaID, label: locales.Messages.GraphQLOpenIntrospectionSchema, menu: locales.Messages.ToolsMenu,
			reason: schemaRequired, run: w.openGraphQLIntrospectionSchema},
	}
}

func (w *workbench) openGraphQLIntrospectionSchema() {
	tree := w.project.Get()
	target, err := tree.graphql.schema(w.active.Get().path.Get()).IntrospectionTarget()
	if err != nil {
		w.showWorkbenchError("", locales.GraphQLFailed(w.cx, w.reason(err)))
		return
	}
	w.openFile(tree.root, target, false)
}

func (w *workbench) introspectGraphQL(source *buffer, name string) {
	tree := w.project.Get()
	if tree == nil || tree.tools == nil {
		return
	}
	if tree == nil || source.composing.Get() {
		return
	}
	g, path := tree.graphql, source.path.Get()
	schema := g.schema(path)
	if schema == nil {
		return
	}
	endpoint, ok := g.endpoint(path)
	if !ok {
		return
	}
	if name == "" {
		name = g.lastIntrospection[schema.Config]
	}
	for _, candidate := range schema.Endpoints {
		if candidate.Name == name {
			endpoint = candidate
			break
		}
	}
	resolved, missing := endpoint.Resolve(w.graphQLEnvironment.Get()[filepath.Join(tree.root.Path, schema.Config)])
	if len(missing) > 0 {
		w.openGraphQLEnvironment(tree, schema.Config, schema.Variables, func() {
			if w.project.Get() == tree && w.active.Get() == source && source.path.Get() == path {
				w.introspectGraphQL(source, endpoint.Name)
			}
		})
		return
	}
	target, err := schema.IntrospectionTarget()
	if err != nil {
		w.showWorkbenchError("", locales.GraphQLFailed(w.cx, w.reason(err)))
		return
	}
	var draft *document
	for _, tab := range w.allTabs() {
		if tab.path.Get() == target {
			draft = tab.document
			break
		}
	}
	var version uint64
	if draft != nil {
		version = draft.version.Get()
	}
	if running := g.running.Get(); running != nil {
		running.cancel()
	}
	ctx, stop := context.WithCancel(tree.tools)
	run := &requestRun{cancel: stop}
	g.running.Set(run)
	g.lastIntrospection[schema.Config] = endpoint.Name
	g.used.Set(true)
	g.runMessage.Set(locales.GraphQLIntrospecting(w.cx))
	g.queryTab.Set(false)
	tree.docks.show(graphqlPaneID)
	send := w.httpRequestSender()
	go func() {
		defer stop()
		before, err := tree.root.OpenDocument(target)
		if errors.Is(err, fs.ErrNotExist) {
			err = nil
		}
		var sdl string
		if err == nil {
			sdl, err = requestGraphQLSchema(ctx, resolved, send)
		}
		created := false
		if err == nil && ctx.Err() == nil {
			if before == nil {
				_, err = tree.root.CreateTextFile(filepath.Dir(target), filepath.Base(target), sdl, 0644)
				created = err == nil
				if errors.Is(err, fs.ErrExist) {
					err = workspace.ErrChanged
				}
			} else {
				current, readErr := tree.root.OpenDocument(target)
				err = readErr
				if err == nil && !before.SameDiskVersion(current) {
					err = workspace.ErrChanged
				}
			}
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
			case err != nil:
				g.runMessage.Set(locales.GraphQLFailed(w.cx, w.reason(err)))
			case created:
				tree.read(filepath.Dir(target))
				g.runMessage.Set(locales.GraphQLSchemaUpdated(w.cx, target))
				w.openFile(tree.root, target, false)
			default:
				g.runMessage.Set("")
				w.replaceIntrospectionDraft(tree, before, draft, version, sdl, endpoint.Name)
			}
		})
	}()
}

func requestGraphQLSchema(ctx context.Context, endpoint workspace.GraphQLEndpoint, send func(context.Context, workspace.HTTPRequest) (workspace.HTTPResponse, error)) (string, error) {
	request, err := endpoint.Request(workspace.GraphQLIntrospectionQuery, "")
	if err != nil {
		return "", err
	}
	response, err := send(ctx, request)
	if err != nil {
		return "", err
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return "", fmt.Errorf("schema endpoint returned %s", response.Status)
	}
	if response.Truncated {
		return "", errors.New("introspection response is too large")
	}
	return workspace.GraphQLIntrospectionSDL(response.Body)
}

func (w *workbench) replaceIntrospectionDraft(tree *projectTree, disk *workspace.Document, draft *document, version uint64, text, endpoint string) {
	path := disk.Path
	w.openEditor(tree.root, path, editorOpening{onReady: func(tab *buffer) {
		unchanged := func() bool {
			return w.project.Get() == tree && tab.path.Get() == path && !tab.saving.Get() && !tab.composing.Get() &&
				disk.SameDiskVersion(tab.disk) && (draft != nil && tab.document == draft && tab.version.Get() == version ||
				draft == nil && !tab.dirty.Get())
		}
		apply := func() {
			if !unchanged() {
				tree.graphql.runMessage.Set(locales.GraphQLFailed(w.cx, w.reason(workspace.ErrChanged)))
				return
			}
			if tab.text != text {
				tab.ref.Edit([]editor.Edit{editorReplacement(tab.text, text)})
			}
			tree.graphql.runMessage.Set(locales.GraphQLSchemaUpdated(w.cx, path))
		}
		if !unchanged() {
			tree.graphql.runMessage.Set(locales.GraphQLFailed(w.cx, w.reason(workspace.ErrChanged)))
			return
		}
		if !tab.dirty.Get() && strings.HasPrefix(tab.text, workspace.GraphQLGeneratedHeader) {
			apply()
			return
		}
		tr := locales.For(w.cx)
		w.confirming = true
		w.openAlertDialog(core.AlertConfig{
			Title: tr.GraphQLGetSchema(), Message: tr.GraphQLReplaceSchema(path, endpoint), Cancelable: true,
			Actions: []core.AlertAction{{Label: tr.Cancel(), Role: core.AlertCancel}, {Label: tr.ReplaceText(), Role: core.AlertDestructive}},
		}, func(choice int) {
			w.confirming = false
			if choice == 1 {
				apply()
			}
			w.focusActiveEditor()
		})
	}})
}
