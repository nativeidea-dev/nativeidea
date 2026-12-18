package workbench

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ebitengine/purego/objc"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// Inspect only the test application's own AppKit windows. All panel methods
// must run on the main thread, which NSGo pumps while the test takes steps.
func withFilePanel(t *testing.T, app *nsgotest.App, className string, action func(objc.ID)) {
	t.Helper()
	sel := objc.RegisterName
	app.WaitUntil(uiWait, func() bool {
		found := make(chan bool, 1)
		block := objc.NewBlock(func(objc.Block) {
			nsApp := objc.ID(objc.GetClass("NSApplication")).Send(sel("sharedApplication"))
			windows := nsApp.Send(sel("windows"))
			for i := range objc.Send[uint](windows, sel("count")) {
				win := windows.Send(sel("objectAtIndex:"), i)
				if objc.Send[bool](win, sel("isKindOfClass:"), objc.GetClass(className)) && objc.Send[bool](win, sel("isVisible")) {
					action(win)
					found <- true
					return
				}
			}
			found <- false
		})
		objc.ID(objc.GetClass("NSOperationQueue")).Send(sel("mainQueue")).Send(sel("addOperationWithBlock:"), block)
		ok := <-found
		block.Release()
		return ok
	})
}

func TestCancelNativeFolderPanel(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires the native macOS window host")
	}
	app := nsgotest.Start(t, Root, nsgotest.Size(960, 640))
	app.Press("id:project.openFolder")
	sel := objc.RegisterName
	withFilePanel(t, app, "NSOpenPanel", func(panel objc.ID) {
		if !objc.Send[bool](panel, sel("canChooseDirectories")) || objc.Send[bool](panel, sel("canChooseFiles")) {
			t.Error("workbench opened a panel with the wrong selection mode")
		}
		panel.Send(sel("cancel:"), objc.ID(0))
	})
	app.Find("id:welcome")
	app.Key("mod+o")
	withFilePanel(t, app, "NSOpenPanel", func(panel objc.ID) { panel.Send(sel("cancel:"), objc.ID(0)) })
	app.Find("id:welcome")
}

func TestCancelNativeWelcomeFilePanels(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires the native macOS window host")
	}
	app := startWelcomeFixture(t, nil)
	sel := objc.RegisterName
	app.Press("id:file.openFile")
	withFilePanel(t, app, "NSOpenPanel", func(panel objc.ID) {
		if objc.Send[bool](panel, sel("canChooseDirectories")) || !objc.Send[bool](panel, sel("canChooseFiles")) ||
			!objc.Send[bool](panel, sel("allowsMultipleSelection")) {
			t.Error("Welcome Open File should accept one or more files")
		}
		panel.Send(sel("cancel:"), objc.ID(0))
	})
	app.Find("id:welcome")
	app.Press("id:file.newUntitled")
	app.WaitFor("id:light-edit", uiWait)
	const input = "label:Code editor"
	app.Focus(input)
	app.Commit(input, "Unsaved draft")
	app.ChooseMenu("File", "Save All")
	withFilePanel(t, app, "NSSavePanel", func(panel objc.ID) { panel.Send(sel("cancel:"), objc.ID(0)) })
	app.WaitUntil(uiWait, func() bool { return app.Exists("id:document-dirty") })
	app.Find("id:editor-text >> text:Unsaved draft")
}

func TestCancelNativeComparisonFilePanel(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires the native macOS window host")
	}
	app, _, _, _ := comparisonFixture(t)
	app.RightClick("role:tab note.txt")
	chooseWorkbenchMenu(app, "Compare With…")
	sel := objc.RegisterName
	withFilePanel(t, app, "NSOpenPanel", func(panel objc.ID) {
		if objc.Send[bool](panel, sel("canChooseDirectories")) || !objc.Send[bool](panel, sel("canChooseFiles")) ||
			objc.Send[bool](panel, sel("allowsMultipleSelection")) {
			t.Error("Compare With should accept a single file")
		}
		panel.Send(sel("cancel:"), objc.ID(0))
	})
	app.Find("id:document-editor >> text:draft 原文😀")
	if app.Exists("id:file-comparison") {
		t.Fatal("cancelling the comparison picker opened a diff")
	}
}

