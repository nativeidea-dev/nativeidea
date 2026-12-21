package workbench

import (
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestWorkbenchAlertDialogConfirmCancelAndKeyboard(t *testing.T) {
	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) { w = value })

	// 1. Destructive confirmation: Escape cancels, Confirm runs callback, zero OS alerts.
	confirmed := 0
	app.Post(func() {
		w.openConfirmDialog("Delete Item", "This cannot be undone.", "Delete", true, func() {
			confirmed++
		})
	})
	app.WaitFor("id:"+workbenchAlertDialogID, uiWait)
	if alerts := app.Alerts(); len(alerts) != 0 {
		t.Fatalf("unexpected OS alert %+v", alerts)
	}
	if got := app.Find("id:" + workbenchAlertTitleID).Text; got != "Delete Item" {
		t.Fatalf("title = %q, want Delete Item", got)
	}
	if got := app.Find("id:" + workbenchAlertMessageID).Text; got != "This cannot be undone." {
		t.Fatalf("message = %q", got)
	}
	app.Key("Escape")
	app.WaitForGone("id:"+workbenchAlertDialogID, uiWait)
	if confirmed != 0 {
		t.Fatalf("Escape triggered confirm callback (%d)", confirmed)
	}

	// 2. Enter confirms the focused confirm action.
	app.Post(func() {
		w.openConfirmDialog("Delete Item", "Confirm via Enter.", "Delete", true, func() {
			confirmed++
		})
	})
	app.WaitFor("id:"+workbenchAlertDialogID, uiWait)
	app.Key("Enter")
	app.WaitForGone("id:"+workbenchAlertDialogID, uiWait)
	if confirmed != 1 {
		t.Fatalf("Enter confirm count = %d, want 1", confirmed)
	}

	// 3. Multi-action dialog reports exact chosen index.
	chosen := -1
	app.Post(func() {
		w.openAlertDialog(core.AlertConfig{
			Title:      "Choose Action",
			Message:    "Pick one option.",
			Cancelable: true,
			Actions: []core.AlertAction{
				{Label: "Save"},
				{Label: "Keep Editing", Role: core.AlertCancel},
				{Label: "Discard", Role: core.AlertDestructive},
			},
		}, func(choice int) {
			chosen = choice
		})
	})
	app.WaitFor("id:"+workbenchAlertDialogID, uiWait)
	app.Press("id:workbench.alert.action.2")
	app.WaitForGone("id:"+workbenchAlertDialogID, uiWait)
	if chosen != 2 {
		t.Fatalf("chosen action = %d, want 2", chosen)
	}

	// 4. Info dialog renders in NSGo ui.Dialog and closes on OK without using OS alerts.
	app.Post(func() { w.openInfoDialog("Notice", "Operation completed.", "") })
	app.WaitFor("id:"+workbenchAlertDialogID, uiWait)
	if alerts := app.Alerts(); len(alerts) != 0 {
		t.Fatalf("Info dialog used OS alert %+v", alerts)
	}
	app.Press("id:workbench.alert.action.0")
	app.WaitForGone("id:"+workbenchAlertDialogID, uiWait)

	// 5. About NativeIDEA renders in the custom NSGo dialog and closes on OK without using OS alerts.
	app.Post(func() { w.showAboutDialog(w.cx) })
	app.WaitFor("id:about.dialog", uiWait)
	if alerts := app.Alerts(); len(alerts) != 0 {
		t.Fatalf("About dialog used OS alert %+v", alerts)
	}
	app.Press("id:about.ok")
	app.WaitForGone("id:about.dialog", uiWait)
	if nsgotest.Target() != "" {
		app.Settle()
	}
}
