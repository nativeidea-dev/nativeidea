package workbench

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestCmdShiftKRoutesByKeymapAndDoesNotDeleteLine(t *testing.T) {
	t.Run("IntelliJ_macOS_opens_Push_without_deleting_line", func(t *testing.T) {
		root, _, _ := remoteGitFixture(t)
		writeSearchFixture(t, root, "main.go", "package main\n\nfunc main() {}\n")
		execGit(t, root, "add", "main.go")
		execGit(t, root, "commit", "-qm", "Add main.go")

		app := startLocalProject(t, root)
		app.WaitFor("id:git.head", uiWait)
		app.DoublePress("id:folder-entries >> text:main.go")
		app.WaitFor("id:document-editor", uiWait)
		app.WaitFor("id:editor-text >> text:package main", uiWait)
		app.Focus(`label:"Code editor"`)

		before := app.Find("id:editor-text").Text
		app.Key("mod+shift+k")
		app.WaitFor("id:git-remote-dialog", uiWait)
		app.WaitFor("id:git-remote-dialog >> text:Push Commits to origin/main", uiWait)
		app.Key("Escape")
		app.WaitForGone("id:git-remote-dialog", uiWait)

		if after := app.Find("id:editor-text").Text; after != before {
			t.Fatalf("Cmd+Shift+K modified editor text under IntelliJ macOS preset:\ngot:  %q\nwant: %q", after, before)
		}
	})

	t.Run("IntelliJ_Windows_opens_Push_without_deleting_line", func(t *testing.T) {
		root, _, _ := remoteGitFixture(t)
		writeSearchFixture(t, root, "main.go", "package main\n\nfunc main() {}\n")
		execGit(t, root, "add", "main.go")
		execGit(t, root, "commit", "-qm", "Add main.go")

		var wb *workbench
		app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
			cx.ProvideStorage(t.Name(), 0)
			cx.Storage().Clear()
			cx.SetLocale("en")
			wb = newWorkbench(cx)
			openTrustedFixture(t, wb, root)
			return wb.view()
		}, nsgotest.Environment(core.Environment{OS: core.OSWindows, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1120, 760))

		app.WaitFor("id:git.head", uiWait)
		app.DoublePress("id:folder-entries >> text:main.go")
		app.WaitFor("id:document-editor", uiWait)
		app.WaitFor("id:editor-text >> text:package main", uiWait)
		app.Focus(`label:"Code editor"`)

		before := app.Find("id:editor-text").Text
		app.Key("ctrl+shift+k")
		app.WaitFor("id:git-remote-dialog", uiWait)
		app.Key("Escape")
		app.WaitForGone("id:git-remote-dialog", uiWait)

		if after := app.Find("id:editor-text").Text; after != before {
			t.Fatalf("Ctrl+Shift+K modified editor text under IntelliJ Windows preset:\ngot:  %q\nwant: %q", after, before)
		}
	})

	t.Run("VSCode_macOS_deletes_line_and_does_not_open_Push", func(t *testing.T) {
		root, _, _ := remoteGitFixture(t)
		writeSearchFixture(t, root, "lines.txt", "first line\nsecond line\nthird line\n")
		execGit(t, root, "add", "lines.txt")
		execGit(t, root, "commit", "-qm", "Add lines.txt")

		var wb *workbench
		app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
			cx.ProvideStorage(t.Name(), 0)
			cx.Storage().Clear()
			cx.SetLocale("en")
			wb = newWorkbench(cx)
			openTrustedFixture(t, wb, root)
			return wb.view()
		}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1120, 760))

		app.WaitFor("id:git.head", uiWait)
		app.Post(func() {
			next := switchKeymapProfile(wb.keymap.Get(), keymapVSCodeMacOS, wb.actions, true)
			wb.storeSetting(wb.keymap.Set(next))
		})
		app.DoublePress("id:folder-entries >> text:lines.txt")
		app.WaitFor("id:document-editor", uiWait)
		app.WaitFor("id:editor-text >> text:first line", uiWait)
		app.Focus(`label:"Code editor"`)

		app.Key("mod+shift+k")
		app.WaitUntil(uiWait, func() bool {
			return !strings.Contains(app.Find("id:editor-text").Text, "first line")
		})
		if app.Exists("id:git-remote-dialog") {
			t.Fatal("Cmd+Shift+K opened Push dialog under VSCode macOS preset")
		}
	})

	t.Run("Eclipse_macOS_routes_to_find_previous_not_delete_line", func(t *testing.T) {
		root, _, _ := remoteGitFixture(t)
		writeSearchFixture(t, root, "lines.txt", "alpha\nbeta\nalpha\n")
		execGit(t, root, "add", "lines.txt")
		execGit(t, root, "commit", "-qm", "Add lines.txt")

		var wb *workbench
		app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
			cx.ProvideStorage(t.Name(), 0)
			cx.Storage().Clear()
			cx.SetLocale("en")
			wb = newWorkbench(cx)
			openTrustedFixture(t, wb, root)
			return wb.view()
		}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1120, 760))

		app.WaitFor("id:git.head", uiWait)
		app.Post(func() {
			next := switchKeymapProfile(wb.keymap.Get(), keymapEclipseMacOS, wb.actions, true)
			wb.storeSetting(wb.keymap.Set(next))
		})
		app.DoublePress("id:folder-entries >> text:lines.txt")
		app.WaitFor("id:document-editor", uiWait)
		app.WaitFor("id:editor-text >> text:beta", uiWait)
		app.Focus(`label:"Code editor"`)
		before := app.Find("id:editor-text").Text

		app.Key("mod+shift+k")
		app.WaitUntil(uiWait, func() bool { return !app.Exists("id:git-remote-dialog") })
		if after := app.Find("id:editor-text").Text; after != before {
			t.Fatalf("Cmd+Shift+K deleted text under Eclipse macOS preset:\ngot:  %q\nwant: %q", after, before)
		}
	})
}

