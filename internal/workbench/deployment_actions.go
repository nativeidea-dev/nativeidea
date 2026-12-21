package workbench

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"net/url"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	deploymentUploadDefaultID   = "deployment.uploadToDefault"
	deploymentUploadID          = "deployment.uploadTo"
	deploymentDownloadDefaultID = "deployment.downloadFromDefault"
	deploymentDownloadID        = "deployment.downloadFrom"
	deploymentDeleteID          = "deployment.deleteFromServer"
	deploymentSyncDefaultID     = "deployment.syncWithDefault"
	deploymentSyncID            = "deployment.syncWith"
	deploymentToggleAutoID      = "deployment.toggleAutoUpload"
	deploymentBrowseRemoteID    = "deployment.browseRemoteHost"
	deploymentOpenBrowserID     = "deployment.openInBrowser"
	deploymentConfigureID       = "deployment.configure"
	deploymentSyncDialogID      = "deployment.sync-dialog"
)

type deploymentTransferKind uint8

const (
	deploymentUploadKind deploymentTransferKind = iota
	deploymentDownloadKind
	deploymentDeleteKind
)

func (w *workbench) deploymentActionReason(tr locales.Messages, targets bool) string {
	if w.project.Get() == nil {
		return tr.RequiresProject()
	}
	if targets && len(w.deploymentTargetPaths(w.project.Get())) == 0 {
		return tr.DeploymentNoTargets()
	}
	settings := w.effectiveDeploymentSettings(w.project.Get().root.Path)
	if len(settings.Servers) == 0 && len(settings.Groups) == 0 {
		return tr.DeploymentNoServers()
	}
	return ""
}

func (w *workbench) deploymentActions(projectRequired func(locales.Messages) string) actionCatalog {
	menu := locales.Messages.ToolsMenu
	withTargets := func(tr locales.Messages) string {
		if reason := projectRequired(tr); reason != "" {
			return reason
		}
		return w.deploymentActionReason(tr, true)
	}
	withoutTargets := func(tr locales.Messages) string {
		if reason := projectRequired(tr); reason != "" {
			return reason
		}
		return w.deploymentActionReason(tr, false)
	}
	return actionCatalog{
		{id: deploymentUploadDefaultID, label: locales.Messages.DeploymentUploadTo, menu: menu, reason: withTargets,
			run: func() { w.runDeploymentDefault(deploymentUploadKind) }},
		{id: deploymentUploadID, label: locales.Messages.DeploymentUploadTo, menu: menu, reason: withTargets,
			run: func() { w.chooseDeploymentServer(deploymentUploadKind, nil) }},
		{id: deploymentDownloadDefaultID, label: locales.Messages.DeploymentDownloadFrom, menu: menu, reason: withTargets,
			run: func() { w.runDeploymentDefault(deploymentDownloadKind) }},
		{id: deploymentDownloadID, label: locales.Messages.DeploymentDownloadFrom, menu: menu, reason: withTargets,
			run: func() { w.chooseDeploymentServer(deploymentDownloadKind, nil) }},
		{id: deploymentDeleteID, label: func(tr locales.Messages) string { return tr.DeploymentDeleteFromServer(tr.SettingsDeploymentServer()) }, menu: menu, reason: withTargets,
			run: func() { w.runDeploymentDefault(deploymentDeleteKind) }},
		{id: deploymentSyncDefaultID, label: locales.Messages.DeploymentSyncWith, menu: menu, reason: withTargets,
			run: func() { w.runDeploymentSyncDefault() }},
		{id: deploymentSyncID, label: locales.Messages.DeploymentSyncWith, menu: menu, reason: withTargets,
			run: func() { w.chooseDeploymentServer(deploymentSyncKind, nil) }},
		{id: deploymentToggleAutoID, label: locales.Messages.DeploymentToggleAutoUpload, menu: menu, reason: withoutTargets,
			checked: func() bool {
				if tree := w.project.Get(); tree != nil {
					return w.effectiveDeploymentSettings(tree.root.Path).AutoUpload != workspace.AutoUploadNever
				}
				return false
			}, run: w.toggleDeploymentAutoUpload},
		{id: deploymentBrowseRemoteID, label: locales.Messages.DeploymentBrowseRemoteHost, menu: menu, reason: withoutTargets,
			run: func() { w.runDeploymentBrowseRemote() }},
		{id: deploymentOpenBrowserID, label: locales.Messages.DeploymentOpenInBrowser, menu: menu, reason: withTargets,
			run: func() { w.openDeploymentInBrowser(nil) }},
		{id: deploymentConfigureID, label: locales.Messages.DeploymentConfigure, menu: menu,
			reason: projectRequired, run: func() { w.showSettingsPage(deploymentSettingsPage) }},
	}
}

