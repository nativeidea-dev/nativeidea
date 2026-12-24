package workbench

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func endpointGutterSourceFile(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".java", ".kt", ".go", ".py", ".php",
		".js", ".jsx", ".ts", ".tsx", ".mjs", ".cjs", ".mts", ".cts",
		".proto", ".graphql", ".gql", ".yaml", ".yml", ".json":
		return true
	default:
		return false
	}
}

func sameEndpointRelPath(a, b string) bool {
	na := strings.TrimPrefix(filepath.ToSlash(filepath.Clean(a)), "./")
	nb := strings.TrimPrefix(filepath.ToSlash(filepath.Clean(b)), "./")
	return na != "" && na == nb
}

func (w *workbench) watchEndpointGutterIcons(cx *core.Scope, b *buffer, readOnly bool) func() []editorGutterIcon {
	if readOnly || !endpointGutterSourceFile(b.path.GetUntracked()) || b.disk == nil {
		return func() []editorGutterIcon { return nil }
	}
	marks := core.NewSignalFunc(cx, []editorGutterIcon(nil), nil)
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
		if tree == nil || tree.endpoints == nil || !prefs.shows(gutterEndpoints) || !filepath.IsLocal(path) || !endpointGutterSourceFile(path) {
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
		version := b.version.Get()
		text := b.text
		if len(text) > endpointUsageMaxFileLen {
			if len(marks.GetUntracked()) > 0 {
				marks.Set(nil)
			}
			return
		}
		ctx := cx.Context()
		treeCtx := tree.ctx
		root := tree.root
		idx := tree.endpoints.index
		stopTimer = cx.AfterFunc(150*time.Millisecond, func() {
			go func() {
				if ctx.Err() != nil || (treeCtx != nil && treeCtx.Err() != nil) {
					return
				}
				runCtx, cancel := context.WithCancel(ctx)
				defer cancel()
				if treeCtx != nil {
					stop := context.AfterFunc(treeCtx, cancel)
					defer stop()
				}
				var (
					found []workspace.Endpoint
					err   error
				)
				if idx != nil {
					found, err = idx.DiscoverForFile(runCtx, root, path, text)
				} else {
					found, err = workspace.NewEndpointIndex().DiscoverForFile(runCtx, root, path, text)
				}
				if err != nil || runCtx.Err() != nil {
					return
				}
				var matched []workspace.Endpoint
				for _, ep := range found {
					if ep.Line >= 0 && sameEndpointRelPath(ep.File, path) {
						matched = append(matched, ep)
					}
				}
				cx.Post(func() {
					if ctx.Err() != nil || (treeCtx != nil && treeCtx.Err() != nil) ||
						w.bufferProjectTree(b) != tree || b.version.Get() != version || b.path.Get() != path ||
						!w.gutterIconPreferences.Get().shows(gutterEndpoints) {
						return
					}
					buttons := make([]editorGutterIcon, 0, len(matched))
					for _, ep := range matched {
						epCopy := ep
						glyph := icons.GutterEndpoint
						if epCopy.Direction == workspace.EndpointDirectionClient {
							glyph = icons.GutterEndpointClient
						}
						label := strings.TrimSpace(endpointMethodBadgeLabel(epCopy.Method) + " " + epCopy.Path)
						if label == "" {
							label = epCopy.Handler
						}
						buttons = append(buttons, editorGutterIcon{
							line:  epCopy.Line,
							group: gutterEndpoints,
							icon:  glyph,
							label: label,
							menu: func(menuCx *core.Scope) []desktop.MenuItem {
								return w.endpointGutterMenuItems(menuCx, tree, epCopy)
							},
						})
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

func (w *workbench) endpointGutterMenuItems(cx *core.Scope, tree *projectTree, ep workspace.Endpoint) []desktop.MenuItem {
	tr := locales.For(cx)
	dark := cx.Dark()
	icon := func(name icons.Name) desktop.MenuIcon { return desktop.MenuIcon{SVG: name.SVG(dark, 14)} }
	resolved := w.resolveEndpointEffective(tree, ep)
	fullURL := endpointResolvedURL(resolved)
	canBrowser := endpointCanOpenInBrowser(ep)

	return []desktop.MenuItem{
		{
			Label: tr.EndpointsGenerateHTTPRequest(),
			Icon:  icon(icons.HTTPClient),
			OnSelect: func() {
				w.openEndpointInHTTPClient(tree, ep)
			},
		},
		{
			Label: tr.EndpointsShowInToolWindow(),
			Icon:  icon(icons.ToolEndpoints),
			OnSelect: func() {
				w.showEndpointInToolWindow(tree, ep)
			},
		},
		{Separator: true},
		{
			Label: tr.EndpointsCopyURL(),
			Icon:  icon(icons.Copy),
			OnSelect: func() {
				if w.project.Get() != tree {
					return
				}
				w.cx.SetClipboard(fullURL)
			},
		},
		{
			Label: tr.EndpointsCopyCurl(),
			Icon:  icon(icons.Copy),
			OnSelect: func() {
				w.copyEndpointAsCurl(tree, ep)
			},
		},
		{
			Label: tr.EndpointsFindUsages(),
			Icon:  icon(icons.ToolUsages),
			OnSelect: func() {
				w.findEndpointUsages(tree, ep)
			},
		},
		{Separator: true},
		{
			Label:    tr.EndpointsOpenInBrowser(),
			Icon:     icon(icons.ExternalLink),
			Disabled: !canBrowser,
			OnSelect: func() {
				w.openEndpointInBrowser(tree, ep)
			},
		},
	}
}

func (w *workbench) showEndpointInToolWindow(tree *projectTree, ep workspace.Endpoint) {
	if tree == nil || tree.endpoints == nil || w.project.Get() != tree {
		return
	}
	state := tree.endpoints
	id := ep.ID()
	tree.docks.show(endpointsPaneID)
	if len(filterEndpoints(
		[]workspace.Endpoint{ep},
		state.moduleFilter.GetUntracked(),
		state.typeFilter.GetUntracked(),
		state.frameworkFilter.GetUntracked(),
		state.methodFilter.GetUntracked(),
		state.directionFilter.GetUntracked(),
		state.query.GetUntracked(),
	)) == 0 {
		state.query.Set("")
		state.moduleFilter.Set("ALL")
		state.typeFilter.Set("ALL")
		state.frameworkFilter.Set("ALL")
		state.methodFilter.Set("ALL")
		state.directionFilter.Set("ALL")
	}
	state.selected.Set(id)
	state.lastEndpointID.Set(id)
	state.showDetail.Set(true)
	if state.groupBy.GetUntracked() != endpointsGroupNone {
		snap := buildEndpointsTree(state.items.GetUntracked(), state.groupBy.GetUntracked())
		if len(snap.groupIDs) > 0 {
			state.expanded.Set(snap.groupIDs)
		}
	}
	items := state.items.GetUntracked()
	if (!state.loaded || state.dirty || !slices.ContainsFunc(items, func(it workspace.Endpoint) bool { return it.ID() == id })) && !state.hasCurrentInFlight() {
		w.refreshEndpoints(tree)
	}
	w.focusDock(tree, endpointsPaneID, state.listRef.Focus)
}

func (w *workbench) copyEndpointAsCurl(tree *projectTree, ep workspace.Endpoint) {
	if tree == nil || tree.root == nil || w.project.Get() != tree {
		return
	}
	var setMsg func(string)
	if tree.endpoints != nil {
		setMsg = tree.endpoints.errorText.Set
	}
	if !w.requireEndpointsTrust(tree, setMsg) {
		return
	}
	resolved := w.resolveEndpointEffective(tree, ep)
	w.cx.SetClipboard(workspace.FormatEndpointExamples(resolved, "curl"))
	if tree.endpoints != nil {
		tree.endpoints.statusText.Set(locales.For(w.cx).EndpointsCopyCurl())
	}
}
