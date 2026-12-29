package workbench

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/lsp"
	"github.com/nativeidea-dev/nativeidea/internal/toolchain"
)

// TestAutoSyncRound13P1_03CancelWhileWaitingOnPolicyReadLockNeverActivatesV2 verifies P1-03:
// When SyncTool / ActivatePending enters checkLiveSyncPolicy on the same-generation
// fast path while the policy write lock is held, and caller ctx is canceled BEFORE
// the write lock is released, checkLiveSyncPolicy MUST re-check ctx.Err() AFTER
// acquiring the read lock (and Manager MUST re-check ctx.Err() before disk commit)
// so SyncTool returns context.Canceled AND disk ActiveVersion remains 1.0.0!
func TestAutoSyncRound13P1_03CancelWhileWaitingOnPolicyReadLockNeverActivatesV2(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "Cargo.toml", "[package]\nname = \"ctxlk\"\nversion = \"0.1.0\"\n")
	writeSearchFixture(t, root, "src/main.rs", "fn main() {}\n")

	v1Body := []byte("#!/bin/sh\necho 1.0.0\n")
	v1Sum := sha256.Sum256(v1Body)
	v1SHA := hex.EncodeToString(v1Sum[:])

	v2Body := []byte("#!/bin/sh\necho 2.0.0\n")
	v2Sum := sha256.Sum256(v2Body)
	v2SHA := hex.EncodeToString(v2Sum[:])

	var serveV2 atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveV2.Load() {
			_, _ = w.Write(v2Body)
			return
		}
		_, _ = w.Write(v1Body)
	}))
	t.Cleanup(srv.Close)

	prov := round5FuncProvider(func(_ context.Context, spec toolchain.ToolSpec) (toolchain.ReleaseInfo, error) {
		ver, sha := "1.0.0", v1SHA
		if serveV2.Load() {
			ver, sha = "2.0.0", v2SHA
		}
		return toolchain.ReleaseInfo{
			Version: ver,
			Asset: &toolchain.ReleaseAsset{
				Version: ver,
				URL:     srv.URL + "/" + spec.ID + "/" + ver,
				Format:  toolchain.ArchiveRaw,
				SHA256:  sha,
			},
		}, nil
	})
	mgr := toolchain.NewManager(
		t.TempDir(),
		toolchain.WithHTTPClient(srv.Client()),
		toolchain.WithAllowedDownloadHosts(srv.URL),
		toolchain.WithReleaseProvider(prov),
		toolchain.WithCheckInterval(24*time.Hour),
		toolchain.WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
	)

	raSpec, _ := toolchain.LookupSpec("rust-analyzer")
	if _, err := mgr.InstallLatest(context.Background(), raSpec, nil); err != nil {
		t.Fatalf("install v1: %v", err)
	}
	serveV2.Store(true)
	stageRes := mgr.SyncTool(context.Background(), toolchain.SyncToolRequest{
		ToolID:     "rust-analyzer",
		ForceCheck: true,
		IsActive:   func(string) bool { return true },
	})
	if stageRes.Action != toolchain.SyncStaged || stageRes.State.PendingVersion != "2.0.0" {
		t.Fatalf("expected v2.0.0 staged, got %+v", stageRes)
	}

	app, w, _ := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
		w.autoToolSyncForTest = false
		w.setProjectTrust(root, true, false)
	})
	app.Post(func() { w.openProject(root) })
	app.WaitFor("id:folder-entries >> text:Cargo.toml", uiWait)

	var baseGen uint64
	app.Post(func() {
		baseGen = w.updateLiveToolPolicy(w.project.Get(), true)
	})
	app.Settle()

	// Hold the policy write lock so checkLiveSyncPolicy (same-generation fast path!)
	// passes its pre-lock ctx.Err() check and blocks waiting on lp.mu.RLock()!
	w.liveToolPolicy.mu.Lock()
	enteredPolicy := make(chan struct{})
	var enteredOnce atomic.Bool

	ctx, cancel := context.WithCancel(context.Background())
	resCh := make(chan toolchain.SyncToolResult, 1)
	go func() {
		resCh <- mgr.SyncTool(ctx, toolchain.SyncToolRequest{
			ToolID:     "rust-analyzer",
			ForceCheck: false,
			IsActive:   func(string) bool { return false },
			PolicyCheck: func() error {
				if enteredOnce.CompareAndSwap(false, true) {
					close(enteredPolicy)
				}
				return w.checkLiveSyncPolicy(ctx, root, "rust-analyzer", "rust-analyzer", "", baseGen)
			},
		})
	}()

	select {
	case <-enteredPolicy:
	case <-time.After(3 * time.Second):
		w.liveToolPolicy.mu.Unlock()
		t.Fatal("SyncTool never entered PolicyCheck")
	}
	// Wait briefly so goroutine passes pre-lock ctx.Err() and blocks on lp.mu.RLock().
	time.Sleep(35 * time.Millisecond)

	// Cancel ctx WHILE goroutine is blocked on lp.mu.RLock(), then release write lock!
	cancel()
	w.liveToolPolicy.mu.Unlock()

	res := <-resCh
	if !errors.Is(res.Err, context.Canceled) {
		t.Fatalf("expected context.Canceled from SyncTool, got action=%v err=%v", res.Action, res.Err)
	}
	if res.Action == toolchain.SyncUpgraded {
		t.Fatalf("SyncTool wrongly returned SyncUpgraded after ctx cancel while waiting on policy lock: %+v", res)
	}
	if st, err := mgr.State("rust-analyzer"); err != nil {
		t.Fatalf("mgr.State: %v", err)
	} else if st.ActiveVersion != "1.0.0" {
		t.Fatalf("disk ActiveVersion = %q after canceled SyncTool, want 1.0.0 (must never publish 2.0.0!)", st.ActiveVersion)
	}
}

