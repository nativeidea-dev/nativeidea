package lsp

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TestRound10P1_03DelayedLauncherCloseFDsDetachedChildHoldsRefUntilExit verifies P1-03:
// When a launcher sleeps 450ms (past early startup snapshots), spawns a
// detached-session (`start_new_session=True`) child with `close_fds=True` (NO
// inherited sentinel FD!) and exits, the unique per-session env marker
// (`NATIVEIDEA_TOOL_SESSION_ID`) keeps that child bound to the session so
// Stop/RevokeTrust terminates/tracks it and NEVER releases the shared ref while
// the detached child is alive!
func TestRound10P1_03DelayedLauncherCloseFDsDetachedChildHoldsRefUntilExit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix setsid + close_fds=True launcher test")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required")
	}

	dir := t.TempDir()
	childPIDFile := filepath.Join(dir, "closefds-child.pid")
	childCode := fmt.Sprintf(`import json, os, sys, time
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
        # Close stdio immediately while staying alive for 5s if not killed!
        for fd in (0, 1, 2):
            try: os.close(fd)
            except OSError: pass
        time.sleep(5.0)
        break
`, childPIDFile)
	childScript := filepath.Join(dir, "child.py")
	if err := os.WriteFile(childScript, []byte(childCode), 0o644); err != nil {
		t.Fatal(err)
	}

	// Launcher sleeps 450ms (past early 40ms/150ms snapshots!), spawns detached
	// child with close_fds=True (dropping sentinel FD 3!) inheriting ONLY stdio,
	// then launcher exits immediately!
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
	sess := NewSession(SessionOptions{
		Root:       dir,
		Spec:       ServerSpec{ID: "jdtls", Name: "jdtls", Languages: []string{"java"}},
		Executable: launcherBin,
		Trusted:    func() bool { return true },
		AcquireResources: func() func() {
			return func() { refReleased.Store(true) }
		},
	})

	if _, err := sess.EnsureStarted(context.Background()); err != nil {
		t.Fatalf("EnsureStarted failed: %v", err)
	}
	b, err := os.ReadFile(childPIDFile)
	if err != nil {
		t.Fatalf("child pid file missing: %v", err)
	}
	childPID := strings.TrimSpace(string(b))
	t.Cleanup(func() { _ = exec.Command("kill", "-9", childPID).Run() })

	// Revoke trust: child closes stdio on shutdown, launcher already exited,
	// NO sentinel FD was inherited -> session token MUST still find & kill child
	// and hold ref until child PID is dead!
	done := sess.RevokeTrustAsync()
	select {
	case <-done:
	case <-time.After(6 * time.Second):
		t.Fatal("RevokeTrustAsync did not complete")
	}
	if !refReleased.Load() {
		t.Fatal("expected shared ref released after token-tracked child exited")
	}
	if exec.Command("kill", "-0", childPID).Run() == nil {
		t.Fatalf("detached close_fds=True child pid=%s survived session-token teardown!", childPID)
	}
}

