package workbench

import (
	"path/filepath"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func springSourceFile(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	return ext == ".java" || ext == ".kt"
}

func (w *workbench) watchSpringGutterIcons(cx *core.Scope, b *buffer, readOnly bool) func() []editorGutterIcon {
	if readOnly || !springSourceFile(b.path.GetUntracked()) || b.disk == nil {
		return func() []editorGutterIcon { return nil }
	}
	marks := core.NewSignalFunc(cx, []editorGutterIcon(nil), nil)
	tr := locales.For(cx)
	var (
		lastTree  *projectTree
		lastPath  string
		stopTimer func() bool
	)
	cx.Effect(func() {
		if stopTimer != nil {
			stopTimer()
			stopTimer = nil
		}
		tree, prefs := w.bufferProjectTree(b), w.gutterIconPreferences.Get()
		path := b.path.Get()
		if tree == nil || prefs.Hidden || !filepath.IsLocal(path) {
			lastTree = tree
			lastPath = path
			if len(marks.GetUntracked()) > 0 {
				marks.Set(nil)
			}
			return
		}
		showSpring := prefs.shows(gutterSpring)
		showRun := prefs.shows(gutterRun) && tree.trusted.Get() && tree.tools != nil && javaFile(path)
		if !showSpring && !showRun {
			lastTree = tree
			lastPath = path
			if len(marks.GetUntracked()) > 0 {
				marks.Set(nil)
			}
			return
		}
		if tree != lastTree || path != lastPath {
			lastTree = tree
			lastPath = path
			if len(marks.GetUntracked()) > 0 {
				marks.Set(nil)
			}
		}
		text, version := b.text, b.version.Get()
		ctx := cx.Context()
		stopTimer = cx.AfterFunc(120*time.Millisecond, func() {
			overlays := core.Untracked(cx, func() map[string]string { return w.draftOverlaysFor(tree) })
			go func() {
				var springMarkers []workspace.SpringGutterMarker
				if showSpring {
					if model, err := workspace.DiscoverSpringModel(ctx, tree.root, overlays); err == nil {
						springMarkers = workspace.SpringGutterMarkersForFile(model, path)
					}
				}
				var mainLines []int
				if showRun {
					mainLines = workspace.DetectJavaMainMethods(text)
				}
				cx.Post(func() {
					if ctx.Err() != nil || b.version.Get() != version || b.path.Get() != path {
						return
					}
					var buttons []editorGutterIcon
					for _, marker := range springMarkers {
						icon := icons.SpringBean
						switch marker.Kind {
						case workspace.SpringGutterBean:
							icon = icons.SpringBean
						case workspace.SpringGutterInjection:
							icon = icons.GutterImplementing
						case workspace.SpringGutterAOPAdvice:
							icon = icons.GutterImplemented
						case workspace.SpringGutterAOPTarget:
							icon = icons.GutterImplementing
						}
						for _, target := range marker.Targets {
							t := target
							label := marker.Label + ": " + t.Label
							buttons = append(buttons, editorGutterIcon{
								line:  marker.Line,
								group: gutterSpring,
								icon:  icon,
								label: label,
								run: func() {
									pos := editor.Position{Line: t.Line, Column: t.Column}
									w.openEditor(tree.root, t.File, editorOpening{position: &pos})
								},
							})
						}
					}
					if showRun && len(mainLines) > 0 {
						if cfg, ok := w.javaRunConfigForFile(tree, path, text); ok {
							runLabel := tr.RunNamedConfiguration(cfg.Name)
							if cfg.BuildTool == "java-single-file" {
								runLabel = tr.RunSingleJavaFile(filepath.Base(path))
							}
							for _, line := range mainLines {
								buttons = append(buttons, editorGutterIcon{
									line:  line,
									group: gutterRun,
									icon:  icons.GutterRun,
									label: runLabel,
									run:   func() { w.startExecution(tree, cfg) },
								})
							}
						}
					}
					prevLen := len(marks.GetUntracked())
					if len(buttons) > 0 || prevLen > 0 {
						marks.Set(buttons)
						cx.Post(func() { b.viewChanged.Update(func(n uint64) uint64 { return n + 1 }) })
					}
				})
			}()
		})
	})
	return marks.Get
}
