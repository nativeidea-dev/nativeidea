package workbench

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/nativeidea-dev/nativeidea-plugin-sdk/pkg/pluginapi"
	"github.com/nativeidea-dev/nativeidea/internal/gols"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/lsp"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const goIntentionsID = "code.showIntentions"

func (w *workbench) goIntentions() {
	tree, tab := w.project.Get(), w.active.Get()
	if tab == nil {
		return
	}
	if tree != nil && w.usesUnifiedLSP(tree, tab) && !tab.isReadOnly() {
		if tree.tools != nil || len(w.matchingPluginCodeActionProviders(tab.fileType, nil)) > 0 {
			w.lspIntentions(tree, tab)
			return
		}
	}
	selection := editorSelection(tab)
	pluginProviders := w.matchingPluginCodeActionProviders(tab.fileType, nil)
	if tree == nil || tree.tools == nil || !goFile(tab.path.Get()) || tab.isReadOnly() {
		if len(pluginProviders) == 0 || tab.isReadOnly() {
			w.showGoIntentionMenu(tree, tab, selection, nil, nil)
			return
		}
		menu := w.activePopupMenu()
		var generation uint64
		if menu != nil {
			menu.generation++
			generation = menu.generation
		}
		version := tab.version.Get()
		pluginReq := pluginapi.CodeActionProviderRequest{
			Phase:      pluginapi.CodeActionPhaseProvide,
			Path:       filepath.ToSlash(bufferPluginPath(tab)),
			LanguageID: tab.fileType,
			Version:    version,
			Range: pluginapi.EditorRange{
				Start: pluginapi.EditorPosition{Line: selection.Start.Line, Column: selection.Start.Column},
				End:   pluginapi.EditorPosition{Line: selection.End.Line, Column: selection.End.Column},
			},
			Text:        tab.text,
			Diagnostics: w.pluginDiagnosticsInRange(tab, selection),
		}
		parentCtx := context.Background()
		if tree != nil {
			parentCtx = tree.ctx
		}
		stale := func() bool {
			return w.disposed || w.project.Get() != tree || w.active.Get() != tab || tab.version.Get() != version ||
				w.openDialog.Get() != "" || w.settings != nil || editorSelection(tab) != selection || (menu != nil && menu.generation != generation)
		}
		go func() {
			ctx, cancel := context.WithTimeout(parentCtx, 5*time.Second)
			defer cancel()
			pluginActions := invokePluginCodeActionProviders(ctx, w.cx, false, stale, pluginProviders, pluginReq, nil)
			w.cx.Post(func() {
				if stale() {
					return
				}
				w.showGoIntentionMenu(tree, tab, selection, nil, pluginActions)
			})
		}()
		return
	}
	menu := popupMenuKey.Use(w.cx)
	menu.generation++
	generation := menu.generation
	lookup := w.goIntentionLookup(tab, selection)
	version := tab.version.Get()
	var pluginReq pluginapi.CodeActionProviderRequest
	if len(pluginProviders) > 0 {
		pluginReq = pluginapi.CodeActionProviderRequest{
			Phase:      pluginapi.CodeActionPhaseProvide,
			Path:       filepath.ToSlash(tab.path.Get()),
			LanguageID: tab.fileType,
			Version:    version,
			Range: pluginapi.EditorRange{
				Start: pluginapi.EditorPosition{Line: selection.Start.Line, Column: selection.Start.Column},
				End:   pluginapi.EditorPosition{Line: selection.End.Line, Column: selection.End.Column},
			},
			Text:        tab.text,
			Diagnostics: w.pluginDiagnosticsInRange(tab, selection),
		}
	}
	goStale := func() bool {
		return w.disposed || w.project.Get() != tree || w.active.Get() != tab || tab.version.Get() != version ||
			w.openDialog.Get() != "" || w.settings != nil || editorSelection(tab) != selection || menu.generation != generation
	}
	type goAndPluginActions struct {
		goActions     []gols.CodeAction
		pluginActions []resolvedPluginCodeAction
	}
	withGoDocument(w, tab, func(client *gols.Client, ctx context.Context, path string) (goAndPluginActions, error) {
		var res goAndPluginActions
		if len(pluginProviders) > 0 {
			pCtx, pCancel := context.WithTimeout(ctx, 5*time.Second)
			res.pluginActions = invokePluginCodeActionProviders(pCtx, w.cx, false, goStale, pluginProviders, pluginReq, nil)
			pCancel()
		}
		actions, err := lookup(client, ctx, path)
		res.goActions = actions
		if err != nil && len(res.pluginActions) > 0 {
			return res, nil
		}
		return res, err
	}, func(res goAndPluginActions, err error) {
		tr := locales.For(w.cx)
		if w.openDialog.Get() != "" || w.settings != nil || editorSelection(tab) != selection || menu.generation != generation {
			return
		}
		if err != nil {
			if _, found := w.spellingAtCaret(tab); found {
				w.showGoIntentionMenu(tree, tab, selection, nil, nil)
				return
			}
			w.showWorkbenchError("", w.goLanguageError(tr, err))
			return
		}
		w.showGoIntentionMenu(tree, tab, selection, res.goActions, res.pluginActions)
	})
}

