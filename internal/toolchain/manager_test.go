package toolchain

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func makeTarGz(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, content := range files {
		hdr := &tar.Header{
			Name: name,
			Mode: 0o755,
			Size: int64(len(content)),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("write tar header %s: %v", name, err)
		}
		if _, err := tw.Write(content); err != nil {
			t.Fatalf("write tar body %s: %v", name, err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("close gzip: %v", err)
	}
	return buf.Bytes()
}

func makeZip(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("create zip entry %s: %v", name, err)
		}
		if _, err := w.Write(content); err != nil {
			t.Fatalf("write zip entry %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	return buf.Bytes()
}

func writeExecutable(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatalf("write executable %s: %v", path, err)
	}
}

func TestApplyGitHubMirror(t *testing.T) {
	got := ApplyGitHubMirror("https://github.com/astral-sh/ruff/releases/download/0.9.0/ruff.tar.gz", "https://gh-proxy.com/")
	want := "https://gh-proxy.com/https://github.com/astral-sh/ruff/releases/download/0.9.0/ruff.tar.gz"
	if got != want {
		t.Fatalf("ApplyGitHubMirror = %q, want %q", got, want)
	}
	// Prefix without trailing slash should normalize identically.
	got2 := ApplyGitHubMirror("https://github.com/astral-sh/ruff/releases/download/0.9.0/ruff.tar.gz", "https://gh-proxy.com")
	if got2 != want {
		t.Fatalf("ApplyGitHubMirror without trailing slash = %q, want %q", got2, want)
	}
	// Non-GitHub URLs are not rewritten.
	other := "https://example.com/tool.tar.gz"
	if ApplyGitHubMirror(other, "https://gh-proxy.com/") != other {
		t.Fatalf("ApplyGitHubMirror unexpectedly rewrote non-GitHub URL")
	}
	// Empty mirror leaves URL unchanged.
	gh := "https://github.com/astral-sh/ruff/releases/download/0.9.0/ruff.tar.gz"
	if ApplyGitHubMirror(gh, "") != gh {
		t.Fatalf("ApplyGitHubMirror with empty prefix rewrote URL")
	}
}

func TestMirrorPrefixDownloadInstallUpgradeRollbackAndPrune(t *testing.T) {
	binName := platformBinaryName("ruff")
	v1Archive := makeTarGz(t, map[string][]byte{"ruff-0.8.0/" + binName: []byte("#!/bin/sh\necho 0.8.0\n")})
	v2Archive := makeZip(t, map[string][]byte{binName: []byte("#!/bin/sh\necho 0.9.0\n")})
	v3Binary := []byte("#!/bin/sh\necho 0.10.0\n")

	var mirroredPaths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mirroredPaths = append(mirroredPaths, r.URL.Path)
		switch {
		case strings.HasSuffix(r.URL.Path, "ruff-0.8.0.tar.gz"):
			_, _ = w.Write(v1Archive)
		case strings.HasSuffix(r.URL.Path, "ruff-0.9.0.zip"):
			_, _ = w.Write(v2Archive)
		case strings.HasSuffix(r.URL.Path, "ruff-0.10.0"):
			_, _ = w.Write(v3Binary)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	appData := t.TempDir()
	mgr := NewManager(appData,
		WithHTTPClient(server.Client()),
		WithMirrorPrefix(func() string { return server.URL + "/mirror/" }),
	)
	spec, ok := LookupSpec("ruff")
	if !ok {
		t.Fatal("ruff spec missing from built-in catalog")
	}

	// 1. Install v1 via a github.com URL rewritten through the loopback mirror.
	state, err := mgr.Install(context.Background(), spec, ReleaseAsset{
		Version: "0.8.0",
		URL:     "https://github.com/astral-sh/ruff/releases/download/0.8.0/ruff-0.8.0.tar.gz",
		SHA256:  sha256Hex(v1Archive),
	}, nil)
	if err != nil {
		t.Fatalf("install v1: %v", err)
	}
	if state.ActiveVersion != "0.8.0" || state.PreviousVersion != "" {
		t.Fatalf("v1 state = %+v", state)
	}
	if len(mirroredPaths) != 1 || !strings.HasPrefix(mirroredPaths[0], "/mirror/https:/github.com/") && !strings.HasPrefix(mirroredPaths[0], "/mirror/https://github.com/") {
		t.Fatalf("mirror was not used for GitHub download: %v", mirroredPaths)
	}

	// 2. Bad SHA-256 must fail cleanly without touching activeVersion or leaving staging dirs.
	_, err = mgr.Install(context.Background(), spec, ReleaseAsset{
		Version: "0.9.0",
		URL:     server.URL + "/ruff-0.9.0.zip",
		SHA256:  strings.Repeat("0", 64),
	}, nil)
	if !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("expected ErrChecksumMismatch, got %v", err)
	}
	afterBad, err := mgr.State("ruff")
	if err != nil {
		t.Fatalf("read state after checksum failure: %v", err)
	}
	if afterBad.ActiveVersion != "0.8.0" || afterBad.PreviousVersion != "" {
		t.Fatalf("checksum failure corrupted state: %+v", afterBad)
	}
	entries, _ := os.ReadDir(filepath.Join(appData, "tools", "ruff"))
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".staging-") || e.Name() == "0.9.0" {
			t.Fatalf("checksum failure left leftover entry %q", e.Name())
		}
	}

	// 3. Upgrade to v2 (zip) and verify previousVersion = 0.8.0.
	state, err = mgr.Install(context.Background(), spec, ReleaseAsset{
		Version: "0.9.0",
		URL:     server.URL + "/ruff-0.9.0.zip",
		SHA256:  sha256Hex(v2Archive),
	}, nil)
	if err != nil {
		t.Fatalf("upgrade to v2: %v", err)
	}
	if state.ActiveVersion != "0.9.0" || state.PreviousVersion != "0.8.0" {
		t.Fatalf("v2 state = %+v", state)
	}

	// 4. Upgrade to v3 (raw binary) and verify v1 (0.8.0) is pruned while v2 (0.9.0) is kept.
	state, err = mgr.Install(context.Background(), spec, ReleaseAsset{
		Version: "0.10.0",
		URL:     server.URL + "/ruff-0.10.0",
		SHA256:  sha256Hex(v3Binary),
		Format:  ArchiveRaw,
	}, nil)
	if err != nil {
		t.Fatalf("upgrade to v3: %v", err)
	}
	if state.ActiveVersion != "0.10.0" || state.PreviousVersion != "0.9.0" {
		t.Fatalf("v3 state = %+v", state)
	}
	if _, err := os.Stat(filepath.Join(appData, "tools", "ruff", "0.8.0")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old version 0.8.0 was not pruned: err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(appData, "tools", "ruff", "0.9.0")); err != nil {
		t.Fatalf("previous version 0.9.0 missing: %v", err)
	}

	// 5. 1-click rollback returns to 0.9.0 and swaps previousVersion to 0.10.0.
	rolled, err := mgr.Rollback("ruff")
	if err != nil {
		t.Fatalf("rollback: %v", err)
	}
	if rolled.ActiveVersion != "0.9.0" || rolled.PreviousVersion != "0.10.0" {
		t.Fatalf("rolled back state = %+v", rolled)
	}
	res := mgr.Resolve(spec, ResolveOptions{Mode: ModeManagedOnly})
	if !res.Found || res.Source != SourceIDEManaged || res.Version != "0.9.0" {
		t.Fatalf("resolution after rollback = %+v", res)
	}
	content, err := os.ReadFile(res.Path)
	if err != nil || !strings.Contains(string(content), "0.9.0") {
		t.Fatalf("resolved binary content after rollback = %q, err=%v", string(content), err)
	}
}

