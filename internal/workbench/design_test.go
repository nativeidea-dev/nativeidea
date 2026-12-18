package workbench

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/locales"
	"github.com/nativeidea-dev/nativeidea/resources"
)

// Keep the project, file and window size fixed for visual comparisons.
func TestIslandsWindow(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("captures native macOS pixels")
	}
	project := filepath.Join(t.TempDir(), "ledger")
	for _, dir := range []string{"cmd", "internal"} {
		if err := os.MkdirAll(filepath.Join(project, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{
		"main.go": "package main\n\nimport \"fmt\"\n\n// Balance returns the total of the recorded entries.\nfunc Balance(entries []int) int {\n\ttotal := 0\n\tfor _, entry := range entries {\n\t\ttotal += entry\n\t}\n\treturn total\n}\n\nfunc main() {\n\tfmt.Println(Balance([]int{12, 8, -3}))\n}\n",
		"go.mod":  "module ledger\n\ngo 1.27\n", "README.md": "# Ledger\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(project, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	// The packaged app registers these before mounting its root. Target
	// tests mount the supplied root directly instead of calling main.
	for _, name := range []string{"Inter.ttf", "JetBrainsMono.ttf"} {
		data, err := resources.Fonts.ReadFile("fonts/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if err = nsgotest.RegisterFont(data); err != nil {
			t.Fatal(err)
		}
	}
	var w *workbench
	var tr locales.Messages
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		w = newWorkbench(cx)
		tr = locales.For(cx)
		return w.view()
	}, nsgotest.Size(1120, 760))
	app.Screenshot("welcome")
	app.Press("id:welcome.customize")
	app.Press("id:appearance.theme")
	app.WaitFor("role:option "+strconv.Quote(tr.HighContrast()), uiWait)
	app.Screenshot("welcome-themes")
	app.Press("role:option " + strconv.Quote(tr.IslandsDark()))
	app.Press("id:welcome.projects")
	app.Screenshot("welcome-dark")
	app.Post(func() { openTrustedFixture(t, w, project) })
	app.WaitFor("id:folder-entries >> text:main.go", uiWait)
	app.DoublePress("id:folder-entries >> text:main.go")
	app.WaitFor("id:document-editor >> text:package main", uiWait)
	app.Advance(250 * time.Millisecond)
	app.WaitFor("id:editor-gutter-icon", uiWait)
	app.Advance(500 * time.Millisecond)
	hint := "id:editor-usage-hint >> text:" + strconv.Quote(tr.CodeVisionOneUsage())
	app.WaitFor(hint, goLanguageWait)
	app.WaitFor("id:editor-lsp.status", uiWait)
	if got := app.Find("id:editor-indentation").Text; got != tr.EditorTabsIndent("4") {
		t.Errorf("Go indentation label = %q", got)
	}
	app.WaitUntil(uiWait, func() bool {
		run := app.Find("id:editor-gutter-icon").Bounds()
		main := app.Find("id:editor-text >> text:func main").Bounds()
		return run.Origin.Y == main.Origin.Y
	})
	captureActions := func(name string) {
		t.Helper()
		app.Key("mod+shift+a")
		app.WaitFor(actionQuery, uiWait)
		app.Type(actionQuery, tr.ViewMenu())
		app.WaitFor("role:option "+strconv.Quote(tr.ShowToolNames()), uiWait)
		dialog := app.Find("id:find-action")
		if dialog.Frame.Size.Width != 700 || dialog.Frame.Origin.Y < 67 || dialog.Frame.Origin.Y > 70 {
			t.Errorf("Find Action at 1120 × 760 has frame %v", dialog.Frame)
		}
		app.Screenshot(name)
		app.Key("Escape")
		app.WaitForGone(actionQuery, uiWait)
	}
	assertSize := func(title, tabs, status, stripeWidth, gap, radius core.Points) {
		t.Helper()
		pane, editor := app.Find("id:project-pane"), app.Find("id:editor-island")
		for _, part := range []struct {
			name      string
			got, want core.Points
		}{
			{"title bar height", app.Find("id:titlebar").Frame.Size.Height, title},
			{"tab bar height", app.Find("id:tab-bar").Frame.Size.Height, tabs},
			{"status bar height", app.Find("id:status-bar").Frame.Size.Height, status},
			{"project pane width", pane.Frame.Size.Width, 240},
			{"stripe width", pane.Bounds().Origin.X, stripeWidth},
			{"island gap", editor.Bounds().Origin.X - pane.Bounds().Origin.X - pane.Frame.Size.Width, gap},
			{"island radius", editor.Style.CornerRadius, radius},
		} {
			if part.got != part.want {
				t.Errorf("%s = %v pt, want %v pt", part.name, part.got, part.want)
			}
		}
	}
	assertSize(40, 40, 30, 40, 6, 10)
	const editor, more = "id:document-editor", "id:editor.tabActions"
	const split, menu = "id:editor.splitRight", "id:" + popupMenuID
	const horizontal, scrollbar = "id:editor-horizontal-scroll", "id:editor-horizontal-bar"
	splitBounds, moreBounds := app.Find(split).Bounds(), app.Find(more).Bounds()
	if splitBounds.Size != (core.Size{Width: 20, Height: 20}) || moreBounds.Size != splitBounds.Size ||
		moreBounds.Origin.X-splitBounds.Origin.X-splitBounds.Size.Width != 2 {
		t.Fatalf("editor toolbar split at %v and menu at %v", splitBounds, moreBounds)
	}
	if p := app.Find(editor).Bounds().Origin; p != (core.Point{X: 286, Y: 80}) {
		t.Errorf("editor starts at %v, want 286,80", p)
	}
	if app.Exists(scrollbar) {
		t.Errorf("short file shows a horizontal scrollbar: editor %v; gutter %v; viewport %v; text %v",
			app.Find(editor).Bounds(), app.Find("id:editor-gutter").Bounds(),
			app.Find(horizontal).Bounds(), app.Find("id:editor-text").Bounds())
	}
	app.Key("mod+1")
	takeExecutionScreenshot(t, app, "workbench-dark")
	app.Press(more)
	label := func(s string) string { return menu + " >> label:" + strconv.Quote(s) }
	app.WaitFor(label(tr.Close()), uiWait)
	popup := app.Find(menu).Bounds()
	if popup.Origin.X+popup.Size.Width != moreBounds.Origin.X+moreBounds.Size.Width ||
		popup.Origin.Y != moreBounds.Origin.Y+moreBounds.Size.Height+4 {
		t.Errorf("tab menu at %v for its anchor %v", popup, moreBounds)
	}
	takeExecutionScreenshot(t, app, "editor-tab-actions-dark")
	app.Key("Escape")
	app.WaitForGone(menu, uiWait)
	app.RightClick("id:document-tab")
	app.WaitFor(label(tr.SplitRight()), uiWait)
	chooseWorkbenchMenu(app, tr.TabOpenIn(), tr.TabOpenProjectView())
	app.WaitForGone(menu, uiWait)
	app.WaitUntil(uiWait, func() bool {
		return !app.Find("label:" + strconv.Quote(tr.CodeEditor())).Focused
	})
	captureActions("find-action-dark")
	for _, scheme := range []struct {
		id, label, screenshot string
		surface               uint32
	}{
		{"appearance.high-contrast", tr.HighContrast(), "workbench-high-contrast", 0x000000},
		{"appearance.solarized-light", tr.SolarizedLight(), "workbench-solarized-light", 0xfdf6e3},
		{"appearance.solarized-dark", tr.SolarizedDark(), "workbench-solarized-dark", 0x002b36},
	} {
		chooseActionByID(t, app, scheme.id)
		for _, part := range []string{"id:editor-island", "id:project-pane"} {
			if bg := app.Find(part).Style.Background; bg != core.RGB(scheme.surface) {
				t.Fatalf("%s in %s has fill %#x, want %#x", part, scheme.label, bg, core.RGB(scheme.surface))
			}
		}
		app.Screenshot(scheme.screenshot)
		if scheme.label == tr.HighContrast() {
			captureActions("find-action-high-contrast")
		}
	}
	chooseActionByID(t, app, "appearance.light")
	takeExecutionScreenshot(t, app, "workbench")
	captureActions("find-action-light")
	app.ChooseMenu(tr.ViewMenu(), tr.Appearance(), tr.CompactMode())
	assertSize(32, 32, 24, 32, 4, 8)
	app.Screenshot("workbench-compact")
	chooseActionByID(t, app, "appearance.toolNames")
	app.Screenshot("workbench-named-compact")
	captureActions("find-action-compact")
	app.ChooseMenu(tr.ViewMenu(), tr.Appearance(), tr.CompactMode())
	input := "label:" + strconv.Quote(tr.CodeEditor())
	app.Focus(input)
	app.Commit(input, "// "+strings.Repeat("long line ", 60)+"\n")
	app.WaitFor(scrollbar, uiWait)
	app.Scroll(horizontal, 160)
	var x core.Points
	app.WaitUntil(uiWait, func() bool {
		app.Post(func() { x = w.active.Get().ref.ScrollOffset().X })
		return x > 0
	})
	app.Key("mod+z")
	app.WaitForGone(scrollbar, uiWait)
	chooseActionByID(t, app, codeVisionID)
	app.WaitForGone("id:editor-usage-hint", uiWait)
	chooseActionByID(t, app, codeVisionID)
	app.Advance(500 * time.Millisecond)
	app.WaitFor(hint, goLanguageWait)
	app.Press(hint)
	app.WaitFor("id:usages-tool-window", uiWait)
	app.Press("id:editor-inspection")
	app.WaitFor("id:problems.empty", uiWait)
	app.ChooseMenu(tr.FileMenu(), tr.CloseProject())
	app.WaitFor("id:recent.search", uiWait)
	app.Screenshot("welcome-recent")
}

// Start with a preference written by the original three-choice implementation.
// Exercise the localized picker and system appearance updates on the mounted UI.
func TestStoredAppearanceAndSystemChanges(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("controls the headless host's system appearance")
	}
	env := core.Environment{Locale: "zh-CN", OS: core.OSMacOS, Idiom: core.IdiomDesktop, Dark: true}
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		core.NewPersisted(cx, "appearance", core.AppearanceSystem, core.PersistOptions{}).Set(core.AppearanceDark)
		return Root(cx)
	}, nsgotest.Environment(env))
	check := func(sidebar, content uint32) {
		t.Helper()
		for _, part := range []struct {
			id   string
			fill uint32
		}{{"id:welcome", sidebar}, {"id:welcome-content", content}} {
			if got := app.Find(part.id).Style.Background; got != core.RGB(part.fill) {
				t.Fatalf("%s fill = %#x, want %#x", part.id, got, core.RGB(part.fill))
			}
		}
	}
	check(0x212326, 0x191a1c)
	tr := locales.In(env.Locale)
	app.Press("id:welcome.customize")
	for _, option := range []struct {
		name             string
		sidebar, content uint32
	}{
		{tr.HighContrast(), 0x0e0f11, 0x000000},
		{tr.SolarizedLight(), 0xeee8d5, 0xfdf6e3},
		{tr.SolarizedDark(), 0x073642, 0x002b36},
	} {
		app.Press("id:appearance.theme")
		app.Press("role:option " + strconv.Quote(option.name))
		check(option.sidebar, option.content)
		assertThemePicker(t, app.Find("id:appearance.theme"), option.name, false)
	}
	env.Dark = false
	app.SetEnvironment(env)
	app.Press("id:appearance.sync")
	if !app.Find("id:appearance.sync").Props.Checked {
		t.Fatal("Sync with OS was not checked")
	}
	check(0xf7f8f9, 0xffffff)
	assertThemePicker(t, app.Find("id:appearance.theme"), tr.IslandsLight(), true)
	env.Dark = true
	app.SetEnvironment(env)
	check(0x212326, 0x191a1c)
	assertThemePicker(t, app.Find("id:appearance.theme"), tr.IslandsDark(), true)
	env.Dark = false
	app.SetEnvironment(env)
	check(0xf7f8f9, 0xffffff)
	assertThemePicker(t, app.Find("id:appearance.theme"), tr.IslandsLight(), true)
	app.Press("id:appearance.sync")
	check(0x073642, 0x002b36)
	assertThemePicker(t, app.Find("id:appearance.theme"), tr.SolarizedDark(), false)
}

func assertThemePicker(t *testing.T, picker *nsgotest.View, name string, disabled bool) {
	t.Helper()
	if p := picker.Props; p.Value.Text != name || p.Disabled != disabled {
		t.Fatalf("theme picker = %q, disabled = %t, want %q, disabled = %t", p.Value.Text, p.Disabled, name, disabled)
	}
}