func TestVCSOperationsPopupInAndOutOfGitRepo(t *testing.T) {
	t.Run("Inside_Git_repo_numeric_shortcuts_and_copy_branch", func(t *testing.T) {
		root := t.TempDir()
		initGitFixture(t, root)
		writeSearchFixture(t, root, "README.md", "# hello\n")
		execGit(t, root, "add", "README.md")
		execGit(t, root, "commit", "-qm", "Initial")

		app := startLocalProject(t, root)
		app.WaitFor("id:git.head", uiWait)

		app.Key("ctrl+v")
		app.WaitFor("id:vcs-operations-popup", uiWait)
		app.WaitFor("id:vcs-operations.vcs.commit", uiWait)
		app.WaitFor("id:vcs-operations.vcs.rollback", uiWait)
		app.WaitFor("id:vcs-operations.vcs.push", uiWait)
		app.WaitFor("id:vcs-operations.vcs.branches", uiWait)
		app.WaitFor("id:vcs-operations.vcs.copyBranchName", uiWait)

		// Numeric shortcut "1" activates Commit…
		app.Key("1")
		app.WaitForGone("id:vcs-operations-popup", uiWait)
		app.WaitFor("id:commit-tool-window", uiWait)

		// Reopen popup and click Copy Branch Name.
		app.Key("ctrl+v")
		app.WaitFor("id:vcs-operations-popup", uiWait)
		app.Press("id:vcs-operations.vcs.copyBranchName")
		app.WaitForGone("id:vcs-operations-popup", uiWait)
		app.WaitFor("id:notifications.balloon >> text:Copied branch name main", uiWait)
	})

	t.Run("Outside_Git_repo_Create_Git_Repository_initializes_repo", func(t *testing.T) {
		root := t.TempDir()
		writeSearchFixture(t, root, "notes.txt", "hello\n")

		app := startLocalProject(t, root)
		app.WaitFor("id:folder-entries >> text:notes.txt", uiWait)

		app.Key("ctrl+v")
		app.WaitFor("id:vcs-operations-popup", uiWait)
		app.WaitFor("id:vcs-operations.vcs.createRepository", uiWait)
		app.WaitFor("id:vcs-operations.localHistory.show", uiWait)

		app.Key("1")
		app.WaitForGone("id:vcs-operations-popup", uiWait)
		app.WaitFor("id:git.head", uiWait)
		if _, err := os.Stat(filepath.Join(root, ".git")); err != nil {
			t.Fatalf("expected .git directory after Create Git Repository, got err=%v", err)
		}
	})

	t.Run("Restricted_mode_disables_Create_Git_Repository", func(t *testing.T) {
		root, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		writeSearchFixture(t, root, "notes.txt", "hello\n")

		var wb *workbench
		app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
			cx.ProvideStorage(t.Name(), 0)
			cx.Storage().Clear()
			cx.SetLocale("en")
			wb = newWorkbench(cx)
			wb.setProjectTrust(root, false, false)
			wb.openProject(root)
			return wb.view()
		}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1120, 760))

		app.WaitFor("id:folder-entries >> text:notes.txt", uiWait)
		app.Key("ctrl+v")
		app.WaitFor("id:vcs-operations-popup", uiWait)
		if !app.Find("id:vcs-operations.vcs.createRepository").Props.Disabled {
			t.Fatal("Create Git Repository should be disabled in restricted mode")
		}
		app.Key("Escape")
		app.WaitForGone("id:vcs-operations-popup", uiWait)
	})
}

