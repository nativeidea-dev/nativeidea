package toolchain

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type syncMockRelease struct {
	version    string
	body       []byte
	sha256     string
	format     ArchiveFormat
	urlPath    string
	statusCode int
	err        error
}

type syncMockProvider struct {
	mu            sync.Mutex
	releases      map[string]syncMockRelease
	baseURL       string
	checkCalls    map[string]int
	downloadCalls map[string]int
	onCheck       func(toolID string)
	onDownload    func(toolID string)
}

func (p *syncMockProvider) AllowedDownloadHosts() []string {
	if p == nil || p.baseURL == "" {
		return nil
	}
	return []string{p.baseURL}
}

func newSyncMockServer(t *testing.T) (*syncMockProvider, *httptest.Server) {
	t.Helper()
	p := &syncMockProvider{
		releases:      make(map[string]syncMockRelease),
		checkCalls:    make(map[string]int),
		downloadCalls: make(map[string]int),
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		toolID := strings.TrimPrefix(r.URL.Path, "/")
		if idx := strings.IndexByte(toolID, '/'); idx >= 0 {
			toolID = toolID[:idx]
		}
		p.mu.Lock()
		p.downloadCalls[toolID]++
		rel := p.releases[toolID]
		hook := p.onDownload
		p.mu.Unlock()
		if hook != nil {
			hook(toolID)
		}
		if rel.statusCode >= 400 {
			http.Error(w, "simulated download failure", rel.statusCode)
			return
		}
		_, _ = w.Write(rel.body)
	}))
	t.Cleanup(srv.Close)
	p.baseURL = srv.URL
	return p, srv
}

func (p *syncMockProvider) setRelease(toolID, version string, body []byte) {
	sum := sha256.Sum256(body)
	p.mu.Lock()
	p.releases[toolID] = syncMockRelease{
		version: version,
		body:    body,
		sha256:  hex.EncodeToString(sum[:]),
		format:  ArchiveRaw,
		urlPath: "/" + toolID + "/" + version + "/" + toolID,
	}
	p.mu.Unlock()
}

func (p *syncMockProvider) setCustomRelease(toolID string, rel syncMockRelease) {
	p.mu.Lock()
	p.releases[toolID] = rel
	p.mu.Unlock()
}

func (p *syncMockProvider) checks(toolID string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.checkCalls[toolID]
}

func (p *syncMockProvider) downloads(toolID string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.downloadCalls[toolID]
}

func (p *syncMockProvider) LatestRelease(ctx context.Context, spec ToolSpec) (ReleaseInfo, error) {
	if err := ctx.Err(); err != nil {
		return ReleaseInfo{}, err
	}
	p.mu.Lock()
	p.checkCalls[spec.ID]++
	rel, ok := p.releases[spec.ID]
	baseURL := p.baseURL
	hook := p.onCheck
	p.mu.Unlock()
	if hook != nil {
		hook(spec.ID)
	}
	if !ok {
		return ReleaseInfo{}, ErrNoReleaseProvider
	}
	if rel.err != nil {
		return ReleaseInfo{}, rel.err
	}
	urlPath := rel.urlPath
	if urlPath == "" {
		urlPath = "/" + spec.ID + "/" + rel.version + "/" + spec.ID
	}
	return ReleaseInfo{
		Version: rel.version,
		Asset: &ReleaseAsset{
			Version:    rel.version,
			URL:        baseURL + urlPath,
			SHA256:     rel.sha256,
			Format:     rel.format,
			BinaryName: spec.BinaryName,
		},
	}, nil
}

