package plugins

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/nativeext"

	"github.com/nativeidea-dev/nativeidea-plugin-sdk/pkg/pluginapi"
)

type chanEngineScheduler struct {
	ch       chan func()
	disposed atomic.Bool
}

func newChanEngineScheduler(t *testing.T) *chanEngineScheduler {
	t.Helper()
	s := &chanEngineScheduler{ch: make(chan func(), 64)}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for fn := range s.ch {
			fn()
		}
	}()
	t.Cleanup(func() {
		s.disposed.Store(true)
		close(s.ch)
		<-done
	})
	return s
}

func (s *chanEngineScheduler) Post(fn func()) bool {
	if s.disposed.Load() {
		return false
	}
	s.ch <- fn
	return true
}

func (s *chanEngineScheduler) Disposed() bool { return s.disposed.Load() }

func (s *chanEngineScheduler) runOnEngine(ctx context.Context, fn func() error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	done := make(chan error, 1)
	if !s.Post(func() {
		if err := ctx.Err(); err != nil {
			done <- err
			return
		}
		done <- fn()
	}) {
		return context.Canceled
	}
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestOffEngineConcurrentActivateSingleflight(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pkgBytes, _ := buildSignedPluginZip(t, "acme.sf", "acme", "Singleflight", "1.0.0",
		[]string{"onCommand:acme.sf.run"}, false, priv)

	sched := newChanEngineScheduler(t)
	host := nativeext.NewHost(nil, nativeext.HostOptions{
		Scheduler: sched,
	})
	t.Cleanup(func() {
		_ = sched.runOnEngine(context.Background(), func() error {
			_ = host.Close()
			return nil
		})
	})

	var registerCalls atomic.Int32
	if err := host.RegisterService(pluginapi.ServiceActions, pluginapi.MethodActionRegister,
		nativeext.ServiceOptions{},
		func(sctx *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			registerCalls.Add(1)
			_, _, err := sctx.BindHandle(nil)
			return nil, err
		}); err != nil {
		t.Fatal(err)
	}

	var runOnEngineCalls atomic.Int32
	mgr := NewManager(ManagerOptions{
		RootDir:    tempPluginRoot(t),
		Host:       host,
		IDEVersion: "1.0.0",
		Policy:     TrustPolicy{OfficialKeys: []ed25519.PublicKey{pub}},
		RunOnEngine: func(ctx context.Context, fn func() error) error {
			runOnEngineCalls.Add(1)
			return sched.runOnEngine(ctx, fn)
		},
	})

	if _, err := mgr.InstallPackageBytes(context.Background(), pkgBytes, SourceLocal, false); err != nil {
		t.Fatalf("InstallPackageBytes: %v", err)
	}

	const workers = 8
	start := make(chan struct{})
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			errs <- mgr.ActivatePlugin(WithOffEngine(context.Background()), "acme.sf")
		}()
	}
	close(start)
	wg.Wait()
	close(errs)

	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent ActivatePlugin returned error: %v", err)
		}
	}
	if got := registerCalls.Load(); got != 1 {
		t.Fatalf("plugin activate register calls = %d, want 1 (singleflight deduplication)", got)
	}
	if got := runOnEngineCalls.Load(); got != 1 {
		t.Fatalf("RunOnEngine calls = %d, want 1", got)
	}
	ps, ok := mgr.Get("acme.sf")
	if !ok || !ps.Active || ps.State.LastError != "" {
		t.Fatalf("unexpected plugin state after singleflight activation: %+v (ok=%v)", ps, ok)
	}
}