func (w *workbench) deploymentTargetPaths(tree *projectTree) []string {
	if tree == nil {
		return nil
	}
	var values []string
	explicitTreeSelection := tree.deploymentTargets.Get() != nil
	if explicitTreeSelection {
		values = append(values, tree.deploymentTargets.Get()...)
	} else {
		switch w.pane.Get() {
		case gitPaneID, commitPaneID, "changes":
			if selected := tree.git.selected.Get().change.Path; selected != "" {
				values = append(values, selected)
			}
		case "project":
			if selected := tree.selected.Get(); selected != "" && !strings.HasPrefix(selected, "\x00") {
				values = append(values, selected)
			}
		}
	}
	if len(values) == 0 && !explicitTreeSelection {
		if active := w.active.Get(); active != nil && active.disk != nil && filepath.IsLocal(active.path.Get()) {
			values = append(values, active.path.Get())
		}
	}
	paths := make([]string, 0, len(values))
	for _, value := range values {
		absolute := absoluteDocumentPath(tree, value)
		if absolute == "" {
			continue
		}
		absolute, err := filepath.Abs(absolute)
		if err != nil {
			continue
		}
		relative, err := filepath.Rel(tree.root.Path, absolute)
		if err != nil || !filepath.IsLocal(relative) || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			continue
		}
		paths = append(paths, filepath.Clean(absolute))
	}
	slices.SortFunc(paths, func(a, b string) int {
		if len(a) != len(b) {
			return len(a) - len(b)
		}
		return strings.Compare(a, b)
	})
	collapsed := make([]string, 0, len(paths))
	for _, candidate := range slices.Compact(paths) {
		covered := false
		for _, parent := range collapsed {
			relative, err := filepath.Rel(parent, candidate)
			if err == nil && (relative == "." || relative == ".." || !strings.HasPrefix(relative, ".."+string(filepath.Separator)) && filepath.IsLocal(relative)) {
				covered = true
				break
			}
		}
		if !covered {
			collapsed = append(collapsed, candidate)
		}
	}
	return collapsed
}

func (w *workbench) deploymentServerName(settings workspace.DeploymentSettings, id string) string {
	for _, server := range settings.Servers {
		if server.ID == id {
			return server.Name
		}
	}
	for _, group := range settings.Groups {
		if group.ID == id {
			return group.Name
		}
	}
	return id
}

func deploymentServerIDsForKind(settings workspace.DeploymentSettings, kind deploymentTransferKind) []string {
	ids := make([]string, 0, len(settings.Servers)+len(settings.Groups))
	for _, server := range settings.Servers {
		ids = append(ids, server.ID)
	}
	if kind == deploymentUploadKind {
		for _, group := range settings.Groups {
			ids = append(ids, group.ID)
		}
	}
	return ids
}

func deploymentServerIDForSingleTransfer(settings workspace.DeploymentSettings, id string) string {
	if _, ok := deploymentServerByID(settings, id); ok {
		return id
	}
	for _, group := range settings.Groups {
		if group.ID == id && len(group.Servers) > 0 {
			return group.Servers[0]
		}
	}
	return ""
}

func (w *workbench) deploymentDefaultServerID(settings workspace.DeploymentSettings) string {
	if settings.DefaultServer != "" {
		return settings.DefaultServer
	}
	if len(settings.Servers) == 1 {
		return settings.Servers[0].ID
	}
	if len(settings.Groups) == 1 && len(settings.Servers) == 0 {
		return settings.Groups[0].ID
	}
	return ""
}

func (w *workbench) deploymentPopupPoint() core.Point {
	size := w.cx.Env().Window()
	return core.Point{X: size.Width * .34, Y: core.Points(w.metrics().header)}
}

func (w *workbench) chooseDeploymentServer(kind deploymentTransferKind, explicit []string) {
	tree := w.project.Get()
	if tree == nil {
		return
	}
	paths := explicit
	if len(paths) == 0 {
		paths = w.deploymentTargetPaths(tree)
	}
	if len(paths) == 0 {
		w.notifyGroup(tree, notificationSystem, icons.Warning, locales.For(w.cx).DeploymentUploadTo(), locales.For(w.cx).DeploymentNoTargets())
		return
	}
	settings := w.effectiveDeploymentSettings(tree.root.Path)
	tr := locales.For(w.cx)
	items := make([]desktop.MenuItem, 0, len(settings.Servers)+len(settings.Groups)+2)
	for _, id := range deploymentServerIDsForKind(settings, kind) {
		serverID := id
		items = append(items, desktop.MenuItem{Label: w.deploymentServerName(settings, id), Icon: desktop.MenuIcon{SVG: icons.Remote.SVG(w.cx.Dark(), 14)}, OnSelect: func() {
			if kind == deploymentSyncKind {
				w.startDeploymentSync(tree, settings, serverID, paths)
				return
			}
			w.startDeploymentTransfer(tree, settings, serverID, paths, kind)
		}})
	}
	if kind == deploymentUploadKind && explicit == nil {
		items = append(items, desktop.MenuItem{Separator: true}, desktop.MenuItem{Label: tr.DeploymentConfigure(), Icon: desktop.MenuIcon{SVG: icons.Settings.SVG(w.cx.Dark(), 14)}, OnSelect: func() { w.showSettingsPage(deploymentSettingsPage) }})
	}
	showPopupMenu(w.cx, items, w.deploymentPopupPoint(), nil)
}

func (w *workbench) runDeploymentDefault(kind deploymentTransferKind) {
	tree := w.project.Get()
	if tree == nil {
		return
	}
	paths := w.deploymentTargetPaths(tree)
	settings := w.effectiveDeploymentSettings(tree.root.Path)
	serverID := w.deploymentDefaultServerID(settings)
	if serverID == "" {
		w.chooseDeploymentServer(kind, paths)
		return
	}
	if kind != deploymentUploadKind {
		serverID = deploymentServerIDForSingleTransfer(settings, serverID)
		if serverID == "" {
			w.chooseDeploymentServer(kind, paths)
			return
		}
	}
	w.startDeploymentTransfer(tree, settings, serverID, paths, kind)
}

func (w *workbench) deploymentCoverageOK(tree *projectTree, settings workspace.DeploymentSettings, serverID string, paths []string) bool {
	if len(paths) == 0 {
		return false
	}
	for _, coverage := range tree.root.DeploymentCoverage(settings, paths) {
		if coverage.Server == serverID && len(coverage.Paths) > 0 {
			return true
		}
	}
	for _, group := range settings.Groups {
		if group.ID != serverID {
			continue
		}
		for _, member := range group.Servers {
			if w.deploymentCoverageOK(tree, settings, member, paths) {
				return true
			}
		}
	}
	return false
}

