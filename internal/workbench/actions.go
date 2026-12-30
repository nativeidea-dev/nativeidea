package workbench

import (
	"encoding/json"
	"slices"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	findActionID = "navigate.findAction"
	gotoLineID   = "navigate.gotoLine"
)

// Workbench actions use the same IDs in the native menus, keymap and Find Action.
// The reason is empty while the command can run. It is evaluated again on dispatch.
type workbenchAction struct {
	id, shortcut           string
	otherKeys              []string
	keywords               []string
	label, menu            func(locales.Messages) string
	reason                 func(locales.Messages) string
	keyWhen                core.KeyWhen
	checked                func() bool
	radio                  bool
	editorOnly             bool
	mouseSelection         bool
	omitDefaultMiddleClick bool
	run                    func()
}

func (a workbenchAction) unavailable(tr locales.Messages, pane string) string {
	if a.reason != nil {
		if reason := a.reason(tr); reason != "" {
			return reason
		}
	}
	if a.editorOnly && pane != "" && pane != "editor" {
		return tr.FocusEditorFirst()
	}
	return ""
}

type actionCatalog []workbenchAction

func (actions actionCatalog) byID(id string) workbenchAction {
	for _, a := range actions {
		if a.id == id {
			return a
		}
	}
	panic("unknown workbench action " + id)
}

