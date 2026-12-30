package workbench

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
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
		revBefore = tree.services.springRevision.Get()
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

	// Left tree toolbar: compact left-aligned (+, View Options, New Tab, divider, Expand All, Collapse All), no edit icon.
	app.WaitFor("id:services.add", uiWait)
	app.WaitFor("id:services.view-options", uiWait)
	app.WaitFor("id:services.new-tab", uiWait)
	app.WaitFor("id:services.expand-all", uiWait)
	app.WaitFor("id:services.collapse-all", uiWait)
	if app.Exists("id:services.edit-config") {
		t.Fatal("left tree toolbar must not contain services.edit-config button")
	}
	treePaneBounds := app.Find("id:services.tree.pane").Bounds()
	expandBounds := app.Find("id:services.expand-all").Bounds()
	if expandBounds.Origin.X > treePaneBounds.Origin.X+120 {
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

	// (c) Running Spring Boot service: clean tree row (no :8091 suffix), Console/Actuator tabs, Thread Dump/Exit/Profiler,
	// no top-toolbar URL clutter, vertical "< Perf" strip positioned to the left of the far-right vertical Console toolbar.
	release := make(chan struct{})
	var closeReleaseOnce sync.Once
	stopRelease := func() { closeReleaseOnce.Do(func() { close(release) }) }
	defer stopRelease()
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

	app.WaitFor("id:services-console >> text:Tomcat started on port 8091", uiWait)
	if app.Exists("id:services.tree.row.run:spring-boot:orders >> text::8091") {
		t.Fatal("running Spring Boot tree row must not display trailing :8091 port suffix")
	}
	app.WaitFor("id:services.detail.tab.console", uiWait)
	app.WaitFor("id:services.detail.tab.beans", uiWait)
	app.WaitFor("id:services.detail.tab.health", uiWait)
	app.WaitFor("id:services.detail.tab.mappings", uiWait)
	app.WaitFor("id:services.detail.tab.env", uiWait)
	app.WaitFor("id:services.detail.thread-dump", uiWait)
	app.WaitFor("id:services.detail.exit", uiWait)
	app.WaitFor("id:services.detail.profiler", uiWait)
	app.WaitFor("id:services-console.export", uiWait)
	if app.Exists("id:services.detail.baseurl") {
		t.Fatal("running top detail toolbar must not display baseurl pill")
	}

	// Verify vertical Performance strip sits cleanly between Console and far-right Console toolbar without clipping.
	perfToggle := app.WaitFor("id:services.perf.toggle", uiWait)
	vtoolbar := app.WaitFor("id:services-console.vtoolbar", uiWait)
	winBounds := app.Find("id:services-tool-window").Bounds()
	toggleBounds := perfToggle.Bounds()
	vbarBounds := vtoolbar.Bounds()
	if toggleBounds.Size.Width < 22 || toggleBounds.Size.Height < 100 {
		t.Fatalf("vertical Performance strip bounds = %+v, expected full-height vertical strip (>=22x100)", toggleBounds)
	}
	if toggleBounds.Origin.X+toggleBounds.Size.Width > vbarBounds.Origin.X+0.5 {
		t.Fatalf("vertical Performance strip should sit to the left of console vertical toolbar: toggle=%+v vbar=%+v", toggleBounds, vbarBounds)
	}
	if vbarBounds.Origin.X+vbarBounds.Size.Width > winBounds.Origin.X+winBounds.Size.Width+0.5 {
		t.Fatalf("far-right vertical console toolbar clips past right edge: vbar=%+v window=%+v", vbarBounds, winBounds)
	}
	app.Press("id:services.perf.toggle")
	drawer := app.WaitFor("id:services.perf.drawer", uiWait)
	drawerBounds := drawer.Bounds()
	if drawerBounds.Origin.X+drawerBounds.Size.Width > toggleBounds.Origin.X+0.5 {
		t.Fatalf("Performance drawer should sit to the left of vertical Performance strip: drawer=%+v toggle=%+v", drawerBounds, toggleBounds)
	}
	if drawerBounds.Origin.X+drawerBounds.Size.Width > winBounds.Origin.X+winBounds.Size.Width+0.5 {
		t.Fatalf("Performance drawer clips past right edge: drawer=%+v window=%+v", drawerBounds, winBounds)
	}
	app.Press("id:services.perf.close")
	app.WaitForGone("id:services.perf.drawer", uiWait)

	// (d) Running -> Stopped transition: retains console output and disables Stop again.
	stopRelease()
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:services.detail.stop").Props.Disabled
	})
	app.WaitFor("id:services-console >> text:Tomcat started on port 8091", uiWait)
	app.WaitFor("id:services.detail.tab.console", uiWait)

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

