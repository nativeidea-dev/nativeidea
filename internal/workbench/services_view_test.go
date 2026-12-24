package workbench

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func TestServicesTogglePreservesActiveSelection(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "src/main/resources/application.properties", "server.port=8092\n")

	var w *workbench
	app := startWorkbenchProjectWithHandle(t, root, func(wb *workbench) { w = wb })

	// Open Services (⌘8 / toolwindow.services) and select Tomcat group.
	app.Post(func() { w.runAction(servicesToolID) })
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
