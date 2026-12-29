package workbench

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/toolchain"
)

// TestAutoSyncRound11P1_1FileTypePatternRemovalMidDownloadAbortsCommit verifies P1-1(a):
// watchProjectToolsSync subscribes to w.fileTypes when auto-sync is enabled, so
// removing "*.rs" from "rust" via setProjectFileTypes while a codelldb download
// is blocked in flight invalidates live demands and aborts codelldb activation!
func TestAutoSyncRound11P1_1FileTypePatternRemovalMidDownloadAbortsCommit(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// Only src/main.rs (no Cargo.toml) so removing "*.rs" pattern empties Rust demand!
	writeSearchFixture(t, root, "src/main.rs", "fn main() {}\n")

	body := []byte("#!/bin/sh\necho 1.0.0\n")
	sum := sha256.Sum256(body)
	shaHex := hex.EncodeToString(sum[:])

	downloadEntered := make(chan struct{})
	downloadRelease := make(chan struct{})
	var downloads atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/codelldb/") {
			if downloads.Add(1) == 1 {
				close(downloadEntered)
				select {
				case <-downloadRelease:
				case <-r.Context().Done():
					return
				}
			}
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)

	prov := round5FuncProvider(func(_ context.Context, spec toolchain.ToolSpec) (toolchain.ReleaseInfo, error) {
		return toolchain.ReleaseInfo{
			Version: "1.0.0",
			Asset: &toolchain.ReleaseAsset{
				Version: "1.0.0",
				URL:     srv.URL + "/" + spec.ID + "/1.0.0",
				Format:  toolchain.ArchiveRaw,
				SHA256:  shaHex,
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

	// Pre-install rust-analyzer so only codelldb downloads.
	raSpec, _ := toolchain.LookupSpec("rust-analyzer")
	if _, err := mgr.InstallLatest(context.Background(), raSpec, nil); err != nil {
		t.Fatalf("pre-install rust-analyzer: %v", err)
	}

	app, w, reports := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
		w.setProjectTrust(root, true, false)
	})
	app.Post(func() { w.openProject(root) })
	app.WaitFor("id:folder-entries >> text:src", uiWait)

	select {
	case <-downloadEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("codelldb download never started")
	}

	// Remove "*.rs" from rust file-type patterns while codelldb download is in flight!
	app.Post(func() {
		cur := w.fileTypes.Get()[root]
		next := cur.WithoutPattern("rust", "*.rs")
		if err := w.setProjectFileTypes(root, next); err != nil {
			t.Errorf("setProjectFileTypes: %v", err)
		}
	})
	app.Settle()
	time.Sleep(80 * time.Millisecond)
	close(downloadRelease)

	waitSyncReportSince(t, app, reports, 0, func(rep projectToolSyncReport) bool {
		return len(rep.Languages) == 0
	})
	time.Sleep(100 * time.Millisecond)

	if st, err := mgr.State("codelldb"); err != nil {
		t.Fatalf("mgr.State(codelldb): %v", err)
	} else if st.ActiveVersion != "" {
		t.Fatalf("codelldb was wrongly activated (%q) after removing *.rs file type mid-download!", st.ActiveVersion)
	}
}

// TestAutoSyncRound11P1_1StaleCrossGenLazyRecomputeDiscarded verifies P1-1(b):
// When checkLiveSyncPolicy unlocks to lazily compute demands for policyGen N
// (while Rust still exists) and policyGen advances to N+1 (after Rust files are
// deleted) before re-locking, the stale gen-N computed demands MUST be discarded
// rather than cached for gen N+1 or allowed to commit codelldb!
func TestAutoSyncRound11P1_1StaleCrossGenLazyRecomputeDiscarded(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "Cargo.toml", "[package]\nname = \"crossgen\"\nversion = \"0.1.0\"\n")
	writeSearchFixture(t, root, "src/main.rs", "fn main() {}\n")

	body := []byte("#!/bin/sh\necho 1.0.0\n")
	sum := sha256.Sum256(body)
	shaHex := hex.EncodeToString(sum[:])

	downloadEntered := make(chan struct{})
	downloadRelease := make(chan struct{})
	var downloads atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/codelldb/") {
			if downloads.Add(1) == 1 {
				close(downloadEntered)
				select {
				case <-downloadRelease:
				case <-r.Context().Done():
					return
				}
			}
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)

	prov := round5FuncProvider(func(_ context.Context, spec toolchain.ToolSpec) (toolchain.ReleaseInfo, error) {
		return toolchain.ReleaseInfo{
			Version: "1.0.0",
			Asset: &toolchain.ReleaseAsset{
				Version: "1.0.0",
				URL:     srv.URL + "/" + spec.ID + "/1.0.0",
				Format:  toolchain.ArchiveRaw,
				SHA256:  shaHex,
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
		t.Fatalf("pre-install rust-analyzer: %v", err)
	}

	recomputeEntered := make(chan struct{})
	releaseRecompute := make(chan struct{})
	var armHook atomic.Bool
	var hooked atomic.Bool

	app, w, reports := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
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

	select {
	case <-downloadEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("codelldb download never started")
	}

	// Simulate checkLiveSyncPolicy arriving right after policyGen advances to N
	// (while Rust files still exist) BEFORE recomputeProjectToolDemandsAsync has
	// populated demandsByProject[root] — forcing lazy recomputation in checkLiveSyncPolicy!
	armHook.Store(true)
	w.liveToolPolicy.mu.Lock()
	w.liveToolPolicy.policyGen++
	delete(w.liveToolPolicy.demandsByProject, root)
	w.liveToolPolicy.mu.Unlock()

	// Release download so checkLiveSyncPolicy enters lazy recompute on gen N (Rust still on disk)!
	close(downloadRelease)
	select {
	case <-recomputeEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("lazy demand recompute hook never entered")
	}

	// While gen-N lazy recompute is paused unlocked (with stale Rust demands in hand!),
	// delete ALL Rust files and advance tree.revision -> policyGen advances to N+1!
	if err := os.Remove(filepath.Join(root, "Cargo.toml")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, "src", "main.rs")); err != nil {
		t.Fatal(err)
	}
	app.Post(func() {
		if tr := w.project.Get(); tr != nil {
			tr.revision.Set(tr.revision.GetUntracked() + 1)
		}
	})
	app.Settle()

	// Resume gen-N recompute -> MUST notice gen changed, discard stale Rust demands,
	// recompute on gen N+1 (empty demands), and abort commit!
	close(releaseRecompute)

	waitSyncReportSince(t, app, reports, 0, func(rep projectToolSyncReport) bool {
		return len(rep.Languages) == 0
	})
	time.Sleep(100 * time.Millisecond)

	if st, err := mgr.State("codelldb"); err != nil {
		t.Fatalf("mgr.State(codelldb): %v", err)
	} else if st.ActiveVersion != "" {
		t.Fatalf("codelldb was wrongly activated (%q) via stale cross-generation lazy demand cache!", st.ActiveVersion)
	}
}
