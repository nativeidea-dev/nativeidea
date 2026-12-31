package workbench

import (
	"context"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func TestServicesShowNewConfigsAndAlwaysSelectActivePersistence(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "src/main/resources/application.properties", "server.port=8095\n")

	var w *workbench
	app := startWorkbenchProjectWithHandle(t, root, func(wb *workbench) { w = wb })

	svc1 := goRunConfig{ID: "spring-boot:svc1", Name: "SvcOneApp", TypeID: "spring-boot"}
	svc2 := goRunConfig{ID: "spring-boot:svc2", Name: "SvcTwoApp", TypeID: "spring-boot"}

	app.Post(func() {
		tree := w.project.Get()
		w.upsertProjectRunConfig(tree, svc1)
		w.runAction(servicesToolID)
		w.selectServiceNode(tree, servicesGroupSpring)
	})
	app.WaitFor("id:services.spring.panel", uiWait)
	app.WaitFor("id:services.tree.row.run:spring-boot:svc1", uiWait)

	// 1. Uncheck "Show new configurations" -> persisted in runPreferences, and adding svc2 keeps svc2 hidden.
	app.Press("id:services.dashboard.show-new-configs")
	var persistedHideNew bool
	app.Post(func() {
		tree := w.project.Get()
		persistedHideNew = w.effectiveRunPreferences(tree.root.Path).ServicesHideNewConfigs
		w.upsertProjectRunConfig(tree, svc2)
	})
	app.Settle()
	if !persistedHideNew {
		t.Fatal("expected ServicesHideNewConfigs=true to persist in runPreferences")
	}
	if app.Exists("id:services.tree.row.run:spring-boot:svc2") {
		t.Fatal("newly added spring-boot:svc2 must remain hidden when Show new configurations is unchecked")
	}
	if app.Exists("id:services.spring.row.spring-boot:svc2") {
		t.Fatal("newly added spring-boot:svc2 must remain hidden in group dashboard when Show new configurations is unchecked")
	}

	// "Applies to all types" opens Configure Services dialog which also exposes the checkbox.
	app.Press("id:services.dashboard.apply-all-types")
	app.WaitFor("id:services.add-type.dialog", uiWait)
	app.WaitFor("id:services.add-type.show-new-configs", uiWait)
	app.Press("id:services.add-type.show-new-configs")
	app.Press("id:services.add-type.done")
	app.WaitForGone("id:services.add-type.dialog", uiWait)

	var globalHideNew bool
	app.Post(func() {
		globalHideNew = w.runPreferences.Get().Global.ServicesHideNewConfigs
		w.project.Get().services.restoreHiddenConfigs()
	})
	app.Settle()
	if globalHideNew {
		t.Fatal("toggling services.add-type.show-new-configs back on should clear global ServicesHideNewConfigs")
	}
	app.WaitFor("id:services.tree.row.run:spring-boot:svc2", uiWait)

	// 2. Enable "Always Select Active Service" -> persisted, and launching svc2 with keepDashboardSelection still selects svc2.
	release := make(chan struct{})
	var closeOnce sync.Once
	stop := func() { closeOnce.Do(func() { close(release) }) }
	defer stop()

	var persistedAlways bool
	app.Post(func() {
		tree := w.project.Get()
		w.setServicesAlwaysSelectActive(tree, true)
		persistedAlways = w.effectiveRunPreferences(tree.root.Path).ServicesAlwaysSelectActive
		w.selectServiceNode(tree, servicesGroupSpring)
		launchCfg := cloneRunConfig(svc2)
		launchCfg.keepDashboardSelection = true
		w.launchExecutionNow(tree, launchCfg, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
			emit(workspace.GoEvent{Action: "output", Stream: workspace.GoStdout, Output: "Tomcat started on port 8095 (http)\n"})
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-release:
				return nil, nil
			}
		}, nil)
	})
	app.WaitFor("id:services.detail.panel", uiWait)
	var selectedAfterLaunch string
	app.Post(func() { selectedAfterLaunch = w.project.Get().services.selectedNode.GetUntracked() })
	app.Settle()
	if !persistedAlways {
		t.Fatal("expected ServicesAlwaysSelectActive=true to persist in runPreferences")
	}
	if selectedAfterLaunch != servicesRunNodeID(svc2.ID) {
		t.Fatalf("Always Select Active Service selected %q, want %q", selectedAfterLaunch, servicesRunNodeID(svc2.ID))
	}
	stop()
}

