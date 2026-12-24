package workbench

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	servicesGroupPrefix = "group:"
	servicesGroupSpring = "group:spring-boot"
	servicesGroupDocker = "group:docker"
	servicesGroupTomcat = "group:tomcat"
	servicesGroupHTTP   = "group:http"
	servicesRunPrefix   = "run:"
	servicesDockerPref  = "docker:"
	servicesTomcatPref  = "tomcat:"
	servicesHTTPPrefix  = "http:"
)

func servicesGroupIDForType(typeID string) string {
	switch typeID {
	case "docker", "docker-compose", "docker-image", "docker-dockerfile":
		return servicesGroupDocker
	case "tomcat":
		return servicesGroupTomcat
	case "http":
		return servicesGroupHTTP
	default:
		return servicesGroupPrefix + typeID
	}
}

func servicesRunNodeID(configID string) string {
	return servicesRunPrefix + configID
}

type serviceTreeRow struct {
	id         string
	parentID   string
	isGroup    bool
	groupType  string
	label      string
	secondary  string
	icon       glyph
	running    bool
	debugging  bool
	failed     bool
	configID   string
	baseURL    string
	container  string
	tomcatID   string
	exchangeID string
	totalCount int
	runCount   int
}

type serviceTreeModel struct {
	items        []base.TreeItem
	byID         map[string]serviceTreeRow
	allGroupIDs  []string
	filterActive bool
}

