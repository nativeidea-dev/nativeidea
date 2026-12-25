package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
)

const (
	defaultThreadDumpMaxBytes = 512 << 10
	defaultThreadDumpTimeout  = 10 * time.Second
)

// ErrThreadDumpUnavailable indicates that neither local JVM tooling nor a loopback Actuator endpoint could capture a thread dump.
var ErrThreadDumpUnavailable = errors.New("thread dump unavailable for this process")

// CaptureThreadDumpOptions configures how CaptureThreadDump collects a live thread dump.
type CaptureThreadDumpOptions struct {
	PID             int
	JDKHome         string
	ActuatorBaseURL string
	MaxBytes        int
	// Optional tool overrides for deterministic unit tests.
	JStackBin  string
	JCmdBin    string
	HTTPClient *http.Client
}

var reSpringBannerPID = regexp.MustCompile(`\bwith\s+PID\s+(\d+)\b`)

// ExtractSpringBootPID extracts the last reported JVM PID from Spring Boot startup logs
// (e.g. "Starting DemoApplication using Java 21 with PID 12345").
func ExtractSpringBootPID(output string) int {
	matches := reSpringBannerPID.FindAllStringSubmatch(output, -1)
	for i := len(matches) - 1; i >= 0; i-- {
		if pid, err := strconv.Atoi(matches[i][1]); err == nil && pid > 0 {
			return pid
		}
	}
	return 0
}