func TestOffEngineCancelDoesNotRecordErrorRollbackOrLeak(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	v1Bytes, _ := buildSignedPluginZip(t, "acme.cancel", "acme", "CancelTest", "1.0.0",
		[]string{"onCommand:acme.cancel.run"}, false, priv)
	v2Bytes, _ := buildSignedPluginZip(t, "acme.cancel", "acme", "CancelTest", "2.0.0",
		[]string{"onCommand:acme.cancel.run"}, false, priv)

	t.Run("canceled_before_engine_closure_runs", func(t *testing.T) {
		sched := newChanEngineScheduler(t)
		host := nativeext.NewHost(nil, nativeext.HostOptions{
			Scheduler: sched,
		})
		t.Cleanup(func() {
			_ = sched.runOnEngine(context.Background(), func() error {
				_ = host.Close()
				return nil
			})
		})

		var registerCalls atomic.Int32
		var rollbackCalls atomic.Int32
		if err := host.RegisterService(pluginapi.ServiceActions, pluginapi.MethodActionRegister,
			nativeext.ServiceOptions{},
			func(sctx *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
				registerCalls.Add(1)
				_, _, err := sctx.BindHandle(nil)
				return nil, err
			}); err != nil {
			t.Fatal(err)
		}

		// Gate the engine goroutine so the posted activation closure stays queued
		// until after ctx is canceled.
		gateEntered := make(chan struct{})
		gateRelease := make(chan struct{})
		mgr := NewManager(ManagerOptions{
			RootDir:    tempPluginRoot(t),
			Host:       host,
			IDEVersion: "1.0.0",
			Policy:     TrustPolicy{OfficialKeys: []ed25519.PublicKey{pub}},
			RunOnEngine: func(ctx context.Context, fn func() error) error {
				return sched.runOnEngine(ctx, fn)
			},
			OnRollback: func(RollbackEvent) {
				rollbackCalls.Add(1)
			},
		})
		if _, err := mgr.InstallPackageBytes(context.Background(), v1Bytes, SourceLocal, false); err != nil {
			t.Fatal(err)
		}
		if _, err := mgr.InstallPackageBytes(context.Background(), v2Bytes, SourceLocal, false); err != nil {
			t.Fatal(err)
		}
		// Ensure BootPending is set on v2 with PreviousVersion=1.0.0.
		mgr.mu.Lock()
		mgr.plugins["acme.cancel"].state.BootPending = true
		mgr.mu.Unlock()

		sched.Post(func() {
			close(gateEntered)
			<-gateRelease
		})
		<-gateEntered

		ctx, cancel := context.WithCancel(context.Background())
		errCh := make(chan error, 1)
		go func() {
			errCh <- mgr.ActivatePlugin(WithOffEngine(ctx), "acme.cancel")
		}()
		// Give the worker time to pass VerifyPluginDir and enqueue onto sched.
		time.Sleep(40 * time.Millisecond)
		cancel()
		close(gateRelease)

		if err := <-errCh; !errors.Is(err, context.Canceled) {
			t.Fatalf("ActivatePlugin err = %v, want context.Canceled", err)
		}
		// Drain engine queue to ensure the canceled closure finished executing.
		_ = sched.runOnEngine(context.Background(), func() error { return nil })

		if got := registerCalls.Load(); got != 0 {
			t.Fatalf("canceled RunOnEngine closure executed native activate %d times, want 0", got)
		}
		if got := rollbackCalls.Load(); got != 0 {
			t.Fatalf("cancellation triggered %d rollbacks, want 0", got)
		}
		ps, ok := mgr.Get("acme.cancel")
		if !ok {
			t.Fatal("plugin missing after canceled activation")
		}
		if ps.State.LastError != "" {
			t.Fatalf("canceled activation recorded LastError = %q, want empty", ps.State.LastError)
		}
		if !ps.State.BootPending || ps.State.ActiveVersion != "2.0.0" {
			t.Fatalf("canceled activation corrupted BootPending/version: %+v", ps.State)
		}
	})

	t.Run("canceled_mid_engine_load_closes_orphan_extension", func(t *testing.T) {
		sched := newChanEngineScheduler(t)
		host := nativeext.NewHost(nil, nativeext.HostOptions{
			Scheduler: sched,
		})
		t.Cleanup(func() {
			_ = sched.runOnEngine(context.Background(), func() error {
				_ = host.Close()
				return nil
			})
		})

		var activeHandles atomic.Int32
		var rollbackCalls atomic.Int32
		ctx, cancel := context.WithCancel(context.Background())
		if err := host.RegisterService(pluginapi.ServiceActions, pluginapi.MethodActionRegister,
			nativeext.ServiceOptions{},
			func(sctx *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
				activeHandles.Add(1)
				_, _, err := sctx.BindHandle(func() {
					activeHandles.Add(-1)
				})
				// Cancel ctx right after native activate binds its handle, before
				// loadInitActivate finishes handing off ext to ActivatePlugin.
				cancel()
				return nil, err
			}); err != nil {
			t.Fatal(err)
		}

		mgr := NewManager(ManagerOptions{
			RootDir:    tempPluginRoot(t),
			Host:       host,
			IDEVersion: "1.0.0",
			Policy:     TrustPolicy{OfficialKeys: []ed25519.PublicKey{pub}},
			RunOnEngine: func(ctx context.Context, fn func() error) error {
				return sched.runOnEngine(ctx, fn)
			},
			OnRollback: func(RollbackEvent) {
				rollbackCalls.Add(1)
			},
		})
		if _, err := mgr.InstallPackageBytes(context.Background(), v1Bytes, SourceLocal, false); err != nil {
			t.Fatal(err)
		}
		if _, err := mgr.InstallPackageBytes(context.Background(), v2Bytes, SourceLocal, false); err != nil {
			t.Fatal(err)
		}
		mgr.mu.Lock()
		mgr.plugins["acme.cancel"].state.BootPending = true
		mgr.mu.Unlock()

		err := mgr.ActivatePlugin(WithOffEngine(ctx), "acme.cancel")
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("ActivatePlugin err = %v, want context.Canceled", err)
		}
		// Drain engine queue so any async closeOnEngine completes.
		_ = sched.runOnEngine(context.Background(), func() error { return nil })

		if got := activeHandles.Load(); got != 0 {
			t.Fatalf("orphan extension leaked %d active handles after cancel, want 0", got)
		}
		if got := rollbackCalls.Load(); got != 0 {
			t.Fatalf("cancellation triggered %d rollbacks, want 0", got)
		}
		ps, ok := mgr.Get("acme.cancel")
		if !ok || ps.Active || ps.State.LastError != "" || !ps.State.BootPending {
			t.Fatalf("unexpected state after mid-load cancel: %+v (ok=%v)", ps, ok)
		}
	})
}

