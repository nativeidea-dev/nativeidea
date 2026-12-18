package workbench

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func TestGitAnnotationCommitColoringDeterminismAndContrast(t *testing.T) {
	t1 := time.Date(2026, 10, 1, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 10, 15, 10, 0, 0, 0, time.UTC)
	t3 := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	c1 := strings.Repeat("1", 40)
	c2 := strings.Repeat("2", 40)
	c3 := strings.Repeat("3", 40)
	lines := []workspace.GitBlameLine{
		{Commit: c1, Author: "Ada Lovelace", Date: t1},
		{Commit: c2, Author: "Grace Hopper", Date: t2},
		{Commit: c3, Author: "Alan Turing", Date: t3},
		{Commit: strings.Repeat("0", 40), Author: "Not Committed Yet"},
	}
	idx := buildBlameCommitAgeIndex(lines)

	// Age mode: deterministic, distinct across commits, theme-appropriate luminance.
	for _, dark := range []bool{false, true} {
		col1, ok1 := gitAnnotationRowColor(idx, lines[0], gitAnnotationColorAge, dark)
		col1Again, _ := gitAnnotationRowColor(idx, lines[0], gitAnnotationColorAge, dark)
		col2, ok2 := gitAnnotationRowColor(idx, lines[1], gitAnnotationColorAge, dark)
		col3, ok3 := gitAnnotationRowColor(idx, lines[2], gitAnnotationColorAge, dark)
		colUncommitted, okU := gitAnnotationRowColor(idx, lines[3], gitAnnotationColorAge, dark)
		if !ok1 || !ok2 || !ok3 || okU || colUncommitted != core.Transparent {
			t.Fatalf("dark=%v unexpected ok flags: %v %v %v %v", dark, ok1, ok2, ok3, okU)
		}
		if col1 != col1Again {
			t.Fatalf("age coloring is non-deterministic: %v != %v", col1, col1Again)
		}
		if col1 == col2 || col2 == col3 || col1 == col3 {
			t.Fatalf("dark=%v commits did not get distinct age colors: %x %x %x", dark, col1, col2, col3)
		}
		if isDarkSurface(col1) != dark || isDarkSurface(col3) != dark {
			t.Fatalf("dark=%v luminance mismatch: col1=%x col3=%x", dark, col1, col3)
		}
	}

	// Same-timestamp distinct commits still differentiate by rank.
	sameTime := []workspace.GitBlameLine{
		{Commit: c1, Author: "Ada Lovelace", Date: t1},
		{Commit: c2, Author: "Grace Hopper", Date: t1},
	}
	sameIdx := buildBlameCommitAgeIndex(sameTime)
	a1, _ := gitAnnotationRowColor(sameIdx, sameTime[0], gitAnnotationColorAge, true)
	a2, _ := gitAnnotationRowColor(sameIdx, sameTime[1], gitAnnotationColorAge, true)
	if a1 == a2 {
		t.Fatalf("same-timestamp distinct commits collapsed to identical color %x", a1)
	}

	// Author mode: deterministic and differentiates distinct authors.
	auth1, ok := gitAnnotationRowColor(idx, lines[0], gitAnnotationColorAuthor, false)
	auth1Repeat, _ := gitAnnotationRowColor(idx, lines[0], gitAnnotationColorAuthor, false)
	auth2, _ := gitAnnotationRowColor(idx, lines[1], gitAnnotationColorAuthor, false)
	if !ok || auth1 != auth1Repeat || auth1 == auth2 {
		t.Fatalf("author coloring failed: %x %x %x (ok=%v)", auth1, auth1Repeat, auth2, ok)
	}

	// None mode disables tint.
	if col, ok := gitAnnotationRowColor(idx, lines[0], gitAnnotationColorNone, false); ok || col != core.Transparent {
		t.Fatalf("none mode returned color %x (ok=%v)", col, ok)
	}
}