// TestRound10P1_04StopAsyncDuringOpenerWaitsForChildExitAndRefRelease verifies P1-04:
// Calling StopAsync / RevokeTrustAsync while a child process is live inside
// StreamOpener (before opener returns) MUST NOT close realDone prematurely while
// child is still alive and refcount == 1; realDone closes ONLY AFTER child exits
// and refcount == 0.
func TestRound10P1_04StopAsyncDuringOpenerWaitsForChildExitAndRefRelease(t *testing.T) {
	openerEntered := make(chan struct{})
	allowChildExit := make(chan struct{})
	var refCount atomic.Int32
	var childAlive atomic.Bool

	sess := NewSession(SessionOptions{
		Root:    t.TempDir(),
		Spec:    ServerSpec{ID: "jdtls", Name: "jdtls", Languages: []string{"java"}},
		Trusted: func() bool { return true },
		AcquireResources: func() func() {
			refCount.Add(1)
			return func() { refCount.Add(-1) }
		},
		StreamOpener: func(ctx context.Context) (io.ReadWriteCloser, func(), error) {
			childAlive.Store(true)
			close(openerEntered)
			// Simulate child living inside opener until allowChildExit!
			<-allowChildExit
			pr, pw := io.Pipe()
			_, peerW := io.Pipe()
			cleanup := func() {
				_ = pw.Close()
				_ = pr.Close()
				_ = peerW.Close()
				childAlive.Store(false)
			}
			return struct {
				io.Reader
				io.WriteCloser
			}{Reader: pr, WriteCloser: peerW}, cleanup, nil
		},
	})

	startDone := make(chan error, 1)
	go func() {
		_, err := sess.EnsureStarted(context.Background())
		startDone <- err
	}()
	<-openerEntered

	// Call StopAsync while blocked inside opener with live child & refCount == 1!
	realDone := sess.StopAsync(context.Background())

	time.Sleep(100 * time.Millisecond)
	select {
	case <-realDone:
		t.Fatalf("StopAsync closed realDone prematurely while opener/child still alive (childAlive=%v refCount=%d)!", childAlive.Load(), refCount.Load())
	default:
	}
	if refCount.Load() != 1 {
		t.Fatalf("expected refCount=1 while child alive inside opener, got %d", refCount.Load())
	}

	// Now allow child to exit -> realDone closes with childAlive==false & refCount==0!
	close(allowChildExit)
	select {
	case <-realDone:
	case <-time.After(5 * time.Second):
		t.Fatal("realDone did not close after opener unwound and child exited")
	}
	if childAlive.Load() || refCount.Load() != 0 {
		t.Fatalf("expected childAlive=false and refCount=0 when realDone closed, got childAlive=%v refCount=%d", childAlive.Load(), refCount.Load())
	}
	<-startDone
}

// TestRound10P2_07StoppedLoadingSessionNotRestartedByPreStopDocumentTask verifies P2-07:
// Calling Stop directly on a loading Session prevents a pre-Stop queued
// Router.DidOpenServer / DidChangeServer task from restarting that stopped
// Session and re-acquiring its v1 tool ref.
func TestRound10P2_07StoppedLoadingSessionNotRestartedByPreStopDocumentTask(t *testing.T) {
	var openerCalls atomic.Int32
	var refAcquires atomic.Int32
	firstEntered := make(chan struct{})
	releaseFirst := make(chan struct{})

	router := NewRouter(nil)
	sess := NewSession(SessionOptions{
		Root:    t.TempDir(),
		Spec:    ServerSpec{ID: "ruff", Name: "Ruff", Languages: []string{"python"}},
		Trusted: func() bool { return true },
		AcquireResources: func() func() {
			refAcquires.Add(1)
			return func() {}
		},
		StreamOpener: func(ctx context.Context) (io.ReadWriteCloser, func(), error) {
			n := openerCalls.Add(1)
			if n == 1 {
				close(firstEntered)
				<-releaseFirst
				return nil, nil, context.Canceled
			}
			pr, pw := io.Pipe()
			_, peerW := io.Pipe()
			return struct {
				io.Reader
				io.WriteCloser
			}{Reader: pr, WriteCloser: peerW}, func() { _ = pw.Close(); _ = pr.Close(); _ = peerW.Close() }, nil
		},
	})
	router.AddSession(sess)
	uri := "file:///tmp/app.py"
	router.SetDocumentServersVersioned(uri, []string{"ruff"})

	go func() { _, _ = sess.EnsureStarted(context.Background()) }()
	<-firstEntered

	// Stop the loading Session directly!
	stopDone := sess.StopAsync(context.Background())
	close(releaseFirst)
	<-stopDone

	// A pre-Stop queued DidOpenServer / DidChangeServer MUST NOT restart sess or re-acquire ref!
	if err := router.DidOpenServer(context.Background(), uri, "python", 1, "x = 1\n", "ruff"); err == nil {
		t.Fatal("expected ErrServerStopped when calling DidOpenServer on intentionally stopped Session")
	}
	if err := router.DidChangeServer(context.Background(), uri, "python", 2, "x = 2\n", "ruff"); err == nil {
		t.Fatal("expected ErrServerStopped when calling DidChangeServer on intentionally stopped Session")
	}
	if openerCalls.Load() != 1 || refAcquires.Load() != 1 {
		t.Fatalf("stopped Session was restarted by document RPC! openerCalls=%d refAcquires=%d, want 1/1", openerCalls.Load(), refAcquires.Load())
	}
}