func TestServicesHideConfigurationAllFilterPaths(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "src/main/resources/application.properties", "server.port=8095\n")
	writeSearchFixture(t, root, "main.go", "package main\nfunc main() {}\n")

	var w *workbench
	app := startWorkbenchProjectWithHandle(t, root, func(wb *workbench) { w = wb })

	sb1 := goRunConfig{ID: "spring-boot:svc1", Name: "SvcOne", TypeID: "spring-boot"}
	sb2 := goRunConfig{ID: "spring-boot:svc2", Name: "SvcTwo", TypeID: "spring-boot"}
	goCfg := goRunConfig{ID: "go:worker", Name: "GoWorker", TypeID: "go", Task: workspace.GoTask{Kind: workspace.GoRun}}
	dockerCfg := goRunConfig{ID: "docker:compose", Name: "LocalCompose", TypeID: "docker-compose"}

	release := make(chan struct{})
	var closeOnce sync.Once
	stop := func() { closeOnce.Do(func() { close(release) }) }
	defer stop()

	app.Post(func() {
		tree := w.project.Get()
		w.toggleServicesConfigType(tree, "go")
		w.upsertProjectRunConfig(tree, sb1)
		w.upsertProjectRunConfig(tree, sb2)
		w.upsertProjectRunConfig(tree, dockerCfg)
		// Attach a live Go session WITHOUT saving goCfg in runConfigs (tests attachedSessionIDsForType path).
		w.launchExecutionNow(tree, goCfg, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
			emit(workspace.GoEvent{Action: "output", Stream: workspace.GoStdout, Output: "go worker running\n"})
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-release:
				return nil, nil
			}
		}, nil)
		tree.docks.show(servicesPaneID)
		tree.services.expandGroup(servicesGroupSpring)
		tree.services.expandGroup("group:go")
		tree.services.expandGroup(servicesGroupDocker)
		w.selectServiceNode(tree, servicesRunNodeID(sb1.ID))
	})
	app.WaitFor("id:services.tree.row.run:spring-boot:svc1", uiWait)
	app.WaitFor("id:services.tree.row.run:spring-boot:svc2", uiWait)
	app.WaitFor("id:services.tree.row.run:go:worker", uiWait)
	app.WaitFor("id:services.tree.row.run:docker:compose", uiWait)

	// (a) Hiding the currently selected node (svc1) must NOT re-select hidden svc1.
	app.Post(func() {
		tree := w.project.Get()
		tree.services.hideConfig(sb1.ID)
		w.selectDefaultServiceIfEmpty(tree)
	})
	app.WaitForGone("id:services.tree.row.run:spring-boot:svc1", uiWait)
	var selAfterHide string
	app.Post(func() { selAfterHide = w.project.Get().services.selectedNode.GetUntracked() })
	app.Settle()
	if selAfterHide == servicesRunNodeID(sb1.ID) {
		t.Fatalf("selectDefaultServiceIfEmpty re-selected hidden node %q", selAfterHide)
	}
	if selAfterHide != servicesRunNodeID(sb2.ID) {
		t.Fatalf("expected fallback selection %q, got %q", servicesRunNodeID(sb2.ID), selAfterHide)
	}

	// (b) Hiding an attached session config (go:worker) removes it from tree AND Go dashboard.
	app.Post(func() { w.project.Get().services.hideConfig(goCfg.ID) })
	app.WaitForGone("id:services.tree.row.run:go:worker", uiWait)
	app.Post(func() { w.selectServiceNode(w.project.Get(), "group:go") })
	app.WaitFor("id:services.dashboard.panel", uiWait)
	if app.Exists("id:services.dashboard.row.go:worker") {
		t.Fatal("Go group dashboard must filter out hidden attached session go:worker")
	}

	// (c) Hiding a Docker run configuration hides it from the Docker tree.
	app.Post(func() { w.project.Get().services.hideConfig(dockerCfg.ID) })
	app.WaitForGone("id:services.tree.row.run:docker:compose", uiWait)

	// (d) Spring Boot group dashboard filters out hidden svc1 while showing visible svc2.
	app.Post(func() { w.selectServiceNode(w.project.Get(), servicesGroupSpring) })
	app.WaitFor("id:services.spring.panel", uiWait)
	app.WaitFor("id:services.spring.row.spring-boot:svc2", uiWait)
	if app.Exists("id:services.spring.row.spring-boot:svc1") {
		t.Fatal("Spring Boot group dashboard must filter out hidden spring-boot:svc1")
	}
	stop()
}

