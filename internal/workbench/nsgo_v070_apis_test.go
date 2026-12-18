package workbench

import (
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestSystemAccentColorReactive(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("drives headless nsgotest.App.SetAccentColor")
	}
	var wb *workbench
	app := startWelcomeFixture(t, func(w *workbench) { wb = w })
	app.Press("id:welcome.customize")

	// Default Islands Blue accent stays intact even when platform reports a system accent.
	app.SetAccentColor(core.RGB(0x11aa55))
	app.WaitFor("id:appearance.accent.system", uiWait)
	if got := wb.cx.Palette().Accent; got != core.RGB(defaultAccent) {
		t.Fatalf("default accent changed unexpectedly to %#x, want Islands Blue %#x", got, core.RGB(defaultAccent))
	}

	// Selecting Follow System accent adopts core.Env.AccentColor() reactively.
	app.Press("id:appearance.accent.system")
	app.WaitUntil(uiWait, func() bool { return wb.cx.Palette().Accent == core.RGB(0x11aa55) })

	// Live OS system accent update propagates automatically.
	app.SetAccentColor(core.RGB(0xcc4422))
	app.WaitUntil(uiWait, func() bool { return wb.cx.Palette().Accent == core.RGB(0xcc4422) })

	// Switching back to an explicit preset stops following system accent.
	app.Press("id:appearance.accent.blue")
	app.WaitUntil(uiWait, func() bool { return wb.cx.Palette().Accent == core.RGB(defaultAccent) })
}

func TestInstalledEditorFontsUsesCoreSystemFonts(t *testing.T) {
	fonts := installedEditorFontsWith(func() []core.SystemFontFamily {
		return []core.SystemFontFamily{
			{Name: "Fira Code", Monospace: true},
			{Name: "SF Pro", Monospace: false},
			{Name: ".AppleSystemUIFont", Monospace: false},
			{Name: "inter", Monospace: false},
		}
	})
	var names []string
	fixedByName := map[string]bool{}
	for _, f := range fonts {
		names = append(names, f.name)
		fixedByName[f.name] = f.fixed
	}
	for _, want := range []string{"Fira Code", uiFont, codeFont, "SF Pro"} {
		if _, ok := fixedByName[want]; !ok {
			t.Fatalf("missing font %q in %v", want, names)
		}
	}
	if !fixedByName["Fira Code"] || !fixedByName[codeFont] {
		t.Fatalf("expected Fira Code and %s to be fixed-pitch: %+v", codeFont, fixedByName)
	}
	if fixedByName["SF Pro"] || fixedByName[uiFont] {
		t.Fatalf("expected SF Pro and %s to be proportional: %+v", uiFont, fixedByName)
	}
	if _, ok := fixedByName[".AppleSystemUIFont"]; ok {
		t.Fatalf("internal dot-prefixed font should be filtered: %v", names)
	}
}

func TestTerminalOSCNotification(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless terminal OSC notification test")
	}
	dir := t.TempDir()
	writeSearchFixture(t, dir, "README.md", "# demo\n")

	var wb *workbench
	app := startWelcomeFixture(t, func(w *workbench) {
		wb = w
		openTrustedFixture(t, w, dir)
	})
	app.WaitFor("id:project-pane", uiWait)
	app.WaitUntil(uiWait, func() bool { return wb.project.Get() != nil })

	tree := wb.project.Get()
	var tab *terminalTab
	app.Post(func() {
		tab = wb.newTerminalTab(tree, tree.terminals.layout.Get().firstGroup(), "", "Local", nil)
		opts := wb.terminalOptions(wb.cx, tree.ctx, tree, tab, wb.terminalPreferences.Get())
		if opts.OnNotification == nil {
			t.Errorf("terminalOptions.OnNotification is nil")
			return
		}
		opts.OnNotification("Build Complete", "All tests passed")
	})

	app.WaitUntil(uiWait, func() bool {
		items := tree.notifications.items.Get()
		for _, item := range items {
			if item.title == "Build Complete" && item.body == "All tests passed" {
				return true
			}
		}
		return false
	})
	if !tab.unseenDone.Get() {
		t.Fatal("expected unseenDone=true when terminal is not showing")
	}
}
