package workbench

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func findMenuItemByLabel(items []desktop.MenuItem, labels ...string) (desktop.MenuItem, bool) {
	if len(labels) == 0 {
		return desktop.MenuItem{}, false
	}
	for _, item := range items {
		if item.Label == labels[0] {
			if len(labels) == 1 {
				return item, true
			}
			return findMenuItemByLabel(item.Items, labels[1:]...)
		}
	}
	return desktop.MenuItem{}, false
}

func TestCmdKAndCtrlKCommitFromAnywhereAndSubmit(t *testing.T) {
	cases := []struct {
		name         string
		os           core.OS
		commitKey    string
		submitKey    string
		expectedHint string
		expectedMenu string
	}{
		{
			name:         "macOS_CmdK_and_CmdEnter",
			os:           core.OSMacOS,
			commitKey:    "mod+k",
			submitKey:    "mod+enter",
			expectedHint: "⌘K",
			expectedMenu: "meta+k",
		},
		{
			name:         "Linux_CtrlK_and_CtrlEnter",
			os:           core.OSLinux,
			commitKey:    "ctrl+k",
			submitKey:    "ctrl+enter",
			expectedHint: "Ctrl+K",
			expectedMenu: "ctrl+k",
		},
		{
			name:         "Windows_CtrlK_and_CtrlEnter",
			os:           core.OSWindows,
			commitKey:    "ctrl+k",
			submitKey:    "ctrl+enter",
			expectedHint: "Ctrl+K",
			expectedMenu: "ctrl+k",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			initGitFixture(t, root)
			writeSearchFixture(t, root, "main.go", "package main\n\nfunc main() {}\n")
			writeSearchFixture(t, root, "extra.txt", "v1\n")
			execGit(t, root, "add", ".")
			execGit(t, root, "commit", "-qm", "Initial baseline")
			writeSearchFixture(t, root, "main.go", "package main\n\nfunc main() { println(1) }\n")
			writeSearchFixture(t, root, "extra.txt", "v2\n")

			var wb *workbench
			app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
				cx.ProvideStorage(t.Name(), 0)
				cx.Storage().Clear()
				cx.SetLocale("en")
				wb = newWorkbench(cx)
				openTrustedFixture(t, wb, root)
				return wb.view()
			}, nsgotest.Environment(core.Environment{OS: tc.os, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1200, 760))

			app.WaitFor("id:git.head", uiWait)

			// 1. Empty workbench (no open editor): Cmd+K / Ctrl+K opens & focuses Commit message.
			app.Key(tc.commitKey)
			app.WaitFor("id:commit-tool-window", uiWait)
			app.WaitFor("id:commit-changes >> text:main.go", uiWait)
			app.WaitUntil(uiWait, func() bool { return app.Find("id:commit.message").Focused })
			app.Press("id:commit.hide")
			app.WaitForGone("id:commit-tool-window", uiWait)

			// 2. Project tree focused: Cmd+K / Ctrl+K opens & focuses Commit message.
			app.Press("id:project.toggle")
			app.WaitFor("id:folder-entries >> text:main.go", uiWait)
			app.Press("id:folder-entries >> text:main.go")
			app.Key(tc.commitKey)
			app.WaitFor("id:commit-tool-window", uiWait)
			app.WaitUntil(uiWait, func() bool { return app.Find("id:commit.message").Focused })

			// 3. Editor focused: Cmd+K / Ctrl+K opens & focuses Commit without mutating editor text.
			app.Press("id:project.toggle")
			app.WaitFor("id:folder-entries >> text:main.go", uiWait)
			app.DoublePress("id:folder-entries >> text:main.go")
			app.WaitFor("id:document-editor", uiWait)
			app.WaitFor("id:editor-text >> text:println(1)", uiWait)
			app.Focus(`label:"Code editor"`)
			beforeEditor := app.Find("id:editor-text").Text

			app.Key(tc.commitKey)
			app.WaitFor("id:commit-tool-window", uiWait)
			app.WaitUntil(uiWait, func() bool { return app.Find("id:commit.message").Focused })
			if afterEditor := app.Find("id:editor-text").Text; afterEditor != beforeEditor {
				t.Fatalf("%s modified editor text:\ngot:  %q\nwant: %q", tc.commitKey, afterEditor, beforeEditor)
			}

			// 4. Verify Git -> Commit… menu item displays shortcut and is enabled.
			var commitMenu desktop.MenuItem
			var foundMenu bool
			app.Post(func() {
				commitMenu, foundMenu = findMenuItemByLabel(wb.applicationMenus(wb.cx), "Git", "Commit…")
			})
			app.Settle()
			if !foundMenu {
				t.Fatal("Git -> Commit… menu item not found")
			}
			if commitMenu.Disabled {
				t.Fatal("Git -> Commit… menu item unexpectedly disabled in Git repo")
			}
			if commitMenu.Shortcut != tc.expectedMenu {
				t.Fatalf("Git -> Commit… shortcut = %q, want %q", commitMenu.Shortcut, tc.expectedMenu)
			}

			// 5. Uncheck extra.txt so only main.go commits, type message, focus changes tree,
			//    and press Cmd+Enter / Ctrl+Enter from the tree (not just the text input!).
			app.Press(`id:commit-changes >> role:checkbox "Include extra.txt in commit"`)
			app.Type("id:commit.message", "Commit main via shortcut")
			app.Press("id:commit-changes >> text:main.go")
			app.Key(tc.submitKey)
			app.WaitFor("id:notifications.balloon >> text:1 file committed: Commit main via shortcut", uiWait)
			app.WaitForGone("id:commit-changes >> text:main.go", uiWait)
			if got := strings.TrimSpace(execGit(t, root, "log", "-1", "--format=%s")); got != "Commit main via shortcut" {
				t.Fatalf("HEAD subject = %q, want Commit main via shortcut", got)
			}
			if got := strings.TrimSpace(execGit(t, root, "show", "--name-only", "--format=", "HEAD")); got != "main.go" {
				t.Fatalf("committed files = %q, want main.go", got)
			}

			// 6. Verify remaining change (extra.txt) can be committed via Cmd+Enter from message input.
			app.Press(`id:commit-changes >> role:checkbox "Include extra.txt in commit"`)
			app.Key(tc.commitKey)
			app.WaitUntil(uiWait, func() bool { return app.Find("id:commit.message").Focused })
			app.Clear("id:commit.message")
			app.Type("id:commit.message", "Commit extra file")
			app.Key(tc.submitKey)
			app.WaitFor("id:notifications.balloon >> text:1 file committed: Commit extra file", uiWait)
			app.WaitFor(`id:commit-changes >> text:"No local changes"`, uiWait)
			if got := strings.TrimSpace(execGit(t, root, "log", "-1", "--format=%s")); got != "Commit extra file" {
				t.Fatalf("HEAD subject = %q, want Commit extra file", got)
			}

			// 7. Clean repo: pressing Cmd+K / Ctrl+K cleanly focuses Commit with "No local changes".
			app.Press("id:commit.hide")
			app.WaitForGone("id:commit-tool-window", uiWait)
			app.Key(tc.commitKey)
			app.WaitFor("id:commit-tool-window", uiWait)
			app.WaitFor(`id:commit-changes >> text:"No local changes"`, uiWait)

			// 8. Verify Find Action lists Commit… with the expected shortcut label and executes it.
			app.Press("id:commit.hide")
			app.WaitForGone("id:commit-tool-window", uiWait)
			app.Post(func() { wb.showFindAction() })
			app.Settle()
			app.WaitFor("id:find-action", uiWait)
			app.Type("id:find-action.query", "Commit…")
			app.WaitFor(`id:find-action >> role:option >> text:"Commit…" >> nth=0`, uiWait)
			app.WaitFor(`id:find-action >> role:option >> text:`+tc.expectedHint+` >> nth=0`, uiWait)
			app.Press(`id:find-action >> role:option >> text:"Commit…" >> nth=0`)
			app.WaitForGone("id:find-action", uiWait)
			app.WaitFor("id:commit-tool-window", uiWait)
		})
	}
}

