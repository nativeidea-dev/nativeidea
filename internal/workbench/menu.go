package workbench

import (
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) installMenu() {
	cx := w.cx
	var applied, desired []desktop.MenuItem
	var menuScope *core.Scope
	initialized := false
	pending := false
	wasFocused := false
	otherWorkbenchFocused := func() bool {
		if w.workbenches == nil {
			return false
		}
		focused := false
		cx.Untrack(func() {
			for _, other := range *w.workbenches {
				if other != w && !other.disposed && !other.cx.Disposed() && other.cx.Env().WindowFocused() {
					focused = true
					return
				}
			}
		})
		return focused
	}
	// Attach SetApplicationMenu's cleanup to a dedicated child of w.cx (not the
	// ephemeral cx.Effect computation scope), otherwise re-running the effect
	// disposes the prior computation scope and clears the menu bar to nil before
	// an equivalent or unfocused pass returns early.
	applyMenu := func(items []desktop.MenuItem) {
		if w.disposed || cx.Disposed() {
			return
		}
		cx.Untrack(func() {
			cx.Run(func() {
				prev := menuScope
				next := cx.Child()
				menuScope = next
				next.Run(func() {
					desktop.SetApplicationMenu(next, items)
				})
				if prev != nil {
					prev.Dispose()
				}
			})
		})
	}
	cx.Effect(func() {
		macOS := cx.Env().OS() == core.OSMacOS
		regainedFocus := false
		if macOS {
			focused := cx.Env().WindowFocused()
			if !focused {
				wasFocused = false
				if otherWorkbenchFocused() {
					return
				}
			}
			regainedFocus = focused && !wasFocused
			wasFocused = focused
		}
		items := w.applicationMenus(cx)
		if initialized && !regainedFocus && menuItemsEquivalent(desired, items) {
			return
		}
		desired = items
		if !initialized || regainedFocus {
			initialized = true
			pending = false
			applied = items
			applyMenu(items)
			return
		}
		if pending {
			return
		}
		pending = true
		cx.Post(func() {
			pending = false
			if w.disposed || cx.Disposed() {
				return
			}
			if cx.Env().OS() == core.OSMacOS && !cx.Env().WindowFocused() && otherWorkbenchFocused() {
				return
			}
			if menuItemsEquivalent(applied, desired) {
				return
			}
			applied = desired
			applyMenu(desired)
		})
	})
}

func menuItemsEquivalent(a, b []desktop.MenuItem) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		x, y := a[i], b[i]
		if x.Label != y.Label || x.Shortcut != y.Shortcut || x.Role != y.Role ||
			x.When != y.When || x.Disabled != y.Disabled || x.Checkable != y.Checkable ||
			x.Checked != y.Checked || x.Separator != y.Separator ||
			(x.OnSelect == nil) != (y.OnSelect == nil) {
			return false
		}
		if !menuItemsEquivalent(x.Items, y.Items) {
			return false
		}
	}
	return true
}

