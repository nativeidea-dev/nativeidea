package workbench

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func TestServicesTogglePreservesActiveSelection(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "src/main/resources/application.properties", "server.port=8092\n")

	var w *workbench
	app := startWorkbenchProjectWithHandle(t, root, func(wb *workbench) { w = wb })

	// Open Services (⌘8 / toolwindow.services), explicitly add a Tomcat server, and select Tomcat group.
	app.Post(func() {
		w.runAction(servicesToolID)
		w.addTomcatConfigAndSelect(w.project.Get())
	})
	app.WaitFor("id:services-tool-window", uiWait)
	app.Press("id:services.tree.row.group:tomcat")
	app.WaitFor("id:services.tomcat.panel", uiWait)

	// Toggle Services closed, then open again via servicesToolID: must preserve Tomcat selection (not reset to HTTP).
	app.Post(func() {
		w.hideDock(w.project.Get(), servicesPaneID)
		w.runAction(servicesToolID)
	})
	app.WaitFor("id:services.tomcat.panel", uiWait)

	// Explicit Tools > HTTP Client action should still switch to HTTP Requests.
	app.Post(func() { w.runAction(httpShowID) })
	app.WaitFor("id:request-history", uiWait)
}

func TestServicesAddAndRemoveRunConfigType(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "main.go", "package main\nfunc main() {}\n")

	var w *workbench
	app := startWorkbenchProjectWithHandle(t, root, func(wb *workbench) { w = wb })

	var defaultTypes []string
	app.Post(func() {
		tree := w.project.Get()
		defaultTypes = w.servicesConfigTypes(tree)
	})
	app.WaitUntil(uiWait, func() bool { return len(defaultTypes) > 0 })
	for _, want := range []string{"spring-boot", "docker-compose", "tomcat"} {
		if !slices.Contains(defaultTypes, want) {
			t.Fatalf("default ServicesConfigTypes = %v, missing %q", defaultTypes, want)
		}
	}

	app.Post(func() {
		tree := w.project.Get()
		w.runAction(servicesToolID)
		tree.services.addTypeDialogOpen.Set(true)
	})
	app.WaitFor("id:services.add-type.dialog", uiWait)

	// Toggle "go" into ServicesConfigTypes.
	app.Press("id:services.add-type.option.go")
	app.Press("id:services.add-type.done")
	app.WaitForGone("id:services.add-type.dialog", uiWait)
	app.WaitFor("id:services.tree.row.group:go", uiWait)

	var managed bool
	app.Post(func() {
		tree := w.project.Get()
		managed = w.isManagedInServices(tree, goRunConfig{ID: "go-app", Name: "main", Task: workspace.GoTask{Kind: workspace.GoRun}})
	})
	app.WaitUntil(uiWait, func() bool { return managed })

	// Remove "go" from ServicesConfigTypes and verify routing turns off.
	app.Post(func() {
		tree := w.project.Get()
		w.toggleServicesConfigType(tree, "go")
		managed = w.isManagedInServices(tree, goRunConfig{ID: "go-app", Name: "main", Task: workspace.GoTask{Kind: workspace.GoRun}})
	})
	app.WaitUntil(uiWait, func() bool { return !managed })
}

