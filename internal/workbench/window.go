// Package workbench implements the NativeIDEA desktop window.
package workbench

import (
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/base/dragdrop"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/updater"

	"github.com/nativeidea-dev/nativeidea/internal/docking"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
	"github.com/nativeidea-dev/nativeidea/resources"
)

func Root(cx *core.Scope) core.Node { return newWorkbench(cx).view() }

func startupView(cx, owner *core.Scope) core.Node {
	return startupViewWithOpenFiles(cx, owner, nil, nil)
}

func startupViewWithOpenFiles(cx, owner *core.Scope, takePending func() []string, onReady func(*workbench)) core.Node {
	return startupViewWithLaunch(cx, owner, takePending, nil, onReady)
}

func startupViewWithLaunch(cx, owner *core.Scope, takePendingOpen func() []string, takePendingLaunch func() [][]byte, onReady func(*workbench)) core.Node {
	return startupViewWithLaunchOptions(cx, owner, takePendingOpen, takePendingLaunch, false, onReady)
}

func startupViewWithLaunchOptions(cx, owner *core.Scope, takePendingOpen func() []string, takePendingLaunch func() [][]byte, restoreFullScreen bool, onReady func(*workbench)) core.Node {
	w := newWorkbench(cx)
	w.windowOwner = owner
	if restoreFullScreen {
		w.beginFullScreenRestore()
	}
	ready := core.NewSignal(cx, false)
	w.prepareToolCache(func() {
		var pendingLaunch [][]byte
		if takePendingLaunch != nil {
			pendingLaunch = takePendingLaunch()
		}
		var pendingOpen []string
		if takePendingOpen != nil {
			pendingOpen = takePendingOpen()
		}
		handled := false
		for _, payload := range pendingLaunch {
			if w.handleLaunchData(payload) {
				handled = true
			}
		}
		if len(pendingOpen) > 0 {
			w.openSystemPaths(pendingOpen)
			handled = true
		}
		if !handled {
			w.reopenStartupProject()
		}
		ready.Set(true)
		if onReady != nil {
			onReady(w)
		}
	})
	return core.Show{When: ready.Get, Then: func(*core.Scope) core.Node { return w.view() },
		Else: func(cx *core.Scope) core.Node {
			return core.View{Style: fill.Merge(center).Merge(core.Style{Background: core.ColorSurface}),
				OnLayout: w.markWindowPresented,
				Children: []core.Node{w.busySpinner(cx, 16, locales.For(cx).Loading)}}
		}}
}

