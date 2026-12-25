package workbench

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func writeFakeDockerCLI(t *testing.T, statsCounterFile, actionLogFile string) string {
	t.Helper()
	script := filepath.Join(t.TempDir(), "fake-docker")
	body := `#!/bin/sh
cmd="$1"
shift
case "$cmd" in
  ps)
    echo '{"ID":"c-api","Names":"shop-api-1","Image":"shop/api:1.2","State":"running","Status":"Up 10 minutes","Ports":"0.0.0.0:18080->8080/tcp","Labels":"com.docker.compose.project=shop,com.docker.compose.service=api"}'
    echo '{"ID":"c-db","Names":"shop-db-1","Image":"postgres:16","State":"running","Status":"Up 10 minutes","Ports":"127.0.0.1:15432->5432/tcp","Labels":"com.docker.compose.project=shop,com.docker.compose.service=db"}'
    echo '{"ID":"c-redis","Names":"redis-standalone","Image":"redis:7-alpine","State":"exited","Status":"Exited (0) 2m ago","Ports":""}'
    ;;
  images)
    echo '{"ID":"img111222333","Repository":"shop/api","Tag":"1.2","Size":"142MB","CreatedSince":"3 hours ago"}'
    ;;
  volume)
    echo '{"Name":"shop_pgdata","Driver":"local","Mountpoint":"/var/lib/docker/volumes/shop_pgdata/_data","Scope":"local"}'
    ;;
  network)
    echo '{"ID":"net444555666","Name":"shop_default","Driver":"bridge","Scope":"local"}'
    ;;
  inspect)
    cat <<'EOF'
[{
  "Id": "c-api-full-id-9999",
  "Name": "/shop-api-1",
  "Created": "2026-12-20T09:00:00Z",
  "State": {"Status": "running", "Running": true},
  "Config": {
    "Image": "shop/api:1.2",
    "Env": [
      "APP_ENV=staging",
      "DB_PASSWORD=topSecretBatch3Pass",
      "DATABASE_URL=postgres://shopuser:inlineDbPass99@db:5432/shop",
      "REDIS_URL=redis://:redisSecret77@127.0.0.1:6379"
    ]
  },
  "Mounts": [
    {"Type": "volume", "Source": "shop_pgdata", "Destination": "/data", "Mode": "rw", "RW": true}
  ],
  "NetworkSettings": {
    "Ports": {
      "8080/tcp": [{"HostIp": "0.0.0.0", "HostPort": "18080"}]
    },
    "Networks": {"shop_default": {}}
  }
}]
EOF
    ;;
  logs)
    printf '\033[32mINFO\033[0m Shop API ready on port 8080\n'
    ;;
  stats)
    echo "1" >> "` + statsCounterFile + `"
    echo '{"CPUPerc":"23.50%","MemUsage":"192MiB / 1GiB","MemPerc":"18.75%","NetIO":"2.4MB / 512kB","BlockIO":"8MB / 1MB","PIDs":"14"}'
    ;;
  start|stop|restart)
    echo "$cmd $*" >> "` + actionLogFile + `"
    ;;
esac
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return script
}

func countLinesInFile(path string) int {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" {
		return 0
	}
	return len(strings.Split(trimmed, "\n"))
}

func TestServicesBatch3DockerComposeHierarchyTabsMaskingAndStatsLifecycle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fake-docker fixture requires POSIX sh")
	}
	root := t.TempDir()
	statsFile := filepath.Join(t.TempDir(), "stats.count")
	actionFile := filepath.Join(t.TempDir(), "actions.log")
	fakeDocker := writeFakeDockerCLI(t, statsFile, actionFile)

	var w *workbench
	app := startWorkbenchProjectWithHandle(t, root, func(wb *workbench) { w = wb })

	app.Post(func() {
		tree := w.project.Get()
		tree.services.dockerBin = fakeDocker
		tree.services.dockerStatsPollInterval = 150 * time.Millisecond
		w.upsertProjectRunConfig(tree, goRunConfig{
			ID:     "dc-shop",
			Name:   "Shop Compose",
			TypeID: "docker-compose",
		})
		w.runAction(servicesToolID)
		w.refreshDockerContainers(tree)
	})
	app.WaitFor("id:services-tool-window", uiWait)
	app.WaitFor("id:services.tree.row.group:docker", uiWait)
	app.WaitFor("id:services.tree.row.run:dc-shop", uiWait)
	app.WaitFor("id:services.tree.row.docker-section:containers", uiWait)
	app.WaitFor("id:services.tree.row.docker-compose-stack:shop", uiWait)
	app.WaitFor("id:services.tree.row.docker-section:images", uiWait)
	app.WaitFor("id:services.tree.row.docker-section:volumes", uiWait)
	app.WaitFor("id:services.tree.row.docker-section:networks", uiWait)

	// 1. Compose Stack Dashboard + batch Restart All (trusted) & Restricted Mode block.
	app.Press("id:services.tree.row.docker-compose-stack:shop")
	app.WaitFor("id:services.docker.compose.panel", uiWait)
	app.WaitFor("id:services.docker.compose.header >> text:2/2", uiWait)
	app.Press("id:services.docker.compose.restart-all")
	app.WaitUntil(uiWait, func() bool {
		raw, _ := os.ReadFile(actionFile)
		return strings.Contains(string(raw), "restart c-api c-db")
	})

	// 2. Select container c-api -> verify all 5 tabs: Log (real executionConsole), Properties, Environment (masked), Ports, Stats (Canvas).
	app.Post(func() {
		tree := w.project.Get()
		tree.services.expandGroup(servicesDockerComposePrefix + "shop")
		w.selectServiceNode(tree, servicesDockerPref+"c-api")
		w.startDockerLogsStream(tree, "c-api")
	})
	app.WaitFor("id:services.docker.container.panel", uiWait)
	app.WaitFor("id:services.docker.logs.vtoolbar", uiWait)
	app.WaitFor("id:services.docker.logs >> text:Shop API ready on port 8080", uiWait)

	// Properties tab
	app.Press("id:services.docker.tab.properties")
	app.WaitFor("id:services.docker.properties.panel >> text:c-api-full-id-9999", uiWait)
	app.WaitFor("id:services.docker.properties.panel >> text:shop_default", uiWait)

	// Environment tab (Batch 2 masking parity: zero leaked secrets)
	app.Press("id:services.docker.tab.env")
	app.WaitFor("id:services.docker.env.list >> text:APP_ENV", uiWait)
	app.WaitFor("id:services.docker.env.list >> text:DB_PASSWORD", uiWait)
	app.WaitFor("id:services.docker.env.list >> text:shopuser:******", uiWait)
	// Verify the exact inspected values never contain leaked raw secrets.
	var envInspect *workspace.DockerContainerInspect
	app.Post(func() {
		envInspect = w.project.Get().services.dockerContainerState(w.cx, "c-api").inspect.GetUntracked()
	})
	app.Settle()
	if envInspect == nil {
		t.Fatal("expected docker inspect snapshot")
	}
	for _, secret := range []string{"topSecretBatch3Pass", "inlineDbPass99", "redisSecret77"} {
		for _, entry := range envInspect.Env {
			if strings.Contains(entry.Value, secret) {
				t.Fatalf("Docker Environment tab leaked secret %q in %s=%q", secret, entry.Key, entry.Value)
			}
		}
	}

	// Port Bindings tab
	app.Press("id:services.docker.tab.ports")
	app.WaitFor("id:services.docker.port.open.18080 >> text:http://127.0.0.1:18080", uiWait)

	// Stats tab: Canvas charts populate AND hiding dock / switching project / background / untrust stops polling cleanly.
	app.Press("id:services.docker.tab.stats")
	app.WaitFor("id:services.docker.stats.cpu.canvas", uiWait)
	app.WaitFor("id:services.docker.stats.memory.canvas", uiWait)
	app.WaitFor("id:services.docker.stats.pids.canvas", uiWait)
	app.WaitFor("id:services.docker.stats.cpu.card >> text:23.5%", uiWait)
	app.WaitFor("id:services.docker.stats.pids.card >> text:14", uiWait)

	// Hide Services dock -> stats polling must stop immediately.
	app.Post(func() { w.hideDock(w.project.Get(), servicesPaneID) })
	app.WaitUntil(uiWait, func() bool { return !w.project.Get().docks.visible(servicesPaneID) })
	time.Sleep(180 * time.Millisecond)
	afterHide := countLinesInFile(statsFile)
	time.Sleep(350 * time.Millisecond)
	if got := countLinesInFile(statsFile); got != afterHide {
		t.Fatalf("Docker stats kept polling while Services dock was hidden: before=%d after=%d", afterHide, got)
	}

	// Re-show dock -> resumes; switch project tab -> stops; restore -> resumes.
	app.Post(func() { w.project.Get().docks.show(servicesPaneID) })
	app.WaitUntil(uiWait, func() bool { return countLinesInFile(statsFile) > afterHide })
	otherRoot := t.TempDir()
	var origTab *projectTab
	app.Post(func() {
		if tabs := w.projectTabs.Get(); len(tabs) > 0 {
			origTab = tabs[0]
		}
		trustProjectPath(t, w, otherRoot)
		w.openProjectInTab(otherRoot)
	})
	app.WaitUntil(uiWait, func() bool { return len(w.projectTabs.Get()) >= 2 && origTab != nil && w.project.Get() != origTab.tree })
	time.Sleep(180 * time.Millisecond)
	afterSwitch := countLinesInFile(statsFile)
	time.Sleep(350 * time.Millisecond)
	if got := countLinesInFile(statsFile); got != afterSwitch {
		t.Fatalf("Docker stats kept polling while another project tab was active: before=%d after=%d", afterSwitch, got)
	}
	app.Post(func() { w.switchProjectTab(origTab) })
	app.WaitUntil(uiWait, func() bool { return countLinesInFile(statsFile) > afterSwitch })

	// Window inactive -> stops; active -> resumes.
	app.SetWindowEnvironment("", func(env *core.Environment) {
		env.Lifecycle = core.LifecycleBackground
	})
	app.Settle()
	time.Sleep(180 * time.Millisecond)
	afterBG := countLinesInFile(statsFile)
	time.Sleep(350 * time.Millisecond)
	if got := countLinesInFile(statsFile); got != afterBG {
		t.Fatalf("Docker stats kept polling while window inactive: before=%d after=%d", afterBG, got)
	}
	app.SetWindowEnvironment("", func(env *core.Environment) {
		env.Lifecycle = core.LifecycleActive
	})
	app.WaitUntil(uiWait, func() bool { return countLinesInFile(statsFile) > afterBG })

	// Revoke trust -> stops stats polling AND blocks container actions.
	app.Post(func() {
		tree := w.project.Get()
		tree.root.SetRestricted(true)
		tree.tools = nil
		tree.trusted.Set(false)
	})
	app.WaitFor("id:project-trust.banner", uiWait)
	time.Sleep(180 * time.Millisecond)
	afterUntrust := countLinesInFile(statsFile)
	time.Sleep(350 * time.Millisecond)
	if got := countLinesInFile(statsFile); got != afterUntrust {
		t.Fatalf("Docker stats kept polling after trust revocation: before=%d after=%d", afterUntrust, got)
	}
	beforeActions := countLinesInFile(actionFile)
	app.Press("id:services.docker.container.stop")
	app.WaitFor("id:services.docker.error", uiWait)
	if got := countLinesInFile(actionFile); got != beforeActions {
		t.Fatalf("Restricted Mode must block Docker stop action: before=%d after=%d", beforeActions, got)
	}

	// 3. Images, Volumes, Networks panels.
	app.Press("id:services.tree.row.docker-section:images")
	app.WaitFor("id:services.docker.images.panel >> text:shop/api:1.2", uiWait)
	app.Press("id:services.tree.row.docker-section:volumes")
	app.WaitFor("id:services.docker.volumes.panel >> text:shop_pgdata >> nth=0", uiWait)
	app.Press("id:services.tree.row.docker-section:networks")
	app.WaitFor("id:services.docker.networks.panel >> text:shop_default", uiWait)
}

func TestServicesBatch3HTTPRequestsTreeDetailAndDashboard(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "api.http", "### Health Ping\nGET http://example.invalid/ping\n")

	var serverHits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := serverHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"hit":` + strconv.FormatInt(n, 10) + `}`))
	}))
	defer srv.Close()

	var w *workbench
	app := startWorkbenchProjectWithHandle(t, root, func(wb *workbench) { w = wb })

	var firstID string
	app.Post(func() {
		tree := w.project.Get()
		req := workspace.HTTPRequest{Method: "GET", URL: srv.URL + "/ping"}
		resp := workspace.HTTPResponse{
			StatusCode: 200,
			Status:     "200 OK",
			Protocol:   "HTTP/1.1",
			Body:       `{"ok":true,"hit":0}`,
			Size:       19,
		}
		ex := workspace.NewHTTPExchange("api.http", "Health Ping", 1, req, resp, nil)
		firstID = ex.Entry.ID
		_ = tree.http.store.Append(ex)
		tree.http.add(&httpExchange{HTTPExchange: ex, formatted: resp.FormattedBody()})
		w.runAction(servicesToolID)
	})

	// 1. Services tree shows HTTP Requests group + child node with status code & method.
	app.WaitFor("id:services.tree.row.group:http", uiWait)
	app.WaitFor("id:services.tree.row.http:"+firstID+" >> text:200", uiWait)
	app.WaitFor("id:services.tree.row.http:"+firstID+" >> text:GET", uiWait)

	// 2. Selecting group:http shows HTTP Requests History Dashboard.
	app.Post(func() {
		w.selectServiceNode(w.project.Get(), servicesGroupHTTP)
	})
	app.WaitFor("id:services.http.dashboard.panel", uiWait)
	app.WaitFor("id:services.http.dashboard.header >> text:1 requests", uiWait)
	app.WaitFor("id:request-history", uiWait)

	// 3. Selecting child node shows dedicated detail view + toolbar + httpExchangeView.
	app.Post(func() {
		tree := w.project.Get()
		// Collapse Docker so HTTP child row is scrolled inside the tree viewport for direct press.
		tree.services.expandedGroups.Set([]string{servicesGroupSpring, servicesGroupHTTP})
	})
	app.WaitFor("id:services.tree.row.http:"+firstID, uiWait)
	app.Press("id:services.tree.row.http:" + firstID)
	app.WaitFor("id:services.http.detail.panel", uiWait)
	app.WaitFor("id:services.http.toolbar", uiWait)
	app.WaitFor("id:http-result >> text:\"hit\": 0", uiWait)

	// Rerun executes request through sender and displays fresh response.
	app.Press("id:services.http.rerun")
	app.WaitUntil(uiWait, func() bool { return serverHits.Load() == 1 })
	app.WaitFor("id:http-result >> text:\"hit\": 1", uiWait)

	// Copy as cURL writes curl command when trusted.
	app.Press("id:services.http.copy-curl")
	app.WaitUntil(uiWait, func() bool {
		return strings.Contains(app.Clipboard, "curl") && strings.Contains(app.Clipboard, "/ping")
	})

	// Restricted Mode blocks both Rerun and Copy as cURL.
	app.Post(func() {
		tree := w.project.Get()
		tree.root.SetRestricted(true)
		tree.tools = nil
		tree.trusted.Set(false)
	})
	app.WaitFor("id:project-trust.banner", uiWait)
	app.Press("id:services.http.rerun")
	app.WaitFor("id:services.http.error", uiWait)
	if serverHits.Load() != 1 {
		t.Fatalf("Restricted Mode must block HTTP Rerun, got %d hits", serverHits.Load())
	}
}

