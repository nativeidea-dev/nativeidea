package workbench

import (
	"slices"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func TestRunTargetsSettingsSearch(t *testing.T) {
	items := settingsSections(locales.In("en"), "docker connection", true, fileIconThemeSettings{}, actionCatalog{})
	if !settingsContainsPage(items, runTargetsSettingsPage) {
		t.Fatalf("search did not return Run Targets: %#v", items)
	}
	terms := runTargetsSettingsSearchTerms(locales.In("zh-Hans"))
	for _, value := range []string{"运行目标", "docker", "compose", "Project folder on target"} {
		if !slices.Contains(terms, value) {
			t.Errorf("Run Targets search terms omit %q: %v", value, terms)
		}
	}
}

func TestRunTargetsSettingsApplyCancelResetAndScopes(t *testing.T) {
	root := t.TempDir()
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		w.settingsPage = runTargetsSettingsPage
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1120, 760))
	const prefix = "id:settings.runTargets."
	open := func() *nsgotest.Surface {
		app.Key("mod+,")
		s := app.Surface("id:settings.window")
		s.WaitFor(prefix+"pane", uiWait)
		return s
	}
	setText := func(s *nsgotest.Surface, id, value string) {
		s.Clear(id)
		s.Type(id, value)
	}
	selectType := func(s *nsgotest.Surface, label string) {
		s.Press(prefix + "type")
		s.Press(prefix + "type.options >> role:option " + label + " >> nth=0")
	}

	s := open()
	if !s.Exists(prefix+"empty") || !s.Find(prefix+"remove").Props.Disabled ||
		!s.Find(prefix+"copy").Props.Disabled || !s.Find(prefix+"up").Props.Disabled || !s.Find(prefix+"down").Props.Disabled {
		t.Fatal("empty Run Targets page or toolbar differs")
	}
	s.Press(prefix + "add")
	s.WaitFor(prefix+"row.0", uiWait)
	setText(s, prefix+"name", "Cancelled target")
	setText(s, prefix+"sshConfiguration", "dev@host")
	selectType(s, "Docker")
	s.WaitFor(prefix+"image", uiWait)
	selectType(s, "Docker Compose")
	s.WaitFor(prefix+"composeFiles", uiWait)
	s.WaitFor(prefix+"service", uiWait)
	s.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	if len(w.runTargets.Get().Targets) != 0 {
		t.Fatal("Cancel persisted a Run Targets draft")
	}

	s = open()
	s.Press(prefix + "add")
	setText(s, prefix+"name", "Project target")
	setText(s, prefix+"sshConfiguration", "dev@host")
	s.Press(prefix + "default")
	s.WaitFor(prefix+"default.options", uiWait)
	s.Press(prefix + "default.options >> role:option Project target")
	s.Press("id:settings.apply")
	projectTargets := w.effectiveRunTargetSet(root)
	if len(projectTargets.Targets) != 1 || projectTargets.Targets[0].Name != "Project target" ||
		projectTargets.Targets[0].SSHConfig != "dev@host" || projectTargets.Default != projectTargets.Targets[0].ID {
		t.Fatalf("Apply did not persist the project target and default: %#v", projectTargets)
	}
	if len(w.runTargets.Get().Targets) != 0 || w.runTargets.Get().Projects[root].Default == "" {
		t.Fatal("project-scoped Run Targets leaked into the global scope")
	}
	if target, remote, err := w.runTargetForConfig(root, goRunConfig{}); err != nil || !remote || target.ID != projectTargets.Default {
		t.Fatalf("default project target resolution = %#v, %v, %v", target, remote, err)
	}
	if _, remote, err := w.runTargetForConfig(root, goRunConfig{LocalTarget: true}); err != nil || remote {
		t.Fatalf("explicit local execution resolved to a remote target: %v, %v", remote, err)
	}

	s.Press(prefix + "global")
	s.Press(prefix + "add")
	setText(s, prefix+"name", "Global target")
	s.Press(prefix + "default")
	s.WaitFor(prefix+"default.options", uiWait)
	s.Press(prefix + "default.options >> role:option Global target")
	s.Press("id:settings.apply")
	globalTargets := w.effectiveRunTargetSet("another-project")
	if len(globalTargets.Targets) != 1 || globalTargets.Targets[0].Name != "Global target" {
		t.Fatalf("Apply did not persist the global target: %#v", globalTargets)
	}
	if got := w.effectiveRunTargetSet(root); len(got.Targets) != 1 || got.Targets[0].Name != "Project target" {
		t.Fatalf("saving global targets replaced the project override: %#v", got)
	}
	if target, remote, err := w.runTargetForConfig("another-project", goRunConfig{}); err != nil || !remote || target.Name != "Global target" {
		t.Fatalf("default global target resolution = %#v, %v, %v", target, remote, err)
	}

	s.Press(prefix + "project")
	s.WaitFor(prefix+"sshConfiguration", uiWait)
	if s.Find(prefix+"name").Text != "Project target" {
		t.Fatal("switching back to project scope did not restore the selected project target")
	}
	setText(s, prefix+"name", "Unapplied target")
	s.Press("id:settings.reset")
	if s.Find(prefix+"name").Text != "Project target" || !s.Find("id:settings.apply").Props.Disabled {
		t.Fatal("Reset did not restore the saved project target")
	}
	s.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	if !slices.EqualFunc(w.runTargets.Get().Projects[root].Targets, projectTargets.Targets, func(a, b workspace.RunTarget) bool {
		return a.ID == b.ID && a.Name == b.Name && a.SSHConfig == b.SSHConfig
	}) {
		t.Fatal("Cancel after Reset changed the saved project target")
	}
}