func (w *workbench) goIntentionLookup(tab *buffer, selection editor.Range) func(*gols.Client, context.Context, string) ([]gols.CodeAction, error) {
	var diagnostics []gols.Diagnostic
	position := func(p editor.Position) gols.Position { return gols.Position{Line: p.Line, Character: p.Column} }
	for _, d := range w.editorProblems(tab) {
		if comparePosition(d.Range.End, selection.Start) < 0 || comparePosition(d.Range.Start, selection.End) > 0 {
			continue
		}
		var code json.RawMessage
		if d.Code != "" {
			code = json.RawMessage(d.Code)
		}
		diagnostics = append(diagnostics, gols.Diagnostic{Range: gols.Range{Start: position(d.Range.Start), End: position(d.Range.End)},
			Severity: int(d.Severity) + 1, Source: d.Source, Message: d.Message, Code: code})
	}
	return func(client *gols.Client, ctx context.Context, path string) ([]gols.CodeAction, error) {
		return client.CodeActions(ctx, path, workspace.Position(selection.Start), workspace.Position(selection.End), diagnostics)
	}
}

func (w *workbench) showGoIntentionMenu(tree *projectTree, tab *buffer, selection editor.Range, actions []gols.CodeAction, pluginActions []resolvedPluginCodeAction) {
	tr := locales.For(w.cx)
	menu := w.spellingIntentionItems(tab)
	if docItem, ok := w.pythonDocstringIntentionItem(tab); ok {
		menu = append(menu, docItem)
	}
	menu = append(menu, w.pythonIntentionItems(tree, tab)...)
	version := tab.version.Get()
	for _, action := range actions {
		title := action.Title
		if title == "Organize Imports" {
			title = tr.OrganizeImports()
		}
		menu = append(menu, desktop.MenuItem{Label: title, OnSelect: func() {
			if w.project.Get() == tree && w.active.Get() == tab && tab.version.Get() == version {
				w.applyGoIntention(tree, tab, action)
			}
		}})
	}
	for _, item := range pluginActions {
		act := item
		menu = append(menu, desktop.MenuItem{Label: act.action.Title, OnSelect: func() {
			if w.project.Get() == tree && w.active.Get() == tab && tab.version.Get() == version {
				w.applyPluginCodeAction(tree, tab, act)
			}
		}})
	}
	if len(menu) == 0 {
		w.showStatusMessage(tr.NoContextActions())
		return
	}
	at := core.Point{X: 220, Y: 100}
	if box, ok := tab.ref.CaretBounds(); ok {
		bounds := box.Page
		at = core.Point{X: bounds.Origin.X, Y: bounds.Origin.Y + bounds.Size.Height}
	}
	showPopupMenu(w.cx, menu, at, func() { tab.ref.Focus() })
}