type stubReleaseProvider struct {
	calls   atomic.Int32
	version string
	asset   *ReleaseAsset
}

func (s *stubReleaseProvider) LatestRelease(context.Context, ToolSpec) (ReleaseInfo, error) {
	s.calls.Add(1)
	return ReleaseInfo{Version: s.version, Asset: s.asset}, nil
}

func TestUpdateCheckThrottleAndNeverAutoOverwrites(t *testing.T) {
	bin := []byte("#!/bin/sh\necho 1.0.0\n")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(bin)
	}))
	defer server.Close()

	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	provider := &stubReleaseProvider{
		version: "1.1.0",
		asset:   &ReleaseAsset{Version: "1.1.0", URL: server.URL + "/tool", Format: ArchiveRaw},
	}
	mgr := NewManager(t.TempDir(),
		WithHTTPClient(server.Client()),
		WithAllowedDownloadHosts(server.URL),
		WithReleaseProvider(provider),
		WithClock(func() time.Time { return now }),
	)
	spec, _ := LookupSpec("basedpyright")
	if _, err := mgr.Install(context.Background(), spec, ReleaseAsset{
		Version: "1.0.0",
		URL:     server.URL + "/tool",
		SHA256:  sha256Hex(bin),
		Format:  ArchiveRaw,
	}, nil); err != nil {
		t.Fatalf("install 1.0.0: %v", err)
	}

	// First quiet check hits provider and records LatestAvailableVersion without auto-upgrading.
	state, checked, err := mgr.CheckForUpdates(context.Background(), spec, CheckOptions{})
	if err != nil || !checked {
		t.Fatalf("first check: checked=%v err=%v", checked, err)
	}
	if state.ActiveVersion != "1.0.0" || state.LatestAvailableVersion != "1.1.0" || !HasUpdate(state) {
		t.Fatalf("state after first check = %+v", state)
	}

	// Second quiet check 2 hours later is throttled (no network call).
	now = now.Add(2 * time.Hour)
	state, checked, err = mgr.CheckForUpdates(context.Background(), spec, CheckOptions{})
	if err != nil || checked || provider.calls.Load() != 1 {
		t.Fatalf("throttled check: checked=%v calls=%d err=%v", checked, provider.calls.Load(), err)
	}

	// Forced manual check bypasses throttle.
	provider.version = "1.2.0"
	state, checked, err = mgr.CheckForUpdates(context.Background(), spec, CheckOptions{Force: true})
	if err != nil || !checked || provider.calls.Load() != 2 || state.LatestAvailableVersion != "1.2.0" {
		t.Fatalf("forced check: checked=%v calls=%d state=%+v err=%v", checked, provider.calls.Load(), state, err)
	}
	if state.ActiveVersion != "1.0.0" {
		t.Fatalf("update check silently modified activeVersion: %q", state.ActiveVersion)
	}

	// Quiet check after 24h runs again.
	now = now.Add(24*time.Hour + time.Minute)
	_, checked, err = mgr.CheckForUpdates(context.Background(), spec, CheckOptions{})
	if err != nil || !checked || provider.calls.Load() != 3 {
		t.Fatalf("check after 24h: checked=%v calls=%d err=%v", checked, provider.calls.Load(), err)
	}
}

