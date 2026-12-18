package workbench

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func TestRemoteDevelopmentPreferencesNormalizeAndDuration(t *testing.T) {
	profiles := []workspace.SSHConfiguration{{ID: "build", Host: "build-box"}}
	prefs := normalizeRemoteDevelopmentPreferences(remoteDevelopmentPreferences{
		HostKind: remoteDevelopmentSSH, SSHConfigurationID: "missing", ProjectPath: "bad\npath", ReconnectOnDisconnect: true, IdleTimeoutMinutes: -1,
	}, profiles)
	defaults := defaultRemoteDevelopmentPreferences()
	if prefs != defaults {
		t.Fatalf("normalized preferences = %#v, want defaults %#v", prefs, defaults)
	}
	valid := normalizeRemoteDevelopmentPreferences(remoteDevelopmentPreferences{
		HostKind: remoteDevelopmentSSH, SSHConfigurationID: "build", ProjectPath: "/srv/app", ReconnectOnDisconnect: false, IdleTimeoutMinutes: 90,
	}, profiles)
	if valid.SSHConfigurationID != "build" || valid.ProjectPath != "/srv/app" || valid.IdleTimeoutMinutes != 90 || valid.ReconnectOnDisconnect {
		t.Fatalf("valid preferences changed during normalization: %#v", valid)
	}
	wsl := normalizeRemoteDevelopmentPreferences(remoteDevelopmentPreferences{
		HostKind: remoteDevelopmentWSL, WSLDistro: "Ubuntu-24.04", ProjectPath: "/home/dev/app", IdleTimeoutMinutes: 90,
	}, profiles)
	if wsl.WSLDistro != "Ubuntu-24.04" || wsl.ProjectPath != "/home/dev/app" {
		t.Fatalf("valid WSL preferences changed during normalization: %#v", wsl)
	}
	invalidWSL := normalizeRemoteDevelopmentPreferences(remoteDevelopmentPreferences{
		HostKind: remoteDevelopmentWSL, WSLDistro: "--exec", ProjectPath: "/home/dev/app", IdleTimeoutMinutes: 90,
	}, profiles)
	if invalidWSL.WSLDistro != "" {
		t.Fatalf("unsafe WSL distro survived normalization: %#v", invalidWSL)
	}
	for _, test := range []struct {
		text  string
		scale int
		want  int
		ok    bool
	}{
		{"90", 1, 90, true},
		{"1.5", 60, 90, true},
		{"0.0625", 1440, 90, true},
		{"0", 1, 0, false},
		{"0.001", 1, 0, false},
		{"1.25", 60, 75, true},
		{"65536", 1, 0, false},
	} {
		got, ok := parseRemoteDuration(test.text, test.scale)
		if got != test.want || ok != test.ok {
			t.Errorf("parseRemoteDuration(%q, %d) = %d, %v, want %d, %v", test.text, test.scale, got, ok, test.want, test.ok)
		}
	}
	if got := remoteDurationLabel(3, locales.In("en").SettingsRemoteHours); got != "3 hours" {
		t.Fatalf("English duration label = %q", got)
	}
	if got := remoteDurationLabel(1, locales.In("zh-Hans").SettingsRemoteHours); got != "1小时" {
		t.Fatalf("Chinese duration label = %q", got)
	}
}

