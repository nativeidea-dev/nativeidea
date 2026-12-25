package workbench

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/remoteserver"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func TestEndpointsToolWindowFilterJumpAndOpenInHTTPClient(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "src/main/java/Api.java", `import org.springframework.web.bind.annotation.*;
@RequestMapping("/v1")
public interface Api {
    @GetMapping("/orders")
    String listOrders();
}
`)
	writeSearchFixture(t, root, "src/main/java/OrderController.java", `import org.springframework.web.bind.annotation.*;
@RestController
@RequestMapping("/api")
public class OrderController implements Api {
    @Override
    public String listOrders() {
        return "orders";
    }
    @PostMapping("/orders")
    public String createOrder() {
        return "created";
    }
}
`)
	writeSearchFixture(t, root, "main.go", `package main
import "net/http"
func main() {
    http.HandleFunc("DELETE /sessions", clearSessions)
}
`)

	var w *workbench
	app := startWorkbenchProjectWithHandle(t, root, func(wb *workbench) { w = wb })

	app.Post(func() { w.runAction(endpointsToolID) })
	app.WaitFor("id:endpoints-tool-window", uiWait)
	app.WaitFor(`id:endpoints.list >> text:"/api/v1/orders"`, uiWait)
	app.WaitFor(`id:endpoints.list >> text:"/sessions"`, uiWait)

	// Filter by query text
	app.Type("id:endpoints.query", "orders")
	app.WaitForGone(`id:endpoints.list >> text:"/sessions"`, uiWait)
	app.WaitFor(`id:endpoints.list >> text:"/api/v1/orders"`, uiWait)

	// Filter by method
	app.Press("id:endpoints.method")
	app.WaitFor("role:option POST", uiWait)
	app.Press("role:option POST")
	app.WaitForGone(`id:endpoints.list >> text:"/api/v1/orders"`, uiWait)
	app.WaitFor(`id:endpoints.list >> text:"/api/orders"`, uiWait)

	// Click endpoint to jump to source
	app.Press(`id:endpoints.list >> text:"/api/orders"`)
	app.WaitFor("id:document-editor >> text:createOrder", uiWait)

	// Open in HTTP Client pre-populates a runnable .http scratch tab
	app.Press("id:endpoints.open-http")
	app.WaitFor("id:http-toolbar", uiWait)
	app.WaitFor(`id:document-editor >> text:"POST http://localhost:8080/api/orders"`, uiWait)
}

func TestProfilerToolWindowOpenCPUProfileAndJumpToSource(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "app/worker.js", "function bootstrap() {\n  return hotLoop();\n}\nfunction hotLoop() {\n  return 42;\n}\n")
	srcPath := filepath.ToSlash(filepath.Join(root, "app", "worker.js"))
	profileJSON := `{
		"nodes": [
			{"id": 1, "callFrame": {"functionName": "(root)", "url": "", "lineNumber": -1, "columnNumber": -1}, "children": [2]},
			{"id": 2, "callFrame": {"functionName": "bootstrap", "url": "file://` + srcPath + `", "lineNumber": 0, "columnNumber": 0}, "children": [3]},
			{"id": 3, "callFrame": {"functionName": "hotLoop", "url": "file://` + srcPath + `", "lineNumber": 3, "columnNumber": 0}, "children": []}
		],
		"startTime": 0,
		"endTime": 5000,
		"samples": [3, 3, 2],
		"timeDeltas": [2500, 2000, 500]
	}`
	writeSearchFixture(t, root, "trace.cpuprofile", profileJSON)

	app := startLocalProject(t, root)

	// Double-clicking .cpuprofile in Project tree opens it directly in Profiler tool window.
	app.DoublePress("id:folder-entries >> text:trace.cpuprofile")
	app.WaitFor("id:profiler-tool-window", uiWait)
	app.WaitFor("id:profiler.flame-canvas", uiWait)

	// Switch to Hot Spots tab and click hotLoop to jump straight to app/worker.js:4
	app.Press("id:profiler-tool-window >> text:Hot Spots")
	app.WaitFor("id:profiler.hotspots.list >> text:hotLoop", uiWait)
	app.Press("id:profiler.hotspots.list >> text:hotLoop")
	app.WaitFor("id:document-editor >> text:function hotLoop", uiWait)
	app.WaitUntil(uiWait, func() bool { return strings.HasPrefix(app.Find("id:caret-position").Text, "4:") })

	// Switch to Call Tree tab
	app.Press("id:profiler-tool-window >> text:Call Tree")
	app.WaitFor("id:profiler.calltree.list >> text:bootstrap", uiWait)
}

func TestProfilerLaunchSpecBuilders(t *testing.T) {
	root := t.TempDir()
	outDir := t.TempDir()

	goSpec, err := buildProfilerLaunchSpec(root, goRunConfig{
		Name: "Go Test",
		Task: workspace.GoTask{Kind: workspace.GoTest, Package: "./pkg/..."},
	}, "", "", outDir)
	if err != nil || goSpec.executable != "go" || !strings.Contains(strings.Join(goSpec.args, " "), "-cpuprofile=") {
		t.Fatalf("go profiler spec = %+v, %v", goSpec, err)
	}

	pySpec, err := buildProfilerLaunchSpec(root, goRunConfig{
		Name:         "Py App",
		TypeID:       "python",
		PythonTarget: "app.py",
	}, "/usr/bin/python3", "", outDir)
	if err != nil || pySpec.executable != "/usr/bin/python3" || !strings.Contains(strings.Join(pySpec.args, " "), "cProfile") {
		t.Fatalf("python profiler spec = %+v, %v", pySpec, err)
	}

	jsSpec, err := buildProfilerLaunchSpec(root, goRunConfig{
		Name:       "Node App",
		TypeID:     "js-launch",
		Executable: "server.js",
	}, "", "/usr/local/bin/node", outDir)
	if err != nil || jsSpec.executable != "/usr/local/bin/node" || !strings.Contains(strings.Join(jsSpec.args, " "), "--cpu-prof") {
		t.Fatalf("node profiler spec = %+v, %v", jsSpec, err)
	}
}

func TestServicesDockerTomcatAndSpringBootPanels(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "src/main/resources/application.properties", "server.port=8089\nserver.servlet.context-path=/billing\n")

	var fakeDocker string
	if runtime.GOOS != "windows" {
		fakeDocker = filepath.Join(t.TempDir(), "docker")
		script := `#!/bin/sh
