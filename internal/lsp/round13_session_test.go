package lsp

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
)

// TestRound13P1_01StalePreForkSnapshotHoldsSharedRefOnStopAndRevoke verifies P1-01
// end-to-end on Session (Stop and Revoke): pausing an early pre-fork snapshot
// while the launcher forks a detached setsid+close_fds child that reads
// initialize, closes stdio, and execs /bin/sleep, then releasing the stale
// snapshot MUST NOT erase the tracked descendant or release the shared ref while
// /bin/sleep is still alive!
func TestRound13P1_01StalePreForkSnapshotHoldsSharedRefOnStopAndRevoke(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix stale-snapshot setsid+exec(/bin/sleep) session test")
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
			goForkFile := filepath.Join(dir, "go-fork")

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
			launcherCode := fmt.Sprintf(`import os, subprocess, sys, time
deadline = time.time() + 10.0
while not os.path.exists(%q) and time.time() < deadline:
    time.sleep(0.015)
subprocess.Popen(
    [sys.executable, %q],
    stdin=sys.stdin, stdout=sys.stdout, stderr=sys.stderr,
    close_fds=True, start_new_session=True,
)
sys.exit(0)
`, goForkFile, childScript)
			if err := os.WriteFile(launcherPy, []byte(launcherCode), 0o644); err != nil {
				t.Fatal(err)
			}
			launcherBin := filepath.Join(dir, "launcher.sh")
			if err := os.WriteFile(launcherBin, []byte(fmt.Sprintf("#!/bin/sh\nexec '%s' '%s'\n", pyBin, launcherPy)), 0o755); err != nil {
				t.Fatal(err)
			}

			// Pause the FIRST pre-fork proc table scan while allowing later scans through!
			staleEntered := make(chan struct{})
			releaseStale := make(chan struct{})
			var enumCalls atomic.Int32
			restore := procutil.SetProcTableEnumHookForTest(func(ctx context.Context) error {
				if enumCalls.Add(1) == 1 {
					close(staleEntered)
					<-releaseStale
				}
				return nil
			})
			defer restore()

			var refReleased atomic.Bool
			var aliveAtRelease atomic.Bool
			var pidMu sync.Mutex
			var childPID string
			getChildPID := func() string {
				pidMu.Lock()
				defer pidMu.Unlock()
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
						if p := getChildPID(); p != "" && exec.Command("kill", "-0", p).Run() == nil {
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

			select {
			case <-staleEntered:
			case <-time.After(3 * time.Second):
				t.Fatal("first pre-fork snapshot never entered")
			}

			// Now let launcher fork detached child -> reads initialize -> closes stdio -> exec /bin/sleep!
			if err := os.WriteFile(goForkFile, []byte("go"), 0o600); err != nil {
				t.Fatal(err)
			}
			deadline := time.Now().Add(5 * time.Second)
			for time.Now().Before(deadline) {
				if _, err := os.Stat(initSeenFile); err == nil && getChildPID() != "" {
					break
				}
				time.Sleep(15 * time.Millisecond)
			}
			pid := getChildPID()
			if pid == "" {
				t.Fatal("child PID missing")
			}
			t.Cleanup(func() { _ = exec.Command("kill", "-9", pid).Run() })

			// Let child finish exec(/bin/sleep), then release the STALE pre-fork snapshot right before Stop/Revoke!
			time.Sleep(120 * time.Millisecond)
			close(releaseStale)
			time.Sleep(40 * time.Millisecond)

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
				t.Fatalf("%s: expected ref released after exit", mode)
			}
			if aliveAtRelease.Load() {
				t.Fatalf("%s: shared ref released prematurely while exec'd %s pid=%s was still alive!", mode, sleepBin, pid)
			}
			if exec.Command("kill", "-0", pid).Run() == nil {
				t.Fatalf("%s: exec'd %s pid=%s survived teardown!", mode, sleepBin, pid)
			}
		})
	}
}