func (w *workbench) view() core.Node {
	cx := w.cx
	w.installMenu()
	hasProject := core.NewMemo(cx, func() bool { return w.project.Get() != nil })
	return dragdrop.Area{Children: []core.Node{core.View{TestID: "workbench", Style: fill,
		OnLayout:    w.markWindowPresented,
		OnMouseDown: w.withMouseKeymap(nil), OnWheel: w.withWheelKeymap(cx, nil),
		OnFocusIn: func() {
			if w.settingsWindowOpen.GetUntracked() {
				if d := w.settings; d != nil && d.window != nil && !d.window.Closed() {
					if w.pane.GetUntracked() != "editor" {
						if focused := core.FocusedRef(w.cx); focused != nil {
							focused.Blur()
						}
					}
					d.window.Focus()
				}
			}
		},
		OnFocusOut: func() {
			if w.settingsWindowOpen.GetUntracked() {
				if d := w.settings; d != nil && d.window != nil && !d.window.Closed() {
					d.window.Focus()
				}
			}
		},
		StyleFunc: func() core.Style {
			p := cx.Palette()
			return w.interfaceStyle(bodySize).Merge(core.Style{Background: p.Background, Color: p.Text}).Merge(w.zoomStyle(cx))
		}, Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
			if hasProject.Get() {
				return core.Func(w.projectShell)
			}
			if w.lightEdit.Get() {
				if w.auxiliaryEditor {
					return w.editorWindowView(cx)
				}
				return w.lightEditView(cx)
			}
			if w.openingStartupProject.Get() != "" {
				return w.startupProjectView(cx)
			}
			return w.welcome(cx)
		}), w.aboutDialog(cx), w.actionDialog(cx), w.goToLineDialog(cx), w.projectFindDialog(cx), w.replaceDialog(cx), w.fileStructureDialog(cx),
			w.runConfigChooser(cx), w.runConfigDialog(cx), w.evaluateDebugDialog(cx), w.breakpointsDialogView(cx), w.renameGoDialog(cx), w.tsRefactorDialog(cx), w.pythonChangeSignatureDialog(cx), w.pythonMoveSymbolDialog(cx), w.jupyterRemoteServerDialog(cx), w.projectEntryDialog(cx), w.projectWizardDialog(cx), w.cloneProjectDialog(cx), w.gitBranchesDialog(cx), w.gitSyncCommitsView(cx), w.gitTagView(cx), w.gitResetView(cx), w.gitIntegrationView(cx), w.gitMergeBlockersView(cx),
			w.gitWorktreeDialogView(cx), w.gitStashDialogView(cx), w.gitCommitDialogView(cx), w.gitCommitIdentityDialogView(cx), w.gitConflictsView(cx), w.gitRemoteView(cx), w.gitOperationsPopupView(cx), w.gitRollbackDialogView(cx), w.runAnythingView(cx), w.graphqlEnvironmentView(cx),
			core.Func(w.settingsView), w.scratchChooser(cx), w.dockLayoutDialog(cx), w.projectTrustDialog(cx), w.gitShelfDialogView(cx), w.gitPatchView(cx), w.gitChangelistView(cx),
			w.gitEntryConfirmationView(cx), w.gitFileDiffDialog(cx), w.gitDropView(cx), w.gitInteractiveRebaseView(cx), w.gitLogPromptView(cx), w.gitHubShareDialogView(cx), w.gitHubGistDialogView(cx), w.gitAnnotateRevisionDialogView(cx), w.deploymentSyncDialogView(cx), w.deploymentRemoteHostPromptView(cx),
			w.recentGroupView(cx), w.recentRemovalView(cx), w.projectColorView(cx), w.exitConfirmationView(cx), w.projectOpenPromptView(cx),
			w.presentationView(cx), w.projectStructureDialog(cx), w.runRerunConfirmationView(cx), w.externalToolPromptDialog(cx), w.contextMenu.view(), w.alertDialogView(cx),
			core.Show{When: w.settingsWindowOpen.Get, Then: func(*core.Scope) core.Node {
				return core.View{TestID: "settings.window.backdrop", NoFocus: true,
					Style: core.Style{Position: core.Absolute, Left: core.Pt(0), Top: core.Pt(0), Right: core.Pt(0), Bottom: core.Pt(0)},
					OnPress: func(core.PressEvent) {
						if d := w.settings; d != nil && d.window != nil {
							w.focusSettingsWindow(d)
						}
					}}
			}},
		}}}}
}

func (w *workbench) titlebar(cx *core.Scope, children ...core.Node) core.Node {
	return core.View{TestID: "titlebar", Desktop: core.DesktopViewProps{WindowDrag: core.WindowDragOn}, Style: row.Merge(core.Style{Gap: 4}),
		StyleFunc: func() core.Style {
			edges := desktop.TitleBar(cx)
			left, gap := core.Points(10), core.Points(4)
			if cx.Env().OS() == core.OSMacOS {
				left = 82
			}
			if cx.Env().Window().Width <= 560 {
				gap = 2
			}
			btnSize := toolbarButtonSize
			if w.compact.Get() {
				btnSize = toolbarButtonCompactSize
			}
			stripeWidth := w.metrics().stripe
			if w.project.Get() != nil && w.chromePreferences.Get().ToolWindowBars && !w.focusedViewMode() {
				stripeWidth = w.stripeSize(docking.Right).width
			}
			right := max(core.Points(0), w.stripeHorizontalPadding()+(stripeWidth-btnSize)/2)
			return core.Style{Height: core.Pt(w.metrics().header), Gap: gap,
				Padding: core.Edges{Left: max(left, edges.Left), Right: max(right, edges.Right)}}
		}, Children: children}
}