func (w *workbench) buildServiceTreeModel(tree *projectTree, tr locales.Messages) serviceTreeModel {
	model := serviceTreeModel{
		byID: make(map[string]serviceTreeRow),
	}
	if tree == nil || tree.services == nil {
		return model
	}
	svc := tree.services
	svc.springRevision.Get()
	groupByType := svc.groupByType.Get()
	hideStopped := svc.hideStopped.Get()
	query := strings.ToLower(strings.TrimSpace(svc.filterQuery.Get()))
	model.filterActive = query != ""
	managedTypes := w.servicesConfigTypes(tree)
	allConfigs := w.runConfigs(tree).Items

	matchesFilter := func(label, secondary string) bool {
		if query == "" {
			return true
		}
		return strings.Contains(strings.ToLower(label+" "+secondary), query)
	}

	addGroup := func(groupID, groupType, groupLabel string, groupIcon glyph, children []serviceTreeRow) {
		if !groupByType {
			for _, ch := range children {
				model.byID[ch.id] = ch
				model.items = append(model.items, base.TreeItem{ID: ch.id, Label: ch.label})
			}
			return
		}
		runCount := 0
		for _, ch := range children {
			if ch.running {
				runCount++
			}
		}
		if query != "" && len(children) == 0 && !matchesFilter(groupLabel, "") {
			return
		}
		sec := ""
		if len(children) > 0 {
			if runCount > 0 {
				sec = fmt.Sprintf("%d/%d", runCount, len(children))
			} else {
				sec = strconv.Itoa(len(children))
			}
		}
		groupRow := serviceTreeRow{
			id:         groupID,
			isGroup:    true,
			groupType:  groupType,
			label:      groupLabel,
			secondary:  sec,
			icon:       groupIcon,
			running:    runCount > 0,
			totalCount: len(children),
			runCount:   runCount,
		}
		model.byID[groupID] = groupRow
		model.allGroupIDs = append(model.allGroupIDs, groupID)

		childItems := make([]base.TreeItem, 0, len(children))
		for _, ch := range children {
			model.byID[ch.id] = ch
			childItems = append(childItems, base.TreeItem{ID: ch.id, Label: ch.label})
		}
		model.items = append(model.items, base.TreeItem{
			ID:       groupID,
			Label:    groupLabel,
			Children: childItems,
		})
	}

	// 1. Spring Boot group.
	springItems := w.springBootServicesList(tree)
	springManaged := slices.Contains(managedTypes, "spring-boot")
	if springManaged || len(springItems) > 0 {
		var children []serviceTreeRow
		for _, sb := range springItems {
			runSess := svc.runSession(sb.ConfigID)
			dbgSess := svc.debugSession(sb.ConfigID)
			active := sb.Active || (runSess != nil && runSess.active.Get()) || (dbgSess != nil && dbgSess.active.Get())
			debugging := dbgSess != nil && dbgSess.active.Get()
			failed := runSess != nil && runSess.failed.Get()
			if hideStopped && !active {
				continue
			}
			portLabel := ""
			if sb.Port > 0 {
				portLabel = fmt.Sprintf(":%d", sb.Port)
			}
			if !matchesFilter(sb.Name, portLabel+" "+sb.BaseURL) {
				continue
			}
			children = append(children, serviceTreeRow{
				id:        servicesRunNodeID(sb.ConfigID),
				parentID:  servicesGroupSpring,
				groupType: "spring-boot",
				label:     sb.Name,
				secondary: portLabel,
				icon:      icons.SpringBoot,
				running:   active,
				debugging: debugging,
				failed:    failed,
				configID:  sb.ConfigID,
				baseURL:   sb.BaseURL,
			})
		}
		addGroup(servicesGroupSpring, "spring-boot", tr.ServicesSpringBoot(), icons.SpringBoot, children)
	}

	// 2. Other managed Run Configuration types.
	seenTypes := map[string]bool{
		"spring-boot":       true,
		"docker-compose":    true,
		"docker-image":      true,
		"docker-dockerfile": true,
		"tomcat":            true,
	}
	for _, typeID := range managedTypes {
		if seenTypes[typeID] {
			continue
		}
		seenTypes[typeID] = true
		var children []serviceTreeRow
		seenCfg := map[string]bool{}
		for _, cfg := range allConfigs {
			if runConfigEffectiveTypeID(cfg) != typeID {
				continue
			}
			cfgID := firstNonEmpty(cfg.ID, cfg.Name)
			if cfgID == "" || seenCfg[cfgID] {
				continue
			}
			seenCfg[cfgID] = true
			runSess := svc.runSession(cfgID)
			dbgSess := svc.debugSession(cfgID)
			active := (runSess != nil && runSess.active.Get()) || (dbgSess != nil && dbgSess.active.Get())
			debugging := dbgSess != nil && dbgSess.active.Get()
			failed := runSess != nil && runSess.failed.Get()
			if hideStopped && !active {
				continue
			}
			if !matchesFilter(cfg.Name, typeID) {
				continue
			}
			children = append(children, serviceTreeRow{
				id:        servicesRunNodeID(cfgID),
				parentID:  servicesGroupIDForType(typeID),
				groupType: typeID,
				label:     cfg.Name,
				icon:      runConfigGlyph(cfg),
				running:   active,
				debugging: debugging,
				failed:    failed,
				configID:  cfgID,
			})
		}
		for _, id := range svc.attachedSessionIDsForType(typeID) {
			if seenCfg[id] {
				continue
			}
			seenCfg[id] = true
			runSess := svc.runSession(id)
			dbgSess := svc.debugSession(id)
			var cfg goRunConfig
			if runSess != nil {
				cfg = runSess.config
			} else if dbgSess != nil {
				cfg = dbgSess.config
			}
			active := (runSess != nil && runSess.active.Get()) || (dbgSess != nil && dbgSess.active.Get())
			debugging := dbgSess != nil && dbgSess.active.Get()
			failed := runSess != nil && runSess.failed.Get()
			if hideStopped && !active {
				continue
			}
			name := firstNonEmpty(cfg.Name, id)
			if !matchesFilter(name, typeID) {
				continue
			}
			children = append(children, serviceTreeRow{
				id:        servicesRunNodeID(id),
				parentID:  servicesGroupIDForType(typeID),
				groupType: typeID,
				label:     name,
				icon:      runConfigGlyph(cfg),
				running:   active,
				debugging: debugging,
				failed:    failed,
				configID:  id,
			})
		}
		addGroup(servicesGroupIDForType(typeID), typeID, runConfigTypeLabel(tr, typeID), runConfigTypeIcon(typeID), children)
	}

	// 3. Docker group.
	dockerManaged := slices.Contains(managedTypes, "docker-compose") ||
		slices.Contains(managedTypes, "docker-image") ||
		slices.Contains(managedTypes, "docker-dockerfile")
	containers := svc.dockerContainers.Get()
	if dockerManaged || len(containers) > 0 {
		var children []serviceTreeRow
		for _, c := range containers {
			running := strings.EqualFold(c.State, "running")
			if hideStopped && !running {
				continue
			}
			label := c.Name
			if c.ComposeService != "" {
				label = c.ComposeProject + "/" + c.ComposeService
			}
			if !matchesFilter(label, c.Image+" "+c.Status) {
				continue
			}
			children = append(children, serviceTreeRow{
				id:        servicesDockerPref + c.ID,
				parentID:  servicesGroupDocker,
				groupType: "docker",
				label:     label,
				secondary: c.Image,
				icon:      icons.Docker,
				running:   running,
				container: c.ID,
			})
		}
		addGroup(servicesGroupDocker, "docker", tr.ServicesDocker(), icons.Docker, children)
	}

	// 4. Tomcat group.
	tomcatManaged := slices.Contains(managedTypes, "tomcat")
	tomcats := svc.tomcatConfigs.Get()
	if tomcatManaged || len(tomcats) > 0 {
		var children []serviceTreeRow
		tRunning := svc.tomcatRunning.Get()
		tSel := svc.tomcatSelected.Get()
		for _, tc := range tomcats {
			active := tRunning && (tc.ID == tSel || tSel == "")
			if hideStopped && !active {
				continue
			}
			portLabel := ""
			if tc.Port > 0 {
				portLabel = fmt.Sprintf(":%d", tc.Port)
			}
			if !matchesFilter(tc.Name, portLabel) {
				continue
			}
			children = append(children, serviceTreeRow{
				id:        servicesTomcatPref + tc.ID,
				parentID:  servicesGroupTomcat,
				groupType: "tomcat",
				label:     tc.Name,
				secondary: portLabel,
				icon:      icons.Tomcat,
				running:   active,
				tomcatID:  tc.ID,
			})
		}
		addGroup(servicesGroupTomcat, "tomcat", tr.ServicesTomcat(), icons.Tomcat, children)
	}

	// 5. HTTP Requests group.
	if tree.http != nil {
		entries := tree.http.entries.Get()
		httpRunning := tree.http.running.Get() != nil
		var children []serviceTreeRow
		for _, entry := range entries {
			if hideStopped && !httpRunning {
				continue
			}
			code := strconv.Itoa(entry.Code)
			if entry.Code == 0 {
				code = tr.HttpHistoryErrorStatus()
			}
			if !matchesFilter(entry.Label, entry.Method+" "+code) {
				continue
			}
			children = append(children, serviceTreeRow{
				id:         servicesHTTPPrefix + entry.ID,
				parentID:   servicesGroupHTTP,
				groupType:  "http",
				label:      entry.Label,
				secondary:  code,
				icon:       icons.HTTPClient,
				running:    httpRunning,
				failed:     entry.Code == 0 || entry.Code >= 400,
				exchangeID: entry.ID,
			})
		}
		addGroup(servicesGroupHTTP, "http", tr.ServicesHTTPRequests(), icons.HTTPClient, children)
	}

	return model
}

