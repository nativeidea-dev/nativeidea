package workbench

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func TestEditorEncodingReloadConvertAndCancel(t *testing.T) {
	root := t.TempDir()
	root, _ = filepath.EvalSymlinks(root)
	original, err := workspace.EncodeFileText("中文 café\n", "gbk", false)
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "legacy.txt", string(original))
	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) {
		w = value
		w.fileEncodingProjects.Set(map[string]fileEncodingPreferences{root: {
			Global: "utf-8", Project: "gbk", Properties: "iso-8859-1", UTF8BOM: "never",
		}})
		openTrustedFixture(t, w, root)
	})
	app.WaitFor("id:folder-entries >> text:legacy.txt", uiWait)
	app.DoublePress("id:folder-entries >> text:legacy.txt")
	app.WaitFor("id:document-editor", uiWait)
	app.WaitUntil(uiWait, func() bool { return w.active.Get().text == "中文 café\n" })
	if got := app.Find("id:breadcrumbs >> id:project-breadcrumb-root-icon").Frame.Size.Height; got != 12 {
		t.Fatalf("project breadcrumb root icon height = %v, want the 12pt module icon", got)
	}
	const menu = "id:workbench-menu"
	status := "id:editor-encoding.status"
	app.WaitFor(status+" >> text:GBK", uiWait)
	var barHeight core.Points
	var hoverBackground, hoverText, idleText core.Color
	app.Post(func() {
		barHeight = w.metrics().status
		palette := w.cx.Palette()
		hoverBackground, hoverText = palette.SurfaceHover, palette.Colors["strong"]
		idleText = palette.Colors["secondary"]
	})
	app.Settle()
	if got, want := app.Find(status).Frame.Size.Height, max(core.Points(20), barHeight-8); got != want {
		t.Fatalf("encoding status item height = %v, want %v", got, want)
	}
	if nsgotest.Target() == "" {
		app.Hover(status)
		encodingButton := app.Find(status)
		if !encodingButton.Hovered || encodingButton.Style.Background != hoverBackground {
			t.Fatalf("encoding hover = hovered:%t background:%v, want status-item fill %v", encodingButton.Hovered, encodingButton.Style.Background, hoverBackground)
		}
		if got := app.Find(status + " >> text:GBK").TextStyle.Color; got != hoverText {
			t.Fatalf("encoding hover text color = %v, want %v", got, hoverText)
		}
		app.HoverOut()
		if got := app.Find(status + " >> text:GBK").TextStyle.Color; got != idleText {
			t.Fatalf("encoding idle text color = %v, want %v", got, idleText)
		}
	}
	app.Press(status)
	app.Press(menu + " >> role:menuitemcheckbox \"UTF-8\"")
	app.WaitFor("id:"+workbenchAlertDialogID, uiWait)
	if alerts := app.Alerts(); len(alerts) != 0 {
		t.Fatalf("unexpected OS system alert %+v", alerts)
	}
	if got := app.Find("id:" + workbenchAlertTitleID).Text; got != "Change File Encoding" {
		t.Fatalf("conversion confirmation title = %q", got)
	}
	app.Press("id:workbench.alert.action.0")
	app.WaitForGone("id:"+workbenchAlertDialogID, uiWait)
	if w.active.Get().disk.Encoding != "gbk" {
		t.Fatal("cancel changed the selected encoding")
	}
	app.Press(status)
	app.Press(menu + " >> role:menuitemcheckbox \"UTF-8\"")
	app.WaitFor("id:workbench.alert.action.2", uiWait)
	app.Press("id:workbench.alert.action.2")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().disk.Encoding == "utf-8" && w.active.Get().dirty.Get() })
	app.Key("mod+s")
	app.WaitUntil(uiWait, func() bool { return !w.active.Get().dirty.Get() && !w.active.Get().saving.Get() })
	diskEquals(t, filepath.Join(root, "legacy.txt"), "中文 café\n")
	app.Post(func() {
		if w.active.Get().disk.Encoding != "utf-8" {
			t.Errorf("saved conversion encoding = %q", w.active.Get().disk.Encoding)
		}
	})
	changed, err := workspace.EncodeFileText("外部文本\n", "gbk", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "legacy.txt"), changed, 0600); err != nil {
		t.Fatal(err)
	}
	app.Press(status)
	app.Press(menu + " >> role:menuitemcheckbox \"GBK\"")
	app.WaitFor("id:workbench.alert.action.1", uiWait)
	app.Press("id:workbench.alert.action.1")
	app.WaitUntil(uiWait, func() bool {
		return w.active.Get().text == "外部文本\n" && w.active.Get().disk.Encoding == "gbk" && !w.active.Get().dirty.Get()
	})
}

func TestEditorEncodingBOMAction(t *testing.T) {
	root := t.TempDir()
	root, _ = filepath.EvalSymlinks(root)
	writeSearchFixture(t, root, "note.txt", "text\n")
	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) { w = value; openTrustedFixture(t, w, root) })
	app.WaitFor("id:folder-entries >> text:note.txt", uiWait)
	app.DoublePress("id:folder-entries >> text:note.txt")
	app.WaitFor("id:document-editor", uiWait)
	app.Press("id:editor-encoding.status")
	app.Press("id:workbench-menu >> role:menuitem \"Add UTF-8 BOM\" >> nth=0")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().disk.HasBOM && w.active.Get().dirty.Get() })
	app.Key("mod+s")
	app.WaitUntil(uiWait, func() bool { return !w.active.Get().dirty.Get() && !w.active.Get().saving.Get() })
	diskEquals(t, filepath.Join(root, "note.txt"), "\xef\xbb\xbftext\n")
}

func TestEditorEncodingRestrictedMode(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "readme.txt", "hello\n")
	app := startWelcomeFixture(t, func(w *workbench) { w.openProject(root) })
	app.WaitFor("id:project-trust.dialog", uiWait)
	app.Press("id:project-trust.preview")
	app.WaitFor("id:project-trust.banner", uiWait)
	app.DoublePress("id:folder-entries >> text:readme.txt")
	app.WaitFor("id:document-editor", uiWait)
	app.Press("id:editor-encoding.status")
	app.Press("id:workbench-menu >> role:menuitem \"File Encodings Settings…\"")
	s := app.Surface("id:settings.window")
	s.WaitFor("id:settings.fileEncodings.global", uiWait)
	s.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}
