package workbench

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestParseIdeaUITheme(t *testing.T) {
	const source = `{
		// JetBrains theme files allow comments.
		"name": "Harbor Dark",
		"dark": true,
		"colors": {
			"panel": "#20252f",
			"primary": "#6688cc"
		},
		"ui": {
			"Panel": {"background": "panel"},
			"Button": {"default": {"startBackground": "primary"}},
			"Editor": {"background": "#161b22", "foreground": "#dce5f0"}
		}
	}`
	theme, applied, err := parseIdeaUITheme([]byte(source), "fallback")
	if err != nil {
		t.Fatal(err)
	}
	if theme.Name != "Harbor Dark" || theme.Base != islandsDark {
		t.Fatalf("parsed theme = (%q, %v), want Harbor Dark and dark appearance", theme.Name, theme.Base)
	}
	expected := map[string]core.Color{
		"background":    core.RGB(0x20252f),
		"surface":       core.RGB(0x20252f),
		"dialog":        core.RGB(0x20252f),
		"accent":        core.RGB(0x6688cc),
		"accentFill":    core.RGB(0x6688cc),
		"editorSurface": core.RGB(0x161b22),
		"editorText":    core.RGB(0xdce5f0),
	}
	if applied != len(expected) || len(theme.Colors) != len(expected) {
		t.Fatalf("supported color count = %d and palette size = %d, want %d", applied, len(theme.Colors), len(expected))
	}
	for role, want := range expected {
		if got := theme.Colors[role]; got != want {
			t.Errorf("%s color = %#x, want %#x", role, got, want)
		}
	}

	palette, appearance := ideaUIThemePalette(theme, defaultAccent, false)
	if appearance != core.AppearanceDark || palette.Dark.Colors["editorSurface"] != core.RGB(0x161b22) {
		t.Fatalf("applied theme appearance and editor surface = %v and %#x", appearance, palette.Dark.Colors["editorSurface"])
	}
	if palette.Dark.Accent != core.RGB(0x6688cc) {
		t.Fatalf("applied accent = %#x, want #6688cc", palette.Dark.Accent)
	}
}

func TestParseIdeaUIThemeArchive(t *testing.T) {
	makeArchive := func(entries map[string][]byte) []byte {
		t.Helper()
		var output bytes.Buffer
		archive := zip.NewWriter(&output)
		for name, data := range entries {
			entry, err := archive.Create(name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := entry.Write(data); err != nil {
				t.Fatal(err)
			}
		}
		if err := archive.Close(); err != nil {
			t.Fatal(err)
		}
		return output.Bytes()
	}
	const themeSource = `{"name":"Harbor","dark":true,"ui":{"Editor":{"background":"#141920"}}}`
	plugin := makeArchive(map[string][]byte{"themes/Harbor.theme.json": []byte(themeSource)})
	jarThemes, jarColors, err := parseIdeaUIThemeFile("Harbor.jar", plugin)
	if err != nil {
		t.Fatal(err)
	}
	if len(jarThemes) != 1 || jarColors != 1 {
		t.Fatalf("parsed JAR themes and colors = %d and %d, want 1 and 1", len(jarThemes), jarColors)
	}
	bundle := makeArchive(map[string][]byte{"lib/harbor.jar": plugin})

	themes, applied, err := parseIdeaUIThemeFile("Harbor-plugin.ZIP", bundle)
	if err != nil {
		t.Fatal(err)
	}
	if len(themes) != 1 || applied != 1 {
		t.Fatalf("parsed archive themes and colors = %d and %d, want 1 and 1", len(themes), applied)
	}
	for _, theme := range themes {
		if theme.Name != "Harbor" || theme.Colors["editorSurface"] != core.RGB(0x141920) {
			t.Fatalf("nested plugin theme = %#v", theme)
		}
	}

	emptyBundle := makeArchive(map[string][]byte{"readme.txt": []byte("no theme")})
	if _, _, err := parseIdeaUIThemeFile("empty.zip", emptyBundle); err == nil {
		t.Fatal("an archive without a theme was accepted")
	}
}

func TestIdeaUIThemePluginAvailability(t *testing.T) {
	const themeID = "idea-ui:test"
	themes := map[string]importedIdeaUITheme{themeID: {Name: "Harbor"}}
	cases := []struct {
		name    string
		queryID string
		plugins map[string]importedIdeaUIThemePlugin
		want    bool
	}{
		{name: "legacy imported theme", want: true},
		{name: "enabled plugin", plugins: map[string]importedIdeaUIThemePlugin{
			"enabled": {Enabled: true, ThemeIDs: []string{themeID}},
		}, want: true},
		{name: "disabled plugin", plugins: map[string]importedIdeaUIThemePlugin{
			"disabled": {ThemeIDs: []string{themeID}},
		}, want: false},
		{name: "shared theme with an enabled owner", plugins: map[string]importedIdeaUIThemePlugin{
			"disabled": {ThemeIDs: []string{themeID}},
			"enabled":  {Enabled: true, ThemeIDs: []string{themeID}},
		}, want: true},
		{name: "shared theme with disabled owners", plugins: map[string]importedIdeaUIThemePlugin{
			"first":  {ThemeIDs: []string{themeID}},
			"second": {ThemeIDs: []string{themeID}},
		}, want: false},
		{name: "missing theme", queryID: "idea-ui:missing", plugins: map[string]importedIdeaUIThemePlugin{
			"enabled": {Enabled: true, ThemeIDs: []string{"idea-ui:missing"}},
		}, want: false},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			queryID := test.queryID
			if queryID == "" {
				queryID = themeID
			}
			if got := ideaUIThemeAvailable(queryID, themes, test.plugins); got != test.want {
				t.Fatalf("theme availability = %t, want %t", got, test.want)
			}
		})
	}
}

