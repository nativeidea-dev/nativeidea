package workbench

import (
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func TestConsolePreferencesNormalizeAndApply(t *testing.T) {
	preferences := normalizeConsolePreferences(consolePreferences{
		OverrideBuffer: true,
		BufferKB:       8,
		Encoding:       "unknown",
		FoldPatterns:   []string{" first ", "", "first", "second"},
		LogColors:      consoleLogColors{Error: "invalid"},
	})
	if preferences.BufferKB != consoleDefaultBufferKB || preferences.Encoding != "UTF-8" ||
		!slicesEqual(preferences.FoldPatterns, []string{"first", "second"}) || preferences.LogColors.Error != "red" {
		t.Fatalf("normalized console preferences = %#v", preferences)
	}

	root := t.TempDir()
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(960, 640))
	settings := openSettingsPage(t, app, "Console")
	settings.WaitFor("id:build.console", uiWait)
	if !settings.Find("id:settings.console.overrideBuffer").Props.Checked ||
		settings.Find("id:settings.console.bufferKB >> role:spinbutton").Props.Value.Text != "1024" {
		t.Fatalf("Console defaults did not match expected values, checked=%t buffer=%q",
			settings.Find("id:settings.console.overrideBuffer").Props.Checked,
			settings.Find("id:settings.console.bufferKB >> role:spinbutton").Props.Value.Text)
	}
	settings.Press("id:settings.console.softWrap")
	settings.Press("id:settings.console.logColors.enabled")
	settings.Press("id:settings.console.encoding")
	settings.Press("role:option GBK")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	if preferences := w.effectiveConsolePreferences(root); preferences.SoftWrap || preferences.LogColors.Enabled || preferences.Encoding != "UTF-8" {
		t.Fatal("Cancel persisted the Console draft")
	}

	settings = openSettingsPage(t, app, "Console")
	settings.Press("id:settings.console.softWrap")
	settings.Press("id:settings.console.logColors.enabled")
	settings.Press("id:settings.console.encoding")
	settings.Press("role:option GBK")
	buffer := "id:settings.console.bufferKB >> role:spinbutton"
	settings.Clear(buffer)
	settings.Type(buffer, "2048")
	settings.Key("Enter")
	settings.Press("id:settings.apply")
	var applied consolePreferences
	app.Post(func() {
		applied = w.effectiveConsolePreferences(root)
	})
	app.Settle()
	if !applied.SoftWrap || !applied.LogColors.Enabled || applied.Encoding != "GBK" || applied.BufferKB != 2048 {
		t.Fatal("Apply did not persist Console preferences")
	}
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	settings = openSettingsPage(t, app, "Console")
	if !settings.Find("id:settings.console.softWrap").Props.Checked || !settings.Find("id:settings.console.logColors.enabled").Props.Checked ||
		settings.Find("id:settings.console.encoding").Props.Value.Text != "GBK" ||
		settings.Find("id:settings.console.bufferKB >> role:spinbutton").Props.Value.Text != "2048" {
		t.Fatal("reopening Console settings did not restore applied preferences")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func slicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for index := range a {
		if a[index] != b[index] {
			return false
		}
	}
	return true
}

func TestConsoleOutputLinesFoldingAndColors(t *testing.T) {
	output := []runOutput{{stream: workspace.GoStdout, text: "header\nWARN first\nWARN second\n"},
		{stream: workspace.GoSystem, text: "[ERROR] system\n"}}
	lines := consoleOutputLines(output)
	if len(lines) != 4 || lines[3].text != "[ERROR] system" {
		t.Fatalf("console output lines = %#v", lines)
	}
	rows := consoleDisplayRows(lines, []string{"WARN"}, nil)
	if len(rows) != 2 || rows[0].foldCount != 2 || !rows[0].foldAttached || rows[1].line != 3 {
		t.Fatalf("folded rows = %#v", rows)
	}
	rows = consoleDisplayRows(lines, []string{"WARN"}, map[int]bool{1: true})
	if len(rows) != 4 || !rows[0].foldExpanded || !rows[0].foldAttached || rows[0].foldCount != 2 {
		t.Fatalf("expanded rows = %#v", rows)
	}
	if got := consoleLogLevelColor(`{"severity":"error"}`, defaultConsoleLogColors); got != "red" {
		t.Fatalf("explicit error level color = %q", got)
	}
	if got := consoleLogLevelColor("ordinary prose mentions error without a marker", defaultConsoleLogColors); got != "" {
		t.Fatalf("prose was colored as a log line with level %q", got)
	}
	if got := consoleLogLevelColor("[Warn] disk is almost full", defaultConsoleLogColors); got != "yellow" {
		t.Fatalf("warning marker color = %q", got)
	}
	trimmed := trimRunOutput([]runOutput{{text: strings.Repeat("x\n", maxConsoleLines+1)}}, 0)
	if strings.Count(plainRunOutput(trimmed), "\n") >= maxConsoleLines+1 {
		t.Fatal("line-cap trimming retained more than the configured console maximum")
	}
	text := "first\nsecond\nthird"
	trimmed = trimRunOutput([]runOutput{{text: text}}, utf16ConsoleLength("third"))
	if got := plainRunOutput(trimmed); got != "third" {
		t.Fatalf("character-cap trimming = %q", got)
	}
	trimmed = trimRunOutput([]runOutput{{stream: workspace.GoStdout, text: "first"},
		{stream: workspace.GoStdout, text: "\nsecond\nthird"}}, utf16ConsoleLength("third"))
	if got := plainRunOutput(trimmed); got != "third" {
		t.Fatalf("character-cap trimming across chunks = %q", got)
	}
	trimmed = trimRunOutputLines([]runOutput{{text: "first"}, {text: "\nsecond\nthird"}}, 2)
	if got := plainRunOutput(trimmed); got != "third" {
		t.Fatalf("line trimming across chunks = %q", got)
	}
}
