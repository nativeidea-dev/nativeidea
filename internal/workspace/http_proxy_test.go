package workspace

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestHTTPProxySendsAuthenticationAndRespectsExceptions(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Proxy-Authorization") != "Basic Zml4dHVyZTpwdw==" {
			w.WriteHeader(http.StatusProxyAuthRequired)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(server.Close)
	address, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(address.Port())
	if err != nil {
		t.Fatal(err)
	}
	cfg := HTTPProxySettings{Mode: HTTPProxyManual, Host: address.Hostname(), Port: port,
		Authenticate: true, Login: "fixture", Password: "pw", Exceptions: "*.example.test;192.168.*"}
	ctx := context.Background()
	status, err := cfg.CheckConnection(ctx, "nativeidea-fixture.test/health")
	if err != nil || status != "202 Accepted" {
		t.Fatalf("check status = %q, %v", status, err)
	}
	saved, err := json.Marshal(cfg)
	if err != nil || strings.Contains(string(saved), "pw") || strings.Contains(string(saved), "Password") {
		t.Fatalf("settings serialization did not omit the proxy password")
	}
	route, err := cfg.route(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"http://local.example.test", "http://192.168.1.1", "http://localhost", "http://[::1]"} {
		request, _ := http.NewRequest(http.MethodGet, target, nil)
		if via, err := route(request); via != nil || err != nil {
			t.Errorf("%s did not bypass the proxy", target)
		}
	}
	cfg.Password = "different"
	if _, err := cfg.CheckConnection(ctx, "nativeidea-fixture.test"); err == nil || !strings.Contains(err.Error(), "407") {
		t.Fatalf("authentication failure = %v", err)
	}
}

func TestAutoProxyMacScutilParsingAndBypass(t *testing.T) {
	scutilOut := `<dictionary> {
  ExceptionsList : <array> {
    0 : 127.0.0.1
    1 : 192.168.0.0/16
    2 : 10.0.0.0/8
    3 : 169.254/16
    4 : localhost
    5 : *.local
    6 : *.crashlytics.com
    7 : <local>
  }
  HTTPEnable : 1
  HTTPPort : 7897
  HTTPProxy : 127.0.0.1
  HTTPSEnable : 1
  HTTPSPort : 7897
  HTTPSProxy : 127.0.0.1
  ProxyAutoConfigEnable : 0
  SOCKSEnable : 1
  SOCKSPort : 7898
  SOCKSProxy : 127.0.0.1
}`
	cfg := parseMacProxySettings(scutilOut)
	if cfg.HTTPProxy != "http://127.0.0.1:7897" || cfg.HTTPSProxy != "http://127.0.0.1:7897" || cfg.SOCKSProxy != "socks5h://127.0.0.1:7898" {
		t.Fatalf("unexpected mac proxy config: %+v", cfg)
	}
	if cfg.Source != "system" {
		t.Fatalf("source = %q, want system", cfg.Source)
	}
	if got := cfg.Summary(); !strings.Contains(got, "127.0.0.1:7897") || !strings.Contains(got, "SOCKS5 127.0.0.1:7898") {
		t.Fatalf("unexpected summary: %q", got)
	}

	ctx := context.Background()
	for _, bypassed := range []string{
		"http://localhost:8080/a",
		"http://127.0.0.1:8080/a",
		"http://192.168.1.50/a",
		"http://10.1.2.3/a",
		"http://169.254.10.20/a",
		"http://printer.local/a",
		"https://api.crashlytics.com/v1",
		"http://intranet/status",
	} {
		u, _ := url.Parse(bypassed)
		got, err := ResolveAutoProxyURL(ctx, cfg, u, false)
		if err != nil || got != nil {
			t.Errorf("expected %s to bypass proxy, got %v, %v", bypassed, got, err)
		}
	}
	u, _ := url.Parse("https://api.github.com/repos")
	got, err := ResolveAutoProxyURL(ctx, cfg, u, false)
	if err != nil || got == nil || got.String() != "http://127.0.0.1:7897" {
		t.Fatalf("resolved proxy for github = %v, %v; want http://127.0.0.1:7897", got, err)
	}

	// SOCKS-only macOS config
	socksOnly := parseMacProxySettings(`<dictionary> {
  HTTPEnable : 0
  HTTPSEnable : 0
  SOCKSEnable : 1
  SOCKSProxy : 127.0.0.1
  SOCKSPort : 1086
}`)
	if socksOnly.HTTPProxy != "socks5h://127.0.0.1:1086" || socksOnly.HTTPSProxy != "socks5h://127.0.0.1:1086" {
		t.Fatalf("socks-only config = %+v", socksOnly)
	}

	// PAC-only macOS config
	pacOnly := parseMacProxySettings(`<dictionary> {
  HTTPEnable : 0
  HTTPSEnable : 0
  SOCKSEnable : 0
  ProxyAutoConfigEnable : 1
  ProxyAutoConfigURLString : http://127.0.0.1:7890/proxy.pac
}`)
	if pacOnly.PACURL != "http://127.0.0.1:7890/proxy.pac" || pacOnly.Source != "pac" {
		t.Fatalf("pac-only config = %+v", pacOnly)
	}
}

