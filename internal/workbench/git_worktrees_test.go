package workbench

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestGitWorktreeCreationAndWindow(t *testing.T) {
	root, parent := t.TempDir(), t.TempDir()
	initGitFixture(t, root)
	const file, name, branch = "notes.txt", "review copy", "review/worktree"
	writeSearchFixture(t, root, file, "committed contents\n")
	execGit(t, root, "add", file)
	execGit(t, root, "commit", "-qm", "Initial")
	writeSearchFixture(t, root, file, "developer changes\n")

	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	app.ChooseMenu("Git", "Worktrees…")
	app.WaitFor("id:git-worktrees.tree >> role:treeitem "+filepath.Base(root)+" main", uiWait)
	app.Press("id:git-worktree.new")
	for _, field := range []struct{ id, text string }{
		{"id:new-worktree.name", name}, {"id:new-worktree.location", parent}, {"id:new-worktree.branch", branch},
	} {
		app.Clear(field.id)
		app.Type(field.id, field.text)
	}
	target := filepath.Join(parent, name)
	if text := app.Find("id:new-worktree.destination").Text; !strings.HasSuffix(text, target) {
		t.Fatalf("destination = %q, want %q", text, target)
	}
	app.WaitUntil(uiWait, func() bool { return !app.Find("id:new-worktree.apply").Props.Disabled })
	app.Press("id:new-worktree.apply")
	app.WaitForGone("id:new-worktree", uiWait)
	const item = "id:git-worktrees.tree >> role:treeitem review copy review/worktree"
	app.WaitFor(item, uiWait)
	if got := execGit(t, target, "branch", "--show-current"); got != branch+"\n" {
		t.Fatalf("worktree branch = %q", got)
	}
	diskEquals(t, filepath.Join(target, file), "committed contents\n")
	diskEquals(t, filepath.Join(root, file), "developer changes\n")

	app.Press(item)
	app.Press("id:git-worktree.lock")
	app.WaitFor("role:button Unlock Worktree", uiWait)
	if !app.Find("id:git-worktree.remove").Props.Disabled {
		t.Fatal("locked worktree could be removed")
	}
	app.Press("id:git-worktree.lock")
	app.WaitUntil(uiWait, func() bool { return !app.Find("id:git-worktree.remove").Props.Disabled })
	app.Press("id:git-worktree.open")
	app.WaitUntil(uiWait, func() bool { return len(app.Surfaces()) == 2 })
	window := app.Surface("index:1")
	window.WaitFor("id:project-trust.accept", uiWait)
	window.Press("id:project-trust.accept")
	window.WaitUntil(uiWait, func() bool {
		return window.Exists("id:project-name") && window.Find("id:project-name").Text == name
	})
	window.WaitFor("id:git.head", uiWait)
	if got := window.Find("id:git.head").Text; got != branch {
		t.Fatalf("opened branch = %q", got)
	}
	window.Press("id:folder-entries >> text:notes.txt")
	window.WaitFor("id:editor-text >> text:committed contents", uiWait)
	app.Find(item)
	if !window.Close() {
		t.Fatal("the clean worktree window did not close")
	}

	writeSearchFixture(t, target, file, "uncommitted worktree edit\n")
	app.Press("id:git-worktree.remove")
	waitAlert(t, app, "Remove Worktree")
	app.WaitFor("id:git-error", uiWait)
	diskEquals(t, filepath.Join(target, file), "uncommitted worktree edit\n")
	writeSearchFixture(t, target, file, "committed contents\n")
	app.Press("id:git-worktree.remove")
	waitAlert(t, app, "Remove Worktree")
	app.WaitForGone(item, uiWait)
	if _, err := os.Stat(target); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("removed checkout still exists: %v", err)
	}
	execGit(t, root, "show-ref", "--verify", "refs/heads/"+branch)
	diskEquals(t, filepath.Join(root, file), "developer changes\n")
}