func TestGitAnnotationsCommandRoutingPopupCoordinatesAndRevisions(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)

	writeSearchFixture(t, root, "legacy.txt",
		"line 1 alpha\nline 2 keep\nline 3 keep\nline 4 beta\nline 5 keep\nline 6 keep\nline 7 gamma\n")
	execGit(t, root, "add", "legacy.txt")
	execGit(t, root, "-c", "user.name=Ada Lovelace", "-c", "user.email=ada@example.invalid",
		"commit", "-qm", "Initial legacy file", "--date=2026-11-01T10:00:00Z")
	c1 := strings.TrimSpace(execGit(t, root, "rev-parse", "HEAD"))

	execGit(t, root, "mv", "legacy.txt", "notes.txt")
	writeSearchFixture(t, root, "notes.txt",
		"line 1 alpha\nline 2 keep\nline 3 keep\ninserted by grace\nline 4 beta edited\nline 5 keep\nline 6 keep\nline 7 gamma\n")
	writeSearchFixture(t, root, "extra.txt", "companion file\n")
	execGit(t, root, "add", "notes.txt", "extra.txt")
	execGit(t, root, "-c", "user.name=Grace Hopper", "-c", "user.email=grace@example.invalid",
		"commit", "-qm", "Rename and revise notes", "-m", "Preserve historical line coordinates.", "--date=2026-11-05T14:00:00Z")
	c2 := strings.TrimSpace(execGit(t, root, "rev-parse", "HEAD"))

	writeSearchFixture(t, root, "scratch.txt", "untracked notes\n")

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
	app.WaitFor("id:document-editor >> text:line 4 beta edited", uiWait)

	// 1. Command routing: Git top menu toggles annotations on a non-Go text file.
	app.ChooseMenu("Git", "Current File", "Annotate with Git Blame")
	app.WaitFor("id:editor-git-annotations", uiWait)
	app.WaitUntil(uiWait, func() bool {
		rows := app.Query("id:editor-git-annotation")
		return len(rows) >= 8 && strings.Contains(rows[0].Props.Label, "Lovelace") && strings.Contains(rows[4].Props.Label, "Hopper")
	})

	// Verify commit coloring distinguishes Ada's commit (line 0) from Grace's commit (line 4).
	rows := app.Query("id:editor-git-annotation")
	bg0 := rows[0].Style.Background
	bg4 := rows[4].Style.Background
	if bg0 == core.Transparent || bg4 == core.Transparent || bg0 == bg4 {
		t.Fatalf("expected distinct non-transparent commit backgrounds, got line0=%x line4=%x", bg0, bg4)
	}

	// Toggle off from Git menu.
	app.ChooseMenu("Git", "Current File", "Annotate with Git Blame")
	app.WaitForGone("id:editor-git-annotations", uiWait)

	// 2. Command routing: Editor gutter context menu enables annotations.
	app.RightClick("id:editor-gutter")
	chooseWorkbenchMenu(app, "Annotate with Git Blame")
	app.WaitFor("id:editor-git-annotations", uiWait)
	app.WaitUntil(uiWait, func() bool { return len(app.Query("id:editor-git-annotation")) >= 8 })

	// 3. Command routing: Find Action (Command Palette) toggles annotations off and back on.
	app.ChooseMenu("Help", "Find Action…")
	app.WaitFor(actionQuery, uiWait)
	app.Type(actionQuery, "Annotate with Git Blame")
	app.Submit(actionQuery)
	app.WaitForGone("id:editor-git-annotations", uiWait)

	app.ChooseMenu("Help", "Find Action…")
	app.WaitFor(actionQuery, uiWait)
	app.Type(actionQuery, "Annotate with Git Blame")
	app.Submit(actionQuery)
	app.WaitFor("id:editor-git-annotations", uiWait)
	app.WaitUntil(uiWait, func() bool { return len(app.Query("id:editor-git-annotation")) >= 8 })

	// 4. Blame source coordinates across rename + History popup (native overlay anchored near clicked row).
	app.Press("id:editor-git-annotation >> nth=0")
	app.WaitFor("id:editor-git-blame-popup", uiWait)
	gutterBounds := app.Find("id:editor-git-annotations").Bounds()
	popupBounds := app.Find("id:editor-git-blame-popup").Bounds()
	if popupBounds.Origin.X < gutterBounds.Origin.X+gutterBounds.Size.Width-2 {
		t.Fatalf("popup %v should anchor to the right of blame gutter %v", popupBounds, gutterBounds)
	}
	if got := app.Find("id:editor-git-blame-popup.hash").Text; got != c1[:8] {
		t.Fatalf("line 0 hash = %q, want %q", got, c1[:8])
	}
	if got := app.Find("id:editor-git-blame-popup.coordinate").Text; got != "Source: legacy.txt:1" {
		t.Fatalf("line 0 coordinate = %q, want Source: legacy.txt:1", got)
	}
	if !app.Find("id:editor-git-blame-popup.annotate-previous").Props.Disabled {
		t.Fatal("root commit should disable Annotate Previous Revision")
	}
	app.Press("id:editor-git-blame-popup.close")
	app.WaitForGone("id:editor-git-blame-popup", uiWait)

	// Line 7 ("line 7 gamma") moved from legacy.txt:7 to notes.txt:8.
	app.Press("id:editor-git-annotation >> nth=7")
	app.WaitFor("id:editor-git-blame-popup", uiWait)
	if got := app.Find("id:editor-git-blame-popup.coordinate").Text; got != "Source: legacy.txt:7" {
		t.Fatalf("shifted line 7 coordinate = %q, want Source: legacy.txt:7", got)
	}
	app.Press("id:editor-git-blame-popup.close")
	app.WaitForGone("id:editor-git-blame-popup", uiWait)

	// Line 4 ("line 4 beta edited") belongs to Commit 2 (Grace Hopper, notes.txt:5) with 2 affected files.
	app.Press("id:editor-git-annotation >> nth=4")
	app.WaitFor("id:editor-git-blame-popup", uiWait)
	if got := app.Find("id:editor-git-blame-popup.hash").Text; got != c2[:8] {
		t.Fatalf("line 4 hash = %q, want %q", got, c2[:8])
	}
	if got := app.Find("id:editor-git-blame-popup.author").Text; !strings.Contains(got, "Grace Hopper") || !strings.Contains(got, "grace@example.invalid") {
		t.Fatalf("line 4 author = %q", got)
	}
	if got := app.Find("id:editor-git-blame-popup.coordinate").Text; got != "Source: notes.txt:5" {
		t.Fatalf("line 4 coordinate = %q, want Source: notes.txt:5", got)
	}
	app.WaitUntil(uiWait, func() bool {
		return strings.Contains(app.Find("id:editor-git-blame-popup.message").Text, "Preserve historical line coordinates.") &&
			app.Exists("id:editor-git-blame-popup.files >> text:extra.txt")
	})

	// Copy Revision Number copies the full 40-char SHA.
	app.Press("id:editor-git-blame-popup.copy-revision")
	app.WaitUntil(uiWait, func() bool {
		for _, item := range readClipboard() {
			for _, rep := range item.Representations {
				if rep.Type == "public.utf8-plain-text" && string(rep.Data) == c2 {
					return true
				}
			}
		}
		return false
	})

	// 5. Selected revision behavior: Annotate Previous Revision re-blames at c1 (legacy.txt).
	if app.Find("id:editor-git-blame-popup.annotate-previous").Props.Disabled {
		t.Fatal("non-root commit should enable Annotate Previous Revision")
	}
	app.Press("id:editor-git-blame-popup.annotate-previous")
	app.WaitForGone("id:editor-git-blame-popup", uiWait)
	app.WaitFor("id:editor-git-annotations.revision-banner", uiWait)
	if label := app.Find("id:editor-git-annotations.revision-label").Text; !strings.Contains(label, c1[:8]) || !strings.Contains(label, "legacy.txt") {
		t.Fatalf("revision banner label = %q, want %s and legacy.txt", label, c1[:8])
	}
	app.WaitUntil(uiWait, func() bool {
		r := app.Query("id:editor-git-annotation")
		return len(r) >= 7 && strings.Contains(r[3].Props.Label, "Lovelace")
	})

	// Inspecting line 3 in the previous revision confirms Ada's original commit c1 at legacy.txt:4.
	app.Press("id:editor-git-annotation >> nth=3")
	app.WaitFor("id:editor-git-blame-popup", uiWait)
	if got := app.Find("id:editor-git-blame-popup.hash").Text; got != c1[:8] {
		t.Fatalf("previous revision popup hash = %q, want %q", got, c1[:8])
	}
	if got := app.Find("id:editor-git-blame-popup.coordinate").Text; got != "Source: legacy.txt:4" {
		t.Fatalf("previous revision popup coordinate = %q, want Source: legacy.txt:4", got)
	}
	if !app.Find("id:editor-git-blame-popup.annotate-previous").Props.Disabled {
		t.Fatal("root previous revision should disable Annotate Previous Revision")
	}
	app.Press("id:editor-git-blame-popup.close")
	app.WaitForGone("id:editor-git-blame-popup", uiWait)

	// Return to Current Revision restores working-tree blame (Grace on line 4).
	app.Press("id:editor-git-annotations.revision-reset")
	app.WaitForGone("id:editor-git-annotations.revision-banner", uiWait)
	app.WaitUntil(uiWait, func() bool {
		r := app.Query("id:editor-git-annotation")
		return len(r) >= 8 && strings.Contains(r[4].Props.Label, "Hopper")
	})

	// 6. Show in Git Log from popup selects c2 in Git Log.
	app.Press("id:editor-git-annotation >> nth=4")
	app.WaitFor("id:editor-git-blame-popup", uiWait)
	app.Press("id:editor-git-blame-popup.show-log")
	app.WaitForGone("id:editor-git-blame-popup", uiWait)
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:git-log-message") && strings.Contains(app.Find("id:git-log-message").Text, "Preserve historical line coordinates.")
	})
	app.Press("id:git.hide")
	app.WaitForGone("id:git-tool-window", uiWait)

	// 7. Show Diff from popup opens the commit patch.
	app.Press("id:editor-git-annotation >> nth=4")
	app.WaitFor("id:editor-git-blame-popup", uiWait)
	app.Press("id:editor-git-blame-popup.show-diff")
	app.WaitForGone("id:editor-git-blame-popup", uiWait)
	app.WaitUntil(uiWait, func() bool {
		if app.Exists("id:git-file-diff.patch") {
			return true
		}
		for _, surface := range app.Surfaces() {
			if surface.Exists("id:git-file-diff.patch") {
				surface.Close()
				return true
			}
		}
		return false
	})
	if app.Exists("id:git-file-diff-dialog") {
		app.Key("Escape")
		app.WaitForGone("id:git-file-diff-dialog", uiWait)
	}
	if app.Exists("id:tab-bar >> role:tab >> nth=0") {
		app.Press("id:tab-bar >> role:tab >> nth=0")
	}
	app.WaitFor("id:document-editor >> text:line 4 beta edited", uiWait)

	// 8. Unsaved edit in buffer updates blame annotations to mark new line uncommitted.
	app.Post(func() {
		b := w.active.Get()
		b.ref.Focus()
		b.ref.SetValue("unsaved draft line\n" + b.text)
	})
	app.WaitUntil(uiWait, func() bool {
		r := app.Query("id:editor-git-annotation")
		return len(r) >= 9 && r[0].Props.Label == "" && r[0].Style.Background == core.Transparent &&
			strings.Contains(r[1].Props.Label, "Lovelace") && strings.Contains(r[5].Props.Label, "Hopper")
	})

	// 9. Untracked file handles annotation gracefully without crashing.
	app.DoublePress("id:folder-entries >> text:scratch.txt")
	app.WaitFor("id:document-editor >> text:untracked notes", uiWait)
	app.ChooseMenu("Git", "Current File", "Annotate with Git Blame")
	app.WaitFor("id:editor-git-annotations.error", uiWait)
	if msg := app.Find("id:editor-git-annotations.error").Text; !strings.Contains(msg, "Not tracked by Git") {
		t.Fatalf("untracked annotation message = %q", msg)
	}
}

