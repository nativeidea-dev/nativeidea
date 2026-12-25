package workbench

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func execGitWithEnv(t *testing.T, dir string, env []string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
	return string(out)
}

func TestGitLogFiltersToolbarAndShortcuts(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "alpha/a.txt", "alpha1\n")
	execGit(t, root, "add", ".")
	execGitWithEnv(t, root, []string{
		"GIT_AUTHOR_NAME=Alice", "GIT_AUTHOR_EMAIL=alice@example.com",
		"GIT_AUTHOR_DATE=2025-02-01T10:00:00Z", "GIT_COMMITTER_DATE=2025-02-01T10:00:00Z",
	}, "commit", "-qm", "Alpha commit 101")
	firstHash := strings.TrimSpace(execGit(t, root, "rev-parse", "HEAD"))
	firstShort := firstHash[:7]

	writeSearchFixture(t, root, "beta/b.txt", "beta1\n")
	execGit(t, root, "add", ".")
	execGitWithEnv(t, root, []string{
		"GIT_AUTHOR_NAME=Bob", "GIT_AUTHOR_EMAIL=bob@example.com",
	}, "commit", "-qm", "BETA feature 202")

	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	app.ChooseMenu("Git", "Show Git Log")

	const commits = "id:git-log-commits"
	app.WaitFor(commits+" >> role:option \"BETA feature 202\"", uiWait)
	app.WaitFor(commits+" >> role:option \"Alpha commit 101\"", uiWait)
	if app.Exists("id:git-log.headers") {
		t.Fatal("column headers should be hidden by default")
	}
	if app.Exists(commits + " >> role:option \"BETA feature 202\" >> id:git-log.hash") {
		t.Fatal("hash column should be hidden by default")
	}

	// Regex + Match Case search toggles
	app.Press("id:git-log.match-case")
	app.Press("id:git-log.regex")
	app.Type("id:git-log.search", "BETA.*[0-9]{3}")
	app.WaitForGone(commits+" >> role:option \"Alpha commit 101\"", uiWait)
	app.WaitFor(commits+" >> role:option \"BETA feature 202\"", uiWait)
	app.Clear("id:git-log.search")
	app.Press("id:git-log.regex")
	app.Press("id:git-log.match-case")
	app.WaitFor(commits+" >> role:option \"Alpha commit 101\"", uiWait)

	// User dropdown filter & clear
	app.Press("id:git-log.filter-user")
	chooseWorkbenchMenu(app, "Alice")
	app.WaitForGone(commits+" >> role:option \"BETA feature 202\"", uiWait)
	app.WaitFor(commits+" >> role:option \"Alpha commit 101\"", uiWait)
	app.Press("id:git-log.clear-user")
	app.WaitFor(commits+" >> role:option \"BETA feature 202\"", uiWait)

	// Paths dropdown filter via NSGo dialog & clear
	app.Press("id:git-log.filter-paths")
	chooseWorkbenchMenu(app, "Select…")
	app.WaitFor("id:git-log-prompt-dialog", uiWait)
	app.Type("id:git-log-prompt.input", "alpha")
	app.Press("id:git-log-prompt.apply")
	app.WaitForGone("id:git-log-prompt-dialog", uiWait)
	app.WaitForGone(commits+" >> role:option \"BETA feature 202\"", uiWait)
	app.WaitFor(commits+" >> role:option \"Alpha commit 101\"", uiWait)
	app.Press("id:git-log.clear-paths")
	app.WaitFor(commits+" >> role:option \"BETA feature 202\"", uiWait)

	// Date dropdown filter (Last 7 Days hides old 2025 commit) & clear
	app.Press("id:git-log.filter-date")
	chooseWorkbenchMenu(app, "Last 7 Days")
	app.WaitForGone(commits+" >> role:option \"Alpha commit 101\"", uiWait)
	app.WaitFor(commits+" >> role:option \"BETA feature 202\"", uiWait)
	app.Press("id:git-log.clear-date")
	app.WaitFor(commits+" >> role:option \"Alpha commit 101\"", uiWait)

	// View Options toggles Column Headers and Hash column ON then back OFF
	app.Press("id:git-log.view-options")
	chooseWorkbenchMenu(app, "Show Column Headers")
	app.WaitFor("id:git-log.headers", uiWait)
	app.Press("id:git-log.view-options")
	chooseWorkbenchMenu(app, "Show Column Headers")
	app.WaitForGone("id:git-log.headers", uiWait)

	app.Press("id:git-log.view-options")
	chooseWorkbenchMenu(app, "Show Hash Column")
	app.WaitFor(commits+" >> role:option \"BETA feature 202\" >> id:git-log.hash", uiWait)
	app.Press("id:git-log.view-options")
	chooseWorkbenchMenu(app, "Show Hash Column")
	app.WaitForGone(commits+" >> role:option \"BETA feature 202\" >> id:git-log.hash", uiWait)

	// Go to Ref / Hash jumps to first commit by short hash; compact details shows clickable short hash
	app.Press("id:git-log.go-to-ref")
	app.WaitFor("id:git-log-prompt-dialog", uiWait)
	app.Type("id:git-log-prompt.input", firstShort)
	app.Press("id:git-log-prompt.apply")
	app.WaitForGone("id:git-log-prompt-dialog", uiWait)
	app.WaitFor("id:git-log.meta-hash >> text:"+firstShort, uiWait)
	app.Press("id:git-log.meta-hash")
	if got := app.Clipboard; got != firstHash {
		t.Fatalf("clicking compact short hash copied %q, want %q", got, firstHash)
	}

	// Log shortcuts: Focus commits, F3 toggles bookmark, Left goes to child, Right goes to parent, Ctrl+L focuses filter
	app.Press(commits + " >> role:option \"Alpha commit 101\"")
	app.Focus(commits)
	app.Key("f3")
	app.Press("id:git-log.bookmarks")
	app.WaitFor("id:"+popupMenuID+" >> label:"+firstShort, uiWait)
	app.Key("Escape")
	app.WaitForGone("id:"+popupMenuID, uiWait)

	app.Press(commits + " >> role:option \"Alpha commit 101\"")
	app.Focus(commits)
	app.Key("Left")
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:git-log-message") && strings.Contains(app.Find("id:git-log-message").Text, "BETA feature 202")
	})
	app.Key("Right")
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:git-log-message") && strings.Contains(app.Find("id:git-log-message").Text, "Alpha commit 101")
	})

	// F2 opens NSGo Edit Commit Message dialog on selected HEAD commit
	app.Press(commits + " >> role:option \"BETA feature 202\"")
	app.Focus(commits)
	app.Key("f2")
	app.WaitFor("id:git-log-prompt-dialog", uiWait)
	app.Clear("id:git-log-prompt.input")
	app.Type("id:git-log-prompt.input", "BETA feature edited")
	app.Press("id:git-log-prompt.apply")
	app.WaitForGone("id:git-log-prompt-dialog", uiWait)
	app.WaitFor(commits+" >> role:option \"BETA feature edited\"", uiWait)

	// Ctrl+L focuses search input
	app.Key("ctrl+l")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:git-log.search").Focused })
}

