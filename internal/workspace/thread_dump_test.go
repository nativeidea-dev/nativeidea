package workspace

import (
	"context"
	"net"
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
)

func TestExtractSpringBootPID(t *testing.T) {
	logs := `
2026-04-01 10:00:00 INFO Starting DemoApplication using Java 21.0.2 with PID 41234 (/app/classes)
2026-04-01 10:05:00 INFO Starting DemoApplication using Java 21.0.2 with PID 52981 (/app/classes)
`
	if got := ExtractSpringBootPID(logs); got != 52981 {
		t.Fatalf("ExtractSpringBootPID = %d, want 52981", got)
	}
	if got := ExtractSpringBootPID("no pid here"); got != 0 {
		t.Fatalf("ExtractSpringBootPID(empty) = %d, want 0", got)
	}
}

func TestIsLoopbackURL(t *testing.T) {
	valid := []string{
		"http://localhost:8080",
		"https://127.0.0.1:8443/api",
		"http://[::1]:8080/actuator",
	}
	for _, u := range valid {
		if !IsLoopbackURL(u) {
			t.Errorf("IsLoopbackURL(%q) = false, want true", u)
		}
	}
	invalid := []string{
		"",
		"http://example.com:8080",
		"http://10.0.0.5:8080",
		"ftp://localhost:21",
		"file:///etc/passwd",
		"http://user:pass@localhost:8080",
		"http://localhost:8080?foo=bar",
		"http://localhost:8080#frag",
		"http://localhost:99999",
		"http://localhost:0",
	}
	for _, u := range invalid {
		if IsLoopbackURL(u) {
			t.Errorf("IsLoopbackURL(%q) = true, want false", u)
		}
	}
}

func TestForceKillProcessRejectsUnsafePIDs(t *testing.T) {
	unsafe := []int{-1, 0, 1, os.Getpid()}
	for _, pid := range unsafe {
		if err := ForceKillProcess(pid); err == nil {
			t.Errorf("ForceKillProcess(%d) = nil, want refusal error", pid)
		}
	}
}

func TestCaptureThreadDumpBlocksRedirectAndProxy(t *testing.T) {
	var redirectTargetHits atomic.Int32
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirectTargetHits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"threads":[]}`))
	}))
	defer targetSrv.Close()

	redirectSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, targetSrv.URL+"/actuator/threaddump", http.StatusFound)
	}))
	defer redirectSrv.Close()

	if _, _, err := CaptureThreadDump(context.Background(), CaptureThreadDumpOptions{
		ActuatorBaseURL: redirectSrv.URL,
		HTTPClient:      redirectSrv.Client(),
	}); err == nil {
		t.Fatal("CaptureThreadDump followed HTTP redirect, want error")
	}
	if err := RequestActuatorShutdown(context.Background(), redirectSrv.URL); err == nil {
		t.Fatal("RequestActuatorShutdown followed HTTP redirect, want error")
	}
	if got := redirectTargetHits.Load(); got != 0 {
		t.Fatalf("redirect target received %d hits, want 0", got)
	}

	// Verify HTTP_PROXY and caller-supplied client proxy are completely bypassed.
	var proxyHits atomic.Int32
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		w.WriteHeader(http.StatusForbidden)
	}))
	defer proxySrv.Close()

	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"threads":[{"threadName":"main","threadId":1,"threadState":"RUNNABLE"}]}`))
	}))
	defer okSrv.Close()

	proxyURL, err := url.Parse(proxySrv.URL)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HTTP_PROXY", proxySrv.URL)
	t.Setenv("http_proxy", proxySrv.URL)
	proxiedClient := &http.Client{
		Transport: &http.Transport{
			Proxy: http.ProxyURL(proxyURL),
		},
	}

	text, src, err := CaptureThreadDump(context.Background(), CaptureThreadDumpOptions{
		ActuatorBaseURL: okSrv.URL,
		HTTPClient:      proxiedClient,
	})
	if err != nil {
		t.Fatalf("CaptureThreadDump with proxy env failed: %v", err)
	}
	if src != "actuator" || !strings.Contains(text, `"main" #1`) {
		t.Fatalf("unexpected dump (%q): %q", src, text)
	}
	if got := proxyHits.Load(); got != 0 {
		t.Fatalf("proxy received %d hits, want 0", got)
	}
}

