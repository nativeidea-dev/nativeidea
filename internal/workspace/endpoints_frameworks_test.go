package workspace

import (
	"context"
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

	// Concurrent discovery and invalidation must be race-free.
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			if n%2 == 0 {
				idx.Invalidate("main.go")
			}
			eps, err := idx.Discover(context.Background(), folder, nil)
			if err != nil || len(eps) != 1 {
				t.Errorf("concurrent discover %d failed: %v (%d)", n, err, len(eps))
			}
		}(i)
	}
	wg.Wait()
}