func (w *workbench) documentWindowTitle(cx *core.Scope) string {
	project := w.project.Get()
	title := "NativeIDEA"
	if project != nil {
		title = filepath.Base(project.root.Path)
	}
	b := w.active.Get()
	if b == nil {
		return title
	}
	name := filepath.Base(b.path.Get())
	if b.input != nil {
		name = b.input.title(locales.For(cx))
	} else if w.chromePreferences.Get().FullPathInTitle {
		name = b.path.Get()
		if project != nil && !filepath.IsAbs(name) {
			name = filepath.Join(project.root.Path, name)
		}
	}
	if project == nil {
		return name
	}
	return title + " – " + name
}

func (w *workbench) projectShell(cx *core.Scope) core.Node {
	shellCX := cx
	ensureTabContent := func(tab *projectTab) *core.Holder {
		if tab == nil || tab.tree == nil {
			return nil
		}
		if tab.content == nil {
			tree := tab.tree
			holder := core.NewHolder(shellCX, func(cx *core.Scope) core.Node {
				return w.projectTabBody(cx, tree)
			})
			tab.content = holder
			shellCX.Run(func() {
				shellCX.Cleanup(func() {
					if tab.content == holder {
						tab.content = nil
					}
				})
			})
		}
		return tab.content
	}
	ensureTabToolbarLeft := func(tab *projectTab) *core.Holder {
		if tab == nil || tab.tree == nil {
			return nil
		}
		if tab.toolbarLeft == nil {
			tree := tab.tree
			holder := core.NewHolder(shellCX, func(cx *core.Scope) core.Node {
				return core.Group{
					core.Show{When: func() bool { return w.mainToolbarItems.Get().Project }, Then: func(cx *core.Scope) core.Node { return w.projectWidget(cx, tree) }},
					core.Show{When: func() bool { return w.mainToolbarItems.Get().Branch }, Then: func(cx *core.Scope) core.Node { return w.branchWidget(cx, tree) }},
					w.gitOperationWidget(cx, tree),
				}
			})
			tab.toolbarLeft = holder
			shellCX.Run(func() {
				shellCX.Cleanup(func() {
					if tab.toolbarLeft == holder {
						tab.toolbarLeft = nil
					}
				})
			})
		}
		return tab.toolbarLeft
	}
	ensureTabToolbarRight := func(tab *projectTab) *core.Holder {
		if tab == nil || tab.tree == nil {
			return nil
		}
		if tab.toolbarRight == nil {
			tree := tab.tree
			holder := core.NewHolder(shellCX, func(cx *core.Scope) core.Node {
				return w.executionButton(cx, tree)
			})
			tab.toolbarRight = holder
			shellCX.Run(func() {
				shellCX.Cleanup(func() {
					if tab.toolbarRight == holder {
						tab.toolbarRight = nil
					}
				})
			})
		}
		return tab.toolbarRight
	}
	activeTab := core.NewMemo(cx, func() *projectTab {
		tree := w.project.Get()
		if tree == nil {
			return nil
		}
		for _, tab := range w.projectTabs.Get() {
			if tab.tree == tree {
				return tab
			}
		}
		return nil
	})
	activeFallbackTree := core.NewMemo(cx, func() *projectTree {
		if activeTab.Get() != nil {
			return nil
		}
		return w.project.Get()
	})
	return core.View{Style: fill.Merge(core.Style{Overflow: core.Hidden}), Children: []core.Node{
		core.View{TestID: "project-frame-tint", Style: core.Style{Position: core.Absolute, Left: core.Pt(-500), Top: core.Pt(0), Width: core.Pt(1200), Height: core.Pt(300), PointerEvents: core.PointerEventsNone},
			StyleFunc: func() core.Style {
				tree := w.project.Get()
				prefs := w.chromePreferences.Get()
				if tree == nil || !prefs.ProjectColors || !prefs.MainToolbar || w.focusedViewMode() {
					return core.Style{Display: core.DisplayNone}
				}
				name := filepath.Base(tree.root.Path)
				color := core.RGB(w.projectColors(tree.root.Path, name)[0])
				wash := core.RadialGradient(color.Faded(.22), color.Faded(0))
				wash.Extent = core.ExtentFarthestSide
				wash.Center = core.ObjectPosition{X: core.PositionCenter, Y: core.PositionStart}
				return core.Style{Gradients: []core.Gradient{wash}}
			}},
		w.titlebar(cx,
			core.Show{When: func() bool { return w.chromePreferences.Get().MainToolbar && !w.focusedViewMode() }, Then: func(cx *core.Scope) core.Node {
				search := iconButton(cx, searchEverywhereID, func() string { return locales.SearchEverywhere(cx) }, icons.Search, toolbarButtonSize, func() { w.runAction(searchEverywhereID) })
				search.Children = []core.Node{w.toolbarIcon(icons.Search)}
				search.StyleFunc = func() core.Style { return w.toolbarIconStyle(cx) }
				return core.Group{
					core.Dynamic(func(cx *core.Scope) core.Node {
						if tab := activeTab.Get(); tab != nil {
							if holder := ensureTabToolbarLeft(tab); holder != nil {
								return holder.Place()
							}
						}
						tree := activeFallbackTree.Get()
						if tree == nil {
							return nil
						}
						return core.Func(func(cx *core.Scope) core.Node {
							return core.Group{
								core.Show{When: func() bool { return w.mainToolbarItems.Get().Project }, Then: func(cx *core.Scope) core.Node { return w.projectWidget(cx, tree) }},
								core.Show{When: func() bool { return w.mainToolbarItems.Get().Branch }, Then: func(cx *core.Scope) core.Node { return w.branchWidget(cx, tree) }},
								w.gitOperationWidget(cx, tree),
							}
						})
					}),
					core.View{Style: fill},
					core.View{
						Desktop:   core.DesktopViewProps{WindowDrag: core.WindowDragOff},
						Style:     row.Merge(core.Style{Gap: toolbarItemGap, MinWidth: core.Pt(0), FlexShrink: core.Shrink(1)}),
						StyleFunc: func() core.Style { return w.toolbarItemGapStyle(cx) },
						Children: []core.Node{
							core.Dynamic(func(cx *core.Scope) core.Node {
								if tab := activeTab.Get(); tab != nil {
									if holder := ensureTabToolbarRight(tab); holder != nil {
										return holder.Place()
									}
								}
								tree := activeFallbackTree.Get()
								if tree == nil {
									return nil
								}
								return w.executionButton(cx, tree)
							}),
							core.Show{When: func() bool { return w.mainToolbarItems.Get().Search }, Then: func(cx *core.Scope) core.Node { return search }},
							core.View{Desktop: core.DesktopViewProps{WindowDrag: core.WindowDragOff}, Style: core.Style{FlexShrink: core.NoShrink}, Children: []core.Node{core.Dynamic(w.toolbarSettingsMenu)}},
						},
					},
				}
			}, Else: func(cx *core.Scope) core.Node {
				return core.Text{TestID: "project-window-title", ContentFunc: func() string { return w.documentWindowTitle(cx) },
					MaxLines: 1, Style: core.Style{FontWeight: ui.Semibold, MinWidth: core.Pt(0), FlexShrink: core.Shrink(1), Color: core.ThemeColor("strong")},
				}
			}},
		),
		w.projectTabBar(cx),
		core.Dynamic(func(cx *core.Scope) core.Node {
			if tab := activeTab.Get(); tab != nil {
				if holder := ensureTabContent(tab); holder != nil {
					return holder.Place()
				}
			}
			if tree := activeFallbackTree.Get(); tree != nil {
				return core.Func(func(cx *core.Scope) core.Node {
					return w.projectTabBody(cx, tree)
				})
			}
			return nil
		}),
		w.projectBackground(cx),
		w.pasteHistoryDialog(cx),
		w.saveAsTemplateDialog(cx),
		w.pluginModalDialogOverlay(cx),
	}}
}