func makeTestZipBytes(t *testing.T, name string, payload []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	f, err := zw.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestSyncToolInstallUpToDateCooldownAndSingleFlightDedup(t *testing.T) {
	provider, srv := newSyncMockServer(t)
	v1 := []byte("#!/bin/sh\necho 1.0.0\n")
	provider.setRelease("ruff", "1.0.0", v1)

	now := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	var nowMu sync.Mutex
	clock := func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return now
	}

	releaseGate := make(chan struct{})
	var inDownload atomic.Int32
	provider.onDownload = func(toolID string) {
		if inDownload.Add(1) == 1 {
			<-releaseGate
		}
	}

	appDir := t.TempDir()
	mgr := NewManager(appDir,
		WithHTTPClient(srv.Client()),
		WithReleaseProvider(provider),
		WithClock(clock),
		WithCheckInterval(24*time.Hour),
		WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
	)

	// Launch 6 concurrent SyncTool calls for the same missing tool -> strictly 1 download.
	const workers = 6
	results := make([]SyncToolResult, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx] = mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"})
		}(i)
	}

	// Wait until the single download starts, then unblock it.
	deadline := time.Now().Add(3 * time.Second)
	for inDownload.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	close(releaseGate)
	wg.Wait()

	if got := provider.downloads("ruff"); got != 1 {
		t.Fatalf("concurrent downloads for ruff = %d, want 1", got)
	}
	deduped := 0
	for i, r := range results {
		if r.Action != SyncInstalled || r.Err != nil {
			t.Fatalf("worker %d result = %+v, want SyncInstalled without error", i, r)
		}
		if r.State.ActiveVersion != "1.0.0" {
			t.Fatalf("worker %d ActiveVersion = %q, want 1.0.0", i, r.State.ActiveVersion)
		}
		if r.Deduplicated {
			deduped++
		}
	}
	if deduped != workers-1 {
		t.Fatalf("deduplicated callers = %d, want %d", deduped, workers-1)
	}

	// Immediate second sync within cooldown -> 0 additional metadata checks, 0 downloads.
	checksBefore := provider.checks("ruff")
	downloadsBefore := provider.downloads("ruff")
	res2 := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"})
	if res2.Action != SyncUpToDate {
		t.Fatalf("res2.Action = %q, want %q", res2.Action, SyncUpToDate)
	}
	if provider.checks("ruff") != checksBefore || provider.downloads("ruff") != downloadsBefore {
		t.Fatalf("cooldown violated: checks %d->%d, downloads %d->%d",
			checksBefore, provider.checks("ruff"), downloadsBefore, provider.downloads("ruff"))
	}

	// Advance clock past 24h while version is still 1.0.0 -> 1 metadata check, 0 downloads.
	nowMu.Lock()
	now = now.Add(25 * time.Hour)
	nowMu.Unlock()
	res3 := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"})
	if res3.Action != SyncUpToDate {
		t.Fatalf("res3.Action = %q, want %q", res3.Action, SyncUpToDate)
	}
	if provider.checks("ruff") != checksBefore+1 {
		t.Fatalf("checks after cooldown = %d, want %d", provider.checks("ruff"), checksBefore+1)
	}
	if provider.downloads("ruff") != downloadsBefore {
		t.Fatalf("already-latest tool triggered unexpected download: %d -> %d", downloadsBefore, provider.downloads("ruff"))
	}
}

