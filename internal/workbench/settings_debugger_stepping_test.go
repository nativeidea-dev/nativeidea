package workbench

import (
	"slices"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func TestDebuggerSteppingSettingsSearch(t *testing.T) {
	items := settingsSections(locales.In("en"), "do not step into library scripts", true, fileIconThemeSettings{}, actionCatalog{})
	if !settingsContainsPage(items, debuggerSteppingSettingsPage) {
		t.Fatalf("search did not return the Stepping page: %#v", items)
	}
	terms := debuggerSteppingSearchTerms(locales.In("zh-Hans"))
	if !slices.Contains(terms, "Do not step into library scripts") || !slices.Contains(terms, "justmycode") {
		t.Fatalf("Stepping search terms do not cover English labels and adapter options: %v", terms)
	}
	if !strings.Contains(locales.In("zh-Hans").SettingsDebuggerSkipLibraryCodeHint(), "Python") {
		t.Fatal("the translated adapter hint is missing Python support details")
	}
}

func TestDebuggerSteppingSettingsApplyCancelResetAndScopes(t *testing.T) {
	root := t.TempDir()
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.setAppearance(islandsDark)
		openTrustedFixture(t, w, root)
		w.settingsPage = debuggerSteppingSettingsPage
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(982, 720))
	const prefix = "id:settings.debugger.stepping."
	open := func() *nsgotest.Surface {
		app.Key("mod+,")
		s := app.Surface("id:settings.window")
		s.WaitFor(prefix+"skipLibraryCode", uiWait)
		return s
	}

	s := open()
	if !s.Find(prefix + "skipLibraryCode").Props.Checked {
		t.Fatal("default skip-library-code preference is disabled")
	}
	if nsgotest.Target() == "macos" {
		if captureIsBlack(s.Capture()) {
			window := orderWelcomeCaptureWindow(t, 0, "Settings")
			defer orderWelcomeCaptureWindow(t, window, "")
		}
		s.Screenshot("settings-debugger-stepping")
	}
	s.Press(prefix + "skipLibraryCode")
	s.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	if !w.effectiveDebuggerSteppingPreferences(root).SkipLibraryCode {
		t.Fatal("Cancel persisted the project stepping draft")
	}

	s = open()
	s.Press(prefix + "skipLibraryCode")
	s.Press("id:settings.apply")
	if w.effectiveDebuggerSteppingPreferences(root).SkipLibraryCode ||
		!w.effectiveDebuggerSteppingPreferences("another-project").SkipLibraryCode {
		t.Fatal("Apply did not save the project-only stepping override")
	}
	s.Press(prefix + "global")
	if !s.Find(prefix + "skipLibraryCode").Props.Checked {
		t.Fatal("the project override changed the global stepping preference")
	}
	s.Press(prefix + "skipLibraryCode")
	s.Press("id:settings.apply")
	if w.effectiveDebuggerSteppingPreferences(root).SkipLibraryCode ||
		w.effectiveDebuggerSteppingPreferences("another-project").SkipLibraryCode {
		t.Fatal("a global change did not preserve the project override")
	}
	s.Press(prefix + "skipLibraryCode")
	s.Press("id:settings.apply")
	if w.effectiveDebuggerSteppingPreferences(root).SkipLibraryCode ||
		!w.effectiveDebuggerSteppingPreferences("another-project").SkipLibraryCode {
		t.Fatal("a later global change overwrote the project override")
	}

	s.Press(prefix + "project")
	if s.Find(prefix + "skipLibraryCode").Props.Checked {
		t.Fatal("reopening Settings lost the project override")
	}
	s.Press(prefix + "skipLibraryCode")
	s.Press("id:settings.reset")
	if s.Find(prefix+"skipLibraryCode").Props.Checked || !s.Find("id:settings.apply").Props.Disabled {
		t.Fatal("Reset did not restore the saved project stepping preference")
	}
	s.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}
