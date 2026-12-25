package workbench

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func TestEndpointsFiltersGroupingAndDetailTabs(t *testing.T) {
	root := t.TempDir()

	// Module 1: Spring Boot with DTO, Javadoc, params, and application.properties port
	writeSearchFixture(t, root, "billing-service/pom.xml", `<project><artifactId>billing-service</artifactId></project>`)
	writeSearchFixture(t, root, "billing-service/src/main/resources/application.properties", "server.port=8091\n")
	writeSearchFixture(t, root, "billing-service/src/main/java/CreatePaymentReq.java", `public record CreatePaymentReq(String orderId, int amount) {}`)
	writeSearchFixture(t, root, "billing-service/src/main/java/PaymentController.java", `import org.springframework.web.bind.annotation.*;
@RestController
@RequestMapping("/payments")
public class PaymentController {
    /** Charge an order in cents. */
    @PostMapping("/{tenant}")
    public String charge(@PathVariable String tenant, @RequestParam(defaultValue = "false") boolean dryRun, @RequestBody CreatePaymentReq req) {
        return "ok";
    }
}
`)

	// Module 2: Go HTTP + WebSocket
	writeSearchFixture(t, root, "go-gateway/go.mod", "module example.com/org/go-gateway\n\ngo 1.24\n")
	writeSearchFixture(t, root, "go-gateway/main.go", `package main
import (
	"net/http"
	"github.com/gorilla/websocket"
)
func handleStream(w http.ResponseWriter, r *http.Request) {
	_, _ = upgrader.Upgrade(w, r, nil)
}
func main() {
	http.HandleFunc("GET /gateway/ping", handlePing)
	http.HandleFunc("/ws/stream", handleStream)
}
`)

	// Client call & OpenAPI spec
	writeSearchFixture(t, root, "web/client.ts", `export function notify() { return fetch("https://hooks.example.test/v1/notify", { method: "POST" }); }`)
	writeSearchFixture(t, root, "specs/openapi.yaml", `openapi: 3.0.3
info:
  title: Spec API
  version: 1.0.0
paths:
  /spec/health:
    get:
      operationId: specHealth
      summary: Spec health check
      responses:
        "200":
          description: OK
`)

	var w *workbench
	app := startWorkbenchProjectWithHandle(t, root, func(wb *workbench) { w = wb })
	saveDest := filepath.Join(root, "exported-openapi.yaml")
	app.SaveFile = func(nsgotest.FileSave) string { return saveDest }

	app.Post(func() { w.runAction(endpointsToolID) })
	app.WaitFor("id:endpoints-tool-window", uiWait)
	app.WaitFor(`id:endpoints.list >> text:"/payments/{tenant}"`, uiWait)
	app.WaitFor(`id:endpoints.list >> text:"/ws/stream"`, uiWait)
	app.WaitFor(`id:endpoints.list >> text:"/spec/health"`, uiWait)

	// 1. Multi-token query ("POST /payments") narrows accurately
	app.Type("id:endpoints.query", "POST /payments")
	app.WaitForGone(`id:endpoints.list >> text:"/gateway/ping"`, uiWait)
	app.WaitFor(`id:endpoints.list >> text:"/payments/{tenant}"`, uiWait)
	app.Clear("id:endpoints.query")
	app.WaitFor(`id:endpoints.list >> text:"/gateway/ping"`, uiWait)

	// 2. Type filter (WebSocket)
	app.Press("id:endpoints.type")
	app.WaitFor("role:option WebSocket", uiWait)
	app.Press("role:option WebSocket")
	app.WaitForGone(`id:endpoints.list >> text:"/payments/{tenant}"`, uiWait)
	app.WaitFor(`id:endpoints.list >> text:"/ws/stream"`, uiWait)
	app.Press("id:endpoints.type")
	app.WaitFor(`role:option "All types"`, uiWait)
	app.Press(`role:option "All types"`)
	app.WaitFor(`id:endpoints.list >> text:"/payments/{tenant}"`, uiWait)

	// 3. Direction filter (Client)
	app.Press("id:endpoints.direction")
	app.WaitFor("role:option Client", uiWait)
	app.Press("role:option Client")
	app.WaitForGone(`id:endpoints.list >> text:"/payments/{tenant}"`, uiWait)
	app.WaitFor(`id:endpoints.list >> text:"/v1/notify"`, uiWait)
	app.Press("id:endpoints.direction")
	app.WaitFor(`role:option "All scopes"`, uiWait)
	app.Press(`role:option "All scopes"`)
	app.WaitFor(`id:endpoints.list >> text:"/payments/{tenant}"`, uiWait)

	// 4. Module filter (billing-service)
	app.Press("id:endpoints.module")
	app.WaitFor("role:option billing-service", uiWait)
	app.Press("role:option billing-service")
	app.WaitForGone(`id:endpoints.list >> text:"/gateway/ping"`, uiWait)
	app.WaitFor(`id:endpoints.list >> text:"/payments/{tenant}"`, uiWait)
	app.Press("id:endpoints.module")
	app.WaitFor(`role:option "All modules"`, uiWait)
	app.Press(`role:option "All modules"`)
	app.WaitFor(`id:endpoints.list >> text:"/gateway/ping"`, uiWait)

	// 5. Default IDEA-style grouping (Module -> Framework -> File) renders nested group rows out of the box,
	// supports selecting group headers for arrow navigation, resolves the group's first endpoint into the Detail Pane,
	// and supports switching to flat (None) mode.
	app.WaitFor(`id:endpoints.list >> text:"billing-service"`, uiWait)
	app.WaitFor(`id:endpoints.list >> text:"go-gateway"`, uiWait)
	app.WaitFor(`id:endpoints.list >> text:"PaymentController.java"`, uiWait)
	app.WaitFor(`id:endpoints.list >> text:"/payments/{tenant}"`, uiWait)
	app.Post(func() {
		w.project.Get().endpoints.selected.Set("group:module:billing-service")
	})
	app.WaitUntil(uiWait, func() bool {
		return w.project.Get().endpoints.selected.Get() == "group:module:billing-service" &&
			app.Find("id:endpoints.doc.path").Text == "/payments/{tenant}"
	})
	app.Post(func() {
		w.updateEndpointsOptions(func(o *endpointsViewOptions) {
			o.GroupByModule = false
			o.GroupByFramework = false
			o.GroupByType = false
			o.GroupByFile = false
			o.GroupByPrefix = false
		})
	})
	app.WaitForGone(`id:endpoints.list >> text:"billing-service"`, uiWait)
	app.WaitFor(`id:endpoints.list >> text:"/payments/{tenant}"`, uiWait)

	// 6. Documentation detail tab shows Base URL, summary, params, DTO sample JSON, and clickable source link
	app.Press(`id:endpoints.list >> text:"/payments/{tenant}"`)
	app.WaitFor("id:endpoints.detail.doc", uiWait)
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:endpoints.doc.url").Text == "http://localhost:8091/payments/{tenant}" &&
			app.Find("id:endpoints.doc.summary").Text == "Charge an order in cents." &&
			strings.Contains(app.Find("id:endpoints.doc.sample-json").Text, `"orderId"`)
	})
	app.WaitFor(`id:endpoints.doc.params >> text:"dryRun"`, uiWait)

	// 7. OpenAPI tab: YAML -> JSON format switch (reactive LanguageFunc, zero remount) and safe SaveFile export
	app.Press("id:endpoints.tab.openapi")
	app.WaitFor("id:endpoints.detail.openapi", uiWait)
	app.WaitFor(`id:endpoints.openapi.editor >> text:"openapi: 3.0.3"`, uiWait)
	app.Press("id:endpoints.openapi.json")
	app.WaitForGone(`id:endpoints.openapi.editor >> text:"openapi: 3.0.3"`, uiWait)
	app.WaitFor(`id:endpoints.openapi.editor >> text:3.0.3`, uiWait)

	app.Post(func() { w.exportFullOpenAPI(w.project.Get(), "yaml", "save") })
	app.WaitUntil(uiWait, func() bool {
		data, err := os.ReadFile(saveDest)
		return err == nil && strings.Contains(string(data), "/payments/{tenant}")
	})

	// 8. Examples tab: switch cURL -> Python
	app.Press("id:endpoints.tab.examples")
	app.WaitFor("id:endpoints.detail.examples", uiWait)
	app.WaitFor(`id:endpoints.examples.editor >> text:"curl -X POST"`, uiWait)
	app.Post(func() { w.project.Get().endpoints.exampleLang.Set("python") })
	app.WaitFor(`id:endpoints.examples.editor >> text:"import requests"`, uiWait)
}

