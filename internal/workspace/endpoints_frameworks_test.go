package workspace

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

func TestDiscoverEndpointsExtendedFrameworksDTOsModulesAndBaseURL(t *testing.T) {
	root := t.TempDir()

	// Module 1: Spring Boot multi-feature service (pom.xml + application.properties + DTO + WebFlux + Client + WebSocket + JAX-RS + Micronaut + Ktor)
	writeTestFile(t, root, "billing-service/pom.xml", `<project><artifactId>billing-service</artifactId></project>`)
	writeTestFile(t, root, "billing-service/src/main/resources/application.properties", "server.port=8091\nserver.servlet.context-path=/billing\n")
	writeTestFile(t, root, "billing-service/src/main/java/com/acme/CreatePaymentRequest.java", `package com.acme;
public record CreatePaymentRequest(String orderId, int amountCents) {}
`)
	writeTestFile(t, root, "billing-service/src/main/java/com/acme/PaymentController.java", `package com.acme;
import org.springframework.web.bind.annotation.*;

@RestController
@RequestMapping("/payments")
public class PaymentController {
    /**
     * Create a new payment record.
     * Charges the specified order in cents.
     */
    @PostMapping(value = "/{tenant}", consumes = "application/json", produces = "application/json")
    public PaymentResponse createPayment(
        @PathVariable String tenant,
        @RequestParam(defaultValue = "false") boolean dryRun,
        @RequestHeader("X-Idempotency-Key") String idemKey,
        @RequestBody CreatePaymentRequest body
    ) { return null; }
}
`)
	writeTestFile(t, root, "billing-service/src/main/java/com/acme/WebFluxRoutes.java", `package com.acme;
import org.springframework.web.reactive.function.server.RouterFunctions;
public class WebFluxRoutes {
    void routes() {
        RouterFunctions.route(GET("/reactive/status"), handler::status);
    }
}
`)
	writeTestFile(t, root, "billing-service/src/main/java/com/acme/InventoryClient.java", `package com.acme;
import org.springframework.cloud.openfeign.FeignClient;
import org.springframework.web.bind.annotation.*;

@FeignClient(name = "inventory", url = "https://inventory.internal")
public interface InventoryClient {
    @GetMapping("/stock/{sku}")
    String checkStock(@PathVariable String sku);
}
`)
	writeTestFile(t, root, "billing-service/src/main/java/com/acme/HttpExchangeClient.java", `package com.acme;
import org.springframework.web.service.annotation.*;
@HttpExchange("/catalog")
public interface HttpExchangeClient {
    @GetExchange("/products/{id}")
    String getProduct(@PathVariable String id);
}
`)
	writeTestFile(t, root, "billing-service/src/main/java/com/acme/WebClientCaller.java", `package com.acme;
public class WebClientCaller {
    void call() {
        webClient.post().uri("https://hooks.example.com/notify");
    }
}
`)
	writeTestFile(t, root, "billing-service/src/main/java/com/acme/ChatSocket.java", `package com.acme;
public class ChatSocket {
    @MessageMapping("/chat/send")
    public void sendMessage() {}
}
`)
	writeTestFile(t, root, "billing-service/src/main/java/com/acme/LegacyResource.java", `package com.acme;
import jakarta.ws.rs.*;
@Path("/legacy")
public class LegacyResource {
    @GET
    @Path("/items/{id}")
    @Produces("application/json")
    @Deprecated
    public String getLegacy(@PathParam("id") String id) { return id; }
}
`)
	writeTestFile(t, root, "billing-service/src/main/java/com/acme/MicroController.java", `package com.acme;
import io.micronaut.http.annotation.*;
@Controller("/micro")
public class MicroController {
    @Get("/health")
    public String health() { return "ok"; }
}
`)
	writeTestFile(t, root, "billing-service/src/main/kotlin/com/acme/KtorApp.kt", `package com.acme
import io.ktor.server.routing.*
fun Application.module() {
    routing {
        route("/ktor") {
            get("/ping") { }
            webSocket("/stream") { }
        }
    }
}
`)

	// Module 2: Go Fiber + Gorilla Mux + WebSocket + DTO struct + port hint
	writeTestFile(t, root, "go-gateway/go.mod", "module example.com/org/go-gateway\n\ngo 1.24\n")
	writeTestFile(t, root, "go-gateway/server.go", `package main
import (
	"net/http"
	"github.com/gofiber/fiber/v2"
	"github.com/gorilla/mux"
	"github.com/gorilla/websocket"
)

type CreateAlertReq struct {
	Severity string `+"`json:\"severity\"`"+`
	Count    int    `+"`json:\"count,omitempty\"`"+`
}

func handleAlert(w http.ResponseWriter, r *http.Request) {
	var req CreateAlertReq
	_ = json.NewDecoder(r.Body).Decode(&req)
}

func handleSocket(w http.ResponseWriter, r *http.Request) {
	_, _ = upgrader.Upgrade(w, r, nil)
}

func setup(app *fiber.App) {
	v1 := app.Group("/fiber")
	v1.Post("/alerts", handleAlert)
	r := mux.NewRouter()
	sub := r.PathPrefix("/mux").Subrouter()
	sub.HandleFunc("/alerts/{id}", handleAlert).Methods("PUT")
	http.HandleFunc("/ws/events", handleSocket)
	_ = http.ListenAndServe(":9092", nil)
}
`)

	// Module 3: Node NestJS + Next.js App Router + JS WebSocket + fetch/axios client calls + .env port
	writeTestFile(t, root, "web-bff/package.json", `{"name": "@acme/web-bff"}`)
	writeTestFile(t, root, "web-bff/.env", "PORT=3005\n")
	writeTestFile(t, root, "web-bff/src/orders.controller.ts", `import { Controller, Post, Body, Query } from '@nestjs/common';

export interface CreateOrderDto {
  sku: string;
  quantity: number;
}

@Controller('orders')
export class OrdersController {
  /** Submit a storefront order */
  @Post(':storeId')
  create(@Query('rush') rush: boolean, @Body() payload: CreateOrderDto) {}
}
`)
	writeTestFile(t, root, "web-bff/app/api/users/[id]/route.ts", `
// Fetch a single user profile
export async function GET() {}
export async function DELETE() {}
`)
	writeTestFile(t, root, "web-bff/src/client.ts", `
export async function sync() {
  await fetch('https://api.partner.test/v2/sync', { method: 'POST' });
  await axios.get('/internal/health');
  const wss = new WebSocketServer({ path: '/ws/live' });
}
`)

	// Module 4: Python FastAPI (Pydantic DTO + docstring + WebSocket) + Django/DRF
	writeTestFile(t, root, "py-ml/pyproject.toml", "[project]\nname = \"py-ml\"\n")
	writeTestFile(t, root, "py-ml/api.py", `from fastapi import FastAPI
from pydantic import BaseModel

class PredictReq(BaseModel):
    prompt: str
    top_k: int = 5

app = FastAPI()

@app.post("/predict/{model}", tags=["inference"], summary="Run model prediction")
async def predict(model: str, body: PredictReq, debug: bool = False):
    """Execute synchronous inference."""
    return {}

@app.websocket("/ws/tokens")
async def stream_tokens():
    pass
`)
	writeTestFile(t, root, "py-ml/urls.py", `from django.urls import path
from rest_framework.routers import DefaultRouter
router = DefaultRouter()
router.register(r'datasets', DatasetViewSet)
urlpatterns = [
    path('admin/jobs/<int:job_id>/', views.job_detail),
]
`)

	// Module 5: PHP Laravel apiResource
	writeTestFile(t, root, "php-shop/composer.json", `{"name": "acme/php-shop"}`)
	writeTestFile(t, root, "php-shop/routes/api.php", `<?php
Route::apiResource('products', ProductController::class);
`)

	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatalf("OpenFolder: %v", err)
	}
	endpoints, err := DiscoverEndpoints(context.Background(), folder, nil)
	if err != nil {
		t.Fatalf("DiscoverEndpoints: %v", err)
	}

	find := func(method, route, fw string) *Endpoint {
		for i := range endpoints {
			ep := &endpoints[i]
			if ep.Method == method && ep.Path == route && (fw == "" || ep.Framework == fw) {
				return ep
			}
		}
		return nil
	}

	// Verify Spring enriched metadata, module, static BaseURL, params, DTO sample JSON, docs
	pay := find("POST", "/payments/{tenant}", "Spring")
	if pay == nil {
		t.Fatalf("missing Spring POST /payments/{tenant}")
	}
	if pay.Module != "billing-service" {
		t.Errorf("pay.Module = %q, want billing-service", pay.Module)
	}
	if pay.BaseURL != "http://localhost:8091/billing" {
		t.Errorf("pay.BaseURL = %q, want http://localhost:8091/billing", pay.BaseURL)
	}
	if pay.Summary != "Create a new payment record." {
		t.Errorf("pay.Summary = %q", pay.Summary)
	}
	if pay.RequestBody == nil || !strings.Contains(pay.RequestBody.SampleJSON, `"orderId"`) || !strings.Contains(pay.RequestBody.SampleJSON, `"amountCents"`) {
		t.Errorf("expected hydrated DTO sample JSON for CreatePaymentRequest, got %+v", pay.RequestBody)
	}
	hasParam := func(ep *Endpoint, in, name string) bool {
		for _, p := range ep.Params {
			if p.In == in && p.Name == name {
				return true
			}
		}
		return false
	}
	if !hasParam(pay, "path", "tenant") || !hasParam(pay, "query", "dryRun") || !hasParam(pay, "header", "X-Idempotency-Key") {
		t.Errorf("missing expected Spring params: %+v", pay.Params)
	}

	// Verify Spring WebFlux, FeignClient, HttpExchange, WebClient, WebSocket, JAX-RS, Micronaut, Ktor
	if find("GET", "/reactive/status", "Spring WebFlux") == nil {
		t.Error("missing Spring WebFlux route")
	}
	if feign := find("GET", "/stock/{sku}", "Spring Client"); feign == nil || feign.Direction != EndpointDirectionClient || feign.BaseURL != "https://inventory.internal" {
		t.Errorf("unexpected FeignClient endpoint: %+v", feign)
	}
	if exch := find("GET", "/catalog/products/{id}", "Spring Client"); exch == nil || exch.Direction != EndpointDirectionClient {
		t.Errorf("unexpected @HttpExchange client endpoint: %+v", exch)
	}
	if wc := find("POST", "/notify", "Spring Client"); wc == nil || wc.BaseURL != "https://hooks.example.com" {
		t.Errorf("unexpected WebClient call: %+v", wc)
	}
	if ws := find("WS", "/chat/send", "Spring WebSocket"); ws == nil || ws.Protocol != EndpointProtocolWebSocket {
		t.Errorf("missing Spring WebSocket endpoint: %+v", ws)
	}
	if jax := find("GET", "/legacy/items/{id}", "JAX-RS"); jax == nil || !jax.Deprecated {
		t.Errorf("missing deprecated JAX-RS endpoint: %+v", jax)
	}
	if find("GET", "/micro/health", "Micronaut") == nil {
		t.Error("missing Micronaut endpoint")
	}
	if find("GET", "/ktor/ping", "Ktor") == nil || find("WS", "/ktor/stream", "Ktor") == nil {
		t.Error("missing Ktor HTTP or WebSocket endpoint")
	}

	// Verify Go Fiber, Gorilla Mux, WebSocket, DTO hydration, and port hint
	fiberEp := find("POST", "/fiber/alerts", "Go (Fiber)")
	if fiberEp == nil {
		t.Fatal("missing Go (Fiber) endpoint")
	}
	if fiberEp.Module != "go-gateway" || fiberEp.BaseURL != "http://localhost:9092" {
		t.Errorf("fiberEp module=%q baseURL=%q", fiberEp.Module, fiberEp.BaseURL)
	}
	if fiberEp.RequestBody == nil || !strings.Contains(fiberEp.RequestBody.SampleJSON, `"severity"`) {
		t.Errorf("expected Go struct DTO hydration on fiberEp, got %+v", fiberEp.RequestBody)
	}
	if find("PUT", "/mux/alerts/{id}", "Go (Gorilla Mux)") == nil {
		t.Error("missing Go (Gorilla Mux) endpoint")
	}
	if goWS := find("WS", "/ws/events", "Go"); goWS == nil || goWS.Protocol != EndpointProtocolWebSocket {
		t.Errorf("missing Go WebSocket endpoint: %+v", goWS)
	}

	// Verify NestJS + DTO, Next.js App Router, JS WebSocket, fetch/axios clients, .env BaseURL
	nest := find("POST", "/orders/:storeId", "NestJS")
	if nest == nil {
		t.Fatal("missing NestJS endpoint")
	}
	if nest.Module != "@acme/web-bff" || nest.BaseURL != "http://localhost:3005" {
		t.Errorf("nest module=%q baseURL=%q", nest.Module, nest.BaseURL)
	}
	if nest.RequestBody == nil || !strings.Contains(nest.RequestBody.SampleJSON, `"sku"`) {
		t.Errorf("expected NestJS DTO sample JSON, got %+v", nest.RequestBody)
	}
	if find("GET", "/api/users/{id}", "Next.js") == nil || find("DELETE", "/api/users/{id}", "Next.js") == nil {
		t.Error("missing Next.js App Router endpoints")
	}
	if find("WS", "/ws/live", "WebSocket") == nil {
		t.Error("missing JS WebSocketServer endpoint")
	}
	if fetchEp := find("POST", "/v2/sync", "HTTP Client"); fetchEp == nil || fetchEp.Direction != EndpointDirectionClient || fetchEp.BaseURL != "https://api.partner.test" {
		t.Errorf("missing fetch client endpoint: %+v", fetchEp)
	}
	if axiosEp := find("GET", "/internal/health", "HTTP Client"); axiosEp == nil || axiosEp.Direction != EndpointDirectionClient {
		t.Errorf("missing axios client endpoint: %+v", axiosEp)
	}

	// Verify Python FastAPI Pydantic DTO + WebSocket + Django/DRF
	pred := find("POST", "/predict/{model}", "FastAPI")
	if pred == nil {
		t.Fatal("missing FastAPI POST /predict/{model}")
	}
	if pred.Module != "py-ml" || pred.Summary != "Run model prediction" {
		t.Errorf("pred module=%q summary=%q", pred.Module, pred.Summary)
	}
	if pred.RequestBody == nil || !strings.Contains(pred.RequestBody.SampleJSON, `"prompt"`) {
		t.Errorf("expected FastAPI Pydantic DTO sample JSON, got %+v", pred.RequestBody)
	}
	if find("WS", "/ws/tokens", "FastAPI") == nil {
		t.Error("missing FastAPI WebSocket endpoint")
	}
	if find("ANY", "/admin/jobs/<int:job_id>", "Django") == nil {
		t.Error("missing Django path endpoint")
	}
	if find("GET", "/datasets", "Django REST") == nil || find("DELETE", "/datasets/{id}", "Django REST") == nil {
		t.Error("missing DRF router.register endpoints")
	}

	// Verify PHP Laravel apiResource expansion
	if find("GET", "/products", "Laravel") == nil || find("POST", "/products", "Laravel") == nil || find("DELETE", "/products/{product}", "Laravel") == nil {
		t.Error("missing Laravel apiResource expanded endpoints")
	}
}

