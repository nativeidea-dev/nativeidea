package workbench

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"unicode"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type deploymentRemoteHost struct {
	serverID   *core.Signal[string]
	source     *core.Signal[string]
	root       *core.Signal[string]
	entries    *core.Signal[map[string][]workspace.DeploymentRemoteEntry]
	expanded   *core.Signal[[]string]
	selected   *core.Signal[string]
	dropTarget *core.Signal[string]
	loading    *core.Signal[bool]
	errorText  *core.Signal[string]
	request    uint64
}

const deploymentRemoteHostPromptID = "deployment.remote-host.prompt"

type deploymentRemoteHostPromptKind uint8

const (
	deploymentRemoteHostNewFolderPrompt deploymentRemoteHostPromptKind = iota
	deploymentRemoteHostRenamePrompt
	deploymentRemoteHostDeletePrompt
)

type deploymentRemoteHostPrompt struct {
	tree      *projectTree
	settings  workspace.DeploymentSettings
	serverID  string
	kind      deploymentRemoteHostPromptKind
	parent    string
	entry     workspace.DeploymentRemoteEntry
	name      *core.Signal[string]
	busy      *core.Signal[bool]
	errorText *core.Signal[string]
	invoker   *core.Ref
}

func newDeploymentRemoteHost(cx *core.Scope) *deploymentRemoteHost {
	return &deploymentRemoteHost{
		serverID: core.NewSignal(cx, ""),
		source:   core.NewSignal(cx, ""),
		root:     core.NewSignal(cx, ""),
		entries: core.NewSignalFunc(cx, map[string][]workspace.DeploymentRemoteEntry{}, func(a, b map[string][]workspace.DeploymentRemoteEntry) bool {
			return false
		}),
		expanded:   core.NewSignalFunc(cx, []string(nil), slices.Equal[[]string]),
		selected:   core.NewSignal(cx, ""),
		dropTarget: core.NewSignal(cx, ""),
		loading:    core.NewSignal(cx, false),
		errorText:  core.NewSignal(cx, ""),
	}
}

func deploymentRemoteServers(settings workspace.DeploymentSettings) []workspace.DeploymentServer {
	settings = workspace.NormalizeDeploymentSettings(settings)
	servers := make([]workspace.DeploymentServer, 0, len(settings.Servers))
	for _, server := range settings.Servers {
		if server.Kind == workspace.DeploymentLocal || server.Kind == workspace.DeploymentSFTP || server.Kind == workspace.DeploymentFTP || server.Kind == workspace.DeploymentFTPS {
			servers = append(servers, server)
		}
	}
	return servers
}

func deploymentRemoteServer(settings workspace.DeploymentSettings, id string) (workspace.DeploymentServer, bool) {
	for _, server := range deploymentRemoteServers(settings) {
		if server.ID == id {
			return server, true
		}
	}
	return workspace.DeploymentServer{}, false
}

func deploymentRemoteSource(settings workspace.DeploymentSettings, serverID string) string {
	return fmt.Sprintf("%s:%#v", serverID, settings)
}

func deploymentRemoteRoot(server workspace.DeploymentServer) string {
	root := strings.TrimSpace(server.RootPath)
	if root == "" {
		return "."
	}
	if server.Kind == workspace.DeploymentSFTP || server.Kind == workspace.DeploymentFTP || server.Kind == workspace.DeploymentFTPS {
		return path.Clean(filepath.ToSlash(root))
	}
	return filepath.Clean(root)
}

func (w *workbench) deploymentRemoteHostRefresh(tree *projectTree, settings workspace.DeploymentSettings, serverID string) {
	if tree == nil || tree.remoteHost == nil {
		return
	}
	server, ok := deploymentRemoteServer(settings, serverID)
	if !ok {
		return
	}
	host := tree.remoteHost
	host.request++
	request := host.request
	source := deploymentRemoteSource(settings, serverID)
	root := deploymentRemoteRoot(server)
	host.source.Set(source)
	host.root.Set(root)
	host.entries.Set(map[string][]workspace.DeploymentRemoteEntry{})
	host.expanded.Set(nil)
	host.selected.Set("")
	host.loading.Set(true)
	host.errorText.Set("")
	credentials := w.deploymentCredentialSnapshot()
	go func() {
		settingsWithSecrets, secretErr := w.deploymentSettingsWithSecrets(w.cx.Secrets(), tree.ctx, settings, tree.root.Path, credentials)
		entries, err := []workspace.DeploymentRemoteEntry(nil), secretErr
		if err == nil {
			entries, err = tree.root.DeployRemoteList(tree.ctx, settingsWithSecrets, serverID, root, nil)
		}
		w.cx.Post(func() {
			if w.project.Get() != tree || tree.remoteHost != host || host.request != request || host.source.Get() != source {
				return
			}
			host.loading.Set(false)
			if err != nil {
				host.errorText.Set(w.reason(err))
				return
			}
			host.entries.Set(map[string][]workspace.DeploymentRemoteEntry{root: entries})
		})
	}()
}

