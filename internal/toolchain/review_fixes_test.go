package toolchain

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func makeValidTestExecutablePayload(label string) []byte {
	if runtime.GOOS == "windows" {
		return []byte("@echo off\r\necho " + label + "\r\n")
	}
	return []byte("#!/bin/sh\necho " + label + "\n")
}

// TestP0BoundarySymlinkToolDirParentDirAndJunction verifies that symlinks or
// Windows directory junctions on the tool dir, managed tools root, parent dir,
// or version subdir are strictly rejected before writing state.json or pruning,
// leaving external files 100% untouched.
func TestP0BoundarySymlinkToolDirParentDirAndJunction(t *testing.T) {
	provider, srv := newSyncMockServer(t)
	provider.setRelease("ruff", "1.0.0", makeValidTestExecutablePayload("1.0.0"))
	provider.setRelease("ruff", "2.0.0", makeValidTestExecutablePayload("2.0.0"))

	createDirRedirect := func(t *testing.T, linkPath, targetPath string, preferJunction bool) bool {
		t.Helper()
		if preferJunction && runtime.GOOS == "windows" {
			cmd := exec.Command("cmd", "/c", "mklink", "/J", linkPath, targetPath)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Logf("mklink /J unavailable: %v (%s)", err, string(out))
				return false
			}
			return true
		}
		if err := os.Symlink(targetPath, linkPath); err != nil {
			if runtime.GOOS == "windows" {
				// Fallback to Windows directory junction when symlink privileges are restricted.
				cmd := exec.Command("cmd", "/c", "mklink", "/J", linkPath, targetPath)
				if out, jErr := cmd.CombinedOutput(); jErr != nil {
					t.Skipf("neither symlink nor junction available on Windows runner: %v / %v (%s)", err, jErr, string(out))
					return false
				}
				return true
			}
			t.Fatalf("os.Symlink(%q -> %q): %v", linkPath, targetPath, err)
		}
		return true
	}

	assertExternalUntouched := func(t *testing.T, outsideDir, markerPath, wantContent string) {
		t.Helper()
		if _, err := os.Stat(filepath.Join(outsideDir, "state.json")); err == nil {
			t.Fatalf("state.json was unexpectedly created inside external directory %q", outsideDir)
		}
		got, err := os.ReadFile(markerPath)
		if err != nil {
			t.Fatalf("external marker file %q was deleted or unreadable: %v", markerPath, err)
		}
		if string(got) != wantContent {
			t.Fatalf("external marker file altered: got %q, want %q", string(got), wantContent)
		}
	}

	// Case 1: tools/<toolID> is a symlink (or Windows junction) to an external dir.
	t.Run("tool-dir-symlink", func(t *testing.T) {
		outsideDir := t.TempDir()
		marker := filepath.Join(outsideDir, "keep-me.txt")
		if err := os.WriteFile(marker, []byte("precious-user-data"), 0o644); err != nil {
			t.Fatal(err)
		}
		// Also create a version-looking directory inside outsideDir that naive prune would delete.
		outsideSub := filepath.Join(outsideDir, "0.9.0")
		if err := os.MkdirAll(outsideSub, 0o755); err != nil {
			t.Fatal(err)
		}
		outsideSubMarker := filepath.Join(outsideSub, "important.txt")
		if err := os.WriteFile(outsideSubMarker, []byte("do-not-delete"), 0o644); err != nil {
			t.Fatal(err)
		}

		appDir := t.TempDir()
		toolsDir := filepath.Join(appDir, "tools")
		if err := os.MkdirAll(toolsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		createDirRedirect(t, filepath.Join(toolsDir, "ruff"), outsideDir, false)

		mgr := NewManager(appDir,
			WithHTTPClient(srv.Client()),
			WithReleaseProvider(provider),
			WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
		)

		res := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"})
		if res.Action != SyncFailed || !errors.Is(res.Err, ErrUnsafeToolBoundary) {
			t.Fatalf("SyncTool on symlinked tool dir = %+v, want ErrUnsafeToolBoundary", res)
		}
		if _, err := mgr.State("ruff"); !errors.Is(err, ErrUnsafeToolBoundary) {
			t.Fatalf("State on symlinked tool dir = %v, want ErrUnsafeToolBoundary", err)
		}
		if err := mgr.Uninstall("ruff"); !errors.Is(err, ErrUnsafeToolBoundary) {
			t.Fatalf("Uninstall on symlinked tool dir = %v, want ErrUnsafeToolBoundary", err)
		}
		assertExternalUntouched(t, outsideDir, marker, "precious-user-data")
		assertExternalUntouched(t, outsideDir, outsideSubMarker, "do-not-delete")
	})

	// Case 2: Windows directory junction on tools/<toolID> (Windows) / symlink fallback.
	if runtime.GOOS == "windows" {
		t.Run("windows-junction-tool-dir", func(t *testing.T) {
			outsideDir := t.TempDir()
			marker := filepath.Join(outsideDir, "junction-marker.txt")
			if err := os.WriteFile(marker, []byte("junction-safe"), 0o644); err != nil {
				t.Fatal(err)
			}
			appDir := t.TempDir()
			toolsDir := filepath.Join(appDir, "tools")
			if err := os.MkdirAll(toolsDir, 0o755); err != nil {
				t.Fatal(err)
			}
			if !createDirRedirect(t, filepath.Join(toolsDir, "ruff"), outsideDir, true) {
				t.Skip("mklink /J not available")
			}
			mgr := NewManager(appDir,
				WithHTTPClient(srv.Client()),
				WithReleaseProvider(provider),
				WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
			)
			res := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"})
			if res.Action != SyncFailed || !errors.Is(res.Err, ErrUnsafeToolBoundary) {
				t.Fatalf("SyncTool on Windows junction = %+v, want ErrUnsafeToolBoundary", res)
			}
			assertExternalUntouched(t, outsideDir, marker, "junction-safe")
		})
	}

	// Case 3: Managed tools root (appDir/tools) is a symlink to external dir.
	t.Run("managed-root-symlink", func(t *testing.T) {
		outsideDir := t.TempDir()
		marker := filepath.Join(outsideDir, "root-marker.txt")
		if err := os.WriteFile(marker, []byte("root-safe"), 0o644); err != nil {
			t.Fatal(err)
		}
		appDir := t.TempDir()
		createDirRedirect(t, filepath.Join(appDir, "tools"), outsideDir, false)

		mgr := NewManager(appDir,
			WithHTTPClient(srv.Client()),
			WithReleaseProvider(provider),
			WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
		)
		res := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"})
		if res.Action != SyncFailed || !errors.Is(res.Err, ErrUnsafeToolBoundary) {
			t.Fatalf("SyncTool on symlinked tools root = %+v, want ErrUnsafeToolBoundary", res)
		}
		assertExternalUntouched(t, outsideDir, marker, "root-safe")
	})

	// Case 4: Parent directory (appDir OR ancestor parentLink/app) is a symlink to external dir.
	t.Run("parent-dir-symlink", func(t *testing.T) {
		outsideDir := t.TempDir()
		marker := filepath.Join(outsideDir, "parent-marker.txt")
		if err := os.WriteFile(marker, []byte("parent-safe"), 0o644); err != nil {
			t.Fatal(err)
		}
		base := t.TempDir()
		symlinkedAppDir := filepath.Join(base, "app-link")
		createDirRedirect(t, symlinkedAppDir, outsideDir, false)

		mgr := NewManager(symlinkedAppDir,
			WithHTTPClient(srv.Client()),
			WithReleaseProvider(provider),
			WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
		)
		res := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"})
		if res.Action != SyncFailed || !errors.Is(res.Err, ErrUnsafeToolBoundary) {
			t.Fatalf("SyncTool on symlinked parent dir = %+v, want ErrUnsafeToolBoundary", res)
		}
		assertExternalUntouched(t, outsideDir, marker, "parent-safe")

		// Also test grandparent symlink with a pre-existing subdir inside outsideDir.
		preExistingApp := filepath.Join(outsideDir, "nested-app")
		if err := os.MkdirAll(preExistingApp, 0o755); err != nil {
			t.Fatal(err)
		}
		nestedMarker := filepath.Join(preExistingApp, "nested-marker.txt")
		if err := os.WriteFile(nestedMarker, []byte("nested-safe"), 0o644); err != nil {
			t.Fatal(err)
		}
		mgrNested := NewManager(filepath.Join(symlinkedAppDir, "nested-app"),
			WithHTTPClient(srv.Client()),
			WithReleaseProvider(provider),
			WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
		)
		resNested := mgrNested.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"})
		if resNested.Action != SyncFailed || !errors.Is(resNested.Err, ErrUnsafeToolBoundary) {
			t.Fatalf("SyncTool on grandparent symlink with pre-existing subdir = %+v, want ErrUnsafeToolBoundary", resNested)
		}
		assertExternalUntouched(t, preExistingApp, nestedMarker, "nested-safe")
	})

	// Case 5: Unknown non-owned user directory inside tools/<toolID>/ is never deleted by pruning.
	t.Run("prune-never-deletes-unknown-dir", func(t *testing.T) {
		appDir := t.TempDir()
		now := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
		mgr := NewManager(appDir,
			WithHTTPClient(srv.Client()),
			WithReleaseProvider(provider),
			WithClock(func() time.Time { return now }),
			WithCheckInterval(1*time.Hour),
			WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
		)
		provider.setRelease("ruff", "1.0.0", makeValidTestExecutablePayload("1.0.0"))
		if r := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"}); r.Action != SyncInstalled {
			t.Fatalf("install v1 = %+v", r)
		}
		// Plant an unknown non-version folder inside tools/ruff/.
		unknownDir := filepath.Join(mgr.ToolsDir(), "ruff", "user-notes")
		if err := os.MkdirAll(unknownDir, 0o755); err != nil {
			t.Fatal(err)
		}
		noteFile := filepath.Join(unknownDir, "readme.txt")
		if err := os.WriteFile(noteFile, []byte("keep"), 0o644); err != nil {
			t.Fatal(err)
		}
		// Upgrade 1.0.0 -> 2.0.0 -> 3.0.0 so pruning runs.
		provider.setRelease("ruff", "2.0.0", makeValidTestExecutablePayload("2.0.0"))
		now = now.Add(2 * time.Hour)
		if r := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"}); r.Action != SyncUpgraded {
			t.Fatalf("upgrade v2 = %+v", r)
		}
		mgr.ConfirmVersionHealthy("ruff", "2.0.0")
		provider.setRelease("ruff", "3.0.0", makeValidTestExecutablePayload("3.0.0"))
		now = now.Add(2 * time.Hour)
		if r := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"}); r.Action != SyncUpgraded {
			t.Fatalf("upgrade v3 = %+v", r)
		}
		if _, err := os.Stat(filepath.Join(mgr.ToolsDir(), "ruff", "1.0.0")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected obsolete owned version 1.0.0 to be pruned, stat err=%v", err)
		}
		got, err := os.ReadFile(noteFile)
		if err != nil || string(got) != "keep" {
			t.Fatalf("non-owned directory was unexpectedly modified/deleted: err=%v content=%q", err, string(got))
		}
	})
}

