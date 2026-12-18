package workbench

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestLocateDuplicatesUsesDraftsAndOpensFragments(t *testing.T) {
	const source = "package main\n\nfunc total(a int) int {\n\tresult := a * 2\n\tfor index := 0; index < 4; index++ {\n\t\tresult += index * a\n\t}\n\treturn result\n}\n"
	const renamed = "package main\n\nfunc subtotal(value int) int {\n\tsum := value * 9\n\tfor counter := 0; counter < 3; counter++ {\n\t\tsum += counter * value\n\t}\n\treturn sum\n}\n"
	app, root := executionPanelFixture(t, "DuplicateSamples", "en", source)
	writeSearchFixture(t, root, "copy.go", "package main\n")
	writeSearchFixture(t, root, ".gitignore", "ignored.go\n")
	writeSearchFixture(t, root, "ignored.go", source)
	app.Key("mod+shift+o")
	app.WaitFor(actionQuery, uiWait)
	app.Type(actionQuery, "copy.go")
	app.WaitFor("role:option copy.go", uiWait)
	app.Key("Enter")
	const input = "label:Code editor"
	app.WaitUntil(uiWait, func() bool { return app.Find(input).Focused })
	app.Key("mod+a")
	app.Commit(input, renamed)
	app.WaitFor("id:editor-text >> text:func subtotal", uiWait)

	app.ChooseMenu("Code", "Analyze Code", "Locate Duplicates…")
	app.WaitFor("id:duplicates-dialog", uiWait)
	takeExecutionScreenshot(t, app, "locate-duplicates-dialog")
	app.Clear("id:duplicates.minimum")
	app.Type("id:duplicates.minimum", "9")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:duplicates.analyze").Props.Disabled })
	app.Clear("id:duplicates.minimum")
	app.Type("id:duplicates.minimum", "30")
	app.Press("id:duplicates.analyze")
	app.WaitForGone("id:duplicates-dialog", uiWait)
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:duplicates.status") && strings.Contains(app.Find("id:duplicates.status").Text, "duplicate groups in 2 files")
	})
	app.WaitFor("id:duplicates.preview.0 >> text:func subtotal", uiWait)
	app.WaitFor("id:duplicates.preview.1 >> text:func total", uiWait)
	app.Press("id:duplicates.expand.0")
	app.WaitFor("id:duplicates.groups >> text:main.go:1", uiWait)
	takeExecutionScreenshot(t, app, "duplicates-results")
	app.Press("id:duplicates.open.1")
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("role:tab main.go") && app.Find("role:tab main.go").Props.Selected && app.Find(input).Focused
	})
	app.Press("id:duplicates.rerun")
	app.WaitFor("id:duplicates.preview.0 >> text:func subtotal", uiWait)
	diskEquals(t, filepath.Join(root, "copy.go"), "package main\n")
}
