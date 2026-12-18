//go:build darwin

package workbench

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ebitengine/purego/objc"
	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

type nativeCGPoint struct{ X, Y float64 }
type nativeCGSize struct{ Width, Height float64 }
type nativeCGRect struct {
	Origin nativeCGPoint
	Size   nativeCGSize
}

type nativeWindowSnapshot struct {
	ptr     uintptr
	num     int
	idx     int
	title   string
	visible bool
	key     bool
	parent  uintptr
	frame   nativeCGRect
}

func inspectAppKitWindows(t *testing.T) (ordered []nativeWindowSnapshot, all []nativeWindowSnapshot) {
	t.Helper()
	sel := objc.RegisterName
	type result struct {
		ordered, all []nativeWindowSnapshot
	}
	ch := make(chan result, 1)
	block := objc.NewBlock(func(objc.Block) {
		app := objc.ID(objc.GetClass("NSApplication")).Send(sel("sharedApplication"))
		readList := func(arr objc.ID) []nativeWindowSnapshot {
			n := objc.Send[uint](arr, sel("count"))
			out := make([]nativeWindowSnapshot, 0, n)
			for i := range n {
				w := arr.Send(sel("objectAtIndex:"), i)
				out = append(out, nativeWindowSnapshot{
					ptr:     uintptr(w),
					num:     objc.Send[int](w, sel("windowNumber")),
					idx:     objc.Send[int](w, sel("orderedIndex")),
					title:   objc.Send[string](w.Send(sel("title")), sel("UTF8String")),
					visible: objc.Send[bool](w, sel("isVisible")),
					key:     objc.Send[bool](w, sel("isKeyWindow")),
					parent:  uintptr(w.Send(sel("parentWindow"))),
					frame:   objc.Send[nativeCGRect](w, sel("frame")),
				})
			}
			return out
		}
		ch <- result{
			ordered: readList(app.Send(sel("orderedWindows"))),
			all:     readList(app.Send(sel("windows"))),
		}
	})
	objc.ID(objc.GetClass("NSOperationQueue")).Send(sel("mainQueue")).Send(sel("addOperationWithBlock:"), block)
	res := <-ch
	block.Release()
	return res.ordered, res.all
}

func assertSettingsAboveMainWindow(t *testing.T, context string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	var last string
	for time.Now().Before(deadline) {
		ordered, all := inspectAppKitWindows(t)
		settingsIdx, mainIdx := -1, -1
		var settingsKey bool
		for i, w := range ordered {
			if !w.visible {
				continue
			}
			if w.title == "Settings" || w.title == "设置" {
				settingsIdx = i
				settingsKey = w.key
			} else if w.title != "" && mainIdx == -1 {
				mainIdx = i
			}
		}
		if settingsIdx >= 0 && mainIdx >= 0 && settingsIdx < mainIdx {
			return
		}
		last = fmt.Sprintf("%s: settingsIdx=%d (key=%v) mainIdx=%d ordered=%+v all=%+v", context, settingsIdx, settingsKey, mainIdx, ordered, all)
		time.Sleep(40 * time.Millisecond)
	}
	t.Fatal(last)
}

// captureWindowWithOverlaysPNG composites the named NSWindow and any visible
// child overlay panels in-process using AppKit view caching (no Screen Recording
// permission required).
func captureWindowWithOverlaysPNG(t *testing.T, winTitle, outPath string) {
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
		targetFrame := objc.Send[nativeCGRect](target, sel("frame"))

		// Composite onto an NSImage so child overlay panels render at their exact screen offset.
		img := objc.ID(objc.GetClass("NSImage")).Send(sel("alloc")).Send(sel("initWithSize:"), bounds.Size)
		img.Send(sel("lockFocus"))
		baseRep.Send(sel("drawInRect:"), bounds)

		// NSCompositingOperationSourceOver = 2
		for i := range n {
			w := all.Send(sel("objectAtIndex:"), i)
			if w == target || w.Send(sel("parentWindow")) != target || !objc.Send[bool](w, sel("isVisible")) {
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
			ovFrame := objc.Send[nativeCGRect](w, sel("frame"))
			dst := nativeCGRect{
				Origin: nativeCGPoint{
					X: ovFrame.Origin.X - targetFrame.Origin.X,
					Y: ovFrame.Origin.Y - targetFrame.Origin.Y,
				},
				Size: ovFrame.Size,
			}
			ovRep.Send(sel("drawInRect:fromRect:operation:fraction:respectFlipped:hints:"),
				dst, nativeCGRect{}, uint(2), float64(1.0), true, objc.ID(0))
		}
		img.Send(sel("unlockFocus"))

		tiff := img.Send(sel("TIFFRepresentation"))
		finalRep := objc.ID(objc.GetClass("NSBitmapImageRep")).Send(sel("imageRepWithData:"), tiff)
		// NSBitmapImageFileTypePNG = 4
		pngData := finalRep.Send(sel("representationUsingType:properties:"), uint(4), objc.ID(0))
		img.Send(sel("release"))
		if pngData == 0 {
			ch <- false
			return
		}
		nsPath := objc.ID(objc.GetClass("NSString")).Send(sel("stringWithUTF8String:"), outPath)
		ok := objc.Send[bool](pngData, sel("writeToFile:atomically:"), nsPath, true)
		ch <- ok
	})
	objc.ID(objc.GetClass("NSOperationQueue")).Send(sel("mainQueue")).Send(sel("addOperationWithBlock:"), block)
	ok := <-ch
	block.Release()
	if !ok {
		t.Fatalf("failed to capture composite PNG for window %q", winTitle)
	}
}

