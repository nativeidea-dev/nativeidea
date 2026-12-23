package plugins

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/nativeext"

	"github.com/nativeidea-dev/nativeidea-plugin-sdk/pkg/pluginapi"
)

func TestSanitizePluginDirIDAndPathProvisioning(t *testing.T) {
	appData := filepath.Join(t.TempDir(), "app-data")
	appCache := filepath.Join(t.TempDir(), "app-cache")
	mgr := NewManager(ManagerOptions{
		RootDir:      filepath.Join(appData, "plugins"),
		DataRootDir:  filepath.Join(appData, "plugin-data"),
		CacheRootDir: filepath.Join(appCache, "plugin-cache"),
	})

	validIDs := []struct {
		in   string
		want string
	}{
		{"acme.demo", "acme.demo"},
		{"Acme.My-Plugin_1", "acme.my-plugin_1"},
		{"nativeidea.db-pro", "nativeidea.db-pro"},
	}
	for _, tc := range validIDs {
		gotSeg, err := SanitizePluginDirID(tc.in)
		if err != nil {
			t.Fatalf("SanitizePluginDirID(%q) unexpected error: %v", tc.in, err)
		}
		if gotSeg != tc.want {
			t.Fatalf("SanitizePluginDirID(%q) = %q, want %q", tc.in, gotSeg, tc.want)
		}
		dataDir, err := mgr.DataDir(tc.in)
		if err != nil {
			t.Fatalf("DataDir(%q) error: %v", tc.in, err)
		}
		wantData := filepath.Join(appData, "plugin-data", tc.want)
		if dataDir != wantData {
			t.Fatalf("DataDir(%q) = %q, want %q", tc.in, dataDir, wantData)
		}
		cacheDir, err := mgr.CacheDir(tc.in)
		if err != nil {
			t.Fatalf("CacheDir(%q) error: %v", tc.in, err)
		}
		wantCache := filepath.Join(appCache, "plugin-cache", tc.want)
		if cacheDir != wantCache {
			t.Fatalf("CacheDir(%q) = %q, want %q", tc.in, cacheDir, wantCache)
		}

		ensuredData, ensuredCache, err := mgr.EnsurePluginDirs(tc.in)
		if err != nil {
			t.Fatalf("EnsurePluginDirs(%q) error: %v", tc.in, err)
		}
		if ensuredData != wantData || ensuredCache != wantCache {
			t.Fatalf("EnsurePluginDirs(%q) = (%q, %q), want (%q, %q)", tc.in, ensuredData, ensuredCache, wantData, wantCache)
		}
		for _, dir := range []string{ensuredData, ensuredCache} {
			info, err := os.Stat(dir)
			if err != nil {
				t.Fatalf("Stat(%q): %v", dir, err)
			}
			if !info.IsDir() {
				t.Fatalf("%q is not a directory", dir)
			}
			if runtime.GOOS != "windows" && info.Mode().Perm() != 0o700 {
				t.Fatalf("%q permissions = %#o, want 0700", dir, info.Mode().Perm())
			}
		}
	}

	invalidIDs := []string{
		"",
		" ",
		" acme.demo",
		"acme.demo ",
		".",
		"..",
		"../escape",
		"acme/../escape",
		"acme..demo",
		"acme/demo",
		`acme\demo`,
		".hidden",
		"-leading-dash",
		"trailing-dot.",
		"trailing-dash-",
		"acme.demo-",
		"con",
		"CON",
		"con.demo",
		"CON.plugin",
		"prn",
		"prn.app",
		"aux",
		"aux.ext",
		"nul",
		"NUL.plugin",
		"com1",
		"com1.demo",
		"com9.test",
		"lpt1",
		"lpt1.demo",
		"lpt9.test",
		"C:drive",
		"acme.demo\x00evil",
		"acme.demo\nline",
		"acme.demo:colon",
		strings.Repeat("a", 129),
	}
	for _, bad := range invalidIDs {
		if _, err := SanitizePluginDirID(bad); err == nil {
			t.Fatalf("SanitizePluginDirID(%q) succeeded, want error", bad)
		}
		if _, err := mgr.DataDir(bad); err == nil {
			t.Fatalf("DataDir(%q) succeeded, want error", bad)
		}
		if _, err := mgr.CacheDir(bad); err == nil {
			t.Fatalf("CacheDir(%q) succeeded, want error", bad)
		}
		if _, _, err := mgr.EnsurePluginDirs(bad); err == nil {
			t.Fatalf("EnsurePluginDirs(%q) succeeded, want error", bad)
		}
	}

	if runtime.GOOS != "windows" {
		// Existing looser parent directories (0755) must be tightened to 0700.
		tightRoot := t.TempDir()
		looseDataBase := filepath.Join(tightRoot, "plugin-data")
		looseCacheBase := filepath.Join(tightRoot, "plugin-cache")
		if err := os.MkdirAll(looseDataBase, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(looseDataBase, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(looseCacheBase, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(looseCacheBase, 0o755); err != nil {
			t.Fatal(err)
		}
		tightMgr := NewManager(ManagerOptions{
			RootDir:      filepath.Join(tightRoot, "plugins"),
			DataRootDir:  looseDataBase,
			CacheRootDir: looseCacheBase,
		})
		if _, _, err := tightMgr.EnsurePluginDirs("acme.tight"); err != nil {
			t.Fatalf("EnsurePluginDirs(acme.tight): %v", err)
		}
		for _, base := range []string{looseDataBase, looseCacheBase} {
			info, err := os.Lstat(base)
			if err != nil {
				t.Fatalf("Lstat(%q): %v", base, err)
			}
			if info.Mode().Perm() != 0o700 {
				t.Fatalf("parent dir %q permissions = %#o, want 0700", base, info.Mode().Perm())
			}
		}

		// Reject a pre-planted symlink pointing outside plugin-data.
		outside := t.TempDir()
		if err := os.MkdirAll(filepath.Join(appData, "plugin-data"), 0o700); err != nil {
			t.Fatal(err)
		}
		symlinkPath := filepath.Join(appData, "plugin-data", "acme.symlinked")
		if err := os.Symlink(outside, symlinkPath); err != nil {
			t.Fatal(err)
		}
		if _, _, err := mgr.EnsurePluginDirs("acme.symlinked"); err == nil {
			t.Fatal("EnsurePluginDirs accepted symlinked plugin data directory, want error")
		}

		// Reject symlinked plugin-data or plugin-cache parent directories.
		parentSymlinkRoot := t.TempDir()
		outsideParent := t.TempDir()
		symlinkDataBase := filepath.Join(parentSymlinkRoot, "plugin-data")
		if err := os.Symlink(outsideParent, symlinkDataBase); err != nil {
			t.Fatal(err)
		}
		parentSymlinkMgr := NewManager(ManagerOptions{
			RootDir:      filepath.Join(parentSymlinkRoot, "plugins"),
			DataRootDir:  symlinkDataBase,
			CacheRootDir: filepath.Join(parentSymlinkRoot, "plugin-cache"),
		})
		if _, _, err := parentSymlinkMgr.EnsurePluginDirs("acme.parentsym"); err == nil {
			t.Fatal("EnsurePluginDirs accepted symlinked plugin-data parent directory, want error")
		}

		cacheSymlinkRoot := t.TempDir()
		symlinkCacheBase := filepath.Join(cacheSymlinkRoot, "plugin-cache")
		if err := os.Symlink(outsideParent, symlinkCacheBase); err != nil {
			t.Fatal(err)
		}
		cacheSymlinkMgr := NewManager(ManagerOptions{
			RootDir:      filepath.Join(cacheSymlinkRoot, "plugins"),
			DataRootDir:  filepath.Join(cacheSymlinkRoot, "plugin-data"),
			CacheRootDir: symlinkCacheBase,
		})
		if _, _, err := cacheSymlinkMgr.EnsurePluginDirs("acme.cachesym"); err == nil {
			t.Fatal("EnsurePluginDirs accepted symlinked plugin-cache parent directory, want error")
		}
	}
}

func TestManagerHasPermissionProjectTrustAndConcurrentRace(t *testing.T) {
	root := tempPluginRoot(t)
	projectRoot := t.TempDir()
	projPluginDir := filepath.Join(projectRoot, ".nativeidea", "plugins", "acme.projsec")
	if err := os.MkdirAll(projPluginDir, 0o755); err != nil {
		t.Fatal(err)
	}
	projManifest := []byte(`
schema_version: 1
id: acme.projsec
name: Project Secret Plugin
publisher: acme
version: 1.0.0
permissions:
  - secrets
  - ssh_tunnel
`)
	if err := os.WriteFile(filepath.Join(projPluginDir, PluginManifestFileName), projManifest, 0o600); err != nil {
		t.Fatal(err)
	}

	policy := DefaultTrustPolicy()
	policy.AllowUnverified = true
	mgr := NewManager(ManagerOptions{RootDir: root, Policy: policy})

	// Untrusted project: project plugin is never loaded and has no permissions.
	if err := mgr.SyncProjectPlugins(context.Background(), projectRoot, false); err != nil {
		t.Fatalf("SyncProjectPlugins(untrusted): %v", err)
	}
	if mgr.HasPermission("acme.projsec", PermissionSecrets) {
		t.Fatal("expected untrusted project plugin HasPermission = false")
	}

	// Trusted project: project plugin is loaded and granted declared permissions.
	if err := mgr.SyncProjectPlugins(context.Background(), projectRoot, true); err != nil {
		t.Fatalf("SyncProjectPlugins(trusted): %v", err)
	}
	if !mgr.HasPermission("acme.projsec", PermissionSecrets) || !mgr.HasPermission("acme.projsec", PermissionSSHTunnel) {
		t.Fatal("expected trusted project plugin HasPermission = true")
	}

	// Defense-in-depth: even if projectTrust flips false directly on Manager state,
	// HasPermission must deny SourceProject plugins immediately.
	mgr.mu.Lock()
	mgr.projectTrust = false
	mgr.mu.Unlock()
	if mgr.HasPermission("acme.projsec", PermissionSecrets) {
		t.Fatal("expected SourceProject plugin HasPermission = false when projectTrust=false")
	}
	mgr.mu.Lock()
	mgr.projectTrust = true
	mgr.mu.Unlock()

	// Concurrent HasPermission reads racing with Enable/Disable toggles.
	linkedDir := filepath.Join(t.TempDir(), "linked-race")
	if err := os.MkdirAll(linkedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	linkedManifest := []byte(`
schema_version: 1
id: acme.raceperm
name: Race Perm Plugin
publisher: acme
version: 1.0.0
permissions:
  - secrets
  - ssh_tunnel
`)
	if err := os.WriteFile(filepath.Join(linkedDir, PluginManifestFileName), linkedManifest, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.LinkDir(context.Background(), linkedDir); err != nil {
		t.Fatalf("LinkDir: %v", err)
	}

	stop := make(chan struct{})
	done := make(chan struct{}, 4)
	for range 4 {
		go func() {
			defer func() { done <- struct{}{} }()
			for {
				select {
				case <-stop:
					return
				default:
					_ = mgr.HasPermission("acme.raceperm", PermissionSecrets)
					_ = mgr.HasPermission("acme.raceperm", PermissionSSHTunnel)
					_ = mgr.HasPermission("acme.raceperm", "unknown")
				}
			}
		}()
	}
	for range 30 {
		if err := mgr.Disable("acme.raceperm"); err != nil {
			t.Fatalf("Disable: %v", err)
		}
		if mgr.HasPermission("acme.raceperm", PermissionSecrets) {
			t.Fatal("HasPermission returned true immediately after Disable")
		}
		if err := mgr.Enable(context.Background(), "acme.raceperm"); err != nil {
			t.Fatalf("Enable: %v", err)
		}
		if !mgr.HasPermission("acme.raceperm", PermissionSecrets) {
			t.Fatal("HasPermission returned false immediately after Enable")
		}
	}
	close(stop)
	for range 4 {
		<-done
	}
}

func TestManifestAndManagerHasPermission(t *testing.T) {
	yamlData := []byte(`
schema_version: 1
id: acme.secplugin
name: Secret Plugin
publisher: acme
version: 1.0.0
permissions:
  - host_service
  - secrets
  - ssh_tunnel
`)
	pm, err := ParsePluginManifest(yamlData)
	if err != nil {
		t.Fatalf("ParsePluginManifest: %v", err)
	}
	if !pm.HasPermission(PermissionSecrets) {
		t.Fatal("expected manifest to declare secrets permission")
	}
	if !pm.HasPermission(PermissionSSHTunnel) {
		t.Fatal("expected manifest to declare ssh_tunnel permission")
	}
	if pm.HasPermission("nonexistent") {
		t.Fatal("unexpected nonexistent permission match")
	}

	// Reject malformed empty/control permission strings.
	badYAML := []byte(`
schema_version: 1
id: acme.badperm
name: Bad Perm
publisher: acme
version: 1.0.0
permissions:
  - "secrets\n"
`)
	if _, err := ParsePluginManifest(badYAML); err == nil {
		t.Fatal("expected control char permission to be rejected")
	}

	// Verify Manager.HasPermission respects enabled/disabled and revoked state.
	root := tempPluginRoot(t)
	pluginDir := filepath.Join(t.TempDir(), "linked")
	if err := os.MkdirAll(pluginDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, PluginManifestFileName), yamlData, 0o600); err != nil {
		t.Fatal(err)
	}
	policy := DefaultTrustPolicy()
	policy.AllowUnverified = true
	mgr := NewManager(ManagerOptions{RootDir: root, Policy: policy})
	if _, err := mgr.LinkDir(context.Background(), pluginDir); err != nil {
		t.Fatalf("LinkDir: %v", err)
	}
	if !mgr.HasPermission("acme.secplugin", PermissionSecrets) {
		t.Fatal("expected manager HasPermission(secrets) = true for enabled plugin")
	}
	if !mgr.HasPermission("acme.secplugin", PermissionSSHTunnel) {
		t.Fatal("expected manager HasPermission(ssh_tunnel) = true for enabled plugin")
	}
	if mgr.HasPermission("acme.secplugin", "other") {
		t.Fatal("expected manager HasPermission(other) = false")
	}
	if mgr.HasPermission("acme.unknown", PermissionSecrets) {
		t.Fatal("expected manager HasPermission(unknown) = false")
	}
	if err := mgr.Disable("acme.secplugin"); err != nil {
		t.Fatalf("Disable: %v", err)
	}
	if mgr.HasPermission("acme.secplugin", PermissionSecrets) {
		t.Fatal("expected manager HasPermission(secrets) = false for disabled plugin")
	}
	if err := mgr.Enable(context.Background(), "acme.secplugin"); err != nil {
		t.Fatalf("Enable: %v", err)
	}
	if !mgr.HasPermission("acme.secplugin", PermissionSecrets) {
		t.Fatal("expected manager HasPermission(secrets) = true after re-enable")
	}
	mgr.ApplyRevocations(RegistryRevocations{
		PluginIDs: []string{"acme.secplugin"},
	})
	if mgr.HasPermission("acme.secplugin", PermissionSecrets) {
		t.Fatal("expected manager HasPermission(secrets) = false for revoked plugin")
	}
}

func TestInitializeReceivesProvisionedDataAndCacheDirs(t *testing.T) {
	target, format, ok := nativeext.CurrentTarget()
	if !ok {
		t.Skip("desktop target required")
	}
	cc, err := exec.LookPath("cc")
	if err != nil {
		cc, err = exec.LookPath("clang")
	}
	if err != nil {
		t.Skip("no C compiler available")
	}

	buildDir := t.TempDir()
	headerPath := filepath.Join(buildDir, "nsgo_nativeext.h")
	if err := os.WriteFile(headerPath, []byte(nativeext.CHeader()), 0o600); err != nil {
		t.Fatal(err)
	}

	const pluginID = "acme.initcfg"
	const version = "1.2.3"
	cSrc := fmt.Sprintf(`
#include "nsgo_nativeext.h"
#include <string.h>

static char g_init_cfg[4096];
static uint64_t g_init_cfg_len = 0;

static nsgo_nativeext_bytes_v1 sb(const char *s) {
	nsgo_nativeext_bytes_v1 b;
	b.ptr = (const uint8_t *)s;
	b.len = s ? (uint64_t)strlen(s) : 0;
	return b;
}

static nsgo_nativeext_status_t p_init(const nsgo_nativeext_host_v1 *host, const nsgo_nativeext_bytes_v1 *cfg, nsgo_nativeext_handle_t *out) {
	(void)host;
	if (cfg && cfg->ptr && cfg->len > 0) {
		uint64_t n = cfg->len < (sizeof(g_init_cfg) - 1) ? cfg->len : (sizeof(g_init_cfg) - 1);
		memcpy(g_init_cfg, cfg->ptr, (size_t)n);
		g_init_cfg[n] = '\0';
		g_init_cfg_len = n;
	}
	*out = 1;
	return NSGO_NATIVEEXT_OK;
}

static nsgo_nativeext_status_t p_invoke(
	nsgo_nativeext_handle_t inst,
	const nsgo_nativeext_bytes_v1 *method,
	const nsgo_nativeext_bytes_v1 *in,
	nsgo_nativeext_buffer_v1 *out
) {
	(void)inst; (void)method; (void)in;
	if (!out) return NSGO_NATIVEEXT_OK;
	out->len = g_init_cfg_len;
	if (out->cap < g_init_cfg_len) return NSGO_NATIVEEXT_ERR_BUFFER_TOO_SMALL;
	if (g_init_cfg_len > 0 && out->ptr) memcpy(out->ptr, g_init_cfg, (size_t)g_init_cfg_len);
	return NSGO_NATIVEEXT_OK;
}

NSGO_NATIVEEXT_EXPORT nsgo_nativeext_status_t nsgo_nativeext_entry_v1(
	const nsgo_nativeext_handshake_v1 *hs,
	nsgo_nativeext_descriptor_v1 *out
) {
	if (!hs || !out) return NSGO_NATIVEEXT_ERR_ABI_MISMATCH;
	memset(out, 0, sizeof(*out));
	out->struct_size = (uint32_t)sizeof(*out);
	out->abi_major = NSGO_NATIVEEXT_ABI_MAJOR;
	out->abi_minor = NSGO_NATIVEEXT_ABI_MINOR;
	out->required_capabilities = NSGO_NATIVEEXT_CAP_HOST_SERVICE;
	out->id = sb("%s");
	out->name = sb("InitCfg Fixture");
	out->version = sb("%s");
	out->initialize = p_init;
	out->invoke = p_invoke;
	return NSGO_NATIVEEXT_OK;
}
`, pluginID, version)

	srcPath := filepath.Join(buildDir, "initcfg.c")
	if err := os.WriteFile(srcPath, []byte(cSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	extSuffix := ".so"
	if runtime.GOOS == "darwin" {
		extSuffix = ".dylib"
	} else if runtime.GOOS == "windows" {
		extSuffix = ".dll"
	}
	binName := "libinitcfg" + extSuffix
	pluginDir := filepath.Join(t.TempDir(), "plugin-src")
	if err := os.MkdirAll(pluginDir, 0o755); err != nil {
		t.Fatal(err)
	}
	binPath := filepath.Join(pluginDir, binName)
	args := []string{"-shared", "-O2", "-I", buildDir, srcPath, "-o", binPath}
	if runtime.GOOS != "windows" {
		args = append([]string{"-fPIC"}, args...)
	}
	if out, err := exec.Command(cc, args...).CombinedOutput(); err != nil {
		t.Fatalf("compile initcfg fixture failed: %v\n%s", err, out)
	}
	sha, err := fileSHA256Hex(binPath)
	if err != nil {
		t.Fatal(err)
	}

	pluginYAML := fmt.Sprintf(`schema_version: 1
id: %s
name: InitCfg Fixture
publisher: acme
version: %s
activation_events:
  - onStartup
permissions:
  - host_service
`, pluginID, version)
	extYAML := fmt.Sprintf(`schema_version: 1
id: %s
name: InitCfg Fixture
version: %s
abi:
  major: 1
  minor: 0
capabilities:
  required:
    - host_service
targets:
  %s:
    path: %s
    format: %s
    sha256: %s
`, pluginID, version, target, binName, format, sha)
	if err := os.WriteFile(filepath.Join(pluginDir, PluginManifestFileName), []byte(pluginYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, NativeExtManifestFileName), []byte(extYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	appData := filepath.Join(t.TempDir(), "app-data")
	appCache := filepath.Join(t.TempDir(), "app-cache")
	host := nativeext.NewHost(nil, nativeext.HostOptions{Scheduler: inlineScheduler{}})
	t.Cleanup(func() { _ = host.Close() })

	policy := DefaultTrustPolicy()
	policy.AllowUnverified = true
	mgr := NewManager(ManagerOptions{
		RootDir:      filepath.Join(appData, "plugins"),
		DataRootDir:  filepath.Join(appData, "plugin-data"),
		CacheRootDir: filepath.Join(appCache, "plugin-cache"),
		Host:         host,
		Policy:       policy,
	})
	if _, err := mgr.LinkDir(context.Background(), pluginDir); err != nil {
		t.Fatalf("LinkDir: %v", err)
	}

	exts := host.Extensions()
	if len(exts) != 1 {
		t.Fatalf("loaded extensions = %d, want 1", len(exts))
	}
	rawCfg, err := exts[0].Invoke("getInitCfg", nil)
	if err != nil {
		t.Fatalf("Invoke(getInitCfg): %v", err)
	}
	var got pluginapi.InitConfig
	if err := json.Unmarshal(rawCfg, &got); err != nil {
		t.Fatalf("unmarshal InitConfig %q: %v", string(rawCfg), err)
	}
	wantData, err := mgr.DataDir(pluginID)
	if err != nil {
		t.Fatal(err)
	}
	wantCache, err := mgr.CacheDir(pluginID)
	if err != nil {
		t.Fatal(err)
	}
	if got.PluginID != pluginID || got.Version != version {
		t.Fatalf("InitConfig id/version = (%q, %q), want (%q, %q)", got.PluginID, got.Version, pluginID, version)
	}
	if got.StageDir == "" {
		t.Fatal("InitConfig.StageDir is empty")
	}
	if got.DataDir != wantData {
		t.Fatalf("InitConfig.DataDir = %q, want %q", got.DataDir, wantData)
	}
	if got.CacheDir != wantCache {
		t.Fatalf("InitConfig.CacheDir = %q, want %q", got.CacheDir, wantCache)
	}
	for _, dir := range []string{got.DataDir, got.CacheDir} {
		info, err := os.Stat(dir)
		if err != nil {
			t.Fatalf("Stat(%q): %v", dir, err)
		}
		if !info.IsDir() {
			t.Fatalf("%q is not a directory", dir)
		}
		if runtime.GOOS != "windows" && info.Mode().Perm() != 0o700 {
			t.Fatalf("%q permissions = %#o, want 0700", dir, info.Mode().Perm())
		}
	}
}