func TestGitLogBranchCommitMenusAndRightPanel(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "dir/file.txt", "base\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Base commit")
	baseHash := strings.TrimSpace(execGit(t, root, "rev-parse", "HEAD"))

	execGit(t, root, "branch", "feature")
	writeSearchFixture(t, root, "dir/file.txt", "second\n")
	execGit(t, root, "commit", "-qam", "Second commit")

	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	app.ChooseMenu("Git", "Show Git Log")

	// Right panel: directory tree on top + metadata on bottom + toggleable Diff Preview column
	app.WaitFor("id:git-log-commits >> role:option \"Second commit\"", uiWait)
	app.Press("id:git-log-commits >> role:option \"Second commit\"")
	app.WaitFor("id:git-log-files.toolbar", uiWait)
	app.WaitFor("id:git-log-files >> text:dir", uiWait)
	app.WaitFor("id:git-log-files >> text:file.txt", uiWait)
	app.WaitFor("id:git-log.metadata", uiWait)
	app.WaitFor("id:git-log.meta-author", uiWait)
	app.WaitFor("id:git-log.meta-date", uiWait)
	app.WaitFor("id:git-log.parent."+baseHash[:7], uiWait)

	// Toggle Diff Preview column on and back off via files toolbar (hidden by default)
	if app.Exists("id:git-log.diff-column") {
		t.Fatal("Diff Preview column should be hidden by default")
	}
	app.Press("id:git-log-files.toggle-preview")
	app.WaitFor("id:git-log.diff-column", uiWait)
	app.Press("id:git-log-files.toggle-preview")
	app.WaitForGone("id:git-log.diff-column", uiWait)

	// Clicking parent hash link in metadata jumps to parent commit
	app.Press("id:git-log.parent." + baseHash[:7])
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:git-log-message") && strings.Contains(app.Find("id:git-log-message").Text, "Base commit")
	})

	// Left branch tree context menu: delete local branch via NSGo confirm dialog (0 OS alerts)
	app.WaitFor(`id:git-log.branches >> text:"feature"`, uiWait)
	app.RightClick(`id:git-log.branches >> text:"feature"`)
	chooseWorkbenchMenu(app, "Delete")
	app.WaitFor("id:"+workbenchAlertDialogID, uiWait)
	if alerts := app.Alerts(); len(alerts) != 0 {
		t.Fatalf("branch delete opened OS alert %+v instead of NSGo dialog", alerts)
	}
	app.Press("id:workbench.alert.action.1")
	app.WaitForGone("id:"+workbenchAlertDialogID, uiWait)
	app.WaitForGone(`id:git-log.branches >> text:"feature"`, uiWait)

	// Commit context menu: Undo Commit via NSGo confirm dialog
	app.RightClick("id:git-log-commits >> text:\"Second commit\"")
	chooseWorkbenchMenu(app, "Undo Commit…")
	app.WaitFor("id:"+workbenchAlertDialogID, uiWait)
	if alerts := app.Alerts(); len(alerts) != 0 {
		t.Fatalf("undo commit opened OS alert %+v instead of NSGo dialog", alerts)
	}
	app.Press("id:workbench.alert.action.1")
	app.WaitForGone("id:"+workbenchAlertDialogID, uiWait)
	app.WaitForGone("id:git-log-commits >> role:option \"Second commit\"", uiWait)
	diskEquals(t, filepath.Join(root, "dir", "file.txt"), "second\n")
}

