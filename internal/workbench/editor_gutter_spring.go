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
	isActive := core.NewMemo(cx, func() bool { return w.active.Get() == b })
	tr := locales.For(cx)
	type springGutterKey struct {
		tree       *projectTree
		path       string
		version    uint64
		treeRev    int
		jvmRev     int
		showSpring bool
		showRun    bool
	}
	var (
		cachedKey springGutterKey
		stopTimer func() bool
		reqSeq    uint64
	)
	cx.Cleanup(func() {
		if stopTimer != nil {
			stopTimer()
			stopTimer = nil
		}
	})
	cx.Effect(func() {
		if stopTimer != nil {
			stopTimer()
			stopTimer = nil
		}
		tree, prefs := w.bufferProjectTree(b), w.gutterIconPreferences.Get()
		path := b.path.Get()
		enabled := w.effectiveGutterIconsEnabled(b)
		if tree == nil || !enabled || !filepath.IsLocal(path) {
			cachedKey = springGutterKey{}
			if len(marks.GetUntracked()) > 0 {
				marks.Set(nil)
			}
			return
		}
		showSpring := prefs.Disabled&gutterSpring == 0
		showRun := prefs.Disabled&gutterRun == 0 && tree.trusted.Get() && tree.tools != nil && javaFile(path)
		if !showSpring && !showRun {
			cachedKey = springGutterKey{}
			if len(marks.GetUntracked()) > 0 {
				marks.Set(nil)
			}
			return
		}
		if !isActive.Get() {
			return
		}
		text, version := b.text, b.version.Get()
		treeRev := tree.revision.Get()
		jvmRev := 0
		if tree.jvmRev != nil {
			jvmRev = tree.jvmRev.Get()
		}
		key := springGutterKey{
			tree:       tree,
			path:       path,
			version:    version,
			treeRev:    treeRev,
			jvmRev:     jvmRev,
			showSpring: showSpring,
			showRun:    showRun,
		}
		if key == cachedKey {
			return
		}
		if cachedKey.tree != tree || cachedKey.path != path {
			if len(marks.GetUntracked()) > 0 {
				marks.Set(nil)
			}
		}
		reqSeq++
		mySeq := reqSeq
		ctx := cx.Context()
		idx := tree.springIndex
		if idx == nil {
			idx = workspace.NewSpringIndex()
			tree.springIndex = idx
		}
		delay := 120 * time.Millisecond
		if cachedKey.tree == tree && cachedKey.path == path && cachedKey.version != version {
			delay = 220 * time.Millisecond
		}
		stopTimer = cx.AfterFunc(delay, func() {
			overlays := core.Untracked(cx, func() map[string]string { return w.draftOverlaysFor(tree) })
			go func() {
				var springMarkers []workspace.SpringGutterMarker
				if showSpring {
					if found, err := idx.MarkersForFile(ctx, tree.root, overlays, path); err == nil {
						springMarkers = found
					}
				}
				var mainLines []int
				if showRun {
					mainLines = workspace.DetectJavaMainMethods(text)
				}
				cx.Post(func() {
					if ctx.Err() != nil || reqSeq != mySeq || b.version.Get() != version || b.path.Get() != path {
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
					cachedKey = key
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