func TestSyncToolSessionSafeUpgradeStagingAndActivation(t *testing.T) {
	provider, srv := newSyncMockServer(t)
	v1 := []byte("#!/bin/sh\necho v1\n")
	v2 := []byte("#!/bin/sh\necho v2\n")
	provider.setRelease("codelldb", "1.0.0", v1)

	now := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	appDir := t.TempDir()
	mgr := NewManager(appDir,
		WithHTTPClient(srv.Client()),
		WithReleaseProvider(provider),
		WithClock(func() time.Time { return now }),
		WithCheckInterval(1*time.Hour),
		WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
	)

	// 1. Install v1.0.0 cleanly.
	r1 := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "codelldb"})
	if r1.Action != SyncInstalled || r1.State.ActiveVersion != "1.0.0" {
		t.Fatalf("initial install = %+v", r1)
	}
	v1Path := r1.Resolution.Path
	v1DataBefore, err := os.ReadFile(v1Path)
	if err != nil || !bytes.Equal(v1DataBefore, v1) {
		t.Fatalf("v1 binary mismatch: err=%v", err)
	}

	// 2. Publish v2.0.0 while a debug session is ACTIVE -> must stage without touching active v1.0.0.
	provider.setRelease("codelldb", "2.0.0", v2)
	now = now.Add(2 * time.Hour)
	active := true
	r2 := mgr.SyncTool(context.Background(), SyncToolRequest{
		ToolID:   "codelldb",
		IsActive: func(string) bool { return active },
	})
	if r2.Action != SyncStaged {
		t.Fatalf("upgrade while active = %+v, want SyncStaged", r2)
	}
	if r2.State.ActiveVersion != "1.0.0" || r2.State.PendingVersion != "2.0.0" {
		t.Fatalf("state while active = active:%q pending:%q, want 1.0.0 / 2.0.0", r2.State.ActiveVersion, r2.State.PendingVersion)
	}
	// Active v1 binary must remain completely untouched on disk (critical for Windows locks & live sessions).
	v1DataDuring, err := os.ReadFile(v1Path)
	if err != nil || !bytes.Equal(v1DataDuring, v1) {
		t.Fatalf("active v1 binary was altered during active session: err=%v", err)
	}
	spec, _ := LookupSpec("codelldb")
	if resolved := mgr.Resolve(spec, ResolveOptions{}); resolved.Version != "1.0.0" || resolved.Path != v1Path {
		t.Fatalf("Resolve while active = %+v, want v1.0.0 at %q", resolved, v1Path)
	}

	// 3. Repeat sync while still active -> zero duplicate downloads.
	dlBefore := provider.downloads("codelldb")
	now = now.Add(2 * time.Hour)
	r3 := mgr.SyncTool(context.Background(), SyncToolRequest{
		ToolID:   "codelldb",
		IsActive: func(string) bool { return active },
	})
	if r3.Action != SyncStaged {
		t.Fatalf("repeat sync while active = %+v, want SyncStaged", r3)
	}
	if provider.downloads("codelldb") != dlBefore {
		t.Fatalf("staged version re-downloaded while active: %d -> %d", dlBefore, provider.downloads("codelldb"))
	}

	// 4. Session finishes -> ActivatePending promotes v2.0.0 cleanly with 0 re-downloads and rollback intact.
	active = false
	activated, err := mgr.ActivatePending("codelldb")
	if err != nil {
		t.Fatalf("ActivatePending failed: %v", err)
	}
	if activated.ActiveVersion != "2.0.0" || activated.PreviousVersion != "1.0.0" || activated.PendingVersion != "" {
		t.Fatalf("activated state = %+v, want active=2.0.0 prev=1.0.0 pending=''", activated)
	}
	if provider.downloads("codelldb") != dlBefore {
		t.Fatalf("ActivatePending unexpectedly triggered download")
	}
	resAfter := mgr.Resolve(spec, ResolveOptions{})
	if resAfter.Version != "2.0.0" {
		t.Fatalf("Resolve after activation = %+v, want 2.0.0", resAfter)
	}
	v2Data, err := os.ReadFile(resAfter.Path)
	if err != nil || !bytes.Equal(v2Data, v2) {
		t.Fatalf("activated v2 binary mismatch: err=%v", err)
	}

	// 5. Rollback to 1.0.0 still works after staged upgrade.
	rolled, err := mgr.Rollback("codelldb")
	if err != nil || rolled.ActiveVersion != "1.0.0" {
		t.Fatalf("Rollback after staged upgrade = %+v, err=%v", rolled, err)
	}
}