func TestServicesPersistedHTTPHistoryAndComposeAutoDiscovery(t *testing.T) {
	// P1-1 & P1-3: Persisted HTTP history and existing compose.yaml are discovered read-only on first open,
	// even in Restricted Mode, with zero external docker CLI executions.
	root := t.TempDir()
	writeSearchFixture(t, root, "compose.yaml", "services:\n  api:\n    image: alpine:latest\n")

	invokeLog := filepath.Join(t.TempDir(), "docker-invocations.log")
	var fakeDocker string
	if runtime.GOOS != "windows" {
		fakeDocker = filepath.Join(t.TempDir(), "fake-docker")
		script := "#!/bin/sh\necho \"$*\" >> \"" + invokeLog + "\"\n"
		if err := os.WriteFile(fakeDocker, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	var w *workbench
	app := startWelcomeFixture(t, func(wb *workbench) { w = wb })
	app.Post(func() { w.openProject(root) })
	app.WaitFor("id:project-trust.dialog", uiWait)
	app.Press("id:project-trust.preview")
	app.WaitFor("id:project-trust.banner", uiWait)

	var persistedID string
	app.Post(func() {
		tree := w.project.Get()
		if fakeDocker != "" {
			tree.services.dockerBin = fakeDocker
		}
		// Persist an HTTP exchange directly to disk while keeping in-memory tree.http.entries empty,
		// simulating reopening a project that already has saved HTTP history.
		ex := workspace.NewHTTPExchange(
			"requests.http",
			"Saved Health Check",
			1,
			workspace.HTTPRequest{Method: "GET", URL: "http://localhost:8080/health"},
			workspace.HTTPResponse{StatusCode: 200, Status: "200 OK", Protocol: "HTTP/1.1", Body: `{"status":"UP"}`, Size: 15},
			nil,
		)
		persistedID = ex.Entry.ID
		if err := tree.http.store.Append(ex); err != nil {
			t.Errorf("append persisted HTTP history: %v", err)
		}
		w.runAction(servicesToolID)
	})

	// Both Docker (via compose.yaml) and HTTP Requests (via persisted history) appear automatically.
	app.WaitFor("id:services-tool-window", uiWait)
	app.WaitFor("id:services.tree.row.group:docker", uiWait)
	app.WaitFor("id:services.tree.row.group:http", uiWait)
	app.WaitFor("id:services.tree.row.http:"+persistedID+" >> text:Saved Health Check", uiWait)

	// Restricted Mode must NOT have executed docker ps automatically.
	if fakeDocker != "" {
		if got := countLinesInFile(invokeLog); got != 0 {
			t.Fatalf("Restricted Mode executed Docker CLI %d times during compose.yaml discovery, want 0", got)
		}
	}

	// P1-1: Add Service (+) > HTTP Request refreshes persisted HTTP history on disk as well.
	var secondID string
	app.Post(func() {
		tree := w.project.Get()
		ex2 := workspace.NewHTTPExchange(
			"requests.http",
			"Added On Disk Check",
			2,
			workspace.HTTPRequest{Method: "POST", URL: "http://localhost:8080/ping"},
			workspace.HTTPResponse{StatusCode: 201, Status: "201 Created", Protocol: "HTTP/1.1", Body: `{"ok":true}`, Size: 11},
			nil,
		)
		secondID = ex2.Entry.ID
		if err := tree.http.store.Append(ex2); err != nil {
			t.Errorf("append second persisted HTTP history: %v", err)
		}
	})
	app.Press("id:services.add")
	app.WaitFor("id:workbench-menu >> text:HTTP Request", uiWait)
	app.Press("id:workbench-menu >> text:HTTP Request")
	app.WaitFor("id:services.tree.row.http:"+secondID+" >> text:Added On Disk Check", uiWait)

	// P2-1: Unchecking all Docker types on a project with compose.yaml hides Docker and does not re-select group:docker.
	app.Post(func() {
		tree := w.project.Get()
		tree.services.selectNode(servicesGroupDocker)
		w.removeServiceConfigType(tree, "docker-compose")
		w.removeServiceConfigType(tree, "docker-image")
		w.removeServiceConfigType(tree, "docker-dockerfile")
	})
	app.WaitForGone("id:services.tree.row.group:docker", uiWait)
	var selAfterDockerRemoved string
	app.Post(func() { selAfterDockerRemoved = w.project.Get().services.selectedNode.GetUntracked() })
	app.Settle()
	if selAfterDockerRemoved == servicesGroupDocker {
		t.Fatalf("unchecking all Docker types with compose.yaml left stale selection %q", selAfterDockerRemoved)
	}
}

func TestServicesNarrowWindowPerformanceToggleAndDrawerNoClip(t *testing.T) {
	// P1-2: Narrow window with Debug jump button, Thread Dump tab, and 5 Spring Boot tabs keeps
	// services.perf.toggle anchored cleanly inside the window and shrinks services.perf.drawer without overflow.
	root := t.TempDir()
	writeSearchFixture(t, root, "src/main/resources/application.properties", "server.port=8094\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(680, 560))
	app.WaitFor("id:project-pane", uiWait)

	release := make(chan struct{})
	defer close(release)

	cfg := goRunConfig{ID: "spring-boot:narrow", Name: "NarrowBootApp", TypeID: "spring-boot"}
	app.Post(func() {
		tree := w.project.Get()
		w.upsertProjectRunConfig(tree, cfg)
		w.launchExecutionNow(tree, cfg, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
			emit(workspace.GoEvent{Action: "pid", PID: 55222, Stream: workspace.GoSystem})
			emit(workspace.GoEvent{
				Action: "output",
				Stream: workspace.GoStdout,
				Output: "Tomcat started on port 8094 (http) with context path '/very/long/context/path'\n",
			})
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-release:
				return nil, nil
			}
		}, nil)
		// Also attach an active Debug session and a Thread Dump tab to maximize right-toolbar density.
		dbgSess := &goDebugSession{
			config:            cfg,
			executionConsole:  newExecutionConsole(w.cx),
			managedInServices: true,
			active:            core.NewSignal(w.cx, true),
			stopping:          core.NewSignal(w.cx, false),
			status:            core.NewSignal(w.cx, "Debugging"),
			consoleTab:        core.NewSignal(w.cx, true),
			pinned:            core.NewSignal(w.cx, false),
		}
		tree.services.attachDebugSession(dbgSess)
		dump := &serviceThreadDump{
			id:      "1",
			index:   1,
			console: newExecutionConsole(w.cx),
			busy:    core.NewSignal(w.cx, false),
			source:  core.NewSignal(w.cx, "actuator"),
			errText: core.NewSignal(w.cx, ""),
		}
		tree.services.threadDumps.Set(map[string][]*serviceThreadDump{cfg.ID: {dump}})
	})

	app.WaitFor("id:services.detail.jump-debug", uiWait)
	app.WaitFor("id:services.detail.tab.threaddump.1", uiWait)
	perfToggle := app.WaitFor("id:services.perf.toggle", uiWait)
	vbar := app.WaitFor("id:services-console.vtoolbar", uiWait)
	winBounds := app.Find("id:services-tool-window").Bounds()
	toggleBounds := perfToggle.Bounds()
	vbarBounds := vbar.Bounds()
	if toggleBounds.Size.Width < 22 || toggleBounds.Size.Height < 100 {
		t.Fatalf("narrow window vertical Performance strip bounds = %+v, want >= 22x100", toggleBounds)
	}
	if toggleBounds.Origin.X+toggleBounds.Size.Width > vbarBounds.Origin.X+0.5 {
		t.Fatalf("narrow window vertical Performance strip overlapped console toolbar: toggle=%+v vbar=%+v", toggleBounds, vbarBounds)
	}
	if vbarBounds.Origin.X+vbarBounds.Size.Width > winBounds.Origin.X+winBounds.Size.Width+0.5 {
		t.Fatalf("narrow window console vertical toolbar clipped right edge: vbar=%+v window=%+v", vbarBounds, winBounds)
	}

	// Resize even narrower so detail pane sits in the 240-269pt range and expand Performance drawer.
	app.Resize(520, 560)
	app.Settle()
	app.Press("id:services.perf.toggle")
	drawer := app.WaitFor("id:services.perf.drawer", uiWait)
	narrowWinBounds := app.Find("id:services-tool-window").Bounds()
	detailBounds := app.Find("id:services.detail.panel").Bounds()
	drawerBounds := drawer.Bounds()
	narrowToggleBounds := app.Find("id:services.perf.toggle").Bounds()
	narrowVBarBounds := app.Find("id:services-console.vtoolbar").Bounds()
	if detailBounds.Size.Width >= perfDrawerWidth {
		t.Fatalf("expected narrow detail pane width < %dpt to verify shrink behavior, got %v", perfDrawerWidth, detailBounds.Size.Width)
	}
	if drawerBounds.Size.Width < 150 {
		t.Fatalf("narrow Performance drawer width = %v, want >= 150", drawerBounds.Size.Width)
	}
	if drawerBounds.Origin.X+drawerBounds.Size.Width > narrowToggleBounds.Origin.X+0.5 {
		t.Fatalf("narrow Performance drawer overlapped vertical Performance strip: drawer=%+v toggle=%+v", drawerBounds, narrowToggleBounds)
	}
	if narrowVBarBounds.Origin.X+narrowVBarBounds.Size.Width > detailBounds.Origin.X+detailBounds.Size.Width+0.5 {
		t.Fatalf("narrow console vertical toolbar overflowed detail pane right edge: vbar=%+v detail=%+v", narrowVBarBounds, detailBounds)
	}
	if narrowVBarBounds.Origin.X+narrowVBarBounds.Size.Width > narrowWinBounds.Origin.X+narrowWinBounds.Size.Width+0.5 {
		t.Fatalf("narrow console vertical toolbar overflowed right edge: vbar=%+v window=%+v", narrowVBarBounds, narrowWinBounds)
	}
}

func TestServicesLocateNonSpringAndGroupRemovalSelectionCleanup(t *testing.T) {
	// P1-3 & P2-1: locateActiveService/selectDefaultServiceIfEmpty handle non-Spring sessions & active HTTP,
	// removing Spring Boot or Docker types respects managedTypes/all-Docker-types, and deleting the last Tomcat clears stale selection.
	root := t.TempDir()
	writeSearchFixture(t, root, "src/main/resources/application.properties", "server.port=8096\n")
	writeSearchFixture(t, root, "main.go", "package main\nfunc main() {}\n")

	var w *workbench
	app := startWorkbenchProjectWithHandle(t, root, func(wb *workbench) { w = wb })

	goRelease := make(chan struct{})
	var closeGoOnce sync.Once
	stopGo := func() { closeGoOnce.Do(func() { close(goRelease) }) }
	defer stopGo()

	goCfg := goRunConfig{
		ID:     "go-worker",
		Name:   "WorkerService",
		TypeID: "go",
		Task:   workspace.GoTask{Kind: workspace.GoRun},
	}

	// 1. Add Go config type, launch Go service, switch selection away, then press Locate -> returns to active Go service.
	app.Post(func() {
		tree := w.project.Get()
		w.toggleServicesConfigType(tree, "go")
		w.upsertProjectRunConfig(tree, goCfg)
		w.launchExecutionNow(tree, goCfg, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
			emit(workspace.GoEvent{Action: "output", Stream: workspace.GoStdout, Output: "worker active\n"})
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-goRelease:
				return nil, nil
			}
		}, nil)
	})
	app.WaitFor("id:services.tree.row.run:go-worker", uiWait)
	app.WaitFor("id:services.tree.row.group:spring-boot", uiWait)
	app.Press("id:services.tree.row.group:spring-boot")
	app.WaitFor("id:services.spring.panel", uiWait)
	app.Press("id:services.locate")
	app.WaitFor("id:services.detail.panel", uiWait)
	var located string
	app.Post(func() { located = w.project.Get().services.selectedNode.GetUntracked() })
	app.Settle()
	if located != servicesRunNodeID(goCfg.ID) {
		t.Fatalf("Locate selected %q, want %q", located, servicesRunNodeID(goCfg.ID))
	}

	// 2. Stop Go service and simulate active HTTP request -> Locate selects HTTP Requests group.
	stopGo()
	app.WaitUntil(uiWait, func() bool {
		var stopped bool
		app.Post(func() {
			rs := w.project.Get().services.runSession(goCfg.ID)
			stopped = rs != nil && !rs.active.GetUntracked()
		})
		app.Settle()
		return stopped
	})
	app.Post(func() {
		tree := w.project.Get()
		tree.http.running.Set(&requestRun{cancel: func() {}})
	})
	app.Press("id:services.locate")
	app.WaitFor("id:services.tree.row.group:http", uiWait)
	app.Post(func() {
		tree := w.project.Get()
		located = tree.services.selectedNode.GetUntracked()
		tree.http.running.Set(nil)
		tree.services.hideExplicitGroup(servicesGroupHTTP)
	})
	app.Settle()
	if located != servicesGroupHTTP {
		t.Fatalf("Locate with active HTTP selected %q, want %q", located, servicesGroupHTTP)
	}

	// 3. P2-1: Unchecking only one Docker type (docker-compose) while docker-image/docker-dockerfile stay managed keeps Docker group;
	// unchecking ALL Docker types hides Docker group and clears stale selection.
	app.Post(func() {
		tree := w.project.Get()
		tree.services.showGroup(servicesGroupDocker)
		tree.services.selectNode(servicesGroupDocker)
		w.removeServiceConfigType(tree, "docker-compose")
	})
	app.WaitFor("id:services.tree.row.group:docker", uiWait)
	app.Post(func() {
		tree := w.project.Get()
		w.removeServiceConfigType(tree, "docker-image")
		w.removeServiceConfigType(tree, "docker-dockerfile")
	})
	app.WaitForGone("id:services.tree.row.group:docker", uiWait)

	// 4. P2-1: Removing spring-boot & go hides both groups, and deleting the last Tomcat clears stale selectedNode -> services.empty.
	app.Post(func() {
		tree := w.project.Get()
		w.removeServiceConfigType(tree, "spring-boot")
		w.removeServiceConfigType(tree, "go")
	})
	app.WaitForGone("id:services.tree.row.group:spring-boot", uiWait)
	app.WaitForGone("id:services.tree.row.group:go", uiWait)

	app.Post(func() { w.addTomcatConfigAndSelect(w.project.Get()) })
	app.WaitFor("id:services.tree.row.group:tomcat", uiWait)
	app.WaitFor("id:services.tomcat.panel", uiWait)
	// Delete the last Tomcat run configuration.
	app.Post(func() {
		tree := w.project.Get()
		cfgs := w.runConfigs(tree)
		cfgs.Items = slices.DeleteFunc(slices.Clone(cfgs.Items), func(c goRunConfig) bool {
			return runConfigEffectiveTypeID(c) == "tomcat"
		})
		w.storeRunConfigs(tree, cfgs)
		tree.services.bumpRevision()
	})
	app.WaitForGone("id:services.tree.row.group:tomcat", uiWait)
	app.WaitFor("id:services.empty", uiWait)
	var finalSel string
	app.Post(func() { finalSel = w.project.Get().services.selectedNode.GetUntracked() })
	app.Settle()
	if finalSel != "" {
		t.Fatalf("stale selectedNode after deleting last Tomcat = %q, want empty", finalSel)
	}
}

