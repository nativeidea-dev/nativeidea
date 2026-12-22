//go:build darwin

package workbench

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ebitengine/purego/objc"
	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// TestCommitMessageNativeSelectionAndPushVisualMacOS exercises real macOS AppKit
// mouse drag, double-click, Cmd+A, and Shift+Arrow selection in commit.message
// under Islands Dark, verifies high-contrast selection attributes, and optionally
// captures verification screenshots when NATIVEIDEA_COMMIT_PUSH_VISUAL_DIR is set.
func TestCommitMessageNativeSelectionAndPushVisualMacOS(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires a native macOS window host")
	}
	root, _, _ := remoteGitFixture(t)
	writeSearchFixture(t, root, "app.go", "package main\n\nfunc main() {}\n")
	execGit(t, root, "add", "app.go")
	execGit(t, root, "commit", "-qm", "1")

	var w *workbench
	app := nsgotest.StartApp(t, func(scope *core.Scope) {
		nsgo.SetMainView(scope, func(cx *core.Scope) core.Node {
			cx.ProvideStorage(t.Name(), 0)
			cx.Storage().Clear()
			cx.SetLocale("zh-Hans")
			registerWorkbenchFonts(cx)
			w = newWorkbench(cx)
			w.windowOwner = scope
			w.setAppearance(islandsDark)
			openTrustedFixture(t, w, root)
			return w.view()
		})
	}, nsgotest.Size(1120, 720))

	win := app.Surface("index:0")
	win.WaitFor("id:git.head", uiWait)
	win.Press("id:commit.toggle")
	win.WaitFor("id:commit-tool-window", uiWait)
	win.WaitFor("id:commit.message", uiWait)

	win.Type("id:commit.message", "hello world test")
	win.WaitUntil(uiWait, func() bool { return win.Find("id:commit.message").Text == "hello world test" })

	sel := objc.RegisterName
	type nsRange struct{ Loc, Len uint }
	onMain := func(fn func()) {
		done := make(chan struct{})
		block := objc.NewBlock(func(objc.Block) {
			defer close(done)
			fn()
		})
		objc.ID(objc.GetClass("NSOperationQueue")).Send(sel("mainQueue")).Send(sel("addOperationWithBlock:"), block)
		<-done
		block.Release()
	}
	readSelection := func() (nsRange, float64) {
		var r nsRange
		var alpha float64
		onMain(func() {
			nsApp := objc.ID(objc.GetClass("NSApplication")).Send(sel("sharedApplication"))
			inspectWindow := func(ww objc.ID) bool {
				if ww == 0 || !objc.Send[bool](ww, sel("isVisible")) {
					return false
				}
				fr := ww.Send(sel("firstResponder"))
				if fr == 0 || !objc.Send[bool](fr, sel("respondsToSelector:"), sel("selectedRange")) {
					return false
				}
				r = objc.Send[nsRange](fr, sel("selectedRange"))
				attrs := fr.Send(sel("selectedTextAttributes"))
				if attrs != 0 {
					key := objc.ID(objc.GetClass("NSString")).Send(sel("stringWithUTF8String:"), "NSBackgroundColor")
					if col := attrs.Send(sel("objectForKey:"), key); col != 0 {
						alpha = objc.Send[float64](col, sel("alphaComponent"))
					}
				}
				return true
			}
			if inspectWindow(nsApp.Send(sel("keyWindow"))) {
				return
			}
			windows := nsApp.Send(sel("windows"))
			for i := range objc.Send[uint](windows, sel("count")) {
				if inspectWindow(windows.Send(sel("objectAtIndex:"), i)) {
					return
				}
			}
		})
		return r, alpha
	}

	// 1. Mouse drag left-to-right selects text and renders with high-contrast highlight alpha (> 0.8).
	win.DragAt("id:commit.message", core.Point{X: 10, Y: 14}, core.Point{X: 45, Y: 0})
	time.Sleep(80 * time.Millisecond)
	r, alpha := readSelection()
	if r.Len == 0 {
		t.Fatalf("mouse drag in commit.message failed to select text: range=%+v", r)
	}
	if alpha < 0.8 {
		t.Fatalf("commit.message selection highlight alpha = %.2f, want >= 0.80 for dark-theme readability", alpha)
	}

	// 2. Cmd+A selects all text.
	win.Key("mod+a")
	time.Sleep(60 * time.Millisecond)
	if r, _ = readSelection(); r.Loc != 0 || r.Len != 16 {
		t.Fatalf("Cmd+A selection = %+v, want {Loc:0 Len:16}", r)
	}

	// 3. Shift+Left extends selection cleanly.
	win.Key("right")
	win.Key("shift+left")
	win.Key("shift+left")
	time.Sleep(60 * time.Millisecond)
	if r, _ = readSelection(); r.Loc != 14 || r.Len != 2 {
		t.Fatalf("Shift+Left x2 selection = %+v, want {Loc:14 Len:2}", r)
	}

	// 4. Double-click selects a word.
	win.DoublePress("id:commit.message")
	time.Sleep(60 * time.Millisecond)
	if r, _ = readSelection(); r.Len == 0 {
		t.Fatalf("double-click selection failed: range=%+v", r)
	}

	if outDir := os.Getenv("NATIVEIDEA_COMMIT_PUSH_VISUAL_DIR"); outDir != "" {
		if err := os.MkdirAll(outDir, 0o755); err != nil {
			t.Fatal(err)
		}
		mainWinTitle := func() string {
			ordered, _ := inspectAppKitWindows(t)
			for i := len(ordered) - 1; i >= 0; i-- {
				if ordered[i].visible && ordered[i].parent == 0 && ordered[i].title != "" {
					return ordered[i].title
				}
			}
			return ""
		}
		saveShot := func(name string) {
			f, err := os.Create(filepath.Join(outDir, name))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if err := png.Encode(f, win.Capture()); err != nil {
				t.Fatal(err)
			}
		}
		win.Key("mod+a")
		time.Sleep(100 * time.Millisecond)
		saveShot("commit_view.png")
		app.Post(func() { w.runAction(gitPushID) })
		win.WaitFor("id:git-remote-dialog", uiWait)
		win.WaitFor("id:git-push.commits >> text:1", uiWait)
		win.WaitFor("id:git-push.files >> text:app.go", uiWait)
		win.Press("id:git-push.commits >> text:1")
		win.WaitFor("id:git-push.commit-details", uiWait)
		time.Sleep(250 * time.Millisecond)
		captureWindowWithOverlaysPNG(t, mainWinTitle(), filepath.Join(outDir, "push_dialog.png"))
	}
}
