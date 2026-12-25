package workbench

import (
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func TestSettingsGitExecutable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the Git fixture uses a shell script")
	}
	root, _, _ := remoteGitFixture(t)
	git, err := workspace.DetectGitExecutable()
	if err != nil {
		t.Fatal(err)
	}
	fixture := t.TempDir()
	bin, log := filepath.Join(fixture, "fixture git"), filepath.Join(fixture, "fetch.log")
	t.Setenv("NATIVEIDEA_FIXTURE_GIT", git)
	t.Setenv("NATIVEIDEA_FIXTURE_LOG", log)
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"+
		"if [ \"$1\" = --version ]; then echo 'git version 99.1.fixture'; exit 0; fi\n"+
		"for arg do\n  if [ \"$arg\" = fetch ]; then echo fetch >> \"$NATIVEIDEA_FIXTURE_LOG\"; fi\ndone\n"+
		"exec \"$NATIVEIDEA_FIXTURE_GIT\" \"$@\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	const input, probe = "id:settings.git.executable", "id:settings.git.testExecutable"
	const result = "id:settings.git.version"
	settings := openSettingsSearchResult(t, app, "Path to Git executable", "Git")
	waitVersion := func(prefix string) {
		t.Helper()
		settings.WaitFor(result, uiWait)
		if got := settings.Find(result).Text; !strings.HasPrefix(got, "Git version is "+prefix) {
			t.Fatalf("Git version result = %q, want prefix %q", got, prefix)
		}
	}
	settings.Press(probe)
	waitVersion("")
	settings.Press("id:settings.git.project")
	settings.Type(input, bin)
	settings.WaitForGone(result, uiWait)
	settings.Press(probe)
	waitVersion("99.1.fixture")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	app.ChooseMenu("Git", "Fetch")
	app.WaitFor("id:notifications.balloon >> text:Fetch completed", uiWait)
	if _, err := os.Stat(log); !os.IsNotExist(err) {
		t.Fatalf("draft executable was used after Cancel: %v", err)
	}
	settings = openSettingsPage(t, app, "Git")
	settings.Press("id:settings.git.project")
	settings.Type(input, bin)
	settings.Press("id:settings.apply")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	app.ChooseMenu("Git", "Fetch")
	app.WaitUntil(uiWait, func() bool {
		data, _ := os.ReadFile(log)
		return string(data) == "fetch\n"
	})
	settings = openSettingsPage(t, app, "Git")
	settings.Press(probe)
	waitVersion("")
	if strings.Contains(settings.Find(result).Text, "99.1.fixture") {
		t.Fatal("the project executable leaked to the global scope")
	}
	settings.Press("id:settings.git.project")
	settings.Press(probe)
	waitVersion("99.1.fixture")
}

func TestSettingsGitRemotePolicies(t *testing.T) {
	root, peer, bare := remoteGitFixture(t)
	execGit(t, peer, "push", "-q", "origin", "main:refs/heads/release/v1")
	execGit(t, peer, "tag", "current-tag")
	execGit(t, peer, "push", "-q", "origin", "current-tag")
	execGit(t, root, "tag", "old-local-tag")
	execGit(t, root, "fetch", "-q", "--no-tags", "origin")
	execGit(t, root, "config", "remote.origin.tagOpt", "--no-tags")
	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	applyTags := func(choice string, protect bool) {
		t.Helper()
		settings := openSettingsPage(t, app, "Git")
		settings.Press("id:settings.git.project")
		if protect {
			settings.Clear("id:settings.git.protectedBranches")
			settings.Type("id:settings.git.protectedBranches", "release/v?; stable/*")
		}
		settings.Press("id:settings.git.fetchTags")
		settings.Press("role:option " + choice)
		settings.Press("id:settings.ok")
		waitSettingsWindowClosed(app)
	}
	fetch := func(wantTags string) {
		t.Helper()
		if app.Exists("id:notifications.balloon >> id:notifications.dismiss") {
			app.Press("id:notifications.balloon >> id:notifications.dismiss")
		}
		app.ChooseMenu("Git", "Fetch")
		app.WaitFor("id:notifications.balloon >> text:Fetch completed", uiWait)
		if tags := execGit(t, root, "tag", "--list"); tags != wantTags {
			t.Fatalf("local tags = %q, want %q", tags, wantTags)
		}
	}
	fetch("old-local-tag\n")
	applyTags("Always", true)
	fetch("current-tag\nold-local-tag\n")
	execGit(t, bare, "tag", "-d", "current-tag")
	execGit(t, bare, "tag", "replacement-tag")
	applyTags("Never", false)
	fetch("current-tag\nold-local-tag\n")
	applyTags("Sync", false)
	fetch("replacement-tag\n")

	writeSearchFixture(t, root, "shared.txt", "local commit\n")
	execGit(t, root, "commit", "-qam", "Push policy review")
	app.ChooseMenu("Git", "Push…")
	app.WaitFor("id:git-push.commits >> text:Push policy review", uiWait)
	if app.Find("id:git-push.force").Props.Disabled {
		t.Fatal("Force Push was disabled on main after overriding the protected branch list")
	}
	app.Clear("id:git-push.target")
	app.Type("id:git-push.target", "release/v1")
	app.WaitFor("text:Push Commits to origin/release/v1", uiWait)
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:git-push.run") && !app.Find("id:git-push.run").Props.Disabled
	})
	if !app.Find("id:git-push.force").Props.Disabled {
		t.Fatal("Force Push was enabled on the protected release/v1 branch")
	}
}