func TestDockedStashTreeAdaptiveShelfAndTabBadges(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "a.txt", "base a\n")
	writeSearchFixture(t, root, "b.txt", "base b\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Initial")

	writeSearchFixture(t, root, "a.txt", "stashed a\n")
	writeSearchFixture(t, root, "b.txt", "stashed b\n")
	execGit(t, root, "stash", "push", "-m", "Docked stash entry")

	writeSearchFixture(t, root, "a.txt", "working modification\n")

	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	app.Key("mod+k")
	app.WaitFor("id:commit-tool-window", uiWait)

	// Verify Commit & Stash tab count badges
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:git-tab.badge.commit") && app.Find("id:git-tab.badge.commit").Text == "1"
	})
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:git-tab.badge.stash") && app.Find("id:git-tab.badge.stash").Text == "1"
	})

	// Switch to docked Stash tab: verify tree + changed files + diff preview + Create Branch + Drop via NSGo dialog
	app.Press("id:commit-tool-window >> role:tab Stash")
	app.WaitFor("id:git-stash-docked", uiWait)
	app.WaitFor("id:git-stash.toolbar", uiWait)
	app.WaitFor("id:git-unstash.list >> text:Docked stash entry", uiWait)
	app.WaitFor("id:git-stash.files >> role:treeitem a.txt", uiWait)
	app.WaitFor("id:git-stash.files >> role:treeitem b.txt", uiWait)

	// Select file and toggle diff preview
	app.Press("id:git-stash.files >> role:treeitem a.txt")
	app.Press("id:git-unstash.preview")
	app.WaitFor("id:git-unstash.diff >> text:stashed a", uiWait)

	// Drop Stash via toolbar -> NSGo dialog (0 OS alerts) -> cancel first, then confirm
	app.Press("id:git-unstash.drop")
	app.WaitFor("id:"+workbenchAlertDialogID, uiWait)
	if alerts := app.Alerts(); len(alerts) != 0 {
		t.Fatalf("docked stash drop opened OS alert %+v", alerts)
	}
	app.Press("id:workbench.alert.action.0")
	app.WaitForGone("id:"+workbenchAlertDialogID, uiWait)
	app.WaitFor("id:git-unstash.list >> text:Docked stash entry", uiWait)

	// Create branch from stash via context menu (NSGo dialog)
	app.RightClick("id:git-unstash.list >> text:Docked stash entry")
	chooseWorkbenchMenu(app, "Create Branch…")
	app.WaitFor("id:git-log-prompt-dialog", uiWait)
	app.Type("id:git-log-prompt.input", "from-stash")
	app.Key("Escape")
	app.WaitForGone("id:git-log-prompt-dialog", uiWait)

	// Confirm drop stash
	app.Press("id:git-unstash.drop")
	app.WaitFor("id:"+workbenchAlertDialogID, uiWait)
	app.Press("id:workbench.alert.action.1")
	app.WaitForGone("id:"+workbenchAlertDialogID, uiWait)
	app.WaitFor("id:git-unstash.list >> text:No stashes", uiWait)

	// Shelve change silently -> Shelf badge appears & Shelf splits vertically in left Commit dock
	app.Key("mod+shift+h")
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:git-tab.badge.shelf") && app.Find("id:git-tab.badge.shelf").Text == "1"
	})
	app.Press("id:commit-tool-window >> role:tab Shelf")
	app.WaitFor("id:git-shelf.entries", uiWait)
	app.WaitFor("id:git-shelf.preview", uiWait)
	listBounds := app.Find("id:git-shelf.entries").Bounds()
	previewBounds := app.Find("id:git-shelf.preview").Bounds()
	if previewBounds.Origin.Y <= listBounds.Origin.Y {
		t.Fatalf("Shelf in left Commit dock did not split vertically: list=%v preview=%v", listBounds, previewBounds)
	}
}