func TestMultiFileRollbackChangesDialog(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "modified.txt", "original modified\n")
	writeSearchFixture(t, root, "keep.txt", "original keep\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Initial")

	writeSearchFixture(t, root, "modified.txt", "changed modified\n")
	writeSearchFixture(t, root, "keep.txt", "changed keep\n")
	writeSearchFixture(t, root, "added.txt", "brand new staged\n")
	execGit(t, root, "add", "added.txt")
	writeSearchFixture(t, root, "untracked.txt", "brand new untracked\n")

	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	app.Key("mod+0")
	app.WaitFor("id:commit-tool-window", uiWait)
	app.WaitFor("id:commit-changes >> text:modified.txt", uiWait)

	// Open Rollback Changes dialog via Cmd+Opt+Z.
	app.Key("mod+alt+z")
	app.WaitFor("id:git-rollback-dialog", uiWait)
	app.WaitFor("id:git-rollback.check.modified.txt", uiWait)
	app.WaitFor("id:git-rollback.check.keep.txt", uiWait)
	app.WaitFor("id:git-rollback.check.added.txt", uiWait)
	app.WaitFor("id:git-rollback.check.untracked.txt", uiWait)

	// Uncheck keep.txt, check untracked.txt, enable Delete local copies of added files.
	if app.Find("id:git-rollback.check.keep.txt").Props.Checked {
		app.Press("id:git-rollback.check.keep.txt")
	}
	if !app.Find("id:git-rollback.check.modified.txt").Props.Checked {
		app.Press("id:git-rollback.check.modified.txt")
	}
	if !app.Find("id:git-rollback.check.added.txt").Props.Checked {
		app.Press("id:git-rollback.check.added.txt")
	}
	if !app.Find("id:git-rollback.check.untracked.txt").Props.Checked {
		app.Press("id:git-rollback.check.untracked.txt")
	}
	if !app.Find("id:git-rollback.delete-added").Props.Checked {
		app.Press("id:git-rollback.delete-added")
	}

	app.Press("id:git-rollback.apply")
	app.WaitForGone("id:git-rollback-dialog", uiWait)
	app.WaitFor("id:notifications.balloon >> text:Rolled back 3 files", uiWait)

	diskEquals(t, filepath.Join(root, "modified.txt"), "original modified\n")
	diskEquals(t, filepath.Join(root, "keep.txt"), "changed keep\n")
	if _, err := os.Stat(filepath.Join(root, "added.txt")); !os.IsNotExist(err) {
		t.Fatalf("expected added.txt to be deleted, stat err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "untracked.txt")); !os.IsNotExist(err) {
		t.Fatalf("expected untracked.txt to be deleted, stat err=%v", err)
	}
}