func TestSettingsGitCloneSubmodules(t *testing.T) {
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	sub := t.TempDir()
	initGitFixture(t, sub)
	writeSearchFixture(t, sub, "submodule.txt", "submodule contents\n")
	execGit(t, sub, "add", ".")
	execGit(t, sub, "commit", "-qm", "Submodule")
	src, parent := t.TempDir(), t.TempDir()
	initGitFixture(t, src)
	execGit(t, src, "submodule", "add", (&url.URL{Scheme: "file", Path: sub}).String(), "dependency")
	execGit(t, src, "commit", "-qm", "Include submodule")
	app := startWelcomeFixture(t, func(*workbench) {})
	clone := func(name string, recursive bool) {
		t.Helper()
		app.Press("id:vcs.clone")
		app.Type("id:clone-project.url", src)
		app.Clear("id:clone-project.directory")
		app.Type("id:clone-project.directory", filepath.Join(parent, name))
		app.Press("id:clone-project.apply")
		app.WaitForGone("id:clone-project.dialog", uiWait)
		app.WaitFor("id:project-trust.dialog", uiWait)
		app.Press("id:project-trust.cancel")
		app.WaitForGone("id:project-trust.dialog", uiWait)
		file := filepath.Join(parent, name, "dependency", "submodule.txt")
		if recursive {
			diskEquals(t, file, "submodule contents\n")
		} else if _, err := os.Stat(file); !os.IsNotExist(err) {
			t.Fatalf("submodule was initialized with recursion off: %v", err)
		}
	}
	clone("with-module", true)
	app.Key("mod+,")
	settings := app.Surface("id:settings.window")
	settings.Type("id:settings.search", "Recursively clone submodules")
	settings.Press("id:settings.sections >> role:treeitem Git")
	settings.Press("id:settings.git.cloneSubmodules")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	clone("without-module", false)
}

func TestSettingsGitCommitSignOff(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "notes.txt", "baseline\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Baseline")
	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)

	const option = "id:commit.options.signOff"
	const message, change = "id:commit.message", "id:commit-changes >> role:treeitem notes.txt"
	prepare := func(contents, subject string, staged bool) {
		t.Helper()
		writeSearchFixture(t, root, "notes.txt", contents)
		if staged {
			execGit(t, root, "add", "notes.txt")
		}
		chooseActionByID(t, app, gitRefreshID)
		app.Key("mod+k")
		app.WaitFor(change, uiWait)
		app.Clear(message)
		app.Type(message, subject)
		app.Press("id:commit.options")
		app.WaitFor(option, uiWait)
	}
	commit := func(subject string, signed bool) {
		t.Helper()
		app.Press("id:commit.options")
		app.WaitForGone(option, uiWait)
		app.Press("id:commit.apply")
		app.WaitFor("id:notifications.balloon >> text:1 file committed: "+subject, uiWait)
		body := execGit(t, root, "log", "-1", "--format=%B")
		if strings.Contains(body, "Signed-off-by: NativeIDEA Fixture <fixture@example.invalid>") != signed {
			t.Fatalf("commit message = %q, want sign-off %v", body, signed)
		}
		app.WaitForGone(change, uiWait)
	}
	prepare("first edit\n", "Without sign-off", false)
	if app.Find(option).Props.Checked {
		t.Fatal("sign-off is enabled by default")
	}
	commit("Without sign-off", false)

	settings := openSettingsSearchResult(t, app, "Sign-off commit", "Git")
	settings.Press("id:settings.git.project")
	settings.Press("id:settings.git.signOff")
	settings.Press("id:settings.apply")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	prepare("signed edit\n", "With sign-off", false)
	if !app.Find(option).Props.Checked {
		t.Fatal("commit options ignored the applied project default")
	}
	commit("With sign-off", true)

	settings = openSettingsPage(t, app, "Git")
	settings.Press("id:settings.git.project")
	settings.Press("id:settings.git.staging-area")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	prepare("staged edit\n", "Override sign-off", true)
	app.Press(option)
	commit("Override sign-off", false)
	prepare("next staged edit\n", "Sign off staged changes", true)
	if app.Find(option).Props.Checked {
		t.Fatal("commit options did not preserve sign-off toggle across commits")
	}
	app.Press("id:commit.options")
	app.WaitForGone(option, uiWait)
	settings = openSettingsPage(t, app, "Git")
	settings.Press("id:settings.git.project")
	if !settings.Find("id:settings.git.signOff").Props.Checked {
		t.Fatal("a commit options toggle replaced the saved project default")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	app.Press("id:commit.options")
	app.WaitFor(option, uiWait)
	app.Press(option)
	commit("Sign off staged changes", true)
}

