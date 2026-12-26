package toolchain

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func makeRound4Zip(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeTestWheelBytes(t *testing.T, pkgName, version string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	distInfo := pkgName + "-" + version + ".dist-info"
	files := map[string]string{
		pkgName + "/__init__.py":    "__version__ = \"" + version + "\"\n",
		pkgName + "/__main__.py":    "import sys\nif '--version' in sys.argv:\n    print('" + version + "')\n",
		distInfo + "/METADATA":      "Metadata-Version: 2.1\nName: " + pkgName + "\nVersion: " + version + "\n",
		distInfo + "/WHEEL":         "Wheel-Version: 1.0\nGenerator: test\nRoot-Is-Purelib: true\nTag: py3-none-any\n",
		distInfo + "/RECORD":        "",
		distInfo + "/top_level.txt": pkgName + "\n",
	}
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// TestRound4P1_2NPMMetadataVsEntrypointVersionConflict verifies that when a
// verified npm tarball and its package.json declare version 2.0.0, but the
// actual installed entrypoint reports 1.5.0 via --version, BOTH first install
// AND upgrade (even though 1.5.0 > active 1.0.0) are rejected with
// ErrVersionMismatch and never activate the conflicting binary.
func TestRound4P1_2NPMMetadataVsEntrypointVersionConflict(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock node runtime")
	}
	spec, ok := LookupSpec("vtsls")
	if !ok {
		t.Fatal("vtsls spec missing")
	}

	// Fake node executable that reads the version tag embedded in the target JS file.
	fakeBinDir := t.TempDir()
	fakeNode := filepath.Join(fakeBinDir, "node")
	nodeScript := "#!/bin/sh\n" +
		"TARGET=\"$1\"\n" +
		"grep -o 'REPORT_VER:[0-9.]*' \"$TARGET\" | head -n 1 | cut -d: -f2\n"
	if err := os.WriteFile(fakeNode, []byte(nodeScript), 0o755); err != nil {
		t.Fatal(err)
	}

	makeConflictingNPMTarball := func(pkgVer, reportedVer string) ([]byte, string) {
		tarBytes := makeTarGzBytes(t, []tarTestEntry{
			{name: "package/package.json", body: []byte(fmt.Sprintf(`{"name":"@vtsls/language-server","version":%q,"bin":{"vtsls":"bin/vtsls.js"}}`, pkgVer)), mode: 0o644},
			{name: "package/bin/vtsls.js", body: []byte(fmt.Sprintf("#!/usr/bin/env node\n// REPORT_VER:%s\n", reportedVer)), mode: 0o755},
		})
		sum := sha256.Sum256(tarBytes)
		return tarBytes, "sha256-" + base64.StdEncoding.EncodeToString(sum[:])
	}

	var (
		servedTarball []byte
		servedVersion string
		servedSRI     string
	)
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, ".tgz"):
			_, _ = w.Write(servedTarball)
		default:
			_, _ = fmt.Fprintf(w, `{"version":%q,"dist":{"tarball":"%s/pkg.tgz","integrity":%q}}`, servedVersion, srvURL, servedSRI)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	npmProv := &NPMRegistryProvider{Client: srv.Client(), BaseURL: srv.URL}
	now := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)

	t.Run("first-install-version-conflict-rejected", func(t *testing.T) {
		servedTarball, servedSRI = makeConflictingNPMTarball("2.0.0", "1.5.0")
		servedVersion = "2.0.0"

		mgr := NewManager(t.TempDir(),
			WithHTTPClient(srv.Client()),
			WithReleaseProvider(npmProv),
			WithClock(func() time.Time { return now }),
			WithLookPath(func(name string) (string, error) {
				if name == "node" {
					return fakeNode, nil
				}
				return "", os.ErrNotExist
			}),
		)
		res := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: spec.ID})
		if res.Action != SyncFailed || !errors.Is(res.Err, ErrVersionMismatch) {
			t.Fatalf("first install conflicting npm version = %+v, want ErrVersionMismatch", res)
		}
		if st, err := mgr.State(spec.ID); err == nil && (st.ActiveVersion != "" || st.PendingVersion != "") {
			t.Fatalf("conflicting first install should leave no active/pending version: %+v", st)
		}
	})

	t.Run("upgrade-version-conflict-higher-than-active-rejected", func(t *testing.T) {
		servedTarball, servedSRI = makeConflictingNPMTarball("1.0.0", "1.0.0")
		servedVersion = "1.0.0"

		mgr := NewManager(t.TempDir(),
			WithHTTPClient(srv.Client()),
			WithReleaseProvider(npmProv),
			WithClock(func() time.Time { return now }),
			WithCheckInterval(1*time.Hour),
			WithLookPath(func(name string) (string, error) {
				if name == "node" {
					return fakeNode, nil
				}
				return "", os.ErrNotExist
			}),
		)
		r1 := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: spec.ID})
		if r1.Action != SyncInstalled || r1.State.ActiveVersion != "1.0.0" {
			t.Fatalf("install healthy v1.0.0 = %+v", r1)
		}
		mgr.ConfirmVersionHealthy(spec.ID, "1.0.0")

		// Upgrade advertises & packages 2.0.0, but entrypoint reports 1.5.0 (> 1.0.0!).
		servedTarball, servedSRI = makeConflictingNPMTarball("2.0.0", "1.5.0")
		servedVersion = "2.0.0"
		now = now.Add(2 * time.Hour)

		r2 := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: spec.ID})
		if r2.Action != SyncFailed || !errors.Is(r2.Err, ErrVersionMismatch) {
			t.Fatalf("conflicting upgrade = %+v, want ErrVersionMismatch", r2)
		}
		if st, err := mgr.State(spec.ID); err != nil || st.ActiveVersion != "1.0.0" || st.PendingVersion != "" {
			t.Fatalf("ActiveVersion should stay 1.0.0 after conflicting upgrade: %+v (err=%v)", st, err)
		}
	})
}