func TestEndpointIndexIncrementalAndConcurrent(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "main.go", "package main\nimport \"net/http\"\nfunc init(){ http.HandleFunc(\"GET /v1/a\", h) }\n")

	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatalf("OpenFolder: %v", err)
	}

	idx := NewEndpointIndex()
	first, err := idx.Discover(context.Background(), folder, nil)
	if err != nil || len(first) != 1 || first[0].Path != "/v1/a" {
		t.Fatalf("first discover = %+v, %v", first, err)
	}

	// Overlay modification must immediately invalidate only the overlay file.
	second, err := idx.Discover(context.Background(), folder, map[string]string{
		"main.go": "package main\nimport \"net/http\"\nfunc init(){ http.HandleFunc(\"POST /v1/b\", h) }\n",
	})
	if err != nil || len(second) != 1 || second[0].Path != "/v1/b" || second[0].Method != "POST" {
		t.Fatalf("overlay discover = %+v, %v", second, err)
	}

	// Concurrent discovery and invalidation must be race-free (including cross-file DTO hydration).
	writeTestFile(t, root, "dto.go", "package main\ntype OrderReq struct {\n\tOldField string `json:\"old_field\"`\n}\n")
	writeTestFile(t, root, "handler.go", "package main\nimport (\n\t\"encoding/json\"\n\t\"net/http\"\n)\nfunc createOrder(w http.ResponseWriter, r *http.Request) {\n\tvar req OrderReq\n\t_ = json.NewDecoder(r.Body).Decode(&req)\n}\nfunc init() { http.HandleFunc(\"POST /v1/orders\", createOrder) }\n")

	// Prime cache with OldField.
	primed, err := idx.Discover(context.Background(), folder, nil)
	if err != nil {
		t.Fatalf("primed discover: %v", err)
	}
	var primedOrder *Endpoint
	for i := range primed {
		if primed[i].Path == "/v1/orders" {
			primedOrder = &primed[i]
		}
	}
	if primedOrder == nil || primedOrder.RequestBody == nil || !strings.Contains(primedOrder.RequestBody.SampleJSON, `"old_field"`) {
		t.Fatalf("expected initial DTO hydration with old_field, got %+v", primedOrder)
	}

	// Mutating only dto.go via overlay must hydrate fresh NewField without mutating cached handler.go.
	updated, err := idx.Discover(context.Background(), folder, map[string]string{
		"dto.go": "package main\ntype OrderReq struct {\n\tNewField int `json:\"new_field\"`\n}\n",
	})
	if err != nil {
		t.Fatalf("updated dto discover: %v", err)
	}
	var updatedOrder *Endpoint
	for i := range updated {
		if updated[i].Path == "/v1/orders" {
			updatedOrder = &updated[i]
		}
	}
	if updatedOrder == nil || updatedOrder.RequestBody == nil || !strings.Contains(updatedOrder.RequestBody.SampleJSON, `"new_field"`) || strings.Contains(updatedOrder.RequestBody.SampleJSON, `"old_field"`) {
		t.Fatalf("stale DTO cache after dto.go update: got %+v", updatedOrder)
	}

	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			switch n % 3 {
			case 0:
				idx.Invalidate("main.go")
			case 1:
				idx.Invalidate()
			}
			var ov map[string]string
			if n%2 == 0 {
				ov = map[string]string{
					"dto.go": "package main\ntype OrderReq struct {\n\tConcurrentField string `json:\"concurrent_field\"`\n}\n",
				}
			}
			eps, err := idx.Discover(context.Background(), folder, ov)
			if err != nil || len(eps) < 2 {
				t.Errorf("concurrent discover %d failed: %v (%d)", n, err, len(eps))
			}
		}(i)
	}
	wg.Wait()
}