func (w *workbench) startDeploymentTransfer(tree *projectTree, settings workspace.DeploymentSettings, serverID string, paths []string, kind deploymentTransferKind) {
	if tree == nil || w.project.Get() != tree || len(paths) == 0 {
		return
	}
	if kind != deploymentUploadKind {
		serverID = deploymentServerIDForSingleTransfer(settings, serverID)
		if serverID == "" {
			return
		}
	}
	tr := locales.For(w.cx)
	if !w.deploymentCoverageOK(tree, settings, serverID, paths) {
		w.notifyGroup(tree, notificationSystem, icons.Warning, tr.DeploymentUploadTo(), tr.DeploymentNoMapping())
		return
	}
	settings = workspace.CloneDeploymentSettings(settings)
	paths = slices.Clone(paths)
	credentials := w.deploymentCredentialSnapshot()
	go func() {
		settings, secretErr := w.deploymentSettingsWithSecrets(w.cx.Secrets(), tree.ctx, settings, tree.root.Path, credentials)
		var report workspace.DeploymentTransferReport
		var err error = secretErr
		if err == nil {
			switch kind {
			case deploymentUploadKind:
				report, err = tree.root.DeployUpload(tree.ctx, settings, serverID, paths, nil)
			case deploymentDownloadKind:
				report, err = tree.root.DeployDownload(tree.ctx, settings, serverID, paths, nil)
			case deploymentDeleteKind:
				report, err = tree.root.DeployDeleteRemote(tree.ctx, settings, serverID, paths, nil)
			}
		}
		w.cx.Post(func() {
			if w.project.Get() != tree {
				return
			}
			w.finishDeploymentTransfer(tree, tr, report, err, kind, w.deploymentServerName(settings, serverID))
		})
	}()
}

func (w *workbench) finishDeploymentTransfer(tree *projectTree, tr locales.Messages, report workspace.DeploymentTransferReport, err error, kind deploymentTransferKind, server string) {
	if err != nil {
		w.notifyGroup(tree, notificationSystem, icons.Error, tr.DeploymentUploadTo(), tr.DeploymentTransferError(w.reason(err)))
		return
	}
	action := tr.DeploymentUploadTo()
	icon := icons.Export
	if kind == deploymentDownloadKind {
		action, icon = tr.DeploymentDownloadFrom(), icons.Download
	} else if kind == deploymentDeleteKind {
		action, icon = tr.DeploymentDeleteFromServer(server), icons.Delete
	}
	body := tr.DeploymentTransferComplete(action, strconv.Itoa(report.Files))
	if report.Skipped > 0 {
		body += " · " + tr.DeploymentTransferSkipped(strconv.Itoa(report.Skipped))
	}
	if len(report.Errors) > 0 {
		body += " · " + tr.DeploymentTransferFailed(strconv.Itoa(len(report.Errors)))
	}
	if len(report.Errors) > 0 {
		w.notifyGroup(tree, notificationSystem, icons.Warning, action, body)
	} else {
		w.notifyGroup(tree, notificationSystem, icon, action, body)
	}
}

func (w *workbench) toggleDeploymentAutoUpload() {
	tree := w.project.Get()
	if tree == nil {
		return
	}
	state := workspace.CloneDeploymentSettingsState(w.deployment.Get())
	settings, overridden := state.Projects[tree.root.Path]
	if !overridden {
		settings = state.Global
	}
	settings = workspace.NormalizeDeploymentSettings(settings)
	if settings.AutoUpload == workspace.AutoUploadNever {
		settings.AutoUpload = workspace.AutoUploadAlways
	} else {
		settings.AutoUpload = workspace.AutoUploadNever
	}
	if overridden {
		state.Projects[tree.root.Path] = settings
	} else {
		state.Global = settings
	}
	if err := w.deployment.Set(state); err != nil {
		w.notifyGroup(tree, notificationSystem, icons.Error, locales.For(w.cx).DeploymentToggleAutoUpload(), w.reason(err))
		return
	}
	tr := locales.For(w.cx)
	if settings.AutoUpload == workspace.AutoUploadNever {
		w.notifyGroup(tree, notificationSystem, icons.Info, tr.DeploymentToggleAutoUpload(), tr.DeploymentAutoUploadDisabled())
	} else {
		w.notifyGroup(tree, notificationSystem, icons.Success, tr.DeploymentToggleAutoUpload(), tr.DeploymentAutoUploadEnabled())
	}
}

func (w *workbench) runDeploymentBrowseRemote() {
	tree := w.project.Get()
	if tree == nil {
		return
	}
	settings := w.effectiveDeploymentSettings(tree.root.Path)
	servers := deploymentRemoteServers(settings)
	if len(servers) == 0 {
		w.showSettingsPage(deploymentSettingsPage)
		return
	}
	serverID := w.deploymentDefaultServerID(settings)
	if _, ok := deploymentRemoteServer(settings, serverID); !ok {
		serverID = ""
	}
	if serverID == "" && len(servers) == 1 {
		serverID = servers[0].ID
	}
	if serverID != "" {
		tree.remoteHost.serverID.Set(serverID)
	}
	if !w.hideFocusedDock(tree, remoteHostPaneID) {
		tree.docks.show(remoteHostPaneID)
		w.focusDock(tree, remoteHostPaneID, func() { tree.docks.contentRefs[remoteHostPaneID].Focus() })
	}
}

