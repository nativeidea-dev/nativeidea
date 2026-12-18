package workbench

import (
	"encoding/json"
	"os"
	"slices"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func TestSettingsFileColors(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "note.txt", "A document\n")
	writeSearchFixture(t, root, "sample_test.go", "package sample\n")
	opts := []nsgotest.Option{nsgotest.Size(1100, 720), nsgotest.PendingAlerts()}
	if nsgotest.Target() == "" {
		opts = append(opts, nsgotest.Environment(findTestEnvironment))
	}
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w := newWorkbench(cx)
		w.setAppearance(islandsLight)
		openTrustedFixture(t, w, root)
		return w.view()
	}, opts...)
	app.WaitFor("id:folder-entries >> text:note.txt", uiWait)
	app.DoublePress("id:folder-entries >> text:note.txt")
	app.WaitFor("id:document-tab-slot", uiWait)
	const prefix = "id:settings.fileColors."
	const treeColor = "id:folder-entries >> role:treeitem note.txt >> id:project-entry-color"
	const testColor = "id:folder-entries >> role:treeitem sample_test.go >> id:project-entry-color"
	const tab = "id:document-tab-slot"
	originalTab := app.Find(tab).Style.Background
	if app.Find(testColor).Style.Background != core.RGB(0x5fad65).Faded(.09) {
		t.Fatal("test file did not receive the default green tint")
	}
	open := func() *nsgotest.Surface {
		s := openSettingsPage(t, app, "File Colors")
		s.WaitFor(prefix+"enabled", uiWait)
		return s
	}
	closeSettings := func(s *nsgotest.Surface) {
		s.Press("id:settings.cancel")
		waitSettingsWindowClosed(app)
	}
	addColor := func(s *nsgotest.Surface) {
		s.Press(prefix + "add")
		s.WaitFor(prefix+"row.2", uiWait)
		if s.Find(prefix+"scope").Props.Value.Text != "Project Files" {
			t.Fatal("Add did not choose the first unused scope")
		}
		s.Type(prefix+"hex", "#112233")
		s.Focus(prefix + "enabled")
	}
	s := open()
	if !s.Find(prefix+"project").Props.Checked || !s.Find(prefix+"enabled").Props.Checked ||
		!s.Find(prefix+"tabs").Props.Checked || !s.Find(prefix+"projectView").Props.Checked ||
		!s.Find(prefix+"up").Props.Disabled || len(s.Query(prefix+"row.0")) != 1 || len(s.Query(prefix+"row.1")) != 1 {
		t.Fatal("File Colors defaults differ")
	}
	if os.Getenv("NATIVEIDEA_FILE_COLORS_SCREENSHOTS") != "" {
		s.Clear("id:settings.search")
		s.Screenshot("native-file-colors-default")
	}
	s.Find(prefix + "scopeNote >> text:Saved in this app's project settings. Overrides the global value.")
	s.Press(prefix + "scope")
	s.WaitFor(prefix+"scope.options", uiWait)
	if os.Getenv("NATIVEIDEA_FILE_COLORS_SCREENSHOTS") != "" {
		s.Screenshot("native-file-colors-scope-menu")
	}
	s.Press(prefix + "scope.options >> text:Production")
	if s.Find(prefix+"scope").Props.Value.Text != "Production" {
		t.Fatal("scope selection did not update the detail editor")
	}
	s.Press(prefix + "custom")
	s.WaitFor(prefix+"picker", uiWait)
	if os.Getenv("NATIVEIDEA_FILE_COLORS_SCREENSHOTS") != "" {
		s.Screenshot("native-file-colors-picker")
	}
	pickerHex := prefix + "picker >> label:Hex color"
	s.Clear(pickerHex)
	s.Type(pickerHex, "324d82")
	s.Key("Enter")
	s.Key("Escape")
	s.WaitForGone(prefix+"picker", uiWait)
	if s.Find(prefix+"hex").Text != "#324d82" {
		t.Fatal("native custom picker did not update the rule")
	}
	s.Press("id:settings.reset")
	if s.Find(prefix+"scope").Props.Value.Text != "Non-Project Files" || s.Find(prefix+"hex").Text != "" || !s.Find("id:settings.apply").Props.Disabled {
		t.Fatal("Reset did not restore the original scope and preset")
	}
	s.Resize(900, 700)
	window := s.Find("id:settings.window").Bounds()
	for _, id := range []string{"enabled", "tabs", "projectView", "hex"} {
		bounds := s.Find(prefix + id).Bounds()
		if bounds.Origin.X < 0 || bounds.Origin.X+bounds.Size.Width > window.Size.Width || bounds.Origin.Y+bounds.Size.Height > window.Size.Height {
			t.Fatalf("%s overflowed the supported minimum Settings size", id)
		}
	}
	s.Resize(980, 720)
	addColor(s)
	s.Press(prefix + "scope.1")
	s.Key("Enter")
	s.Clear(prefix + "hex")
	s.Type(prefix+"hex", "#xyz")
	if !s.Find(prefix + "hex").Props.Invalid {
		t.Fatal("partial invalid hex was not marked invalid")
	}
	s.Focus(prefix + "enabled")
	if s.Find(prefix+"hex").Text != "" {
		t.Fatal("blur did not restore the preset's empty hex field")
	}
	closeSettings(s)
	if app.Find(treeColor).Style.Background != core.Transparent || app.Find(tab).Style.Background != originalTab {
		t.Fatal("Cancel applied a draft file color")
	}
	s = open()
	s.Find(prefix + "row.0 >> text:Non-Project Files")
	if s.Exists(prefix + "row.2") {
		t.Fatal("cancelled rule persisted")
	}
	addColor(s)
	s.Press(prefix + "up")
	s.Press(prefix + "up")
	s.Press("id:settings.apply")
	app.WaitUntil(uiWait, func() bool {
		return app.Find(treeColor).Style.Background == core.RGB(0x112233).Faded(.09) &&
			app.Find(testColor).Style.Background == core.RGB(0x112233).Faded(.09) && app.Find(tab).Style.Background != originalTab
	})
	if !s.Find("id:settings.apply").Props.Disabled {
		t.Fatal("Apply stayed enabled after saving")
	}
	closeSettings(s)
	s = open()
	s.Find(prefix + "row.0 >> text:#112233")
	if s.Find(prefix+"scope").Props.Value.Text != "Project Files" || s.Find(prefix+"hex").Text != "#112233" {
		t.Fatal("reopened selection and custom hex differ")
	}
	if os.Getenv("NATIVEIDEA_FILE_COLORS_SCREENSHOTS") != "" {
		s.Clear("id:settings.search")
		s.Screenshot("native-file-colors-applied")
	}
	s.Press(prefix + "global")
	s.Find(prefix + "scopeNote >> text:Saved in global settings. Used by new projects and projects without their own value.")
	if s.Exists(prefix+"row.2") || !s.Find("id:settings.apply").Props.Disabled {
		t.Fatal("scope selection dirtied settings or project rules leaked globally")
	}
	s.Press(prefix + "tabs")
	s.Press("id:settings.apply")
	if app.Find(tab).Style.Background == originalTab {
		t.Fatal("global tab switch overrode the project's saved File Colors value")
	}
	s.Press(prefix + "project")
	if !s.Find(prefix + "tabs").Props.Checked {
		t.Fatal("editing rules did not retain explicit project placement values")
	}
	s.Press(prefix + "tabs")
	s.Press(prefix + "enabled")
	if !s.Find(prefix+"tabs").Props.Disabled || s.Find(prefix+"tabs").Props.Checked || !s.Find(prefix+"projectView").Props.Disabled {
		t.Fatal("disabled dependent values differ")
	}
	s.Press(prefix + "enabled")
	if s.Find(prefix + "tabs").Props.Checked {
		t.Fatal("master switch reset a dependent choice")
	}
	s.Press("id:settings.apply")
	app.WaitUntil(uiWait, func() bool { return app.Find(tab).Style.Background == originalTab })
	s.Press(prefix + "projectView")
	s.Press("id:settings.apply")
	app.WaitUntil(uiWait, func() bool { return app.Find(treeColor).Style.Background == core.Transparent })
	for range 3 {
		s.Press(prefix + "remove")
	}
	s.WaitFor(prefix+"empty", uiWait)
	if !s.Find(prefix+"remove").Props.Disabled || !s.Find(prefix+"up").Props.Disabled || !s.Find(prefix+"down").Props.Disabled {
		t.Fatal("empty table actions stayed enabled")
	}
	s.Press("id:settings.reset")
	s.WaitFor(prefix+"row.2", uiWait)
	if !s.Find("id:settings.apply").Props.Disabled {
		t.Fatal("Reset did not restore saved rules and switches")
	}
	for range 10 {
		s.Press(prefix + "add")
	}
	s.WaitFor(prefix+"row.12", uiWait)
	s.WaitUntil(uiWait, func() bool {
		row := s.Find(prefix + "row.12").Bounds()
		viewport := s.Find(prefix + "rows").Bounds()
		return row.Origin.Y >= viewport.Origin.Y && row.Origin.Y+row.Size.Height <= viewport.Origin.Y+viewport.Size.Height+1
	})
	closeSettings(s)

	// The project context menu writes the same rules and named scopes as Settings.
	app.RightClick("id:folder-entries >> text:note.txt")
	app.WaitFor("role:menuitem File Color", uiWait)
	app.Press("role:menuitem File Color")
	app.WaitFor("role:menuitemcheckbox Rose", uiWait)
	app.Press("role:menuitemcheckbox Rose")
	s = open()
	s.Press(prefix + "projectView")
	s.Press(prefix + "tabs")
	s.Press("id:settings.apply")
	app.WaitUntil(uiWait, func() bool { return app.Find(treeColor).Style.Background == core.RGB(0xe06c88).Faded(.09) })
	s.Find(prefix + "row.0 >> text:note.txt")
	closeSettings(s)
	app.RightClick("id:folder-entries >> text:note.txt")
	app.Press("role:menuitem File Color")
	app.WaitFor("role:menuitem Clear File Color", uiWait)
	app.Press("role:menuitem Clear File Color")
	app.WaitUntil(uiWait, func() bool { return app.Find(treeColor).Style.Background == core.RGB(0x112233).Faded(.09) })

	// A project-menu edit made after Settings opened survives an unrelated Apply.
	s = open()
	s.Press(prefix + "tabs")
	app.RightClick("id:folder-entries >> text:note.txt")
	app.Press("role:menuitem File Color")
	app.WaitFor("role:menuitemcheckbox Violet", uiWait)
	app.Press("role:menuitemcheckbox Violet")
	s.Press("id:settings.apply")
	app.WaitUntil(uiWait, func() bool {
		return app.Find(treeColor).Style.Background == core.RGB(0x955ae0).Faded(.09) && app.Find(tab).Style.Background == originalTab
	})
	s.Find(prefix + "row.0 >> text:note.txt")
	if !s.Find("id:settings.apply").Props.Disabled {
		t.Fatal("merged project-menu edit left a dirty draft")
	}
	closeSettings(s)
}