func TestGitAnnotationsMultiRootRouting(t *testing.T) {
	root := t.TempDir()
	repoA := filepath.Join(root, "service-a")
	repoB := filepath.Join(root, "service-b")
	if err := os.MkdirAll(repoA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(repoB, 0o755); err != nil {
		t.Fatal(err)
	}
	initGitFixture(t, repoA)
	initGitFixture(t, repoB)

	writeSearchFixture(t, repoA, "a.txt", "from service a\n")
	execGit(t, repoA, "add", "a.txt")
	execGit(t, repoA, "-c", "user.name=Alice RepoA", "commit", "-qm", "Commit A", "--date=2026-11-01T10:00:00Z")

	writeSearchFixture(t, repoB, "b.txt", "from service b\nsecond line b\n")
	execGit(t, repoB, "add", "b.txt")
	execGit(t, repoB, "-c", "user.name=Linus RepoB", "-c", "user.email=linus@example.invalid",
		"commit", "-qm", "Commit B", "--date=2026-11-02T10:00:00Z")
	cB := strings.TrimSpace(execGit(t, repoB, "rev-parse", "HEAD"))

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Locale: "en", Idiom: core.IdiomDesktop}), nsgotest.Size(1120, 720))

	app.WaitUntil(uiWait, func() bool {
		var count int
		app.Post(func() {
			if tree := w.project.Get(); tree != nil {
				count = len(tree.git.roots.Get())
			}
		})
		app.Settle()
		return count == 2
	})

	// Open file in nested repo service-b and annotate it via Git menu.
	app.Post(func() { w.openFile(w.project.Get().root, "service-b/b.txt", false) })
	app.WaitFor("id:document-editor >> text:from service b", uiWait)

	app.ChooseMenu("Git", "Current File", "Annotate with Git Blame")
	app.WaitFor("id:editor-git-annotations", uiWait)
	app.WaitUntil(uiWait, func() bool {
		rows := app.Query("id:editor-git-annotation")
		return len(rows) >= 2 && strings.Contains(rows[0].Props.Label, "RepoB")
	})

	app.Press("id:editor-git-annotation >> nth=0")
	app.WaitFor("id:editor-git-blame-popup", uiWait)
	if got := app.Find("id:editor-git-blame-popup.hash").Text; got != cB[:8] {
		t.Fatalf("multi-root popup hash = %q, want %q", got, cB[:8])
	}
	if got := app.Find("id:editor-git-blame-popup.coordinate").Text; got != "Source: b.txt:1" {
		t.Fatalf("multi-root popup coordinate = %q, want Source: b.txt:1", got)
	}
	app.Press("id:editor-git-blame-popup.close")
	app.WaitForGone("id:editor-git-blame-popup", uiWait)
}

