package workbench

import (
	"testing"

	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestSettingsTODOPatternsAndFilters(t *testing.T) {
	app := startWelcomeFixture(t, nil)
	settings := openSettingsPage(t, app, "TODO")
	settings.WaitFor("id:editor.todo", uiWait)
	settings.WaitFor("id:settings.todo.pattern.0.keyword", uiWait)
	if settings.Find("id:settings.todo.pattern.0.keyword").Text != "TODO" {
		t.Fatalf("default TODO pattern = %q, want TODO", settings.Find("id:settings.todo.pattern.0.keyword").Text)
	}

	settings.Press("id:settings.todo.caseSensitive")
	settings.Press("id:settings.todo.addPattern")
	const keyword = "id:settings.todo.pattern.4.keyword"
	const color = "id:settings.todo.pattern.4.color"
	settings.WaitFor(keyword, uiWait)
	settings.Clear(keyword)
	settings.Type(keyword, "REVIEW")
	settings.Press(color)
	settings.Press("role:option Violet")
	settings.Press("id:settings.apply")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	settings = openSettingsPage(t, app, "TODO")
	if settings.Find("id:settings.todo.caseSensitive").Props.Checked {
		t.Fatal("applying TODO settings did not change case sensitivity")
	}
	if got := settings.Find(keyword).Text; got != "REVIEW" {
		t.Fatalf("persisted TODO pattern = %q, want REVIEW", got)
	}
	if got := settings.Find(color).Props.Value.Text; got != "Violet" {
		t.Fatalf("persisted TODO colour = %q, want Violet", got)
	}

	settings.Press("id:settings.todo.addFilter")
	const dialog = "id:settings.todo.filterDialog"
	settings.WaitFor(dialog, uiWait)
	if nsgotest.Target() == "macos" {
		settings.Screenshot("settings-todo-filter")
	}
	settings.Press(dialog + " >> role:button Close")
	settings.WaitForGone(dialog, uiWait)
	settings.Press("id:settings.todo.addFilter")
	settings.Type("id:settings.todo.filter.name", "Review")
	settings.Press("id:settings.todo.filter.pattern.todo")
	settings.Focus("id:settings.todo.filter.name")
	settings.Key("Enter")
	settings.WaitForGone(dialog, uiWait)
	settings.Press("id:settings.apply")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	settings = openSettingsPage(t, app, "TODO")
	settings.WaitFor("id:settings.todo.filters >> text:Review", uiWait)
	settings.Clear(keyword)
	settings.Type(keyword, "OTHER")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	settings = openSettingsPage(t, app, "TODO")
	if got := settings.Find(keyword).Text; got != "REVIEW" {
		t.Fatalf("cancelling the pattern edit left %q, want REVIEW", got)
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}
