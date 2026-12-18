//go:build darwin

package workbench

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/lsp"
	"github.com/nativeidea-dev/nativeidea/internal/toolchain"
)

func TestLSPStatusPopupVisualParityMacOS(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires a native macOS test window")
	}

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "Main.java", "package demo;\n\npublic class Main {\n    public static void main(String[] args) {\n        System.out.println(\"Hello NativeIDEA\");\n    }\n}\n")
	writeSearchFixture(t, root, "app.py", "def greet(name: str) -> str:\n    return f\"Hello, {name}!\"\n")
	writeSearchFixture(t, root, "main.go", "package main\n\nimport \"fmt\"\n\nfunc main() {\n\tfmt.Println(\"Hello Go\")\n}\n")

	testExe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	v1Body := []byte(fmt.Sprintf("#!/bin/sh\nexport GO_WANT_MOCK_GENERIC_LSP=\"java-analyzer\"\nexec %q \"$@\"\n", testExe))
	v2Body := []byte(fmt.Sprintf("#!/bin/sh\n# v2.0.0\nexport GO_WANT_MOCK_GENERIC_LSP=\"java-analyzer\"\nexec %q \"$@\"\n", testExe))
	v1Sum := sha256.Sum256(v1Body)
	v2Sum := sha256.Sum256(v2Body)
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "-2.0.0") {
			_, _ = rw.Write(v2Body)
			return
		}
		_, _ = rw.Write(v1Body)
	}))
	t.Cleanup(srv.Close)

	provider := &testLSPReleaseProvider{
		versions: map[string]string{
			"java-analyzer": "1.0.0",
			"basedpyright":  "1.0.0",
		},
		baseURL: srv.URL,
		shaByVer: map[string]string{
			"1.0.0": hex.EncodeToString(v1Sum[:]),
			"2.0.0": hex.EncodeToString(v2Sum[:]),
		},
	}
	binDir := t.TempDir()
	pathTools := map[string]string{
		"basedpyright-langserver": makeMockGenericLSPScript(t, binDir, "basedpyright-langserver", "basedpyright", ""),
		"gopls":                   makeFakeExecutable(t, binDir, "gopls"),
	}
	mgr := toolchain.NewManager(t.TempDir(),
		toolchain.WithHTTPClient(srv.Client()),
		toolchain.WithReleaseProvider(provider),
		toolchain.WithLookPath(func(name string) (string, error) {
			if p, ok := pathTools[name]; ok {
				return p, nil
			}
			return "", errors.New("not found")
		}),
	)

	javaSpec, ok := toolchain.LookupSpec("java-analyzer")
	if !ok {
		t.Fatal("java-analyzer missing from toolchain catalog")
	}
	if _, err := mgr.InstallLatest(context.Background(), javaSpec, nil); err != nil {
		t.Fatalf("install java-analyzer 1.0.0: %v", err)
	}
	provider.setVersion("java-analyzer", "2.0.0")
	if _, _, err := mgr.CheckForUpdates(context.Background(), javaSpec, toolchain.CheckOptions{Force: true}); err != nil {
		t.Fatalf("check updates for java-analyzer: %v", err)
	}

	shotDir := os.Getenv("NATIVEIDEA_LSP_SCREENSHOT_DIR")
	mainWinTitle := func() string {
		ordered, _ := inspectAppKitWindows(t)
		for _, win := range ordered {
			if win.visible && win.parent == 0 && win.title != "" && win.title != "Settings" && win.title != "设置" {
				return win.title
			}
		}
		for _, win := range ordered {
			if win.visible && win.parent == 0 {
				return win.title
			}
		}
		return ""
	}
	snap := func(filename string) {
		if shotDir == "" {
			return
		}
		time.Sleep(300 * time.Millisecond)
		captureWindowWithOverlaysPNG(t, mainWinTitle(), filepath.Join(shotDir, filename))
	}

	var w *workbench
	app := nsgotest.StartApp(t, func(scope *core.Scope) {
		nsgo.SetMainView(scope, func(cx *core.Scope) core.Node {
			cx.SetLocale("zh-Hans")
			cx.ProvideStorage(t.Name(), 0)
			cx.Storage().Clear()
			registerWorkbenchFonts(cx)
			w = newWorkbench(cx)
			w.windowOwner = scope
			w.toolchain = mgr
			w.setProjectTrust(root, true, false)
			w.setAppearance(islandsDark)
			return w.view()
		})
	}, nsgotest.Size(1200, 760), nsgotest.PendingAlerts())

	win := app.Surface("id:workbench")
	app.Post(func() { w.openProject(root) })
	win.WaitFor("id:folder-entries >> text:Main.java", uiWait)
	win.DoublePress("id:folder-entries >> text:Main.java")
	win.WaitFor("id:document-editor >> text:public class Main", uiWait)
	win.WaitFor("id:editor-lsp.status", uiWait)

	// Wait for real mock java-analyzer to reach Running state with update arrow visible.
	win.WaitUntil(goLanguageWait, func() bool {
		return win.Exists("id:editor-lsp.status") &&
			strings.Contains(win.Find("id:editor-lsp.status").Props.Label, "运行中") &&
			win.Exists("id:editor-lsp.update-dot")
	})

	// 1. Dark theme screenshot: java-analyzer Running + Update button + red Stop + Restart + Settings + empty other section.
	win.Press("id:editor-lsp.status")
	win.WaitFor("id:editor-lsp.popup", uiWait)
	win.WaitFor("id:editor-lsp.popup >> text:在当前文件中运行", uiWait)
	win.WaitFor("id:editor-lsp.popup >> text:运行中", uiWait)
	win.WaitFor("id:editor-lsp.popup >> text:更新", uiWait)
	win.WaitFor("id:editor-lsp.popup >> text:在其他文件中运行", uiWait)
	win.WaitFor("id:editor-lsp.popup >> text:没有语言服务器", uiWait)
	bounds := win.Find("id:editor-lsp.popup").Bounds()
	if bounds.Origin.X < 0 || bounds.Origin.X+bounds.Size.Width > 1200 || bounds.Origin.Y < 0 || bounds.Origin.Y+bounds.Size.Height > 760 {
		t.Fatalf("LSP status popup out of window bounds: %+v", bounds)
	}
	snap("lsp-popup-dark.png")

	// 2. Light theme screenshot: same popup in Islands Light theme.
	app.Post(func() { w.setAppearance(islandsLight) })
	win.WaitFor("id:editor-lsp.popup", uiWait)
	snap("lsp-popup-light.png")

	// 3. Multi-servers screenshot (Dark theme): java-analyzer in current file + gopls & basedpyright in other files!
	app.Post(func() {
		w.setAppearance(islandsDark)
		tree := w.project.Get()
		gs := &goSession{ready: make(chan struct{}), running: core.NewSignal(w.cx, true)}
		close(gs.ready)
		tree.goService.Set(gs)
		tree.lsp.mu.Lock()
		tree.lsp.statusByServer["basedpyright"] = lsp.StateRunning
		tree.lsp.mu.Unlock()
		tree.lsp.revision.Update(func(n uint64) uint64 { return n + 1 })
	})
	win.WaitFor("id:editor-lsp.section.other >> id:editor-lsp.entry.gopls", uiWait)
	win.WaitFor("id:editor-lsp.section.other >> id:editor-lsp.entry.basedpyright", uiWait)
	boundsMulti := win.Find("id:editor-lsp.popup").Bounds()
	if boundsMulti.Origin.X < 0 || boundsMulti.Origin.X+boundsMulti.Size.Width > 1200 || boundsMulti.Origin.Y < 0 || boundsMulti.Origin.Y+boundsMulti.Size.Height > 760 {
		t.Fatalf("Multi-server LSP popup out of window bounds: %+v", boundsMulti)
	}
	snap("lsp-popup-multi-servers.png")

	// 4. Verify live Stop + Start on java-analyzer inside the real macOS window.
	win.Press("id:editor-lsp.stop.java-analyzer")
	win.WaitFor("id:editor-lsp.start.java-analyzer", uiWait)
	win.WaitFor("id:editor-lsp.popup >> text:已停止", uiWait)
	win.Press("id:editor-lsp.start.java-analyzer")
	win.WaitFor("id:editor-lsp.stop.java-analyzer", goLanguageWait)
}