func TestGitTopMenuAndContextMenus(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "pkg/app.go", "package pkg\n\nfunc Run() {}\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Initial")
	writeSearchFixture(t, root, "pkg/app.go", "package pkg\n\nfunc Run() { println(1) }\n")
	writeSearchFixture(t, root, "pkg/scratch.tmp", "ignore me\n")

	var wb *workbench
	var menus []desktop.MenuItem
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		wb = newWorkbench(cx)
		openTrustedFixture(t, wb, root)
		return wb.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1120, 760))

	app.WaitFor("id:git.head", uiWait)
	app.Post(func() { menus = wb.applicationMenus(wb.cx) })
	app.WaitUntil(uiWait, func() bool { return len(menus) > 0 })

	// 1. Verify top Git menu structure.
	var gitMenu *desktop.MenuItem
	for i := range menus {
		if menus[i].Label == "Git" {
			gitMenu = &menus[i]
			break
		}
	}
	if gitMenu == nil {
		t.Fatal("missing top-level Git menu")
	}
	findMenuPath := func(items []desktop.MenuItem, path ...string) bool {
		cur := items
		for _, segment := range path {
			found := false
			for _, it := range cur {
				if it.Label == segment {
					cur = it.Items
					found = true
					break
				}
			}
			if !found {
				return false
			}
		}
		return true
	}
	for _, wantPath := range [][]string{
		{"VCS Operations Popup…"},
		{"Get from Version Control…"},
		{"Submodules", "Update Submodules (--init)"},
		{"Submodules", "Sync Submodules"},
		{"Uncommitted Changes", "Show Stash"},
		{"Uncommitted Changes", "Rollback…"},
		{"Current File", "Add to VCS"},
		{"Current File", "Compare with Branch or Revision…"},
		{"Current File", "Show History for Selection"},
		{"GitHub", "View Pull Requests"},
		{"GitHub", "Create Pull Request…"},
		{"GitHub", "Checkout Pull Request…"},
		{"GitHub", "Open on GitHub"},
		{"GitHub", "Create Gist…"},
		{"GitHub", "Share Project on GitHub…"},
		{"GitHub", "GitHub Actions"},
	} {
		if !findMenuPath(gitMenu.Items, wantPath...) {
			t.Errorf("Git menu missing expected path %v", wantPath)
		}
	}

	// 2. Project Tree directory right-click has full Git submenu.
	app.RightClick("id:folder-entries >> text:pkg")
	app.WaitFor(`role:menuitem "Git"`, uiWait)
	app.Press(`role:menuitem "Git"`)
	app.WaitFor(`role:menuitem "Commit Directory…"`, uiWait)
	app.WaitFor(`role:menuitem "Rollback…"`, uiWait)
	app.WaitFor(`role:menuitem "Branches…"`, uiWait)
	app.Key("Escape")
	app.Key("Escape")

	// 3. Project Tree file right-click Git > Add to .gitignore > .gitignore works.
	app.DoublePress("id:folder-entries >> text:pkg")
	app.WaitFor("id:folder-entries >> text:scratch.tmp", uiWait)
	app.RightClick("id:folder-entries >> text:scratch.tmp")
	chooseWorkbenchMenu(app, "Git", "Add to .gitignore", ".gitignore")
	app.WaitFor("id:notifications.balloon >> text:Added to .gitignore", uiWait)
	rawIgnore, err := os.ReadFile(filepath.Join(root, ".gitignore"))
	if err != nil || !strings.Contains(string(rawIgnore), "pkg/scratch.tmp") {
		t.Fatalf(".gitignore content = %q (err=%v), want pkg/scratch.tmp", string(rawIgnore), err)
	}

	// 4. Editor content right-click has Git submenu.
	app.DoublePress("id:folder-entries >> text:app.go")
	app.WaitFor("id:document-editor >> text:package pkg", uiWait)
	app.RightClick("id:document-editor >> text:package pkg")
	app.WaitFor(`role:menuitem "Git"`, uiWait)
	app.Press(`role:menuitem "Git"`)
	app.WaitFor(`role:menuitemcheckbox "Annotate with Git Blame"`, uiWait)
	app.WaitFor(`role:menuitem "Show Diff"`, uiWait)
	app.WaitFor(`role:menuitem "Rollback…"`, uiWait)
	app.Key("Escape")
	app.Key("Escape")

	// 5. Editor tab right-click has full Git submenu.
	app.RightClick("role:tab app.go >> nth=0")
	app.WaitFor(`role:menuitem "Git"`, uiWait)
	app.Press(`role:menuitem "Git"`)
	app.WaitFor(`role:menuitem "Commit File…"`, uiWait)
	app.WaitFor(`role:menuitem "Rollback…"`, uiWait)
	app.Key("Escape")
	app.Key("Escape")
}

