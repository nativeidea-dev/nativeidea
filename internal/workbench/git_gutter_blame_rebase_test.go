package workbench

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func TestEditorGitGutterBarsOverviewPopupRollbackCopyStageAndNavigation(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	headContent := strings.Join([]string{
		"line 1 keep",
		"line 2 original",
		"line 3 keep",
		"line 4 remove me",
		"line 5 keep",
		"line 6 keep",
		"line 7 tail",
		"",
	}, "\n")
	editedContent := strings.Join([]string{
		"line 1 keep",
		"line 2 modified",
		"line 3 keep",
		"line 5 keep",
		"line 6 keep",
		"line 7 tail",
		"line 8 added",
		"",
	}, "\n")
	writeSearchFixture(t, root, "notes.txt", headContent)
	execGit(t, root, "add", "notes.txt")
	execGit(t, root, "commit", "-qm", "Initial baseline")
	writeSearchFixture(t, root, "notes.txt", editedContent)

	var w *workbench
	var scope *core.Scope
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		scope = cx
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Locale: "en", Idiom: core.IdiomDesktop}), nsgotest.Size(1200, 720))
	readClipboard := preserveTestClipboard(t, app, scope)

	app.WaitFor("id:git.head", uiWait)
	app.WaitFor("id:folder-entries >> text:notes.txt", uiWait)
	app.DoublePress("id:folder-entries >> text:notes.txt")
	app.WaitFor("id:document-editor >> text:line 2 modified", uiWait)

	// Wait for all 3 gutter markers: Modified (line 1), Deleted (boundary at line 3), Added (line 6).
	app.WaitUntil(uiWait, func() bool {
		return len(app.Query("id:editor-git-gutter-marker")) == 3
	})
	markers := app.Query("id:editor-git-gutter-marker")
	var labels []string
	for _, m := range markers {
		labels = append(labels, m.Props.Label)
	}
	joinedLabels := strings.Join(labels, " | ")
	if !strings.Contains(joinedLabels, "Modified (Unstaged)") ||
		!strings.Contains(joinedLabels, "Deleted (Unstaged)") ||
		!strings.Contains(joinedLabels, "Added (Unstaged)") {
		t.Fatalf("unexpected gutter marker labels: %q", joinedLabels)
	}

	postSync := func(fn func()) {
		done := false
		app.Post(func() {
			fn()
			done = true
		})
		app.WaitUntil(uiWait, func() bool { return done })
	}

	// Verify Overview Ruler decorations match all 3 hunks with distinct colors and lines.
	var decoLines []int
	var decoColors []core.Color
	postSync(func() {
		tab := w.active.Get()
		for _, d := range w.editorGitGutterOverviewDecorations(scope, tab) {
			if d.OverviewRuler != nil {
				decoLines = append(decoLines, d.Range.Start.Line)
				decoColors = append(decoColors, d.OverviewRuler.Style.Background)
			}
		}
	})
	if len(decoLines) != 3 || decoLines[0] != 1 || decoLines[1] != 3 || decoLines[2] != 6 {
		t.Fatalf("overview ruler lines = %v, want [1 3 6]", decoLines)
	}
	if decoColors[0] == decoColors[1] || decoColors[1] == decoColors[2] || decoColors[0] == decoColors[2] {
		t.Fatalf("expected distinct overview ruler colors for Modified/Deleted/Added, got %x", decoColors)
	}

	// Verify vcs.nextChange and vcs.prevChange keyboard navigation.
	caretLine := func() int {
		var line int
		postSync(func() { line = w.active.Get().caret.Get().Line })
		return line
	}
	app.Focus("label:Code editor")
	app.Key("ctrl+alt+shift+down")
	app.WaitUntil(uiWait, func() bool { return caretLine() == 1 })
	app.Key("ctrl+alt+shift+down")
	app.WaitUntil(uiWait, func() bool { return caretLine() == 3 })
	app.Key("ctrl+alt+shift+down")
	app.WaitUntil(uiWait, func() bool { return caretLine() == 6 })
	app.Key("ctrl+alt+shift+up")
	app.WaitUntil(uiWait, func() bool { return caretLine() == 3 })

	// Click Modified gutter marker to open inline Diff popup.
	app.Press("id:editor-git-gutter-marker >> nth=0")
	app.WaitFor("id:editor-git-gutter-popup", uiWait)
	app.WaitFor("id:editor-git-gutter-popup.old-text >> text:line 2 original", uiWait)
	if got := app.Find("id:editor-git-gutter-popup.status").Text; got != "Modified lines" {
		t.Fatalf("popup status = %q, want Modified lines", got)
	}
	if got := app.Find("id:editor-git-gutter-popup.position").Text; got != "1 / 3" {
		t.Fatalf("popup position = %q, want 1 / 3", got)
	}
	if got := app.Find("id:editor-git-gutter-popup.stage-badge").Text; got != "Unstaged" {
		t.Fatalf("stage badge = %q, want Unstaged", got)
	}
	// Verify 1:1 toolbar icon order: Prev -> Next -> Rollback -> Show Diff -> Copy -> Stage.
	prevX := app.Find("id:editor-git-gutter-popup.prev").Bounds().Origin.X
	nextX := app.Find("id:editor-git-gutter-popup.next").Bounds().Origin.X
	rollbackX := app.Find("id:editor-git-gutter-popup.rollback").Bounds().Origin.X
	diffX := app.Find("id:editor-git-gutter-popup.show-diff").Bounds().Origin.X
	copyX := app.Find("id:editor-git-gutter-popup.copy").Bounds().Origin.X
	if !(prevX < nextX && nextX < rollbackX && rollbackX < diffX && diffX < copyX) {
		t.Fatalf("toolbar icon order X = prev:%v next:%v rollback:%v diff:%v copy:%v", prevX, nextX, rollbackX, diffX, copyX)
	}

	// Copy Old Text copies the baseline line.
	app.Press("id:editor-git-gutter-popup.copy")
	app.WaitUntil(uiWait, func() bool {
		for _, item := range readClipboard() {
			for _, rep := range item.Representations {
				if rep.Type == "public.utf8-plain-text" && string(rep.Data) == "line 2 original\n" {
					return true
				}
			}
		}
		return false
	})

	// Stage only hunk 0 via popup Stage button -> index gets modified line 2, while lines 4 and 8 remain untouched in index.
	app.Press("id:editor-git-gutter-popup.stage")
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:editor-git-gutter-popup.stage-badge") &&
			app.Find("id:editor-git-gutter-popup.stage-badge").Text == "Staged"
	})
	wantStaged := strings.Replace(headContent, "line 2 original", "line 2 modified", 1)
	if got := execGit(t, root, "show", ":notes.txt"); got != wantStaged {
		t.Fatalf("index after staging hunk 0 = %q, want %q", got, wantStaged)
	}

	// Unstage hunk 0 via popup Unstage button -> index returns to HEAD.
	app.Press("id:editor-git-gutter-popup.stage")
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:editor-git-gutter-popup.stage-badge") &&
			app.Find("id:editor-git-gutter-popup.stage-badge").Text == "Unstaged"
	})
	if got := execGit(t, root, "show", ":notes.txt"); got != headContent {
		t.Fatalf("index after unstaging hunk 0 = %q, want HEAD", got)
	}

	// Next Change inside popup jumps to hunk 2 (deletion of "line 4 remove me").
	app.Press("id:editor-git-gutter-popup.next")
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:editor-git-gutter-popup.position") &&
			app.Find("id:editor-git-gutter-popup.position").Text == "2 / 3"
	})
	if got := app.Find("id:editor-git-gutter-popup.status").Text; got != "Deleted lines" {
		t.Fatalf("deleted hunk status = %q, want Deleted lines", got)
	}
	app.WaitFor("id:editor-git-gutter-popup.old-text >> text:line 4 remove me", uiWait)

	// Prev Change returns to hunk 1 (modified line 2).
	app.Press("id:editor-git-gutter-popup.prev")
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:editor-git-gutter-popup.position").Text == "1 / 3"
	})

	// Rollback ONLY hunk 0 -> line 2 reverts to "line 2 original", while line 8 added remains; Undo restores "line 2 modified".
	app.Press("id:editor-git-gutter-popup.rollback")
	app.WaitForGone("id:editor-git-gutter-popup", uiWait)
	app.WaitFor("id:document-editor >> text:line 2 original", uiWait)
	app.WaitFor("id:document-editor >> text:line 8 added", uiWait)

	app.Focus("label:Code editor")
	app.Key("mod+z")
	app.WaitFor("id:document-editor >> text:line 2 modified", uiWait)
}