// TestRound4P1_3JavaFallbackOpenVSXMissingDigestToMaven verifies that when
// OpenVSX returns a java-debug VSIX without a trusted SHA-256 digest, SyncTool
// automatically falls back to Maven Central (which provides a verified JAR +
// .jar.sha256). When BOTH sources lack digests, SyncTool fails closed with
// ErrMissingChecksum.
func TestRound4P1_3JavaFallbackOpenVSXMissingDigestToMaven(t *testing.T) {
	jarBytes := makeRound4Zip(t, map[string][]byte{
		"META-INF/MANIFEST.MF": []byte("Manifest-Version: 1.0\n"),
	})
	jarSum := sha256.Sum256(jarBytes)
	jarHex := hex.EncodeToString(jarSum[:])

	vsixBytes := makeRound4Zip(t, map[string][]byte{
		"extension/server/com.microsoft.java.debug.plugin-0.53.0.jar": jarBytes,
	})

	var mavenServeChecksum atomic.Bool
	mavenServeChecksum.Store(true)

	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/openvsx/vscjava/vscode-java-debug"):
			// OpenVSX returns VSIX download URL WITHOUT any sha256 field or .sha256 sidecar!
			_, _ = fmt.Fprintf(w, `{"version":"0.53.0","files":{"download":"%s/downloads/java-debug.vsix"}}`, srvURL)
		case r.URL.Path == "/downloads/java-debug.vsix":
			_, _ = w.Write(vsixBytes)
		case r.URL.Path == "/maven/com/microsoft/java/com.microsoft.java.debug.plugin/maven-metadata.xml":
			_, _ = w.Write([]byte(`<metadata><versioning><release>0.53.0</release></versioning></metadata>`))
		case r.URL.Path == "/maven/com/microsoft/java/com.microsoft.java.debug.plugin/0.53.0/com.microsoft.java.debug.plugin-0.53.0.jar":
			_, _ = w.Write(jarBytes)
		case r.URL.Path == "/maven/com/microsoft/java/com.microsoft.java.debug.plugin/0.53.0/com.microsoft.java.debug.plugin-0.53.0.jar.sha256":
			if !mavenServeChecksum.Load() {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write([]byte(jarHex + "\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	composite := &CompositeReleaseProvider{
		OpenVSX: &OpenVSXReleaseProvider{Client: srv.Client(), BaseURL: srv.URL + "/openvsx", GOOS: "linux", GOARCH: "amd64"},
		Maven:   &MavenCentralProvider{Client: srv.Client(), BaseURL: srv.URL + "/maven"},
	}

	t.Run("openvsx-missing-digest-falls-back-to-maven", func(t *testing.T) {
		mavenServeChecksum.Store(true)
		mgr := NewManager(t.TempDir(),
			WithHTTPClient(srv.Client()),
			WithReleaseProvider(composite),
			WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
		)
		res := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "java-debug"})
		if res.Action != SyncInstalled || res.State.ActiveVersion != "0.53.0" {
			t.Fatalf("java-debug fallback to Maven = %+v, want SyncInstalled 0.53.0", res)
		}
		spec, _ := LookupSpec("java-debug")
		jarPath, found := mgr.ManagedBundleJAR(spec)
		if !found || !strings.Contains(jarPath, "com.microsoft.java.debug.plugin-0.53.0.jar") {
			t.Fatalf("ManagedBundleJAR = (%q, %v)", jarPath, found)
		}
	})

	t.Run("both-openvsx-and-maven-missing-digest-fail-closed", func(t *testing.T) {
		mavenServeChecksum.Store(false)
		mgr := NewManager(t.TempDir(),
			WithHTTPClient(srv.Client()),
			WithReleaseProvider(composite),
			WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
		)
		res := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "java-debug"})
		if res.Action != SyncFailed || !errors.Is(res.Err, ErrMissingChecksum) {
			t.Fatalf("both sources missing digest = %+v, want ErrMissingChecksum", res)
		}
		if st, err := mgr.State("java-debug"); err == nil && st.ActiveVersion != "" {
			t.Fatalf("expected no active version on fail-closed reject: %+v", st)
		}
	})
}

