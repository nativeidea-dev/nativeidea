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
	cx.Effect(func() {
		marks.Set(nil)
		tree, prefs := w.project.Get(), w.gutterIconPreferences.Get()
		if tree == nil || prefs.Hidden || !filepath.IsLocal(b.path.Get()) {
			return
		}
		showSpring := prefs.shows(gutterSpring)
		showRun := prefs.shows(gutterRun) && tree.trusted.Get() && tree.tools != nil && javaFile(b.path.Get())
		if !showSpring && !showRun {
			return
		}
		path, text, version := b.path.Get(), b.text, b.version.Get()
		overlays := w.draftOverlays()
		ctx := cx.Context()
		cx.AfterFunc(120*time.Millisecond, func() {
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
					if ctx.Err() != nil || w.project.Get() != tree || b.version.Get() != version || b.path.Get() != path {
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
					marks.Set(buttons)
					if len(buttons) > 0 {
						cx.Post(func() { b.viewChanged.Update(func(n uint64) uint64 { return n + 1 }) })
					}
				})
			}()
		})
	})
	return marks.Get
}
