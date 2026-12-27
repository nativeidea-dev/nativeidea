package lsp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// readLSPMessage reads a single JSON-RPC framed message from r.
func readLSPMessage(r *bufio.Reader) (map[string]any, error) {
	contentLen := 0
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break
		}
		k, v, ok := strings.Cut(line, ":")
		if ok && strings.EqualFold(strings.TrimSpace(k), "content-length") {
			contentLen, _ = strconv.Atoi(strings.TrimSpace(v))
		}
	}
	if contentLen <= 0 {
		return nil, io.EOF
	}
	body := make([]byte, contentLen)
	if _, err := io.ReadFull(r, body); err != nil {
		return nil, err
	}
	var msg map[string]any
	if err := json.Unmarshal(body, &msg); err != nil {
		return nil, err
	}
	return msg, nil
}

func writeLSPMessage(w io.Writer, msg any) error {
	b, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "Content-Length: %d\r\n\r\n%s", len(b), b)
	return err
}

// TestRound11P1_2InitialConfigAndWorkspaceConfigBoundToGenerationAndClient verifies P1-2:
//
//	(a) Initial workspace/didChangeConfiguration paused behind OnStateChange(StateRunning)
//	    MUST NOT be delivered to an old gen-1 client after revoke + re-trust starts gen 2.
//	(b) An incoming workspace/configuration (id 981) paused inside OnConfiguration
//	    while trust is revoked and re-granted to gen 2 MUST NOT send a JSON-RPC
//	    response back to the old gen-1 client.
func TestRound11P1_2InitialConfigAndWorkspaceConfigBoundToGenerationAndClient(t *testing.T) {
	t.Run("initial-didChangeConfiguration-dropped-after-revoke-and-retrust", func(t *testing.T) {
		var trusted atomic.Bool
		trusted.Store(true)

		var gen1GotInitCfg atomic.Bool
		var gen2GotInitCfg atomic.Bool
		gen1RunningEntered := make(chan struct{})
		releaseGen1Running := make(chan struct{})
		gen2InitCfgSeen := make(chan struct{}, 1)

		var startNum atomic.Int32
		var sess *Session
		sess = NewSession(SessionOptions{
			Root:    t.TempDir(),
			Spec:    ServerSpec{ID: "jdtls", Name: "jdtls", Languages: []string{"java"}},
			Trusted: func() bool { return trusted.Load() },
			InitialConfiguration: func() any {
				return map[string]any{"regranted-fixture": true}
			},
			OnStateChange: func(_ string, st SessionState, _ error) {
				if st == StateRunning && startNum.Load() == 1 {
					select {
					case <-gen1RunningEntered:
					default:
						close(gen1RunningEntered)
					}
					<-releaseGen1Running
				}
			},
			StreamOpener: func(ctx context.Context) (io.ReadWriteCloser, func(), error) {
				myGen := startNum.Add(1)
				clientR, serverW := io.Pipe()
				serverR, clientW := io.Pipe()
				go func() {
					br := bufio.NewReader(serverR)
					for {
						msg, err := readLSPMessage(br)
						if err != nil {
							return
						}
						method, _ := msg["method"].(string)
						switch method {
						case "initialize":
							_ = writeLSPMessage(serverW, map[string]any{
								"jsonrpc": "2.0",
								"id":      msg["id"],
								"result":  map[string]any{"capabilities": map[string]any{}},
							})
						case "workspace/didChangeConfiguration":
							if myGen == 1 {
								gen1GotInitCfg.Store(true)
							} else {
								gen2GotInitCfg.Store(true)
								select {
								case gen2InitCfgSeen <- struct{}{}:
								default:
								}
							}
						case "shutdown":
							_ = writeLSPMessage(serverW, map[string]any{
								"jsonrpc": "2.0",
								"id":      msg["id"],
								"result":  nil,
							})
							// Keep pipe open briefly so any leaked gen-1 notification would be observed!
							time.Sleep(150 * time.Millisecond)
						}
					}
				}()
				cleanup := func() {
					_ = clientR.Close()
					_ = clientW.Close()
					_ = serverR.Close()
					_ = serverW.Close()
				}
				return struct {
					io.Reader
					io.WriteCloser
				}{Reader: clientR, WriteCloser: clientW}, cleanup, nil
			},
		})
		defer sess.Stop(context.Background())

		gen1Done := make(chan error, 1)
		go func() {
			_, err := sess.EnsureStarted(context.Background())
			gen1Done <- err
		}()
		<-gen1RunningEntered

		// Revoke trust while gen 1 is paused in OnStateChange(StateRunning),
		// then re-trust and start gen 2 BEFORE releasing gen 1!
		trusted.Store(false)
		revokeDone := sess.RevokeTrustAsync()
		<-revokeDone

		trusted.Store(true)
		if _, err := sess.EnsureStarted(context.Background()); err != nil {
			t.Fatalf("gen-2 EnsureStarted failed: %v", err)
		}
		select {
		case <-gen2InitCfgSeen:
		case <-time.After(3 * time.Second):
			t.Fatal("gen 2 did not receive workspace/didChangeConfiguration")
		}

		// Now release gen 1's paused OnStateChange callback!
		close(releaseGen1Running)
		<-gen1Done
		time.Sleep(80 * time.Millisecond)

		if gen1GotInitCfg.Load() {
			t.Fatal("stale gen-1 client wrongly received workspace/didChangeConfiguration after revoke + re-trust!")
		}
		if !gen2GotInitCfg.Load() {
			t.Fatal("expected gen-2 client to receive workspace/didChangeConfiguration")
		}
	})

	t.Run("workspace-configuration-response-dropped-after-revoke-and-retrust", func(t *testing.T) {
		var trusted atomic.Bool
		trusted.Store(true)

		cfgHookEntered := make(chan struct{})
		releaseCfgHook := make(chan struct{})
		var gen1Got981Resp atomic.Bool
		var startNum atomic.Int32

		sess := NewSession(SessionOptions{
			Root:    t.TempDir(),
			Spec:    ServerSpec{ID: "jdtls", Name: "jdtls", Languages: []string{"java"}},
			Trusted: func() bool { return trusted.Load() },
			Hooks: ClientHooks{
				OnConfiguration: func(_ string, _ string) any {
					if startNum.Load() == 1 {
						select {
						case <-cfgHookEntered:
						default:
							close(cfgHookEntered)
						}
						<-releaseCfgHook
					}
					return map[string]any{"reviewFixture": true}
				},
			},
			StreamOpener: func(ctx context.Context) (io.ReadWriteCloser, func(), error) {
				myGen := startNum.Add(1)
				clientR, serverW := io.Pipe()
				serverR, clientW := io.Pipe()
				go func() {
					br := bufio.NewReader(serverR)
					for {
						msg, err := readLSPMessage(br)
						if err != nil {
							return
						}
						if myGen == 1 {
							if idVal, ok := msg["id"].(float64); ok && int(idVal) == 981 {
								if _, hasResult := msg["result"]; hasResult {
									gen1Got981Resp.Store(true)
								}
							}
						}
						method, _ := msg["method"].(string)
						switch method {
						case "initialize":
							_ = writeLSPMessage(serverW, map[string]any{
								"jsonrpc": "2.0",
								"id":      msg["id"],
								"result":  map[string]any{"capabilities": map[string]any{}},
							})
						case "initialized":
							if myGen == 1 {
								go func() {
									_ = writeLSPMessage(serverW, map[string]any{
										"jsonrpc": "2.0",
										"id":      981,
										"method":  "workspace/configuration",
										"params":  map[string]any{"items": []any{map[string]any{"section": "java"}}},
									})
								}()
							}
						case "shutdown":
							_ = writeLSPMessage(serverW, map[string]any{
								"jsonrpc": "2.0",
								"id":      msg["id"],
								"result":  nil,
							})
						}
					}
				}()
				cleanup := func() {
					// Keep gen-1 pipe open until after releaseCfgHook so any leaked
					// write for id 981 would actually be read by the gen-1 server!
					if myGen == 1 {
						<-releaseCfgHook
						time.Sleep(120 * time.Millisecond)
					}
					_ = clientR.Close()
					_ = clientW.Close()
					_ = serverR.Close()
					_ = serverW.Close()
				}
				return struct {
					io.Reader
					io.WriteCloser
				}{Reader: clientR, WriteCloser: clientW}, cleanup, nil
			},
		})
		defer sess.Stop(context.Background())

		if _, err := sess.EnsureStarted(context.Background()); err != nil {
			t.Fatalf("gen-1 EnsureStarted: %v", err)
		}
		select {
		case <-cfgHookEntered:
		case <-time.After(3 * time.Second):
			t.Fatal("OnConfiguration hook never entered for id 981")
		}

		// Revoke trust while paused inside OnConfiguration, then re-trust and start gen 2!
		trusted.Store(false)
		revokeDone := sess.RevokeTrustAsync()
		// Wait briefly for gen-1 StopAsync to bump generation & clear s.client before re-trust.
		time.Sleep(40 * time.Millisecond)
		trusted.Store(true)
		if _, err := sess.EnsureStarted(context.Background()); err != nil {
			t.Fatalf("gen-2 EnsureStarted: %v", err)
		}

		// Now release gen-1 OnConfiguration hook returning live config!
		close(releaseCfgHook)
		<-revokeDone

		if gen1Got981Resp.Load() {
			t.Fatal("old gen-1 client wrongly received workspace/configuration response for id 981 after revoke + re-trust!")
		}
	})
}