func TestServicesBatch3PersistentTomcatAndExecutionConsole(t *testing.T) {
	root := t.TempDir()

	var w *workbench
	app := startWorkbenchProjectWithHandle(t, root, func(wb *workbench) { w = wb })

	app.Post(func() {
		w.runAction(servicesToolID)
	})
	app.WaitFor("id:services-tool-window", uiWait)
	// Clean project must NOT pre-populate a fake Tomcat Local or empty Tomcat group.
	if app.Exists("id:services.tree.row.group:tomcat") || app.Exists("id:services.tree >> text:Tomcat Local") {
		t.Fatal("clean project must not show fake Tomcat Local or empty Tomcat group")
	}
	app.Post(func() {
		w.addTomcatConfigAndSelect(w.project.Get())
	})
	app.WaitFor("id:services.tree.row.group:tomcat", uiWait)
	app.Press("id:services.tree.row.group:tomcat")
	app.WaitFor("id:services.tomcat.panel", uiWait)

	// Update Tomcat config fields -> must persist into project Run Configurations (TypeID == "tomcat").
	var persistedID string
	app.Post(func() {
		tree := w.project.Get()
		w.updateSelectedTomcat(tree, func(c *workspace.TomcatConfig) {
			c.Name = "Shop Tomcat"
			c.CatalinaHome = filepath.Join(root, "apache-tomcat-10")
			c.Port = 8099
			c.ArtifactPath = "target/shop.war"
			c.ContextPath = "/shop"
		})
		tc, _ := w.selectedTomcatConfig(tree)
		persistedID = tc.ID
		tree.services.expandedGroups.Set([]string{servicesGroupSpring, servicesGroupTomcat})
	})
	app.Settle()
	app.WaitFor("id:services.tree.row.tomcat:"+persistedID+" >> text:Shop Tomcat", uiWait)
	// Stopped Tomcat row must NOT display stopped-state ":8099" port suffix; port appears once running.
	if app.Exists("id:services.tree.row.tomcat:" + persistedID + " >> text::8099") {
		t.Fatal("stopped Tomcat row must not display port suffix :8099")
	}
	app.Post(func() {
		tree := w.project.Get()
		tree.services.tomcatRuntime(w.cx, persistedID).running.Set(true)
		tree.services.bumpRevision()
	})
	app.WaitFor("id:services.tree.row.tomcat:"+persistedID+" >> text::8099", uiWait)
	app.Post(func() {
		tree := w.project.Get()
		tree.services.tomcatRuntime(w.cx, persistedID).running.Set(false)
		tree.services.bumpRevision()
	})
	app.WaitForGone("id:services.tree.row.tomcat:"+persistedID+" >> text::8099", uiWait)

	// Verify TypeID == "tomcat" config is persisted in project Run Configurations.
	var foundPersisted bool
	var persistedPort string
	app.Post(func() {
		tree := w.project.Get()
		for _, rc := range w.runConfigs(tree).Items {
			if rc.ID == persistedID && rc.TypeID == "tomcat" {
				foundPersisted = true
				persistedPort = rc.Params["httpPort"]
			}
		}
	})
	app.Settle()
	if !foundPersisted || persistedPort != "8099" {
		t.Fatalf("Tomcat config was not persisted in project Run Configurations: found=%v port=%q", foundPersisted, persistedPort)
	}

	// Deployment tab shows WAR + Context Path + computed URL.
	app.Press("id:services.tomcat.tab.deployment")
	app.WaitFor("id:services.tomcat.deployment.panel", uiWait)
	app.WaitFor("id:services.tomcat.deployment.panel >> text:http://localhost:8099/shop", uiWait)

	// Server tab uses real executionConsole with vertical toolbar (ANSI, wrap, follow, find, clear).
	app.Press("id:services.tomcat.tab.server")
	app.WaitFor("id:services.tomcat.logs", uiWait)
	app.WaitFor("id:services.tomcat.logs.vtoolbar", uiWait)
	app.Post(func() {
		rt := w.project.Get().services.tomcatRuntime(w.cx, persistedID)
		rt.running.Set(true)
		rt.console.appendOutput([]runOutput{{stream: workspace.GoStdout, text: "Server startup in [412] milliseconds\n"}})
		w.project.Get().services.bumpRevision()
	})
	app.WaitFor("id:services.tree.row.tomcat:"+persistedID+" >> text::8099", uiWait)
	app.WaitFor("id:services.tomcat.logs >> text:Server startup in [412] milliseconds", uiWait)

	// Running -> Stopped transition retains executionConsole logs while clearing :8099 and disabling Stop.
	app.Post(func() {
		rt := w.project.Get().services.tomcatRuntime(w.cx, persistedID)
		rt.running.Set(false)
		w.project.Get().services.bumpRevision()
	})
	app.WaitForGone("id:services.tree.row.tomcat:"+persistedID+" >> text::8099", uiWait)
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:services.tomcat.stop").Props.Disabled
	})
	app.WaitFor("id:services.tomcat.logs >> text:Server startup in [412] milliseconds", uiWait)

	// Restricted Mode blocks Start.
	app.Post(func() {
		tree := w.project.Get()
		tree.root.SetRestricted(true)
		tree.tools = nil
		tree.trusted.Set(false)
	})
	app.WaitFor("id:project-trust.banner", uiWait)
	app.Press("id:services.tomcat.start")
	app.WaitFor("id:services.tomcat.error", uiWait)
}

