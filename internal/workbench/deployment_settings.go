package workbench

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

// deploymentSettingsDraft keeps the global and optional project-scoped values
// shown by the two Deployment settings pages. The project selector is a view
// concern and is therefore retained when a page is reset.
type deploymentSettingsDraft struct {
	Global, Project               workspace.DeploymentSettings
	ProjectScope, ProjectOverride bool
}

func cloneDeploymentSettingsDraft(draft deploymentSettingsDraft) deploymentSettingsDraft {
	draft.Global = workspace.CloneDeploymentSettings(draft.Global)
	draft.Project = workspace.CloneDeploymentSettings(draft.Project)
	return draft
}

func deploymentSettingsDraftEqual(a, b deploymentSettingsDraft) bool {
	return !a.dirty(b) && a.ProjectScope == b.ProjectScope
}

func (draft deploymentSettingsDraft) dirty(saved deploymentSettingsDraft) bool {
	return !reflect.DeepEqual(workspace.NormalizeDeploymentSettings(draft.Global), workspace.NormalizeDeploymentSettings(saved.Global)) ||
		draft.ProjectOverride != saved.ProjectOverride ||
		draft.ProjectOverride && !reflect.DeepEqual(workspace.NormalizeDeploymentSettings(draft.Project), workspace.NormalizeDeploymentSettings(saved.Project))
}

func (draft deploymentSettingsDraft) active() workspace.DeploymentSettings {
	if draft.ProjectScope {
		if draft.ProjectOverride {
			return workspace.CloneDeploymentSettings(draft.Project)
		}
		return workspace.CloneDeploymentSettings(draft.Global)
	}
	return workspace.CloneDeploymentSettings(draft.Global)
}

func (w *workbench) deploymentSettingsDraft(root string) deploymentSettingsDraft {
	state := workspace.CloneDeploymentSettingsState(w.deployment.Get())
	project, overridden := state.Projects[root]
	if !overridden {
		project = workspace.CloneDeploymentSettings(state.Global)
	}
	return deploymentSettingsDraft{Global: state.Global, Project: project, ProjectScope: root != "", ProjectOverride: overridden}
}

func (w *workbench) effectiveDeploymentSettings(root string) workspace.DeploymentSettings {
	return workspace.EffectiveDeploymentSettings(w.deployment.Get(), root)
}

func (w *workbench) applyDeploymentSettings(d *settingsDialog) error {
	next, saved := cloneDeploymentSettingsDraft(d.deployment.Get()), d.savedDeployment
	if !next.dirty(saved) {
		return nil
	}
	state := workspace.CloneDeploymentSettingsState(w.deployment.Get())
	if !reflect.DeepEqual(next.Global, saved.Global) {
		state.Global = workspace.NormalizeDeploymentSettings(next.Global)
	}
	if d.projectRoot != "" && (next.ProjectOverride != saved.ProjectOverride ||
		next.ProjectOverride && !reflect.DeepEqual(next.Project, saved.Project)) {
		project := workspace.NormalizeDeploymentSettings(next.Project)
		if !next.ProjectOverride || reflect.DeepEqual(project, state.Global) {
			delete(state.Projects, d.projectRoot)
		} else {
			state.Projects[d.projectRoot] = project
		}
	}
	clearDeploymentStateFTPPasswords(&state)
	if err := w.deployment.Set(state); err != nil {
		return err
	}
	d.savedDeployment = w.deploymentSettingsDraft(d.projectRoot)
	copyDeploymentFTPPasswords(&d.savedDeployment.Global, next.Global)
	if next.ProjectOverride {
		copyDeploymentFTPPasswords(&d.savedDeployment.Project, next.Project)
	} else {
		d.savedDeployment.Project = workspace.CloneDeploymentSettings(d.savedDeployment.Global)
	}
	d.savedDeployment.ProjectScope = next.ProjectScope
	d.deployment.Set(cloneDeploymentSettingsDraft(d.savedDeployment))
	return nil
}

type deploymentListItem struct {
	key, name, summary string
	group              bool
}

func deploymentID(kind string, index int) string { return kind + "-" + strconv.Itoa(index+1) }

func nextDeploymentID(settings workspace.DeploymentSettings, kind string) string {
	for index := 1; ; index++ {
		id := kind + "-" + strconv.Itoa(index)
		used := slices.ContainsFunc(settings.Servers, func(server workspace.DeploymentServer) bool { return server.ID == id }) ||
			slices.ContainsFunc(settings.Groups, func(group workspace.DeploymentGroup) bool { return group.ID == id })
		if !used {
			return id
		}
	}
}