func (w *workbench) deploymentRemoteHostLoadFolder(tree *projectTree, settings workspace.DeploymentSettings, serverID, folder string) {
	host := tree.remoteHost
	if host == nil || host.source.Get() != deploymentRemoteSource(settings, serverID) {
		return
	}
	if _, loaded := host.entries.Get()[folder]; loaded {
		return
	}
	host.loading.Set(true)
	request := host.request
	source := host.source.Get()
	credentials := w.deploymentCredentialSnapshot()
	go func() {
		settingsWithSecrets, secretErr := w.deploymentSettingsWithSecrets(w.cx.Secrets(), tree.ctx, settings, tree.root.Path, credentials)
		entries, err := []workspace.DeploymentRemoteEntry(nil), secretErr
		if err == nil {
			entries, err = tree.root.DeployRemoteList(tree.ctx, settingsWithSecrets, serverID, folder, nil)
		}
		w.cx.Post(func() {
			if w.project.Get() != tree || tree.remoteHost != host || host.request != request || host.source.Get() != source {
				return
			}
			host.loading.Set(false)
			if err != nil {
				host.errorText.Set(w.reason(err))
				return
			}
			entriesByPath := cloneRemoteHostEntries(host.entries.Get())
			entriesByPath[folder] = entries
			host.entries.Set(entriesByPath)
		})
	}()
}

func (w *workbench) deploymentRemoteHostReloadFolder(tree *projectTree, settings workspace.DeploymentSettings, serverID, folder string) {
	if host := tree.remoteHost; host != nil {
		entries := cloneRemoteHostEntries(host.entries.Get())
		delete(entries, folder)
		host.entries.Set(entries)
	}
	w.deploymentRemoteHostLoadFolder(tree, settings, serverID, folder)
}

func cloneRemoteHostEntries(source map[string][]workspace.DeploymentRemoteEntry) map[string][]workspace.DeploymentRemoteEntry {
	clone := make(map[string][]workspace.DeploymentRemoteEntry, len(source)+1)
	for key, entries := range source {
		clone[key] = slices.Clone(entries)
	}
	return clone
}

func (w *workbench) showDeploymentRemoteHostPrompt(prompt *deploymentRemoteHostPrompt) {
	if prompt == nil || w.openDialog.Get() != "" {
		return
	}
	w.deploymentRemoteHostPrompt = prompt
	w.openDialog.Set(deploymentRemoteHostPromptID)
}