func (w *workbench) servicesTreePane(cx *core.Scope, tree *projectTree) core.Node {
	tr := locales.For(cx)
	svc := tree.services
	filterRef := new(core.Ref)

	treeModel := core.NewMemoFunc(cx, func() serviceTreeModel {
		return w.buildServiceTreeModel(tree, tr)
	}, nil)

	selectedConfigID := func() string {
		sel := svc.selectedNode.Get()
		if id, ok := strings.CutPrefix(sel, servicesRunPrefix); ok && id != "spring-default" {
			return id
		}
		return ""
	}

	addBtn := popupButton(iconButton(cx, "services.add", tr.ServicesAddService, icons.Plus, 24, nil), func() []desktop.MenuItem {
		menuIcon := func(icon glyph) desktop.MenuIcon { return desktop.MenuIcon{SVG: icon.SVG(cx.Dark(), 16)} }
		return []desktop.MenuItem{
			{Label: tr.ServicesAddRunConfigType(), Icon: menuIcon(icons.Run), OnSelect: func() {
				svc.addTypeDialogOpen.Set(true)
			}},
			{Label: tr.ServicesAddRunConfig(), Icon: menuIcon(icons.Settings), OnSelect: func() {
				w.showRunConfig()
			}},
			{Separator: true},
			{Label: tr.ServicesAddDockerConnection(), Icon: menuIcon(icons.Docker), OnSelect: func() {
				svc.selectNode(servicesGroupDocker)
				w.refreshDockerContainers(tree)
			}},
			{Label: tr.ServicesAddTomcatServer(), Icon: menuIcon(icons.Tomcat), OnSelect: func() {
				w.addTomcatConfigAndSelect(tree)
			}},
			{Label: tr.ServicesAddHTTPRequest(), Icon: menuIcon(icons.HTTPClient), OnSelect: func() {
				w.runAction(httpNewID)
			}},
		}
	})

	editBtn := iconButton(cx, "services.edit-config", tr.ServicesEditConfiguration, icons.Edit, 24, func() {
		if cfgID := selectedConfigID(); cfgID != "" {
			w.showRunConfigFor(cfgID, core.FocusedRef(w.cx))
		} else {
			w.showRunConfig()
		}
	})
	editBtn.Disabled = func() bool {
		sel := svc.selectedNode.Get()
		return !strings.HasPrefix(sel, servicesRunPrefix) && sel != servicesGroupSpring
	}
	editBtn.StyleFunc = func() core.Style {
		st := hoverStyle(cx)
		if editBtn.Disabled() {
			st.Opacity = core.Alpha(.42)
		}
		return st
	}

	viewOptsBtn := popupButton(iconButton(cx, "services.view-options", tr.ServicesViewOptions, icons.Eye, 24, nil), func() []desktop.MenuItem {
		return []desktop.MenuItem{
			{
				Label:     tr.ServicesGroupByType(),
				Checkable: true,
				Checked:   svc.groupByType.Get(),
				OnSelect:  func() { svc.groupByType.Set(!svc.groupByType.Get()) },
			},
			{
				Label:     tr.ServicesShowDashboard(),
				Checkable: true,
				Checked:   svc.showDashboard.Get(),
				OnSelect:  func() { svc.showDashboard.Set(!svc.showDashboard.Get()) },
			},
			{
				Label:     tr.ServicesHideStopped(),
				Checkable: true,
				Checked:   svc.hideStopped.Get(),
				OnSelect:  func() { svc.hideStopped.Set(!svc.hideStopped.Get()) },
			},
			{
				Label:     tr.ServicesFilterServices(),
				Checkable: true,
				Checked:   svc.filterOpen.Get(),
				OnSelect: func() {
					next := !svc.filterOpen.Get()
					svc.filterOpen.Set(next)
					if next {
						cx.Post(filterRef.Focus)
					} else {
						svc.filterQuery.Set("")
					}
				},
			},
			{Separator: true},
			{
				Label: tr.ServicesConfigureTypesTitle(),
				OnSelect: func() {
					svc.addTypeDialogOpen.Set(true)
				},
			},
		}
	})

	expandAll := func() {
		m := treeModel.GetUntracked()
		svc.expandedGroups.Set(slices.Clone(m.allGroupIDs))
	}
	collapseAll := func() {
		svc.expandedGroups.Set(nil)
	}

	toolbar := core.View{
		TestID: "services.tree.toolbar",
		Role:   core.RoleToolbar,
		Label:  tr.Services(),
		Style:  row.Merge(core.Style{Height: core.Pt(28), Gap: 2, Padding: core.Symmetric(0, 4), Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink}),
		StyleFunc: func() core.Style {
			return core.Style{BorderColor: role(cx, "line")()}
		},
		Children: []core.Node{
			addBtn,
			editBtn,
			viewOptsBtn,
			core.View{Style: fill},
			iconButton(cx, "services.expand-all", tr.ServicesExpandAll, icons.ExpandAll, 24, expandAll),
			iconButton(cx, "services.collapse-all", tr.ServicesCollapseAll, icons.CollapseAll, 24, collapseAll),
		},
	}

	filterBar := core.Show{
		When: svc.filterOpen.Get,
		Then: func(cx *core.Scope) core.Node {
			return core.View{
				Style: row.Merge(core.Style{Gap: 4, Padding: core.Symmetric(4, 6), Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink}),
				StyleFunc: func() core.Style {
					return core.Style{BorderColor: role(cx, "line")()}
				},
				Children: []core.Node{
					core.Input{
						TestID:          "services.tree.filter",
						Ref:             filterRef,
						Role:            core.RoleSearchField,
						LabelFunc:       tr.ServicesFilterServices,
						PlaceholderFunc: tr.ServicesFilterPlaceholder,
						Value:           svc.filterQuery.Get,
						OnChange:        svc.filterQuery.Set,
						NoAutoCorrect:   true,
						Style:           fill.Merge(core.Style{Height: core.Pt(24), Padding: core.Symmetric(0, 6), CornerRadius: 4, BorderWidth: 1}),
						StyleFunc:       func() core.Style { return w.textStyle(labelSize).Merge(settingsFieldStyle(cx)) },
					},
					iconButton(cx, "services.tree.filter.close", tr.Close, icons.Close, 22, func() {
						svc.filterQuery.Set("")
						svc.filterOpen.Set(false)
					}),
				},
			}
		},
	}

	treeView := base.Tree{
		TestID:        "services.tree",
		Ref:           &svc.treeRef,
		Label:         tr.ServicesTreeLabel(),
		Style:         fill,
		EstimatedSize: w.metrics().row,
		Items: func() []base.TreeItem {
			return treeModel.Get().items
		},
		Expanded: func() []string {
			m := treeModel.Get()
			if m.filterActive {
				return m.allGroupIDs
			}
			return svc.expandedGroups.Get()
		},
		OnExpandedChange: func(ids []string) {
			if strings.TrimSpace(svc.filterQuery.GetUntracked()) == "" {
				svc.expandedGroups.Set(slices.Clone(ids))
			}
		},
		Selected: func() *string {
			if sel := svc.selectedNode.Get(); sel != "" {
				return &sel
			}
			return nil
		},
		OnSelectedChange: func(id string) {
			w.selectServiceNode(tree, id)
			if r, ok := treeModel.GetUntracked().byID[id]; ok {
				switch {
				case id == servicesGroupDocker || strings.HasPrefix(id, servicesDockerPref):
					if !svc.dockerLoaded {
						w.refreshDockerContainers(tree)
					}
					if r.container != "" {
						svc.dockerSelected.Set(r.container)
						if svc.dockerLogTarget.Get() != r.container {
							w.startDockerLogsStream(tree, r.container)
						}
					}
				case r.tomcatID != "":
					svc.tomcatSelected.Set(r.tomcatID)
				case r.exchangeID != "":
					w.selectHTTPExchange(tree, r.exchangeID)
				case id == servicesGroupHTTP:
					w.refreshHTTPHistory(tree)
				}
			}
		},
		ItemStyleFunc: func() core.Style {
			p := cx.Palette()
			return core.Style{
				Height:       core.Pt(w.metrics().row),
				Padding:      core.Symmetric(0, 6),
				CornerRadius: 4,
				AriaSelected: &core.Style{Background: p.Selection},
				Hover:        &core.Style{Background: p.SurfaceHover},
			}
		},
		// Recycled row built once per cell with purely reactive bindings (zero core.Dynamic inside Row).
		Row: func(_ *core.Scope, info base.TreeRow) core.Node {
			currentRow := func() (serviceTreeRow, bool) {
				id := info.Entry().ID
				if id == "" {
					return serviceTreeRow{}, false
				}
				r, ok := treeModel.Get().byID[id]
				return r, ok
			}

			disclosure := base.Button{
				NoFocus:   true,
				LabelFunc: func() string { return locales.ToggleFolder(cx) },
				Expanded:  info.Expanded,
				OnPress:   func(core.PressEvent) { info.Toggle() },
				Style:     center.Merge(core.Style{Width: core.Pt(14), Height: core.Pt(14), FlexShrink: core.NoShrink}),
				StyleFunc: func() core.Style {
					cur, found := currentRow()
					if !info.Entry().Folder && (!found || !cur.isGroup) {
						return core.Style{Display: core.DisplayNone}
					}
					return core.Style{}
				},
				Children: []core.Node{
					icons.ViewOf(func() glyph {
						if info.Expanded() {
							return icons.ChevronDown
						}
						return icons.ChevronRight
					}, 11, role(cx, "textMuted")),
				},
			}

			statusDot := core.View{
				Style: core.Style{Width: core.Pt(7), Height: core.Pt(7), CornerRadius: 4, FlexShrink: core.NoShrink},
				StyleFunc: func() core.Style {
					cur, found := currentRow()
					if info.Entry().Folder || (found && cur.isGroup) {
						return core.Style{Display: core.DisplayNone}
					}
					if !found {
						return core.Style{Background: role(cx, "textMuted")(), Opacity: core.Alpha(0.45)}
					}
					switch {
					case cur.failed:
						return core.Style{Background: cx.Palette().Danger}
					case cur.debugging:
						return core.Style{Background: role(cx, "info")()}
					case cur.running:
						return core.Style{Background: role(cx, "success")()}
					default:
						return core.Style{Background: role(cx, "textMuted")(), Opacity: core.Alpha(0.45)}
					}
				},
			}

			return core.View{
				TestIDFunc: func() string {
					if id := info.Entry().ID; id != "" {
						return "services.tree.row." + id
					}
					return ""
				},
				Style: row.Merge(fill).Merge(core.Style{Gap: 5}),
				StyleFunc: func() core.Style {
					depth := info.Entry().Depth
					return core.Style{Padding: core.Edges{Left: core.Points(4 + depth*14), Right: 4}}
				},
				OnContextMenu: func(ev core.ContextMenuEvent) {
					id := info.Entry().ID
					if id == "" {
						return
					}
					w.selectServiceNode(tree, id)
					cur, found := treeModel.GetUntracked().byID[id]
					if !found {
						return
					}
					items := w.serviceNodeContextMenu(cx, tree, cur)
					if len(items) > 0 {
						showPopupMenu(cx, items, ev.PagePosition, svc.treeRef.Focus)
					}
				},
				Children: []core.Node{
					disclosure,
					statusDot,
					icons.ViewOf(func() glyph {
						if cur, found := currentRow(); found && cur.icon != "" {
							return cur.icon
						}
						return icons.ToolServices
					}, 14, nil),
					core.Text{
						ContentFunc: func() string {
							if cur, found := currentRow(); found {
								return cur.label
							}
							return info.Entry().Label
						},
						MaxLines: 1,
						Style:    core.Style{FlexGrow: 1, MinWidth: core.Pt(0), TextOverflow: core.EllipsizeTail},
						StyleFunc: func() core.Style {
							cur, found := currentRow()
							st := w.textStyle(bodySize)
							if found && cur.isGroup {
								st.FontWeight = ui.Semibold
							}
							if found && cur.failed {
								st.Color = cx.Palette().Danger
							}
							return st
						},
					},
					core.Text{
						ContentFunc: func() string {
							if cur, found := currentRow(); found {
								return cur.secondary
							}
							return ""
						},
						MaxLines: 1,
						Style:    core.Style{FontFamily: codeFont, FontSize: labelSize, FlexShrink: core.NoShrink},
						StyleFunc: func() core.Style {
							return core.Style{Color: role(cx, "textMuted")()}
						},
					},
				},
			}
		},
	}

	return core.View{
		TestID: "services.tree.pane",
		Style:  fill.Merge(core.Style{Borders: core.Edges{Right: 1}}),
		StyleFunc: func() core.Style {
			return core.Style{BorderColor: role(cx, "line")()}
		},
		Children: []core.Node{toolbar, filterBar, treeView},
	}
}

