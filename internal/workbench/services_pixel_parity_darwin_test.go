//go:build darwin

package workbench

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/docking"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func TestNativeServicesPixelParityStoppedAndRunning(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires a native macOS test window")
	}

	outDir := os.Getenv("NATIVEIDEA_SERVICES_CAPTURE_DIR")
	realProject := os.Getenv("NATIVEIDEA_SERVICES_CAPTURE_PROJECT")

	root := realProject
	isRealProject := root != ""
	if !isRealProject {
		root = t.TempDir()
		writeSearchFixture(t, root, "src/main/java/com/example/demo/DemoApplication.java", `package com.example.demo;

import org.springframework.boot.SpringApplication;
import org.springframework.boot.autoconfigure.SpringBootApplication;

@SpringBootApplication
public class DemoApplication {
    public static void main(String[] args) {
        SpringApplication.run(DemoApplication.class, args);
    }
}
`)
		writeSearchFixture(t, root, "src/main/resources/application.properties", "server.port=8080\n")
	}

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("zh-Hans")
		w = newWorkbench(cx)
		w.storeSetting(w.appearance.Set(islandsDark))
		// Strictly read-only: open project using in-memory test storage without writing any project files.
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Size(1280, 760))

	app.WaitFor("id:project-pane", uiWait)

	cfg := goRunConfig{
		ID:     "spring-boot:demo",
		Name:   "DemoApplication",
		TypeID: "spring-boot",
	}

	if !isRealProject {
		app.Post(func() {
			tree := w.project.Get()
			w.upsertProjectRunConfig(tree, cfg)
		})
	}

	app.Post(func() {
		tree := w.project.Get()
		// Make bottom dock comfortably sized so Services tool window is clear and prominent.
		if tree.docks != nil {
			tree.docks.resizeSide(docking.Bottom, 360)
		}
		w.runAction(servicesToolID)
	})

	app.WaitFor("id:services-tool-window", uiWait)
	app.WaitFor("id:services.tree", uiWait)
	app.WaitFor("id:services.tree.row.group:spring-boot", uiWait)

	// Wait for discovered or configured Spring Boot row to appear and be selected.
	var activeCfgMu sync.Mutex
	var activeCfg goRunConfig
	var ready atomic.Bool
	app.WaitUntil(uiWait, func() bool {
		if ready.Load() {
			return true
		}
		app.Post(func() {
			tree := w.project.Get()
			items := w.springBootServicesList(tree)
			if len(items) == 0 {
				return
			}
			first := items[0]
			var chosen goRunConfig
			if c, ok := w.findRunConfigByID(tree, first.ConfigID); ok {
				chosen = c
			} else {
				chosen = goRunConfig{ID: first.ConfigID, Name: first.Name, TypeID: "spring-boot"}
			}
			activeCfgMu.Lock()
			activeCfg = chosen
			activeCfgMu.Unlock()
			w.selectServiceNode(tree, servicesRunNodeID(first.ConfigID))
			tree.services.treeFocused.Set(true)
			tree.services.treeRef.Focus()
			ready.Store(true)
		})
		return ready.Load()
	})

	app.WaitFor("id:services.detail.panel", uiWait)
	app.WaitFor("id:services.detail.run", uiWait)
	app.WaitFor("id:services.detail.debug", uiWait)
	app.WaitFor("id:services.detail.stop", uiWait)
	app.WaitFor("id:services.new-tab", uiWait)
	app.WaitFor(`id:services.detail.empty >> text:"启动/停止所选配置"`, uiWait)

	// Verify stopped state hides running-only controls.
	for _, hidden := range []string{
		"id:services.detail.tab.console",
		"id:services.detail.thread-dump",
		"id:services.detail.exit",
		"id:services.detail.profiler",
		"id:services.detail.more",
		"id:services.detail.baseurl",
		"id:services.perf.toggle",
		"id:services-console.vtoolbar",
	} {
		if app.Exists(hidden) {
			t.Fatalf("stopped Services detail must hide %q", hidden)
		}
	}

	mainWinTitle := func() string {
		ordered, _ := inspectAppKitWindows(t)
		for _, win := range ordered {
			if win.visible && win.parent == 0 && win.title != "" {
				return win.title
			}
		}
		for _, win := range ordered {
			if win.visible && win.parent == 0 {
				return win.title
			}
		}
		return ""
	}
	captureTo := func(filename string) {
		if outDir == "" {
			return
		}
		app.Settle()
		time.Sleep(240 * time.Millisecond)
		captureWindowWithOverlaysPNG(t, mainWinTitle(), filepath.Join(outDir, filename))
	}

	// 1. Capture Stopped state.
	captureTo("services-verify-stopped.png")

	// 1b. Capture Spring Boot Group Dashboard state (matches IDEA's group checklist + right options column).
	app.Post(func() {
		tree := w.project.Get()
		tree.services.expandGroup(servicesGroupSpring)
		w.selectServiceNode(tree, servicesGroupSpring)
	})
	app.WaitFor("id:services.spring.panel", uiWait)
	app.WaitFor("id:services.dashboard.show-new-configs", uiWait)
	captureTo("services-verify-dashboard.png")

	// 1b-narrow. Verify & capture 800x560 narrow group dashboard layout (long names ellipsize cleanly, URL + actions stay inside panel).
	app.Resize(800, 560)
	app.Settle()
	captureTo("services-verify-dashboard-narrow-800x560.png")
	app.Resize(1280, 760)
	app.Settle()

	// 1c. Capture HTTP Request tree & detail state (verifying single HTTP method, NO duplicate "POST POST").
	var httpSampleID string
	app.Post(func() {
		tree := w.project.Get()
		req := workspace.HTTPRequest{
			Method:  "POST",
			URL:     "http://localhost:8080/api/v1/orders",
			Headers: []workspace.HTTPHeader{{Name: "Content-Type", Value: "application/json"}},
			Body:    `{"item":"book","qty":2}`,
		}
		resp := workspace.HTTPResponse{
			StatusCode: 200,
			Status:     "200 OK",
			Protocol:   "HTTP/1.1",
			Headers:    []workspace.HTTPHeader{{Name: "Content-Type", Value: "application/json"}},
			Body:       `{"id":42,"status":"CREATED"}`,
			Size:       28,
			Elapsed:    14 * time.Millisecond,
		}
		// Simulate the exact label shape produced by runHTTPRequests ("POST /api/v1/orders").
		ex := workspace.NewHTTPExchange("requests.http", "POST /api/v1/orders", 1, req, resp, nil)
		httpSampleID = ex.Entry.ID
		tree.http.add(&httpExchange{HTTPExchange: ex, formatted: resp.FormattedBody()})
		tree.services.showGroup(servicesGroupHTTP)
		tree.services.selectNode(servicesHTTPPrefix + httpSampleID)
	})
	app.WaitFor("id:services.http.detail.panel", uiWait)
	app.WaitFor(`id:services.http.toolbar >> text:"POST"`, uiWait)
	app.WaitFor(`id:services.http.toolbar >> text:"/api/v1/orders"`, uiWait)
	if app.Find("id:services.http.detail.method").Text != "POST" {
		t.Fatalf("http detail method = %q, want POST", app.Find("id:services.http.detail.method").Text)
	}
	if app.Find("id:services.http.detail.target").Text != "/api/v1/orders" {
		t.Fatalf("http detail target = %q, want /api/v1/orders", app.Find("id:services.http.detail.target").Text)
	}
	if app.Exists("id:services.tree.row.http:" + httpSampleID + " >> text:POST POST") {
		t.Fatal("HTTP tree row rendered duplicate POST POST method")
	}
	captureTo("services-verify-http.png")

	// Clean up synthetic HTTP entry before running Spring Boot session capture.
	app.Post(func() {
		tree := w.project.Get()
		tree.http.entries.Set(nil)
		tree.http.active.Set(nil)
		tree.http.selected.Set("")
		tree.services.hideExplicitGroup(servicesGroupHTTP)
		activeCfgMu.Lock()
		cid := activeCfg.ID
		activeCfgMu.Unlock()
		w.selectServiceNode(tree, servicesRunNodeID(cid))
	})
	app.WaitFor("id:services.detail.panel", uiWait)

	// 2. Launch synthetic in-memory running/starting session (never spawns real JVM or touches disk).
	release := make(chan struct{})
	var closeOnce sync.Once
	stopSession := func() { closeOnce.Do(func() { close(release) }) }
	defer stopSession()

	sampleLogs := strings.Join([]string{
		"2026-12-25 13:45:01.102  INFO 48210 --- [main] c.e.demo.DemoApplication                 : Starting DemoApplication using Java 21.0.4 on localhost with PID 48210",
		"2026-12-25 13:45:01.105  INFO 48210 --- [main] c.e.demo.DemoApplication                 : The following 1 profile is active: \"dev\"",
		"2026-12-25 13:45:01.640  INFO 48210 --- [main] o.s.b.w.embedded.tomcat.TomcatWebServer  : Tomcat initialized with port 8080 (http)",
		"2026-12-25 13:45:01.652  INFO 48210 --- [main] o.apache.catalina.core.StandardService   : Starting service [Tomcat]",
		"2026-12-25 13:45:01.653  INFO 48210 --- [main] o.apache.catalina.core.StandardEngine    : Starting Servlet engine: [Apache Tomcat/10.1.30]",
		"2026-12-25 13:45:01.724  INFO 48210 --- [main] o.a.c.c.C.[Tomcat].[localhost].[/]       : Initializing Spring embedded WebApplicationContext",
		"2026-12-25 13:45:01.725  INFO 48210 --- [main] w.s.c.ServletWebServerApplicationContext : Root WebApplicationContext: initialization completed in 598 ms",
		"Parsed mapper file: 'file [/workspace/demo/target/classes/com/example/demo/mapper/OrderMapper.xml]'",
		"Parsed mapper file: 'file [/workspace/demo/target/classes/com/example/demo/mapper/UserMapper.xml]'",
		"Parsed mapper file: 'file [/workspace/demo/target/classes/com/example/demo/mapper/ProductMapper.xml]'",
		"Parsed mapper file: 'file [/workspace/demo/target/classes/com/example/demo/mapper/InventoryMapper.xml]'",
		"Parsed mapper file: 'file [/workspace/demo/target/classes/com/example/demo/mapper/PaymentMapper.xml]'",
		"Parsed mapper file: 'file [/workspace/demo/target/classes/com/example/demo/mapper/ShippingMapper.xml]'",
		"Parsed mapper file: 'file [/workspace/demo/target/classes/com/example/demo/mapper/AuditLogMapper.xml]'",
		"Parsed mapper file: 'file [/workspace/demo/target/classes/com/example/demo/mapper/ConfigMapper.xml]'",
		"Parsed mapper file: 'file [/workspace/demo/target/classes/com/example/demo/mapper/NotificationMapper.xml]'",
		"Parsed mapper file: 'file [/workspace/demo/target/classes/com/example/demo/mapper/ReportMapper.xml]'",
	}, "\n") + "\n"

	app.Post(func() {
		tree := w.project.Get()
		activeCfgMu.Lock()
		launchCfg := activeCfg
		activeCfgMu.Unlock()
		w.launchExecutionNow(tree, launchCfg, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
			emit(workspace.GoEvent{Action: "pid", PID: 48210, Stream: workspace.GoSystem})
			emit(workspace.GoEvent{Action: "output", Stream: workspace.GoStdout, Output: sampleLogs})
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-release:
				return nil, nil
			}
		}, nil)
		// Simulate console focus (unfocused tree selection pill in neutral dark gray).
		tree.services.treeFocused.Set(false)
	})

	app.WaitFor("id:services.detail.tab.console", uiWait)
	app.WaitFor("id:services.detail.tab.beans", uiWait)
	app.WaitFor("id:services.detail.tab.health", uiWait)
	app.WaitFor("id:services.detail.tab.mappings", uiWait)
	app.WaitFor("id:services.detail.tab.env", uiWait)
	app.WaitFor("id:services.detail.thread-dump", uiWait)
	app.WaitFor("id:services.detail.exit", uiWait)
	app.WaitFor("id:services.detail.profiler", uiWait)
	app.WaitFor("id:services.detail.more", uiWait)
	app.WaitFor("id:services.perf.toggle", uiWait)
	app.WaitFor("id:services-console.vtoolbar", uiWait)
	app.WaitFor("id:services-console.export", uiWait)

	if app.Exists("id:services.detail.baseurl") {
		t.Fatal("running Services detail top toolbar must not display baseurl pill")
	}

	// Verify spatial ordering: Console < Vertical Perf Strip < Far-Right Vertical Console Toolbar, all inside window.
	winB := app.Find("id:services-tool-window").Bounds()
	consoleB := app.Find("id:services-console").Bounds()
	perfStripB := app.Find("id:services.perf.toggle").Bounds()
	vbarB := app.Find("id:services-console.vtoolbar").Bounds()
	if !(consoleB.Origin.X+consoleB.Size.Width <= perfStripB.Origin.X+1 && perfStripB.Origin.X+perfStripB.Size.Width <= vbarB.Origin.X+1) {
		t.Fatalf("expected left-to-right order Console -> PerfStrip -> ConsoleVToolbar, got console=%+v perfStrip=%+v vbar=%+v",
			consoleB, perfStripB, vbarB)
	}
	if vbarB.Origin.X+vbarB.Size.Width > winB.Origin.X+winB.Size.Width+1 {
		t.Fatalf("far-right vertical console toolbar clipped past window right edge: vbar=%+v win=%+v", vbarB, winB)
	}

	// 2. Capture Running state.
	captureTo("services-verify-running.png")

	// 3. Seed realistic live Performance samples, expand `< 性能` drawer, verify ordering & capture!
	app.Post(func() {
		tree := w.project.Get()
		activeCfgMu.Lock()
		perfCfgID := activeCfg.ID
		activeCfgMu.Unlock()
		perf := tree.services.performanceState(w.cx, perfCfgID)
		perf.paused.Set(true) // pause live polling while showing deterministic chart curves
		now := time.Now()
		var samples []workspace.ProcessMetricSample
		for i := range 24 {
			samples = append(samples, workspace.ProcessMetricSample{
				Timestamp:   now.Add(time.Duration(i-24) * time.Second),
				CPUPercent:  18.0 + float64((i*7)%23),
				HeapUsedMB:  142.0 + float64(i)*2.4,
				HeapMaxMB:   512.0,
				RSSMB:       298.0 + float64(i)*1.8,
				ThreadCount: 28 + (i % 6),
				Source:      "actuator",
			})
		}
		perf.samples.Set(samples)
		perf.open.Set(true)
	})
	app.WaitFor("id:services.perf.drawer", uiWait)
	app.WaitFor("id:services.perf.cpu.canvas", uiWait)
	app.WaitFor("id:services.perf.memory.canvas", uiWait)
	app.WaitFor("id:services.perf.threads.canvas", uiWait)

	drawerB := app.Find("id:services.perf.drawer").Bounds()
	perfStripOpenB := app.Find("id:services.perf.toggle").Bounds()
	vbarOpenB := app.Find("id:services-console.vtoolbar").Bounds()
	if !(drawerB.Origin.X+drawerB.Size.Width <= perfStripOpenB.Origin.X+1 && perfStripOpenB.Origin.X+perfStripOpenB.Size.Width <= vbarOpenB.Origin.X+1) {
		t.Fatalf("expected left-to-right order PerfDrawer -> PerfStrip -> ConsoleVToolbar, got drawer=%+v perfStrip=%+v vbar=%+v",
			drawerB, perfStripOpenB, vbarOpenB)
	}
	if vbarOpenB.Origin.X+vbarOpenB.Size.Width > winB.Origin.X+winB.Size.Width+1 {
		t.Fatalf("open Performance drawer pushed vertical console toolbar past right edge: vbar=%+v win=%+v", vbarOpenB, winB)
	}

	// 3. Capture Running + Performance Drawer expanded state.
	captureTo("services-verify-running-perf-open.png")

	// 4. Verify & capture Empty Services state (matches IDEA's "未配置服务。" + "+ 添加服务" + "选择服务以查看详细信息").
	stopSession()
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
	app.WaitFor("id:services.tree.empty.add", uiWait)
	app.WaitFor("id:services.empty", uiWait)
	captureTo("services-verify-empty.png")
}