// TestRound11P2_3AcquireResourcesCancelResetsStateAndIdleGuard verifies P2-3:
//
//	(a) Canceling EnsureStarted(ctx) while paused in AcquireResources (with no
//	    concurrent Stop) releases resources AND resets Session state to StateStopped
//	    (never leaving state wedged at StateStarting).
//	(b) A slow gen-1 unloadIfIdle teardown MUST NOT overwrite a newer gen-2
//	    StateRunning with a stale StateIdle transition.
func TestRound11P2_3AcquireResourcesCancelResetsStateAndIdleGuard(t *testing.T) {
	t.Run("cancel-in-AcquireResources-resets-StateStopped", func(t *testing.T) {
		acqEntered := make(chan struct{})
		releaseAcq := make(chan struct{})
		var released atomic.Bool

		sess := NewSession(SessionOptions{
			Root:    t.TempDir(),
			Spec:    ServerSpec{ID: "ruff", Name: "Ruff", Languages: []string{"python"}},
			Trusted: func() bool { return true },
			AcquireResources: func() func() {
				close(acqEntered)
				<-releaseAcq
				return func() { released.Store(true) }
			},
			StreamOpener: func(ctx context.Context) (io.ReadWriteCloser, func(), error) {
				t.Error("StreamOpener must not run after ctx canceled in AcquireResources")
				return nil, nil, context.Canceled
			},
		})

		ctx, cancel := context.WithCancel(context.Background())
		errCh := make(chan error, 1)
		go func() {
			_, err := sess.EnsureStarted(ctx)
			errCh <- err
		}()

		<-acqEntered
		cancel()
		close(releaseAcq)

		err := <-errCh
		if err == nil {
			t.Fatal("expected EnsureStarted to fail on canceled ctx")
		}
		if !released.Load() {
			t.Fatal("expected AcquireResources release func to be called")
		}
		if st, _ := sess.State(); st != StateStopped {
			t.Fatalf("Session state after AcquireResources cancel = %v, want StateStopped", st)
		}
	})

	t.Run("slow-unloadIfIdle-cannot-overwrite-newer-generation-StateRunning", func(t *testing.T) {
		var startNum atomic.Int32
		gen1ShutdownEntered := make(chan struct{})
		releaseGen1Shutdown := make(chan struct{})
		gen1CleanupDone := make(chan struct{})

		var mu sync.Mutex
		var transitions []SessionState

		sess := NewSession(SessionOptions{
			Root:        t.TempDir(),
			Spec:        ServerSpec{ID: "ruff", Name: "Ruff", Languages: []string{"python"}},
			Trusted:     func() bool { return true },
			IdleTimeout: 250 * time.Millisecond,
			OnStateChange: func(_ string, st SessionState, _ error) {
				mu.Lock()
				transitions = append(transitions, st)
				mu.Unlock()
			},
			StreamOpener: func(ctx context.Context) (io.ReadWriteCloser, func(), error) {
				myGen := startNum.Add(1)
				clientR, serverW := io.Pipe()
				serverR, clientW := io.Pipe()
				go func() {
					br := bufio.NewReader(serverR)
					for {
						msg, err := readLSPMessage(br)
						if err != nil {
							return
						}
						method, _ := msg["method"].(string)
						switch method {
						case "initialize":
							_ = writeLSPMessage(serverW, map[string]any{
								"jsonrpc": "2.0",
								"id":      msg["id"],
								"result":  map[string]any{"capabilities": map[string]any{}},
							})
						case "shutdown":
							if myGen == 1 {
								select {
								case <-gen1ShutdownEntered:
								default:
									close(gen1ShutdownEntered)
								}
								<-releaseGen1Shutdown
							}
							_ = writeLSPMessage(serverW, map[string]any{
								"jsonrpc": "2.0",
								"id":      msg["id"],
								"result":  nil,
							})
						}
					}
				}()
				cleanup := func() {
					_ = clientR.Close()
					_ = clientW.Close()
					_ = serverR.Close()
					_ = serverW.Close()
					if myGen == 1 {
						select {
						case <-gen1CleanupDone:
						default:
							close(gen1CleanupDone)
						}
					}
				}
				return struct {
					io.Reader
					io.WriteCloser
				}{Reader: clientR, WriteCloser: clientW}, cleanup, nil
			},
		})
		defer sess.Stop(context.Background())

		if _, err := sess.EnsureStarted(context.Background()); err != nil {
			t.Fatalf("gen-1 EnsureStarted: %v", err)
		}
		// Wait for idle timer to trigger gen-1 unloadIfIdle -> shutdown!
		select {
		case <-gen1ShutdownEntered:
		case <-time.After(3 * time.Second):
			t.Fatal("gen-1 unloadIfIdle did not enter shutdown")
		}

		// While gen-1 unloadIfIdle is paused in shutdown, start gen 2!
		if _, err := sess.EnsureStarted(context.Background()); err != nil {
			t.Fatalf("gen-2 EnsureStarted: %v", err)
		}
		if st, _ := sess.State(); st != StateRunning {
			t.Fatalf("expected gen-2 StateRunning, got %v", st)
		}

		// Snapshot transition count right after gen 2 reached StateRunning, then
		// let gen-1 unloadIfIdle finish its slow shutdown + cleanup!
		mu.Lock()
		runningIdx := len(transitions)
		mu.Unlock()

		close(releaseGen1Shutdown)
		select {
		case <-gen1CleanupDone:
		case <-time.After(3 * time.Second):
			t.Fatal("gen-1 cleanup did not complete")
		}
		// Give unloadIfIdle's post-cleanup lock/notify a moment (well under 250ms gen-2 idle!).
		time.Sleep(30 * time.Millisecond)

		if st, _ := sess.State(); st != StateRunning {
			t.Fatalf("stale gen-1 unloadIfIdle clobbered gen-2 state: got %v, want StateRunning", st)
		}
		mu.Lock()
		tail := append([]SessionState(nil), transitions[runningIdx:]...)
		mu.Unlock()
		for _, st := range tail {
			if st == StateIdle {
				t.Fatalf("stale gen-1 unloadIfIdle emitted StateIdle after gen-2 StateRunning: tail=%v", tail)
			}
		}
	})
}