func TestServicesBatch3CustomRunConfigTypesAndPerformanceDrawer(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "main.go", "package main\nfunc main() {}\n")
	writeSearchFixture(t, root, "app.py", "print('hello')\n")

	var w *workbench
	app := startWorkbenchProjectWithHandle(t, root, func(wb *workbench) { w = wb })

	release := make(chan struct{})
	defer close(release)

	goCfg := goRunConfig{
		ID:     "go-worker",
		Name:   "Go Worker",
		TypeID: "go",
		Task:   workspace.GoTask{Kind: workspace.GoRun},
	}
	pyCfg := goRunConfig{
		ID:     "py-api",
		Name:   "FastAPI App",
		TypeID: "python",
	}

	// Add "go" and "python" to Services via + > Run Configuration Type…
	app.Post(func() {
		tree := w.project.Get()
		tree.services.metricsPollInterval = 100 * time.Millisecond
		w.upsertProjectRunConfig(tree, goCfg)
		w.upsertProjectRunConfig(tree, pyCfg)
		w.runAction(servicesToolID)
		tree.services.addTypeDialogOpen.Set(true)
	})
	app.WaitFor("id:services.add-type.dialog", uiWait)
	app.Press("id:services.add-type.option.go")
	app.Press("id:services.add-type.option.python")
	app.Press("id:services.add-type.done")
	app.WaitForGone("id:services.add-type.dialog", uiWait)

	// Both custom types appear as independent groups with Group Dashboards.
	app.WaitFor("id:services.tree.row.group:go", uiWait)
	app.WaitFor("id:services.tree.row.group:python", uiWait)
	app.Press("id:services.tree.row.group:python")
	app.WaitFor("id:services.dashboard.panel >> text:FastAPI App", uiWait)

	// Launch Go service with current process PID so cross-platform OS CPU/RSS/Threads sampling works.
	selfPID := os.Getpid()
	app.Post(func() {
		tree := w.project.Get()
		if !slices.Contains(w.servicesConfigTypes(tree), "go") {
			t.Fatalf("expected 'go' in servicesConfigTypes")
		}
		w.launchExecutionNow(tree, goCfg, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
			emit(workspace.GoEvent{Action: "pid", PID: selfPID, Stream: workspace.GoSystem})
			emit(workspace.GoEvent{Action: "output", Stream: workspace.GoStdout, Output: "Go worker listening...\n"})
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-release:
				return nil, nil
			}
		}, nil)
	})

	app.WaitFor("id:services.detail.panel", uiWait)
	app.WaitFor("id:services-console.vtoolbar", uiWait)
	app.WaitFor("id:services-console >> text:Go worker listening...", uiWait)

	// Non-JVM Go service must omit JVM-only Thread Dump button from detail header.
	if app.Exists("id:services.detail.thread-dump") {
		t.Fatal("non-JVM Go service must not display JVM Thread Dump button")
	}

	// Open shared Performance drawer -> OS process sampler populates CPU/RSS/Threads for non-JVM Go process!
	app.Press("id:services.perf.toggle")
	app.WaitFor("id:services.perf.drawer", uiWait)
	app.WaitFor("id:services.perf.cpu.canvas", uiWait)
	app.WaitFor("id:services.perf.memory.canvas", uiWait)
	app.WaitFor("id:services.perf.threads.canvas", uiWait)
	app.WaitFor("id:services.perf.drawer >> text:PID "+strconv.Itoa(selfPID), uiWait)
	app.WaitUntil(uiWait, func() bool {
		return len(w.project.Get().services.performanceState(w.cx, goCfg.ID).samples.Get()) > 0
	})
}