func (w *workbench) serviceNodeContextMenu(cx *core.Scope, tree *projectTree, r serviceTreeRow) []desktop.MenuItem {
	tr := locales.For(cx)
	menuIcon := func(icon glyph) desktop.MenuIcon { return desktop.MenuIcon{SVG: icon.SVG(cx.Dark(), 16)} }

	if r.isGroup {
		var items []desktop.MenuItem
		switch r.groupType {
		case "docker":
			items = append(items, desktop.MenuItem{Label: tr.Refresh(), Icon: menuIcon(icons.Refresh), OnSelect: func() { w.refreshDockerContainers(tree) }})
		case "tomcat":
			items = append(items, desktop.MenuItem{Label: tr.ServicesAddTomcatServer(), Icon: menuIcon(icons.Plus), OnSelect: func() { w.addTomcatConfigAndSelect(tree) }})
		case "http":
			items = append(items,
				desktop.MenuItem{Label: tr.ServicesAddHTTPRequest(), Icon: menuIcon(icons.Plus), OnSelect: func() { w.runAction(httpNewID) }},
				desktop.MenuItem{Label: tr.ReloadHTTPHistory(), Icon: menuIcon(icons.Refresh), OnSelect: func() { w.refreshHTTPHistory(tree) }},
			)
		default:
			groupType := r.groupType
			items = append(items,
				desktop.MenuItem{Label: tr.ServicesStartAll(), Icon: menuIcon(icons.Run), OnSelect: func() { w.startAllServicesInGroup(tree, groupType) }},
				desktop.MenuItem{Label: tr.ServicesStopAll(), Icon: menuIcon(icons.Stop), OnSelect: func() { w.stopAllServicesInGroup(tree, groupType) }},
				desktop.MenuItem{Separator: true},
				desktop.MenuItem{Label: tr.ServicesRemoveFromServices(), Icon: menuIcon(icons.Delete), OnSelect: func() { w.toggleServicesConfigType(tree, groupType) }},
			)
		}
		return items
	}

	switch {
	case r.configID != "":
		cfgID := r.configID
		cfg, hasCfg := w.findRunConfigByID(tree, cfgID)
		runSess := tree.services.runSession(cfgID)
		dbgSess := tree.services.debugSession(cfgID)
		active := (runSess != nil && runSess.active.Get()) || (dbgSess != nil && dbgSess.active.Get())
		var items []desktop.MenuItem
		if hasCfg {
			items = append(items,
				desktop.MenuItem{Label: tr.Run(), Icon: menuIcon(icons.Run), OnSelect: func() { w.startExecution(tree, cfg) }},
				desktop.MenuItem{Label: tr.Debug(), Icon: menuIcon(icons.Debug), Disabled: !isDebuggableRunConfig(cfg), OnSelect: func() { w.debugGoConfig(tree, cfg) }},
			)
		}
		items = append(items,
			desktop.MenuItem{Label: tr.StopExecution(), Icon: menuIcon(icons.Stop), Disabled: !active, OnSelect: func() { w.stopServiceConfig(tree, cfgID) }},
		)
		if hasCfg {
			items = append(items,
				desktop.MenuItem{Separator: true},
				desktop.MenuItem{Label: tr.ServicesEditConfiguration(), Icon: menuIcon(icons.Edit), OnSelect: func() { w.showRunConfigFor(cfgID, core.FocusedRef(w.cx)) }},
			)
		}
		if r.baseURL != "" {
			url := r.baseURL
			items = append(items,
				desktop.MenuItem{Label: tr.ServicesOpenInBrowser(), Icon: menuIcon(icons.ExternalLink), OnSelect: func() { w.cx.OpenURL(url, nil) }},
				desktop.MenuItem{Label: tr.ServicesCopyBaseURL(), Icon: menuIcon(icons.Copy), OnSelect: func() { w.cx.SetClipboard(url) }},
			)
		}
		if r.groupType != "" {
			gt := r.groupType
			items = append(items,
				desktop.MenuItem{Separator: true},
				desktop.MenuItem{Label: tr.ServicesRemoveFromServices(), Icon: menuIcon(icons.Delete), OnSelect: func() { w.toggleServicesConfigType(tree, gt) }},
			)
		}
		return items

	case r.container != "":
		cid := r.container
		return []desktop.MenuItem{
			{Label: tr.ServicesStart(), Icon: menuIcon(icons.Run), OnSelect: func() { w.performDockerContainerAction(tree, "start", cid) }},
			{Label: tr.ServicesStop(), Icon: menuIcon(icons.Stop), OnSelect: func() { w.performDockerContainerAction(tree, "stop", cid) }},
			{Label: tr.ServicesRestart(), Icon: menuIcon(icons.Rerun), OnSelect: func() { w.performDockerContainerAction(tree, "restart", cid) }},
			{Separator: true},
			{Label: tr.ServicesStreamLogs(), Icon: menuIcon(icons.Refresh), OnSelect: func() { w.startDockerLogsStream(tree, cid) }},
		}

	case r.tomcatID != "":
		tid := r.tomcatID
		return []desktop.MenuItem{
			{Label: tr.ServicesStart(), Icon: menuIcon(icons.Run), Disabled: tree.services.tomcatRunning.Get(), OnSelect: func() {
				tree.services.tomcatSelected.Set(tid)
				w.startTomcatServer(tree, false)
			}},
			{Label: tr.ServicesStop(), Icon: menuIcon(icons.Stop), Disabled: !tree.services.tomcatRunning.Get(), OnSelect: func() {
				tree.services.tomcatSelected.Set(tid)
				w.stopTomcatServer(tree)
			}},
			{Label: tr.ServicesTomcatRedeploy(), Icon: menuIcon(icons.Rerun), OnSelect: func() {
				tree.services.tomcatSelected.Set(tid)
				w.startTomcatServer(tree, true)
			}},
		}
	}
	return nil
}