func TestConcurrentSyncProjectPluginsNoTrustOverwrite(t *testing.T) {
	projA := t.TempDir()
	projB := t.TempDir()

	// Create a valid pure-manifest project plugin in Project A.
	pluginADir := filepath.Join(projA, ".nativeidea", "plugins", "acme.proja")
	if err := os.MkdirAll(pluginADir, 0o755); err != nil {
		t.Fatal(err)
	}
	pluginAYAML := `schema_version: 1
id: acme.proja
name: "Project A Plugin"
publisher: acme
version: "1.0.0"
min_ide_version: "0.1.0"
description: "Project scoped"
category: "Tools"
activation_events:
  - onStartup
`
	if err := os.WriteFile(filepath.Join(pluginADir, PluginManifestFileName), []byte(pluginAYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	sched := newChanEngineScheduler(t)
	mgr := NewManager(ManagerOptions{
		RootDir:    tempPluginRoot(t),
		IDEVersion: "1.0.0",
		Policy:     TrustPolicy{AllowUnverified: true},
		RunOnEngine: func(ctx context.Context, fn func() error) error {
			return sched.runOnEngine(ctx, fn)
		},
	})

	// Repeatedly switch from trusted Project A to untrusted Project B, canceling
	// the stale sync context just as workbench does when switching projects.
	for range 20 {
		ctxA, cancelA := context.WithCancel(context.Background())
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			_ = mgr.SyncProjectPlugins(WithOffEngine(ctxA), projA, true)
		}()
		cancelA()
		go func() {
			defer wg.Done()
			_ = mgr.SyncProjectPlugins(WithOffEngine(context.Background()), projB, false)
		}()
		wg.Wait()

		mgr.mu.RLock()
		gotRoot, gotTrust := mgr.projectRoot, mgr.projectTrust
		_, hasProjA := mgr.plugins["acme.proja"]
		mgr.mu.RUnlock()

		if gotRoot != projB || gotTrust {
			t.Fatalf("stale sync overwrote project state: root=%q trust=%v, want root=%q trust=false", gotRoot, gotTrust, projB)
		}
		if hasProjA {
			t.Fatal("stale trusted Project A plugin polluted untrusted Project B")
		}
	}
}

func TestOnEngineActivateSupersedesInFlightOffEngineWithoutDeadlock(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pkgBytes, _ := buildSignedPluginZip(t, "acme.abba", "acme", "NoDeadlock", "1.0.0",
		[]string{"onCommand:acme.abba.run"}, false, priv)

	sched := newChanEngineScheduler(t)
	host := nativeext.NewHost(nil, nativeext.HostOptions{
		Scheduler: sched,
	})
	t.Cleanup(func() {
		_ = sched.runOnEngine(context.Background(), func() error {
			_ = host.Close()
			return nil
		})
	})

	var activeHandles atomic.Int32
	var registerCalls atomic.Int32
	if err := host.RegisterService(pluginapi.ServiceActions, pluginapi.MethodActionRegister,
		nativeext.ServiceOptions{},
		func(sctx *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			registerCalls.Add(1)
			activeHandles.Add(1)
			_, _, err := sctx.BindHandle(func() {
				activeHandles.Add(-1)
			})
			return nil, err
		}); err != nil {
		t.Fatal(err)
	}

	// Hold the engine goroutine while a background WithOffEngine ActivatePlugin
	// enters RunOnEngine (and also while a second background waiter joins the
	// same flight), then synchronously call ActivatePlugin directly on the
	// engine goroutine. Previously this AB-BA deadlocked permanently.
	engineHolding := make(chan struct{})
	offEnginePosted := make(chan struct{})
	var engineErr error
	engineDone := make(chan struct{})

	var mgr *Manager
	mgr = NewManager(ManagerOptions{
		RootDir:    tempPluginRoot(t),
		Host:       host,
		IDEVersion: "1.0.0",
		Policy:     TrustPolicy{OfficialKeys: []ed25519.PublicKey{pub}},
		RunOnEngine: func(ctx context.Context, fn func() error) error {
			select {
			case <-offEnginePosted:
			default:
				close(offEnginePosted)
			}
			return sched.runOnEngine(ctx, fn)
		},
	})

	if _, err := mgr.InstallPackageBytes(context.Background(), pkgBytes, SourceLocal, false); err != nil {
		t.Fatalf("InstallPackageBytes: %v", err)
	}

	// Block the engine goroutine until the background flight reaches RunOnEngine,
	// then invoke ActivatePlugin synchronously on the engine goroutine.
	sched.Post(func() {
		close(engineHolding)
		<-offEnginePosted
		engineErr = mgr.ActivatePlugin(context.Background(), "acme.abba")
		close(engineDone)
	})
	<-engineHolding

	bgLeaderErr := make(chan error, 1)
	go func() {
		bgLeaderErr <- mgr.ActivatePlugin(WithOffEngine(context.Background()), "acme.abba")
	}()
	<-offEnginePosted

	// Second background caller joins while the engine goroutine is taking over.
	bgWaiterErr := make(chan error, 1)
	go func() {
		bgWaiterErr <- mgr.ActivatePlugin(WithOffEngine(context.Background()), "acme.abba")
	}()

	select {
	case <-engineDone:
	case <-time.After(5 * time.Second):
		t.Fatal("AB-BA deadlock: on-engine ActivatePlugin blocked on in-flight off-engine activation")
	}
	if engineErr != nil {
		t.Fatalf("on-engine ActivatePlugin failed: %v", engineErr)
	}

	select {
	case err := <-bgLeaderErr:
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Fatalf("superseded background leader returned unexpected error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("superseded background leader did not exit")
	}

	select {
	case err := <-bgWaiterErr:
		if err != nil {
			t.Fatalf("background waiter returned unexpected error after engine takeover: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("background waiter did not complete")
	}

	// Drain engine queue so any canceled closure / cleanup settles.
	_ = sched.runOnEngine(context.Background(), func() error { return nil })

	if got := registerCalls.Load(); got != 1 {
		t.Fatalf("native activate register calls = %d, want 1", got)
	}
	if got := activeHandles.Load(); got != 1 {
		t.Fatalf("active handles = %d, want 1 (zero orphan extension leak)", got)
	}
	ps, ok := mgr.Get("acme.abba")
	if !ok || !ps.Active || ps.State.LastError != "" {
		t.Fatalf("unexpected plugin state after engine takeover: %+v (ok=%v)", ps, ok)
	}
}