func TestServicesDashboardUncheckAllDisablesRunAndNeverStartsUnchecked(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "src/main/resources/application.properties", "server.port=8095\n")

	var w *workbench
	app := startWorkbenchProjectWithHandle(t, root, func(wb *workbench) { w = wb })

	sb1 := goRunConfig{ID: "spring-boot:u1", Name: "AlphaService", TypeID: "spring-boot"}
	sb2 := goRunConfig{ID: "spring-boot:u2", Name: "BetaService", TypeID: "spring-boot"}

	app.Post(func() {
		tree := w.project.Get()
		w.upsertProjectRunConfig(tree, sb1)
		w.upsertProjectRunConfig(tree, sb2)
		w.runAction(servicesToolID)
		w.selectServiceNode(tree, servicesGroupSpring)
	})
	app.WaitFor("id:services.spring.panel", uiWait)
	app.WaitFor("id:services.spring.check.spring-boot:u1", uiWait)
	app.WaitFor("id:services.spring.check.spring-boot:u2", uiWait)

	// Uncheck both rows -> Run & Debug toolbar buttons MUST be disabled.
	app.Press("id:services.spring.check.spring-boot:u1")
	app.Press("id:services.spring.check.spring-boot:u2")
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:services.dashboard.start-all").Props.Disabled &&
			app.Find("id:services.dashboard.debug-all").Props.Disabled
	})

	// Directly invoking startCheckedServicesInGroup with 0 checked items must start 0 sessions.
	var sessionCount int
	app.Post(func() {
		tree := w.project.Get()
		w.startCheckedServicesInGroup(tree, "spring-boot")
		sessionCount = len(tree.services.allRunSessions())
	})
	app.Settle()
	if sessionCount != 0 {
		t.Fatalf("startCheckedServicesInGroup with 0 checked items started %d sessions, want 0", sessionCount)
	}

	// Re-check ONLY u2 -> Run button re-enables!
	app.Press("id:services.spring.check.spring-boot:u2")
	app.WaitUntil(uiWait, func() bool {
		return !app.Find("id:services.dashboard.start-all").Props.Disabled
	})
}

