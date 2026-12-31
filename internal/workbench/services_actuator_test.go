package workbench

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"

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

	// Mappings tab shows unavailable guidance card with Copy Config Snippet & Retry.
	app.Press("id:services.detail.tab.mappings")
	app.WaitFor("id:services.actuator.unavailable", uiWait)
	app.WaitFor("id:services.actuator.copy-snippet", uiWait)
	app.WaitFor("id:services.actuator.retry", uiWait)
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

	// Switch workspace into Restricted Mode (reactive tree.trusted = false + root restricted + nil tools).
	app.Post(func() {
		tree := w.project.Get()
		tree.trusted.Set(false)
		tree.root.SetRestricted(true)
		tree.tools = nil
	})
	app.WaitFor("id:project-trust.banner", uiWait)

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
		tree.services.metricsPollInterval = 100 * time.Millisecond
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
	time.Sleep(120 * time.Millisecond)
	afterCollapse := hits.Load()
	time.Sleep(260 * time.Millisecond)
	if hits.Load() != afterCollapse {
		t.Fatalf("Performance sampler kept polling after collapse: before=%d after=%d", afterCollapse, hits.Load())
	}

	// P0-1: Re-expand, hide Services dock -> polling must stop immediately; re-show -> polling resumes.
	app.Press("id:services.perf.toggle")
	app.WaitFor("id:services.perf.drawer", uiWait)
	app.WaitUntil(uiWait, func() bool { return hits.Load() > afterCollapse })
	app.Post(func() {
		w.hideDock(w.project.Get(), servicesPaneID)
	})
	app.WaitUntil(uiWait, func() bool { return !w.project.Get().docks.visible(servicesPaneID) })
	time.Sleep(120 * time.Millisecond)
	afterHide := hits.Load()
	time.Sleep(260 * time.Millisecond)
	if hits.Load() != afterHide {
		t.Fatalf("Performance sampler kept polling while Services dock was hidden: before=%d after=%d", afterHide, hits.Load())
	}

	// Re-show dock -> polling resumes, then switch active project tab -> polling stops immediately.
	app.Post(func() {
		w.project.Get().docks.show(servicesPaneID)
	})
	app.WaitUntil(uiWait, func() bool { return hits.Load() > afterHide })
	otherRoot := t.TempDir()
	var origTab *projectTab
	app.Post(func() {
		if tabs := w.projectTabs.Get(); len(tabs) > 0 {
			origTab = tabs[0]
		}
		trustProjectPath(t, w, otherRoot)
		w.openProjectInTab(otherRoot)
	})
	app.WaitUntil(uiWait, func() bool {
		return len(w.projectTabs.Get()) >= 2 && w.project.Get() != nil && origTab != nil && w.project.Get() != origTab.tree
	})
	time.Sleep(120 * time.Millisecond)
	afterSwitch := hits.Load()
	time.Sleep(260 * time.Millisecond)
	if hits.Load() != afterSwitch {
		t.Fatalf("Performance sampler kept polling while another project tab was active: before=%d after=%d", afterSwitch, hits.Load())
	}
	app.Post(func() {
		w.switchProjectTab(origTab)
	})
	app.WaitUntil(uiWait, func() bool { return hits.Load() > afterSwitch })

	// Window moves to LifecycleBackground -> polling stops immediately; returns to Active -> resumes.
	app.SetWindowEnvironment("", func(env *core.Environment) {
		env.Lifecycle = core.LifecycleBackground
	})
	app.Settle()
	time.Sleep(120 * time.Millisecond)
	afterBG := hits.Load()
	time.Sleep(260 * time.Millisecond)
	if hits.Load() != afterBG {
		t.Fatalf("Performance sampler kept polling while window was inactive: before=%d after=%d", afterBG, hits.Load())
	}
	app.SetWindowEnvironment("", func(env *core.Environment) {
		env.Lifecycle = core.LifecycleActive
	})
	app.WaitUntil(uiWait, func() bool { return hits.Load() > afterBG })

	// Revoke project trust -> polling stops immediately; restore trust -> resumes cleanly.
	var prevTools context.Context
	app.Post(func() {
		tree := w.project.Get()
		prevTools = tree.tools
		tree.root.SetRestricted(true)
		tree.tools = nil
		tree.trusted.Set(false)
	})
	app.Settle()
	time.Sleep(120 * time.Millisecond)
	afterUntrust := hits.Load()
	time.Sleep(260 * time.Millisecond)
	if hits.Load() != afterUntrust {
		t.Fatalf("Performance sampler kept polling after trust revocation: before=%d after=%d", afterUntrust, hits.Load())
	}
	app.Post(func() {
		tree := w.project.Get()
		tree.root.SetRestricted(false)
		tree.tools = prevTools
		tree.trusted.Set(true)
	})
	app.WaitUntil(uiWait, func() bool { return hits.Load() > afterUntrust })
}