func TestSettingsRemoveIdeaUIThemePluginPreservesSharedTheme(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("uses selected files from the headless host")
	}
	app, _ := viewerFixture(t, map[string][]byte{"main.go": []byte("package main\n\nfunc main() {}\n")})
	app.DoublePress("id:folder-entries >> text:main.go")
	const (
		getMore = "id:settings.appearance.theme.getMore"
		gear    = "id:settings.plugins.gear"
		picker  = "id:settings.appearance.uiTheme"
	)
	const source = `{"name":"Harbor Shared","dark":true,"ui":{"MainWindow":{"background":"#20252f"},"Editor":{"background":"#282a36"}}}`
	makeArchive := func(entryName string) []byte {
		t.Helper()
		var output bytes.Buffer
		archive := zip.NewWriter(&output)
		entry, err := archive.Create(entryName)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write([]byte(source)); err != nil {
			t.Fatal(err)
		}
		if err := archive.Close(); err != nil {
			t.Fatal(err)
		}
		return output.Bytes()
	}
	inputA := filepath.Join(t.TempDir(), "Harbor A.zip")
	inputB := filepath.Join(t.TempDir(), "Harbor B.zip")
	archiveA := makeArchive("themes/Harbor.theme.json")
	archiveB := makeArchive("config/Harbor.theme.json")
	if err := os.WriteFile(inputA, archiveA, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(inputB, archiveB, 0600); err != nil {
		t.Fatal(err)
	}
	pluginIDA := ideaUIThemePluginID(archiveA)
	pluginIDB := ideaUIThemePluginID(archiveB)
	if pluginIDA == pluginIDB {
		t.Fatal("the theme archives have identical package IDs")
	}
	rowA := "id:settings.appearance.uiThemePlugin." + ideaUIThemePluginKey(pluginIDA)
	rowB := "id:settings.appearance.uiThemePlugin." + ideaUIThemePluginKey(pluginIDB)
	picked := []string{inputA, inputB}
	pickIndex := 0
	app.PickFiles = func(nsgotest.FilePick) []core.File {
		path := picked[pickIndex]
		pickIndex++
		return []core.File{{Path: path, Name: filepath.Base(path)}}
	}
	open := func() *nsgotest.Surface {
		app.Key("mod+,")
		return app.Surface("id:settings.window")
	}
	importPackage := func(settings *nsgotest.Surface, row string) {
		settings.Press(getMore)
		settings.WaitFor(gear, uiWait)
		settings.Press(gear)
		settings.Press(`role:menuitem "Import IntelliJ Theme from File…"`)
		settings.Press(`id:settings.sections >> role:treeitem "Appearance"`)
		settings.WaitFor(row+".enabled", uiWait)
	}

	settings := open()
	importPackage(settings, rowA)
	settings.Press("id:settings.apply")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	settings = open()
	settings.WaitFor(rowA+".enabled", uiWait)
	importPackage(settings, rowB)
	if !settings.Exists(picker) {
		t.Fatal("the shared theme is missing from the Appearance selector")
	}
	settings.Press(rowA + ".remove")
	settings.WaitForGone(rowA, uiWait)
	if !settings.Exists(picker) || settings.Find(picker).Props.Value.Text != "Harbor Shared" {
		t.Fatal("removing one provider removed a theme still provided by another enabled package")
	}
	settings.Press("id:settings.apply")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	settings = open()
	settings.WaitFor(rowB+".enabled", uiWait)
	if settings.Exists(rowA) || !settings.Exists(picker) {
		t.Fatal("removing one provider did not persist the remaining theme provider")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func TestSettingsImportIdeaUITheme(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("uses a selected file from the headless host")
	}
	app, _ := viewerFixture(t, map[string][]byte{"main.go": []byte("package main\n\nfunc main() {}\n")})
	app.DoublePress("id:folder-entries >> text:main.go")
	const (
		editor  = "id:document-editor"
		root    = "id:workbench"
		getMore = "id:settings.appearance.theme.getMore"
		gear    = "id:settings.plugins.gear"
		picker  = "id:settings.appearance.uiTheme"
	)
	app.WaitFor(editor, uiWait)
	initialBackground := app.Find(editor).Style.Background
	initialWorkbenchBackground := app.Find(root).Style.Background
	darkTheme, _ := workbenchTheme(islandsDark, defaultAccent, false)
	darkWorkbenchBackground := darkTheme.Dark.Background
	darkEditorBackground := darkTheme.Dark.Colors["editorSurface"]
	input := filepath.Join(t.TempDir(), "Harbor Dark.theme.json")
	const source = `{"name":"Harbor Dark","dark":true,"ui":{"MainWindow":{"background":"#20252f"},"Editor":{"background":"#282a36","foreground":"#e0e0e0"}}}`
	pluginID := ideaUIThemePluginID([]byte(source))
	pluginRow := "id:settings.appearance.uiThemePlugin." + ideaUIThemePluginKey(pluginID)
	if err := os.WriteFile(input, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	app.PickFiles = func(nsgotest.FilePick) []core.File {
		return []core.File{{Path: input, Name: filepath.Base(input)}}
	}
	open := func() *nsgotest.Surface {
		app.Key("mod+,")
		return app.Surface("id:settings.window")
	}
	importTheme := func(settings *nsgotest.Surface) {
		settings.Press(getMore)
		settings.WaitFor(gear, uiWait)
		settings.Press(gear)
		settings.Press(`role:menuitem "Import IntelliJ Theme from File…"`)
		settings.Press(`id:settings.sections >> role:treeitem "Appearance"`)
		settings.WaitUntil(uiWait, func() bool {
			return settings.Exists(picker) && settings.Find(picker).Props.Value.Text == "Harbor Dark"
		})
	}

	settings := open()
	settings.WaitFor(getMore, uiWait)
	importTheme(settings)
	settings.WaitFor(pluginRow+".enabled", uiWait)
	if !settings.Find(pluginRow + ".enabled").Props.Checked {
		t.Fatal("an imported theme plugin is not enabled")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	if got := app.Find(editor).Style.Background; got != initialBackground {
		t.Fatalf("Cancel changed editor background to %#x, want %#x", got, initialBackground)
	}
	if got := app.Find(root).Style.Background; got != initialWorkbenchBackground {
		t.Fatalf("Cancel changed workbench background to %#x, want %#x", got, initialWorkbenchBackground)
	}

	settings = open()
	if settings.Exists(picker) || settings.Exists(pluginRow) {
		t.Fatal("Cancel saved the imported theme plugin")
	}
	importTheme(settings)
	settings.Press("id:settings.apply")
	app.WaitUntil(uiWait, func() bool {
		return app.Find(root).Style.Background == core.RGB(0x20252f) && app.Find(editor).Style.Background == core.RGB(0x282a36)
	})
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	settings = open()
	settings.WaitUntil(uiWait, func() bool {
		return settings.Exists(picker) && settings.Find(picker).Props.Value.Text == "Harbor Dark"
	})
	if !settings.Find(pluginRow + ".enabled").Props.Checked {
		t.Fatal("the installed theme plugin was not enabled after reopening Settings")
	}
	settings.Press(pluginRow + ".enabled")
	settings.WaitForGone(picker, uiWait)
	if settings.Find(pluginRow + ".enabled").Props.Checked {
		t.Fatal("Cancel test did not stage the theme plugin as disabled")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	settings = open()
	settings.WaitFor(pluginRow+".enabled", uiWait)
	if !settings.Find(pluginRow+".enabled").Props.Checked || !settings.Exists(picker) {
		t.Fatal("Cancel persisted a staged theme plugin disable")
	}
	settings.Press(pluginRow + ".enabled")
	settings.WaitForGone(picker, uiWait)
	settings.Press("id:settings.apply")
	app.WaitUntil(uiWait, func() bool { return app.Find(root).Style.Background == darkWorkbenchBackground })
	disabledWorkbenchBackground := app.Find(root).Style.Background
	disabledEditorBackground := app.Find(editor).Style.Background
	expectedEditorBackground := darkEditorBackground
	if darkTheme.Dark.Surface == darkEditorBackground {
		expectedEditorBackground = core.Transparent
	}
	if disabledEditorBackground != expectedEditorBackground {
		t.Fatalf("disabled plugin editor background = %#x, want built-in dark color %#x", disabledEditorBackground, expectedEditorBackground)
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	settings = open()
	settings.WaitFor(pluginRow+".enabled", uiWait)
	if settings.Find(pluginRow+".enabled").Props.Checked || settings.Exists(picker) {
		t.Fatal("the disabled plugin theme remains available in the Appearance selector")
	}
	settings.Press(pluginRow + ".enabled")
	settings.WaitFor(picker, uiWait)
	settings.Press(picker)
	settings.Press(picker + `.options >> role:option "Harbor Dark"`)
	settings.WaitForGone(picker+".options", uiWait)
	settings.Press("id:settings.apply")
	app.WaitUntil(uiWait, func() bool {
		return app.Find(root).Style.Background == core.RGB(0x20252f) && app.Find(editor).Style.Background == core.RGB(0x282a36)
	})
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	settings = open()
	settings.WaitUntil(uiWait, func() bool {
		return settings.Exists(picker) && settings.Find(picker).Props.Value.Text == "Harbor Dark"
	})
	settings.Press(pluginRow + ".remove")
	settings.WaitForGone(pluginRow, uiWait)
	if settings.Exists(picker) {
		t.Fatal("removing the active theme plugin left its theme in the selector")
	}
	settings.Press("id:settings.apply")
	app.WaitUntil(uiWait, func() bool {
		return app.Find(root).Style.Background == disabledWorkbenchBackground && app.Find(editor).Style.Background == disabledEditorBackground
	})
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	settings = open()
	if settings.Exists(pluginRow) || settings.Exists(picker) {
		t.Fatal("removing the theme plugin did not persist")
	}
	if got := app.Find(root).Style.Background; got != disabledWorkbenchBackground {
		t.Fatalf("removed plugin left workbench background = %#x, want %#x", got, disabledWorkbenchBackground)
	}
	if got := app.Find(editor).Style.Background; got != disabledEditorBackground {
		t.Fatalf("removed plugin left editor background = %#x, want %#x", got, disabledEditorBackground)
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}