func (w *workbench) deploymentRemoteHostPromptView(cx *core.Scope) core.Node {
	tr := locales.For(cx)
	dialog := centeredDialog(cx, 430)
	dialog.TestID = "remote-host.prompt"
	dialog.LabelFunc = func() string {
		prompt := w.deploymentRemoteHostPrompt
		if prompt == nil {
			return tr.DeploymentRemoteHostTitle()
		}
		if prompt.kind == deploymentRemoteHostNewFolderPrompt {
			return tr.DeploymentRemoteHostNewFolderTitle()
		}
		if prompt.kind == deploymentRemoteHostRenamePrompt {
			return tr.DeploymentRemoteHostRenameTitle()
		}
		return tr.DeploymentRemoteHostDelete()
	}
	dialog.Open = func() bool {
		return w.openDialog.Get() == deploymentRemoteHostPromptID && w.deploymentRemoteHostPrompt != nil
	}
	close := func() {
		if prompt := w.deploymentRemoteHostPrompt; prompt == nil || !prompt.busy.Get() {
			w.openDialog.Set("")
		}
	}
	dialog.OnCancel = close
	dialog.OnClose = func() {
		prompt := w.deploymentRemoteHostPrompt
		w.deploymentRemoteHostPrompt = nil
		if prompt != nil && prompt.invoker != nil && w.project.Get() == prompt.tree {
			prompt.invoker.Focus()
		}
	}
	dialog.Children = []core.Node{core.Func(func(cx *core.Scope) core.Node {
		prompt := w.deploymentRemoteHostPrompt
		if prompt == nil {
			return nil
		}
		submit := func() {
			if prompt.busy.Get() || prompt.kind == deploymentRemoteHostDeletePrompt {
				return
			}
			name := strings.TrimSpace(prompt.name.Get())
			if name == "" {
				prompt.errorText.Set(tr.DeploymentRemoteHostEnterName())
				return
			}
			credentials := w.deploymentCredentialSnapshot()
			var operation func() error
			if prompt.kind == deploymentRemoteHostNewFolderPrompt {
				operation = func() error {
					settings, err := w.deploymentSettingsWithSecrets(w.cx.Secrets(), prompt.tree.ctx, prompt.settings, prompt.tree.root.Path, credentials)
					if err != nil {
						return err
					}
					return prompt.tree.root.DeployRemoteMkdir(prompt.tree.ctx, settings, prompt.serverID, prompt.parent, name, nil)
				}
			} else {
				oldPath := prompt.entry.Path
				newPath := path.Join(path.Dir(oldPath), name)
				operation = func() error {
					settings, err := w.deploymentSettingsWithSecrets(w.cx.Secrets(), prompt.tree.ctx, prompt.settings, prompt.tree.root.Path, credentials)
					if err != nil {
						return err
					}
					return prompt.tree.root.DeployRemoteRename(prompt.tree.ctx, settings, prompt.serverID, oldPath, newPath, nil)
				}
			}
			refreshFolder := prompt.parent
			if prompt.kind == deploymentRemoteHostRenamePrompt {
				refreshFolder = path.Dir(prompt.entry.Path)
			}
			w.runDeploymentRemoteHostPrompt(prompt, operation, refreshFolder)
		}
		if prompt.kind == deploymentRemoteHostDeletePrompt {
			kind := tr.DeploymentRemoteHostDeleteFile()
			if prompt.entry.IsDir {
				kind = tr.DeploymentRemoteHostDeleteFolder()
			}
			return core.View{Style: core.Style{Gap: 12, Padding: core.All(4)}, Children: []core.Node{
				core.Text{Content: tr.DeploymentRemoteHostDeletePrompt(kind, prompt.entry.Path), MaxLines: 4},
				core.View{Style: row.Merge(core.Style{Gap: 8, JustifyContent: core.JustifyEnd}), Children: []core.Node{
					ui.Button{Text: tr.Cancel(), Variant: ui.ButtonOutline, Disabled: prompt.busy.Get, OnPress: close},
					ui.Button{Text: tr.DeploymentRemoteHostDeleteConfirm(), Variant: ui.ButtonDanger, Disabled: prompt.busy.Get, OnPress: func() {
						prompt.busy.Set(true)
						credentials := w.deploymentCredentialSnapshot()
						w.runDeploymentRemoteHostPrompt(prompt, func() error {
							settings, err := w.deploymentSettingsWithSecrets(w.cx.Secrets(), prompt.tree.ctx, prompt.settings, prompt.tree.root.Path, credentials)
							if err != nil {
								return err
							}
							return prompt.tree.root.DeployRemoteDelete(prompt.tree.ctx, settings, prompt.serverID, prompt.entry.Path, prompt.entry.IsDir, nil)
						}, path.Dir(prompt.entry.Path))
					}},
				}},
			}}
		}
		return core.View{Style: core.Style{Gap: 10, Padding: core.All(4)}, Children: []core.Node{
			ui.Input{TestID: "remote-host.prompt.name", Label: tr.DeploymentRemoteHostName(), Placeholder: tr.DeploymentRemoteHostName(), AutoFocus: true, Value: prompt.name.Get, Disabled: prompt.busy.Get, OnChange: func(value string) { prompt.name.Set(value); prompt.errorText.Set("") }, OnSubmit: func(string) { submit() }},
			core.Show{When: func() bool { return prompt.errorText.Get() != "" }, Then: func(cx *core.Scope) core.Node {
				return core.Text{Role: core.RoleAlert, ContentFunc: prompt.errorText.Get, StyleFunc: ui.Colored(role(cx, "danger"))}
			}},
			core.View{Style: row.Merge(core.Style{Gap: 8, JustifyContent: core.JustifyEnd}), Children: []core.Node{
				ui.Button{Text: tr.Cancel(), Variant: ui.ButtonOutline, Disabled: prompt.busy.Get, OnPress: close},
				ui.Button{Text: tr.Apply(), Variant: ui.ButtonPrimary, Disabled: prompt.busy.Get, OnPress: submit},
			}},
		}}
	})}
	return dialog
}

func (w *workbench) runDeploymentRemoteHostPrompt(prompt *deploymentRemoteHostPrompt, operation func() error, refreshFolder string) {
	if prompt == nil || prompt.tree == nil || operation == nil {
		return
	}
	prompt.busy.Set(true)
	go func() {
		err := operation()
		w.cx.Post(func() {
			if w.deploymentRemoteHostPrompt != prompt || w.project.Get() != prompt.tree {
				return
			}
			if err != nil {
				prompt.busy.Set(false)
				prompt.errorText.Set(w.reason(err))
				return
			}
			w.openDialog.Set("")
			w.deploymentRemoteHostLoadFolder(prompt.tree, prompt.settings, prompt.serverID, refreshFolder)
		})
	}()
}

func (w *workbench) deploymentRemoteHostItems(host *deploymentRemoteHost) []base.TreeItem {
	root := host.root.Get()
	if root == "" {
		return nil
	}
	return deploymentRemoteTreeItems(host.entries.Get(), root)
}

func deploymentRemoteTreeItems(entries map[string][]workspace.DeploymentRemoteEntry, parent string) []base.TreeItem {
	children := entries[parent]
	items := make([]base.TreeItem, 0, len(children))
	for _, entry := range children {
		item := base.TreeItem{ID: entry.Path, Label: entry.Name}
		if entry.IsDir {
			if loaded, ok := entries[entry.Path]; ok && loaded != nil {
				item.Children = deploymentRemoteTreeItems(entries, entry.Path)
			} else {
				item.Children = []base.TreeItem{{ID: entry.Path + "/\x00loading", Label: "…", Disabled: true}}
			}
		}
		items = append(items, item)
	}
	return items
}

