package lsp

import (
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

func writeTestExecutable(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho ok\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func binForPlatform(name string) string {
	if runtime.GOOS == "windows" && !strings.HasSuffix(strings.ToLower(name), ".exe") {
		return name + ".exe"
	}
	return name
}

func TestSelectServersIgnoresSiblingIDEDirectories(t *testing.T) {
	baseRoot := t.TempDir()
	appSupport := filepath.Join(baseRoot, "Library", "Application Support")
	nativeDataDir := filepath.Join(appSupport, "local.nativeidea.workbench")
	siblingIDEDir := filepath.Join(appSupport, "com.example.siblingide")

	siblingJavaAnalyzer := filepath.Join(siblingIDEDir, "tools", "java-analyzer", "bin", binForPlatform("java-analyzer"))
	siblingJDTLS := filepath.Join(siblingIDEDir, "lsp", "jdtls", "bin", binForPlatform("jdtls"))
	siblingGopls := filepath.Join(siblingIDEDir, "tools", "gopls", "bin", binForPlatform("gopls"))
	writeTestExecutable(t, siblingJavaAnalyzer)
	writeTestExecutable(t, siblingJDTLS)
	writeTestExecutable(t, siblingGopls)

	// Pollute PATH with sibling IDE tool directories only.
	t.Setenv("PATH", strings.Join([]string{
		filepath.Dir(siblingJavaAnalyzer),
		filepath.Dir(siblingJDTLS),
		filepath.Dir(siblingGopls),
	}, string(os.PathListSeparator)))

	mgr := toolchain.NewManager(nativeDataDir)
	catalog := DefaultCatalog()
	resolver := func(spec ServerSpec, opts toolchain.ResolveOptions) toolchain.Resolution {
		toolSpec, ok := toolchain.LookupSpec(spec.ToolID)
		if !ok {
			toolSpec = toolchain.ToolSpec{ID: spec.ID, Name: spec.Name, BinaryName: spec.Command}
		}
		return mgr.Resolve(toolSpec, opts)
	}

	// 1. Java and Go selection must NOT discover sibling IDE binaries (neither via PATH nor stale CustomPath).
	javaPlan := SelectServers(SelectionRequest{
		LanguageID:  "java",
		FilePath:    "Main.java",
		ProjectRoot: t.TempDir(),
		Catalog:     catalog,
		GlobalOverrides: map[string]ServerConfig{
			"java-analyzer": {Mode: toolchain.ModeCustom, CustomPath: siblingJavaAnalyzer},
			"jdtls":         {Mode: toolchain.ModeAuto, CustomPath: siblingJDTLS},
		},
		Resolver: resolver,
	})
	if javaPlan.Primary == nil || !javaPlan.Primary.Missing || javaPlan.Primary.Resolution.Found {
		t.Fatalf("java selection unexpectedly resolved sibling IDE server: %+v", javaPlan.Primary)
	}

	goPlan := SelectServers(SelectionRequest{
		LanguageID:  "go",
		FilePath:    "main.go",
		ProjectRoot: t.TempDir(),
		Catalog:     catalog,
		Resolver:    resolver,
	})
	if goPlan.Primary == nil || !goPlan.Primary.Missing || goPlan.Primary.Resolution.Found {
		t.Fatalf("go selection unexpectedly resolved sibling IDE server: %+v", goPlan.Primary)
	}

	// 2. Installing java-analyzer into NativeIDEA's own managed root activates it strictly from mgr.ToolsDir().
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("#!/bin/sh\necho java-analyzer 0.3.36\n"))
	}))
	defer srv.Close()

	mgrWithHTTP := toolchain.NewManager(nativeDataDir, toolchain.WithHTTPClient(srv.Client()), toolchain.WithAllowedDownloadHosts(srv.URL))
	jaSpec, _ := toolchain.LookupSpec("java-analyzer")
	if _, err := mgrWithHTTP.Install(context.Background(), jaSpec, toolchain.ReleaseAsset{
		Version: "0.3.36",
		URL:     srv.URL + "/java-analyzer",
		Format:  toolchain.ArchiveRaw,
	}, nil); err != nil {
		t.Fatalf("install managed java-analyzer: %v", err)
	}

	// Concurrent -race selection reads must consistently resolve NativeIDEA's managed binary.
	var wg sync.WaitGroup
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			plan := SelectServers(SelectionRequest{
				LanguageID:  "java",
				FilePath:    "Main.java",
				ProjectRoot: t.TempDir(),
				Catalog:     catalog,
				Resolver:    resolver,
			})
			if plan.Primary == nil || plan.Primary.Spec.ID != "java-analyzer" || plan.Primary.Missing {
				t.Errorf("unexpected java primary after managed install: %+v", plan.Primary)
				return
			}
			if plan.Primary.Resolution.Source != toolchain.SourceIDEManaged ||
				!strings.HasPrefix(plan.Primary.Resolution.Path, mgr.ToolsDir()+string(os.PathSeparator)) {
				t.Errorf("resolved path = %+v, want SourceIDEManaged under %q", plan.Primary.Resolution, mgr.ToolsDir())
			}
		}()
	}
	wg.Wait()
}
