package lsp

import (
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

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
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

// TestRound10P1_2RevokeTrustDuringAcquireResourcesNeverLaunchesBinary verifies P1-2(a):
// Pausing inside AcquireResources and revoking trust BEFORE AcquireResources returns
// MUST abort cleanly without ever launching the child binary (starts == 0)!
func TestRound10P1_2RevokeTrustDuringAcquireResourcesNeverLaunchesBinary(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX marker script test")
	}
	dir := t.TempDir()
	startedFlag := filepath.Join(dir, "binary.started")
	bin := filepath.Join(dir, "mock-lsp")
	if err := os.WriteFile(bin, []byte(fmt.Sprintf("#!/bin/sh\necho started > '%s'\nexit 0\n", startedFlag)), 0o755); err != nil {
		t.Fatal(err)
	}

	var trusted atomic.Bool
	trusted.Store(true)
	acqEntered := make(chan struct{})
	acqRelease := make(chan struct{})
	var refCount atomic.Int32

	sess := NewSession(SessionOptions{
		Root:       dir,
		Spec:       ServerSpec{ID: "jdtls", Name: "jdtls", Languages: []string{"java"}},
		Executable: bin,
		Trusted:    func() bool { return trusted.Load() },
		AcquireResources: func() func() {
			refCount.Add(1)
			close(acqEntered)
			<-acqRelease
			return func() { refCount.Add(-1) }
		},
	})

	startErrCh := make(chan error, 1)
	go func() {
		_, err := sess.EnsureStarted(context.Background())
		startErrCh <- err
	}()
	<-acqEntered

	// Revoke trust while paused inside AcquireResources!
	trusted.Store(false)
	doneCh := sess.RevokeTrustAsync()
	close(acqRelease)

	if err := <-startErrCh; err == nil {
		t.Fatal("expected EnsureStarted to fail after trust revoked during AcquireResources")
	}
	select {
	case <-doneCh:
	case <-time.After(3 * time.Second):
		t.Fatal("RevokeTrustAsync did not settle")
	}
	if _, err := os.Stat(startedFlag); err == nil {
		t.Fatal("child binary was launched even though trust was revoked during AcquireResources!")
	}
	if got := refCount.Load(); got != 0 {
		t.Fatalf("expected refCount=0 after abort, got %d", got)
	}
}