func TestDialValidatedLoopbackFallbackAndRejection(t *testing.T) {
	// Bind an IPv4-only loopback listener so ::1 fails and must fall back to 127.0.0.1.
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen tcp4: %v", err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	_, port, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}

	var tried []string
	dialer := &net.Dialer{}
	conn, err := dialValidatedLoopback(context.Background(), "localhost", []net.IPAddr{
		{IP: net.ParseIP("::1")},
		{IP: net.ParseIP("127.0.0.1")},
	}, "tcp", port, func(ctx context.Context, network, addr string) (net.Conn, error) {
		tried = append(tried, addr)
		return dialer.DialContext(ctx, network, addr)
	})
	if err != nil {
		t.Fatalf("dialValidatedLoopback(::1 -> 127.0.0.1) failed: %v (tried %v)", err, tried)
	}
	_ = conn.Close()
	if len(tried) != 2 || !strings.HasPrefix(tried[0], "[::1]:") || !strings.HasPrefix(tried[1], "127.0.0.1:") {
		t.Fatalf("expected fallback order [::1 -> 127.0.0.1], got %v", tried)
	}

	// Any non-loopback IP in the resolved set must be rejected before dialing anything.
	dialCalled := false
	if _, err := dialValidatedLoopback(context.Background(), "localhost", []net.IPAddr{
		{IP: net.ParseIP("127.0.0.1")},
		{IP: net.ParseIP("10.0.0.1")},
	}, "tcp", port, func(ctx context.Context, network, addr string) (net.Conn, error) {
		dialCalled = true
		return nil, nil
	}); err == nil {
		t.Fatal("expected mixed non-loopback IP list to be rejected")
	}
	if dialCalled {
		t.Fatal("dialFn must not be called when any resolved IP is non-loopback")
	}

	// Cancelled context stops dialing immediately.
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := dialValidatedLoopback(cancelCtx, "localhost", []net.IPAddr{
		{IP: net.ParseIP("127.0.0.1")},
	}, "tcp", port, func(ctx context.Context, network, addr string) (net.Conn, error) {
		t.Fatal("dialFn must not be called on cancelled context")
		return nil, nil
	}); err == nil {
		t.Fatal("expected cancelled context error")
	}
}

func TestRunExecutableEmitsPIDEvent(t *testing.T) {
	root := t.TempDir()
	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	folder.SetRestricted(false)

	exe := "sh"
	args := []string{"-c", "echo hello-pid"}
	if runtime.GOOS == "windows" {
		exe = "cmd"
		args = []string{"/c", "echo hello-pid"}
	}

	var mu sync.Mutex
	var gotPID int
	var out strings.Builder
	err = folder.RunExecutableWithEncoding(context.Background(), exe, args, ".", nil, "", func(ev GoEvent) {
		mu.Lock()
		defer mu.Unlock()
		if ev.Action == "pid" && ev.PID > 0 {
			gotPID = ev.PID
		}
		out.WriteString(ev.Output)
	})
	if err != nil {
		t.Fatalf("RunExecutableWithEncoding: %v", err)
	}
	if gotPID <= 0 {
		t.Fatalf("expected emitted PID > 0, got %d", gotPID)
	}
	if !strings.Contains(out.String(), "hello-pid") {
		t.Fatalf("output = %q, want hello-pid", out.String())
	}
}

func TestCaptureThreadDumpJStackAndTruncation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fixture runs on Unix")
	}
	fakeJStack := filepath.Join(t.TempDir(), "jstack")
	script := `#!/bin/sh
echo '"main" #1 prio=5 runnable'
echo '   java.lang.Thread.State: RUNNABLE'
echo '	at com.example.DemoController.hello(DemoController.java:42)'
echo 'extra-padding-0123456789012345678901234567890123456789'
`
	if err := os.WriteFile(fakeJStack, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	text, src, err := CaptureThreadDump(context.Background(), CaptureThreadDumpOptions{
		PID:       12345,
		JStackBin: fakeJStack,
		MaxBytes:  140,
	})
	if err != nil {
		t.Fatalf("CaptureThreadDump: %v", err)
	}
	if src != "jstack" {
		t.Fatalf("source = %q, want jstack", src)
	}
	if !strings.Contains(text, "DemoController.java:42") {
		t.Fatalf("dump missing stack frame: %q", text)
	}
	if !strings.Contains(text, "[output truncated]") {
		t.Fatalf("expected truncation marker for MaxBytes=120, got %q", text)
	}
}

func TestCaptureThreadDumpActuatorFallbackAndShutdown(t *testing.T) {
	var shutdownCalled bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/actuator/threaddump":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"threads": [
					{
						"threadName": "http-nio-8080-exec-1",
						"threadId": 27,
						"threadState": "RUNNABLE",
						"daemon": true,
						"priority": 5,
						"stackTrace": [
							{"className": "com.example.OrderController", "methodName": "list", "fileName": "OrderController.java", "lineNumber": 88}
						]
					}
				]
			}`))
		case "/actuator/shutdown":
			if r.Method == http.MethodPost {
				shutdownCalled = true
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"message":"Shutting down, bye..."}`))
				return
			}
			w.WriteHeader(http.StatusMethodNotAllowed)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	text, src, err := CaptureThreadDump(context.Background(), CaptureThreadDumpOptions{
		ActuatorBaseURL: srv.URL,
		HTTPClient:      srv.Client(),
	})
	if err != nil {
		t.Fatalf("CaptureThreadDump(actuator): %v", err)
	}
	if src != "actuator" {
		t.Fatalf("source = %q, want actuator", src)
	}
	if !strings.Contains(text, `"http-nio-8080-exec-1" #27 daemon prio=5`) {
		t.Fatalf("formatted thread header missing: %q", text)
	}
	links := ParseConsoleSourceLinks(text)
	if len(links) == 0 || links[0].Path != "OrderController.java" || links[0].Line != 88 {
		t.Fatalf("ParseConsoleSourceLinks(%q) = %+v, want OrderController.java:88", text, links)
	}

	if err := RequestActuatorShutdown(context.Background(), srv.URL); err != nil {
		t.Fatalf("RequestActuatorShutdown: %v", err)
	}
	if !shutdownCalled {
		t.Fatal("expected POST /actuator/shutdown to be called")
	}
	if err := RequestActuatorShutdown(context.Background(), "http://example.com:8080"); err == nil {
		t.Fatal("expected non-loopback shutdown URL to be rejected")
	}
}
