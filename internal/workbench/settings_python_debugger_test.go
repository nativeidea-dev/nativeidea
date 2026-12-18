package workbench

import (
	"slices"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func TestPythonDebuggerSettingsSearch(t *testing.T) {
	items := settingsSections(locales.In("en"), "gevent", true, fileIconThemeSettings{}, actionCatalog{})
	if !settingsContainsPage(items, pythonDebuggerSettingsPage) {
		t.Fatalf("search did not return the Python Debugger page: %#v", items)
	}
	terms := pythonDebuggerSearchTerms(locales.In("zh-Hans"))
	if !slices.Contains(terms, "Python 调试器") || !slices.Contains(terms, "debugpy") {
		t.Fatalf("Python Debugger search terms do not cover translated labels and debugger keywords: %v", terms)
	}
}

func TestPythonDebuggerSettingsApplyCancelResetAndScopes(t *testing.T) {
	root := t.TempDir()
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.setAppearance(islandsDark)
		openTrustedFixture(t, w, root)
		w.settingsPage = pythonDebuggerSettingsPage
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(982, 720))
	const prefix = "id:settings.pythonDebugger."
	open := func() *nsgotest.Surface {
		app.Key("mod+,")
		s := app.Surface("id:settings.window")
		s.WaitFor(prefix+"attachSubprocess", uiWait)
		return s
	}

	s := open()
	if !s.Find(prefix+"attachSubprocess").Props.Checked || s.Find(prefix+"gevent").Props.Checked {
		t.Fatal("Python Debugger defaults do not match expected values")
	}
	s.Press(prefix + "gevent")
	s.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	if w.effectivePythonDebuggerPreferences(root).Gevent {
		t.Fatal("Cancel persisted the project Python Debugger draft")
	}

	s = open()
	s.Press(prefix + "gevent")
	s.Press("id:settings.apply")
	if !w.effectivePythonDebuggerPreferences(root).Gevent ||
		w.effectivePythonDebuggerPreferences("another-project").Gevent {
		t.Fatal("Apply did not save the project-only Gevent override")
	}
	s.Press(prefix + "global")
	if s.Find(prefix+"attachSubprocess").Props.Checked != true || s.Find(prefix+"gevent").Props.Checked {
		t.Fatal("the project override changed global Python Debugger preferences")
	}
	s.Press(prefix + "attachSubprocess")
	s.Press("id:settings.apply")
	if w.effectivePythonDebuggerPreferences(root).AttachSubprocess ||
		w.effectivePythonDebuggerPreferences("another-project").AttachSubprocess ||
		!w.effectivePythonDebuggerPreferences(root).Gevent {
		t.Fatal("a global change overwrote the saved project override or failed to update other projects")
	}

	s.Press(prefix + "project")
	if !s.Find(prefix+"gevent").Props.Checked || s.Find(prefix+"attachSubprocess").Props.Checked {
		t.Fatal("reopening the project scope lost its saved settings or global inheritance")
	}
	s.Press(prefix + "gevent")
	s.Press("id:settings.reset")
	if !s.Find(prefix + "gevent").Props.Checked {
		t.Fatalf("Reset did not restore the saved project Python Debugger preference: gevent=%v", s.Find(prefix+"gevent").Props.Checked)
	}
	if !s.Find("id:settings.apply").Props.Disabled {
		t.Fatalf("Reset left Python Debugger settings dirty")
	}
	s.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}
