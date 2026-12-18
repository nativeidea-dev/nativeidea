package workbench

import (
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestSettingsCommitTodoChecks(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	const original = "# TODO already on HEAD\n\nline to edit\n"
	const selected = "# TODO already on HEAD\n\n# TODO selected\n# FIXME selected\n"
	writeSearchFixture(t, root, "notes.txt", original)
	writeSearchFixture(t, root, "other.txt", "original\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Baseline")
	head := execGit(t, root, "rev-parse", "HEAD")
	writeSearchFixture(t, root, "notes.txt", selected)
	writeSearchFixture(t, root, "other.txt", "# TODO excluded\n")
	app := startLocalProject(t, root)

	const include = "id:settings.commit.includeChangesByDefault"
	const check = "id:settings.commit.checkTodo"
	const postpone = "id:settings.commit.postponeSlowChecks"
	settings := openSettingsSearchResult(t, app, "Check TODO", "Commit")
	for _, field := range []string{include, check, postpone} {
		if !settings.Find(field).Props.Checked {
			t.Fatalf("%s was disabled by default", field)
		}
	}
	settings.Press(postpone)
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	settings = openSettingsSearchResult(t, app, "Check TODO", "Commit")
	if !settings.Find(postpone).Props.Checked {
		t.Fatal("Cancel discarded the saved commit setting")
	}
	settings.Press("id:settings.commit.project")
	settings.Press(include)
	settings.Press(check)
	settings.Press("id:settings.reset")
	if !settings.Find(include).Props.Checked || !settings.Find(check).Props.Checked {
		t.Fatal("Reset did not restore the inherited commit settings")
	}
	settings.Press(include)
	settings.Press(postpone)
	settings.Press("id:settings.apply")
	settings.Press("id:settings.commit.global")
	if !settings.Find(include).Props.Checked || !settings.Find(postpone).Props.Checked {
		t.Fatal("project overrides changed the application settings")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	settings = openSettingsPage(t, app, "TODO")
	settings.Press("id:settings.todo.addFilter")
	settings.Type("id:settings.todo.filter.name", "Fixes only")
	settings.Press("id:settings.todo.filter.pattern.fixme")
	settings.Press("id:settings.todo.filter.save")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	app.Key("mod+k")
	const notes = "id:commit-changes >> role:checkbox Include notes.txt in commit"
	const other = "id:commit-changes >> role:checkbox Include other.txt in commit"
	app.WaitFor(notes, uiWait)
	if app.Find(notes).Props.Checked || app.Find(other).Props.Checked {
		t.Fatal("new changes were included despite the saved project preference")
	}
	app.Press(notes)
	app.Type("id:commit.message", "Review selected TODOs")
	app.Press("id:commit.options")
	app.WaitFor("id:commit.todo.filter", uiWait)
	if app.Find("id:commit.options.postponeSlowChecks").Props.Checked {
		t.Fatal("the commit options did not read the project override")
	}
	app.Press("id:commit.todo.filter")
	chooseWorkbenchMenu(app, "Fixes only")
	app.Press("id:commit.options.runChecks")
	app.WaitFor("text:1 TODO item found in the changed lines", uiWait)
	if got := execGit(t, root, "rev-parse", "HEAD"); got != head {
		t.Fatal("Run Commit Checks created a commit")
	}
	app.Press("id:commit.checks.review")
	const review = "id:todo.review.items"
	app.WaitFor(review+" >> text:FIXME selected", uiWait)
	for _, item := range []string{"TODO already on HEAD", "TODO excluded", "TODO selected"} {
		if app.Exists(review + " >> text:" + item) {
			t.Fatalf("the check included %q", item)
		}
	}
	app.WaitFor("id:todo.review.preview", uiWait)
	app.Press("id:todo.review.close")
	app.WaitForGone("id:todo.review", uiWait)

	const revised = "# TODO already on HEAD\n\n# FIXME revised after the check\n"
	writeSearchFixture(t, root, "notes.txt", revised)
	app.Press("id:commit.apply")
	app.WaitFor("text:1 TODO item found in the changed lines", uiWait)
	if got := execGit(t, root, "rev-parse", "HEAD"); got != head {
		t.Fatal("a previous approval allowed different contents to be committed")
	}
	app.Press("id:commit.checks.review")
	app.WaitFor(review+" >> text:FIXME revised after the check", uiWait)
	app.Press("id:todo.review.close")
	app.Press("id:commit.apply")
	app.WaitFor("id:notifications.balloon >> text:1 file committed: Review selected TODOs", uiWait)
	if got := execGit(t, root, "show", "HEAD:notes.txt"); got != revised {
		t.Fatalf("committed notes = %q", got)
	}
	if got := execGit(t, root, "show", "HEAD:other.txt"); got != "original\n" {
		t.Fatalf("excluded file was committed with content %q", got)
	}
}

func TestCommitTodoReviewUsesCommittedIndex(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	const baseline = "# TODO existing\n\nbase\n"
	const staged = "# TODO existing\n\n# TODO staged\n"
	writeSearchFixture(t, root, "notes.txt", baseline)
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Baseline")
	baselineHead := execGit(t, root, "rev-parse", "HEAD")
	writeSearchFixture(t, root, "notes.txt", staged)
	execGit(t, root, "add", "notes.txt")
	writeSearchFixture(t, root, "notes.txt", "# FIXME in working tree\n")
	app := startLocalProject(t, root)
	settings := openSettingsPage(t, app, "Git")
	settings.Press("id:settings.git.staging-area")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.Key("mod+k")
	app.WaitFor("id:commit-changes >> role:treeitem notes.txt >> nth=0", uiWait)
	app.Type("id:commit.message", "Commit staging snapshot")
	app.Press("id:commit.push")
	app.WaitFor("text:1 TODO item found in the changed lines", uiWait)
	if got := execGit(t, root, "rev-parse", "HEAD"); got != baselineHead {
		t.Fatal("Commit and Push advanced HEAD before completing the checks")
	}
	app.Type("id:commit.message", " after review")
	app.Press("id:commit.apply")
	notification := "id:notifications.balloon"
	app.WaitFor(notification+" >> text:1 TODO item in committed changes", uiWait)
	app.Press(notification + " >> role:button Review TODOs")
	const items = "id:todo.review.items"
	app.WaitFor(items+" >> text:TODO staged", uiWait)
	if app.Exists(items+" >> text:TODO existing") || app.Exists(items+" >> text:FIXME in working tree") {
		t.Fatal("the committed review scanned unchanged or unstaged lines")
	}
	if got := execGit(t, root, "show", "HEAD:notes.txt"); got != staged {
		t.Fatalf("the committed file = %q", got)
	}
	if got := execGit(t, root, "diff", "--", "notes.txt"); !strings.Contains(got, "# FIXME in working tree") {
		t.Fatalf("the unstaged version was lost: %s", got)
	}
}

func TestSettingsCommitMessageInspections(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "notes.txt", "original\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Baseline")
	writeSearchFixture(t, root, "notes.txt", "modified\n")
	app := startLocalProject(t, root)
	settings := openSettingsSearchResult(t, app, "Limit body line", "Commit")
	const wrap = "id:settings.commit.wrapAtMargin"
	if !settings.Find(wrap).Props.Disabled {
		t.Fatal("hard wrapping was enabled while body line limits were off")
	}
	settings.Press("id:settings.commit.project")
	settings.Press("id:settings.commit.limitBody")
	replaceNumberSetting(settings, "id:settings.commit.subjectLimit", 21)
	replaceNumberSetting(settings, "id:settings.commit.bodyLimit", 24)
	settings.Press("id:settings.commit.clearInitialMessage")
	settings.Press("id:settings.apply")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	app.Key("mod+k")
	app.WaitFor("id:commit-changes >> role:treeitem notes.txt", uiWait)
	const message = "id:commit.message"
	const long = "12345678901234567890😀\na body that runs beyond the limit"
	app.Type(message, long)
	app.WaitFor("text:Subject line length 22/21", uiWait)
	app.WaitFor("text:Body line 2 is longer than 24 characters", uiWait)
	app.WaitFor("id:commit.message.margin", uiWait)
	app.Press("id:commit.message.addBlankLine")
	app.WaitUntil(uiWait, func() bool {
		return app.Find(message).Text == strings.Replace(long, "\n", "\n\n", 1)
	})
	app.WaitFor("text:Body line 3 is longer than 24 characters", uiWait)

	settings = openSettingsSearchResult(t, app, "Wrap when typing", "Commit")
	settings.Press("id:settings.commit.project")
	settings.Press(wrap)
	settings.Press("id:settings.commit.showRightMargin")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.WaitForGone("id:commit.message.margin", uiWait)
	app.Clear(message)
	app.Type(message, "Commit message\n\nwords before the margin and after")
	const wrapped = "Commit message\n\nwords before the margin\nand after"
	app.WaitUntil(uiWait, func() bool { return app.Find(message).Text == wrapped })
	app.Key("mod+enter")
	app.WaitForGone("id:commit-changes >> role:treeitem notes.txt", uiWait)
	if got := execGit(t, root, "log", "-1", "--format=%B"); strings.TrimSpace(got) != wrapped {
		t.Fatalf("committed message = %q, want %q", got, wrapped)
	}
	app.WaitUntil(uiWait, func() bool { return app.Find(message).Text == "" })
}

func TestSettingsCommitModalInterface(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "notes.txt", "baseline\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Baseline")
	writeSearchFixture(t, root, "notes.txt", "shelve into a stash\n")
	execGit(t, root, "stash", "push", "-qm", "Fixture stash")
	writeSearchFixture(t, root, "notes.txt", "# TODO checked before commit\n")
	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	app.Key("mod+k")
	app.WaitFor("id:commit-tool-window", uiWait)
	settings := openSettingsSearchResult(t, app, "non-modal commit", "Commit")
	const mode = "id:settings.commit.nonModal"
	settings.Press("id:settings.commit.project")
	settings.Press(mode)
	if !settings.Find("id:settings.commit.postponeSlowChecks").Props.Disabled {
		t.Fatal("modal commits allowed deferred checks")
	}
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.WaitForGone("id:commit-tool-window", uiWait)
	app.Key("mod+9")
	app.WaitFor("id:git-tool-window >> role:tab Local Changes", uiWait)
	app.Press("id:git-tool-window >> role:tab Stash")
	app.WaitFor("id:git-unstash.list >> text:On main: Fixture stash", uiWait)

	const dialog = "id:git-commit-dialog"
	const message = dialog + " >> id:commit.message"
	app.Key("mod+k")
	app.WaitFor(dialog, uiWait)
	app.WaitUntil(uiWait, func() bool { return app.Find(message).Focused })
	app.Type(message, "Review modal commit")
	app.Press(dialog + " >> id:commit.apply")
	app.WaitFor(dialog+" >> text:1 TODO item found in the changed lines", uiWait)
	app.Key("Escape")
	app.WaitForGone(dialog, uiWait)
	app.Key("mod+k")
	app.WaitFor(dialog, uiWait)
	if got := app.Find(message).Text; got != "Review modal commit" {
		t.Fatalf("reopened commit message = %q", got)
	}
	app.Press(dialog + " >> id:commit.apply")
	app.WaitForGone(dialog, uiWait)
	if got := execGit(t, root, "log", "-1", "--format=%s"); got != "Review modal commit\n" {
		t.Fatalf("last subject = %q", got)
	}
	settings = openSettingsSearchResult(t, app, "non-modal commit", "Commit")
	settings.Press("id:settings.commit.project")
	settings.Press(mode)
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.Key("mod+k")
	app.WaitFor("id:commit-tool-window", uiWait)
	app.WaitUntil(uiWait, func() bool { return app.Find("id:commit.message").Focused })
}