func TestGitWorktreeSetupScriptTrustedSettingsAndFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fixture requires unix")
	}
	root, parent, scriptDir := t.TempDir(), t.TempDir(), t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "notes.txt", "baseline\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Initial")

	okScript := filepath.Join(scriptDir, "setup-ok.sh")
	okBody := "#!/bin/sh\n" +
		"set -eu\n" +
		"pwd > setup-cwd.txt\n" +
		": > setup-args.txt\n" +
		"for arg in \"$@\"; do\n" +
		"  printf '%s\\n' \"$arg\" >> setup-args.txt\n" +
		"done\n" +
		"echo 'setup finished'\n"
	if err := os.WriteFile(okScript, []byte(okBody), 0700); err != nil {
		t.Fatal(err)
	}
	failScript := filepath.Join(scriptDir, "setup-fail.sh")
	if err := os.WriteFile(failScript, []byte("#!/bin/sh\necho 'setup boom' >&2\nexit 5\n"), 0700); err != nil {
		t.Fatal(err)
	}

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(960, 640))
	app.WaitFor("id:git.head", uiWait)

	// Persist project-scoped worktree setup script in Git preferences.
	app.Post(func() {
		_ = w.gitPreferences.Update(func(p gitPreferences) gitPreferences {
			if p.Projects == nil {
				p.Projects = make(map[string]gitSettingsValues)
			}
			v := p.Projects[w.project.Get().root.Path]
			v.WorktreeSetupCommand = gitPreference[string]{Set: true, Value: okScript}
			v.WorktreeSetupArguments = gitPreference[string]{Set: true, Value: `--mode="two words" 'keep;$HOME' plain`}
			p.Projects[w.project.Get().root.Path] = v
			return p
		})
	})
	app.Settle()

	// Open New Worktree… and verify saved script settings are pre-filled and enabled.
	app.ChooseMenu("Git", "New Worktree…")
	app.WaitFor("id:new-worktree", uiWait)
	if !app.Find("id:new-worktree.run-setup").Props.Checked {
		t.Fatal("Run setup script should be checked when a project setup script is configured")
	}
	for _, field := range []struct{ id, text string }{
		{"id:new-worktree.name", "wt-setup-ok"},
		{"id:new-worktree.location", parent},
		{"id:new-worktree.branch", "wt/setup-ok"},
	} {
		app.Clear(field.id)
		app.Type(field.id, field.text)
	}
	app.WaitUntil(uiWait, func() bool { return !app.Find("id:new-worktree.apply").Props.Disabled })
	app.Press("id:new-worktree.apply")
	app.WaitForGone("id:new-worktree", uiWait)
	app.WaitFor("id:notifications.balloon >> text:Worktree created and setup script finished", uiWait)
	app.WaitFor("id:git-worktrees.tree >> role:treeitem wt-setup-ok wt/setup-ok", uiWait)

	targetOK := filepath.Join(parent, "wt-setup-ok")
	wantCwd, err := filepath.EvalSymlinks(targetOK)
	if err != nil {
		t.Fatal(err)
	}
	cwdBytes, err := os.ReadFile(filepath.Join(targetOK, "setup-cwd.txt"))
	if err != nil {
		t.Fatalf("missing setup-cwd.txt: %v", err)
	}
	gotCwd, err := filepath.EvalSymlinks(strings.TrimSpace(string(cwdBytes)))
	if err != nil {
		t.Fatal(err)
	}
	if gotCwd != wantCwd {
		t.Fatalf("setup cwd = %q, want %q", gotCwd, wantCwd)
	}
	argsBytes, err := os.ReadFile(filepath.Join(targetOK, "setup-args.txt"))
	if err != nil {
		t.Fatalf("missing setup-args.txt: %v", err)
	}
	gotArgs := strings.Split(strings.TrimSuffix(string(argsBytes), "\n"), "\n")
	wantArgs := []string{"--mode=two words", "keep;$HOME", "plain"}
	if !slices.Equal(gotArgs, wantArgs) {
		t.Fatalf("received args = %#v, want %#v", gotArgs, wantArgs)
	}

	// Failing setup script reports exit status & output cleanly without leaving the worktree broken.
	if app.Exists("id:notifications.balloon >> id:notifications.dismiss") {
		app.Press("id:notifications.balloon >> id:notifications.dismiss")
		app.WaitForGone("id:notifications.balloon", uiWait)
	}
	app.Press("id:git-worktree.new")
	app.WaitFor("id:new-worktree", uiWait)
	for _, field := range []struct{ id, text string }{
		{"id:new-worktree.name", "wt-setup-fail"},
		{"id:new-worktree.location", parent},
		{"id:new-worktree.branch", "wt/setup-fail"},
		{"id:new-worktree.setup-command", failScript},
	} {
		app.Clear(field.id)
		app.Type(field.id, field.text)
	}
	app.WaitUntil(uiWait, func() bool { return !app.Find("id:new-worktree.apply").Props.Disabled })
	app.Press("id:new-worktree.apply")
	app.WaitForGone("id:new-worktree", uiWait)
	app.WaitFor("id:notifications.balloon >> text:Worktree created, but setup script failed (exit 5)", uiWait)
	app.WaitFor("id:git-worktrees.tree >> role:treeitem wt-setup-fail wt/setup-fail", uiWait)
	diskEquals(t, filepath.Join(parent, "wt-setup-fail", "notes.txt"), "baseline\n")
}

