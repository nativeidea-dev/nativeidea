package workbench

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestSpellingTargets(t *testing.T) {
	draft := spellingDraft{Dictionaries: []string{" team.dic ", "team.dic", "application", "project", " "}, Default: "missing.dic"}
	if !slices.Equal(draft.targets(true), []string{"project", "application", "team.dic"}) || draft.target(true) != "project" || draft.target(false) != "application" {
		t.Fatal("dictionary normalization or default fallback differs")
	}
	draft.Default = "team.dic"
	if draft.target(true) != "team.dic" {
		t.Fatal("configured custom default was lost")
	}
	if got := spellingEntries([]string{" Word ", "Word", "word", "", " "}); !slices.Equal(got, []string{"Word", "word"}) {
		t.Fatalf("accepted words normalization = %v", got)
	}
}

func TestSettingsSpelling(t *testing.T) {
	root := t.TempDir()
	root, _ = filepath.EvalSymlinks(root)
	writeSearchFixture(t, root, "note.txt", "A message.\n")
	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) {
		w = value
		w.spellingWords.Set([]string{"Globalword"})
		w.spellingProjectWords.Set(map[string][]string{root: {"Teamword"}, "another-project": {"Isolatedword"}})
		w.spellingDictionaries.Set([]string{"team.dic"})
		w.spellingDefault.Set("team.dic")
		openTrustedFixture(t, w, root)
	})
	app.WaitFor("id:folder-entries >> text:note.txt", uiWait)
	const prefix = "id:settings.spelling."
	s := openSettingsPage(t, app, "Spelling")
	s.WaitFor(prefix+"words.row.0 >> text:Teamword", uiWait)
	if !s.Exists(prefix+"project") || !s.Exists(prefix+"application") || !s.Exists(prefix+"default >> text:team.dic") {
		t.Fatal("project dictionary tabs or custom default are missing")
	}
	if os.Getenv("NATIVEIDEA_SPELLING_SCREENSHOTS") != "" {
		s.Screenshot("native-spelling-settings")
	}
	s.Press(prefix + "dictionaries.add")
	s.Type(prefix+"dictionaries.input", " ./custom.dic ")
	s.Key("Enter")
	s.WaitFor(prefix+"dictionaries.row.1 >> text:./custom.dic", uiWait)
	s.Press(prefix + "default")
	s.Press(prefix + "default.options >> role:option \"./custom.dic\"")
	s.Press(prefix + "words.add")
	s.Type(prefix+"words.input", "localword")
	s.Press(prefix + "application")
	s.WaitFor(prefix+"words.row.0 >> text:Globalword", uiWait)
	s.Press(prefix + "words.add")
	s.Type(prefix+"words.input", " sharedword ")
	s.Press("id:settings.apply")
	s.WaitFor(prefix+"words.row.1 >> text:sharedword", uiWait)
	app.Post(func() {
		if !slices.Equal(w.spellingWords.Get(), []string{"Globalword", "sharedword"}) || !slices.Equal(w.spellingProjectWords.Get()[root], []string{"Teamword", "localword"}) || w.spellingDefault.Get() != "./custom.dic" {
			t.Error("Apply did not commit the active input or scope-switch edit")
		}
		if !slices.Equal(w.spellingProjectWords.Get()["another-project"], []string{"Isolatedword"}) {
			t.Error("Apply changed another project's dictionary")
		}
	})
	if !s.Find("id:settings.apply").Props.Disabled {
		t.Fatal("saved spelling state remains dirty")
	}
	s.Press(prefix + "words.row.0")
	s.Focus(prefix + "words.list")
	s.Key("F2")
	s.Clear(prefix + "words.input")
	s.Type(prefix+"words.input", "discarded")
	s.Key("Escape")
	s.WaitFor(prefix+"words.row.0 >> text:Globalword", uiWait)
	if !s.Exists("id:settings.window") {
		t.Fatal("inline edit Escape closed Settings")
	}
	s.Press(prefix + "words.add")
	s.Type(prefix+"words.input", "canceledword")
	s.Key("Enter")
	s.Press("id:settings.reset")
	s.WaitForGone(prefix+"words.row.2", uiWait)
	s.Press(prefix + "dictionaries.row.1")
	s.Press(prefix + "dictionaries.remove")
	s.WaitFor(prefix+"default >> text:Project dictionary", uiWait)
	s.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	s = openSettingsPage(t, app, "Spelling")
	s.WaitFor(prefix+"default >> text:./custom.dic", uiWait)
	s.WaitFor(prefix+"words.row.1 >> text:localword", uiWait)
	s.Press(prefix + "dictionaries.row.1")
	s.Press(prefix + "dictionaries.remove")
	s.Press("id:settings.apply")
	s.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	s = openSettingsPage(t, app, "Spelling")
	s.WaitFor(prefix+"default >> text:Project dictionary", uiWait)
	s.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func TestSettingsSpellingWelcome(t *testing.T) {
	app := startWelcomeFixture(t, nil)
	s := openSettingsPage(t, app, "Spelling")
	const prefix = "id:settings.spelling."
	s.WaitFor(prefix+"words", uiWait)
	if s.Exists(prefix+"project") || s.Exists(prefix+"application") || !s.Exists(prefix+"default >> text:Application dictionary") {
		t.Fatal("welcome settings dictionary scope differs")
	}
	s.Press(prefix + "words.add")
	s.Type(prefix+"words.input", "word")
	s.Key("Enter")
	s.Press(prefix + "words.add")
	s.Type(prefix+"words.input", " word ")
	s.Key("Enter")
	if s.Exists(prefix + "words.row.1") {
		t.Fatal("duplicate word retained")
	}
	s.Press("id:settings.apply")
	s.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	s = openSettingsPage(t, app, "Natural Languages")
	s.WaitFor("id:settings.naturalLanguages >> text:English (USA, UK)", uiWait)
	s.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func TestSpellingResponsiveLayout(t *testing.T) {
	opts := []nsgotest.Option{nsgotest.Size(1120, 820)}
	if nsgotest.Target() == "" {
		opts = append(opts, welcomeTestEnvironment)
	}
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w := newWorkbench(cx)
		state := w.spellingDraft("/fixture")
		d := &settingsDialog{projectRoot: "/fixture", spelling: core.NewSignalFunc(cx, state, sameSpellingDraft)}
		return core.View{Style: fill, StyleFunc: func() core.Style {
			p := cx.Palette()
			return core.Style{Background: p.Colors["dialog"], Color: p.Text, FontSize: bodySize, FontFamily: uiFont}
		}, Children: []core.Node{withPopupMenu(func(cx *core.Scope) core.Node { return w.spellingSettingsView(cx, d) })}}
	}, opts...)
	for _, width := range []core.Points{1120, 580, 520} {
		app.Resize(width, 820)
		app.Settle()
		page := app.Find("id:settings.spelling").Bounds()
		custom := app.Find("id:settings.spelling.dictionaries").Bounds()
		words := app.Find("id:settings.spelling.words").Bounds()
		if custom.Size.Width < page.Size.Width-64 || words.Size.Width != custom.Size.Width || custom.Origin.X != words.Origin.X || words.Origin.X+words.Size.Width > width {
			t.Fatalf("lists do not fill the %vpt page: page %v custom %v words %v", width, page, custom, words)
		}
		if os.Getenv("NATIVEIDEA_SPELLING_SCREENSHOTS") != "" {
			app.Screenshot("native-spelling-layout-" + strconv.Itoa(int(width)))
		}
	}
}