func TestGitBlameRevisionChooserBilingualTermsAndDiffEditorBlame(t *testing.T) {
	// 1. Verify unified bilingual Git terminology in English and Simplified Chinese.
	checkLocale := func(lang string, want map[string]string) {
		t.Helper()
		var got map[string]string
		nsgotest.Start(t, func(cx *core.Scope) core.Node {
			cx.SetLocale(lang)
			tr := locales.For(cx)
			got = map[string]string{
				"stash":         tr.GitStash(),
				"stashAction":   tr.GitStashAction(),
				"unstashAction": tr.GitUnstashAction(),
				"amend":         tr.GitCommitAmend(),
				"clone":         tr.MenuGitClone(),
				"manageRemotes": tr.GitManageRemotes(),
				"annotateRev":   tr.GitBlameAnnotateRevision(),
				"annotateThis":  tr.GitBlameAnnotateThisRevision(),
				"showInLog":     tr.GitBlameShowCommitInLog(),
				"colors":        tr.GitBlameColors(),
				"names":         tr.GitBlameNames(),
				"nextChange":    tr.GitNextChange(),
				"prevChange":    tr.GitPrevChange(),
			}
			return core.View{}
		}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Locale: lang, Idiom: core.IdiomDesktop}))
		for k, w := range want {
			if got[k] != w {
				t.Fatalf("locale %q key %q = %q, want %q", lang, k, got[k], w)
			}
		}
	}
	checkLocale("en", map[string]string{
		"stash":         "Stash",
		"stashAction":   "Stash Changes…",
		"unstashAction": "Unstash Changes…",
		"amend":         "Amend",
		"clone":         "Get from Version Control…",
		"manageRemotes": "Manage Remotes…",
		"annotateRev":   "Annotate at Revision…",
		"annotateThis":  "Annotate Revision",
		"showInLog":     "Show Commit in Git Log",
		"colors":        "Colors",
		"names":         "Names",
		"nextChange":    "Next Change",
		"prevChange":    "Previous Change",
	})
	checkLocale("zh-Hans", map[string]string{
		"stash":         "储藏",
		"stashAction":   "储藏更改…",
		"unstashAction": "取消储藏更改…",
		"amend":         "修正提交",
		"clone":         "从版本控制获取…",
		"manageRemotes": "管理远程…",
		"annotateRev":   "注解指定修订…",
		"annotateThis":  "注解此修订",
		"showInLog":     "在 Git 日志中显示提交",
		"colors":        "颜色",
		"names":         "姓名格式",
		"nextChange":    "下一处更改",
		"prevChange":    "上一处更改",
	})

	// 2. Test File Revision Chooser (history list + filter + click select + manual ref) and Diff Editor Blame.
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "story.txt", "chapter 1\n")
	writeSearchFixture(t, root, "other.txt", "other content\n")
	execGit(t, root, "add", "story.txt", "other.txt")
	execGit(t, root, "-c", "user.name=Ada Lovelace", "-c", "user.email=ada@example.invalid",
		"commit", "-qm", "First chapter")
	c1 := strings.TrimSpace(execGit(t, root, "rev-parse", "HEAD"))

	writeSearchFixture(t, root, "story.txt", "chapter 1\nchapter 2\n")
	execGit(t, root, "add", "story.txt")
	execGit(t, root, "-c", "user.name=Grace Hopper", "-c", "user.email=grace@example.invalid",
		"commit", "-qm", "Second chapter")
	c2 := strings.TrimSpace(execGit(t, root, "rev-parse", "HEAD"))

	writeSearchFixture(t, root, "story.txt", "chapter 1\nchapter 2\nchapter 3\n")
	execGit(t, root, "add", "story.txt")
	execGit(t, root, "-c", "user.name=Alan Turing", "-c", "user.email=alan@example.invalid",
		"commit", "-qm", "Third chapter")

	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	app.WaitFor("id:folder-entries >> text:story.txt", uiWait)
	app.DoublePress("id:folder-entries >> text:story.txt")
	app.WaitFor("id:document-editor >> text:chapter 3", uiWait)

	// Open Annotate at Revision… chooser via Command Palette.
	chooseActionByID(t, app, gitAnnotateRevisionID)
	app.WaitFor("id:git-annotate-revision-dialog", uiWait)
	app.WaitFor("id:git-annotate-revision.list", uiWait)
	app.WaitUntil(uiWait, func() bool {
		return len(app.Query("id:git-annotate-revision.row")) >= 3
	})

	// Filter commit list to "First chapter" and select it.
	app.Type("id:git-annotate-revision.input", "First chapter")
	app.WaitUntil(uiWait, func() bool {
		rows := app.Query("id:git-annotate-revision.row")
		return len(rows) == 1 && strings.Contains(rows[0].Props.Label, "First chapter")
	})
	app.Press("id:git-annotate-revision.row >> nth=0")
	app.Press("id:git-annotate-revision.submit")
	app.WaitForGone("id:git-annotate-revision-dialog", uiWait)
	app.WaitFor("id:editor-git-annotations.revision-banner", uiWait)
	app.WaitUntil(uiWait, func() bool {
		return strings.Contains(app.Find("id:editor-git-annotations.revision-label").Text, c1[:8])
	})

	// Re-open chooser: invalid ref (-bad and nonexistent ref) keeps dialog open and shows error.
	chooseActionByID(t, app, gitAnnotateRevisionID)
	app.WaitFor("id:git-annotate-revision-dialog", uiWait)
	app.Type("id:git-annotate-revision.input", "-bad")
	app.Press("id:git-annotate-revision.submit")
	app.WaitFor("id:git-annotate-revision.error", uiWait)
	if !app.Exists("id:git-annotate-revision-dialog") {
		t.Fatal("dialog closed on invalid ref -bad")
	}

	// Replace with valid manual ref "HEAD~1" -> resolves to c2, closes dialog, renders real blame lines with no error!
	app.Clear("id:git-annotate-revision.input")
	app.Type("id:git-annotate-revision.input", "HEAD~1")
	app.Press("id:git-annotate-revision.submit")
	app.WaitForGone("id:git-annotate-revision-dialog", uiWait)
	app.WaitUntil(uiWait, func() bool {
		return strings.Contains(app.Find("id:editor-git-annotations.revision-label").Text, c2[:8])
	})
	app.WaitUntil(uiWait, func() bool {
		rows := app.Query("id:editor-git-annotation")
		return len(rows) == 2 && strings.Contains(rows[0].Props.Label, "Lovelace") && strings.Contains(rows[1].Props.Label, "Hopper")
	})
	if app.Exists("id:editor-git-annotations.error") {
		t.Fatalf("unexpected blame error after manual HEAD~1 ref: %q", app.Find("id:editor-git-annotations.error").Text)
	}

	// Right-click inside Diff editor (Compare With…): project file supports Blame,
	// while an external loose file with the SAME basename does NOT falsely blame the project file.
	outsideDir := t.TempDir()
	outsideSameName := filepath.Join(outsideDir, "story.txt")
	writeSearchFixture(t, outsideDir, "story.txt", "external loose story\n")
	app.PickFiles = func(nsgotest.FilePick) []core.File { return []core.File{{Path: outsideSameName}} }
	app.RightClick("id:folder-entries >> text:story.txt")
	chooseWorkbenchMenu(app, "Compare With…")
	app.WaitFor("id:comparison.editor.left >> text:chapter 3", uiWait)
	app.WaitFor("id:comparison.editor.right >> text:external loose story", uiWait)

	// Right-clicking external loose file on the right pane must NOT offer Annotate with Git Blame.
	app.RightClick("id:comparison.editor.right >> text:external loose story")
	app.WaitFor("role:menu", uiWait)
	if app.Exists(`role:menuitemcheckbox "Annotate with Git Blame"`) || app.Exists(`role:menuitem "Annotate with Git Blame"`) {
		t.Fatal("external loose file in diff editor should not offer Annotate with Git Blame")
	}
	app.Key("Escape")
	app.WaitForGone("role:menu", uiWait)

	// Right-clicking tracked project file on the left pane enables inline Git Blame.
	app.RightClick("id:comparison.editor.left >> text:chapter 3")
	chooseWorkbenchMenu(app, "Annotate with Git Blame")
	app.WaitFor("id:comparison.blame.left", uiWait)
	app.WaitUntil(uiWait, func() bool {
		rows := app.Query("id:comparison.blame-row.left")
		return len(rows) >= 3 && strings.Contains(rows[0].Props.Label, "Lovelace")
	})
}