func TestDiscoverEndpointsSymlinkEscapeAndSizeCap(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires elevated privileges on Windows")
	}
	outside := t.TempDir()
	writeTestFile(t, outside, "secret.go", "package sec\nimport \"net/http\"\nfunc init(){ http.HandleFunc(\"GET /leaked-file\", h) }\n")
	writeTestFile(t, outside, "dir/nested.go", "package sec\nimport \"net/http\"\nfunc init(){ http.HandleFunc(\"GET /leaked-dir\", h) }\n")
	writeTestFile(t, outside, "pom.xml", "<project><artifactId>leaked-module</artifactId></project>")

	root := t.TempDir()
	writeTestFile(t, root, "ok.go", "package main\nimport \"net/http\"\nfunc init(){ http.HandleFunc(\"GET /ok\", h) }\n")
	// Oversize source file (> 512 KiB) must be skipped safely.
	huge := "package main\nimport \"net/http\"\n// " + strings.Repeat("A", endpointMaxFileSize+1024) + "\nfunc init(){ http.HandleFunc(\"GET /oversize\", h) }\n"
	writeTestFile(t, root, "huge.go", huge)

	if err := os.Symlink(filepath.Join(outside, "secret.go"), filepath.Join(root, "link_secret.go")); err != nil {
		t.Fatalf("symlink file: %v", err)
	}
	if err := os.Symlink(filepath.Join(outside, "dir"), filepath.Join(root, "link_dir")); err != nil {
		t.Fatalf("symlink dir: %v", err)
	}
	if err := os.Symlink(filepath.Join(outside, "pom.xml"), filepath.Join(root, "pom.xml")); err != nil {
		t.Fatalf("symlink pom.xml: %v", err)
	}

	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatalf("OpenFolder: %v", err)
	}
	eps, err := DiscoverEndpoints(context.Background(), folder, nil)
	if err != nil {
		t.Fatalf("DiscoverEndpoints: %v", err)
	}
	if len(eps) != 1 || eps[0].Path != "/ok" {
		t.Fatalf("expected only /ok endpoint (no symlink/oversize leaks), got %+v", eps)
	}
	if eps[0].Module == "leaked-module" {
		t.Fatalf("symlinked pom.xml leaked module name %q", eps[0].Module)
	}
}

