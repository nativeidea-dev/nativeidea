//go:build darwin

package workbench

import (
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestSearchEverywhereAuditMacOS(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires a native macOS test window")
	}
	outDir := os.Getenv("NATIVEIDEA_SE_AUDIT_OUT_DIR")
	if outDir == "" {
		t.Skip("set NATIVEIDEA_SE_AUDIT_OUT_DIR to capture Search Everywhere audit screenshots")
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	snap := func(t *testing.T, file string) {
		t.Helper()
		time.Sleep(240 * time.Millisecond)
		captureWindowWithOverlaysPNG(t, windowTitleContaining(t, "se-audit"), filepath.Join(outDir, file))
	}

	root := filepath.Join(t.TempDir(), "se-audit")
	writeSearchFixture(t, root, "go.mod", "module example.com/seaudit\n\ngo 1.24\n")
	writeSearchFixture(t, root, "service.go", `package main

import (
	"context"
	"fmt"
)

// Service coordinates request handling and telemetry.
type Service struct {
	Name    string
	Timeout int
}

// NewService creates a Service with default settings.
func NewService(name string) *Service {
	return &Service{Name: name, Timeout: 30}
}

// Start runs the Service loop until ctx is cancelled.
func (s *Service) Start(ctx context.Context) error {
	fmt.Printf("starting service %s\n", s.Name)
	<-ctx.Done()
	return ctx.Err()
}
`)
	writeSearchFixture(t, root, "pkg/service_client.go", `package pkg

type ServiceClient struct {
	Endpoint string
}

func NewServiceClient(endpoint string) *ServiceClient {
	return &ServiceClient{Endpoint: endpoint}
}
`)
	writeSearchFixture(t, root, "pkg/pipeline.py", `class ServiceRunner:
    def run_service(self):
        return "service-ok"
`)
	writeSearchFixture(t, root, "README.md", "# Service Audit\n\nSearch Everywhere visual parity project.\n")

	var w *workbench
	app := nsgotest.StartApp(t, func(scope *core.Scope) {
		nsgo.SetMainView(scope, func(cx *core.Scope) core.Node {
			cx.SetLocale("zh-Hans")
			cx.ProvideStorage(t.Name(), 0)
			cx.Storage().Clear()
			registerWorkbenchFonts(cx)
			w = newWorkbench(cx)
			w.windowOwner = scope
			w.appVersion = "0.1.58"
			w.setAppearance(islandsDark)
			openTrustedFixture(t, w, root)
			return w.view()
		})
	}, nsgotest.Size(1440, 860), nsgotest.PendingAlerts())

	win := app.Surface("id:workbench")
	win.WaitFor("id:folder-entries", uiWait)

	// Open several files so Recent Files is richly populated.
	win.Post(func() { w.openFile(w.project.Get().root, "README.md", false) })
	win.WaitFor("id:markdown-preview", uiWait)
	win.Post(func() { w.openFile(w.project.Get().root, "pkg/pipeline.py", false) })
	win.WaitFor("id:document-editor >> text:class ServiceRunner", uiWait)
	win.Post(func() { w.openFile(w.project.Get().root, "pkg/service_client.go", false) })
	win.WaitFor("id:document-editor >> text:type ServiceClient", uiWait)
	win.Post(func() { w.openFile(w.project.Get().root, "service.go", false) })
	win.WaitFor("id:document-editor >> text:func NewService", uiWait)
	for i := 0; i < 6 && win.Exists("id:notifications.dismiss >> nth=0"); i++ {
		win.Press("id:notifications.dismiss >> nth=0")
	}

	assertCentered := func(label string) {
		t.Helper()
		b := win.Find("id:find-action").Bounds()
		wb := win.Find("id:workbench").Bounds()
		popupCenter := float64(b.Origin.X) + float64(b.Size.Width)/2.0
		winCenter := float64(wb.Origin.X) + float64(wb.Size.Width)/2.0
		if math.Abs(popupCenter-winCenter) > 4 {
			t.Fatalf("%s: popup not centered horizontally: popup=%+v win=%+v", label, b, wb)
		}
	}

	// 1. se-all-empty-recent.png — Empty query showing Recent Files, centered popup, full header & footer.
	win.Press("id:navigate.searchEverywhere")
	win.WaitFor("id:find-action.query", uiWait)
	win.WaitFor("id:find-action >> text:最近文件", uiWait)
	win.WaitFor("id:find-action.includeNonProject", uiWait)
	win.WaitFor("id:find-action.footer", uiWait)
	assertCentered("se-all-empty-recent")
	snap(t, "se-all-empty-recent.png")

	// 2. se-all-grouped-query.png — Query showing grouped sections, matched highlight, right-aligned paths & shortcuts.
	win.Type("id:find-action.query", "service")
	app.Advance(250 * time.Millisecond)
	win.WaitFor("role:option Service >> nth=0", uiWait)
	win.WaitFor("role:option service.go >> nth=0", uiWait)
	win.WaitFor("role:option NewService >> nth=0", uiWait)
	win.WaitFor("id:find-action >> role:header 类", uiWait)
	win.WaitFor("id:find-action >> role:header 文件", uiWait)
	win.WaitFor("id:find-action >> role:header 符号", uiWait)
	assertCentered("se-all-grouped-query")
	snap(t, "se-all-grouped-query.png")

	// 2b. se-preview-open.png — Same grouped query with live Code Preview toggle active.
	win.Press("id:find-action.preview")
	win.WaitFor("id:find-action.previewPane", uiWait)
	win.WaitFor("id:find-action.previewEditor", uiWait)
	assertCentered("se-preview-open")
	snap(t, "se-preview-open.png")
	win.Press("id:find-action.preview")
	win.WaitForGone("id:find-action.previewPane", uiWait)

	// 3. se-actions-toggles.png — Actions tab showing actions, shortcuts & inline ON/OFF toggles.
	win.Press("role:tab 操作")
	win.Clear("id:find-action.query")
	win.Type("id:find-action.query", "显示")
	app.Advance(250 * time.Millisecond)
	win.WaitFor("id:find-action >> role:switch >> nth=0", uiWait)
	assertCentered("se-actions-toggles")
	snap(t, "se-actions-toggles.png")

	// 4. se-text-tab.png — Text tab showing Cc/W/.* toggles and text matches.
	win.Press("role:tab 文本")
	win.Clear("id:find-action.query")
	win.Type("id:find-action.query", "Service")
	app.Advance(250 * time.Millisecond)
	win.WaitFor("id:find-action.case", uiWait)
	win.WaitFor("id:find-action.words", uiWait)
	win.WaitFor("id:find-action.regex", uiWait)
	win.WaitFor("id:find-action >> text:service.go:9 >> nth=0", uiWait)
	assertCentered("se-text-tab")
	snap(t, "se-text-tab.png")

	// 5. se-light-theme.png — Search Everywhere in Islands Light theme.
	win.Key("Escape")
	win.WaitForGone("id:find-action.query", uiWait)
	win.Post(func() { w.setAppearance(islandsLight) })
	time.Sleep(150 * time.Millisecond)
	win.Press("id:navigate.searchEverywhere")
	win.WaitFor("id:find-action.query", uiWait)
	win.Type("id:find-action.query", "service")
	app.Advance(250 * time.Millisecond)
	win.WaitFor("role:option Service >> nth=0", uiWait)
	win.WaitFor("role:option service.go >> nth=0", uiWait)
	assertCentered("se-light-theme")
	snap(t, "se-light-theme.png")

	win.Key("Escape")
	win.WaitForGone("id:find-action.query", uiWait)
}