func (w *workbench) deploymentRemoteHostView(cx *core.Scope, tree *projectTree) core.Node {
	tr := locales.For(cx)
	host := tree.remoteHost
	settings := func() workspace.DeploymentSettings { return w.effectiveDeploymentSettings(tree.root.Path) }
	servers := func() []workspace.DeploymentServer { return deploymentRemoteServers(settings()) }
	cx.Effect(func() {
		available := servers()
		id := host.serverID.Get()
		if _, ok := deploymentRemoteServer(settings(), id); !ok {
			if len(available) == 0 {
				return
			}
			host.serverID.Set(available[0].ID)
			return
		}
		source := deploymentRemoteSource(settings(), id)
		if host.source.Get() != source {
			w.deploymentRemoteHostRefresh(tree, settings(), id)
		}
	})
	serverOptions := func() []ui.Option[string] {
		available := servers()
		options := make([]ui.Option[string], 0, len(available))
		for _, server := range available {
			options = append(options, ui.Option[string]{Value: server.ID, Label: server.Name})
		}
		return options
	}
	refresh := func() { w.deploymentRemoteHostRefresh(tree, settings(), host.serverID.Get()) }
	upload := func() {
		serverID := host.serverID.Get()
		target := host.selected.Get()
		if entry, ok := w.deploymentRemoteHostEntry(host); ok && !entry.IsDir {
			target = path.Dir(entry.Path)
		}
		if target == "" {
			target = host.root.Get()
		}
		w.deploymentRemoteHostPickFiles(tree, settings(), serverID, target)
	}
	toolbar := core.View{TestID: "remote-host.toolbar", Role: core.RoleToolbar, Style: row.Merge(core.Style{Gap: 4, Padding: core.Symmetric(2, 6)}), Children: []core.Node{
		ui.Select[string]{TestID: "remote-host.server", Label: tr.SettingsDeploymentServer(), OptionsFunc: serverOptions, Value: host.serverID.Get, OnChange: func(id string) { host.serverID.Set(id) }, Style: core.Style{Width: core.Pt(190), MaxWidth: core.Pct(65)}},
		iconButton(cx, "remote-host.upload", tr.DeploymentRemoteHostUploadFiles, icons.Export, 24, upload),
		iconButton(cx, "remote-host.refresh", tr.DeploymentRemoteHostRefresh, icons.Refresh, 24, refresh),
		iconButton(cx, "remote-host.collapse-all", tr.DeploymentRemoteHostCollapseAll, icons.CollapseAll, 24, func() { host.expanded.Set(nil) }),
		iconButton(cx, "remote-host.configure", tr.DeploymentRemoteHostConfigure, icons.Settings, 24, func() { w.showSettingsPage(deploymentSettingsPage) }),
	}}
	content := core.Dynamic(func(cx *core.Scope) core.Node {
		available := servers()
		if len(available) == 0 {
			return core.View{Style: fill.Merge(center), Children: []core.Node{core.Text{ContentFunc: tr.DeploymentRemoteHostNoServers}, ui.Button{Text: tr.DeploymentRemoteHostConfigure(), Variant: ui.ButtonOutline, OnPress: func() { w.showSettingsPage(deploymentSettingsPage) }}}}
		}
		if host.errorText.Get() != "" {
			return core.View{Style: fill.Merge(center), Children: []core.Node{core.Text{TestID: "remote-host.error", ContentFunc: host.errorText.Get, StyleFunc: ui.Colored(role(cx, "danger"))}, ui.Button{Text: tr.DeploymentRemoteHostRefresh(), Variant: ui.ButtonOutline, OnPress: refresh}}}
		}
		if host.loading.Get() && len(host.entries.Get()) == 0 {
			return core.View{Style: fill.Merge(center), Children: []core.Node{core.Text{ContentFunc: tr.DeploymentRemoteHostConnecting}}}
		}
		rootLabel := host.root.Get()
		rootDrop := func(uris []string) {
			host.dropTarget.Set("")
			w.uploadDeploymentRemoteHostDrop(tree, settings(), host.serverID.Get(), rootLabel, uris)
		}
		root := core.View{TestID: "remote-host.root.drop-target", Style: row.Merge(core.Style{Height: core.Pt(w.metrics().row), Padding: core.Edges{Left: 8, Right: 8, Top: 4, Bottom: 4}, CornerRadius: w.metrics().radius}), StyleFunc: func() core.Style {
			if host.dropTarget.Get() == rootLabel {
				return core.Style{Background: cx.Palette().Selection.Faded(.25)}
			}
			return core.Style{}
		}, OnFileDragEnter: func() { host.dropTarget.Set(rootLabel) }, OnFileDragLeave: func() {
			if host.dropTarget.Get() == rootLabel {
				host.dropTarget.Set("")
			}
		}, OnFileDrop: rootDrop, Children: []core.Node{
			core.Text{TestID: "remote-host.root", Content: rootLabel, MaxLines: 1, StyleFunc: ui.Colored(role(cx, "textMuted"))},
		}}
		remoteTree := base.Tree{TestID: "remote-host.tree", Label: tr.DeploymentRemoteHostFiles(), Style: fill, EstimatedSize: w.metrics().row, Items: func() []base.TreeItem { return w.deploymentRemoteHostItems(host) }, Expanded: host.expanded.Get, Selected: func() *string {
			if value := host.selected.Get(); value != "" {
				return &value
			}
			return nil
		}, OnExpandedChange: host.expanded.Set, OnExpand: func(id string) { w.deploymentRemoteHostLoadFolder(tree, settings(), host.serverID.Get(), id) }, OnSelectedChange: host.selected.Set, OnAction: func(id string) { w.openDeploymentRemoteHostEntry(tree, settings(), host.serverID.Get(), id) }, Empty: core.Text{ContentFunc: tr.DeploymentRemoteHostEmpty}, Row: func(cx *core.Scope, rowInfo base.TreeRow) core.Node {
			return w.deploymentRemoteHostRow(cx, tree, host, rowInfo)
		}}
		dropZone := core.View{TestID: "remote-host.drop-zone", Style: fill, StyleFunc: func() core.Style {
			if host.dropTarget.Get() == rootLabel {
				return core.Style{Background: cx.Palette().Selection.Faded(.12)}
			}
			return core.Style{}
		}, OnFileDragEnter: func() { host.dropTarget.Set(rootLabel) }, OnFileDragLeave: func() {
			if host.dropTarget.Get() == rootLabel {
				host.dropTarget.Set("")
			}
		}, OnFileDrop: rootDrop, Children: []core.Node{remoteTree}}
		return core.View{Style: fill, Children: []core.Node{root, dropZone}}
	})
	return core.View{TestID: "remote-host", Role: core.RoleRegion, Label: tr.DeploymentRemoteHostTitle(), Style: fill.Merge(core.Style{Overflow: core.Hidden}), StyleFunc: func() core.Style {
		return core.Style{CornerRadius: w.metrics().radius, Background: w.toolWindowSurface(cx)}
	}, Children: []core.Node{toolbar, content}}
}