func TestCancelNativeNewProjectLocation(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires the native macOS window host")
	}
	app := startWelcomeFixture(t, nil)
	app.Press("id:file.newProject")
	app.WaitFor("id:new-project.parent", uiWait)
	location := app.Find("id:new-project.parent").Text
	app.Press("id:new-project.browse")
	sel := objc.RegisterName
	withFilePanel(t, app, "NSOpenPanel", func(panel objc.ID) {
		if !objc.Send[bool](panel, sel("canChooseDirectories")) || objc.Send[bool](panel, sel("canChooseFiles")) ||
			objc.Send[bool](panel, sel("allowsMultipleSelection")) {
			t.Error("New Project should browse for one directory")
		}
		panel.Send(sel("cancel:"), objc.ID(0))
	})
	if got := app.Find("id:new-project.parent").Text; got != location {
		t.Fatalf("cancelled folder picker changed the location to %q", got)
	}
	app.Press("id:new-project.cancel")
	app.WaitForGone("id:new-project-dialog", uiWait)
}

func TestCancelMarkdownDiagramSavePanel(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires the native macOS window host")
	}
	app, root := viewerFixture(t, map[string][]byte{
		"diagram.md": []byte("```mermaid\nflowchart TD\nA[Start] --> B[Finish]\n```\n"),
	})
	path := filepath.Join(root, "mermaid-diagram.png")
	app.DoublePress("id:folder-entries >> text:diagram.md")
	app.WaitFor("id:markdown-diagram", uiWait)
	app.Press("id:markdown-diagram.save")
	sel := objc.RegisterName
	withFilePanel(t, app, "NSSavePanel", func(panel objc.ID) { panel.Send(sel("cancel:"), objc.ID(0)) })
	app.WaitUntil(uiWait, func() bool { return !app.Find("id:markdown-diagram.save").Props.Disabled })
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("cancelled save left a file: %v", err)
	}
	app.Press("id:markdown-diagram.fullscreen")
	app.WaitFor("id:markdown-diagram-expanded", uiWait)
	app.Key("escape")
	app.WaitForGone("id:markdown-diagram-dialog", uiWait)
}

func TestCancelNativeGitPatchPanels(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires the native macOS window host")
	}
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "a.txt", "before\n")
	execGit(t, root, "add", "a.txt")
	execGit(t, root, "commit", "-qm", "Initial")
	writeSearchFixture(t, root, "a.txt", "after\n")
	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	sel := objc.RegisterName
	cancel := func(panel objc.ID) { panel.Send(sel("cancel:"), objc.ID(0)) }
	app.ChooseMenu("Git", "Patch", "Apply Patch…")
	withFilePanel(t, app, "NSOpenPanel", func(panel objc.ID) {
		if objc.Send[bool](panel, sel("canChooseDirectories")) || !objc.Send[bool](panel, sel("canChooseFiles")) {
			t.Error("patch picker should accept files")
		}
		cancel(panel)
	})
	app.WaitForGone("id:git-patch-dialog", uiWait)

	app.ChooseMenu("Git", "Patch", "Create Patch…")
	app.WaitFor("id:git-patch.export-files >> role:treeitem a.txt", uiWait)
	app.Press("id:git-patch.create")
	withFilePanel(t, app, "NSSavePanel", cancel)
	app.WaitUntil(uiWait, func() bool { return !app.Find("id:git-patch.create").Props.Disabled })
	app.Key("escape")
	app.WaitForGone("id:git-patch-dialog", uiWait)
	if _, err := os.Stat(filepath.Join(root, "changes.patch")); !os.IsNotExist(err) {
		t.Fatalf("cancelled save left a patch file: %v", err)
	}
}