// TestRound4P1_6RestartRollbackAndPriorInstallBaseline verifies that a legacy
// pre-existing v1.0.0 installation (with NO LastKnownGoodVersion recorded in
// state.json) is promoted to a protected rollback baseline on upgrade, that
// automatic SyncTool defers consecutive upgrades while v2 is unverified, and
// that even if v3 is explicitly activated and fails after a Manager rebuild,
// rollback skips unverified v2 and restores v1.0.0 cleanly.
func TestRound4P1_6RestartRollbackAndPriorInstallBaseline(t *testing.T) {
	provider, srv := newSyncMockServer(t)
	now := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)
	appDir := t.TempDir()

	newMgr := func() *Manager {
		return NewManager(appDir,
			WithHTTPClient(srv.Client()),
			WithReleaseProvider(provider),
			WithClock(func() time.Time { return now }),
			WithCheckInterval(1*time.Hour),
			WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
		)
	}

	// Plant a legacy/prior v1.0.0 install with NO LastKnownGoodVersion and NO OwnedVersions.
	mgr0 := newMgr()
	v1Dir := filepath.Join(mgr0.ToolsDir(), "ruff", "1.0.0")
	if err := os.MkdirAll(v1Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	v1BinName := platformBinaryName("ruff")
	v1Bin := filepath.Join(v1Dir, v1BinName)
	if err := os.WriteFile(v1Bin, makeValidTestExecutablePayload("1.0.0"), 0o755); err != nil {
		t.Fatal(err)
	}
	legacyState := fmt.Sprintf(`{"toolId":"ruff","activeVersion":"1.0.0","activeBinary":%q}`, v1BinName)
	if err := os.WriteFile(filepath.Join(mgr0.ToolsDir(), "ruff", "state.json"), []byte(legacyState), 0o600); err != nil {
		t.Fatal(err)
	}

	// Rebuild Manager and auto-upgrade v1 -> v2 (v2 is unverified).
	mgr1 := newMgr()
	provider.setRelease("ruff", "2.0.0", makeValidTestExecutablePayload("2.0.0"))
	r2 := mgr1.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"})
	if r2.Action != SyncUpgraded || r2.State.ActiveVersion != "2.0.0" {
		t.Fatalf("upgrade legacy v1 -> v2 = %+v", r2)
	}
	if r2.State.LastKnownGoodVersion != "1.0.0" || r2.State.PendingVerificationVersion != "2.0.0" {
		t.Fatalf("expected LastKnownGood=1.0.0 PendingVerification=2.0.0, got %+v", r2.State)
	}

	// Automatic SyncTool MUST defer v3 while v2 is still PendingVerificationVersion.
	provider.setRelease("ruff", "3.0.0", makeValidTestExecutablePayload("3.0.0"))
	now = now.Add(2 * time.Hour)
	rDef := mgr1.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff"})
	if rDef.Action != SyncUpToDate || rDef.State.ActiveVersion != "2.0.0" {
		t.Fatalf("expected deferred auto-upgrade while v2 unverified, got %+v", rDef)
	}

	// Even if v3 is explicitly staged+activated without confirming v2, v1 stays protected on disk!
	spec, _ := LookupSpec("ruff")
	if _, err := mgr1.StageLatest(context.Background(), spec, nil); err != nil {
		t.Fatalf("StageLatest v3: %v", err)
	}
	if _, err := mgr1.ActivatePending("ruff"); err != nil {
		t.Fatalf("ActivatePending v3: %v", err)
	}
	if _, err := os.Stat(v1Bin); err != nil {
		t.Fatalf("prior baseline v1.0.0 was pruned: %v", err)
	}

	// Rebuild Manager (restart) and report v3 failure -> MUST skip unverified v2 and restore v1.0.0!
	mgr2 := newMgr()
	rolled, didRollback, err := mgr2.ReportVersionStartFailure("ruff", "3.0.0")
	if err != nil || !didRollback {
		t.Fatalf("ReportVersionStartFailure after restart = (%+v, %v, %v)", rolled, didRollback, err)
	}
	if rolled.ActiveVersion != "1.0.0" || !slices.Contains(rolled.RejectedVersions, "3.0.0") {
		t.Fatalf("expected rollback directly to prior baseline 1.0.0 rejecting 3.0.0, got %+v", rolled)
	}
}

