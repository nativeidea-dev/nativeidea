package workspace

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestResolveSpringBootServiceYAMLProfilesAndMultiModule(t *testing.T) {
	root := t.TempDir()

	// Indentation-aware YAML: spring.datasource.port MUST NOT clobber server.port,
	// and management.server.port must resolve into ManagementBaseURL.
	baseYAML := `spring:
  datasource:
    url: jdbc:postgresql://localhost:5432/shop
    port: 5432
  profiles:
    active: dev
server:
  port: 8081
  ssl:
    enabled: true
  servlet:
    context-path: /api
management:
  server:
    port: 9090
    base-path: /ops
  endpoints:
    web:
      base-path: /manage
      exposure:
        include:
          - health
          - beans
          - mappings
---
spring:
  config:
    activate:
      on-profile: staging
server:
  port: 8088
  ssl:
    enabled: false
`
	writeTestFile(t, root, "orders-service/src/main/resources/application.yml", baseYAML)
	writeTestFile(t, root, "orders-service/src/main/resources/application-prod.yml", `server:
  port: 8443
management:
  server:
    port: 9443
`)

	// 1. Base module YAML + active profile "dev" from base file.
	info := ResolveSpringBootServiceWithOptions(ResolveSpringBootServiceOptions{
		ProjectRoot: root,
		ModuleDir:   "orders-service",
		ConfigID:    "orders",
		Name:        "OrdersApp",
	})
	if info.Port != 8081 || info.BaseURL != "https://localhost:8081/api" {
		t.Fatalf("unexpected base URL/port: %+v", info)
	}
	if info.ManagementBaseURL != "https://localhost:9090/ops" || info.ActuatorBasePath != "/manage" {
		t.Fatalf("unexpected management config: %+v", info)
	}
	if !slices.Equal(info.ExposedEndpoints, []string{"health", "beans", "mappings"}) {
		t.Fatalf("ExposedEndpoints = %v", info.ExposedEndpoints)
	}
	if !slices.Equal(info.ActiveProfiles, []string{"dev"}) {
		t.Fatalf("ActiveProfiles = %v", info.ActiveProfiles)
	}

	// 2. Multi-document YAML on-profile overlay ("staging").
	staging := ResolveSpringBootServiceWithOptions(ResolveSpringBootServiceOptions{
		ProjectRoot: root,
		ModuleDir:   "orders-service",
		ConfigID:    "orders",
		Args:        []string{"--spring.profiles.active=staging"},
	})
	if staging.Port != 8088 || staging.BaseURL != "http://localhost:8088/api" {
		t.Fatalf("staging resolution failed: %+v", staging)
	}

	// 3. Separate application-prod.yml overlay via ActiveProfiles param.
	prod := ResolveSpringBootServiceWithOptions(ResolveSpringBootServiceOptions{
		ProjectRoot:    root,
		ModuleDir:      "orders-service",
		ConfigID:       "orders",
		ActiveProfiles: []string{"prod"},
	})
	if prod.Port != 8443 || prod.ManagementBaseURL != "https://localhost:9443/ops" {
		t.Fatalf("prod profile overlay failed: %+v", prod)
	}

	// 4. Live startup log overrides ports, actuator path, active profiles, PID, and Spring version.
	liveLog := `
  .   ____          _            __ _ _
 :: Spring Boot ::                (v3.3.2)

2026-12-24 INFO Starting OrdersApp using Java 21 with PID 43210 (/app/classes)
2026-12-24 INFO The following 2 profiles are active: "prod", "cloud"
2026-12-24 INFO Tomcat started on port 8083 (http) with context path '/orders'
2026-12-24 INFO Exposing 6 endpoint(s) beneath base path '/act'
2026-12-24 INFO Tomcat started on port 9093 (http) with context path ''
`
	live := ResolveSpringBootServiceWithOptions(ResolveSpringBootServiceOptions{
		ProjectRoot:   root,
		ModuleDir:     "orders-service",
		ConfigID:      "orders",
		ConsoleOutput: liveLog,
		Active:        true,
	})
	if live.Port != 8083 || live.BaseURL != "http://localhost:8083/orders" {
		t.Fatalf("live main port mismatch: %+v", live)
	}
	if live.ManagementBaseURL != "http://localhost:9093" || live.ActuatorBasePath != "/act" {
		t.Fatalf("live management port/path mismatch: %+v", live)
	}
	if live.JVMPID != 43210 || live.SpringVersion != "3.3.2" {
		t.Fatalf("live PID/version mismatch: %+v", live)
	}
	if !slices.Equal(live.ActiveProfiles, []string{"prod", "cloud"}) {
		t.Fatalf("live ActiveProfiles = %v", live.ActiveProfiles)
	}
}

