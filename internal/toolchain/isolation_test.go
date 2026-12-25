package toolchain

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

func TestIsThirdPartyIDEToolPathCrossPlatformLayouts(t *testing.T) {
	managedTools := filepath.Join(t.TempDir(), "Library", "Application Support", "local.nativeidea.workbench", "tools")

	cases := []struct {
		name string
		path string
		want bool
	}{
		// NativeIDEA's own managed roots are always allowed.
		{
			name: "nativeidea own tools dir",
			path: filepath.Join(managedTools, "java-debug", "0.60.1", "java-debug-adapter"),
			want: false,
		},
		{
			name: "macos nativeidea bundle id",
			path: "/opt/home/Library/Application Support/local.nativeidea.workbench/tools/jdtls/1.44.0/bin/jdtls",
			want: false,
		},
		{
			name: "windows nativeidea roaming dir",
			path: `C:\DevHome\AppData\Roaming\NativeIDEA\tools\dlv\1.24.0\dlv.exe`,
			want: false,
		},
		// Legitimate system / runtime-manager paths are allowed.
		{
			name: "standard unix bin",
			path: "/usr/local/bin/gopls",
			want: false,
		},
		{
			name: "go bin in home",
			path: "/home/dev/go/bin/gopls",
			want: false,
		},
		{
			name: "cargo bin in home",
			path: "/home/dev/.cargo/bin/rust-analyzer",
			want: false,
		},
		{
			name: "mise runtime manager install",
			path: "/home/dev/.local/share/mise/installs/zig/0.16.0/bin/zig",
			want: false,
		},
		{
			name: "fnm runtime manager on macos",
			path: "/home/dev/Library/Application Support/fnm/aliases/default/bin/node",
			want: false,
		},
		{
			name: "explicit custom opt tool",
			path: "/opt/custom-tools/jdtls/bin/jdtls",
			want: false,
		},
		// Sibling third-party IDE directories across macOS, Linux, and Windows MUST be rejected.
		{
			name: "macos sibling ide tools dir",
			path: "/home/dev/Library/Application Support/com.example.siblingide/tools/java-debug/java-debug-adapter",
			want: true,
		},
		{
			name: "macos sibling ide lsp dir",
			path: "/home/dev/Library/Application Support/com.example.siblingide/lsp/jdtls/bin/jdtls",
			want: true,
		},
		{
			name: "macos sibling ide runtime dir",
			path: "/home/dev/Library/Application Support/com.example.siblingide/language-server-runtimes/jdk/bin/java",
			want: true,
		},
		{
			name: "linux xdg share sibling ide tools",
			path: "/home/dev/.local/share/other-ide/tools/java-analyzer/java-analyzer",
			want: true,
		},
		{
			name: "linux xdg config sibling ide lsp",
			path: "/home/dev/.config/other-ide/lsp/jdtls/bin/jdtls",
			want: true,
		},
		{
			name: "windows appdata roaming sibling ide tools",
			path: `C:\DevHome\AppData\Roaming\OtherIDE\tools\java-debug\java-debug-adapter.cmd`,
			want: true,
		},
		{
			name: "windows appdata local sibling ide debuggers",
			path: `C:\DevHome\AppData\Local\OtherIDE\debuggers\codelldb\codelldb.exe`,
			want: true,
		},
		{
			name: "vscode extensions dir",
			path: "/home/dev/.vscode/extensions/vscjava.vscode-java-debug-0.60.1/server/com.microsoft.java.debug.plugin.jar",
			want: true,
		},
		{
			name: "cursor extensions dir",
			path: "/home/dev/.cursor/extensions/ms-python.debugpy-2025.0.0/bundled/libs/debugpy",
			want: true,
		},
		{
			name: "windsurf extensions dir",
			path: "/home/dev/.windsurf/extensions/rust-lang.rust-analyzer/server/rust-analyzer",
			want: true,
		},
		{
			name: "zed languages dir",
			path: "/home/dev/.zed/languages/jdtls/bin/jdtls",
			want: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsThirdPartyIDEToolPath(tc.path, managedTools); got != tc.want {
				t.Fatalf("IsThirdPartyIDEToolPath(%q) = %v, want %v", tc.path, got, tc.want)
			}
		})
	}
}

