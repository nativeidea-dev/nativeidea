package plugins

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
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
	"sync/atomic"
	"testing"

	"github.com/nsgo-dev/nsgo/nativeext"

	"github.com/nativeidea-dev/nativeidea-plugin-sdk/pkg/pluginapi"
)

type inlineScheduler struct{}

func (inlineScheduler) Post(fn func()) bool { fn(); return true }
func (inlineScheduler) Disposed() bool      { return false }

func tempPluginRoot(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Cleanup(func() { _ = RemoveReadOnlyTree(dir) })
	return dir
}

func compileTestNativeLib(t *testing.T, id, name, version string, failActivate bool) (string, string, nativeext.ModuleFormat, string) {
	t.Helper()
	target, format, ok := nativeext.CurrentTarget()
	if !ok {
		t.Skip("desktop target required")
	}
	dir := t.TempDir()
	headerPath := filepath.Join(dir, "nsgo_nativeext.h")
	if err := os.WriteFile(headerPath, []byte(nativeext.CHeader()), 0o600); err != nil {
		t.Fatal(err)
	}
	failFlag := 0
	if failActivate {
		failFlag = 1
	}
	cSrc := fmt.Sprintf(`
#include "nsgo_nativeext.h"
#include <string.h>

static nsgo_nativeext_host_v1 g_host;

static nsgo_nativeext_bytes_v1 sb(const char *s) {
	nsgo_nativeext_bytes_v1 b;
	b.ptr = (const uint8_t *)s;
	b.len = s ? (uint64_t)strlen(s) : 0;
	return b;
}

static nsgo_nativeext_status_t on_action(
	nsgo_nativeext_handle_t inst,
	nsgo_nativeext_handle_t h,
	const nsgo_nativeext_bytes_v1 *in,
	nsgo_nativeext_buffer_v1 *out,
	uintptr_t ud
) {
	(void)inst; (void)h; (void)in; (void)ud;
	const char *resp = "{\"ok\":true,\"message\":\"hello-v%s\"}";
	uint64_t n = (uint64_t)strlen(resp);
	if (!out || !out->ptr || out->cap < n) {
		if (out) out->len = n;
		return NSGO_NATIVEEXT_ERR_BUFFER_TOO_SMALL;
	}
	memcpy(out->ptr, resp, (size_t)n);
	out->len = n;
	return NSGO_NATIVEEXT_OK;
}

static nsgo_nativeext_status_t p_init(const nsgo_nativeext_host_v1 *host, const nsgo_nativeext_bytes_v1 *cfg, nsgo_nativeext_handle_t *out) {
	(void)cfg;
	g_host = *host;
	*out = 1;
	return NSGO_NATIVEEXT_OK;
}

static nsgo_nativeext_status_t p_activate(nsgo_nativeext_handle_t inst) {
	(void)inst;
	if (%d) {
		return NSGO_NATIVEEXT_ERR_EXTENSION;
	}
	nsgo_nativeext_invoke_v1 req;
	memset(&req, 0, sizeof(req));
	req.struct_size = (uint32_t)sizeof(req);
	req.service = sb("nativeidea.actions.v1");
	req.method = sb("register");
	req.payload = sb("{\"id\":\"%s.run\",\"title\":\"Run Test\"}");
	req.callback = on_action;
	return g_host.invoke_host(g_host.host_handle, &req);
}

static nsgo_nativeext_status_t p_deactivate(nsgo_nativeext_handle_t inst) {
	(void)inst;
	return NSGO_NATIVEEXT_OK;
}

static nsgo_nativeext_status_t p_destroy(nsgo_nativeext_handle_t inst) {
	(void)inst;
	return NSGO_NATIVEEXT_OK;
}

NSGO_NATIVEEXT_EXPORT nsgo_nativeext_status_t nsgo_nativeext_entry_v1(
	const nsgo_nativeext_handshake_v1 *hs,
	nsgo_nativeext_descriptor_v1 *out
) {
	(void)hs;
	out->struct_size = (uint32_t)sizeof(*out);
	out->abi_major = NSGO_NATIVEEXT_ABI_MAJOR;
	out->abi_minor = NSGO_NATIVEEXT_ABI_MINOR;
	out->flags = NSGO_NATIVEEXT_FLAG_NONE;
	out->required_capabilities = NSGO_NATIVEEXT_CAP_HOST_SERVICE;
	out->optional_capabilities = NSGO_NATIVEEXT_CAP_LOG;
	out->id = sb(%q);
	out->name = sb(%q);
	out->version = sb(%q);
	out->initialize = p_init;
	out->activate = p_activate;
	out->deactivate = p_deactivate;
	out->destroy = p_destroy;
	out->invoke = NULL;
	return NSGO_NATIVEEXT_OK;
}
`, version, failFlag, id, id, name, version)

	srcPath := filepath.Join(dir, "plugin.c")
	if err := os.WriteFile(srcPath, []byte(cSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	outPath := filepath.Join(dir, "libplugin."+string(format))
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin", "linux":
		cc, err := exec.LookPath("cc")
		if err != nil {
			t.Skip("no C compiler available")
		}
		cmd = exec.Command(cc, "-shared", "-fPIC", "-Wall", "-Wextra", "-I"+dir, "-o", outPath, srcPath)
	default:
		t.Skip("test compiler helper supports darwin/linux")
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("compile fixture: %v\n%s", err, out)
	}
	sha, err := nativeext.FileSHA256(outPath)
	if err != nil {
		t.Fatal(err)
	}
	return outPath, target, format, sha
}

func buildSignedPluginZip(t *testing.T, id, publisher, name, version string, activationEvents []string, failActivate bool, priv ed25519.PrivateKey) ([]byte, string) {
	t.Helper()
	libPath, target, format, libSHA := compileTestNativeLib(t, id, name, version, failActivate)
	stage := t.TempDir()
	libRel := "lib/libplugin." + string(format)
	if err := os.MkdirAll(filepath.Join(stage, "lib"), 0o755); err != nil {
		t.Fatal(err)
	}
	libBytes, err := os.ReadFile(libPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stage, filepath.FromSlash(libRel)), libBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	var evYAML strings.Builder
	for _, ev := range activationEvents {
		evYAML.WriteString("  - " + ev + "\n")
	}
	pluginYAML := fmt.Sprintf(`schema_version: 1
id: %s
name: %q
publisher: %s
version: %q
min_ide_version: "0.1.0"
description: "Fixture plugin"
category: "Tools"
permissions:
  - host_service
activation_events:
%scontributes:
  actions:
    - id: %s.run
      title: "Run Fixture"
      shortcut: "ctrl+alt+shift+p"
`, id, name, publisher, version, evYAML.String(), id)
	if err := os.WriteFile(filepath.Join(stage, PluginManifestFileName), []byte(pluginYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	extYAML := fmt.Sprintf(`schema_version: 1
id: %s
name: %q
version: %q
abi:
  major: 1
  minor: 0
unload_policy: resident
capabilities:
  required:
    - host_service
  optional:
    - log
targets:
  %s:
    path: %s
    format: %s
    sha256: %q
`, id, name, version, target, libRel, format, libSHA)
	if err := os.WriteFile(filepath.Join(stage, NativeExtManifestFileName), []byte(extYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	if priv != nil {
		if _, err := pluginapi.SignDirectory(stage, id, version, target, publisher+"-key", priv, true); err != nil {
			t.Fatal(err)
		}
	}
	zipBytes, err := BuildPackageZIP(stage)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(zipBytes)
	return zipBytes, hex.EncodeToString(sum[:])
}

func TestSafeZipExtractionRejectsTraversalAndSymlink(t *testing.T) {
	// 1. Path traversal ".."
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create("../evil.txt")
	_, _ = w.Write([]byte("nope"))
	_ = zw.Close()
	if err := ExtractPackageZIP(buf.Bytes(), t.TempDir()); !errors.Is(err, ErrUnsafeArchive) {
		t.Fatalf("expected ErrUnsafeArchive for traversal, got %v", err)
	}

	// 2. Absolute path
	buf.Reset()
	zw = zip.NewWriter(&buf)
	w, _ = zw.Create("/etc/passwd")
	_, _ = w.Write([]byte("nope"))
	_ = zw.Close()
	if err := ExtractPackageZIP(buf.Bytes(), t.TempDir()); !errors.Is(err, ErrUnsafeArchive) {
		t.Fatalf("expected ErrUnsafeArchive for absolute path, got %v", err)
	}

	// 3. Symlink entry
	buf.Reset()
	zw = zip.NewWriter(&buf)
	hdr := &zip.FileHeader{Name: "link"}
	hdr.SetMode(os.ModeSymlink | 0o777)
	w, _ = zw.CreateHeader(hdr)
	_, _ = w.Write([]byte("/tmp/target"))
	_ = zw.Close()
	if err := ExtractPackageZIP(buf.Bytes(), t.TempDir()); !errors.Is(err, ErrUnsafeArchive) {
		t.Fatalf("expected ErrUnsafeArchive for symlink, got %v", err)
	}
}

func TestSignatureVerificationTamperUnsignedAndTrustTiers(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	otherPub, otherPriv, _ := ed25519.GenerateKey(rand.Reader)
	_ = otherPub

	// Unsigned rejected by default
	unsignedZip, _ := buildSignedPluginZip(t, "acme.demo", "acme", "Demo", "1.0.0", []string{"onCommand:acme.demo.run"}, false, nil)
	mgr := NewManager(ManagerOptions{
		RootDir: tempPluginRoot(t),
		Policy:  TrustPolicy{PublisherKeys: map[string][]ed25519.PublicKey{"acme": {pub}}},
	})
	if _, err := mgr.InstallPackageBytes(context.Background(), unsignedZip, SourceLocal, false); !errors.Is(err, ErrUnsignedPlugin) {
		t.Fatalf("expected ErrUnsignedPlugin, got %v", err)
	}

	// Valid community signature accepted with VerifiedCommunity tier
	signedZip, _ := buildSignedPluginZip(t, "acme.demo", "acme", "Demo", "1.0.0", []string{"onCommand:acme.demo.run"}, false, priv)
	ps, err := mgr.InstallPackageBytes(context.Background(), signedZip, SourceLocal, false)
	if err != nil {
		t.Fatalf("InstallPackageBytes valid: %v", err)
	}
	if ps.State.TrustTier != TrustVerifiedCommunity {
		t.Fatalf("TrustTier = %q, want %q", ps.State.TrustTier, TrustVerifiedCommunity)
	}

	// Wrong key (untrusted) rejected when AllowUnverified == false
	untrustedZip, _ := buildSignedPluginZip(t, "acme.other", "acme", "Other", "1.0.0", []string{"onCommand:acme.other.run"}, false, otherPriv)
	if _, err := mgr.InstallPackageBytes(context.Background(), untrustedZip, SourceLocal, false); !errors.Is(err, ErrUntrustedKey) {
		t.Fatalf("expected ErrUntrustedKey, got %v", err)
	}

	// Tampered file inside signed zip rejected
	tamperStage := t.TempDir()
	if err := ExtractPackageZIP(signedZip, tamperStage); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tamperStage, "extra.txt"), []byte("tampered"), 0o600); err != nil {
		t.Fatal(err)
	}
	tamperedZip, err := BuildPackageZIP(tamperStage)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.InstallPackageBytes(context.Background(), tamperedZip, SourceLocal, true); !errors.Is(err, ErrTamperedPackage) {
		t.Fatalf("expected ErrTamperedPackage even with dev mode, got %v", err)
	}
}

func TestLazyActivationDisableRollbackAndResidentRestart(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	root := tempPluginRoot(t)

	host := nativeext.NewHost(nil, nativeext.HostOptions{Scheduler: inlineScheduler{}})
	var registeredCount atomic.Int32
	var lastCB *nativeext.Callback
	_ = host.RegisterService(pluginapi.ServiceActions, pluginapi.MethodActionRegister, nativeext.ServiceOptions{},
		func(sctx *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			_, cb, err := sctx.BindHandle(func() {
				registeredCount.Add(-1)
				lastCB = nil
			})
			if err != nil {
				return nil, err
			}
			registeredCount.Add(1)
			lastCB = cb
			return nil, nil
		})

	var rolledBack RollbackEvent
	var restartNotified bool
	mgr := NewManager(ManagerOptions{
		RootDir: root,
		Host:    host,
		Policy:  TrustPolicy{PublisherKeys: map[string][]ed25519.PublicKey{"acme": {pub}}},
		OnRollback: func(ev RollbackEvent) {
			rolledBack = ev
		},
		OnRestartRequired: func(string, string) {
			restartNotified = true
		},
	})

	// Install v1 (lazy: onCommand only, NOT onStartup).
	v1Zip, _ := buildSignedPluginZip(t, "acme.lazy", "acme", "Lazy", "1.0.0", []string{"onCommand:acme.lazy.run"}, false, priv)
	ps, err := mgr.InstallPackageBytes(context.Background(), v1Zip, SourceLocal, false)
	if err != nil {
		t.Fatalf("install v1: %v", err)
	}
	if ps.Loaded || ps.Active || registeredCount.Load() != 0 {
		t.Fatalf("lazy plugin should not dlopen on install: loaded=%v active=%v count=%d", ps.Loaded, ps.Active, registeredCount.Load())
	}

	// Stage a failing v2 BEFORE v1 is loaded to exercise first-boot automatic rollback.
	v2BadZip, _ := buildSignedPluginZip(t, "acme.lazy", "acme", "Lazy", "2.0.0", []string{"onCommand:acme.lazy.run"}, true, priv)
	ps, err = mgr.InstallPackageBytes(context.Background(), v2BadZip, SourceLocal, false)
	if err != nil {
		t.Fatalf("install v2: %v", err)
	}
	if !ps.State.BootPending || ps.State.PreviousVersion != "1.0.0" {
		t.Fatalf("expected BootPending with previousVersion=1.0.0, got %+v", ps.State)
	}

	// Trigger command: v2 fails activation -> automatic rollback to 1.0.0!
	if err := mgr.TriggerCommand(context.Background(), "acme.lazy.run"); err == nil {
		t.Fatal("expected v2 activation failure")
	}
	if rolledBack.PluginID != "acme.lazy" || rolledBack.FailedVersion != "2.0.0" || rolledBack.RolledBackTo != "1.0.0" {
		t.Fatalf("unexpected rollback event: %+v", rolledBack)
	}
	ps, _ = mgr.Get("acme.lazy")
	if ps.State.ActiveVersion != "1.0.0" || ps.State.BootPending {
		t.Fatalf("expected rolled back ActiveVersion=1.0.0 and BootPending=false, got %+v", ps.State)
	}

	// Trigger command again: now activates v1 cleanly and invokes callback!
	if err := mgr.TriggerCommand(context.Background(), "acme.lazy.run"); err != nil {
		t.Fatalf("TriggerCommand v1: %v", err)
	}
	if registeredCount.Load() != 1 || lastCB == nil {
		t.Fatalf("expected 1 registered action after activation, got %d", registeredCount.Load())
	}
	out, err := lastCB.Invoke(nil)
	if err != nil || !strings.Contains(string(out), "hello-v1.0.0") {
		t.Fatalf("callback output = %q, err = %v", out, err)
	}

	// Disable detaches bound handles cleanly via Deactivate.
	if err := mgr.Disable("acme.lazy"); err != nil {
		t.Fatalf("Disable: %v", err)
	}
	if registeredCount.Load() != 0 {
		t.Fatalf("expected bound handles released on Disable, got %d", registeredCount.Load())
	}

	// Uninstall closes resident module and sets RestartRequired + PendingRemove.
	if err := mgr.Uninstall("acme.lazy"); err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	if !mgr.RestartRequired() || !restartNotified {
		t.Fatalf("expected RestartRequired=true and notification after resident Uninstall")
	}

	// Next Startup applies PendingRemove and cleans directory.
	mgr2 := NewManager(ManagerOptions{RootDir: root})
	if err := mgr2.Startup(context.Background()); err != nil {
		t.Fatalf("Startup2: %v", err)
	}
	if _, ok := mgr2.Get("acme.lazy"); ok {
		t.Fatal("expected pending remove to be purged on next Startup")
	}
}

func TestMarketplaceETagMirrorDownloadAndKillSwitch(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	target := CurrentTargetName()
	if target == "" {
		t.Skip("desktop target required")
	}
	pkgBytes, pkgSHA := buildSignedPluginZip(t, "acme.market", "acme", "Market Plugin", "1.0.0", []string{"onCommand:acme.market.run"}, false, priv)

	var indexHits atomic.Int32
	var mirrorHits atomic.Int32
	revokedMode := atomic.Bool{}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/index.json":
			indexHits.Add(1)
			etag := `"v1"`
			if revokedMode.Load() {
				etag = `"v2"`
			}
			if r.Header.Get("If-None-Match") == etag {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			idx := RegistryIndex{
				SchemaVersion: 1,
				Publishers: map[string]RegistryPublisher{
					"acme": {
						Name:       "Acme",
						PublicKeys: []string{base64.StdEncoding.EncodeToString(pub)},
					},
				},
				Plugins: []RegistryPlugin{
					{
						ID:          "acme.market",
						Name:        "Market Plugin",
						Publisher:   "acme",
						Description: "Test marketplace plugin",
						Category:    "Tools",
						Versions: []RegistryPluginVersion{
							{
								Version: "1.0.0",
								Artifacts: map[string]RegistryArtifact{
									target: {
										URL:    "https://github.com/acme/market/releases/download/v1.0.0/acme.market.niplugin",
										SHA256: pkgSHA,
									},
								},
							},
						},
					},
				},
			}
			if revokedMode.Load() {
				idx.Revoked.PluginIDs = []string{"acme.market"}
			}
			w.Header().Set("ETag", etag)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(idx)

		case strings.HasPrefix(r.URL.Path, "/https://github.com/acme/market/"):
			mirrorHits.Add(1)
			_, _ = w.Write(pkgBytes)

		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	var revokedEvents []RevokedEvent
	mgr := NewManager(ManagerOptions{
		RootDir: tempPluginRoot(t),
		OnRevoked: func(ev RevokedEvent) {
			revokedEvents = append(revokedEvents, ev)
		},
	})

	// 1. Fetch index (initial)
	res1, err := mgr.RefreshMarketplace(context.Background(), srv.URL+"/index.json", "")
	if err != nil || res1.FromCache || res1.ETag != `"v1"` {
		t.Fatalf("FetchIndex 1: res=%+v err=%v", res1, err)
	}
	// 2. Fetch index again -> ETag 304 Not Modified
	res2, err := mgr.RefreshMarketplace(context.Background(), srv.URL+"/index.json", "")
	if err != nil || !res2.NotModified || !res2.FromCache {
		t.Fatalf("FetchIndex 2 expected 304 cached: res=%+v err=%v", res2, err)
	}

	// 3. Install through Download Mirrors prefix -> verifies GitHub URL rewriting
	ps, err := mgr.InstallFromMarketplace(context.Background(), "acme.market", "", srv.URL+"/")
	if err != nil {
		t.Fatalf("InstallFromMarketplace: %v", err)
	}
	if mirrorHits.Load() != 1 {
		t.Fatalf("expected mirror prefix to receive download request, got %d hits", mirrorHits.Load())
	}
	if ps.State.TrustTier != TrustVerifiedCommunity || !ps.State.Enabled {
		t.Fatalf("unexpected installed state: %+v", ps.State)
	}

	// 4. Refresh index with kill-switch revocation -> plugin auto-disabled!
	revokedMode.Store(true)
	if _, err := mgr.RefreshMarketplace(context.Background(), srv.URL+"/index.json", ""); err != nil {
		t.Fatalf("RefreshMarketplace revoked: %v", err)
	}
	ps, _ = mgr.Get("acme.market")
	if ps.State.Enabled || ps.State.RevokedReason == "" || len(revokedEvents) != 1 {
		t.Fatalf("expected revoked plugin to be disabled, got state=%+v events=%+v", ps.State, revokedEvents)
	}
}

func TestProjectPluginsGatedByProjectTrust(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	projectDir := t.TempDir()
	zipBytes, _ := buildSignedPluginZip(t, "acme.proj", "acme", "Project Plugin", "1.0.0", []string{"onCommand:acme.proj.run"}, false, priv)
	pluginDir := filepath.Join(projectDir, ".nativeidea", "plugins", "acme.proj")
	if err := ExtractPackageZIP(zipBytes, pluginDir); err != nil {
		t.Fatal(err)
	}

	mgr := NewManager(ManagerOptions{
		RootDir: tempPluginRoot(t),
		Policy:  TrustPolicy{PublisherKeys: map[string][]ed25519.PublicKey{"acme": {pub}}},
	})

	// Restricted Mode (trusted=false): project plugin MUST NOT be discovered or loaded.
	if err := mgr.SyncProjectPlugins(context.Background(), projectDir, false); err != nil {
		t.Fatal(err)
	}
	if _, ok := mgr.Get("acme.proj"); ok {
		t.Fatal("project plugin was exposed in Restricted Mode")
	}

	// Trusted project: project plugin becomes available.
	if err := mgr.SyncProjectPlugins(context.Background(), projectDir, true); err != nil {
		t.Fatal(err)
	}
	if _, ok := mgr.Get("acme.proj"); !ok {
		t.Fatal("project plugin was not discovered after trusting project")
	}

	// Revoking trust removes it immediately.
	if err := mgr.SyncProjectPlugins(context.Background(), projectDir, false); err != nil {
		t.Fatal(err)
	}
	if _, ok := mgr.Get("acme.proj"); ok {
		t.Fatal("project plugin remained after revoking project trust")
	}
}

func TestLinkUnlinkOfficialTierReadOnlyStagingAndOfflineFallback(t *testing.T) {
	offPub, offPriv, _ := ed25519.GenerateKey(rand.Reader)
	root := tempPluginRoot(t)

	// 1. Official trust tier + read-only staging check
	signedZip, _ := buildSignedPluginZip(t, "nativeidea.official", "nativeidea", "Official Ext", "1.0.0",
		[]string{"onLanguage:go", "onWorkspaceContains:**/go.mod"}, false, offPriv)
	mgr := NewManager(ManagerOptions{
		RootDir: root,
		Policy:  TrustPolicy{OfficialKeys: []ed25519.PublicKey{offPub}},
	})
	ps, err := mgr.InstallPackageBytes(context.Background(), signedZip, SourceLocal, false)
	if err != nil {
		t.Fatalf("install official: %v", err)
	}
	if ps.State.TrustTier != TrustOfficial {
		t.Fatalf("TrustTier = %q, want %q", ps.State.TrustTier, TrustOfficial)
	}
	info, err := os.Stat(filepath.Join(ps.StageDir, PluginManifestFileName))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o222 != 0 {
		t.Fatalf("staged manifest is writable: %o", info.Mode().Perm())
	}
	if !ps.Manifest.MatchesLanguage("go") || !ps.Manifest.MatchesWorkspace([]string{"sub/go.mod"}) {
		t.Fatal("expected onLanguage and onWorkspaceContains matchers to succeed")
	}

	// 2. LinkDir / Unlink without deleting developer directory
	devDir := t.TempDir()
	if err := ExtractPackageZIP(signedZip, devDir); err != nil {
		t.Fatal(err)
	}
	linked, err := mgr.LinkDir(context.Background(), devDir)
	if err != nil {
		t.Fatalf("LinkDir: %v", err)
	}
	if linked.State.Source != SourceLinked || linked.State.LinkedDir != devDir {
		t.Fatalf("unexpected linked state: %+v", linked.State)
	}
	if err := mgr.Unlink(linked.State.ID); err != nil {
		t.Fatalf("Unlink: %v", err)
	}
	if _, err := os.Stat(filepath.Join(devDir, PluginManifestFileName)); err != nil {
		t.Fatalf("Unlink deleted developer source directory: %v", err)
	}

	// 3. Offline cache fallback when server is closed
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"offline-v1"`)
		_ = json.NewEncoder(w).Encode(RegistryIndex{
			SchemaVersion: 1,
			Plugins:       []RegistryPlugin{{ID: "nativeidea.cached", Name: "Cached", Publisher: "nativeidea"}},
		})
	}))
	res, err := mgr.RefreshMarketplace(context.Background(), srv.URL+"/index.json", "")
	if err != nil || len(res.Index.Plugins) != 1 {
		t.Fatalf("initial fetch: res=%+v err=%v", res, err)
	}
	srv.Close() // simulate offline
	offlineRes, err := mgr.RefreshMarketplace(context.Background(), srv.URL+"/index.json", "")
	if err != nil || !offlineRes.FromCache || len(offlineRes.Index.Plugins) != 1 {
		t.Fatalf("offline fallback failed: res=%+v err=%v", offlineRes, err)
	}
}

func TestRegistryPluginVersionCompatibleWithIDE(t *testing.T) {
	cases := []struct {
		minIDE string
		curIDE string
		want   bool
	}{
		{"", "0.1.58", true},
		{"0.1.0", "", true},
		{"0.1.0", "dev", true},
		{"0.1.0", "0.1.58", true},
		{"0.1.58", "0.1.58", true},
		{"0.2.0", "0.1.58", false},
		{"1.0.0", "0.9.9", false},
		{"v0.1.58", "v0.2.0", true},
		{"V0.1.0", "V0.1.58", true},
		{"not-a-semver", "0.1.58", false},
		{"not-a-semver", "", false},
		{"not-a-semver", "dev", false},
	}
	for _, tc := range cases {
		v := RegistryPluginVersion{Version: "1.0.0", MinIDEVersion: tc.minIDE}
		if got := v.CompatibleWithIDE(tc.curIDE); got != tc.want {
			t.Errorf("CompatibleWithIDE(min=%q, cur=%q) = %v, want %v", tc.minIDE, tc.curIDE, got, tc.want)
		}
		pm := &PluginManifest{MinIDEVersion: tc.minIDE}
		if got := pm.CompatibleWithIDE(tc.curIDE); got != tc.want {
			t.Errorf("PluginManifest.CompatibleWithIDE(min=%q, cur=%q) = %v, want %v", tc.minIDE, tc.curIDE, got, tc.want)
		}
	}

	mgr := NewManager(ManagerOptions{
		RootDir:    tempPluginRoot(t),
		IDEVersion: "0.1.58",
	})
	mgr.SetIndex(&RegistryIndex{
		SchemaVersion: 1,
		Plugins: []RegistryPlugin{
			{
				ID:        "acme.future",
				Name:      "Future Plugin",
				Publisher: "acme",
				Versions: []RegistryPluginVersion{
					{
						Version:       "1.0.0",
						MinIDEVersion: "9.0.0",
						Artifacts: map[string]RegistryArtifact{
							"universal": {URL: "https://example.com/future.niplugin", SHA256: strings.Repeat("a", 64)},
						},
					},
				},
			},
		},
	})
	if _, err := mgr.InstallFromMarketplace(context.Background(), "acme.future", "", ""); !errors.Is(err, ErrIncompatibleIDE) {
		t.Fatalf("InstallFromMarketplace incompatible IDE err = %v, want ErrIncompatibleIDE", err)
	}
}

func TestManagerListUpdateVerFiltersIncompatibleVersions(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	root := tempPluginRoot(t)
	mgr := NewManager(ManagerOptions{
		RootDir:    root,
		IDEVersion: "0.1.58",
		Policy: TrustPolicy{
			PublisherKeys: map[string][]ed25519.PublicKey{"acme": {pub}},
		},
	})

	// Install acme.demo v1.0.0 and acme.stuck v1.0.0.
	for _, id := range []string{"acme.demo", "acme.stuck"} {
		stage := t.TempDir()
		manifest := "schema_version: 1\nid: " + id + "\nname: " + id + "\npublisher: acme\nversion: 1.0.0\n"
		if err := os.WriteFile(filepath.Join(stage, PluginManifestFileName), []byte(manifest), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := pluginapi.SignDirectory(stage, id, "1.0.0", "universal", "acme-key", priv, true); err != nil {
			t.Fatal(err)
		}
		pkg, err := BuildPackageZIP(stage)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := mgr.InstallPackageBytes(context.Background(), pkg, SourceMarketplace, false); err != nil {
			t.Fatalf("install %s: %v", id, err)
		}
	}

	target := CurrentTargetName()
	otherTarget := "windows_x64"
	if target == otherTarget {
		otherTarget = "linux_x64"
	}

	mgr.SetIndex(&RegistryIndex{
		SchemaVersion: 1,
		Plugins: []RegistryPlugin{
			{
				ID:        "acme.demo",
				Name:      "Demo",
				Publisher: "acme",
				Versions: []RegistryPluginVersion{
					{
						Version:       "1.5.0",
						MinIDEVersion: "0.1.0",
						Artifacts:     map[string]RegistryArtifact{"universal": {URL: "https://example.com/150.niplugin", SHA256: strings.Repeat("a", 64)}},
					},
					{
						Version:       "2.0.0",
						MinIDEVersion: "0.1.0",
						Artifacts:     map[string]RegistryArtifact{otherTarget: {URL: "https://example.com/200.niplugin", SHA256: strings.Repeat("b", 64)}},
					},
					{
						Version:       "3.0.0",
						MinIDEVersion: "9.0.0",
						Artifacts:     map[string]RegistryArtifact{"universal": {URL: "https://example.com/300.niplugin", SHA256: strings.Repeat("c", 64)}},
					},
				},
			},
			{
				ID:        "acme.stuck",
				Name:      "Stuck",
				Publisher: "acme",
				Versions: []RegistryPluginVersion{
					{
						Version:       "2.0.0",
						MinIDEVersion: "9.0.0",
						Artifacts:     map[string]RegistryArtifact{"universal": {URL: "https://example.com/stuck200.niplugin", SHA256: strings.Repeat("d", 64)}},
					},
					{
						Version:       "2.1.0",
						MinIDEVersion: "0.1.0",
						Artifacts:     map[string]RegistryArtifact{otherTarget: {URL: "https://example.com/stuck210.niplugin", SHA256: strings.Repeat("e", 64)}},
					},
				},
			},
		},
	})

	demo, ok := mgr.Get("acme.demo")
	if !ok || demo.UpdateVer != "1.5.0" {
		t.Fatalf("acme.demo UpdateVer = %q (ok=%v), want 1.5.0 (filtering incompatible 2.0.0 and 3.0.0)", demo.UpdateVer, ok)
	}
	stuck, ok := mgr.Get("acme.stuck")
	if !ok || stuck.UpdateVer != "" {
		t.Fatalf("acme.stuck UpdateVer = %q (ok=%v), want empty when all newer versions are incompatible", stuck.UpdateVer, ok)
	}
}

func TestBuiltinOfficialPublicKeyEncoding(t *testing.T) {
	if len(BuiltinOfficialPublicKey) != ed25519.PublicKeySize {
		t.Fatalf("BuiltinOfficialPublicKey length = %d, want %d", len(BuiltinOfficialPublicKey), ed25519.PublicKeySize)
	}
	const wantBase64 = "Kov9uDxzwjU+kR2Bt5HGTYNRphFP3t7RRSq3VbUeC0A="
	if got := base64.StdEncoding.EncodeToString(BuiltinOfficialPublicKey); got != wantBase64 {
		t.Fatalf("BuiltinOfficialPublicKey base64 = %q, want %q", got, wantBase64)
	}
}

func TestParsePluginManifestToolWindowOnUse(t *testing.T) {
	raw := []byte(`
schema_version: 1
id: acme.tools
name: "Acme Tools"
publisher: acme
version: "1.0.0"
contributes:
  tool_windows:
    - id: acme.tools.default
      title: "Default"
      slot: bottom_left
    - id: acme.tools.pinned
      title: "Pinned"
      slot: bottom_left
      on_use: false
    - id: acme.tools.lazyRight
      title: "Lazy Right"
      slot: right_top
      on_use: true
`)
	pm, err := ParsePluginManifest(raw)
	if err != nil {
		t.Fatalf("ParsePluginManifest: %v", err)
	}
	if len(pm.Contributes.ToolWindows) != 3 {
		t.Fatalf("tool_windows len = %d, want 3", len(pm.Contributes.ToolWindows))
	}
	if pm.Contributes.ToolWindows[0].OnUse != nil {
		t.Fatalf("default tool window OnUse = %v, want nil", *pm.Contributes.ToolWindows[0].OnUse)
	}
	if pm.Contributes.ToolWindows[1].OnUse == nil || *pm.Contributes.ToolWindows[1].OnUse {
		t.Fatalf("pinned tool window OnUse = %v, want false", pm.Contributes.ToolWindows[1].OnUse)
	}
	if pm.Contributes.ToolWindows[2].OnUse == nil || !*pm.Contributes.ToolWindows[2].OnUse {
		t.Fatalf("lazyRight tool window OnUse = %v, want true", pm.Contributes.ToolWindows[2].OnUse)
	}
}