func TestEditorGitGutterDirtyBufferSavesBeforeStageAndIMEGuard(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "draft.txt", "alpha\nbeta\ngamma\n")
	execGit(t, root, "add", "draft.txt")
	execGit(t, root, "commit", "-qm", "initial")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Locale: "en", Idiom: core.IdiomDesktop}), nsgotest.Size(1200, 720))

	postSync := func(fn func()) {
		done := false
		app.Post(func() {
			fn()
			done = true
		})
		app.WaitUntil(uiWait, func() bool { return done })
	}

	app.WaitFor("id:git.head", uiWait)
	app.WaitFor("id:folder-entries >> text:draft.txt", uiWait)
	app.DoublePress("id:folder-entries >> text:draft.txt")
	app.WaitFor("id:document-editor >> text:alpha", uiWait)

	// Edit in editor without saving (dirty buffer).
	app.Focus("label:Code editor")
	app.Commit("label:Code editor", "edited ")
	app.WaitFor("id:document-editor >> text:edited alpha", uiWait)
	app.WaitUntil(uiWait, func() bool {
		return len(app.Query("id:editor-git-gutter-marker")) == 1
	})

	// Open popup and press Stage -> must save dirty file to disk before updating git index.
	app.Press("id:editor-git-gutter-marker >> nth=0")
	app.WaitFor("id:editor-git-gutter-popup", uiWait)
	app.Press("id:editor-git-gutter-popup.stage")
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:editor-git-gutter-popup.stage-badge") &&
			app.Find("id:editor-git-gutter-popup.stage-badge").Text == "Staged"
	})
	diskEquals(t, filepath.Join(root, "draft.txt"), "edited alpha\nbeta\ngamma\n")
	if got := execGit(t, root, "show", ":draft.txt"); got != "edited alpha\nbeta\ngamma\n" {
		t.Fatalf("index after dirty-buffer stage = %q", got)
	}

	// Entering IME composition while popup is open auto-dismisses the popup.
	postSync(func() { w.active.Get().composing.Set(true) })
	app.WaitForGone("id:editor-git-gutter-popup", uiWait)
	postSync(func() { w.active.Get().composing.Set(false) })
}

