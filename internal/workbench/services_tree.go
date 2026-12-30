package workbench

import (
	"context"
	"fmt"
	"math"
	"slices"
	"sort"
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

const (
	servicesGroupPrefix  = "group:"
	servicesStatusPrefix = "status:"
	servicesGroupSpring  = "group:spring-boot"
	servicesGroupDocker  = "group:docker"
	servicesGroupTomcat  = "group:tomcat"
	servicesGroupHTTP    = "group:http"
	servicesRunPrefix    = "run:"
	servicesDockerPref   = "docker:"
	servicesTomcatPref   = "tomcat:"
	servicesHTTPPrefix   = "http:"
)

func looksLikeHTTPTarget(rest, method string) bool {
	if rest == "" {
		return false
	}
	lower := strings.ToLower(rest)
	if strings.HasPrefix(rest, "/") ||
		strings.HasPrefix(rest, "{{") ||
		strings.Contains(rest, "://") ||
		strings.HasPrefix(lower, "localhost:") ||
		strings.HasPrefix(rest, "127.0.0.1") ||
		strings.HasPrefix(rest, "[::1]") {
		return true
	}
	if method != "" && len(rest) >= len(method) && strings.EqualFold(rest[:len(method)], method) {
		if len(rest) == len(method) || rest[len(method)] == ' ' || rest[len(method)] == '\t' {
			return true
		}
	}
	if !strings.ContainsAny(rest, " \t") && strings.ContainsAny(rest, "/:.") {
		return true
	}
	return false
}

// httpDisplayTarget removes any redundant leading HTTP method prefix from an exchange label
// so tree rows, history rows, and detail headers never render duplicate methods like "POST POST /api",
// while preserving human-readable request names such as "Post Order" or "Get User Profile".
func httpDisplayTarget(method, label string) string {
	trimmedLabel := strings.TrimSpace(label)
	trimmedMethod := strings.ToUpper(strings.TrimSpace(method))
	if trimmedLabel == "" || trimmedMethod == "" {
		return trimmedLabel
	}
	for {
		if strings.EqualFold(trimmedLabel, trimmedMethod) {
			return ""
		}
		if len(trimmedLabel) <= len(trimmedMethod) {
			break
		}
		if !strings.EqualFold(trimmedLabel[:len(trimmedMethod)], trimmedMethod) {
			break
		}
		rest := trimmedLabel[len(trimmedMethod):]
		if rest == "" || (rest[0] != ' ' && rest[0] != '\t') {
			break
		}
		next := strings.TrimSpace(rest)
		if !looksLikeHTTPTarget(next, trimmedMethod) {
			break
		}
		trimmedLabel = next
	}
	return trimmedLabel
}

func httpMethodColorRole(method string) string {
	switch strings.ToUpper(strings.TrimSpace(method)) {
	case "GET", "HEAD":
		return "success"
	case "POST":
		return "warning"
	case "PUT", "PATCH":
		return "info"
	case "DELETE":
		return "danger"
	default:
		return "secondary"
	}
}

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
	id             string
	parentID       string
	isGroup        bool
	groupType      string
	label          string
	secondary      string
	icon           glyph
	running        bool
	starting       bool
	debugging      bool
	failed         bool
	finished       bool
	configID       string
	baseURL        string
	container      string
	composeProject string
	tomcatID       string
	exchangeID     string
	httpCode       int
	httpMethod     string
	httpCodeText   string
	totalCount     int
	runCount       int
	statusChildren []serviceTreeRow
}