// IsLoopbackURL reports whether raw is a strict http or https URL targeting the local loopback host
// without userinfo, opaque parts, query strings, fragments, or invalid ports.
func IsLoopbackURL(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	if u.User != nil || u.Opaque != "" || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	if portStr := u.Port(); portStr != "" {
		p, err := strconv.Atoi(portStr)
		if err != nil || p < 1 || p > 65535 {
			return false
		}
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "" {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// newLoopbackHTTPClient returns a hardened HTTP client that disables proxies,
// blocks all HTTP redirects, and verifies every DNS-resolved IP is loopback before dialing.
func newLoopbackHTTPClient(base *http.Client, timeout time.Duration) *http.Client {
	dialer := &net.Dialer{Timeout: timeout}
	var tr *http.Transport
	if base != nil {
		if orig, ok := base.Transport.(*http.Transport); ok && orig != nil {
			tr = orig.Clone()
		}
	}
	if tr == nil {
		tr = &http.Transport{}
	}
	tr.Proxy = nil
	tr.IdleConnTimeout = 30 * time.Second
	if tr.MaxIdleConns == 0 || tr.MaxIdleConns > 8 {
		tr.MaxIdleConns = 8
	}
	if tr.MaxIdleConnsPerHost == 0 || tr.MaxIdleConnsPerHost > 4 {
		tr.MaxIdleConnsPerHost = 4
	}
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, fmt.Errorf("invalid loopback address %q: %w", addr, err)
		}
		if ip := net.ParseIP(host); ip != nil {
			if !ip.IsLoopback() {
				return nil, fmt.Errorf("refusing non-loopback address %s", ip.String())
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		}
		ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, err
		}
		return dialValidatedLoopback(ctx, host, ips, network, port, dialer.DialContext)
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: tr,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func dialValidatedLoopback(ctx context.Context, host string, ips []net.IPAddr, network, port string,
	dialFn func(context.Context, string, string) (net.Conn, error)) (net.Conn, error) {
	if len(ips) == 0 {
		return nil, fmt.Errorf("loopback host %q resolved to no addresses", host)
	}
	for _, ip := range ips {
		if !ip.IP.IsLoopback() {
			return nil, fmt.Errorf("refusing non-loopback resolved IP %s for host %q", ip.IP.String(), host)
		}
	}
	var lastErr error
	for _, ip := range ips {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		conn, err := dialFn(ctx, network, net.JoinHostPort(ip.IP.String(), port))
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

// CaptureThreadDump collects a live thread dump off the UI thread via direct-argv jstack,
// jcmd Thread.print, or a loopback Spring Boot Actuator /actuator/threaddump endpoint.
func CaptureThreadDump(ctx context.Context, opts CaptureThreadDumpOptions) (string, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	maxBytes := opts.MaxBytes
	if maxBytes <= 0 {
		maxBytes = defaultThreadDumpMaxBytes
	}
	runCtx, cancel := context.WithTimeout(ctx, defaultThreadDumpTimeout)
	defer cancel()

	var attempts []string
	if opts.PID > 0 {
		pidArg := strconv.Itoa(opts.PID)
		if jstack := resolveJDKBinary(opts.JStackBin, opts.JDKHome, "jstack"); jstack != "" {
			out, err := runBoundedCommand(runCtx, jstack, []string{"-l", pidArg}, maxBytes)
			if err == nil && strings.TrimSpace(out) != "" {
				return out, "jstack", nil
			}
			if err != nil {
				attempts = append(attempts, fmt.Sprintf("jstack: %v", err))
			}
		}
		if jcmd := resolveJDKBinary(opts.JCmdBin, opts.JDKHome, "jcmd"); jcmd != "" {
			out, err := runBoundedCommand(runCtx, jcmd, []string{pidArg, "Thread.print"}, maxBytes)
			if err == nil && strings.TrimSpace(out) != "" {
				return out, "jcmd", nil
			}
			if err != nil {
				attempts = append(attempts, fmt.Sprintf("jcmd: %v", err))
			}
		}
	}

	if base := strings.TrimRight(strings.TrimSpace(opts.ActuatorBaseURL), "/"); base != "" && IsLoopbackURL(base) {
		out, err := fetchActuatorThreadDump(runCtx, opts.HTTPClient, base+"/actuator/threaddump", maxBytes)
		if err == nil && strings.TrimSpace(out) != "" {
			return out, "actuator", nil
		}
		if err != nil {
			attempts = append(attempts, fmt.Sprintf("actuator: %v", err))
		}
	}

	if len(attempts) == 0 {
		return "", "", ErrThreadDumpUnavailable
	}
	return "", "", fmt.Errorf("%w (%s)", ErrThreadDumpUnavailable, strings.Join(attempts, "; "))
}

// RequestActuatorShutdown sends a loopback-only POST /actuator/shutdown request for graceful Spring Boot exit.
func RequestActuatorShutdown(ctx context.Context, baseURL string) error {
	return requestActuatorShutdownWithClient(ctx, baseURL, nil)
}

func requestActuatorShutdownWithClient(ctx context.Context, baseURL string, baseClient *http.Client) error {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if !IsLoopbackURL(base) {
		return errors.New("actuator shutdown requires a loopback URL")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	reqCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, base+"/actuator/shutdown", nil)
	if err != nil {
		return err
	}
	client := newLoopbackHTTPClient(baseClient, 2*time.Second)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return fmt.Errorf("actuator shutdown redirect blocked (HTTP %d)", resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("actuator shutdown returned HTTP %d", resp.StatusCode)
	}
	return nil
}

func resolveJDKBinary(override, jdkHome, name string) string {
	if s := strings.TrimSpace(override); s != "" {
		return s
	}
	if strings.TrimSpace(jdkHome) != "" {
		if path, err := JavaToolExecutable(jdkHome, name); err == nil && path != "" {
			return path
		}
	}
	if path, err := exec.LookPath(name); err == nil {
		return path
	}
	return ""
}

func runBoundedCommand(ctx context.Context, exe string, args []string, maxBytes int) (string, error) {
	cmd := procutil.CommandContext(ctx, exe, args...)
	cmd.WaitDelay = 2 * time.Second
	useProcessGroup(cmd)
	var out threadDumpBuffer
	out.max = maxBytes
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	text := out.String()
	if err != nil {
		if msg := strings.TrimSpace(text); msg != "" {
			return "", fmt.Errorf("%w: %s", err, msg)
		}
		return "", err
	}
	return text, nil
}

type threadDumpBuffer struct {
	buf       bytes.Buffer
	max       int
	truncated bool
}

func (b *threadDumpBuffer) Write(p []byte) (int, error) {
	if b.max <= 0 {
		return b.buf.Write(p)
	}
	rem := b.max - b.buf.Len()
	if rem > 0 {
		if len(p) <= rem {
			_, _ = b.buf.Write(p)
		} else {
			_, _ = b.buf.Write(p[:rem])
			b.truncated = true
		}
	} else if len(p) > 0 {
		b.truncated = true
	}
	return len(p), nil
}

func (b *threadDumpBuffer) String() string {
	if !b.truncated {
		return b.buf.String()
	}
	return b.buf.String() + "\n... [output truncated]\n"
}

type actuatorThreadDumpPayload struct {
	Threads []actuatorThread `json:"threads"`
}

type actuatorThread struct {
	ThreadName    string               `json:"threadName"`
	ThreadID      int64                `json:"threadId"`
	ThreadState   string               `json:"threadState"`
	Daemon        bool                 `json:"daemon"`
	Priority      int                  `json:"priority"`
	BlockedCount  int64                `json:"blockedCount"`
	WaitedCount   int64                `json:"waitedCount"`
	LockName      string               `json:"lockName"`
	LockOwnerName string               `json:"lockOwnerName"`
	StackTrace    []actuatorStackFrame `json:"stackTrace"`
}

type actuatorStackFrame struct {
	ClassName    string `json:"className"`
	MethodName   string `json:"methodName"`
	FileName     string `json:"fileName"`
	LineNumber   int    `json:"lineNumber"`
	NativeMethod bool   `json:"nativeMethod"`
}

func fetchActuatorThreadDump(ctx context.Context, baseClient *http.Client, endpoint string, maxBytes int) (string, error) {
	client := newLoopbackHTTPClient(baseClient, 3*time.Second)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return "", fmt.Errorf("redirect blocked (HTTP %d)", resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, int64(maxBytes*2)))
	if err != nil {
		return "", err
	}
	var payload actuatorThreadDumpPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return "", err
	}
	return FormatActuatorThreadDump(payload.Threads, maxBytes), nil
}

// FormatActuatorThreadDump renders Spring Boot Actuator thread entries into standard JVM thread dump text.
func FormatActuatorThreadDump(threads []actuatorThread, maxBytes int) string {
	var b threadDumpBuffer
	b.max = maxBytes
	for i, th := range threads {
		if i > 0 {
			_, _ = b.Write([]byte("\n"))
		}
		header := fmt.Sprintf("%q #%d", th.ThreadName, th.ThreadID)
		if th.Daemon {
			header += " daemon"
		}
		if th.Priority > 0 {
			header += fmt.Sprintf(" prio=%d", th.Priority)
		}
		header += "\n"
		_, _ = b.Write([]byte(header))
		if th.ThreadState != "" {
			stateLine := "   java.lang.Thread.State: " + th.ThreadState
			if th.LockName != "" {
				stateLine += " (on " + th.LockName + ")"
			}
			if th.LockOwnerName != "" {
				stateLine += " owned by " + strconv.Quote(th.LockOwnerName)
			}
			_, _ = b.Write([]byte(stateLine + "\n"))
		}
		for _, f := range th.StackTrace {
			loc := "Unknown Source"
			switch {
			case f.NativeMethod:
				loc = "Native Method"
			case f.FileName != "" && f.LineNumber > 0:
				loc = fmt.Sprintf("%s:%d", f.FileName, f.LineNumber)
			case f.FileName != "":
				loc = f.FileName
			}
			_, _ = b.Write([]byte(fmt.Sprintf("\tat %s.%s(%s)\n", f.ClassName, f.MethodName, loc)))
		}
	}
	return b.String()
}