func (w *workbench) projectTabBody(cx *core.Scope, tree *projectTree) core.Node {
	w.watchTrust(cx, tree)
	w.watchGoDocuments(cx, tree)
	w.watchGoSettings(cx, tree)
	w.watchDotnetProject(cx, tree)
	w.watchSwiftProject(cx, tree)
	w.watchPythonSettings(cx, tree)
	w.watchLSP(cx, tree)
	w.watchProjectToolsSync(cx, tree)
	w.loadSharedRunConfigs(cx, tree)
	w.watchGitSettings(cx, tree)
	w.watchGit(cx, tree)
	w.watchGitShelves(cx, tree)
	w.watchGitStashes(cx, tree)
	w.watchSVNSettings(cx, tree)
	w.watchSVN(cx, tree)
	w.watchTODOs(cx, tree)
	w.watchGraphQL(cx, tree)
	w.watchFrameworks(cx, tree)
	return core.View{Style: fill.Merge(core.Style{Overflow: core.Hidden}), Children: []core.Node{
		core.Show{When: func() bool {
			return w.chromePreferences.Get().Navigation == navigationAtTop && !w.focusedViewMode()
		}, Then: func(cx *core.Scope) core.Node {
			return core.View{Style: row.Merge(core.Style{Height: core.Pt(26), Padding: core.Symmetric(0, 12), Color: core.ColorTextMuted}),
				Children: []core.Node{w.projectBreadcrumbs(cx, tree)}}
		}},
		w.restrictedBanner(cx, tree),
		w.dockFrame(cx, tree),
		core.Show{When: func() bool { return w.chromePreferences.Get().StatusBar && !w.focusedViewMode() }, Then: func(cx *core.Scope) core.Node { return w.statusBar(cx, tree) }},
		w.notificationBalloons(cx, tree),
		w.quickDocumentationPopup(cx, tree),
		w.inlineUsagesPopup(cx, tree),
		w.remotePortsDialog(cx, tree),
		w.duplicatesDialog(cx, tree),
		w.lspLogDialogView(cx, tree),
	}}
}