func TestRemoteDevelopmentSettingsSearchAndLifecycleDraft(t *testing.T) {
	items := settingsSections(locales.In("en"), "idle timeout", true, fileIconThemeSettings{}, actionCatalog{})
	if !settingsContainsPage(items, remoteDevelopmentSettingsPage) {
		t.Fatal("idle timeout search did not return Remote Development")
	}
	if !slices.ContainsFunc(settingsSections(locales.In("en"), "dev container", true, fileIconThemeSettings{}, actionCatalog{}), func(item base.TreeItem) bool { return item.ID == "tools" }) {
		t.Fatal("remote development search did not retain the Tools section")
	}

	root := t.TempDir()
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.setAppearance(islandsDark)
		openTrustedFixture(t, w, root)
		w.settingsPage = remoteDevelopmentSettingsPage
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(982, 720))
	app.Key("mod+,")
	settings := app.Surface("id:settings.window")
	settings.WaitFor("id:tools.remoteDevelopment", uiWait)
	if settings.Find("id:settings.remoteDevelopment.hostKind").Props.Value.Text != "SSH" {
		t.Fatalf("default remote host = %q, want SSH", settings.Find("id:settings.remoteDevelopment.hostKind").Props.Value.Text)
	}
	if settings.Find("id:settings.remoteDevelopment.idleTimeout").Props.Value.Text != "After 3 hours (default)" {
		t.Fatalf("default idle timeout = %q", settings.Find("id:settings.remoteDevelopment.idleTimeout").Props.Value.Text)
	}
	settings.Press("id:settings.remoteDevelopment.hostKind")
	settings.Press("id:settings.remoteDevelopment.hostKind.options >> role:option Dev Container")
	if !strings.Contains(settings.Find("id:settings.remoteDevelopment.containerHint").Text, "local folder") {
		t.Fatal("Dev Container mode did not clarify that the project path is local")
	}
	settings.Clear("id:settings.remoteDevelopment.projectPath")
	settings.Type("id:settings.remoteDevelopment.projectPath", "workspace/app")
	settings.Press("id:settings.remoteDevelopment.reconnect")
	settings.Press("id:settings.remoteDevelopment.idleTimeout")
	settings.Press("id:settings.remoteDevelopment.idleTimeout.options >> role:option Never")
	if settings.Find("id:settings.apply").Props.Disabled {
		t.Fatal("editing Remote Development settings did not enable Apply")
	}
	settings.Press("id:settings.apply")
	if got := w.remoteDevelopment.Get(); got.HostKind != remoteDevelopmentDevContainer || got.ProjectPath != "workspace/app" || got.ReconnectOnDisconnect || got.IdleTimeoutMinutes != 0 {
		t.Fatalf("applied remote development preferences = %#v", got)
	}
	settings.Clear("id:settings.remoteDevelopment.projectPath")
	settings.Type("id:settings.remoteDevelopment.projectPath", "/discarded")
	settings.Press("id:settings.reset")
	if got := settings.Find("id:settings.remoteDevelopment.projectPath").Text; got != "workspace/app" {
		t.Fatalf("Reset left project path %q", got)
	}
	settings.Press("id:settings.cancel")
}

func TestRemoteDevelopmentSettingsSelectsAnInstalledWSLDistro(t *testing.T) {
	if runtime.GOOS == "windows" || nsgotest.Target() == "macos" {
		t.Skip("the native target does not simulate a Windows settings environment")
	}
	bin := t.TempDir()
	launcher := filepath.Join(bin, "wsl.exe")
	if err := os.WriteFile(launcher, []byte("#!/bin/sh\n[ \"$1 $2\" = '--list --quiet' ] || exit 2\nprintf 'Ubuntu-24.04\\nDebian\\n'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	if distros, err := workspace.ListWSLDistros(context.Background(), "wsl.exe"); err != nil || !slices.Equal(distros, []string{"Ubuntu-24.04", "Debian"}) {
		t.Fatalf("list fake WSL distributions = %#v, %v", distros, err)
	}
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.settingsPage = remoteDevelopmentSettingsPage
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSWindows, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(982, 720))
	app.Post(func() { w.showSettings() })
	app.WaitFor("id:settings.dialog", uiWait)
	app.WaitFor("id:settings.remoteDevelopment.hostKind", uiWait)
	app.Press("id:settings.remoteDevelopment.hostKind")
	app.Press("id:settings.remoteDevelopment.hostKind.options >> role:option WSL")
	app.WaitFor("id:settings.remoteDevelopment.wslDistro", uiWait)
	app.WaitUntil(uiWait, func() bool { return !app.Find("id:settings.remoteDevelopment.wslDistro").Props.Disabled })
	app.Press("id:settings.remoteDevelopment.wslDistro")
	app.WaitFor("id:settings.remoteDevelopment.wslDistro.options >> role:option Ubuntu-24.04", uiWait)
	app.Press("id:settings.remoteDevelopment.wslDistro.options >> role:option Ubuntu-24.04")
	if got := w.settings.remoteDevelopment.Get(); got.WSLDistro != "Ubuntu-24.04" {
		t.Fatalf("selected WSL distro draft = %#v", got)
	}
	app.Press("id:settings.apply")
	if got := w.remoteDevelopment.Get(); got.HostKind != remoteDevelopmentWSL || got.WSLDistro != "Ubuntu-24.04" {
		t.Fatalf("applied WSL settings = %#v", got)
	}
	app.Press("id:settings.cancel")
}
