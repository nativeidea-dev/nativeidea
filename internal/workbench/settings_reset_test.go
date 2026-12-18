package workbench

import "testing"

func TestSettingsResetDiscardsOnlyTheCurrentPage(t *testing.T) {
	app, _, _ := editorFixture(t)
	settings := openSettingsPage(t, app, "Auto Import")
	const reset, apply = "id:settings.reset", "id:settings.apply"
	const optimize = "id:settings.autoImport.optimize"
	const completion = "id:settings.completion.automatic"
	changePage := func(title string) {
		settings.Clear("id:settings.search")
		settings.Type("id:settings.search", title)
		settings.Press("id:settings.sections >> role:treeitem " + title)
	}
	settings.Press(optimize)
	settings.WaitFor(reset, uiWait)
	changePage("Code Completion")
	settings.Press(completion)
	settings.Press(reset)
	if !settings.Find(completion).Props.Checked || settings.Find(apply).Props.Disabled {
		t.Fatal("Reset did not restore the current page while preserving another page's changes")
	}
	changePage("Auto Import")
	if !settings.Find(optimize).Props.Checked {
		t.Fatal("the change on Auto Import was discarded")
	}
	settings.Press(apply)
	settings.WaitForGone(reset, uiWait)
	if !settings.Find(apply).Props.Disabled {
		t.Fatal("the applied change was still pending")
	}
}