func TestCommitModalDialogParityToolbarAndCmdEnter(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "notes.txt", "v1\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Baseline")
	writeSearchFixture(t, root, "notes.txt", "v2\n")

	var wb *workbench
	app := startLocalProjectWithWorkbench(t, root, func(w *workbench) { wb = w })
	app.Resize(1200, 760)
	app.WaitFor("id:git.head", uiWait)

	app.Post(func() {
		wb.setProjectCommitSetting(root, commitNonModal, false)
	})
	app.Settle()

	app.Key("mod+k")
	const dlg = "id:git-commit-dialog"
	app.WaitFor(dlg, uiWait)
	app.WaitFor(dlg+" >> id:commit.dialog.toolbar", uiWait)
	app.WaitFor(dlg+" >> id:commit.dialog.refresh", uiWait)
	app.WaitFor(dlg+" >> id:commit.dialog.view-options", uiWait)
	app.WaitFor(dlg+" >> id:commit.dialog.expand", uiWait)
	app.WaitFor(dlg+" >> id:commit.dialog.collapse", uiWait)
	app.WaitFor(dlg+" >> id:commit.amend-options", uiWait)
	app.WaitUntil(uiWait, func() bool { return app.Find(dlg + " >> id:commit.message").Focused })

	// Uniform button heights and exact Cancel | Commit and Push… | Commit horizontal order.
	cancelBox := app.Find("id:commit.dialog.cancel").Bounds()
	pushBox := app.Find(dlg + " >> id:commit.push").Bounds()
	commitBox := app.Find(dlg + " >> id:commit.apply").Bounds()
	assertHorizontalOrder(t, []string{"cancel", "push", "commit"}, []core.Bounds{cancelBox, pushBox, commitBox})
	if diff := cancelBox.Size.Height - commitBox.Size.Height; diff < -2 || diff > 2 {
		t.Fatalf("modal commit button height mismatch: cancel=%v commit=%v", cancelBox.Size.Height, commitBox.Size.Height)
	}
	if diff := pushBox.Size.Height - commitBox.Size.Height; diff < -2 || diff > 2 {
		t.Fatalf("modal commit/push button height mismatch: push=%v commit=%v", pushBox.Size.Height, commitBox.Size.Height)
	}

	// Type commit message, move focus to changes tree, and press Cmd+Enter to commit from modal dialog.
	app.Type(dlg+" >> id:commit.message", "Modal commit via Cmd+Enter")
	app.Press(dlg + " >> id:commit-changes >> text:notes.txt")
	app.Key("mod+enter")
	app.WaitForGone(dlg, uiWait)
	if got := strings.TrimSpace(execGit(t, root, "log", "-1", "--format=%s")); got != "Modal commit via Cmd+Enter" {
		t.Fatalf("HEAD subject = %q, want Modal commit via Cmd+Enter", got)
	}
}