// TestP1_1aIntegrityDigestMismatchMissingAndTamperedStaged verifies:
// - GitHub Release digest mismatch is caught (digest is NOT discarded) and preserves v1.
// - Missing trusted digest/checksum fails closed in SyncTool and preserves v1.
// - Companion .sha256 asset succeeds.
// - Tampered staged version directory is detected, cleaned up, and never activated.
// - NPM dist.integrity (SRI) and dist.shasum verification works & rejects mismatches.
func TestP1_1aIntegrityDigestMismatchMissingAndTamperedStaged(t *testing.T) {
	v1Payload := makeValidTestExecutablePayload("1.0.0")
	v1Sum := sha256.Sum256(v1Payload)
	v1Hex := hex.EncodeToString(v1Sum[:])

	v2Payload := makeValidTestExecutablePayload("2.0.0")
	v2Sum := sha256.Sum256(v2Payload)
	v2Hex := hex.EncodeToString(v2Sum[:])

	assetName := "ruff-" + runtime.GOOS + "-" + runtime.GOARCH
	if runtime.GOOS == "windows" {
		assetName += ".exe"
	}

	var mode atomic.Value
	mode.Store("v1-valid")

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m := mode.Load().(string)
		switch r.URL.Path {
		case "/repos/astral-sh/ruff/releases/latest":
			var tag, digest string
			includeCompanion := false
			switch m {
			case "v1-valid":
				tag = "v1.0.0"
				digest = "sha256:" + v1Hex
			case "v2-bad-digest":
				tag = "v2.0.0"
				digest = "sha256:" + strings.Repeat("f", 64)
			case "v2-missing-digest":
				tag = "v2.0.0"
				digest = ""
			case "v2-companion-sha":
				tag = "v2.0.0"
				digest = ""
				includeCompanion = true
			}
			assets := []map[string]any{
				{
					"name":                 assetName,
					"browser_download_url": srv.URL + "/download/" + tag + "/" + assetName,
					"digest":               digest,
				},
			}
			if includeCompanion {
				assets = append(assets, map[string]any{
					"name":                 assetName + ".sha256",
					"browser_download_url": srv.URL + "/download/" + tag + "/" + assetName + ".sha256",
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name":   tag,
				"prerelease": false,
				"assets":     assets,
			})
		case "/download/v1.0.0/" + assetName:
			_, _ = w.Write(v1Payload)
		case "/download/v2.0.0/" + assetName:
			_, _ = w.Write(v2Payload)
		case "/download/v2.0.0/" + assetName + ".sha256":
			_, _ = fmt.Fprintf(w, "%s  %s\n", v2Hex, assetName)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	ghProvider := &GitHubReleaseProvider{
		Client:     srv.Client(),
		APIBaseURL: srv.URL,
		GOOS:       runtime.GOOS,
		GOARCH:     runtime.GOARCH,
	}

	now := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	appDir := t.TempDir()
	mgr := NewManager(appDir,
		WithHTTPClient(srv.Client()),
		WithReleaseProvider(ghProvider),
		WithClock(func() time.Time { return now }),
		WithCheckInterval(1*time.Hour),
		WithFailureCooldown(5*time.Minute),
		WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
	)

	// 1. Install v1.0.0 with valid GitHub Release digest -> succeeds.
	r1 := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"})
	if r1.Action != SyncInstalled || r1.State.ActiveVersion != "1.0.0" {
		t.Fatalf("v1 install with valid digest = %+v, want SyncInstalled 1.0.0", r1)
	}

	// 2. GitHub Release v2.0.0 with mismatched digest -> MUST fail with ErrChecksumMismatch & keep v1.0.0 intact!
	mode.Store("v2-bad-digest")
	now = now.Add(2 * time.Hour)
	rBad := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"})
	if rBad.Action != SyncFailed || !errors.Is(rBad.Err, ErrChecksumMismatch) {
		t.Fatalf("GitHub Release mismatched digest = %+v, want ErrChecksumMismatch", rBad)
	}
	if st, _ := mgr.State("ruff"); st.ActiveVersion != "1.0.0" || st.PendingVersion != "" {
		t.Fatalf("v1 damaged after digest mismatch: %+v", st)
	}

	// 3. GitHub Release v2.0.0 with NO digest and NO companion checksum -> fail-closed ErrMissingChecksum!
	mode.Store("v2-missing-digest")
	now = now.Add(2 * time.Hour)
	rMissing := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"})
	if rMissing.Action != SyncFailed || !errors.Is(rMissing.Err, ErrMissingChecksum) {
		t.Fatalf("GitHub Release missing digest = %+v, want ErrMissingChecksum", rMissing)
	}
	if st, _ := mgr.State("ruff"); st.ActiveVersion != "1.0.0" {
		t.Fatalf("v1 damaged after missing checksum: %+v", st)
	}

	// 4. Stage v2.0.0 using valid companion .sha256 while active, then TAMPER with staged binary on disk!
	mode.Store("v2-companion-sha")
	now = now.Add(2 * time.Hour)
	rStaged := mgr.SyncTool(context.Background(), SyncToolRequest{
		ToolID:   "ruff",
		IsActive: func(string) bool { return true },
	})
	if rStaged.Action != SyncStaged || rStaged.State.PendingVersion != "2.0.0" {
		t.Fatalf("stage with companion sha256 = %+v, want SyncStaged 2.0.0", rStaged)
	}
	stagedBin := filepath.Join(mgr.ToolsDir(), "ruff", "2.0.0", filepath.FromSlash(rStaged.State.PendingBinary))
	if err := os.WriteFile(stagedBin, makeValidTestExecutablePayload("tampered-2.0.0"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.ActivatePending("ruff"); !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("ActivatePending on tampered staged binary = %v, want ErrChecksumMismatch", err)
	}
	if st, _ := mgr.State("ruff"); st.ActiveVersion != "1.0.0" || st.PendingVersion != "" {
		t.Fatalf("state after tampered pending rejection = %+v, want active=1.0.0 pending=''", st)
	}
	if _, err := os.Stat(filepath.Join(mgr.ToolsDir(), "ruff", "2.0.0")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("damaged staged directory was not cleaned up: err=%v", err)
	}

	// 5. Verify SRI integrity (sha512-...) and npm dist.shasum fallback.
	tmpFile := filepath.Join(t.TempDir(), "pkg.tgz")
	raw := []byte("npm-tarball-content")
	if err := os.WriteFile(tmpFile, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	sum256 := sha256.Sum256(raw)
	sum512 := sha512.Sum512(raw)
	sri512 := "sha512-" + base64.StdEncoding.EncodeToString(sum512[:])
	if err := verifyArchiveIntegrity(tmpFile, hex.EncodeToString(sum256[:]), "", sri512, true); err != nil {
		t.Fatalf("valid SRI sha512 rejected: %v", err)
	}
	badSRI := "sha512-" + base64.StdEncoding.EncodeToString(make([]byte, sha512.Size))
	if err := verifyArchiveIntegrity(tmpFile, hex.EncodeToString(sum256[:]), "", badSRI, true); !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("mismatched SRI sha512 = %v, want ErrChecksumMismatch", err)
	}
	sum1 := sha1.Sum(raw)
	sri1 := "sha1-" + base64.StdEncoding.EncodeToString(sum1[:])
	if err := verifyArchiveIntegrity(tmpFile, hex.EncodeToString(sum256[:]), "", sri1, true); err != nil {
		t.Fatalf("valid SRI sha1 rejected: %v", err)
	}
}

// TestP1_1bManagedWrapperUsesIsolatedAbsoluteRuntimeAndCleansPath verifies that
// managed wrapper scripts bind an isolated absolute runtime path and never
// execute a fake `node` located in a forbidden third-party IDE extension dir.
func TestP1_1bManagedWrapperUsesIsolatedAbsoluteRuntimeAndCleansPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell wrapper execution test")
	}
	tmp := t.TempDir()
	forbiddenDir := filepath.Join(tmp, ".vscode", "extensions", "ms-vscode.js-debug", "bin")
	legitDir := filepath.Join(tmp, "usr", "local", "bin")
	if err := os.MkdirAll(forbiddenDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(legitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	poisonMarker := filepath.Join(tmp, "poison-node-ran")
	legitMarker := filepath.Join(tmp, "legit-node-ran")

	poisonNode := filepath.Join(forbiddenDir, "node")
	if err := os.WriteFile(poisonNode, []byte("#!/bin/sh\necho poison > '"+poisonMarker+"'\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	legitNode := filepath.Join(legitDir, "node")
	if err := os.WriteFile(legitNode, []byte("#!/bin/sh\necho legit > '"+legitMarker+"'\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	origPath := os.Getenv("PATH")
	t.Setenv("PATH", forbiddenDir+string(os.PathListSeparator)+legitDir+string(os.PathListSeparator)+origPath)

	// CleanPathEnv must strip forbidden third-party dir and preserve legitDir.
	cleaned := CleanPathEnv(os.Getenv("PATH"), filepath.Join(tmp, "nativeidea", "tools"))
	if strings.Contains(cleaned, ".vscode") {
		t.Fatalf("CleanPathEnv leaked third-party IDE directory: %q", cleaned)
	}
	if !strings.Contains(cleaned, legitDir) {
		t.Fatalf("CleanPathEnv dropped legitimate runtime dir %q: %q", legitDir, cleaned)
	}

	// Install js-debug (NodeEntryPoint) via Manager with poisoned PATH.
	zipBytes := makeTestZipBytes(t, "js-debug/src/dapDebugServer.js", []byte("// dap server\n"))
	sum := sha256.Sum256(zipBytes)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(zipBytes)
	}))
	defer srv.Close()

	appDir := t.TempDir()
	mgr := NewManager(appDir, WithHTTPClient(srv.Client()), WithAllowedDownloadHosts(srv.URL))
	spec, _ := LookupSpec("js-debug")
	st, err := mgr.Install(context.Background(), spec, ReleaseAsset{
		Version: "1.0.0",
		URL:     srv.URL + "/js-debug.zip",
		SHA256:  hex.EncodeToString(sum[:]),
		Format:  ArchiveZip,
	}, nil)
	if err != nil {
		t.Fatalf("Install js-debug: %v", err)
	}
	wrapperPath := filepath.Join(mgr.ToolsDir(), "js-debug", "1.0.0", filepath.FromSlash(st.ActiveBinary))
	wrapperText, err := os.ReadFile(wrapperPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(wrapperText), legitNode) {
		t.Fatalf("wrapper script did not embed isolated absolute runtime %q:\n%s", legitNode, string(wrapperText))
	}
	if strings.Contains(string(wrapperText), poisonNode) {
		t.Fatalf("wrapper script embedded forbidden third-party runtime %q", poisonNode)
	}

	// Execute the wrapper with forbiddenDir STILL prepended to ambient PATH!
	cmd := exec.Command(wrapperPath)
	cmd.Env = []string{"PATH=" + forbiddenDir + ":" + origPath}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("wrapper execution failed: %v (%s)", err, string(out))
	}
	if _, err := os.Stat(poisonMarker); err == nil {
		t.Fatal("managed wrapper executed fake node from forbidden third-party IDE directory")
	}
	if _, err := os.Stat(legitMarker); err != nil {
		t.Fatalf("managed wrapper did not invoke isolated legit node: %v", err)
	}
}

// TestP1_2aCancelDuringStagingAndPinBlocksPendingActivation verifies:
// - Canceling during staging never activates the candidate version.
// - Pinning to 1.0.0 blocks ActivatePending from promoting 2.0.0.
func TestP1_2aCancelDuringStagingAndPinBlocksPendingActivation(t *testing.T) {
	provider, srv := newSyncMockServer(t)
	provider.setRelease("ruff", "1.0.0", makeValidTestExecutablePayload("1.0.0"))

	now := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	appDir := t.TempDir()
	mgr := NewManager(appDir,
		WithHTTPClient(srv.Client()),
		WithReleaseProvider(provider),
		WithClock(func() time.Time { return now }),
		WithCheckInterval(1*time.Hour),
		WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
	)

	if r := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"}); r.Action != SyncInstalled {
		t.Fatalf("install v1 = %+v", r)
	}

	// Case 1: Cancel during staging download -> must NOT activate 2.0.0.
	provider.setRelease("ruff", "2.0.0", makeValidTestExecutablePayload("2.0.0"))
	now = now.Add(2 * time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	downloadStarted := make(chan struct{})
	releaseDownload := make(chan struct{})
	provider.onDownload = func(toolID string) {
		close(downloadStarted)
		<-releaseDownload
	}
	doneCh := make(chan SyncToolResult, 1)
	go func() {
		doneCh <- mgr.SyncTool(ctx, SyncToolRequest{ToolID: "ruff"})
	}()
	<-downloadStarted
	cancel()
	close(releaseDownload)
	resCancel := <-doneCh
	if resCancel.Action != SyncFailed || !errors.Is(resCancel.Err, context.Canceled) {
		t.Fatalf("canceled staging result = %+v, want context.Canceled", resCancel)
	}
	// Give background goroutine a moment to settle, then verify 1.0.0 stayed active.
	time.Sleep(50 * time.Millisecond)
	if st, _ := mgr.State("ruff"); st.ActiveVersion != "1.0.0" {
		t.Fatalf("canceled staging unexpectedly activated %q", st.ActiveVersion)
	}
	provider.onDownload = nil

	// Case 2: Stage 2.0.0 while active, then pin 1.0.0 -> ActivatePending MUST reject!
	now = now.Add(2 * time.Hour)
	rStage := mgr.SyncTool(context.Background(), SyncToolRequest{
		ToolID:   "ruff",
		IsActive: func(string) bool { return true },
	})
	if rStage.Action != SyncStaged || rStage.State.PendingVersion != "2.0.0" {
		t.Fatalf("stage v2 = %+v, want SyncStaged", rStage)
	}
	if _, err := mgr.SetPinnedVersion("ruff", "1.0.0"); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.ActivatePending("ruff"); !errors.Is(err, ErrVersionPinned) {
		t.Fatalf("ActivatePending after pinning 1.0.0 = %v, want ErrVersionPinned", err)
	}
	if st, _ := mgr.State("ruff"); st.ActiveVersion != "1.0.0" {
		t.Fatalf("active version changed despite pin: %+v", st)
	}
}

// TestP1_2bDualManagerSharedRootDedupRefcountAndFlightIsolation verifies:
// - Two Managers sharing one appDataDir deduplicate concurrent downloads to 1.
// - A version held via AcquireVersion on Manager 1 cannot be deleted by Manager 2's pruning.
// - Different pin/policy requests do not share single-flight results.
// - A canceling flight is evicted immediately so a new caller starts a fresh healthy flight.
func TestP1_2bDualManagerSharedRootDedupRefcountAndFlightIsolation(t *testing.T) {
	provider, srv := newSyncMockServer(t)
	provider.setRelease("ruff", "1.0.0", makeValidTestExecutablePayload("1.0.0"))

	now := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	var nowMu sync.Mutex
	clock := func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return now
	}

	appDir := t.TempDir()
	mgr1 := NewManager(appDir,
		WithHTTPClient(srv.Client()),
		WithReleaseProvider(provider),
		WithClock(clock),
		WithCheckInterval(1*time.Hour),
		WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
	)
	mgr2 := NewManager(appDir,
		WithHTTPClient(srv.Client()),
		WithReleaseProvider(provider),
		WithClock(clock),
		WithCheckInterval(1*time.Hour),
		WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
	)

	// 1. Cross-Manager concurrent download deduplication.
	gate := make(chan struct{})
	var dlCount atomic.Int32
	provider.onDownload = func(toolID string) {
		if dlCount.Add(1) == 1 {
			<-gate
		}
	}
	var r1, r2 SyncToolResult
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		r1 = mgr1.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"})
	}()
	go func() {
		defer wg.Done()
		r2 = mgr2.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"})
	}()
	deadline := time.Now().Add(3 * time.Second)
	for dlCount.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(25 * time.Millisecond)
	close(gate)
	wg.Wait()
	provider.onDownload = nil

	if provider.downloads("ruff") != 1 {
		t.Fatalf("dual Managers downloaded %d times, want 1", provider.downloads("ruff"))
	}
	if r1.Action != SyncInstalled || r2.Action != SyncInstalled || (!r1.Deduplicated && !r2.Deduplicated) {
		t.Fatalf("dual Manager results = r1:%+v r2:%+v, want both installed with one deduplicated", r1, r2)
	}

	// 2. Manager 1 holds v1.0.0 in use -> Manager 2's SyncTool MUST stage 2.0.0
	// without activating (shared-directory-level busy guard), and even direct
	// installs 2.0.0 -> 3.0.0 MUST NOT delete held v1.0.0!
	releaseV1 := mgr1.AcquireVersion("ruff", "1.0.0")
	v1Dir := filepath.Join(mgr1.ToolsDir(), "ruff", "1.0.0")

	provider.setRelease("ruff", "2.0.0", makeValidTestExecutablePayload("2.0.0"))
	nowMu.Lock()
	now = now.Add(2 * time.Hour)
	nowMu.Unlock()
	if res := mgr2.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"}); res.Action != SyncStaged || res.State.ActiveVersion != "1.0.0" || res.State.PendingVersion != "2.0.0" {
		t.Fatalf("mgr2 SyncTool while mgr1 holds 1.0.0 = %+v, want SyncStaged with active=1.0.0 pending=2.0.0", res)
	}
	if _, err := mgr2.ActivatePending("ruff"); !errors.Is(err, ErrToolInUse) {
		t.Fatalf("mgr2 ActivatePending while mgr1 holds 1.0.0 = %v, want ErrToolInUse", err)
	}
	// Even direct Install of 2.0.0 and 3.0.0 on mgr2 must NEVER prune held 1.0.0!
	ruffSpec, _ := LookupSpec("ruff")
	if _, err := mgr2.InstallLatest(context.Background(), ruffSpec, nil); err != nil {
		t.Fatalf("mgr2 direct install 2.0.0: %v", err)
	}
	provider.setRelease("ruff", "3.0.0", makeValidTestExecutablePayload("3.0.0"))
	if _, err := mgr2.InstallLatest(context.Background(), ruffSpec, nil); err != nil {
		t.Fatalf("mgr2 direct install 3.0.0: %v", err)
	}
	if _, err := os.Stat(v1Dir); err != nil {
		t.Fatalf("v1.0.0 directory was deleted while Manager 1 still held AcquireVersion: %v", err)
	}

	// Release v1.0.0 and upgrade to 4.0.0 -> v1.0.0 is now safely pruned.
	releaseV1()
	provider.setRelease("ruff", "4.0.0", makeValidTestExecutablePayload("4.0.0"))
	nowMu.Lock()
	now = now.Add(2 * time.Hour)
	nowMu.Unlock()
	if res := mgr2.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"}); res.Action != SyncUpgraded {
		t.Fatalf("mgr2 upgrade to 4.0.0 = %+v", res)
	}
	if _, err := os.Stat(v1Dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected released v1.0.0 to be pruned on next upgrade, stat err=%v", err)
	}
	mgr2.ConfirmVersionHealthy("ruff", "4.0.0")

	// 3. Policy-incompatible requests (pinned vs unpinned) MUST NOT share a flight!
	provider.setRelease("ruff", "5.0.0", makeValidTestExecutablePayload("5.0.0"))
	nowMu.Lock()
	now = now.Add(2 * time.Hour)
	nowMu.Unlock()
	upgradeGate := make(chan struct{})
	upgradeStarted := make(chan struct{})
	provider.onDownload = func(toolID string) {
		select {
		case <-upgradeStarted:
		default:
			close(upgradeStarted)
		}
		<-upgradeGate
	}
	unpinnedDone := make(chan SyncToolResult, 1)
	go func() {
		unpinnedDone <- mgr1.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"})
	}()
	<-upgradeStarted
	pinnedRes := mgr2.SyncTool(context.Background(), SyncToolRequest{
		ToolID:        "ruff",
		PinnedVersion: "4.0.0",
	})
	close(upgradeGate)
	unpinnedRes := <-unpinnedDone
	provider.onDownload = nil
	if pinnedRes.Action != SyncSkippedPinned || pinnedRes.Deduplicated {
		t.Fatalf("pinned caller joined unpinned upgrade flight: %+v", pinnedRes)
	}
	if unpinnedRes.Action != SyncUpgraded || unpinnedRes.State.ActiveVersion != "5.0.0" {
		t.Fatalf("unpinned upgrade = %+v, want 5.0.0", unpinnedRes)
	}
	mgr1.ConfirmVersionHealthy("ruff", "5.0.0")

	// 4. Canceling flight is evicted so an immediately following caller does NOT inherit cancellation.
	provider.setRelease("ruff", "6.0.0", makeValidTestExecutablePayload("6.0.0"))
	nowMu.Lock()
	now = now.Add(2 * time.Hour)
	nowMu.Unlock()
	var callNum atomic.Int32
	firstStarted := make(chan struct{})
	firstBlock := make(chan struct{})
	provider.onDownload = func(toolID string) {
		if callNum.Add(1) == 1 {
			close(firstStarted)
			<-firstBlock
		}
	}
	ctx1, cancel1 := context.WithCancel(context.Background())
	c1Done := make(chan SyncToolResult, 1)
	go func() {
		c1Done <- mgr1.SyncTool(ctx1, SyncToolRequest{ToolID: "ruff"})
	}()
	<-firstStarted
	cancel1()
	rCancel := <-c1Done
	if rCancel.Action != SyncFailed || !errors.Is(rCancel.Err, context.Canceled) {
		t.Fatalf("first canceled caller = %+v", rCancel)
	}
	// Caller 2 starts immediately while first goroutine is STILL blocked on firstBlock!
	rFresh := mgr2.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"})
	close(firstBlock)
	provider.onDownload = nil
	if rFresh.Action != SyncUpgraded || rFresh.State.ActiveVersion != "6.0.0" || rFresh.Deduplicated {
		t.Fatalf("fresh caller after canceled flight = %+v, want independent upgrade to 6.0.0", rFresh)
	}
}

