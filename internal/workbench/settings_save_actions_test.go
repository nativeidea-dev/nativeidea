package workbench

import (
	"encoding/json"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
)

func TestSaveActionPreferencesReadLegacyReformatSettings(t *testing.T) {
	var preferences saveActionPreferences
	err := json.Unmarshal([]byte(`{"ReformatGo":true,"OrganizeImports":true,"Projects":{"legacy":{"ReformatGo":false,"Cleanup":true}}}`), &preferences)
	if err != nil {
		t.Fatal(err)
	}
	if !preferences.Reformat || !preferences.OrganizeImports || preferences.values("legacy") != (saveActionValues{Cleanup: true}) {
		t.Fatalf("legacy preferences decoded as %#v", preferences)
	}

	var editorGeneral editorGeneralPreferences
	err = json.Unmarshal([]byte(`{"ReformatGo":true,"SoftWrap":true}`), &editorGeneral)
	if err != nil {
		t.Fatal(err)
	}
	if !editorGeneral.ReformatOnSave || !editorGeneral.SoftWrap {
		t.Fatalf("legacy editor preferences decoded as %#v", editorGeneral)
	}
	if reformat, exists := (editorGeneralOverrides{"ReformatGo": json.RawMessage("true")}).legacyReformatOnSave(); !exists || !reformat {
		t.Fatal("legacy project reformat preference was not migrated")
	}
	if reformat, exists := (editorGeneralOverrides{"ReformatOnSave": json.RawMessage("false")}).legacyReformatOnSave(); !exists || reformat {
		t.Fatal("language-neutral project reformat preference was not read")
	}
}

func TestSaveActionProjectValuesAndScope(t *testing.T) {
	preferences := saveActionPreferences{Reformat: true}
	preferences.setValues("/project", true, saveActionValues{})
	if got := preferences.values("/project"); got != (saveActionValues{}) {
		t.Fatalf("project action values = %#v", got)
	}
	if got := preferences.valuesForScope("/project", false); got != (saveActionValues{Reformat: true}) {
		t.Fatalf("global action values = %#v", got)
	}
	if !saveActionPreferencesEqual(preferences, saveActionPreferences{Reformat: true, Projects: map[string]saveActionValues{"/project": {}}}) {
		t.Fatal("persisted project action value was not retained")
	}
}