func TestCmdKAndCmdTGracefulInNonGitProjectAndKeymapSettings(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "readme.txt", "plain non-git folder\n")

	var wb *workbench
	app := startLocalProjectWithWorkbench(t, root, func(w *workbench) { wb = w })
	app.Resize(1200, 760)
	app.WaitFor("id:folder-entries >> text:readme.txt", uiWait)

	// Git -> Commit… and Git -> Update Project… are disabled in a non-Git project.
	var commitMenu, updateMenu desktop.MenuItem
	var foundCommit, foundUpdate bool
	app.Post(func() {
		menus := wb.applicationMenus(wb.cx)
		commitMenu, foundCommit = findMenuItemByLabel(menus, "Git", "Commit…")
		updateMenu, foundUpdate = findMenuItemByLabel(menus, "Git", "Update Project…")
	})
	app.Settle()
	if !foundCommit || !commitMenu.Disabled {
		t.Fatalf("Git -> Commit… should exist and be disabled in a non-Git project: found=%v disabled=%v", foundCommit, commitMenu.Disabled)
	}
	if !foundUpdate || !updateMenu.Disabled {
		t.Fatalf("Git -> Update Project… should exist and be disabled in a non-Git project: found=%v disabled=%v", foundUpdate, updateMenu.Disabled)
	}

	// Pressing Cmd+K and Cmd+T does not open broken dialogs/panels or crash.
	app.Key("mod+k")
	app.Key("mod+t")
	app.Settle()
	if app.Exists("id:commit-tool-window") || app.Exists("id:git-commit-dialog") || app.Exists("id:git-remote-dialog") {
		t.Fatal("Cmd+K / Cmd+T should be graceful no-ops in a non-Git project")
	}

	// Verify Keymap settings show both Commit… (⌘K) and Update Project… (⌘T) with zero preset conflicts.
	settings := openSettingsPage(t, app, "Keymap")
	settings.Type("id:settings.keymap.search", "Commit…")
	settings.WaitFor(`id:settings.keymap.actions >> role:treeitem "Commit…"`, uiWait)
	settings.WaitFor("id:settings.keymap.shortcut", uiWait)
	if got := strings.ReplaceAll(settings.Find("id:settings.keymap.shortcut >> nth=0").Text, "\u2009", ""); got != "⌘K" {
		t.Fatalf("Keymap Commit… shortcut = %q, want ⌘K", got)
	}
	settings.Clear("id:settings.keymap.search")
	settings.Type("id:settings.keymap.search", "Update Project…")
	settings.WaitFor(`id:settings.keymap.actions >> role:treeitem "Update Project…"`, uiWait)
	settings.WaitFor("id:settings.keymap.shortcut", uiWait)
	if got := strings.ReplaceAll(settings.Find("id:settings.keymap.shortcut >> nth=0").Text, "\u2009", ""); got != "⌘T" {
		t.Fatalf("Keymap Update Project… shortcut = %q, want ⌘T", got)
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	// Keymap preset conflict regression check: IntelliJ macOS & Windows have exact bindings,
	// while Visual Studio Windows keeps multi-stroke ctrl+k ctrl+c/d/i prefixes intact.
	app.Post(func() {
		macSettings := map[string]string{keymapProfileSetting: keymapIntelliJMacOS}
		if conflicts := wb.actions.keymapConflicts(macSettings, gitCommitID, "meta+k", true); len(conflicts) != 0 {
			t.Errorf("IntelliJ macOS vcs.commit conflicts: %+v", conflicts)
		}
		if conflicts := wb.actions.keymapConflicts(macSettings, gitUpdateID, "meta+t", true); len(conflicts) != 0 {
			t.Errorf("IntelliJ macOS vcs.update conflicts: %+v", conflicts)
		}
		winSettings := map[string]string{keymapProfileSetting: keymapIntelliJWindows}
		if conflicts := wb.actions.keymapConflicts(winSettings, gitCommitID, "ctrl+k", false); len(conflicts) != 0 {
			t.Errorf("IntelliJ Windows vcs.commit conflicts: %+v", conflicts)
		}
		if conflicts := wb.actions.keymapConflicts(winSettings, gitUpdateID, "ctrl+t", false); len(conflicts) != 0 {
			t.Errorf("IntelliJ Windows vcs.update conflicts: %+v", conflicts)
		}
		vsWin := map[string]string{keymapProfileSetting: keymapVisualStudioWindows}
		if keys := wb.actions.byID(commentLineActionID).shortcuts(vsWin, false); !slices.Contains(keys, "ctrl+k ctrl+c") {
			t.Errorf("Visual Studio Windows lost multi-stroke ctrl+k ctrl+c: %v", keys)
		}
	})
	app.Settle()
}