func TestServicesGroupByStatusExitedProcessDockerAndContextMenu(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "src/main/resources/application.properties", "server.port=8095\n")

	var w *workbench
	app := startWorkbenchProjectWithHandle(t, root, func(wb *workbench) { w = wb })

	sbNotStarted := goRunConfig{ID: "spring-boot:idle", Name: "IdleApp", TypeID: "spring-boot"}
	sbExited := goRunConfig{ID: "spring-boot:done", Name: "ExitedApp", TypeID: "spring-boot"}
	sbRunning := goRunConfig{ID: "spring-boot:live", Name: "LiveApp", TypeID: "spring-boot"}
	var liveStopped atomic.Bool

	app.Post(func() {
		tree := w.project.Get()
		w.upsertProjectRunConfig(tree, sbNotStarted)
		w.upsertProjectRunConfig(tree, sbExited)
		w.upsertProjectRunConfig(tree, sbRunning)
		// Attach a normally exited (Finished) session for sbExited.
		w.launchExecutionNow(tree, sbExited, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
			emit(workspace.GoEvent{Action: "output", Stream: workspace.GoStdout, Output: "done\n"})
			return nil, nil
		}, nil)
		// Attach an active (Running) session for sbRunning to test status-group Stop All execution.
		w.launchExecutionNow(tree, sbRunning, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
			emit(workspace.GoEvent{Action: "output", Stream: workspace.GoStdout, Output: "running\n"})
			<-ctx.Done()
			liveStopped.Store(true)
			return nil, ctx.Err()
		}, nil)

		tree.services.showGroup(servicesGroupDocker)
		tree.services.dockerContainers.Set([]workspace.DockerContainer{
			{ID: "c-run", Name: "api-container", Image: "app:1", State: "running", Status: "Up 2m"},
			{ID: "c-exit", Name: "job-container", Image: "job:1", State: "exited", Status: "Exited (0) 1m ago"},
		})
		tree.services.groupByStatus.Set(true)
		tree.docks.show(servicesPaneID)
	})

	// Wait for sbExited session to exit cleanly so it classifies as Finished.
	app.WaitUntil(uiWait, func() bool {
		var finished bool
		app.Post(func() {
			rs := w.project.Get().services.runSession(sbExited.ID)
			finished = rs != nil && !rs.active.GetUntracked() && !rs.failed.GetUntracked()
		})
		app.Settle()
		return finished
	})

	app.Post(func() {
		tree := w.project.Get()
		// Expand Spring Boot first so all its status subgroups are mounted in the virtualized viewport.
		tree.services.expandedGroups.Set([]string{servicesGroupSpring})
	})

	// 1. Running, Finished (exited process), and Not Started subgroups under Spring Boot.
	app.WaitFor("id:services.tree.row.status:group:spring-boot:running", uiWait)
	app.WaitFor("id:services.tree.row.status:group:spring-boot:finished", uiWait)
	app.WaitFor("id:services.tree.row.status:group:spring-boot:not-started", uiWait)

	// Verify Docker status subgroups exist in the model too (running + finished).
	var hasDockerStatusGroups bool
	app.Post(func() {
		m := w.buildServiceTreeModel(w.project.Get(), locales.For(w.cx))
		_, hasRun := m.byID["status:docker-section:containers:running"]
		_, hasFin := m.byID["status:docker-section:containers:finished"]
		hasDockerStatusGroups = hasRun && hasFin
	})
	app.Settle()
	if !hasDockerStatusGroups {
		t.Fatal("expected Docker container status subgroups running & finished")
	}

	var statusMenuLabels []string
	var stopAllAction func()
	app.Post(func() {
		tree := w.project.Get()
		m := w.buildServiceTreeModel(tree, locales.For(w.cx))
		notStartedGroup := m.byID["status:group:spring-boot:not-started"]
		for _, item := range w.serviceNodeContextMenu(w.cx, tree, notStartedGroup) {
			if item.Label != "" {
				statusMenuLabels = append(statusMenuLabels, item.Label)
			}
		}
		runningGroup := m.byID["status:group:spring-boot:running"]
		for _, item := range w.serviceNodeContextMenu(w.cx, tree, runningGroup) {
			if item.Label == "Stop All" {
				stopAllAction = item.OnSelect
			}
		}
	})
	app.Settle()
	if !slices.Contains(statusMenuLabels, "Start All") {
		t.Fatalf("Not Started status sub-group menu = %v, want Start All", statusMenuLabels)
	}
	if slices.Contains(statusMenuLabels, "Remove from Services") {
		t.Fatalf("status sub-group menu must not offer bogus Remove from Services: %v", statusMenuLabels)
	}
	if stopAllAction == nil {
		t.Fatal("Running status sub-group menu missing executable Stop All")
	}

	// Execute Stop All on the Running status subgroup and verify LiveApp is actually stopped.
	app.Post(func() { stopAllAction() })
	app.WaitUntil(uiWait, func() bool {
		return liveStopped.Load()
	})
	app.WaitUntil(uiWait, func() bool {
		var done bool
		app.Post(func() {
			rs := w.project.Get().services.runSession(sbRunning.ID)
			done = rs != nil && !rs.active.GetUntracked()
		})
		app.Settle()
		return done
	})

	// 2. Group by Type = false + Group by Status = true produces unified status folders (no duplicates) including Docker.
	var unifiedIDs []string
	var dockerRunParent string
	app.Post(func() {
		tree := w.project.Get()
		tree.services.groupByType.Set(false)
		m := w.buildServiceTreeModel(tree, locales.For(w.cx))
		tree.services.expandedGroups.Set(slices.Clone(m.allGroupIDs))
		for _, item := range m.items {
			unifiedIDs = append(unifiedIDs, item.ID)
		}
		dockerRunParent = m.byID[servicesDockerPref+"c-run"].parentID
	})
	app.Settle()
	if !slices.Contains(unifiedIDs, "status:all:running") || !slices.Contains(unifiedIDs, "status:all:finished") || !slices.Contains(unifiedIDs, "status:all:not-started") {
		t.Fatalf("unified status top-level IDs = %v, want status:all:{running,finished,not-started}", unifiedIDs)
	}
	seenLabels := map[string]bool{}
	app.Post(func() {
		m := w.buildServiceTreeModel(w.project.Get(), locales.For(w.cx))
		for _, item := range m.items {
			if seenLabels[item.Label] {
				t.Errorf("duplicate top-level status folder label %q in %v", item.Label, unifiedIDs)
			}
			seenLabels[item.Label] = true
		}
	})
	app.Settle()
	if dockerRunParent != "status:all:running" {
		t.Fatalf("Docker running container parent when groupByType=false = %q, want status:all:running", dockerRunParent)
	}
}

