//go:build darwin

package workbench

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/base"
	baseeditor "github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestAuditRound2EditorPopupsMacOS(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires a native macOS test window")
	}
	outDir := os.Getenv("NATIVEIDEA_AUDIT_OUT_DIR")
	if outDir != "" {
		if err := os.MkdirAll(outDir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	snap := func(t *testing.T, file string) {
		t.Helper()
		if outDir == "" {
			return
		}
		time.Sleep(220 * time.Millisecond)
		captureWindowWithOverlaysPNG(t, windowTitleContaining(t, "audit-editor"), filepath.Join(outDir, file))
	}

	root := filepath.Join(t.TempDir(), "audit-editor")
	serviceV1 := `package main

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
	fmt.Printf("starting %s\n", s.Name)
	<-ctx.Done()
	return ctx.Err()
}

func (s *Service) Stop() {
	fmt.Printf("stopping %s\n", s.Name)
}
`
	serviceV2 := `package main

import (
	"context"
	"fmt"
	"time"
)

// Service coordinates request handling, retries, and telemetry.
type Service struct {
	Name    string
	Timeout time.Duration
	Retries int
}

// NewService creates a Service with sane defaults.
func NewService(name string) *Service {
	return &Service{Name: name, Timeout: 30 * time.Second, Retries: 3}
}

// Start runs the Service loop until ctx is cancelled.
func (s *Service) Start(ctx context.Context) error {
	fmt.Printf("starting %s (retries=%d)\n", s.Name, s.Retries)
	<-ctx.Done()
	return ctx.Err()
}

func (s *Service) HealthCheck() bool {
	return s.Name != ""
}
`
	readme := `# NativeIDEA Editor Audit

实时预览与分屏布局检查文档。

## 核心特性

- [x] 原生 NSGo 桌面渲染
- [x] 代码查找与替换
- [ ] 更多语言服务集成

| 模块 | 状态 | 说明 |
| --- | --- | --- |
| Editor | Ready | 语法高亮与折叠 |
| Diff | Ready | 并排差异对比 |
| Preview | Ready | Markdown / SVG 预览 |

` + "```go\n" + `svc := NewService("gateway")
_ = svc.Start(context.Background())
` + "```\n"

	svgSource := `<svg xmlns="http://www.w3.org/2000/svg" width="240" height="160" viewBox="0 0 240 160">
  <rect x="10" y="10" width="220" height="140" rx="14" fill="#2b2d30" stroke="#4e80e8" stroke-width="2"/>
  <circle cx="80" cy="80" r="32" fill="#4e80e8"/>
  <rect x="130" y="54" width="76" height="52" rx="8" fill="#59a869"/>
</svg>
`

	writeSearchFixture(t, root, "go.mod", "module example.com/audit\n\ngo 1.24\n")
	writeSearchFixture(t, root, "service.go", serviceV1)
	writeSearchFixture(t, root, "service_v2.go", serviceV2)
	writeSearchFixture(t, root, "README.md", readme)
	writeSearchFixture(t, root, "diagram.svg", svgSource)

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
	}, nsgotest.Size(1240, 780), nsgotest.PendingAlerts())

	win := app.Surface("id:workbench")
	win.WaitFor("id:folder-entries", uiWait)

	// Open service.go
	win.Post(func() { w.openFile(w.project.Get().root, "service.go", false) })
	win.WaitFor("id:document-editor >> text:func NewService", uiWait)

	// 1. In-Editor Find & Replace bar
	win.Post(func() { w.showEditorFind(true) })
	win.WaitFor("id:editor-find", uiWait)
	win.WaitFor("id:editor-find.find", uiWait)
	win.Type("id:editor-find.find", "Service")
	win.Type("id:editor-find.replace", "Handler")
	win.WaitUntil(uiWait, func() bool {
		return strings.Contains(win.Find("id:editor-find.count").Text, "/")
	})
	snap(t, "editor-find-replace.png")
	win.Press("id:editor-find.close")
	win.WaitForGone("id:editor-find", uiWait)

	// 2. Find in Files dialog
	win.Post(func() { w.showProjectFind("", false) })
	win.WaitFor("id:project-find", uiWait)
	win.Clear("id:project-find.query")
	win.Type("id:project-find.query", "Service")
	app.Advance(250 * time.Millisecond)
	win.WaitFor("id:find-matches >> text:NewService >> nth=0", uiWait)
	win.WaitFor("id:find-preview.editor", uiWait)
	snap(t, "find-in-files.png")
	win.Press("id:project-find.close")
	win.WaitForGone("id:project-find", uiWait)

	// 2b. Replace in Files dialog (with Scope tab visible)
	win.Post(func() { w.showProjectFind("", true) })
	win.WaitFor("id:project-find", uiWait)
	win.Clear("id:project-find.query")
	win.Type("id:project-find.query", "Service")
	win.Type("id:project-find.replacement", "Handler")
	app.Advance(250 * time.Millisecond)
	win.WaitFor("id:find-matches >> text:NewService >> nth=0", uiWait)
	snap(t, "replace-in-files.png")
	win.Press("id:project-find.close")
	win.WaitForGone("id:project-find", uiWait)

	// 3. Side-by-side Diff Viewer
	win.Post(func() { w.compareFileWithActiveEditor("service_v2.go") })
	win.WaitFor("id:comparison.toolbar", uiWait)
	win.WaitFor("id:comparison.caption.left", uiWait)
	win.WaitFor("id:comparison.caption.right", uiWait)
	snap(t, "editor-diff-view.png")
	win.Post(func() {
		w.closeFile()
	})
	win.WaitForGone("id:comparison.toolbar", uiWait)

	// 4. Editor Split View + Markdown Preview (service.go on left, README.md split preview on right)
	win.Post(func() {
		w.openFile(w.project.Get().root, "README.md", false)
	})
	win.WaitFor("id:markdown-preview >> text:NativeIDEA Editor Audit", uiWait)
	win.Post(func() {
		if active := w.active.Get(); active != nil {
			w.splitTab(active, base.Horizontal, true)
		}
	})
	win.WaitFor("id:editor-split", uiWait)
	win.WaitFor("id:document-editor >> text:func NewService", uiWait)
	win.WaitFor("id:markdown-preview >> text:核心特性 >> nth=0", uiWait)
	if win.Exists("id:notifications.dismiss") {
		win.Press("id:notifications.dismiss")
	}
	snap(t, "editor-split-and-preview.png")

	// Close split group before checking SVG preview & popups
	win.Post(func() {
		groups := w.editorLayout.Get().groups()
		if len(groups) >= 2 {
			for _, tab := range groups[1].tabs.Get() {
				w.activateTab(tab, false)
				w.closeFile()
			}
		}
	})
	win.WaitForGone("id:editor-split", uiWait)

	// 4b. SVG Split Preview
	win.Post(func() { w.openFile(w.project.Get().root, "diagram.svg", false) })
	win.WaitFor("id:image-viewer", uiWait)
	win.Press("id:viewer.openAsText")
	win.WaitFor("id:svg-split", uiWait)
	win.WaitFor("id:svg-preview-canvas", uiWait)
	snap(t, "editor-svg-preview.png")

	// Switch back to service.go for popups
	win.Post(func() { w.openFile(w.project.Get().root, "service.go", false) })
	win.WaitFor("id:document-editor >> text:func NewService", uiWait)

	// 5a. File Structure Popup (⌘F12)
	win.Post(func() { w.showStructurePopup() })
	win.WaitFor("id:file-structure", uiWait)
	win.WaitFor("id:file-structure-tree >> text:NewService >> nth=0", uiWait)
	snap(t, "editor-popups-recent-structure.png")
	win.Key("escape")
	win.WaitForGone("id:file-structure", uiWait)

	// 5b. Recent Files Popup (⌘E)
	win.Post(func() { w.showSearch(recentFilesScope) })
	win.WaitFor("id:find-action", uiWait)
	win.WaitFor("id:find-action.title", uiWait)
	if got := win.Find("id:find-action.title").Text; got == "" {
		t.Fatal("Recent Files popup header title is empty")
	}
	win.WaitFor("id:find-action >> text:service.go >> nth=0", uiWait)
	snap(t, "editor-popup-recent-files.png")
	win.Key("escape")
	win.WaitForGone("id:find-action", uiWait)

	// 5c. Search Everywhere Popup
	win.Post(func() { w.showSearch(allScope) })
	win.WaitFor("id:find-action", uiWait)
	win.Type("id:find-action.query", "service")
	win.WaitFor("id:find-action >> text:service.go >> nth=0", uiWait)
	snap(t, "editor-popup-search-everywhere.png")
	win.Key("escape")
	win.WaitForGone("id:find-action", uiWait)

	// 5d. Completion Popup with Documentation side-panel
	win.Post(func() {
		w.storeSetting(w.completionPreferences.Update(func(p completionPreferences) completionPreferences {
			p.Documentation = true
			p.DocumentationMS = 0
			return p
		}))
		b := w.active.Get()
		pos := baseeditor.Position{Line: 15, Column: 10}
		b.ref.Focus()
		b.ref.SetSelections([]baseeditor.Selection{{Anchor: pos, Head: pos}})
		b.caret.Set(pos)
		b.editorFocus.Set(true)
		b.completion.Set(&editorCompletion{
			position: pos,
			start:    baseeditor.Position{Line: 15, Column: 8},
			version:  b.version.Get(),
			items: []baseeditor.CompletionItem{
				{Label: "NewService", Kind: "function", Detail: "func(name string) *Service", Documentation: "NewService creates a Service with default settings and initializes its request pipeline."},
				{Label: "Start", Kind: "method", Detail: "func(ctx context.Context) error", Documentation: "Start runs the Service loop until the context is cancelled."},
				{Label: "Stop", Kind: "method", Detail: "func()", Documentation: "Stop gracefully shuts down the Service."},
				{Label: "Name", Kind: "field", Detail: "string", Documentation: "Name identifies this Service instance in logs and metrics."},
				{Label: "Timeout", Kind: "field", Detail: "int", Documentation: "Timeout configures the request deadline in seconds."},
				{Label: "Service", Kind: "struct", Detail: "struct", Documentation: "Service coordinates request handling and telemetry."},
			},
		})
	})
	win.WaitFor("id:editor.completion", uiWait)
	app.Advance(250 * time.Millisecond)
	win.WaitFor("id:editor.completion.documentation", uiWait)
	snap(t, "editor-popup-completion.png")
	win.Post(func() {
		if b := w.active.Get(); b != nil {
			b.completion.Set(nil)
		}
	})
	win.WaitForGone("id:editor.completion", uiWait)

	// 5e. Rename Symbol Dialog
	win.Post(func() {
		b := w.active.Get()
		pos := baseeditor.Position{Line: 8, Column: 6} // "Service"
		b.caret.Set(pos)
		w.showGoRename()
	})
	win.WaitFor("id:rename-go-dialog", uiWait)
	snap(t, "editor-popup-rename.png")
	win.Key("escape")
	win.WaitForGone("id:rename-go-dialog", uiWait)
}