// TestP1_3aChannelNPMCheckAntiDowngradeAndRollbackSuppression verifies:
// - NPM-channel tool checks npm registry after 48h and locks exact version.
// - Anti-downgrade rejects an install that reports version <= activeVersion.
// - Rollback suppresses the rejected version until a newer version arrives.
func TestP1_3aChannelNPMCheckAntiDowngradeAndRollbackSuppression(t *testing.T) {
	// 1. NPM channel query after 48h via CompositeReleaseProvider.
	t.Run("npm-registry-check-after-48h", func(t *testing.T) {
		var npmQueries atomic.Int32
		npmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/@vtsls/language-server/latest" {
				npmQueries.Add(1)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"version": "2.5.0",
					"dist": map[string]any{
						"tarball":   "https://registry.npmjs.org/@vtsls/language-server/-/language-server-2.5.0.tgz",
						"integrity": "sha512-" + base64.StdEncoding.EncodeToString(make([]byte, sha512.Size)),
					},
				})
				return
			}
			http.NotFound(w, r)
		}))
		defer npmSrv.Close()

		now := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
		appDir := t.TempDir()
		composite := &CompositeReleaseProvider{
			NPM: &NPMRegistryProvider{Client: npmSrv.Client(), BaseURL: npmSrv.URL},
		}
		mgr := NewManager(appDir,
			WithHTTPClient(npmSrv.Client()),
			WithReleaseProvider(composite),
			WithClock(func() time.Time { return now }),
			WithCheckInterval(24*time.Hour),
			WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
		)

		// Pre-populate managed vtsls at 1.0.0 with LastCheckedAt = now.
		vtslsSpec, _ := LookupSpec("vtsls")
		if !mgr.CanCheckUpdates(vtslsSpec) {
			t.Fatal("vtsls (npm PreferPackage) must report CanCheckUpdates == true")
		}
		v1Dir := filepath.Join(mgr.ToolsDir(), "vtsls", "1.0.0")
		if err := os.MkdirAll(v1Dir, 0o755); err != nil {
			t.Fatal(err)
		}
		binName := platformBinaryName("vtsls")
		if err := os.WriteFile(filepath.Join(v1Dir, binName), makeValidTestExecutablePayload("1.0.0"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := mgr.writeStateLocked(ToolState{
			ToolID:        "vtsls",
			ActiveVersion: "1.0.0",
			ActiveBinary:  binName,
			LastCheckedAt: now,
		}); err != nil {
			t.Fatal(err)
		}

		// Advance 48h and check for updates -> must query npm registry and discover 2.5.0!
		now = now.Add(48 * time.Hour)
		st, checked, err := mgr.CheckForUpdates(context.Background(), vtslsSpec, CheckOptions{})
		if err != nil || !checked {
			t.Fatalf("CheckForUpdates after 48h = checked:%v err:%v", checked, err)
		}
		if npmQueries.Load() != 1 || st.LatestAvailableVersion != "2.5.0" || !HasUpdate(st) {
			t.Fatalf("npm check result = queries:%d latest:%q HasUpdate:%v", npmQueries.Load(), st.LatestAvailableVersion, HasUpdate(st))
		}
		if pinned := pinNPMPackagesVersion(vtslsSpec.PackageInstall.NPMPackages, st.LatestAvailableVersion); pinned[0] != "@vtsls/language-server@2.5.0" {
			t.Fatalf("pinNPMPackagesVersion = %v, want @vtsls/language-server@2.5.0", pinned)
		}
	})

	// 2. Anti-downgrade: dlv queries v3.0.0, fake `go install` lands binary reporting v1.0.0 -> rejected, v2.0.0 preserved!
	if runtime.GOOS != "windows" {
		t.Run("anti-downgrade-actual-installed-version", func(t *testing.T) {
			tmp := t.TempDir()
			fakeBinDir := filepath.Join(tmp, "bin")
			if err := os.MkdirAll(fakeBinDir, 0o755); err != nil {
				t.Fatal(err)
			}
			// Fake `go` writes a dlv binary whose `dlv version` prints 1.0.0 despite @v3.0.0 requested!
			fakeGo := filepath.Join(fakeBinDir, "go")
			goScript := `#!/bin/sh
if [ "$1" = "install" ]; then
  cat > "$GOBIN/dlv" <<'EOF'
#!/bin/sh
echo "Delve Debugger Version: 1.0.0"
EOF
  chmod +x "$GOBIN/dlv"
  exit 0
fi
exit 1
`
			if err := os.WriteFile(fakeGo, []byte(goScript), 0o755); err != nil {
				t.Fatal(err)
			}

			goProxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewEncoder(w).Encode(map[string]any{"Version": "v3.0.0"})
			}))
			defer goProxySrv.Close()

			now := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
			appDir := t.TempDir()
			mgr := NewManager(appDir,
				WithHTTPClient(goProxySrv.Client()),
				WithClock(func() time.Time { return now }),
				WithCheckInterval(1*time.Hour),
				WithLookPath(func(name string) (string, error) {
					if name == "go" {
						return fakeGo, nil
					}
					return "", os.ErrNotExist
				}),
			)
			// Wire default-style CompositeReleaseProvider (not customProvider) with GoProxy pointing to mock.
			mgr.provider = &CompositeReleaseProvider{
				GoProxy: &GoProxyReleaseProvider{Client: goProxySrv.Client(), BaseURL: goProxySrv.URL},
			}
			mgr.customProvider = false

			// Pre-install managed dlv at 2.0.0.
			v2Dir := filepath.Join(mgr.ToolsDir(), "dlv", "2.0.0")
			if err := os.MkdirAll(v2Dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(v2Dir, "dlv"), makeValidTestExecutablePayload("2.0.0"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := mgr.writeStateLocked(ToolState{
				ToolID:        "dlv",
				ActiveVersion: "2.0.0",
				ActiveBinary:  "dlv",
				LastCheckedAt: now.Add(-48 * time.Hour),
			}); err != nil {
				t.Fatal(err)
			}

			res := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "dlv"})
			if res.Action != SyncFailed || !errors.Is(res.Err, ErrDowngradeRejected) {
				t.Fatalf("downgrade install result = %+v, want ErrDowngradeRejected", res)
			}
			if st, _ := mgr.State("dlv"); st.ActiveVersion != "2.0.0" {
				t.Fatalf("dlv was downgraded! active=%q, want 2.0.0", st.ActiveVersion)
			}
		})
	}

	// 3. Rollback suppression prevents immediately reinstalling rejected version until newer version exists.
	t.Run("rollback-suppresses-reinstall-until-newer", func(t *testing.T) {
		provider, srv := newSyncMockServer(t)
		provider.setRelease("ruff", "1.0.0", makeValidTestExecutablePayload("1.0.0"))
		now := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
		appDir := t.TempDir()
		mgr := NewManager(appDir,
			WithHTTPClient(srv.Client()),
			WithReleaseProvider(provider),
			WithClock(func() time.Time { return now }),
			WithCheckInterval(1*time.Hour),
			WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
		)

		if r := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"}); r.Action != SyncInstalled {
			t.Fatalf("install v1 = %+v", r)
		}
		provider.setRelease("ruff", "2.0.0", makeValidTestExecutablePayload("2.0.0"))
		now = now.Add(2 * time.Hour)
		if r := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"}); r.Action != SyncUpgraded {
			t.Fatalf("upgrade v2 = %+v", r)
		}

		// User manually rolls back 2.0.0 -> 1.0.0.
		rolled, err := mgr.Rollback("ruff")
		if err != nil || rolled.ActiveVersion != "1.0.0" {
			t.Fatalf("Rollback = %+v err=%v", rolled, err)
		}

		// Next auto-sync (even past cooldown) MUST skip rejected 2.0.0!
		now = now.Add(48 * time.Hour)
		dlBefore := provider.downloads("ruff")
		rSkip := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"})
		if rSkip.Action != SyncSkippedRejected || rSkip.State.ActiveVersion != "1.0.0" {
			t.Fatalf("sync after rollback = %+v, want SyncSkippedRejected at 1.0.0", rSkip)
		}
		if provider.downloads("ruff") != dlBefore {
			t.Fatalf("rejected version 2.0.0 was re-downloaded")
		}

		// Publish 3.0.0 -> auto-sync now upgrades cleanly to 3.0.0!
		provider.setRelease("ruff", "3.0.0", makeValidTestExecutablePayload("3.0.0"))
		now = now.Add(48 * time.Hour)
		rNew := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"})
		if rNew.Action != SyncUpgraded || rNew.State.ActiveVersion != "3.0.0" {
			t.Fatalf("sync when 3.0.0 arrives = %+v, want SyncUpgraded 3.0.0", rNew)
		}
	})
}

