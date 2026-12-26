package toolchain

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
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
		// Legitimate system, project, CI, and runtime-manager paths are allowed (no false positives).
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
		{
			name: "workspace nested dot config tools dir",
			path: "/home/dev/workspace/.config/my-project/tools/gopls",
			want: false,
		},
		{
			name: "ci nested dot cache tools dir",
			path: "/ci/.cache/build/tools/gopls",
			want: false,
		},
		{
			name: "windows appdata local programs python tools",
			path: `C:\DevHome\AppData\Local\Programs\Python\Python312\Tools\scripts\pylsp.exe`,
			want: false,
		},
		{
			name: "windows appdata local android sdk tools",
			path: `C:\DevHome\AppData\Local\Android\Sdk\tools\bin\sdkmanager.bat`,
			want: false,
		},
		{
			name: "macos xcode toolchain sourcekit-lsp",
			path: "/opt/apps/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/bin/sourcekit-lsp",
			want: false,
		},
		{
			name: "windows program files llvm clangd",
			path: `C:\Program Files\LLVM\bin\clangd.exe`,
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
			name: "macos sibling ide dap dir",
			path: "/home/dev/Library/Application Support/com.example.siblingide/dap/java-debug/adapter",
			want: true,
		},
		{
			name: "macos sibling ide runtime dir",
			path: "/home/dev/Library/Application Support/com.example.siblingide/language-server-runtimes/jdk/bin/java",
			want: true,
		},
		{
			name: "macos vscode app resources extensions",
			path: "/opt/apps/Visual Studio Code.app/Contents/Resources/app/extensions/ms-python.python/bin/pylsp",
			want: true,
		},
		{
			name: "macos cursor app resources extensions",
			path: "/opt/apps/Cursor.app/Contents/Resources/app/extensions/rust-analyzer/bin/rust-analyzer",
			want: true,
		},
		{
			name: "macos jetbrains app plugins",
			path: "/opt/apps/IntelliJ IDEA.app/Contents/plugins/java/lib/debugger.jar",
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
			name: "linux nvim mason bin",
			path: "/home/dev/.local/share/nvim/mason/bin/gopls",
			want: true,
		},
		{
			name: "linux opt ide plugins",
			path: "/opt/other-ide/plugins/java-debug/java-debug-adapter",
			want: true,
		},
		{
			name: "linux usr share code resources extensions",
			path: "/usr/share/code/resources/app/extensions/node-debug/out/dapDebugServer.js",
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
			name: "windows appdata local programs vscode extensions",
			path: `C:\DevHome\AppData\Local\Programs\Microsoft VS Code\resources\app\extensions\ms-vscode.js-debug\src\dapDebugServer.js`,
			want: true,
		},
		{
			name: "windows program files vendor ide plugins",
			path: `C:\Program Files\JetBrains\IntelliJ IDEA 2025.1\plugins\java\bin\java-debug.exe`,
			want: true,
		},
		{
			name: "windows program files vscode resources extensions",
			path: `C:\Program Files\Microsoft VS Code\resources\app\extensions\typescript-language-features\bin\tsserver`,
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
		{
			name: "jetbrains dot dir",
			path: "/home/dev/.jetbrains/plugins/java-debug/adapter",
			want: true,
		},
		{
			name: "antigravity server extensions dir",
			path: "/home/dev/.antigravity-server/extensions/go-tools/gopls",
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

	// Non-packaged go-run mode may store NativeIDEA's own tools under a "default" app dir;
	// passing that managedToolsDir must whitelist its own tools.
	defaultAppTools := filepath.Join(t.TempDir(), "Library", "Application Support", "default", "tools")
	ownTool := filepath.Join(defaultAppTools, "gopls", "0.18.0", "gopls")
	if IsThirdPartyIDEToolPath(ownTool, defaultAppTools) {
		t.Fatalf("expected own managed tool %q under %q to be allowed", ownTool, defaultAppTools)
	}
}

func TestLookPathIsolatedRejectsDotAndRelativePATH(t *testing.T) {
	cwd := t.TempDir()
	binName := platformBinaryName("gopls")
	cwdBin := filepath.Join(cwd, binName)
	writeExecutable(t, cwdBin, "#!/bin/sh\necho cwd-gopls\n")

	relSubBin := filepath.Join(cwd, "relbin", binName)
	writeExecutable(t, relSubBin, "#!/bin/sh\necho rel-gopls\n")

	t.Chdir(cwd)

	// 1. PATH="." or relative entries must NEVER return ./gopls or <cwd>/gopls.
	t.Setenv("PATH", "."+string(os.PathListSeparator)+"./relbin"+string(os.PathListSeparator)+"relbin")
	if got, err := LookPathIsolated("gopls", ""); err == nil || got != "" {
		t.Fatalf("LookPathIsolated with relative PATH = (%q, %v), want error", got, err)
	}

	// 2. PATH=".:<legitDir>" must skip "." and resolve the absolute legitimate binary.
	legitDir := t.TempDir()
	legitBin := filepath.Join(legitDir, binName)
	writeExecutable(t, legitBin, "#!/bin/sh\necho legit-gopls\n")
	t.Setenv("PATH", "."+string(os.PathListSeparator)+legitDir)

	got, err := LookPathIsolated("gopls", "")
	if err != nil {
		t.Fatalf("LookPathIsolated with .:legitDir failed: %v", err)
	}
	if !filepath.IsAbs(got) || got != legitBin {
		t.Fatalf("LookPathIsolated = %q, want absolute %q", got, legitBin)
	}
}

func TestIsPathWithinDirSymlinkAncestorAndCaseFolding(t *testing.T) {
	baseRoot := t.TempDir()
	managedTools := filepath.Join(baseRoot, "Library", "Application Support", "local.nativeidea.workbench", "tools")
	externalRoot := filepath.Join(baseRoot, "Library", "Application Support", "com.example.siblingide", "tools")
	if err := os.MkdirAll(filepath.Join(managedTools, "java-debug"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(externalRoot, 0o755); err != nil {
		t.Fatal(err)
	}

	// (a) Symlink inside managedToolsDir pointing to external dir with non-existent child path (1.0/bin/tool) -> rejected!
	if runtime.GOOS != "windows" {
		escapeLink := filepath.Join(managedTools, "java-debug", "escape")
		if err := os.Symlink(externalRoot, escapeLink); err != nil {
			t.Fatalf("symlink: %v", err)
		}
		escapedNonExistent := filepath.Join(escapeLink, "1.0", "bin", "tool")
		if isPathWithinDir(managedTools, escapedNonExistent) {
			t.Fatalf("isPathWithinDir accepted symlink escape with non-existent child %q", escapedNonExistent)
		}
		if !IsThirdPartyIDEToolPath(escapedNonExistent, managedTools) {
			t.Fatalf("IsThirdPartyIDEToolPath failed to reject symlink escape with non-existent child %q", escapedNonExistent)
		}

		// Broken symlink inside managedToolsDir must fail closed.
		brokenLink := filepath.Join(managedTools, "java-debug", "broken")
		if err := os.Symlink(filepath.Join(baseRoot, "does-not-exist"), brokenLink); err != nil {
			t.Fatalf("broken symlink: %v", err)
		}
		if isPathWithinDir(managedTools, filepath.Join(brokenLink, "1.0", "bin", "tool")) {
			t.Fatal("isPathWithinDir must fail closed on broken symlink ancestor")
		}
	}

	// (b) macOS /var vs /private/var alias within own managed dir -> accepted!
	if runtime.GOOS == "darwin" {
		realManaged, err := filepath.EvalSymlinks(managedTools)
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(realManaged, "/private/var/") {
			varAlias := strings.TrimPrefix(realManaged, "/private")
			targetUnderAlias := filepath.Join(varAlias, "java-debug", "1.0", "bin", "tool")
			if !isPathWithinDir(realManaged, targetUnderAlias) {
				t.Fatalf("expected /var alias %q to be contained in %q", targetUnderAlias, realManaged)
			}
			if IsThirdPartyIDEToolPath(targetUnderAlias, realManaged) {
				t.Fatalf("expected /var alias %q inside own managed dir to be allowed", targetUnderAlias)
			}
		}
	}

	// (c) Case differences on darwin/windows -> accepted; linux remains case-sensitive.
	if !isSubpathForOS("/Opt/NativeIDEA/Tools", "/opt/nativeidea/tools/dlv/1.0/dlv", "darwin") {
		t.Fatal("darwin subpath comparison should fold case")
	}
	if !isSubpathForOS("/Opt/NativeIDEA/Tools", "/opt/nativeidea/tools/dlv/1.0/dlv", "windows") {
		t.Fatal("windows subpath comparison should fold case")
	}
	if isSubpathForOS("/Opt/NativeIDEA/Tools", "/opt/nativeidea/tools/dlv/1.0/dlv", "linux") {
		t.Fatal("linux subpath comparison must remain case-sensitive")
	}
}

func TestNewManagerRejectsEmptyOrRelativeAppDataDir(t *testing.T) {
	cwd := t.TempDir()
	t.Chdir(cwd)

	for _, badDir := range []string{"", "   ", ".", "relative/appdata"} {
		mgr := NewManager(badDir)
		if mgr.ToolsDir() != "" {
			t.Fatalf("NewManager(%q).ToolsDir() = %q, want empty", badDir, mgr.ToolsDir())
		}
		if _, err := mgr.ToolDir("gopls"); !errors.Is(err, ErrInvalidToolsDir) {
			t.Fatalf("NewManager(%q).ToolDir(gopls) err = %v, want ErrInvalidToolsDir", badDir, err)
		}
		if _, err := mgr.Install(context.Background(), ToolSpec{ID: "gopls", BinaryName: "gopls"}, ReleaseAsset{
			Version: "0.18.0",
			URL:     "http://127.0.0.1:1/gopls",
		}, nil); !errors.Is(err, ErrInvalidToolsDir) {
			t.Fatalf("NewManager(%q).Install err = %v, want ErrInvalidToolsDir", badDir, err)
		}
		if err := mgr.Uninstall("gopls"); !errors.Is(err, ErrInvalidToolsDir) {
			t.Fatalf("NewManager(%q).Uninstall err = %v, want ErrInvalidToolsDir", badDir, err)
		}
		if _, err := mgr.Rollback("gopls"); !errors.Is(err, ErrInvalidToolsDir) {
			t.Fatalf("NewManager(%q).Rollback err = %v, want ErrInvalidToolsDir", badDir, err)
		}
	}

	if _, err := os.Stat(filepath.Join(cwd, "tools")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("relative ./tools directory was unexpectedly created in cwd: err=%v", err)
	}
}

func TestFindInProjectEnvFiltersThirdPartySymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink test requires unix permissions")
	}
	baseRoot := t.TempDir()
	appSupport := filepath.Join(baseRoot, "Library", "Application Support")
	nativeDataDir := filepath.Join(appSupport, "local.nativeidea.workbench")
	siblingBin := filepath.Join(appSupport, "com.example.siblingide", "tools", "ruff", "ruff")
	writeExecutable(t, siblingBin, "#!/bin/sh\necho sibling-ruff\n")

	projectRoot := t.TempDir()
	venvBinDir := filepath.Join(projectRoot, ".venv", "bin")
	if err := os.MkdirAll(venvBinDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(siblingBin, filepath.Join(venvBinDir, "ruff")); err != nil {
		t.Fatal(err)
	}

	mgr := NewManager(nativeDataDir, WithLookPath(func(string) (string, error) { return "", exec.ErrNotFound }))
	ruffSpec, ok := LookupSpec("ruff")
	if !ok {
		t.Fatal("ruff spec missing")
	}
	if res := mgr.Resolve(ruffSpec, ResolveOptions{ProjectRoot: projectRoot}); res.Found {
		t.Fatalf("Resolve accepted project-env symlink pointing into sibling IDE dir: %+v", res)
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
		WithAllowedDownloadHosts(srv.URL),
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
