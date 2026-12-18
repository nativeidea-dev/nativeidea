package workbench

import (
	"slices"
	"testing"
)

func TestKeymapProfileDefaultsAndCrossPlatformSelection(t *testing.T) {
	tests := []struct {
		name, stored string
		macOS        bool
		want         string
	}{
		{name: "default macOS", macOS: true, want: keymapIntelliJMacOS},
		{name: "default Windows", want: keymapIntelliJWindows},
		{name: "selected macOS", stored: keymapVSCodeMacOS, macOS: true, want: keymapVSCodeMacOS},
		{name: "select macOS on Windows", stored: keymapVSCodeMacOS, want: keymapVSCodeMacOS},
		{name: "select Windows on macOS", stored: keymapEclipseWindows, macOS: true, want: keymapEclipseWindows},
		{name: "unknown profile falls back", stored: "unknown", macOS: true, want: keymapIntelliJMacOS},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := selectedKeymapProfile(map[string]string{keymapProfileSetting: test.stored}, test.macOS)
			if got != test.want {
				t.Fatalf("selected profile = %q, want %q", got, test.want)
			}
		})
	}
}

func TestKeymapProfileShortcuts(t *testing.T) {
	tests := []struct {
		profile, action string
		want            []string
	}{
		{profile: keymapIntelliJMacOS, action: "find.inPath", want: []string{"meta+shift+f"}},
		{profile: keymapIntelliJWindows, action: "find.inPath", want: []string{"ctrl+shift+f"}},
		{profile: keymapVSCodeMacOS, action: "find.inPath", want: []string{"meta+shift+f"}},
		{profile: keymapVSCodeWindows, action: "find.inPath", want: []string{"ctrl+shift+f"}},
		{profile: keymapEclipseMacOS, action: "find.inPath", want: []string{"ctrl+h"}},
		{profile: keymapEclipseWindows, action: "find.inPath", want: []string{"ctrl+h"}},
		{profile: keymapIntelliJMacOS, action: "view.zoomIn", want: []string{"ctrl+alt+="}},
		{profile: keymapVSCodeMacOS, action: "navigate.findAction", want: []string{"meta+shift+p", "f1"}},
	}
	for _, test := range tests {
		t.Run(test.profile+"/"+test.action, func(t *testing.T) {
			got, found := keymapProfileShortcuts(test.profile, test.action)
			if !found || !slices.Equal(got, test.want) {
				t.Fatalf("profile shortcut = %v, found=%t, want %v", got, found, test.want)
			}
		})
	}
	if _, found := keymapProfileShortcuts(keymapVSCodeMacOS, "navigate.searchEverywhere"); !found {
		t.Fatal("explicitly unbound preset action was not distinguished from an unknown action")
	}
	if _, found := keymapProfileShortcuts(keymapVSCodeMacOS, "nativeidea.unmapped"); found {
		t.Fatal("unknown action unexpectedly has a preset binding")
	}
}

func TestKeymapActionOverrideTakesPrecedenceOverPreset(t *testing.T) {
	action := workbenchAction{id: "find.inPath", shortcut: "mod+shift+f"}
	profile := map[string]string{keymapProfileSetting: keymapVSCodeMacOS}
	if got := action.shortcuts(profile, true); !slices.Equal(got, []string{"meta+shift+f"}) {
		t.Fatalf("preset shortcut = %v", got)
	}
	profile[action.id] = "f7"
	if got := action.shortcuts(profile, true); !slices.Equal(got, []string{"f7"}) {
		t.Fatalf("custom shortcut = %v, want [f7]", got)
	}
	profile[action.id] = ""
	if got := action.shortcuts(profile, true); len(got) != 0 {
		t.Fatalf("removed shortcut = %v, want none", got)
	}
}