func (w *workbench) servicesAddTypeDialog(cx *core.Scope, tree *projectTree) core.Node {
	svc := tree.services
	return core.Show{
		When: svc.addTypeDialogOpen.Get,
		Then: func(dialogScope *core.Scope) core.Node {
			tr := locales.For(dialogScope)
			search := core.NewSignal(dialogScope, "")
			dismiss := func() { svc.addTypeDialogOpen.Set(false) }
			options := runConfigTypeOptions(tr)

			dialog := centeredDialog(dialogScope, 420)
			dialog.TestID = "services.add-type.dialog"
			dialog.LabelFunc = tr.ServicesConfigureTypesTitle
			dialog.DefaultOpen = true
			dialog.Animation = core.ModalNone
			dialog.OnCancel = dismiss

			// Only subscribe to search.Get() at the scroll container level so toggling
			// an individual checkbox updates its own reactive state without resetting scroll.
			list := core.Dynamic(func(listScope *core.Scope) core.Node {
				q := strings.ToLower(strings.TrimSpace(search.Get()))
				var rows []core.Node
				for _, opt := range options {
					if opt.debugOnly {
						continue
					}
					if q != "" && !strings.Contains(strings.ToLower(opt.label+" "+opt.id+" "+opt.group), q) {
						continue
					}
					entry := opt
					isChecked := func() bool { return slices.Contains(w.servicesConfigTypes(tree), entry.id) }
					rows = append(rows, base.Checkbox{
						TestID:  "services.add-type.option." + entry.id,
						Label:   entry.label,
						Checked: isChecked,
						OnChange: func(bool) {
							added := w.toggleServicesConfigType(tree, entry.id)
							if added {
								w.selectServiceNode(tree, servicesGroupIDForType(entry.id))
							}
						},
						Style: row.Merge(core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 8), Gap: 8, CornerRadius: 4}),
						StyleFunc: func() core.Style {
							return hoverStyle(listScope)
						},
						Children: []core.Node{
							core.View{
								Style: center.Merge(core.Style{Width: core.Pt(14), Height: core.Pt(14), CornerRadius: 3, BorderWidth: 1, FlexShrink: core.NoShrink}),
								StyleFunc: func() core.Style {
									if isChecked() {
										return core.Style{Background: listScope.Palette().Accent, BorderColor: listScope.Palette().Accent}
									}
									return core.Style{BorderColor: role(listScope, "fieldBorder")()}
								},
								Children: []core.Node{
									core.Show{When: isChecked, Then: func(cx *core.Scope) core.Node {
										return icons.View(icons.Check, 11, func() core.Color { return cx.Palette().AccentText })
									}},
								},
							},
							icons.View(entry.icon, 14, nil),
							core.Text{Content: entry.label, MaxLines: 1, Style: fill},
							core.Text{
								Content:   entry.id,
								Style:     core.Style{FontFamily: codeFont, FontSize: labelSize},
								StyleFunc: ui.Colored(role(listScope, "textMuted")),
							},
						},
					})
				}
				return core.Scroll{
					TestID: "services.add-type.list",
					Style:  core.Style{Height: core.Pt(260), BorderWidth: 1, CornerRadius: 6, Padding: core.All(4)},
					StyleFunc: func() core.Style {
						return core.Style{BorderColor: role(listScope, "line")()}
					},
					Children: rows,
				}
			})

			dialog.Children = []core.Node{
				core.View{Style: core.Style{Padding: core.All(16), Gap: 10}, Children: []core.Node{
					core.Text{Role: core.RoleHeader, ContentFunc: tr.ServicesConfigureTypesTitle, Style: core.Style{FontWeight: ui.Semibold}},
					core.Text{ContentFunc: tr.ServicesConfigureTypesHint, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(dialogScope, "textMuted"))},
					core.Input{
						TestID:          "services.add-type.search",
						Role:            core.RoleSearchField,
						LabelFunc:       tr.ServicesFilterServices,
						PlaceholderFunc: tr.ServicesFilterPlaceholder,
						Value:           search.Get,
						OnChange:        search.Set,
						NoAutoCorrect:   true,
						Style:           core.Style{Height: core.Pt(26), Padding: core.Symmetric(0, 8), CornerRadius: 4, BorderWidth: 1},
						StyleFunc:       func() core.Style { return w.textStyle(labelSize).Merge(settingsFieldStyle(dialogScope)) },
					},
					list,
					core.View{Style: row.Merge(core.Style{JustifyContent: core.JustifyEnd}), Children: []core.Node{
						ui.Button{TestID: "services.add-type.done", TextFunc: tr.Close, Variant: ui.ButtonPrimary, Size: ui.SizeSmall, OnPress: dismiss},
					}},
				}},
			}
			return dialog
		},
	}
}

