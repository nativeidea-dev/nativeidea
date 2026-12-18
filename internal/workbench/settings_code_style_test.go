package workbench

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestFormatterMarkerRegexp(t *testing.T) {
	preferences := defaultCodeStylePreferences().Formatter
	preferences.TagsRegexp = `(?i)format:(off|on)`
	if !formatterMarkersDisable("// format:off\nfunc main() {}\n", preferences) {
		t.Fatal("a custom formatter-off marker did not disable formatting")
	}
	if formatterMarkersDisable("// format:off\nfunc main() {}\n// format:on\n", preferences) {
		t.Fatal("a custom formatter-on marker did not re-enable formatting")
	}
	preferences.TagsRegexp = "["
	if !formatterMarkersDisable("// formatter:off\nfunc main() {}\n", preferences) {
		t.Fatal("an invalid marker regexp did not fall back to the configured off tag")
	}
}

func TestSettingsCodeStylePagesCancelAndProjectOverride(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "go.mod", "module example.com/code-style\n\ngo 1.27\n")
	writeSearchFixture(t, root, "main.go", "package main\n\nfunc main() {}\n")
	app := startLocalProject(t, root)
	app.DoublePress("id:folder-entries >> text:main.go")
	app.WaitFor("id:document-editor >> text:package main", uiWait)

	settings := openSettingsSearchResult(t, app, "Code Style", "General")
	settings.Press("id:settings.sections >> role:treeitem \"General\" >> nth=1")
	settings.WaitFor("id:settings.codeStyle.general", uiWait)
	if got := settings.Find("id:settings.codeStyle.general.lineSeparator").Props.Value.Text; got != "System dependent" {
		t.Fatalf("line separator default = %q, want System dependent", got)
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	settings = openSettingsSearchResult(t, app, "Code Style", "Go")
	settings.WaitFor("id:editor.code-style.language.go", uiWait)
	const tabSize = "id:settings.codeStyle.go.tabSize"
	if got := settings.Find(tabSize + " >> role:spinbutton").Text; got != "4" {
		t.Fatalf("Go tab size default = %q, want 4", got)
	}
	replaceNumberSetting(settings, tabSize, 2)
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	settings = openSettingsSearchResult(t, app, "Code Style", "Go")
	if got := settings.Find(tabSize + " >> role:spinbutton").Text; got != "4" {
		t.Fatalf("cancelled Go tab size = %q, want 4", got)
	}
	replaceNumberSetting(settings, tabSize, 2)
	settings.Press("id:settings.apply")
	if !settings.Find("id:settings.apply").Props.Disabled {
		t.Fatal("Apply left the global Code Style change pending")
	}
	app.WaitUntil(uiWait, func() bool { return app.Find("id:editor-indentation").Text == "Tab (2)" })

	settings.Press("id:settings.codeStyle.project")
	replaceNumberSetting(settings, tabSize, 8)
	settings.Press("id:settings.apply")
	if !settings.Find("id:settings.apply").Props.Disabled {
		t.Fatal("Apply left the project Code Style change pending")
	}
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	settings = openSettingsSearchResult(t, app, "Code Style", "Go")
	if got := settings.Find(tabSize + " >> role:spinbutton").Text; got != "2" {
		t.Fatalf("global Go tab size after project override = %q, want 2", got)
	}
	settings.Press("id:settings.codeStyle.project")
	if got := settings.Find(tabSize + " >> role:spinbutton").Text; got != "8" {
		t.Fatalf("project Go tab size = %q, want 8", got)
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func TestSettingsCodeStyleFormatterAndLineSeparator(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "go.mod", "module example.com/code-style\n\ngo 1.27\n")
	writeSearchFixture(t, root, "main.go", "package main\n\nfunc main() {}\n")
	app := startLocalProject(t, root)
	app.DoublePress("id:folder-entries >> text:main.go")
	app.WaitFor("id:document-editor >> text:package main", uiWait)

	settings := openSettingsSearchResult(t, app, "Code Style", "Go")
	const formatter = "id:settings.codeStyle.go.formatter"
	settings.Press(formatter)
	settings.WaitFor("role:option gofumpt", uiWait)
	settings.Press("role:option gofumpt")
	settings.Press("id:settings.apply")
	if !settings.Find("id:settings.apply").Props.Disabled {
		t.Fatal("Apply left the formatter selection pending")
	}
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	settings = openSettingsSearchResult(t, app, "Code Style", "Go")
	if got := settings.Find(formatter).Props.Value.Text; got != "gofumpt" {
		t.Fatalf("saved Go formatter = %q, want gofumpt", got)
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	// Use a separate editor fixture so the save assertion covers the document
	// service's explicit line-ending conversion and the editor's LF text model.
	app, path, input := editorFixtureOn(t, findTestEnvironment)
	settings = openSettingsSearchResult(t, app, "Code Style", "General")
	settings.Press("id:settings.sections >> role:treeitem \"General\" >> nth=1")
	settings.Press("id:settings.codeStyle.general.lineSeparator")
	settings.WaitFor(`role:option "Unix and macOS (LF)"`, uiWait)
	settings.Press(`role:option "Unix and macOS (LF)"`)
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.Commit(input, " changed")
	app.Key("mod+s")
	app.WaitUntil(uiWait, func() bool {
		data, err := os.ReadFile(path)
		return err == nil && bytes.Contains(data, []byte("\n")) && !bytes.Contains(data, []byte("\r"))
	})
	if data, err := os.ReadFile(filepath.Clean(path)); err != nil {
		t.Fatal(err)
	} else if bytes.Contains(data, []byte("\r")) {
		t.Fatalf("saved LF document contains carriage returns: %q", data)
	}
}