// TestRound11P1_3ChildExecIntoSleepHoldsRefUntilExit verifies P1-3 end-to-end on
// Session: when a detached JDTLS child responds to initialize, then on shutdown
// closes stdio and execs into /bin/sleep 2.3 (an Apple SIP binary on macOS),
// Session.RevokeTrustAsync MUST preserve the tracked descendant across exec,
// kill it, and release the shared ref ONLY after the /bin/sleep PID is dead.
func TestRound11P1_3ChildExecIntoSleepHoldsRefUntilExit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix setsid + exec(/bin/sleep) session test")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required")
	}
	sleepBin := "/bin/sleep"
	if _, err := os.Stat(sleepBin); err != nil {
		sleepBin, err = exec.LookPath("sleep")
		if err != nil {
			t.Skip("sleep binary required")
		}
	}

	dir := t.TempDir()
	childPIDFile := filepath.Join(dir, "exec-sleep-child.pid")
	childCode := fmt.Sprintf(`import json, os, sys
open(%q, "w").write(str(os.getpid()))
def read_msg():
    h = {}
    while True:
        line = sys.stdin.buffer.readline()
        if not line: return None
        if line in (b'\r\n', b'\n'): break
        k, _, v = line.decode().partition(':')
        h[k.strip().lower()] = v.strip()
    n = int(h.get('content-length', '0'))
    return json.loads(sys.stdin.buffer.read(n).decode()) if n > 0 else None
def send_msg(o):
    b = json.dumps(o).encode()
    sys.stdout.buffer.write(f"Content-Length: {len(b)}\r\n\r\n".encode() + b)
    sys.stdout.buffer.flush()
while True:
    m = read_msg()
    if not m: break
    if m.get("method") == "initialize":
        send_msg({"jsonrpc":"2.0","id":m["id"],"result":{"capabilities":{}}})
    elif m.get("method") == "shutdown":
        for fd in (0, 1, 2):
            try: os.close(fd)
            except OSError: pass
        os.execv(%q, [%q, "2.3"])
`, childPIDFile, sleepBin, sleepBin)
	childScript := filepath.Join(dir, "child.py")
	if err := os.WriteFile(childScript, []byte(childCode), 0o644); err != nil {
		t.Fatal(err)
	}
	launcherPy := filepath.Join(dir, "launcher.py")
	launcherCode := fmt.Sprintf(`import subprocess, sys
subprocess.Popen(
    [sys.executable, %q],
    stdin=sys.stdin, stdout=sys.stdout, stderr=sys.stderr,
    close_fds=True, start_new_session=True,
)
sys.exit(0)
`, childScript)
	if err := os.WriteFile(launcherPy, []byte(launcherCode), 0o644); err != nil {
		t.Fatal(err)
	}
	launcherBin := filepath.Join(dir, "launcher.sh")
	if err := os.WriteFile(launcherBin, []byte(fmt.Sprintf("#!/bin/sh\nexec '%s' '%s'\n", pyBin, launcherPy)), 0o755); err != nil {
		t.Fatal(err)
	}

	var refReleased atomic.Bool
	var childAliveAtRelease atomic.Bool
	var childPID string
	sess := NewSession(SessionOptions{
		Root:       dir,
		Spec:       ServerSpec{ID: "jdtls", Name: "jdtls", Languages: []string{"java"}},
		Executable: launcherBin,
		Trusted:    func() bool { return true },
		AcquireResources: func() func() {
			return func() {
				if childPID != "" && exec.Command("kill", "-0", childPID).Run() == nil {
					childAliveAtRelease.Store(true)
				}
				refReleased.Store(true)
			}
		},
	})

	if _, err := sess.EnsureStarted(context.Background()); err != nil {
		t.Fatalf("EnsureStarted failed: %v", err)
	}
	b, err := os.ReadFile(childPIDFile)
	if err != nil {
		t.Fatalf("child pid file missing: %v", err)
	}
	childPID = strings.TrimSpace(string(b))
	t.Cleanup(func() { _ = exec.Command("kill", "-9", childPID).Run() })

	done := sess.RevokeTrustAsync()
	select {
	case <-done:
	case <-time.After(6 * time.Second):
		t.Fatal("RevokeTrustAsync did not complete")
	}
	if !refReleased.Load() {
		t.Fatal("expected shared ref released after exec'd sleep child exited")
	}
	if childAliveAtRelease.Load() {
		t.Fatalf("shared ref was released prematurely while exec'd %s pid=%s was still alive!", sleepBin, childPID)
	}
	if exec.Command("kill", "-0", childPID).Run() == nil {
		t.Fatalf("exec'd %s child pid=%s survived RevokeTrustAsync!", sleepBin, childPID)
	}
}