func TestCmdTAndCtrlTUpdateProjectMergeRebaseEnterAndDontShowAgain(t *testing.T) {
	cases := []struct {
		name      string
		os        core.OS
		updateKey string
	}{
		{name: "macOS_CmdT", os: core.OSMacOS, updateKey: "mod+t"},
		{name: "Windows_CtrlT", os: core.OSWindows, updateKey: "ctrl+t"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root, peer, _ := remoteGitFixture(t)
			writeSearchFixture(t, root, "main.go", "package main\n\nfunc main() {}\n")
			execGit(t, root, "add", "main.go")
			execGit(t, root, "commit", "-qm", "Add main.go")
			execGit(t, root, "push", "-q", "origin", "main")
			execGit(t, peer, "pull", "-q", "origin", "main")

			// Create diverged remote & local commits for Merge test.
			writeSearchFixture(t, peer, "remote1.txt", "remote merge 1\n")
			execGit(t, peer, "add", "remote1.txt")
			execGit(t, peer, "commit", "-qm", "Remote merge commit")
			execGit(t, peer, "push", "-q", "origin", "main")

			writeSearchFixture(t, root, "local1.txt", "local merge 1\n")
			execGit(t, root, "add", "local1.txt")
			execGit(t, root, "commit", "-qm", "Local merge commit")

			var wb *workbench
			app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
				cx.ProvideStorage(t.Name(), 0)
				cx.Storage().Clear()
				cx.SetLocale("en")
				wb = newWorkbench(cx)
				openTrustedFixture(t, wb, root)
				return wb.view()
			}, nsgotest.Environment(core.Environment{OS: tc.os, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1200, 760))

			app.WaitFor("id:git.head", uiWait)

			// Focus editor and press Cmd+T / Ctrl+T -> opens Update Project dialog without editing text.
			app.DoublePress("id:folder-entries >> text:main.go")
			app.WaitFor("id:document-editor", uiWait)
			app.WaitFor("id:editor-text >> text:package main", uiWait)
			app.Focus(`label:"Code editor"`)
			beforeEditor := app.Find("id:editor-text").Text

			app.Key(tc.updateKey)
			const dlg = "id:git-remote-dialog"
			app.WaitFor(dlg+" >> text:Update Project", uiWait)
			app.WaitFor("id:git-update.merge", uiWait)
			app.WaitUntil(uiWait, func() bool { return !app.Find("id:git-update.run").Props.Disabled })
			if afterEditor := app.Find("id:editor-text").Text; afterEditor != beforeEditor {
				t.Fatalf("%s modified editor text:\ngot:  %q\nwant: %q", tc.updateKey, afterEditor, beforeEditor)
			}

			// 1. Merge option is default: press Enter to confirm and execute real merge update.
			app.Press("id:git-update.merge")
			app.Key("Enter")
			app.WaitForGone(dlg, uiWait)
			app.WaitFor("id:notifications.balloon >> text:Project updated", uiWait)
			diskEquals(t, filepath.Join(root, "remote1.txt"), "remote merge 1\n")
			diskEquals(t, filepath.Join(root, "local1.txt"), "local merge 1\n")
			parents := strings.Fields(strings.TrimSpace(execGit(t, root, "rev-list", "--parents", "-n", "1", "HEAD")))
			if len(parents) != 3 {
				t.Fatalf("expected merge commit with 2 parents, got rev-list: %v", parents)
			}
			app.Press("id:notifications.balloon >> id:notifications.dismiss")
			app.WaitForGone("id:notifications.balloon", uiWait)

			// 2. Push merge so both sides share history, then diverge again for Rebase + Don't show again.
			execGit(t, root, "push", "-q", "origin", "main")
			execGit(t, peer, "pull", "-q", "origin", "main")
			writeSearchFixture(t, peer, "remote2.txt", "remote rebase 2\n")
			execGit(t, peer, "add", "remote2.txt")
			execGit(t, peer, "commit", "-qm", "Remote rebase commit")
			execGit(t, peer, "push", "-q", "origin", "main")

			writeSearchFixture(t, root, "local2.txt", "local rebase 2\n")
			execGit(t, root, "add", "local2.txt")
			execGit(t, root, "commit", "-qm", "Local rebase commit")

			app.Key(tc.updateKey)
			app.WaitFor(dlg+" >> text:Update Project", uiWait)
			app.WaitUntil(uiWait, func() bool { return !app.Find("id:git-update.run").Props.Disabled })
			app.Press("id:git-update.rebase")
			app.Press("id:git-update.hide")
			app.Key("Enter")
			app.WaitForGone(dlg, uiWait)
			app.WaitFor("id:notifications.balloon >> text:Project updated", uiWait)
			diskEquals(t, filepath.Join(root, "remote2.txt"), "remote rebase 2\n")
			diskEquals(t, filepath.Join(root, "local2.txt"), "local rebase 2\n")
			if got, want := strings.TrimSpace(execGit(t, root, "rev-parse", "HEAD^")), strings.TrimSpace(execGit(t, peer, "rev-parse", "HEAD")); got != want {
				t.Fatalf("rebase parent = %q, want remote tip %q", got, want)
			}
			app.Press("id:notifications.balloon >> id:notifications.dismiss")
			app.WaitForGone("id:notifications.balloon", uiWait)

			// 3. Subsequent Cmd+T / Ctrl+T skips the dialog (respects "Don't show again") and updates directly.
			execGit(t, root, "push", "-q", "origin", "main")
			execGit(t, peer, "pull", "-q", "origin", "main")
			writeSearchFixture(t, peer, "remote3.txt", "silent update 3\n")
			execGit(t, peer, "add", "remote3.txt")
			execGit(t, peer, "commit", "-qm", "Remote silent update")
			execGit(t, peer, "push", "-q", "origin", "main")

			app.Key(tc.updateKey)
			app.WaitFor("id:notifications.balloon >> text:Project updated", uiWait)
			if app.Exists(dlg) {
				t.Fatal("Update Project dialog reopened despite Don't show again")
			}
			diskEquals(t, filepath.Join(root, "remote3.txt"), "silent update 3\n")

			// 4. Re-enabling Show options before Update in Settings -> Confirmation restores the dialog.
			app.Post(func() { wb.showSettings() })
			app.Settle()
			var settings *nsgotest.Surface
			if app.Exists("id:settings.search") {
				settings = app.Surface("index:0")
			} else {
				settings = app.Surface("id:settings.window")
			}
			settings.Type("id:settings.search", "Show options before Update")
			settings.WaitFor(`id:settings.sections >> role:treeitem "Confirmation"`, uiWait)
			settings.Press(`id:settings.sections >> role:treeitem "Confirmation"`)
			settings.WaitFor("id:settings.gitConfirmation.showUpdate", uiWait)
			if settings.Find("id:settings.gitConfirmation.showUpdate").Props.Checked {
				t.Fatal("Show options before Update should be unchecked after Don't show again")
			}
			settings.Press("id:settings.gitConfirmation.showUpdate")
			settings.Press("id:settings.ok")
			if app.Exists("id:settings.ok") {
				app.WaitForGone("id:settings.ok", uiWait)
			} else {
				waitSettingsWindowClosed(app)
			}

			app.Key(tc.updateKey)
			app.WaitFor(dlg+" >> text:Update Project", uiWait)
			app.Key("Escape")
			app.WaitForGone(dlg, uiWait)
		})
	}
}