func TestSyncToolUpgradeFailuresOfflineAndIncompatiblePreserveWorkingVersion(t *testing.T) {
	provider, srv := newSyncMockServer(t)
	v1 := []byte("#!/bin/sh\necho working-v1\n")
	provider.setRelease("rust-analyzer", "1.0.0", v1)

	now := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	appDir := t.TempDir()
	mgr := NewManager(appDir,
		WithHTTPClient(srv.Client()),
		WithReleaseProvider(provider),
		WithClock(func() time.Time { return now }),
		WithCheckInterval(1*time.Hour),
		WithFailureCooldown(30*time.Minute),
		WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
	)

	r0 := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "rust-analyzer"})
	if r0.Action != SyncInstalled || r0.State.ActiveVersion != "1.0.0" {
		t.Fatalf("initial install = %+v", r0)
	}
	v1Path := r0.Resolution.Path

	assertV1Intact := func(label string) {
		t.Helper()
		spec, _ := LookupSpec("rust-analyzer")
		res := mgr.Resolve(spec, ResolveOptions{})
		if !res.Found || res.Version != "1.0.0" || res.Path != v1Path {
			t.Fatalf("%s: v1 resolution corrupted: %+v", label, res)
		}
		data, err := os.ReadFile(v1Path)
		if err != nil || !bytes.Equal(data, v1) {
			t.Fatalf("%s: v1 binary damaged: err=%v", label, err)
		}
	}

	// Case 1: Offline / network error.
	provider.setCustomRelease("rust-analyzer", syncMockRelease{err: errors.New("dial tcp: network is unreachable")})
	now = now.Add(2 * time.Hour)
	rOffline := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "rust-analyzer"})
	if rOffline.Action != SyncFailed {
		t.Fatalf("offline sync = %+v, want SyncFailed", rOffline)
	}
	assertV1Intact("offline")

	// Immediate retry hits failure cooldown -> no retry loop.
	checksBefore := provider.checks("rust-analyzer")
	rCooldown := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "rust-analyzer"})
	if rCooldown.Action != SyncSkippedCooldown || provider.checks("rust-analyzer") != checksBefore {
		t.Fatalf("failure cooldown did not suppress retry loop: res=%+v checks=%d", rCooldown, provider.checks("rust-analyzer"))
	}

	// Case 2: HTTP 500 on artifact download.
	now = now.Add(2 * time.Hour)
	provider.setCustomRelease("rust-analyzer", syncMockRelease{
		version:    "2.0.0",
		statusCode: http.StatusInternalServerError,
		format:     ArchiveRaw,
		urlPath:    "/rust-analyzer/2.0.0/rust-analyzer",
	})
	r500 := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "rust-analyzer"})
	if r500.Action != SyncFailed {
		t.Fatalf("HTTP 500 sync = %+v, want SyncFailed", r500)
	}
	assertV1Intact("http-500")

	// Case 3: SHA-256 checksum mismatch.
	now = now.Add(2 * time.Hour)
	provider.setCustomRelease("rust-analyzer", syncMockRelease{
		version: "2.0.0",
		body:    []byte("tampered-binary"),
		sha256:  strings.Repeat("0", 64),
		format:  ArchiveRaw,
		urlPath: "/rust-analyzer/2.0.0/rust-analyzer",
	})
	rBadSHA := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "rust-analyzer"})
	if rBadSHA.Action != SyncFailed || !errors.Is(rBadSHA.Err, ErrChecksumMismatch) {
		t.Fatalf("bad checksum sync = %+v, want ErrChecksumMismatch", rBadSHA)
	}
	assertV1Intact("bad-checksum")

	// Case 4: Corrupt zip archive.
	now = now.Add(2 * time.Hour)
	badZip := []byte("not-a-valid-zip-archive")
	badZipSum := sha256.Sum256(badZip)
	provider.setCustomRelease("rust-analyzer", syncMockRelease{
		version: "2.0.0",
		body:    badZip,
		sha256:  hex.EncodeToString(badZipSum[:]),
		format:  ArchiveZip,
		urlPath: "/rust-analyzer/2.0.0/rust-analyzer.zip",
	})
	rCorrupt := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "rust-analyzer"})
	if rCorrupt.Action != SyncFailed {
		t.Fatalf("corrupt zip sync = %+v, want SyncFailed", rCorrupt)
	}
	assertV1Intact("corrupt-zip")

	// Case 5: Incompatible prerelease version (stable 1.0.0 -> 2.0.0-beta.1).
	now = now.Add(2 * time.Hour)
	binName := platformBinaryName("rust-analyzer")
	preZip := makeTestZipBytes(t, binName, []byte("beta"))
	preSum := sha256.Sum256(preZip)
	provider.setCustomRelease("rust-analyzer", syncMockRelease{
		version: "2.0.0-beta.1",
		body:    preZip,
		sha256:  hex.EncodeToString(preSum[:]),
		format:  ArchiveZip,
		urlPath: "/rust-analyzer/2.0.0-beta.1/rust-analyzer.zip",
	})
	rPre := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "rust-analyzer"})
	if rPre.Action != SyncSkippedIncompatible || !errors.Is(rPre.Err, ErrIncompatibleVersion) {
		t.Fatalf("prerelease sync = %+v, want SyncSkippedIncompatible", rPre)
	}
	assertV1Intact("prerelease-incompatible")
}

