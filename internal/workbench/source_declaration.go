package workbench

import (
	"path/filepath"

	"github.com/nsgo-dev/nsgo/base/editor"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) goEditorDeclaration(tab *buffer, location editor.DefinitionRequest) {
	tree := w.project.Get()
	if tree == nil || w.openDialog.Get() != "" || tab.composing.Get() {
		return
	}
	hover := location.Trigger == editor.DefinitionHover
	if !hover {
		if w.active.Get() != tab {
			if tab.group.active.Get() != tab {
				return
			}
			w.activateTab(tab, false)
		}
		w.request++
	} else if tab != w.active.Get() {
		return
	}
	req, version := w.request, tab.version.Get()
	hoverSeq := uint64(0)
	if hover {
		tab.definitionLinkSeq++
		hoverSeq = tab.definitionLinkSeq
	}
	path, text := tab.path.Get(), tab.text
	folder, relative := tab.disk.Folder(), tab.disk.Path
	var drafts map[string]string
	var schema *workspace.GraphQLSchema
	if isHTTPRequestFile(path) {
		drafts = w.draftOverlays()
	} else {
		schema = tree.graphql.schema(path)
	}
	go func() {
		at := workspace.Position(location.Position)
		var origin workspace.SourceLocation
		var matches []workspace.SourceLocation
		if isHTTPRequestFile(path) {
			origin, matches = folder.HTTPDefinitions(tree.ctx, relative, text, at, drafts)
			if folder.Path != tree.root.Path {
				for i := range matches {
					matches[i].Path = filepath.Join(folder.Path, matches[i].Path)
				}
				if len(matches) == 0 {
					origin, matches = tree.root.HTTPDefinitions(tree.ctx, relative, text, at, drafts)
				}
			}
		} else {
			from, target := schema.Definition(path, text, at)
			origin = from
			if target.Path != "" {
				matches = []workspace.SourceLocation{target}
			}
		}
		w.cx.Post(func() {
			if w.request != req || w.project.Get() != tree || w.active.Get() != tab || tab.path.Get() != path ||
				tab.version.Get() != version || w.openDialog.Get() != "" || tab.composing.Get() {
				return
			}
			if workspace.IsGraphQLFile(path) && schema != tree.graphql.schema(path) {
				return
			}
			if hover {
				if len(matches) > 0 {
					w.presentDefinitionLink(tab, location.ID, hoverSeq, editor.Range{Start: editor.Position(origin.Start), End: editor.Position(origin.End)})
				}
				return
			}
			if location.Trigger != editor.DefinitionPress && tab.caret.Get() != location.Position {
				return
			}
			switch len(matches) {
			case 0:
				w.showStatusMessage(locales.NoGoDeclaration(w.cx))
			case 1:
				w.openSourceLocation(tree, matches[0])
			default:
				w.showSourceLocations(tree, matches)
			}
		})
	}()
}
