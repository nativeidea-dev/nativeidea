package workbench

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/docking"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func marshalPersistedEnvelope(t *testing.T, value any) string {
	t.Helper()
	raw, err := json.Marshal(struct {
		Version int `json:"version"`
		Value   any `json:"value"`
	}{
		Version: 0,
		Value:   value,
	})
	if err != nil {
		t.Fatalf("marshal persisted envelope: %v", err)
	}
	return string(raw)
}

func makeLegacyEndpointsDockLayout(rightWidth float32) docking.Layout {
	layout := docking.Default()
	layout.Sizes[docking.Right] = rightWidth
	layout.Visible[docking.RightTop] = "endpoints"
	layout.Maximized = "endpoints"
	layout.Buttons = map[string]bool{"endpoints": true, notificationsPane: true}
	layout.Placements = map[string]docking.Slot{"endpoints": docking.RightTop}
	layout.Orders = map[string]int{"endpoints": 1}
	layout.ViewModes = map[string]docking.ViewMode{"endpoints": docking.DockPinned}
	layout.WindowSizes = map[string][docking.SideCount]float32{"endpoints": {240, rightWidth, 280}}
	layout.MaximizedWindows = map[string]bool{"endpoints": true}
	return layout
}

func assertEndpointsScrubbedFromLayout(t *testing.T, label string, layout docking.Layout, wantRightWidth float32) {
	t.Helper()
	if layout.Sizes[docking.Right] != wantRightWidth {
		t.Fatalf("%s: right dock width = %v, want sentinel %v (proves persisted layout decoded and restored)", label, layout.Sizes[docking.Right], wantRightWidth)
	}
	for slot, vis := range layout.Visible {
		if vis == "endpoints" {
			t.Fatalf("%s: slot %d still references removed endpoints pane", label, slot)
		}
	}
	if layout.Maximized == "endpoints" {
		t.Fatalf("%s: Maximized still references removed endpoints pane", label)
	}
	if _, ok := layout.Buttons["endpoints"]; ok {
		t.Fatalf("%s: Buttons still contains removed endpoints key", label)
	}
	if _, ok := layout.Placements["endpoints"]; ok {
		t.Fatalf("%s: Placements still contains removed endpoints key", label)
	}
	if _, ok := layout.Orders["endpoints"]; ok {
		t.Fatalf("%s: Orders still contains removed endpoints key", label)
	}
	if _, ok := layout.ViewModes["endpoints"]; ok {
		t.Fatalf("%s: ViewModes still contains removed endpoints key", label)
	}
	if _, ok := layout.WindowSizes["endpoints"]; ok {
		t.Fatalf("%s: WindowSizes still contains removed endpoints key", label)
	}
	if _, ok := layout.MaximizedWindows["endpoints"]; ok {
		t.Fatalf("%s: MaximizedWindows still contains removed endpoints key", label)
	}
}