func TestSyncToolRespectsPolicyIsolationAndBuiltinTrust(t *testing.T) {
	provider, srv := newSyncMockServer(t)
	provider.setRelease("gopls", "1.0.0", []byte("#!/bin/sh\necho gopls-1.0.0\n"))
	provider.setRelease("dlv", "1.0.0", []byte("#!/bin/sh\necho dlv-1.0.0\n"))
	provider.setRelease("zls", "1.0.0", []byte("#!/bin/sh\necho zls-1.0.0\n"))

	// Plant a fake binary inside a third-party IDE directory on PATH -> must be ignored!
	thirdPartyDir := filepath.Join(t.TempDir(), ".vscode", "extensions", "golang.go-0.44.0", "bin")
	if err := os.MkdirAll(thirdPartyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fakeThirdPartyGopls := filepath.Join(thirdPartyDir, platformBinaryName("gopls"))
	if err := os.WriteFile(fakeThirdPartyGopls, []byte("#!/bin/sh\necho third-party\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	customBinDir := t.TempDir()
	customDlv := filepath.Join(customBinDir, platformBinaryName("dlv"))
	if err := os.WriteFile(customDlv, []byte("#!/bin/sh\necho custom-dlv\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	appDir := t.TempDir()
	mgr := NewManager(appDir,
		WithHTTPClient(srv.Client()),
		WithReleaseProvider(provider),
		WithClock(func() time.Time { return now }),
		WithCheckInterval(1*time.Hour),
		WithLookPath(func(name string) (string, error) {
			if name == "gopls" {
				return fakeThirdPartyGopls, nil
			}
			return "", os.ErrNotExist
		}),
	)

	// 1. Third-party IDE fake gopls must be rejected -> NativeIDEA installs its own copy inside appDir/tools.
	rGopls := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "gopls"})
	if rGopls.Action != SyncInstalled {
		t.Fatalf("gopls sync with third-party fake on PATH = %+v, want SyncInstalled", rGopls)
	}
	if !isPathWithinDir(mgr.ToolsDir(), rGopls.Resolution.Path) {
		t.Fatalf("gopls installed outside NativeIDEA managed tools dir: %q (root %q)", rGopls.Resolution.Path, mgr.ToolsDir())
	}

	// 2. Disabled tool -> never installed.
	rDisabled := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "zls", Disabled: true})
	if rDisabled.Action != SyncSkippedDisabled || provider.downloads("zls") != 0 {
		t.Fatalf("disabled zls = %+v, downloads=%d", rDisabled, provider.downloads("zls"))
	}

	// 3. Custom binary path -> never overwritten or downloaded.
	rCustom := mgr.SyncTool(context.Background(), SyncToolRequest{
		ToolID:      "dlv",
		ResolveOpts: ResolveOptions{GlobalCustomPath: customDlv},
	})
	if rCustom.Action != SyncSkippedCustom || provider.downloads("dlv") != 0 {
		t.Fatalf("custom dlv = %+v, downloads=%d", rCustom, provider.downloads("dlv"))
	}

	// 4. Pinned version -> never upgraded when newer version is released.
	provider.setRelease("gopls", "2.0.0", []byte("#!/bin/sh\necho gopls-2.0.0\n"))
	now = now.Add(2 * time.Hour)
	rPinned := mgr.SyncTool(context.Background(), SyncToolRequest{
		ToolID:        "gopls",
		PinnedVersion: "1.0.0",
	})
	if rPinned.Action != SyncSkippedPinned || rPinned.State.ActiveVersion != "1.0.0" {
		t.Fatalf("pinned gopls = %+v, want SyncSkippedPinned at 1.0.0", rPinned)
	}
	if _, err := mgr.SetPinnedVersion("gopls", "1.0.0"); err != nil {
		t.Fatal(err)
	}
	rStatePinned := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "gopls"})
	if rStatePinned.Action != SyncSkippedPinned || rStatePinned.State.ActiveVersion != "1.0.0" {
		t.Fatalf("state-pinned gopls = %+v, want SyncSkippedPinned at 1.0.0", rStatePinned)
	}

	// 5. Unknown/injected tool ID not in NativeIDEA built-in catalog -> rejected with ErrUntrustedToolSpec.
	rInjected := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "evil-project-tool"})
	if rInjected.Action != SyncFailed || !errors.Is(rInjected.Err, ErrUntrustedToolSpec) {
		t.Fatalf("untrusted tool ID = %+v, want ErrUntrustedToolSpec", rInjected)
	}

	// 6. Verify date-based release tags (e.g. rust-analyzer 2026-03-10) are treated as stable, not prerelease.
	if isPrereleaseVersion("2026-03-10") {
		t.Fatal("ISO date version 2026-03-10 must not be classified as prerelease")
	}
	if !isPrereleaseVersion("2.0.0-rc.1") || !isPrereleaseVersion("1.2.3-beta") {
		t.Fatal("semver prerelease versions must be classified as prerelease")
	}
	if runtime.GOOS == "windows" && !strings.HasSuffix(strings.ToLower(rGopls.Resolution.Path), ".exe") {
		t.Fatalf("Windows managed gopls path = %q, want .exe suffix", rGopls.Resolution.Path)
	}
}
