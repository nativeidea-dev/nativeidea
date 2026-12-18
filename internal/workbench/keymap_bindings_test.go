package workbench

import (
	"encoding/json"
	"maps"
	"slices"
	"testing"
)

func TestSpacedKeymapBinding(t *testing.T) {
	if got, want := spacedKeymapBinding("⌃⌥⇧", "Q"), "⌃ ⌥ ⇧ Q"; got != want {
		t.Fatalf("spaced modifier label = %q, want %q", got, want)
	}
	if got, want := spacedKeymapBinding("", "F1"), "F1"; got != want {
		t.Fatalf("unmodified key label = %q, want %q", got, want)
	}
}

func TestKeymapAlternativeBindings(t *testing.T) {
	for _, macOS := range []bool{true, false} {
		for _, custom := range []bool{false, true} {
			name := "Windows"
			if macOS {
				name = "macOS"
			}
			if custom {
				name += "/custom"
			}
			t.Run(name, func(t *testing.T) {
				action := workbenchAction{id: "fixture.action", shortcut: "mod+shift+j", otherKeys: []string{"ctrl+alt+k"}}
				settings := map[string]string{}
				if custom {
					settings, _ = duplicateKeymapProfile(settings, macOS, "Work")
				}
				saved := maps.Clone(settings)
				added := action.addKeymapBinding(settings, "ctrl+shift+alt+q", macOS)
				want := []string{"mod+shift+j", "ctrl+alt+k", "ctrl+shift+alt+q"}
				if got := action.shortcuts(added, macOS); !slices.Equal(got, want) {
					t.Fatalf("adding a binding = %v, want %v", got, want)
				}
				alias := "ctrl+shift+j"
				if macOS {
					alias = "shift+meta+j"
				}
				duplicate := action.addKeymapBinding(added, alias, macOS)
				if !maps.Equal(duplicate, added) {
					t.Fatal("adding an equivalent binding changed the keymap")
				}
				encoded, err := json.Marshal(added)
				if err != nil {
					t.Fatal(err)
				}
				var reopened map[string]string
				if err := json.Unmarshal(encoded, &reopened); err != nil {
					t.Fatal(err)
				}
				if got := action.shortcuts(reopened, macOS); !slices.Equal(got, want) {
					t.Fatalf("persisted bindings = %v, want %v", got, want)
				}
				removed := action.removeKeymapBinding(reopened, alias, macOS)
				if got := action.shortcuts(removed, macOS); !slices.Equal(got, want[1:]) {
					t.Fatalf("removing one binding = %v, want %v", got, want[1:])
				}
				removed = action.removeKeymapBinding(removed, "ctrl+alt+k", macOS)
				removed = action.removeKeymapBinding(removed, "ctrl+shift+alt+q", macOS)
				if got := action.shortcuts(removed, macOS); len(got) != 0 {
					t.Fatalf("removing the last binding restored a default: %v", got)
				}
				reset := action.removeKeymapBinding(added, "ctrl+shift+alt+q", macOS)
				if !maps.Equal(reset, saved) {
					t.Fatal("returning to defaults retained an override")
				}
				if !maps.Equal(settings, saved) {
					t.Fatal("editing bindings mutated the saved settings")
				}
				duplicated, _ := duplicateKeymapProfile(added, macOS, "Copy")
				if got := action.shortcuts(duplicated, macOS); !slices.Equal(got, want) {
					t.Fatalf("duplicated bindings = %v, want %v", got, want)
				}
			})
		}
	}
}

func TestKeymapConflictRemovalPreservesAlternativeBindings(t *testing.T) {
	self := workbenchAction{id: "fixture.self"}
	other := workbenchAction{id: "fixture.other", shortcut: "mod+j", otherKeys: []string{"f7"}}
	third := workbenchAction{id: "fixture.third", shortcut: "meta+j", otherKeys: []string{"f8"}}
	actions := actionCatalog{self, other, third}
	for _, custom := range []bool{false, true} {
		settings := map[string]string{}
		if custom {
			settings, _ = duplicateKeymapProfile(settings, true, "Work")
		}
		original := maps.Clone(settings)
		conflicts := actions.keymapConflicts(settings, self.id, "meta+j", true)
		if len(conflicts) != 2 {
			t.Fatalf("conflicts = %v, want both conflicting actions", conflicts)
		}
		transferred := removeKeymapConflicts(settings, conflicts, true)
		transferred = self.addKeymapBinding(transferred, "meta+j", true)
		if got := actions.keymapConflicts(transferred, self.id, "mod+j", true); len(got) != 0 {
			t.Fatalf("conflicts remain after transfer: %v", got)
		}
		if got := other.shortcuts(transferred, true); !slices.Equal(got, []string{"f7"}) {
			t.Fatalf("other action's alternative binding = %v, want [f7]", got)
		}
		if got := third.shortcuts(transferred, true); !slices.Equal(got, []string{"f8"}) {
			t.Fatalf("third action's alternative binding = %v, want [f8]", got)
		}
		if !maps.Equal(settings, original) {
			t.Fatal("conflict removal mutated the saved settings")
		}
	}
}

func TestKeymapResetImportedAlias(t *testing.T) {
	settings, profile := duplicateKeymapProfile(nil, true, "Imported")
	profiles := keymapCustomProfiles(settings)
	custom := profiles[profile]
	custom.Overrides["build.buildProject"] = []string{"f7", "f8"}
	profiles[profile] = custom
	storeKeymapCustomProfiles(settings, profiles)
	reset := updateKeymapOverride(settings, profile, "build.project", nil, true)
	if got := keymapCustomProfiles(reset)[profile].Overrides; len(got) != 0 {
		t.Fatalf("reset left an imported alias override: %#v", got)
	}
}
