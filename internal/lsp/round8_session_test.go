package lsp

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TestRound8P1_6DetachedSetsidChildHoldsSharedRefUntilExit verifies P1-6:
// On Unix, when a launcher spawns the actual language server in a NEW session
// (`os.setsid()`) while inheriting protocol stdout/stderr streams, killing the
// launcher's process group does NOT prematurely release the session's shared
// resource ref (e.g. java-debug v1) while the detached child is still alive!
// Only after the detached child actually exits does the shared ref release.
func TestRound8P1_6DetachedSetsidChildHoldsSharedRefUntilExit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix setsid detached grandchild test")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required")
	}

	dir := t.TempDir()
	childPIDFile := filepath.Join(dir, "detached.pid")
	releaseFile := filepath.Join(dir, "release.flag")

	// Child double-forks into a new session (reparenting to PID 1!) AND closes
	// stdin/stdout/stderr (FDs 0, 1, 2) while staying alive until release.flag!
	// Even with no PPID link and closed stdio, the inherited sentinel pipe (P1-D)
	// MUST keep the shared resource ref held until the detached child exits!
	childScript := filepath.Join(dir, "detached_child.py")
	childCode := fmt.Sprintf(`import os, sys, time
os.setsid()
pid = os.fork()
if pid > 0:
    os._exit(0)
os.setsid()
for fd in (0, 1, 2):
    try:
        os.close(fd)
    except OSError:
        pass
with open(%q, "w") as f:
    f.write(str(os.getpid()))
deadline = time.time() + 15.0
while time.time() < deadline and not os.path.exists(%q):
    time.sleep(0.05)
`, childPIDFile, releaseFile)
	if err := os.WriteFile(childScript, []byte(childCode), 0o644); err != nil {
		t.Fatal(err)
	}

	launcher := filepath.Join(dir, "launcher.sh")
	launcherCode := fmt.Sprintf("#!/bin/sh\nenv -u NATIVEIDEA_TOOL_SESSION_ID '%s' '%s' &\nwait\n", pyBin, childScript)
	if err := os.WriteFile(launcher, []byte(launcherCode), 0o755); err != nil {
		t.Fatal(err)
	}

	var refReleased atomic.Bool
	var aliveAtRelease atomic.Bool
	var childPIDAtomic atomic.Int64
	sess := NewSession(SessionOptions{
		Root:       dir,
		Spec:       ServerSpec{ID: "jdtls", Name: "jdtls", Languages: []string{"java"}},
		Executable: launcher,
		Trusted:    func() bool { return true },
		AcquireResources: func() func() {
			return func() {
				if p := childPIDAtomic.Load(); p > 0 && exec.Command("kill", "-0", strconv.FormatInt(p, 10)).Run() == nil {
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

	var childPID int
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(childPIDFile); err == nil && strings.TrimSpace(string(b)) != "" {
			if pid, convErr := strconv.Atoi(strings.TrimSpace(string(b))); convErr == nil && pid > 0 {
				childPID = pid
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	if childPID == 0 {
		t.Fatal("detached setsid child never started")
	}
	childPIDAtomic.Store(int64(childPID))
	t.Cleanup(func() {
		_ = os.WriteFile(releaseFile, []byte("go"), 0o644)
		_ = exec.Command("kill", "-9", strconv.Itoa(childPID)).Run()
	})

	// Stop with a short timeout while the detached setsid child is STILL ALIVE
	// holding inherited stdout/stderr protocol pipes open.
	stopCtx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()
	sess.Stop(stopCtx)

	// Either kqueue/token tracking already terminated the detached child (in which
	// case ref MUST NOT have been released while child was alive), OR if still alive
	// ref MUST remain held until it exits!
	time.Sleep(150 * time.Millisecond)
	if exec.Command("kill", "-0", strconv.Itoa(childPID)).Run() == nil {
		if refReleased.Load() {
			t.Fatalf("shared ref was released prematurely while detached setsid child pid=%d is still alive!", childPID)
		}
	}

	// Allow the detached child to exit if still alive -> shared ref MUST release cleanly!
	if err := os.WriteFile(releaseFile, []byte("exit"), 0o644); err != nil {
		t.Fatal(err)
	}
	relDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(relDeadline) && !refReleased.Load() {
		time.Sleep(20 * time.Millisecond)
	}
	if !refReleased.Load() {
		t.Fatal("shared ref did not release after detached setsid child exited")
	}
	if aliveAtRelease.Load() {
		t.Fatalf("shared ref was released while detached setsid child pid=%d was still alive!", childPID)
	}
	<-startDone
}

// TestRound8P2_4SlowCleanupDoesNotOverwriteNewerGenerationState verifies P2-4:
// When generation 1's initialization fails (or Stop times out) with slow
// cleanup, and generation 2 starts and becomes healthy (StateRunning) before
// generation 1's cleanup finishes, generation 1 MUST NOT overwrite generation
// 2's StateRunning with StateFailed or delayed StateStopped.
func TestRound8P2_4SlowCleanupDoesNotOverwriteNewerGenerationState(t *testing.T) {
	gen1CleanupEntered := make(chan struct{})
	allowGen1Cleanup := make(chan struct{})
	var openerCalls atomic.Int32
	var gen2Running atomic.Bool
	var badStateAfterGen2 atomic.Int32

	sess := NewSession(SessionOptions{
		Root:    t.TempDir(),
		Spec:    ServerSpec{ID: "mock-lsp", Name: "mock-lsp", Languages: []string{"java"}},
		Trusted: func() bool { return true },
		OnStateChange: func(_ string, st SessionState, _ error) {
			if gen2Running.Load() && (st == StateFailed || st == StateStopped) {
				badStateAfterGen2.Add(1)
			}
		},
		StreamOpener: func(_ context.Context) (io.ReadWriteCloser, func(), error) {
			n := openerCalls.Add(1)
			if n == 1 {
				// Gen 1: immediate EOF during initialize + slow cleanup!
				pr, pw := io.Pipe()
				_, peerW := io.Pipe()
				_ = pw.Close() // makes StartClient fail quickly
				var once atomic.Bool
				cleanup := func() {
					if once.CompareAndSwap(false, true) {
						close(gen1CleanupEntered)
					}
					<-allowGen1Cleanup
					_ = pr.Close()
					_ = peerW.Close()
				}
				return struct {
					io.Reader
					io.WriteCloser
				}{Reader: pr, WriteCloser: peerW}, cleanup, nil
			}
			// Gen 2: healthy in-memory LSP server!
			clientR, serverW := io.Pipe()
			serverR, clientW := io.Pipe()
			go func() {
				buf := make([]byte, 4096)
				_, _ = serverR.Read(buf)
				body := `{"jsonrpc":"2.0","id":1,"result":{"capabilities":{}}}`
				_, _ = fmt.Fprintf(serverW, "Content-Length: %d\r\n\r\n%s", len(body), body)
				_, _ = io.Copy(io.Discard, serverR)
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
		gen2Running.Store(false)
		sess.Stop(context.Background())
	}()

	gen1Done := make(chan error, 1)
	go func() {
		_, err := sess.EnsureStarted(context.Background())
		gen1Done <- err
	}()
	<-gen1CleanupEntered

	// Issue a short-timeout Stop on gen1 (triggers timeout reaper) and start gen2!
	shortCtx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	sess.Stop(shortCtx)

	if _, err := sess.EnsureStarted(context.Background()); err != nil {
		t.Fatalf("gen2 EnsureStarted failed: %v", err)
	}
	if st, _ := sess.State(); st != StateRunning {
		t.Fatalf("gen2 state = %v, want StateRunning", st)
	}
	gen2Running.Store(true)

	// Release gen1's slow cleanup -> gen1 error return & Stop timeout reaper both complete!
	close(allowGen1Cleanup)
	<-gen1Done
	time.Sleep(100 * time.Millisecond)

	if st, _ := sess.State(); st != StateRunning {
		t.Fatalf("slow gen1 cleanup overwrote healthy gen2 state: got %v, want StateRunning", st)
	}
	if badStateAfterGen2.Load() != 0 {
		t.Fatalf("slow gen1 cleanup emitted %d stale Failed/Stopped notifications after gen2 started", badStateAfterGen2.Load())
	}
}
