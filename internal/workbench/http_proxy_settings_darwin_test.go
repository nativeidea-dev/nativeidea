//go:build darwin

package workbench

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestSettingsTreeAndHTTPProxyVisualMacOS(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires a native macOS test window")
	}
	outDir := os.Getenv("NATIVEIDEA_SETTINGS_PROXY_SHOT_DIR")
	if outDir != "" {
		if err := os.MkdirAll(outDir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	snap := func(t *testing.T, winTitle, file string) {
		t.Helper()
		if outDir == "" {
			return
		}
		time.Sleep(220 * time.Millisecond)
		captureWindowWithOverlaysPNG(t, winTitle, filepath.Join(outDir, file))
	}

	for _, tc := range []struct {
		locale   string
		winTitle string
		suffix   string
	}{
		{"zh-Hans", "设置", "zh"},
		{"en", "Settings", "en"},
	} {
		t.Run(tc.suffix, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "proxy-audit")
			writeSearchFixture(t, root, "go.mod", "module audit\n\ngo 1.24\n")
			writeSearchFixture(t, root, "main.go", "package main\n\nfunc main() {}\n")

			var w *workbench
			app := nsgotest.StartApp(t, func(scope *core.Scope) {
				nsgo.SetMainView(scope, func(cx *core.Scope) core.Node {
					cx.SetLocale(tc.locale)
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
			}, nsgotest.Size(1120, 760), nsgotest.PendingAlerts())

			mainWin := app.Surface("id:workbench")
			mainWin.WaitFor("id:folder-entries", uiWait)

			// 1. Open Settings -> HTTP Proxy (expands Appearance & Behavior > System Settings)
			mainWin.Post(func() { w.showSettingsPage(proxySettingsPage) })
			settings := app.Surface("id:settings.window")
			settings.WaitFor("id:http-proxy.auto", uiWait)
			settings.WaitUntil(uiWait, func() bool {
				if !settings.Exists("id:http-proxy.auto-detected") {
					return false
				}
				txt := settings.Find("id:http-proxy.auto-detected").Text
				return txt != "" && !strings.Contains(txt, "…")
			})
			snap(t, tc.winTitle, "settings-http-proxy-"+tc.suffix+".png")

			// Open Check connection panel inline
			settings.Press("id:http-proxy.check-open")
			settings.WaitFor("id:http-proxy.check-panel", uiWait)
			snap(t, tc.winTitle, "settings-http-proxy-check-"+tc.suffix+".png")
			settings.Press("id:http-proxy.check-close")

			// 2. Navigate to Settings Sync inside Appearance & Behavior > System Settings
			mainWin.Post(func() { w.showSettingsPage(settingsSyncPage) })
			settings.WaitFor("id:settings.sync.statusCard", uiWait)
			snap(t, tc.winTitle, "settings-sync-"+tc.suffix+".png")

			// 3. Navigate to Project Trust inside Appearance & Behavior
			mainWin.Post(func() { w.showSettingsPage(projectTrustPage) })
			settings.WaitFor("id:project-trust.add-location", uiWait)
			snap(t, tc.winTitle, "settings-project-trust-"+tc.suffix+".png")

			settings.Press("id:settings.cancel")
			waitSettingsWindowClosed(app)
		})
	}
}