func (w *workbench) editorIntentionBulb(cx *core.Scope, tab *buffer) core.Node {
	actions := core.NewSignalFunc(cx, []gols.CodeAction(nil), nil)
	lspActions := core.NewSignalFunc(cx, []lsp.CodeAction(nil), nil)
	pluginActions := core.NewSignalFunc(cx, []resolvedPluginCodeAction(nil), nil)
	selection := core.NewMemo(cx, func() editor.Range {
		tab.caret.Get()
		tab.selectionRev.Get()
		return editorSelection(tab)
	})
	isActive := core.NewMemo(cx, func() bool { return w.active.Get() == tab })
	cx.Effect(func() {
		if len(actions.GetUntracked()) > 0 {
			actions.Set(nil)
		}
		if len(lspActions.GetUntracked()) > 0 {
			lspActions.Set(nil)
		}
		if len(pluginActions.GetUntracked()) > 0 {
			pluginActions.Set(nil)
		}
		if w.editorAppearancePreferences.Get().NoIntentionBulb || !tab.editorFocus.Get() || tab.composing.Get() ||
			!isActive.Get() || w.openDialog.Get() != "" || w.settings != nil {
			return
		}
		tree := w.project.Get()
		if tree == nil || tab.disk != nil && tab.disk.ReadOnly {
			return
		}
		if w.plugins != nil && w.plugins.ext != nil {
			w.plugins.ext.revision.Get()
		}
		pluginProviders := w.matchingPluginCodeActionProviders(tab.fileType, nil)
		if w.usesUnifiedLSP(tree, tab) && (tree.tools != nil || len(pluginProviders) > 0) {
			tab.version.Get()
			if tree.lsp != nil {
				tree.lsp.diagnostics.Get()
			}
			if len(pluginProviders) > 0 {
				if tree.problems.reports != nil {
					tree.problems.reports.Get()
				}
				if w.plugins != nil && w.plugins.editor != nil {
					w.plugins.editor.diagnosticsRev.Get()
				}
			}
			sel := selection.Get()
			version := tab.version.Get()
			path := tab.path.Get()
			lang := tab.fileType
			hasLSP := tree.tools != nil && tree.trusted.Get()
			ctx, cancel := context.WithCancel(cx.Context())
			cx.Cleanup(cancel)
			bulbStale := func() bool {
				return ctx.Err() != nil || w.disposed || w.project.Get() != tree || w.active.Get() != tab || tab.version.Get() != version || !tab.editorFocus.Get() || w.settings != nil
			}
			cx.AfterFunc(400*time.Millisecond, func() {
				if bulbStale() {
					return
				}
				var (
					uri   string
					snaps []lspDocSnapshot
					diags []lsp.Diagnostic
				)
				if hasLSP {
					uri = w.lspDocumentURI(tree, path)
					snaps = w.lspSnapshotsForLanguage(tree, lang)
					diags = w.lspDiagnosticsForRange(tree, tab, sel)
				}
				lspRange := lsp.Range{
					Start: lsp.Position{Line: sel.Start.Line, Character: sel.Start.Column},
					End:   lsp.Position{Line: sel.End.Line, Character: sel.End.Column},
				}
				var pluginReq pluginapi.CodeActionProviderRequest
				if len(pluginProviders) > 0 {
					pluginReq = pluginapi.CodeActionProviderRequest{
						Phase:      pluginapi.CodeActionPhaseProvide,
						Path:       filepath.ToSlash(path),
						LanguageID: lang,
						Version:    version,
						Range: pluginapi.EditorRange{
							Start: pluginapi.EditorPosition{Line: sel.Start.Line, Column: sel.Start.Column},
							End:   pluginapi.EditorPosition{Line: sel.End.Line, Column: sel.End.Column},
						},
						Text:        tab.text,
						Diagnostics: w.pluginDiagnosticsInRange(tab, sel),
					}
				}
				go func() {
					reqCtx, reqCancel := context.WithTimeout(ctx, 10*time.Second)
					defer reqCancel()
					var found []lsp.CodeAction
					if hasLSP && syncLSPSnapshots(reqCtx, tree.lsp.router, snaps) == nil {
						if res, err := tree.lsp.router.CodeAction(reqCtx, uri, lang, version, lspRange, diags); err == nil {
							found = res
						}
					}
					var pFound []resolvedPluginCodeAction
					if len(pluginProviders) > 0 && reqCtx.Err() == nil {
						pCtx, pCancel := context.WithTimeout(reqCtx, 5*time.Second)
						pFound = invokePluginCodeActionProviders(pCtx, w.cx, false, bulbStale, pluginProviders, pluginReq, nil)
						pCancel()
					}
					if (len(found) == 0 && len(pFound) == 0) || ctx.Err() != nil {
						return
					}
					cx.Post(func() {
						if bulbStale() {
							return
						}
						lspActions.Set(found)
						pluginActions.Set(pFound)
					})
				}()
			})
			return
		}
		if len(pluginProviders) > 0 && (!goFile(tab.path.Get()) || tree.tools == nil || tree.goService.Get() == nil) {
			tab.version.Get()
			if tree.problems.reports != nil {
				tree.problems.reports.Get()
			}
			if tree.lsp != nil {
				tree.lsp.diagnostics.Get()
			}
			if w.plugins != nil && w.plugins.editor != nil {
				w.plugins.editor.diagnosticsRev.Get()
			}
			sel := selection.Get()
			version := tab.version.Get()
			ctx, cancel := context.WithCancel(cx.Context())
			cx.Cleanup(cancel)
			bulbStale := func() bool {
				return ctx.Err() != nil || w.disposed || w.project.Get() != tree || w.active.Get() != tab || tab.version.Get() != version || !tab.editorFocus.Get() || w.settings != nil
			}
			cx.AfterFunc(400*time.Millisecond, func() {
				if bulbStale() {
					return
				}
				pluginReq := pluginapi.CodeActionProviderRequest{
					Phase:      pluginapi.CodeActionPhaseProvide,
					Path:       filepath.ToSlash(tab.path.Get()),
					LanguageID: tab.fileType,
					Version:    version,
					Range: pluginapi.EditorRange{
						Start: pluginapi.EditorPosition{Line: sel.Start.Line, Column: sel.Start.Column},
						End:   pluginapi.EditorPosition{Line: sel.End.Line, Column: sel.End.Column},
					},
					Text:        tab.text,
					Diagnostics: w.pluginDiagnosticsInRange(tab, sel),
				}
				go func() {
					reqCtx, reqCancel := context.WithTimeout(ctx, 5*time.Second)
					defer reqCancel()
					pFound := invokePluginCodeActionProviders(reqCtx, w.cx, false, bulbStale, pluginProviders, pluginReq, nil)
					if len(pFound) == 0 || ctx.Err() != nil {
						return
					}
					cx.Post(func() {
						if bulbStale() {
							return
						}
						pluginActions.Set(pFound)
					})
				}()
			})
			return
		}
		if tree.tools == nil || !goFile(tab.path.Get()) || tree.goService.Get() == nil {
			return
		}
		tab.version.Get()
		if tree.problems.reports != nil {
			tree.problems.reports.Get()
		}
		if len(pluginProviders) > 0 && w.plugins != nil && w.plugins.editor != nil {
			w.plugins.editor.diagnosticsRev.Get()
		}
		sel := selection.Get()
		version := tab.version.Get()
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		goBulbStale := func() bool {
			return ctx.Err() != nil || w.disposed || w.project.Get() != tree || w.active.Get() != tab || tab.version.Get() != version || !tab.editorFocus.Get() || w.settings != nil
		}
		cx.AfterFunc(500*time.Millisecond, func() {
			if goBulbStale() {
				return
			}
			lookup := w.goIntentionLookup(tab, sel)
			editorGoLookup(cx, w, tab, ctx, lookup, func(found []gols.CodeAction) {
				hasIntention := slices.ContainsFunc(found, func(action gols.CodeAction) bool {
					return !strings.HasPrefix(action.Kind, "source.")
				})
				if hasIntention && tab.editorFocus.Get() && w.settings == nil {
					actions.Set(found)
				}
			})
			if len(pluginProviders) > 0 {
				goPluginReq := pluginapi.CodeActionProviderRequest{
					Phase:      pluginapi.CodeActionPhaseProvide,
					Path:       filepath.ToSlash(tab.path.Get()),
					LanguageID: tab.fileType,
					Version:    version,
					Range: pluginapi.EditorRange{
						Start: pluginapi.EditorPosition{Line: sel.Start.Line, Column: sel.Start.Column},
						End:   pluginapi.EditorPosition{Line: sel.End.Line, Column: sel.End.Column},
					},
					Text:        tab.text,
					Diagnostics: w.pluginDiagnosticsInRange(tab, sel),
				}
				go func() {
					pCtx, pCancel := context.WithTimeout(ctx, 5*time.Second)
					defer pCancel()
					pFound := invokePluginCodeActionProviders(pCtx, w.cx, false, goBulbStale, pluginProviders, goPluginReq, nil)
					if len(pFound) == 0 || ctx.Err() != nil {
						return
					}
					cx.Post(func() {
						if goBulbStale() {
							return
						}
						pluginActions.Set(pFound)
					})
				}()
			}
		})
	})
	position := func() (core.Point, bool) {
		tab.viewChanged.Get()
		caret, ok := tab.ref.CaretBounds()
		if !ok {
			return core.Point{}, false
		}
		top := caret.Frame.Origin.Y + (caret.Frame.Size.Height-18)/2
		start := editor.Position{Line: tab.caret.Get().Line}
		end := editor.Position{Line: start.Line, Column: 1}
		left := core.Points(8)
		if boxes := tab.ref.RangeBounds(editor.Range{Start: start, End: end}); len(boxes) > 0 {
			left = max(0, boxes[0].Frame.Origin.X+tab.ref.ScrollOffset().X-20)
		}
		return core.Point{X: left, Y: top}, top >= 0 && top+18 <= tab.editorFrame.Size.Height
	}
	tr := locales.For(cx)
	return core.Show{When: func() bool {
		if !tab.editorFocus.Get() || w.editorAppearancePreferences.Get().NoIntentionBulb ||
			w.settings != nil || w.openDialog.Get() != "" || tab.composing.Get() {
			return false
		}
		hasActions := len(actions.Get()) > 0 || len(lspActions.Get()) > 0 || len(pluginActions.Get()) > 0
		if !hasActions {
			_, spelling := w.spellingAtCaret(tab)
			if !spelling {
				return false
			}
		}
		_, onScreen := position()
		return onScreen
	}, Then: func(cx *core.Scope) core.Node {
		button := iconButton(cx, "editor-intention-bulb", tr.ShowContextActions, icons.IntentionBulb, 18, func() {
			if tree := w.project.Get(); w.active.Get() == tab && tab.editorFocus.Get() {
				if len(lspActions.Get()) > 0 {
					w.showLSPIntentionMenu(tree, tab, lspActions.Get(), pluginActions.Get())
				} else {
					w.showGoIntentionMenu(tree, tab, selection.Get(), actions.Get(), pluginActions.Get())
				}
			}
		})
		button.NoFocus = true
		button.Style = button.Style.Merge(core.Style{Position: core.Absolute, ZIndex: 3})
		button.StyleFunc = func() core.Style {
			at, _ := position()
			return hoverStyle(cx).Merge(core.Style{Top: core.Pt(at.Y), Left: core.Pt(at.X)})
		}
		button.Children = []core.Node{icons.ViewOf(func() icons.Name {
			_, spelling := w.spellingAtCaret(tab)
			if spelling ||
				slices.ContainsFunc(actions.Get(), func(action gols.CodeAction) bool { return strings.HasPrefix(action.Kind, "quickfix") }) ||
				slices.ContainsFunc(lspActions.Get(), func(action lsp.CodeAction) bool { return strings.HasPrefix(action.Kind, "quickfix") }) ||
				slices.ContainsFunc(pluginActions.Get(), func(item resolvedPluginCodeAction) bool {
					return strings.HasPrefix(strings.ToLower(item.action.Kind), pluginapi.CodeActionKindQuickFix)
				}) {
				return icons.QuickFixBulb
			}
			return icons.IntentionBulb
		}, 16, nil)}
		return button
	}}
}

func (w *workbench) applyGoIntention(tree *projectTree, tab *buffer, action gols.CodeAction) {
	open := w.refactorSources()
	withGoDocument(w, tab, func(client *gols.Client, ctx context.Context, _ string) (*refactorPlan, error) {
		edits, err := client.ResolveCodeAction(ctx, action)
		if err != nil {
			return nil, err
		}
		return readRefactorPlan(ctx, tree.root, open, edits, "")
	}, func(plan *refactorPlan, err error) {
		done := func(err error) {
			if err != nil {
				w.showWorkbenchError("", w.goLanguageError(locales.For(w.cx), err))
			}
		}
		if err != nil {
			done(err)
			return
		}
		if len(plan.files) > 0 {
			w.applyRefactor(tree, plan, true, done)
		}
	})
}
