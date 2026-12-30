package workbench

import (
	"path/filepath"
	"strconv"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) watchJavaGutterIcons(cx *core.Scope, b *buffer, readOnly bool) func() []editorGutterIcon {
	if readOnly || !javaFile(b.path.GetUntracked()) || b.disk == nil {
		return func() []editorGutterIcon { return nil }
	}
	marks := core.NewSignalFunc(cx, []editorGutterIcon(nil), nil)
	isActive := core.NewMemo(cx, func() bool { return w.active.Get() == b })
	tr := locales.For(cx)

	type javaGutterKey struct {
		tree       *projectTree
		path       string
		version    uint64
		treeRev    int
		jvmRev     int
		inheritors bool
		supers     bool
	}
	var (
		cachedKey javaGutterKey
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
		tree := w.bufferProjectTree(b)
		path := b.path.Get()
		enabled := w.effectiveGutterIconsEnabled(b)
		prefs := w.gutterIconPreferences.Get()
		showInh := enabled && prefs.Disabled&gutterInheritors == 0
		showSup := enabled && prefs.Disabled&gutterSupers == 0
		if tree == nil || !filepath.IsLocal(path) || !javaFile(path) || (!showInh && !showSup) {
			cachedKey = javaGutterKey{}
			if len(marks.GetUntracked()) > 0 {
				marks.Set(nil)
			}
			return
		}
		if !isActive.Get() {
			// Keep cached marks while inactive so switching tabs never flickers or rescans.
			return
		}
		version := b.version.Get()
		treeRev := tree.revision.Get()
		jvmRev := 0
		if tree.jvmRev != nil {
			jvmRev = tree.jvmRev.Get()
		}
		key := javaGutterKey{
			tree:       tree,
			path:       path,
			version:    version,
			treeRev:    treeRev,
			jvmRev:     jvmRev,
			inheritors: showInh,
			supers:     showSup,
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
		idx := tree.javaHierarchy
		if idx == nil {
			idx = workspace.NewJavaHierarchyIndex()
			tree.javaHierarchy = idx
		}
		delay := 120 * time.Millisecond
		if cachedKey.tree == tree && cachedKey.path == path && cachedKey.version != version {
			delay = 220 * time.Millisecond
		}
		stopTimer = cx.AfterFunc(delay, func() {
			overlays := core.Untracked(cx, func() map[string]string { return w.draftOverlaysFor(tree) })
			go func() {
				found, err := idx.MarkersForFile(ctx, tree.root, overlays, path)
				if err != nil || ctx.Err() != nil {
					return
				}
				cx.Post(func() {
					if ctx.Err() != nil || reqSeq != mySeq || w.bufferProjectTree(b) != tree ||
						b.version.Get() != version || b.path.Get() != path {
						return
					}
					var buttons []editorGutterIcon
					for _, marker := range found {
						if len(marker.Targets) == 0 {
							continue
						}
						var (
							group gutterIconGroup
							icon  icons.Name
							title string
						)
						switch marker.Kind {
						case workspace.JavaGutterImplemented:
							if !showInh {
								continue
							}
							group = gutterInheritors
							icon = icons.GutterImplemented
							title = tr.SettingsGutterInheritors()
						case workspace.JavaGutterImplementing:
							if !showSup {
								continue
							}
							group = gutterSupers
							icon = icons.GutterImplementing
							title = tr.SettingsGutterSupers()
						default:
							continue
						}
						locs := make([]workspace.SourceLocation, 0, len(marker.Targets))
						for _, t := range marker.Targets {
							pos := workspace.Position{Line: t.Line, Column: t.Column}
							locs = append(locs, workspace.SourceLocation{
								Path:  t.File,
								Start: pos,
								End:   pos,
							})
						}
						label := title
						if len(marker.Targets) == 1 {
							label = title + ": " + marker.Targets[0].Label
						} else {
							label = title + " (" + strconv.Itoa(len(marker.Targets)) + ")"
						}
						capturedLocs := locs
						capturedTitle := label
						buttons = append(buttons, editorGutterIcon{
							line:  marker.Line,
							group: group,
							icon:  icon,
							label: label,
							run: func() {
								if len(capturedLocs) == 1 {
									w.openSourceLocation(tree, capturedLocs[0])
								} else {
									w.showSourceLocationsWithTitle(tree, capturedLocs, capturedTitle)
								}
							},
						})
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