func notice(cx *core.Scope, id string, message *core.Signal[string]) core.Node {
	return core.Show{When: func() bool { return message.Get() != "" }, Then: func(cx *core.Scope) core.Node {
		return core.View{Role: core.RoleAlert, Style: core.Style{Padding: core.Symmetric(4, 12)},
			Children: []core.Node{core.Text{TestID: id, ContentFunc: message.Get, Style: core.Style{Color: core.ColorDanger}}}}
	}}
}

func (w *workbench) openProjectWindow(path string) {
	w.openProjectInWindow(path, nil)
}

func (w *workbench) openProjectInWindow(path string, afterOpen func(*workbench, *projectTree)) {
	metadataPath, remote := remoteProjectCacheMetadataPath(w.cx.DataDir(), path)
	for _, candidate := range *w.workbenches {
		for _, tab := range candidate.projectTabs.Get() {
			if tab.tree != nil && tab.tree.root.Path == path {
				if candidate.project.Get() != tab.tree {
					candidate.switchProjectTab(tab)
				}
				candidate.cx.CurrentWindow().Focus()
				if afterOpen != nil {
					afterOpen(candidate, tab.tree)
				}
				return
			}
		}
	}
	if existing := w.worktreeWindows[path]; !existing.Closed() {
		existing.Focus()
		for _, candidate := range *w.workbenches {
			if candidate.cx.CurrentWindow() == existing && afterOpen != nil {
				candidate.loadProject(path, false, afterOpen, false)
				break
			}
		}
		return
	}
	size := w.cx.Env().Window()
	window := desktop.OpenWindow(w.windowOwner, desktop.WindowOptions{
		Title: filepath.Base(path) + " — NativeIDEA", Key: path, Width: size.Width, Height: size.Height,
	}, func(cx *core.Scope) core.Node {
		next := newSecondaryWorkbench(cx)
		next.joinWorkbenchWindows(w)
		if remote {
			next.openRemoteProjectCache(path, metadataPath)
		} else {
			next.loadProject(path, false, afterOpen, false)
		}
		return next.view()
	})
	if window != nil {
		w.worktreeWindows[path] = window
	}
}

