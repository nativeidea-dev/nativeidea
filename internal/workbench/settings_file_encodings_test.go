package workbench

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func TestSettingsFileEncodings(t *testing.T) {
	root := t.TempDir()
	root, _ = filepath.EvalSymlinks(root)
	writeSearchFixture(t, root, "note.txt", "plain text\n")
	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) {
		w = value
		if os.Getenv("NATIVEIDEA_FILE_ENCODING_SCREENSHOTS") != "" {
			w.setAppearance(islandsDark)
		}
		openTrustedFixture(t, w, root)
	})
	app.WaitFor("id:folder-entries >> text:note.txt", uiWait)
	s := openSettingsPage(t, app, "File Encodings")
	if os.Getenv("NATIVEIDEA_FILE_ENCODING_SCREENSHOTS") != "" {
		s.Resize(1123, 720)
	}
	type encodingSettingsSnapshot struct {
		global, project fileEncodingPreferences
		projectExists   bool
		options         workspace.EncodingOptions
	}
	readSettings := func() encodingSettingsSnapshot {
		t.Helper()
		var snapshot encodingSettingsSnapshot
		app.Post(func() {
			project, exists := w.fileEncodingProjects.Get()[root]
			snapshot = encodingSettingsSnapshot{
				global: w.fileEncodingPreferences.Get(), project: project, projectExists: exists,
				options: w.fileEncodingOptions(root, "settings.properties"),
			}
		})
		app.Settle()
		return snapshot
	}
	const prefix = "id:settings.fileEncodings."
	for _, id := range []string{"global", "project", "properties", "utf8BOM", "nativeToASCII"} {
		if !s.Exists(prefix + id) {
			t.Fatalf("missing file encoding control %s\n%s", id, s.Dump())
		}
	}
	if os.Getenv("NATIVEIDEA_FILE_ENCODING_SCREENSHOTS") != "" {
		s.Screenshot("native-file-encodings")
	}
	if !s.Exists(prefix+"scope.global") || !s.Exists(prefix+"scope.project") {
		t.Fatal("global and project settings scopes are missing")
	}
	s.Press(prefix + "scope.global")
	s.Press(prefix + "global")
	s.Press("role:option GBK >> nth=0")
	if got := s.Find(prefix + "global").Props.Value.Text; got != "GBK" {
		t.Fatalf("global draft control value = %q, expected GBK", got)
	}
	s.Press(prefix + "scope.project")
	if got := s.Find(prefix + "global").Props.Value.Text; got != "GBK" {
		t.Fatalf("project scope did not inherit global encoding %q", got)
	}
	s.Press(prefix + "project")
	s.Press("role:option windows-1252 >> nth=0")
	s.Press(prefix + "properties")
	s.Press("role:option ISO-8859-15 >> nth=0")
	s.Press(prefix + "nativeToASCII")
	s.Press(prefix + "utf8BOM")
	s.Press("role:option with BOM >> nth=0")
	s.Press("id:settings.apply")
	applied := readSettings()
	if applied.global.Global != "gbk" || applied.global.Properties != "iso-8859-1" || applied.global.NativeToASCII || applied.global.UTF8BOM != "never" {
		t.Errorf("global encoding preferences = %+v", applied.global)
	}
	if !applied.projectExists || applied.project.Project != "windows-1252" || applied.project.Properties != "iso-8859-15" || !applied.project.NativeToASCII || applied.project.UTF8BOM != "always" {
		t.Errorf("project encoding preferences = %+v", applied.project)
	}
	if applied.options.Fallback != "windows-1252" || applied.options.Properties != "iso-8859-15" || !applied.options.NativeToASCII {
		t.Errorf("effective project encoding options = %+v", applied.options)
	}
	if !s.Find("id:settings.apply").Props.Disabled {
		t.Fatal("applied file encoding settings remain dirty")
	}
	s.Press(prefix + "project")
	s.Press("role:option UTF-16LE >> nth=0")
	s.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	canceled := readSettings()
	if canceled.project.Project != "windows-1252" {
		t.Fatalf("Cancel persisted project encoding %q", canceled.project.Project)
	}
	s = openSettingsPage(t, app, "File Encodings")
	s.Press(prefix + "scope.project")
	s.Press(prefix + "project")
	s.Press("role:option UTF-8 >> nth=0")
	s.Press(prefix + "properties")
	s.Press("role:option ISO-8859-1 >> nth=0")
	s.Press(prefix + "nativeToASCII")
	s.Press(prefix + "utf8BOM")
	s.Press("role:option with NO BOM")
	s.Press("id:settings.apply")
	s.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	cleared := readSettings()
	if cleared.projectExists {
		t.Fatalf("project override equal to global defaults was not cleared: global=%+v project=%+v", cleared.global, cleared.project)
	}
}

func TestSettingsFileEncodingsWelcomeAndAction(t *testing.T) {
	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) { w = value })
	s := openSettingsPage(t, app, "File Encodings")
	const prefix = "id:settings.fileEncodings."
	if s.Exists(prefix+"projectScope") || !s.Exists(prefix+"global") || !s.Exists(prefix+"nativeToASCII") {
		t.Fatal("Welcome Settings file encoding controls have the wrong scope")
	}
	s.Press(prefix + "nativeToASCII")
	s.Press("id:settings.apply")
	var nativeToASCII bool
	app.Post(func() { nativeToASCII = w.fileEncodingPreferences.Get().NativeToASCII })
	app.Settle()
	if !nativeToASCII {
		t.Error("welcome file encoding setting was not persisted")
	}
	s.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func TestSpellingPageCanNavigateToFileEncodings(t *testing.T) {
	app := startWelcomeFixture(t, nil)
	s := openSettingsPage(t, app, "Spelling")
	s.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}
