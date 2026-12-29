package workbench

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/toolchain"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func TestHTTPProxySettingsCheckDraftAndRouteRequests(t *testing.T) {
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !r.URL.IsAbs() || r.URL.Hostname() != "nativeidea-fixture.test" {
			t.Errorf("invalid proxy request: %v", r.URL)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.URL.Path == "/graphql" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, "{\"data\":{\"message\":\"graph from proxy\"}}")
			return
		}
		_, _ = io.WriteString(w, "response from proxy")
	}))
	t.Cleanup(proxy.Close)
	address, err := url.Parse(proxy.URL)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	writeSearchFixture(t, root, "requests.http", "GET http://nativeidea-fixture.test/http\n")
	writeSearchFixture(t, root, "query.graphql", "query Fixture { message }\n")
	writeSearchFixture(t, root, "graphql.config.yml", "extensions:\n  endpoints:\n    fixture: http://nativeidea-fixture.test/graphql\n")
	app := startLocalProject(t, root)
	const host = "id:http-proxy.host"
	const port = "id:http-proxy.port"
	draft := func(settings *nsgotest.Surface) {
		t.Helper()
		settings.Press("id:http-proxy.manual")
		if !settings.Find("id:http-proxy.check-open").Props.Disabled {
			t.Fatal("the connection check needs a manual proxy host")
		}
		settings.Type(host, address.Hostname())
		settings.Clear(port)
		settings.Type(port, address.Port())
		settings.Key("Enter")
	}
	settings := openSettingsPage(t, app, "HTTP Proxy")
	if !settings.Find("id:http-proxy.auto").Props.Checked || !settings.Find(host).Props.Disabled {
		t.Fatal("auto mode did not disable manual fields")
	}
	draft(settings)
	settings.Resize(540, 680)
	settings.Press("id:http-proxy.check-open")
	settings.Type("id:http-proxy.target", "http://nativeidea-fixture.test/check")
	settings.Press("id:http-proxy.check")
	settings.WaitUntil(uiWait, func() bool {
		return strings.Contains(settings.Find("id:http-proxy.check-status").Text, "200 OK")
	})
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	settings = openSettingsPage(t, app, "HTTP Proxy")
	if !settings.Find("id:http-proxy.auto").Props.Checked || settings.Find(host).Text != "" {
		t.Fatal("checking the staged proxy applied the settings")
	}
	draft(settings)
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.Resize(960, 640)
	app.DoublePress("id:folder-entries >> text:requests.http")
	app.WaitFor("id:http-toolbar", uiWait)
	app.Key("mod+enter")
	app.WaitFor("id:http-result >> text:response from proxy", uiWait)
	app.DoublePress("id:folder-entries >> text:query.graphql")
	app.WaitFor("id:graphql-toolbar", uiWait)
	const execute = "id:graphql.runQuery"
	app.WaitUntil(uiWait, func() bool { return !app.Find(execute).Props.Disabled })
	app.Press(execute)
	app.WaitFor("id:graphql-result-body >> text:graph from proxy", uiWait)
}