func (w *workbench) deploymentRemoteHostEntry(host *deploymentRemoteHost) (workspace.DeploymentRemoteEntry, bool) {
	selected := host.selected.Get()
	for _, entries := range host.entries.Get() {
		for _, entry := range entries {
			if entry.Path == selected {
				return entry, true
			}
		}
	}
	return workspace.DeploymentRemoteEntry{}, false
}

func (w *workbench) deploymentRemoteHostEntryByPath(host *deploymentRemoteHost, remotePath string) (workspace.DeploymentRemoteEntry, bool) {
	if host == nil {
		return workspace.DeploymentRemoteEntry{}, false
	}
	for _, entries := range host.entries.Get() {
		for _, entry := range entries {
			if entry.Path == remotePath {
				return entry, true
			}
		}
	}
	return workspace.DeploymentRemoteEntry{}, false
}

func (w *workbench) showDeploymentRemoteHostNamePrompt(tree *projectTree, settings workspace.DeploymentSettings, serverID string, kind deploymentRemoteHostPromptKind, parent string, entry workspace.DeploymentRemoteEntry) {
	if tree == nil || w.openDialog.Get() != "" {
		return
	}
	initial := ""
	if kind == deploymentRemoteHostRenamePrompt {
		initial = entry.Name
	}
	w.showDeploymentRemoteHostPrompt(&deploymentRemoteHostPrompt{tree: tree, settings: workspace.CloneDeploymentSettings(settings), serverID: serverID, kind: kind, parent: parent, entry: entry, name: core.NewSignal(w.cx, initial), busy: core.NewSignal(w.cx, false), errorText: core.NewSignal(w.cx, ""), invoker: core.FocusedRef(w.cx)})
}

func (w *workbench) showDeploymentRemoteHostDeletePrompt(tree *projectTree, settings workspace.DeploymentSettings, serverID string, entry workspace.DeploymentRemoteEntry) {
	if tree == nil || w.openDialog.Get() != "" {
		return
	}
	w.showDeploymentRemoteHostPrompt(&deploymentRemoteHostPrompt{tree: tree, settings: workspace.CloneDeploymentSettings(settings), serverID: serverID, kind: deploymentRemoteHostDeletePrompt, entry: entry, name: core.NewSignal(w.cx, ""), busy: core.NewSignal(w.cx, false), errorText: core.NewSignal(w.cx, ""), invoker: core.FocusedRef(w.cx)})
}

func (w *workbench) deploymentRemoteHostRow(cx *core.Scope, tree *projectTree, host *deploymentRemoteHost, rowInfo base.TreeRow) core.Node {
	e := rowInfo.Entry()
	selected := host.selected.Get() == e.ID
	dropTarget := e.ID
	if !e.Folder {
		dropTarget = path.Dir(e.ID)
	}
	icon := icons.File(e.Label)
	if e.Folder {
		icon = icons.Folder
	}
	view := core.View{TestID: "remote-host.row", Style: row.Merge(core.Style{Height: core.Pt(w.metrics().row), Gap: 4, Padding: core.Edges{Right: 6}}), StyleFunc: func() core.Style {
		style := core.Style{Padding: core.Edges{Left: core.Points(e.Depth)*16 + 2}}
		if selected {
			style.Background = cx.Palette().Selection
		} else if host.dropTarget.Get() == dropTarget {
			style.Background = cx.Palette().Selection.Faded(.25)
		}
		return style
	}, OnContextMenu: func(event core.ContextMenuEvent) {
		if strings.Contains(e.ID, "/\x00") {
			return
		}
		host.selected.Set(e.ID)
		showPopupMenu(cx, w.deploymentRemoteHostMenu(tree, host, e.ID), event.PagePosition, nil)
	}, Children: []core.Node{workbenchTreeDisclosure(cx, rowInfo, "remote-host.disclosure"), icons.View(icon, 15, role(cx, func() string {
		if e.Folder {
			return "secondary"
		}
		return "textMuted"
	}())), core.Text{Content: e.Label, MaxLines: 1, Style: core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}}}}
	if !strings.Contains(e.ID, "/\x00") {
		view.OnFileDragEnter = func() { host.dropTarget.Set(dropTarget) }
		view.OnFileDragLeave = func() {
			if host.dropTarget.Get() == dropTarget {
				host.dropTarget.Set("")
			}
		}
		view.OnFileDrop = func(uris []string) {
			host.dropTarget.Set("")
			w.uploadDeploymentRemoteHostDrop(tree, w.effectiveDeploymentSettings(tree.root.Path), host.serverID.Get(), dropTarget, uris)
		}
	}
	return view
}

