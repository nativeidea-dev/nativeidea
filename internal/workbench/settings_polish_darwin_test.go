//go:build darwin

package workbench

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ebitengine/purego/objc"
	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestSettingsPolishAndScreenshotsMacOS(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires a native macOS test window")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "Main.java", "public class Main {\n    public static void main(String[] args) {\n        System.out.println(\"Hello\");\n    }\n}\n")

	screenshotDir := os.Getenv("NATIVEIDEA_VERIFY_SCREENSHOT_DIR")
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

	var w *workbench
	app := nsgotest.StartApp(t, func(scope *core.Scope) {
		nsgo.SetMainView(scope, func(cx *core.Scope) core.Node {
			cx.SetLocale("zh-Hans")
			cx.ProvideStorage(t.Name(), 0)
			cx.Storage().Clear()
			registerWorkbenchFonts(cx)
			w = newWorkbench(cx)
			w.windowOwner = scope
			w.setAppearance(islandsDark)
			openTrustedFixture(t, w, root)
			return w.view()
		})
	}, nsgotest.Size(1180, 760), nsgotest.PendingAlerts())

	mainWin := app.Surface("id:workbench")
	mainWin.WaitFor("id:folder-entries >> text:Main.java", uiWait)
	mainWin.WaitFor("id:appearance.menu", uiWait)

	// 1. Open top-right Gear menu and capture gear-menu-icons.png.
	mainWin.Press("id:appearance.menu")
	mainWin.WaitFor("id:toolbar.runAnything.show", uiWait)
	mainWin.WaitFor("id:toolbar.file.projectStructure", uiWait)
	mainWin.WaitFor("id:toolbar.file.settings", uiWait)
	mainWin.WaitFor("id:toolbar.settings.plugins", uiWait)
	time.Sleep(250 * time.Millisecond)
	if screenshotDir != "" {
		captureWindowWithAllVisiblePopupsPNG(t, mainWinTitle(), filepath.Join(screenshotDir, "gear-menu-icons.png"))
	}
	mainWin.Key("Escape")
	mainWin.WaitForGone("id:toolbar.runAnything.show", uiWait)

	// 2. Open Settings › Languages & Frameworks › Java, verify zero duplicate placeholder/hint and no 智能体 in sidebar.
	app.Post(func() { w.showSettingsPage(javaSettingsPage) })
	settings := app.Surface("id:settings.window")
	settings.WaitFor("id:settings.java.librarySources", uiWait)
	settings.WaitFor("id:settings.java.librarySources.hint", uiWait)
	if settings.Exists("role:treeitem 智能体") || settings.Exists("role:treeitem Agents") {
		t.Fatal("Agents / 智能体 unexpectedly present in macOS Settings sidebar")
	}
	srcInput := settings.Find("id:settings.java.librarySources")
	srcHint := settings.Find("id:settings.java.librarySources.hint")
	if strings.TrimSpace(srcInput.Input.Placeholder) == strings.TrimSpace(srcHint.Text) {
		t.Fatalf("Java library sources placeholder duplicates hint: %q", srcHint.Text)
	}
	time.Sleep(250 * time.Millisecond)
	if screenshotDir != "" {
		captureWindowWithOverlaysPNG(t, "设置", filepath.Join(screenshotDir, "settings-java-clean.png"))
	}

	// 3. Navigate to Settings › Tools › Terminal, enable custom font picker, open dropdown, verify bounded & persist.
	app.Post(func() { w.showSettingsPage(terminalSettingsPage) })
	settings.WaitFor("id:settings.terminal", uiWait)
	settings.Press("id:settings.terminal.editorFont")
	settings.WaitUntil(uiWait, func() bool { return !settings.Find("id:settings.terminal.font").Props.Disabled })
	settings.ScrollIntoView("id:settings.terminal.fontPreview")
	settings.Press("id:settings.terminal.font.toggle")
	opts := settings.WaitFor("id:settings.terminal.font.options", uiWait)
	optsBounds := opts.Bounds()
	if optsBounds.Size.Height <= 0 || optsBounds.Size.Height > 250 {
		t.Fatalf("macOS terminal font dropdown height = %.1f, want bounded in (0, 250]", optsBounds.Size.Height)
	}
	time.Sleep(300 * time.Millisecond)
	if screenshotDir != "" {
		captureWindowWithOverlaysPNG(t, "设置", filepath.Join(screenshotDir, "settings-terminal-font.png"))
	}
	settings.Press(`id:settings.terminal.font.options >> role:option "JetBrains Mono"`)
	settings.WaitForGone("id:settings.terminal.font.options", uiWait)
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	// Reopen Settings › Tools › Terminal to confirm persistence across close/reopen on macOS.
	app.Post(func() { w.showSettingsPage(terminalSettingsPage) })
	settings = app.Surface("id:settings.window")
	settings.WaitFor("id:settings.terminal.font", uiWait)
	if settings.Find("id:settings.terminal.editorFont").Props.Checked {
		t.Fatal("macOS terminal Use editor font did not stay unchecked after OK and reopen")
	}
	if got := settings.Find("id:settings.terminal.font").Text; got != "JetBrains Mono" {
		t.Fatalf("macOS reopened terminal font = %q, want %q", got, "JetBrains Mono")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func captureWindowWithAllVisiblePopupsPNG(t *testing.T, winTitle, outPath string) {
	t.Helper()
	sel := objc.RegisterName
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		t.Fatal(err)
	}
	ch := make(chan bool, 1)
	block := objc.NewBlock(func(objc.Block) {
		app := objc.ID(objc.GetClass("NSApplication")).Send(sel("sharedApplication"))
		all := app.Send(sel("windows"))
		n := objc.Send[uint](all, sel("count"))
		var target objc.ID
		for i := range n {
			w := all.Send(sel("objectAtIndex:"), i)
			if objc.Send[string](w.Send(sel("title")), sel("UTF8String")) == winTitle && objc.Send[bool](w, sel("isVisible")) {
				target = w
				break
			}
		}
		if target == 0 {
			ch <- false
			return
		}
		content := target.Send(sel("contentView"))
		bounds := objc.Send[nativeCGRect](content, sel("bounds"))
		baseRep := content.Send(sel("bitmapImageRepForCachingDisplayInRect:"), bounds)
		if baseRep == 0 {
			ch <- false
			return
		}
		content.Send(sel("cacheDisplayInRect:toBitmapImageRep:"), bounds, baseRep)
		targetContentFrame := objc.Send[nativeCGRect](target, sel("contentRectForFrameRect:"), objc.Send[nativeCGRect](target, sel("frame")))

		img := objc.ID(objc.GetClass("NSImage")).Send(sel("alloc")).Send(sel("initWithSize:"), bounds.Size)
		img.Send(sel("lockFocus"))
		baseRep.Send(sel("drawInRect:"), bounds)

		for i := range n {
			w := all.Send(sel("objectAtIndex:"), i)
			if w == target || !objc.Send[bool](w, sel("isVisible")) {
				continue
			}
			title := objc.Send[string](w.Send(sel("title")), sel("UTF8String"))
			if w.Send(sel("parentWindow")) != target && title != "" {
				continue
			}
			ovContent := w.Send(sel("contentView"))
			ovBounds := objc.Send[nativeCGRect](ovContent, sel("bounds"))
			if ovBounds.Size.Width <= 0 || ovBounds.Size.Height <= 0 {
				continue
			}
			ovRep := ovContent.Send(sel("bitmapImageRepForCachingDisplayInRect:"), ovBounds)
			if ovRep == 0 {
				continue
			}
			ovContent.Send(sel("cacheDisplayInRect:toBitmapImageRep:"), ovBounds, ovRep)
			ovFrame := objc.Send[nativeCGRect](w, sel("contentRectForFrameRect:"), objc.Send[nativeCGRect](w, sel("frame")))
			dst := nativeCGRect{
				Origin: nativeCGPoint{
					X: ovFrame.Origin.X - targetContentFrame.Origin.X,
					Y: ovFrame.Origin.Y - targetContentFrame.Origin.Y,
				},
				Size: ovFrame.Size,
			}
			ovRep.Send(sel("drawInRect:fromRect:operation:fraction:respectFlipped:hints:"),
				dst, nativeCGRect{}, uint(2), float64(1.0), true, objc.ID(0))
		}
		img.Send(sel("unlockFocus"))

		tiff := img.Send(sel("TIFFRepresentation"))
		finalRep := objc.ID(objc.GetClass("NSBitmapImageRep")).Send(sel("imageRepWithData:"), tiff)
		pngData := finalRep.Send(sel("representationUsingType:properties:"), uint(4), objc.ID(0))
		img.Send(sel("release"))
		if pngData == 0 {
			ch <- false
			return
		}
		nsPath := objc.ID(objc.GetClass("NSString")).Send(sel("stringWithUTF8String:"), outPath)
		ch <- objc.Send[bool](pngData, sel("writeToFile:atomically:"), nsPath, true)
	})
	objc.ID(objc.GetClass("NSOperationQueue")).Send(sel("mainQueue")).Send(sel("addOperationWithBlock:"), block)
	ok := <-ch
	block.Release()
	if !ok {
		t.Fatalf("failed to capture composite PNG for window %q", winTitle)
	}
}