func TestServicesSpringBootRoutingConsoleToolbarDashboardAndThreadDump(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "src/main/java/DemoController.java", "package com.example;\npublic class DemoController {\n    public String ok() { return \"ok\"; }\n}\n")

	// Start a loopback fake Actuator server so Thread Dump can be verified end-to-end.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/actuator/threaddump" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"threads": [{
					"threadName": "main",
					"threadId": 1,
					"threadState": "RUNNABLE",
					"stackTrace": [{"className": "com.example.DemoController", "methodName": "ok", "fileName": "src/main/java/DemoController.java", "lineNumber": 3}]
				}]
			}`))
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	parsedURL, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	port := parsedURL.Port()

	var w *workbench
	app := startWorkbenchProjectWithHandle(t, root, func(wb *workbench) { w = wb })

	release := make(chan struct{})
	defer close(release)

	cfg := goRunConfig{
		ID:     "spring-boot:demo",
		Name:   "DemoApplication",
		TypeID: "spring-boot",
	}

	app.Post(func() {
		tree := w.project.Get()
		// Register config in project run configs so Dashboard and tree include it.
		w.recordRunConfiguration(tree, cfg)

		w.launchExecutionNow(tree, cfg, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
			emit(workspace.GoEvent{Action: "pid", PID: 42424, Stream: workspace.GoSystem})
			emit(workspace.GoEvent{
				Action: "output",
				Stream: workspace.GoStdout,
				Output: "Starting DemoApplication using Java 21 with PID 42424\n" +
					"Tomcat started on port " + port + " (http) with context path ''\n" +
					"java.lang.IllegalStateException: boom\n" +
					"\tat com.example.DemoController.ok(src/main/java/DemoController.java:3)\n",
			})
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-release:
				return nil, nil
			}
		}, nil)
	})

	// 1. Auto-routed to Services (not Run tool window).
	app.WaitFor("id:services-tool-window", uiWait)
	app.WaitFor("id:services.detail.panel", uiWait)
	app.WaitFor("id:services.tree.row.run:spring-boot:demo", uiWait)
	app.WaitFor("id:services-console.vtoolbar", uiWait)
	app.WaitFor("id:services-console >> text:Tomcat started on port "+port, uiWait)

	// Verify Run tool window did NOT open a duplicate tab for the Services-managed config.
	var runTabs int
	var capturedPID int
	app.Post(func() {
		tree := w.project.Get()
		runTabs = len(tree.executions.tabs.Get())
		if rs := tree.services.runSession(cfg.ID); rs != nil {
			capturedPID = rs.processID()
		}
	})
	app.WaitUntil(uiWait, func() bool { return capturedPID == 42424 })
	if runTabs != 0 {
		t.Fatalf("expected 0 tabs in Run tool window for Services-managed Spring Boot config, got %d", runTabs)
	}

	// 2. Right-side vertical console toolbar: ↑/↓ stack trace navigation opens DemoController.java:3, Soft-Wrap & Scroll-to-End toggle.
	app.WaitUntil(uiWait, func() bool {
		return !app.Find("id:services-console.next-stack").Props.Disabled
	})
	app.Press("id:services-console.next-stack")
	app.WaitFor("id:document-editor >> text:DemoController", uiWait)

	// Stepping to a stack frame turns off auto-follow; toggling wrap and follow enables both.
	var followAfterStep bool
	app.Post(func() {
		rs := w.project.Get().services.runSession(cfg.ID)
		followAfterStep = rs.follow.Get()
	})
	app.WaitUntil(uiWait, func() bool { return !followAfterStep })

	app.Press("id:services-console.wrap")
	app.Press("id:services-console.follow")
	var wrapped, followed bool
	app.Post(func() {
		rs := w.project.Get().services.runSession(cfg.ID)
		wrapped = rs.softWrap.Get()
		followed = rs.follow.Get()
	})
	app.WaitUntil(uiWait, func() bool { return wrapped && followed })

	// 3. Thread Dump button captures from loopback Actuator and opens closable Thread Dump #1 tab.
	app.Press("id:services.detail.thread-dump")
	app.WaitFor("id:services.detail.tab.threaddump.1", uiWait)
	app.WaitFor("id:services.threaddump.view.1 >> text:DemoController.java:3", uiWait)
	app.Press("id:services.detail.tab.threaddump.1.close")
	app.WaitForGone("id:services.detail.tab.threaddump.1", uiWait)
	app.WaitFor("id:services-console", uiWait)

	// 4. Group Dashboard shows running Spring Boot summary and navigates back to detail on click.
	app.Press("id:services.tree.row.group:spring-boot")
	app.WaitFor("id:services.spring.panel", uiWait)
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:services.dashboard.summary") && strings.Contains(app.Find("id:services.dashboard.summary").Text, "1/1")
	})
	app.Press("id:services.spring.select.spring-boot:demo")
	app.WaitFor("id:services.detail.panel", uiWait)

	// 5. Debug session attachment shows active debug state + Jump to Debug button in Services.
	app.Post(func() {
		tree := w.project.Get()
		dbgConsole := newExecutionConsole(w.cx)
		dbgSess := &goDebugSession{
			config:            cfg,
			executionConsole:  dbgConsole,
			managedInServices: true,
			active:            core.NewSignal(w.cx, true),
			stopping:          core.NewSignal(w.cx, false),
			status:            core.NewSignal(w.cx, "Debugging"),
			consoleTab:        core.NewSignal(w.cx, true),
			pinned:            core.NewSignal(w.cx, false),
		}
		tree.services.attachDebugSession(dbgSess)
		tree.services.recordSpringBootOutput(cfg.ID, "Debug session active\n", true)
	})
	app.WaitFor("id:services.detail.jump-debug", uiWait)

	// 6. Clear Console button clears active console output.
	app.Press("id:services-console.clear")
	var remaining string
	app.Post(func() {
		ds := w.project.Get().services.debugSession(cfg.ID)
		remaining = strings.TrimSpace(plainRunOutput(ds.output.Get()))
	})
	app.WaitUntil(uiWait, func() bool { return remaining == "" })
}

func TestServicesPIDSeparationZeroRemountRestrictedModeAndConfigTypes(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "src/main/resources/application.properties", "server.port=8093\n")

	// P1-2 & P1-4: Docker group mapping and unknown/debugOnly filtering.
	for _, dt := range []string{"docker-compose", "docker-image", "docker-dockerfile"} {
		if got := servicesGroupIDForType(dt); got != servicesGroupDocker {
			t.Fatalf("servicesGroupIDForType(%q) = %q, want %q", dt, got, servicesGroupDocker)
		}
	}
	filtered := normalizeServicesConfigTypes([]string{"spring-boot", "remote-jvm", "unknown-type", "go", "spring-boot"})
	if !slices.Equal(filtered, []string{"spring-boot", "go"}) {
		t.Fatalf("normalizeServicesConfigTypes filtered = %v, want [spring-boot go]", filtered)
	}

	var actuatorHits atomic.Int32
	trapSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		actuatorHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer trapSrv.Close()

	var w *workbench
	app := startWorkbenchProjectWithHandle(t, root, func(wb *workbench) { w = wb })

	release := make(chan struct{})
	cfg := goRunConfig{
		ID:     "spring-boot:p0check",
		Name:   "GuardApp",
		TypeID: "spring-boot",
	}

	app.Post(func() {
		tree := w.project.Get()
		w.recordRunConfiguration(tree, cfg)
		w.launchExecutionNow(tree, cfg, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
			// Controlled cmdPID = 51111; banner prints child JVM PID = 62222.
			emit(workspace.GoEvent{Action: "pid", PID: 51111, Stream: workspace.GoSystem})
			emit(workspace.GoEvent{
				Action: "output",
				Stream: workspace.GoStdout,
				Output: "Starting GuardApp using Java 21 with PID 62222\nTomcat started on port 8093 (http)\n",
			})
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-release:
				return nil, nil
			}
		}, nil)
	})

	app.WaitFor("id:services-console >> text:Tomcat started on port 8093", uiWait)

	// P0-1: cmdPID must NOT be overwritten by stdout banner PID.
	var cmdPID, jvmPID int
	var revBefore uint64
	app.Post(func() {
		tree := w.project.Get()
		rs := tree.services.runSession(cfg.ID)
		cmdPID = rs.processID()
		jvmPID = rs.jvmProcessID()
		revBefore = tree.services.springRevision.Get()
		// Open console find bar to verify ordinary log bursts do NOT remount the console.
		rs.findOpen.Set(true)
	})
	app.WaitFor("id:services.find.bar", uiWait)
	if cmdPID != 51111 || jvmPID != 62222 {
		t.Fatalf("PID separation failed: cmdPID=%d jvmPID=%d, want 51111 and 62222", cmdPID, jvmPID)
	}

	// P0-3: High-frequency ordinary log chunks must NOT increment springRevision or remount find bar.
	var revAfter uint64
	app.Post(func() {
		tree := w.project.Get()
		for i := range 20 {
			tree.services.recordSpringBootOutput(cfg.ID, "INFO handling request #"+string(rune('0'+i%10))+"\n", true)
		}
		revAfter = tree.services.springRevision.Get()
	})
	app.WaitFor("id:services.find.bar", uiWait)
	if revAfter != revBefore {
		t.Fatalf("ordinary log chunks bumped springRevision from %d to %d", revBefore, revAfter)
	}

	// P1-1: confirmRunRerun sees active Services session, and applyConsolePreferencesToSessions updates it.
	var rerunDetected bool
	var prefSoftWrap bool
	app.Post(func() {
		tree := w.project.Get()
		prefs := defaultConsolePreferences()
		prefs.SoftWrap = true
		w.applyConsolePreferencesToSessions(tree.root.Path, prefs)
		prefSoftWrap = tree.services.runSession(cfg.ID).softWrap.Get()
		rerunDetected = w.confirmRunRerun(tree, cfg, true, func() {})
		// Dismiss the confirmation dialog cleanly.
		w.runRerunConfirmation.Set(nil)
		w.openDialog.Set("")
	})
	app.WaitUntil(uiWait, func() bool { return rerunDetected && prefSoftWrap })

	// P0-2: Restricted Mode blocks Thread Dump & Graceful Exit Actuator HTTP requests completely.
	app.Post(func() {
		tree := w.project.Get()
		tree.root.SetRestricted(true)
		w.captureServiceThreadDump(tree, cfg.ID, trapSrv.URL)
		w.gracefulExitServiceConfig(tree, cfg.ID, trapSrv.URL)
		tree.root.SetRestricted(false)
	})
	app.WaitFor("id:services.threaddump.error", uiWait)
	if got := actuatorHits.Load(); got != 0 {
		t.Fatalf("Restricted Mode allowed %d Actuator HTTP requests, want 0", got)
	}

	// P0-1: Exiting process clears both cmdPID and jvmPID immediately.
	close(release)
	var cleared bool
	app.WaitUntil(uiWait, func() bool {
		app.Post(func() {
			rs := w.project.Get().services.runSession(cfg.ID)
			cleared = rs != nil && !rs.active.Get() && rs.processID() == 0 && rs.jvmProcessID() == 0
		})
		return cleared
	})
}

func TestServicesIdeaVisualParityCleanTreeToolbarAndEmptyState(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "src/main/resources/application.properties", "server.port=8091\n")

	var w *workbench
	app := startWorkbenchProjectWithHandle(t, root, func(wb *workbench) { w = wb })

	cfg := goRunConfig{
		ID:     "spring-boot:orders",
		Name:   "OrderServiceApplication",
		TypeID: "spring-boot",
	}

	app.Post(func() {
		tree := w.project.Get()
		w.upsertProjectRunConfig(tree, cfg)
		w.runAction(servicesToolID)
	})

	// (a) Clean Spring Boot project shows ONLY Spring Boot group + real discovered service row.
	app.WaitFor("id:services-tool-window", uiWait)
	app.WaitFor("id:services.tree.row.group:spring-boot", uiWait)
	app.WaitFor("id:services.tree.row.run:spring-boot:orders", uiWait)
	for _, forbidden := range []string{
		"id:services.tree.row.group:docker",
		"id:services.tree.row.group:tomcat",
		"id:services.tree.row.group:http",
		"id:services.tree.row.tomcat:tomcat-default",
		"id:services.tree >> text:Tomcat Local",
	} {
		if app.Exists(forbidden) {
			t.Fatalf("clean Spring Boot project must not show placeholder %q", forbidden)
		}
	}
	// No group count suffix ("1") on Spring Boot group row and no stopped ":8091" / ":8080" suffix on stopped row.
	if app.Exists("id:services.tree.row.group:spring-boot >> text:1") {
		t.Fatal("Spring Boot group row must not display noisy item count suffix")
	}
	if app.Exists("id:services.tree.row.run:spring-boot:orders >> text::8091") ||
		app.Exists("id:services.tree.row.run:spring-boot:orders >> text::8080") {
		t.Fatal("stopped service row must not display port suffix")
	}

	// Left tree toolbar: compact left-aligned (+, View Options, divider, Expand All, Collapse All), no edit icon.
	app.WaitFor("id:services.add", uiWait)
	app.WaitFor("id:services.view-options", uiWait)
	app.WaitFor("id:services.expand-all", uiWait)
	app.WaitFor("id:services.collapse-all", uiWait)
	if app.Exists("id:services.edit-config") {
		t.Fatal("left tree toolbar must not contain services.edit-config button")
	}
	treePaneBounds := app.Find("id:services.tree.pane").Bounds()
	expandBounds := app.Find("id:services.expand-all").Bounds()
	if expandBounds.Origin.X > treePaneBounds.Origin.X+110 {
		t.Fatalf("Expand All should be compactly grouped on left of tree toolbar, got x=%v (pane x=%v, w=%v)",
			expandBounds.Origin.X, treePaneBounds.Origin.X, treePaneBounds.Size.Width)
	}

	// Tool-window header controls: locate, options, hide.
	app.WaitFor("id:services.locate", uiWait)
	app.WaitFor("id:services.window-options", uiWait)
	app.WaitFor("id:services.hide", uiWait)

	// (b) Stopped Spring Boot service: minimal 3-icon toolbar + minimal centered hint, zero Actuator tabs / Performance strip / 5 hero buttons.
	app.WaitFor("id:services.detail.panel", uiWait)
	app.WaitFor("id:services.detail.run", uiWait)
	app.WaitFor("id:services.detail.debug", uiWait)
	stopBtn := app.WaitFor("id:services.detail.stop", uiWait)
	if !stopBtn.Props.Disabled {
		t.Fatal("Stop button must be disabled when service is stopped")
	}
	for _, hiddenWhenStopped := range []string{
		"id:services.detail.tab.console",
		"id:services.detail.tab.beans",
		"id:services.detail.tab.health",
		"id:services.detail.tab.mappings",
		"id:services.detail.tab.env",
		"id:services.detail.thread-dump",
		"id:services.detail.exit",
		"id:services.detail.more",
		"id:services.detail.baseurl",
		"id:services.perf.toggle",
		"id:services.perf.drawer",
		"id:services.detail.empty.run",
		"id:services.detail.empty.debug",
		"id:services.detail.empty.edit",
	} {
		if app.Exists(hiddenWhenStopped) {
			t.Fatalf("stopped service detail must hide %q", hiddenWhenStopped)
		}
	}
	app.WaitFor(`id:services.detail.empty >> text:"Start/stop selected configuration"`, uiWait)

	// Switch locale to zh-Hans and confirm localized minimal hint text.
	app.Post(func() { w.cx.SetLocale("zh-Hans") })
	app.WaitFor(`id:services.detail.empty >> text:"启动/停止所选配置"`, uiWait)
	app.Post(func() { w.cx.SetLocale("en") })
	app.WaitFor(`id:services.detail.empty >> text:"Start/stop selected configuration"`, uiWait)

	// (c) Running Spring Boot service: shows live port in tree, Console/Actuator tabs, live URL, Thread Dump/Exit, and unclipped Performance toggle.
	release := make(chan struct{})
	defer close(release)
	app.Post(func() {
		tree := w.project.Get()
		w.launchExecutionNow(tree, cfg, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
			emit(workspace.GoEvent{Action: "pid", PID: 55111, Stream: workspace.GoSystem})
			emit(workspace.GoEvent{
				Action: "output",
				Stream: workspace.GoStdout,
				Output: "Tomcat started on port 8091 (http) with context path ''\n",
			})
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-release:
				return nil, nil
			}
		}, nil)
	})

	app.WaitFor("id:services.tree.row.run:spring-boot:orders >> text::8091", uiWait)
	app.WaitFor("id:services.detail.tab.console", uiWait)
	app.WaitFor("id:services.detail.tab.beans", uiWait)
	app.WaitFor("id:services.detail.tab.health", uiWait)
	app.WaitFor("id:services.detail.tab.mappings", uiWait)
	app.WaitFor("id:services.detail.tab.env", uiWait)
	app.WaitFor("id:services.detail.thread-dump", uiWait)
	app.WaitFor("id:services.detail.exit", uiWait)
	app.WaitFor("id:services.detail.baseurl >> text:http://localhost:8091", uiWait)

	// Verify Performance toggle button sits cleanly inside services-tool-window without clipping.
	perfToggle := app.WaitFor("id:services.perf.toggle", uiWait)
	winBounds := app.Find("id:services-tool-window").Bounds()
	toggleBounds := perfToggle.Bounds()
	if toggleBounds.Size.Width < 50 {
		t.Fatalf("Performance toggle width = %v, expected unclipped icon+label button (>=50)", toggleBounds.Size.Width)
	}
	if toggleBounds.Origin.X+toggleBounds.Size.Width > winBounds.Origin.X+winBounds.Size.Width+0.5 {
		t.Fatalf("Performance toggle clips past right edge: toggle=%+v window=%+v", toggleBounds, winBounds)
	}
	app.Press("id:services.perf.toggle")
	drawer := app.WaitFor("id:services.perf.drawer", uiWait)
	drawerBounds := drawer.Bounds()
	if drawerBounds.Origin.X+drawerBounds.Size.Width > winBounds.Origin.X+winBounds.Size.Width+0.5 {
		t.Fatalf("Performance drawer clips past right edge: drawer=%+v window=%+v", drawerBounds, winBounds)
	}
	app.Press("id:services.perf.close")
	app.WaitForGone("id:services.perf.drawer", uiWait)

	// Add Service (+) can explicitly add Docker, Tomcat, HTTP Requests, and custom run config types.
	app.Post(func() {
		tree := w.project.Get()
		tree.services.showGroup(servicesGroupDocker)
		w.addTomcatConfigAndSelect(tree)
		tree.services.showGroup(servicesGroupHTTP)
	})
	app.WaitFor("id:services.tree.row.group:docker", uiWait)
	app.WaitFor("id:services.tree.row.group:tomcat", uiWait)
	app.WaitFor("id:services.tree.row.group:http", uiWait)
}