// TestP1_3bPrereleaseFlagZeroByteRejectAndFirstStartAutoRollback verifies:
// - Numeric tag with GitHub prerelease:true is NOT treated as stable upgrade.
// - 0-byte empty file with valid SHA-256 is rejected with ErrInvalidExecutable.
// - Corrupt non-executable bytes with valid SHA-256 are rejected.
// - First-start failure auto-rolls back newly promoted version & suppresses it.
// - Windows/cross-platform active file handle simulation stages cleanly without disturbing v1.
func TestP1_3bPrereleaseFlagZeroByteRejectAndFirstStartAutoRollback(t *testing.T) {
	v1Payload := makeValidTestExecutablePayload("1.0.0")
	v1Sum := sha256.Sum256(v1Payload)
	v1Hex := hex.EncodeToString(v1Sum[:])

	v2Payload := makeValidTestExecutablePayload("2.0.0")
	v2Sum := sha256.Sum256(v2Payload)
	v2Hex := hex.EncodeToString(v2Sum[:])

	emptySum := sha256.Sum256(nil)
	emptyHex := hex.EncodeToString(emptySum[:])

	garbagePayload := []byte("NOT_AN_EXECUTABLE_BINARY_HEADER_1234567890")
	garbageSum := sha256.Sum256(garbagePayload)
	garbageHex := hex.EncodeToString(garbageSum[:])

	assetName := "ruff-" + runtime.GOOS + "-" + runtime.GOARCH
	if runtime.GOOS == "windows" {
		assetName += ".exe"
	}

	var mode atomic.Value
	mode.Store("v1")
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m := mode.Load().(string)
		switch r.URL.Path {
		case "/repos/astral-sh/ruff/releases/latest":
			switch m {
			case "v1":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"tag_name":   "v1.0.0",
					"prerelease": false,
					"assets": []map[string]any{{
						"name":                 assetName,
						"browser_download_url": srv.URL + "/bin/v1",
						"digest":               "sha256:" + v1Hex,
					}},
				})
			case "numeric-prerelease":
				// Pure numeric tag "2.0.0" but GitHub marks prerelease: true!
				_ = json.NewEncoder(w).Encode(map[string]any{
					"tag_name":   "2.0.0",
					"prerelease": true,
					"assets": []map[string]any{{
						"name":                 assetName,
						"browser_download_url": srv.URL + "/bin/v2",
						"digest":               "sha256:" + v2Hex,
					}},
				})
			case "zero-byte":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"tag_name":   "v2.0.0",
					"prerelease": false,
					"assets": []map[string]any{{
						"name":                 assetName,
						"browser_download_url": srv.URL + "/bin/empty",
						"digest":               "sha256:" + emptyHex,
					}},
				})
			case "garbage":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"tag_name":   "v2.0.0",
					"prerelease": false,
					"assets": []map[string]any{{
						"name":                 assetName,
						"browser_download_url": srv.URL + "/bin/garbage",
						"digest":               "sha256:" + garbageHex,
					}},
				})
			case "v2-valid":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"tag_name":   "v2.0.0",
					"prerelease": false,
					"assets": []map[string]any{{
						"name":                 assetName,
						"browser_download_url": srv.URL + "/bin/v2",
						"digest":               "sha256:" + v2Hex,
					}},
				})
			}
		case "/bin/v1":
			_, _ = w.Write(v1Payload)
		case "/bin/v2":
			_, _ = w.Write(v2Payload)
		case "/bin/empty":
			w.WriteHeader(http.StatusOK) // 0 bytes!
		case "/bin/garbage":
			_, _ = w.Write(garbagePayload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	ghProvider := &GitHubReleaseProvider{
		Client:     srv.Client(),
		APIBaseURL: srv.URL,
		GOOS:       runtime.GOOS,
		GOARCH:     runtime.GOARCH,
	}

	now := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	appDir := t.TempDir()
	mgr := NewManager(appDir,
		WithHTTPClient(srv.Client()),
		WithReleaseProvider(ghProvider),
		WithClock(func() time.Time { return now }),
		WithCheckInterval(1*time.Hour),
		WithFailureCooldown(5*time.Minute),
		WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
	)

	r1 := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"})
	if r1.Action != SyncInstalled || r1.State.ActiveVersion != "1.0.0" {
		t.Fatalf("install v1 = %+v", r1)
	}

	// 1. Numeric tag "2.0.0" with prerelease: true -> skipped as incompatible!
	mode.Store("numeric-prerelease")
	now = now.Add(2 * time.Hour)
	rPre := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"})
	if rPre.Action != SyncSkippedIncompatible || !errors.Is(rPre.Err, ErrIncompatibleVersion) {
		t.Fatalf("numeric prerelease sync = %+v, want SyncSkippedIncompatible", rPre)
	}
	if st, _ := mgr.State("ruff"); st.ActiveVersion != "1.0.0" {
		t.Fatalf("numeric prerelease upgraded active version: %+v", st)
	}

	// 2. 0-byte empty file with matching SHA-256 -> rejected with ErrInvalidExecutable!
	mode.Store("zero-byte")
	now = now.Add(2 * time.Hour)
	rEmpty := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"})
	if rEmpty.Action != SyncFailed || !errors.Is(rEmpty.Err, ErrInvalidExecutable) {
		t.Fatalf("0-byte file sync = %+v, want ErrInvalidExecutable", rEmpty)
	}
	if st, _ := mgr.State("ruff"); st.ActiveVersion != "1.0.0" {
		t.Fatalf("0-byte file replaced active version: %+v", st)
	}

	// 3. Garbage non-executable bytes with matching SHA-256 -> rejected with ErrInvalidExecutable!
	mode.Store("garbage")
	now = now.Add(2 * time.Hour)
	rGarb := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"})
	if rGarb.Action != SyncFailed || !errors.Is(rGarb.Err, ErrInvalidExecutable) {
		t.Fatalf("garbage file sync = %+v, want ErrInvalidExecutable", rGarb)
	}

	// 4. Simulate Windows-style locked running v1 binary: keep open file handle to v1 while staging v2!
	mode.Store("v2-valid")
	now = now.Add(2 * time.Hour)
	v1Handle, err := os.Open(r1.Resolution.Path)
	if err != nil {
		t.Fatalf("open v1 handle: %v", err)
	}
	releaseRef := mgr.AcquireVersion("ruff", "1.0.0")
	rStaged := mgr.SyncTool(context.Background(), SyncToolRequest{
		ToolID:   "ruff",
		IsActive: func(string) bool { return true },
	})
	if rStaged.Action != SyncStaged || rStaged.State.PendingVersion != "2.0.0" {
		_ = v1Handle.Close()
		releaseRef()
		t.Fatalf("staging with open v1 handle = %+v, want SyncStaged 2.0.0", rStaged)
	}
	// Verify v1 handle is still readable and untouched.
	buf := make([]byte, len(v1Payload))
	if _, err := v1Handle.ReadAt(buf, 0); err != nil || !bytes.Equal(buf, v1Payload) {
		_ = v1Handle.Close()
		releaseRef()
		t.Fatalf("v1 handle corrupted while staging v2: err=%v", err)
	}
	_ = v1Handle.Close()
	releaseRef()

	// Activate v2.0.0 -> PendingVerificationVersion is set to "2.0.0".
	act, err := mgr.ActivatePending("ruff")
	if err != nil || act.ActiveVersion != "2.0.0" || act.PendingVerificationVersion != "2.0.0" {
		t.Fatalf("ActivatePending = %+v err=%v, want active=2.0.0 pendingVerification=2.0.0", act, err)
	}

	// 5. First-start/handshake failure on 2.0.0 -> auto-rollback to 1.0.0 + suppress 2.0.0!
	rolled, didRollback, err := mgr.ReportVersionStartFailure("ruff", "2.0.0")
	if err != nil || !didRollback || rolled.ActiveVersion != "1.0.0" {
		t.Fatalf("ReportVersionStartFailure = rolled:%+v didRollback:%v err=%v", rolled, didRollback, err)
	}
	now = now.Add(48 * time.Hour)
	rSuppressed := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"})
	if rSuppressed.Action != SyncSkippedRejected {
		t.Fatalf("sync after auto-rollback = %+v, want SyncSkippedRejected", rSuppressed)
	}
}
