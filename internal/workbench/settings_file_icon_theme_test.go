package workbench

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
)

const (
	iconThemePicker  = "id:" + fileIconThemeControl
	iconThemeImport  = "id:settings.plugins.fileIconThemes.import"
	iconThemeSelect  = "id:settings.plugins.fileIconThemes.select"
	iconThemeRemove  = "id:settings.plugins.fileIconThemes.remove"
	iconThemeGroup   = "id:settings.fileIconTheme.options.0.0.tests"
	iconThemeOpacity = "id:settings.fileIconTheme.options.0.1"
	iconThemeChoice  = "id:settings.fileIconTheme.options.0.2"
	iconThemeAccent  = "id:settings.fileIconTheme.options.0.3"
	iconThemeMono    = "id:settings.fileIconTheme.options.0.4"
	iconThemeSat     = "id:settings.fileIconTheme.options.0.5"
	iconThemeSize    = "id:settings.fileIconTheme.options.0.6"
	iconThemeFolder  = "id:folder-entries >> role:treeitem pkg >> id:project-entry-icon"
	iconThemeFile    = "id:folder-entries >> role:treeitem note.txt >> id:project-entry-icon"
	iconThemeTab     = "id:document-tab >> id:document-tab-icon"
)

func TestSettingsImportFileIconTheme(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("uses a selected file supplied by the headless test host")
	}
	app, _, _ := editorFixture(t)
	path := filepath.Join(t.TempDir(), "Fixture.zip")
	if err := os.WriteFile(path, fileIconThemeFixture(t), 0600); err != nil {
		t.Fatal(err)
	}
	app.PickFiles = func(nsgotest.FilePick) []core.File {
		return []core.File{{Name: filepath.Base(path), Path: path}}
	}
	open := func() *nsgotest.Surface {
		s := openSettingsPage(t, app, "Plugins")
		s.WaitFor("id:settings.plugins.tab.installed", uiWait)
		s.Press("id:settings.plugins.tab.installed")
		s.WaitFor("id:settings.plugins.gear", uiWait)
		return s
	}
	importPackage := func(s *nsgotest.Surface) {
		s.Press("id:settings.plugins.gear")
		s.WaitFor(`role:menuitem "Import File Icon Theme…"`, uiWait)
		s.Press(`role:menuitem "Import File Icon Theme…"`)
		s.WaitFor(iconThemeRemove, uiWait)
		fileIconSettingsPage(s, "file icon theme", "Appearance", iconThemePicker)
		if s.Find(iconThemePicker).Props.Value.Text != "Fixture Icons" {
			t.Fatal("the first imported icon theme was not selected")
		}
	}
	closeSettings := func(s *nsgotest.Surface) {
		s.Press("id:settings.cancel")
		waitSettingsWindowClosed(app)
	}

	s := open()
	if s.Exists(iconThemeRemove) {
		t.Fatal("theme list was not empty")
	}
	importPackage(s)
	closeSettings(s)
	if viewDrawsIconColor(app.Find(iconThemeTab), 0x2468ac) {
		t.Fatal("cancelled import changed an open tab")
	}
	s = open()
	if s.Exists(iconThemeRemove) {
		t.Fatal("cancelled import was saved")
	}
	importPackage(s)
	s.Press("id:settings.apply")
	app.WaitUntil(uiWait, func() bool {
		return viewDrawsIconColor(app.Find(iconThemeFile), 0x2468ac) &&
			viewDrawsIconColor(app.Find(iconThemeTab), 0x2468ac) && viewDrawsIconColor(app.Find(iconThemeFolder), 0x369331)
	})
	closeSettings(s)

	app.Key("mod+shift+o")
	app.WaitFor(actionQuery, uiWait)
	app.Type(actionQuery, "note")
	app.WaitFor("role:option note.txt", uiWait)
	app.WaitUntil(uiWait, func() bool { return viewDrawsIconColor(app.Find("role:option note.txt"), 0x2468ac) })
	app.Key("Escape")
	app.WaitForGone(actionQuery, uiWait)

	s = open()
	fileIconSettingsPage(s, "test custom icons", "Fixture Icons", iconThemeGroup)
	s.Press(iconThemeGroup)
	s.Press("id:settings.reset")
	if s.Find(iconThemeGroup).Props.Checked {
		t.Fatal("Reset did not restore the saved theme options")
	}
	s.ScrollIntoView(iconThemeGroup)
	s.Press(iconThemeGroup)
	s.ScrollIntoView(iconThemeOpacity)
	s.Press(iconThemeOpacity)
	replaceNumberSetting(s, iconThemeOpacity+".value", 70)
	s.Press(iconThemeChoice)
	s.Press("role:option Square")
	s.Press(iconThemeAccent)
	s.Press(iconThemeSize)
	replaceNumberSetting(s, iconThemeSize+".value", 22)
	s.Press("id:settings.apply")
	app.WaitUntil(uiWait, func() bool {
		tab := app.Find(iconThemeTab)
		return viewDrawsIconColor(tab, 0x8041a2) && tab.Style.Opacity == .7
	})
	if got := app.Find(iconThemeFile).Bounds().Size.Width; got != 22 {
		t.Fatalf("tree file icon width = %v, want 22", got)
	}
	if !viewDrawsIconColor(app.Find("id:folder-entries >> role:treeitem pkg"), 0x592eab) {
		t.Fatal("the folder did not use the selected disclosure variant")
	}
	closeSettings(s)

	s = open()
	fileIconSettingsPage(s, "Fixture Icons", "Fixture Icons", iconThemeGroup)
	s.ScrollIntoView(iconThemeOpacity + ".value")
	opacity := s.Find(iconThemeOpacity + ".value >> role:spinbutton").Text
	if !s.Find(iconThemeGroup).Props.Checked || opacity != "70" {
		t.Fatalf("reopened group checked = %v, opacity = %q", s.Find(iconThemeGroup).Props.Checked, opacity)
	}
	if s.Find(iconThemeChoice).Props.Value.Text != "Square" {
		t.Fatal("variant choice was not persisted")
	}
	s.ScrollIntoView(iconThemeMono)
	s.Press(iconThemeMono)
	s.ScrollIntoView(iconThemeSat)
	s.Press(iconThemeSat)
	s.Press("id:settings.apply")
	app.WaitUntil(uiWait, func() bool {
		return viewDrawsIconColor(app.Find(iconThemeTab), 0x282828) && app.Find(iconThemeTab).Style.Opacity == .7
	})
	s.Press(iconThemeMono)
	s.Press(iconThemeAccent)
	fileIconSettingsPage(s, "file icon theme", "Appearance", iconThemePicker)
	s.ScrollIntoView("id:settings.appearance.theme")
	s.Press("id:settings.appearance.theme")
	s.Press(`role:option "Islands Dark"`)
	s.Press("id:settings.apply")
	app.WaitUntil(uiWait, func() bool { return viewDrawsIconColor(app.Find(iconThemeTab), 0xee78c8) })

	s.Press(iconThemePicker)
	s.Press("role:option Default")
	s.Press("id:settings.apply")
	app.WaitUntil(uiWait, func() bool { return !viewDrawsIconColor(app.Find(iconThemeTab), 0xee78c8) })
	s.Press(iconThemePicker)
	s.Press(`role:option "Fixture Icons"`)
	s.Press("id:settings.apply")
	app.WaitUntil(uiWait, func() bool { return viewDrawsIconColor(app.Find(iconThemeTab), 0xee78c8) })
	fileIconSettingsPage(s, "Plugins", "Plugins", iconThemeRemove)
	s.Press(iconThemeSelect)
	s.Press("id:settings.apply")
	app.WaitUntil(uiWait, func() bool { return !viewDrawsIconColor(app.Find(iconThemeTab), 0xee78c8) })
	s.Press(iconThemeSelect)
	s.Press("id:settings.apply")
	app.WaitUntil(uiWait, func() bool { return viewDrawsIconColor(app.Find(iconThemeTab), 0xee78c8) })
	s.Press(iconThemeRemove)
	closeSettings(s)

	s = open()
	s.WaitFor(iconThemeRemove, uiWait)
	s.Press(iconThemeRemove)
	s.Press("id:settings.apply")
	app.WaitUntil(uiWait, func() bool { return !viewDrawsIconColor(app.Find(iconThemeTab), 0xee78c8) })
	closeSettings(s)
	s = open()
	if s.Exists(iconThemeRemove) {
		t.Fatal("removing the active theme did not persist the default")
	}
	closeSettings(s)
}