func TestServicesSpringBootReadyLatchSurvivesLogRollover(t *testing.T) {
	// P1-1: Once Spring Boot logs startup readiness, pushing >64 KiB of subsequent log output
	// must NOT revert ready back to false or restart the 90ms starting spinner ticker.
	root := t.TempDir()
	writeSearchFixture(t, root, "src/main/resources/application.properties", "server.port=8097\n")

	var w *workbench
	app := startWorkbenchProjectWithHandle(t, root, func(wb *workbench) { w = wb })

	cfg := goRunConfig{ID: "spring-boot:rollover", Name: "RolloverApp", TypeID: "spring-boot"}
	emitCh := make(chan string, 16)
	release := make(chan struct{})
	var closeOnce sync.Once
	stop := func() { closeOnce.Do(func() { close(release) }) }
	defer stop()

	app.Post(func() {
		tree := w.project.Get()
		w.upsertProjectRunConfig(tree, cfg)
		w.launchExecutionNow(tree, cfg, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
			emit(workspace.GoEvent{Action: "output", Stream: workspace.GoStdout, Output: "Starting RolloverApp...\n"})
			for {
				select {
				case chunk := <-emitCh:
					emit(workspace.GoEvent{Action: "output", Stream: workspace.GoStdout, Output: chunk})
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-release:
					return nil, nil
				}
			}
		}, nil)
	})

	app.WaitFor("id:services.tree.row.run:spring-boot:rollover", uiWait)

	// Before startup ready line: starting == true, springReady == false.
	var hasStartingBefore atomic.Bool
	app.WaitUntil(uiWait, func() bool {
		app.Post(func() {
			tree := w.project.Get()
			m := w.buildServiceTreeModel(tree, locales.For(w.cx))
			hasStartingBefore.Store(m.hasStarting)
		})
		return hasStartingBefore.Load()
	})

	// Emit startup ready line -> latches springReady and stops starting spinner.
	emitCh <- "Tomcat started on port 8097 (http) with context path ''\n"
	var latchedReady atomic.Bool
	var hasStartingAfterReady atomic.Bool
	hasStartingAfterReady.Store(true)
	app.WaitUntil(uiWait, func() bool {
		app.Post(func() {
			tree := w.project.Get()
			svc := tree.services
			svc.mu.Lock()
			latchedReady.Store(svc.springReady[cfg.ID])
			svc.mu.Unlock()
			m := w.buildServiceTreeModel(tree, locales.For(w.cx))
			hasStartingAfterReady.Store(m.hasStarting)
		})
		return latchedReady.Load() && !hasStartingAfterReady.Load()
	})

	// Push >80 KiB of ordinary log output to completely roll over the 64 KiB springLiveLogs buffer.
	bigLine := strings.Repeat("INFO processing request payload ", 256) + "\n"
	for range 12 {
		emitCh <- bigLine
	}
	app.WaitFor("id:services-console >> text:INFO processing request payload >> nth=0", uiWait)

	// Confirm the startup line actually rolled out of springLiveLogs while springReady stays latched true.
	var checkMu sync.Mutex
	var logsEvicted, stillReady, stillStarting bool
	var resolvedURL string
	app.WaitUntil(uiWait, func() bool {
		app.Post(func() {
			tree := w.project.Get()
			svc := tree.services
			svc.mu.Lock()
			ev := len(svc.springLiveLogs[cfg.ID]) >= springLiveLogMaxBytes &&
				!strings.Contains(svc.springLiveLogs[cfg.ID], "started on port 8097")
			rd := svc.springReady[cfg.ID]
			u := svc.springResolvedURL[cfg.ID]
			svc.mu.Unlock()
			m := w.buildServiceTreeModel(tree, locales.For(w.cx))
			checkMu.Lock()
			logsEvicted = ev
			stillReady = rd
			stillStarting = m.hasStarting
			resolvedURL = u
			checkMu.Unlock()
		})
		checkMu.Lock()
		done := logsEvicted
		checkMu.Unlock()
		return done
	})
	checkMu.Lock()
	gotReady, gotStarting, gotURL := stillReady, stillStarting, resolvedURL
	checkMu.Unlock()
	if !gotReady {
		t.Fatal("springReady reverted to false after >64 KiB log rollover")
	}
	if gotStarting {
		t.Fatal("hasStarting reverted to true after >64 KiB log rollover")
	}
	if gotURL != "http://localhost:8097" {
		t.Fatalf("resolvedURL after rollover = %q, want http://localhost:8097", gotURL)
	}

	// Verify spinner ticker stays stopped (spinnerPhase does not advance).
	var phase1, phase2 atomic.Int64
	app.Post(func() { phase1.Store(int64(w.project.Get().services.spinnerPhase.GetUntracked())) })
	app.Settle()
	time.Sleep(240 * time.Millisecond)
	app.Post(func() { phase2.Store(int64(w.project.Get().services.spinnerPhase.GetUntracked())) })
	app.Settle()
	if phase2.Load() != phase1.Load() {
		t.Fatalf("spinnerPhase advanced from %d to %d after ready latch", phase1.Load(), phase2.Load())
	}

	// Stopping the session clears springReady.
	stop()
	var clearedOnStop atomic.Bool
	app.WaitUntil(uiWait, func() bool {
		app.Post(func() {
			svc := w.project.Get().services
			svc.mu.Lock()
			clearedOnStop.Store(!svc.springActive[cfg.ID] && !svc.springReady[cfg.ID])
			svc.mu.Unlock()
		})
		return clearedOnStop.Load()
	})
}

