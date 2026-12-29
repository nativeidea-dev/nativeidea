package lsp

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestRound14P2_2PausedDetachIfStillOwnerDoesNotClobberGen2Running verifies P2-2:
// When gen-1 flips untrusted right after publishing StateRunning and enters
// detachIfStillOwner, pausing gen-1's slow resource cleanup while re-trusted
// gen-2 starts and reaches StateRunning MUST NOT allow gen-1's delayed
// detachIfStillOwner completion to clobber the last status callback from
// StateRunning back to StateStopped!
func TestRound14P2_2PausedDetachIfStillOwnerDoesNotClobberGen2Running(t *testing.T) {
	serveMinimalLSP := func(peer net.Conn) {
		defer peer.Close()
		br := bufio.NewReader(peer)
		for {
			msg, err := readLSPMessage(br)
			if err != nil {
				return
			}
			method, _ := msg["method"].(string)
			switch method {
			case "initialize":
				_ = writeLSPMessage(peer, map[string]any{
					"jsonrpc": "2.0",
					"id":      msg["id"],
					"result":  map[string]any{"capabilities": map[string]any{}},
				})
			case "shutdown":
				_ = writeLSPMessage(peer, map[string]any{
					"jsonrpc": "2.0",
					"id":      msg["id"],
					"result":  nil,
				})
			case "exit":
				return
			}
		}
	}

	var trusted atomic.Bool
	trusted.Store(true)
	var trustChecks atomic.Int32
	var startCount atomic.Int32

	gen1InDetachCleanup := make(chan struct{})
	releaseGen1Detach := make(chan struct{})
	var gen1DetachOnce sync.Once

	var stateMu sync.Mutex
	var states []SessionState

	sess := NewSession(SessionOptions{
		Root: t.TempDir(),
		Spec: ServerSpec{ID: "basedpyright", Name: "basedpyright", Languages: []string{"python"}},
		Trusted: func() bool {
			// For gen-1:
			//   check #1: startGeneration entry -> true
			//   check #2: after StreamOpener -> true
			//   check #3: pre-publish after Initialize -> true
			//   check #4: post-publish stillRunning check -> FALSE -> enters detachIfStillOwner!
			if startCount.Load() == 1 && trustChecks.Add(1) == 4 {
				trusted.Store(false)
			}
			return trusted.Load()
		},
		StreamOpener: func(_ context.Context) (io.ReadWriteCloser, func(), error) {
			n := startCount.Add(1)
			clientEnd, peerEnd := net.Pipe()
			go serveMinimalLSP(peerEnd)
			return clientEnd, func() {
				_ = clientEnd.Close()
				_ = peerEnd.Close()
				if n == 1 {
					gen1DetachOnce.Do(func() { close(gen1InDetachCleanup) })
					<-releaseGen1Detach
				}
			}, nil
		},
		OnStateChange: func(_ string, st SessionState, _ error) {
			stateMu.Lock()
			states = append(states, st)
			stateMu.Unlock()
		},
	})
	defer sess.Stop(context.Background())

	gen1ErrCh := make(chan error, 1)
	go func() {
		_, err := sess.EnsureStarted(context.Background())
		gen1ErrCh <- err
	}()

	select {
	case <-gen1InDetachCleanup:
	case <-time.After(3 * time.Second):
		t.Fatal("gen-1 never entered detachIfStillOwner cleanup")
	}

	// Re-trust and start gen-2 while gen-1 is paused inside detachIfStillOwner cleanup!
	trusted.Store(true)
	client2, err := sess.EnsureStarted(context.Background())
	if err != nil || client2 == nil {
		close(releaseGen1Detach)
		t.Fatalf("gen-2 EnsureStarted failed: client=%v err=%v", client2, err)
	}
	if got, _ := sess.State(); got != StateRunning {
		close(releaseGen1Detach)
		t.Fatalf("gen-2 state = %v, want StateRunning", got)
	}

	// Release gen-1's paused detachIfStillOwner cleanup!
	close(releaseGen1Detach)
	select {
	case g1Err := <-gen1ErrCh:
		if !errors.Is(g1Err, ErrServerStopped) {
			t.Fatalf("gen-1 EnsureStarted err = %v, want ErrServerStopped", g1Err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("gen-1 EnsureStarted did not return after releasing detach cleanup")
	}

	// Last status callback MUST stay StateRunning (NEVER clobbered to StateStopped)!
	stateMu.Lock()
	var lastState SessionState
	if len(states) > 0 {
		lastState = states[len(states)-1]
	}
	snapshot := append([]SessionState(nil), states...)
	stateMu.Unlock()

	if lastState != StateRunning {
		t.Fatalf("last OnStateChange callback = %v (history=%v), want StateRunning (gen-1 detachIfStillOwner clobbered gen-2!)", lastState, snapshot)
	}
	if got, _ := sess.State(); got != StateRunning {
		t.Fatalf("final sess.State() = %v, want StateRunning", got)
	}
}
