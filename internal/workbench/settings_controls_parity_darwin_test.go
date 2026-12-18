package workbench

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestSettingsControlsParityScreenshotsMacOS(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires a native macOS test window")
	}
	outDir := os.Getenv("NATIVEIDEA_VERIFY_DIR")
	if outDir == "" {
		outDir = t.TempDir()
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", outDir, err)
	}
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "main.go", "package main\n\nfunc Greeting() string { return \"hi\" }\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Init")

	app, _ := startWelcomeSnapshotFixture(t, func(w *workbench) {
		w.setAppearance(islandsLight)
		w.cx.SetLocale("zh-Hans")
		openTrustedFixture(t, w, root)
	})
	app.WaitFor("id:git.head", uiWait)

	saveCapture := func(surface *nsgotest.Surface, name string) {
		t.Helper()
		img := surface.Capture()
		if captureIsBlack(img) {
			win := orderWelcomeCaptureWindow(t, 0, "设置")
			img = surface.Capture()
			orderWelcomeCaptureWindow(t, win, "")
		}
		path := filepath.Join(outDir, name+".png")
		f, err := os.Create(path)
		if err != nil {
			t.Fatalf("create %s: %v", path, err)
		}
		if err := png.Encode(f, img); err != nil {
			_ = f.Close()
			t.Fatalf("encode %s: %v", path, err)
		}
		if err := f.Close(); err != nil {
			t.Fatalf("close %s: %v", path, err)
		}
	}

	capturePage := func(query, treeLabel, waitSelector, filename string) {
		t.Helper()
		settings := openSettingsSearchResult(t, app, query, treeLabel)
		settings.Press("id:settings.search.clear")
		settings.WaitFor(waitSelector, uiWait)
		saveCapture(settings, filename)
		settings.Press("id:settings.cancel")
		waitSettingsWindowClosed(app)
	}

	capturePage("显示痕迹导航", "痕迹导航", "id:settings.breadcrumbs.language.go", "breadcrumbs-zh")
	capturePage("内联补全", "内联补全", "id:settings.inlineCompletion.enabled", "inline-completion-zh")
	capturePage("Soft-wrap files", "常规", "id:settings.editorGeneral.maxCodeInsightFileSizeMb", "editor-general-zh")
	capturePage("行复制与粘贴", "智能键", "id:settings.smartKeys.noCopyLine", "smart-keys-zh")
	capturePage("抗锯齿", "外观", "id:settings.appearance.ideAntialiasing", "appearance-zh")
	capturePage("显示标签名称", "日志", "id:settings.vcsLog.compactRefs", "vcs-log-zh")
	capturePage("目录映射", "目录映射", "id:settings.vcsMappings.add", "vcs-mappings-zh")
	capturePage("工具链", "工具链", "id:settings.toolchains.cCompiler", "toolchains-zh")
	capturePage("Shell path", "终端", "id:settings.terminal.maxFps", "terminal-zh")
}