func TestEndpointsEmbeddedHTTPClientRunHistoryIsolationAndTrustGates(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		rw.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(rw).Encode(map[string]any{
			"ok":    true,
			"path":  r.URL.Path,
			"token": r.Header.Get("X-Token"),
		})
	}))
	t.Cleanup(srv.Close)

	root := t.TempDir()
	writeSearchFixture(t, root, "main.go", `package main
import "net/http"
func main() {
    http.HandleFunc("GET /alpha", handleAlpha)
    http.HandleFunc("GET /beta", handleBeta)
}
`)
	writeSearchFixture(t, root, "http-client.env.json", `{"dev":{"host":"`+srv.URL+`","token":"dev-secret"}}`)

	var w *workbench
	var openedURL string
	var saveCalled atomic.Bool
	app := startWorkbenchProjectWithHandle(t, root, func(wb *workbench) { w = wb })
	app.OpenURL = func(target string) bool { openedURL = target; return true }
	app.SaveFile = func(nsgotest.FileSave) string { saveCalled.Store(true); return filepath.Join(root, "blocked.yaml") }

	app.Post(func() { w.runAction(endpointsToolID) })
	app.WaitFor(`id:endpoints.list >> text:"/alpha"`, uiWait)
	app.WaitFor(`id:endpoints.list >> text:"/beta"`, uiWait)

	// Switch to embedded HTTP Client tab and run /alpha
	app.Press(`id:endpoints.list >> text:"/alpha"`)
	app.Press("id:endpoints.tab.http")
	app.WaitFor("id:endpoints.detail.http", uiWait)
	app.WaitUntil(uiWait, func() bool {
		return len(w.project.Get().endpoints.httpEnvOptions.Get()) > 0
	})

	var alphaID, betaID string
	app.Post(func() {
		tree := w.project.Get()
		tree.endpoints.httpEnv.Set("dev")
		for _, ep := range tree.endpoints.items.Get() {
			if ep.Path == "/alpha" {
				alphaID = ep.ID()
			} else if ep.Path == "/beta" {
				betaID = ep.ID()
			}
		}
		tree.endpoints.selected.Set(alphaID)
		tree.endpoints.lastEndpointID.Set(alphaID)
		tree.endpoints.httpDrafts.Set(map[string]string{
			alphaID: "GET {{host}}/alpha\nX-Token: {{token}}\nAccept: application/json\n",
		})
	})

	app.Press("id:endpoints.http.run")
	app.WaitFor("id:http-status", uiWait)
	app.WaitUntil(uiWait, func() bool {
		ex := w.project.Get().endpoints.httpExchanges.Get()[alphaID]
		return ex != nil && strings.Contains(ex.formatted, "dev-secret")
	})
	if hits.Load() != 1 {
		t.Fatalf("expected 1 HTTP hit, got %d", hits.Load())
	}

	// Per-endpoint response isolation: selecting /beta must NOT show /alpha's response
	app.Post(func() {
		tree := w.project.Get()
		tree.endpoints.selected.Set(betaID)
		tree.endpoints.lastEndpointID.Set(betaID)
	})
	app.WaitForGone("id:http-status", uiWait)

	// Switching back to /alpha restores /alpha's cached response
	app.Post(func() {
		tree := w.project.Get()
		tree.endpoints.selected.Set(alphaID)
		tree.endpoints.lastEndpointID.Set(alphaID)
	})
	app.WaitFor("id:http-status", uiWait)

	// Verify exchange persisted into project HTTP Client history
	app.WaitUntil(uiWait, func() bool {
		entries, err := w.project.Get().http.store.List()
		return err == nil && len(entries) >= 1
	})

	// Dangerous non-http(s) URL scheme must never open in browser even when trusted
	app.Post(func() {
		w.openEndpointInBrowser(w.project.Get(), workspace.Endpoint{
			Method:   "GET",
			Protocol: workspace.EndpointProtocolHTTP,
			BaseURL:  "javascript:alert(1)",
			Path:     "/",
		})
	})
	if openedURL != "" {
		t.Fatalf("dangerous URL scheme opened in browser: %q", openedURL)
	}

	// Revoke trust (Restricted Mode): Run, Copy as cURL, Save OpenAPI, and Open in Browser must all be blocked
	app.Post(func() {
		tree := w.project.Get()
		w.setProjectTrust(tree.canonical, false, false)
	})
	app.WaitUntil(uiWait, func() bool { return !w.project.Get().trusted.Get() })

	// 1) Embedded Run blocked
	app.Press("id:endpoints.http.run")
	app.WaitFor("id:project-trust.dialog", uiWait)
	app.WaitFor("id:endpoints.http.status", uiWait)
	if hits.Load() != 1 {
		t.Fatalf("Restricted Mode allowed HTTP request execution: hits=%d, want 1", hits.Load())
	}
	app.Press("id:project-trust.cancel")
	app.WaitForGone("id:project-trust.dialog", uiWait)

	// 2) Copy as cURL blocked
	app.Press("id:endpoints.http.curl")
	app.WaitFor("id:project-trust.dialog", uiWait)
	app.Press("id:project-trust.cancel")
	app.WaitForGone("id:project-trust.dialog", uiWait)

	// 3) Save OpenAPI blocked before touching SaveFile
	app.Post(func() { w.exportFullOpenAPI(w.project.Get(), "yaml", "save") })
	app.WaitFor("id:project-trust.dialog", uiWait)
	if saveCalled.Load() {
		t.Fatal("Restricted Mode allowed OpenAPI SaveFile")
	}
	app.Press("id:project-trust.cancel")
	app.WaitForGone("id:project-trust.dialog", uiWait)

	// 4) Open in Browser blocked
	app.Post(func() {
		w.openEndpointInBrowser(w.project.Get(), workspace.Endpoint{
			Method:   "GET",
			Protocol: workspace.EndpointProtocolHTTP,
			BaseURL:  "http://localhost:8080",
			Path:     "/alpha",
		})
	})
	app.WaitFor("id:project-trust.dialog", uiWait)
	if openedURL != "" {
		t.Fatalf("Restricted Mode allowed Open in Browser: %q", openedURL)
	}
}