func TestPythonCrossFileDTOWebSocketMountNextJSBoundaryAndPortHint(t *testing.T) {
	root := t.TempDir()

	// Python cross-file Pydantic DTO + cross-file FastAPI WebSocket router mount + non-server port=5432 noise
	writeTestFile(t, root, "svc/models.py", `from pydantic import BaseModel
class CreateTicket(BaseModel):
    title: str
    priority: int = 1
`)
	writeTestFile(t, root, "svc/routes.py", `from fastapi import APIRouter
from .models import CreateTicket
ws_router = APIRouter(prefix="/rt")

@ws_router.post("/tickets")
async def create_ticket(payload: CreateTicket):
    return {}

@ws_router.websocket("/stream")
async def stream():
    pass
`)
	writeTestFile(t, root, "svc/main.py", `from fastapi import FastAPI
from .routes import ws_router
db_dsn = connect(port=5432)
app = FastAPI()
app.include_router(ws_router, prefix="/api/v2")
`)

	// Next.js segment boundary: myapp/api/route.ts and app/apiv2/route.ts must NOT match.
	writeTestFile(t, root, "myapp/api/users/route.ts", "export async function GET() {}\n")
	writeTestFile(t, root, "app/apiv2/users/route.ts", "export async function GET() {}\n")
	writeTestFile(t, root, "src/app/api/valid/[id]/route.ts", "export async function GET() {}\n")

	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatalf("OpenFolder: %v", err)
	}
	eps, err := DiscoverEndpoints(context.Background(), folder, nil)
	if err != nil {
		t.Fatalf("DiscoverEndpoints: %v", err)
	}

	find := func(method, route string) *Endpoint {
		for i := range eps {
			if eps[i].Method == method && eps[i].Path == route {
				return &eps[i]
			}
		}
		return nil
	}

	ticket := find("POST", "/api/v2/rt/tickets")
	if ticket == nil {
		t.Fatalf("missing cross-file FastAPI route /api/v2/rt/tickets; got %+v", eps)
	}
	if ticket.RequestBody == nil || !strings.Contains(ticket.RequestBody.SampleJSON, `"title"`) {
		t.Fatalf("expected cross-file Pydantic DTO hydration, got %+v", ticket.RequestBody)
	}
	if ticket.BaseURL == "http://localhost:5432" {
		t.Fatalf("non-server connect(port=5432) falsely detected as HTTP BaseURL")
	}
	if ws := find("WS", "/api/v2/rt/stream"); ws == nil || ws.Protocol != EndpointProtocolWebSocket {
		t.Fatalf("missing cross-file mounted FastAPI WebSocket /api/v2/rt/stream; got %+v", eps)
	}
	if find("GET", "/api/valid/{id}") == nil {
		t.Fatalf("missing valid Next.js route /api/valid/{id}")
	}
	for _, ep := range eps {
		if ep.Framework == "Next.js" && ep.Path != "/api/valid/{id}" {
			t.Fatalf("false-positive Next.js route discovered: %+v", ep)
		}
	}
}