func deploymentServerByID(settings workspace.DeploymentSettings, id string) (workspace.DeploymentServer, bool) {
	for _, server := range settings.Servers {
		if server.ID == id {
			return server, true
		}
	}
	return workspace.DeploymentServer{}, false
}

func (w *workbench) openDeploymentInBrowser(explicit []string) {
	tree := w.project.Get()
	if tree == nil {
		return
	}
	paths := explicit
	if len(paths) == 0 {
		paths = w.deploymentTargetPaths(tree)
	}
	settings := w.effectiveDeploymentSettings(tree.root.Path)
	serverID := w.deploymentDefaultServerID(settings)
	if serverID == "" || len(paths) == 0 {
		w.notifyGroup(tree, notificationSystem, icons.Warning, locales.For(w.cx).DeploymentOpenInBrowser(), locales.For(w.cx).DeploymentBrowserUnavailable())
		return
	}
	target, ok := deploymentWebURL(tree, settings, serverID, paths[0])
	if !ok {
		w.notifyGroup(tree, notificationSystem, icons.Warning, locales.For(w.cx).DeploymentOpenInBrowser(), locales.For(w.cx).DeploymentBrowserUnavailable())
		return
	}
	w.cx.OpenURL(target, nil)
}

func deploymentWebURL(tree *projectTree, settings workspace.DeploymentSettings, serverID, value string) (string, bool) {
	server, ok := deploymentServerByID(settings, serverID)
	if !ok {
		for _, group := range settings.Groups {
			if group.ID == serverID && len(group.Servers) > 0 {
				server, ok = deploymentServerByID(settings, group.Servers[0])
				break
			}
		}
	}
	if !ok || strings.TrimSpace(server.WebURL) == "" {
		return "", false
	}
	absolute := absoluteDocumentPath(tree, value)
	relative, err := filepath.Rel(tree.root.Path, absolute)
	if err != nil || !filepath.IsLocal(relative) {
		return "", false
	}
	webPath := strings.TrimPrefix(filepath.ToSlash(relative), "./")
	bestLocal := ""
	for _, mapping := range server.Mappings {
		local := strings.TrimSpace(mapping.Local)
		localRoot := tree.root.Path
		if local != "" && local != "." {
			if filepath.IsAbs(local) {
				localRoot = filepath.Clean(local)
			} else {
				localRoot = filepath.Join(tree.root.Path, filepath.FromSlash(local))
			}
		}
		mappingRelative, relErr := filepath.Rel(localRoot, absolute)
		if relErr != nil || mappingRelative == ".." || strings.HasPrefix(mappingRelative, ".."+string(filepath.Separator)) || !filepath.IsLocal(mappingRelative) {
			continue
		}
		if len(localRoot) < len(bestLocal) {
			continue
		}
		bestLocal = localRoot
		base := mapping.Web
		if base == "" {
			base = mapping.Deployment
		}
		webPath = strings.Trim(strings.TrimSpace(base), "/")
		if mappingRelative != "." {
			webPath = path.Join(webPath, filepath.ToSlash(mappingRelative))
		}
	}
	parsed, err := url.Parse(server.WebURL)
	if err != nil {
		return "", false
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/") + "/" + strings.TrimLeft(webPath, "/")
	return parsed.String(), true
}

func (w *workbench) deploymentContextMenuItems(tr locales.Messages, tree *projectTree, pathValue string) []desktop.MenuItem {
	if tree == nil || pathValue == "" || strings.HasPrefix(pathValue, "\x00") {
		return nil
	}
	paths := []string{absoluteDocumentPath(tree, pathValue)}
	settings := w.effectiveDeploymentSettings(tree.root.Path)
	deleteServerName := w.deploymentServerName(settings, w.deploymentDefaultServerID(settings))
	if deleteServerName == "" {
		deleteServerName = tr.SettingsDeploymentServer()
	}
	sub := []desktop.MenuItem{
		{Label: tr.DeploymentUploadTo(), Icon: desktop.MenuIcon{SVG: icons.Export.SVG(w.cx.Dark(), 14)}, Items: w.deploymentServerMenu(tr, tree, settings, paths, deploymentUploadKind)},
		{Label: tr.DeploymentDownloadFrom(), Icon: desktop.MenuIcon{SVG: icons.Download.SVG(w.cx.Dark(), 14)}, Items: w.deploymentServerMenu(tr, tree, settings, paths, deploymentDownloadKind)},
		{Label: tr.DeploymentDeleteFromServer(deleteServerName), Icon: desktop.MenuIcon{SVG: icons.Delete.SVG(w.cx.Dark(), 14)}, OnSelect: func() {
			serverID := w.deploymentDefaultServerID(settings)
			if serverID == "" {
				showPopupMenu(w.cx, w.deploymentServerMenu(tr, tree, settings, paths, deploymentDeleteKind), w.deploymentPopupPoint(), nil)
				return
			}
			w.startDeploymentTransfer(tree, settings, serverID, paths, deploymentDeleteKind)
		}},
		{Label: tr.DeploymentSyncWith(), Icon: desktop.MenuIcon{SVG: icons.Refresh.SVG(w.cx.Dark(), 14)}, Items: w.deploymentServerMenu(tr, tree, settings, paths, deploymentSyncKind)},
		{Label: tr.DeploymentOpenInBrowser(), Icon: desktop.MenuIcon{SVG: icons.ExternalLink.SVG(w.cx.Dark(), 14)}, OnSelect: func() { w.openDeploymentInBrowser(paths) }},
		{Separator: true},
		{Label: tr.DeploymentConfigure(), Icon: desktop.MenuIcon{SVG: icons.Settings.SVG(w.cx.Dark(), 14)}, OnSelect: func() { w.showSettingsPage(deploymentSettingsPage) }},
	}
	return []desktop.MenuItem{
		{Separator: true},
		{Label: tr.SettingsDeployment(), Icon: desktop.MenuIcon{SVG: icons.Remote.SVG(w.cx.Dark(), 14)}, Items: sub},
	}
}

const deploymentSyncKind deploymentTransferKind = 4

func (w *workbench) deploymentServerMenu(tr locales.Messages, tree *projectTree, settings workspace.DeploymentSettings, paths []string, kind deploymentTransferKind) []desktop.MenuItem {
	items := make([]desktop.MenuItem, 0, len(settings.Servers)+len(settings.Groups))
	for _, id := range deploymentServerIDsForKind(settings, kind) {
		serverID := id
		items = append(items, desktop.MenuItem{Label: w.deploymentServerName(settings, id), Icon: desktop.MenuIcon{SVG: icons.Remote.SVG(w.cx.Dark(), 14)}, OnSelect: func() {
			if kind == deploymentSyncKind {
				w.startDeploymentSync(tree, settings, serverID, paths)
				return
			}
			w.startDeploymentTransfer(tree, settings, serverID, paths, kind)
		}})
	}
	if len(items) == 0 {
		items = append(items, desktop.MenuItem{Label: tr.DeploymentConfigure(), OnSelect: func() { w.showSettingsPage(deploymentSettingsPage) }})
	}
	return items
}

func (w *workbench) runDeploymentSyncDefault() {
	tree := w.project.Get()
	if tree == nil {
		return
	}
	paths := w.deploymentTargetPaths(tree)
	settings := w.effectiveDeploymentSettings(tree.root.Path)
	serverID := w.deploymentDefaultServerID(settings)
	if serverID == "" {
		w.chooseDeploymentServer(deploymentSyncKind, paths)
		return
	}
	serverID = deploymentServerIDForSingleTransfer(settings, serverID)
	if serverID == "" {
		w.chooseDeploymentServer(deploymentSyncKind, paths)
		return
	}
	w.startDeploymentSync(tree, settings, serverID, paths)
}

func (w *workbench) startDeploymentSync(tree *projectTree, settings workspace.DeploymentSettings, serverID string, paths []string) {
	if tree == nil || len(paths) == 0 {
		return
	}
	_, ok := deploymentServerByID(settings, serverID)
	if !ok {
		serverID = deploymentServerIDForSingleTransfer(settings, serverID)
		_, ok = deploymentServerByID(settings, serverID)
	}
	if !ok {
		w.notifyGroup(tree, notificationSystem, icons.Warning, locales.For(w.cx).DeploymentSyncTitle(), locales.For(w.cx).DeploymentNoServers())
		return
	}
	w.deploymentSyncDialog = &deploymentSyncDialog{tree: tree, settings: workspace.CloneDeploymentSettings(settings), serverID: serverID, targets: slices.Clone(paths), invoker: core.FocusedRef(w.cx), loading: core.NewSignal(w.cx, true), busy: core.NewSignal(w.cx, false), entries: core.NewSignalFunc(w.cx, []workspace.DeploymentSyncEntry(nil), slices.Equal), choices: core.NewSignalFunc(w.cx, map[string]workspace.DeploymentSyncAction{}, maps.Equal), selected: core.NewSignal(w.cx, ""), preview: core.NewSignal(w.cx, (*deploymentSyncPreview)(nil)), errorText: core.NewSignal(w.cx, "")}
	w.openDialog.Set(deploymentSyncDialogID)
	d := w.deploymentSyncDialog
	credentials := w.deploymentCredentialSnapshot()
	go func() {
		settingsWithSecrets, secretErr := w.deploymentSettingsWithSecrets(w.cx.Secrets(), tree.ctx, d.settings, tree.root.Path, credentials)
		entriesByPath := make(map[string]workspace.DeploymentSyncEntry)
		var entries []workspace.DeploymentSyncEntry
		err := secretErr
		if err == nil {
			for _, target := range d.targets {
				var compared []workspace.DeploymentSyncEntry
				compared, err = tree.root.DeployCompare(tree.ctx, settingsWithSecrets, serverID, target, nil)
				if err != nil {
					break
				}
				for _, entry := range compared {
					entriesByPath[entry.Path] = entry
				}
			}
		}
		if err == nil {
			entries = make([]workspace.DeploymentSyncEntry, 0, len(entriesByPath))
			for _, entry := range entriesByPath {
				entries = append(entries, entry)
			}
			slices.SortFunc(entries, func(a, b workspace.DeploymentSyncEntry) int { return strings.Compare(a.Path, b.Path) })
		}
		w.cx.Post(func() {
			if w.deploymentSyncDialog != d || w.project.Get() != tree {
				return
			}
			d.loading.Set(false)
			if err != nil {
				d.errorText.Set(w.reason(err))
				return
			}
			d.entries.Set(entries)
			choices := make(map[string]workspace.DeploymentSyncAction, len(entries))
			for _, entry := range entries {
				switch entry.Status {
				case workspace.DeploymentLocalOnly, workspace.DeploymentLocalNewer, workspace.DeploymentDifferent:
					choices[entry.Path] = workspace.DeploymentUpload
				case workspace.DeploymentRemoteOnly, workspace.DeploymentRemoteNewer:
					choices[entry.Path] = workspace.DeploymentDownload
				}
			}
			d.choices.Set(choices)
			if len(entries) != 0 {
				w.selectDeploymentSyncEntry(d, &entries[0], false)
			}
		})
	}()
}

type deploymentSyncDialog struct {
	tree              *projectTree
	settings          workspace.DeploymentSettings
	serverID          string
	targets           []string
	invoker           *core.Ref
	loading           *core.Signal[bool]
	busy              *core.Signal[bool]
	entries           *core.Signal[[]workspace.DeploymentSyncEntry]
	choices           *core.Signal[map[string]workspace.DeploymentSyncAction]
	selected          *core.Signal[string]
	preview           *core.Signal[*deploymentSyncPreview]
	previewGeneration uint64
	previewCancel     context.CancelFunc
	errorText         *core.Signal[string]
}

type deploymentSyncPreview struct {
	comparison *fileComparison
	loading    bool
	message    string
	alert      bool
}

func (w *workbench) selectDeploymentSyncEntry(d *deploymentSyncDialog, entry *workspace.DeploymentSyncEntry, retry bool) {
	if d == nil {
		return
	}
	if entry != nil && d.selected.Get() == entry.Path && !retry {
		return
	}
	if d.previewCancel != nil {
		d.previewCancel()
		d.previewCancel = nil
	}
	d.previewGeneration++
	if entry == nil {
		d.selected.Set("")
		d.preview.Set(nil)
		return
	}
	generation := d.previewGeneration
	selected := *entry
	d.selected.Set(selected.Path)
	d.preview.Set(&deploymentSyncPreview{loading: true})
	localSide := w.comparisonSnapshot(d.tree, selected.Path)
	encoding := w.fileEncodingOptions(d.tree.root.Path, selected.Path)
	ctx, cancel := context.WithCancel(d.tree.ctx)
	d.previewCancel = cancel
	credentials := w.deploymentCredentialSnapshot()
	go func() {
		defer cancel()
		var previewErr error
		binary, tooLarge := false, false
		if selected.Local != nil {
			if selected.Local.Size > workspace.DeploymentTextPreviewLimit {
				tooLarge = true
			} else {
				if localSide.disk == nil {
					localSide, previewErr = readProjectComparisonSide(d.tree, selected.Path, encoding)
				}
				if errors.Is(previewErr, workspace.ErrText) {
					binary, previewErr = true, nil
				}
				if previewErr == nil && localSide.disk != nil {
					binary = localSide.disk.Kind != workspace.TextFile
					tooLarge = localSide.disk.Size() > workspace.DeploymentTextPreviewLimit || int64(len(localSide.text)) > workspace.DeploymentTextPreviewLimit
				}
			}
		}
		var remoteText string
		if previewErr == nil && !binary && !tooLarge && selected.Remote != nil {
			if selected.Remote.Size > workspace.DeploymentTextPreviewLimit {
				tooLarge = true
			} else {
				settings, err := w.deploymentSettingsWithSecrets(w.cx.Secrets(), ctx, d.settings, d.tree.root.Path, credentials)
				if err != nil {
					previewErr = err
				} else {
					var data []byte
					data, previewErr = d.tree.root.DeployReadRemoteFile(ctx, settings, d.serverID, selected.RemotePath, nil)
					if errors.Is(previewErr, workspace.ErrDeploymentPreviewTooLarge) {
						tooLarge, previewErr = true, nil
					} else if previewErr == nil {
						binary = bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data)
						remoteText = strings.TrimPrefix(string(data), "\uFEFF")
					}
				}
			}
		}
		w.cx.Post(func() {
			if w.deploymentSyncDialog != d || w.project.Get() != d.tree || d.previewGeneration != generation {
				return
			}
			d.previewCancel = nil
			switch {
			case previewErr != nil:
				d.preview.Set(&deploymentSyncPreview{message: locales.For(w.cx).DeploymentSyncPreviewFailed(w.reason(previewErr)), alert: true})
			case binary:
				d.preview.Set(&deploymentSyncPreview{message: locales.For(w.cx).DeploymentSyncPreviewBinary()})
			case tooLarge:
				d.preview.Set(&deploymentSyncPreview{message: locales.For(w.cx).DeploymentSyncPreviewTooLarge()})
			default:
				if selected.Local == nil {
					localSide = comparisonSide{}
				}
				localSide.projectPath = selected.Path
				localSide.label = func(tr locales.Messages) string {
					if selected.Local == nil {
						return tr.DeploymentSyncLocalMissing()
					}
					return tr.DeploymentSyncLocalLabel(selected.Path)
				}
				remoteSide := comparisonSide{text: remoteText, language: localSide.language,
					label: func(tr locales.Messages) string {
						if selected.Remote == nil {
							return tr.DeploymentSyncRemoteMissing(w.deploymentServerName(d.settings, d.serverID))
						}
						return tr.DeploymentSyncRemoteLabel(w.deploymentServerName(d.settings, d.serverID), selected.RemotePath)
					}}
				comparison := fileComparison{tree: d.tree, left: localSide, right: remoteSide,
					key:   "deployment-sync\x00" + d.serverID + "\x00" + selected.Path,
					title: func(tr locales.Messages) string { return tr.GitDiffTab(filepath.Base(selected.Path)) }}
				d.preview.Set(&deploymentSyncPreview{comparison: &comparison})
			}
		})
	}()
}