func TestMultiRootEditorTabGitColorAndSilentUpdate(t *testing.T) {
	baseDir := t.TempDir()
	rootRemote := filepath.Join(baseDir, "root-remote.git")
	subRemote := filepath.Join(baseDir, "sub-remote.git")
	rootPeer := filepath.Join(baseDir, "root-peer")
	subPeer := filepath.Join(baseDir, "sub-peer")
	execGit(t, baseDir, "init", "-q", "--bare", "-b", "main", rootRemote)
	execGit(t, baseDir, "init", "-q", "--bare", "-b", "main", subRemote)

	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "root.txt", "root v1\n")
	writeSearchFixture(t, root, ".gitignore", "subrepo/\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Root v1")
	execGit(t, root, "remote", "add", "origin", rootRemote)
	execGit(t, root, "push", "-qu", "origin", "main")

	sub := filepath.Join(root, "subrepo")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	initGitFixture(t, sub)
	writeSearchFixture(t, sub, "app.go", "package sub\n\nconst V = 1\n")
	execGit(t, sub, "add", ".")
	execGit(t, sub, "commit", "-qm", "Sub v1")
	execGit(t, sub, "remote", "add", "origin", subRemote)
	execGit(t, sub, "push", "-qu", "origin", "main")

	// Prepare peer clones and push remote commits to BOTH repos.
	execGit(t, baseDir, "clone", "-q", "--", rootRemote, rootPeer)
	execGit(t, rootPeer, "config", "user.name", "Peer")
	execGit(t, rootPeer, "config", "user.email", "peer@example.invalid")
	execGit(t, rootPeer, "config", "commit.gpgsign", "false")
	writeSearchFixture(t, rootPeer, "root.txt", "root v2\n")
	execGit(t, rootPeer, "commit", "-qam", "Root v2")
	execGit(t, rootPeer, "push", "-q", "origin", "main")

	execGit(t, baseDir, "clone", "-q", "--", subRemote, subPeer)
	execGit(t, subPeer, "config", "user.name", "Peer")
	execGit(t, subPeer, "config", "user.email", "peer@example.invalid")
	execGit(t, subPeer, "config", "commit.gpgsign", "false")
	writeSearchFixture(t, subPeer, "sub_upstream.txt", "sub v2\n")
	execGit(t, subPeer, "add", "sub_upstream.txt")
	execGit(t, subPeer, "commit", "-qm", "Sub v2")
	execGit(t, subPeer, "push", "-q", "origin", "main")

	// Modify nested repo file locally to verify editor tab Git color.
	writeSearchFixture(t, sub, "app.go", "package sub\n\nconst V = 2\n")

	var wb *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		wb = newWorkbench(cx)
		openTrustedFixture(t, wb, root)
		return wb.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1120, 760))

	app.WaitFor("id:git.head", uiWait)
	app.WaitUntil(uiWait, func() bool {
		tree := wb.project.Get()
		return tree != nil && len(tree.git.roots.Get()) >= 2 && tree.git.nestedStatus.Get() != nil
	})

	// Open subrepo/app.go in editor and verify its tab gets vcsModified color.
	app.Post(func() { wb.openFile(wb.project.Get().root, "subrepo/app.go", false) })
	app.WaitFor("id:document-name", uiWait)
	wantModified := core.RGB(schemeColors["vcsModified"][0])
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:document-name").TextStyle.Color == wantModified
	})

	// Revert local modification so silent update can cleanly fast-forward both roots.
	writeSearchFixture(t, sub, "app.go", "package sub\n\nconst V = 1\n")
	app.Post(func() {
		// Disable UpdateOptions dialog to exercise silent multi-root update.
		wb.rememberGitConfirmation(root,
			func(p gitConfirmationValues) bool { return p.UpdateOptions != confirmationDefault },
			func(p *gitConfirmationValues) { p.UpdateOptions = confirmationOff })
	})
	app.Key("mod+t")
	app.WaitFor("id:notifications.balloon >> text:Updated 2 repositories", uiWait)

	diskEquals(t, filepath.Join(root, "root.txt"), "root v2\n")
	diskEquals(t, filepath.Join(sub, "sub_upstream.txt"), "sub v2\n")
}

func TestRegisteredVCSShortcutsAndKeymapVisibility(t *testing.T) {
	var wb *workbench
	nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		wb = newWorkbench(cx)
		return wb.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1120, 760))

	wantIDs := []string{
		gitOperationsID,
		gitRollbackID,
		gitCommitAndPushID,
		gitAddToVcsID,
		gitToggleAmendID,
		gitShowMessageHistoryID,
		gitCreateRepoID,
		gitShowStashesID,
		gitCopyBranchNameID,
		gitCompareWithBranchID,
		gitShowHistorySelectionID,
	}
	for _, id := range wantIDs {
		action := wb.actions.byID(id)
		if action.id == "" || action.run == nil {
			t.Errorf("action %q is not registered in workbench actions", id)
		}
		meta, ok := keymapActionMetadata[id]
		if !ok || meta.category != "Git" {
			t.Errorf("action %q missing Git keymap metadata (got %+v, ok=%v)", id, meta, ok)
		}
	}

	// Verify keyWhen is core.KeyAlways on high-frequency global Git actions,
	// while Commit-scoped shortcuts (toggleAmend, showMessageHistory) are NOT globally KeyAlways.
	for _, id := range []string{gitPushID, gitUpdateID, gitNewBranchID, gitShelveSilentlyID, gitOperationsID, gitRollbackID, gitCommitAndPushID, gitAddToVcsID} {
		action := wb.actions.byID(id)
		if action.keyWhen != core.KeyAlways {
			t.Errorf("action %q keyWhen = %v, want core.KeyAlways", id, action.keyWhen)
		}
	}
	for _, id := range []string{gitToggleAmendID, gitShowMessageHistoryID} {
		action := wb.actions.byID(id)
		if action.keyWhen == core.KeyAlways {
			t.Errorf("commit-scoped action %q should not be globally core.KeyAlways", id)
		}
	}

	// Verify default macOS IntelliJ shortcuts.
	defaults := map[string]string{
		gitPushID:               "mod+shift+k",
		gitOperationsID:         "ctrl+v",
		gitRollbackID:           "mod+alt+z",
		gitCommitAndPushID:      "mod+alt+k",
		gitAddToVcsID:           "mod+alt+a",
		gitToggleAmendID:        "ctrl+alt+m",
		gitShowMessageHistoryID: "ctrl+m",
	}
	for id, want := range defaults {
		got := wb.actions.byID(id).shortcuts(wb.keymap.Get(), true)
		wantLabel := keymapBindingLabel(want, true)
		matched := slices.ContainsFunc(got, func(k string) bool { return keymapBindingLabel(k, true) == wantLabel })
		if !matched {
			t.Errorf("action %q default macOS shortcuts = %v, want %q (%s)", id, got, want, wantLabel)
		}
	}
}