func lastPIDInFile(path string) int {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if pid, err := strconv.Atoi(strings.TrimSpace(lines[i])); err == nil && pid > 0 {
			return pid
		}
	}
	return 0
}

func isProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	return p.Signal(syscall.Signal(0)) == nil
}

func TestServicesBatch3RestrictedModeZeroDockerCLIAndLogStreamCancel(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fake-docker fixture requires POSIX sh")
	}
	root := t.TempDir()
	invokeLog := filepath.Join(t.TempDir(), "invocations.log")
	launchesFile := filepath.Join(t.TempDir(), "logs.pids")
	fakeDocker := filepath.Join(t.TempDir(), "fake-docker")
	script := `#!/bin/sh
echo "$*" >> "` + invokeLog + `"
cmd="$1"
shift
case "$cmd" in
  ps)
    echo '{"ID":"c-stream","Names":"stream-api","Image":"shop/api:1.2","State":"running","Status":"Up 1m","Ports":"0.0.0.0:18080->8080/tcp"}'
    ;;
  images|volume|network)
    ;;
  logs)
    echo "$$" >> "` + launchesFile + `"
    echo "stream-log-ready"
    echo "stream-log-line-2"
    exec sleep 60
    ;;
esac
`
	if err := os.WriteFile(fakeDocker, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	// Start in Restricted Mode (untrusted project).
	var w *workbench
	app := startWelcomeFixture(t, func(wb *workbench) { w = wb })
	app.Post(func() {
		w.openProject(root)
	})
	app.WaitFor("id:project-trust.dialog", uiWait)
	app.Press("id:project-trust.preview")
	app.WaitFor("id:project-trust.banner", uiWait)

	// Opening Services, explicitly adding Docker, clicking Refresh, inspecting, and attempting log stream
	// must execute ZERO Docker CLI commands in Restricted Mode.
	app.Post(func() {
		tree := w.project.Get()
		tree.services.dockerBin = fakeDocker
		tree.services.showGroup(servicesGroupDocker)
		w.runAction(servicesToolID)
	})
	app.WaitFor("id:services-tool-window", uiWait)
	app.Press("id:services.tree.row.group:docker")
	app.WaitFor("id:services.docker.panel", uiWait)
	app.WaitFor("id:services.docker.trust", uiWait)
	app.Press("id:services.docker.refresh")
	app.WaitFor("id:services.docker.error", uiWait)
	app.Post(func() {
		tree := w.project.Get()
		w.inspectDockerContainer(tree, "c-stream")
		w.startDockerLogsStream(tree, "c-stream")
	})
	app.Settle()
	if got := countLinesInFile(invokeLog); got != 0 {
		raw, _ := os.ReadFile(invokeLog)
		t.Fatalf("Restricted Mode executed Docker CLI %d times:\n%s", got, string(raw))
	}

	waitForLiveLogPID := func(minLaunches int) (int, int) {
		t.Helper()
		var pid, launches int
		app.WaitUntil(uiWait, func() bool {
			launches = countLinesInFile(launchesFile)
			if launches < minLaunches {
				return false
			}
			pid = lastPIDInFile(launchesFile)
			return pid > 0 && isProcessAlive(pid)
		})
		return pid, launches
	}

	waitForPIDDead := func(pid int, reason string) {
		t.Helper()
		app.WaitUntil(uiWait, func() bool { return !isProcessAlive(pid) })
		if isProcessAlive(pid) {
			t.Fatalf("docker logs --follow PID %d stayed alive after %s", pid, reason)
		}
	}

	// Now trust the project through the real Trust flow: Docker loads and container Log tab streams logs reactively.
	app.Press("id:project.trust")
	app.WaitFor("id:project-trust.dialog", uiWait)
	app.Press("id:project-trust.accept")
	app.WaitForGone("id:project-trust.banner", uiWait)
	app.Post(func() {
		tree := w.project.Get()
		tree.services.expandGroup(servicesGroupDocker)
		tree.services.expandGroup(servicesDockerSectionConts)
	})
	app.WaitFor("id:services.tree.row.docker:c-stream", uiWait)
	app.Post(func() {
		w.selectServiceNode(w.project.Get(), servicesDockerPref+"c-stream")
	})
	app.WaitFor("id:services.docker.container.panel", uiWait)
	app.WaitFor("id:services.docker.logs >> text:stream-log-ready", uiWait)
	pid1, launches := waitForLiveLogPID(1)

	// 1. Hiding Services dock cancels and terminates docker logs --follow immediately.
	app.Post(func() { w.hideDock(w.project.Get(), servicesPaneID) })
	app.WaitUntil(uiWait, func() bool { return !w.project.Get().docks.visible(servicesPaneID) })
	waitForPIDDead(pid1, "hiding Services dock")

	// 2. Re-showing dock resumes; switching project tab cancels and terminates docker logs --follow immediately.
	app.Post(func() { w.project.Get().docks.show(servicesPaneID) })
	pid2, launches := waitForLiveLogPID(launches + 1)
	otherRoot := t.TempDir()
	var origTab *projectTab
	app.Post(func() {
		if tabs := w.projectTabs.Get(); len(tabs) > 0 {
			origTab = tabs[0]
		}
		trustProjectPath(t, w, otherRoot)
		w.openProjectInTab(otherRoot)
	})
	app.WaitUntil(uiWait, func() bool { return len(w.projectTabs.Get()) >= 2 && origTab != nil && w.project.Get() != origTab.tree })
	waitForPIDDead(pid2, "switching project tab")

	// 3. Restoring tab resumes; window inactive cancels and terminates docker logs --follow immediately.
	app.Post(func() { w.switchProjectTab(origTab) })
	pid3, launches := waitForLiveLogPID(launches + 1)
	app.SetWindowEnvironment("", func(env *core.Environment) {
		env.Lifecycle = core.LifecycleBackground
	})
	app.Settle()
	waitForPIDDead(pid3, "window becoming inactive")

	// 4. Window active resumes; revoking trust cancels and terminates docker logs --follow immediately.
	app.SetWindowEnvironment("", func(env *core.Environment) {
		env.Lifecycle = core.LifecycleActive
	})
	pid4, _ := waitForLiveLogPID(launches + 1)
	app.Post(func() {
		tree := w.project.Get()
		if tree.stopTools != nil {
			tree.stopTools()
		}
		tree.root.SetRestricted(true)
		tree.tools = nil
		tree.trusted.Set(false)
	})
	app.WaitFor("id:project-trust.banner", uiWait)
	waitForPIDDead(pid4, "revoking project trust")
}