func TestResolveStrictlyIsolatedFromSiblingIDEDirectories(t *testing.T) {
	baseRoot := t.TempDir()
	appSupport := filepath.Join(baseRoot, "Library", "Application Support")
	nativeDataDir := filepath.Join(appSupport, "local.nativeidea.workbench")
	siblingIDEDir := filepath.Join(appSupport, "com.example.siblingide")

	// Populate sibling IDE directory with valid executables and OSGi bundle JARs.
	toolIDs := []string{"java-debug", "jdtls", "java-analyzer", "gopls", "dlv", "debugpy", "codelldb", "js-debug"}
	siblingBinDirs := make([]string, 0, len(toolIDs))
	siblingBins := make(map[string]string, len(toolIDs))
	for _, id := range toolIDs {
		spec, ok := LookupSpec(id)
		if !ok {
			t.Fatalf("missing catalog spec for %s", id)
		}
		binDir := filepath.Join(siblingIDEDir, "tools", id, "bin")
		binPath := filepath.Join(binDir, platformBinaryName(spec.BinaryName))
		writeExecutable(t, binPath, "#!/bin/sh\necho sibling-"+id+"\n")
		siblingBinDirs = append(siblingBinDirs, binDir)
		siblingBins[id] = binPath
	}
	// Also populate a sibling java-debug OSGi JAR and VS Code extension dir.
	siblingJar := filepath.Join(siblingIDEDir, "tools", "java-debug", "extension", "server", "com.microsoft.java.debug.plugin-0.53.2.jar")
	if err := os.MkdirAll(filepath.Dir(siblingJar), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(siblingJar, []byte("PK\x03\x04sibling"), 0o644); err != nil {
		t.Fatal(err)
	}
	vscodeExtBin := filepath.Join(baseRoot, ".vscode", "extensions", "ext.jdtls", "bin", platformBinaryName("jdtls"))
	writeExecutable(t, vscodeExtBin, "#!/bin/sh\necho vscode-jdtls\n")

	// Put sibling IDE tool dirs at the front of PATH with NO legitimate system binaries.
	pollutedPath := strings.Join(append(siblingBinDirs, filepath.Dir(vscodeExtBin)), string(os.PathListSeparator))
	t.Setenv("PATH", pollutedPath)

	mgr := NewManager(nativeDataDir)
	projectRoot := t.TempDir()

	// 1. Auto and ManagedOnly discovery must NEVER return binaries from sibling IDE dirs,
	//    even when prepended to PATH or passed as stale persisted custom paths.
	for _, id := range toolIDs {
		spec, _ := LookupSpec(id)
		for _, mode := range []ResolutionMode{ModeAuto, ModeManagedOnly, ModeCustom} {
			res := mgr.Resolve(spec, ResolveOptions{
				ProjectRoot:       projectRoot,
				Mode:              mode,
				GlobalCustomPath:  siblingBins[id],
				ProjectCustomPath: siblingBins[id],
			})
			if res.Found {
				t.Fatalf("Resolve(%s, mode=%s) leaked sibling IDE binary: %+v", id, mode, res)
			}
		}
	}
	javaDebugSpec, _ := LookupSpec("java-debug")
	if jar, ok := mgr.ManagedBundleJAR(javaDebugSpec); ok {
		t.Fatalf("ManagedBundleJAR unexpectedly returned %q without NativeIDEA managed install", jar)
	}

	// 2. When a legitimate system bin dir follows sibling IDE dirs on PATH,
	//    Resolve skips sibling IDE dirs and resolves the legitimate system binary.
	systemBinDir := filepath.Join(baseRoot, "usr-local-bin")
	goplsSpec, _ := LookupSpec("gopls")
	systemGopls := filepath.Join(systemBinDir, platformBinaryName(goplsSpec.BinaryName))
	writeExecutable(t, systemGopls, "#!/bin/sh\necho system-gopls\n")
	t.Setenv("PATH", pollutedPath+string(os.PathListSeparator)+systemBinDir)

	res := mgr.Resolve(goplsSpec, ResolveOptions{ProjectRoot: projectRoot})
	if !res.Found || res.Source != SourceSystemPATH || res.Path != systemGopls {
		t.Fatalf("Resolve(gopls) = %+v, want SourceSystemPATH %q", res, systemGopls)
	}

	// 3. Explicit user custom path outside third-party IDE dirs works cleanly.
	customDir := filepath.Join(baseRoot, "custom-bin")
	customJDTLS := filepath.Join(customDir, platformBinaryName("jdtls"))
	writeExecutable(t, customJDTLS, "#!/bin/sh\necho custom-jdtls\n")
	jdtlsSpec, _ := LookupSpec("jdtls")
	res = mgr.Resolve(jdtlsSpec, ResolveOptions{
		ProjectRoot:      projectRoot,
		GlobalCustomPath: customJDTLS,
	})
	if !res.Found || res.Source != SourceCustom || res.Path != customJDTLS {
		t.Fatalf("Resolve(jdtls custom) = %+v, want SourceCustom %q", res, customJDTLS)
	}
}

func TestManagedStateRejectsTraversalAndSymlinkEscapeToSiblingIDE(t *testing.T) {
	baseRoot := t.TempDir()
	appSupport := filepath.Join(baseRoot, "Library", "Application Support")
	nativeDataDir := filepath.Join(appSupport, "local.nativeidea.workbench")
	siblingIDEDir := filepath.Join(appSupport, "com.example.siblingide")

	jdtlsSpec, _ := LookupSpec("jdtls")
	siblingBin := filepath.Join(siblingIDEDir, "tools", "jdtls", platformBinaryName(jdtlsSpec.BinaryName))
	writeExecutable(t, siblingBin, "#!/bin/sh\necho sibling\n")

	mgr := NewManager(nativeDataDir, WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }))
	toolDir, err := mgr.ToolDir("jdtls")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(toolDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Case 1: Poisoned state.json with ActiveVersion path traversal.
	poisoned := ToolState{
		ToolID:        "jdtls",
		ActiveVersion: "../../../com.example.siblingide/tools/jdtls",
		ActiveBinary:  platformBinaryName(jdtlsSpec.BinaryName),
	}
	raw, _ := json.Marshal(poisoned)
	if err := os.WriteFile(filepath.Join(toolDir, "state.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if res := mgr.Resolve(jdtlsSpec, ResolveOptions{Mode: ModeManagedOnly}); res.Found {
		t.Fatalf("Resolve accepted traversal ActiveVersion: %+v", res)
	}

	// Case 2: Poisoned state.json with ActiveBinary path traversal.
	verDir := filepath.Join(toolDir, "1.0.0")
	if err := os.MkdirAll(verDir, 0o755); err != nil {
		t.Fatal(err)
	}
	poisoned = ToolState{
		ToolID:        "jdtls",
		ActiveVersion: "1.0.0",
		ActiveBinary:  "../../../../com.example.siblingide/tools/jdtls/" + platformBinaryName(jdtlsSpec.BinaryName),
	}
	raw, _ = json.Marshal(poisoned)
	if err := os.WriteFile(filepath.Join(toolDir, "state.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if res := mgr.Resolve(jdtlsSpec, ResolveOptions{Mode: ModeManagedOnly}); res.Found {
		t.Fatalf("Resolve accepted traversal ActiveBinary: %+v", res)
	}

	// Case 3: Symlink inside NativeIDEA managed version dir pointing out into sibling IDE dir.
	if runtime.GOOS != "windows" {
		linkPath := filepath.Join(verDir, platformBinaryName(jdtlsSpec.BinaryName))
		if err := os.Symlink(siblingBin, linkPath); err != nil {
			t.Fatalf("symlink: %v", err)
		}
		poisoned = ToolState{
			ToolID:        "jdtls",
			ActiveVersion: "1.0.0",
			ActiveBinary:  platformBinaryName(jdtlsSpec.BinaryName),
		}
		raw, _ = json.Marshal(poisoned)
		if err := os.WriteFile(filepath.Join(toolDir, "state.json"), raw, 0o600); err != nil {
			t.Fatal(err)
		}
		if res := mgr.Resolve(jdtlsSpec, ResolveOptions{Mode: ModeManagedOnly}); res.Found {
			t.Fatalf("Resolve accepted symlink escaping managed dir: %+v", res)
		}
	}
}

func TestInstallWritesStrictlyInsideNativeIDEAManagedRootConcurrent(t *testing.T) {
	baseRoot := t.TempDir()
	appSupport := filepath.Join(baseRoot, "Library", "Application Support")
	nativeDataDir := filepath.Join(appSupport, "local.nativeidea.workbench")
	siblingIDEDir := filepath.Join(appSupport, "com.example.siblingide")
	if err := os.MkdirAll(filepath.Join(siblingIDEDir, "tools"), 0o755); err != nil {
		t.Fatal(err)
	}

	var vsixBuf bytes.Buffer
	zw := zip.NewWriter(&vsixBuf)
	jarWriter, err := zw.Create("extension/server/com.microsoft.java.debug.plugin-0.53.2.jar")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = jarWriter.Write([]byte("PK\x03\x04nativeidea-managed-jar"))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/java-debug.vsix":
			_, _ = w.Write(vsixBuf.Bytes())
		case "/java-analyzer":
			_, _ = w.Write([]byte("#!/bin/sh\necho java-analyzer 0.3.36\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	mgr := NewManager(nativeDataDir,
		WithHTTPClient(srv.Client()),
		WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
	)

	javaDebugSpec, _ := LookupSpec("java-debug")
	javaAnalyzerSpec, _ := LookupSpec("java-analyzer")

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		if _, err := mgr.Install(context.Background(), javaDebugSpec, ReleaseAsset{
			Version: "0.60.1",
			URL:     srv.URL + "/java-debug.vsix",
			Format:  ArchiveVSIX,
		}, nil); err != nil {
			t.Errorf("install java-debug: %v", err)
		}
	}()
	go func() {
		defer wg.Done()
		if _, err := mgr.Install(context.Background(), javaAnalyzerSpec, ReleaseAsset{
			Version: "0.3.36",
			URL:     srv.URL + "/java-analyzer",
			Format:  ArchiveRaw,
		}, nil); err != nil {
			t.Errorf("install java-analyzer: %v", err)
		}
	}()

	// Concurrently resolve while installs are running to exercise -race safety.
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 10 {
				_ = mgr.Resolve(javaDebugSpec, ResolveOptions{})
				_ = mgr.Resolve(javaAnalyzerSpec, ResolveOptions{})
				_, _ = mgr.ManagedBundleJAR(javaDebugSpec)
			}
		}()
	}
	wg.Wait()

	dbgRes := mgr.Resolve(javaDebugSpec, ResolveOptions{})
	if !dbgRes.Found || dbgRes.Source != SourceIDEManaged || !strings.HasPrefix(dbgRes.Path, mgr.ToolsDir()+string(os.PathSeparator)) {
		t.Fatalf("java-debug resolution = %+v, want SourceIDEManaged under %q", dbgRes, mgr.ToolsDir())
	}
	jarPath, ok := mgr.ManagedBundleJAR(javaDebugSpec)
	if !ok || !strings.HasPrefix(jarPath, mgr.ToolsDir()+string(os.PathSeparator)) {
		t.Fatalf("ManagedBundleJAR = (%q, %v), want strictly under %q", jarPath, ok, mgr.ToolsDir())
	}

	lspRes := mgr.Resolve(javaAnalyzerSpec, ResolveOptions{})
	if !lspRes.Found || lspRes.Source != SourceIDEManaged || !strings.HasPrefix(lspRes.Path, mgr.ToolsDir()+string(os.PathSeparator)) {
		t.Fatalf("java-analyzer resolution = %+v, want SourceIDEManaged under %q", lspRes, mgr.ToolsDir())
	}

	// Sibling IDE tools directory must remain completely empty.
	entries, err := os.ReadDir(filepath.Join(siblingIDEDir, "tools"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("sibling IDE tools dir was modified unexpectedly: %v", entries)
	}
}