func TestSettingsGitEmptyCherryPick(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "notes.txt", "baseline\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Baseline")
	execGit(t, root, "switch", "-qc", "topic")
	execGit(t, root, "commit", "-q", "--allow-empty", "-m", "Empty on topic")
	execGit(t, root, "switch", "-q", "main")
	execGit(t, root, "commit", "-q", "--allow-empty", "-m", "Local starting point")
	head := execGit(t, root, "rev-parse", "HEAD")
	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	app.ChooseMenu("Git", "Show Git Log")
	const row = "id:git-log-commits >> text:Empty on topic"
	pick := func() {
		t.Helper()
		app.WaitFor(row, uiWait)
		app.RightClick(row)
		chooseWorkbenchMenu(app, "Cherry-Pick")
	}
	pick()
	app.WaitFor("id:notifications.balloon >> text:Skipped empty cherry-picks: 1", uiWait)
	if got := execGit(t, root, "rev-parse", "HEAD"); got != head {
		t.Fatalf("skipping the empty cherry-pick moved HEAD from %q to %q", head, got)
	}
	settings := openSettingsSearchResult(t, app, "On empty cherry-pick", "Git")
	settings.Press("id:settings.git.project")
	if !settings.Find("id:settings.git.emptySkip").Props.Checked {
		t.Fatal("Skip commit is not selected by default")
	}
	settings.Press("id:settings.git.emptyCreate")
	settings.Press("id:settings.git.global")
	if !settings.Find("id:settings.git.emptyCreate").Props.Checked {
		t.Fatal("Create empty commit did not apply to the global draft")
	}
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	pick()
	app.WaitFor("id:notifications.balloon >> text:Created empty commits: 1", uiWait)
	if got := execGit(t, root, "rev-parse", "HEAD^"); got != head {
		t.Fatalf("the new commit's parent is %q, want %q", got, head)
	}
	if paths := execGit(t, root, "diff", "--name-only", "HEAD^", "HEAD"); paths != "" {
		t.Fatalf("the new commit is not empty: %q", paths)
	}
}

func TestSettingsGitStashDiffTarget(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "notes.txt", "parent text\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Parent")
	writeSearchFixture(t, root, "notes.txt", "stashed text\n")
	writeSearchFixture(t, root, "untracked.txt", "stashed untracked text\n")
	execGit(t, root, "stash", "push", "--include-untracked", "-m", "Stash comparison")
	writeSearchFixture(t, root, "notes.txt", "local text\n")
	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	settings := openSettingsPage(t, app, "Commit")
	settings.Press("id:settings.commit.nonModal")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.DoublePress("id:folder-entries >> text:notes.txt")
	app.WaitFor("id:document-editor >> text:local text", uiWait)
	app.Commit("id:document-editor", "unsaved ")
	app.Key("mod+9")
	app.Press("role:tab Stash")
	app.WaitFor("id:git-unstash.list >> text:Stash comparison", uiWait)
	const diff = "id:git-unstash.diff"
	app.Press("id:git-unstash.preview")
	app.WaitFor(diff+" >> text:unsaved local text", uiWait)
	app.WaitFor(diff+" >> text:stashed text", uiWait)
	app.WaitFor(diff+" >> text:stashed untracked text", uiWait)
	const parent, local = "id:settings.git.stashDiffParent", "id:settings.git.stashDiffLocal"
	settings = openSettingsSearchResult(t, app, "Compare stashed changes when showing a diff", "Git")
	if !settings.Find(local).Props.Checked {
		t.Fatal("the default does not compare with the local version")
	}
	settings.Press(parent)
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	app.WaitFor(diff+" >> text:unsaved local text", uiWait)
	settings = openSettingsPage(t, app, "Git")
	settings.Press(parent)
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.WaitFor(diff+" >> text:parent text", uiWait)
	app.WaitForGone(diff+" >> text:unsaved local text", uiWait)
	app.WaitFor(diff+" >> text:stashed text", uiWait)
	diskEquals(t, filepath.Join(root, "notes.txt"), "local text\n")
}