func TestGitAnnotationAuthorNameModesAndOptionsNormalization(t *testing.T) {
	cases := []struct {
		author string
		mode   gitAnnotationNameMode
		want   string
	}{
		{"Ada Lovelace", gitAnnotationNameInitials, "AL"},
		{"Ada Lovelace", gitAnnotationNameLastName, "Lovelace"},
		{"Ada Lovelace", gitAnnotationNameFirstName, "Ada"},
		{"Ada Lovelace", gitAnnotationNameFullName, "Ada Lovelace"},
		{"z j d", gitAnnotationNameInitials, "ZJD"},
		{"z j d", gitAnnotationNameLastName, "d"},
		{"z j d", gitAnnotationNameFirstName, "z"},
		{"z j d", gitAnnotationNameFullName, "z j d"},
		{"Ada Lovelace <ada@example.com>", gitAnnotationNameFullName, "Ada Lovelace"},
		{"Ada Lovelace <ada@example.com>", gitAnnotationNameLastName, "Lovelace"},
		{"<grace.hopper@example.com>", gitAnnotationNameLastName, "Hopper"},
		{"<grace.hopper@example.com>", gitAnnotationNameFirstName, "Grace"},
		{"<grace.hopper@example.com>", gitAnnotationNameInitials, "GH"},
		{"张三", gitAnnotationNameLastName, "张三"},
		{"张三", gitAnnotationNameFullName, "张三"},
	}
	for _, tc := range cases {
		if got := formatAnnotationAuthorName(tc.author, tc.mode); got != tc.want {
			t.Errorf("formatAnnotationAuthorName(%q, %q) = %q, want %q", tc.author, tc.mode, got, tc.want)
		}
	}

	// Legacy options migration (shortNames=false -> fullName).
	legacy := normalizeGitAnnotationOptions(gitAnnotationOptions{
		ColorMode:  gitAnnotationColorAuthor,
		ShortNames: false,
	})
	if legacy.NameMode != gitAnnotationNameFullName || !legacy.showDate() || !legacy.showAuthor() {
		t.Fatalf("legacy options normalized unexpectedly: %+v", legacy)
	}

	// Never allow zero visible columns.
	allHidden := normalizeGitAnnotationOptions(gitAnnotationOptions{
		ColorMode:    gitAnnotationColorAge,
		ShowDate:     boolPtr(false),
		ShowAuthor:   boolPtr(false),
		ShowRevision: false,
	})
	if allHidden.visibleColumnCount() == 0 || !allHidden.showDate() || !allHidden.showAuthor() {
		t.Fatalf("all-hidden columns should restore defaults, got %+v", allHidden)
	}
}