func TestServicesNarrowDashboardEllipsizesLongNameAndKeepsURLAndActionsVisible(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "src/main/resources/application.properties", "server.port=8080\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(800, 560))
	app.WaitFor("id:project-pane", uiWait)

	longCfg := goRunConfig{
		ID:     "spring-boot:long-name",
		Name:   "VeryLongEnterpriseMicroserviceOrderProcessingApplication",
		TypeID: "spring-boot",
	}
	app.Post(func() {
		tree := w.project.Get()
		w.upsertProjectRunConfig(tree, longCfg)
		w.runAction(servicesToolID)
		w.selectServiceNode(tree, servicesGroupSpring)
	})
	app.WaitFor("id:services.spring.panel", uiWait)
	app.WaitFor("id:services.spring.url.spring-boot:long-name", uiWait)
	app.WaitFor("id:services.spring.open-browser.spring-boot:long-name", uiWait)
	app.WaitFor("id:services.dashboard.show-new-configs", uiWait)
	if app.Exists("id:services.spring.open-http.spring-boot:long-name") {
		t.Fatal("removed Open in HTTP Client button must not render on Spring Boot dashboard")
	}

	panelB := app.Find("id:services.spring.panel").Bounds()
	urlB := app.Find("id:services.spring.url.spring-boot:long-name").Bounds()
	browserBtnB := app.Find("id:services.spring.open-browser.spring-boot:long-name").Bounds()
	optB := app.Find("id:services.dashboard.options").Bounds()
	if urlB.Size.Width < 50 {
		t.Fatalf("narrow 800x560 dashboard collapsed URL width to %v, want >= 50", urlB.Size.Width)
	}
	if browserBtnB.Size.Width <= 0 || browserBtnB.Origin.X+browserBtnB.Size.Width > optB.Origin.X+1 {
		t.Fatalf("narrow 800x560 dashboard pushed quick action button past options column: browserBtn=%+v options=%+v panel=%+v", browserBtnB, optB, panelB)
	}
	if optB.Origin.X+optB.Size.Width > panelB.Origin.X+panelB.Size.Width+1 {
		t.Fatalf("narrow 800x560 dashboard options column clipped past panel edge: options=%+v panel=%+v", optB, panelB)
	}
}

func TestServicesAddServiceShortcutScopeOpenInNewTabAndEmptyFilterDistinction(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "src/main/resources/application.properties", "server.port=8095\n")

	var w *workbench
	app := startWorkbenchProjectWithHandle(t, root, func(wb *workbench) { w = wb })

	cfg := goRunConfig{ID: "spring-boot:tabtest", Name: "TabTestApp", TypeID: "spring-boot"}
	app.Post(func() {
		tree := w.project.Get()
		w.upsertProjectRunConfig(tree, cfg)
		w.runAction(servicesToolID)
	})
	app.WaitFor("id:services-tool-window", uiWait)

	// 1. services.addService action is scoped strictly to Services pane: unavailable when Project pane focused.
	var availInProject, ranInServices bool
	app.Post(func() {
		w.pane.Set(projectPaneID)
		availInProject = w.actions.byID(servicesAddServiceID).unavailable(locales.For(w.cx), projectPaneID) == ""
	})
	app.Settle()
	if availInProject {
		t.Fatal("services.addService must not be available while Project pane has focus")
	}
	app.Post(func() {
		w.pane.Set(servicesPaneID)
		ranInServices = w.runAction(servicesAddServiceID)
	})
	app.WaitFor("id:services.add-type.dialog", uiWait)
	if !ranInServices {
		t.Fatal("services.addService should execute when Services pane is focused")
	}
	app.Press("id:services.add-type.done")
	app.WaitForGone("id:services.add-type.dialog", uiWait)

	// 2. Open in New Tab detaches selected service into a real closable tab in the Services header.
	app.Post(func() { w.selectServiceNode(w.project.Get(), servicesRunNodeID(cfg.ID)) })
	app.Press("id:services.new-tab")
	app.WaitFor(`id:workbench-menu >> text:"Open in New Tab"`, uiWait)
	app.Press(`id:workbench-menu >> text:"Open in New Tab"`)
	app.WaitFor("id:services.tabs", uiWait)
	app.WaitFor("id:services.tab.run:spring-boot:tabtest", uiWait)
	app.WaitFor("id:services.detached-tab.panel", uiWait)
	app.Press("id:services.tab.run:spring-boot:tabtest.close")
	app.WaitForGone("id:services.detached-tab.panel", uiWait)
	app.WaitFor("id:services.tree.pane", uiWait)

	// 3. Filter with zero matches shows "No matching services." + Clear Filter (NOT "No services configured.").
	app.Post(func() {
		tree := w.project.Get()
		tree.services.filterOpen.Set(true)
		tree.services.filterQuery.Set("zzz-no-match-xyz")
	})
	app.WaitFor(`id:services.tree.empty >> text:"No matching services."`, uiWait)
	app.WaitFor("id:services.tree.empty.clear-filter", uiWait)
	if app.Exists(`id:services.tree.empty >> text:"No services configured."`) {
		t.Fatal("filtered empty tree must distinguish no matches from no configured services")
	}
	app.Press("id:services.tree.empty.clear-filter")
	app.WaitFor("id:services.tree.row.run:spring-boot:tabtest", uiWait)
}