func TestSettingsGitCombineStashShelf(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "changes.txt", "original\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Initial")
	writeSearchFixture(t, root, "changes.txt", "saved in stash\n")
	execGit(t, root, "stash", "push", "-m", "Fixture stash")
	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	app.Key("mod+k")
	app.Press("id:commit-tool-window >> role:tab Stash")
	app.WaitFor("id:git-unstash.list >> text:Fixture stash", uiWait)
	app.WaitForGone("id:commit-tool-window >> role:tab Shelf", uiWait)
	const setting = "id:settings.git.combineStashShelf"
	settings := openSettingsSearchResult(t, app, "Combine stashes and shelves", "Git")
	settings.Press("id:settings.git.project")
	settings.Press(setting)
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	const combined = "role:tab \"Stashes and Shelves\""
	app.WaitFor("id:commit-tool-window >> "+combined, uiWait)
	app.WaitFor("id:git-stashes-shelves >> id:git-unstash.list >> text:Fixture stash", uiWait)
	app.WaitFor("id:git-stashes-shelves >> id:git-shelf.entries", uiWait)
	app.WaitForGone("id:commit-tool-window >> role:tab Shelf", uiWait)
	settings = openSettingsPage(t, app, "Commit")
	settings.Press("id:settings.commit.nonModal")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.Key("mod+9")
	app.Press("id:git-tool-window >> " + combined)
	app.WaitFor("id:git-tool-window >> id:git-stashes-shelves >> id:git-unstash.list >> text:Fixture stash", uiWait)
	settings = openSettingsPage(t, app, "Git")
	settings.Press("id:settings.git.project")
	settings.Press(setting)
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.WaitForGone("id:git-tool-window >> "+combined, uiWait)
	app.WaitForGone("id:git-tool-window >> role:tab Shelf", uiWait)
	app.Press("id:git-tool-window >> role:tab Stash")
	app.WaitFor("id:git-tool-window >> id:git-unstash.list >> text:Fixture stash", uiWait)
}

func TestSettingsGitCommitAndPushDialog(t *testing.T) {
	root, _, remote := remoteGitFixture(t)
	baseline := execGit(t, remote, "rev-parse", "main")
	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	commit := func(subject string) {
		t.Helper()
		writeSearchFixture(t, root, "shared.txt", subject+"\n")
		app.Key("mod+k")
		app.WaitFor("id:commit-changes >> role:treeitem shared.txt", uiWait)
		app.Clear("id:commit.message")
		app.Type("id:commit.message", subject)
		app.Press("id:commit.push")
		app.WaitFor("id:notifications.balloon >> text:1 file committed: "+subject, uiWait)
	}
	review := func() {
		t.Helper()
		app.WaitFor("id:git-push.run", uiWait)
		if got := execGit(t, remote, "rev-parse", "main"); got != baseline {
			t.Fatalf("commit pushed before review: %s", got)
		}
		app.Press("id:git-remote-dialog >> role:button Cancel")
		app.WaitForGone("id:git-remote-dialog", uiWait)
		app.WaitForGone("id:commit-changes >> role:treeitem shared.txt", uiWait)
	}
	commit("Review default push")
	review()
	const show, protected = "id:settings.git.showPushDialog", "id:settings.git.pushOnlyProtected"
	settings := openSettingsSearchResult(t, app, "Show Push dialog", "Git")
	settings.Press("id:settings.git.project")
	if !settings.Find(show).Props.Checked {
		t.Fatal("Push dialog was disabled by default")
	}
	settings.Press(protected)
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	commit("Review protected push")
	review()
	settings = openSettingsPage(t, app, "Git")
	settings.Press("id:settings.git.project")
	settings.Press(show)
	if !settings.Find(protected).Props.Disabled {
		t.Fatal("protected-only filter stays enabled with the Push dialog off")
	}
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	commit("Push without review")
	app.WaitFor("id:notifications.balloon >> text:Pushed to origin/main", uiWait)
	if app.Exists("id:git-remote-dialog") {
		t.Fatal("the Push dialog opened with the setting off")
	}
	if got, want := execGit(t, remote, "rev-parse", "main"), execGit(t, root, "rev-parse", "HEAD"); got != want {
		t.Fatalf("remote tip = %s, want %s", got, want)
	}
}

