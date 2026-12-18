package workbench

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReplaceInFilesConfirmsAndPreservesDraft(t *testing.T) {
	app, path, input := editorFixture(t)
	root := filepath.Dir(filepath.Dir(path))
	writeSearchFixture(t, root, "pkg/service.go", "package service\n// needle on disk\n")
	service := filepath.Join(root, "pkg", "service.go")
	app.Compose(input, "prefix")
	app.Commit(input, "needle in draft ")
	app.WaitFor("id:document-editor >> text:needle in draft 原文😀", uiWait)

	app.Key("mod+shift+r")
	app.WaitUntil(uiWait, func() bool { return app.Exists(projectFindQuery) && app.Find(projectFindQuery).Focused })
	app.Type(projectFindQuery, "needle")
	app.Type("id:project-find.replacement", "updated")
	waitSearchCount(app, "2 results in 2 files")
	app.Press("role:checkbox Preview")
	app.WaitFor("id:find-replacement-preview", uiWait)
	app.Press("id:project-find.replace-all")
	app.WaitFor("id:replace-confirmation", uiWait)
	app.WaitFor("id:replace-confirmation >> role:region \"Text to find\" >> text:needle", uiWait)
	app.WaitFor("id:replace-confirmation >> role:region \"Replace with\" >> text:updated", uiWait)
	app.Press("id:replace-confirmation.cancel")
	app.WaitForGone("id:replace-confirmation", uiWait)
	diskEquals(t, service, "package service\n// needle on disk\n")

	app.Press("id:project-find.replace-all")
	app.WaitFor("id:replace-confirmation.apply", uiWait)
	app.Press("id:replace-confirmation.apply")
	app.WaitForGone(projectFindQuery, uiWait)
	diskEquals(t, service, "package service\n// updated on disk\n")
	diskEquals(t, path, "\uFEFF原文😀\r\nend")
	app.WaitFor("id:document-editor >> text:updated in draft 原文😀", uiWait)
	app.Focus(input)
	app.Key("mod+z")
	app.WaitFor("id:document-editor >> text:needle in draft 原文😀", uiWait)
}

func TestReplaceInFindWindowSkipsExcludedAndStaleTargets(t *testing.T) {
	app, path, _ := editorFixture(t)
	root := filepath.Dir(filepath.Dir(path))
	const before = "package other\n// one needle\n// two needle\n"
	other := filepath.Join(root, "pkg", "other.go")
	writeSearchFixture(t, root, "pkg/other.go", before)
	app.ChooseMenu("Edit", "Find", "Replace in Files…")
	app.WaitUntil(uiWait, func() bool { return app.Exists(projectFindQuery) && app.Find(projectFindQuery).Focused })
	app.Type(projectFindQuery, "needle")
	app.Type("id:project-find.replacement", "found")
	waitSearchCount(app, "2 results in 1 files")
	one := "id:find-matches >> role:option \"// one needle other.go:2\" >> id:find-match-line"
	app.WaitFor(one, uiWait)
	app.RightClick(one)
	chooseWorkbenchMenu(app, "Exclude")
	app.Press("id:project-find.export")
	app.WaitForGone(projectFindQuery, uiWait)

	const selected = "id:find-tool-window >> role:option \"// two needle other.go:3\""
	app.WaitFor(selected, uiWait)
	app.Press(selected)
	// An external edit between the search and the write invalidates the reviewed positions.
	const changed = "package other\n// one needle\n// two needle!\n"
	if err := os.WriteFile(other, []byte(changed), 0600); err != nil {
		t.Fatal(err)
	}
	app.Press("id:find-tool.replace-selected")
	app.WaitUntil(uiWait, func() bool {
		return !app.Find("id:find-tool.replace-status").Props.Disabled &&
			app.Find("id:find-tool.replace-status").Text != "" &&
			!app.Exists("id:find-tool.replace-stop")
	})
	diskEquals(t, other, changed)
	app.WaitFor("id:find-tool-window >> role:option \"// two needle! other.go:3\"", uiWait)
	app.RightClick(one)
	chooseWorkbenchMenu(app, "Exclude")
	app.Press("id:find-tool.replace-all")
	app.WaitUntil(uiWait, func() bool {
		bytes, err := os.ReadFile(other)
		return err == nil && string(bytes) == "package other\n// one needle\n// two found!\n"
	})
	diskEquals(t, path, "\uFEFF原文😀\r\nend")
}