func TestGitFileDiffViewerToolbarRevertAndWindowToggle(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	base := "line 1\nline 2\nline 3\nline 4\nline 5\nline 6\nline 7\nline 8\nline 9\nline 10\n"
	writeSearchFixture(t, root, "first.txt", base)
	writeSearchFixture(t, root, "second.txt", "second base\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Initial")

	modified := "line 1 modified\nline 2\nline 3\nline 4\nline 5\nline 6\nline 7\nline 8\nline 9\nline 10 modified\n"
	writeSearchFixture(t, root, "first.txt", modified)
	writeSearchFixture(t, root, "second.txt", "second changed\n")

	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	app.Key("mod+k")
	app.WaitFor(`id:commit-changes >> role:treeitem "first.txt"`, uiWait)
	app.Press(`id:commit-changes >> role:treeitem "first.txt"`)
	app.Key("mod+d")

	// Opens in Editor Tab by default with full toolbar
	app.WaitFor("id:git-file-diff.toolbar", uiWait)
	app.WaitFor("id:git-file-diff.patch >> text:line 1 modified", uiWait)
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:git-file-diff.hunk-count") && app.Find("id:git-file-diff.hunk-count").Text == "2 differences"
	})

	// Switch Unified / Split & Soft Wrap
	app.Press("id:git-file-diff.unified")
	if !app.Find("id:git-file-diff.unified").Props.Selected {
		t.Fatal("Diff viewer did not toggle to unified mode")
	}
	app.Press("id:git-file-diff.split")
	app.Press("id:git-file-diff.soft-wrap")

	// Navigate Next File -> second.txt, then Previous File -> first.txt
	app.Press("id:git-file-diff.next-file")
	app.WaitFor("id:git-file-diff.patch >> text:second changed", uiWait)
	app.Press("id:git-file-diff.prev-file")
	app.WaitFor("id:git-file-diff.patch >> text:line 1 modified", uiWait)

	// Revert first hunk via toolbar + NSGo confirm bar
	app.Press("id:git-file-diff.revert-hunk")
	app.WaitFor("id:git-file-diff.revert-confirm", uiWait)
	app.Press("id:git-file-diff.revert-apply")
	app.WaitForGone("id:git-file-diff.revert-confirm", uiWait)
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:git-file-diff.hunk-count") && app.Find("id:git-file-diff.hunk-count").Text == "1 difference"
	})
	diskBytes, err := os.ReadFile(filepath.Join(root, "first.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(diskBytes), "line 1\n") || !strings.Contains(string(diskBytes), "line 10 modified") {
		t.Fatalf("first.txt after revert hunk = %q", string(diskBytes))
	}

	// Move from Editor Tab -> Separate Window -> back to Editor Tab while preserving fileIndex & unified mode
	app.Press("id:git-file-diff.unified")
	app.Press("id:git-file-diff.next-file")
	app.WaitFor("id:git-file-diff.patch >> text:second changed", uiWait)
	app.Press("id:git-file-diff.move")
	detached := app.Surface("index:1")
	detached.WaitFor("id:git-file-diff.toolbar", uiWait)
	detached.WaitFor("id:git-file-diff.patch >> text:second changed", uiWait)
	if !detached.Find("id:git-file-diff.unified").Props.Selected {
		t.Fatal("move to separate window did not preserve unified mode")
	}
	detached.Press("id:git-file-diff.move")
	app.WaitUntil(uiWait, func() bool { return len(app.Surfaces()) == 1 })
	app.WaitFor(`role:tab "Diff: first.txt"`, uiWait)
	app.WaitFor("id:git-file-diff.patch >> text:second changed", uiWait)
	if !app.Find("id:git-file-diff.unified").Props.Selected {
		t.Fatal("move back to editor tab did not preserve unified mode")
	}

	// P0 #3: Diff viewer shortcuts must NOT fire when the diff tab is hidden in group.warm
	app.Key("mod+1")
	app.WaitFor(`id:folder-entries >> text:"first.txt"`, uiWait)
	app.DoublePress(`id:folder-entries >> text:"first.txt"`)
	app.WaitFor("id:document-editor", uiWait)
	app.Key("ctrl+shift+left")
	// Switch back to diff tab and confirm it is still on second.txt (not switched by warm tab shortcut)
	app.Press(`role:tab "Diff: first.txt"`)
	app.WaitFor("id:git-file-diff.patch >> text:second changed", uiWait)

	// P0 #2: Dirty editor tab protection on Revert Hunk preserves unsaved edits via saveBeforeClose
	app.Press(`role:tab "first.txt"`)
	app.WaitFor("id:document-editor", uiWait)
	app.Type("id:document-editor", "unsaved ")
	app.Press(`role:tab "Diff: first.txt"`)
	app.Press("id:git-file-diff.prev-file")
	app.WaitFor("id:git-file-diff.patch >> text:line 10 modified", uiWait)
	app.Press("id:git-file-diff.revert-hunk")
	app.WaitFor("id:git-file-diff.revert-confirm", uiWait)
	app.Press("id:git-file-diff.revert-apply")
	app.WaitForGone("id:git-file-diff.revert-confirm", uiWait)
	app.WaitUntil(uiWait, func() bool {
		b, err := os.ReadFile(filepath.Join(root, "first.txt"))
		return err == nil && strings.Contains(string(b), "unsaved ")
	})
}

