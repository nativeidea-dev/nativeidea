package dap

import (
	"archive/zip"
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/nativeidea-dev/nativeidea/internal/toolchain"
)

func writeDAPTestExecutable(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho ok\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func dapBinName(name string) string {
	if runtime.GOOS == "windows" && !strings.HasSuffix(strings.ToLower(name), ".exe") {
		return name + ".exe"
	}
	return name
}

func TestDefaultRegistryAdaptersIsolatedFromSiblingIDEDirectories(t *testing.T) {
	baseRoot := t.TempDir()
	appSupport := filepath.Join(baseRoot, "Library", "Application Support")
	nativeDataDir := filepath.Join(appSupport, "local.nativeidea.workbench")
	siblingIDEDir := filepath.Join(appSupport, "com.example.siblingide")

	reg := DefaultRegistry()
	var siblingDirs []string
	siblingBins := map[string]string{}
	for _, adapter := range reg.Specs() {
		for _, toolID := range adapter.AllToolIDs() {
			spec, ok := toolchain.LookupSpec(toolID)
			if !ok || spec.BinaryName == "" {
				continue
			}
			if _, seen := siblingBins[toolID]; seen {
				continue
			}
			dir := filepath.Join(siblingIDEDir, "tools", toolID, "bin")
			bin := filepath.Join(dir, dapBinName(spec.BinaryName))
			writeDAPTestExecutable(t, bin)
			siblingDirs = append(siblingDirs, dir)
			siblingBins[toolID] = bin
		}
	}
	// Populate sibling java-debug OSGi bundle JAR as well.
	siblingJar := filepath.Join(siblingIDEDir, "tools", "java-debug", "extension", "server", "com.microsoft.java.debug.plugin-0.53.2.jar")
	if err := os.MkdirAll(filepath.Dir(siblingJar), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(siblingJar, []byte("PK\x03\x04sibling-jar"), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Setenv("PATH", strings.Join(siblingDirs, string(os.PathListSeparator)))
	mgr := toolchain.NewManager(nativeDataDir)
	projectRoot := t.TempDir()

	// 1. Every registered DAP adapter must ignore sibling IDE directories.
	for _, adapter := range reg.Specs() {
		for _, toolID := range adapter.AllToolIDs() {
			spec, ok := toolchain.LookupSpec(toolID)
			if !ok {
				continue
			}
			res := mgr.Resolve(spec, toolchain.ResolveOptions{
				ProjectRoot:      projectRoot,
				GlobalCustomPath: siblingBins[toolID],
			})
			if res.Found {
				t.Fatalf("DAP adapter %s (tool %s) leaked sibling IDE binary: %+v", adapter.ID, toolID, res)
			}
		}
	}

	// 2. Installing java-debug into NativeIDEA's managed directory installs strictly under mgr.ToolsDir().
	var vsixBuf bytes.Buffer
	zw := zip.NewWriter(&vsixBuf)
	jw, err := zw.Create("extension/server/com.microsoft.java.debug.plugin-0.53.2.jar")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = jw.Write([]byte("PK\x03\x04nativeidea-jar"))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/java-debug.vsix":
			_, _ = w.Write(vsixBuf.Bytes())
		case "/dlv":
			_, _ = w.Write([]byte("#!/bin/sh\necho dlv 1.24.0\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	mgrHTTP := toolchain.NewManager(nativeDataDir, toolchain.WithHTTPClient(srv.Client()), toolchain.WithAllowedDownloadHosts(srv.URL))
	javaDebugSpec, _ := toolchain.LookupSpec("java-debug")
	dlvSpec, _ := toolchain.LookupSpec("dlv")
	if _, err := mgrHTTP.Install(context.Background(), javaDebugSpec, toolchain.ReleaseAsset{
		Version: "0.60.1",
		URL:     srv.URL + "/java-debug.vsix",
		Format:  toolchain.ArchiveVSIX,
	}, nil); err != nil {
		t.Fatalf("install java-debug: %v", err)
	}
	if _, err := mgrHTTP.Install(context.Background(), dlvSpec, toolchain.ReleaseAsset{
		Version: "1.24.0",
		URL:     srv.URL + "/dlv",
		Format:  toolchain.ArchiveRaw,
	}, nil); err != nil {
		t.Fatalf("install dlv: %v", err)
	}

	var wg sync.WaitGroup
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			spec, ok := reg.ByID("java-debug")
			if !ok {
				t.Error("java-debug adapter missing")
				return
			}
			ts, _ := toolchain.LookupSpec(spec.ToolID)
			res := mgrHTTP.Resolve(ts, toolchain.ResolveOptions{ProjectRoot: projectRoot})
			if !res.Found || res.Source != toolchain.SourceIDEManaged ||
				!strings.HasPrefix(res.Path, mgrHTTP.ToolsDir()+string(os.PathSeparator)) {
				t.Errorf("java-debug resolution = %+v, want SourceIDEManaged under %q", res, mgrHTTP.ToolsDir())
			}
			jar, jarOK := mgrHTTP.ManagedBundleJAR(ts)
			if !jarOK || !strings.HasPrefix(jar, mgrHTTP.ToolsDir()+string(os.PathSeparator)) {
				t.Errorf("java-debug ManagedBundleJAR = (%q, %v), want under %q", jar, jarOK, mgrHTTP.ToolsDir())
			}

			dlvAdapter, _ := reg.ByID("dlv")
			dlvTS, _ := toolchain.LookupSpec(dlvAdapter.ToolID)
			dlvRes := mgrHTTP.Resolve(dlvTS, toolchain.ResolveOptions{ProjectRoot: projectRoot})
			if !dlvRes.Found || dlvRes.Source != toolchain.SourceIDEManaged ||
				!strings.HasPrefix(dlvRes.Path, mgrHTTP.ToolsDir()+string(os.PathSeparator)) {
				t.Errorf("dlv resolution = %+v, want SourceIDEManaged under %q", dlvRes, mgrHTTP.ToolsDir())
			}
		}()
	}
	wg.Wait()
}
