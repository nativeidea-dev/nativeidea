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

// IsLoopbackURL reports whether raw is an http or https URL targeting the local loopback host.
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
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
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
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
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
	cmd := exec.CommandContext(ctx, exe, args...)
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

func fetchActuatorThreadDump(ctx context.Context, client *http.Client, endpoint string, maxBytes int) (string, error) {
	if client == nil {
		client = &http.Client{Timeout: 3 * time.Second}
	}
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
