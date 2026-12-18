package workbench

import (
	"path/filepath"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) watchPythonGutterIcons(cx *core.Scope, b *buffer, readOnly bool) func() []editorGutterIcon {
	if readOnly || !pythonFile(b.path.GetUntracked()) || b.disk == nil {
		return func() []editorGutterIcon { return nil }
	}
	runIcons := core.NewSignalFunc(cx, []editorGutterIcon(nil), nil)
	tr := locales.For(cx)
	cx.Effect(func() {
		runIcons.Set(nil)
		tree, prefs := w.project.Get(), w.gutterIconPreferences.Get()
		if tree == nil || tree.tools == nil || !tree.trusted.Get() || prefs.Hidden || !prefs.shows(gutterRun) || !filepath.IsLocal(b.path.Get()) {
			return
		}
		path, text, version := b.path.Get(), b.text, b.version.Get()
		ctx := cx.Context()
		cx.AfterFunc(120*time.Millisecond, func() {
			go func() {
				targets := workspace.FindPythonRunnableTargets(path, text)
				cx.Post(func() {
					if ctx.Err() != nil || w.project.Get() != tree || b.version.Get() != version || b.path.Get() != path {
						return
					}
					var buttons []editorGutterIcon
					for i := range targets {
						target := targets[i]
						cfg := w.pythonTargetRunConfig(tree, path, text, &target)
						runLabel := tr.RunNamedConfiguration(cfg.Name)
						debugLabel := tr.DebugNamedConfiguration(cfg.Name)
						buttons = append(buttons,
							editorGutterIcon{
								line:  target.Line,
								group: gutterRun,
								icon:  icons.GutterRun,
								label: runLabel,
								run:   func() { w.startExecution(tree, cfg) },
							},
							editorGutterIcon{
								line:  target.Line,
								group: gutterRun,
								icon:  icons.Debug,
								label: debugLabel,
								run:   func() { w.debugGoConfig(tree, cfg) },
							},
						)
					}
					runIcons.Set(buttons)
				})
			}()
		})
	})
	return runIcons.Get
}