func TestServicesSpringBootRerunAndDebugClearStaleMetadata(t *testing.T) {
	// P1-2: Rerunning or debugging a Spring Boot service clears stale live logs, ready latch,
	// resolved URL, and resolved signature so the new session starts cleanly with the spinner.
	root := t.TempDir()
	writeSearchFixture(t, root, "src/main/resources/application.properties", "server.port=8080\n")

	var w *workbench
	app := startWorkbenchProjectWithHandle(t, root, func(wb *workbench) { w = wb })

	cfg := goRunConfig{ID: "spring-boot:rerun-clean", Name: "RerunCleanApp", TypeID: "spring-boot"}

	rel1 := make(chan struct{})
	defer close(rel1)
	app.Post(func() {
		tree := w.project.Get()
		w.upsertProjectRunConfig(tree, cfg)
		w.launchExecutionNow(tree, cfg, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
			emit(workspace.GoEvent{
				Action: "output",
				Stream: workspace.GoStdout,
				Output: "Starting RerunCleanApp with PID 12345\nTomcat started on port 8098 (http)\n",
			})
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-rel1:
				return nil, nil
			}
		}, nil)
	})

	var firstReady atomic.Bool
	app.WaitUntil(uiWait, func() bool {
		app.Post(func() {
			svc := w.project.Get().services
			svc.mu.Lock()
			firstReady.Store(svc.springReady[cfg.ID] && svc.springResolvedURL[cfg.ID] == "http://localhost:8098")
			svc.mu.Unlock()
		})
		return firstReady.Load()
	})

	// Rerun same Spring Boot config without emitting ready yet.
	emit2 := make(chan string, 4)
	rel2 := make(chan struct{})
	defer close(rel2)
	app.Post(func() {
		tree := w.project.Get()
		w.launchExecutionNow(tree, cfg, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
			emit(workspace.GoEvent{Action: "output", Stream: workspace.GoStdout, Output: "Booting fresh rerun...\n"})
			for {
				select {
				case chunk := <-emit2:
					emit(workspace.GoEvent{Action: "output", Stream: workspace.GoStdout, Output: chunk})
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-rel2:
					return nil, nil
				}
			}
		}, nil)
	})

	app.WaitFor("id:services-console >> text:Booting fresh rerun...", uiWait)
	var rerunStateOK atomic.Bool
	app.WaitUntil(uiWait, func() bool {
		app.Post(func() {
			tree := w.project.Get()
			svc := tree.services
			svc.mu.Lock()
			logs := svc.springLiveLogs[cfg.ID]
			ready := svc.springReady[cfg.ID]
			u := svc.springResolvedURL[cfg.ID]
			svc.mu.Unlock()
			m := w.buildServiceTreeModel(tree, locales.For(w.cx))
			rerunStateOK.Store(!ready && m.hasStarting && !strings.Contains(logs, "8098") && !strings.Contains(logs, "12345") && u != "http://localhost:8098")
		})
		return rerunStateOK.Load()
	})

	// Emit ready on port 8099, then attach a Debug session and verify stale metadata clears again.
	emit2 <- "Tomcat started on port 8099 (http)\n"
	var secondReady atomic.Bool
	app.WaitUntil(uiWait, func() bool {
		app.Post(func() {
			svc := w.project.Get().services
			svc.mu.Lock()
			secondReady.Store(svc.springReady[cfg.ID] && svc.springResolvedURL[cfg.ID] == "http://localhost:8099")
			svc.mu.Unlock()
		})
		return secondReady.Load()
	})

	var debugCleared atomic.Bool
	app.Post(func() {
		tree := w.project.Get()
		dbgSess := &goDebugSession{
			config:            cfg,
			executionConsole:  newExecutionConsole(w.cx),
			managedInServices: true,
			active:            core.NewSignal(w.cx, true),
			stopping:          core.NewSignal(w.cx, false),
			status:            core.NewSignal(w.cx, "Debugging"),
			consoleTab:        core.NewSignal(w.cx, true),
			pinned:            core.NewSignal(w.cx, false),
		}
		tree.services.attachDebugSession(dbgSess)
		svc := tree.services
		svc.mu.Lock()
		debugCleared.Store(!svc.springReady[cfg.ID] && svc.springLiveLogs[cfg.ID] == "" && svc.springResolvedURL[cfg.ID] == "" && svc.springResolvedSig[cfg.ID] == "")
		svc.mu.Unlock()
	})
	app.WaitUntil(uiWait, debugCleared.Load)
}

