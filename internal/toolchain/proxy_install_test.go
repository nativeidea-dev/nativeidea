package toolchain

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/tls"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func startToolchainConnectProxy(t *testing.T, hostTargets map[string]string) (*httptest.Server, *atomic.Int32, *[]string, *sync.Mutex) {
	t.Helper()
	var hits atomic.Int32
	var mu sync.Mutex
	var connects []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Method == http.MethodConnect {
			mu.Lock()
			connects = append(connects, r.Host)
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
			backend, err := net.Dial("tcp", backendAddr)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			hj, ok := w.(http.Hijacker)
			if !ok {
				backend.Close()
				http.Error(w, "hijack unsupported", http.StatusInternalServerError)
				return
			}
			clientConn, _, err := hj.Hijack()
			if err != nil {
				backend.Close()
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
			return
		}
		backendAddr, ok := hostTargets[strings.ToLower(r.URL.Hostname())]
		if !ok {
			http.Error(w, "unknown http host: "+r.URL.Host, http.StatusBadGateway)
			return
		}
		fwdReq, err := http.NewRequestWithContext(r.Context(), r.Method, "http://"+backendAddr+r.URL.RequestURI(), r.Body)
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
	return srv, &hits, &connects, &mu
}

func startToolchainSOCKS5Proxy(t *testing.T, hostTargets map[string]string) (string, *atomic.Int32) {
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
				hdr := make([]byte, 2)
				if _, err := io.ReadFull(c, hdr); err != nil || hdr[0] != 0x05 {
					return
				}
				methods := make([]byte, int(hdr[1]))
				if _, err := io.ReadFull(c, methods); err != nil {
					return
				}
				_, _ = c.Write([]byte{0x05, 0x00})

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
					lb := make([]byte, 1)
					if _, err := io.ReadFull(c, lb); err != nil {
						return
					}
					dom := make([]byte, int(lb[0]))
					if _, err := io.ReadFull(c, dom); err != nil {
						return
					}
					host = string(dom)
				default:
					return
				}
				pb := make([]byte, 2)
				if _, err := io.ReadFull(c, pb); err != nil {
					return
				}
				_ = binary.BigEndian.Uint16(pb)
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
				go func() { _, _ = io.Copy(backend, c); done <- struct{}{} }()
				go func() { _, _ = io.Copy(c, backend); done <- struct{}{} }()
				<-done
			}(conn)
		}
	}()
	return ln.Addr().String(), &hits
}

func platformArchiveAssetName(tool string) string {
	osPart := runtime.GOOS
	if osPart == "darwin" {
		osPart = "apple-darwin"
	}
	archPart := runtime.GOARCH
	if archPart == "arm64" {
		archPart = "aarch64"
	}
	return fmt.Sprintf("%s-%s-%s.tar.gz", tool, archPart, osPart)
}

func TestInstallLatestViaHTTPConnectAndSOCKS5WithAPIRateLimitFallback(t *testing.T) {
	binName := platformBinaryName("ruff")
	archiveBytes := makeTarGz(t, map[string][]byte{
		"ruff-0.17.7/" + binName: []byte("#!/bin/sh\necho ruff 0.17.7\n"),
	})
	assetName := platformArchiveAssetName("ruff")

	// Mock objects.githubusercontent.com serving the actual archive after 302 redirect.
	objectsTLS := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/blobs/"+assetName {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(archiveBytes)
	}))
	t.Cleanup(objectsTLS.Close)

	// Mock api.github.com returning HTTP 403 rate limit exceeded (exact shared proxy IP failure!).
	var apiHits atomic.Int32
	apiTLS := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiHits.Add(1)
		w.Header().Set("X-RateLimit-Remaining", "0")
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"message":"API rate limit exceeded for shared proxy exit IP"}`)
	}))
	t.Cleanup(apiTLS.Close)

	// Mock github.com web releases + expanded_assets + 302 download redirect.
	webTLS := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/astral-sh/ruff/releases/latest":
			http.Redirect(w, r, "/astral-sh/ruff/releases/tag/v0.17.7", http.StatusFound)
		case "/astral-sh/ruff/releases/tag/v0.17.7":
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "<html><title>Release v0.17.7</title></html>")
		case "/astral-sh/ruff/releases/expanded_assets/v0.17.7":
			w.Header().Set("Content-Type", "text/html")
			_, _ = fmt.Fprintf(w, `<ul>
  <li><a href="/astral-sh/ruff/releases/download/v0.17.7/%s.sha256">checksum</a></li>
  <li><a href="/astral-sh/ruff/releases/download/v0.17.7/ruff-freebsd-s390x.tar.gz">other</a></li>
  <li><a href="/astral-sh/ruff/releases/download/v0.17.7/%s">target</a></li>