func TestServicesBatch3TomcatFocusPreservationConcurrentRedeployAndDraftCancel(t *testing.T) {
	root := t.TempDir()

	var w *workbench
	app := startWorkbenchProjectWithHandle(t, root, func(wb *workbench) { w = wb })

	app.Post(func() { w.runAction(servicesToolID) })
	app.WaitFor("id:services-tool-window", uiWait)

	// 1. Opening Edit Configuration for a draft Tomcat entry and cancelling must NOT pollute run configurations.
	app.Post(func() {
		draft := runConfigFromTomcatConfig(workspace.TomcatConfig{ID: "tomcat-draft", Name: "Draft Tomcat", Port: 8080}, nil)
		w.showRunConfigWithDraft(draft, core.FocusedRef(w.cx))
	})
	app.WaitFor("id:run-config-dialog", uiWait)
	app.Key("Escape")
	app.WaitForGone("id:run-config-dialog", uiWait)
	var savedTomcatsAfterCancel int
	app.Post(func() {
		for _, rc := range w.runConfigs(w.project.Get()).Items {
			if runConfigEffectiveTypeID(rc) == "tomcat" {
				savedTomcatsAfterCancel++
			}
		}
	})
	app.Settle()
	if savedTomcatsAfterCancel != 0 {
		t.Fatalf("cancelling Edit Configuration polluted run configurations with %d Tomcat entries", savedTomcatsAfterCancel)
	}

	// Explicitly add a Tomcat server to exercise configuration editing and redeploy.
	app.Post(func() { w.addTomcatConfigAndSelect(w.project.Get()) })
	app.WaitFor("id:services.tomcat.panel", uiWait)

	// 2. Typing into CATALINA_HOME and Port preserves focus across keystrokes and allows clearing Port digits.
	app.Type("id:services.tomcat.home", "/opt/tomcat10")
	homeInput := app.Find("id:services.tomcat.home")
	if !homeInput.Focused || homeInput.Text != "/opt/tomcat10" {
		t.Fatalf("services.tomcat.home = (%q, focused=%v), want (/opt/tomcat10, true)", homeInput.Text, homeInput.Focused)
	}

	app.Press("id:services.tomcat.port")
	for range 4 {
		app.Key("backspace")
	}
	if got := app.Find("id:services.tomcat.port").Text; got != "" {
		t.Fatalf("port draft did not allow clearing digits: got %q", got)
	}
	app.Type("id:services.tomcat.port", "9095")
	portInput := app.Find("id:services.tomcat.port")
	if !portInput.Focused || portInput.Text != "9095" {
		t.Fatalf("port input = (%q, focused=%v), want (9095, true)", portInput.Text, portInput.Focused)
	}
	var savedPort int
	app.Post(func() {
		tc, _ := w.selectedTomcatConfig(w.project.Get())
		savedPort = tc.Port
	})
	app.Settle()
	if savedPort != 9095 {
		t.Fatalf("persisted Tomcat port = %d, want 9095", savedPort)
	}

	// 3. Concurrent Redeploy must not let the previous instance's exit overwrite the fresh instance to Stopped.
	if runtime.GOOS != "windows" {
		fakeHome := t.TempDir()
		binDir := filepath.Join(fakeHome, "bin")
		if err := os.MkdirAll(binDir, 0o755); err != nil {
			t.Fatal(err)
		}
		runCountFile := filepath.Join(t.TempDir(), "tomcat-runs.log")
		catalinaScript := filepath.Join(binDir, "catalina.sh")
		body := `#!/bin/sh
if [ "$1" = "stop" ]; then
  exit 0
fi
echo "run" >> "` + runCountFile + `"
echo "Catalina started instance $(wc -l < "` + runCountFile + `" | tr -d ' ')"
exec sleep 30
`
		if err := os.WriteFile(catalinaScript, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
		var tomcatID string
		app.Post(func() {
			tree := w.project.Get()
			w.updateSelectedTomcat(tree, func(c *workspace.TomcatConfig) {
				c.CatalinaHome = fakeHome
				c.BeforeLaunchTool = ""
				c.BeforeLaunchGoals = ""
			})
			tc, _ := w.selectedTomcatConfig(tree)
			tomcatID = tc.ID
		})
		app.Settle()

		app.Press("id:services.tomcat.start")
		app.WaitFor("id:services.tomcat.logs >> text:Catalina started instance 1", uiWait)

		// Redeploy while instance 1 is running -> instance 2 starts and stays running even after instance 1 exits.
		app.Press("id:services.tomcat.redeploy")
		app.WaitFor("id:services.tomcat.logs >> text:Catalina started instance 2", uiWait)
		time.Sleep(250 * time.Millisecond)
		var stillRunning bool
		app.Post(func() {
			stillRunning = w.project.Get().services.tomcatRuntime(w.cx, tomcatID).running.GetUntracked()
		})
		app.Settle()
		if !stillRunning {
			t.Fatal("previous Tomcat instance exit overwrote freshly redeployed instance to Stopped")
		}

		// Cleanly stop Tomcat before testing Restricted Mode debug block.
		app.Press("id:services.tomcat.stop")
		app.WaitUntil(uiWait, func() bool {
			return !w.project.Get().services.tomcatRuntime(w.cx, tomcatID).running.GetUntracked()
		})
	}

	// 4. Restricted Mode blocks Tomcat Debug button.
	app.Post(func() {
		tree := w.project.Get()
		tree.root.SetRestricted(true)
		tree.tools = nil
		tree.trusted.Set(false)
	})
	app.WaitFor("id:project-trust.banner", uiWait)
	app.Press("id:services.tomcat.debug")
	app.WaitFor("id:services.tomcat.error", uiWait)
}
