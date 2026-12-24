package workbench

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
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

	// 5. Group By Module renders group rows and keeps children visible
	app.Post(func() { w.project.Get().endpoints.groupBy.Set(endpointsGroupModule) })
	app.WaitFor(`id:endpoints.list >> text:"billing-service"`, uiWait)
	app.WaitFor(`id:endpoints.list >> text:"go-gateway"`, uiWait)
	app.WaitFor(`id:endpoints.list >> text:"/payments/{tenant}"`, uiWait)
	app.Post(func() { w.project.Get().endpoints.groupBy.Set(endpointsGroupNone) })

	// 6. Documentation detail tab shows Base URL, summary, params, DTO sample JSON, and clickable source link
	app.Press(`id:endpoints.list >> text:"/payments/{tenant}"`)
	app.WaitFor("id:endpoints.detail.doc", uiWait)
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:endpoints.doc.url").Text == "http://localhost:8091/payments/{tenant}" &&
			app.Find("id:endpoints.doc.summary").Text == "Charge an order in cents." &&
			strings.Contains(app.Find("id:endpoints.doc.sample-json").Text, `"orderId"`)
	})
	app.WaitFor(`id:endpoints.doc.params >> text:"dryRun"`, uiWait)

	// 7. OpenAPI tab: YAML -> JSON format switch and full project export to openapi.yaml
	app.Press("id:endpoints.tab.openapi")
	app.WaitFor("id:endpoints.detail.openapi", uiWait)
	app.WaitFor(`id:endpoints.openapi.editor >> text:"openapi: 3.0.3"`, uiWait)
	app.Press("id:endpoints.openapi.json")
	app.WaitForGone(`id:endpoints.openapi.editor >> text:"openapi: 3.0.3"`, uiWait)
	app.WaitFor(`id:endpoints.openapi.editor >> text:3.0.3`, uiWait)

	app.Post(func() { w.exportFullOpenAPI(w.project.Get(), "yaml", "save") })
	app.WaitUntil(uiWait, func() bool {
		data, err := os.ReadFile(filepath.Join(root, "openapi.yaml"))
		return err == nil && strings.Contains(string(data), "/payments/{tenant}")
	})

	// 8. Examples tab: switch cURL -> Python
	app.Press("id:endpoints.tab.examples")
	app.WaitFor("id:endpoints.detail.examples", uiWait)
	app.WaitFor(`id:endpoints.examples.editor >> text:"curl -X POST"`, uiWait)
	app.Post(func() { w.project.Get().endpoints.exampleLang.Set("python") })
	app.WaitFor(`id:endpoints.examples.editor >> text:"import requests"`, uiWait)
}

func TestEndpointsEmbeddedHTTPClientRunHistoryAndTrustGate(t *testing.T) {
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
    http.HandleFunc("GET /ping", handlePing)
}
`)
	writeSearchFixture(t, root, "http-client.env.json", `{"dev":{"host":"`+srv.URL+`","token":"dev-secret"}}`)

	var w *workbench
	app := startWorkbenchProjectWithHandle(t, root, func(wb *workbench) { w = wb })

	app.Post(func() { w.runAction(endpointsToolID) })
	app.WaitFor(`id:endpoints.list >> text:"/ping"`, uiWait)

	// Switch to embedded HTTP Client tab and configure env + custom request draft
	app.Press("id:endpoints.tab.http")
	app.WaitFor("id:endpoints.detail.http", uiWait)
	app.WaitUntil(uiWait, func() bool {
		return len(w.project.Get().endpoints.httpEnvOptions.Get()) > 0
	})
	app.Post(func() {
		tree := w.project.Get()
		tree.endpoints.httpEnv.Set("dev")
		epID := tree.endpoints.items.Get()[0].ID()
		tree.endpoints.httpDrafts.Set(map[string]string{
			epID: "GET {{host}}/ping\nX-Token: {{token}}\nAccept: application/json\n",
		})
	})

	// Run request from embedded HTTP Client tab
	app.Press("id:endpoints.http.run")
	app.WaitFor("id:http-status", uiWait)
	app.WaitUntil(uiWait, func() bool {
		return strings.Contains(app.Find("id:http-status").Text, "200 OK")
	})
	app.WaitUntil(uiWait, func() bool {
		ex := w.project.Get().endpoints.httpExchange.Get()
		return ex != nil && strings.Contains(ex.formatted, "dev-secret")
	})
	app.WaitFor("id:http-result", uiWait)
	if hits.Load() != 1 {
		t.Fatalf("expected 1 HTTP hit, got %d", hits.Load())
	}

	// Verify exchange persisted into project HTTP Client history
	app.WaitUntil(uiWait, func() bool {
		entries, err := w.project.Get().http.store.List()
		return err == nil && len(entries) >= 1
	})

	// Revoke trust (Restricted Mode): Run & Open in Browser must block and open Trust Project dialog
	app.Post(func() {
		tree := w.project.Get()
		w.setProjectTrust(tree.canonical, false, false)
	})
	app.WaitUntil(uiWait, func() bool { return !w.project.Get().trusted.Get() })

	app.Press("id:endpoints.http.run")
	app.WaitFor("id:project-trust.dialog", uiWait)
	app.WaitFor("id:endpoints.http.status", uiWait)
	if hits.Load() != 1 {
		t.Fatalf("Restricted Mode allowed HTTP request execution: hits=%d, want 1", hits.Load())
	}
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