func TestResolveSpringBootServiceYAMLSecurityBoundaries(t *testing.T) {
	// 1. YAML alias bomb (billion-laughs pattern) must terminate safely without hang or OOM.
	bombRoot := t.TempDir()
	bomb := `a: &a ["x", "x", "x", "x", "x", "x", "x", "x", "x", "x"]
b: &b [*a, *a, *a, *a, *a, *a, *a, *a, *a, *a]
c: &c [*b, *b, *b, *b, *b, *b, *b, *b, *b, *b]
d: &d [*c, *c, *c, *c, *c, *c, *c, *c, *c, *c]
e: &e [*d, *d, *d, *d, *d, *d, *d, *d, *d, *d]
server:
  port: 8099
`
	writeTestFile(t, bombRoot, "src/main/resources/application.yml", bomb)
	got := ResolveSpringBootService(bombRoot, "bomb", "BombApp", nil, nil, "", false)
	if got.Host != "localhost" {
		t.Fatalf("unexpected result after alias bomb: %+v", got)
	}

	// 2. Oversized (>512 KiB) application.yml must be skipped safely.
	bigRoot := t.TempDir()
	bigContent := "server:\n  port: 9999\n# " + strings.Repeat("a", 520<<10) + "\n"
	writeTestFile(t, bigRoot, "src/main/resources/application.yml", bigContent)
	gotBig := ResolveSpringBootService(bigRoot, "big", "BigApp", nil, nil, "", false)
	if gotBig.Port != 8080 {
		t.Fatalf("expected oversized config to be skipped (port 8080), got %d", gotBig.Port)
	}

	// 3. Symlink escaping project root must be rejected (Unix).
	if runtime.GOOS != "windows" {
		outside := t.TempDir()
		secretFile := filepath.Join(outside, "external.yml")
		if err := os.WriteFile(secretFile, []byte("server:\n  port: 7777\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		symRoot := t.TempDir()
		resDir := filepath.Join(symRoot, "src", "main", "resources")
		if err := os.MkdirAll(resDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(secretFile, filepath.Join(resDir, "application.yml")); err != nil {
			t.Fatal(err)
		}
		gotSym := ResolveSpringBootService(symRoot, "sym", "SymApp", nil, nil, "", false)
		if gotSym.Port != 8080 {
			t.Fatalf("expected escaping symlink to be rejected (port 8080), got %d", gotSym.Port)
		}
	}
}

func TestActuatorClientBoot2AndBoot3Endpoints(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.spring-boot.actuator.v3+json")
		switch r.URL.Path {
		case "/actuator":
			_, _ = w.Write([]byte(`{"_links":{"self":{"href":"http://localhost/actuator"},"beans":{"href":"http://localhost/actuator/beans"},"health":{"href":"http://localhost/actuator/health"},"mappings":{"href":"http://localhost/actuator/mappings"},"env":{"href":"http://localhost/actuator/env"},"metrics":{"href":"http://localhost/actuator/metrics"}}}`))
		case "/actuator/beans":
			_, _ = w.Write([]byte(`{
				"contexts": {
					"application": {
						"beans": {
							"userController": {
								"aliases": ["uc"],
								"scope": "singleton",
								"type": "com.example.UserController",
								"resource": "file [UserController.class]",
								"dependencies": ["userService"]
							},
							"userService": {
								"aliases": [],
								"scope": "singleton",
								"type": "com.example.UserService",
								"dependencies": []
							},
							"webMvcAutoConfiguration": {
								"scope": "singleton",
								"type": "org.springframework.boot.autoconfigure.web.servlet.WebMvcAutoConfiguration",
								"dependencies": []
							}
						}
					}
				}
			}`))
		case "/actuator/health":
			// Spring Boot returns HTTP 503 when overall status is DOWN.
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{
				"status": "DOWN",
				"groups": ["liveness", "readiness"],
				"components": {
					"db": {"status": "DOWN", "details": {"database": "PostgreSQL", "error": "connection refused"}},
					"diskSpace": {"status": "UP", "details": {"total": 536870912000, "free": 268435456000, "threshold": 10485760}}
				}
			}`))
		case "/actuator/mappings":
			_, _ = w.Write([]byte(`{
				"contexts": {
					"application": {
						"mappings": {
							"dispatcherServlets": {
								"dispatcherServlet": [
									{
										"handler": "com.example.UserController#list()",
										"predicate": "{GET [/api/users]}",
										"details": {
											"handlerMethod": {"className": "com.example.UserController", "name": "list"},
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
							},
							"dispatcherHandlers": {
								"webHandler": [
									{
										"handler": "com.example.ReactiveHandler#stream()",
										"predicate": "{POST [/api/stream]}"
									}
								]
							},
							"servletFilters": [
								{"name": "characterEncodingFilter", "className": "org.springframework.web.filter.CharacterEncodingFilter", "urlPatternMappings": ["/*"]}
							]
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
							"server.port": {"value": 8081, "origin": "application.yml:2:9"},
							"spring.datasource.password": {"value": "raw-secret-db-pass", "origin": "application.yml:5:15"},
							"app.jwt.secret": {"value": "super-secret-jwt", "origin": "application.yml:6:12"},
							"app.oauth.token": {"value": "******", "origin": "application.yml:7:12"},
							"app.title": {"value": "NativeShop", "origin": "application.yml:8:12"}
						}
					}
				]
			}`))
		case "/actuator/metrics/process.cpu.usage":
			_, _ = w.Write([]byte(`{"name":"process.cpu.usage","measurements":[{"statistic":"VALUE","value":0.375}]}`))
		case "/actuator/metrics/jvm.memory.used":
			_, _ = w.Write([]byte(`{"name":"jvm.memory.used","measurements":[{"statistic":"VALUE","value":134217728}]}`))
		case "/actuator/metrics/jvm.memory.max":
			_, _ = w.Write([]byte(`{"name":"jvm.memory.max","measurements":[{"statistic":"VALUE","value":536870912}]}`))
		case "/actuator/metrics/jvm.threads.live":
			_, _ = w.Write([]byte(`{"name":"jvm.threads.live","measurements":[{"statistic":"VALUE","value":42}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client := NewActuatorClient(srv.URL, "/actuator", nil)
	ctx := context.Background()

	// Discovery
	disc, err := client.Discover(ctx)
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if !disc.HasEndpoint("beans") || !disc.HasEndpoint("health") || !disc.HasEndpoint("mappings") || !disc.HasEndpoint("env") {
		t.Fatalf("missing endpoints in discovery: %+v", disc)
	}

	// Beans + reverse dependency index + library classification
	beans, err := client.FetchActuatorBeans(ctx)
	if err != nil {
		t.Fatalf("FetchActuatorBeans: %v", err)
	}
	if beans.TotalBeans != 3 || len(beans.Contexts) != 1 {
		t.Fatalf("unexpected beans snapshot: %+v", beans)
	}
	var foundUserSvc, foundLib bool
	for _, b := range beans.Contexts[0].Beans {
		if b.Name == "userService" {
			foundUserSvc = true
			if !slices.Equal(b.InjectedInto, []string{"userController"}) {
				t.Fatalf("expected userService.InjectedInto=[userController], got %v", b.InjectedInto)
			}
			if b.IsLibraryBean() {
				t.Fatal("userService should not be classified as library bean")
			}
		}
		if b.Name == "webMvcAutoConfiguration" {
			foundLib = true
			if !b.IsLibraryBean() {
				t.Fatal("webMvcAutoConfiguration must be classified as library bean")
			}
		}
	}
	if !foundUserSvc || !foundLib {
		t.Fatalf("missing expected beans: userSvc=%v lib=%v", foundUserSvc, foundLib)
	}

	// Health (HTTP 503 DOWN accepted + human-readable diskSpace formatting)
	health, err := client.FetchActuatorHealth(ctx)
	if err != nil {
		t.Fatalf("FetchActuatorHealth: %v", err)
	}
	if health.Status != "DOWN" || len(health.Components) != 2 {
		t.Fatalf("unexpected health snapshot: %+v", health)
	}
	var formattedFree string
	for _, c := range health.Components {
		if c.Name == "diskSpace" {
			for _, d := range c.Details {
				if d.Key == "free" {
					formattedFree = d.Formatted
				}
			}
		}
	}
	if !strings.Contains(formattedFree, "GB") {
		t.Fatalf("expected diskSpace.free formatted in GB, got %q", formattedFree)
	}

	// Legacy Boot 2.0/2.1 health payload with root details sub-components
	legacyHealth, err := ParseActuatorHealth([]byte(`{"status":"UP","details":{"db":{"status":"UP","details":{"database":"H2"}}}}`))
	if err != nil || legacyHealth.Status != "UP" || len(legacyHealth.Components) != 1 || legacyHealth.Components[0].Name != "db" {
		t.Fatalf("legacy Boot 2.x health parse failed: %+v, %v", legacyHealth, err)
	}

	// Mappings (Servlet + WebFlux predicate fallback + Filter classification)
	mappings, err := client.FetchActuatorMappings(ctx)
	if err != nil {
		t.Fatalf("FetchActuatorMappings: %v", err)
	}
	if len(mappings.Mappings) != 4 {
		t.Fatalf("expected 4 mappings, got %d: %+v", len(mappings.Mappings), mappings.Mappings)
	}
	var sawAPIUsers, sawWebFluxStream, sawErrorFramework bool
	for _, m := range mappings.Mappings {
		if m.PrimaryPattern() == "/api/users" && m.PrimaryMethod() == "GET" && m.ClassName == "com.example.UserController" && m.MethodName == "list" && !m.IsFrameworkMapping() {
			sawAPIUsers = true
		}
		if m.Kind == "webflux" && m.PrimaryPattern() == "/api/stream" && m.PrimaryMethod() == "POST" {
			sawWebFluxStream = true
		}
		if m.PrimaryPattern() == "/error" && m.IsFrameworkMapping() {
			sawErrorFramework = true
		}
	}
	if !sawAPIUsers || !sawWebFluxStream || !sawErrorFramework {
		t.Fatalf("unexpected mappings parse: api=%v webflux=%v errFw=%v (%+v)", sawAPIUsers, sawWebFluxStream, sawErrorFramework, mappings.Mappings)
	}

	// Environment + defense-in-depth client-side secret masking
	envSnap, err := client.FetchActuatorEnv(ctx)
	if err != nil {
		t.Fatalf("FetchActuatorEnv: %v", err)
	}
	if !slices.Equal(envSnap.ActiveProfiles, []string{"dev"}) || len(envSnap.PropertySources) != 1 {
		t.Fatalf("unexpected env snapshot: %+v", envSnap)
	}
	propMap := make(map[string]ActuatorEnvProperty)
	for _, p := range envSnap.PropertySources[0].Properties {
		propMap[p.Key] = p
	}
	for _, secretKey := range []string{"spring.datasource.password", "app.jwt.secret", "app.oauth.token"} {
		p := propMap[secretKey]
		if p.Value != "******" || !p.Masked {
			t.Fatalf("sensitive key %q must be masked, got %+v", secretKey, p)
		}
	}
	if propMap["app.title"].Value != "NativeShop" || propMap["app.title"].Masked {
		t.Fatalf("non-sensitive key should remain readable, got %+v", propMap["app.title"])
	}

	// Metrics performance sample
	sample, err := client.FetchActuatorPerformanceSample(ctx)
	if err != nil {
		t.Fatalf("FetchActuatorPerformanceSample: %v", err)
	}
	if sample.Source != "actuator" || sample.CPUPercent < 37 || sample.CPUPercent > 38 ||
		sample.HeapUsedMB < 127 || sample.HeapUsedMB > 129 ||
		sample.HeapMaxMB < 511 || sample.HeapMaxMB > 513 || sample.ThreadCount != 42 {
		t.Fatalf("unexpected metrics sample: %+v", sample)
	}
}

func TestActuatorClientSecuritySSRFRedirectAndSizeCap(t *testing.T) {
	ctx := context.Background()

	// 1. Non-loopback hosts must be rejected immediately.
	for _, bad := range []string{"http://example.com:8080", "http://192.168.1.10:8080", "http://user:pass@localhost:8080", "ftp://localhost:8080"} {
		c := NewActuatorClient(bad, "/actuator", nil)
		if _, err := c.FetchActuatorHealth(ctx); !errors.Is(err, ErrActuatorNonLoopback) {
			t.Fatalf("expected ErrActuatorNonLoopback for %q, got %v", bad, err)
		}
	}

	// 2. Redirects must be blocked (never followed even to another loopback URL).
	redirectHits := 0
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirectHits++
		_, _ = w.Write([]byte(`{"status":"UP"}`))
	}))
	defer target.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/actuator/health", http.StatusFound)
	}))
	defer redirector.Close()

	cRedirect := NewActuatorClient(redirector.URL, "/actuator", nil)
	if _, err := cRedirect.FetchActuatorHealth(ctx); err == nil || !strings.Contains(err.Error(), "redirect blocked") {
		t.Fatalf("expected redirect blocked error, got %v", err)
	}
	if redirectHits != 0 {
		t.Fatalf("redirect target must never be contacted, hits=%d", redirectHits)
	}

	// 3. Response exceeding MaxResponseBytes must be rejected.
	hugeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("x", 2048)))
	}))
	defer hugeSrv.Close()
	cCap := NewActuatorClient(hugeSrv.URL, "/actuator", nil)
	cCap.MaxResponseBytes = 512
	if _, err := cCap.FetchActuatorBeans(ctx); !errors.Is(err, ErrActuatorResponseTooLarge) {
		t.Fatalf("expected ErrActuatorResponseTooLarge, got %v", err)
	}

	// 4. 404/403 must classify as ErrActuatorEndpointNotExposed.
	notFoundSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer notFoundSrv.Close()
	cNF := NewActuatorClient(notFoundSrv.URL, "/actuator", nil)
	if _, err := cNF.FetchActuatorEnv(ctx); !errors.Is(err, ErrActuatorEndpointNotExposed) {
		t.Fatalf("expected ErrActuatorEndpointNotExposed, got %v", err)
	}
}

