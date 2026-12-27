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
	"sync/atomic"
	"testing"
	"time"
)

// TestRound7P1_02ProcessTreeTeardownAndTimeoutProtectsSharedRef verifies P1-02:
//   - A launcher script spawning a grandchild inheriting stderr and blocking in
//     initialize is completely terminated (grandchild PID dead!) on Stop/RevokeTrust.
//   - If a caller's Stop(shortTimeoutCtx) times out before a slow teardown finishes,
//     the generation-bound shared resource ref is NEVER released on timeout — ONLY
//     after teardown actually completes!
func TestRound7P1_02ProcessTreeTeardownAndTimeoutProtectsSharedRef(t *testing.T) {
	t.Run("timeout-never-releases-shared-ref-until-process-exits", func(t *testing.T) {
		initEntered := make(chan struct{})
		cleanupEntered := make(chan struct{})
		allowExit := make(chan struct{})
		var refReleased atomic.Bool

		sess := NewSession(SessionOptions{
			Root:    t.TempDir(),
			Spec:    ServerSpec{ID: "jdtls", Name: "jdtls", Languages: []string{"java"}},
			Trusted: func() bool { return true },
			StreamOpener: func(_ context.Context) (io.ReadWriteCloser, func(), error) {
				pr, pw := io.Pipe()
				_, peerW := io.Pipe()
				close(initEntered)
				cleanup := func() {
					_ = pw.Close()
					_ = pr.Close()
					_ = peerW.Close()
					close(cleanupEntered)
					<-allowExit
				}
				return struct {
					io.Reader
					io.WriteCloser
				}{Reader: pr, WriteCloser: peerW}, cleanup, nil
			},
			AcquireResources: func() func() {
				return func() { refReleased.Store(true) }
			},
		})

		startDone := make(chan error, 1)
		go func() {
			_, err := sess.EnsureStarted(context.Background())
			startDone <- err
		}()
		<-initEntered

		// Call Stop with a SHORT 80ms timeout while cleanup is still blocked!
		stopCtx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
		defer cancel()
		sess.Stop(stopCtx)
		<-cleanupEntered

		// Stop returned due to timeout, but process has NOT exited yet ->
		// shared resource ref MUST STILL BE HELD!
		time.Sleep(50 * time.Millisecond)
		if refReleased.Load() {
			t.Fatal("shared ref was released prematurely on Stop timeout while process teardown was still running!")
		}

		// Now allow process exit -> background reaper releases ref!
		close(allowExit)
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) && !refReleased.Load() {
			time.Sleep(15 * time.Millisecond)
		}
		if !refReleased.Load() {
			t.Fatal("background reaper did not release shared ref after process exited")
		}
		<-startDone
	})

	t.Run("launcher-grandchild-inheriting-stderr-killed-by-process-group", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("POSIX launcher grandchild script")
		}
		pyBin, err := exec.LookPath("python3")
		if err != nil {
			t.Skip("python3 required")
		}
		dir := t.TempDir()
		grandchildPIDFile := filepath.Join(dir, "grandchild.pid")
		launcher := filepath.Join(dir, "jdtls-launcher.sh")
		// Launcher spawns a grandchild that inherits stderr and sleeps 30s!
		script := fmt.Sprintf("#!/bin/sh\n'%s' -c 'import os, time; open(%q, \"w\").write(str(os.getpid())); time.sleep(30)' &\nwait\n", pyBin, grandchildPIDFile)
		if err := os.WriteFile(launcher, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}

		var refReleased atomic.Bool
		sess := NewSession(SessionOptions{
			Root:       dir,
			Spec:       ServerSpec{ID: "jdtls", Name: "jdtls", Languages: []string{"java"}},
			Executable: launcher,
			Trusted:    func() bool { return true },
			AcquireResources: func() func() {
				return func() { refReleased.Store(true) }
			},
		})
		startDone := make(chan error, 1)
		go func() {
			_, err := sess.EnsureStarted(context.Background())
			startDone <- err
		}()

		var grandchildPID string
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if b, err := os.ReadFile(grandchildPIDFile); err == nil && strings.TrimSpace(string(b)) != "" {
				grandchildPID = strings.TrimSpace(string(b))
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		if grandchildPID == "" {
			t.Fatal("grandchild process never started")
		}

		sess.RevokeTrust()
		<-startDone

		if !refReleased.Load() {
			t.Fatal("expected shared ref released after process tree killed")
		}
		if err := exec.Command("kill", "-0", grandchildPID).Run(); err == nil {
			t.Fatalf("grandchild pid=%s survived RevokeTrust process-group teardown!", grandchildPID)
		}
	})
}

// TestRound7P2_07LateOpenerErrorDoesNotOverwriteNewerGeneration verifies P2-07:
// A late-failing opener from generation 1 MUST NOT overwrite a healthy newer
// generation 2 with StateFailed.
func TestRound7P2_07LateOpenerErrorDoesNotOverwriteNewerGeneration(t *testing.T) {
	gen1Entered := make(chan struct{})
	releaseGen1Err := make(chan struct{})
	var openerCalls atomic.Int32
	var failedStates atomic.Int32

	sess := NewSession(SessionOptions{
		Root:    t.TempDir(),
		Spec:    ServerSpec{ID: "mock-lsp", Name: "mock-lsp", Languages: []string{"python"}},
		Trusted: func() bool { return true },
		OnStateChange: func(_ string, st SessionState, _ error) {
			if st == StateFailed {
				failedStates.Add(1)
			}
		},
		StreamOpener: func(_ context.Context) (io.ReadWriteCloser, func(), error) {
			n := openerCalls.Add(1)
			if n == 1 {
				close(gen1Entered)
				<-releaseGen1Err
				return nil, nil, errors.New("stale gen1 opener failure")
			}
			// Generation 2: valid in-memory LSP server responding to initialize!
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
	defer sess.Stop(context.Background())

	gen1Done := make(chan error, 1)
	go func() {
		_, err := sess.EnsureStarted(context.Background())
		gen1Done <- err
	}()
	<-gen1Entered

	// Stop gen1 (bounded ctx since gen1's mock opener deliberately ignores ctx
	// until releaseGen1Err closes, while P1-04 keeps realDone open until gen1
	// unwinds) and start healthy gen2 while gen1 opener is still blocked!
	stopCtx, stopCancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	sess.Stop(stopCtx)
	stopCancel()
	if _, err := sess.EnsureStarted(context.Background()); err != nil {
		t.Fatalf("gen2 EnsureStarted failed: %v", err)
	}
	if st, _ := sess.State(); st != StateRunning {
		t.Fatalf("gen2 state = %v, want StateRunning", st)
	}

	// Now unblock stale gen1 opener error!
	close(releaseGen1Err)
	<-gen1Done

	if st, _ := sess.State(); st != StateRunning {
		t.Fatalf("late gen1 opener error overwrote healthy gen2 state: got %v, want StateRunning", st)
	}
	if failedStates.Load() != 0 {
		t.Fatalf("stale gen1 opener emitted StateFailed %d times", failedStates.Load())
	}
}