func (w *workbench) registerActions() actionCatalog {
	projectRequired := func(tr locales.Messages) string {
		if w.project.Get() == nil {
			return tr.RequiresProject()
		}
		return ""
	}
	remoteProjectRequired := func(tr locales.Messages) string {
		tree := w.project.Get()
		if tree == nil {
			return tr.RequiresProject()
		}
		if tree.remote == nil {
			return tr.RemotePortUnavailable()
		}
		if !tree.trusted.Get() {
			return tr.ProjectRestricted()
		}
		return ""
	}
	remoteDevContainerProjectRequired := func(tr locales.Messages) string {
		tree := w.project.Get()
		if tree == nil {
			return tr.RequiresProject()
		}
		if tree.remote != nil {
			return tr.RemoteDevContainerLocalOnly()
		}
		if !tree.trusted.Get() {
			return tr.ProjectRestricted()
		}
		return ""
	}
	fileRequired := func(tr locales.Messages) string {
		if w.active.Get() == nil {
			return tr.RequiresFile()
		}
		return ""
	}
	editorRequired := func(tr locales.Messages) string {
		document := w.active.Get()
		if document == nil {
			return tr.RequiresFile()
		}
		document.reload.Get()
		if document.input != nil || (document.disk != nil && document.disk.Kind != workspace.TextFile) {
			return tr.RequiresTextEditor()
		}
		if document.composing.Get() || document.find.composing.Get() || document.markdown != nil && document.markdown.findComposing.Get() {
			return tr.FinishComposing()
		}
		return ""
	}
	idleFile := func(tr locales.Messages) string {
		b := w.active.Get()
		if b == nil || b.disk == nil {
			return tr.RequiresFile()
		}
		if b.saving.Get() {
			return tr.SaveInProgress()
		}
		return ""
	}
	editableRequired := func(tr locales.Messages) string {
		if reason := editorRequired(tr); reason != "" {
			return reason
		}
		if w.active.Get().isReadOnly() {
			return tr.FileReadOnly()
		}
		return ""
	}
	hasChanges := func(tr locales.Messages) string {
		if b := w.active.Get(); w.lightEdit.Get() && b != nil && b.disk == nil && b.input == nil && !b.saving.Get() {
			return ""
		}
		if reason := idleFile(tr); reason != "" {
			return reason
		}
		if !w.active.Get().dirty.Get() {
			return tr.RequiresChanges()
		}
		return ""
	}
	projectKey := "alt+1"
	lineKey := "ctrl+g"
	fileKey := "ctrl+shift+n"
	var openKeys []string
	if w.cx.Env().OS() == core.OSMacOS {
		projectKey = "mod+1"
		lineKey = "mod+l"
		fileKey = "mod+shift+o"
		openKeys = []string{welcomeOpenShortcut}
	}
	file, view := locales.Messages.FileMenu, locales.Messages.ViewMenu
	actions := actionCatalog{
		{id: "project.openFolder", label: locales.Messages.OpenFolder, menu: file, shortcut: "mod+o", otherKeys: openKeys, run: w.pickProject},
		{id: "remote.connect", label: locales.Messages.ToolbarRemoteDevelopment, menu: locales.Messages.ToolsMenu, run: w.connectRemoteProject},
		{id: openDevContainerID, label: locales.Messages.WelcomeOpenDevContainer, menu: file, run: w.openDevContainerFromWelcome},
		{id: "remote.reopenInContainer", label: locales.Messages.RemoteReopenInContainer, menu: file, reason: remoteDevContainerProjectRequired,
			run: func() {
				preferences := w.remoteDevelopment.Get()
				preferences.HostKind = remoteDevelopmentDevContainer
				preferences.ProjectPath = w.project.Get().root.Path
				w.connectRemoteProjectWithPreferences(preferences)
			}},
		{id: remoteForwardPortID, label: locales.Messages.RemoteForwardPort, menu: locales.Messages.ToolsMenu, reason: remoteProjectRequired,
			run: func() { w.openDialog.Set(remoteForwardPortID) }},
		{id: "project.close", label: locales.Messages.CloseProject, menu: file, reason: func(tr locales.Messages) string {
			if w.lightEdit.Get() {
				return ""
			}
			return projectRequired(tr)
		}, run: w.closeProject},
		{id: settingsActionID, label: locales.Messages.SettingsMenu, menu: file, shortcut: "mod+,", keyWhen: core.KeyAlways, run: w.showSettings},
		{id: pluginsActionID, label: locales.Messages.ToolbarPlugins, menu: file, run: func() { w.showSettingsPage(fileIconThemesPage) }},
		w.projectStructureAction(projectRequired),
		{id: "app.checkForUpdates", label: locales.Messages.WelcomeCheckForUpdates, menu: locales.Messages.HelpMenu, run: func() {
			w.showSettingsPage(updatesSettingsPage)
			w.checkForUpdates(w.settings)
		}},
		{id: fileEncodingsSettingsPage, label: locales.Messages.SettingsFileEncodings, menu: file, run: func() { w.showSettingsPage(fileEncodingsSettingsPage) }},
		{id: nativeToASCIIActionID, label: locales.Messages.SettingsNativeToASCII, menu: locales.Messages.EditorSettings, run: w.toggleNativeToASCII},
		{id: refreshProjectID, label: locales.Messages.ReloadAllFromDisk, menu: file, reason: projectRequired,
			run: func() { w.syncProject(w.project.Get()) }},
		{id: "document.save", label: locales.Messages.Save, menu: file, reason: hasChanges, run: w.saveActive},
		{id: "file.save", label: locales.Messages.SaveAll, menu: file, shortcut: "mod+s", reason: func(tr locales.Messages) string {
			if b := w.active.Get(); w.lightEdit.Get() && b != nil && b.disk == nil && !b.saving.Get() {
				return ""
			}
			if !slices.ContainsFunc(w.allTabs(), func(b *buffer) bool { return b.dirty.Get() && !b.saving.Get() }) {
				return tr.RequiresChanges()
			}
			return ""
		}, run: w.saveAll},
		{id: "document.saveCopy", label: locales.Messages.SaveCopy, menu: file, reason: func(tr locales.Messages) string {
			if reason := idleFile(tr); reason != "" {
				return reason
			}
			return editableRequired(tr)
		}, run: w.saveCopy},
		{id: "document.reload", label: locales.Messages.Reload, menu: file, reason: idleFile, run: w.reloadActive},
		{id: projectToolID, label: locales.Messages.Project, menu: view, shortcut: projectKey, reason: projectRequired, run: w.activateProject},
		{id: gotoLineID, label: locales.Messages.GoToLine, menu: locales.Messages.NavigateMenu, shortcut: lineKey, keyWhen: core.KeyNotEditing, editorOnly: true, reason: editorRequired, run: w.showGoToLine},
		{id: gotoFileID, label: locales.Messages.GoToFile, menu: locales.Messages.NavigateMenu, shortcut: fileKey, reason: projectRequired,
			run: func() { w.showSearch(filesScope) }},
		{id: searchEverywhereID, label: locales.Messages.SearchEverywhere, menu: locales.Messages.NavigateMenu,
			run: func() { w.showSearch(allScope) }},
		// KeyAuto reserves modified A for Select All in a text input.
		// This binding claims only Shift+Mod+A, including inside the editor.
		{id: findActionID, label: locales.Messages.FindAction, menu: locales.Messages.NavigateMenu, shortcut: "mod+shift+a", keyWhen: core.KeyAlways, run: w.showFindAction},
	}
	actions = append(actions, w.registerTabActions(fileRequired)...)
	actions = append(actions, w.comparisonActions()...)
	actions = append(actions, w.markdownActions()...)
	actions = append(actions, w.viewerActions()...)
	actions = append(actions, w.zoomActions()...)
	actions = append(actions, w.navigationActions()...)
	actions = append(actions, w.editorFindActions(editorRequired)...)
	actions = append(actions, w.findProjectActions(projectRequired)...)
	actions = append(actions, w.structureActions(projectRequired, editorRequired)...)
	actions = append(actions, w.goActions(editableRequired)...)
	actions = append(actions, w.formatActions(editableRequired)...)
	actions = append(actions, w.liveTemplateActions(editorRequired, editableRequired)...)
	actions = append(actions, w.macroActions(editorRequired, editableRequired)...)
	actions = append(actions, w.semanticSearchActions(projectRequired)...)
	actions = append(actions, w.goProblemsAction(projectRequired))
	actions = append(actions, w.terminalActions(projectRequired)...)
	actions = append(actions, w.pythonConsoleActions(projectRequired, editorRequired)...)
	actions = append(actions, w.pythonEditorActions(projectRequired, editableRequired)...)
	actions = append(actions, w.plotsActions(projectRequired)...)
	actions = append(actions, w.jupyterActions(projectRequired, editorRequired)...)
	actions = append(actions, w.executionActions(projectRequired)...)
	actions = append(actions, w.externalToolActions()...)
	actions = append(actions, w.pluginActions(projectRequired)...)
	actions = append(actions, w.coverageActions(projectRequired)...)
	actions = append(actions, w.profilerActions(projectRequired)...)
	actions = append(actions, workbenchAction{id: notificationsID, label: locales.Messages.Notifications, menu: view,
		reason: projectRequired, run: w.toggleNotifications})
	actions = append(actions, w.dockActions(projectRequired)...)
	actions = append(actions, w.dockModeActions()...)
	actions = append(actions, w.layoutActions(projectRequired)...)
	actions = append(actions, w.trustActions(projectRequired)...)
	actions = append(actions, w.debugActions(projectRequired, editableRequired)...)
	actions = append(actions, w.gitActions(projectRequired)...)
	actions = append(actions, w.gitBranchActions(projectRequired)...)
	actions = append(actions, w.gitTagAction())
	actions = append(actions, w.gitResetAction())
	actions = append(actions, w.gitMergeAction())
	actions = append(actions, w.gitRebaseAction())
	actions = append(actions, w.gitLogActions()...)
	actions = append(actions, w.gitPullRequestsActions()...)
	actions = append(actions, w.gitHubIssuesActions()...)
	actions = append(actions, w.gitHubActionsCatalog(projectRequired)...)
	actions = append(actions, w.gitHubExtrasActions(projectRequired)...)
	actions = append(actions, w.gitSubmoduleActions()...)
	actions = append(actions, w.svnActions(projectRequired)...)
	actions = append(actions, w.localHistoryAction())
	actions = append(actions, w.gitWorktreeActions()...)
	actions = append(actions, w.gitStashActions()...)
	actions = append(actions, w.gitConflictActions()...)
	actions = append(actions, w.gitConflictMarkerActions(editorRequired, editableRequired)...)
	actions = append(actions, w.gitOperationActions()...)
	actions = append(actions, w.gitOperationsPopupActions(projectRequired)...)
	actions = append(actions, w.gitRollbackAction())
	actions = append(actions, w.gitRemoteActions()...)
	actions = append(actions, w.gitStagingAction())
	actions = append(actions, w.gitShelfActions()...)
	actions = append(actions, w.gitPatchActions()...)
	actions = append(actions, w.gitChangelistActions()...)
	actions = append(actions, w.deploymentActions(projectRequired)...)
	actions = append(actions, w.todoActions(projectRequired)...)
	actions = append(actions, w.httpActions(projectRequired, editableRequired)...)
	actions = append(actions, w.graphqlActions(projectRequired, editableRequired)...)
	actions = append(actions, w.graphqlIntrospectionActions(editableRequired)...)
	actions = append(actions, w.frameworkActions(projectRequired)...)
	actions = append(actions, w.cppActions(projectRequired, editableRequired, editorRequired)...)
	actions = append(actions, w.swiftActions(projectRequired)...)
	actions = append(actions, w.phpActions(projectRequired, editorRequired)...)
	actions = append(actions, w.refactoringActions(editableRequired)...)
	actions = append(actions, w.tsWebActions(projectRequired, editableRequired)...)
	actions = append(actions, w.servicesActions(projectRequired)...)
	actions = append(actions, w.projectEntryActions(projectRequired)...)
	scratchKey := "ctrl+alt+shift+insert"
	if w.cx.Env().OS() == core.OSMacOS {
		scratchKey = "mod+shift+n"
	}
	actions = append(actions, workbenchAction{id: newScratchID, label: locales.Messages.NewScratch, menu: file, shortcut: scratchKey,
		reason: projectRequired, run: func() { w.openDialog.Set(newScratchID) }})
	actions = append(actions, w.newProjectActions()...)
	actions = append(actions, w.projectTabActions()...)
	actions = append(actions, w.navigateActions(projectRequired, editorRequired)...)
	actions = append(actions, w.registerGroupActions(fileRequired)...)
	actions = append(actions, w.editorCopyActions(editorRequired)...)
	actions = append(actions, w.editorMouseSelectionActions(editorRequired)...)
	actions = append(actions, w.distractionFreeAction())
	actions = append(actions, w.viewModeActions()...)
	actions = append(actions, w.activeEditorToggleActions(editorRequired)...)
	actions = append(actions, w.extendedEditorActions(projectRequired, editorRequired, editableRequired)...)
	actions = append(actions, w.problemNavigationActions(editorRequired)...)
	actions = append(actions, workbenchAction{id: syncOnFocusID, label: locales.Messages.SyncOnFocus, menu: view,
		checked: w.syncOnFocus.Get, run: func() { w.storeSetting(w.syncOnFocus.Set(!w.syncOnFocus.Get())) }})
	actions = append(actions, workbenchAction{id: previewTabsID, label: locales.Messages.EnablePreviewTab, menu: view,
		reason: projectRequired, checked: w.previewTabsEnabled, run: func() {
			prefs := w.editorTabPreferences.Get()
			prefs.Preview = !prefs.Preview
			w.storeSetting(w.setEditorTabPreferences(prefs))
		}})
	for _, scheme := range themeOrder {
		opt := themeOptions[scheme]
		actions = append(actions, workbenchAction{id: "appearance." + opt.id, label: opt.label, menu: view, radio: true,
			checked: func() bool { return w.currentAppearance() == scheme }, run: func() { w.setAppearance(scheme) }})
	}
	actions = append(actions, w.lightEditActions()...)
	actions = append(actions, w.menuBarActions(fileRequired, editorRequired, editableRequired, idleFile)...)
	w.guardExecutionActions(actions)
	return append(actions,
		workbenchAction{id: "appearance.compact", label: locales.Messages.CompactMode, menu: view, checked: w.compact.Get, run: func() { w.storeSetting(w.compact.Set(!w.compact.Get())) }},
		workbenchAction{id: "appearance.toolNames", label: locales.Messages.ShowToolNames, menu: view, checked: w.toolNames.Get,
			run: func() { w.storeSetting(w.setToolNames(!w.toolNames.Get())) }},
	)
}

