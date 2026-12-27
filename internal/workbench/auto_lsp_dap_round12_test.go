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

// TestAutoSyncRound12P1_APinAppliedMidRecomputeBlocksStagedUpgrade verifies P1-A:
// When rust-analyzer v1.0.0 is active and v2.0.0 is staged as PendingVersion,
// applying a pin to 1.0.0 (either tool-level OR adapter-level) while paused
// inside lazy demand recomputation MUST be re-read on the retry iteration under
// the same policy read lock so SyncTool refuses promotion (ErrVersionPinned)
// and active stays 1.0.0!
func TestAutoSyncRound12P1_APinAppliedMidRecomputeBlocksStagedUpgrade(t *testing.T) {
	for _, pinKind := range []string{"tool-level", "adapter-level"} {
		t.Run(pinKind, func(t *testing.T) {
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			writeSearchFixture(t, root, "Cargo.toml", "[package]\nname = \"pinrace\"\nversion = \"0.1.0\"\n")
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

			toolID := "rust-analyzer"
			adapterKey := "rust-analyzer"
			if pinKind == "adapter-level" {
				// Real adapter-level pin: adapterKey "rust-codelldb" is NOT a builtin toolID,
				// so debuggerGeneral.Global.PinnedVersions["rust-codelldb"] populates ONLY
				// pinnedByKey["rust-codelldb"] (leaving pinnedTools["codelldb"] empty!).
				toolID = "codelldb"
				adapterKey = "rust-codelldb"
			}

			// 1. Pre-install v1.0.0 and stage v2.0.0 (while active=true).
			spec, _ := toolchain.LookupSpec(toolID)
			if _, err := mgr.InstallLatest(context.Background(), spec, nil); err != nil {
				t.Fatalf("install v1: %v", err)
			}
			serveV2.Store(true)
			stageRes := mgr.SyncTool(context.Background(), toolchain.SyncToolRequest{
				ToolID:     toolID,
				ForceCheck: true,
				IsActive:   func(string) bool { return true },
			})
			if stageRes.Action != toolchain.SyncStaged || stageRes.State.PendingVersion != "2.0.0" {
				t.Fatalf("expected v2.0.0 staged, got %+v", stageRes)
			}

			recomputeEntered := make(chan struct{})
			releaseRecompute := make(chan struct{})
			var armHook atomic.Bool
			var hooked atomic.Bool

			app, w, _ := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
				// Disable background auto-sync trigger so our explicit SyncTool call drives the exact test race.
				w.autoToolSyncForTest = false
				w.setProjectTrust(root, true, false)
				w.livePolicyRecomputeHookForTest = func(_ uint64) {
					if armHook.Load() && hooked.CompareAndSwap(false, true) {
						close(recomputeEntered)
						<-releaseRecompute
					}
				}
			})
			app.Post(func() { w.openProject(root) })
			app.WaitFor("id:folder-entries >> text:Cargo.toml", uiWait)

			// Refresh live tool policy snapshot and advance policyGen while clearing
			// demandsByProject[root] so checkLiveSyncPolicy enters the lazy recompute loop!
			var baseGen uint64
			app.Post(func() {
				baseGen = w.updateLiveToolPolicy(w.project.Get(), true)
				w.liveToolPolicy.mu.Lock()
				w.liveToolPolicy.policyGen++
				delete(w.liveToolPolicy.demandsByProject, root)
				w.liveToolPolicy.mu.Unlock()
			})
			app.Settle()

			armHook.Store(true)
			resCh := make(chan toolchain.SyncToolResult, 1)
			go func() {
				resCh <- mgr.SyncTool(context.Background(), toolchain.SyncToolRequest{
					ToolID:     toolID,
					ForceCheck: false,
					IsActive:   func(string) bool { return false },
					PolicyCheck: func() error {
						return w.checkLiveSyncPolicy(context.Background(), root, toolID, adapterKey, "", baseGen)
					},
				})
			}()

			select {
			case <-recomputeEntered:
			case <-time.After(5 * time.Second):
				t.Fatal("lazy recompute hook never entered")
			}

			// While paused mid-recompute, apply a pin to 1.0.0 via real preferences AND advance policyGen!
			app.Post(func() {
				if pinKind == "tool-level" {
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
				w.updateLiveToolPolicy(w.project.Get(), true)
			})
			app.Settle()

			close(releaseRecompute)
			res := <-resCh
			if res.Action == toolchain.SyncUpgraded {
				t.Fatalf("%s: SyncTool wrongly upgraded to v2.0.0 despite mid-recompute pin! res=%+v", pinKind, res)
			}
			if !errors.Is(res.Err, toolchain.ErrVersionPinned) {
				t.Fatalf("%s: expected ErrVersionPinned, got action=%v err=%v", pinKind, res.Action, res.Err)
			}
			if st, err := mgr.State(toolID); err != nil {
				t.Fatalf("mgr.State: %v", err)
			} else if st.ActiveVersion != "1.0.0" {
				t.Fatalf("%s: ActiveVersion = %q, want 1.0.0", pinKind, st.ActiveVersion)
			}
		})
	}
}