func TestSettingsGitCommitWarnings(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating a reserved filename requires a non-Windows filesystem")
	}
	root := t.TempDir()
	initGitFixture(t, root)
	execGit(t, root, "config", "core.autocrlf", "false")
	writeSearchFixture(t, root, "notes.txt", "before\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Initial")
	execGit(t, root, "switch", "--detach", "HEAD")
	head := execGit(t, root, "rev-parse", "HEAD")
	writeSearchFixture(t, root, "notes.txt", "CRLF\r\n")
	writeSearchFixture(t, root, "NUL.txt", "reserved on Windows\n")
	writeSearchFixture(t, root, "payload.bin", strings.Repeat("\x00", 1024*1024+1))
	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	settings := openSettingsSearchResult(t, app, "Warn when committing files larger than", "Git")
	settings.Press("id:settings.git.project")
	const limit = "id:settings.git.largeFileMB"
	replaceNumberSetting(settings, limit, 1)
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.Key("mod+k")
	app.WaitFor("id:commit-changes >> role:treeitem payload.bin", uiWait)
	for _, name := range []string{"NUL.txt", "payload.bin"} {
		checkbox := "id:commit-changes >> role:checkbox Include " + name + " in commit"
		if !app.Find(checkbox).Props.Checked {
			app.Press(checkbox)
		}
	}
	app.Type("id:commit.message", "Commit reviewed files")
	app.Press("id:commit.apply")
	for _, message := range []string{
		"is in detached HEAD", "Windows reserves the name", "large file (payload.bin, 1 MB)", "has CRLF line separators (notes.txt)",
	} {
		app.WaitFor("id:commit-tool-window >> text:"+message, uiWait)
	}
	if got := execGit(t, root, "rev-parse", "HEAD"); got != head {
		t.Fatalf("the commit proceeded before warning review: %q", got)
	}
	settings = openSettingsPage(t, app, "Git")
	settings.Press("id:settings.git.project")
	for _, id := range []string{"warnCRLF", "warnDetachedHead", "warnBadFileNames", "warnLargeFiles"} {
		settings.Press("id:settings.git." + id)
	}
	if !settings.Find(limit).Props.Disabled {
		t.Fatal("the large-file limit is editable with its warning off")
	}
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.Press("id:commit.apply")
	app.WaitFor("id:notifications.balloon >> text:3 files committed: Commit reviewed files", uiWait)
	if got := execGit(t, root, "show", "HEAD:notes.txt"); got != "CRLF\r\n" {
		t.Fatalf("the selected commit contents changed: %q", got)
	}
}

func TestSettingsGitProjectBranchStatus(t *testing.T) {
	root, peer, _ := remoteGitFixture(t)
	writeSearchFixture(t, peer, "incoming.txt", "peer changes\n")
	execGit(t, peer, "add", ".")
	execGit(t, peer, "commit", "-qm", "Advance peer")
	execGit(t, peer, "push", "-q", "origin", "main")
	writeSearchFixture(t, root, "outgoing.txt", "local changes\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Advance local")
	writeSearchFixture(t, root, "draft.txt", "uncommitted changes\n")
	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	const status = "id:project.git.branchStatus"
	const toggle = "id:settings.git.showProjectBranch"
	if app.Exists(status) {
		t.Fatal("branch status appeared with the setting off")
	}
	settings := openSettingsSearchResult(t, app, "Show branch and incoming/outgoing commits", "Git")
	settings.Press("id:settings.git.project")
	settings.Press(toggle)
	settings.Press("id:settings.apply")
	app.WaitFor(status+" >> text:main", uiWait)
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	app.WaitFor(status+" >> text:1 Δ", uiWait)
	app.WaitFor("id:project.git.outgoing >> text:1", uiWait)
	app.ChooseMenu("Git", "Fetch")
	app.WaitFor("id:project.git.incoming >> text:1", uiWait)
	settings = openSettingsPage(t, app, "Git")
	settings.Press("id:settings.git.project")
	settings.Press(toggle)
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.WaitForGone(status, uiWait)
}
