package workbench

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestEditorTabSwitching(t *testing.T) {
	app, path, input := editorFixture(t)
	original := app.Find("id:document-editor").ID
	app.Commit(input, "draft")
	app.Key("shift+left")
	caret := app.Find("id:caret-position").Text

	app.DoublePress("id:folder-entries >> text:other.go")
	app.WaitFor("id:document-editor >> text:package other", uiWait)
	app.Find("role:tab note.txt")
	app.Key("mod+shift+[")
	app.WaitFor("id:document-editor >> text:draft原文😀", uiWait)
	if got := app.Find("id:document-editor").ID; got != original {
		t.Fatalf("switching tabs changed editor %d to %d", original, got)
	}
	if got := app.Find("id:caret-position").Text; got != caret {
		t.Fatalf("switching tabs changed the caret from %s to %s", caret, got)
	}
	app.Commit(input, "T")
	app.WaitFor("id:document-editor >> text:drafT原文😀", uiWait)
	app.Key("mod+z")
	app.WaitFor("id:document-editor >> text:draft原文😀", uiWait)
	app.Key("mod+z")
	app.WaitFor("id:document-editor >> text:原文😀", uiWait)
	diskEquals(t, path, "\uFEFF原文😀\r\nend")

	app.Key("mod+shift+]")
	app.WaitFor("id:document-editor >> text:package other", uiWait)
	app.Key("mod+w")
	app.WaitUntil(uiWait, func() bool { return !app.Exists("role:tab other.go") })
	app.WaitFor("id:document-editor >> text:原文😀", uiWait)
	app.ChooseMenu("Window", "Editor Tabs", "Reopen Closed Tab")
	app.WaitFor("id:document-editor >> text:package other", uiWait)
}

func TestEditorTabPreviewAndPin(t *testing.T) {
	app, path, _ := editorFixture(t)
	newFile := filepath.Join(filepath.Dir(path), "third.txt")
	if err := os.WriteFile(newFile, []byte("preview text"), 0600); err != nil {
		t.Fatal(err)
	}
	app.Press("id:folder-entries >> text:pkg")
	app.Key("Left")
	app.Key("Right")
	app.WaitFor("id:folder-entries >> text:third.txt", uiWait)
	app.Press("id:folder-entries >> text:other.go")
	tab := "role:tab other.go"
	app.WaitFor(tab, uiWait)
	if got := app.Find(tab + " >> id:document-name").TextStyle.Font.Italic; !got {
		t.Fatal("a single click did not open a preview")
	}
	app.Press("id:folder-entries >> text:third.txt")
	app.WaitFor("id:document-editor >> text:preview text", uiWait)
	if app.Exists(tab) {
		t.Fatal("opening a new preview kept the previous preview")
	}
	app.RightClick("role:tab third.txt")
	chooseWorkbenchMenu(app, "Pin Tab")
	app.WaitFor(`role:tab "third.txt Pinned"`, uiWait)
	app.DoublePress("id:folder-entries >> text:other.go")
	app.WaitFor("id:document-editor >> text:package other", uiWait)
	app.RightClick("role:tab note.txt")
	if !app.Find(tab).Props.Selected {
		t.Fatal("opening an inactive tab's context menu selected that tab")
	}
	chooseWorkbenchMenu(app, "Close Other Tabs")
	app.WaitFor("id:document-editor >> text:原文😀", uiWait)
	if app.Exists(tab) {
		t.Fatal("Close Other Tabs kept an unpinned tab")
	}
	app.Find(`role:tab "third.txt Pinned"`)
	app.RightClick("role:tab note.txt")
	chooseWorkbenchMenu(app, "Close All but Pinned")
	app.WaitFor("id:document-editor >> text:preview text", uiWait)
	app.Press("id:document.unpin")
	app.WaitFor(`role:tab "third.txt"`, uiWait)
}

func TestInactiveDocumentSaveConflict(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("uses the headless filesystem and alert fixture")
	}
	app, path, input := editorFixture(t)
	app.Commit(input, "draft")
	app.DoublePress("id:folder-entries >> text:other.go")
	app.WaitFor("id:document-editor >> text:package other", uiWait)
	app.Commit(input, "changed ")
	if err := os.WriteFile(path, []byte("external"), 0600); err != nil {
		t.Fatal(err)
	}
	app.Key("mod+s")
	other := filepath.Join(filepath.Dir(path), "other.go")
	app.WaitUntil(uiWait, func() bool {
		data, err := os.ReadFile(other)
		return err == nil && string(data) == "changed package other\n"
	})
	if app.Exists("id:document-conflict") {
		t.Fatal("a conflict with the inactive file appeared in the active editor")
	}
	app.Press("role:tab note.txt")
	app.WaitFor("id:document-conflict", uiWait)
	app.Find("id:document-editor >> text:draft原文😀")
	diskEquals(t, path, "external")
	app.Key("mod+w")
	waitAlert(t, app, "Keep Editing")
	app.Find("role:tab note.txt")
	app.Key("mod+w")
	waitAlert(t, app, "Discard Changes")
	app.WaitFor("id:document-editor >> text:changed package other", uiWait)
}

func TestEditorTabLimit(t *testing.T) {
	var w *workbench
	root := t.TempDir()
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	})
	app.WaitFor("id:project-pane", uiWait)
	// The file opening, pinning and saving paths run in the interaction tests.
	// Exercise the size limit using clean and dirty documents in the live tab set.
	app.Post(func() {
		var tabs []*buffer
		for i := range editorTabLimit + 3 {
			d := &document{path: core.NewSignal(w.cx, filepath.Join("pkg", string(rune('A'+i)))),
				dirty: core.NewSignal(w.cx, i == 1), saving: core.NewSignal(w.cx, false)}
			b := w.newTab(w.group.Get(), d, false, i == 0)
			b.used = uint64(i)
			tabs = append(tabs, b)
		}
		w.group.Get().tabs.Set(tabs)
		w.group.Get().active.Set(tabs[len(tabs)-1])
		w.enforceTabLimit(w.group.Get())
		if got := w.tabs.Get(); len(got) != editorTabLimit+1 || got[0] != tabs[0] || got[1] != tabs[1] || got[2] != tabs[4] {
			t.Errorf("tab limit failed to protect dirty and pinned tabs and evict the LRU tabs")
		}
		w.clearTabs()
	})
}