func (w *workbench) runAction(id string) bool {
	return w.runActionIn(id, w.pane.Get())
}

const maxPluginActionDepth = 8

func (w *workbench) runActionIn(id, pane string) bool {
	return w.runActionInWithArgs(id, pane, nil)
}

func (w *workbench) runActionInWithArgs(id, pane string, args json.RawMessage) bool {
	if w.actionExecDepth >= maxPluginActionDepth {
		return false
	}
	a := w.actions.byID(id)
	tr := locales.For(w.cx)
	if a.run != nil && w.openDialog.Get() == "" && !w.confirming && !w.closing.Get() && a.unavailable(tr, pane) == "" {
		w.actionExecDepth++
		prevArgs := w.pendingActionArgs
		if len(args) > 0 {
			w.pendingActionArgs = append(json.RawMessage(nil), args...)
		} else {
			w.pendingActionArgs = nil
		}
		defer func() {
			w.pendingActionArgs = prevArgs
			w.actionExecDepth--
		}()
		a.run()
		w.presentAction(a, tr)
		return true
	}
	return false
}

func (w *workbench) menuAction(tr locales.Messages, id string) desktop.MenuItem {
	a := w.actions.byID(id)
	item := desktop.MenuItem{Label: a.label(tr), Shortcut: w.primaryShortcut(a),
		Disabled: w.openDialog.Get() != "" || w.closing.Get() || a.unavailable(tr, w.pane.Get()) != "", OnSelect: func() { w.runAction(id) }}
	if a.checked != nil {
		item.Checkable, item.Radio, item.Checked = !a.radio, a.radio, a.checked()
	}
	return item
}