func deploymentTypeLabel(tr locales.Messages, kind workspace.DeploymentType) func() string {
	switch kind {
	case workspace.DeploymentFTP:
		return tr.SettingsDeploymentFTP
	case workspace.DeploymentFTPS:
		return tr.SettingsDeploymentFTPS
	case workspace.DeploymentLocal:
		return tr.SettingsDeploymentLocal
	default:
		return tr.SettingsDeploymentSFTP
	}
}

func (w *workbench) deploymentSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	const prefix = "settings.deployment."
	selected := core.NewSignal(cx, "")
	tab := core.NewSignal(cx, "connection")

	activeSettings := func() workspace.DeploymentSettings { return d.deployment.Get().active() }
	updateActive := func(update func(*workspace.DeploymentSettings)) {
		d.deployment.Update(func(draft deploymentSettingsDraft) deploymentSettingsDraft {
			settings := draft.active()
			update(&settings)
			settings = workspace.NormalizeDeploymentSettings(settings)
			if draft.ProjectScope {
				if reflect.DeepEqual(settings, draft.Global) {
					draft.Project = workspace.CloneDeploymentSettings(draft.Global)
					draft.ProjectOverride = false
				} else {
					draft.Project = settings
					draft.ProjectOverride = true
				}
			} else {
				draft.Global = settings
			}
			return draft
		})
	}
	serverAt := func(id string) int {
		return slices.IndexFunc(activeSettings().Servers, func(server workspace.DeploymentServer) bool { return server.ID == id })
	}
	groupAt := func(id string) int {
		return slices.IndexFunc(activeSettings().Groups, func(group workspace.DeploymentGroup) bool { return group.ID == id })
	}
	currentServer := func() (workspace.DeploymentServer, bool) {
		id := strings.TrimPrefix(selected.Get(), "server:")
		at := serverAt(id)
		settings := activeSettings()
		if strings.HasPrefix(selected.Get(), "server:") && at >= 0 {
			return settings.Servers[at], true
		}
		return workspace.DeploymentServer{}, false
	}
	currentGroup := func() (workspace.DeploymentGroup, bool) {
		id := strings.TrimPrefix(selected.Get(), "group:")
		at := groupAt(id)
		settings := activeSettings()
		if strings.HasPrefix(selected.Get(), "group:") && at >= 0 {
			return settings.Groups[at], true
		}
		return workspace.DeploymentGroup{}, false
	}
	selectFirst := func() {
		settings := activeSettings()
		if len(settings.Servers) > 0 {
			selected.Set("server:" + settings.Servers[0].ID)
		} else if len(settings.Groups) > 0 {
			selected.Set("group:" + settings.Groups[0].ID)
		} else {
			selected.Set("")
		}
	}
	selectFirst()

	addServer := func() {
		updateActive(func(settings *workspace.DeploymentSettings) {
			server := workspace.DeploymentServer{Kind: workspace.DeploymentSFTP, ID: nextDeploymentID(*settings, "server"), Name: fmt.Sprintf("Server %d", len(settings.Servers)+1), Mappings: []workspace.DeploymentMapping{{}}}
			settings.Servers = append(settings.Servers, server)
			if settings.DefaultServer == "" {
				settings.DefaultServer = server.ID
			}
			selected.Set("server:" + server.ID)
		})
	}
	addGroup := func() {
		updateActive(func(settings *workspace.DeploymentSettings) {
			group := workspace.DeploymentGroup{ID: nextDeploymentID(*settings, "group"), Name: fmt.Sprintf("Group %d", len(settings.Groups)+1)}
			settings.Groups = append(settings.Groups, group)
			selected.Set("group:" + group.ID)
		})
	}
	remove := func() {
		key := selected.Get()
		if strings.HasPrefix(key, "server:") {
			id := strings.TrimPrefix(key, "server:")
			updateActive(func(settings *workspace.DeploymentSettings) {
				settings.Servers = slices.DeleteFunc(settings.Servers, func(server workspace.DeploymentServer) bool { return server.ID == id })
				for index := range settings.Groups {
					settings.Groups[index].Servers = slices.DeleteFunc(settings.Groups[index].Servers, func(member string) bool { return member == id })
				}
				if settings.DefaultServer == id {
					settings.DefaultServer = ""
				}
			})
		} else if strings.HasPrefix(key, "group:") {
			id := strings.TrimPrefix(key, "group:")
			updateActive(func(settings *workspace.DeploymentSettings) {
				settings.Groups = slices.DeleteFunc(settings.Groups, func(group workspace.DeploymentGroup) bool { return group.ID == id })
			})
		}
		selectFirst()
	}
	copySelected := func() {
		server, ok := currentServer()
		if !ok {
			return
		}
		updateActive(func(settings *workspace.DeploymentSettings) {
			server.ID = nextDeploymentID(*settings, "server")
			server.Name = strings.TrimSpace(server.Name) + " (copy)"
			if server.Name == " (copy)" {
				server.Name = server.ID
			}
			settings.Servers = append(settings.Servers, server)
			selected.Set("server:" + server.ID)
		})
	}
	updateServer := func(update func(*workspace.DeploymentServer)) {
		id := strings.TrimPrefix(selected.Get(), "server:")
		updateActive(func(settings *workspace.DeploymentSettings) {
			at := slices.IndexFunc(settings.Servers, func(server workspace.DeploymentServer) bool { return server.ID == id })
			if at >= 0 {
				settings.Servers[at].Mappings = slices.Clone(settings.Servers[at].Mappings)
				settings.Servers[at].ExcludedPaths = slices.Clone(settings.Servers[at].ExcludedPaths)
				update(&settings.Servers[at])
			}
		})
	}
	updateGroup := func(update func(*workspace.DeploymentGroup)) {
		id := strings.TrimPrefix(selected.Get(), "group:")
		updateActive(func(settings *workspace.DeploymentSettings) {
			at := slices.IndexFunc(settings.Groups, func(group workspace.DeploymentGroup) bool { return group.ID == id })
			if at >= 0 {
				settings.Groups[at].Servers = slices.Clone(settings.Groups[at].Servers)
				update(&settings.Groups[at])
			}
		})
	}

	add := popupButton(iconButton(cx, prefix+"add", tr.SettingsDeploymentAdd, icons.Plus, 22, nil), func() []desktop.MenuItem {
		return []desktop.MenuItem{{Label: tr.SettingsDeploymentServer(), OnSelect: addServer}, {Label: tr.SettingsDeploymentServerGroup(), OnSelect: addGroup}}
	})
	removeButton := iconButton(cx, prefix+"remove", tr.SettingsDeploymentRemove, icons.Minus, 22, remove)
	removeButton.Disabled = func() bool { return selected.Get() == "" }
	copyButton := iconButton(cx, prefix+"copy", tr.SettingsDeploymentCopy, icons.Copy, 22, copySelected)
	copyButton.Disabled = func() bool { _, ok := currentServer(); return !ok }
	defaultButton := iconButton(cx, prefix+"default", tr.SettingsDeploymentUseAsDefault, icons.Check, 22, func() {
		if server, ok := currentServer(); ok {
			updateActive(func(settings *workspace.DeploymentSettings) { settings.DefaultServer = server.ID })
		}
	})
	defaultButton.Disabled = func() bool { _, ok := currentServer(); return !ok }
	toolbar := core.View{Role: core.RoleToolbar, LabelFunc: tr.SettingsDeploymentActions,
		Style:     row.Merge(core.Style{Gap: 2, Padding: core.Symmetric(2, 4), Borders: core.Edges{Bottom: 1}}),
		StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "border")()} }, Children: []core.Node{add, removeButton, copyButton, defaultButton}}

	items := func() []deploymentListItem {
		settings := activeSettings()
		values := make([]deploymentListItem, 0, len(settings.Servers)+len(settings.Groups))
		for _, server := range settings.Servers {
			values = append(values, deploymentListItem{key: "server:" + server.ID, name: server.Name, summary: string(server.Kind)})
		}
		for _, group := range settings.Groups {
			values = append(values, deploymentListItem{key: "group:" + group.ID, name: group.Name, summary: tr.SettingsDeploymentServerGroup(), group: true})
		}
		return values
	}
	list := core.View{TestID: prefix + "list", Role: core.RoleListbox, Style: fill, Children: []core.Node{
		core.Dynamic(func(cx *core.Scope) core.Node {
			values := items()
			if len(values) == 0 {
				return core.Text{TestID: prefix + "empty", ContentFunc: tr.SettingsDeploymentEmpty, Style: core.Style{Padding: core.All(8)}, StyleFunc: ui.Colored(role(cx, "textMuted"))}
			}
			rows := make([]core.Node, 0, len(values))
			for at := range values {
				position := at
				rows = append(rows, core.View{
					TestID:        prefix + "row." + strconv.Itoa(at),
					Role:          core.RoleOption,
					Selected:      func() bool { return selected.Get() == values[position].key },
					SelectionItem: func() bool { return true },
					OnPress:       func(core.PressEvent) { selected.Set(values[position].key) },
					Style:         row.Merge(core.Style{Height: core.Pt(34), Padding: core.Symmetric(0, 8), CornerRadius: 4}),
					StyleFunc: func() core.Style {
						return core.Style{Hover: &core.Style{Background: role(cx, "treeHover")()}, AriaSelected: &core.Style{Background: role(cx, "selection")()}}
					},
					Children: []core.Node{
						core.View{
							Style: core.Style{MinWidth: core.Pt(0), FlexGrow: 1, FlexShrink: core.Shrink(1)},
							Children: []core.Node{
								core.Text{ContentFunc: func() string { return values[position].name }, MaxLines: 1, Style: core.Style{TextOverflow: core.EllipsizeTail}, StyleFunc: ui.Colored(role(cx, "strong"))},
								core.Text{ContentFunc: func() string { return values[position].summary }, MaxLines: 1, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
							},
						},
					},
				})
			}
			return core.Scroll{TestID: prefix + "scroll", Style: fill, Children: []core.Node{core.View{Style: core.Style{Gap: 2, Padding: core.Symmetric(4, 4)}, Children: rows}}}
		}),
	}}
	left := core.View{TestID: prefix + "pane", Style: core.Style{Width: core.Pt(230), MinWidth: core.Pt(180), Height: core.Pt(430), FlexShrink: core.NoShrink, BorderWidth: 1, CornerRadius: 4, Overflow: core.Hidden}, StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "border")()} }, Children: []core.Node{toolbar, list}}

	field := func(id string, label func() string, value func() string, change func(string), placeholder func() string) core.Node {
		input := core.Input{TestID: prefix + id, LabelFunc: label, Value: value, PlaceholderFunc: placeholder, NoAutoCorrect: true,
			OnChange: change, Style: core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4, FlexGrow: 1, FlexBasis: core.Pt(230), MinWidth: core.Pt(120)}, StyleFunc: func() core.Style { return settingsFieldStyle(cx) }}
		return settingsLanguageRow(settingsLabel(cx, settingsLabelWithColon(cx, label)), input)
	}
	intField := func(id string, label func() string, value func() int, change func(int)) core.Node {
		return field(id, label, func() string { return strconv.Itoa(value()) }, func(text string) {
			value, err := strconv.Atoi(strings.TrimSpace(text))
			if err == nil {
				change(value)
			}
		}, nil)
	}
	serverForm := func() core.Node {
		server, ok := currentServer()
		if !ok {
			return core.View{Style: fill.Merge(core.Style{JustifyContent: core.JustifyCenter}), Children: []core.Node{core.Text{ContentFunc: tr.SettingsDeploymentSelect, StyleFunc: ui.Colored(role(cx, "textMuted"))}}}
		}
		kindOptions := []func() string{tr.SettingsDeploymentSFTP, tr.SettingsDeploymentFTP, tr.SettingsDeploymentFTPS, tr.SettingsDeploymentLocal}
		kindValues := []workspace.DeploymentType{workspace.DeploymentSFTP, workspace.DeploymentFTP, workspace.DeploymentFTPS, workspace.DeploymentLocal}
		kind := w.welcomeSelect(cx, welcomePicker{id: prefix + "type", label: tr.SettingsDeploymentType, options: kindOptions,
			selected: func() int { return max(0, slices.Index(kindValues, server.Kind)) }, choose: func(at int) {
				updateServer(func(server *workspace.DeploymentServer) {
					previous := server.Kind
					server.Kind = kindValues[at]
					if previous != workspace.DeploymentFTP && previous != workspace.DeploymentFTPS &&
						(server.Kind == workspace.DeploymentFTP || server.Kind == workspace.DeploymentFTPS) {
						server.FTP.Passive = true
					}
				})
			}, minWidth: 220})
		fields := []core.Node{settingsSectionTitle(cx, tr.SettingsDeploymentConnection), field("name", tr.SettingsDeploymentName, func() string { current, _ := currentServer(); return current.Name }, func(text string) { updateServer(func(server *workspace.DeploymentServer) { server.Name = text }) }, nil),
			labeledField(160, settingsLabelWithColon(cx, tr.SettingsDeploymentType), kind)}
		if server.Kind == workspace.DeploymentSFTP {
			profilePicker := w.sshProfilePicker(cx, prefix+"sshProfile", tr.SettingsRunTargetsSSHProfile,
				func() string {
					current, ok := currentServer()
					if !ok {
						return ""
					}
					return current.SSHProfileID
				}, func(id string) {
					updateServer(func(server *workspace.DeploymentServer) { server.SSHProfileID = id })
				})
			fields = append(fields, labeledField(160, settingsLabelWithColon(cx, tr.SettingsRunTargetsSSHProfile), profilePicker), core.Show{
				When: func() bool { current, ok := currentServer(); return ok && current.SSHProfileID == "" },
				Then: func(cx *core.Scope) core.Node {
					return field("sshConfiguration", tr.SettingsDeploymentSSHConfiguration, func() string { current, _ := currentServer(); return current.SSHConfig }, func(text string) {
						updateServer(func(server *workspace.DeploymentServer) { server.SSHConfig = text })
					}, func() string { return "user@host or OpenSSH alias" })
				},
			})
		}
		if server.Kind == workspace.DeploymentFTP || server.Kind == workspace.DeploymentFTPS {
			password := core.Input{TestID: prefix + "password", LabelFunc: tr.SettingsDeploymentPassword, Masked: true,
				AutoComplete: core.AutoCompletePassword, NoAutoCorrect: true,
				Value: func() string { current, _ := currentServer(); return current.FTP.Password },
				OnChange: func(text string) {
					updateServer(func(server *workspace.DeploymentServer) { server.FTP.Password = text })
				},
				Style:     core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4, FlexGrow: 1, FlexBasis: core.Pt(230), MinWidth: core.Pt(120)},
				StyleFunc: func() core.Style { return settingsFieldStyle(cx) }}
			portValue := func() int {
				current, _ := currentServer()
				if current.FTP.Port == 0 {
					return 21
				}
				return current.FTP.Port
			}
			fields = append(fields,
				field("host", tr.SettingsDeploymentHost, func() string { current, _ := currentServer(); return current.FTP.Host }, func(text string) { updateServer(func(server *workspace.DeploymentServer) { server.FTP.Host = text }) }, nil),
				intField("port", tr.SettingsDeploymentPort, portValue, func(value int) { updateServer(func(server *workspace.DeploymentServer) { server.FTP.Port = value }) }),
				field("user", tr.SettingsDeploymentUser, func() string { current, _ := currentServer(); return current.FTP.User }, func(text string) { updateServer(func(server *workspace.DeploymentServer) { server.FTP.User = text }) }, nil),
				settingsLanguageRow(settingsLabel(cx, settingsLabelWithColon(cx, tr.SettingsDeploymentPassword)), password),
				settingsCheckbox(cx, prefix+"passive", tr.SettingsDeploymentPassive, func() bool { current, _ := currentServer(); return current.FTP.Passive }, func(value bool) {
					updateServer(func(server *workspace.DeploymentServer) { server.FTP.Passive = value })
				}),
			)
			testConnection := func() {
				current, ok := currentServer()
				if !ok {
					return
				}
				d.deploymentTestGeneration++
				generation := d.deploymentTestGeneration
				d.message.Set("")
				ctx, cancel := context.WithTimeout(cx.Context(), 35*time.Second)
				go func() {
					err := workspace.DeploymentTestConnection(ctx, current)
					cancel()
					cx.Post(func() {
						if w.settings != d || generation != d.deploymentTestGeneration {
							return
						}
						if err != nil {
							d.message.Set(tr.SettingsDeploymentConnectionFailed(w.reason(err)))
							return
						}
						d.message.Set(tr.SettingsDeploymentConnectionSucceeded())
					})
				}()
			}
			fields = append(fields, base.Button{TestID: prefix + "testConnection", LabelFunc: tr.SettingsDeploymentTestConnection, OnPress: func(core.PressEvent) { testConnection() }, Style: core.Style{Padding: core.Symmetric(4, 8), CornerRadius: 4}, StyleFunc: func() core.Style { return hoverStyle(cx) }, Children: []core.Node{core.Text{ContentFunc: tr.SettingsDeploymentTestConnection}}})
		}
		browseRoot := iconButton(cx, prefix+"rootPath.browse", tr.SettingsDeploymentChooseRoot, icons.Folder, 28, func() {
			current, _ := currentServer()
			cx.PickDirectories(core.PickDirectoriesOptions{Title: tr.SettingsDeploymentChooseRoot(), Start: current.RootPath}, func(dirs []core.Directory, err error) {
				if err == nil && len(dirs) == 1 {
					updateServer(func(server *workspace.DeploymentServer) { server.RootPath = dirs[0].Path })
				}
			})
		})
		rootInput := field("rootPath", tr.SettingsDeploymentRootPath, func() string { current, _ := currentServer(); return current.RootPath }, func(text string) { updateServer(func(server *workspace.DeploymentServer) { server.RootPath = text }) }, func() string { return "." })
		rootRow := core.View{Style: row.Merge(core.Style{Gap: 6, FlexGrow: 1}), Children: []core.Node{rootInput, browseRoot}}
		fields = append(fields, settingsLanguageRow(settingsLabel(cx, settingsLabelWithColon(cx, tr.SettingsDeploymentRootPath)), rootRow), field("webUrl", tr.SettingsDeploymentWebURL, func() string { current, _ := currentServer(); return current.WebURL }, func(text string) { updateServer(func(server *workspace.DeploymentServer) { server.WebURL = text }) }, func() string { return "https://example.test/" }))
		return core.Scroll{TestID: prefix + "form.scroll", Style: fill, Children: []core.Node{core.View{Style: core.Style{Gap: 10, Padding: core.Edges{Left: 20, Right: 18, Bottom: 20}}, Children: fields}}}
	}
	mappingsForm := func() core.Node {
		server, ok := currentServer()
		if !ok {
			return core.Text{ContentFunc: tr.SettingsDeploymentSelect, StyleFunc: ui.Colored(role(cx, "textMuted"))}
		}
		updateMapping := func(index int, update func(*workspace.DeploymentMapping)) {
			updateServer(func(server *workspace.DeploymentServer) {
				if index >= 0 && index < len(server.Mappings) {
					update(&server.Mappings[index])
				}
			})
		}
		addMapping := iconButton(cx, prefix+"mappings.add", tr.SettingsDeploymentAddMapping, icons.Plus, 22, func() {
			updateServer(func(server *workspace.DeploymentServer) {
				server.Mappings = append(server.Mappings, workspace.DeploymentMapping{})
			})
		})
		rows := []core.Node{core.View{Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{core.Text{ContentFunc: tr.SettingsDeploymentMappingLocal, Style: core.Style{FlexGrow: 1}}, core.Text{ContentFunc: tr.SettingsDeploymentMappingDeployment, Style: core.Style{FlexGrow: 1}}, core.Text{ContentFunc: tr.SettingsDeploymentMappingWeb, Style: core.Style{FlexGrow: 1}}, addMapping}}}
		for index := range server.Mappings {
			position := index
			input := func(id string, value func(workspace.DeploymentMapping) string, change func(*workspace.DeploymentMapping, string)) core.Node {
				return core.Input{TestID: prefix + "mappings." + strconv.Itoa(position) + "." + id, Value: func() string {
					current, _ := currentServer()
					if position >= len(current.Mappings) {
						return ""
					}
					return value(current.Mappings[position])
				}, NoAutoCorrect: true, OnChange: func(text string) {
					updateMapping(position, func(mapping *workspace.DeploymentMapping) { change(mapping, text) })
				}, Style: core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4, FlexGrow: 1, MinWidth: core.Pt(100)}, StyleFunc: func() core.Style { return settingsFieldStyle(cx) }}
			}
			removeMapping := iconButton(cx, prefix+"mappings."+strconv.Itoa(position)+".remove", tr.SettingsDeploymentRemoveMapping, icons.Minus, 22, func() {
				updateServer(func(server *workspace.DeploymentServer) {
					if position >= 0 && position < len(server.Mappings) {
						server.Mappings = slices.Delete(server.Mappings, position, position+1)
					}
				})
			})
			rows = append(rows, core.View{Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{input("local", func(mapping workspace.DeploymentMapping) string { return mapping.Local }, func(mapping *workspace.DeploymentMapping, text string) { mapping.Local = text }), input("deployment", func(mapping workspace.DeploymentMapping) string { return mapping.Deployment }, func(mapping *workspace.DeploymentMapping, text string) { mapping.Deployment = text }), input("web", func(mapping workspace.DeploymentMapping) string { return mapping.Web }, func(mapping *workspace.DeploymentMapping, text string) { mapping.Web = text }), removeMapping}})
		}
		return core.Scroll{TestID: prefix + "mappings.scroll", Style: fill, Children: []core.Node{core.View{Style: core.Style{Gap: 8, Padding: core.Edges{Left: 20, Right: 18, Bottom: 20}}, Children: rows}}}
	}
	excludedForm := func() core.Node {
		_, ok := currentServer()
		if !ok {
			return core.Text{ContentFunc: tr.SettingsDeploymentSelect, StyleFunc: ui.Colored(role(cx, "textMuted"))}
		}
		return core.View{Style: core.Style{Gap: 8, Padding: core.Edges{Left: 20, Right: 18, Bottom: 20}}, Children: []core.Node{
			core.Text{ContentFunc: tr.SettingsDeploymentExcludedPaths, Role: core.RoleHeader},
			core.Input{TestID: prefix + "excludedPaths", Multiline: true, Value: func() string { current, _ := currentServer(); return strings.Join(current.ExcludedPaths, "\n") }, OnChange: func(text string) {
				updateServer(func(server *workspace.DeploymentServer) { server.ExcludedPaths = splitDeploymentLines(text) })
			}, Style: core.Style{Width: core.Pct(100), Height: core.Pt(160), BorderWidth: 1, CornerRadius: 4, Padding: core.Symmetric(6, 8)}, StyleFunc: func() core.Style { return settingsFieldStyle(cx) }},
			core.Text{ContentFunc: tr.SettingsDeploymentExclude, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
		}}
	}
	groupForm := func() core.Node {
		_, ok := currentGroup()
		if !ok {
			return core.Text{ContentFunc: tr.SettingsDeploymentSelect, StyleFunc: ui.Colored(role(cx, "textMuted"))}
		}
		settings := activeSettings()
		fields := []core.Node{settingsSectionTitle(cx, tr.SettingsDeploymentServerGroup), field("group.name", tr.SettingsDeploymentName, func() string { current, _ := currentGroup(); return current.Name }, func(text string) { updateGroup(func(group *workspace.DeploymentGroup) { group.Name = text }) }, nil), settingsSectionTitle(cx, tr.SettingsDeploymentGroupMembers)}
		for _, server := range settings.Servers {
			id, name := server.ID, server.Name
			fields = append(fields, settingsCheckbox(cx, prefix+"group.server."+id, func() string { return name }, func() bool { current, _ := currentGroup(); return slices.Contains(current.Servers, id) }, func(value bool) {
				updateGroup(func(group *workspace.DeploymentGroup) {
					if value && !slices.Contains(group.Servers, id) {
						group.Servers = append(group.Servers, id)
					}
					if !value {
						group.Servers = slices.DeleteFunc(group.Servers, func(member string) bool { return member == id })
					}
				})
			}))
		}
		return core.Scroll{TestID: prefix + "group.scroll", Style: fill, Children: []core.Node{core.View{Style: core.Style{Gap: 10, Padding: core.Edges{Left: 20, Right: 18, Bottom: 20}}, Children: fields}}}
	}
	detail := core.Dynamic(func(cx *core.Scope) core.Node {
		if _, ok := currentGroup(); ok {
			return groupForm()
		}
		return core.View{Style: fill, Children: []core.Node{
			base.Tabs{TestID: prefix + "tabs", LabelFunc: tr.SettingsDeploymentConnection, Style: row.Merge(core.Style{Gap: 10, Padding: core.Edges{Left: 20, Right: 18}, Height: core.Pt(30)}), Children: []core.Node{
				base.Tab{TestID: prefix + "tab.connection", LabelFunc: tr.SettingsDeploymentConnection, Selected: func() bool { return tab.Get() == "connection" }, OnPress: func(core.PressEvent) { tab.Set("connection") }, Children: []core.Node{core.Text{ContentFunc: tr.SettingsDeploymentConnection}}},
				base.Tab{TestID: prefix + "tab.mappings", LabelFunc: tr.SettingsDeploymentMappings, Selected: func() bool { return tab.Get() == "mappings" }, OnPress: func(core.PressEvent) { tab.Set("mappings") }, Children: []core.Node{core.Text{ContentFunc: tr.SettingsDeploymentMappings}}},
				base.Tab{TestID: prefix + "tab.excluded", LabelFunc: tr.SettingsDeploymentExcludedPaths, Selected: func() bool { return tab.Get() == "excluded" }, OnPress: func(core.PressEvent) { tab.Set("excluded") }, Children: []core.Node{core.Text{ContentFunc: tr.SettingsDeploymentExcludedPaths}}},
			}},
			core.Dynamic(func(cx *core.Scope) core.Node {
				switch tab.Get() {
				case "mappings":
					return mappingsForm()
				case "excluded":
					return excludedForm()
				default:
					return serverForm()
				}
			}),
		}}
	})
	var scope core.Node
	if d.projectRoot != "" {
		scope = settingsScopeButtons(cx, prefix[:len(prefix)-1], func() bool { return d.deployment.Get().ProjectScope }, func(project bool) {
			d.deployment.Update(func(draft deploymentSettingsDraft) deploymentSettingsDraft {
				draft.ProjectScope = project
				return draft
			})
			selectFirst()
		})
	}
	return settingsPageWithHeader(deploymentSettingsPage, settingsBreadcrumbWithActions(cx, scope, tr.SettingsBuildExecutionDeployment, tr.SettingsDeployment), core.View{Style: row.Merge(core.Style{Gap: 16, AlignItems: core.AlignStart}), Children: []core.Node{left, detail}})
}