func TestDiscoverSpringMultilineAnnotationsAndFeignPath(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "src/main/java/CatalogClient.java", strings.Join([]string{
		"import org.springframework.cloud.openfeign.FeignClient;",
		"import org.springframework.web.bind.annotation.*;",
		"@FeignClient(",
		`    name = "catalog-service",`,
		`    url = "https://catalog.internal",`,
		`    path = "/v2/catalog"`,
		")",
		"public interface CatalogClient {",
		"    @RequestMapping(",
		`        value = "/items/search",`,
		"        method = RequestMethod.POST",
		"    )",
		"    String searchItems(@RequestBody String req);",
		"}",
	}, "\n")+"\n")

	writeTestFile(t, root, "src/main/java/CatalogController.java", strings.Join([]string{
		"import org.springframework.web.bind.annotation.*;",
		"@RestController",
		"@RequestMapping(",
		`    path = "/api/v2"`,
		")",
		"public class CatalogController {",
		"    @PostMapping(",
		`        value = "/products",`,
		`        consumes = "application/json"`,
		"    )",
		"    public String createProduct() {",
		`        return "ok";`,
		"    }",
		"}",
	}, "\n")+"\n")

	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatalf("OpenFolder: %v", err)
	}
	endpoints, err := DiscoverEndpoints(context.Background(), folder, nil)
	if err != nil {
		t.Fatalf("DiscoverEndpoints: %v", err)
	}

	var clientEp, ctrlEp *Endpoint
	for i := range endpoints {
		ep := &endpoints[i]
		if ep.Handler == "CatalogClient.searchItems" {
			clientEp = ep
		}
		if ep.Handler == "CatalogController.createProduct" {
			ctrlEp = ep
		}
	}
	if clientEp == nil {
		t.Fatalf("missing CatalogClient.searchItems in %+v", endpoints)
	}
	if clientEp.Method != "POST" || clientEp.Path != "/v2/catalog/items/search" ||
		clientEp.Framework != "Spring Client" || clientEp.Direction != EndpointDirectionClient ||
		clientEp.BaseURL != "https://catalog.internal" || clientEp.Line != 12 {
		t.Fatalf("unexpected multiline Feign endpoint: %+v", clientEp)
	}
	if ctrlEp == nil {
		t.Fatalf("missing CatalogController.createProduct in %+v", endpoints)
	}
	if ctrlEp.Method != "POST" || ctrlEp.Path != "/api/v2/products" ||
		ctrlEp.Framework != "Spring" || ctrlEp.Line != 10 {
		t.Fatalf("unexpected multiline controller endpoint: %+v", ctrlEp)
	}
}