func TestGitAnnotationHoverCardSameCommitHighlightAndContextMenu(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)

	writeSearchFixture(t, root, "pom.xml",
		"<project>\n  <modelVersion>4.0.0</modelVersion>\n  <groupId>com.example</groupId>\n  <artifactId>demo</artifactId>\n  <version>1.0.0</version>\n</project>\n")
	execGit(t, root, "add", "pom.xml")
	execGit(t, root, "-c", "user.name=z j d", "-c", "user.email=zjd@example.invalid",
		"commit", "-qm", "add:第一次上传项目", "-m", "初始化 Maven POM 配置与基础依赖。", "--date=2026-11-01T10:00:00Z")
	c1 := strings.TrimSpace(execGit(t, root, "rev-parse", "HEAD"))

	writeSearchFixture(t, root, "pom.xml",
		"<project>\n  <modelVersion>4.0.0</modelVersion>\n  <groupId>com.example</groupId>\n  <artifactId>demo</artifactId>\n  <version>1.1.0</version>\n</project>\n")
	execGit(t, root, "add", "pom.xml")
	execGit(t, root, "-c", "user.name=Alice Chen", "-c", "user.email=alice@example.invalid",
		"commit", "-qm", "chore: bump version to 1.1.0", "-m", "Update release artifact version.", "--date=2026-11-10T15:30:00Z")
	c2 := strings.TrimSpace(execGit(t, root, "rev-parse", "HEAD"))

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.setAppearance(islandsDark)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Locale: "en", Idiom: core.IdiomDesktop}), nsgotest.Size(1200, 720))

	app.WaitFor("id:git.head", uiWait)
	app.WaitFor("id:folder-entries >> text:pom.xml", uiWait)
	app.DoublePress("id:folder-entries >> text:pom.xml")
	app.WaitFor("id:document-editor >> text:1.1.0", uiWait)

	app.ChooseMenu("Git", "Current File", "Annotate with Git Blame")
	app.WaitFor("id:editor-git-annotations", uiWait)
	app.WaitUntil(uiWait, func() bool {
		rows := app.Query("id:editor-git-annotation")
		return len(rows) >= 6 && strings.Contains(rows[0].Props.Label, "d") && strings.Contains(rows[4].Props.Label, "Chen")
	})

	// Record unhovered backgrounds for commit 1 (rows 0, 1, 2) and commit 2 (row 4).
	rowsBefore := app.Query("id:editor-git-annotation")
	bgRow0Before := rowsBefore[0].Style.Background
	bgRow1Before := rowsBefore[1].Style.Background
	bgRow4Before := rowsBefore[4].Style.Background
	if bgRow0Before != bgRow1Before {
		t.Fatalf("rows of the same commit should share background: row0=%x row1=%x", bgRow0Before, bgRow1Before)
	}
	if bgRow0Before == bgRow4Before {
		t.Fatalf("distinct commits should have distinct backgrounds: %x vs %x", bgRow0Before, bgRow4Before)
	}

	// Hover row 0 (commit 1): immediately highlights all rows of commit 1 (0, 1, 2), not row 4.
	app.Hover("id:editor-git-annotation >> nth=0")
	app.WaitUntil(uiWait, func() bool {
		rows := app.Query("id:editor-git-annotation")
		return len(rows) >= 5 &&
			rows[0].Style.Background != bgRow0Before &&
			rows[1].Style.Background != bgRow1Before &&
			rows[0].Style.Background == rows[1].Style.Background &&
			rows[4].Style.Background == bgRow4Before
	})

	// Advance past 250ms hover delay -> opaque hover popover card appears to the right of blame gutter.
	app.Advance(300 * time.Millisecond)
	app.WaitFor("id:editor-git-blame-hover", uiWait)

	gutterBounds := app.Find("id:editor-git-annotations").Bounds()
	hoverView := app.Find("id:editor-git-blame-hover")
	hoverBounds := hoverView.Bounds()
	if hoverView.Style.Background == core.Transparent || hoverView.Style.Background == 0 {
		t.Fatalf("hover card must have opaque background, got %x", hoverView.Style.Background)
	}
	if hoverView.Style.BorderWidth != 1 {
		t.Fatalf("hover card border width = %v, want 1", hoverView.Style.BorderWidth)
	}
	if hoverView.Style.CornerRadius != 10 {
		t.Fatalf("hover card corner radius = %v, want 10", hoverView.Style.CornerRadius)
	}
	if hoverView.Style.BorderColor == core.Transparent || hoverView.Style.BorderColor == 0 {
		t.Fatalf("hover card border color must be visible, got %x", hoverView.Style.BorderColor)
	}
	if hoverBounds.Origin.X < gutterBounds.Origin.X+gutterBounds.Size.Width {
		t.Fatalf("hover card %v must be placed to the right of blame gutter %v", hoverBounds, gutterBounds)
	}
	if hoverBounds.Origin.X < 8 || hoverBounds.Origin.Y < 8 || hoverBounds.Origin.X+hoverBounds.Size.Width > 1200-8 {
		t.Fatalf("hover card %v clipped or outside viewport", hoverBounds)
	}
	if got := app.Find("id:editor-git-blame-hover.hash").Props.Label; got != c1 {
		t.Fatalf("hover card hash = %q, want %q", got, c1)
	}
	if got := app.Find("id:editor-git-blame-hover.author").Text; !strings.Contains(got, "z j d") || !strings.Contains(got, "zjd@example.invalid") {
		t.Fatalf("hover card author = %q", got)
	}
	if got := app.Find("id:editor-git-blame-hover.subject").Text; got != "add:第一次上传项目" {
		t.Fatalf("hover card subject = %q, want add:第一次上传项目", got)
	}
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:editor-git-blame-hover.body") &&
			strings.Contains(app.Find("id:editor-git-blame-hover.body").Text, "初始化 Maven POM")
	})

	// Moving hover to row 4 (commit 2) switches the open hover card immediately (no 250ms wait).
	app.Hover("id:editor-git-annotation >> nth=4")
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:editor-git-blame-hover.hash") &&
			app.Find("id:editor-git-blame-hover.hash").Props.Label == c2
	})
	if got := app.Find("id:editor-git-blame-hover.subject").Text; got != "chore: bump version to 1.1.0" {
		t.Fatalf("switched hover card subject = %q", got)
	}

	// Clicking the commit hash link inside the hover card closes it and opens Git Log at c2.
	app.Press("id:editor-git-blame-hover.hash")
	app.WaitForGone("id:editor-git-blame-hover", uiWait)
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:git-log-message") && strings.Contains(app.Find("id:git-log-message").Text, "Update release artifact version.")
	})
	app.Press("id:git.hide")
	app.WaitForGone("id:git-tool-window", uiWait)

	// Re-hover row 0, wait for card, then hover out -> card dismisses after 150ms.
	app.Hover("id:editor-git-annotation >> nth=0")
	app.Advance(300 * time.Millisecond)
	app.WaitFor("id:editor-git-blame-hover", uiWait)
	app.HoverOut()
	app.Advance(200 * time.Millisecond)
	app.WaitForGone("id:editor-git-blame-hover", uiWait)

	// Context menu: Options -> Names -> Full Name updates author column to "z j d" / "Alice Chen".
	app.RightClick("id:editor-git-annotation >> nth=0")
	chooseWorkbenchMenu(app, "Options", "Names", "Full Name")
	app.WaitUntil(uiWait, func() bool {
		rows := app.Query("id:editor-git-annotation")
		return len(rows) >= 5 && strings.Contains(rows[0].Props.Label, "z j d") && strings.Contains(rows[4].Props.Label, "Alice Chen")
	})

	// Context menu: Options -> Revision enables the 8-char revision column.
	app.RightClick("id:editor-git-annotation >> nth=0")
	chooseWorkbenchMenu(app, "Options", "Revision")
	app.WaitUntil(uiWait, func() bool {
		rows := app.Query("id:editor-git-annotation")
		return len(rows) >= 5 && strings.HasPrefix(rows[0].Props.Label, c1[:8]) && strings.HasPrefix(rows[4].Props.Label, c2[:8])
	})

	// Context menu: Options -> Colors -> Hide clears row tinting.
	app.RightClick("id:editor-git-annotation >> nth=0")
	chooseWorkbenchMenu(app, "Options", "Colors", "Hide")
	app.WaitUntil(uiWait, func() bool {
		rows := app.Query("id:editor-git-annotation")
		return len(rows) >= 5 && rows[0].Style.Background == core.Transparent && rows[4].Style.Background == core.Transparent
	})

	// Context menu: Close Annotations closes the gutter cleanly.
	app.RightClick("id:editor-git-annotation >> nth=0")
	chooseWorkbenchMenu(app, "Close Annotations")
	app.WaitForGone("id:editor-git-annotations", uiWait)
}