// TestAutoSyncRound13P2_01UnpinInvalidatesStalePinnedGenerationRequests verifies P2-01:
// Removing a pin (tool-level OR adapter-level: expectedPin="1.0.0" -> live pin="")
// MUST invalidate stale pinned-generation requests in checkLiveSyncPolicy!
func TestAutoSyncRound13P2_01UnpinInvalidatesStalePinnedGenerationRequests(t *testing.T) {
	for _, kind := range []string{"tool-level-unpin", "adapter-level-unpin"} {
		t.Run(kind, func(t *testing.T) {
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			writeSearchFixture(t, root, "Cargo.toml", "[package]\nname = \"unpin\"\nversion = \"0.1.0\"\n")
			writeSearchFixture(t, root, "src/main.rs", "fn main() {}\n")

			mgr := toolchain.NewManager(
				t.TempDir(),
				toolchain.WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
			)
			app, w, _ := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
				w.autoToolSyncForTest = false
				w.setProjectTrust(root, true, false)
			})
			app.Post(func() { w.openProject(root) })
			app.WaitFor("id:folder-entries >> text:Cargo.toml", uiWait)

			toolID, adapterKey := "rust-analyzer", "rust-analyzer"
			if kind == "adapter-level-unpin" {
				toolID, adapterKey = "codelldb", "rust-codelldb"
			}

			// Step 1: Apply pin = "1.0.0" -> checkLiveSyncPolicy with expectedPin="1.0.0" MUST succeed.
			var pinnedGen uint64
			app.Post(func() {
				if kind == "tool-level-unpin" {
					_ = w.lspPreferences.Update(func(p languageServersGlobalPreferences) languageServersGlobalPreferences {
						next := cloneLSPGlobalPreferences(p)
						if next.Overrides == nil {
							next.Overrides = make(map[string]lsp.ServerConfig)
						}
						cfg := next.Overrides["rust-analyzer"]
						cfg.PinnedVersion = "1.0.0"
						next.Overrides["rust-analyzer"] = cfg
						return next
					})
				} else {
					_ = w.debuggerGeneral.Update(func(s debuggerGeneralSettings) debuggerGeneralSettings {
						next := cloneDebuggerGeneralSettings(s)
						if next.Global.PinnedVersions == nil {
							next.Global.PinnedVersions = make(map[string]string)
						}
						next.Global.PinnedVersions["rust-codelldb"] = "1.0.0"
						return next
					})
				}
				pinnedGen = w.updateLiveToolPolicy(w.project.Get(), true)
			})
			app.Settle()

			if err := w.checkLiveSyncPolicy(context.Background(), root, toolID, adapterKey, "1.0.0", pinnedGen); err != nil {
				t.Fatalf("%s: expected checkLiveSyncPolicy to pass while pin active, got %v", kind, err)
			}

			// Step 2: Remove the pin (unpin!) -> stale request with expectedPin="1.0.0" MUST fail!
			app.Post(func() {
				if kind == "tool-level-unpin" {
					_ = w.lspPreferences.Update(func(p languageServersGlobalPreferences) languageServersGlobalPreferences {
						next := cloneLSPGlobalPreferences(p)
						cfg := next.Overrides["rust-analyzer"]
						cfg.PinnedVersion = ""
						next.Overrides["rust-analyzer"] = cfg
						return next
					})
				} else {
					_ = w.debuggerGeneral.Update(func(s debuggerGeneralSettings) debuggerGeneralSettings {
						next := cloneDebuggerGeneralSettings(s)
						delete(next.Global.PinnedVersions, "rust-codelldb")
						return next
					})
				}
				w.updateLiveToolPolicy(w.project.Get(), true)
			})
			app.Settle()

			if err := w.checkLiveSyncPolicy(context.Background(), root, toolID, adapterKey, "1.0.0", pinnedGen); !errors.Is(err, toolchain.ErrPolicyCanceled) {
				t.Fatalf("%s: expected ErrPolicyCanceled after unpinning stale request, got %v", kind, err)
			}
		})
	}
}