func TestAutoProxyWindowsAndLinuxParsers(t *testing.T) {
	// Windows PAC when ProxyEnable=0
	winPAC := parseWindowsAutoProxySettings(false, "", "", "http://corp.local/proxy.pac")
	if winPAC.PACURL != "http://corp.local/proxy.pac" || winPAC.Source != "pac" || winPAC.HTTPProxy != "" {
		t.Fatalf("win PAC config = %+v", winPAC)
	}

	// Windows per-scheme + <local>
	winScheme := parseWindowsAutoProxySettings(true, "http=127.0.0.1:8080;https=127.0.0.1:8443;socks=127.0.0.1:1080", "*.corp.test;<local>", "")
	if winScheme.HTTPProxy != "http://127.0.0.1:8080" || winScheme.HTTPSProxy != "http://127.0.0.1:8443" || winScheme.SOCKSProxy != "socks5h://127.0.0.1:1080" {
		t.Fatalf("win scheme config = %+v", winScheme)
	}
	uIntranet, _ := url.Parse("http://intranet/path")
	if !shouldBypassProxy(winScheme.NoProxy, uIntranet) {
		t.Fatal("expected <local> to bypass plain host")
	}

	// KDE manual & PAC
	kdeManual := parseKDEProxySettings("[Proxy Settings]\nProxyType=1\nhttpProxy=http://127.0.0.1 7890\nhttpsProxy=http://127.0.0.1 7890\nNoProxyFor=localhost,*.local\n")
	if kdeManual.HTTPProxy != "http://127.0.0.1:7890" || kdeManual.HTTPSProxy != "http://127.0.0.1:7890" {
		t.Fatalf("kde manual = %+v", kdeManual)
	}
	kdePAC := parseKDEProxySettings("[Proxy Settings]\nProxyType=2\nProxy Config Script=http://127.0.0.1:9000/auto.pac\n")
	if kdePAC.PACURL != "http://127.0.0.1:9000/auto.pac" || kdePAC.Source != "pac" {
		t.Fatalf("kde PAC = %+v", kdePAC)
	}
	ignore := parseGNOMEIgnoreHosts("@as ['localhost', '127.0.0.0/8', '*.local']")
	if len(ignore) != 3 || ignore[2] != "*.local" {
		t.Fatalf("gnome ignore hosts = %v", ignore)
	}
}