func TestDiscoverSpringAnnotationCommentsUnclosedParensCRLFAndNestedParens(t *testing.T) {
	root := t.TempDir()

	// 1. Trailing comments with apostrophes and parens, URL with https://, CRLF line endings,
	//    and an unclosed @GetMapping( (live edit) followed immediately by valid endpoints.
	javaCRLF := strings.Join([]string{
		"import org.springframework.web.bind.annotation.*;",
		"@RestController",
		`@RequestMapping("/api")`,
		"public class CommentAndLiveEditController {",
		"    @RequestMapping(",
		`        value = "/apostrophe", // don't change path`,
		"        method = RequestMethod.POST",
		"    )",
		"    public String withApostropheComment() { return \"ok\"; }",
		"",
		"    @RequestMapping(",
		`        value = "/legacy-path", // legacy (v1)`,
		"        method = RequestMethod.PUT",
		"    )",
		"    public String withParenComment() { return \"ok\"; }",
		"",
		"    @GetMapping(",
		`    @PostMapping("/still-valid")`,
		"    public String stillValid() { return \"ok\"; }",
		"",
		`    @GetMapping(value = "/items/(v1)")`,
		"    public String withParenInLiteral() { return \"ok\"; }",
		"}",
	}, "\r\n") + "\r\n"
	writeTestFile(t, root, "src/main/java/CommentAndLiveEditController.java", javaCRLF)

	// 2. @FeignClient with https:// URL + trailing comment + paren inside URL string.
	feignCRLF := strings.Join([]string{
		"import org.springframework.cloud.openfeign.FeignClient;",
		"import org.springframework.web.bind.annotation.*;",
		"@FeignClient(",
		`    name = "remote-svc",`,
		`    url = "https://remote.example/(v1)", // keep https:// intact`,
		`    path = "/remote"`,
		")",
		"public interface RemoteClient {",
		`    @GetMapping("/ping")`,
		"    String ping();",
		"}",
	}, "\r\n") + "\r\n"
	writeTestFile(t, root, "src/main/java/RemoteClient.java", feignCRLF)

	// 3. Kotlin nested arrayOf(...) inside @GetMapping.
	writeTestFile(t, root, "src/main/kotlin/KotlinRoutes.kt", strings.Join([]string{
		"import org.springframework.web.bind.annotation.*",
		"@RestController",
		"class KotlinRoutes {",
		`    @GetMapping(value = arrayOf("/k1", "/k2"))`,
		`    fun multi(): String = "ok"`,
		"}",
	}, "\n")+"\n")

	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatalf("OpenFolder: %v", err)
	}
	endpoints, err := DiscoverEndpoints(context.Background(), folder, nil)
	if err != nil {
		t.Fatalf("DiscoverEndpoints: %v", err)
	}

	find := func(method, route string) *Endpoint {
		for i := range endpoints {
			if endpoints[i].Method == method && endpoints[i].Path == route {
				return &endpoints[i]
			}
		}
		return nil
	}

	if ep := find("POST", "/api/apostrophe"); ep == nil || ep.Handler != "CommentAndLiveEditController.withApostropheComment" {
		t.Fatalf("missing POST /api/apostrophe (apostrophe in comment): got %+v", endpoints)
	}
	if ep := find("PUT", "/api/legacy-path"); ep == nil || ep.Handler != "CommentAndLiveEditController.withParenComment" {
		t.Fatalf("missing PUT /api/legacy-path (parens in comment): got %+v", endpoints)
	}
	if ep := find("POST", "/api/still-valid"); ep == nil || ep.Handler != "CommentAndLiveEditController.stillValid" {
		t.Fatalf("unclosed @GetMapping( swallowed valid endpoint POST /api/still-valid: got %+v", endpoints)
	}
	if ep := find("GET", "/api/items/(v1)"); ep == nil || ep.Handler != "CommentAndLiveEditController.withParenInLiteral" {
		t.Fatalf("missing GET /api/items/(v1) (paren in string literal): got %+v", endpoints)
	}
	if ep := find("GET", "/remote/ping"); ep == nil || ep.Framework != "Spring Client" || ep.BaseURL != "https://remote.example/(v1)" {
		t.Fatalf("unexpected RemoteClient endpoint: got %+v", ep)
	}
	if find("GET", "/k1") == nil || find("GET", "/k2") == nil {
		t.Fatalf("missing Kotlin arrayOf routes /k1 and /k2: got %+v", endpoints)
	}
}