func (w *workbench) deploymentRemoteHostMenu(tree *projectTree, host *deploymentRemoteHost, id string) []desktop.MenuItem {
	tr := locales.For(w.cx)
	settings := w.effectiveDeploymentSettings(tree.root.Path)
	serverID := host.serverID.Get()
	entry, hasEntry := w.deploymentRemoteHostEntry(host)
	target := id
	if hasEntry && !entry.IsDir {
		target = path.Dir(entry.Path)
	}
	items := make([]desktop.MenuItem, 0, 8)
	items = append(items, desktop.MenuItem{Label: tr.DeploymentRemoteHostUploadFiles(), Icon: desktop.MenuIcon{SVG: icons.Export.SVG(w.cx.Dark(), 14)}, OnSelect: func() { w.deploymentRemoteHostPickFiles(tree, settings, serverID, target) }})
	items = append(items, desktop.MenuItem{Label: tr.DeploymentRemoteHostUploadFolder(), Icon: desktop.MenuIcon{SVG: icons.Folder.SVG(w.cx.Dark(), 14)}, OnSelect: func() { w.deploymentRemoteHostPickFolder(tree, settings, serverID, target) }})
	if hasEntry {
		if !entry.IsDir {
			items = append(items, desktop.MenuItem{Label: tr.DeploymentRemoteHostOpen(), Icon: desktop.MenuIcon{SVG: icons.Edit.SVG(w.cx.Dark(), 14)}, OnSelect: func() { w.openDeploymentRemoteHostEntry(tree, settings, serverID, entry.Path) }})
		}
		items = append(items, desktop.MenuItem{Label: tr.DeploymentRemoteHostDownloadToProject(), Icon: desktop.MenuIcon{SVG: icons.Download.SVG(w.cx.Dark(), 14)}, OnSelect: func() { w.downloadDeploymentRemoteHostEntry(tree, settings, serverID, entry) }})
	}
	if hasEntry {
		items = append(items, desktop.MenuItem{Label: tr.DeploymentRemoteHostDownloadTo(), Icon: desktop.MenuIcon{SVG: icons.Download.SVG(w.cx.Dark(), 14)}, OnSelect: func() { w.downloadDeploymentRemoteHostEntryTo(tree, settings, serverID, entry) }})
	}
	items = append(items, desktop.MenuItem{Separator: true}, desktop.MenuItem{Label: tr.DeploymentRemoteHostNewFolder(), Icon: desktop.MenuIcon{SVG: icons.Folder.SVG(w.cx.Dark(), 14)}, OnSelect: func() {
		w.showDeploymentRemoteHostNamePrompt(tree, settings, serverID, deploymentRemoteHostNewFolderPrompt, target, workspace.DeploymentRemoteEntry{})
	}})
	if hasEntry {
		items = append(items, desktop.MenuItem{Label: tr.DeploymentRemoteHostRename(), Icon: desktop.MenuIcon{SVG: icons.Edit.SVG(w.cx.Dark(), 14)}, OnSelect: func() {
			w.showDeploymentRemoteHostNamePrompt(tree, settings, serverID, deploymentRemoteHostRenamePrompt, "", entry)
		}})
	}
	items = append(items, desktop.MenuItem{Label: tr.DeploymentRemoteHostRefresh(), Icon: desktop.MenuIcon{SVG: icons.Refresh.SVG(w.cx.Dark(), 14)}, OnSelect: func() { w.deploymentRemoteHostReloadFolder(tree, settings, serverID, id) }})
	if hasEntry {
		items = append(items, desktop.MenuItem{Separator: true}, desktop.MenuItem{Label: tr.DeploymentRemoteHostDelete(), Icon: desktop.MenuIcon{SVG: icons.Delete.SVG(w.cx.Dark(), 14)}, OnSelect: func() { w.showDeploymentRemoteHostDeletePrompt(tree, settings, serverID, entry) }})
		items = append(items, desktop.MenuItem{Label: tr.DeploymentRemoteHostCopyPath(), Icon: desktop.MenuIcon{SVG: icons.Copy.SVG(w.cx.Dark(), 14)}, OnSelect: func() { w.cx.SetClipboard(entry.Path) }})
	}
	return items
}