func (w *workbench) findRunConfigByID(tree *projectTree, id string) (goRunConfig, bool) {
	if tree == nil || id == "" {
		return goRunConfig{}, false
	}
	for _, cfg := range w.runConfigs(tree).Items {
		cid := firstNonEmpty(cfg.ID, cfg.Name)
		if cid == id {
			return cfg, true
		}
	}
	if tree.services != nil {
		if runSess := tree.services.runSession(id); runSess != nil {
			return runSess.config, true
		}
		if dbgSess := tree.services.debugSession(id); dbgSess != nil {
			return dbgSess.config, true
		}
	}
	return goRunConfig{}, false
}

func (w *workbench) startAllServicesInGroup(tree *projectTree, groupType string) {
	if tree == nil {
		return
	}
	for _, cfg := range w.runConfigs(tree).Items {
		if runConfigEffectiveTypeID(cfg) != groupType {
			continue
		}
		cid := firstNonEmpty(cfg.ID, cfg.Name)
		if tree.services != nil {
			if rs := tree.services.runSession(cid); rs != nil && rs.active.Get() {
				continue
			}
			if ds := tree.services.debugSession(cid); ds != nil && ds.active.Get() {
				continue
			}
		}
		launchCfg := cloneRunConfig(cfg)
		launchCfg.keepDashboardSelection = true
		w.startExecution(tree, launchCfg)
	}
}