case "$1" in
  ps)
    echo '{"ID":"c11122233344","Names":"/redis-cache","Image":"redis:7","State":"running","Status":"Up 2m","Ports":"6379/tcp"}'
    ;;
  logs)
    echo "Ready to accept connections"
    ;;
  start|stop|restart)
    echo "$2"
    ;;
esac
`
		if err := os.WriteFile(fakeDocker, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	var w *workbench
	app := startWorkbenchProjectWithHandle(t, root, func(wb *workbench) { w = wb })
	app.Post(func() {
		tree := w.project.Get()
		if fakeDocker != "" {
			tree.services.dockerBin = fakeDocker
		}
		w.runAction(servicesToolID)
		tree.services.showGroup(servicesGroupDocker)
		w.addTomcatConfigAndSelect(tree)
	})
	app.WaitFor("id:services-tool-window", uiWait)

	// Docker node in Services tree
	app.WaitFor("id:services.tree", uiWait)
	app.Press("id:services.tree.row.group:docker")
	app.WaitFor("id:services.docker.panel", uiWait)
	if fakeDocker != "" {
		app.WaitFor("id:services.docker.list >> text:redis-cache", uiWait)
		app.Press("id:services.docker.list >> text:redis-cache")
		app.WaitFor("id:services.docker.logs >> text:Ready to accept connections", uiWait)
	}

	// Tomcat node in Services tree
	app.Press("id:services.tree.row.group:tomcat")
	app.WaitFor("id:services.tomcat.panel", uiWait)
	app.Find("id:services.tomcat.home")
	app.Find("id:services.tomcat.port")
	app.Find("id:services.tomcat.start")
	app.Find("id:services.tomcat.redeploy")

	// Spring Boot group Dashboard in Services tree
	app.Press("id:services.tree.row.group:spring-boot")
	app.WaitFor("id:services.spring.panel", uiWait)
	app.WaitFor("id:services.spring.panel >> text:http://localhost:8089/billing", uiWait)
	app.Press("id:services.spring.open-http.spring-default")
	app.WaitFor("id:http-toolbar", uiWait)
	app.WaitFor("id:document-editor >> text:http://localhost:8089/billing", uiWait)
}

func TestRemoteHostResourceIndicatorAndPopover(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "main.go", "package main\nfunc main() {}\n")

	var w *workbench
	app := startWorkbenchProjectWithHandle(t, root, func(wb *workbench) { w = wb })

	service := &remoteProjectServiceFixture{
		hostResources: func(context.Context) (remoteserver.HostResourceSnapshot, error) {
			return remoteserver.HostResourceSnapshot{
				GOOS:             "linux",
				Hostname:         "prod-dev-01",
				CPUPercent:       42.5,
				MemoryUsedBytes:  4 * 1024 * 1024 * 1024,
				MemoryTotalBytes: 16 * 1024 * 1024 * 1024,
				DiskUsedBytes:    40 * 1024 * 1024 * 1024,
				DiskTotalBytes:   100 * 1024 * 1024 * 1024,
				DiskMount:        "/workspaces",
				LoadAverage:      "1.20 0.95 0.80",
				Processes: []remoteserver.ProcessStat{
					{PID: 420, Name: "gopls", CPUPercent: 18.2, MemoryMB: 512},
				},
				Containers: []remoteserver.ContainerResourceStat{
					{Name: "postgres-dev", CPUPercent: 3.1, MemoryUsage: "210MiB / 4GiB", MemoryPct: 5.2},
				},
				CollectedAt: time.Now(),
			}, nil
		},
	}

	app.Post(func() {
		tree := w.project.Get()
		tree.remote = &remoteProjectSession{
			server:     service,
			remotePath: "/workspaces/demo",
			cacheRoot:  root,
			tree:       tree,
		}
		// Trigger a status bar refresh by bumping project signal / polling directly.
		w.project.Set(tree)
		w.pollRemoteResources(tree)
	})

	app.WaitFor("id:remote-resources.status", uiWait)
	app.WaitUntil(uiWait, func() bool { return strings.Contains(app.Find("id:remote-resources.summary").Text, "CPU 42%") })
	app.Press("id:remote-resources.status")
	app.WaitFor("id:remote-resources.popover", uiWait)
	app.WaitUntil(uiWait, func() bool { return strings.Contains(app.Find("id:remote-resources.host").Text, "prod-dev-01 (linux)") })
	app.WaitFor("id:remote-resources.processes >> text:gopls", uiWait)
	app.WaitFor("id:remote-resources.containers >> text:postgres-dev", uiWait)
}

func TestWelcomeOpenDevContainerEntryAndTrustGate(t *testing.T) {
	dcDir := t.TempDir()
	writeSearchFixture(t, dcDir, ".devcontainer/devcontainer.json", `{"name": "Demo Container", "image": "mcr.microsoft.com/devcontainers/go:1"}`)

	var w *workbench
	app := startWelcomeFixture(t, func(wb *workbench) {
		w = wb
		wb.recent.Set(nil)
	})

	app.WaitFor("id:welcome", uiWait)
	if app.Exists("id:welcome.devContainer") {
		t.Fatal("standalone welcome.devContainer button must not appear on Welcome screen")
	}
	app.Find("id:welcome.remote")

	// Opening an untrusted Dev Container folder must gate through the Project Trust prompt.
	app.Post(func() {
		w.openDevContainerFolder(dcDir)
	})
	app.WaitFor("id:project-trust.dialog", uiWait)
}

func startWorkbenchProjectWithHandle(t *testing.T, root string, onWB func(*workbench)) *nsgotest.App {
	t.Helper()
	var w *workbench
	app := startWelcomeFixture(t, func(wb *workbench) {
		w = wb
		if onWB != nil {
			onWB(wb)
		}
	})
	app.Post(func() {
		canonical, err := filepath.EvalSymlinks(root)
		if err != nil {
			canonical = root
		}
		w.setProjectTrust(canonical, true, false)
		w.openProject(root)
	})
	app.WaitFor("id:project-pane", uiWait)
	return app
}