func TestSourceSeparationPrecedenceAndIsolation(t *testing.T) {
	projectRoot := t.TempDir()
	pathDir := t.TempDir()
	customDir := t.TempDir()
	appData := t.TempDir()

	ruffBin := platformBinaryName("ruff")
	pathRuff := filepath.Join(pathDir, ruffBin)
	writeExecutable(t, pathRuff, "#!/bin/sh\necho path-ruff\n")

	venvRuff := filepath.Join(projectRoot, ".venv", "bin", ruffBin)
	writeExecutable(t, venvRuff, "#!/bin/sh\necho venv-ruff\n")

	customRuff := filepath.Join(customDir, ruffBin)
	writeExecutable(t, customRuff, "#!/bin/sh\necho custom-ruff\n")

	devBin := platformBinaryName("devcontainer")
	pathDev := filepath.Join(pathDir, devBin)
	writeExecutable(t, pathDev, "#!/bin/sh\necho path-devcontainer\n")

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("#!/bin/sh\necho managed\n"))
	}))
	defer server.Close()

	mgr := NewManager(appData,
		WithHTTPClient(server.Client()),
		WithAllowedDownloadHosts(server.URL),
		WithLookPath(func(name string) (string, error) {
			switch name {
			case "ruff":
				return pathRuff, nil
			case "devcontainer":
				return pathDev, nil
			default:
				return "", errors.New("not found")
			}
		}),
	)

	ruffSpec, _ := LookupSpec("ruff")
	if _, err := mgr.Install(context.Background(), ruffSpec, ReleaseAsset{
		Version: "0.9.0", URL: server.URL + "/ruff", Format: ArchiveRaw,
	}, nil); err != nil {
		t.Fatalf("install managed ruff: %v", err)
	}

	// 1. Project custom path beats everything.
	res := mgr.Resolve(ruffSpec, ResolveOptions{ProjectRoot: projectRoot, ProjectCustomPath: customRuff})
	if !res.Found || res.Source != SourceCustom || res.Path != customRuff {
		t.Fatalf("project custom precedence = %+v", res)
	}

	// 2. Project env (.venv/bin) beats IDE-managed and PATH.
	res = mgr.Resolve(ruffSpec, ResolveOptions{ProjectRoot: projectRoot})
	if !res.Found || res.Source != SourceProjectEnv || res.Path != venvRuff {
		t.Fatalf("project-env precedence = %+v", res)
	}

	// 3. Without project env, IDE-managed beats PATH.
	res = mgr.Resolve(ruffSpec, ResolveOptions{ProjectRoot: t.TempDir()})
	if !res.Found || res.Source != SourceIDEManaged || res.Version != "0.9.0" {
		t.Fatalf("ide-managed precedence = %+v", res)
	}

	// 4. Uninstall removes ONLY managed directory, never PATH or project-env binaries.
	if err := mgr.Uninstall("ruff"); err != nil {
		t.Fatalf("uninstall ruff: %v", err)
	}
	if _, err := os.Stat(pathRuff); err != nil {
		t.Fatalf("Uninstall touched PATH binary: %v", err)
	}
	if _, err := os.Stat(venvRuff); err != nil {
		t.Fatalf("Uninstall touched project-env binary: %v", err)
	}
	// After uninstall, resolution falls back to PATH when no project-env exists.
	res = mgr.Resolve(ruffSpec, ResolveOptions{ProjectRoot: t.TempDir()})
	if !res.Found || res.Source != SourceSystemPATH || res.Path != pathRuff {
		t.Fatalf("fallback to PATH after uninstall = %+v", res)
	}

	// 5. DevContainer spec: prefer managed, fallback to PATH.
	devSpec := DevContainerSpec()
	res = mgr.Resolve(devSpec, ResolveOptions{ProjectRoot: projectRoot})
	if !res.Found || res.Source != SourceSystemPATH || res.Path != pathDev {
		t.Fatalf("devcontainer PATH fallback = %+v", res)
	}
	if _, err := mgr.Install(context.Background(), devSpec, ReleaseAsset{
		Version: "0.75.0", URL: server.URL + "/devcontainer", Format: ArchiveRaw,
	}, nil); err != nil {
		t.Fatalf("install managed devcontainer: %v", err)
	}
	res = mgr.Resolve(devSpec, ResolveOptions{ProjectRoot: projectRoot})
	if !res.Found || res.Source != SourceIDEManaged || res.Version != "0.75.0" {
		t.Fatalf("devcontainer prefer-managed = %+v", res)
	}
}