</ul>`, assetName, assetName)
		case "/astral-sh/ruff/releases/download/v0.17.7/" + assetName:
			http.Redirect(w, r, "https://objects.nativeidea.test/blobs/"+assetName, http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(webTLS.Close)

	hostTargets := map[string]string{
		"api.nativeidea.test":     apiTLS.Listener.Addr().String(),
		"github.nativeidea.test":  webTLS.Listener.Addr().String(),
		"objects.nativeidea.test": objectsTLS.Listener.Addr().String(),
	}

	// 1. Test through HTTP CONNECT proxy (matching macOS auto-detect HTTP/HTTPS proxy).
	proxySrv, proxyHits, connects, connectMu := startToolchainConnectProxy(t, hostTargets)
	proxyURL, _ := url.Parse(proxySrv.URL)
	proxyPort, _ := strconv.Atoi(proxyURL.Port())

	activeProxy := workspace.HTTPProxySettings{
		Mode: workspace.HTTPProxyManual,
		Host: proxyURL.Hostname(),
		Port: proxyPort,
	}
	tr := workspace.NewProxyTransport(func() workspace.HTTPProxySettings { return activeProxy })
	tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	client := &http.Client{Transport: tr}

	provider := &GitHubReleaseProvider{
		Client:     client,
		APIBaseURL: "https://api.nativeidea.test",
		WebBaseURL: "https://github.nativeidea.test",
		ProxyRoute: func(ctx context.Context, rawURL string) string {
			return activeProxy.ProxyRouteLabel(ctx, rawURL)
		},
	}

	spec, ok := LookupSpec("ruff")
	if !ok {
		t.Fatal("ruff spec missing")
	}

	mgr := NewManager(t.TempDir(),
		WithHTTPClient(client),
		WithReleaseProvider(provider),
		WithProxyRoute(func(ctx context.Context, rawURL string) string {
			return activeProxy.ProxyRouteLabel(ctx, rawURL)
		}),
	)

	state, err := mgr.InstallLatest(context.Background(), spec, nil)
	if err != nil {
		t.Fatalf("InstallLatest via HTTP CONNECT proxy (with API 403 fallback) failed: %v", err)
	}
	if state.ActiveVersion != "0.17.7" {
		t.Fatalf("ActiveVersion = %q, want 0.17.7", state.ActiveVersion)
	}
	if apiHits.Load() == 0 {
		t.Fatal("expected API endpoint to be attempted before web fallback")
	}
	if proxyHits.Load() < 3 {
		t.Fatalf("expected all requests to traverse HTTP CONNECT proxy, hits=%d", proxyHits.Load())
	}
	connectMu.Lock()
	gotConnects := strings.Join(*connects, ",")
	connectMu.Unlock()
	for _, host := range []string{"api.nativeidea.test", "github.nativeidea.test", "objects.nativeidea.test"} {
		if !strings.Contains(gotConnects, host) {
			t.Fatalf("expected CONNECT tunnel for %s, got %q", host, gotConnects)
		}
	}

	res := mgr.Resolve(spec, ResolveOptions{Mode: ModeManagedOnly})
	if !res.Found || res.Source != SourceIDEManaged || res.Version != "0.17.7" {
		t.Fatalf("resolved managed ruff = %+v", res)
	}

	// 2. Switch LIVE to a SOCKS5-only proxy on the SAME transport/manager without restarting!
	socksAddr, socksHits := startToolchainSOCKS5Proxy(t, hostTargets)
	socksHost, socksPortStr, _ := net.SplitHostPort(socksAddr)
	socksPort, _ := strconv.Atoi(socksPortStr)
	activeProxy = workspace.HTTPProxySettings{
		Mode:  workspace.HTTPProxyManual,
		SOCKS: true,
		Host:  socksHost,
		Port:  socksPort,
	}
	tr.CloseIdleConnections()

	beforeHTTPProxyHits := proxyHits.Load()
	state2, err := mgr.InstallLatest(context.Background(), spec, nil)
	if err != nil {
		t.Fatalf("InstallLatest after live switch to SOCKS5-only proxy failed: %v", err)
	}
	if state2.ActiveVersion != "0.17.7" {
		t.Fatalf("SOCKS5 ActiveVersion = %q, want 0.17.7", state2.ActiveVersion)
	}
	if proxyHits.Load() != beforeHTTPProxyHits {
		t.Fatalf("old HTTP proxy was still hit after live switch to SOCKS5")
	}
	if socksHits.Load() < 3 {
		t.Fatalf("expected SOCKS5 proxy to serve API + web + redirect blob, hits=%d", socksHits.Load())
	}
}

func TestInstallGzipSingleBinaryAndAssetScoring(t *testing.T) {
	// 1. Verify .gz single-binary decompression (rust-analyzer, taplo).
	var gzBuf bytes.Buffer
	gw := gzip.NewWriter(&gzBuf)
	_, _ = gw.Write([]byte("#!/bin/sh\necho rust-analyzer 2026-12-01\n"))
	_ = gw.Close()
	gzBytes := gzBuf.Bytes()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(gzBytes)
	}))
	t.Cleanup(srv.Close)

	spec, _ := LookupSpec("rust-analyzer")
	mgr := NewManager(t.TempDir(), WithHTTPClient(srv.Client()))
	state, err := mgr.Install(context.Background(), spec, ReleaseAsset{
		Version: "2026-12-01",
		URL:     srv.URL + "/rust-analyzer-aarch64-apple-darwin.gz",
		SHA256:  sha256Hex(gzBytes),
	}, nil)
	if err != nil {
		t.Fatalf("Install .gz binary failed: %v", err)
	}
	res := mgr.Resolve(spec, ResolveOptions{Mode: ModeManagedOnly})
	if !res.Found || state.ActiveVersion != "2026-12-01" {
		t.Fatalf("resolved .gz binary = %+v", res)
	}
	content, err := os.ReadFile(res.Path)
	if err != nil || !strings.Contains(string(content), "rust-analyzer 2026-12-01") {
		t.Fatalf("decompressed .gz binary content = %q, err=%v", string(content), err)
	}

	// 2. Verify universal macOS, JVM archive, and rejection of checksums/vsix/opposite arch.
	if s := scorePlatformAsset("marksman-macos", "darwin", "arm64"); s < 60 {
		t.Fatalf("marksman-macos should match darwin/arm64, score=%d", s)
	}
	if s := scorePlatformAsset("clangd-mac-19.1.2.zip", "darwin", "arm64"); s < 60 {
		t.Fatalf("clangd-mac-19.1.2.zip should match darwin/arm64, score=%d", s)
	}
	if s := scorePlatformAsset("server.zip", "darwin", "arm64"); s < 20 {
		t.Fatalf("JVM server.zip should match as platform-independent archive, score=%d", s)
	}
	for _, rejected := range []string{
		"ruff-aarch64-apple-darwin.tar.gz.sha256",
		"vscode-pyright.vsix",
		"basedpyright-1.40.2-py3-none-any.whl",
		"ruff-x86_64-apple-darwin.tar.gz",
		"ruff-aarch64-unknown-linux-gnu.tar.gz",
	} {
		if s := scorePlatformAsset(rejected, "darwin", "arm64"); s >= 0 {
			t.Errorf("asset %q should be rejected on darwin/arm64, got score=%d", rejected, s)
		}
	}
}

func TestPackageInstallersReceiveProxyEnvAndClearUnderNoProxy(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stub scripts require POSIX sh")
	}

	fakeBinDir := t.TempDir()
	envLogPath := filepath.Join(t.TempDir(), "captured-env.txt")

	writeStub := func(name, body string) string {
		p := filepath.Join(fakeBinDir, name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\nset -e\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}

	// Fake `go` stub recording proxy env vars and emitting $GOBIN/gopls.
	fakeGo := writeStub("go", fmt.Sprintf(`