func TestNonMacOSCtrlVDoesNotHijackPasteForVCSOperations(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "main.go", "package main\n")
	execGit(t, root, "add", "main.go")
	execGit(t, root, "commit", "-qm", "Initial")

	var wb *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		wb = newWorkbench(cx)
		openTrustedFixture(t, wb, root)
		return wb.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSWindows, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1120, 760))

	app.WaitFor("id:git.head", uiWait)
	// Even if vcs.operations is explicitly overridden to ctrl+v on Windows, root key binding must not hijack Ctrl+V.
	app.Post(func() {
		next := map[string]string{gitOperationsID: "ctrl+v"}
		wb.storeSetting(wb.keymap.Set(next))
	})
	app.DoublePress("id:folder-entries >> text:main.go")
	app.WaitFor("id:document-editor", uiWait)
	app.Focus(`label:"Code editor"`)
	app.Key("ctrl+v")
	if app.Exists("id:vcs-operations-popup") {
		t.Fatal("Ctrl+V opened VCS Operations Popup on Windows instead of preserving Paste")
	}
}

func TestCommitScopedAmendAndMessageHistoryShortcuts(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "main.go", "package main\n")
	execGit(t, root, "add", "main.go")
	execGit(t, root, "commit", "-qm", "Initial")
	writeSearchFixture(t, root, "main.go", "package main\n// edit\n")

	var wb *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		wb = newWorkbench(cx)
		openTrustedFixture(t, wb, root)
		return wb.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1120, 760))

	app.WaitFor("id:git.head", uiWait)
	app.DoublePress("id:folder-entries >> text:main.go")
	app.WaitFor("id:document-editor", uiWait)
	app.Focus(`label:"Code editor"`)

	// Outside Commit tool window, ctrl+alt+m and ctrl+m must NOT fire Commit-scoped actions.
	app.Key("ctrl+alt+m")
	app.Key("ctrl+m")
	var checkedOutside bool
	var amendOutside bool
	var historyOutside uint64
	app.Post(func() {
		tree := wb.project.Get()
		amendOutside = tree.git.commitAmend.Get()
		historyOutside = tree.git.commitHistoryTick.Get()
		checkedOutside = true
	})
	app.WaitUntil(uiWait, func() bool { return checkedOutside })
	if amendOutside {
		t.Fatal("ctrl+alt+m toggled Amend outside Commit context")
	}
	if historyOutside != 0 {
		t.Fatalf("ctrl+m triggered Commit message history outside Commit context (tick=%d)", historyOutside)
	}

	// Inside focused Commit tool window, both Commit-scoped shortcuts work.
	app.Key("mod+0")
	app.WaitFor("id:commit-tool-window", uiWait)
	app.WaitFor("id:commit.message", uiWait)
	app.Focus("id:commit.message")
	app.Key("ctrl+alt+m")
	app.WaitUntil(uiWait, func() bool {
		tree := wb.project.Get()
		return tree != nil && tree.git.commitAmend.Get()
	})
	app.Key("ctrl+m")
	app.WaitUntil(uiWait, func() bool {
		tree := wb.project.Get()
		return tree != nil && tree.git.commitHistoryTick.Get() > 0
	})
}