func TestAutoProxyPACEvaluationAndRealLoopbackRouting(t *testing.T) {
	var hits int
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("routed-via-auto-proxy"))
	}))
	t.Cleanup(proxySrv.Close)
	proxyURL, err := url.Parse(proxySrv.URL)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Live PAC server serving a Clash/corporate-style PAC script
	pacSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`
function FindProxyForURL(url, host) {
  if (isPlainHostName(host) || dnsDomainIs(host, ".local") || shExpMatch(host, "*.direct.test")) return "DIRECT";
  return "PROXY ` + proxyURL.Host + `; DIRECT";
}
`))
	}))
	t.Cleanup(pacSrv.Close)

	pacCfg := AutoProxyConfig{PACURL: pacSrv.URL, Source: "pac"}
	ctx := context.Background()
	directTarget, _ := url.Parse("http://app.direct.test/ping")
	if got, err := ResolveAutoProxyURL(ctx, pacCfg, directTarget, true); err != nil || got != nil {
		t.Fatalf("PAC bypass target resolved to %v, %v; want nil", got, err)
	}
	proxiedTarget, _ := url.Parse("http://nativeidea-pac-fixture.test/ping")
	gotProxy, err := ResolveAutoProxyURL(ctx, pacCfg, proxiedTarget, true)
	if err != nil || gotProxy == nil || gotProxy.Host != proxyURL.Host {
		t.Fatalf("PAC proxied target = %v, %v; want host %s", gotProxy, err, proxyURL.Host)
	}

	// 2. End-to-end auto-detect HTTP request through real loopback proxy via env var + NewProxyTransport
	t.Setenv("HTTP_PROXY", proxySrv.URL)
	t.Setenv("HTTPS_PROXY", proxySrv.URL)
	t.Setenv("NO_PROXY", "*.bypass.test")
	settings := HTTPProxySettings{Mode: HTTPProxyAuto}
	status, via, err := settings.CheckConnectionDetail(ctx, "http://nativeidea-auto-fixture.test/check")
	if err != nil {
		t.Fatalf("CheckConnectionDetail failed: %v", err)
	}
	if status != "200 OK" {
		t.Fatalf("status = %q, want 200 OK", status)
	}
	if via != proxySrv.URL {
		t.Fatalf("via = %q, want %q", via, proxySrv.URL)
	}
	if hits == 0 {
		t.Fatal("expected auto-detected loopback proxy to receive the request")
	}

	// 3. Dynamic NewProxyTransport respects switching from Auto -> None -> Manual
	active := HTTPProxySettings{Mode: HTTPProxyAuto}
	tr := NewProxyTransport(func() HTTPProxySettings { return active })
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://nativeidea-dynamic.test/a", nil)
	if u, err := tr.Proxy(req); err != nil || u == nil || u.Host != proxyURL.Host {
		t.Fatalf("dynamic auto transport proxy = %v, %v", u, err)
	}
	active = HTTPProxySettings{Mode: HTTPProxyNone}
	if u, err := tr.Proxy(req); err != nil || u != nil {
		t.Fatalf("dynamic none transport proxy = %v, %v; want nil", u, err)
	}
}

// startTestConnectProxy starts a local HTTP proxy supporting both plain HTTP
// forwarding and HTTPS CONNECT tunneling, routing every virtual host in
// hostTargets to its corresponding local backend address.
func startTestConnectProxy(t *testing.T, hostTargets map[string]string) (*httptest.Server, *atomic.Int32, *[]string, *sync.Mutex) {
	t.Helper()
	var hits atomic.Int32
	var mu sync.Mutex
	var connectHosts []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Method == http.MethodConnect {
			mu.Lock()
			connectHosts = append(connectHosts, r.Host)
			mu.Unlock()
			hostOnly, _, err := net.SplitHostPort(r.Host)
			if err != nil {
				hostOnly = r.Host
			}
			backendAddr, ok := hostTargets[strings.ToLower(hostOnly)]
			if !ok {
				http.Error(w, "unknown connect host: "+r.Host, http.StatusBadGateway)
				return
			}
			backendConn, err := net.Dial("tcp", backendAddr)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			hj, ok := w.(http.Hijacker)
			if !ok {
				backendConn.Close()
				http.Error(w, "hijack unsupported", http.StatusInternalServerError)
				return
			}
			clientConn, _, err := hj.Hijack()
			if err != nil {
				backendConn.Close()
				return
			}
			_, _ = io.WriteString(clientConn, "HTTP/1.1 200 Connection Established\r\n\r\n")
			go func() {
				defer backendConn.Close()
				defer clientConn.Close()
				_, _ = io.Copy(backendConn, clientConn)
			}()
			go func() {
				defer backendConn.Close()
				defer clientConn.Close()
				_, _ = io.Copy(clientConn, backendConn)
			}()
			return
		}

		backendAddr, ok := hostTargets[strings.ToLower(r.URL.Hostname())]
		if !ok {
			http.Error(w, "unknown http host: "+r.URL.Host, http.StatusBadGateway)
			return
		}
		fwdURL := "http://" + backendAddr + r.URL.RequestURI()
		fwdReq, err := http.NewRequestWithContext(r.Context(), r.Method, fwdURL, r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		fwdReq.Header = r.Header.Clone()
		fwdReq.Host = r.Host
		resp, err := (&http.Client{
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}).Do(fwdReq)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		for k, vals := range resp.Header {
			for _, v := range vals {
				w.Header().Add(k, v)
			}
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}))
	t.Cleanup(srv.Close)
	return srv, &hits, &connectHosts, &mu
}