func TestUnifiedHunkIndexForDiffBlock(t *testing.T) {
	// Unified hunk 0 contains TWO separate +/- change blocks separated by one context line;
	// unified hunk 1 contains ONE change block.
	patch := strings.Join([]string{
		"diff --git a/sample.txt b/sample.txt",
		"index 1111111..2222222 100644",
		"--- a/sample.txt",
		"+++ b/sample.txt",
		"@@ -1,5 +1,5 @@",
		"-line 1",
		"+line 1 edited",
		" line 2",
		"-line 3",
		"+line 3 edited",
		" line 4",
		" line 5",
		"@@ -20,3 +20,3 @@",
		" line 20",
		"-line 21",
		"+line 21 edited",
		" line 22",
	}, "\n") + "\n"

	cases := []struct {
		block int
		want  int
		ok    bool
	}{
		{0, 0, true},
		{1, 0, true},
		{2, 1, true},
		{3, -1, false},
		{-1, -1, false},
	}
	for _, tc := range cases {
		got, ok := unifiedHunkIndexForDiffBlock(patch, tc.block)
		if got != tc.want || ok != tc.ok {
			t.Errorf("unifiedHunkIndexForDiffBlock(block=%d) = (%d, %v), want (%d, %v)", tc.block, got, ok, tc.want, tc.ok)
		}
	}
}