func TestServicesIDEALayoutTogglesDashboardOptionsAndLocalization(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "src/main/resources/application.properties", "server.port=8095\n")

	var w *workbench
	app := startWorkbenchProjectWithHandle(t, root, func(wb *workbench) { w = wb })

	cfg := goRunConfig{
		ID:     "spring-boot:parity",
		Name:   "OrderApp",
		TypeID: "spring-boot",
	}

	app.Post(func() {
		tree := w.project.Get()
		w.upsertProjectRunConfig(tree, cfg)
		w.runAction(servicesToolID)
	})
	app.WaitFor("id:services-tool-window", uiWait)
	app.WaitFor("id:services.tree.pane", uiWait)
	app.WaitFor("id:services.tree.row.group:spring-boot", uiWait)

	// 1. Spring Boot Group Dashboard matches IDEA checklist + right-side Show New Configurations options.
	app.Post(func() {
		w.selectServiceNode(w.project.Get(), servicesGroupSpring)
	})
	app.WaitFor("id:services.spring.panel", uiWait)
	app.WaitFor("id:services.dashboard.show-new-configs", uiWait)
	app.WaitFor("id:services.dashboard.apply-all-types", uiWait)
	app.WaitFor("id:services.spring.check.spring-boot:parity", uiWait)

	// Toggle "Show new configurations" checkbox and per-row checkbox.
	app.Press("id:services.dashboard.show-new-configs")
	var showNewAfter bool
	app.Post(func() { showNewAfter = w.project.Get().services.showNewConfigs.GetUntracked() })
	app.Settle()
	if showNewAfter {
		t.Fatal("expected showNewConfigs to toggle false")
	}

	app.Press("id:services.spring.check.spring-boot:parity")
	var rowCheckedAfter bool
	app.Post(func() { rowCheckedAfter = w.project.Get().services.isDashboardConfigChecked(cfg.ID) })
	app.Settle()
	if rowCheckedAfter {
		t.Fatal("expected spring-boot:parity dashboard checkbox to toggle false")
	}

	// 2. Show Services Tree toggle hides and restores the left Services tree pane cleanly.
	app.Post(func() { w.project.Get().services.showTree.Set(false) })
	app.WaitForGone("id:services.tree.pane", uiWait)
	app.WaitFor("id:services.spring.panel", uiWait)

	app.Post(func() { w.project.Get().services.showTree.Set(true) })
	app.WaitFor("id:services.tree.pane", uiWait)

	// 3. Group by Status creates Running / Not Started subgroups cleanly.
	release := make(chan struct{})
	var closeOnce sync.Once
	stop := func() { closeOnce.Do(func() { close(release) }) }
	defer stop()

	app.Post(func() {
		tree := w.project.Get()
		tree.services.groupByStatus.Set(true)
		m := w.buildServiceTreeModel(tree, locales.For(w.cx))
		tree.services.expandedGroups.Set(m.allGroupIDs)
	})
	app.WaitFor("id:services.tree.row.status:group:spring-boot:not-started", uiWait)

	app.Post(func() {
		tree := w.project.Get()
		w.launchExecutionNow(tree, cfg, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
			emit(workspace.GoEvent{Action: "output", Stream: workspace.GoStdout, Output: "Tomcat started on port 8095 (http)\n"})
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-release:
				return nil, nil
			}
		}, nil)
		m := w.buildServiceTreeModel(tree, locales.For(w.cx))
		tree.services.expandedGroups.Set(m.allGroupIDs)
	})
	app.WaitFor("id:services.tree.row.status:group:spring-boot:running", uiWait)
	stop()
	app.Post(func() { w.project.Get().services.groupByStatus.Set(false) })

	// 4. Hide Configuration removes row from tree and Restore Hidden Configurations brings it back.
	app.Post(func() { w.project.Get().services.hideConfig(cfg.ID) })
	app.WaitForGone("id:services.tree.row.run:spring-boot:parity", uiWait)
	app.Post(func() { w.project.Get().services.restoreHiddenConfigs() })
	app.WaitFor("id:services.tree.row.run:spring-boot:parity", uiWait)

	// 5. Empty state shows IDEA-exact English and zh-Hans copy, disables Expand/Collapse, and hides Locate.
	app.Post(func() {
		tree := w.project.Get()
		for _, typeID := range w.servicesConfigTypes(tree) {
			w.removeServiceConfigType(tree, typeID)
		}
		tree.services.explicitGroups.Set(map[string]bool{})
		tree.services.selectedNode.Set("")
		tree.services.bumpRevision()
	})
	app.WaitFor("id:services.tree.empty", uiWait)
	app.WaitFor(`id:services.tree.empty >> text:"No services configured."`, uiWait)
	app.WaitFor("id:services.tree.empty.add", uiWait)
	app.WaitFor(`id:services.empty >> text:"Select service to view details"`, uiWait)
	if app.Exists("id:services.locate") {
		t.Fatal("Locate button must be hidden when no services are configured")
	}
	if !app.Find("id:services.expand-all").Props.Disabled || !app.Find("id:services.collapse-all").Props.Disabled {
		t.Fatal("Expand All and Collapse All must be disabled when Services tree is empty")
	}

	// Switch to zh-Hans and verify IDEA-exact Simplified Chinese wording.
	app.Post(func() { w.cx.SetLocale("zh-Hans") })
	app.WaitFor(`id:services.tree.empty >> text:"未配置服务。"`, uiWait)
	app.WaitFor(`id:services.tree.empty.add >> text:"添加服务"`, uiWait)
	app.WaitFor(`id:services.empty >> text:"选择服务以查看详细信息"`, uiWait)

	// Verify zh-Hans Options menu contains IDEA-aligned items.
	app.Press("id:services.window-options")
	app.WaitFor(`id:workbench-menu >> text:"显示服务树"`, uiWait)
	app.WaitFor(`id:workbench-menu >> text:"始终选择有效服务"`, uiWait)
	app.WaitFor(`id:workbench-menu >> text:"双击以运行配置"`, uiWait)
	app.WaitFor(`id:workbench-menu >> text:"配置服务工具窗口…"`, uiWait)
	app.Key("Escape")
	app.WaitForGone("id:workbench-menu", uiWait)

	// Verify View Options menu contains IDEA-aligned items.
	app.Press("id:services.view-options")
	app.WaitFor(`id:workbench-menu >> text:"按类型对服务分组"`, uiWait)
	app.WaitFor(`id:workbench-menu >> text:"按状态分组"`, uiWait)
	app.WaitFor(`id:workbench-menu >> text:"显示服务树"`, uiWait)
	app.Key("Escape")
	app.WaitForGone("id:workbench-menu", uiWait)

	// Verify Empty "+ 添加服务" link opens the Configure Services dialog.
	app.Press("id:services.tree.empty.add")
	app.WaitFor("id:services.add-type.dialog", uiWait)
	app.Press("id:services.add-type.done")
	app.WaitForGone("id:services.add-type.dialog", uiWait)

	// Restore locale to English before exit.
	app.Post(func() { w.cx.SetLocale("en") })
	if !strings.Contains(app.Find("id:services.empty").Text, "Select service to view details") {
		app.WaitFor(`id:services.empty >> text:"Select service to view details"`, uiWait)
	}
}

