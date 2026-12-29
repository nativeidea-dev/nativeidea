package workbench

import (
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/gols"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

type goInlaySource struct {
	tree     *projectTree
	revision int
	files    goSnapshot
}

type goInlayRequest struct {
	path    string
	version uint64
	start   workspace.Position
	end     workspace.Position
}

func (w *workbench) goInlayHintsEnabled(tree *projectTree, tab *buffer) bool {
	prefs := normalizeInlayHintPreferences(w.inlayHintPreferences.Get())
	tab.version.Get()
	return tree != nil && tree.trusted.Get() && tree.tools != nil && tab.disk != nil && !tab.disk.ReadOnly &&
		!isLargeCodeVisionDocument(tab.text) &&
		prefs.Enabled && prefs.inlayHintsLanguageEnabled(tab.fileType) && goFile(tab.path.Get())
}

func (w *workbench) bindGoInlayHints(cx *core.Scope, tab *buffer, e *editor.Editor) {
	if e.Language != "go" || tab.isSystemReadOnly() || tab.disk == nil {
		return
	}
	isActive := core.NewMemo(cx, func() bool { return w.active.Get() == tab })
	enabled := func() bool { return w.goInlayHintsEnabled(w.bufferProjectTree(tab), tab) }
	source := core.NewMemoFunc(cx, func() goInlaySource {
		if !enabled() {
			return goInlaySource{}
		}
		tree := w.bufferProjectTree(tab)
		return goInlaySource{tree: tree, revision: tree.revision.Get(), files: w.goDocuments(tree)}
	}, func(a, b goInlaySource) bool {
		return a.tree == b.tree && a.revision == b.revision && maps.Equal(a.files.files, b.files.files)
	})
	lineCountMemo := core.NewMemo(cx, func() int {
		tab.version.Get()
		return strings.Count(tab.text, "\n") + 1
	})
	visibleLines := core.NewMemo(cx, func() [2]int {
		tab.viewChanged.Get()
		r := tab.ref.VisibleRange()
		return [2]int{r.Start.Line, r.End.Line}
	})
	request := core.NewMemoFunc(cx, func() goInlayRequest {
		if !isActive.Get() || !enabled() {
			return goInlayRequest{}
		}
		path := tab.path.Get()
		version := tab.version.Get()
		visible := visibleLines.Get()
		lineCount := lineCountMemo.Get()
		start := min(lineCount-1, max(0, visible[0]-4))
		end := min(lineCount, visible[1]+5)
		if end <= start {
			end = min(lineCount, start+1)
		}
		return goInlayRequest{path: path, version: version,
			start: workspace.Position{Line: start}, end: workspace.Position{Line: end}}
	}, func(a, b goInlayRequest) bool { return a == b })
	hints := core.NewSignalFunc(cx, []gols.InlayHint(nil), slices.Equal)
	var cachedSource goInlaySource
	var cachedReq goInlayRequest
	var cachedPrefs [3]bool
	requestID := uint64(0)
	cancelRequest := func() {}
	cx.Cleanup(func() { cancelRequest() })
	cx.Effect(func() {
		cancelRequest()
		project := source.Get()
		current := request.Get()
		prefs := normalizeInlayHintPreferences(w.inlayHintPreferences.Get())
		requestID++
		id := requestID
		if project.tree == nil || !enabled() {
			hints.Set(nil)
			cachedReq = goInlayRequest{}
			return
		}
		if current.path == "" || !isActive.Get() {
			// Keep cached inlay hints while inactive so returning to an
			// unchanged Go tab does not clear decorations or re-query gopls.
			return
		}
		prefsKey := [3]bool{prefs.Types, prefs.ParameterNames, prefs.OtherHints}
		sameSource := cachedSource.tree == project.tree && cachedSource.revision == project.revision &&
			maps.Equal(cachedSource.files.files, project.files.files)
		if sameSource && cachedReq == current && cachedPrefs == prefsKey {
			return
		}
		if !sameSource || cachedReq.path != current.path || cachedReq.version != current.version || cachedPrefs != prefsKey {
			hints.Set(nil)
		}
		ctx, cancel := context.WithCancel(cx.Context())
		stopTimer := cx.AfterFunc(250*time.Millisecond, func() {
			if ctx.Err() != nil || id != requestID || w.project.Get() != project.tree || w.active.Get() != tab {
				return
			}
			session := w.startGoSession(project.tree)
			go func() {
				requestCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
				defer cancel()
				client, err := session.wait(requestCtx)
				if err != nil || project.files.sync(requestCtx, client) != nil {
					return
				}
				result, err := client.InlayHints(requestCtx, current.path, current.start, current.end)
				if err != nil {
					return
				}
				result = filterGoInlayHints(result, prefs)
				if requestCtx.Err() != nil {
					return
				}
				cx.Post(func() {
					if ctx.Err() != nil || id != requestID || w.project.Get() != project.tree ||
						w.active.Get() != tab || project.tree.goService.Get() != session || tab.version.Get() != current.version {
						return
					}
					cachedSource = project
					cachedReq = current
					cachedPrefs = prefsKey
					hints.Set(result)
					if len(result) != 0 {
						cx.Post(func() { tab.viewChanged.Update(func(n uint64) uint64 { return n + 1 }) })
					}
				})
			}()
		})
		cancelRequest = func() {
			stopTimer()
			cancel()
		}
	})

	decorations := e.Decorations
	e.Decorations = func() []editor.Decoration {
		marks := decorations()
		if !enabled() {
			return marks
		}
		for _, hint := range hints.Get() {
			at := editor.Position{Line: hint.Position.Line, Column: hint.Position.Column}
			style := core.Style{Color: role(cx, "editorUsageHint")()}
			if hint.PaddingLeft {
				style.Padding.Left = 3
			}
			if hint.PaddingRight {
				style.Padding.Right = 3
			}
			side := editor.InlayAfter
			if hint.Kind == 2 {
				side = editor.InlayBefore
			}
			marks = append(marks, editor.Decoration{
				Range: editor.Range{Start: at, End: at}, Inlay: hint.Label, InlaySide: side, Style: style,
			})
		}
		return marks
	}
}

func filterGoInlayHints(hints []gols.InlayHint, preferences inlayHintPreferences) []gols.InlayHint {
	return slices.DeleteFunc(slices.Clone(hints), func(hint gols.InlayHint) bool {
		switch hint.Kind {
		case 1:
			return !preferences.Types
		case 2:
			return !preferences.ParameterNames
		default:
			return !preferences.OtherHints
		}
	})
}
