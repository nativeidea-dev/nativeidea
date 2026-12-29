package lsp

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// pausableJSONPayload blocks inside MarshalJSON (which runs BEFORE Conn.writeMu
// is acquired!) until releaseCh closes, replicating the exact P1-B race where
// encoding is in flight while trust is revoked, shutdown is written on the old
// connection, and gen 2 is re-trusted and running!
type pausableJSONPayload struct {
	entered chan struct{}
	once    *sync.Once
	release chan struct{}
	payload []byte
}

func (p *pausableJSONPayload) MarshalJSON() ([]byte, error) {
	if p.once != nil {
		p.once.Do(func() { close(p.entered) })
	}
	<-p.release
	return p.payload, nil
}

// TestRound12P1_BPausableEncoderNoConfigWriteAfterShutdown verifies P1-B:
// Pausing JSON encoding of BOTH workspace/didChangeConfiguration AND
// workspace/configuration reply (id 981) -> revoking trust & confirming old
// connection receives shutdown -> re-trusting & confirming gen 2 running ->
// unpausing encoding MUST result in ZERO config/reply bytes written onto the
// old connection after shutdown!
func TestRound12P1_BPausableEncoderNoConfigWriteAfterShutdown(t *testing.T) {
	var trusted atomic.Bool
	trusted.Store(true)

	initCfgEncodeEntered := make(chan struct{})
	var initCfgEncodeOnce sync.Once
	releaseInitCfgEncode := make(chan struct{})

	wsCfgEncodeEntered := make(chan struct{})
	var wsCfgEncodeOnce sync.Once
	releaseWsCfgEncode := make(chan struct{})

	gen1ShutdownSeen := make(chan struct{}, 1)
	gen2RunningSeen := make(chan struct{}, 1)

	var (
		mu                   sync.Mutex
		gen1GotShutdown      bool
		gen1PostShutdownMsgs []string
		startNum             atomic.Int32
	)

	sess := NewSession(SessionOptions{
		Root:    t.TempDir(),
		Spec:    ServerSpec{ID: "jdtls", Name: "jdtls", Languages: []string{"java"}},
		Trusted: func() bool { return trusted.Load() },
		InitialConfiguration: func() any {
			if startNum.Load() == 1 {
				return &pausableJSONPayload{
					entered: initCfgEncodeEntered,
					once:    &initCfgEncodeOnce,
					release: releaseInitCfgEncode,
					payload: []byte(`{"prior-fixture":true}`),
				}
			}
			return map[string]any{"gen2-fixture": true}
		},
		Hooks: ClientHooks{
			OnConfiguration: func(_ string, _ string) any {
				if startNum.Load() == 1 {
					return &pausableJSONPayload{
						entered: wsCfgEncodeEntered,
						once:    &wsCfgEncodeOnce,
						release: releaseWsCfgEncode,
						payload: []byte(`{"prior-fixture":true}`),
					}
				}
				return map[string]any{"gen2-fixture": true}
			},
		},
		OnStateChange: func(_ string, st SessionState, _ error) {
			if st == StateRunning && startNum.Load() == 2 {
				select {
				case gen2RunningSeen <- struct{}{}:
				default:
				}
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
					if myGen == 1 {
						mu.Lock()
						afterShut := gen1GotShutdown
						mu.Unlock()
						if afterShut && method != "exit" {
							mu.Lock()
							gen1PostShutdownMsgs = append(gen1PostShutdownMsgs, fmt.Sprintf("%v", msg))
							mu.Unlock()
						}
					}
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
						if myGen == 1 {
							mu.Lock()
							gen1GotShutdown = true
							mu.Unlock()
							select {
							case gen1ShutdownSeen <- struct{}{}:
							default:
							}
							// Keep shutdown reply pending until AFTER encoders unpause so the
							// old pipe stays open and any leaked post-shutdown write would
							// genuinely be read and caught!
							<-releaseInitCfgEncode
							time.Sleep(120 * time.Millisecond)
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

	// Wait until BOTH gen-1 encoders (didChangeConfiguration AND workspace/configuration id 981)
	// are paused mid-MarshalJSON (BEFORE acquiring Conn.writeMu!).
	select {
	case <-initCfgEncodeEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("gen-1 InitialConfiguration encoder never entered")
	}
	select {
	case <-wsCfgEncodeEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("gen-1 workspace/configuration encoder never entered")
	}

	// Revoke trust and confirm old gen-1 connection receives `shutdown`!
	trusted.Store(false)
	revokeDone := sess.RevokeTrustAsync()
	select {
	case <-gen1ShutdownSeen:
	case <-time.After(3 * time.Second):
		t.Fatal("gen-1 never received shutdown on revoke")
	}

	// Re-trust and confirm gen 2 reaches StateRunning!
	trusted.Store(true)
	if _, err := sess.EnsureStarted(context.Background()); err != nil {
		t.Fatalf("gen-2 EnsureStarted failed: %v", err)
	}
	select {
	case <-gen2RunningSeen:
	case <-time.After(3 * time.Second):
		t.Fatal("gen-2 never reached StateRunning")
	}

	// Unpause BOTH gen-1 encoders while old pipe is STILL open!
	close(releaseInitCfgEncode)
	close(releaseWsCfgEncode)
	<-revokeDone
	<-gen1Done

	mu.Lock()
	leaked := append([]string(nil), gen1PostShutdownMsgs...)
	mu.Unlock()
	if len(leaked) > 0 {
		t.Fatalf("old gen-1 connection received %d frame(s) AFTER shutdown: %v", len(leaked), leaked)
	}
}

// TestRound12P1_CDelayedLauncherExecSleepHoldsSharedRefUntilExit verifies P1-C
// (both Stop and Revoke, replicating TestElevenJavaSleepAtStop and hookless
// TestTwelveJavaDirectNoHook): a launcher sleeps 450ms, spawns a detached
// setsid+close_fds=True child and exits; the child reads initialize, closes
// stdio, and execs /bin/sleep 1.8. Both StopAsync and RevokeTrustAsync MUST
// keep the shared java-debug v1 ref held until /bin/sleep is actually dead!
func TestRound12P1_CDelayedLauncherExecSleepHoldsSharedRefUntilExit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix delayed setsid + close_fds + exec(/bin/sleep) session test")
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

	for _, mode := range []string{"stop", "revoke"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			childPIDFile := filepath.Join(dir, "child.pid")
			initSeenFile := filepath.Join(dir, "init-seen")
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
m = read_msg()
if m and m.get("method") == "initialize":
    open(%q, "w").write("1")
    for fd in (0, 1, 2):
        try: os.close(fd)
        except OSError: pass
    os.execv(%q, [%q, "1.8"])
`, childPIDFile, initSeenFile, sleepBin, sleepBin)
			childScript := filepath.Join(dir, "child.py")
			if err := os.WriteFile(childScript, []byte(childCode), 0o644); err != nil {
				t.Fatal(err)
			}
			launcherPy := filepath.Join(dir, "launcher.py")
			launcherCode := fmt.Sprintf(`import subprocess, sys, time
time.sleep(0.45)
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
			var aliveAtRelease atomic.Bool
			var childPIDMu sync.Mutex
			var childPID string
			getChildPID := func() string {
				childPIDMu.Lock()
				defer childPIDMu.Unlock()
				if childPID != "" {
					return childPID
				}
				if b, err := os.ReadFile(childPIDFile); err == nil {
					childPID = strings.TrimSpace(string(b))
				}
				return childPID
			}

			sess := NewSession(SessionOptions{
				Root:       dir,
				Spec:       ServerSpec{ID: "jdtls", Name: "jdtls", Languages: []string{"java"}},
				Executable: launcherBin,
				Trusted:    func() bool { return true },
				AcquireResources: func() func() {
					return func() {
						if pid := getChildPID(); pid != "" && exec.Command("kill", "-0", pid).Run() == nil {
							aliveAtRelease.Store(true)
						}
						refReleased.Store(true)
					}
				},
			})

			startDone := make(chan error, 1)
			go func() {
				_, err := sess.EnsureStarted(context.Background())
				startDone <- err
			}()

			// Wait until the delayed child has read initialize and is about to exec /bin/sleep!
			deadline := time.Now().Add(5 * time.Second)
			for time.Now().Before(deadline) {
				if _, err := os.Stat(initSeenFile); err == nil && getChildPID() != "" {
					break
				}
				time.Sleep(15 * time.Millisecond)
			}
			pid := getChildPID()
			if pid == "" {
				t.Fatal("delayed child never started/wrote PID")
			}
			t.Cleanup(func() { _ = exec.Command("kill", "-9", pid).Run() })
			// Let child complete os.execv("/bin/sleep", ...).
			time.Sleep(120 * time.Millisecond)

			var done <-chan struct{}
			if mode == "revoke" {
				done = sess.RevokeTrustAsync()
			} else {
				done = sess.StopAsync(context.Background())
			}
			select {
			case <-done:
			case <-time.After(6 * time.Second):
				t.Fatalf("%s did not complete", mode)
			}
			<-startDone

			if !refReleased.Load() {
				t.Fatalf("%s: expected shared ref to be released after exit", mode)
			}
			if aliveAtRelease.Load() {
				t.Fatalf("%s: shared ref was released prematurely while exec'd %s pid=%s was STILL ALIVE!", mode, sleepBin, pid)
			}
			if exec.Command("kill", "-0", pid).Run() == nil {
				t.Fatalf("%s: exec'd %s child pid=%s survived teardown!", mode, sleepBin, pid)
			}
		})
	}
}

// TestRound12P2_BStaleFinalizeGenAndInterruptedPostRunningSnapshot verifies P2-B:
//
//	(a) A paused gen-1 finalizeGen MUST NOT emit StateStopped over a newer gen-2 StateRunning.
//	(b) Stop/Revoke interrupting the post-running snapshot MUST prevent emitting
//	    stale StateRunning and MUST return ErrServerStopped (not oldClient, nil).
func TestRound12P2_BStaleFinalizeGenAndInterruptedPostRunningSnapshot(t *testing.T) {
	t.Run("paused-gen1-finalizeGen-does-not-clobber-gen2-running", func(t *testing.T) {
		acqEntered := make(chan struct{})
		releaseAcq := make(chan struct{})
		finEntered := make(chan struct{})
		releaseFin := make(chan struct{})
		var acqCalls atomic.Int32

		var mu sync.Mutex
		var transitions []SessionState

		sess := NewSession(SessionOptions{
			Root:    t.TempDir(),
			Spec:    ServerSpec{ID: "ruff", Name: "Ruff", Languages: []string{"python"}},
			Trusted: func() bool { return true },
			OnStateChange: func(_ string, st SessionState, _ error) {
				mu.Lock()
				transitions = append(transitions, st)
				mu.Unlock()
			},
			AcquireResources: func() func() {
				n := acqCalls.Add(1)
				if n == 1 {
					close(acqEntered)
					<-releaseAcq
					return func() {
						close(finEntered)
						<-releaseFin
					}
				}
				return func() {}
			},
			StreamOpener: func(ctx context.Context) (io.ReadWriteCloser, func(), error) {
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
						if method == "initialize" {
							_ = writeLSPMessage(serverW, map[string]any{
								"jsonrpc": "2.0",
								"id":      msg["id"],
								"result":  map[string]any{"capabilities": map[string]any{}},
							})
						} else if method == "shutdown" {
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
				}
				return struct {
					io.Reader
					io.WriteCloser
				}{Reader: clientR, WriteCloser: clientW}, cleanup, nil
			},
		})
		defer sess.Stop(context.Background())

		ctx1, cancel1 := context.WithCancel(context.Background())
		gen1Done := make(chan error, 1)
		go func() {
			_, err := sess.EnsureStarted(ctx1)
			gen1Done <- err
		}()
		<-acqEntered
		cancel1()
		close(releaseAcq)
		<-finEntered

		// While gen-1 is paused inside slow finalizeGen, start gen 2 -> StateRunning!
		if _, err := sess.EnsureStarted(context.Background()); err != nil {
			t.Fatalf("gen-2 EnsureStarted: %v", err)
		}
		mu.Lock()
		idxAfterGen2Running := len(transitions)
		mu.Unlock()

		// Release gen-1's slow finalizeGen!
		close(releaseFin)
		<-gen1Done
		time.Sleep(40 * time.Millisecond)

		if st, _ := sess.State(); st != StateRunning {
			t.Fatalf("internal state = %v, want StateRunning", st)
		}
		mu.Lock()
		tail := append([]SessionState(nil), transitions[idxAfterGen2Running:]...)
		mu.Unlock()
		for _, st := range tail {
			if st == StateStopped {
				t.Fatalf("paused gen-1 finalizeGen emitted stale StateStopped after gen-2 StateRunning: tail=%v", tail)
			}
		}
	})

	t.Run("stop-interrupting-post-running-snapshot-returns-ErrServerStopped", func(t *testing.T) {
		snapEntered := make(chan struct{})
		var snapOnce sync.Once
		releaseSnap := make(chan struct{})
		var runningCallbacks atomic.Int32

		var sess *Session
		sess = NewSession(SessionOptions{
			Root:    t.TempDir(),
			Spec:    ServerSpec{ID: "ruff", Name: "Ruff", Languages: []string{"python"}},
			Trusted: func() bool { return true },
			OnStateChange: func(_ string, st SessionState, _ error) {
				if st == StateRunning {
					runningCallbacks.Add(1)
				}
			},
			StreamOpener: func(ctx context.Context) (io.ReadWriteCloser, func(), error) {
				// Install a pausable snapshotProc right before initialize completes!
				sess.mu.Lock()
				sess.snapshotProc = func() {
					snapOnce.Do(func() { close(snapEntered) })
					<-releaseSnap
				}
				sess.mu.Unlock()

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
						if method == "initialize" {
							_ = writeLSPMessage(serverW, map[string]any{
								"jsonrpc": "2.0",
								"id":      msg["id"],
								"result":  map[string]any{"capabilities": map[string]any{}},
							})
						} else if method == "shutdown" {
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
				}
				return struct {
					io.Reader
					io.WriteCloser
				}{Reader: clientR, WriteCloser: clientW}, cleanup, nil
			},
		})

		type startRes struct {
			c   *Client
			err error
		}
		resCh := make(chan startRes, 1)
		go func() {
			c, err := sess.EnsureStarted(context.Background())
			resCh <- startRes{c, err}
		}()

		select {
		case <-snapEntered:
		case <-time.After(3 * time.Second):
			t.Fatal("post-running snapshot hook never entered")
		}

		// Interrupt with StopAsync while paused inside post-running snapshot!
		stopDone := sess.StopAsync(context.Background())
		close(releaseSnap)
		<-stopDone

		res := <-resCh
		if !errors.Is(res.err, ErrServerStopped) || res.c != nil {
			t.Fatalf("EnsureStarted after Stop during snapshot = (%v, %v), want (nil, ErrServerStopped)", res.c, res.err)
		}
		if got := runningCallbacks.Load(); got != 0 {
			t.Fatalf("interrupted start wrongly emitted %d StateRunning callback(s), want 0", got)
		}
	})
}