// TestRound13P1_02BlockedWriteCloseAndStopNeverDeadlock verifies P1-02:
//
//	(a) Conn.Close() MUST NOT wait on writeMu when a blocked Write() holds writeMu
//	    (net.Pipe with peer stopped reading -> Close() returns in milliseconds
//	    without closing peer!).
//	(b) Session.StopAsync(canceledCtx) while a client Write() is blocked holding
//	    writeMu MUST interrupt transport promptly and release refs (refs == 0)!
func TestRound13P1_02BlockedWriteCloseAndStopNeverDeadlock(t *testing.T) {
	t.Run("blocked-close", func(t *testing.T) {
		clientEnd, peerEnd := net.Pipe()
		defer peerEnd.Close()

		conn := NewConn(clientEnd, nil)
		// Start a Notify that blocks synchronously inside net.Pipe Write() holding writeMu!
		writeDone := make(chan error, 1)
		go func() {
			writeDone <- conn.Notify(context.Background(), "window/logMessage", map[string]any{
				"message": strings.Repeat("x", 128*1024),
			})
		}()
		// Give Notify goroutine a moment to enter c.stream.Write under writeMu.
		time.Sleep(40 * time.Millisecond)

		start := time.Now()
		_ = conn.Close()
		elapsed := time.Since(start)
		if elapsed > 150*time.Millisecond {
			t.Fatalf("Conn.Close() blocked on writeMu for %v (want <150ms)!", elapsed)
		}
		select {
		case err := <-writeDone:
			if err == nil {
				t.Fatal("expected blocked Notify to return error after Close")
			}
		case <-time.After(2 * time.Second):
			t.Fatal("blocked Notify did not unblock after Conn.Close()")
		}
	})

	t.Run("blocked-stop", func(t *testing.T) {
		clientEnd, peerEnd := net.Pipe()
		defer peerEnd.Close()

		var refCount atomic.Int32
		stopReading := make(chan struct{})
		peerLoopDone := make(chan struct{})
		go func() {
			defer close(peerLoopDone)
			br := bufio.NewReader(peerEnd)
			for {
				msg, err := readLSPMessage(br)
				if err != nil {
					return
				}
				if method, _ := msg["method"].(string); method == "initialize" {
					_ = writeLSPMessage(peerEnd, map[string]any{
						"jsonrpc": "2.0",
						"id":      msg["id"],
						"result":  map[string]any{"capabilities": map[string]any{}},
					})
				} else if method == "initialized" {
					// Stop reading from peerEnd so the next client Write blocks on net.Pipe!
					close(stopReading)
					return
				}
			}
		}()

		sess := NewSession(SessionOptions{
			Root:    t.TempDir(),
			Spec:    ServerSpec{ID: "ruff", Name: "Ruff", Languages: []string{"python"}},
			Trusted: func() bool { return true },
			AcquireResources: func() func() {
				refCount.Add(1)
				return func() { refCount.Add(-1) }
			},
			StreamOpener: func(ctx context.Context) (io.ReadWriteCloser, func(), error) {
				return clientEnd, func() { _ = clientEnd.Close() }, nil
			},
		})

		client, err := sess.EnsureStarted(context.Background())
		if err != nil {
			t.Fatalf("EnsureStarted: %v", err)
		}
		<-stopReading

		// Block a write inside clientEnd.Write() holding Conn.writeMu!
		writeDone := make(chan error, 1)
		go func() {
			writeDone <- client.DidOpen(context.Background(), "file:///tmp/big.py", "python", 1, strings.Repeat("a", 128*1024))
		}()
		time.Sleep(40 * time.Millisecond)

		canceledCtx, cancel := context.WithCancel(context.Background())
		cancel()

		start := time.Now()
		stopDone := sess.StopAsync(canceledCtx)
		select {
		case <-stopDone:
		case <-time.After(500 * time.Millisecond):
			t.Fatal("StopAsync deadlocked/hung on blocked Write holding writeMu!")
		}
		if elapsed := time.Since(start); elapsed > 250*time.Millisecond {
			t.Fatalf("StopAsync with canceled ctx took %v (want <250ms)", elapsed)
		}
		if got := refCount.Load(); got != 0 {
			t.Fatalf("refCount after blocked StopAsync = %d, want 0", got)
		}
		select {
		case <-writeDone:
		case <-time.After(2 * time.Second):
			t.Fatal("blocked DidOpen did not unblock after StopAsync")
		}
		<-peerLoopDone
	})
}

// TestRound13P2_03TrustedFalsePostPublishCleansUpAndRetrustStartsFreshClient verifies P2-03:
// If Trusted() alone flips false after publishing s.client (during post-publish
// snapshot, without a synchronous Stop call), startGeneration MUST detach s.client,
// close the transport, release shared refs (refs == 0), set state=StateStopped,
// and return ErrServerStopped so re-trusting starts a brand-new healthy client!
func TestRound13P2_03TrustedFalsePostPublishCleansUpAndRetrustStartsFreshClient(t *testing.T) {
	var trusted atomic.Bool
	trusted.Store(true)

	var refCount atomic.Int32
	var startNum atomic.Int32
	snapEntered := make(chan struct{})
	releaseSnap := make(chan struct{})

	var sess *Session
	sess = NewSession(SessionOptions{
		Root:    t.TempDir(),
		Spec:    ServerSpec{ID: "ruff", Name: "Ruff", Languages: []string{"python"}},
		Trusted: func() bool { return trusted.Load() },
		AcquireResources: func() func() {
			refCount.Add(1)
			return func() { refCount.Add(-1) }
		},
		StreamOpener: func(ctx context.Context) (io.ReadWriteCloser, func(), error) {
			myGen := startNum.Add(1)
			if myGen == 1 {
				sess.mu.Lock()
				sess.snapshotProc = func() {
					close(snapEntered)
					<-releaseSnap
				}
				sess.mu.Unlock()
			}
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

	type startRes struct {
		c   *Client
		err error
	}
	res1Ch := make(chan startRes, 1)
	go func() {
		c, err := sess.EnsureStarted(context.Background())
		res1Ch <- startRes{c, err}
	}()

	select {
	case <-snapEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("post-publish snapshot hook never entered")
	}

	// Flip Trusted() alone to false (NO synchronous Stop call!), then resume snapshot!
	trusted.Store(false)
	close(releaseSnap)

	res1 := <-res1Ch
	if !errors.Is(res1.err, ErrServerStopped) || res1.c != nil {
		t.Fatalf("gen-1 EnsureStarted after Trusted() flipped false = (%v, %v), want (nil, ErrServerStopped)", res1.c, res1.err)
	}
	if got := refCount.Load(); got != 0 {
		t.Fatalf("refCount leaked after Trusted() flipped false post-publish: got %d, want 0", got)
	}
	if st, _ := sess.State(); st != StateStopped {
		t.Fatalf("session state after Trusted() flipped false = %v, want StateStopped", st)
	}

	// Now re-trust -> EnsureStarted MUST start a brand-new healthy gen-2 client (NOT return stale disconnected gen-1 client)!
	trusted.Store(true)
	c2, err := sess.EnsureStarted(context.Background())
	if err != nil || c2 == nil {
		t.Fatalf("re-trust EnsureStarted failed: (%v, %v)", c2, err)
	}
	if startNum.Load() != 2 {
		t.Fatalf("expected fresh gen-2 client after re-trust, got startNum=%d", startNum.Load())
	}
	select {
	case <-c2.Done():
		t.Fatal("re-trust returned a disconnected client!")
	default:
	}
}