func TestSettingsCommitAnalyzeCode(t *testing.T) {
	if _, err := exec.LookPath("gopls"); err != nil {
		t.Skip("commit code analysis needs gopls")
	}
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "go.mod", "module example.test/commit\n\ngo 1.22\n")
	writeSearchFixture(t, root, "example.go", "package example\n\nfunc Value() int { return 1 }\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Baseline")
	head := execGit(t, root, "rev-parse", "HEAD")
	const staged = "package example\n\nfunc Value() int { return missingValue }\n"
	writeSearchFixture(t, root, "example.go", staged)
	execGit(t, root, "add", ".")
	writeSearchFixture(t, root, "example.go", "package example\n\nfunc Value() int { return 2 }\n")
	app := startLocalProject(t, root)
	settings := openSettingsPage(t, app, "Git")
	settings.Press("id:settings.git.staging-area")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	settings = openSettingsSearchResult(t, app, "Analyze code", "Commit")
	const analyze = "id:settings.commit.analyzeCode"
	if !settings.Find(analyze).Props.Checked {
		t.Fatal("code analysis was off by default")
	}
	settings.Press("id:settings.commit.project")
	settings.Press("id:settings.commit.postponeSlowChecks")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	app.Key("mod+k")
	app.WaitFor("id:commit-changes >> role:treeitem example.go >> nth=0", uiWait)
	app.Type("id:commit.message", "Check staged code")
	app.Press("id:commit.apply")
	app.WaitFor("text:1 error found in 1 file", 20*time.Second)
	if got := execGit(t, root, "rev-parse", "HEAD"); got != head {
		t.Fatal("the code check advanced HEAD")
	}
	app.Press("id:commit.checks.code")
	review := app.Surface("id:commit.code.review")
	review.WaitFor("id:commit.code.issues >> text:example.go:3  undefined: missingValue", uiWait)
	review.Key("Escape")
	waitSettingsWindowClosed(app)

	settings = openSettingsSearchResult(t, app, "Analyze code", "Commit")
	settings.Press("id:settings.commit.project")
	settings.Press(analyze)
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.Press("id:commit.apply")
	app.WaitFor("id:notifications.balloon >> text:1 file committed: Check staged code", uiWait)
	if got := execGit(t, root, "show", "HEAD:example.go"); got != staged {
		t.Fatalf("committed source = %q", got)
	}
}