func TestGitWorktreeSetupScriptUntrustedBlocked(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fixture requires unix")
	}
	root, parent, scriptDir := t.TempDir(), t.TempDir(), t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "notes.txt", "restricted\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Initial")

	marker := filepath.Join(scriptDir, "ran-untrusted.txt")
	script := filepath.Join(scriptDir, "setup-untrusted.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho ran > '"+marker+"'\n"), 0700); err != nil {
		t.Fatal(err)
	}

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(960, 640))

	app.Post(func() { w.openProject(root) })
	app.WaitFor("id:project-trust.dialog", uiWait)
	app.Press("id:project-trust.preview")
	app.WaitFor("id:project-trust.banner", uiWait)
	app.WaitFor("id:git.head", uiWait)

	// Configure a global setup script in Git preferences while project is in Restricted Mode.
	app.Post(func() {
		_ = w.gitPreferences.Update(func(p gitPreferences) gitPreferences {
			p.Global.WorktreeSetupCommand = gitPreference[string]{Set: true, Value: script}
			p.Global.WorktreeSetupArguments = gitPreference[string]{Set: true, Value: "--untrusted"}
			return p
		})
	})
	app.Settle()

	// Open Worktrees tab: New Worktree button must be disabled in Restricted Mode.
	app.ChooseMenu("Git", "Worktrees…")
	app.WaitFor("id:git-worktrees.tree", uiWait)
	if !app.Find("id:git-worktree.new").Props.Disabled {
		t.Fatal("New Worktree button was enabled in an untrusted project")
	}
	// Invoking the action through Find Action must show Restricted Mode disabled state.
	app.Key("mod+shift+a")
	app.WaitFor(actionQuery, uiWait)
	if !app.Find("id:find-action.includeDisabled").Props.Checked {
		app.Press("id:find-action.includeDisabled")
	}
	app.Type(actionQuery, "vcs.newWorktree")
	option := "role:option New Worktree…"
	app.WaitFor(option+" >> text:Restricted Mode", uiWait)
	if !app.Find(option).Props.Disabled {
		t.Fatal("New Worktree action was enabled in Restricted Mode")
	}
	app.Key("Escape")

	// Even if a dialog were already open when trust is revoked, setup script execution is blocked and never runs.
	if _, err := os.Stat(marker); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("setup script ran in untrusted project: %v", err)
	}

	// After explicitly trusting the project, New Worktree becomes available and runs the setup script.
	app.Press("id:project.trust")
	app.WaitFor("id:project-trust.dialog", uiWait)
	app.Press("id:project-trust.accept")
	app.WaitForGone("id:project-trust.banner", uiWait)
	app.WaitUntil(uiWait, func() bool { return !app.Find("id:git-worktree.new").Props.Disabled })

	app.Press("id:git-worktree.new")
	app.WaitFor("id:new-worktree", uiWait)
	for _, field := range []struct{ id, text string }{
		{"id:new-worktree.name", "wt-after-trust"},
		{"id:new-worktree.location", parent},
		{"id:new-worktree.branch", "wt/after-trust"},
	} {
		app.Clear(field.id)
		app.Type(field.id, field.text)
	}
	app.WaitUntil(uiWait, func() bool { return !app.Find("id:new-worktree.apply").Props.Disabled })
	app.Press("id:new-worktree.apply")
	app.WaitForGone("id:new-worktree", uiWait)
	app.WaitFor("id:notifications.balloon >> text:Worktree created and setup script finished", uiWait)
	diskEquals(t, marker, "ran\n")
}