type serviceTreeModel struct {
	items            []base.TreeItem
	byID             map[string]serviceTreeRow
	allGroupIDs      []string
	filterActive     bool
	hasStarting      bool
	hasAnyConfigured bool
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
	groupByStatus := svc.groupByStatus.Get()
	hideStopped := svc.hideStopped.Get()
	hiddenCfgs := svc.hiddenConfigs.Get()
	query := strings.ToLower(strings.TrimSpace(svc.filterQuery.Get()))
	model.filterActive = query != ""
	managedTypes := w.servicesConfigTypes(tree)
	explicit := svc.explicitGroups.Get()
	allConfigs := w.runConfigs(tree).Items

	matchesFilter := func(label, secondary string) bool {
		if query == "" {
			return true
		}
		return strings.Contains(strings.ToLower(label+" "+secondary), query)
	}

	buildChildrenItems := func(parentID string, children []serviceTreeRow) []base.TreeItem {
		if !groupByStatus || len(children) == 0 {
			childItems := make([]base.TreeItem, 0, len(children))
			for _, ch := range children {
				model.byID[ch.id] = ch
				childItems = append(childItems, base.TreeItem{ID: ch.id, Label: ch.label})
			}
			return childItems
		}
		type bucket struct {
			key   string
			label string
			rows  []serviceTreeRow
		}
		buckets := []bucket{
			{key: "running", label: tr.ServicesStatusRunning()},
			{key: "failed", label: tr.ServicesStatusFailed()},
			{key: "finished", label: tr.ServicesStatusFinished()},
			{key: "not-started", label: tr.ServicesStatusNotStarted()},
		}
		for _, ch := range children {
			switch {
			case ch.running:
				buckets[0].rows = append(buckets[0].rows, ch)
			case ch.failed:
				buckets[1].rows = append(buckets[1].rows, ch)
			case ch.finished:
				buckets[2].rows = append(buckets[2].rows, ch)
			default:
				buckets[3].rows = append(buckets[3].rows, ch)
			}
		}
		var out []base.TreeItem
		for _, b := range buckets {
			if len(b.rows) == 0 {
				continue
			}
			statusID := servicesStatusPrefix + parentID + ":" + b.key
			subItems := make([]base.TreeItem, 0, len(b.rows))
			owned := make([]serviceTreeRow, 0, len(b.rows))
			for _, ch := range b.rows {
				ch.parentID = statusID
				model.byID[ch.id] = ch
				owned = append(owned, ch)
				subItems = append(subItems, base.TreeItem{ID: ch.id, Label: ch.label})
			}
			model.byID[statusID] = serviceTreeRow{
				id:             statusID,
				parentID:       parentID,
				isGroup:        true,
				groupType:      "status",
				label:          b.label,
				icon:           icons.Folder,
				running:        b.key == "running",
				totalCount:     len(b.rows),
				statusChildren: owned,
			}
			model.allGroupIDs = append(model.allGroupIDs, statusID)
			out = append(out, base.TreeItem{ID: statusID, Label: b.label, Children: subItems})
		}
		return out
	}

	var flatStatusRows []serviceTreeRow
	addFlatOrItem := func(ch serviceTreeRow) {
		if !groupByType && groupByStatus {
			flatStatusRows = append(flatStatusRows, ch)
			return
		}
		model.byID[ch.id] = ch
		model.items = append(model.items, base.TreeItem{ID: ch.id, Label: ch.label})
	}

	addGroup := func(groupID, groupType, groupLabel string, groupIcon glyph, children []serviceTreeRow) {
		if !groupByType {
			for _, ch := range children {
				addFlatOrItem(ch)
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
		groupRow := serviceTreeRow{
			id:         groupID,
			isGroup:    true,
			groupType:  groupType,
			label:      groupLabel,
			icon:       groupIcon,
			running:    runCount > 0,
			totalCount: len(children),
			runCount:   runCount,
		}
		model.byID[groupID] = groupRow
		model.allGroupIDs = append(model.allGroupIDs, groupID)

		childItems := buildChildrenItems(groupID, children)
		model.items = append(model.items, base.TreeItem{
			ID:       groupID,
			Label:    groupLabel,
			Children: childItems,
		})
	}

	// 1. Spring Boot group (only when Spring Boot is managed in Services or explicitly shown,
	// and real discovered/configured/running services exist or group was explicitly added).
	springManaged := slices.Contains(managedTypes, "spring-boot")
	if springManaged || explicit[servicesGroupSpring] {
		springItems := w.springBootServicesList(tree)
		visibleSpring := 0
		for _, sb := range springItems {
			if !hiddenCfgs[sb.ConfigID] {
				visibleSpring++
			}
		}
		if visibleSpring > 0 || explicit[servicesGroupSpring] {
			model.hasAnyConfigured = true
			var children []serviceTreeRow
			for _, sb := range springItems {
				if hiddenCfgs[sb.ConfigID] {
					continue
				}
				runSess := svc.runSession(sb.ConfigID)
				dbgSess := svc.debugSession(sb.ConfigID)
				active := sb.Active || (runSess != nil && runSess.active.Get()) || (dbgSess != nil && dbgSess.active.Get())
				debugging := dbgSess != nil && dbgSess.active.Get()
				failed := runSess != nil && runSess.failed.Get()
				finished := !active && !failed && (runSess != nil || dbgSess != nil)
				if hideStopped && !active {
					continue
				}
				starting := false
				if active {
					svc.mu.Lock()
					ready := svc.springReady[sb.ConfigID]
					if !ready {
						ready = springBootLogIndicatesReady(svc.springLiveLogs[sb.ConfigID])
					}
					svc.mu.Unlock()
					starting = !ready
				}
				if starting {
					model.hasStarting = true
				}
				filterHint := sb.BaseURL
				if sb.Port > 0 {
					filterHint = fmt.Sprintf(":%d %s", sb.Port, sb.BaseURL)
				}
				if !matchesFilter(sb.Name, filterHint) {
					continue
				}
				children = append(children, serviceTreeRow{
					id:        servicesRunNodeID(sb.ConfigID),
					parentID:  servicesGroupSpring,
					groupType: "spring-boot",
					label:     sb.Name,
					icon:      icons.SpringBoot,
					running:   active,
					starting:  starting,
					debugging: debugging,
					failed:    failed,
					finished:  finished,
					configID:  sb.ConfigID,
					baseURL:   sb.BaseURL,
				})
			}
			if len(children) > 0 || explicit[servicesGroupSpring] {
				addGroup(servicesGroupSpring, "spring-boot", tr.ServicesSpringBoot(), icons.SpringBoot, children)
			}
		}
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
		model.hasAnyConfigured = true
		var children []serviceTreeRow
		seenCfg := map[string]bool{}
		for _, cfg := range allConfigs {
			if runConfigEffectiveTypeID(cfg) != typeID {
				continue
			}
			cfgID := firstNonEmpty(cfg.ID, cfg.Name)
			if cfgID == "" || seenCfg[cfgID] || hiddenCfgs[cfgID] {
				continue
			}
			seenCfg[cfgID] = true
			runSess := svc.runSession(cfgID)
			dbgSess := svc.debugSession(cfgID)
			active := (runSess != nil && runSess.active.Get()) || (dbgSess != nil && dbgSess.active.Get())
			debugging := dbgSess != nil && dbgSess.active.Get()
			failed := runSess != nil && runSess.failed.Get()
			finished := !active && !failed && (runSess != nil || dbgSess != nil)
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
				finished:  finished,
				configID:  cfgID,
			})
		}
		for _, id := range svc.attachedSessionIDsForType(typeID) {
			if seenCfg[id] || hiddenCfgs[id] {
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
			finished := !active && !failed && (runSess != nil || dbgSess != nil)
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
				finished:  finished,
				configID:  id,
			})
		}
		addGroup(servicesGroupIDForType(typeID), typeID, runConfigTypeLabel(tr, typeID), runConfigTypeIcon(typeID), children)
	}

	// 3. Docker group: Docker Run Configs + Containers (grouped by Compose project when present), Images, Volumes, Networks.
	// Only shown when Docker is managed and configs/resources/compose files exist, or explicitly added via Add Service (+).
	dockerManaged := w.hasAnyManagedDockerType(tree)
	containers := svc.dockerContainers.Get()
	images := svc.dockerImages.Get()
	volumes := svc.dockerVolumes.Get()
	networks := svc.dockerNetworks.Get()
	var dockerRunCfgs []goRunConfig
	for _, cfg := range allConfigs {
		t := runConfigEffectiveTypeID(cfg)
		if t == "docker-compose" || t == "docker-image" || t == "docker-dockerfile" {
			cid := firstNonEmpty(cfg.ID, cfg.Name)
			if cid != "" && !hiddenCfgs[cid] {
				dockerRunCfgs = append(dockerRunCfgs, cfg)
			}
		}
	}
	if (dockerManaged && (len(containers) > 0 || len(images) > 0 || len(volumes) > 0 || len(networks) > 0 || len(dockerRunCfgs) > 0 || svc.hasComposeFile.Get())) || explicit[servicesGroupDocker] {
		model.hasAnyConfigured = true
		var dockerChildrenItems []base.TreeItem
		var dockerRunRows []serviceTreeRow
		totalDockerRunning := 0
		totalDockerItems := 0

		// 3a. Docker Run Configurations (docker-compose / docker-image / docker-dockerfile)
		for _, cfg := range dockerRunCfgs {
			cfgID := firstNonEmpty(cfg.ID, cfg.Name)
			if cfgID == "" || hiddenCfgs[cfgID] {
				continue
			}
			runSess := svc.runSession(cfgID)
			dbgSess := svc.debugSession(cfgID)
			active := (runSess != nil && runSess.active.Get()) || (dbgSess != nil && dbgSess.active.Get())
			debugging := dbgSess != nil && dbgSess.active.Get()
			failed := runSess != nil && runSess.failed.Get()
			finished := !active && !failed && (runSess != nil || dbgSess != nil)
			if hideStopped && !active {
				continue
			}
			if !matchesFilter(cfg.Name, cfg.TypeID) {
				continue
			}
			row := serviceTreeRow{
				id:        servicesRunNodeID(cfgID),
				parentID:  servicesGroupDocker,
				groupType: runConfigEffectiveTypeID(cfg),
				label:     cfg.Name,
				icon:      icons.Docker,
				running:   active,
				debugging: debugging,
				failed:    failed,
				finished:  finished,
				configID:  cfgID,
			}
			totalDockerItems++
			if active {
				totalDockerRunning++
			}
			if !groupByType {
				addFlatOrItem(row)
			} else if groupByStatus {
				dockerRunRows = append(dockerRunRows, row)
			} else {
				model.byID[row.id] = row
				dockerChildrenItems = append(dockerChildrenItems, base.TreeItem{ID: row.id, Label: row.label})
			}
		}
		if groupByType && groupByStatus && len(dockerRunRows) > 0 {
			dockerChildrenItems = append(dockerChildrenItems, buildChildrenItems(servicesGroupDocker, dockerRunRows)...)
		}

		// 3b. Containers (sub-grouped by Compose project when ComposeProject != "")
		dockerContainerStatus := func(c workspace.DockerContainer) (running, failed, finished bool) {
			running = strings.EqualFold(c.State, "running")
			if running {
				return true, false, false
			}
			if strings.EqualFold(c.State, "exited") || strings.EqualFold(c.State, "dead") {
				statusLower := strings.ToLower(c.Status)
				if strings.EqualFold(c.State, "dead") || (strings.Contains(statusLower, "exited (") && !strings.Contains(statusLower, "exited (0)")) {
					return false, true, false
				}
				return false, false, true
			}
			return false, false, false
		}
		composeGroups := make(map[string][]workspace.DockerContainer)
		var standalone []workspace.DockerContainer
		contRunning := 0
		contCount := 0
		for _, c := range containers {
			running := strings.EqualFold(c.State, "running")
			if hideStopped && !running {
				continue
			}
			label := c.Name
			if c.ComposeService != "" {
				label = c.ComposeService
			}
			if !matchesFilter(label+" "+c.ComposeProject, c.Image+" "+c.Status) {
				continue
			}
			contCount++
			totalDockerItems++
			if running {
				contRunning++
				totalDockerRunning++
			}
			if c.ComposeProject != "" {
				composeGroups[c.ComposeProject] = append(composeGroups[c.ComposeProject], c)
			} else {
				standalone = append(standalone, c)
			}
		}
		var containerTreeItems []base.TreeItem
		var flatDockerContainerRows []serviceTreeRow
		composeNames := make([]string, 0, len(composeGroups))
		for p := range composeGroups {
			composeNames = append(composeNames, p)
		}
		sort.Strings(composeNames)
		for _, proj := range composeNames {
			stack := composeGroups[proj]
			stackID := servicesDockerComposePrefix + proj
			stackRunning := 0
			stackItems := make([]base.TreeItem, 0, len(stack))
			for _, c := range stack {
				running, failed, finished := dockerContainerStatus(c)
				if running {
					stackRunning++
				}
				cRow := serviceTreeRow{
					id:             servicesDockerPref + c.ID,
					parentID:       stackID,
					groupType:      "docker",
					label:          firstNonEmpty(c.ComposeService, c.Name),
					secondary:      c.Image,
					icon:           icons.Docker,
					running:        running,
					failed:         failed,
					finished:       finished,
					container:      c.ID,
					composeProject: proj,
				}
				if !groupByType {
					addFlatOrItem(cRow)
				} else if groupByStatus {
					flatDockerContainerRows = append(flatDockerContainerRows, cRow)
				} else {
					model.byID[cRow.id] = cRow
					stackItems = append(stackItems, base.TreeItem{ID: cRow.id, Label: cRow.label})
				}
			}
			if groupByType && !groupByStatus {
				model.byID[stackID] = serviceTreeRow{
					id:             stackID,
					parentID:       servicesDockerSectionConts,
					isGroup:        true,
					groupType:      "docker-compose",
					label:          proj,
					icon:           icons.Docker,
					running:        stackRunning > 0,
					composeProject: proj,
					totalCount:     len(stack),
					runCount:       stackRunning,
				}
				model.allGroupIDs = append(model.allGroupIDs, stackID)
				containerTreeItems = append(containerTreeItems, base.TreeItem{ID: stackID, Label: proj, Children: stackItems})
			}
		}
		for _, c := range standalone {
			running, failed, finished := dockerContainerStatus(c)
			cRow := serviceTreeRow{
				id:        servicesDockerPref + c.ID,
				parentID:  servicesDockerSectionConts,
				groupType: "docker",
				label:     c.Name,
				secondary: c.Image,
				icon:      icons.Docker,
				running:   running,
				failed:    failed,
				finished:  finished,
				container: c.ID,
			}
			if !groupByType {
				addFlatOrItem(cRow)
			} else if groupByStatus {
				flatDockerContainerRows = append(flatDockerContainerRows, cRow)
			} else {
				model.byID[cRow.id] = cRow
				containerTreeItems = append(containerTreeItems, base.TreeItem{ID: cRow.id, Label: cRow.label})
			}
		}
		if groupByType && groupByStatus && len(flatDockerContainerRows) > 0 {
			containerTreeItems = buildChildrenItems(servicesDockerSectionConts, flatDockerContainerRows)
		}
		if groupByType {
			model.byID[servicesDockerSectionConts] = serviceTreeRow{
				id:         servicesDockerSectionConts,
				parentID:   servicesGroupDocker,
				isGroup:    true,
				groupType:  "docker",
				label:      tr.ServicesDockerContainers(),
				icon:       icons.Docker,
				running:    contRunning > 0,
				totalCount: contCount,
				runCount:   contRunning,
			}
			model.allGroupIDs = append(model.allGroupIDs, servicesDockerSectionConts)
			dockerChildrenItems = append(dockerChildrenItems, base.TreeItem{
				ID:       servicesDockerSectionConts,
				Label:    tr.ServicesDockerContainers(),
				Children: containerTreeItems,
			})

			// 3c. Images
			imgItems := make([]base.TreeItem, 0, len(images))
			for _, img := range images {
				name := img.Repository
				if img.Tag != "" && img.Tag != "<none>" {
					name += ":" + img.Tag
				}
				if !matchesFilter(name, img.ID+" "+img.Size) {
					continue
				}
				id := servicesDockerImagePrefix + img.Repository + ":" + img.Tag + ":" + img.ID
				model.byID[id] = serviceTreeRow{
					id:        id,
					parentID:  servicesDockerSectionImages,
					groupType: "docker-image",
					label:     name,
					secondary: img.Size,
					icon:      icons.Docker,
				}
				imgItems = append(imgItems, base.TreeItem{ID: id, Label: name})
			}
			model.byID[servicesDockerSectionImages] = serviceTreeRow{
				id:        servicesDockerSectionImages,
				parentID:  servicesGroupDocker,
				isGroup:   true,
				groupType: "docker",
				label:     tr.ServicesDockerImages(),
				icon:      icons.Folder,
			}
			model.allGroupIDs = append(model.allGroupIDs, servicesDockerSectionImages)
			dockerChildrenItems = append(dockerChildrenItems, base.TreeItem{
				ID:       servicesDockerSectionImages,
				Label:    tr.ServicesDockerImages(),
				Children: imgItems,
			})

			// 3d. Volumes
			volItems := make([]base.TreeItem, 0, len(volumes))
			for _, vol := range volumes {
				if !matchesFilter(vol.Name, vol.Driver) {
					continue
				}
				id := servicesDockerVolumePrefix + vol.Name
				model.byID[id] = serviceTreeRow{
					id:        id,
					parentID:  servicesDockerSectionVols,
					groupType: "docker-volume",
					label:     vol.Name,
					secondary: vol.Driver,
					icon:      icons.Folder,
				}
				volItems = append(volItems, base.TreeItem{ID: id, Label: vol.Name})
			}
			model.byID[servicesDockerSectionVols] = serviceTreeRow{
				id:        servicesDockerSectionVols,
				parentID:  servicesGroupDocker,
				isGroup:   true,
				groupType: "docker",
				label:     tr.ServicesDockerVolumes(),
				icon:      icons.Folder,
			}
			model.allGroupIDs = append(model.allGroupIDs, servicesDockerSectionVols)
			dockerChildrenItems = append(dockerChildrenItems, base.TreeItem{
				ID:       servicesDockerSectionVols,
				Label:    tr.ServicesDockerVolumes(),
				Children: volItems,
			})

			// 3e. Networks
			netItems := make([]base.TreeItem, 0, len(networks))
			for _, n := range networks {
				if !matchesFilter(n.Name, n.Driver) {
					continue
				}
				id := servicesDockerNetworkPrefix + n.ID
				model.byID[id] = serviceTreeRow{
					id:        id,
					parentID:  servicesDockerSectionNets,
					groupType: "docker-network",
					label:     n.Name,
					secondary: n.Driver,
					icon:      icons.Layers,
				}
				netItems = append(netItems, base.TreeItem{ID: id, Label: n.Name})
			}
			model.byID[servicesDockerSectionNets] = serviceTreeRow{
				id:        servicesDockerSectionNets,
				parentID:  servicesGroupDocker,
				isGroup:   true,
				groupType: "docker",
				label:     tr.ServicesDockerNetworks(),
				icon:      icons.Layers,
			}
			model.allGroupIDs = append(model.allGroupIDs, servicesDockerSectionNets)
			dockerChildrenItems = append(dockerChildrenItems, base.TreeItem{
				ID:       servicesDockerSectionNets,
				Label:    tr.ServicesDockerNetworks(),
				Children: netItems,
			})

			model.byID[servicesGroupDocker] = serviceTreeRow{
				id:         servicesGroupDocker,
				isGroup:    true,
				groupType:  "docker",
				label:      tr.ServicesDocker(),
				icon:       icons.Docker,
				running:    totalDockerRunning > 0,
				totalCount: totalDockerItems,
				runCount:   totalDockerRunning,
			}
			model.allGroupIDs = append(model.allGroupIDs, servicesGroupDocker)
			model.items = append(model.items, base.TreeItem{
				ID:       servicesGroupDocker,
				Label:    tr.ServicesDocker(),
				Children: dockerChildrenItems,
			})
		}
	}

	// 4. Tomcat group (only when Tomcat is managed and persisted TypeID=="tomcat" configs exist, or explicitly added).
	tomcatManaged := slices.Contains(managedTypes, "tomcat")
	tomcats := w.projectTomcatConfigs(tree)
	if (tomcatManaged && len(tomcats) > 0) || explicit[servicesGroupTomcat] {
		model.hasAnyConfigured = true
		var children []serviceTreeRow
		for _, tc := range tomcats {
			if hiddenCfgs[tc.ID] {
				continue
			}
			rt := svc.tomcatRuntime(w.cx, tc.ID)
			active := rt != nil && rt.running.Get()
			if hideStopped && !active {
				continue
			}
			portLabel := ""
			if active && tc.Port > 0 {
				portLabel = fmt.Sprintf(":%d", tc.Port)
			}
			if !matchesFilter(tc.Name, fmt.Sprintf(":%d", tc.Port)) {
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
		if len(children) > 0 || explicit[servicesGroupTomcat] {
			addGroup(servicesGroupTomcat, "tomcat", tr.ServicesTomcat(), icons.Tomcat, children)
		}
	}

	// 5. HTTP Requests group (only when recorded exchanges exist, a request is running, or explicitly added/opened).
	if tree.http != nil {
		entries := tree.http.entries.Get()
		httpRunning := tree.http.running.Get() != nil
		if len(entries) > 0 || httpRunning || explicit[servicesGroupHTTP] {
			model.hasAnyConfigured = true
			var children []serviceTreeRow
			for _, entry := range entries {
				if hideStopped && !httpRunning {
					continue
				}
				code := strconv.Itoa(entry.Code)
				if entry.Code == 0 {
					code = tr.HttpHistoryErrorStatus()
				}
				method := strings.ToUpper(strings.TrimSpace(entry.Method))
				displayTarget := httpDisplayTarget(method, entry.Label)
				if !matchesFilter(displayTarget, method+" "+code) {
					continue
				}
				failed := entry.Code == 0 || entry.Code >= 400
				finished := entry.Code > 0 && entry.Code < 400
				children = append(children, serviceTreeRow{
					id:           servicesHTTPPrefix + entry.ID,
					parentID:     servicesGroupHTTP,
					groupType:    "http",
					label:        displayTarget,
					secondary:    entry.Time.Local().Format("15:04:05"),
					icon:         icons.HTTP,
					running:      false,
					failed:       failed,
					finished:     finished,
					exchangeID:   entry.ID,
					httpCode:     entry.Code,
					httpMethod:   method,
					httpCodeText: code,
				})
			}
			if len(children) > 0 || httpRunning || explicit[servicesGroupHTTP] {
				addGroup(servicesGroupHTTP, "http", tr.ServicesHTTPRequests(), icons.HTTP, children)
				if httpRunning {
					if grp, ok := model.byID[servicesGroupHTTP]; ok {
						grp.running = true
						model.byID[servicesGroupHTTP] = grp
					}
				}
			}
		}
	}

	// Unified status folders when Group by Type is off and Group by Status is on (no duplicate status folders).
	if !groupByType && groupByStatus && len(flatStatusRows) > 0 {
		model.items = append(model.items, buildChildrenItems("all", flatStatusRows)...)
	}

	return model
}

func (w *workbench) servicesTreePane(cx *core.Scope, tree *projectTree, treeModel *core.Memo[serviceTreeModel]) core.Node {
	tr := locales.For(cx)
	svc := tree.services
	filterRef := new(core.Ref)

	hasStartingMemo := core.NewMemo(cx, func() bool {
		return treeModel.Get().hasStarting
	})

	// Drive the 8-spoke starting spinner only while Services is visible, active, and at least one row is starting.
	cx.Effect(func() {
		if !tree.docks.visible(servicesPaneID) || w.project.Get() != tree || cx.Env().Lifecycle() != core.LifecycleActive {
			return
		}
		if !hasStartingMemo.Get() || ui.ReduceMotion(cx) {
			return
		}
		spinCtx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		go func() {
			ticker := time.NewTicker(90 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-spinCtx.Done():
					return
				case <-ticker.C:
					w.cx.Post(func() {
						if spinCtx.Err() == nil {
							svc.spinnerPhase.Update(func(p int) int { return (p + 1) % 8 })
						}
					})
				}
			}
		}()
	})

	// Reconcile stale selection whenever groups/configs are removed (e.g. removing a config type or deleting the last Tomcat).
	cx.Effect(func() {
		if !tree.docks.visible(servicesPaneID) || w.project.Get() != tree {
			return
		}
		m := treeModel.Get()
		if m.filterActive || svc.hideStopped.Get() {
			return
		}
		sel := svc.selectedNode.GetUntracked()
		if sel == "" {
			return
		}
		if _, exists := m.byID[sel]; exists {
			return
		}
		if strings.HasPrefix(sel, servicesTomcatPref) {
			if tomcats := w.projectTomcatConfigs(tree); len(tomcats) > 0 {
				svc.tomcatSelected.Set(tomcats[0].ID)
			} else {
				svc.tomcatSelected.Set("")
			}
		}
		svc.selectedNode.Set("")
		w.selectDefaultServiceIfEmpty(tree)
	})

	addBtn := popupButton(iconButton(cx, "services.add", func() string { return locales.ServicesAddService(cx) }, icons.Plus, 24, nil), func() []desktop.MenuItem {
		tr := locales.For(cx)
		menuIcon := func(icon glyph) desktop.MenuIcon { return desktop.MenuIcon{SVG: icon.SVG(cx.Dark(), 16)} }
		items := []desktop.MenuItem{
			{Label: tr.ServicesAddRunConfigType(), Icon: menuIcon(icons.Run), OnSelect: func() {
				svc.addTypeDialogOpen.Set(true)
			}},
			{Label: tr.ServicesAddRunConfig(), Icon: menuIcon(icons.Settings), OnSelect: func() {
				w.showRunConfig()
			}},
		}
		if svc.hasHiddenConfigs() {
			items = append(items, desktop.MenuItem{
				Label: tr.ServicesRestoreHiddenConfigs(),
				Icon:  menuIcon(icons.Refresh),
				OnSelect: func() {
					svc.restoreHiddenConfigs()
				},
			})
		}
		items = append(items,
			desktop.MenuItem{Separator: true},
			desktop.MenuItem{Label: tr.ServicesAddDockerConnection(), Icon: menuIcon(icons.Docker), OnSelect: func() {
				svc.showGroup(servicesGroupDocker)
				svc.selectNode(servicesGroupDocker)
				w.refreshDockerContainers(tree)
			}},
			desktop.MenuItem{Label: tr.ServicesAddTomcatServer(), Icon: menuIcon(icons.Tomcat), OnSelect: func() {
				w.addTomcatConfigAndSelect(tree)
			}},
			desktop.MenuItem{Label: tr.ServicesAddHTTPRequest(), Icon: menuIcon(icons.HTTPClient), OnSelect: func() {
				svc.showGroup(servicesGroupHTTP)
				svc.selectNode(servicesGroupHTTP)
				w.refreshHTTPHistory(tree)
				w.runAction(httpNewID)
			}},
		)
		return items
	})

	viewOptsBtn := popupButton(iconButton(cx, "services.view-options", func() string { return locales.ServicesViewOptions(cx) }, icons.Eye, 24, nil), func() []desktop.MenuItem {
		tr := locales.For(cx)
		return []desktop.MenuItem{
			{
				Label:     tr.ServicesGroupByType(),
				Checkable: true,
				Checked:   svc.groupByType.Get(),
				OnSelect:  func() { svc.groupByType.Set(!svc.groupByType.Get()) },
			},
			{
				Label:     tr.ServicesGroupByStatus(),
				Checkable: true,
				Checked:   svc.groupByStatus.Get(),
				OnSelect: func() {
					next := !svc.groupByStatus.Get()
					svc.groupByStatus.Set(next)
					if next {
						// Expand newly created status subgroups so rows stay immediately visible.
						m := w.buildServiceTreeModel(tree, locales.For(cx))
						svc.expandedGroups.Set(slices.Clone(m.allGroupIDs))
					}
				},
			},
			{Separator: true},
			{
				Label:     tr.ServicesShowTree(),
				Checkable: true,
				Checked:   svc.showTree.Get(),
				OnSelect:  func() { svc.showTree.Set(!svc.showTree.Get()) },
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
				Label: tr.ServicesConfigureToolWindow(),
				OnSelect: func() {
					svc.addTypeDialogOpen.Set(true)
				},
			},
		}
	})

	newTabBtn := popupButton(iconButton(cx, "services.new-tab", func() string { return locales.ServicesNewTab(cx) }, icons.ServiceNewTab, 24, nil), func() []desktop.MenuItem {
		tr := locales.For(cx)
		menuIcon := func(icon glyph) desktop.MenuIcon { return desktop.MenuIcon{SVG: icon.SVG(cx.Dark(), 16)} }
		m := treeModel.GetUntracked()
		sel := svc.selectedNode.GetUntracked()
		curRow, hasSel := m.byID[sel]
		return []desktop.MenuItem{
			{
				Label:    tr.ServicesNewTab(),
				Icon:     menuIcon(icons.ServiceNewTab),
				Disabled: !hasSel,
				OnSelect: func() {
					if hasSel {
						lbl := firstNonEmpty(curRow.label, curRow.httpMethod, sel)
						svc.openServiceTab(sel, lbl, curRow.icon)
					}
				},
			},
			{Label: tr.ServicesDashboard(), Icon: menuIcon(icons.ServiceDashboard), OnSelect: func() {
				svc.activeTabID.Set("")
				svc.showDashboard.Set(true)
				if cur, ok := m.byID[sel]; ok {
					if cur.isGroup {
						return
					}
					if cur.parentID != "" {
						w.selectServiceNode(tree, cur.parentID)
						return
					}
				}
				if len(m.allGroupIDs) > 0 {
					w.selectServiceNode(tree, m.allGroupIDs[0])
				}
			}},
			{Separator: true},
			{Label: tr.ServicesAddRunConfig(), Icon: menuIcon(icons.Settings), OnSelect: func() {
				w.showRunConfig()
			}},
			{Label: tr.ServicesAddRunConfigType(), Icon: menuIcon(icons.Run), OnSelect: func() {
				svc.addTypeDialogOpen.Set(true)
			}},
		}
	})

	expandAll := func() {
		m := treeModel.GetUntracked()
		svc.expandedGroups.Set(slices.Clone(m.allGroupIDs))
	}
	collapseAll := func() {
		svc.expandedGroups.Set(nil)
	}

	treeToolbarSep := core.View{
		Style:     core.Style{Width: core.Pt(1), Height: core.Pt(14), Margin: core.Symmetric(0, 4), FlexShrink: core.NoShrink},
		StyleFunc: func() core.Style { return core.Style{Background: role(cx, "border")().Faded(0.75)} },
	}

	noGroups := func() bool { return len(treeModel.Get().allGroupIDs) == 0 }
	expandBtn := iconButton(cx, "services.expand-all", tr.ServicesExpandAll, icons.ExpandAll, 24, expandAll)
	expandBtn.Disabled = noGroups
	expandBtn.StyleFunc = func() core.Style {
		st := hoverStyle(cx)
		if noGroups() {
			st.Opacity = core.Alpha(.42)
		}
		return st
	}
	collapseBtn := iconButton(cx, "services.collapse-all", tr.ServicesCollapseAll, icons.CollapseAll, 24, collapseAll)
	collapseBtn.Disabled = noGroups
	collapseBtn.StyleFunc = func() core.Style {
		st := hoverStyle(cx)
		if noGroups() {
			st.Opacity = core.Alpha(.42)
		}
		return st
	}

	toolbar := core.View{
		TestID: "services.tree.toolbar",
		Role:   core.RoleToolbar,
		Label:  tr.Services(),
		Style:  row.Merge(core.Style{Height: core.Pt(32), Gap: 2, Padding: core.Symmetric(0, 6), FlexShrink: core.NoShrink}),
		Children: []core.Node{
			addBtn,
			viewOptsBtn,
			newTabBtn,
			treeToolbarSep,
			expandBtn,
			collapseBtn,
			core.View{Style: fill},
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
			svc.treeFocused.Set(true)
			w.selectServiceNode(tree, id)
			if r, ok := treeModel.GetUntracked().byID[id]; ok {
				switch {
				case isDockerServiceNodeID(id):
					if !svc.dockerLoaded && tree.trusted.GetUntracked() {
						w.refreshDockerContainers(tree)
					}
					if r.container != "" {
						svc.dockerSelected.Set(r.container)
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
		OnAction: func(id string) {
			r, ok := treeModel.GetUntracked().byID[id]
			if !ok {
				return
			}
			if r.configID != "" && svc.doubleClickRun.GetUntracked() {
				if cfg, found := w.findRunConfigByID(tree, r.configID); found {
					w.startExecution(tree, cfg)
				}
			}
		},
		Empty: core.View{
			TestID: "services.tree.empty",
			Style:  fill.Merge(center).Merge(core.Style{Gap: 8, Padding: core.All(16)}),
			Children: []core.Node{
				core.Dynamic(func(cx *core.Scope) core.Node {
					m := treeModel.Get()
					if m.hasAnyConfigured && (m.filterActive || svc.hideStopped.Get()) {
						return core.View{
							Style: center.Merge(core.Style{Gap: 8}),
							Children: []core.Node{
								core.Text{
									ContentFunc: func() string { return locales.ServicesNoMatches(cx) },
									Style:       core.Style{FontSize: labelSize, TextAlign: core.TextAlignCenter, Color: core.ColorTextMuted},
								},
								base.Button{
									TestID:    "services.tree.empty.clear-filter",
									LabelFunc: func() string { return locales.ServicesClearFilter(cx) },
									OnPress: func(core.PressEvent) {
										svc.filterQuery.Set("")
										svc.hideStopped.Set(false)
									},
									Style:     row.Merge(core.Style{Padding: core.Symmetric(3, 8), CornerRadius: 4}),
									StyleFunc: func() core.Style { return hoverStyle(cx) },
									Children: []core.Node{
										core.Text{
											ContentFunc: func() string { return locales.ServicesClearFilter(cx) },
											Style:       core.Style{FontSize: labelSize, Color: core.ThemeColor("link")},
										},
									},
								},
							},
						}
					}
					shortcutText := ""
					if rawKey := w.primaryShortcut(w.actions.byID(servicesAddServiceID)); rawKey != "" {
						shortcutText = cx.KeyLabel(rawKey)
					}
					btnChildren := []core.Node{
						icons.View(icons.Plus, 13, role(cx, "secondary")),
						core.Text{
							ContentFunc: func() string { return locales.ServicesAddService(cx) },
							Style:       core.Style{FontSize: labelSize, Color: core.ThemeColor("link")},
						},
					}
					if shortcutText != "" {
						btnChildren = append(btnChildren, core.Text{
							Content: shortcutText,
							Style:   core.Style{FontSize: labelSize - 1, Color: core.ColorTextMuted},
						})
					}
					return core.View{
						Style: center.Merge(core.Style{Gap: 8}),
						Children: []core.Node{
							core.Text{
								ContentFunc: func() string { return locales.ServicesEmptyTree(cx) },
								Style:       core.Style{FontSize: labelSize, TextAlign: core.TextAlignCenter, Color: core.ColorTextMuted},
							},
							base.Button{
								TestID:    "services.tree.empty.add",
								LabelFunc: func() string { return locales.ServicesAddService(cx) },
								OnPress:   func(core.PressEvent) { svc.addTypeDialogOpen.Set(true) },
								Style:     row.Merge(core.Style{Gap: 5, Padding: core.Symmetric(3, 8), CornerRadius: 4}),
								StyleFunc: func() core.Style { return hoverStyle(cx) },
								Children:  btnChildren,
							},
						},
					}
				}),
			},
		},
		ListStyle: core.Style{Padding: core.Symmetric(4, 6)},
		ItemStyleFunc: func() core.Style {
			p := cx.Palette()
			selBg := role(cx, "editorInlayBackground")()
			if svc.treeFocused.Get() && w.pane.Get() == servicesPaneID {
				selBg = p.Selection
			}
			return core.Style{
				Height:       core.Pt(max(w.metrics().row, 26)),
				Padding:      core.Symmetric(0, 6),
				CornerRadius: 6,
				AriaSelected: &core.Style{Background: selBg},
				Hover:        &core.Style{Background: p.Colors["treeHover"]},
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

			// Composite service icon with starting spinner or status badge overlay (zero core.Dynamic inside Row).
			startingSpinner := core.Canvas{
				Style: core.Style{Width: core.Pt(14), Height: core.Pt(14), FlexShrink: core.NoShrink},
				StyleFunc: func() core.Style {
					cur, found := currentRow()
					if !found || cur.isGroup || !cur.starting {
						return core.Style{Display: core.DisplayNone}
					}
					return core.Style{}
				},
				Draw: func(d *core.Drawing, sz core.Size) {
					phase := svc.spinnerPhase.Get()
					dia := float32(min(sz.Width, sz.Height))
					if dia <= 0 {
						return
					}
					cxPt, cyPt := float32(sz.Width)/2, float32(sz.Height)/2
					r0, r1 := dia*0.23, dia*0.45
					baseColor := role(cx, "textMuted")()
					d.SetLineWidth(max(float32(1.4), dia*0.12)).SetLineCap(core.CapRound)
					for i := range 8 {
						age := (8 + phase - i) % 8
						angle := float64(i) * (math.Pi / 4)
						sin, cos := float32(math.Sin(angle)), float32(math.Cos(angle))
						opacity := 0.22 + 0.78*float32(8-age)/8
						d.BeginPath().
							MoveTo(cxPt+r0*sin, cyPt-r0*cos).
							LineTo(cxPt+r1*sin, cyPt-r1*cos).
							SetStrokeColor(ui.Alpha(baseColor, opacity)).
							Stroke()
					}
				},
			}

			staticIconGroup := core.View{
				Style: core.Style{Position: core.Relative, Width: core.Pt(16), Height: core.Pt(16), FlexShrink: core.NoShrink, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter},
				StyleFunc: func() core.Style {
					cur, found := currentRow()
					if found && !cur.isGroup && cur.starting {
						return core.Style{Display: core.DisplayNone}
					}
					return core.Style{}
				},
				Children: []core.Node{
					icons.ViewOf(func() glyph {
						if cur, found := currentRow(); found && cur.icon != "" {
							return cur.icon
						}
						return icons.ToolServices
					}, 15, nil),
					core.View{
						Style: core.Style{
							Position:     core.Absolute,
							Right:        core.Pt(0),
							Bottom:       core.Pt(0),
							Width:        core.Pt(6),
							Height:       core.Pt(6),
							CornerRadius: 3,
							BorderWidth:  1,
						},
						StyleFunc: func() core.Style {
							cur, found := currentRow()
							if info.Entry().Folder || !found || cur.isGroup || cur.exchangeID != "" || cur.debugging || (!cur.running && !cur.failed) {
								return core.Style{Display: core.DisplayNone}
							}
							bg := role(cx, "success")()
							if cur.failed {
								bg = cx.Palette().Danger
							}
							return core.Style{Background: bg, BorderColor: cx.Palette().Surface}
						},
					},
					core.View{
						Style: core.Style{
							Position:       core.Absolute,
							Right:          core.Pt(-1),
							Bottom:         core.Pt(-1),
							Width:          core.Pt(9),
							Height:         core.Pt(9),
							CornerRadius:   4,
							AlignItems:     core.AlignCenter,
							JustifyContent: core.JustifyCenter,
						},
						StyleFunc: func() core.Style {
							cur, found := currentRow()
							if info.Entry().Folder || !found || cur.isGroup || !cur.debugging {
								return core.Style{Display: core.DisplayNone}
							}
							return core.Style{Background: cx.Palette().Surface}
						},
						Children: []core.Node{
							icons.View(icons.Debug, 8, role(cx, "info")),
						},
					},
				},
			}

			iconWithBadge := core.View{
				Style:    core.Style{Position: core.Relative, Width: core.Pt(16), Height: core.Pt(16), FlexShrink: core.NoShrink, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter},
				Children: []core.Node{startingSpinner, staticIconGroup},
			}

			httpBadge := core.View{
				Style: core.Style{Padding: core.Symmetric(1, 5), CornerRadius: 4, BorderWidth: 1, FlexShrink: core.NoShrink},
				StyleFunc: func() core.Style {
					cur, found := currentRow()
					if !found || cur.exchangeID == "" {
						return core.Style{Display: core.DisplayNone}
					}
					c := role(cx, httpStatusRole(cur.httpCode))()
					return core.Style{
						Background:  ui.Mix(cx.Palette().Surface, c, 0.14),
						BorderColor: ui.Mix(cx.Palette().Surface, c, 0.34),
					}
				},
				Children: []core.Node{
					core.Text{
						ContentFunc: func() string {
							if cur, found := currentRow(); found && cur.exchangeID != "" {
								return cur.httpCodeText
							}
							return ""
						},
						Style: core.Style{FontFamily: codeFont, FontSize: labelSize - 1, FontWeight: ui.Semibold},
						StyleFunc: func() core.Style {
							if cur, found := currentRow(); found && cur.exchangeID != "" {
								return core.Style{Color: role(cx, httpStatusRole(cur.httpCode))()}
							}
							return core.Style{}
						},
					},
				},
			}

			httpMethodText := core.Text{
				ContentFunc: func() string {
					if cur, found := currentRow(); found && cur.exchangeID != "" {
						return cur.httpMethod
					}
					return ""
				},
				Style: core.Style{FontFamily: codeFont, FontSize: labelSize - 1, FontWeight: ui.Semibold, FlexShrink: core.NoShrink},
				StyleFunc: func() core.Style {
					cur, found := currentRow()
					if !found || cur.exchangeID == "" || cur.httpMethod == "" {
						return core.Style{Display: core.DisplayNone}
					}
					return core.Style{Color: role(cx, httpMethodColorRole(cur.httpMethod))()}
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
					return core.Style{Padding: core.Edges{Left: core.Points(2 + depth*16), Right: 4}}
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
					if cur.exchangeID != "" {
						w.selectHTTPExchange(tree, cur.exchangeID)
					}
					items := w.serviceNodeContextMenu(cx, tree, cur)
					if len(items) > 0 {
						showPopupMenu(cx, items, ev.PagePosition, svc.treeRef.Focus)
					}
				},
				Children: []core.Node{
					disclosure,
					iconWithBadge,
					httpBadge,
					httpMethodText,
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
							if found && !cur.isGroup && cur.running && cur.exchangeID == "" {
								st.FontWeight = ui.Bold
								st.Color = role(cx, "strong")()
							}
							if found && cur.failed && cur.exchangeID == "" {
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
							cur, found := currentRow()
							if !found || cur.secondary == "" {
								return core.Style{Display: core.DisplayNone}
							}
							return core.Style{Color: role(cx, "textMuted")()}
						},
					},
				},
			}
		},
	}

	treeHost := core.View{
		Style:      fill,
		OnFocusIn:  func() { svc.treeFocused.Set(true) },
		OnFocusOut: func() { svc.treeFocused.Set(false) },
		Children:   []core.Node{treeView},
	}

	return core.View{
		TestID:   "services.tree.pane",
		Style:    fill,
		Children: []core.Node{toolbar, filterBar, treeHost},
	}
}

func (w *workbench) serviceNodeContextMenu(cx *core.Scope, tree *projectTree, r serviceTreeRow) []desktop.MenuItem {
	tr := locales.For(cx)
	menuIcon := func(icon glyph) desktop.MenuIcon { return desktop.MenuIcon{SVG: icon.SVG(cx.Dark(), 16)} }

	if r.isGroup {
		var items []desktop.MenuItem
		switch r.groupType {
		case "status":
			children := r.statusChildren
			var startConfigs []goRunConfig
			var stopConfigIDs []string
			var startContainers, stopContainers []string
			var startTomcats, stopTomcats []string
			hasHTTP := false
			for _, ch := range children {
				switch {
				case ch.configID != "":
					if ch.running {
						stopConfigIDs = append(stopConfigIDs, ch.configID)
					} else if cfg, ok := w.findRunConfigByID(tree, ch.configID); ok {
						startConfigs = append(startConfigs, cfg)
					}
				case ch.container != "":
					if ch.running {
						stopContainers = append(stopContainers, ch.container)
					} else {
						startContainers = append(startContainers, ch.container)
					}
				case ch.tomcatID != "":
					if ch.running {
						stopTomcats = append(stopTomcats, ch.tomcatID)
					} else {
						startTomcats = append(startTomcats, ch.tomcatID)
					}
				case ch.exchangeID != "":
					hasHTTP = true
				}
			}
			if len(startConfigs) > 0 || len(startContainers) > 0 || len(startTomcats) > 0 {
				items = append(items, desktop.MenuItem{Label: tr.ServicesStartAll(), Icon: menuIcon(icons.Run), OnSelect: func() {
					for _, cfg := range startConfigs {
						launchCfg := cloneRunConfig(cfg)
						launchCfg.keepDashboardSelection = true
						w.startExecution(tree, launchCfg)
					}
					if len(startContainers) > 0 {
						w.performDockerBatchAction(tree, "start", startContainers)
					}
					for _, tid := range startTomcats {
						tree.services.tomcatSelected.Set(tid)
						w.startTomcatServer(tree, false)
					}
				}})
			}
			if len(stopConfigIDs) > 0 || len(stopContainers) > 0 || len(stopTomcats) > 0 {
				items = append(items, desktop.MenuItem{Label: tr.ServicesStopAll(), Icon: menuIcon(icons.Stop), OnSelect: func() {
					for _, cid := range stopConfigIDs {
						w.stopServiceConfig(tree, cid)
					}
					if len(stopContainers) > 0 {
						w.performDockerBatchAction(tree, "stop", stopContainers)
					}
					for _, tid := range stopTomcats {
						tree.services.tomcatSelected.Set(tid)
						w.stopTomcatServer(tree)
					}
				}})
			}
			if hasHTTP {
				items = append(items, desktop.MenuItem{Label: tr.ReloadHTTPHistory(), Icon: menuIcon(icons.Refresh), OnSelect: func() {
					w.refreshHTTPHistory(tree)
				}})
			}
		case "docker":
			items = append(items, desktop.MenuItem{Label: tr.Refresh(), Icon: menuIcon(icons.Refresh), OnSelect: func() { w.refreshDockerContainers(tree) }})
		case "docker-compose":
			proj := r.composeProject
			var ids []string
			for _, c := range tree.services.dockerContainers.GetUntracked() {
				if c.ComposeProject == proj {
					ids = append(ids, c.ID)
				}
			}
			items = append(items,
				desktop.MenuItem{Label: tr.ServicesStartAll(), Icon: menuIcon(icons.Run), Disabled: len(ids) == 0, OnSelect: func() { w.performDockerBatchAction(tree, "start", ids) }},
				desktop.MenuItem{Label: tr.ServicesStopAll(), Icon: menuIcon(icons.Stop), Disabled: len(ids) == 0, OnSelect: func() { w.performDockerBatchAction(tree, "stop", ids) }},
				desktop.MenuItem{Label: tr.ServicesDockerRestartAll(), Icon: menuIcon(icons.Rerun), Disabled: len(ids) == 0, OnSelect: func() { w.performDockerBatchAction(tree, "restart", ids) }},
			)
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
				desktop.MenuItem{Label: tr.ServicesNewTab(), Icon: menuIcon(icons.ServiceNewTab), OnSelect: func() {
					tree.services.openServiceTab(r.id, r.label, r.icon)
				}},
				desktop.MenuItem{Label: tr.ServicesRemoveFromServices(), Icon: menuIcon(icons.Delete), OnSelect: func() {
					w.removeServiceConfigType(tree, groupType)
				}},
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
			serviceName := r.label
			items = append(items,
				desktop.MenuItem{Label: tr.ServicesOpenInBrowser(), Icon: menuIcon(icons.ExternalLink), OnSelect: func() { w.cx.OpenURL(url, nil) }},
				desktop.MenuItem{Label: tr.EndpointsOpenInHTTPClient(), Icon: menuIcon(icons.HTTPClient), OnSelect: func() {
					w.openEndpointInHTTPClient(tree, workspace.Endpoint{
						Method:    "GET",
						Path:      "/",
						BaseURL:   url,
						Framework: "Spring",
						Handler:   serviceName,
					})
				}},
				desktop.MenuItem{Label: tr.ServicesCopyBaseURL(), Icon: menuIcon(icons.Copy), OnSelect: func() { w.cx.SetClipboard(url) }},
			)
		}
		if r.groupType != "" {
			gt := r.groupType
			items = append(items,
				desktop.MenuItem{Separator: true},
				desktop.MenuItem{Label: tr.ServicesHideConfig(), Icon: menuIcon(icons.Eye), OnSelect: func() {
					tree.services.hideConfig(cfgID)
				}},
			)
			if runSess != nil || dbgSess != nil {
				items = append(items, desktop.MenuItem{
					Label: tr.ServicesClearConsole(),
					Icon:  menuIcon(icons.Delete),
					OnSelect: func() {
						if runSess != nil {
							runSess.output.Set(nil)
						}
						if dbgSess != nil {
							dbgSess.output.Set(nil)
						}
					},
				})
			}
			items = append(items,
				desktop.MenuItem{Label: tr.ServicesNewTab(), Icon: menuIcon(icons.ServiceNewTab), OnSelect: func() {
					tree.services.openServiceTab(r.id, r.label, r.icon)
				}},
				desktop.MenuItem{Label: tr.ServicesRemoveFromServices(), Icon: menuIcon(icons.Delete), OnSelect: func() {
					w.removeServiceConfigType(tree, gt)
				}},
			)
		}
		return items

	case r.exchangeID != "":
		exID := r.exchangeID
		return []desktop.MenuItem{
			{Label: tr.ServicesHTTPRerun(), Icon: menuIcon(icons.ServiceRerun), OnSelect: func() {
				w.withHTTPExchange(tree, exID, func(ex *httpExchange) {
					w.rerunHTTPExchange(tree, ex)
				})
			}},
			{Label: tr.ServicesHTTPOpenSource(), Icon: menuIcon(icons.FileCode), OnSelect: func() {
				w.openHTTPExchangeSource(tree, exID)
			}},
			{Label: tr.ServicesHTTPCopyCurl(), Icon: menuIcon(icons.Copy), OnSelect: func() {
				if err := w.checkServiceTrust(tree, tree.trusted.GetUntracked()); err != nil {
					if tree.http != nil {
						tree.http.historyError.Set(err.Error())
					}
					return
				}
				w.withHTTPExchange(tree, exID, func(ex *httpExchange) {
					if ex != nil {
						w.cx.SetClipboard(ex.Request.Curl())
					}
				})
			}},
			{Separator: true},
			{Label: tr.ServicesNewTab(), Icon: menuIcon(icons.ServiceNewTab), OnSelect: func() {
				lbl := firstNonEmpty(r.label, r.httpMethod, r.id)
				tree.services.openServiceTab(r.id, lbl, r.icon)
			}},
			{Label: tr.ServicesHTTPClearHistory(), Icon: menuIcon(icons.Delete), OnSelect: func() {
				w.clearHTTPHistory(tree)
				if tree.services != nil {
					tree.services.selectNode(servicesGroupHTTP)
				}
			}},
		}

	case r.container != "":
		cid := r.container
		return []desktop.MenuItem{
			{Label: tr.ServicesStart(), Icon: menuIcon(icons.Run), OnSelect: func() { w.performDockerContainerAction(tree, "start", cid) }},
			{Label: tr.ServicesStop(), Icon: menuIcon(icons.Stop), OnSelect: func() { w.performDockerContainerAction(tree, "stop", cid) }},
			{Label: tr.ServicesRestart(), Icon: menuIcon(icons.Rerun), OnSelect: func() { w.performDockerContainerAction(tree, "restart", cid) }},
			{Separator: true},
			{Label: tr.ServicesStreamLogs(), Icon: menuIcon(icons.Refresh), OnSelect: func() {
				if err := w.checkServiceTrust(tree, tree.trusted.GetUntracked()); err != nil {
					tree.services.dockerError.Set(err.Error())
					return
				}
				tree.services.dockerSelected.Set(cid)
				tree.services.dockerContainerState(w.cx, cid).activeTab.Set(dockerDetailTabLog)
				w.selectServiceNode(tree, servicesDockerPref+cid)
				tree.services.dockerLogRestart.Update(func(n uint64) uint64 { return n + 1 })
			}},
		}

	case r.tomcatID != "":
		tid := r.tomcatID
		rt := tree.services.tomcatRuntime(w.cx, tid)
		running := rt != nil && rt.running.Get()
		return []desktop.MenuItem{
			{Label: tr.ServicesStart(), Icon: menuIcon(icons.Run), Disabled: running, OnSelect: func() {
				tree.services.tomcatSelected.Set(tid)
				w.startTomcatServer(tree, false)
			}},
			{Label: tr.ServicesStop(), Icon: menuIcon(icons.Stop), Disabled: !running, OnSelect: func() {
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
							gid := servicesGroupIDForType(entry.id)
							if added {
								svc.showGroup(gid)
								w.selectServiceNode(tree, gid)
							} else {
								w.hideGroupIfUnmanaged(tree, gid)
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
								Content: entry.id,
								Style:   core.Style{FontFamily: codeFont, FontSize: labelSize, Color: core.ColorTextMuted},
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
					core.Text{ContentFunc: tr.ServicesConfigureTypesHint, Style: core.Style{FontSize: labelSize, Color: core.ColorTextMuted}},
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
					base.Checkbox{
						TestID:    "services.add-type.show-new-configs",
						LabelFunc: tr.ServicesShowNewConfigs,
						Checked:   svc.showNewConfigs.Get,
						OnChange:  func(bool) { w.setServicesShowNewConfigs(tree, !svc.showNewConfigs.Get(), true) },
						Style:     row.Merge(core.Style{Gap: 8, Padding: core.Symmetric(2, 4), CornerRadius: 4}),
						StyleFunc: func() core.Style { return hoverStyle(dialogScope) },
						Children: []core.Node{
							core.View{
								Style: center.Merge(core.Style{Width: core.Pt(14), Height: core.Pt(14), CornerRadius: 3, BorderWidth: 1, FlexShrink: core.NoShrink}),
								StyleFunc: func() core.Style {
									if svc.showNewConfigs.Get() {
										return core.Style{Background: dialogScope.Palette().Accent, BorderColor: dialogScope.Palette().Accent}
									}
									return core.Style{BorderColor: role(dialogScope, "fieldBorder")()}
								},
								Children: []core.Node{
									core.Show{When: svc.showNewConfigs.Get, Then: func(cx *core.Scope) core.Node {
										return icons.View(icons.Check, 11, func() core.Color { return cx.Palette().AccentText })
									}},
								},
							},
							core.Text{ContentFunc: tr.ServicesShowNewConfigs, Style: core.Style{FontSize: labelSize}},
						},
					},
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