func (w *workbench) stopAllServicesInGroup(tree *projectTree, groupType string) {
	if tree == nil || tree.services == nil {
		return
	}
	for _, id := range tree.services.attachedSessionIDsForType(groupType) {
		w.stopServiceConfig(tree, id)
	}
}

func (w *workbench) stopServiceConfig(tree *projectTree, configID string) {
	if tree == nil || tree.services == nil || configID == "" {
		return
	}
	if rs := tree.services.runSession(configID); rs != nil && rs.active.Get() {
		rs.stopOrForceKill()
	}
	if ds := tree.services.debugSession(configID); ds != nil && ds.active.Get() {
		ds.stopOrForceKill()
	}
}

func (w *workbench) gracefulExitServiceConfig(tree *projectTree, configID, baseURL string) {
	if tree == nil || tree.services == nil || configID == "" {
		return
	}
	// Restricted Mode defense: never issue loopback HTTP shutdown when project is untrusted or tools context is absent.
	actuatorURL := ""
	if tree.root != nil && tree.root.RequireTrust() == nil && tree.tools != nil {
		actuatorURL = baseURL
	}
	if rs := tree.services.runSession(configID); rs != nil && rs.active.Get() {
		rs.gracefulExit(tree.tools, actuatorURL, func(msg string) {
			w.cx.Post(func() {
				if tree.ctx == nil || tree.ctx.Err() == nil {
					rs.appendOutput([]runOutput{{stream: workspace.GoSystem, text: msg}})
				}
			})
		})
	}
	if ds := tree.services.debugSession(configID); ds != nil && ds.active.Get() {
		ds.gracefulExit(tree.tools, actuatorURL, func(msg string) {
			w.cx.Post(func() {
				if tree.ctx == nil || tree.ctx.Err() == nil {
					ds.appendOutput([]runOutput{{stream: workspace.GoSystem, text: msg}})
				}
			})
		})
	}
}
