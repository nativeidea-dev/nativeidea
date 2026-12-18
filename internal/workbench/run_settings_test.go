package workbench

import (
	"slices"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func TestRunSettingsSearch(t *testing.T) {
	items := settingsSections(locales.In("en"), "termination timeout", true, fileIconThemeSettings{}, actionCatalog{})
	if !settingsContainsPage(items, runSettingsPage) {
		t.Fatalf("search did not return the Run/Debug page: %#v", items)
	}
	terms := runSettingsSearchTerms(locales.In("zh-Hans"))
	if !slices.Contains(terms, "运行/调试") || !slices.Contains(terms, "termination") {
		t.Fatalf("Run/Debug search terms do not cover translated labels and runtime keywords: %v", terms)
	}
}

func TestRunSettingsApplyCancelResetAndScopes(t *testing.T) {
	root := t.TempDir()
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.setAppearance(islandsDark)
		openTrustedFixture(t, w, root)
		w.settingsPage = runSettingsPage
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(982, 720))
	const prefix = "id:settings.run."
	open := func() *nsgotest.Surface {
		app.Key("mod+,")
		s := app.Surface("id:settings.window")
		s.WaitFor(prefix+"confirmRerun", uiWait)
		return s
	}

	s := open()
	if !s.Find(prefix+"confirmRerun").Props.Checked || !s.Find(prefix+"confirmTerminate").Props.Checked ||
		!s.Find(prefix+"showOnStart").Props.Checked || s.Find(prefix+"pinTabs").Props.Checked {
		t.Fatal("Run/Debug defaults do not match expected values")
	}
	if s.Find(prefix+"terminationTimeout >> role:spinbutton").Text != "3000" {
		t.Fatalf("default termination timeout = %q, want 3000", s.Find(prefix+"terminationTimeout >> role:spinbutton").Text)
	}
	s.Press(prefix + "pinTabs")
	s.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	if w.effectiveRunPreferences(root).PinTabs {
		t.Fatal("Cancel persisted the project Run/Debug draft")
	}

	s = open()
	s.Press(prefix + "pinTabs")
	replaceNumberSetting(s, prefix+"terminationTimeout >> role:spinbutton", 5000)
	s.Press("id:settings.apply")
	preferences := w.effectiveRunPreferences(root)
	if !preferences.PinTabs || preferences.TerminationTimeout != 5000 {
		t.Fatal("Apply did not save the project Run/Debug overrides")
	}
	s.Press(prefix + "global")
	if s.Find(prefix+"pinTabs").Props.Checked || s.Find(prefix+"terminationTimeout >> role:spinbutton").Text != "3000" {
		t.Fatal("the project Run/Debug override changed the global preferences")
	}
	s.Press(prefix + "confirmRerun")
	s.Press("id:settings.apply")
	if w.effectiveRunPreferences(root).ConfirmRerun || w.effectiveRunPreferences("another-project").ConfirmRerun {
		t.Fatal("a global Run/Debug change did not apply to projects without an override")
	}

	s.Press(prefix + "project")
	if !s.Find(prefix+"pinTabs").Props.Checked || s.Find(prefix+"terminationTimeout >> role:spinbutton").Text != "5000" {
		t.Fatal("reopening the project scope lost its Run/Debug overrides")
	}
	s.Press(prefix + "pinTabs")
	s.Press("id:settings.reset")
	if !s.Find(prefix + "pinTabs").Props.Checked {
		t.Fatal("Reset did not restore the saved project Run/Debug preference")
	}
	if !s.Find("id:settings.apply").Props.Disabled {
		t.Fatal("Reset left the Run/Debug settings dirty")
	}
	s.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}