func TestGitInteractiveRebasePreviewAndQuickActions(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "base.txt", "base\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Baseline")

	writeSearchFixture(t, root, "first.txt", "hello first\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Add first file")
	first := strings.TrimSpace(execGit(t, root, "rev-parse", "HEAD"))

	writeSearchFixture(t, root, "second.txt", "hello second\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Add second file")
	second := strings.TrimSpace(execGit(t, root, "rev-parse", "HEAD"))

	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	app.ChooseMenu("Git", "Show Git Log")
	openInteractiveRebase(t, app, "Add first file")

	// Right-hand preview initially shows first commit's changed file and diff.
	app.WaitFor("id:git-rebase-plan.preview", uiWait)
	app.WaitFor("id:git-rebase-plan.preview.files >> text:first.txt", uiWait)
	app.WaitFor("id:git-rebase-plan.preview.diff >> text:hello first", uiWait)

	// Selecting the second commit row updates the preview panel to second.txt and its diff.
	app.Press("id:git-rebase-plan-row." + second)
	app.WaitFor("id:git-rebase-plan.preview.files >> text:second.txt", uiWait)
	app.WaitFor("id:git-rebase-plan.preview.diff >> text:hello second", uiWait)

	// Quick toolbar Reword button switches selected commit to Reword and shows editable message input.
	app.WaitFor("id:git-rebase-plan.toolbar", uiWait)
	app.Press("id:git-rebase-plan.quick.reword")
	msgID := "id:git-rebase-plan.message." + second
	app.WaitFor(msgID, uiWait)
	app.Focus(msgID)
	app.Type(msgID, " (updated)")
	app.WaitUntil(uiWait, func() bool {
		return strings.Contains(app.Find(msgID).Text, "updated")
	})
	// Re-clicking Reword must preserve the user's edited commit message.
	app.Press("id:git-rebase-plan.quick.reword")
	if got := app.Find(msgID).Text; !strings.Contains(got, "updated") {
		t.Fatalf("re-clicking Reword overwrote edited message: %q", got)
	}

	// Quick toolbar Drop then Pick toggles action cleanly; Move Up reorders second above first.
	app.Press("id:git-rebase-plan.quick.drop")
	app.WaitForGone(msgID, uiWait)
	app.Press("id:git-rebase-plan.quick.pick")
	app.Press("id:git-rebase-plan.quick.up")
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:git-rebase-plan-row."+second).Bounds().Origin.Y <
			app.Find("id:git-rebase-plan-row."+first).Bounds().Origin.Y
	})
	_ = workspace.GitRebasePick
}
