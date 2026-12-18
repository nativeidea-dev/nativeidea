package workbench

import (
	"slices"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func TestSSHCredentialChanges(t *testing.T) {
	previous := []workspace.SSHConfiguration{{ID: "build", Auth: workspace.SSHAuthenticationPassword, SaveSecret: true}}
	next := []workspace.SSHConfiguration{{ID: "build", Auth: workspace.SSHAuthenticationKeyPair, SaveSecret: false}}
	changes := sshCredentialChanges(previous, next, nil)
	want := []sshSecretChange{
		{account: sshSecretAccount("build", workspace.SSHAuthenticationKeyPair), remove: true},
		{account: sshSecretAccount("build", workspace.SSHAuthenticationPassword), remove: true},
	}
	slices.SortFunc(want, func(a, b sshSecretChange) int { return strings.Compare(a.account, b.account) })
	if !slices.Equal(changes, want) {
		t.Fatalf("authentication change credentials = %#v, want %#v", changes, want)
	}

	changes = sshCredentialChanges(nil, []workspace.SSHConfiguration{{ID: "build", Auth: workspace.SSHAuthenticationPassword, SaveSecret: true}}, map[string]string{"build": "secret"})
	want = []sshSecretChange{{account: sshSecretAccount("build", workspace.SSHAuthenticationPassword), value: "secret"}}
	if !slices.Equal(changes, want) {
		t.Fatalf("saved password credentials = %#v, want %#v", changes, want)
	}

	changes = sshCredentialChanges(previous, []workspace.SSHConfiguration{{ID: "build", Auth: workspace.SSHAuthenticationPassword, SaveSecret: false}}, nil)
	want = []sshSecretChange{{account: sshSecretAccount("build", workspace.SSHAuthenticationPassword), remove: true}}
	if !slices.Equal(changes, want) {
		t.Fatalf("disabled password storage credentials = %#v, want %#v", changes, want)
	}
}

func TestSSHConfigurationsSettingsApplyCancelAndReset(t *testing.T) {
	root := t.TempDir()
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1120, 760))
	const prefix = "id:settings.ssh."
	setText := func(surface *nsgotest.Surface, id, value string) {
		t.Helper()
		surface.Clear(id)
		surface.Type(id, value)
	}

	settings := openSettingsPage(t, app, "SSH Configurations")
	settings.Press(prefix + "add")
	settings.WaitFor(prefix+"form", uiWait)
	setText(settings, prefix+"name", "Canceled SSH")
	setText(settings, prefix+"host", "cancel.example.test")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	if len(w.sshConfigurations.Get()) != 0 {
		t.Fatalf("Cancel persisted SSH configurations: %#v", w.sshConfigurations.Get())
	}

	settings = openSettingsPage(t, app, "SSH Configurations")
	settings.Press(prefix + "add")
	settings.WaitFor(prefix+"form", uiWait)
	setText(settings, prefix+"name", "Build-host")
	setText(settings, prefix+"host", "build.example.test")
	setText(settings, prefix+"user", "builder")
	setText(settings, prefix+"port", "2222")
	settings.Press("id:settings.apply")
	app.WaitUntil(uiWait, func() bool {
		configurations := w.sshConfigurations.Get()
		return len(configurations) == 1 && configurations[0].Host == "build.example.test" && configurations[0].Port == 2222
	})
	configuration := w.sshConfigurations.Get()[0]
	if configuration.Name != "Build-host" || configuration.User != "builder" || configuration.Auth != workspace.SSHAuthenticationOpenSSH {
		t.Fatalf("applied SSH configuration = %#v", configuration)
	}

	settings.Press(prefix + "copy")
	settings.WaitFor(prefix+"row.1.name", uiWait)
	if settings.Find(prefix+"row.1.name").Text != "Build-host (copy)" {
		t.Fatalf("copied SSH profile name = %q", settings.Find(prefix+"row.1.name").Text)
	}
	settings.Press(prefix + "authentication")
	settings.WaitFor(prefix+"authentication.options", uiWait)
	settings.Press(prefix + "authentication.options >> role:option Key pair (OpenSSH or PuTTY)")
	settings.WaitFor(prefix+"keyFile", uiWait)

	setText(settings, prefix+"host", "changed.example.test")
	settings.Press("id:settings.reset")
	if settings.Find(prefix+"host").Text != "build.example.test" {
		t.Fatal("Reset did not restore the applied SSH host")
	}
	if settings.Exists(prefix + "keyFile") {
		t.Fatal("Reset did not restore the saved authentication type")
	}
	settings.Press(prefix + "remove")
	settings.Press("id:settings.apply")
	app.WaitUntil(uiWait, func() bool { return len(w.sshConfigurations.Get()) == 0 })
}