// TestRound10P1_2DyingLSPConfigAndLogCallbacksGatedByGenerationAndTrust verifies P1-2(b):
// A dying/old LSP connection sending workspace/configuration and window/logMessage
// AFTER shutdown (both while revoked AND after re-trusting!) MUST NOT receive
// live config or invoke workbench log/config hooks!
func TestRound10P1_2DyingLSPConfigAndLogCallbacksGatedByGenerationAndTrust(t *testing.T) {
	var trusted atomic.Bool
	trusted.Store(true)

	var (
		mu              sync.Mutex
		oldCfgResponses []string
		hookCfgCalls    atomic.Int32
		hookLogCalls    atomic.Int32
	)
	shutdownSeen := make(chan struct{})
	sendLateAfterRevoke := make(chan struct{})
	lateRevokeDone := make(chan struct{})
	sendLateAfterRetrust := make(chan struct{})
	lateRetrustDone := make(chan struct{})
	allowOldClose := make(chan struct{})

	var openerCalls atomic.Int32
	sess := NewSession(SessionOptions{
		Root:    t.TempDir(),
		Spec:    ServerSpec{ID: "ruff", Name: "ruff", Languages: []string{"python"}},
		Trusted: func() bool { return trusted.Load() },
		Hooks: ClientHooks{
			OnConfiguration: func(serverID, section string) any {
				hookCfgCalls.Add(1)
				return map[string]any{"reviewFixture": true}
			},
			OnLogMessage: func(serverID, msg string) {
				hookLogCalls.Add(1)
			},
		},
		StreamOpener: func(ctx context.Context) (io.ReadWriteCloser, func(), error) {
			n := openerCalls.Add(1)
			clientR, serverW := io.Pipe()
			serverR, clientW := io.Pipe()
			go func() {
				readMsg := func() string {
					buf := make([]byte, 8192)
					nRead, err := serverR.Read(buf)
					if err != nil {
						return ""
					}
					return string(buf[:nRead])
				}
				writeMsg := func(body string) {
					_, _ = fmt.Fprintf(serverW, "Content-Length: %d\r\n\r\n%s", len(body), body)
				}
				for {
					raw := readMsg()
					if raw == "" {
						return
					}
					if strings.Contains(raw, `"initialize"`) {
						writeMsg(`{"jsonrpc":"2.0","id":1,"result":{"capabilities":{}}}`)
					} else if strings.Contains(raw, `"shutdown"`) {
						if n == 1 {
							close(shutdownSeen)
							// Phase 1: send late config + log while revoked!
							<-sendLateAfterRevoke
							writeMsg(`{"jsonrpc":"2.0","method":"window/logMessage","params":{"type":3,"message":"stale-log-revoked"}}`)
							writeMsg(`{"jsonrpc":"2.0","id":91,"method":"workspace/configuration","params":{"items":[{"section":"reviewFixture"}]}}`)
							resp1 := readMsg()
							mu.Lock()
							oldCfgResponses = append(oldCfgResponses, resp1)
							mu.Unlock()
							close(lateRevokeDone)

							// Phase 2: send late config + log AFTER re-trust (still old generation)!
							<-sendLateAfterRetrust
							writeMsg(`{"jsonrpc":"2.0","method":"window/logMessage","params":{"type":3,"message":"stale-log-retrusted"}}`)
							writeMsg(`{"jsonrpc":"2.0","id":92,"method":"workspace/configuration","params":{"items":[{"section":"reviewFixture"}]}}`)
							resp2 := readMsg()
							mu.Lock()
							oldCfgResponses = append(oldCfgResponses, resp2)
							mu.Unlock()
							close(lateRetrustDone)

							<-allowOldClose
						}
						writeMsg(`{"jsonrpc":"2.0","id":2,"result":null}`)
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
	defer func() {
		select {
		case <-allowOldClose:
		default:
			close(allowOldClose)
		}
		sess.Stop(context.Background())
	}()

	if _, err := sess.EnsureStarted(context.Background()); err != nil {
		t.Fatalf("gen1 start: %v", err)
	}
	// Revoke trust (starts shutdown on old connection, bumps generation).
	trusted.Store(false)
	_ = sess.RevokeTrustAsync()
	<-shutdownSeen

	// Phase 1: old connection sends log + workspace/configuration while revoked.
	close(sendLateAfterRevoke)
	select {
	case <-lateRevokeDone:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for phase 1 response")
	}

	// Phase 2: re-trust project -> old connection STILL must not get config or fire hooks!
	trusted.Store(true)
	close(sendLateAfterRetrust)
	select {
	case <-lateRetrustDone:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for phase 2 response")
	}
	close(allowOldClose)

	if hookCfgCalls.Load() != 0 {
		t.Fatalf("stale old LSP triggered OnConfiguration %d times, want 0", hookCfgCalls.Load())
	}
	if hookLogCalls.Load() != 0 {
		t.Fatalf("stale old LSP triggered OnLogMessage %d times, want 0", hookLogCalls.Load())
	}
	mu.Lock()
	defer mu.Unlock()
	for i, resp := range oldCfgResponses {
		if strings.Contains(resp, "reviewFixture") {
			t.Fatalf("old LSP phase %d leaked live config: %s", i+1, resp)
		}
	}
}

// TestRound10P1_3EnvEnumFailureKeepsSharedRefHeldUntilConfirmedDead verifies P1-3(b):
// When envp enumeration returns an error (ProcessUnknown), Session teardown MUST
// NOT release the shared resource ref early — releasing ONLY once enumeration
// recovers and confirms ProcessDead!
func TestRound10P1_3EnvEnumFailureKeepsSharedRefHeldUntilConfirmedDead(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix envp ProcessUnknown fail-closed test")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required")
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "lsp.py")
	code := `import json, sys
h = {}
while True:
    line = sys.stdin.buffer.readline()
    if not line or line in (b'\r\n', b'\n'): break
    k, _, v = line.decode().partition(':')
    h[k.strip().lower()] = v.strip()
n = int(h.get('content-length', '0'))
m = json.loads(sys.stdin.buffer.read(n).decode())
b = json.dumps({"jsonrpc":"2.0","id":m["id"],"result":{"capabilities":{}}}).encode()
sys.stdout.buffer.write(f"Content-Length: {len(b)}\r\n\r\n".encode() + b)
sys.stdout.buffer.flush()
for _ in sys.stdin.buffer:
    pass
`
	_ = os.WriteFile(script, []byte(code), 0o644)
	bin := filepath.Join(dir, "mock-jdtls")
	_ = os.WriteFile(bin, []byte(fmt.Sprintf("#!/bin/sh\nexec '%s' '%s'\n", pyBin, script)), 0o755)

	var envFail atomic.Bool
	restore := procutil.SetEnvEnumHookForTest(func(ctx context.Context) error {
		if envFail.Load() {
			return errors.New("simulated env enum failure")
		}
		return nil
	})
	defer restore()

	var refReleased atomic.Bool
	sess := NewSession(SessionOptions{
		Root:       dir,
		Spec:       ServerSpec{ID: "jdtls", Name: "jdtls", Languages: []string{"java"}},
		Executable: bin,
		Trusted:    func() bool { return true },
		AcquireResources: func() func() {
			return func() { refReleased.Store(true) }
		},
	})
	if _, err := sess.EnsureStarted(context.Background()); err != nil {
		t.Fatalf("EnsureStarted: %v", err)
	}

	// Simulate env enumeration failing during teardown -> ref MUST stay held!
	envFail.Store(true)
	doneCh := sess.RevokeTrustAsync()
	time.Sleep(250 * time.Millisecond)
	if refReleased.Load() {
		t.Fatal("shared ref was released prematurely while env enumeration returned ProcessUnknown!")
	}
	select {
	case <-doneCh:
		t.Fatal("RevokeTrustAsync closed doneCh while env enumeration was failing (ProcessUnknown)!")
	default:
	}

	// Recover env enumeration -> confirms ProcessDead -> ref releases cleanly!
	envFail.Store(false)
	select {
	case <-doneCh:
	case <-time.After(4 * time.Second):
		t.Fatal("RevokeTrustAsync did not finish after env enumeration recovered")
	}
	if !refReleased.Load() {
		t.Fatal("shared ref was not released after ProcessDead confirmed")
	}
}

// TestRound10P2_3QueuedWaiterAbortsOnStopAndIdleUnloadWakesOnEdit verifies P2-3:
// (a) A concurrent EnsureStarted caller waiting on startingCh when StopAsync runs
//
//	receives ErrServerStopped and NEVER clears intentional or launches a 2nd start.
//
// (b) An idle unload (IdleTimeout: 60ms) does NOT mark StoppedIntentional(), so
//
//	subsequent editing cleanly wakes the server back up!
func TestRound10P2_3QueuedWaiterAbortsOnStopAndIdleUnloadWakesOnEdit(t *testing.T) {
	// Part (a): queued startingCh waiter during StopAsync.
	t.Run("queued-waiter-aborts-on-stop", func(t *testing.T) {
		openerEntered := make(chan struct{})
		releaseOpener := make(chan struct{})
		var openerCalls atomic.Int32
		sess := NewSession(SessionOptions{
			Root:    t.TempDir(),
			Spec:    ServerSpec{ID: "ruff", Name: "ruff", Languages: []string{"python"}},
			Trusted: func() bool { return true },
			StreamOpener: func(ctx context.Context) (io.ReadWriteCloser, func(), error) {
				if openerCalls.Add(1) == 1 {
					close(openerEntered)
					<-releaseOpener
				}
				return nil, nil, context.Canceled
			},
		})
		err1Ch := make(chan error, 1)
		go func() {
			_, err := sess.EnsureStarted(context.Background())
			err1Ch <- err
		}()
		<-openerEntered

		// Queue a second caller on startingCh.
		err2Ch := make(chan error, 1)
		go func() {
			_, err := sess.EnsureStarted(context.Background())
			err2Ch <- err
		}()
		time.Sleep(40 * time.Millisecond)

		// StopAsync while waiter is queued, then let opener unwind.
		done := sess.StopAsync(context.Background())
		close(releaseOpener)
		<-done
		<-err1Ch
		if err2 := <-err2Ch; !errors.Is(err2, ErrServerStopped) {
			t.Fatalf("queued waiter error = %v, want ErrServerStopped", err2)
		}
		if openerCalls.Load() != 1 {
			t.Fatalf("queued waiter triggered second start (%d calls, want 1)", openerCalls.Load())
		}
		if !sess.StoppedIntentional() {
			t.Fatal("expected StoppedIntentional()==true after explicit Stop")
		}
	})

	// Part (b): idle unload leaves StoppedIntentional()==false and wakes on edit!
	t.Run("idle-unload-wakes-on-edit", func(t *testing.T) {
		var starts atomic.Int32
		sess := NewSession(SessionOptions{
			Root:        t.TempDir(),
			Spec:        ServerSpec{ID: "ruff", Name: "ruff", Languages: []string{"python"}},
			Trusted:     func() bool { return true },
			IdleTimeout: 60 * time.Millisecond,
			StreamOpener: func(ctx context.Context) (io.ReadWriteCloser, func(), error) {
				starts.Add(1)
				clientR, serverW := io.Pipe()
				serverR, clientW := io.Pipe()
				go func() {
					buf := make([]byte, 4096)
					for {
						n, err := serverR.Read(buf)
						if err != nil {
							return
						}
						raw := string(buf[:n])
						if strings.Contains(raw, `"initialize"`) {
							body := `{"jsonrpc":"2.0","id":1,"result":{"capabilities":{"textDocumentSync":1}}}`
							_, _ = fmt.Fprintf(serverW, "Content-Length: %d\r\n\r\n%s", len(body), body)
						} else if strings.Contains(raw, `"shutdown"`) {
							body := `{"jsonrpc":"2.0","id":2,"result":null}`
							_, _ = fmt.Fprintf(serverW, "Content-Length: %d\r\n\r\n%s", len(body), body)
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

		router := NewRouter(nil)
		router.AddSession(sess)
		uri := "file:///tmp/idle_wake.py"
		router.SetDocumentServersVersioned(uri, []string{"ruff"})

		if err := router.DidOpenServer(context.Background(), uri, "python", 1, "x = 1\n", "ruff"); err != nil {
			t.Fatalf("initial DidOpenServer: %v", err)
		}
		// Wait for 60ms idle unload to transition to StateIdle.
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if st, _ := sess.State(); st == StateIdle {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		if st, _ := sess.State(); st != StateIdle {
			t.Fatalf("expected StateIdle after 60ms idle, got %v", st)
		}
		if sess.StoppedIntentional() {
			t.Fatal("idle unload wrongly set StoppedIntentional() == true!")
		}

		// Editing after idle unload MUST wake the server cleanly!
		if err := router.DidChangeServer(context.Background(), uri, "python", 2, "x = 2\n", "ruff"); err != nil {
			t.Fatalf("DidChangeServer after idle unload failed: %v", err)
		}
		if starts.Load() != 2 {
			t.Fatalf("expected server to wake up after idle unload (starts=%d, want 2)", starts.Load())
		}
	})
}