func TestGitLogShortcutIsolationNewBranchEmptyAndMultiRootHistory(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "root.txt", "root v1\n")
	execGit(t, root, "add", "root.txt")
	execGit(t, root, "commit", "-qm", "Root initial")
	writeSearchFixture(t, root, "root.txt", "root v2\n")
	execGit(t, root, "commit", "-qam", "Root second")

	subDir := filepath.Join(root, "sub")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	initGitFixture(t, subDir)
	writeSearchFixture(t, subDir, "app.go", "package sub\n// v1\n")
	execGit(t, subDir, "add", "app.go")
	execGit(t, subDir, "commit", "-qm", "Subrepo initial")
	writeSearchFixture(t, subDir, "app.go", "package sub\n// v2\n")
	execGit(t, subDir, "commit", "-qam", "Subrepo second")

	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	app.ChooseMenu("Git", "Show Git Log")

	const commits = "id:git-log-commits"
	app.WaitFor(commits+` >> role:option "Root second"`, uiWait)
	app.Press(commits + ` >> role:option "Root second"`)
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:git-log-message") && strings.Contains(app.Find("id:git-log-message").Text, "Root second")
	})

	// P0 #3: Pressing Right while focus is in the changed-files tree must NOT hijack commit navigation
	app.WaitFor(`id:git-log-files >> text:"root.txt"`, uiWait)
	app.Press(`id:git-log-files >> text:"root.txt"`)
	app.Focus("id:git-log-files")
	app.Key("Right")
	app.Settle()
	if !app.Exists("id:git-log-message") || !strings.Contains(app.Find("id:git-log-message").Text, "Root second") {
		t.Fatalf("Right key in files tree hijacked commit navigation")
	}
	// When commits list itself is focused, Right navigates to parent and Left returns to child
	app.Focus(commits)
	app.Key("Right")
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:git-log-message") && strings.Contains(app.Find("id:git-log-message").Text, "Root initial")
	})
	app.Key("Left")
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:git-log-message") && strings.Contains(app.Find("id:git-log-message").Text, "Root second")
	})

	// P2 #4: New Branch from commit does not prefill short hash
	app.RightClick(commits + ` >> text:"Root second"`)
	chooseWorkbenchMenu(app, "New Branch…")
	app.WaitFor("id:git-branch.name", uiWait)
	if got := app.Find("id:git-branch.name").Text; got != "" {
		t.Fatalf("New Branch from commit prefilled %q, want empty", got)
	}
	app.Key("Escape")
	app.WaitForGone("id:git-branches", uiWait)

	// P2 #6: Root commit diff beforeLabel avoids "<hash>~1"
	app.Press(commits + ` >> role:option "Root initial"`)
	app.WaitFor(`id:git-log-files >> text:"root.txt"`, uiWait)
	app.DoublePress(`id:git-log-files >> text:"root.txt"`)
	app.WaitFor("id:git-file-diff.before", uiWait)
	if before := app.Find("id:git-file-diff.before").Text; strings.Contains(before, "~1") {
		t.Fatalf("root commit diff beforeLabel = %q, should not contain ~1", before)
	}

	// P1 #1: Multi-root File History resolves details & patch against subrepo GitRootFolder
	app.DoublePress(`id:folder-entries >> text:"sub"`)
	app.WaitFor(`id:folder-entries >> text:"app.go"`, uiWait)
	app.RightClick(`id:folder-entries >> text:"app.go"`)
	chooseWorkbenchMenu(app, "Git", "Show History for File")
	app.WaitFor(`role:tab "History: app.go"`, uiWait)
	app.WaitFor(commits+` >> role:option "Subrepo second"`, uiWait)
	app.Press(commits + ` >> role:option "Subrepo second"`)
	app.WaitFor(`id:git-log-files >> text:"app.go"`, uiWait)
	app.Press(`id:git-log-files >> text:"app.go"`)
	if !app.Exists("id:git-log-diff") {
		app.Press("id:git-log-files.toggle-preview")
	}
	app.WaitFor(`id:git-log-diff >> text:"// v2"`, uiWait)
}
