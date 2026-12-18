package workbench

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestParseIdeaKeymap(t *testing.T) {
	const source = `<?xml version="1.0" encoding="UTF-8"?>
<keymap name="My Mac Keys" parent="Mac OS X 10.5+">
  <action id="FindInPath"><keyboard-shortcut first-keystroke="ctrl pressed F"/><keyboard-shortcut first-keystroke="meta shift F"/><keyboard-shortcut first-keystroke="ctrl F"/></action>
  <action id="GotoFile"><keyboard-shortcut first-keystroke="shift meta O"/></action>
  <action id="ReformatCode">
    <keyboard-shortcut first-keystroke="meta alt L" second-keystroke="meta alt R"/>
    <mouse-shortcut keystroke="alt button1"/>
    <mouse-shortcut keystroke="meta button143"/>
    <mouse-shortcut keystroke="button3"/>
  </action>
  <action id="UnavailableIdeaAction"><keyboard-shortcut first-keystroke="F4"/></action>
</keymap>`
	available := map[string]struct{}{
		"find.inPath":       {},
		"navigate.gotoFile": {},
		"code.reformat":     {},
	}
	got, err := parseIdeaKeymap([]byte(source), available, true)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "My Mac Keys" || got.Parent != keymapIntelliJMacOS || got.Applied != 3 || got.Skipped != 1 {
		t.Fatalf("parsed keymap metadata = %#v", got)
	}
	if !slices.Equal(got.Overrides["find.inPath"], []string{"ctrl+f", "shift+meta+f"}) {
		t.Fatalf("parsed keymap overrides = %#v", got.Overrides)
	}
	if _, exists := got.Overrides["navigate.gotoFile"]; exists {
		t.Fatal("a binding already supplied by the parent was kept as an override")
	}
	if !slices.Equal(got.Overrides["code.reformat"], []string{"alt+meta+l alt+meta+r", "alt+button1", "meta+wheelup"}) {
		t.Fatalf("imported keyboard and mouse shortcuts = %v", got.Overrides["code.reformat"])
	}
	if !slices.Equal(got.UnknownActions, []string{"UnavailableIdeaAction"}) {
		t.Fatalf("unknown actions = %v", got.UnknownActions)
	}
}

func TestParseIdeaKeymapRebasesParentAndRejectsInvalidInput(t *testing.T) {
	for _, test := range []struct {
		parent string
		macOS  bool
		want   string
	}{
		{parent: "VS Code", macOS: true, want: keymapVSCodeWindows},
		{parent: "Eclipse (Mac OS X)", want: keymapEclipseMacOS},
		{parent: "$default", macOS: true, want: keymapIntelliJWindows},
	} {
		profile := ideaKeymapParent(test.parent, test.macOS)
		if profile != test.want {
			t.Errorf("parent %q on macOS=%t maps to %q, want %q", test.parent, test.macOS, profile, test.want)
		}
	}
	for _, input := range []string{"", "<not-a-keymap/>", "<keymap><action"} {
		if _, err := parseIdeaKeymap([]byte(input), nil, true); err == nil {
			t.Errorf("invalid XML %q was accepted", input)
		}
	}
}

func TestImportIdeaKeymapKeepsExistingSchemesOnNameCollision(t *testing.T) {
	settings := map[string]string{}
	profiles := map[string]keymapCustomProfile{
		"custom.work": {Name: "Work", Parent: keymapIntelliJMacOS, Overrides: map[string][]string{"find.inPath": {"f7"}}},
	}
	storeKeymapCustomProfiles(settings, profiles)
	settings[keymapProfileSetting] = "custom.work"
	imported := importedIdeaKeymap{Name: "Work", Parent: keymapVSCodeMacOS, Overrides: map[string][]string{"find.inPath": {"f8", "shift+f8"}}}
	next, id, name := importedKeymapProfile(settings, imported, []string{"macOS"})
	if id == "custom.work" || name != "Work copy" {
		t.Fatalf("imported copy: id=%q name=%q", id, name)
	}
	if got := keymapCustomProfiles(next)["custom.work"]; !slices.Equal(got.Overrides["find.inPath"], []string{"f7"}) {
		t.Fatalf("existing keymap = %#v", got)
	}
	if got := keymapCustomProfiles(next)[id]; got.Parent != keymapVSCodeMacOS || !slices.Equal(got.Overrides["find.inPath"], []string{"f8", "shift+f8"}) {
		t.Fatalf("imported keymap = %#v", got)
	}

	imported.Name = "macOS"
	next, id, name = importedKeymapProfile(settings, imported, []string{"macOS"})
	if name != "macOS copy" || id != "custom.macoscopy" {
		t.Fatalf("built-in name import = name %q, id %q", name, id)
	}
	if selectedKeymapProfile(next, true) != id {
		t.Fatalf("import did not select the new keymap")
	}
}

func TestExportIdeaKeymapJSON(t *testing.T) {
	actions := actionCatalog{
		{id: "find.inPath", shortcut: "mod+shift+f"},
		{id: "navigate.gotoFile", shortcut: "mod+shift+o"},
	}
	settings := map[string]string{keymapProfileSetting: "custom.work"}
	profiles := map[string]keymapCustomProfile{
		"custom.work": {Name: "Work", Parent: keymapVSCodeMacOS, Overrides: map[string][]string{"find.inPath": {"ctrl+h", "alt+h", "meta+wheelup"}}},
	}
	storeKeymapCustomProfiles(settings, profiles)
	data, err := exportIdeaKeymapJSON("Work", keymapVSCodeMacOS, actions, settings, profiles, true)
	if err != nil {
		t.Fatal(err)
	}
	var got exportedIdeaKeymap
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if got.Name != "Work" || got.BasedOn != keymapVSCodeMacOS || !slices.Equal(got.Actions["find.inPath"], []string{"Ctrl+H", "Alt+H", "Meta+WheelUp"}) {
		t.Fatalf("exported keymap = %#v", got)
	}
	if !slices.Equal(got.Actions["navigate.gotoFile"], []string{"Meta+P"}) {
		t.Fatalf("export omitted inherited bindings: %#v", got.Actions)
	}
	if got := keymapExportFilename(`../bad:name?.json`); got != ".._bad_name_.json.json" {
		t.Fatalf("export filename = %q", got)
	}
}