func TestGitRollbackRowPathAndCommitMultiSelectRollback(t *testing.T) {
	// Direct row ID parsing checks (colon prefixes only, excluding changelist & folder rows).
	cases := []struct {
		id   string
		want string
	}{
		{id: "staged:a/b.go", want: "a/b.go"},
		{id: "changed:pkg/x:y.go", want: "pkg/x:y.go"},
		{id: "untracked:new.txt", want: "new.txt"},
		{id: "conflicts:c.go", want: "c.go"},
		{id: "changelist:default", want: ""},
		{id: "changed:pkg\x00dir", want: ""},
		{id: "other:foo.go", want: ""},
		{id: "", want: ""},
	}
	for _, tc := range cases {
		if got := gitRollbackRowPath(tc.id); got != tc.want {
			t.Errorf("gitRollbackRowPath(%q) = %q, want %q", tc.id, got, tc.want)
		}
	}

	// URL path segment escaping check (slashes preserved, special chars escaped).
	if got, want := escapeURLPathSegments("feat/my branch/a#1"), "feat/my%20branch/a%231"; got != want {
		t.Errorf("escapeURLPathSegments = %q, want %q", got, want)
	}

	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "a.txt", "a v1\n")
	writeSearchFixture(t, root, "b.txt", "b v1\n")
	writeSearchFixture(t, root, "c.txt", "c v1\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Initial")

	writeSearchFixture(t, root, "a.txt", "a v2\n")
	writeSearchFixture(t, root, "b.txt", "b v2\n")
	writeSearchFixture(t, root, "c.txt", "c v2\n")

	var wb *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		wb = newWorkbench(cx)
		openTrustedFixture(t, wb, root)
		return wb.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1120, 760))

	app.WaitFor("id:git.head", uiWait)
	app.Key("mod+0")
	app.WaitFor("id:commit-tool-window", uiWait)
	app.WaitFor("id:commit-changes >> text:a.txt", uiWait)

	// Simulate multi-selection in Commit changes tree including a changelist header + two file rows.
	app.Post(func() {
		tree := wb.project.Get()
		wb.pane.Set(commitPaneID)
		tree.git.selectedRows.Set([]string{"changelist:default", "changed:a.txt", "changed:b.txt"})
	})
	app.Key("mod+alt+z")
	app.WaitFor("id:git-rollback-dialog", uiWait)
	app.WaitFor("id:git-rollback.check.a.txt", uiWait)
	if !app.Find("id:git-rollback.check.a.txt").Props.Checked {
		t.Fatal("expected a.txt to be pre-checked from Commit multi-selection")
	}
	if !app.Find("id:git-rollback.check.b.txt").Props.Checked {
		t.Fatal("expected b.txt to be pre-checked from Commit multi-selection")
	}
	if app.Find("id:git-rollback.check.c.txt").Props.Checked {
		t.Fatal("expected c.txt NOT to be checked when only a.txt and b.txt were selected")
	}

	app.Press("id:git-rollback.apply")
	app.WaitForGone("id:git-rollback-dialog", uiWait)
	app.WaitFor("id:notifications.balloon >> text:Rolled back 2 files", uiWait)

	diskEquals(t, filepath.Join(root, "a.txt"), "a v1\n")
	diskEquals(t, filepath.Join(root, "b.txt"), "b v1\n")
	diskEquals(t, filepath.Join(root, "c.txt"), "c v2\n")
}

