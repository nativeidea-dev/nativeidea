package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func TestDeploymentFTPPasswordsUseScopedSecrets(t *testing.T) {
	projectRoot := t.TempDir()
	globalAccount := deploymentFTPPasswordAccount("", "shared")
	projectAccount := deploymentFTPPasswordAccount(projectRoot, "shared")
	if globalAccount == projectAccount || strings.Contains(projectAccount, projectRoot) {
		t.Fatalf("password accounts are not scoped safely: global=%q project=%q", globalAccount, projectAccount)
	}
	draft := deploymentSettingsDraft{
		Global:          workspace.DeploymentSettings{Servers: []workspace.DeploymentServer{{ID: "shared", Kind: workspace.DeploymentFTP}}},
		Project:         workspace.DeploymentSettings{Servers: []workspace.DeploymentServer{{ID: "shared", Kind: workspace.DeploymentFTP}}},
		ProjectOverride: true,
	}
	var gotErr error
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		secrets := cx.Secrets()
		if err := secrets.Set(globalAccount, "global-password"); err != nil {
			gotErr = err
			return nil
		}
		loaded, err := loadDeploymentDraftFTPPasswords(secrets, draft, projectRoot, false)
		if err != nil {
			gotErr = err
			return nil
		}
		if loaded.Global.Servers[0].FTP.Password != "global-password" || loaded.Project.Servers[0].FTP.Password != "global-password" {
			gotErr = errors.New("project settings did not inherit the global password")
			return nil
		}
		if err := secrets.Set(projectAccount, "project-password"); err != nil {
			gotErr = err
			return nil
		}
		loaded, err = loadDeploymentDraftFTPPasswords(secrets, draft, projectRoot, false)
		if err != nil {
			gotErr = err
			return nil
		}
		if loaded.Project.Servers[0].FTP.Password != "project-password" {
			gotErr = errors.New("project password did not override the global password")
			return nil
		}
		previous := map[string]string{globalAccount: "global-password", projectAccount: "project-password"}
		next := map[string]string{globalAccount: "updated-global", projectAccount: "updated-project"}
		if err := persistDeploymentFTPPasswords(secrets, previous, next); err != nil {
			gotErr = err
			return nil
		}
		if value, found, err := secrets.Get(globalAccount); err != nil || !found || value != "updated-global" {
			gotErr = errors.New("global password was not updated")
			return nil
		}
		if err := persistDeploymentFTPPasswords(secrets, next, map[string]string{globalAccount: "updated-global"}); err != nil {
			gotErr = err
			return nil
		}
		if _, found, err := secrets.Get(projectAccount); err != nil || found {
			gotErr = errors.New("removed project password was not deleted")
		}
		return nil
	})
	if gotErr != nil {
		t.Fatal(gotErr)
	}
	if app == nil {
		t.Fatal("nsgotest did not start")
	}
}