func (w *workbench) applicationMenus(cx *core.Scope) []desktop.MenuItem {
	w.externalTools.Get()
	tr := locales.For(cx)
	macOS := cx.Env().OS() == core.OSMacOS

	labeled := func(id, label string) desktop.MenuItem {
		item := w.menuAction(tr, id)
		item.Label = label
		return item
	}

	lineItem := labeled(gotoLineID, tr.LineColumnMenu())
	lineItem.When = core.MenuNotEditing
	fileItem := labeled(gotoFileID, tr.GoToFileMenu())

	copyText := desktop.MenuItem{Role: desktop.MenuCopy}
	pasteText := desktop.MenuItem{Role: desktop.MenuPaste}
	if tab := w.active.Get(); tab != nil && tab.editorFocus.Get() && !tab.composing.Get() && w.openDialog.Get() == "" {
		copyText = desktop.MenuItem{Label: tr.EditorCopy(), OnSelect: func() {
			if cur := w.active.Get(); cur != nil {
				w.copyEditorSelection(cur, !w.plainEditorClipboard.Get())
			}
		}}
		if tab.paste != nil {
			pasteText = desktop.MenuItem{Label: tr.EditorPaste(), OnSelect: func() {
				if cur := w.active.Get(); cur != nil && cur.paste != nil {
					cur.paste()
				}
			}}
		}
	}
	fileItems := []desktop.MenuItem{
		{Label: tr.NewMenu(), Items: []desktop.MenuItem{
			labeled(newProjectID, tr.MenuNewProject()),
			labeled(cloneProjectID, tr.MenuProjectFromVcs()),
			{Separator: true},
			w.menuAction(tr, newFileID),
			labeled(newScratchID, tr.MenuScratchFile()),
			labeled(lightNewFileID, tr.MenuUntitledFile()),
		}},
		labeled("project.openFolder", tr.MenuOpen()),
		w.menuAction(tr, lightOpenFileID),
		{Label: tr.MenuOpenRecent(), Items: w.openRecentMenu(tr)},
		{Separator: true},
		w.menuAction(tr, "project.close"),
		{Separator: true},
		w.menuAction(tr, "remote.connect"),
		w.menuAction(tr, "remote.reopenInContainer"),
		{Separator: true},
		labeled("document.saveCopy", tr.MenuSaveAs()),
		w.menuAction(tr, "file.save"),
		w.menuAction(tr, refreshProjectID),
		{Label: tr.MenuFileProperties(), Items: []desktop.MenuItem{
			{Label: tr.MenuLineSeparators(), Items: []desktop.MenuItem{
				w.menuAction(tr, lineSeparatorCRLFActionID),
				w.menuAction(tr, lineSeparatorLFActionID),
				w.menuAction(tr, lineSeparatorCRActionID),
			}},
			w.menuAction(tr, toggleReadOnlyActionID),
		}},
	}
	if !macOS {
		fileItems = append(fileItems,
			desktop.MenuItem{Separator: true},
			w.menuAction(tr, settingsActionID),
			desktop.MenuItem{Separator: true},
			desktop.MenuItem{Label: tr.SettingsExit(), Role: desktop.MenuQuit},
		)
	}

	editItems := []desktop.MenuItem{
		{Role: desktop.MenuUndo},
		{Role: desktop.MenuRedo},
		{Separator: true},
		{Role: desktop.MenuCut},
		copyText,
		pasteText,
		w.menuAction(tr, pasteAsPlainTextActionID),
		{Role: desktop.MenuSelectAll},
		{Separator: true},
		{Label: tr.FindMenu(), Items: w.editorFindMenu(tr)},
		{Separator: true},
		w.menuAction(tr, copyPathActionID),
		w.menuAction(tr, copyReferenceActionID),
		{Separator: true},
		w.menuAction(tr, sortLinesActionID),
		w.menuAction(tr, reverseLinesActionID),
		{Separator: true},
		{Label: tr.MenuMacros(), Items: []desktop.MenuItem{
			w.menuAction(tr, macroStartRecordingID),
			w.menuAction(tr, macroStopRecordingID),
			w.menuAction(tr, macroPlayBackID),
			{Separator: true},
			labeled(macroPlaySavedID, tr.MenuPlaySavedMacros()),
			w.menuAction(tr, macroEditID),
		}},
		{Label: tr.Bookmarks(), Items: []desktop.MenuItem{
			w.menuAction(tr, toggleBookmarkID),
			w.menuAction(tr, mnemonicBookmarkID),
			{Separator: true},
			w.menuAction(tr, showBookmarksID),
			w.menuAction(tr, nextBookmarkID),
			w.menuAction(tr, prevBookmarkID),
		}},
	}

	viewItems := []desktop.MenuItem{
		{Label: tr.ToolWindows(), Items: w.toolWindowMenu(tr, false)},
		{Label: tr.Appearance(), Items: w.appearanceMenu(tr)},
		{Label: tr.MenuActiveEditor(), Items: []desktop.MenuItem{
			w.menuAction(tr, toggleSoftWrapActionID),
			w.menuAction(tr, toggleRenderedDocsID),
			{Separator: true},
			w.menuAction(tr, toggleWhitespacesActionID),
			w.menuAction(tr, toggleLineNumbersActionID),
			w.menuAction(tr, toggleGutterIconsActionID),
			w.menuAction(tr, toggleIndentGuidesID),
		}},
		{Separator: true},
		w.menuAction(tr, recentLocationsID),
		w.menuAction(tr, recentFilesID),
		{Separator: true},
		w.menuAction(tr, compareClipboardID),
		{Separator: true},
		w.menuAction(tr, editorResetFontID),
		{Separator: true},
		w.menuAction(tr, notificationsID),
	}

	navigateItems := []desktop.MenuItem{
		w.menuAction(tr, searchEverywhereID),
		w.menuAction(tr, gotoClassID),
		fileItem,
		w.menuAction(tr, gotoSymbolID),
		w.menuAction(tr, gotoURLMappingID),
		lineItem,
		{Separator: true},
		w.menuAction(tr, navigateBackID),
		w.menuAction(tr, navigateForwardID),
		{Separator: true},
		w.menuAction(tr, goDeclarationID),
		{Separator: true},
		w.menuAction(tr, fileStructureID),
		w.menuAction(tr, callHierarchyID),
		w.menuAction(tr, typeHierarchyID),
		{Separator: true},
		w.menuAction(tr, nextProblemID),
		w.menuAction(tr, previousProblemID),
	}

	codeItems := []desktop.MenuItem{
		{Label: tr.CodeCompletion(), Items: []desktop.MenuItem{w.menuAction(tr, goCompletionID)}},
		w.menuAction(tr, quickDocumentationID),
		w.menuAction(tr, goIntentionsID),
		{Separator: true},
		w.menuAction(tr, insertLiveTemplateActionID),
		w.menuAction(tr, surroundWithActionID),
		w.menuAction(tr, surroundLiveTemplateActionID),
		{Separator: true},
		w.menuAction(tr, reformatGoID),
		w.menuAction(tr, optimizeImportsID),
		w.menuAction(tr, codeCleanupID),
		{Separator: true},
		w.menuAction(tr, commentLineActionID),
		w.menuAction(tr, commentBlockActionID),
		{Separator: true},
		w.menuAction(tr, duplicateLineActionID),
		w.menuAction(tr, deleteLineActionID),
		w.menuAction(tr, moveLineUpActionID),
		w.menuAction(tr, moveLineDownActionID),
		{Separator: true},
		{Label: tr.MenuFolding(), Items: []desktop.MenuItem{
			w.menuAction(tr, foldToggleActionID),
			w.menuAction(tr, foldAllActionID),
			w.menuAction(tr, unfoldAllActionID),
		}},
		{Separator: true},
		{Label: tr.AnalyzeCode(), Items: []desktop.MenuItem{w.menuAction(tr, locateDuplicatesID)}},
	}

	refactorItems := []desktop.MenuItem{
		w.menuAction(tr, renameGoID),
	}

	var buildItems []desktop.MenuItem
	if tree := w.project.Get(); tree != nil && cmakeProjectPresent(tree) {
		settings := w.cmakeSettingsDraft(tree.root.Path)
		profiles := settings.Global
		if settings.ProjectScope && settings.ProjectOverride {
			profiles = settings.Project
		}
		cmakeItems := []desktop.MenuItem{
			w.menuAction(tr, cmakeConfigureID),
			w.menuAction(tr, cmakeBuildID),
		}
		if len(profiles) > 0 {
			cmakeItems = append(cmakeItems, desktop.MenuItem{Separator: true})
			for index, profile := range profiles {
				profileIndex, profileName := index, profile.Name
				cmakeItems = append(cmakeItems, desktop.MenuItem{
					Label:    profileName,
					Disabled: !tree.trusted.Get() || tree.executions.build.Get() != nil && tree.executions.build.Get().active.Get(),
					OnSelect: func() { w.startCMakeExecutionProfile(profileIndex, true) },
				})
			}
		}
		buildItems = append(buildItems, desktop.MenuItem{Label: tr.SettingsCMake(), Items: cmakeItems})
	}
	buildItems = append(buildItems,
		w.menuAction(tr, goBuildID),
		w.menuAction(tr, buildModuleID),
		w.menuAction(tr, rebuildProjectID),
		desktop.MenuItem{Separator: true},
		w.menuAction(tr, buildArtifactsID),
	)

	runItems := []desktop.MenuItem{
		w.menuAction(tr, goRunID),
		w.menuAction(tr, debugGoID),
		w.menuAction(tr, goRunContextID),
		w.menuAction(tr, goDebugContextID),
		w.menuAction(tr, goCoverageID),
		w.menuAction(tr, goStopID),
		{Separator: true},
		w.menuAction(tr, goChooseConfigID),
		w.menuAction(tr, goChooseDebugID),
		w.menuAction(tr, runAnythingID),
		w.menuAction(tr, goConfigureID),
		{Separator: true},
		w.menuAction(tr, debugContinueID),
		w.menuAction(tr, debugPauseID),
		w.menuAction(tr, debugStepOverID),
		w.menuAction(tr, debugForceOverID),
		w.menuAction(tr, debugStepInID),
		w.menuAction(tr, debugForceInID),
		w.menuAction(tr, debugSmartInID),
		w.menuAction(tr, debugStepOutID),
		w.menuAction(tr, debugRunToID),
		w.menuAction(tr, debugForceRunToID),
		w.menuAction(tr, debugShowPointID),
		w.menuAction(tr, debugEvaluateID),
		{Separator: true},
		w.menuAction(tr, coverageHideID),
		{Separator: true},
		w.menuAction(tr, toggleBreakpointID),
		w.menuAction(tr, debugViewBreakpointsID),
	}

	gitItems := []desktop.MenuItem{
		w.menuAction(tr, gitCommitID),
		w.menuAction(tr, gitPushID),
		w.menuAction(tr, gitUpdateID),
		w.menuAction(tr, gitPullID),
		w.menuAction(tr, gitFetchID),
		{Separator: true},
		w.menuAction(tr, gitMergeID),
		w.menuAction(tr, gitAbortMergeID),
		w.menuAction(tr, gitRebaseID),
		w.menuAction(tr, gitAbortRebaseID),
		w.menuAction(tr, gitContinueRebaseID),
		w.menuAction(tr, gitSkipRebaseID),
		w.menuAction(tr, "vcs.cherryPick.continue"),
		w.menuAction(tr, "vcs.cherryPick.abort"),
		w.menuAction(tr, "vcs.revert.continue"),
		w.menuAction(tr, "vcs.revert.abort"),
		w.menuAction(tr, gitResolveConflictsID),
		{Separator: true},
		w.menuAction(tr, gitBranchesID),
		w.menuAction(tr, gitNewBranchID),
		w.menuAction(tr, gitNewTagID),
		w.menuAction(tr, gitResetHeadID),
		{Separator: true},
		w.menuAction(tr, gitNewWorktreeID),
		w.menuAction(tr, gitWorktreesID),
		{Label: tr.GitSubmodules(), Items: []desktop.MenuItem{
			w.menuAction(tr, "vcs.git.submoduleUpdate"),
			w.menuAction(tr, "vcs.git.submoduleSync"),
		}},
		{Separator: true},
		w.menuAction(tr, gitShowLogID),
		{Label: tr.GitPatchMenu(), Items: []desktop.MenuItem{
			w.menuAction(tr, gitCreatePatchID),
			w.menuAction(tr, gitApplyPatchID),
			w.menuAction(tr, gitApplyClipboardPatchID),
		}},
		{Label: tr.GitUncommittedChanges(), Items: []desktop.MenuItem{
			w.menuAction(tr, gitShelveID),
			w.menuAction(tr, gitShowShelfID),
			w.menuAction(tr, gitStashID),
			w.menuAction(tr, gitShowStashesID),
			w.menuAction(tr, gitUnstashID),
			w.menuAction(tr, gitRollbackID),
		}},
		{Label: tr.MenuGitCurrentFile(), Items: []desktop.MenuItem{
			w.menuAction(tr, gitAddToVcsID),
			w.menuAction(tr, gitAnnotateID),
			w.menuAction(tr, gitShowDiffID),
			w.menuAction(tr, gitNextChangeID),
			w.menuAction(tr, gitPrevChangeID),
			labeled(gitCompareWithBranchID, tr.GitCompareWithBranchOrRevision()),
			labeled(gitShowHistoryID, tr.MenuShowHistory()),
			w.menuAction(tr, gitShowHistorySelectionID),
			{Separator: true},
			labeled(localHistoryActionID, tr.SettingsLocalHistory()),
		}},
		{Separator: true},
		{Label: tr.MenuGitHub(), Items: w.gitHubSubmenuItems(tr)},
		w.menuAction(tr, gitManageRemotesID),
		labeled(cloneProjectID, tr.MenuGitClone()),
		{Separator: true},
		w.menuAction(tr, gitOperationsID),
	}

	toolsItems := []desktop.MenuItem{
		w.menuAction(tr, httpNewID),
		w.menuAction(tr, httpShowID),
		{Separator: true},
		w.menuAction(tr, sshConfigurationsActionID),
		{Label: tr.SettingsDeployment(), Items: []desktop.MenuItem{
			w.menuAction(tr, deploymentUploadDefaultID),
			w.menuAction(tr, deploymentUploadID),
			w.menuAction(tr, deploymentDownloadDefaultID),
			w.menuAction(tr, deploymentDownloadID),
			w.menuAction(tr, deploymentSyncID),
			w.menuAction(tr, deploymentDeleteID),
			{Separator: true},
			w.menuAction(tr, deploymentToggleAutoID),
			w.menuAction(tr, deploymentBrowseRemoteID),
			w.menuAction(tr, deploymentOpenBrowserID),
			w.menuAction(tr, deploymentConfigureID),
		}},
	}

	windowItems := []desktop.MenuItem{
		{Label: tr.ToolWindowLayouts(), Items: w.dockLayoutsMenu(tr)},
		{Label: tr.ActiveToolWindow(), Items: []desktop.MenuItem{
			w.menuAction(tr, hideDockID),
			w.menuAction(tr, hideDockSideID),
			w.menuAction(tr, maximizeDockID),
			{Label: tr.ResizeToolWindow(), Items: []desktop.MenuItem{
				w.menuAction(tr, resizeDocks[0].id),
				w.menuAction(tr, resizeDocks[1].id),
				w.menuAction(tr, resizeDocks[2].id),
				w.menuAction(tr, resizeDocks[3].id),
			}},
			{Separator: true},
			w.menuAction(tr, lastDockID),
			w.menuAction(tr, focusEditorID),
		}},
		{Label: tr.EditorTabs(), Items: w.editorTabsMenu(tr)},
		{Separator: true},
		w.menuAction(tr, newWindowActionID),
		w.menuAction(tr, detachProjectTabID),
		w.menuAction(tr, mergeProjectWindowsID),
		{Separator: true},
		w.menuAction(tr, nextProjectTabID),
		w.menuAction(tr, prevProjectTabID),
		w.menuAction(tr, nextProjectWindowID),
		w.menuAction(tr, prevProjectWindowID),
		{Separator: true},
		{Role: desktop.MenuMinimize},
		{Role: desktop.MenuZoom},
		{Role: desktop.MenuToggleFullScreen},
		{Role: desktop.MenuClose},
		{Separator: true},
		{Role: desktop.MenuBringAllToFront},
	}

	helpItems := []desktop.MenuItem{
		w.menuAction(tr, findActionID),
		w.menuAction(tr, keymapReferenceActionID),
		{Separator: true},
		w.menuAction(tr, showLogActionID),
		w.menuAction(tr, "app.checkForUpdates"),
		{Separator: true},
		w.menuAction(tr, aboutActionID),
	}

	var menus []desktop.MenuItem
	if macOS {
		aboutItem := w.menuAction(tr, aboutActionID)
		aboutItem.Role = desktop.MenuAbout
		menus = append(menus, desktop.MenuItem{Label: tr.AppName(), Items: []desktop.MenuItem{
			aboutItem,
			w.menuAction(tr, "app.checkForUpdates"),
			{Separator: true},
			w.menuAction(tr, settingsActionID),
			{Separator: true},
			{Role: desktop.MenuServices},
			{Separator: true},
			{Label: tr.AppHide(), Role: desktop.MenuHide},
			{Label: tr.AppHideOthers(), Role: desktop.MenuHideOthers},
			{Label: tr.AppShowAll(), Role: desktop.MenuShowAll},
			{Separator: true},
			{Label: tr.AppQuit(), Role: desktop.MenuQuit},
		}})
	}
	menus = append(menus,
		desktop.MenuItem{Label: tr.FileMenu(), Items: fileItems},
		desktop.MenuItem{Label: tr.EditMenu(), Items: editItems},
		desktop.MenuItem{Label: tr.ViewMenu(), Items: viewItems},
		desktop.MenuItem{Label: tr.NavigateMenu(), Items: navigateItems},
		desktop.MenuItem{Label: tr.CodeMenu(), Items: codeItems},
		desktop.MenuItem{Label: tr.RefactorMenu(), Items: refactorItems},
		desktop.MenuItem{Label: tr.BuildMenu(), Items: buildItems},
		desktop.MenuItem{Label: tr.RunMenu(), Items: runItems},
		desktop.MenuItem{Label: tr.Git(), Items: gitItems},
		desktop.MenuItem{Label: tr.ToolsMenu(), Items: toolsItems},
		desktop.MenuItem{Label: tr.WindowMenu(), Role: desktop.MenuWindowMenu, Items: windowItems},
		desktop.MenuItem{Label: tr.HelpMenu(), Role: desktop.MenuHelpMenu, Items: helpItems},
	)
	return applicationMenuItems(menus)
}