func TestMultiRootRollbackDialogRoutingAndUntrackedGuard(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "root.txt", "root v1\n")
	writeSearchFixture(t, root, ".gitignore", "subrepo/\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Root initial")

	sub := filepath.Join(root, "subrepo")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	initGitFixture(t, sub)
	writeSearchFixture(t, sub, "app.go", "package sub\nconst V = 1\n")
	execGit(t, sub, "add", ".")
	execGit(t, sub, "commit", "-qm", "Sub initial")

	// Modify files in BOTH roots and add an untracked file in subrepo.
	writeSearchFixture(t, root, "root.txt", "root modified\n")
	writeSearchFixture(t, sub, "app.go", "package sub\nconst V = 2\n")
	writeSearchFixture(t, sub, "scratch.txt", "untracked sub\n")

	var wb *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		wb = newWorkbench(cx)
		openTrustedFixture(t, wb, root)
		return wb.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1120, 760))

	app.WaitFor("id:git.head", uiWait)
	app.WaitUntil(uiWait, func() bool {
		tree := wb.project.Get()
		return tree != nil && len(tree.git.roots.Get()) >= 2 && tree.git.nestedStatus.Get() != nil
	})

	// 1. Explicit preselection that matches nothing must NOT fall back to selecting root.txt.
	app.Post(func() { wb.openGitRollbackDialog(wb.project.Get(), []string{"subrepo/clean.go"}) })
	app.WaitFor("id:git-rollback-dialog", uiWait)
	app.WaitFor("id:git-rollback.check.root.txt", uiWait)
	if app.Find("id:git-rollback.check.root.txt").Props.Checked {
		t.Fatal("unmatched explicit preselection fell back to checking unrelated root.txt")
	}
	if !app.Find("id:git-rollback.apply").Props.Disabled {
		t.Fatal("apply button should be disabled when nothing is checked")
	}
	app.Key("Escape")
	app.WaitForGone("id:git-rollback-dialog", uiWait)

	// 2. Selecting only an untracked file disables Rollback when delete-added is unchecked.
	app.Post(func() { wb.openGitRollbackDialog(wb.project.Get(), []string{"subrepo/scratch.txt"}) })
	app.WaitFor("id:git-rollback-dialog", uiWait)
	app.WaitFor("id:git-rollback.check.subrepo/scratch.txt", uiWait)
	if !app.Find("id:git-rollback.delete-added").Props.Checked {
		t.Fatal("expected delete-added to default on when only untracked files are preselected")
	}
	app.Press("id:git-rollback.delete-added")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:git-rollback.apply").Props.Disabled })
	app.Key("Escape")
	app.WaitForGone("id:git-rollback-dialog", uiWait)

	// 3. Preselecting subrepo/app.go checks ONLY subrepo/app.go and rolls back via subrepo root without touching root.txt.
	app.Post(func() { wb.openGitRollbackDialog(wb.project.Get(), []string{"subrepo/app.go"}) })
	app.WaitFor("id:git-rollback-dialog", uiWait)
	app.WaitFor("id:git-rollback.check.subrepo/app.go", uiWait)
	if !app.Find("id:git-rollback.check.subrepo/app.go").Props.Checked {
		t.Fatal("expected subrepo/app.go to be checked")
	}
	if app.Find("id:git-rollback.check.root.txt").Props.Checked {
		t.Fatal("expected root.txt NOT to be checked when preselecting subrepo/app.go")
	}
	app.Press("id:git-rollback.apply")
	app.WaitForGone("id:git-rollback-dialog", uiWait)
	app.WaitFor("id:notifications.balloon >> text:Rolled back 1 file", uiWait)

	diskEquals(t, filepath.Join(sub, "app.go"), "package sub\nconst V = 1\n")
	diskEquals(t, filepath.Join(root, "root.txt"), "root modified\n")
}

func TestMultiRootContextMenuIgnoreRoutingAndUnopenedBlame(t *testing.T) {
	// Root directory is NOT a Git repo; only nested subrepo is a Git repo.
	root := t.TempDir()
	sub := filepath.Join(root, "subrepo")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	initGitFixture(t, sub)
	writeSearchFixture(t, sub, "main.go", "package sub\n\nfunc Hello() {}\n")
	execGit(t, sub, "add", "main.go")
	execGit(t, sub, "commit", "-qm", "Sub initial")
	writeSearchFixture(t, sub, "scratch.tmp", "temp\n")

	var wb *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		wb = newWorkbench(cx)
		openTrustedFixture(t, wb, root)
		return wb.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1120, 760))

	app.WaitUntil(uiWait, func() bool {
		tree := wb.project.Get()
		return tree != nil && len(tree.git.roots.Get()) >= 1
	})

	// Expand subrepo in Project Tree.
	app.DoublePress("id:folder-entries >> text:subrepo")
	app.WaitFor("id:folder-entries >> text:scratch.tmp", uiWait)

	// 1. Right-click Git > Add to .gitignore > .gitignore writes to subrepo/.gitignore (not root/.gitignore).
	app.RightClick("id:folder-entries >> text:scratch.tmp")
	chooseWorkbenchMenu(app, "Git", "Add to .gitignore", ".gitignore")
	app.WaitFor("id:notifications.balloon >> text:Added to .gitignore", uiWait)
	subIgnore, err := os.ReadFile(filepath.Join(sub, ".gitignore"))
	if err != nil || !strings.Contains(string(subIgnore), "scratch.tmp") {
		t.Fatalf("subrepo/.gitignore = %q (err=%v), want scratch.tmp", string(subIgnore), err)
	}
	if _, err := os.Stat(filepath.Join(root, ".gitignore")); !os.IsNotExist(err) {
		t.Fatalf("unexpected root/.gitignore created for nested repo file: err=%v", err)
	}

	// 2. Right-click unopened subrepo/main.go > Git > Annotate with Git Blame opens editor and enables annotations via onReady.
	app.RightClick("id:folder-entries >> text:main.go")
	chooseWorkbenchMenu(app, "Git", "Annotate with Git Blame")
	app.WaitFor("id:document-editor >> text:package sub", uiWait)
	app.WaitUntil(uiWait, func() bool {
		tab := wb.active.Get()
		return tab != nil && tab.annotations.Get()
	})
}
