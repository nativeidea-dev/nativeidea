package workbench

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestSettingsImportAndExportIdeaKeymap(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("uses selected files and a save destination from the headless host")
	}
	inputPath := filepath.Join(t.TempDir(), "My Keys.xml")
	const xml = `<?xml version="1.0"?>
<keymap name="Imported Keys" parent="Mac OS X 10.5+">
  <action id="FindInPath"><keyboard-shortcut first-keystroke="ctrl shift F"/></action>
</keymap>`
	if err := os.WriteFile(inputPath, []byte(xml), 0600); err != nil {
		t.Fatal(err)
	}

	app := startWelcomeFixture(t, nil)
	open := func() *nsgotest.Surface {
		t.Helper()
		app.Press("id:welcome.customize")
		app.Press("id:welcome.configureKeymap")
		return app.Surface("id:settings.window")
	}
	app.PickFiles = func(nsgotest.FilePick) []core.File { return []core.File{{Path: inputPath}} }
	settings := open()
	settings.Press("id:settings.keymap.schemeMenu")
	settings.Press(`role:menuitem "Import IntelliJ IDEA Keymap…"`)
	settings.WaitFor(`id:settings.keymap.importResult >> text:1 actions`, uiWait)
	settings.Press("id:settings.keymap.importOk")
	settings.WaitFor(`id:settings.keymap.profile >> text:"Imported Keys"`, uiWait)
	settings.Type("id:settings.keymap.search", "Find in Files")
	settings.WaitFor(`id:settings.keymap.actions >> role:treeitem "Find in Files…"`, uiWait)
	if got := settingsKeymapShortcuts(settings); got != "⌃ ⇧ F" {
		t.Fatalf("imported Find in Files shortcut = %q, want ⌃ ⇧ F", got)
	}
	settings.Press("id:settings.apply")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	settings = openSettingsPage(t, app, "Keymap")
	settings.WaitFor(`id:settings.keymap.profile >> text:"Imported Keys"`, uiWait)
	settings.Clear("id:settings.keymap.search")
	settings.Type("id:settings.keymap.search", "Find in Files")
	if got := settingsKeymapShortcuts(settings); got != "⌃ ⇧ F" {
		t.Fatalf("imported shortcut after reopening Settings = %q", got)
	}

	outputPath := filepath.Join(t.TempDir(), "exported keymap.json")
	app.SaveFile = func(nsgotest.FileSave) string { return outputPath }
	settings.Press("id:settings.keymap.schemeMenu")
	settings.Press(`role:menuitem "Export Keymap as JSON…"`)
	settings.WaitFor(`id:settings.keymap.exportNotification >> text:"Keymap exported"`, uiWait)
	encoded, err := os.ReadFile(outputPath)
	if err != nil {
		t.Fatal(err)
	}
	var exported exportedIdeaKeymap
	if err := json.Unmarshal(encoded, &exported); err != nil {
		t.Fatal(err)
	}
	if exported.Name != "Imported Keys" || exported.BasedOn != keymapIntelliJMacOS || !slices.Equal(exported.Actions["find.inPath"], []string{"Ctrl+Shift+F"}) {
		t.Fatalf("exported keymap = %#v", exported)
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}