func TestServicesActuatorHealthAutoRefreshLifecycleAndTrust(t *testing.T) {
	root := t.TempDir()
	var healthHits atomic.Int64
	var blockNext atomic.Bool
	inFlightStarted := make(chan struct{}, 4)
	inFlightCancelled := make(chan struct{}, 4)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/actuator/health" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if blockNext.CompareAndSwap(true, false) {
			select {
			case inFlightStarted <- struct{}{}:
			default:
			}
			<-r.Context().Done()
			select {
			case inFlightCancelled <- struct{}{}:
			default:
			}
			return
		}
		healthHits.Add(1)
		w.Header().Set("Content-Type", "application/vnd.spring-boot.actuator.v3+json")
		_, _ = w.Write([]byte(`{"status":"UP","components":{"ping":{"status":"UP"}}}`))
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

	cfg := goRunConfig{ID: "sb-health-life", Name: "HealthLifeBoot", TypeID: "spring-boot"}
	app.Post(func() {
		tree := w.project.Get()
		tree.services.healthRefreshInterval = 150 * time.Millisecond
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

	// Open Health tab and enable Auto-refresh (5s in prod, 150ms in test).
	app.Press("id:services.detail.tab.health")
	app.WaitFor("id:services.health.status >> text:UP", uiWait)
	app.Press("id:services.health.auto-refresh")
	initialHits := healthHits.Load()
	app.WaitUntil(uiWait, func() bool { return healthHits.Load() >= initialHits+2 })

	// 1. Trigger an in-flight health request and hide Services dock -> must cancel in-flight request & stop timer.
	blockNext.Store(true)
	app.WaitUntil(uiWait, func() bool {
		select {
		case <-inFlightStarted:
			return true
		default:
			return false
		}
	})
	app.Post(func() {
		w.hideDock(w.project.Get(), servicesPaneID)
	})
	app.WaitUntil(uiWait, func() bool { return !w.project.Get().docks.visible(servicesPaneID) })
	select {
	case <-inFlightCancelled:
	case <-time.After(uiWait):
		t.Fatal("hiding Services dock did not cancel in-flight health request")
	}
	time.Sleep(120 * time.Millisecond)
	afterHide := healthHits.Load()
	time.Sleep(350 * time.Millisecond)
	if healthHits.Load() != afterHide {
		t.Fatalf("Health auto-refresh kept polling while dock hidden: before=%d after=%d", afterHide, healthHits.Load())
	}

	// 2. Re-show dock -> resumes; switch project tab -> stops; restore -> resumes.
	app.Post(func() {
		w.project.Get().docks.show(servicesPaneID)
	})
	app.WaitUntil(uiWait, func() bool { return healthHits.Load() > afterHide })
	otherRoot := t.TempDir()
	var origTab *projectTab
	app.Post(func() {
		if tabs := w.projectTabs.Get(); len(tabs) > 0 {
			origTab = tabs[0]
		}
		trustProjectPath(t, w, otherRoot)
		w.openProjectInTab(otherRoot)
	})
	app.WaitUntil(uiWait, func() bool {
		return len(w.projectTabs.Get()) >= 2 && w.project.Get() != nil && origTab != nil && w.project.Get() != origTab.tree
	})
	time.Sleep(120 * time.Millisecond)
	afterSwitch := healthHits.Load()
	time.Sleep(350 * time.Millisecond)
	if healthHits.Load() != afterSwitch {
		t.Fatalf("Health auto-refresh kept polling while another project tab was active: before=%d after=%d", afterSwitch, healthHits.Load())
	}
	app.Post(func() {
		w.switchProjectTab(origTab)
	})
	app.WaitUntil(uiWait, func() bool { return healthHits.Load() > afterSwitch })

	// 3. Window inactive -> stops; active -> resumes.
	app.SetWindowEnvironment("", func(env *core.Environment) {
		env.Lifecycle = core.LifecycleBackground
	})
	app.Settle()
	time.Sleep(120 * time.Millisecond)
	afterBG := healthHits.Load()
	time.Sleep(350 * time.Millisecond)
	if healthHits.Load() != afterBG {
		t.Fatalf("Health auto-refresh kept polling while window inactive: before=%d after=%d", afterBG, healthHits.Load())
	}
	app.SetWindowEnvironment("", func(env *core.Environment) {
		env.Lifecycle = core.LifecycleActive
	})
	app.WaitUntil(uiWait, func() bool { return healthHits.Load() > afterBG })

	// 4. Revoke trust -> stops immediately; restore trust -> resumes cleanly.
	var prevTools context.Context
	app.Post(func() {
		tree := w.project.Get()
		prevTools = tree.tools
		tree.root.SetRestricted(true)
		tree.tools = nil
		tree.trusted.Set(false)
	})
	app.Settle()
	time.Sleep(120 * time.Millisecond)
	afterUntrust := healthHits.Load()
	time.Sleep(350 * time.Millisecond)
	if healthHits.Load() != afterUntrust {
		t.Fatalf("Health auto-refresh kept polling after trust revocation: before=%d after=%d", afterUntrust, healthHits.Load())
	}

	// P1-1: promptServiceTrust must route remote projects to trustPromptForRemote (allowFolder=false).
	var remoteAllowFolder bool
	app.Post(func() {
		remoteTree := &projectTree{canonical: "remote://dev/app", remote: &remoteProjectSession{}}
		w.promptServiceTrust(remoteTree, nil)
		if w.trustPrompt != nil {
			remoteAllowFolder = w.trustPrompt.allowFolder
		}
		w.openDialog.Set("")
		w.trustPrompt = nil
	})
	app.Settle()
	if remoteAllowFolder {
		t.Fatal("promptServiceTrust must route remote projects to trustPromptForRemote (allowFolder=false)")
	}

	app.Post(func() {
		tree := w.project.Get()
		tree.root.SetRestricted(false)
		tree.tools = prevTools
		tree.trusted.Set(true)
	})
	app.WaitUntil(uiWait, func() bool { return healthHits.Load() > afterUntrust })

	// P1-5: Rerun via launchExecutionNow -> attachRunSession must increment all 4 reqIDs, clear stale loading flags, and clear perf samples.
	var rerunOK bool
	app.Post(func() {
		tree := w.project.Get()
		svc := tree.services
		st := svc.actuatorState(w.cx, cfg.ID)
		perf := svc.performanceState(w.cx, cfg.ID)
		st.beansState.loading.Set(true)
		st.healthState.loading.Set(true)
		st.mappingsState.loading.Set(true)
		st.envState.loading.Set(true)
		b0, h0, m0, e0 := st.beansState.reqID, st.healthState.reqID, st.mappingsState.reqID, st.envState.reqID
		perf.buf.Push(workspace.ProcessMetricSample{CPUPercent: 12})
		perf.samples.Set(perf.buf.Snapshot())
		w.launchExecutionNow(tree, cfg, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
			<-ctx.Done()
			return nil, ctx.Err()
		}, nil)
		rerunOK = st.beansState.reqID > b0 &&
			st.healthState.reqID > h0 &&
			st.mappingsState.reqID > m0 &&
			st.envState.reqID > e0 &&
			!st.beansState.loading.GetUntracked() &&
			!st.healthState.loading.GetUntracked() &&
			!st.mappingsState.loading.GetUntracked() &&
			!st.envState.loading.GetUntracked() &&
			len(perf.buf.Snapshot()) == 0 &&
			len(perf.samples.GetUntracked()) == 0
	})
	app.Settle()
	if !rerunOK {
		t.Fatal("attachRunSession rerun did not increment all 4 reqIDs, clear loading flags, and reset perf buffer")
	}
}