func (w *workbench) deploymentRemoteHostPickFiles(tree *projectTree, settings workspace.DeploymentSettings, serverID, target string) {
	w.cx.PickFiles(core.PickFilesOptions{Title: locales.For(w.cx).DeploymentRemoteHostUploadFiles(), Multiple: true}, func(files []core.File, err error) {
		if err != nil || len(files) == 0 {
			return
		}
		paths := make([]string, 0, len(files))
		for _, file := range files {
			paths = append(paths, file.Path)
		}
		w.uploadDeploymentRemoteHostPaths(tree, settings, serverID, paths, target)
	})
}

func (w *workbench) deploymentRemoteHostPickFolder(tree *projectTree, settings workspace.DeploymentSettings, serverID, target string) {
	w.cx.PickDirectories(core.PickDirectoriesOptions{Title: locales.For(w.cx).DeploymentRemoteHostUploadFolder(), Start: tree.root.Path}, func(directories []core.Directory, err error) {
		if err != nil || len(directories) == 0 {
			return
		}
		paths := make([]string, 0, len(directories))
		for _, directory := range directories {
			paths = append(paths, directory.Path)
		}
		w.uploadDeploymentRemoteHostPaths(tree, settings, serverID, paths, target)
	})
}

func (w *workbench) uploadDeploymentRemoteHostPaths(tree *projectTree, settings workspace.DeploymentSettings, serverID string, paths []string, target string) {
	credentials := w.deploymentCredentialSnapshot()
	go func() {
		settingsWithSecrets, secretErr := w.deploymentSettingsWithSecrets(w.cx.Secrets(), tree.ctx, settings, tree.root.Path, credentials)
		report, uploadErr := workspace.DeploymentTransferReport{}, secretErr
		if uploadErr == nil {
			report, uploadErr = tree.root.DeployRemoteUpload(tree.ctx, settingsWithSecrets, serverID, paths, target, nil)
		}
		w.cx.Post(func() {
			if w.project.Get() != tree {
				return
			}
			tr := locales.For(w.cx)
			if uploadErr != nil {
				w.notifyGroup(tree, notificationSystem, icons.Error, tr.DeploymentRemoteHostTitle(), w.reason(uploadErr))
				return
			}
			w.notifyGroup(tree, notificationSystem, icons.Success, tr.DeploymentRemoteHostTitle(), tr.DeploymentRemoteHostUploaded(fmt.Sprint(report.Files)))
			w.deploymentRemoteHostRefresh(tree, settings, serverID)
		})
	}()
}

func (w *workbench) uploadDeploymentRemoteHostDrop(tree *projectTree, settings workspace.DeploymentSettings, serverID, target string, uris []string) {
	paths, err := deploymentRemoteDropPaths(uris)
	if err != nil {
		w.notifyGroup(tree, notificationSystem, icons.Error, locales.For(w.cx).DeploymentRemoteHostTitle(), w.reason(err))
		return
	}
	w.uploadDeploymentRemoteHostPaths(tree, settings, serverID, paths, target)
}

func deploymentRemoteDropPaths(uris []string) ([]string, error) {
	paths := make([]string, 0, len(uris))
	seen := make(map[string]struct{}, len(uris))
	for _, uri := range uris {
		file, err := core.FileFromURL(uri)
		local := file.Path
		if err != nil {
			local, err = deploymentDroppedFolderPath(uri)
		}
		if err != nil {
			return nil, fmt.Errorf("cannot upload dropped item: %w", err)
		}
		local, err = filepath.Abs(local)
		if err != nil {
			return nil, err
		}
		local = filepath.Clean(local)
		if _, duplicate := seen[local]; duplicate {
			continue
		}
		seen[local] = struct{}{}
		paths = append(paths, local)
	}
	return paths, nil
}