func deploymentSyncStatusLabel(tr locales.Messages, status workspace.DeploymentSyncStatus) string {
	switch status {
	case workspace.DeploymentLocalOnly:
		return tr.DeploymentSyncLocalOnly()
	case workspace.DeploymentRemoteOnly:
		return tr.DeploymentSyncRemoteOnly()
	case workspace.DeploymentLocalNewer:
		return tr.DeploymentSyncLocalNewer()
	case workspace.DeploymentRemoteNewer:
		return tr.DeploymentSyncRemoteNewer()
	case workspace.DeploymentDifferent:
		return tr.DeploymentSyncDifferent()
	default:
		return tr.DeploymentSyncSame()
	}
}

func deploymentSyncActionOptions(tr locales.Messages) []ui.Option[workspace.DeploymentSyncAction] {
	return []ui.Option[workspace.DeploymentSyncAction]{{Value: "", Label: tr.DeploymentSyncSkip()}, {Value: workspace.DeploymentUpload, Label: tr.DeploymentSyncUpload()}, {Value: workspace.DeploymentDownload, Label: tr.DeploymentSyncDownload()}, {Value: workspace.DeploymentDeleteRemote, Label: tr.DeploymentSyncDeleteRemote()}, {Value: workspace.DeploymentDeleteLocal, Label: tr.DeploymentSyncDeleteLocal()}}
}