func TestServicesActuatorPerTabIsolationAndDynamicPortRefresh(t *testing.T) {
	root := t.TempDir()
	// P0-2: Beans returns 404 while Health returns 200 UP, and Env waits on a gate to exercise mid-request tab switching.
	envStarted := make(chan struct{}, 2)
	envRelease := make(chan struct{})
	var releaseEnvOnce sync.Once
	releaseEnv := func() { releaseEnvOnce.Do(func() { close(envRelease) }) }
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.spring-boot.actuator.v3+json")
		switch r.URL.Path {
		case "/actuator/health":
			_, _ = w.Write([]byte(`{"status":"UP","components":{"ping":{"status":"UP"}}}`))
		case "/actuator/env":
			select {
			case envStarted <- struct{}{}:
			default:
			}
			select {
			case <-envRelease:
			case <-r.Context().Done():
				return
			}
			_, _ = w.Write([]byte(`{"activeProfiles":["dev"],"propertySources":[{"name":"app","properties":{"app.mode":{"value":"ready"}}}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	defer releaseEnv()
	parsedURL, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	port := parsedURL.Port()

	var w *workbench
	app := startWorkbenchProjectWithHandle(t, root, func(wb *workbench) { w = wb })

	release := make(chan struct{})
	defer close(release)

	cfg := goRunConfig{ID: "sb-iso", Name: "IsoBootApp", TypeID: "spring-boot"}
	app.Post(func() {
		tree := w.project.Get()
		w.recordRunConfiguration(tree, cfg)
		w.launchExecutionNow(tree, cfg, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
			// Initially start WITHOUT logging the bound port (simulates server.port=0 before bind).
			emit(workspace.GoEvent{
				Action: "output",
				Stream: workspace.GoStdout,
				Output: "Starting IsoBootApp...\n",
			})
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-release:
				return nil, nil
			}
		}, nil)
	})
	app.WaitFor("id:services-console >> text:Starting IsoBootApp", uiWait)

	// Open Health tab before port is known (will fail/unavailable), then emit real bound port ->
	// P1-5: springRevision bump must automatically re-fetch Health and display UP!
	app.Press("id:services.detail.tab.health")
	app.WaitFor("id:services.actuator.health.panel", uiWait)

	app.Post(func() {
		w.project.Get().services.recordSpringBootOutput("sb-iso", "Tomcat started on port "+port+" (http) with context path ''\n", true)
	})
	app.WaitFor("id:services.health.status >> text:UP", uiWait)

	// P0-2: Switch to Beans (returns 404 -> unavailable), then switch back to Health ->
	// Health MUST remain UP and unaffected by Beans' 404!
	app.Press("id:services.detail.tab.beans")
	app.WaitFor("id:services.actuator.unavailable", uiWait)
	app.Press("id:services.detail.tab.health")
	app.WaitFor("id:services.health.status >> text:UP", uiWait)

	// P0-2: Switch to Env (blocks mid-request), switch away to Health (still UP), unblock Env,
	// and switch back to Env -> Env must render its data (never left blank).
	app.Press("id:services.detail.tab.env")
	select {
	case <-envStarted:
	case <-time.After(uiWait):
		t.Fatal("timed out waiting for in-flight /actuator/env request")
	}
	app.Press("id:services.detail.tab.health")
	app.WaitFor("id:services.health.status >> text:UP", uiWait)
	releaseEnv()
	app.Press("id:services.detail.tab.env")
	app.WaitFor("id:services.env.tree >> text:app.mode", uiWait)
}

func TestResolveJavaClassSourceFileSecurityBoundaries(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "src/main/java/com/example/SafeApp.java", "package com.example;\npublic class SafeApp {\n    public void run() {}\n}\n")

	// Valid lookup succeeds.
	rel, line := resolveJavaClassSourceFile(context.Background(), root, "", "com.example.SafeApp", "run")
	if rel != "src/main/java/com/example/SafeApp.java" || line != 2 {
		t.Fatalf("valid lookup = (%q, %d), want (src/main/java/com/example/SafeApp.java, 2)", rel, line)
	}

	// Malicious FQCNs must be rejected immediately.
	for _, bad := range []string{"../../etc/passwd", "com/example/SafeApp", `com\example\SafeApp`, "com..example.SafeApp", "com.example.SafeApp\x00"} {
		if r, _ := resolveJavaClassSourceFile(context.Background(), root, "", bad, ""); r != "" {
			t.Fatalf("malicious fqcn %q must be rejected, got %q", bad, r)
		}
	}

	// Escaping moduleDir (absolute or relative "..") must be ignored safely (does not escape root).
	outside := t.TempDir()
	writeSearchFixture(t, outside, "src/main/java/com/evil/Secret.java", "package com.evil;\npublic class Secret {}\n")
	if r, _ := resolveJavaClassSourceFile(context.Background(), root, outside, "com.evil.Secret", ""); r != "" {
		t.Fatalf("escaping absolute moduleDir must be rejected, got %q", r)
	}
	if r, _ := resolveJavaClassSourceFile(context.Background(), root, "../"+filepath.Base(outside), "com.evil.Secret", ""); r != "" {
		t.Fatalf("escaping relative moduleDir must be rejected, got %q", r)
	}

	// Parent directory symlink escaping project root must be blocked by os.OpenRoot.
	if runtime.GOOS != "windows" {
		symRoot := t.TempDir()
		if err := os.MkdirAll(filepath.Join(symRoot, "src", "main"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(outside, "src", "main", "java"), filepath.Join(symRoot, "src", "main", "java")); err != nil {
			t.Fatal(err)
		}
		if r, _ := resolveJavaClassSourceFile(context.Background(), symRoot, "", "com.evil.Secret", ""); r != "" {
			t.Fatalf("parent directory symlink escape must be rejected, got %q", r)
		}
	}
}
