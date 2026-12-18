package workbench

import (
	"slices"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

const foldGutterGroup = "editor-gutter"

func (w *workbench) foldMarkerStyle(cx *core.Scope) core.Style {
	preferences := w.foldingPreferences.Get()
	color := role(cx, "gutter")()
	if preferences.HideOutline {
		return core.Style{Visibility: core.VisibilityHidden}
	}
	if preferences.AlwaysShowOutline {
		return core.Style{Color: color}
	}
	return core.Style{Opacity: core.Alpha(0),
		GroupStyle: &core.GroupStyle{Name: foldGutterGroup, Hover: &core.Style{Opacity: core.Alpha(1), Color: color}}}
}

func (w *workbench) foldNewDocument(cx *core.Scope, b *buffer) {
	if b.fileType != "go" || b.disk == nil || b.disk.ReadOnly {
		return
	}
	options := core.Untracked(cx, w.foldingPreferences.Get).goOptions()
	if options == (workspace.GoFoldOptions{}) {
		return
	}
	path, source, version := b.path.GetUntracked(), b.text, b.version.GetUntracked()
	ctx := cx.Context()
	go func() {
		folds := workspace.GoDefaultFolds(source, options)
		cx.Post(func() {
			if ctx.Err() != nil || b.path.Get() != path || b.version.Get() != version || len(b.ref.Folds()) != 0 {
				return
			}
			selections := b.ref.Selections()
			for _, fold := range folds {
				if slices.ContainsFunc(selections, func(selection editor.Selection) bool {
					start := min(selection.Anchor.Line, selection.Head.Line)
					end := max(selection.Anchor.Line, selection.Head.Line)
					return start <= fold.End && end > fold.Start
				}) {
					continue
				}
				b.ref.FoldRange(editor.FoldRange{StartLine: fold.Start, EndLine: fold.End})
			}
		})
	}()
}
