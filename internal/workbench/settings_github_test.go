package workbench

import "testing"

func TestGitHubReviewSettingsApplyCancelResetAndReopen(t *testing.T) {
	app := startWelcomeFixture(t, nil)
	settings := openSettingsPage(t, app, "GitHub")
	const option = "id:settings.github.autoMarkViewed"
	if settings.Find(option).Props.Checked {
		t.Fatal("Automatically mark opened files as viewed is enabled by default")
	}
	settings.Press(option)
	if settings.Find("id:settings.apply").Props.Disabled {
		t.Fatal("changing GitHub review settings did not enable Apply")
	}
	settings.Press("id:settings.reset")
	if settings.Find(option).Props.Checked {
		t.Fatal("Reset did not restore the GitHub review default")
	}
	settings.Press(option)
	settings.Press("id:settings.apply")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	settings = openSettingsPage(t, app, "GitHub")
	if !settings.Find(option).Props.Checked {
		t.Fatal("applied GitHub review setting did not persist after reopening")
	}
	settings.Press(option)
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	settings = openSettingsPage(t, app, "GitHub")
	if !settings.Find(option).Props.Checked {
		t.Fatal("Cancel did not preserve the persisted GitHub review setting")
	}
	settings.Press(option)
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	settings = openSettingsPage(t, app, "GitHub")
	if settings.Find(option).Props.Checked {
		t.Fatal("OK did not persist the reverted GitHub review setting")
	}
}