func TestSettingsWindowOrderingMacOS(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires a native macOS test window")
	}
	root := t.TempDir()
	app := nsgotest.StartApp(t, func(scope *core.Scope) {
		nsgo.SetMainView(scope, func(cx *core.Scope) core.Node {
			cx.SetLocale("en")
			cx.ProvideStorage(t.Name(), 0)
			cx.Storage().Clear()
			registerWorkbenchFonts(cx)
			w := newWorkbench(cx)
			w.windowOwner = scope
			w.setAppearance(islandsDark)
			openTrustedFixture(t, w, root)
			return w.view()
		})
	}, nsgotest.Size(1120, 760), nsgotest.PendingAlerts())

	mainWin := app.Surface("id:workbench")
	mainWin.WaitFor("id:appearance.menu", uiWait)

	// 1. Open via Cmd+,
	mainWin.Key("mod+,")
	settings := app.Surface("id:settings.window")
	settings.WaitFor("id:settings.appearance", uiWait)
	assertSettingsAboveMainWindow(t, "after Cmd+,")

	// 2. Clicking the main window backdrop while Settings is open keeps Settings in front.
	mainWin.Press("id:settings.window.backdrop")
	time.Sleep(150 * time.Millisecond)
	assertSettingsAboveMainWindow(t, "after pressing main window backdrop")

	// 3. Reopening via Cmd+, while already open keeps Settings in front and does not duplicate.
	id := settings.Config().ID
	mainWin.Key("mod+,")
	time.Sleep(150 * time.Millisecond)
	if got := app.Surface("id:settings.window").Config().ID; got != id {
		t.Fatalf("Cmd+, duplicated Settings window: got %d, want %d", got, id)
	}
	assertSettingsAboveMainWindow(t, "after reopening Cmd+, while already open")

	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	// 4. Open via toolbar gear menu with keyboard (previously triggered focusBack + tooltip
	// panel orderFront: pulling the main window above Settings).
	mainWin.Focus("id:appearance.menu")
	mainWin.Key("enter")
	mainWin.WaitFor("id:toolbar.file.settings", uiWait)
	mainWin.Key("down")
	mainWin.Key("down")
	mainWin.Key("enter")
	settings = app.Surface("id:settings.window")
	settings.WaitFor("id:settings.appearance", uiWait)
	time.Sleep(350 * time.Millisecond)
	assertSettingsAboveMainWindow(t, "after keyboard opening Settings from toolbar menu")

	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	// 5. Open via toolbar gear menu with mouse press.
	mainWin.Press("id:appearance.menu")
	mainWin.WaitFor("id:toolbar.file.settings", uiWait)
	mainWin.Press("id:toolbar.file.settings")
	settings = app.Surface("id:settings.window")
	settings.WaitFor("id:settings.appearance", uiWait)
	time.Sleep(350 * time.Millisecond)
	assertSettingsAboveMainWindow(t, "after mouse opening Settings from toolbar menu")

	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	// 6. Hover tooltipped toolbar button right before Cmd+, then wait past 500ms tooltip delay.
	mainWin.Hover("id:appearance.menu")
	mainWin.Key("mod+,")
	settings = app.Surface("id:settings.window")
	settings.WaitFor("id:settings.appearance", uiWait)
	time.Sleep(700 * time.Millisecond)
	assertSettingsAboveMainWindow(t, "after hovering appearance.menu + Cmd+, + 700ms tooltip delay")

	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func TestSettingsFontDropdownNativeMacOS(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires a native macOS test window")
	}
	shotDir := os.Getenv("NATIVEIDEA_FONT_SHOT_DIR")
	for _, tc := range []struct {
		name       string
		appearance appearanceSetting
	}{
		{"dark", islandsDark},
		{"light", islandsLight},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := startWelcomeFixture(t, func(w *workbench) {
				w.setAppearance(tc.appearance)
			})
			app.Key("mod+,")
			settings := app.Surface("id:settings.window")
			settings.WaitFor("id:settings.appearance", uiWait)

			assertBoundedOverlayPanel := func(label string) {
				t.Helper()
				_, all := inspectAppKitWindows(t)
				var settingsPtr uintptr
				for _, w := range all {
					if w.title == "Settings" && w.visible {
						settingsPtr = w.ptr
						break
					}
				}
				if settingsPtr == 0 {
					t.Fatalf("%s: Settings NSWindow not found", label)
				}
				var found *nativeWindowSnapshot
				for i := range all {
					if all[i].parent == settingsPtr && all[i].visible {
						found = &all[i]
						break
					}
				}
				if found == nil {
					t.Fatalf("%s: no visible child NsgoOverlayPanel attached to Settings", label)
				}
				if found.frame.Size.Width < 200 || found.frame.Size.Width > 500 {
					t.Fatalf("%s: overlay panel width out of range: %+v", label, found.frame)
				}
				if found.frame.Size.Height < 40 || found.frame.Size.Height > 450 {
					t.Fatalf("%s: overlay panel height out of range (expected bounded scrollable panel, not inflated by scroll children): %+v", label, found.frame)
				}
			}

			// 1. Appearance > Use custom font dropdown (full installed system font list).
			settings.Press("id:settings.appearance.customFont")
			settings.Press("id:settings.appearance.fontFamily")
			settings.WaitFor("id:settings.appearance.fontFamily.options", uiWait)
			time.Sleep(300 * time.Millisecond)
			assertBoundedOverlayPanel("appearance font family")
			if shotDir != "" {
				captureWindowWithOverlaysPNG(t, "Settings", filepath.Join(shotDir, "appearance-font-"+tc.name+".png"))
			}
			settings.Press("id:settings.appearance.fontFamily.options >> role:option >> nth=0")
			settings.WaitForGone("id:settings.appearance.fontFamily.options", uiWait)

			// 2. Editor > Font primary font dropdown.
			settings.Clear("id:settings.search")
			settings.Type("id:settings.search", "Font")
			fontItem := "id:settings.sections >> role:treeitem Font"
			settings.WaitFor(fontItem, uiWait)
			settings.Press(fontItem)
			settings.WaitFor("id:settings.editorFont", uiWait)
			settings.Press("id:settings.editorFont.family")
			settings.WaitFor("id:settings.editorFont.family.options", uiWait)
			time.Sleep(300 * time.Millisecond)
			assertBoundedOverlayPanel("editor font family")
			if shotDir != "" {
				captureWindowWithOverlaysPNG(t, "Settings", filepath.Join(shotDir, "editor-font-"+tc.name+".png"))
			}

			// 3. Editor > Font fallback font dropdown.
			settings.Press("id:settings.editorFont.fallback")
			settings.WaitFor("id:settings.editorFont.fallback.options", uiWait)
			time.Sleep(300 * time.Millisecond)
			assertBoundedOverlayPanel("editor fallback font")
			if shotDir != "" && tc.name == "dark" {
				captureWindowWithOverlaysPNG(t, "Settings", filepath.Join(shotDir, "editor-fallback-dark.png"))
			}
			settings.Key("escape")
			settings.WaitForGone("id:settings.editorFont.fallback.options", uiWait)

			// 4. Editor > Font main weight dropdown (welcomeSelect).
			settings.Press("id:settings.editorFont.mainWeight")
			settings.WaitFor("id:settings.editorFont.mainWeight.options", uiWait)
			time.Sleep(200 * time.Millisecond)
			assertBoundedOverlayPanel("editor main weight")
			if shotDir != "" && tc.name == "dark" {
				captureWindowWithOverlaysPNG(t, "Settings", filepath.Join(shotDir, "editor-weight-dark.png"))
			}
			settings.Key("escape")

			settings.Press("id:settings.cancel")
			waitSettingsWindowClosed(app)
		})
	}
}
