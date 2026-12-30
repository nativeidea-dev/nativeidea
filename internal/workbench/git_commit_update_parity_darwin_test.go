//go:build darwin

package workbench

import (
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// TestGitCommitAndUpdateProjectNativeMacOS verifies Cmd+K, Cmd+Enter, and Cmd+T
// in a real macOS AppKit window (non-modal Commit tool window, modal Commit
// Changes dialog, and Update Project dialog) and captures optional side-by-side
// verification screenshots when NATIVEIDEA_COMMIT_UPDATE_VISUAL_DIR is set.
func TestGitCommitAndUpdateProjectNativeMacOS(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires a native macOS window host")
	}
	root, peer, _ := remoteGitFixture(t)
	writeSearchFixture(t, root, "main.go", "package main\n\nfunc main() {}\n")
	execGit(t, root, "add", "main.go")
	execGit(t, root, "commit", "-qm", "Add main.go")
	execGit(t, root, "push", "-q", "origin", "main")
	execGit(t, peer, "pull", "-q", "origin", "main")

	writeSearchFixture(t, peer, "remote.txt", "incoming change\n")
	execGit(t, peer, "add", "remote.txt")
	execGit(t, peer, "commit", "-qm", "Incoming remote commit")
	execGit(t, peer, "push", "-q", "origin", "main")

	writeSearchFixture(t, root, "main.go", "package main\n\nfunc main() { println(\"hi\") }\n")
	writeSearchFixture(t, root, "draft.txt", "edited locally\n")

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
	}, nsgotest.Size(1240, 780))

	win := app.Surface("index:0")
	win.WaitFor("id:git.head", uiWait)
	win.DoublePress("id:folder-entries >> text:main.go")
	win.WaitFor("id:document-editor", uiWait)
	win.WaitFor("id:editor-text >> text:println", uiWait)

	outDir := os.Getenv("NATIVEIDEA_COMMIT_UPDATE_VISUAL_DIR")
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
		if outDir == "" {
			return
		}
		if err := os.MkdirAll(outDir, 0o755); err != nil {
			t.Fatal(err)
		}
		time.Sleep(200 * time.Millisecond)
		if title := mainWinTitle(); title != "" {
			captureWindowWithOverlaysPNG(t, title, filepath.Join(outDir, name))
			return
		}
		f, err := os.Create(filepath.Join(outDir, name))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, win.Capture()); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Cmd+K from Editor opens & focuses Commit tool window.
	win.Focus(`label:"代码编辑器"`)
	win.Key("mod+k")
	win.WaitFor("id:commit-tool-window", uiWait)
	win.WaitFor("id:commit-changes >> text:main.go", uiWait)
	win.WaitUntil(uiWait, func() bool { return win.Find("id:commit.message").Focused })
	win.Type("id:commit.message", "feat: verify macOS Cmd+K commit")
	saveShot("nativeidea_commit_tool_window_zh.png")

	// 2. Cmd+T opens compact 1:1 IDEA Update Project dialog (zh-Hans).
	win.Key("mod+t")
	win.WaitFor("id:git-remote-dialog >> text:更新项目", uiWait)
	win.WaitFor("id:git-update.merge >> text:将传入更改合并到当前分支", uiWait)
	win.WaitFor("id:git-update.rebase >> text:在传入更改上变基当前分支", uiWait)
	win.WaitFor("id:git-update.hide >> text:不再显示", uiWait)
	win.WaitFor("id:git-update.reset >> text:重置到远程分支", uiWait)
	win.WaitUntil(uiWait, func() bool { return !win.Find("id:git-update.run").Props.Disabled })
	saveShot("nativeidea_update_project_dialog_zh.png")

	// Verify runtime zh-Hans -> en language switch updates Update Project title & width with zero overlap.
	app.Post(func() {
		w.language.Set("en")
		w.cx.SetLocale("en")
	})
	win.WaitFor("id:git-remote-dialog >> text:Update Project", uiWait)
	win.WaitFor("id:git-update.reset >> text:Reset to the Remote Branch", uiWait)
	assertNoBoundsOverlap(t, []string{"hide", "reset", "cancel", "ok"}, []core.Bounds{
		win.Find("id:git-update.hide").Bounds(),
		win.Find("id:git-update.reset").Bounds(),
		win.Find("id:git-update.cancel").Bounds(),
		win.Find("id:git-update.run").Bounds(),
	})
	saveShot("nativeidea_update_project_dialog_en_switched.png")
	app.Post(func() {
		w.language.Set("zh-Hans")
		w.cx.SetLocale("zh-Hans")
	})
	win.WaitFor("id:git-remote-dialog >> text:更新项目", uiWait)

	// Confirm Update Project with Enter.
	win.Key("Enter")
	win.WaitForGone("id:git-remote-dialog", uiWait)
	win.WaitFor("id:notifications.balloon >> text:项目已更新", uiWait)
	diskEquals(t, filepath.Join(root, "remote.txt"), "incoming change\n")

	// 3. Switch to Modal Commit dialog, press Cmd+K, capture screenshot, then submit with Cmd+Enter!
	app.Post(func() {
		w.setProjectCommitSetting(root, commitNonModal, false)
	})
	win.Settle()
	win.Key("mod+k")
	win.WaitFor("id:git-commit-dialog", uiWait)
	win.WaitFor("id:git-commit-dialog >> id:commit.dialog.toolbar", uiWait)
	win.WaitUntil(uiWait, func() bool { return win.Find("id:git-commit-dialog >> id:commit.message").Focused })
	saveShot("nativeidea_commit_modal_dialog_zh.png")

	win.Key("mod+enter")
	win.WaitForGone("id:git-commit-dialog", uiWait)
	if got := strings.TrimSpace(execGit(t, root, "log", "-1", "--format=%s")); got != "feat: verify macOS Cmd+K commit" {
		t.Fatalf("HEAD subject after macOS Cmd+Enter = %q", got)
	}
}
