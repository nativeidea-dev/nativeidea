package workbench

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/nsgotest"
)

const projectFindQuery = "id:project-find.query"

func TestFindInFilesUsesDraftAndOpensResult(t *testing.T) {
	app, path, input := editorFixture(t)
	root := filepath.Dir(filepath.Dir(path))
	writeSearchFixture(t, root, "pkg/service.go", "package service\n// 😀 needle on disk\n")
	writeSearchFixture(t, root, ".gitignore", "vendor/\nignored.go\n")
	writeSearchFixture(t, root, "ignored.go", "// needle in ignored file\n")
	writeSearchFixture(t, root, "vendor/service.go", "// needle in ignored directory\n")
	writeSearchFixture(t, root, "pkg/data.go", "needle\x00binary")
	app.Compose(input, "needle")
	app.Commit(input, "needle in the draft ")
	app.WaitFor("id:document-editor >> text:needle in the draft 原文😀", uiWait)

	app.Key("mod+shift+f")
	app.WaitUntil(uiWait, func() bool { return app.Exists(projectFindQuery) && app.Find(projectFindQuery).Focused })
	app.Type(projectFindQuery, "needle")
	waitSearchCount(app, "3 results in 3 files")
	app.WaitFor("id:find-matches >> text:pkg/note.txt:1", uiWait)
	app.WaitFor("id:find-matches >> text:pkg/service.go:2", uiWait)
	app.Press("id:find-matches >> role:option \"needle in the draft 原文😀 note.txt:1\"")
	app.WaitFor("id:find-preview.editor >> text:needle in the draft 原文😀", uiWait)

	app.Type("id:project-find.mask", "pkg/**/*.go")
	waitSearchCount(app, "1 results in 1 files")
	service := "id:find-matches >> role:option \"// 😀 needle on disk service.go:2\""
	app.WaitFor(service, uiWait)
	// The virtual list can reuse the row pressed before changing the mask.
	// Let the test host's click sequence expire before the new double press.
	if nsgotest.Target() == "" {
		app.Advance(600 * time.Millisecond)
	}
	app.DoublePress(service)
	app.WaitForGone(projectFindQuery, uiWait)
	app.WaitFor("role:tab service.go", uiWait)
	app.WaitUntil(uiWait, func() bool { return app.Find("id:caret-position").Text == "2:7" })
	diskEquals(t, path, "\uFEFF原文😀\r\nend")
}

func TestFindWindowRerunsAndReturnsFocus(t *testing.T) {
	app, _, input := editorFixture(t)
	app.ChooseMenu("Edit", "Find", "Find in Files…")
	app.WaitUntil(uiWait, func() bool { return app.Exists(projectFindQuery) && app.Find(projectFindQuery).Focused })
	app.Type(projectFindQuery, "end")
	waitSearchCount(app, "1 results in 1 files")
	app.Key("mod+enter")
	app.WaitForGone(projectFindQuery, uiWait)
	app.WaitFor("id:find-tool-window", uiWait)
	app.WaitFor("id:find-tool-window >> role:tab end", uiWait)
	app.WaitFor("id:find-tool-window >> text:pkg/note.txt:2", uiWait)
	app.Press("id:find-tool.rerun")
	app.WaitFor("id:find-tool-window >> text:pkg/note.txt:2", uiWait)
	app.Press("id:find-tool.hide")
	app.WaitUntil(uiWait, func() bool { return !app.Exists("id:find-tool-window") && app.Find(input).Focused })
	app.Press("id:find.toggle")
	app.WaitFor("id:find-tool-window >> text:pkg/note.txt:2", uiWait)
	app.Press("id:find-tool.close")
	app.WaitForGone("id:find-tool-window", uiWait)
	app.WaitForGone("id:find.toggle", uiWait)
}

func TestFindExportsEditorMatches(t *testing.T) {
	app, _, _ := editorFixture(t)
	app.Key("mod+f")
	app.WaitFor("id:editor-find.find", uiWait)
	app.Type("id:editor-find.find", "原文")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:editor-find.count").Text == "1/1" })
	app.Key("alt+f7")
	app.WaitFor("id:find-tool-window >> role:tab 原文", uiWait)
	app.WaitFor("id:find-tool-window >> text:pkg/note.txt:1", uiWait)
}

func waitSearchCount(app *nsgotest.App, want string) {
	app.Advance(200 * time.Millisecond)
	app.WaitUntil(uiWait, func() bool { return app.Find("id:project-find.count").Text == want })
}

func writeSearchFixture(t *testing.T, root, filename, text string) {
	t.Helper()
	abs := filepath.Join(root, filepath.FromSlash(filename))
	if err := os.MkdirAll(filepath.Dir(abs), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(abs, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}