func TestHTTPProxySettingsRadioModesValidationAndAutoDetectClient(t *testing.T) {
	var proxyHits int
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits++
		_, _ = io.WriteString(w, "ok-via-proxy")
	}))
	t.Cleanup(proxy.Close)
	t.Setenv("HTTP_PROXY", proxy.URL)
	t.Setenv("HTTPS_PROXY", proxy.URL)

	var w *workbench
	app := startWelcomeFixture(t, func(wb *workbench) { w = wb })
	settings := openSettingsPage(t, app, "HTTP Proxy")

	// Wait for async system/env proxy detection label to finish and show detected proxy.
	settings.WaitUntil(uiWait, func() bool {
		if !settings.Exists("id:http-proxy.auto-detected") {
			return false
		}
		txt := settings.Find("id:http-proxy.auto-detected").Text
		return strings.Contains(txt, "127.0.0.1:")
	})

	// No proxy disables manual fields and hides validation error.
	settings.Press("id:http-proxy.none")
	if !settings.Find("id:http-proxy.none").Props.Checked || !settings.Find("id:http-proxy.host").Props.Disabled {
		t.Fatal("No proxy mode should disable manual fields")
	}

	// Manual mode enables manual fields, shows inline validation error for empty host,
	// and switches default HTTP/SOCKS port cleanly.
	settings.Press("id:http-proxy.manual")
	settings.WaitFor("id:http-proxy.validation", uiWait)
	if settings.Find("id:http-proxy.host").Props.Disabled {
		t.Fatal("Manual mode should enable host input")
	}
	assertDraftPort := func(want int) {
		t.Helper()
		var got int
		var done bool
		app.Post(func() {
			got = w.settings.draft.Get().Port
			done = true
		})
		settings.WaitUntil(uiWait, func() bool { return done })
		if got != want {
			t.Fatalf("draft proxy port = %d, want %d", got, want)
		}
	}
	settings.Press("id:http-proxy.type.socks")
	assertDraftPort(1080)
	settings.Press("id:http-proxy.type.http")
	assertDraftPort(80)

	// Switch back to Auto-detect, check connection inline (page stays visible!) and verify route feedback.
	settings.Press("id:http-proxy.auto")
	settings.Press("id:http-proxy.check-open")
	settings.WaitFor("id:http-proxy.check-panel", uiWait)
	if !settings.Exists("id:http-proxy.none") {
		t.Fatal("opening Check connection panel should not hide the HTTP Proxy settings form")
	}
	settings.Type("id:http-proxy.target", "http://nativeidea-auto-ui.test/health")
	settings.Press("id:http-proxy.check")
	settings.WaitUntil(uiWait, func() bool {
		txt := settings.Find("id:http-proxy.check-status").Text
		return strings.Contains(txt, "200 OK") && strings.Contains(txt, "via http://127.0.0.1:")
	})

	// Verify workbench's unified proxyHTTPClient routes a live request through the auto-detected proxy.
	client := w.proxyHTTPClient(0)
	resp, err := client.Get("http://nativeidea-client-check.test/ping")
	if err != nil {
		t.Fatalf("proxyHTTPClient request failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "ok-via-proxy" || proxyHits < 2 {
		t.Fatalf("proxyHTTPClient body = %q, proxyHits = %d", string(body), proxyHits)
	}
}