func TestFTPDeploymentSettingsMaskAndPersistPassword(t *testing.T) {
	account := deploymentFTPPasswordAccount("", "ftp")
	settings := workspace.DefaultDeploymentSettings()
	settings.Servers = []workspace.DeploymentServer{{
		ID: "ftp", Name: "FTP server", Kind: workspace.DeploymentFTP,
		FTP: workspace.FTPConnection{Host: "ftp.example.test", User: "deploy"},
	}}
	state := workspace.DefaultDeploymentSettingsState()
	state.Global = settings
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		if err := w.deployment.Set(state); err != nil {
			t.Fatal(err)
		}
		w.settingsPage = deploymentSettingsPage
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(982, 720), nsgotest.Secrets(map[string]string{account: "original-password"}))

	open := func() *nsgotest.Surface {
		app.Key("mod+,")
		surface := app.Surface("id:settings.window")
		surface.WaitFor("id:settings.deployment.password", uiWait)
		app.WaitUntil(uiWait, func() bool { return w.settings != nil && !w.settings.busy.Get() })
		if !surface.Find("id:settings.deployment.password").Input.Masked {
			t.Fatal("FTP password input is not masked")
		}
		return surface
	}

	surface := open()
	if got := w.settings.deployment.Get().Global.Servers[0].FTP.Password; got != "original-password" {
		t.Fatalf("loaded FTP password = %q, want the stored secret", got)
	}
	surface.Press("id:settings.deployment.password")
	surface.Clear("id:settings.deployment.password")
	surface.Paste("id:settings.deployment.password", core.PasteEvent{Text: "cancelled-password"})
	surface.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	if value, found := readDeploymentSecret(app, account); !found || value != "original-password" {
		t.Fatalf("Cancel changed the stored FTP password to %q, found=%v", value, found)
	}

	surface = open()
	surface.Press("id:settings.deployment.password")
	surface.Clear("id:settings.deployment.password")
	surface.Paste("id:settings.deployment.password", core.PasteEvent{Text: "updated-password"})
	if got := w.settings.deployment.Get().Global.Servers[0].FTP.Password; got != "updated-password" {
		t.Fatalf("typing FTP password updated draft to %q", got)
	}
	surface.Press("id:settings.apply")
	app.WaitUntil(uiWait, func() bool { return w.settings != nil && !w.settings.busy.Get() })
	if got := w.deployment.Get().Global.Servers[0].FTP.Password; got != "" {
		t.Fatalf("persisted deployment settings retained FTP password %q", got)
	}
	if got := w.settings.deployment.Get().Global.Servers[0].FTP.Password; got != "updated-password" {
		t.Fatalf("settings draft after Apply has FTP password %q", got)
	}
	if value, found := readDeploymentSecret(app, account); !found || value != "updated-password" {
		t.Fatalf("Apply stored FTP password %q, found=%v", value, found)
	}
	surface.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func TestDeploymentSSHProfileSelectionAndCredentialResolution(t *testing.T) {
	root := t.TempDir()
	configuration := workspace.SSHConfiguration{
		ID: "deploy-host", Name: "Deploy host", Host: "deploy.internal", User: "deployer",
		Auth: workspace.SSHAuthenticationPassword, SaveSecret: true,
	}
	state := workspace.DefaultDeploymentSettingsState()
	state.Global.Servers = []workspace.DeploymentServer{{
		ID: "production", Name: "Production", Kind: workspace.DeploymentSFTP,
		SSHConfig: "legacy-deploy-alias", Mappings: []workspace.DeploymentMapping{{Local: ".", Deployment: "."}},
	}}
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		if err := w.deployment.Set(state); err != nil {
			t.Fatal(err)
		}
		if err := w.sshConfigurations.Set([]workspace.SSHConfiguration{configuration}); err != nil {
			t.Fatal(err)
		}
		w.settingsPage = deploymentSettingsPage
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1120, 760),
		nsgotest.Secrets(map[string]string{sshSecretAccount(configuration.ID, configuration.Auth): "saved deployment credential"}))
	const prefix = "id:settings.deployment."
	app.Key("mod+,")
	surface := app.Surface("id:settings.window")
	surface.WaitFor(prefix+"pane", uiWait)
	surface.WaitFor(prefix+"sshProfile", uiWait)
	surface.Press(prefix + "sshProfile")
	surface.WaitFor(prefix+"sshProfile.options", uiWait)
	surface.Press(prefix + "sshProfile.options >> role:option Deploy host · deployer@deploy.internal")
	surface.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	if _, exists := w.deployment.Get().Projects[root]; exists {
		t.Fatal("Cancel persisted a project-scoped SSH profile selection")
	}
	app.Key("mod+,")
	surface = app.Surface("id:settings.window")
	surface.WaitFor(prefix+"sshProfile", uiWait)
	surface.Press(prefix + "sshProfile")
	surface.WaitFor(prefix+"sshProfile.options", uiWait)
	surface.Press(prefix + "sshProfile.options >> role:option Deploy host · deployer@deploy.internal")
	surface.Press("id:settings.apply")
	app.WaitUntil(uiWait, func() bool {
		settings, exists := w.deployment.Get().Projects[root]
		return exists && len(settings.Servers) == 1 && settings.Servers[0].SSHProfileID == configuration.ID
	})

	global := w.deployment.Get().Global.Servers[0]
	project := w.deployment.Get().Projects[root].Servers[0]
	if global.SSHConfig != "legacy-deploy-alias" || global.SSHProfileID != "" {
		t.Fatalf("project profile selection changed global SSH configuration: %#v", global)
	}
	if project.SSHConfig != "legacy-deploy-alias" || project.SSHProfileID != configuration.ID || project.SSHProfile != nil {
		t.Fatalf("project deployment did not retain its host alias or isolate credentials: %#v", project)
	}
	credentials := deploymentCredentialSnapshot{
		Global:            state.Global,
		SSHConfigurations: []workspace.SSHConfiguration{configuration},
	}
	settingsWithSecrets, err := w.deploymentSettingsWithSecrets(w.cx.Secrets(), context.Background(), w.effectiveDeploymentSettings(root), root, credentials)
	if err != nil {
		t.Fatalf("resolve deployment SSH profile credentials: %v", err)
	}
	resolved := settingsWithSecrets.Servers[0].SSHProfile
	if resolved == nil || resolved.Configuration != configuration || resolved.Secret != "saved deployment credential" {
		t.Fatalf("resolved deployment SSH profile = %#v", resolved)
	}
	if _, err := loadDeploymentSSHProfiles(w.cx.Secrets(), context.Background(), workspace.DeploymentSettings{Servers: []workspace.DeploymentServer{{Kind: workspace.DeploymentSFTP, SSHProfileID: "removed"}}}, []workspace.SSHConfiguration{configuration}); err == nil {
		t.Fatal("removed SSH profile was accepted")
	}
	encoded, err := json.Marshal(w.deployment.Get())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "saved deployment credential") || strings.Contains(string(encoded), `"SSHProfile"`) {
		t.Fatalf("persisted deployment state contains SSH credential data: %s", encoded)
	}
	surface.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	app.Key("mod+,")
	surface = app.Surface("id:settings.window")
	surface.WaitFor(prefix+"sshProfile", uiWait)
	if draft := w.settings.deployment.Get().Project.Servers[0]; draft.SSHProfileID != configuration.ID || draft.SSHConfig != "legacy-deploy-alias" {
		t.Fatalf("reopened project Deployment settings = %#v", draft)
	}
	surface.Press(prefix + "sshProfile")
	surface.WaitFor(prefix+"sshProfile.options", uiWait)
	surface.Press(prefix + "sshProfile.options >> role:option Use a host or OpenSSH alias")
	if draft := w.settings.deployment.Get().Project.Servers[0]; draft.SSHProfileID != "" || draft.SSHConfig != "legacy-deploy-alias" {
		t.Fatalf("clearing a draft SSH profile did not restore its retained alias: %#v", draft)
	}
	surface.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	if saved := w.deployment.Get().Projects[root].Servers[0]; saved.SSHProfileID != configuration.ID || saved.SSHConfig != "legacy-deploy-alias" {
		t.Fatalf("Cancel changed the saved SSH profile or alias: %#v", saved)
	}
}

func readDeploymentSecret(app *nsgotest.App, account string) (string, bool) {
	for item, value := range app.Secrets.Items() {
		if item.Account == account {
			return value, true
		}
	}
	return "", false
}
