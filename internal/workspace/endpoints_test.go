package workspace

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTestFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", full, err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", full, err)
	}
}

func TestDiscoverEndpointsAcrossFrameworks(t *testing.T) {
	root := t.TempDir()

	// .gitignore should exclude ignored_routes.go
	writeTestFile(t, root, ".gitignore", "ignored_dir/\n*.ignored.go\n")
	writeTestFile(t, root, "ignored_dir/routes.go", "package ig\nimport \"net/http\"\nfunc init(){ http.HandleFunc(\"/should-not-appear\", h) }\n")

	// 1. Spring Java with class prefix AND inherited interface route
	writeTestFile(t, root, "src/main/java/com/acme/ItemsApi.java", `package com.acme;
import org.springframework.web.bind.annotation.*;

@RequestMapping("/v1")
public interface ItemsApi {
    @GetMapping("/items/{id}")
    String getItem(String id);

    @DeleteMapping("/items/{id}")
    void deleteItem(String id);
}
`)
	writeTestFile(t, root, "src/main/java/com/acme/ItemsController.java", `package com.acme;
import org.springframework.web.bind.annotation.*;

@RestController
@RequestMapping("/api")
public class ItemsController implements ItemsApi {
    @Override
    public String getItem(String id) {
        return id;
    }

    @PostMapping("/items")
    public String createItem() {
        return "created";
    }
}
`)

	// 2. Spring Kotlin
	writeTestFile(t, root, "src/main/kotlin/com/acme/HealthController.kt", `package com.acme
import org.springframework.web.bind.annotation.*

@RestController
@RequestMapping("/health")
class HealthController {
    @GetMapping("/live")
    fun liveness(): String = "ok"
}
`)

	// 3. Python Flask & FastAPI
	writeTestFile(t, root, "backend/flask_app.py", `from flask import Flask, Blueprint
bp = Blueprint("orders", __name__, url_prefix="/orders")

@bp.route("/list", methods=["GET", "POST"])
def list_orders():
    return []
`)
	writeTestFile(t, root, "backend/fastapi_app.py", `from fastapi import FastAPI, APIRouter
router = APIRouter(prefix="/users")

@router.get("/{user_id}")
async def read_user(user_id: int):
    return {"id": user_id}

app = FastAPI()
app.include_router(router, prefix="/api")
`)

	// 4. PHP Laravel & Symfony
	writeTestFile(t, root, "routes/api.php", `<?php
Route::prefix('billing')->group(function () {
    Route::get('/invoices', [InvoiceController::class, 'index']);
    Route::match(['put', 'patch'], '/invoices/{id}', 'InvoiceController@update');
});
`)
	writeTestFile(t, root, "src/Controller/ReportController.php", `<?php
#[Route('/reports')]
class ReportController {
    #[Route('/daily', methods: ['GET'])]
    public function daily() {}
}
`)

	// 5. JS/TS Express, Fastify, Hono, Elysia
	writeTestFile(t, root, "web/express.ts", `import express from "express";
const app = express();
const router = express.Router();
router.get("/profile", getProfile);
app.use("/account", router);
`)
	writeTestFile(t, root, "web/fastify.ts", `import Fastify from "fastify";
const fastify = Fastify();
fastify.route({ method: 'POST', url: '/hooks/stripe', handler: handleStripe });
`)
	writeTestFile(t, root, "web/hono.ts", `import { Hono } from "hono";
const api = new Hono().basePath("/edge");
api.get("/ping", pingHandler);
`)
	writeTestFile(t, root, "web/elysia.ts", `import { Elysia } from "elysia";
const app = new Elysia({ prefix: "/rpc" });
app.post("/invoke", invokeHandler);
`)

	// 6. Go net/http + Gin + Chi
	writeTestFile(t, root, "cmd/server/main.go", `package main
import "net/http"
func main() {
    mux := http.NewServeMux()
    mux.HandleFunc("POST /go/events", handleEvents)
}
`)
	writeTestFile(t, root, "cmd/server/gin.go", `package main
import "github.com/gin-gonic/gin"
func setup(r *gin.Engine) {
    v2 := r.Group("/v2")
    v2.GET("/metrics", metricsHandler)
}
`)
	writeTestFile(t, root, "cmd/server/chi.go", `package main
import "github.com/go-chi/chi/v5"
func routes(r chi.Router) {
    r.Route("/admin", func(r chi.Router) {
        r.Delete("/sessions", clearSessions)
    })
}
`)

	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatalf("OpenFolder: %v", err)
	}

	// Include an unsaved draft overlay adding a brand-new endpoint.
	overlays := map[string]string{
		"cmd/server/draft.go": "package main\nimport \"net/http\"\nfunc init() { http.HandleFunc(\"GET /draft/live\", draftHandler) }\n",
	}

	endpoints, err := DiscoverEndpoints(context.Background(), folder, overlays)
	if err != nil {
		t.Fatalf("DiscoverEndpoints: %v", err)
	}

	has := func(method, route, framework string) *Endpoint {
		for i := range endpoints {
			ep := &endpoints[i]
			if ep.Method == method && ep.Path == route && (framework == "" || ep.Framework == framework) {
				return ep
			}
		}
		return nil
	}

	// Verify Spring direct + inherited interface routes.
	if ep := has("GET", "/api/v1/items/{id}", "Spring"); ep == nil {
		t.Fatalf("missing inherited Spring interface route GET /api/v1/items/{id}; got %+v", endpoints)
	} else if ep.File != "src/main/java/com/acme/ItemsController.java" {
		t.Fatalf("expected inherited overridden route to point to ItemsController.java, got %s", ep.File)
	}
	if ep := has("DELETE", "/api/v1/items/{id}", "Spring"); ep == nil {
		t.Fatalf("missing inherited unoverridden Spring interface route DELETE /api/v1/items/{id}")
	}
	if ep := has("POST", "/api/items", "Spring"); ep == nil {
		t.Fatalf("missing Spring POST /api/items")
	}
	if ep := has("GET", "/health/live", "Spring"); ep == nil {
		t.Fatalf("missing Spring Kotlin GET /health/live")
	}

	// Verify Python Flask & FastAPI
	if has("GET", "/orders/list", "Flask") == nil || has("POST", "/orders/list", "Flask") == nil {
		t.Fatalf("missing Flask routes; got %+v", endpoints)
	}
	if has("GET", "/api/users/{user_id}", "FastAPI") == nil {
		t.Fatalf("missing FastAPI route GET /api/users/{user_id}; got %+v", endpoints)
	}

	// Verify PHP Laravel & Symfony
	if has("GET", "/billing/invoices", "Laravel") == nil || has("PATCH", "/billing/invoices/{id}", "Laravel") == nil {
		t.Fatalf("missing Laravel routes; got %+v", endpoints)
	}
	if has("GET", "/reports/daily", "Symfony") == nil {
		t.Fatalf("missing Symfony route; got %+v", endpoints)
	}

	// Verify JS/TS frameworks
	if has("GET", "/account/profile", "Express") == nil {
		t.Fatalf("missing Express route; got %+v", endpoints)
	}
	if has("POST", "/hooks/stripe", "Fastify") == nil {
		t.Fatalf("missing Fastify route; got %+v", endpoints)
	}
	if has("GET", "/edge/ping", "Hono") == nil {
		t.Fatalf("missing Hono route; got %+v", endpoints)
	}
	if has("POST", "/rpc/invoke", "Elysia") == nil {
		t.Fatalf("missing Elysia route; got %+v", endpoints)
	}

	// Verify Go frameworks + overlay + gitignore exclusion
	if has("POST", "/go/events", "Go") == nil {
		t.Fatalf("missing Go net/http route; got %+v", endpoints)
	}
	if has("GET", "/v2/metrics", "Go (Gin)") == nil {
		t.Fatalf("missing Go Gin route; got %+v", endpoints)
	}
	if has("DELETE", "/admin/sessions", "Go (Chi)") == nil {
		t.Fatalf("missing Go Chi route; got %+v", endpoints)
	}
	if has("GET", "/draft/live", "Go") == nil {
		t.Fatalf("missing unsaved draft overlay route; got %+v", endpoints)
	}
	if has("ANY", "/should-not-appear", "") != nil {
		t.Fatalf("gitignored file leaked into discovered endpoints")
	}

	// Verify FormatEndpointHTTPRequest
	httpDoc := FormatEndpointHTTPRequest(Endpoint{
		Method:    "POST",
		Path:      "/api/items",
		Framework: "Spring",
		Handler:   "ItemsController.createItem",
		File:      "src/main/java/com/acme/ItemsController.java",
		Line:      12,
	})
	if !strings.Contains(httpDoc, "POST http://localhost:8080/api/items") || !strings.Contains(httpDoc, "Content-Type: application/json") {
		t.Fatalf("unexpected HTTP request snippet:\n%s", httpDoc)
	}
}