// TestRound4P1_8StateWriteFailureRecoveryAndUnownedPreservation verifies:
//   - If state.json persistence fails right after directory rename, the placed
//     directory is rolled back and an immediate same-version retry succeeds;
//   - If a crash leaves a version dir on disk WITH a valid internal ownership
//     marker (.nativeidea-owned.json), same-version retry recovers cleanly;
//   - An unowned version-like dir WITHOUT the internal marker is still rejected
//     with ErrUnownedVersionDirConflict and preserved untouched.
func TestRound4P1_8StateWriteFailureRecoveryAndUnownedPreservation(t *testing.T) {
	provider, srv := newSyncMockServer(t)
	appDir := t.TempDir()
	mgr := NewManager(appDir,
		WithHTTPClient(srv.Client()),
		WithReleaseProvider(provider),
		WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
	)

	// 1. Simulate state.json write failure right after rename during v1.0.0 install.
	provider.setRelease("ruff", "1.0.0", makeValidTestExecutablePayload("1.0.0"))
	var failOnce atomic.Bool
	failOnce.Store(true)
	mgr.writeStateHook = func(toolRoot *os.Root, state ToolState) error {
		if failOnce.Swap(false) {
			return errors.New("simulated disk full during state.json write")
		}
		return writeStateToToolRoot(toolRoot, state)
	}
	rFail := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff", ForceCheck: true})
	if rFail.Action != SyncFailed {
		t.Fatalf("expected SyncFailed on simulated state.json write error, got %+v", rFail)
	}
	// Immediate same-version retry MUST succeed (not get stuck on ErrUnownedVersionDirConflict)!
	mgr.ClearFailureCooldown("ruff")
	rRetry := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff", ForceCheck: true})
	if rRetry.Action != SyncInstalled || rRetry.State.ActiveVersion != "1.0.0" {
		t.Fatalf("same-version retry after state.json write failure = %+v, want SyncInstalled 1.0.0", rRetry)
	}
	mgr.ConfirmVersionHealthy("ruff", "1.0.0")

	// 2. Simulate crash residue: v2.0.0 directory exists WITH valid .nativeidea-owned.json
	//    marker for this canonical toolsDir, without state.json mentioning 2.0.0.
	canonToolsDir, err := filepath.EvalSymlinks(mgr.ToolsDir())
	if err != nil {
		t.Fatal(err)
	}
	crashDir := filepath.Join(mgr.ToolsDir(), "ruff", "2.0.0")
	if err := os.MkdirAll(crashDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeOwnedDirMarker(crashDir, canonToolsDir, "ruff", "2.0.0"); err != nil {
		t.Fatal(err)
	}
	provider.setRelease("ruff", "2.0.0", makeValidTestExecutablePayload("2.0.0"))
	rRecover := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff", ForceCheck: true})
	if rRecover.Action != SyncUpgraded || rRecover.State.ActiveVersion != "2.0.0" {
		t.Fatalf("retry over crash-residue owned marker dir = %+v, want SyncUpgraded 2.0.0", rRecover)
	}
	mgr.ConfirmVersionHealthy("ruff", "2.0.0")

	// 3. Unowned directory 3.0.0 WITHOUT .nativeidea-owned.json MUST STILL be rejected and preserved!
	unownedDir := filepath.Join(mgr.ToolsDir(), "ruff", "3.0.0")
	if err := os.MkdirAll(unownedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	precious := filepath.Join(unownedDir, "keep.txt")
	if err := os.WriteFile(precious, []byte("hands-off"), 0o644); err != nil {
		t.Fatal(err)
	}
	provider.setRelease("ruff", "3.0.0", makeValidTestExecutablePayload("3.0.0"))
	rConflict := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "ruff", ForceCheck: true})
	if rConflict.Action != SyncFailed || !errors.Is(rConflict.Err, ErrUnownedVersionDirConflict) {
		t.Fatalf("unowned 3.0.0 without marker = %+v, want ErrUnownedVersionDirConflict", rConflict)
	}
	if got, err := os.ReadFile(precious); err != nil || string(got) != "hands-off" {
		t.Fatalf("unowned 3.0.0 contents altered: err=%v got=%q", err, string(got))
	}
}