// startTestSOCKS5Proxy starts a minimal RFC 1928 SOCKS5 server (no-auth,
// CONNECT with domain/IPv4) routing virtual hosts to local test backends.
func startTestSOCKS5Proxy(t *testing.T, hostTargets map[string]string) (string, *atomic.Int32) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	var hits atomic.Int32

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				// Greeting: VER, NMETHODS, METHODS...
				hdr := make([]byte, 2)
				if _, err := io.ReadFull(c, hdr); err != nil || hdr[0] != 0x05 {
					return
				}
				methods := make([]byte, int(hdr[1]))
				if _, err := io.ReadFull(c, methods); err != nil {
					return
				}
				_, _ = c.Write([]byte{0x05, 0x00})

				// Request: VER, CMD, RSV, ATYP
				reqHdr := make([]byte, 4)
				if _, err := io.ReadFull(c, reqHdr); err != nil || reqHdr[0] != 0x05 || reqHdr[1] != 0x01 {
					return
				}
				var host string
				switch reqHdr[3] {
				case 0x01:
					ip := make([]byte, 4)
					if _, err := io.ReadFull(c, ip); err != nil {
						return
					}
					host = net.IP(ip).String()
				case 0x03:
					lenBuf := make([]byte, 1)
					if _, err := io.ReadFull(c, lenBuf); err != nil {
						return
					}
					domain := make([]byte, int(lenBuf[0]))
					if _, err := io.ReadFull(c, domain); err != nil {
						return
					}
					host = string(domain)
				default:
					return
				}
				portBuf := make([]byte, 2)
				if _, err := io.ReadFull(c, portBuf); err != nil {
					return
				}
				_ = binary.BigEndian.Uint16(portBuf)

				backendAddr, ok := hostTargets[strings.ToLower(host)]
				if !ok {
					_, _ = c.Write([]byte{0x05, 0x04, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
					return
				}
				backend, err := net.Dial("tcp", backendAddr)
				if err != nil {
					_, _ = c.Write([]byte{0x05, 0x05, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
					return
				}
				defer backend.Close()
				hits.Add(1)
				_, _ = c.Write([]byte{0x05, 0x00, 0x00, 0x01, 127, 0, 0, 1, 0, 0})
				done := make(chan struct{}, 2)
				go func() {
					_, _ = io.Copy(backend, c)
					done <- struct{}{}
				}()
				go func() {
					_, _ = io.Copy(c, backend)
					done <- struct{}{}
				}()
				<-done
			}(conn)
		}
	}()
	return ln.Addr().String(), &hits
}