func TestServicesAlwaysSelectActivePreservesManualSelectionAndSubgroupRouting(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "src/main/resources/application.properties", "server.port=8096\n")

	var w *workbench
	app := startWorkbenchProjectWithHandle(t, root, func(wb *workbench) { w = wb })

	s1 := goRunConfig{ID: "spring-boot:s1", Name: "AlphaService", TypeID: "spring-boot"}
	s2 := goRunConfig{ID: "spring-boot:s2", Name: "BetaService", TypeID: "spring-boot"}
	s3 := goRunConfig{ID: "spring-boot:s3", Name: "GammaStopped", TypeID: "spring-boot"}

	release := make(chan struct{})
	var closeOnce sync.Once
	stop := func() { closeOnce.Do(func() { close(release) }) }
	defer stop()

	app.Post(func() {
		tree := w.project.Get()
		w.upsertProjectRunConfig(tree, s1)
		w.upsertProjectRunConfig(tree, s2)
		w.upsertProjectRunConfig(tree, s3)
		tree.services.showGroup(servicesGroupDocker)
		tree.services.dockerContainers.Set([]workspace.DockerContainer{
			{ID: "c-live", Name: "web-live", Image: "nginx:1", State: "running", Status: "Up 3m"},
		})
		// Launch two running Spring Boot services (s1 and s2) while s3 stays stopped.
		w.launchExecutionNow(tree, s1, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
			emit(workspace.GoEvent{Action: "output", Stream: workspace.GoStdout, Output: "Tomcat started on port 8096 (http)\n"})
			select {
			case <-ctx.Done():
			case <-release:
			}
			return nil, nil
		}, nil)
		w.launchExecutionNow(tree, s2, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
			emit(workspace.GoEvent{Action: "output", Stream: workspace.GoStdout, Output: "Tomcat started on port 8097 (http)\n"})
			select {
			case <-ctx.Done():
			case <-release:
			}
			return nil, nil
		}, nil)
		tree.services.expandGroup(servicesGroupSpring)
		// Enable Always Select Active Service.
		w.setServicesAlwaysSelectActive(tree, true)
		tree.docks.show(servicesPaneID)
	})
	app.WaitFor("id:services.tree.row.run:spring-boot:s1", uiWait)
	app.WaitFor("id:services.tree.row.run:spring-boot:s2", uiWait)
	app.WaitFor("id:services.tree.row.run:spring-boot:s3", uiWait)

	// 1. Manually clicking s2 while Always Select Active Service is enabled must NOT bounce back to s1.
	app.Press("id:services.tree.row.run:spring-boot:s2")
	app.Settle()
	var sel string
	app.Post(func() { sel = w.project.Get().services.selectedNode.GetUntracked() })
	app.Settle()
	if sel != "run:spring-boot:s2" {
		t.Fatalf("after clicking s2, selectedNode = %q, want run:spring-boot:s2", sel)
	}

	// 2. Bumping springRevision (status/port heartbeat) must NOT hijack selectedNode away from s2.
	app.Post(func() {
		w.project.Get().services.bumpRevision()
	})
	app.Settle()
	app.Post(func() { sel = w.project.Get().services.selectedNode.GetUntracked() })
	app.Settle()
	if sel != "run:spring-boot:s2" {
		t.Fatalf("after springRevision bump on s2, selectedNode = %q, want run:spring-boot:s2", sel)
	}

	// 3. Manually clicking group:spring-boot dashboard must stay on group:spring-boot even after springRevision bump.
	app.Press("id:services.tree.row.group:spring-boot")
	app.WaitFor("id:services.spring.panel", uiWait)
	app.Post(func() {
		w.project.Get().services.bumpRevision()
	})
	app.Settle()
	app.Post(func() { sel = w.project.Get().services.selectedNode.GetUntracked() })
	app.Settle()
	if sel != servicesGroupSpring {
		t.Fatalf("after clicking group:spring-boot + springRevision bump, selectedNode = %q, want %q", sel, servicesGroupSpring)
	}

	// 4. Manually clicking stopped service s3 must stay on s3 (not bounce back to s1).
	app.Post(func() { w.project.Get().services.expandGroup(servicesGroupSpring) })
	app.WaitFor("id:services.tree.row.run:spring-boot:s3", uiWait)
	app.Press("id:services.tree.row.run:spring-boot:s3")
	app.Settle()
	app.Post(func() { sel = w.project.Get().services.selectedNode.GetUntracked() })
	app.Settle()
	if sel != "run:spring-boot:s3" {
		t.Fatalf("after clicking stopped s3, selectedNode = %q, want run:spring-boot:s3", sel)
	}

	// 5. Starting s3 as a newly active service while Always Select Active Service is enabled selects s3.
	app.Post(func() {
		tree := w.project.Get()
		w.selectServiceNode(tree, servicesGroupSpring)
		launchCfg := cloneRunConfig(s3)
		launchCfg.keepDashboardSelection = true
		w.launchExecutionNow(tree, launchCfg, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
			emit(workspace.GoEvent{Action: "output", Stream: workspace.GoStdout, Output: "Tomcat started on port 8098 (http)\n"})
			select {
			case <-ctx.Done():
			case <-release:
			}
			return nil, nil
		}, nil)
	})
	app.WaitUntil(uiWait, func() bool {
		var cur string
		app.Post(func() { cur = w.project.Get().services.selectedNode.GetUntracked() })
		app.Settle()
		return cur == "run:spring-boot:s3"
	})

	// 6. Optional suggestion 1: Selecting Docker container status subgroup routes to Docker view (not services.empty).
	app.Post(func() {
		tree := w.project.Get()
		tree.services.groupByStatus.Set(true)
		w.selectServiceNode(tree, "status:docker-section:containers:running")
	})
	app.Settle()
	if app.Exists("id:services.empty") {
		t.Fatal("selecting status:docker-section:containers:running must not fall back to services.empty")
	}

	// 7. Optional suggestion 2: Select Opened Service (Locate) while a detached tab is active switches back to All Services.
	app.Post(func() {
		tree := w.project.Get()
		tree.services.groupByStatus.Set(false)
		w.selectServiceNode(tree, "run:spring-boot:s2")
		tree.services.openServiceTab("run:spring-boot:s2", "BetaService", icons.SpringBoot)
	})
	app.WaitFor("id:services.tab.run:spring-boot:s2", uiWait)
	app.Press("id:services.locate")
	app.WaitUntil(uiWait, func() bool {
		var activeTab string
		app.Post(func() { activeTab = w.project.Get().services.activeTabID.GetUntracked() })
		app.Settle()
		return activeTab == ""
	})
}