func fileIconSettingsPage(s *nsgotest.Surface, query, title, ready string) {
	s.Clear("id:settings.search")
	s.Type("id:settings.search", query)
	item := "id:settings.sections >> role:treeitem " + strconv.Quote(title)
	s.WaitFor(item, uiWait)
	s.Press(item)
	s.WaitFor(ready, uiWait)
}

func TestFileIconThemeNativeSelection(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires a native macOS window")
	}
	themes, err := icons.ParseFileIconThemePackage("Fixture.zip", fileIconThemeFixture(t))
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "note.txt"), []byte("A test document\n"), 0600); err != nil {
		t.Fatal(err)
	}
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w := newWorkbench(cx)
		w.setAppearance(islandsLight)
		if err := w.fileIconThemes.Set(fileIconThemeSettings{
			Themes: map[string]importedFileIconTheme{"fixture": {Theme: themes[0]}},
		}); err != nil {
			panic(err)
		}
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Size(1100, 720), nsgotest.PendingAlerts())
	app.WaitFor("id:folder-entries >> text:note.txt", uiWait)
	app.DoublePress("id:folder-entries >> text:note.txt")
	app.WaitFor(iconThemeTab, uiWait)

	open := func() *nsgotest.Surface {
		app.Key("mod+,")
		s := app.Surface("id:settings.window")
		s.WaitFor(iconThemePicker, uiWait)
		return s
	}
	s := open()
	s.Press(iconThemePicker)
	s.Press(`role:option "Fixture Icons"`)
	s.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	if viewDrawsIconColor(app.Find(iconThemeTab), 0x2468ac) {
		t.Fatal("cancel changed the mounted tab icon")
	}

	s = open()
	if s.Find(iconThemePicker).Props.Value.Text != "Default" {
		t.Fatal("cancel saved the selection")
	}
	s.Press(iconThemePicker)
	s.Press(`role:option "Fixture Icons"`)
	s.Press("id:settings.apply")
	app.WaitUntil(uiWait, func() bool {
		return viewDrawsIconColor(app.Find(iconThemeTab), 0x2468ac) && viewDrawsIconColor(app.Find(iconThemeFile), 0x2468ac)
	})
	s.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	s = open()
	if s.Find(iconThemePicker).Props.Value.Text != "Fixture Icons" {
		t.Fatal("applied file icon theme was not selected when Settings reopened")
	}
	if os.Getenv("NATIVEIDEA_FILE_ICON_SCREENSHOTS") != "" {
		fileIconSettingsPage(s, "file icon theme", "Appearance", iconThemePicker)
		s.Screenshot("native-file-icon-appearance")
	}
	fileIconSettingsPage(s, "Fixture Icons", "Fixture Icons", iconThemeGroup)
	if s.Find(iconThemeGroup).Props.Checked {
		t.Fatal("theme group did not show its default state")
	}
	if os.Getenv("NATIVEIDEA_FILE_ICON_SCREENSHOTS") != "" {
		s.Screenshot("native-file-icon-options")
	}
	s.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func viewDrawsIconColor(view *nsgotest.View, rgb uint32) bool {
	for _, op := range view.Ops {
		if op.Kind == core.DrawFillColor && op.Color == core.RGB(rgb) {
			return true
		}
	}
	for _, child := range view.Children {
		if viewDrawsIconColor(child, rgb) {
			return true
		}
	}
	return false
}