func TestRunTargetSSHProfileSelectionAndCredentialResolution(t *testing.T) {
	root := t.TempDir()
	configuration := workspace.SSHConfiguration{
		ID: "build-host", Name: "Build host", Host: "build.internal", User: "builder",
		Auth: workspace.SSHAuthenticationPassword, SaveSecret: true,
	}
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		w.settingsPage = runTargetsSettingsPage
		if err := w.sshConfigurations.Set([]workspace.SSHConfiguration{configuration}); err != nil {
			t.Error(err)
		}
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1120, 760),
		nsgotest.Secrets(map[string]string{sshSecretAccount(configuration.ID, configuration.Auth): "saved credential"}))
	const prefix = "id:settings.runTargets."
	app.Key("mod+,")
	surface := app.Surface("id:settings.window")
	surface.WaitFor(prefix+"pane", uiWait)
	surface.Press(prefix + "add")
	surface.Press(prefix + "sshProfile")
	surface.WaitFor(prefix+"sshProfile.options", uiWait)
	surface.Press(prefix + "sshProfile.options >> role:option Build host · builder@build.internal")
	if surface.Exists(prefix + "sshConfiguration") {
		t.Fatal("selecting a saved profile left the direct SSH host field visible")
	}
	surface.Press("id:settings.apply")
	app.WaitUntil(uiWait, func() bool {
		projectTargets := w.effectiveRunTargetSet(root)
		return len(projectTargets.Targets) == 1 && projectTargets.Targets[0].SSHProfileID == configuration.ID
	})

	projectTargets := w.effectiveRunTargetSet(root)
	if len(projectTargets.Targets) != 1 || projectTargets.Targets[0].SSHProfileID != configuration.ID || projectTargets.Targets[0].SSHConfig != "" {
		t.Fatalf("saved SSH profile selection = %#v", projectTargets.Targets)
	}
	resolved, err := w.runTargetWithSSHProfile(projectTargets.Targets[0])
	if err != nil {
		t.Fatalf("resolve saved SSH profile: %v", err)
	}
	if resolved.SSHProfile == nil || resolved.SSHProfile.Configuration != configuration || resolved.SSHProfile.Secret != "saved credential" {
		t.Fatalf("resolved SSH profile = %#v", resolved.SSHProfile)
	}
	if _, err := w.runTargetWithSSHProfile(workspace.RunTarget{SSHProfileID: "removed-profile"}); err == nil {
		t.Fatal("missing SSH profile was accepted")
	}
}