func TestAutoProxyHTTPConnectHTTPS302RedirectAndSOCKS5(t *testing.T) {
	// Local HTTPS mock release server + object storage server (302 redirect across hosts).
	objectsTLS := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/blobs/ls-v1.tar.gz" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, "language-server-artifact-bytes")
	}))
	t.Cleanup(objectsTLS.Close)

	githubTLS := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/org/ls/releases/download/v1.0.0/ls-v1.tar.gz" {
			http.Redirect(w, r, "https://objects.nativeidea.test/blobs/ls-v1.tar.gz", http.StatusFound)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(githubTLS.Close)

	plainHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "plain-http-via-proxy")
	}))
	t.Cleanup(plainHTTP.Close)

	hostTargets := map[string]string{
		"github.nativeidea.test":  githubTLS.Listener.Addr().String(),
		"objects.nativeidea.test": objectsTLS.Listener.Addr().String(),
		"plain.nativeidea.test":   plainHTTP.Listener.Addr().String(),
	}

	proxySrv, hits, connectHosts, connectMu := startTestConnectProxy(t, hostTargets)
	proxyURL, _ := url.Parse(proxySrv.URL)

	// 1. Parse owner-matching macOS scutil output where HTTP, HTTPS, and SOCKS5 share the same port.
	scutilOut := fmt.Sprintf(`<dictionary> {
  ExceptionsList : <array> {
    0 : 127.0.0.1
    1 : 192.168.0.0/16
    2 : localhost
    3 : *.local
    4 : <local>
  }
  HTTPEnable : 1
  HTTPPort : %s
  HTTPProxy : 127.0.0.1
  HTTPSEnable : 1
  HTTPSPort : %s
  HTTPSProxy : 127.0.0.1
  SOCKSEnable : 1
  SOCKSPort : %s
  SOCKSProxy : 127.0.0.1
}`, proxyURL.Port(), proxyURL.Port(), proxyURL.Port())

	cfg := parseMacProxySettings(scutilOut)
	if cfg.HTTPProxy != "http://127.0.0.1:"+proxyURL.Port() || cfg.HTTPSProxy != "http://127.0.0.1:"+proxyURL.Port() {
		t.Fatalf("HTTPSProxy must use http:// CONNECT scheme, got %+v", cfg)
	}
	if cfg.SOCKSProxy != "socks5h://127.0.0.1:"+proxyURL.Port() {
		t.Fatalf("SOCKSProxy = %q", cfg.SOCKSProxy)
	}
	if got := cfg.Summary(); !strings.Contains(got, "HTTP/HTTPS 127.0.0.1:"+proxyURL.Port()) || !strings.Contains(got, "SOCKS5 127.0.0.1:"+proxyURL.Port()) {
		t.Fatalf("unexpected summary = %q", got)
	}

	// Route HTTPS with 302 redirect across origins + plain HTTP through NewProxyTransport.
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	tr.Proxy = func(req *http.Request) (*url.URL, error) {
		return ResolveAutoProxyURL(req.Context(), cfg, req.URL, false)
	}
	client := &http.Client{Transport: tr}

	resp, err := client.Get("https://github.nativeidea.test/org/ls/releases/download/v1.0.0/ls-v1.tar.gz")
	if err != nil {
		t.Fatalf("HTTPS 302 download via HTTP CONNECT proxy failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "language-server-artifact-bytes" {
		t.Fatalf("HTTPS download body = %q", string(body))
	}

	plainResp, err := client.Get("http://plain.nativeidea.test/ping")
	if err != nil {
		t.Fatalf("plain HTTP via proxy failed: %v", err)
	}
	plainBody, _ := io.ReadAll(plainResp.Body)
	plainResp.Body.Close()
	if string(plainBody) != "plain-http-via-proxy" {
		t.Fatalf("plain HTTP body = %q", string(plainBody))
	}

	connectMu.Lock()
	gotConnects := append([]string(nil), (*connectHosts)...)
	connectMu.Unlock()
	if hits.Load() < 3 || len(gotConnects) < 2 {
		t.Fatalf("expected HTTP + 2 CONNECT tunnels (github + objects), hits=%d connects=%v", hits.Load(), gotConnects)
	}

	// 2. SOCKS5-only proxy configuration also succeeds for HTTPS + 302 redirect.
	socksAddr, socksHits := startTestSOCKS5Proxy(t, hostTargets)
	_, socksPort, _ := net.SplitHostPort(socksAddr)
	socksCfg := parseMacProxySettings(fmt.Sprintf(`<dictionary> {
  HTTPEnable : 0
  HTTPSEnable : 0
  SOCKSEnable : 1
  SOCKSProxy : 127.0.0.1
  SOCKSPort : %s
}`, socksPort))
	if socksCfg.HTTPSProxy != "socks5h://127.0.0.1:"+socksPort {
		t.Fatalf("socks-only HTTPSProxy = %q", socksCfg.HTTPSProxy)
	}

	socksTr := http.DefaultTransport.(*http.Transport).Clone()
	socksTr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	socksTr.Proxy = func(req *http.Request) (*url.URL, error) {
		return ResolveAutoProxyURL(req.Context(), socksCfg, req.URL, false)
	}
	socksClient := &http.Client{Transport: socksTr}
	sResp, err := socksClient.Get("https://github.nativeidea.test/org/ls/releases/download/v1.0.0/ls-v1.tar.gz")
	if err != nil {
		t.Fatalf("HTTPS 302 download via SOCKS5-only proxy failed: %v", err)
	}
	sBody, _ := io.ReadAll(sResp.Body)
	sResp.Body.Close()
	if string(sBody) != "language-server-artifact-bytes" || socksHits.Load() < 2 {
		t.Fatalf("SOCKS5 body=%q hits=%d", string(sBody), socksHits.Load())
	}
}

