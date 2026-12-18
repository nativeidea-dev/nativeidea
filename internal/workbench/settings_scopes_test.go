package workbench

import (
	"os"
	"slices"
	"strconv"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func TestSettingsScopes(t *testing.T) {
	root := t.TempDir()
	for _, path := range []string{"note.txt", "README.md", "src/app.ts", "src/app.test.ts", "src/lib/util.ts"} {
		writeSearchFixture(t, root, path, "// "+path+"\n")
	}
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
	const prefix = "id:settings.scopes."
	open := func() *nsgotest.Surface {
		s := openSettingsPage(t, app, "Scopes")
		s.WaitFor(prefix+"pane", uiWait)
		return s
	}
	page := func(s *nsgotest.Surface, name string) {
		s.Clear("id:settings.search")
		s.Type("id:settings.search", name)
		s.Press("id:settings.sections >> role:treeitem " + strconv.Quote(name))
	}
	replace := func(s *nsgotest.Surface, id, value string) {
		s.Clear(id)
		s.Type(id, value)
	}
	addSource := func(s *nsgotest.Surface) {
		s.Press(prefix + "add")
		s.WaitUntil(uiWait, func() bool {
			name := s.Find(prefix + "name")
			return name.Focused && name.Text == "Scope" && name.Selection.Start == 0 && name.Selection.End == 5
		})
		s.Clear(prefix + "name")
		s.Type(prefix+"name", "Sources")
		s.Type(prefix+"pattern", "file:src//*.ts && !file:*.test.ts")
	}
	closeSettings := func(s *nsgotest.Surface) {
		s.Press("id:settings.cancel")
		waitSettingsWindowClosed(app)
	}
	s := open()
	s.Clear("id:settings.search")
	if !s.Exists(prefix+"empty") || s.Exists(prefix+"detail") || !s.Find(prefix+"project").Props.Checked ||
		!s.Find(prefix+"remove").Props.Disabled || !s.Find(prefix+"up").Props.Disabled || !s.Find(prefix+"down").Props.Disabled {
		t.Fatal("empty Scopes page or toolbar differs")
	}
	if os.Getenv("NATIVEIDEA_SCOPES_SCREENSHOTS") != "" {
		s.Resize(980, 720)
		s.Screenshot("native-scopes-empty")
	}
	addSource(s)
	if s.Find(prefix+"pattern").Input.Placeholder != "file:src//*" {
		t.Fatal("scope pattern example differs")
	}
	replace(s, prefix+"pattern", "file:资料😀)")
	s.WaitFor(prefix+"error", uiWait)
	if s.Find(prefix+"error").Text != "Unexpected text at column 10" {
		t.Fatalf("syntax error text = %q", s.Find(prefix+"error").Text)
	}
	if !s.Find(prefix + "pattern").Props.Invalid {
		t.Fatal("syntax error did not mark the pattern invalid")
	}
	replace(s, prefix+"pattern", "file:src//*.ts && !file:*.test.ts")
	s.WaitFor(prefix+"hint", uiWait)
	replace(s, prefix+"name", "Tests")
	if !s.Find(prefix + "name").Props.Invalid {
		t.Fatal("built-in scope name clash was accepted")
	}
	replace(s, prefix+"name", "Sources")
	s.Press(prefix + "add")
	if s.Find(prefix+"name").Text != "Scope" {
		t.Fatal("Add did not choose the first unused scope name")
	}
	s.Press(prefix + "add")
	if s.Find(prefix+"name").Text != "Scope 2" {
		t.Fatal("Add duplicated a scope name")
	}
	replace(s, prefix+"name", "Sources")
	if !s.Find(prefix + "name").Props.Invalid {
		t.Fatal("duplicate user scope name was accepted")
	}
	replace(s, prefix+"name", "Scope 2")
	s.Press(prefix + "up")
	s.Focus(prefix + "list")
	s.Key("Home")
	s.Key("Down")
	if s.Find(prefix+"name").Text != "Scope 2" {
		t.Fatal("scope move or keyboard selection failed")
	}
	s.Press(prefix + "remove")
	s.Press(prefix + "remove")
	if s.Find(prefix+"name").Text != "Sources" || !s.Find(prefix+"up").Props.Disabled || !s.Find(prefix+"down").Props.Disabled {
		t.Fatal("removing scopes lost the remaining selection")
	}
	if os.Getenv("NATIVEIDEA_SCOPES_SCREENSHOTS") != "" {
		s.Screenshot("native-scopes-detail")
	}

	// File Colors reads the same uncommitted scopes while Settings stays open.
	page(s, "File Colors")
	s.Press("id:settings.fileColors.add")
	s.Press("id:settings.fileColors.scope")
	s.WaitFor("id:settings.fileColors.scope.options >> text:Sources", uiWait)
	s.Press("id:settings.fileColors.scope.options >> text:Sources")
	s.Type("id:settings.fileColors.hex", "#112233")
	s.Focus("id:settings.fileColors.enabled")
	closeSettings(s)
	s = open()
	s.WaitFor(prefix+"empty", uiWait)
	addSource(s)
	page(s, "File Colors")
	if s.Exists("id:settings.fileColors.row.2") {
		t.Fatal("Cancel persisted a File Colors draft")
	}
	s.Press("id:settings.fileColors.add")
	s.Press("id:settings.fileColors.scope")
	s.Press("id:settings.fileColors.scope.options >> text:Sources")
	s.Type("id:settings.fileColors.hex", "#112233")
	s.Focus("id:settings.fileColors.enabled")
	page(s, "Scopes")
	s.Press(prefix + "global")
	s.WaitFor(prefix+"empty", uiWait)
	s.Press(prefix + "add")
	s.Clear(prefix + "name")
	s.Type(prefix+"name", "Global docs")
	s.Type(prefix+"pattern", "file:*.md")
	s.Press(prefix + "project")
	if s.Find(prefix+"name").Text != "Sources" {
		t.Fatal("global scope editing changed the project draft")
	}
	s.Press("id:settings.apply")
	if !s.Find("id:settings.apply").Props.Disabled {
		t.Fatal("Apply did not save both scopes and File Colors")
	}
	replace(s, prefix+"pattern", "file:note.txt")
	s.Press("id:settings.reset")
	if s.Find(prefix+"pattern").Text != "file:src//*.ts && !file:*.test.ts" || !s.Find("id:settings.apply").Props.Disabled {
		t.Fatal("Reset did not restore the saved scope")
	}
	closeSettings(s)

	app.Press("id:project.view-switcher")
	app.WaitFor("role:menuitemcheckbox Sources", uiWait)
	if app.Exists("role:menuitemcheckbox Global docs") {
		t.Fatal("global scopes leaked into an overridden project's view menu")
	}
	app.Press("role:menuitemcheckbox Sources")
	app.WaitFor("id:folder-entries >> text:app.ts", uiWait)
	app.Find("id:folder-entries >> text:util.ts")
	if app.Exists("id:folder-entries >> text:app.test.ts") || app.Exists("id:folder-entries >> text:note.txt") {
		t.Fatal("Project scope included unmatched files")
	}
	if app.Find("id:folder-entries >> role:treeitem app.ts >> id:project-entry-color").Style.Background != core.RGB(0x112233).Faded(.09) {
		t.Fatal("the applied scope rule did not color the project view")
	}
	app.DoublePress("id:folder-entries >> text:app.ts")
	app.WaitFor("id:document-editor", uiWait)

	s = open()
	if s.Find(prefix+"name").Text != "Sources" {
		t.Fatal("reopening Settings lost the saved project scope")
	}
	for range 24 {
		s.Press(prefix + "add")
	}
	s.WaitUntil(uiWait, func() bool {
		option := s.Find(prefix + "list >> role:option \"Scope 24\"").Bounds()
		list := s.Find(prefix + "list").Bounds()
		return option.Origin.Y >= list.Origin.Y && option.Origin.Y+option.Size.Height <= list.Origin.Y+list.Size.Height+1
	})
	s.Focus(prefix + "list")
	s.Key("Home")
	if s.Find(prefix+"name").Text != "Sources" {
		t.Fatal("Home did not select the first scope")
	}
	s.Press("id:settings.reset")
	s.Resize(900, 700)
	window := s.Find("id:settings.window").Bounds()
	for _, id := range []string{"pane", "name", "pattern", "hint"} {
		bounds := s.Find(prefix + id).Bounds()
		if bounds.Origin.X < 0 || bounds.Origin.X+bounds.Size.Width > window.Size.Width || bounds.Origin.Y+bounds.Size.Height > window.Size.Height {
			t.Fatalf("%s overflowed the minimum Settings window", id)
		}
	}
	s.Press(prefix + "global")
	if s.Find(prefix+"name").Text != "Global docs" {
		t.Fatalf("Apply lost the global scope, current %q", s.Find(prefix+"name").Text)
	}
	s.Press(prefix + "project")
	s.Press(prefix + "remove")
	s.WaitFor(prefix+"empty", uiWait)
	s.Press("id:settings.apply")
	closeSettings(s)
	app.WaitFor("id:folder-entries >> text:Nothing to show in this view", uiWait)
	app.Press("id:project.view-switcher")
	if app.Exists("role:menuitemcheckbox Sources") {
		t.Fatal("deleted scope stayed in the project menu")
	}
	app.Press("role:menuitemcheckbox Project")
	app.WaitFor("id:folder-entries >> text:note.txt", uiWait)
	s = open()
	s.WaitFor(prefix+"empty", uiWait)
	closeSettings(s)
}

func TestScopesProjectInheritanceAndMerge(t *testing.T) {
	global := []workspace.NamedScope{{Name: "Docs", Pattern: "file:*.md"}}
	state := fileColorSettings{GlobalScopes: global}
	saved := state.scopesDraft("/one")
	if !slices.Equal(saved.values(true), global) || saved.dirty(saved) {
		t.Fatal("new project did not inherit global scopes")
	}
	draft := saved
	draft.scoped = false
	draft = draft.withValues([]workspace.NamedScope{{Name: "Readme", Pattern: "file:README.md"}}, saved)
	if !slices.Equal(draft.values(true), global) {
		t.Fatal("unapplied global scopes changed the inherited project draft")
	}
	draft.scoped = true
	draft = draft.withValues([]workspace.NamedScope{}, saved)
	draft.write(&state, saved, "/one")
	if state.scopes("/one") == nil || len(state.scopes("/one")) != 0 || state.scopes("/two")[0].Name != "Readme" {
		t.Fatal("an empty project override or the global scopes were lost")
	}
	if global[0].Name != "Docs" {
		t.Fatal("draft editing mutated the saved global slice")
	}
	for _, tc := range []struct {
		name                   string
		saved, edited, current []workspace.NamedScope
		want                   []workspace.NamedScope
	}{
		{"concurrent add", global, []workspace.NamedScope{}, append(slices.Clone(global), workspace.NamedScope{Name: "note.txt", Pattern: "file:note.txt"}), []workspace.NamedScope{{Name: "note.txt", Pattern: "file:note.txt"}}},
		{"concurrent pattern", global, append(slices.Clone(global), workspace.NamedScope{Name: "Code", Pattern: "file:*.go"}), []workspace.NamedScope{{Name: "Docs", Pattern: "file:README.md"}}, []workspace.NamedScope{{Name: "Docs", Pattern: "file:README.md"}, {Name: "Code", Pattern: "file:*.go"}}},
		{"concurrent removal", global, append(slices.Clone(global), workspace.NamedScope{Name: "Code", Pattern: "file:*.go"}), nil, []workspace.NamedScope{{Name: "Code", Pattern: "file:*.go"}}},
		{"edited pattern", global, []workspace.NamedScope{{Name: "Docs", Pattern: "file:docs//*"}}, []workspace.NamedScope{{Name: "Docs", Pattern: "file:README.md"}}, []workspace.NamedScope{{Name: "Docs", Pattern: "file:docs//*"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := mergeProjectScopes(tc.saved, tc.edited, tc.current); !slices.Equal(got, tc.want) {
				t.Fatalf("merged scopes = %v, want %v", got, tc.want)
			}
		})
	}
}