func TestFileColorsProjectInheritance(t *testing.T) {
	global := workspace.DefaultFileColors()
	state := fileColorSettings{Global: global, Projects: map[string]editorGeneralOverrides{
		"/one": {"EditorTabs": []byte("false")},
	}}
	if state.prefs("/one").EditorTabs || !state.prefs("/two").EditorTabs {
		t.Fatal("project overrides leaked")
	}
	state.Global.ProjectView = false
	if state.prefs("/one").ProjectView || !slices.Equal(state.prefs("/one").Colors, global.Colors) {
		t.Fatal("unmodified project fields stopped inheriting global changes")
	}
	draft := state.draft("/one")
	saved := draft
	draft.scoped = false
	if draft.dirty(saved) {
		t.Fatal("scope selection dirtied the draft")
	}

	// Reading a project override must preserve the backing arrays of both
	// saved defaults and the global draft, including during Reset and Cancel.
	original := slices.Clone(state.Global.Colors)
	state.Projects["/one"]["Colors"], _ = json.Marshal([]workspace.FileColorRule{{Scope: "Production", Color: "#324d82"}})
	project := state.prefs("/one")
	if project.Colors[0].Scope != "Production" || !slices.Equal(state.Global.Colors, original) || !slices.Equal(state.prefs("/two").Colors, original) {
		t.Fatal("reading a project override mutated global rules")
	}
	draft = state.draft("/one")
	_ = draft.prefs()
	if !slices.Equal(draft.global.Colors, original) || !slices.Equal(saved.global.Colors, original) {
		t.Fatal("reading a project draft mutated saved rules")
	}
	draft.global.Enabled = false
	if !draft.prefs().Enabled {
		t.Fatal("unapplied global edit changed the project scope's displayed value")
	}
	state.Projects["/one"] = fileColorOverrides(project)
	state.Global.ProjectView = true
	if state.prefs("/one").ProjectView || !state.prefs("/two").ProjectView {
		t.Fatal("complete project rules stopped retaining explicit placement values")
	}
}