func TestActuatorReviewRegressionsClientReuseRootBasePathMaskingAndSymlinks(t *testing.T) {
	ctx := context.Background()

	// P0-3: ActuatorClient reuses one hardened http.Client + bounded Transport across requests.
	cReuse := NewActuatorClient("http://127.0.0.1:8080", "/actuator", nil)
	hc1 := cReuse.httpClient()
	hc2 := cReuse.httpClient()
	if hc1 != hc2 {
		t.Fatal("ActuatorClient must reuse the same *http.Client across calls")
	}
	tr, ok := hc1.Transport.(*http.Transport)
	if !ok || tr == nil {
		t.Fatalf("expected *http.Transport, got %T", hc1.Transport)
	}
	if tr.IdleConnTimeout <= 0 || tr.MaxIdleConns == 0 || tr.MaxIdleConnsPerHost == 0 {
		t.Fatalf("expected bounded Transport pool/idle timeout, got idle=%v max=%d perHost=%d", tr.IdleConnTimeout, tr.MaxIdleConns, tr.MaxIdleConnsPerHost)
	}

	// P1-3: Explicit root base-path "/" must hit /health directly (NOT /actuator/health),
	// and malformed base paths with ?, #, @, .., or whitespace must be rejected.
	var hitPaths []string
	rootSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitPaths = append(hitPaths, r.URL.Path)
		if r.URL.Path == "/health" {
			_, _ = w.Write([]byte(`{"status":"UP"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer rootSrv.Close()

	cfgRoot := t.TempDir()
	writeTestFile(t, cfgRoot, "src/main/resources/application.yml", `server:
  port: 8080
management:
  server:
    address: 127.0.0.1
    ssl:
      enabled: true
  endpoints:
    web:
      base-path: /
`)
	rootInfo := ResolveSpringBootService(cfgRoot, "root-act", "RootAct", nil, nil, "", false)
	if rootInfo.ActuatorBasePath != "/" {
		t.Fatalf("ActuatorBasePath = %q, want \"/\"", rootInfo.ActuatorBasePath)
	}
	if !strings.HasPrefix(rootInfo.ManagementBaseURL, "https://127.0.0.1:") {
		t.Fatalf("expected https://127.0.0.1 management URL (P2-2), got %q", rootInfo.ManagementBaseURL)
	}
	// Non-loopback management.server.address must be ignored in favor of localhost.
	nonLoopRoot := t.TempDir()
	writeTestFile(t, nonLoopRoot, "src/main/resources/application.properties", "management.server.address=10.20.30.40\nmanagement.server.port=9091\n")
	nonLoopInfo := ResolveSpringBootService(nonLoopRoot, "nl", "NonLoop", nil, nil, "", false)
	if !strings.HasPrefix(nonLoopInfo.ManagementBaseURL, "http://localhost:9091") {
		t.Fatalf("non-loopback management.server.address must fall back to localhost, got %q", nonLoopInfo.ManagementBaseURL)
	}
	cRoot := NewActuatorClient(rootSrv.URL, rootInfo.ActuatorBasePath, nil)
	defer cRoot.CloseIdleConnections()
	h, err := cRoot.FetchActuatorHealth(ctx)
	if err != nil || h.Status != "UP" {
		t.Fatalf("root-mounted /health failed: %+v, %v (hits=%v)", h, err, hitPaths)
	}
	if !slices.Equal(hitPaths, []string{"/health"}) {
		t.Fatalf("expected single hit to /health, got %v", hitPaths)
	}
	for _, badBase := range []string{"/act?x=1", "/act#frag", "/act@evil", "/../etc", "/act path", "/act\n"} {
		cBad := NewActuatorClient(rootSrv.URL, badBase, nil)
		if _, err := cBad.FetchActuatorHealth(ctx); !errors.Is(err, ErrActuatorNonLoopback) {
			t.Fatalf("expected invalid basePath %q to be rejected with ErrActuatorNonLoopback, got %v", badBase, err)
		}
	}

	// P1-4: Extended sensitive key regex + value-level URL/JDBC/query credential redaction.
	envJSON := []byte(`{
		"activeProfiles": ["prod"],
		"propertySources": [{
			"name": "config",
			"properties": {
				"spring.datasource.url": {"value": "jdbc:postgresql://admin:dbSecret99@db.internal:5432/shop?password=qpass&ssl=true"},
				"spring.data.redis.url": {"value": "redis://:redisPass42@127.0.0.1:6379"},
				"app.jdbc.extra": {"value": "jdbc:sqlserver://host;password=semiSecret;encrypt=true"},
				"app.webhook.url": {"value": "https://hooks.internal/notify?token=tok_abc123&env=prod"},
				"app.session.cookie": {"value": "sid=xyz"},
				"app.auth.bearer": {"value": "eyJhbGciOi"},
				"app.signing.alg": {"value": "hmac-secret"},
				"app.db.dsn": {"value": "postgres://u:p@h/db"},
				"app.db.passwd": {"value": "pw1"},
				"app.db.pwd": {"value": "pw2"},
				"app.azure.connection_string": {"value": "AccountKey=secret"},
				"app.azure.connection-string": {"value": "AccountKey=secret2"},
				"app.azure.connectionString": {"value": "AccountKey=secret3"},
				"app.public.url": {"value": "https://docs.example.com/guide"}
			}
		}]
	}`)
	envSnap, err := ParseActuatorEnv(envJSON)
	if err != nil {
		t.Fatalf("ParseActuatorEnv: %v", err)
	}
	gotProps := make(map[string]ActuatorEnvProperty)
	for _, p := range envSnap.PropertySources[0].Properties {
		gotProps[p.Key] = p
	}
	for _, leaked := range []string{"dbSecret99", "qpass", "redisPass42", "semiSecret", "tok_abc123", "sid=xyz", "eyJhbGciOi", "hmac-secret", "pw1", "pw2", "AccountKey=secret"} {
		for _, p := range gotProps {
			if strings.Contains(p.Value, leaked) {
				t.Fatalf("secret %q leaked in property %q: %q", leaked, p.Key, p.Value)
			}
		}
	}
	if !strings.Contains(gotProps["spring.datasource.url"].Value, "admin:******@db.internal") ||
		!strings.Contains(gotProps["spring.datasource.url"].Value, "password=******") {
		t.Fatalf("unexpected redacted datasource url: %+v", gotProps["spring.datasource.url"])
	}
	if !strings.Contains(gotProps["spring.data.redis.url"].Value, "redis://:******@127.0.0.1:6379") || !gotProps["spring.data.redis.url"].Masked {
		t.Fatalf("unexpected redacted redis url: %+v", gotProps["spring.data.redis.url"])
	}
	if gotProps["app.public.url"].Value != "https://docs.example.com/guide" || gotProps["app.public.url"].Masked {
		t.Fatalf("public URL should not be masked: %+v", gotProps["app.public.url"])
	}

	// P2-2: Deeply nested health components are capped cleanly at maxHealthComponentDepth.
	deep := `{"status":"UP"}`
	for i := 0; i < 24; i++ {
		deep = `{"status":"UP","components":{"nested":` + deep + `}}`
	}
	deepSnap, err := ParseActuatorHealth([]byte(deep))
	if err != nil || deepSnap.Status != "UP" {
		t.Fatalf("deep health parse failed: %+v, %v", deepSnap, err)
	}
	depth := 0
	cur := deepSnap.Components
	for len(cur) > 0 {
		depth++
		cur = cur[0].Components
	}
	if depth > maxHealthComponentDepth {
		t.Fatalf("health component depth %d exceeded cap %d", depth, maxHealthComponentDepth)
	}

	// P2-5: Unsafe profile names containing ".." are rejected by both regex and helper.
	for _, badProfile := range []string{"..", "foo..bar", ".", ".hidden", "trail."} {
		if reSpringSafeProfile.MatchString(badProfile) || isSafeSpringProfile(badProfile) {
			t.Fatalf("unsafe profile %q must be rejected", badProfile)
		}
	}
	if !reSpringSafeProfile.MatchString("prod-v1.2") || !isSafeSpringProfile("prod-v1.2") {
		t.Fatal("valid profile name prod-v1.2 should be accepted")
	}

	// P1-2: Parent directory symlink escaping projectRoot must be rejected by os.OpenRoot.
	if runtime.GOOS != "windows" {
		outside := t.TempDir()
		if err := os.WriteFile(filepath.Join(outside, "application.yml"), []byte("server:\n  port: 7777\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		projRoot := t.TempDir()
		mainDir := filepath.Join(projRoot, "src", "main")
		if err := os.MkdirAll(mainDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(mainDir, "resources")); err != nil {
			t.Fatal(err)
		}
		gotEsc := ResolveSpringBootService(projRoot, "esc", "EscApp", nil, nil, "", false)
		if gotEsc.Port != 8080 {
			t.Fatalf("parent-directory symlink escape must be blocked (port 8080), got %d", gotEsc.Port)
		}
	}
}