func TestEndpointsMultiProjectBackgroundCompletion(t *testing.T) {
	gate := make(chan struct{})
	var closeGateOnce sync.Once
	releaseGate := func() { closeGateOnce.Do(func() { close(gate) }) }
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		select {
		case <-gate:
		case <-r.Context().Done():
			return
		}
		rw.Header().Set("Content-Type", "application/json")
		_, _ = rw.Write([]byte(`{"project":"A"}`))
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(releaseGate)

	rootA := t.TempDir()
	rootB := t.TempDir()
	writeSearchFixture(t, rootA, "main.go", `package main
import "net/http"
func main() { http.HandleFunc("GET /proj-a", handleA) }
`)
	writeSearchFixture(t, rootB, "main.go", `package main
import "net/http"
func main() { http.HandleFunc("GET /proj-b", handleB) }
`)

	var w *workbench
	var treeA *projectTree
	app := startWorkbenchProjectWithHandle(t, rootA, func(wb *workbench) { w = wb })
	app.Post(func() {
		treeA = w.project.Get()
		w.runAction(endpointsToolID)
	})
	app.WaitFor(`id:endpoints.list >> text:"/proj-a"`, uiWait)

	// Start an in-flight HTTP request and refresh on Project A, then switch active project tab to Project B.
	var epA workspace.Endpoint
	app.Post(func() {
		epA = treeA.endpoints.items.Get()[0]
		w.runEndpointHTTPRequest(treeA, epA, "GET "+srv.URL+"/proj-a\n")
		w.refreshEndpoints(treeA)
		canonicalB, err := filepath.EvalSymlinks(rootB)
		if err != nil {
			canonicalB = rootB
		}
		w.setProjectTrust(canonicalB, true, false)
		w.openProjectInTab(rootB)
	})
	app.WaitUntil(uiWait, func() bool {
		cur := w.project.Get()
		return cur != nil && cur != treeA
	})

	// Release server gate while Project B is foreground; Project A must finish cleanly (never stuck).
	releaseGate()
	app.WaitUntil(uiWait, func() bool {
		return !treeA.endpoints.loading.Get() &&
			treeA.endpoints.httpRunning.Get() == nil &&
			treeA.endpoints.httpExchanges.Get()[epA.ID()] != nil
	})
}