func splitDeploymentLines(value string) []string {
	return slices.DeleteFunc(strings.FieldsFunc(value, func(r rune) bool { return r == '\n' || r == '\r' || r == ';' }), func(value string) bool { return strings.TrimSpace(value) == "" })
}

func (w *workbench) deploymentOptionsSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	const prefix = "settings.deployment.options."
	active := func() workspace.DeploymentSettings { return d.deployment.Get().active() }
	change := func(update func(*workspace.DeploymentSettings)) {
		d.deployment.Update(func(draft deploymentSettingsDraft) deploymentSettingsDraft {
			settings := draft.active()
			update(&settings)
			settings = workspace.NormalizeDeploymentSettings(settings)
			if draft.ProjectScope {
				if reflect.DeepEqual(settings, draft.Global) {
					draft.ProjectOverride = false
					draft.Project = workspace.CloneDeploymentSettings(draft.Global)
				} else {
					draft.ProjectOverride = true
					draft.Project = settings
				}
			} else {
				draft.Global = settings
			}
			return draft
		})
	}
	if d.projectRoot != "" {
		// Scope controls stay in the breadcrumb, matching the other project-scoped pages.
	}
	scope := core.Node(nil)
	if d.projectRoot != "" {
		scope = settingsScopeButtons(cx, "settings.deployment.options", func() bool { return d.deployment.Get().ProjectScope }, func(project bool) {
			d.deployment.Update(func(draft deploymentSettingsDraft) deploymentSettingsDraft {
				draft.ProjectScope = project
				return draft
			})
		})
	}
	exclude := core.Input{TestID: prefix + "exclude", Value: func() string { return strings.Join(active().Exclude, ";") }, PlaceholderFunc: func() string { return ".git;.idea;*.pyc" }, NoAutoCorrect: true, OnChange: func(value string) {
		change(func(settings *workspace.DeploymentSettings) {
			settings.Exclude = splitDeploymentLines(strings.ReplaceAll(value, ";", "\n"))
		})
	}, Style: core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4, FlexGrow: 1, MinWidth: core.Pt(220)}, StyleFunc: func() core.Style { return settingsFieldStyle(cx) }}
	auto := w.welcomeSelect(cx, welcomePicker{id: prefix + "autoUpload", label: tr.SettingsDeploymentAutoUpload, options: []func() string{tr.SettingsDeploymentNever, tr.SettingsDeploymentOnExplicitSave, tr.SettingsDeploymentAlways}, selected: func() int {
		switch active().AutoUpload {
		case workspace.AutoUploadOnExplicitSave:
			return 1
		case workspace.AutoUploadAlways:
			return 2
		default:
			return 0
		}
	}, choose: func(index int) {
		change(func(settings *workspace.DeploymentSettings) {
			settings.AutoUpload = []workspace.AutoUpload{workspace.AutoUploadNever, workspace.AutoUploadOnExplicitSave, workspace.AutoUploadAlways}[index]
		})
	}, minWidth: 220})
	return settingsPageWithHeader(deploymentOptionsSettingsPage, settingsBreadcrumbWithActions(cx, scope, tr.SettingsBuildExecutionDeployment, tr.SettingsDeployment, tr.SettingsDeploymentOptions), settingsLanguageRow(settingsLabel(cx, settingsLabelWithColon(cx, tr.SettingsDeploymentExclude)), exclude), settingsLanguageRow(settingsLabel(cx, settingsLabelWithColon(cx, tr.SettingsDeploymentAutoUpload)), auto), settingsCheckbox(cx, prefix+"deleteRemote", tr.SettingsDeploymentDeleteRemote, func() bool { return active().DeleteRemote }, func(value bool) {
		change(func(settings *workspace.DeploymentSettings) { settings.DeleteRemote = value })
	}), settingsCheckbox(cx, prefix+"preserveTimestamps", tr.SettingsDeploymentPreserveTimestamps, func() bool { return active().PreserveTimestamps }, func(value bool) {
		change(func(settings *workspace.DeploymentSettings) { settings.PreserveTimestamps = value })
	}))
}