func TestServicesNewTabDashboardFallbackNonSpringProject(t *testing.T) {
	// P1-3: Clicking New Tab -> Dashboard in a non-Spring project must stay on the active group
	// or resolve its parent/first available group, never hardcoding group:spring-boot.
	root := t.TempDir()
	writeSearchFixture(t, root, "main.go", "package main\nfunc main() {}\n")

	var w *workbench
	app := startWorkbenchProjectWithHandle(t, root, func(wb *workbench) { w = wb })

	goCfg := goRunConfig{
		ID:     "go-worker-dash",
		Name:   "WorkerService",
		TypeID: "go",
		Task:   workspace.GoTask{Kind: workspace.GoRun},
	}

	app.Post(func() {
		tree := w.project.Get()
		w.toggleServicesConfigType(tree, "go")
		w.upsertProjectRunConfig(tree, goCfg)
		tree.services.expandGroup("group:go")
		tree.services.showGroup(servicesGroupHTTP)
		w.runAction(servicesToolID)
	})
	app.WaitFor("id:services.tree.row.group:go", uiWait)
	app.WaitFor("id:services.tree.row.run:go-worker-dash", uiWait)
	app.WaitFor("id:services.tree.row.group:http", uiWait)

	// (a) Selecting a child row -> New Tab -> Dashboard navigates to its parent group:go.
	app.Post(func() {
		tree := w.project.Get()
		tree.services.showDashboard.Set(false)
		w.selectServiceNode(tree, servicesRunNodeID(goCfg.ID))
	})
	app.Press("id:services.new-tab")
	app.WaitFor("id:workbench-menu >> text:Dashboard", uiWait)
	app.Press("id:workbench-menu >> text:Dashboard")
	var dashA atomic.Bool
	app.WaitUntil(uiWait, func() bool {
		app.Post(func() {
			svc := w.project.Get().services
			dashA.Store(svc.showDashboard.GetUntracked() && svc.selectedNode.GetUntracked() == "group:go")
		})
		return dashA.Load()
	})

	// (b) Already on non-first group (group:http) with showDashboard=false -> New Tab -> Dashboard keeps group:http selected.
	app.Post(func() {
		tree := w.project.Get()
		tree.services.showDashboard.Set(false)
		w.selectServiceNode(tree, servicesGroupHTTP)
	})
	app.Press("id:services.new-tab")
	app.WaitFor("id:workbench-menu >> text:Dashboard", uiWait)
	app.Press("id:workbench-menu >> text:Dashboard")
	var dashB atomic.Bool
	app.WaitUntil(uiWait, func() bool {
		app.Post(func() {
			svc := w.project.Get().services
			dashB.Store(svc.showDashboard.GetUntracked() && svc.selectedNode.GetUntracked() == servicesGroupHTTP)
		})
		return dashB.Load()
	})

	// (c) Empty selection -> New Tab -> Dashboard selects allGroupIDs[0] (group:go), never group:spring-boot.
	app.Post(func() {
		svc := w.project.Get().services
		svc.showDashboard.Set(false)
		svc.selectedNode.Set("")
	})
	app.Press("id:services.new-tab")
	app.WaitFor("id:workbench-menu >> text:Dashboard", uiWait)
	app.Press("id:workbench-menu >> text:Dashboard")
	var dashC atomic.Bool
	app.WaitUntil(uiWait, func() bool {
		app.Post(func() {
			svc := w.project.Get().services
			dashC.Store(svc.showDashboard.GetUntracked() && svc.selectedNode.GetUntracked() == "group:go")
		})
		return dashC.Load()
	})
	if app.Exists("id:services.tree.row.group:spring-boot") {
		t.Fatal("non-Spring project must not create or select group:spring-boot")
	}
}