func TestResolveIsolatedFromUnconfiguredHomeDirectories(t *testing.T) {
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)

	bpSpec, ok := LookupSpec("basedpyright")
	if !ok {
		t.Fatal("basedpyright spec missing from catalog")
	}
	binName := platformBinaryName(bpSpec.BinaryName)

	// Executables placed in arbitrary home directories outside PATH and NativeIDEA's
	// managed tools directory must not be scanned or discovered.
	externalDir := filepath.Join(fakeHome, ".other-ide", "tools", "basedpyright")
	writeExecutable(t, filepath.Join(externalDir, binName), "#!/bin/sh\necho external\n")

	t.Setenv("PATH", t.TempDir())
	appData := t.TempDir()
	mgr := NewManager(appData)
	res := mgr.Resolve(bpSpec, ResolveOptions{ProjectRoot: t.TempDir()})
	if res.Found {
		t.Fatalf("Resolve unexpectedly discovered unconfigured home binary: %+v", res)
	}

	// When a binary appears on PATH, Resolve finds it via SourceSystemPATH.
	pathDir := t.TempDir()
	pathBin := filepath.Join(pathDir, binName)
	writeExecutable(t, pathBin, "#!/bin/sh\necho system\n")
	t.Setenv("PATH", pathDir)
	res = mgr.Resolve(bpSpec, ResolveOptions{ProjectRoot: t.TempDir()})
	if !res.Found || res.Source != SourceSystemPATH || res.Path != pathBin {
		t.Fatalf("Resolve with PATH fallback = %+v, want %q", res, pathBin)
	}
}