func TestSaveActionsSettingsLayoutAndLifecycle(t *testing.T) {
	app := startWelcomeFixture(t, nil)
	settings := openSettingsPage(t, app, "Actions on Save")
	table := "id:settings.saveActions.table"
	if got := len(settings.Query(table + " >> role:row")); got != 5 {
		t.Fatalf("Actions on Save table has %d rows, want a header and four actions", got)
	}
	format := "id:settings.saveActions.row.reformat"
	imports := "id:settings.saveActions.row.imports"
	cleanup := "id:settings.saveActions.row.cleanup"
	rearrange := "id:settings.saveActions.row.rearrange"
	for _, id := range []string{format, imports, cleanup, rearrange} {
		if got := len(settings.Query(id + " >> role:cell")); got != 2 {
			t.Fatalf("%s has %d cells, want 2\n%s", id, got, settings.Dump())
		}
	}
	settings.Press("id:settings.saveActions.reformat")
	if !settings.Exists(format + " >> role:cell >> text:Save or Save All") {
		t.Fatal("enabled action did not show its save trigger")
	}
	if settings.Exists(imports + " >> role:cell >> text:Save or Save All") {
		t.Fatal("disabled action showed a save trigger")
	}
	settings.Press("id:settings.saveActions.editorGeneral")
	if !settings.Find("id:settings.editorGeneral.reformat").Props.Checked {
		t.Fatal("Editor General did not reflect the staged Actions on Save setting")
	}
	settings.Press("id:settings.back")
	if !settings.Find("id:settings.saveActions.reformat").Props.Checked {
		t.Fatal("returning from Editor General lost the staged save action")
	}

	for _, width := range []core.Points{1120, 520} {
		settings.Resize(width, 740)
		header := settings.Find(table + " >> role:columnheader " + `"Activated on"`).Bounds()
		for _, id := range []string{format, imports, cleanup} {
			cell := settings.Find(id + " >> role:cell >> nth=1").Bounds()
			if delta := cell.Origin.X - header.Origin.X; delta < -1 || delta > 1 || cell.Size.Width != header.Size.Width {
				t.Fatalf("%s activation column is misaligned at width %v: header=%v cell=%v", id, width, header, cell)
			}
		}
		note := settings.Find("id:settings.saveActions.note").Bounds()
		if note.Origin.X+note.Size.Width > settings.Find("id:settings.saveActions").Bounds().Origin.X+settings.Find("id:settings.saveActions").Bounds().Size.Width {
			t.Fatalf("Actions on Save note overflows the page at width %v: %v", width, note)
		}
		page := settings.Find("id:settings.saveActions").Bounds()
		for _, id := range []string{"id:settings.saveActions.note >> nth=0", "id:settings.saveActions.editorGeneral"} {
			bounds := settings.Find(id).Bounds()
			if bounds.Origin.X < page.Origin.X-1 || bounds.Origin.X+bounds.Size.Width > page.Origin.X+page.Size.Width+1 {
				t.Fatalf("%s overflows the Actions on Save page at width %v: page=%v child=%v", id, width, page, bounds)
			}
		}
		if !settings.Exists("id:settings.saveActions.editorGeneral") {
			t.Fatal("the Editor › General link is missing")
		}
	}
	settings.Press("id:settings.apply")
	if !settings.Find("id:settings.apply").Props.Disabled {
		t.Fatal("Apply left the Actions on Save preferences pending")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	settings = openSettingsPage(t, app, "Actions on Save")
	if !settings.Find("id:settings.saveActions.reformat").Props.Checked {
		t.Fatal("Apply did not persist the reformat setting")
	}
	settings.Press("id:settings.saveActions.cleanup")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	settings = openSettingsPage(t, app, "Actions on Save")
	if settings.Find("id:settings.saveActions.cleanup").Props.Checked {
		t.Fatal("Cancel persisted the staged cleanup setting")
	}
	settings.Press("id:settings.saveActions.cleanup")
	settings.Press("id:settings.reset")
	if settings.Find("id:settings.saveActions.cleanup").Props.Checked {
		t.Fatal("Reset did not restore the applied Actions on Save preferences")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func TestSaveActionsSettingsGlobalAndProjectScopes(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "main.go", "package fixture\n")
	app := startLocalProject(t, root)
	settings := openSettingsPage(t, app, "Actions on Save")
	const (
		global   = "id:settings.saveActions.global"
		project  = "id:settings.saveActions.project"
		reformat = "id:settings.saveActions.reformat"
	)
	if !settings.Find(project).Props.Checked || settings.Find(reformat).Props.Checked {
		t.Fatal("Actions on Save did not open in project scope with the inherited default")
	}
	initialApplyDisabled := settings.Find("id:settings.apply").Props.Disabled
	initialResetVisible := settings.Exists("id:settings.reset")
	settings.Press(global)
	if !settings.Find(global).Props.Checked || settings.Find("id:settings.apply").Props.Disabled != initialApplyDisabled || settings.Exists("id:settings.reset") != initialResetVisible {
		t.Fatalf("switching to global scope changed the draft or failed to update the selected scope: global=%v applyDisabled=%v reset=%v\n%s",
			settings.Find(global).Props.Checked, settings.Find("id:settings.apply").Props.Disabled, settings.Exists("id:settings.reset"), settings.Dump())
	}
	settings.Press(reformat)
	settings.Press(project)
	if !settings.Find(reformat).Props.Checked {
		t.Fatal("project scope did not reflect its inherited global value")
	}
	settings.Press(reformat)
	settings.Press(global)
	if !settings.Find(reformat).Props.Checked {
		t.Fatal("changing project scope overwrote the global reformat preference")
	}
	settings.Press(project)
	if settings.Find(reformat).Props.Checked {
		t.Fatal("the project-specific reformat preference did not update when switching scopes")
	}
	settings.Press("id:settings.apply")
	if !settings.Find("id:settings.apply").Props.Disabled {
		t.Fatal("Apply left the project-scoped preference pending")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	settings = openSettingsPage(t, app, "Actions on Save")
	if settings.Find(reformat).Props.Checked {
		t.Fatal("the applied project-scoped preference was not persisted")
	}
	settings.Press(global)
	if !settings.Find(reformat).Props.Checked {
		t.Fatal("the global preference was not preserved independently of the project override")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}