func (w *workbench) deploymentSyncDialogView(cx *core.Scope) core.Node {
	return core.Show{When: func() bool { return w.openDialog.Get() == deploymentSyncDialogID && w.deploymentSyncDialog != nil }, Then: func(cx *core.Scope) core.Node {
		return w.deploymentSyncDialogContent(cx)
	}}
}

func (w *workbench) deploymentSyncDialogContent(cx *core.Scope) core.Node {
	tr := locales.For(cx)
	d := w.deploymentSyncDialog
	dialog := centeredDialog(cx, 1120)
	dialog.PopupStyle = dialog.PopupStyle.Merge(core.Style{Height: core.Pt(650)})
	title := func() string { return tr.DeploymentSyncWindowTitle(w.deploymentServerName(d.settings, d.serverID)) }
	dialog.TestID, dialog.LabelFunc = "deployment-sync", title
	dialog.DefaultOpen = true
	close := func() {
		if d != nil && !d.busy.Get() {
			w.openDialog.Set("")
		}
	}
	dialog.OnCancel = close
	dialog.OnClose = func() {
		if w.deploymentSyncDialog == d {
			w.deploymentSyncDialog = nil
		}
		if d != nil {
			if d.previewCancel != nil {
				d.previewCancel()
				d.previewCancel = nil
			}
			if d.invoker != nil && w.project.Get() == d.tree {
				d.invoker.Focus()
			}
		}
	}
	choices := func(entry workspace.DeploymentSyncEntry) workspace.DeploymentSyncAction {
		return d.choices.Get()[entry.Path]
	}
	setChoice := func(path string, action workspace.DeploymentSyncAction) {
		d.choices.Update(func(current map[string]workspace.DeploymentSyncAction) map[string]workspace.DeploymentSyncAction {
			next := maps.Clone(current)
			next[path] = action
			return next
		})
	}
	apply := func() {
		if d.loading.Get() || d.busy.Get() {
			return
		}
		var steps []workspace.DeploymentSyncStep
		for _, entry := range d.entries.Get() {
			if action := choices(entry); action != "" {
				steps = append(steps, workspace.DeploymentSyncStep{Path: entry.Path, Action: action})
			}
		}
		if len(steps) == 0 {
			close()
			return
		}
		d.busy.Set(true)
		credentials := w.deploymentCredentialSnapshot()
		go func() {
			settings, secretErr := w.deploymentSettingsWithSecrets(w.cx.Secrets(), d.tree.ctx, d.settings, d.tree.root.Path, credentials)
			report, err := workspace.DeploymentTransferReport{}, secretErr
			if err == nil {
				report, err = d.tree.root.DeploymentSync(d.tree.ctx, settings, d.serverID, steps, nil)
			}
			w.cx.Post(func() {
				if w.deploymentSyncDialog != d || w.project.Get() != d.tree {
					return
				}
				d.busy.Set(false)
				if err != nil {
					d.errorText.Set(w.reason(err))
					return
				}
				w.notifyGroup(d.tree, notificationSystem, icons.Success, tr.DeploymentSyncTitle(), tr.DeploymentSyncApplied(strconv.Itoa(report.Files)))
				close()
			})
		}()
	}
	rows := core.Dynamic(func(cx *core.Scope) core.Node {
		if d.loading.Get() {
			return core.Text{Content: tr.DeploymentSyncLoading(), Style: core.Style{Padding: core.All(16)}, StyleFunc: ui.Colored(role(cx, "textMuted"))}
		}
		entries := d.entries.Get()
		if len(entries) == 0 && d.errorText.Get() == "" {
			return core.Text{Content: tr.DeploymentSyncEmpty(), Style: core.Style{Padding: core.All(16)}, StyleFunc: ui.Colored(role(cx, "textMuted"))}
		}
		children := make([]core.Node, 0, len(entries)+1)
		children = append(children, core.View{Style: row.Merge(core.Style{Gap: 8, Padding: core.Symmetric(4, 10), Borders: core.Edges{Bottom: 1}}), StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} }, Children: []core.Node{
			core.Text{Content: tr.DeploymentSyncPath(), Style: core.Style{FlexGrow: 1}}, core.Text{Content: tr.DeploymentSyncStatus(), Style: core.Style{Width: core.Pt(130)}}, core.Text{Content: tr.DeploymentSyncAction(), Style: core.Style{Width: core.Pt(180)}},
		}})
		for _, entry := range entries {
			current := entry
			children = append(children, core.View{TestID: "deployment-sync.row." + entry.Path, Role: core.RoleRow,
				Selected: func() bool { return d.selected.Get() == current.Path },
				OnPress:  func(core.PressEvent) { w.selectDeploymentSyncEntry(d, &current, false) },
				Style:    row.Merge(core.Style{Gap: 8, Padding: core.Symmetric(3, 10), AlignItems: core.AlignCenter}),
				StyleFunc: func() core.Style {
					if d.selected.Get() == current.Path {
						return core.Style{Background: cx.Palette().Selection}
					}
					return hoverStyle(cx)
				}, Children: []core.Node{
					core.Text{Content: entry.Path, Style: core.Style{FlexGrow: 1, MinWidth: core.Pt(0)}, MaxLines: 1},
					core.Text{Content: deploymentSyncStatusLabel(tr, entry.Status), Style: core.Style{Width: core.Pt(130)}, MaxLines: 1},
					ui.Select[workspace.DeploymentSyncAction]{TestID: "deployment-sync.action." + entry.Path, Options: deploymentSyncActionOptions(tr), Value: func() workspace.DeploymentSyncAction { return choices(current) }, OnChange: func(action workspace.DeploymentSyncAction) { setChoice(current.Path, action) }, Disabled: d.busy.Get, Style: core.Style{Width: core.Pt(180)}},
				}})
		}
		return core.Scroll{TestID: "deployment-sync.files", Style: fill.Merge(core.Style{MinHeight: core.Pt(0)}), Children: children}
	})
	preview := core.Dynamic(func(cx *core.Scope) core.Node {
		current := d.preview.Get()
		if current == nil {
			return core.Text{TestID: "deployment-sync.preview.empty", Content: tr.DeploymentSyncSelectFile(), Style: fill.Merge(core.Style{Padding: core.All(16)}), StyleFunc: ui.Colored(role(cx, "textMuted"))}
		}
		if current.loading {
			return core.Text{TestID: "deployment-sync.preview.loading", Role: core.RoleStatus, Content: tr.DeploymentSyncPreviewLoading(), Style: fill.Merge(core.Style{Padding: core.All(16)}), StyleFunc: ui.Colored(role(cx, "textMuted"))}
		}
		if current.message != "" {
			if current.alert {
				retry := func() {
					path := d.selected.Get()
					for _, entry := range d.entries.Get() {
						if entry.Path == path {
							selected := entry
							w.selectDeploymentSyncEntry(d, &selected, true)
							return
						}
					}
				}
				return core.View{TestID: "deployment-sync.preview.failure", Style: fill.Merge(core.Style{Direction: core.Column, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Gap: 8, Padding: core.All(16)}), Children: []core.Node{
					core.Text{TestID: "deployment-sync.preview.message", Role: core.RoleAlert, Content: current.message, StyleFunc: ui.Colored(role(cx, "textMuted"))},
					ui.Button{TestID: "deployment-sync.preview.retry", Text: tr.DeploymentSyncPreviewRetry(), Variant: ui.ButtonOutline, Size: ui.SizeSmall, OnPress: retry},
				}}
			}
			messageRole := core.RoleStatus
			return core.Text{TestID: "deployment-sync.preview.message", Role: messageRole, Content: current.message, Style: fill.Merge(core.Style{Padding: core.All(16)}), StyleFunc: ui.Colored(role(cx, "textMuted"))}
		}
		if current.comparison == nil {
			return nil
		}
		comparison := *current.comparison
		presentation := &fileDiffPresentation{tree: d.tree, key: comparison.key, title: comparison.title,
			view: func(cx *core.Scope, host fileDiffHost) core.Node { return w.fileComparisonView(cx, comparison, host) }}
		return withPopupMenu(func(cx *core.Scope) core.Node {
			return w.fileComparisonView(cx, comparison, fileDiffHost{close: close, move: func() { w.openFileDiffWindow(presentation) }})
		})
	})
	split := base.ResizablePanelGroup{TestID: "deployment-sync.split", Axis: base.Vertical, Style: fill, HandleLabel: tr.ResizeGitDiff(),
		Panels: []base.ResizablePanel{
			{TestID: "deployment-sync.list-panel", Size: func() core.Points { return 190 }, MinSize: 100, Children: []core.Node{rows}},
			{TestID: "deployment-sync.preview-panel", MinSize: 160, Children: []core.Node{preview}},
		}}
	dialog.Children = []core.Node{
		core.View{Style: fill.Merge(core.Style{Gap: 8, Padding: core.All(12), MinHeight: core.Pt(0)}), Children: []core.Node{centeredDialogTitle(cx, title, close, d.busy.Get), split,
			core.Show{When: func() bool { return d.errorText.Get() != "" }, Then: func(cx *core.Scope) core.Node {
				return core.Text{ContentFunc: d.errorText.Get, Role: core.RoleAlert, Style: core.Style{Padding: core.Symmetric(4, 0)}, StyleFunc: ui.Colored(role(cx, "danger"))}
			}},
			core.View{Style: row.Merge(core.Style{Gap: 8, JustifyContent: core.JustifyEnd}), Children: []core.Node{ui.Button{Text: tr.DeploymentSyncClose(), Variant: ui.ButtonOutline, Disabled: d.busy.Get, OnPress: close}, ui.Button{TestID: "deployment-sync.apply", Text: tr.DeploymentSyncApply(), Variant: ui.ButtonPrimary, Disabled: func() bool { return d.loading.Get() || d.busy.Get() || d.errorText.Get() != "" }, OnPress: apply}}},
		}},
	}
	return dialog
}

func (w *workbench) deploymentSyncKindMenuItems(tree *projectTree, paths []string) []desktop.MenuItem {
	settings := w.effectiveDeploymentSettings(tree.root.Path)
	return w.deploymentServerMenu(locales.For(w.cx), tree, settings, paths, deploymentSyncKind)
}
