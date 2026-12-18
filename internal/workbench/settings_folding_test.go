package workbench

import "testing"

func TestSettingsCodeFolding(t *testing.T) {
	root := t.TempDir()
	const source = `// Example editor fixture.
// More information about the package.
package main

import (
	"fmt"
	"errors"
)

// evaluate is a sample function.
// Its description continues here.
func evaluate(err error, mode int) error {
	if err != nil {
		return fmt.Errorf("guard: %w", err)
	}
	switch mode {
	case 1:
		return errors.New("case")
	}
	return nil
}
`
	writeSearchFixture(t, root, "first.go", source)
	writeSearchFixture(t, root, "second.go", source)
	app := startLocalProject(t, root)
	const first = "id:folder-entries >> text:first.go"
	const second = "id:folder-entries >> text:second.go"
	const sourceView = "id:editor-text"
	const page = "id:settings.folding"
	const fileHeader = sourceView + " >> text:More information"
	const imports = sourceView + ` >> text:/^\s*"fmt"$/`
	const docs = sourceView + " >> text:Its description continues here."
	const block = sourceView + " >> text:guard:"
	const caseClause = sourceView + ` >> text:errors.New("case")`

	app.DoublePress(first)
	app.WaitFor(sourceView+" >> text:package main", uiWait)
	app.WaitFor(sourceView+" >> text:import ( ⋯", uiWait)
	app.WaitForGone(fileHeader, uiWait)
	app.WaitForGone(imports, uiWait)
	app.WaitForGone(block, uiWait)
	app.WaitForGone(caseClause, uiWait)
	app.Find(docs)
	settings := openSettingsPage(t, app, "Code Folding")
	settings.Find(page + ".visibility >> text:On hover")
	settings.Press(page + ".outline")
	if !settings.Find(page + ".visibility").Props.Disabled {
		t.Fatal("the visibility picker was enabled with the outline hidden")
	}
	settings.Press(page + ".imports")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	settings = openSettingsPage(t, app, "Code Folding")
	if !settings.Find(page+".imports").Props.Checked || !settings.Find(page+".outline").Props.Checked {
		t.Fatal("Cancel saved an outline or fold preference")
	}
	settings.Press(page + ".visibility")
	settings.Press("role:option Always")
	settings.Press(page + ".header")
	settings.Press(page + ".imports")
	settings.Press(page + ".goShortBlocks")
	settings.Press(page + ".comments")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.DoublePress(second)
	app.WaitFor("role:tab second.go", uiWait)
	app.WaitFor(sourceView+" >> text:evaluate is a sample function. ⋯", uiWait)
	app.WaitForGone(docs, uiWait)
	app.Find(fileHeader)
	app.Find(imports)
	app.Find(block)
	app.Find(caseClause)
	settings = openSettingsPage(t, app, "Code Folding")
	settings.Find(page + ".visibility >> text:Always")
	if !settings.Find(page+".comments").Props.Checked || settings.Find(page+".goShortBlocks").Props.Checked {
		t.Fatal("reopening Settings lost the fold preferences")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}