func TestApplyProxyEnvAndNoProxyClearing(t *testing.T) {
	ctx := context.Background()

	// 1. Auto proxy env generation from AutoProxyConfig (matching macOS Clash/Mihomo).
	cfg := AutoProxyConfig{
		HTTPProxy:  "http://127.0.0.1:7897",
		HTTPSProxy: "http://127.0.0.1:7897",
		SOCKSProxy: "socks5h://127.0.0.1:7897",
		NoProxy:    []string{"127.0.0.1", "localhost", "*.local", "<local>", "192.168.0.0/16"},
		Source:     "system",
	}
	autoVars := autoProxyEnvVars(ctx, cfg)
	for _, k := range []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy"} {
		if autoVars[k] != "http://127.0.0.1:7897" {
			t.Fatalf("%s = %q, want http://127.0.0.1:7897", k, autoVars[k])
		}
	}
	if autoVars["ALL_PROXY"] != "socks5h://127.0.0.1:7897" || autoVars["all_proxy"] != "socks5h://127.0.0.1:7897" {
		t.Fatalf("ALL_PROXY = %q / %q", autoVars["ALL_PROXY"], autoVars["all_proxy"])
	}
	if strings.Contains(autoVars["NO_PROXY"], "<local>") {
		t.Fatalf("NO_PROXY should omit <local> pseudo-pattern: %q", autoVars["NO_PROXY"])
	}
	if !strings.Contains(autoVars["NO_PROXY"], "localhost") || !strings.Contains(autoVars["NO_PROXY"], "*.local") {
		t.Fatalf("NO_PROXY missing expected entries: %q", autoVars["NO_PROXY"])
	}

	// 2. Manual HTTP + Manual SOCKS5 env injection replaces stale env vars.
	staleBase := []string{
		"PATH=/usr/bin:/bin",
		"HTTP_PROXY=http://stale:1111",
		"http_proxy=http://stale:1111",
		"HTTPS_PROXY=http://stale:1111",
		"https_proxy=http://stale:1111",
		"ALL_PROXY=socks5://stale:1111",
		"NO_PROXY=stale.internal",
		"npm_config_proxy=http://stale:1111",
		"npm_config_https_proxy=http://stale:1111",
	}
	manualEnv := ApplyProxyEnv(staleBase, HTTPProxySettings{
		Mode:       HTTPProxyManual,
		Host:       "127.0.0.1",
		Port:       7897,
		Exceptions: "*.corp.local;10.0.0.0/8",
	}, ctx)
	envMap := make(map[string]string, len(manualEnv))
	for _, kv := range manualEnv {
		if k, v, ok := strings.Cut(kv, "="); ok {
			envMap[k] = v
		}
	}
	if envMap["PATH"] != "/usr/bin:/bin" {
		t.Fatalf("PATH lost: %v", envMap)
	}
	if envMap["HTTPS_PROXY"] != "http://127.0.0.1:7897" || envMap["https_proxy"] != "http://127.0.0.1:7897" {
		t.Fatalf("manual HTTPS_PROXY = %q / %q", envMap["HTTPS_PROXY"], envMap["https_proxy"])
	}
	if _, hasStaleNPM := envMap["npm_config_proxy"]; hasStaleNPM {
		t.Fatalf("stale npm_config_proxy was not cleared")
	}

	// 3. HTTPProxyNone strips ALL conflicting proxy env vars cleanly.
	noneEnv := ApplyProxyEnv(staleBase, HTTPProxySettings{Mode: HTTPProxyNone}, ctx)
	for _, kv := range noneEnv {
		k, _, _ := strings.Cut(kv, "=")
		if isManagedProxyEnvKey(k) {
			t.Fatalf("HTTPProxyNone leaked proxy env var %q", kv)
		}
	}
}