func TestKeymapCustomProfileLifecycle(t *testing.T) {
	settings := map[string]string{
		keymapProfileSetting: keymapVSCodeMacOS,
		"find.inPath":        "f8",
	}
	duplicated, id := duplicateKeymapProfile(settings, true, "Daily Use")
	if got := selectedKeymapProfile(duplicated, true); got != id {
		t.Fatalf("selected profile after duplicate = %q, want %q", got, id)
	}
	custom := keymapCustomProfiles(duplicated)[id]
	if custom.Name != "Daily Use" || custom.Parent != keymapVSCodeMacOS || !slices.Equal(custom.Overrides["find.inPath"], []string{"f8"}) {
		t.Fatalf("duplicated profile = %#v", custom)
	}
	action := workbenchAction{id: "find.inPath", shortcut: "mod+shift+f"}
	if got := action.shortcuts(duplicated, true); !slices.Equal(got, []string{"f8"}) {
		t.Fatalf("duplicated shortcut = %v, want [f8]", got)
	}

	edited := updateKeymapOverride(duplicated, id, "find.inPath", []string{"f9"}, false)
	if got := action.shortcuts(edited, true); !slices.Equal(got, []string{"f9"}) {
		t.Fatalf("custom shortcut after edit = %v, want [f9]", got)
	}
	reset := updateKeymapOverride(edited, id, "find.inPath", nil, true)
	if got := action.shortcuts(reset, true); !slices.Equal(got, []string{"meta+shift+f"}) {
		t.Fatalf("custom shortcut after reset = %v, want parent shortcut", got)
	}

	renamed := renameKeymapProfile(reset, id, "Daily")
	if got := keymapCustomProfiles(renamed)[id].Name; got != "Daily" {
		t.Fatalf("renamed profile = %q", got)
	}
	deleted := deleteKeymapProfile(renamed, id, true)
	if got := selectedKeymapProfile(deleted, true); got != keymapVSCodeMacOS {
		t.Fatalf("selected profile after delete = %q, want %q", got, keymapVSCodeMacOS)
	}
	if _, exists := keymapCustomProfiles(deleted)[id]; exists {
		t.Fatal("deleted keymap remains in the custom profile list")
	}
}

func TestKeymapCustomProfileNamesAndReset(t *testing.T) {
	profiles := map[string]keymapCustomProfile{
		"custom.work": {Name: "Work", Parent: keymapIntelliJMacOS, Overrides: map[string][]string{"find.inPath": {"f7"}}},
	}
	if !keymapCustomNameExists(" Work ", profiles, "", []string{"macOS"}) ||
		keymapCustomNameExists("work", profiles, "", []string{"macOS"}) {
		t.Fatal("custom profile name comparison should trim whitespace and respect case")
	}
	if keymapCustomNameExists("Work", profiles, "custom.work", []string{"macOS"}) {
		t.Fatal("renaming a keymap to its current name was rejected")
	}
	if !keymapCustomNameExists("macOS", profiles, "custom.work", []string{"macOS"}) {
		t.Fatal("custom profile reused a built-in keymap name")
	}

	settings := map[string]string{}
	storeKeymapCustomProfiles(settings, profiles)
	settings[keymapProfileSetting] = "custom.work"
	reset := resetKeymapProfile(settings, true)
	custom := keymapCustomProfiles(reset)["custom.work"]
	if len(custom.Overrides) != 0 || selectedKeymapProfile(reset, true) != "custom.work" {
		t.Fatalf("restored custom keymap = %#v, selected %q", custom, selectedKeymapProfile(reset, true))
	}
}

func TestKeymapProfileRebasesBundledOverrides(t *testing.T) {
	actions := actionCatalog{{id: "find.inPath"}, {id: "navigate.gotoFile"}}
	current := map[string]string{"find.inPath": "ctrl+shift+f", "navigate.gotoFile": "f9"}
	custom, id := duplicateKeymapProfile(current, true, "Work")
	current = switchKeymapProfile(custom, keymapIntelliJMacOS, actions, true)
	next := switchKeymapProfile(current, keymapIntelliJWindows, actions, true)
	if _, exists := next["find.inPath"]; exists {
		t.Fatalf("rebasing kept an override identical to the new preset: %v", next)
	}
	if next["navigate.gotoFile"] != "f9" {
		t.Fatal("rebasing lost an override")
	}
	custom = switchKeymapProfile(next, id, actions, true)
	if got := actions[0].shortcuts(custom, true); !slices.Equal(got, []string{"ctrl+shift+f"}) {
		t.Fatalf("rebasing changed the independent custom scheme: %v", got)
	}
}

func TestKeymapCustomProfilesLoadLegacyAndMultipleBindings(t *testing.T) {
	settings := map[string]string{keymapCustomProfilesSetting: `{"custom.work":{"name":"Work","parent":"vscode-macos","overrides":{"find.inPath":"f7","find.replaceInPath":["f8","shift+f8"],"find.inFile":""}}}`}
	profiles := keymapCustomProfiles(settings)
	if !slices.Equal(profiles["custom.work"].Overrides["find.inPath"], []string{"f7"}) {
		t.Fatalf("legacy shortcut was not migrated: %#v", profiles["custom.work"].Overrides)
	}
	if !slices.Equal(profiles["custom.work"].Overrides["find.replaceInPath"], []string{"f8", "shift+f8"}) {
		t.Fatalf("multiple shortcuts were not loaded: %#v", profiles["custom.work"].Overrides)
	}
	if len(profiles["custom.work"].Overrides["find.inFile"]) != 0 {
		t.Fatalf("legacy empty override should unbind its action: %#v", profiles["custom.work"].Overrides)
	}
}