cat <<EOF > %q
TOOL=go
HTTP_PROXY=${HTTP_PROXY:-}
http_proxy=${http_proxy:-}
HTTPS_PROXY=${HTTPS_PROXY:-}
https_proxy=${https_proxy:-}
ALL_PROXY=${ALL_PROXY:-}
all_proxy=${all_proxy:-}
NO_PROXY=${NO_PROXY:-}
no_proxy=${no_proxy:-}
EOF
mkdir -p "$GOBIN"
cat <<'BIN' > "$GOBIN/gopls"
#!/bin/sh
if [ "$1" = "version" ]; then
  echo "golang.org/x/tools/gopls v0.18.1"
  exit 0
fi
BODY='{"jsonrpc":"2.0","id":1,"result":{"capabilities":{}}}'
printf "Content-Length: %%d\r\n\r\n%%s" "${#BODY}" "$BODY"
exit 0
BIN
chmod +x "$GOBIN/gopls"
`, envLogPath))

	// Fake `npm` stub recording proxy env vars and emitting node_modules/.bin/vtsls.
	fakeNPM := writeStub("npm", fmt.Sprintf(`
cat <<EOF > %q
TOOL=npm
HTTP_PROXY=${HTTP_PROXY:-}
http_proxy=${http_proxy:-}
HTTPS_PROXY=${HTTPS_PROXY:-}
https_proxy=${https_proxy:-}
ALL_PROXY=${ALL_PROXY:-}
NO_PROXY=${NO_PROXY:-}
EOF
PREFIX=""
while [ $# -gt 0 ]; do
  if [ "$1" = "--prefix" ]; then
    PREFIX="$2"
    shift 2
    continue
  fi
  shift
done
mkdir -p "$PREFIX/node_modules/.bin" "$PREFIX/node_modules/@vtsls/language-server"
echo '{"version":"0.2.9"}' > "$PREFIX/node_modules/@vtsls/language-server/package.json"
cat <<'BIN' > "$PREFIX/node_modules/.bin/vtsls"
#!/bin/sh
if [ "$1" = "--version" ]; then
  echo "0.2.9"
  exit 0
fi
BODY='{"jsonrpc":"2.0","id":1,"result":{"capabilities":{}}}'
printf "Content-Length: %%d\r\n\r\n%%s" "${#BODY}" "$BODY"
exit 0
BIN
chmod +x "$PREFIX/node_modules/.bin/vtsls"
`, envLogPath))

	// Fake `uv` stub recording proxy env vars and creating a venv with shebang pointing to staging venv.
	fakeUV := writeStub("uv", fmt.Sprintf(`
if [ "$1" = "venv" ]; then
  VENV="$2"
  mkdir -p "$VENV/bin"
  cat <<'PY' > "$VENV/bin/python"
#!/bin/sh
if [ "$2" = "--version" ]; then
  echo "basedpyright 1.40.2"
  exit 0
fi
BODY='{"jsonrpc":"2.0","id":1,"result":{"capabilities":{}}}'
printf "Content-Length: %%d\r\n\r\n%%s" "${#BODY}" "$BODY"
exit 0
PY
  chmod +x "$VENV/bin/python"
  exit 0
fi
cat <<EOF > %q
TOOL=uv
HTTP_PROXY=${HTTP_PROXY:-}
HTTPS_PROXY=${HTTPS_PROXY:-}
ALL_PROXY=${ALL_PROXY:-}
NO_PROXY=${NO_PROXY:-}
EOF
VENV_PY=""
while [ $# -gt 0 ]; do
  if [ "$1" = "--python" ]; then
    VENV_PY="$2"
    shift 2
    continue
  fi
  shift
done
VENV_BIN=$(dirname "$VENV_PY")
cat <<EOF > "$VENV_BIN/basedpyright-langserver"
#!$VENV_PY
echo "basedpyright 1.40.2"
EOF
chmod +x "$VENV_BIN/basedpyright-langserver"
`, envLogPath))

	lookPath := func(name string) (string, error) {
		switch name {
		case "go":
			return fakeGo, nil
		case "npm":
			return fakeNPM, nil
		case "uv":
			return fakeUV, nil
		default:
			return "", os.ErrNotExist
		}
	}

	// Start with active manual proxy settings (simulating detected 127.0.0.1:7897).
	activeSettings := workspace.HTTPProxySettings{
		Mode:       workspace.HTTPProxyManual,
		Host:       "127.0.0.1",
		Port:       7897,
		Exceptions: "*.local",
	}
	baseEnv := []string{
		"PATH=" + os.Getenv("PATH"),
		"HTTP_PROXY=http://stale-shell:9999",
		"HTTPS_PROXY=http://stale-shell:9999",
		"npm_config_proxy=http://stale-shell:9999",
	}

	mgr := NewManager(t.TempDir(),
		WithLookPath(lookPath),
		WithCommandEnv(func(ctx context.Context) []string {
			return workspace.ApplyProxyEnv(baseEnv, activeSettings, ctx)
		}),
	)

	readCapturedEnv := func() map[string]string {
		t.Helper()
		data, err := os.ReadFile(envLogPath)
		if err != nil {
			t.Fatalf("read captured env: %v", err)
		}
		m := make(map[string]string)
		for line := range strings.SplitSeq(strings.TrimSpace(string(data)), "\n") {
			if k, v, ok := strings.Cut(line, "="); ok {
				m[k] = v
			}
		}
		return m
	}

	// 1. gopls via `go install` receives active proxy env vars.
	goplsSpec, _ := LookupSpec("gopls")
	goplsState, err := mgr.InstallLatest(context.Background(), goplsSpec, nil)
	if err != nil {
		t.Fatalf("install gopls failed: %v", err)
	}
	if goplsState.ActiveVersion != "0.18.1" {
		t.Fatalf("gopls ActiveVersion = %q, want 0.18.1", goplsState.ActiveVersion)
	}
	gotEnv := readCapturedEnv()
	if gotEnv["TOOL"] != "go" || gotEnv["HTTP_PROXY"] != "http://127.0.0.1:7897" || gotEnv["https_proxy"] != "http://127.0.0.1:7897" {
		t.Fatalf("go install did not receive expected proxy env: %+v", gotEnv)
	}

	// 2. vtsls via `npm install` receives active proxy env vars.
	vtslsSpec, _ := LookupSpec("vtsls")
	vtslsState, err := mgr.InstallLatest(context.Background(), vtslsSpec, nil)
	if err != nil {
		t.Fatalf("install vtsls failed: %v", err)
	}
	if vtslsState.ActiveVersion != "0.2.9" {
		t.Fatalf("vtsls ActiveVersion = %q, want 0.2.9", vtslsState.ActiveVersion)
	}
	gotEnv = readCapturedEnv()
	if gotEnv["TOOL"] != "npm" || gotEnv["HTTPS_PROXY"] != "http://127.0.0.1:7897" {
		t.Fatalf("npm install did not receive expected proxy env: %+v", gotEnv)
	}

	// 3. basedpyright via `uv` venv receives active proxy env vars AND relocates venv shebang!
	bpSpec, _ := LookupSpec("basedpyright")
	bpState, err := mgr.InstallLatest(context.Background(), bpSpec, nil)
	if err != nil {
		t.Fatalf("install basedpyright failed: %v", err)
	}
	gotEnv = readCapturedEnv()
	if gotEnv["TOOL"] != "uv" || gotEnv["HTTPS_PROXY"] != "http://127.0.0.1:7897" {
		t.Fatalf("uv pip install did not receive expected proxy env: %+v", gotEnv)
	}
	bpRes := mgr.Resolve(bpSpec, ResolveOptions{Mode: ModeManagedOnly})
	if !bpRes.Found {
		t.Fatalf("managed basedpyright not resolved: %+v (state=%+v)", bpRes, bpState)
	}
	scriptBytes, err := os.ReadFile(bpRes.Path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(scriptBytes), ".staging-") {
		t.Fatalf("venv shebang was not relocated away from staging dir: %q", string(scriptBytes))
	}

	// 4. Switch LIVE to HTTPProxyNone -> stale shell proxy env vars MUST be cleared!
	activeSettings = workspace.HTTPProxySettings{Mode: workspace.HTTPProxyNone}
	if _, err := mgr.InstallLatest(context.Background(), vtslsSpec, nil); err != nil {
		t.Fatalf("reinstall vtsls under No proxy failed: %v", err)
	}
	gotEnv = readCapturedEnv()
	if gotEnv["HTTP_PROXY"] != "" || gotEnv["HTTPS_PROXY"] != "" || gotEnv["ALL_PROXY"] != "" || gotEnv["NO_PROXY"] != "" {
		t.Fatalf("No proxy mode leaked proxy env vars to subprocess: %+v", gotEnv)
	}
}