func TestWorkbenchToolchainLiveProxySwitchAndSubprocessEnv(t *testing.T) {
	releaseTLS := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ruff-1.0.0":
			_, _ = io.WriteString(w, "#!/bin/sh\necho v1.0.0\n")
		case "/ruff-2.0.0":
			_, _ = io.WriteString(w, "#!/bin/sh\necho v2.0.0\n")
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(releaseTLS.Close)

	var hitsA, hitsB atomic.Int32
	startConnectProxy := func(counter *atomic.Int32, backendAddr string) *httptest.Server {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodConnect {
				http.Error(w, "expected CONNECT", http.StatusMethodNotAllowed)
				return
			}
			counter.Add(1)
			backend, err := net.Dial("tcp", backendAddr)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			hj, ok := w.(http.Hijacker)
			if !ok {
				_ = backend.Close()
				http.Error(w, "hijack unsupported", http.StatusInternalServerError)
				return
			}
			clientConn, _, err := hj.Hijack()
			if err != nil {
				_ = backend.Close()
				return
			}
			_, _ = io.WriteString(clientConn, "HTTP/1.1 200 Connection Established\r\n\r\n")
			go func() {
				defer backend.Close()
				defer clientConn.Close()
				_, _ = io.Copy(backend, clientConn)
			}()
			go func() {
				defer backend.Close()
				defer clientConn.Close()
				_, _ = io.Copy(clientConn, backend)
			}()
		}))
		t.Cleanup(srv.Close)
		return srv
	}
	proxyA := startConnectProxy(&hitsA, releaseTLS.Listener.Addr().String())
	proxyB := startConnectProxy(&hitsB, releaseTLS.Listener.Addr().String())
	urlB, _ := url.Parse(proxyB.URL)
	portB, _ := strconv.Atoi(urlB.Port())

	t.Setenv("HTTP_PROXY", proxyA.URL)
	t.Setenv("HTTPS_PROXY", proxyA.URL)
	t.Setenv("NO_PROXY", "*.bypass.local")

	var w *workbench
	app := startWelcomeFixture(t, func(wb *workbench) { w = wb })

	certPool := x509.NewCertPool()
	certPool.AddCert(releaseTLS.Certificate())

	var mgr *toolchain.Manager
	var ready atomic.Bool
	app.Post(func() {
		w.extraAllowedDownloadHostsForTest = []string{"release.nativeidea.test"}
		mgr = w.toolchainManager()
		w.httpProxyRuntime.mu.Lock()
		for _, tr := range w.httpProxyRuntime.transports {
			tr.TLSClientConfig = &tls.Config{
				RootCAs:    certPool,
				ServerName: "127.0.0.1",
			}
		}
		w.httpProxyRuntime.mu.Unlock()
		ready.Store(true)
	})
	app.WaitUntil(uiWait, ready.Load)

	spec, ok := toolchain.LookupSpec("ruff")
	if !ok {
		t.Fatal("ruff spec missing")
	}

	// 1. Under Auto mode, toolchain.Manager downloads over HTTPS through auto-detected
	// Proxy A (CONNECT tunnel) and proxyProcessEnv injects Proxy A's URL.
	state, err := mgr.Install(context.Background(), spec, toolchain.ReleaseAsset{
		Version: "1.0.0",
		URL:     "https://release.nativeidea.test/ruff-1.0.0",
		Format:  toolchain.ArchiveRaw,
	}, nil)
	if err != nil {
		t.Fatalf("install via auto proxy A failed: %v", err)
	}
	if state.ActiveVersion != "1.0.0" || hitsA.Load() == 0 || hitsB.Load() != 0 {
		t.Fatalf("expected proxy A only: state=%+v hitsA=%d hitsB=%d", state, hitsA.Load(), hitsB.Load())
	}
	envMap := func(env []string) map[string]string {
		m := make(map[string]string, len(env))
		for _, kv := range env {
			if k, v, ok := strings.Cut(kv, "="); ok {
				m[k] = v
			}
		}
		return m
	}
	autoEnv := envMap(w.proxyProcessEnv(context.Background()))
	if autoEnv["HTTP_PROXY"] != proxyA.URL || autoEnv["HTTPS_PROXY"] != proxyA.URL {
		t.Fatalf("auto proxyProcessEnv = %q / %q, want %q", autoEnv["HTTP_PROXY"], autoEnv["HTTPS_PROXY"], proxyA.URL)
	}

	// 2. Switch live to Manual Proxy B without restarting NativeIDEA -> subsequent
	// HTTPS download immediately routes through Proxy B and subprocess env updates.
	var switched atomic.Bool
	app.Post(func() {
		_ = w.httpProxy.Set(workspace.HTTPProxySettings{
			Mode: workspace.HTTPProxyManual,
			Host: urlB.Hostname(),
			Port: portB,
		})
		switched.Store(true)
	})
	app.WaitUntil(uiWait, switched.Load)

	beforeA := hitsA.Load()
	state2, err := mgr.Install(context.Background(), spec, toolchain.ReleaseAsset{
		Version: "2.0.0",
		URL:     "https://release.nativeidea.test/ruff-2.0.0",
		Format:  toolchain.ArchiveRaw,
	}, nil)
	if err != nil {
		t.Fatalf("install after live switch to proxy B failed: %v", err)
	}
	if state2.ActiveVersion != "2.0.0" || hitsA.Load() != beforeA || hitsB.Load() == 0 {
		t.Fatalf("expected live switch to proxy B: state=%+v hitsA=%d->%d hitsB=%d", state2, beforeA, hitsA.Load(), hitsB.Load())
	}
	manualEnv := envMap(w.proxyProcessEnv(context.Background()))
	if manualEnv["HTTPS_PROXY"] != proxyB.URL || manualEnv["https_proxy"] != proxyB.URL {
		t.Fatalf("manual proxyProcessEnv = %q / %q, want %q", manualEnv["HTTPS_PROXY"], manualEnv["https_proxy"], proxyB.URL)
	}

	// 3. Switch live to No proxy -> proxyProcessEnv strips all proxy vars.
	var cleared atomic.Bool
	app.Post(func() {
		_ = w.httpProxy.Set(workspace.HTTPProxySettings{Mode: workspace.HTTPProxyNone})
		cleared.Store(true)
	})
	app.WaitUntil(uiWait, cleared.Load)

	noneEnv := envMap(w.proxyProcessEnv(context.Background()))
	for _, k := range []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy", "NO_PROXY", "no_proxy"} {
		if noneEnv[k] != "" {
			t.Fatalf("No proxy mode leaked %s=%q in proxyProcessEnv", k, noneEnv[k])
		}
	}
}