func applicationMenuItems(items []desktop.MenuItem) []desktop.MenuItem {
	for i := range items {
		// Native menu key equivalents take one stroke. NSGo dispatches sequences.
		if len(strings.Fields(items[i].Shortcut)) > 1 {
			items[i].Shortcut = ""
		}
		items[i].Items = applicationMenuItems(items[i].Items)
	}
	return items
}

func (w *workbench) appearanceMenu(tr locales.Messages) []desktop.MenuItem {
	return []desktop.MenuItem{
		w.menuAction(tr, distractionFreeActionID),
		w.menuAction(tr, toggleFullScreenActionID),
		w.menuAction(tr, "appearance.compact"),
		{Separator: true},
		w.menuAction(tr, "view.zoomIn"),
		w.menuAction(tr, "view.zoomOut"),
		w.menuAction(tr, "view.resetZoom"),
		{Separator: true},
		w.menuAction(tr, toggleThemeActionID),
		{Separator: true},
		w.menuAction(tr, toggleToolbarActionID),
		w.menuAction(tr, toggleToolBarsActionID),
		{Label: tr.MenuNavigationBar(), Items: []desktop.MenuItem{
			w.menuAction(tr, navBarTopActionID),
			w.menuAction(tr, navBarStatusBarActionID),
			w.menuAction(tr, navBarHiddenActionID),
		}},
		w.menuAction(tr, toggleStatusBarActionID),
	}
}