func fileIconThemeFixture(t *testing.T) []byte {
	t.Helper()
	const mapping = `{
		"name":"Fixture Icons",
		"accent":true,
		"fileExtensions":{"txt":"text"},
		"folderNames":{"pkg":"folder"},
		"groups":[{"id":"tests","name":"Test custom icons","enabled":false}],
		"patterns":[{"pattern":"^note\\.txt$","icon":"pattern","group":"tests"}],
		"choices":[{"id":"disclosure","name":"Disclosure","default":"plain","options":[
			{"id":"plain","name":"Plain"},{"id":"square","name":"Square","overrides":{"chevron-right":"square","chevron-down":"square"}}
		]}],
		"settings":[{"title":"Fixture Options","items":[
			{"option":"groups"},{"option":"opacity","default":60},{"option":"choice","choice":"disclosure"},
			{"option":"accent","default":"#8041a2"},{"option":"monochrome","default":"#404040"},
			{"option":"saturation","default":0},{"option":"iconSize","default":16}
		]}],
		"iconDefinitions":{
			"text":"text.svg",
			"pattern":{"light":"pattern.svg","dark":"pattern-dark.svg"},
			"folder":"folder.svg","square":"square.svg"
		}
	}`
	const start = `<svg viewBox="0 0 16 16"><rect width="16" height="16" fill="#`
	const end = `"/></svg>`
	var data bytes.Buffer
	archive := zip.NewWriter(&data)
	for _, file := range []struct{ name, source string }{
		{"theme.json", mapping},
		{"text.svg", start + "2468ac" + end},
		{"pattern.svg", `<svg viewBox="0 0 16 16"><rect data-tint="true" width="16" height="16" fill="#db4835"/></svg>`},
		{"pattern-dark.svg", `<svg viewBox="0 0 16 16"><rect data-tint="true" width="16" height="16" fill="#ee78c8"/></svg>`},
		{"folder.svg", start + "369331" + end},
		{"square.svg", start + "592eab" + end},
	} {
		entry, err := archive.Create(file.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write([]byte(file.source)); err != nil {
			t.Fatal(err)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}