func performanceMonitorEnabled() bool {
	v := strings.TrimSpace(os.Getenv("NATIVEIDEA_PERF_MONITOR"))
	return v == "1" || strings.EqualFold(v, "true")
}

func sameCanonicalPath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if ca == cb {
		return true
	}
	if ea, errA := filepath.EvalSymlinks(ca); errA == nil {
		if eb, errB := filepath.EvalSymlinks(cb); errB == nil {
			return filepath.Clean(ea) == filepath.Clean(eb)
		}
	}
	return false
}

func (w *workbench) liveWorkbenches() []*workbench {
	if w == nil {
		return nil
	}
	if w.workbenches != nil && len(*w.workbenches) > 0 {
		out := make([]*workbench, 0, len(*w.workbenches))
		for _, candidate := range *w.workbenches {
			if candidate != nil && !candidate.disposed {
				out = append(out, candidate)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	if w.disposed {
		return nil
	}
	return []*workbench{w}
}

func (w *workbench) openSystemPaths(paths []string) {
	if w == nil || w.disposed || len(paths) == 0 {
		return
	}
	cleaned := make([]string, 0, len(paths))
	for _, raw := range paths {
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		p = filepath.Clean(p)
		if !slices.Contains(cleaned, p) {
			cleaned = append(cleaned, p)
		}
	}
	if len(cleaned) == 0 {
		return
	}
	go func() {
		var dirs, files []string
		for _, p := range cleaned {
			info, err := os.Stat(p)
			if err != nil {
				continue
			}
			if info.IsDir() {
				dirs = append(dirs, p)
			} else if info.Mode().IsRegular() {
				files = append(files, p)
			}
		}
		if len(dirs) == 0 && len(files) == 0 {
			return
		}
		w.cx.Post(func() {
			if w.disposed || w.closing.Get() {
				return
			}
			w.routeSystemPaths(dirs, files)
		})
	}()
}

func (w *workbench) routeSystemPaths(dirs, files []string) {
	findOpenProject := func(dir string) (*workbench, *projectTab, *projectTree) {
		for _, candidate := range w.liveWorkbenches() {
			for _, tab := range candidate.projectTabs.Get() {
				if tab != nil && tab.tree != nil && sameCanonicalPath(tab.tree.root.Path, dir) {
					return candidate, tab, tab.tree
				}
			}
			if tree := candidate.project.Get(); tree != nil && sameCanonicalPath(tree.root.Path, dir) {
				return candidate, nil, tree
			}
		}
		return nil, nil, nil
	}

	findIdleWorkbench := func() *workbench {
		for _, candidate := range w.liveWorkbenches() {
			if candidate.project.Get() == nil && !candidate.lightEdit.Get() && !candidate.auxiliaryEditor &&
				candidate.openingStartupProject.Get() == "" {
				return candidate
			}
		}
		return nil
	}

	// Partition files that belong to one of the directories being opened in this batch.
	dirFiles := make(map[string][]string, len(dirs))
	var remainingFiles []string
	for _, file := range files {
		matchedDir, matchedRel := "", ""
		for _, dir := range dirs {
			if rel, ok := projectRelativeFilePath(dir, file); ok && len(dir) > len(matchedDir) {
				matchedDir, matchedRel = dir, rel
			}
		}
		if matchedDir != "" {
			dirFiles[matchedDir] = append(dirFiles[matchedDir], matchedRel)
		} else {
			remainingFiles = append(remainingFiles, file)
		}
	}

	// 1. Open or focus directories.
	for _, dir := range dirs {
		queued := dirFiles[dir]
		var afterOpen func(*workbench, *projectTree)
		if len(queued) > 0 {
			afterOpen = func(target *workbench, tree *projectTree) {
				for _, rel := range queued {
					target.openEditor(tree.root, rel, editorOpening{inEditor: true})
				}
			}
		}
		if candidate, tab, tree := findOpenProject(dir); candidate != nil {
			if tab != nil && candidate.project.Get() != tab.tree {
				candidate.switchProjectTab(tab)
			}
			if win := candidate.cx.CurrentWindow(); win != nil {
				win.Focus()
			}
			if afterOpen != nil {
				afterOpen(candidate, tree)
			}
			continue
		}
		if idle := findIdleWorkbench(); idle != nil {
			if win := idle.cx.CurrentWindow(); win != nil {
				win.Focus()
			}
			idle.loadProject(dir, false, afterOpen, false)
			continue
		}
		w.openProjectInWindow(dir, afterOpen)
	}

	// 2. Route remaining files to matching open projects or LightEdit.
	var standalone []string
	for _, file := range remainingFiles {
		var bestWB *workbench
		var bestTab *projectTab
		var bestTree *projectTree
		var bestRel string
		bestRootLen := -1
		for _, candidate := range w.liveWorkbenches() {
			checkTree := func(tab *projectTab, tree *projectTree) {
				if tree == nil {
					return
				}
				if rel, ok := projectRelativeFilePath(tree.root.Path, file); ok && len(tree.root.Path) > bestRootLen {
					bestWB, bestTab, bestTree, bestRel, bestRootLen = candidate, tab, tree, rel, len(tree.root.Path)
				}
			}
			for _, tab := range candidate.projectTabs.Get() {
				if tab != nil {
					checkTree(tab, tab.tree)
				}
			}
			checkTree(nil, candidate.project.Get())
		}
		if bestWB != nil && bestTree != nil {
			if bestTab != nil && bestWB.project.Get() != bestTab.tree {
				bestWB.switchProjectTab(bestTab)
			}
			if win := bestWB.cx.CurrentWindow(); win != nil {
				win.Focus()
			}
			bestWB.openEditor(bestTree.root, bestRel, editorOpening{inEditor: true})
			continue
		}
		standalone = append(standalone, file)
	}

	if len(standalone) == 0 {
		return
	}
	for _, candidate := range w.liveWorkbenches() {
		if candidate.lightEdit.Get() && !candidate.auxiliaryEditor {
			if win := candidate.cx.CurrentWindow(); win != nil {
				win.Focus()
			}
			candidate.openLightFiles(standalone, editorOpening{})
			return
		}
	}
	if idle := findIdleWorkbench(); idle != nil {
		if win := idle.cx.CurrentWindow(); win != nil {
			win.Focus()
		}
		idle.openLightFiles(standalone, editorOpening{})
		return
	}
	w.lightEditWindow(func(next *workbench) {
		next.openLightFiles(standalone, editorOpening{})
	})
}

// Run opens the NativeIDEA application and its first window.
func Run() {
	configureDesktopRuntimeMemory()
	workspace.WarmLoginShellEnv()
	_ = updater.Configure(updater.Config{
		Channels: map[string][]string{
			"nightly": {"beta", ""},
			"beta":    {""},
		},
	})
	opts := []nsgo.Option{
		nsgo.WindowSize(defaultMainWindowWidth, defaultMainWindowHeight),
		nsgo.LaunchData(parseCLILaunchData),
		nsgo.LaunchFiles(parseCLILaunchFiles),
	}
	if performanceMonitorEnabled() {
		opts = append(opts, nsgo.PerformanceMonitor())
	}
	nsgo.Run(func(app *core.Scope) {
		app.OnMemoryPressure(func(level core.MemoryPressure) {
			trimGlobalCaches()
			scheduleOSMemoryRelease(level == core.MemoryPressureCritical)
		})
		launch := newDesktopLaunchCoordinator(app)
		launch.wire()
		launch.applySavedWindowBounds()
		nsgo.SetMainView(app, launch.openWindow)
	}, opts...)
}

func registerWorkbenchFonts(cx *core.Scope) {
	for _, name := range []string{"Inter.ttf", "JetBrainsMono.ttf", "JetBrainsMono-Italic.ttf", "NativeIDEAMono.ttf"} {
		font, err := resources.Fonts.ReadFile("fonts/" + name)
		if err == nil {
			_, err = cx.RegisterFont(font)
		}
		if err != nil {
			log.Printf("register font %s: %v", name, err)
		}
	}
}