func TestLegacyStorageAndSpringBootServicesGutterRegression(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "pom.xml", `<project>
  <modelVersion>4.0.0</modelVersion>
  <groupId>com.example</groupId>
  <artifactId>demo-service</artifactId>
  <version>1.0.0</version>
  <dependencies>
    <dependency>
      <groupId>org.springframework.boot</groupId>
      <artifactId>spring-boot-starter-web</artifactId>
      <version>3.2.5</version>
    </dependency>
  </dependencies>
</project>
`)
	writeSearchFixture(t, root, "src/main/resources/application.properties", "server.port=8092\nserver.servlet.context-path=/shop\n")
	writeSearchFixture(t, root, "src/main/java/com/example/DemoApplication.java", `package com.example;

import org.springframework.boot.SpringApplication;
import org.springframework.boot.autoconfigure.SpringBootApplication;

@SpringBootApplication
public class DemoApplication {
    public static void main(String[] args) {
        SpringApplication.run(DemoApplication.class, args);
    }
}
`)
	writeSearchFixture(t, root, "src/main/java/com/example/OrderApi.java", `package com.example;

public interface OrderApi {
    String findOrder(String id);
}
`)
	writeSearchFixture(t, root, "src/main/java/com/example/OrderServiceImpl.java", `package com.example;

import org.springframework.stereotype.Service;

@Service
public class OrderServiceImpl implements OrderApi {
    @Override
    public String findOrder(String id) {
        return id;
    }
}
`)
	writeSearchFixture(t, root, "src/main/java/com/example/OrderController.java", `package com.example;

import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController
public class OrderController {
    @GetMapping("/api/orders")
    public String listOrders() {
        return "ok";
    }
}
`)
	writeSearchFixture(t, root, "requests.http", "### Sample\nGET http://localhost:8092/shop/api/orders\n")

	var w *workbench
	var dataDir string
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")

		// 1. Seed legacy on-disk http-history directory for this project.
		dataDir = cx.DataDir()
		sum := sha256.Sum256([]byte(root))
		legacyHistDir := filepath.Join(dataDir, "http-history", fmt.Sprintf("%x", sum))
		if err := os.MkdirAll(legacyHistDir, 0o700); err != nil {
			t.Errorf("mkdir legacy http-history: %v", err)
		}
		legacyEntry := `{"Entry":{"ID":"20260101000000000001-AAAA","Path":"requests.http","Label":"Legacy Ping","Method":"GET","Code":200}}`
		if err := os.WriteFile(filepath.Join(legacyHistDir, "20260101000000000001-AAAA.json"), []byte(legacyEntry), 0o600); err != nil {
			t.Errorf("write legacy http-history entry: %v", err)
		}

		// 2. Seed legacy storage.json entries wrapped in core.Persisted {"version":0,"value":...} envelopes.
		sessionLayout := makeLegacyEndpointsDockLayout(333)
		sessions := map[string]editorSession{
			root: {Docks: &sessionLayout},
		}
		if err := cx.Storage().SetItem("editorSessions", marshalPersistedEnvelope(t, sessions)); err != nil {
			t.Errorf("seed editorSessions: %v", err)
		}

		savedLayouts := savedDockLayouts{
			Active: "Legacy Endpoints",
			Items: []namedDockLayout{
				{Name: "Legacy Endpoints", Layout: makeLegacyEndpointsDockLayout(377)},
			},
		}
		if err := cx.Storage().SetItem("toolWindowLayouts", marshalPersistedEnvelope(t, savedLayouts)); err != nil {
			t.Errorf("seed toolWindowLayouts: %v", err)
		}

		legacyRunPrefs := defaultRunSettings()
		legacyRunPrefs.Global.ServicesConfigTypes = []string{"spring-boot", "http", "docker-compose", "tomcat"}
		if err := cx.Storage().SetItem("run.preferences.v1", marshalPersistedEnvelope(t, legacyRunPrefs)); err != nil {
			t.Errorf("seed run.preferences.v1: %v", err)
		}

		legacyKeymap := map[string]string{
			"http.runRequest":      "mod+enter",
			"navigate.urlMapping":  "mod+shift+\\",
			"toolwindow.endpoints": "mod+9",
		}
		if err := cx.Storage().SetItem("keymap", marshalPersistedEnvelope(t, legacyKeymap)); err != nil {
			t.Errorf("seed keymap: %v", err)
		}

		// Unregistered legacy keys from older installs must be safely ignored.
		_ = cx.Storage().SetItem("endpointsViewOptions", `{"version":0,"value":{"GroupBy":"module","ShowDetails":true}}`)
		_ = cx.Storage().SetItem("httpEnvironments", `{"version":0,"value":{"requests.http":"dev"}}`)

		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1280, 760))
	waitProjectOpen(t, app, w)

	// Verify persisted stores decoded cleanly (no silent fallback to empty defaults).
	var (
		sessionsErr, layoutsErr, runPrefsErr, keymapErr error
		restoredSessionLayout                           docking.Layout
		restoredNamedLayout                             docking.Layout
		serviceTypes                                    []string
	)
	app.Post(func() {
		sessionsErr = w.sessions.Err()
		layoutsErr = w.dockLayouts.Err()
		runPrefsErr = w.runPreferences.Err()
		keymapErr = w.keymap.Err()
		restoredSessionLayout = w.project.Get().docks.layout.Get()
		serviceTypes = w.servicesConfigTypes(w.project.Get())
	})
	app.Settle()

	if sessionsErr != nil {
		t.Fatalf("editorSessions failed to decode persisted envelope: %v", sessionsErr)
	}
	if layoutsErr != nil {
		t.Fatalf("toolWindowLayouts failed to decode persisted envelope: %v", layoutsErr)
	}
	if runPrefsErr != nil {
		t.Fatalf("run.preferences.v1 failed to decode persisted envelope: %v", runPrefsErr)
	}
	if keymapErr != nil {
		t.Fatalf("keymap failed to decode persisted envelope: %v", keymapErr)
	}

	// Verify ZERO Endpoints tool window or stripe button, and sentinel right width 333 proves session layout restored.
	if app.Exists("id:endpoints.toggle") || app.Exists("id:endpoints-tool-window") {
		t.Fatal("legacy storage must not recreate Endpoints stripe button or tool window")
	}
	assertEndpointsScrubbedFromLayout(t, "editorSessions restore", restoredSessionLayout, 333)

	// Verify restoring a saved toolWindowLayout containing legacy "endpoints" restores sentinel width 377 and scrubs endpoints.
	app.Post(func() {
		w.restoreDockLayout("Legacy Endpoints")
		restoredNamedLayout = w.project.Get().docks.layout.Get()
	})
	app.Settle()
	assertEndpointsScrubbedFromLayout(t, "toolWindowLayouts restore", restoredNamedLayout, 377)
	if app.Exists("id:endpoints.toggle") || app.Exists("id:endpoints-tool-window") {
		t.Fatal("restoring legacy saved tool window layout must not recreate Endpoints stripe button or tool window")
	}

	// Verify legacy "http" entry in run.preferences.v1 ServicesConfigTypes is filtered out while valid types remain.
	if slices.Contains(serviceTypes, "http") {
		t.Fatalf("legacy http type leaked into servicesConfigTypes: %v", serviceTypes)
	}
	for _, want := range []string{"spring-boot", "docker-compose", "tomcat"} {
		if !slices.Contains(serviceTypes, want) {
			t.Fatalf("servicesConfigTypes = %v, missing preserved type %q", serviceTypes, want)
		}
	}

	// Verify removed legacy keymap overrides do not inflate Settings > Keymap modified count badge.
	settings := openSettingsPage(t, app, "Keymap")
	if settings.Exists("id:settings.keymap.modifiedCount") {
		t.Fatalf("removed legacy keymap entries inflated modifiedCount badge: %q", settings.Find("id:settings.keymap.modifiedCount").Text)
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	// Verify removed actions are completely absent from action catalog.
	var removedActionFound string
	app.Post(func() {
		forbidden := map[string]bool{
			"toolwindow.endpoints":   true,
			"navigate.urlMapping":    true,
			"http.showToolWindow":    true,
			"http.newRequest":        true,
			"http.newProjectRequest": true,
			"http.runRequest":        true,
			"http.runAll":            true,
			"http.copyAsCurl":        true,
		}
		for _, a := range w.actions {
			if forbidden[a.id] {
				removedActionFound = a.id
				break
			}
		}
	})
	app.Settle()
	if removedActionFound != "" {
		t.Fatalf("removed action %q still registered in workbench action catalog", removedActionFound)
	}

	// Open Services tool window: legacy http-history on disk must produce ZERO HTTP Requests group,
	// and Spring Boot dashboard keeps Start/Debug/Stop + Open in Browser with ZERO Open in HTTP Client.
	cfg := goRunConfig{ID: "spring-boot:demo", Name: "DemoApplication", TypeID: "spring-boot"}
	app.Post(func() {
		tree := w.project.Get()
		w.upsertProjectRunConfig(tree, cfg)
		w.runAction(servicesToolID)
		w.selectServiceNode(tree, servicesGroupSpring)
	})
	app.WaitFor("id:services-tool-window", uiWait)
	app.WaitFor("id:services.tree.row.group:spring-boot", uiWait)
	app.WaitFor("id:services.spring.panel", uiWait)
	app.WaitFor("id:services.spring.row.spring-boot:demo >> text:http://localhost:8092/shop", uiWait)
	app.WaitFor("id:services.spring.open-browser.spring-boot:demo", uiWait)
	app.WaitFor("id:services.dashboard.start-all", uiWait)
	app.WaitFor("id:services.dashboard.debug-all", uiWait)
	app.WaitFor("id:services.dashboard.stop-all", uiWait)

	for _, forbidden := range []string{
		"id:services.tree.row.group:http",
		"id:services.spring.open-http.spring-boot:demo",
		"id:services.spring.open-http.spring-default",
	} {
		if app.Exists(forbidden) {
			t.Fatalf("removed HTTP Client UI element %q must not appear in Services", forbidden)
		}
	}

	// Verify + Add Service menu has NO "HTTP Request" item.
	app.Press("id:services.add")
	app.WaitFor("id:workbench-menu", uiWait)
	if app.Exists("id:workbench-menu >> text:HTTP Request") {
		t.Fatal("Services + Add Service menu must not contain HTTP Request")
	}
	app.Key("Escape")
	app.WaitForGone("id:workbench-menu", uiWait)

	// Start & Stop Spring Boot service from Services works cleanly.
	release := make(chan struct{})
	var closeOnce sync.Once
	stopSession := func() { closeOnce.Do(func() { close(release) }) }
	defer stopSession()

	app.Post(func() {
		tree := w.project.Get()
		w.launchExecutionNow(tree, cfg, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
			emit(workspace.GoEvent{
				Action: "output",
				Stream: workspace.GoStdout,
				Output: "Tomcat started on port 8092 (http) with context path '/shop'\n",
			})
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-release:
				return nil, nil
			}
		}, nil)
	})
	app.WaitFor("id:services-console >> text:Tomcat started on port 8092", uiWait)
	app.WaitUntil(uiWait, func() bool { return !app.Find("id:services.detail.stop").Props.Disabled })
	stopSession()
	app.WaitUntil(uiWait, func() bool { return app.Find("id:services.detail.stop").Props.Disabled })

	// Opening a .http file still opens cleanly in the generic editor with zero HTTP Client toolbar.
	app.Post(func() {
		w.openFile(w.project.Get().root, "requests.http", false)
	})
	app.WaitFor("id:editor-text >> text:http://localhost:8092/shop/api/orders", uiWait)
	if app.Exists("id:http-toolbar") {
		t.Fatal("opening .http file must not show removed HTTP Client toolbar")
	}

	// @SpringBootApplication run gutter icon works cleanly in DemoApplication.java.
	app.Post(func() {
		w.openFile(w.project.Get().root, "src/main/java/com/example/DemoApplication.java", false)
	})
	app.WaitFor("id:editor-text >> text:@SpringBootApplication", uiWait)
	app.Advance(250 * time.Millisecond)
	app.WaitFor("id:editor-gutter-icon >> nth=0", uiWait)

	// Java interface implementation gutter icons work cleanly in OrderApi.java and OrderServiceImpl.java.
	app.Post(func() {
		w.openFile(w.project.Get().root, "src/main/java/com/example/OrderApi.java", false)
	})
	app.WaitFor("id:editor-text >> text:interface OrderApi", uiWait)
	app.Advance(250 * time.Millisecond)
	app.WaitFor("id:editor-gutter-icon >> nth=0", uiWait)

	app.Post(func() {
		w.openFile(w.project.Get().root, "src/main/java/com/example/OrderServiceImpl.java", false)
	})
	app.WaitFor("id:editor-text >> text:implements OrderApi", uiWait)
	app.Advance(250 * time.Millisecond)
	app.WaitFor("id:editor-gutter-icon >> nth=0", uiWait)
}
