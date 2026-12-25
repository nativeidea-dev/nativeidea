package workbench

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/remoteserver"
)

func TestNativeEndpointsProfilerServicesAndWelcomeDevContainer(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires the native macOS window host")
	}

	// 1. Verify Welcome omits standalone Dev Container button while Remote Dev & Trust gate work.
	dcDir := t.TempDir()
	writeSearchFixture(t, dcDir, ".devcontainer/devcontainer.json", `{"name":"Native DC","image":"alpine"}`)
	var wWelcome *workbench
	welcomeApp := startWelcomeFixture(t, func(wb *workbench) {
		wWelcome = wb
		wb.recent.Set(nil)
	})
	welcomeApp.WaitFor("id:welcome.remote", uiWait)
	if welcomeApp.Exists("id:welcome.devContainer") {
		t.Fatal("standalone welcome.devContainer button must not appear on Welcome screen")
	}
	welcomeApp.Post(func() { wWelcome.openDevContainerFolder(dcDir) })
	welcomeApp.WaitFor("id:project-trust.dialog", uiWait)

	// 2. Real macOS workbench window exercising Endpoints, Profiler, Services, and Remote Host Resources.
	root := t.TempDir()
	writeSearchFixture(t, root, "src/main/java/PingController.java", `import org.springframework.web.bind.annotation.*;
@RestController
@RequestMapping("/native")
public class PingController {
    @GetMapping("/ping")
    public String ping() { return "pong"; }
}
`)
	writeSearchFixture(t, root, "src/main/resources/application.properties", "server.port=8095\n")
	writeSearchFixture(t, root, "app.js", "function start() {\n  return compute();\n}\nfunction compute() { return 1; }\n")
	srcPath := filepath.ToSlash(filepath.Join(root, "app.js"))
	writeSearchFixture(t, root, "snap.cpuprofile", `{
		"nodes": [
			{"id": 1, "callFrame": {"functionName": "(root)", "url": "", "lineNumber": -1, "columnNumber": -1}, "children": [2]},
			{"id": 2, "callFrame": {"functionName": "compute", "url": "file://`+srcPath+`", "lineNumber": 3, "columnNumber": 0}, "children": []}
		],
		"samples": [2, 2],
		"timeDeltas": [2000, 3000]
	}`)

	var w *workbench
	app := startWorkbenchProjectWithHandle(t, root, func(wb *workbench) { w = wb })

	// Endpoints tool window -> Open in HTTP Client
	app.Post(func() { w.runAction(endpointsToolID) })
	app.WaitFor(`id:endpoints.list >> text:"/native/ping"`, uiWait)
	app.Press("id:endpoints.open-http")
	app.WaitFor("id:http-toolbar", uiWait)
	app.WaitFor(`id:document-editor >> text:"GET http://localhost:8095/native/ping"`, uiWait)

	// Profiler tool window -> Hot Spots -> jump to source
	app.Post(func() { w.openProfileSnapshot(w.project.Get(), "snap.cpuprofile") })
	app.WaitFor("id:profiler-tool-window", uiWait)
	app.Press("id:profiler-tool-window >> text:Hot Spots")
	app.WaitFor("id:profiler.hotspots.list >> text:compute", uiWait)
	app.Press("id:profiler.hotspots.list >> text:compute")
	app.WaitFor("id:document-editor >> text:function compute", uiWait)
	app.WaitUntil(uiWait, func() bool { return strings.HasPrefix(app.Find("id:caret-position").Text, "4:") })

	// Services tool window -> clean Spring Boot tree by default, then add Tomcat and verify both panels
	app.Post(func() { w.runAction(servicesToolID) })
	app.WaitFor("id:services-tool-window", uiWait)
	app.WaitFor("id:services.tree", uiWait)
	app.WaitFor("id:services.tree.row.group:spring-boot", uiWait)
	if app.Exists("id:services.tree.row.group:tomcat") || app.Exists("id:services.tree.row.group:docker") {
		t.Fatal("clean Spring Boot project must not show empty Tomcat or Docker placeholder groups")
	}
	app.Post(func() { w.addTomcatConfigAndSelect(w.project.Get()) })
	app.WaitFor("id:services.tree.row.group:tomcat", uiWait)
	app.Press("id:services.tree.row.group:tomcat")
	app.WaitFor("id:services.tomcat.panel", uiWait)
	app.Press("id:services.tree.row.group:spring-boot")
	app.WaitFor("id:services.spring.panel >> text:http://localhost:8095", uiWait)

	// Remote Host Resource Indicator & Popover
	app.Post(func() {
		tree := w.project.Get()
		tree.remote = &remoteProjectSession{
			server: &remoteProjectServiceFixture{
				hostResources: func(context.Context) (remoteserver.HostResourceSnapshot, error) {
					return remoteserver.HostResourceSnapshot{
						GOOS:             "linux",
						Hostname:         "native-remote-box",
						CPUPercent:       31.0,
						MemoryUsedBytes:  2 * 1024 * 1024 * 1024,
						MemoryTotalBytes: 8 * 1024 * 1024 * 1024,
						CollectedAt:      time.Now(),
					}, nil
				},
			},
			remotePath: "/workspaces/native",
			cacheRoot:  root,
			tree:       tree,
		}
		w.project.Set(tree)
		w.pollRemoteResources(tree)
	})
	app.WaitFor("id:remote-resources.status", uiWait)
	app.Press("id:remote-resources.status")
	app.WaitFor("id:remote-resources.popover", uiWait)
	app.WaitUntil(uiWait, func() bool {
		return strings.Contains(app.Find("id:remote-resources.host").Text, "native-remote-box (linux)")
	})
}
