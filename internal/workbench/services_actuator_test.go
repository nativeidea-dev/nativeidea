package workbench

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func activeBufferPath(w *workbench) string {
	if b := w.active.Get(); b != nil {
		return b.path.Get()
	}
	return ""
}

func TestServicesActuatorAllFiveTabsSourceJumpAndMasking(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "src/main/java/com/example/DemoController.java", `package com.example;

import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController
public class DemoController {
    @GetMapping("/api/users")
    public String listUsers() {
        return "ok";
    }
}
`)
	writeSearchFixture(t, root, "src/main/java/com/example/UserService.java", `package com.example;

public class UserService {
    public String findAll() {
        return "users";
    }
}
`)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.spring-boot.actuator.v3+json")
		switch r.URL.Path {
		case "/actuator/beans":
			_, _ = w.Write([]byte(`{
				"contexts": {
					"demoApp": {
						"beans": {
							"demoController": {
								"scope": "singleton",
								"type": "com.example.DemoController",
								"dependencies": ["userService"]
							},
							"userService": {
								"scope": "singleton",
								"type": "com.example.UserService",
								"dependencies": []
							},
							"webMvcAutoConfig": {
								"scope": "singleton",
								"type": "org.springframework.boot.autoconfigure.web.WebMvcAutoConfiguration",
								"dependencies": []
							}
						}
					}
				}
			}`))
		case "/actuator/health":
			_, _ = w.Write([]byte(`{
				"status": "UP",
				"components": {
					"db": {"status": "UP", "details": {"database": "PostgreSQL"}},
					"diskSpace": {"status": "UP", "details": {"total": 536870912000, "free": 268435456000, "threshold": 10485760}}
				}
			}`))
		case "/actuator/mappings":
			_, _ = w.Write([]byte(`{
				"contexts": {
					"demoApp": {
						"mappings": {
							"dispatcherServlets": {
								"dispatcherServlet": [
									{
										"handler": "com.example.DemoController#listUsers()",
										"predicate": "{GET [/api/users]}",
										"details": {
											"handlerMethod": {"className": "com.example.DemoController", "name": "listUsers"},
											"requestMappingConditions": {
												"methods": ["GET"],
												"patterns": ["/api/users"],
												"produces": [{"mediaType": "application/json"}]
											}
										}
									},
									{
										"handler": "org.springframework.boot.autoconfigure.web.servlet.error.BasicErrorController#error()",
										"predicate": "{[/error]}",
										"details": {
											"handlerMethod": {"className": "org.springframework.boot.autoconfigure.web.servlet.error.BasicErrorController", "name": "error"},
											"requestMappingConditions": {"methods": [], "patterns": ["/error"]}
										}
									}
								]
							}
						}
					}
				}
			}`))
		case "/actuator/env":
			_, _ = w.Write([]byte(`{
				"activeProfiles": ["dev"],
				"defaultProfiles": ["default"],
				"propertySources": [
					{
						"name": "applicationConfig: [classpath:/application.yml]",
						"properties": {
							"app.title": {"value": "NativeShop", "origin": "application.yml:1:12"},
							"spring.datasource.password": {"value": "raw-super-secret-password", "origin": "application.yml:2:12"},
							"app.jwt.secret": {"value": "raw-jwt-token-value", "origin": "application.yml:3:12"}
						}
					}
				]
			}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	parsedURL, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	port := parsedURL.Port()

	var w *workbench
	app := startWorkbenchProjectWithHandle(t, root, func(wb *workbench) { w = wb })

	release := make(chan struct{})
	defer close(release)

	cfg := goRunConfig{ID: "sb-act", Name: "DemoBootApp", TypeID: "spring-boot"}
	app.Post(func() {
		tree := w.project.Get()
		w.recordRunConfiguration(tree, cfg)
		w.launchExecutionNow(tree, cfg, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
			emit(workspace.GoEvent{
				Action: "output",
				Stream: workspace.GoStdout,
				Output: "Starting DemoBootApp using Java 21 with PID 4242\n" +
					"Tomcat started on port " + port + " (http) with context path ''\n",
			})
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-release:
				return nil, nil
			}
		}, nil)
	})

	// All 5 tabs visible on Spring Boot detail bar.
	app.WaitFor("id:services.detail.tab.console", uiWait)
	app.WaitFor("id:services.detail.tab.beans", uiWait)
	app.WaitFor("id:services.detail.tab.health", uiWait)
	app.WaitFor("id:services.detail.tab.mappings", uiWait)
	app.WaitFor("id:services.detail.tab.env", uiWait)
	app.WaitFor("id:services-console >> text:Tomcat started on port "+port, uiWait)

	// 1. Beans tab: project beans visible, library beans hidden by default, dependency navigation + source jump.
	app.Press("id:services.detail.tab.beans")
	app.WaitFor("id:services.actuator.beans.panel", uiWait)
	app.WaitFor("id:services.beans.row.bean:demoApp::demoController", uiWait)
	if app.Exists("id:services.beans.row.bean:demoApp::webMvcAutoConfig") {
		t.Fatal("library bean should be hidden by default")
	}
	// Select demoController, click dependency userService, then click FQCN type link to open UserService.java.
	app.Post(func() {
		st := w.project.Get().services.actuatorState(w.cx, "sb-act")
		st.beansSelected.Set("bean:demoApp::demoController")
	})
	app.WaitFor("id:services.beans.dep.userService", uiWait)
	app.Press("id:services.beans.dep.userService")
	app.WaitFor("id:services.beans.rev.demoController", uiWait)
	app.Press("id:services.beans.type-link")
	app.WaitUntil(uiWait, func() bool {
		return strings.HasSuffix(activeBufferPath(w), "UserService.java")
	})
	// Toggle Show Library Beans -> webMvcAutoConfig appears.
	app.Press("id:services.beans.show-library")
	app.WaitFor("id:services.beans.row.bean:demoApp::webMvcAutoConfig", uiWait)

	// 2. Health tab: UP status badge + formatted GB diskSpace detail + Auto-refresh toggle.
	app.Press("id:services.detail.tab.health")
	app.WaitFor("id:services.actuator.health.panel", uiWait)
	app.WaitFor("id:services.health.status >> text:UP", uiWait)
	app.WaitFor("id:services.health.tree >> text:250.00 GB", uiWait)
	app.Press("id:services.health.auto-refresh")
	app.Press("id:services.health.auto-refresh")

	// 3. Mappings tab: GET /api/users visible, /error hidden by default, click row jumps to DemoController.java.
	app.Press("id:services.detail.tab.mappings")
	app.WaitFor("id:services.actuator.mappings.panel", uiWait)
	app.WaitFor("id:services.mappings.row./api/users", uiWait)
	if app.Exists("id:services.mappings.row./error") {
		t.Fatal("framework /error mapping should be hidden by default")
	}
	app.Press("id:services.mappings.row./api/users")
	app.WaitUntil(uiWait, func() bool {
		return strings.HasSuffix(activeBufferPath(w), "DemoController.java")
	})
	app.Press("id:services.mappings.show-framework")
	app.WaitFor("id:services.mappings.row./error", uiWait)

	// 4. Environment tab: active profile dev, app.title visible, secrets masked as ******.
	app.Press("id:services.detail.tab.env")
	app.WaitFor("id:services.actuator.env.panel", uiWait)
	app.WaitFor("id:services.env.profiles >> text:dev", uiWait)
	app.WaitFor("id:services.env.tree >> text:NativeShop", uiWait)
	app.WaitFor("id:services.env.row.prop:applicationConfig: [classpath:/application.yml]::spring.datasource.password >> text:******", uiWait)
	app.WaitFor("id:services.env.row.prop:applicationConfig: [classpath:/application.yml]::app.jwt.secret >> text:******", uiWait)
	if app.Exists("id:services.env.tree >> text:raw-super-secret-password") {
		t.Fatal("raw datasource password leaked into Environment tree")
	}
	if app.Exists("id:services.env.tree >> text:raw-jwt-token-value") {
		t.Fatal("raw JWT secret leaked into Environment tree")
	}
}

func TestServicesActuatorUnavailableGuidanceAndMappingsFallback(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "src/main/java/com/example/OrderController.java", `package com.example;

import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController
public class OrderController {
    @GetMapping("/api/orders")
    public String listOrders() {
        return "orders";
    }
}
`)

	// Fake server without Actuator (returns 404 for all /actuator/*).
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	parsedURL, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	port := parsedURL.Port()

	var w *workbench
	app := startWorkbenchProjectWithHandle(t, root, func(wb *workbench) { w = wb })

	release := make(chan struct{})
	defer close(release)

	cfg := goRunConfig{ID: "sb-noact", Name: "PlainBootApp", TypeID: "spring-boot"}
	app.Post(func() {
		tree := w.project.Get()
		w.recordRunConfiguration(tree, cfg)
		w.launchExecutionNow(tree, cfg, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
			emit(workspace.GoEvent{
				Action: "output",
				Stream: workspace.GoStdout,
				Output: "Tomcat started on port " + port + " (http) with context path ''\n",
			})
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-release:
				return nil, nil
			}
		}, nil)
	})

	app.WaitFor("id:services-console >> text:Tomcat started on port "+port, uiWait)

	// Beans tab shows unavailable guidance with Copy Config Snippet & Retry.
	app.Press("id:services.detail.tab.beans")
	app.WaitFor("id:services.actuator.unavailable", uiWait)
	app.WaitFor("id:services.actuator.copy-snippet", uiWait)
	app.WaitFor("id:services.actuator.retry", uiWait)

	// Mappings tab shows fallback banner AND statically discovered /api/orders endpoint!
	app.Press("id:services.detail.tab.mappings")
	app.WaitFor("id:services.actuator.unavailable", uiWait)
	app.WaitFor("id:services.mappings.row./api/orders", uiWait)
}

func TestServicesActuatorAndPerformanceRestrictedModeBlocked(t *testing.T) {
	root := t.TempDir()
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(`{"status":"UP"}`))
	}))
	defer srv.Close()
	parsedURL, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	port := parsedURL.Port()

	var w *workbench
	app := startWorkbenchProjectWithHandle(t, root, func(wb *workbench) { w = wb })

	release := make(chan struct{})
	defer close(release)

	cfg := goRunConfig{ID: "sb-untrusted", Name: "UntrustedBoot", TypeID: "spring-boot"}
	app.Post(func() {
		tree := w.project.Get()
		w.recordRunConfiguration(tree, cfg)
		tree.services.metricsPollInterval = 40 * time.Millisecond
		w.launchExecutionNow(tree, cfg, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
			emit(workspace.GoEvent{
				Action: "output",
				Stream: workspace.GoStdout,
				Output: "Tomcat started on port " + port + " (http) with context path ''\n",
			})
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-release:
				return nil, nil
			}
		}, nil)
	})
	app.WaitFor("id:services-console >> text:Tomcat started on port "+port, uiWait)

	// Switch workspace into Restricted Mode (untrusted + nil tools context).
	app.Post(func() {
		tree := w.project.Get()
		tree.root.SetRestricted(true)
		tree.tools = nil
	})

	// Open Health tab -> must show trust error and make ZERO HTTP hits.
	app.Press("id:services.detail.tab.health")
	app.WaitFor("id:services.actuator.health.error", uiWait)

	// Switch back to Console and open Performance drawer -> must show trust error and ZERO HTTP hits.
	app.Press("id:services.detail.tab.console")
	app.Press("id:services.perf.toggle")
	app.WaitFor("id:services.perf.error", uiWait)

	time.Sleep(120 * time.Millisecond)
	if hits.Load() != 0 {
		t.Fatalf("Restricted Mode must block all Actuator & Performance HTTP requests, got %d hits", hits.Load())
	}
}

func TestServicesPerformanceDrawerCanvasAndZeroLeakStop(t *testing.T) {
	root := t.TempDir()
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch r.URL.Path {
		case "/actuator/metrics/process.cpu.usage":
			_, _ = w.Write([]byte(`{"name":"process.cpu.usage","measurements":[{"statistic":"VALUE","value":0.42}]}`))
		case "/actuator/metrics/jvm.memory.used":
			_, _ = w.Write([]byte(`{"name":"jvm.memory.used","measurements":[{"statistic":"VALUE","value":134217728}]}`))
		case "/actuator/metrics/jvm.memory.max":
			_, _ = w.Write([]byte(`{"name":"jvm.memory.max","measurements":[{"statistic":"VALUE","value":536870912}]}`))
		case "/actuator/metrics/jvm.threads.live":
			_, _ = w.Write([]byte(`{"name":"jvm.threads.live","measurements":[{"statistic":"VALUE","value":31}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	parsedURL, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	port := parsedURL.Port()

	var w *workbench
	app := startWorkbenchProjectWithHandle(t, root, func(wb *workbench) { w = wb })

	release := make(chan struct{})
	defer close(release)

	cfg := goRunConfig{ID: "sb-perf", Name: "PerfBoot", TypeID: "spring-boot"}
	app.Post(func() {
		tree := w.project.Get()
		tree.services.metricsPollInterval = 50 * time.Millisecond
		w.recordRunConfiguration(tree, cfg)
		w.launchExecutionNow(tree, cfg, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
			emit(workspace.GoEvent{
				Action: "output",
				Stream: workspace.GoStdout,
				Output: "Starting PerfBoot using Java 21 with PID 7777\n" +
					"Tomcat started on port " + port + " (http) with context path ''\n",
			})
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-release:
				return nil, nil
			}
		}, nil)
	})

	app.WaitFor("id:services-console >> text:Tomcat started on port "+port, uiWait)

	// While collapsed, ZERO sampling hits must occur.
	app.WaitFor("id:services.perf.toggle", uiWait)
	time.Sleep(120 * time.Millisecond)
	if hits.Load() != 0 {
		t.Fatalf("collapsed Performance drawer must not poll, got %d hits", hits.Load())
	}

	// Expand drawer -> all 3 Canvas cards & RoleStatus readouts populate from Actuator metrics.
	app.Press("id:services.perf.toggle")
	app.WaitFor("id:services.perf.drawer", uiWait)
	app.WaitFor("id:services.perf.cpu.canvas", uiWait)
	app.WaitFor("id:services.perf.memory.canvas", uiWait)
	app.WaitFor("id:services.perf.threads.canvas", uiWait)
	app.WaitFor("id:services.perf.cpu.value", uiWait)
	app.WaitFor("id:services.perf.cpu.card >> text:42.0%", uiWait)
	app.WaitFor("id:services.perf.memory.card >> text:128 / 512 MB", uiWait)
	app.WaitFor("id:services.perf.threads.card >> text:31", uiWait)
	app.WaitFor("id:services.perf.drawer >> text:PID 7777", uiWait)

	// Collapse drawer -> sampling goroutine must cancel immediately (zero background leak).
	app.Press("id:services.perf.close")
	app.WaitFor("id:services.perf.toggle", uiWait)
	time.Sleep(80 * time.Millisecond)
	afterCollapse := hits.Load()
	time.Sleep(180 * time.Millisecond)
	if hits.Load() != afterCollapse {
		t.Fatalf("Performance sampler kept polling after collapse: before=%d after=%d", afterCollapse, hits.Load())
	}
}
