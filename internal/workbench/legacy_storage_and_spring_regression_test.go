package workbench

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/docking"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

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

		// 2. Seed legacy storage.json entries (endpointsViewOptions, httpEnvironments, and saved endpoints dock layout).
		legacyLayout := docking.Default()
		legacyLayout.Visible[docking.RightTop] = "endpoints"
		legacyLayout.Maximized = "endpoints"
		legacyLayout.Buttons = map[string]bool{"endpoints": true, notificationsPane: true}
		legacyLayout.Placements = map[string]docking.Slot{"endpoints": docking.RightTop}
		legacyLayout.Orders = map[string]int{"endpoints": 1}
		legacyLayout.ViewModes = map[string]docking.ViewMode{"endpoints": docking.DockPinned}
		legacyLayout.MaximizedWindows = map[string]bool{"endpoints": true}
		sessions := map[string]editorSession{
			root: {Docks: &legacyLayout},
		}
		if rawSessions, err := json.Marshal(sessions); err == nil {
			_ = cx.Storage().SetItem("editorSessions", string(rawSessions))
		}
		_ = cx.Storage().SetItem("endpointsViewOptions", `{"GroupBy":"module","ShowDetails":true}`)
		_ = cx.Storage().SetItem("httpEnvironments", `{"requests.http":"dev"}`)

		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1280, 760))
	waitProjectOpen(t, app, w)

	// Verify ZERO Endpoints tool window, stripe button, or lingering endpoints layout state.
	if app.Exists("id:endpoints.toggle") || app.Exists("id:endpoints-tool-window") {
		t.Fatal("legacy storage must not recreate Endpoints stripe button or tool window")
	}
	var scrubbed bool
	app.Post(func() {
		layout := w.project.Get().docks.layout.Get()
		_, hasBtn := layout.Buttons["endpoints"]
		_, hasPlace := layout.Placements["endpoints"]
		_, hasOrder := layout.Orders["endpoints"]
		_, hasMode := layout.ViewModes["endpoints"]
		_, hasMax := layout.MaximizedWindows["endpoints"]
		scrubbed = layout.Visible[docking.RightTop] != "endpoints" &&
			layout.Maximized != "endpoints" &&
			!hasBtn && !hasPlace && !hasOrder && !hasMode && !hasMax
	})
	app.Settle()
	if !scrubbed {
		t.Fatal("legacy endpoints dock layout state was not scrubbed on restore")
	}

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