func TestEndpointsIncrementalRefreshOnInvalidate(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "main.go", `package main
import "net/http"
func main() {
    http.HandleFunc("GET /initial", handleInit)
}
`)

	var w *workbench
	app := startWorkbenchProjectWithHandle(t, root, func(wb *workbench) { w = wb })

	app.Post(func() { w.runAction(endpointsToolID) })
	app.WaitFor(`id:endpoints.list >> text:"/initial"`, uiWait)

	// Update file on disk and trigger incremental invalidation (same path as save/syncProject)
	writeSearchFixture(t, root, "main.go", `package main
import "net/http"
func main() {
    http.HandleFunc("GET /initial", handleInit)
    http.HandleFunc("POST /added-live", handleAdded)
}
`)
	app.Post(func() { w.project.Get().endpoints.invalidate("main.go") })
	app.WaitFor(`id:endpoints.list >> text:"/added-live"`, uiWait)
}

func TestEndpointsDefaultGroupingSingleAndMultiModuleWithPersistence(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless Endpoints grouping & persistence test")
	}

	// Unit verify buildEndpointsTree hierarchy for single-module (Spring + Spring Client + OpenAPI)
	// and multi-module layouts under default IDEA-style options.
	defaults := defaultEndpointsViewOptions()
	if !defaults.GroupByModule || !defaults.GroupByFramework || !defaults.GroupByFile || !defaults.AutoscrollToSource {
		t.Fatalf("unexpected defaultEndpointsViewOptions: %+v", defaults)
	}
	singleModuleEps := []workspace.Endpoint{
		{Method: "GET", Path: "/api/orders", Framework: "Spring", Protocol: workspace.EndpointProtocolHTTP, Module: "shop-app", File: "src/main/java/OrderController.java", Line: 5},
		{Method: "POST", Path: "/api/orders", Framework: "Spring", Protocol: workspace.EndpointProtocolHTTP, Module: "shop-app", File: "src/main/java/OrderController.java", Line: 10},
		{Method: "POST", Path: "/rpc/stock", Framework: "Spring Client", Protocol: workspace.EndpointProtocolHTTP, Direction: workspace.EndpointDirectionClient, Module: "shop-app", File: "src/main/java/StockClient.java", Line: 8},
		{Method: "GET", Path: "/v1/catalog", Framework: "OpenAPI", Protocol: workspace.EndpointProtocolOpenAPI, Direction: workspace.EndpointDirectionSpec, Module: "shop-app", File: "specs/catalog.yaml", Line: 6},
	}
	singleSnap := buildEndpointsTree(singleModuleEps, defaults)
	if len(singleSnap.items) != 1 || singleSnap.items[0].Label != "shop-app" || len(singleSnap.items[0].Children) != 3 {
		t.Fatalf("expected 1 module with 3 framework groups (OpenAPI, Spring, Spring Client), got %+v", singleSnap.items)
	}
	if singleSnap.groups[singleSnap.items[0].ID].count != 4 {
		t.Fatalf("expected module count=4, got %+v", singleSnap.groups[singleSnap.items[0].ID])
	}
	// Verify File level exists under Spring so controllers are grouped by file rather than flat.
	var foundOrderFile bool
	for _, fwNode := range singleSnap.items[0].Children {
		if fwNode.Label == "Spring" && len(fwNode.Children) == 1 && fwNode.Children[0].Label == "OrderController.java" && len(fwNode.Children[0].Children) == 2 {
			foundOrderFile = true
		}
	}
	if !foundOrderFile {
		t.Fatalf("expected Spring -> OrderController.java (2 endpoints), got %+v", singleSnap.items[0].Children)
	}

	// Headless UI test: single-module Spring + Spring Client + OpenAPI project with Group By menu,
	// manual collapse preservation across refresh & filter-clear, and persistence across restart.
	root := t.TempDir()
	writeSearchFixture(t, root, "pom.xml", `<project><artifactId>shop-app</artifactId></project>`)
	writeSearchFixture(t, root, "src/main/java/OrderController.java", `import org.springframework.web.bind.annotation.*;
@RestController
@RequestMapping("/api/orders")
public class OrderController {
    @GetMapping("/list")
    public String listOrders() { return "ok"; }
}
`)
	writeSearchFixture(t, root, "src/main/java/StockClient.java", `import org.springframework.cloud.openfeign.FeignClient;
import org.springframework.web.bind.annotation.*;
@FeignClient(name = "stock-svc", path = "/stock")
public interface StockClient {
    @GetMapping("/ping")
    String ping();
}
`)
	writeSearchFixture(t, root, "specs/catalog.yaml", `openapi: 3.0.3
info:
  title: Catalog
  version: 1.0.0
paths:
  /v1/catalog:
    get:
      operationId: listCatalog
      summary: List catalog
`)

	storageName := t.Name()
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(storageName, 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1240, 780))

	app.WaitFor("id:folder-entries", uiWait)
	app.Post(func() { w.runAction(endpointsToolID) })
	app.WaitFor("id:endpoints-tool-window", uiWait)

	// Default grouping renders Module -> Framework -> File hierarchy with endpoints auto-expanded.
	app.WaitFor(`id:endpoints.list >> text:"shop-app"`, uiWait)
	app.WaitFor(`id:endpoints.list >> text:"Spring"`, uiWait)
	app.WaitFor(`id:endpoints.list >> text:"Spring Client"`, uiWait)
	app.WaitFor(`id:endpoints.list >> text:"OpenAPI"`, uiWait)
	app.WaitFor(`id:endpoints.list >> text:"OrderController.java"`, uiWait)
	app.WaitFor(`id:endpoints.list >> text:"catalog.yaml"`, uiWait)
	app.WaitFor(`id:endpoints.list >> text:"/api/orders/list"`, uiWait)
	app.WaitFor(`id:endpoints.list >> text:"/stock/ping"`, uiWait)
	app.WaitFor(`id:endpoints.list >> text:"/v1/catalog"`, uiWait)

	// Clicking a group header ("OpenAPI") collapses its subtree without opening any editor tab.
	app.Press(`id:endpoints.list >> text:"OpenAPI"`)
	app.WaitForGone(`id:endpoints.list >> text:"/v1/catalog"`, uiWait)
	if tab := w.active.Get(); tab != nil {
		t.Fatalf("clicking OpenAPI group header unexpectedly opened editor tab %q", tab.path.Get())
	}

	// Background refresh must preserve the manual collapse of OpenAPI.
	app.Post(func() { w.refreshEndpoints(w.project.Get()) })
	app.WaitUntil(uiWait, func() bool { return !w.project.Get().endpoints.loading.Get() })
	if app.Exists(`id:endpoints.list >> text:"/v1/catalog"`) {
		t.Fatal("background refresh clobbered manual OpenAPI group collapse")
	}

	// Filtering temporarily expands matching groups; Collapse All while filtering must NOT pollute
	// collapsedByUser, so clearing the filter restores pre-filter expanded Spring and collapsed OpenAPI.
	app.Type("id:endpoints.query", "orders")
	app.WaitFor(`id:endpoints.list >> text:"/api/orders/list"`, uiWait)
	app.Press("id:endpoints.group-by")
	app.WaitFor(`role:menuitem "Collapse All"`, uiWait)
	app.Press(`role:menuitem "Collapse All"`)
	app.WaitForGone(`id:endpoints.list >> text:"/api/orders/list"`, uiWait)
	app.Clear("id:endpoints.query")
	app.WaitFor(`id:endpoints.list >> text:"/api/orders/list"`, uiWait)
	app.WaitForGone(`id:endpoints.list >> text:"/v1/catalog"`, uiWait)

	// Filtering for catalog temporarily expands OpenAPI; clearing restores OpenAPI collapsed.
	app.Type("id:endpoints.query", "catalog")
	app.WaitFor(`id:endpoints.list >> text:"/v1/catalog"`, uiWait)
	app.Clear("id:endpoints.query")
	app.WaitForGone(`id:endpoints.list >> text:"/v1/catalog"`, uiWait)
	app.WaitFor(`id:endpoints.list >> text:"/api/orders/list"`, uiWait)

	// Group By menu: Expand All restores OpenAPI; Collapse All hides all leaves; None renders flat;
	// toggling Module off persists across restart.
	app.Press("id:endpoints.group-by")
	app.WaitFor(`role:menuitem "Expand All"`, uiWait)
	app.Press(`role:menuitem "Expand All"`)
	app.WaitFor(`id:endpoints.list >> text:"/v1/catalog"`, uiWait)

	app.Press("id:endpoints.group-by")
	app.WaitFor(`role:menuitem "Collapse All"`, uiWait)
	app.Press(`role:menuitem "Collapse All"`)
	app.WaitForGone(`id:endpoints.list >> text:"/api/orders/list"`, uiWait)

	app.Press("id:endpoints.group-by")
	app.WaitFor(`role:menuitemcheckbox "None"`, uiWait)
	app.Press(`role:menuitemcheckbox "None"`)
	app.WaitForGone(`id:endpoints.list >> text:"shop-app"`, uiWait)
	app.WaitFor(`id:endpoints.list >> text:"/api/orders/list"`, uiWait)
	app.WaitFor(`id:endpoints.list >> text:"/v1/catalog"`, uiWait)

	// Enable Framework + Path Prefix via toolbar Group By menu and verify persistence on reload.
	app.Press("id:endpoints.group-by")
	app.WaitFor(`role:menuitemcheckbox "Framework"`, uiWait)
	app.Press(`role:menuitemcheckbox "Framework"`)
	app.WaitFor(`id:endpoints.list >> text:"Spring"`, uiWait)

	app.Press("id:endpoints.group-by")
	app.WaitFor(`role:menuitemcheckbox "Path Prefix"`, uiWait)
	app.Press(`role:menuitemcheckbox "Path Prefix"`)
	app.WaitFor(`id:endpoints.list >> text:"/api"`, uiWait)

	// Verify persisted payload in storage and reload workbench seeding that stored payload.
	var savedOpts string
	var hasSavedOpts bool
	app.Post(func() {
		savedOpts, hasSavedOpts = w.cx.Storage().GetItem("endpointsViewOptions")
	})
	app.Settle()
	if !hasSavedOpts || savedOpts == "" {
		t.Fatalf("expected endpointsViewOptions to be persisted in storage")
	}

	var w2 *workbench
	app2 := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(storageName, 0)
		cx.Storage().Clear()
		_ = cx.Storage().SetItem("endpointsViewOptions", savedOpts)
		cx.SetLocale("en")
		w2 = newWorkbench(cx)
		openTrustedFixture(t, w2, root)
		return w2.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1240, 780))
	app2.WaitFor("id:folder-entries", uiWait)
	gotOpts := w2.endpointsOptions.GetUntracked()
	if gotOpts.GroupByModule || !gotOpts.GroupByFramework || gotOpts.GroupByFile || !gotOpts.GroupByPrefix {
		t.Fatalf("persisted endpointsOptions after reload = %+v, want Framework=true Prefix=true only", gotOpts)
	}
}