// TestRound4P1_9PyPIDigestEndToEndManifestAndLegacyPending verifies:
//   - PyPI SHA-256 digest is verified against the downloaded wheel BEFORE pip runs
//     so tampered/forged wheels fail closed with ErrChecksumMismatch;
//   - computePayloadManifest covers critical runtime scripts even when >600 extra
//     non-critical files exceed maxPayloadManifestFiles;
//   - Legacy/incomplete pending records without PendingBinarySHA256 /
//     PendingPayloadManifest are rejected by ActivatePending with ErrMissingChecksum.
func TestRound4P1_9PyPIDigestEndToEndManifestAndLegacyPending(t *testing.T) {
	t.Run("pypi-tampered-wheel-rejected-before-pip", func(t *testing.T) {
		validWheel := makeTestWheelBytes(t, "debugpy", "1.8.14")
		validSum := sha256.Sum256(validWheel)
		validHex := hex.EncodeToString(validSum[:])
		tamperedWheel := append(slices.Clone(validWheel), []byte("TAMPERED")...)

		var pipInvoked atomic.Int32
		var srvURL string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/pypi/debugpy/json":
				_, _ = fmt.Fprintf(w, `{"info":{"version":"1.8.14"},"urls":[{"filename":"debugpy-1.8.14-py3-none-any.whl","packagetype":"bdist_wheel","url":"%s/wheels/debugpy-1.8.14-py3-none-any.whl","digests":{"sha256":%q}}]}`, srvURL, validHex)
			case "/wheels/debugpy-1.8.14-py3-none-any.whl":
				_, _ = w.Write(tamperedWheel)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()
		srvURL = srv.URL

		fakeUV := filepath.Join(t.TempDir(), "uv")
		if err := os.WriteFile(fakeUV, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		pypiProv := &PyPIReleaseProvider{Client: srv.Client(), BaseURL: srv.URL}
		mgr := NewManager(t.TempDir(),
			WithHTTPClient(srv.Client()),
			WithReleaseProvider(pypiProv),
			WithLookPath(func(name string) (string, error) {
				if name == "uv" {
					pipInvoked.Add(1)
					return fakeUV, nil
				}
				return "", os.ErrNotExist
			}),
		)
		res := mgr.SyncTool(context.Background(), SyncToolRequest{ToolID: "debugpy"})
		if res.Action != SyncFailed || !errors.Is(res.Err, ErrChecksumMismatch) {
			t.Fatalf("tampered PyPI wheel = %+v, want ErrChecksumMismatch", res)
		}
		if pipInvoked.Load() != 0 {
			t.Fatalf("pip/uv was invoked %d times despite wheel SHA-256 mismatch", pipInvoked.Load())
		}
	})

	t.Run("manifest-covers-critical-payloads-past-extra-file-cap", func(t *testing.T) {
		dir := t.TempDir()
		entry := filepath.Join(dir, "tool")
		if err := os.WriteFile(entry, makeValidTestExecutablePayload("1.0.0"), 0o755); err != nil {
			t.Fatal(err)
		}
		// Create 600 non-critical .txt files (alphabetically BEFORE z_runtime.py!)
		// to verify critical runtime payloads are hashed in priority pass and never dropped.
		for i := 0; i < 600; i++ {
			p := filepath.Join(dir, fmt.Sprintf("a_%04d.txt", i))
			if err := os.WriteFile(p, []byte("filler"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		critPy := filepath.Join(dir, "z_runtime.py")
		if err := os.WriteFile(critPy, []byte("print('original')\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		manifest, err := computePayloadManifest(dir, "tool")
		if err != nil {
			t.Fatalf("computePayloadManifest: %v", err)
		}
		if _, ok := manifest["z_runtime.py"]; !ok {
			t.Fatalf("critical script z_runtime.py missing from manifest despite priority hashing")
		}
		if err := os.WriteFile(critPy, []byte("print('tampered')\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := verifyPayloadManifest(dir, manifest); !errors.Is(err, ErrChecksumMismatch) {
			t.Fatalf("verifyPayloadManifest after tampering z_runtime.py = %v, want ErrChecksumMismatch", err)
		}
	})

	t.Run("legacy-pending-without-integrity-manifest-rejected", func(t *testing.T) {
		mgr := NewManager(t.TempDir(), WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }))
		v1Dir := filepath.Join(mgr.ToolsDir(), "ruff", "1.0.0")
		v2Dir := filepath.Join(mgr.ToolsDir(), "ruff", "2.0.0")
		if err := os.MkdirAll(v1Dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(v2Dir, 0o755); err != nil {
			t.Fatal(err)
		}
		binName := platformBinaryName("ruff")
		if err := os.WriteFile(filepath.Join(v1Dir, binName), makeValidTestExecutablePayload("1.0.0"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(v2Dir, binName), makeValidTestExecutablePayload("2.0.0"), 0o755); err != nil {
			t.Fatal(err)
		}
		// Legacy pending state lacking PendingBinarySHA256 and PendingPayloadManifest.
		stJSON := fmt.Sprintf(`{"toolId":"ruff","activeVersion":"1.0.0","activeBinary":%q,"pendingVersion":"2.0.0","pendingBinary":%q}`, binName, binName)
		if err := os.WriteFile(filepath.Join(mgr.ToolsDir(), "ruff", "state.json"), []byte(stJSON), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := mgr.ActivatePending("ruff"); !errors.Is(err, ErrMissingChecksum) {
			t.Fatalf("ActivatePending legacy record without manifest = %v, want ErrMissingChecksum", err)
		}
		if st, err := mgr.State("ruff"); err != nil || st.ActiveVersion != "1.0.0" {
			t.Fatalf("ActiveVersion should stay 1.0.0: %+v (err=%v)", st, err)
		}
	})
}