func deploymentSettingsSearchTerms(tr locales.Messages) []string {
	en := locales.In("en")
	return []string{tr.SettingsDeployment(), en.SettingsDeployment(), tr.SettingsDeploymentServers(), en.SettingsDeploymentServers(), tr.SettingsDeploymentConnection(), en.SettingsDeploymentConnection(), tr.SettingsDeploymentMappings(), en.SettingsDeploymentMappings(), tr.SettingsDeploymentExcludedPaths(), en.SettingsDeploymentExcludedPaths(), tr.SettingsDeploymentRootPath(), en.SettingsDeploymentRootPath(), tr.SettingsDeploymentWebURL(), en.SettingsDeploymentWebURL(), tr.SettingsDeploymentSSHConfiguration(), en.SettingsDeploymentSSHConfiguration(), tr.SettingsRunTargetsSSHProfile(), en.SettingsRunTargetsSSHProfile(), tr.SettingsRunTargetsUseHostOrAlias(), en.SettingsRunTargetsUseHostOrAlias(), "sftp", "ftp", "ftps", "ssh", "server", "mounted", "remote", "deployment"}
}

func deploymentOptionsSettingsSearchTerms(tr locales.Messages) []string {
	en := locales.In("en")
	return []string{tr.SettingsDeploymentOptions(), en.SettingsDeploymentOptions(), tr.SettingsDeploymentExclude(), en.SettingsDeploymentExclude(), tr.SettingsDeploymentAutoUpload(), en.SettingsDeploymentAutoUpload(), tr.SettingsDeploymentDeleteRemote(), en.SettingsDeploymentDeleteRemote(), tr.SettingsDeploymentPreserveTimestamps(), en.SettingsDeploymentPreserveTimestamps(), "upload", "timestamps", "exclude", "remote"}
}