func deploymentDroppedFolderPath(raw string) (string, error) {
	if strings.IndexFunc(raw, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return "", fmt.Errorf("file URL contains unescaped spaces or control characters")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	if u.Scheme != "file" || u.Opaque != "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", fmt.Errorf("%q is not a local file URL", raw)
	}
	local := filepath.FromSlash(u.Path)
	if runtime.GOOS == "windows" {
		if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
			local = `\\` + u.Host + strings.ReplaceAll(u.Path, "/", `\`)
		} else if len(local) >= 3 && local[0] == '\\' && local[2] == ':' {
			local = local[1:]
		}
	} else if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
		return "", fmt.Errorf("file URL has a remote host")
	}
	info, err := os.Stat(local)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%q is not a folder", local)
	}
	return filepath.Abs(local)
}

func (w *workbench) openDeploymentRemoteHostEntry(tree *projectTree, settings workspace.DeploymentSettings, serverID, remotePath string) {
	entry, ok := w.deploymentRemoteHostEntryByPath(tree.remoteHost, remotePath)
	if ok && entry.IsDir {
		return
	}
	digest := sha256.Sum256([]byte(remotePath))
	cacheName := hex.EncodeToString(digest[:])[:16] + "-" + filepath.Base(filepath.FromSlash(remotePath))
	cache := filepath.Join(tree.root.Path, ".nativeidea", "remote", serverID, cacheName)
	credentials := w.deploymentCredentialSnapshot()
	go func() {
		settingsWithSecrets, secretErr := w.deploymentSettingsWithSecrets(w.cx.Secrets(), tree.ctx, settings, tree.root.Path, credentials)
		err := secretErr
		if err == nil {
			err = tree.root.DeployRemoteDownload(tree.ctx, settingsWithSecrets, serverID, remotePath, cache, nil)
		}
		w.cx.Post(func() {
			if w.project.Get() != tree {
				return
			}
			if err != nil {
				w.notifyGroup(tree, notificationSystem, icons.Error, locales.For(w.cx).DeploymentRemoteHostTitle(), w.reason(err))
				return
			}
			relative, relErr := filepath.Rel(tree.root.Path, cache)
			if relErr == nil && filepath.IsLocal(relative) {
				w.openFile(tree.root, relative, false)
			}
		})
	}()
}

func (w *workbench) downloadDeploymentRemoteHostEntry(tree *projectTree, settings workspace.DeploymentSettings, serverID string, entry workspace.DeploymentRemoteEntry) {
	local, ok := tree.root.DeploymentLocalPathForRemote(settings, serverID, entry.Path)
	if !ok {
		w.notifyGroup(tree, notificationSystem, icons.Warning, locales.For(w.cx).DeploymentRemoteHostTitle(), locales.For(w.cx).DeploymentNoMapping())
		return
	}
	credentials := w.deploymentCredentialSnapshot()
	go func() {
		settingsWithSecrets, secretErr := w.deploymentSettingsWithSecrets(w.cx.Secrets(), tree.ctx, settings, tree.root.Path, credentials)
		err := secretErr
		if err == nil {
			err = tree.root.DeployRemoteDownload(tree.ctx, settingsWithSecrets, serverID, entry.Path, local, nil)
		}
		w.cx.Post(func() {
			if w.project.Get() != tree {
				return
			}
			if err != nil {
				w.notifyGroup(tree, notificationSystem, icons.Error, locales.For(w.cx).DeploymentRemoteHostTitle(), w.reason(err))
				return
			}
			w.notifyGroup(tree, notificationSystem, icons.Success, locales.For(w.cx).DeploymentRemoteHostTitle(), locales.For(w.cx).DeploymentRemoteHostDownloaded(entry.Name))
			w.deploymentRemoteHostRefresh(tree, settings, serverID)
		})
	}()
}

func (w *workbench) downloadDeploymentRemoteHostEntryTo(tree *projectTree, settings workspace.DeploymentSettings, serverID string, entry workspace.DeploymentRemoteEntry) {
	w.cx.PickDirectories(core.PickDirectoriesOptions{Title: locales.For(w.cx).DeploymentRemoteHostDownloadTo(), Start: tree.root.Path}, func(directories []core.Directory, err error) {
		if err != nil || len(directories) == 0 {
			return
		}
		destination := filepath.Join(directories[0].Path, entry.Name)
		credentials := w.deploymentCredentialSnapshot()
		go func() {
			settingsWithSecrets, secretErr := w.deploymentSettingsWithSecrets(w.cx.Secrets(), tree.ctx, settings, tree.root.Path, credentials)
			downloadErr := secretErr
			if downloadErr == nil {
				downloadErr = tree.root.DeployRemoteDownload(tree.ctx, settingsWithSecrets, serverID, entry.Path, destination, nil)
			}
			w.cx.Post(func() {
				if w.project.Get() != tree {
					return
				}
				tr := locales.For(w.cx)
				if downloadErr != nil {
					w.notifyGroup(tree, notificationSystem, icons.Error, tr.DeploymentRemoteHostTitle(), w.reason(downloadErr))
					return
				}
				w.notifyGroup(tree, notificationSystem, icons.Success, tr.DeploymentRemoteHostTitle(), tr.DeploymentRemoteHostDownloaded(entry.Name))
			})
		}()
	})
}

func (w *workbench) deleteDeploymentRemoteHostEntry(tree *projectTree, settings workspace.DeploymentSettings, serverID string, entry workspace.DeploymentRemoteEntry) {
	credentials := w.deploymentCredentialSnapshot()
	go func() {
		settingsWithSecrets, secretErr := w.deploymentSettingsWithSecrets(w.cx.Secrets(), tree.ctx, settings, tree.root.Path, credentials)
		err := secretErr
		if err == nil {
			err = tree.root.DeployRemoteDelete(tree.ctx, settingsWithSecrets, serverID, entry.Path, entry.IsDir, nil)
		}
		w.cx.Post(func() {
			if w.project.Get() != tree {
				return
			}
			if err != nil {
				w.notifyGroup(tree, notificationSystem, icons.Error, locales.For(w.cx).DeploymentRemoteHostTitle(), w.reason(err))
				return
			}
			w.notifyGroup(tree, notificationSystem, icons.Success, locales.For(w.cx).DeploymentRemoteHostTitle(), locales.For(w.cx).DeploymentRemoteHostDeleted(entry.Name))
			w.deploymentRemoteHostRefresh(tree, settings, serverID)
		})
	}()
}