func TestEndpointsClickNavigateAutoscrollToggleAndKeyboardFlow(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless Endpoints click-to-navigate test")
	}
	root := t.TempDir()
	writeSearchFixture(t, root, "pom.xml", `<project><artifactId>nav-demo</artifactId></project>`)
	writeSearchFixture(t, root, "src/main/java/OrderController.java", strings.Join([]string{
		"import org.springframework.web.bind.annotation.*;",
		"@RestController",
		`@RequestMapping("/api/orders")`,
		"public class OrderController {",
		`    @GetMapping("/list")`,
		"    public String listOrders() {",
		`        return "list";`,
		"    }",
		`    @PostMapping("/create")`,
		"    public String createOrder() {",
		`        return "created";`,
		"    }",
		"}",
	}, "\n")+"\n")
	writeSearchFixture(t, root, "src/main/java/InventoryClient.java", strings.Join([]string{
		"import org.springframework.cloud.openfeign.FeignClient;",
		"import org.springframework.web.bind.annotation.*;",
		"@FeignClient(",
		`    name = "inventory",`,
		`    path = "/inv"`,
		")",
		"public interface InventoryClient {",
		"    @RequestMapping(",
		`        value = "/check",`,
		"        method = RequestMethod.POST",
		"    )",
		"    String checkStock();",
		"}",
	}, "\n")+"\n")
	writeSearchFixture(t, root, "specs/api.yaml", strings.Join([]string{
		"openapi: 3.0.3",
		"info:",
		"  title: Nav API",
		"  version: 1.0.0",
		"paths:",
		"  /spec/first:",
		"    get:",
		"      operationId: getFirst",
		"      summary: First spec endpoint",
		"  /spec/second:",
		"    post:",
		"      operationId: postSecond",
		"      summary: Second spec endpoint",
	}, "\n")+"\n")

	storageName := t.Name()
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(storageName, 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1280, 820))

	app.WaitFor("id:folder-entries", uiWait)
	app.Post(func() { w.runAction(endpointsToolID) })
	app.WaitFor("id:endpoints-tool-window", uiWait)
	app.WaitFor(`id:endpoints.list >> text:"/api/orders/create"`, uiWait)
	app.WaitFor(`id:endpoints.list >> text:"/inv/check"`, uiWait)
	app.WaitFor(`id:endpoints.list >> text:"/spec/second"`, uiWait)

	// 1. Single-click Spring Controller endpoint -> opens OrderController.java at exact line 9 AND updates detail pane.
	app.Press(`id:endpoints.list >> text:"/api/orders/create"`)
	app.WaitUntil(uiWait, func() bool {
		tab := w.active.Get()
		return tab != nil &&
			strings.HasSuffix(tab.path.Get(), "OrderController.java") &&
			tab.caret.Get().Line == 9 &&
			app.Find("id:endpoints.doc.path").Text == "/api/orders/create"
	})

	// 2. Single-click Spring Feign Client endpoint -> opens InventoryClient.java at exact method line 11.
	app.Press(`id:endpoints.list >> text:"/inv/check"`)
	app.WaitUntil(uiWait, func() bool {
		tab := w.active.Get()
		return tab != nil &&
			strings.HasSuffix(tab.path.Get(), "InventoryClient.java") &&
			tab.caret.Get().Line == 11 &&
			app.Find("id:endpoints.doc.path").Text == "/inv/check"
	})

	// 3. Single-click OpenAPI YAML endpoints -> opens specs/api.yaml at line 6, then moves to line 10 on second click.
	app.Press(`id:endpoints.list >> text:"/spec/first"`)
	app.WaitUntil(uiWait, func() bool {
		tab := w.active.Get()
		return tab != nil &&
			strings.HasSuffix(tab.path.Get(), "specs/api.yaml") &&
			tab.caret.Get().Line == 6 &&
			app.Find("id:endpoints.doc.path").Text == "/spec/first"
	})
	app.Press(`id:endpoints.list >> text:"/spec/second"`)
	app.WaitUntil(uiWait, func() bool {
		tab := w.active.Get()
		return tab != nil &&
			strings.HasSuffix(tab.path.Get(), "specs/api.yaml") &&
			tab.caret.Get().Line == 10 &&
			app.Find("id:endpoints.doc.path").Text == "/spec/second"
	})

	// 4. Clicking a group header row ("Spring") toggles/selects it and does NOT change the open editor file or line.
	app.Press(`id:endpoints.list >> text:"Spring"`)
	app.WaitForGone(`id:endpoints.list >> text:"/api/orders/create"`, uiWait)
	if tab := w.active.Get(); tab == nil || !strings.HasSuffix(tab.path.Get(), "specs/api.yaml") || tab.caret.Get().Line != 10 {
		t.Fatalf("clicking group header changed editor: tab=%v", tab)
	}
	// Re-expand Spring group.
	app.Press(`id:endpoints.list >> text:"Spring"`)
	app.WaitFor(`id:endpoints.list >> text:"/api/orders/create"`, uiWait)

	// 5. Smooth keyboard Up/Down navigation in tree: pressing Up from /spec/second moves to /spec/first
	// and updates editor WITHOUT losing tree focus so pressing Up again moves to api.yaml group header!
	app.Press(`id:endpoints.list >> text:"/spec/second"`)
	app.WaitUntil(uiWait, func() bool {
		return strings.Contains(w.project.Get().endpoints.selected.Get(), "/spec/second")
	})
	app.Key("Up")
	app.WaitUntil(uiWait, func() bool {
		tab := w.active.Get()
		return strings.Contains(w.project.Get().endpoints.selected.Get(), "/spec/first") &&
			tab != nil && strings.HasSuffix(tab.path.Get(), "specs/api.yaml") && tab.caret.Get().Line == 6
	})
	app.Key("Up")
	app.WaitUntil(uiWait, func() bool {
		return strings.HasPrefix(w.project.Get().endpoints.selected.Get(), "group:")
	})

	// 6. Toggle "Navigate with Single Click" OFF via options (...) menu:
	// single-click updates detail pane WITHOUT changing the editor; double-click and Enter still navigate!
	app.Press("id:endpoints.view-options")
	app.WaitFor(`role:menuitemcheckbox "Navigate with Single Click"`, uiWait)
	app.Press(`role:menuitemcheckbox "Navigate with Single Click"`)
	app.WaitUntil(uiWait, func() bool { return !w.endpointsOptions.Get().AutoscrollToSource })

	app.Press(`id:endpoints.list >> text:"/api/orders/list"`)
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:endpoints.doc.path").Text == "/api/orders/list"
	})
	// Editor must still be on specs/api.yaml!
	if tab := w.active.Get(); tab == nil || !strings.HasSuffix(tab.path.Get(), "specs/api.yaml") {
		t.Fatalf("single click navigated editor while Navigate with Single Click was OFF: tab=%v", tab)
	}

	// Double-click still jumps to OrderController.java line 5 and focuses editor.
	app.DoublePress(`id:endpoints.list >> text:"/api/orders/list"`)
	app.WaitUntil(uiWait, func() bool {
		tab := w.active.Get()
		return tab != nil &&
			strings.HasSuffix(tab.path.Get(), "OrderController.java") &&
			tab.caret.Get().Line == 5
	})

	// Enter key on a selected endpoint still jumps to InventoryClient.java line 11.
	app.Press(`id:endpoints.list >> text:"/inv/check"`)
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:endpoints.doc.path").Text == "/inv/check"
	})
	if tab := w.active.Get(); tab == nil || !strings.HasSuffix(tab.path.Get(), "OrderController.java") {
		t.Fatalf("single click navigated editor while Autoscroll OFF")
	}
	app.Key("Enter")
	app.WaitUntil(uiWait, func() bool {
		tab := w.active.Get()
		return tab != nil &&
			strings.HasSuffix(tab.path.Get(), "InventoryClient.java") &&
			tab.caret.Get().Line == 11
	})

	// F4 key on a selected endpoint still jumps to specs/api.yaml line 10.
	app.Press(`id:endpoints.list >> text:"/spec/second"`)
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:endpoints.doc.path").Text == "/spec/second"
	})
	app.Key("f4")
	app.WaitUntil(uiWait, func() bool {
		tab := w.active.Get()
		return tab != nil &&
			strings.HasSuffix(tab.path.Get(), "specs/api.yaml") &&
			tab.caret.Get().Line == 10
	})

	// Verify AutoscrollToSource=false persisted to storage and survives reload.
	var savedOpts string
	var hasSavedOpts bool
	app.Post(func() {
		savedOpts, hasSavedOpts = w.cx.Storage().GetItem("endpointsViewOptions")
	})
	app.Settle()
	if !hasSavedOpts || savedOpts == "" {
		t.Fatalf("expected endpointsViewOptions to be persisted in storage")
	}

	var w2 *workbench
	app2 := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(storageName, 0)
		cx.Storage().Clear()
		_ = cx.Storage().SetItem("endpointsViewOptions", savedOpts)
		cx.SetLocale("en")
		w2 = newWorkbench(cx)
		openTrustedFixture(t, w2, root)
		return w2.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1240, 780))
	app2.WaitFor("id:folder-entries", uiWait)
	if w2.endpointsOptions.GetUntracked().AutoscrollToSource {
		t.Fatal("expected AutoscrollToSource=false to persist across reload")
	}
}
