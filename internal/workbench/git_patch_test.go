package workbench

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func TestGitPatchRoundTripsThroughFile(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("the headless host supplies the save destination and selected file")
	}
	root := t.TempDir()
	initGitFixture(t, root)
	const name = "nested dir/a.txt"
	writeSearchFixture(t, root, name, "before\n")
	writeSearchFixture(t, root, "b.txt", "B before\n")
	execGit(t, root, "add", name, "b.txt")
	execGit(t, root, "commit", "-qm", "Initial")
	const after = "中文 after\n"
	writeSearchFixture(t, root, name, after)
	writeSearchFixture(t, root, "b.txt", "B after\n")

	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	path := filepath.Join(t.TempDir(), "reviewed.patch")
	app.SaveFile = func(nsgotest.FileSave) string { return path }
	app.ChooseMenu("Git", "Patch", "Create Patch…")
	const export = "id:git-patch.export-files"
	app.WaitFor(export+" >> role:checkbox Include b.txt", uiWait)
	app.Press(export + " >> role:checkbox Include b.txt")
	app.Press("id:git-patch.export-encoding")
	app.Press("role:option UTF-16LE")
	app.Press("id:git-patch.create")
	app.WaitFor("id:notifications.balloon >> text:Patch saved to reviewed.patch", uiWait)
	app.WaitFor("id:git-patch.saved", uiWait)
	app.Press("id:git-patch.saved.cancel")
	saved, err := os.ReadFile(path)
	if err != nil || !strings.HasPrefix(string(saved), "\xff\xfe") {
		t.Fatalf("saved UTF-16LE patch: %v, %q", err, saved)
	}
	decoded, err := workspace.DecodeGitPatch(string(saved), "")
	if err != nil || !strings.Contains(decoded, "-before\n+"+after) || strings.Contains(decoded, "b.txt") {
		t.Fatalf("saved selected patch: %v, %q", err, decoded)
	}
	execGit(t, root, "restore", "--", name)
	app.PickFiles = func(nsgotest.FilePick) []core.File { return []core.File{{Path: path, Name: filepath.Base(path)}} }
	app.ChooseMenu("Git", "Patch", "Apply Patch…")
	app.WaitFor("id:git-patch.apply-files >> role:treeitem "+name, uiWait)
	if got := app.Find("id:git-patch.source").Text; got != path {
		t.Errorf("patch source = %q, want %q", got, path)
	}

	writeSearchFixture(t, root, name, "modified since review\n")
	app.Press("id:git-patch.apply")
	app.WaitFor("id:git-patch.error", uiWait)
	diskEquals(t, filepath.Join(root, name), "modified since review\n")
	writeSearchFixture(t, root, name, "before\n")
	app.Press("id:git-patch.reload")
	app.WaitForGone("id:git-patch.error", uiWait)
	app.WaitUntil(uiWait, func() bool { return !app.Find("id:git-patch.apply").Props.Disabled })
	app.Press("id:git-patch.apply")
	app.WaitForGone("id:git-patch-dialog", uiWait)
	diskEquals(t, filepath.Join(root, name), after)
	diskEquals(t, filepath.Join(root, "b.txt"), "B after\n")

	legacy, err := workspace.EncodeGitPatch(decoded, "GBK")
	if err != nil {
		t.Fatal(err)
	}
	legacyPath := filepath.Join(filepath.Dir(path), "legacy.patch")
	if err := os.WriteFile(legacyPath, legacy, 0600); err != nil {
		t.Fatal(err)
	}
	execGit(t, root, "restore", "--", name)
	app.PickFiles = func(nsgotest.FilePick) []core.File { return []core.File{{Path: legacyPath}} }
	app.ChooseMenu("Git", "Patch", "Apply Patch…")
	app.WaitFor("id:git-patch.import-encoding", uiWait)
	app.Press("id:git-patch.import-encoding")
	app.Press("role:option GBK")
	app.WaitFor("id:git-patch.apply-files >> role:treeitem "+name, uiWait)
	app.Press("id:git-patch.apply")
	app.WaitForGone("id:git-patch-dialog", uiWait)
	diskEquals(t, filepath.Join(root, name), after)
}

func TestGitPatchMapsDirectoryAndExistingFile(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("the headless host supplies the file and directory selections")
	}
	root := t.TempDir()
	initGitFixture(t, root)
	const notice = "legacy/app/notice.txt"
	const banner = "legacy/app/banner.txt"
	const unique = "legacy/app/unique.txt"
	const added = "legacy/app/new.txt"
	const target = "docs/现有 \"note\".txt"
	const mappedBanner = "docs/banner.txt"
	const mappedUnique = "docs/unique.txt"
	const mappedNew = "docs/new.txt"
	writeSearchFixture(t, root, notice, "notice before\n")
	writeSearchFixture(t, root, banner, "banner before\n")
	writeSearchFixture(t, root, unique, "unique before\n")
	execGit(t, root, "add", notice, banner, unique)
	execGit(t, root, "commit", "-qm", "Initial")
	writeSearchFixture(t, root, notice, "notice after\n")
	writeSearchFixture(t, root, banner, "banner after\n")
	writeSearchFixture(t, root, unique, "unique after\n")
	writeSearchFixture(t, root, added, "new file\n")
	execGit(t, root, "add", notice, banner, unique, added)
	patch := execGit(t, root, "diff", "--cached", "--binary", "--full-index")
	patchRoot := t.TempDir()
	writeSearchFixture(t, patchRoot, "legacy.patch", patch)
	execGit(t, root, "restore", "--source=HEAD", "--staged", "--worktree", "--", notice, banner, unique, added)
	if err := os.Mkdir(filepath.Join(root, "docs"), 0700); err != nil {
		t.Fatal(err)
	}
	execGit(t, root, "mv", notice, target)
	execGit(t, root, "mv", banner, mappedBanner)
	execGit(t, root, "mv", unique, mappedUnique)
	writeSearchFixture(t, root, "other/banner.txt", "banner before\n")
	execGit(t, root, "add", "other/banner.txt")
	execGit(t, root, "commit", "-qm", "Move documents")

	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	patchPath := filepath.Join(patchRoot, "legacy.patch")
	app.PickFiles = func(nsgotest.FilePick) []core.File { return []core.File{{Path: patchPath}} }
	app.ChooseMenu("Git", "Patch", "Apply Patch…")
	const files = "id:git-patch.apply-files"
	const apply = "id:git-patch.apply"
	app.WaitFor(files+" >> role:treeitem "+banner, uiWait)
	app.WaitFor(files+" >> role:treeitem "+mappedUnique, uiWait)
	app.WaitFor(files+" >> role:treeitem "+mappedNew, uiWait)
	app.WaitUntil(uiWait, func() bool { return app.Find("id:git-patch.count").Text == "2 of 4 selected" })

	app.Press(files + " >> role:treeitem " + banner)
	app.PickDirectories = func(nsgotest.DirectoryPick) []core.Directory {
		return []core.Directory{{Path: filepath.Join(root, "docs")}}
	}
	app.Press("id:git-patch.path-options")
	chooseWorkbenchMenu(app, "Map Directory…", "Choose Directory…")
	const pendingBanner = "docs/legacy/app/banner.txt"
	app.WaitFor(files+" >> role:treeitem "+pendingBanner, uiWait)
	app.RightClick(files + " >> text:banner.txt")
	chooseWorkbenchMenu(app, "Remove All Leading Directories")
	app.WaitFor(files+" >> role:treeitem "+mappedBanner, uiWait)

	app.Press(files + " >> role:treeitem " + notice)
	app.PickFiles = func(nsgotest.FilePick) []core.File { return []core.File{{Path: filepath.Join(root, target)}} }
	app.Press("id:git-patch.path-options")
	chooseWorkbenchMenu(app, "Select Base File…")
	app.WaitFor(files+" >> text:"+filepath.Base(target), uiWait)
	app.Press("id:git-patch.show-diff")
	app.WaitUntil(uiWait, func() bool { return len(app.Surfaces()) == 2 })
	preview := app.Surface("index:1")
	preview.WaitFor("text:Local Version", uiWait)
	preview.WaitFor("id:git-patch.preview >> text:notice before", uiWait)
	preview.WaitFor("id:git-patch.preview >> text:notice after", uiWait)
	preview.Press("id:git-patch-diff.close")
	app.WaitUntil(uiWait, func() bool { return len(app.Surfaces()) == 1 })

	app.Press(apply)
	app.WaitForGone("id:git-patch-dialog", uiWait)
	diskEquals(t, filepath.Join(root, target), "notice after\n")
	diskEquals(t, filepath.Join(root, mappedBanner), "banner after\n")
	diskEquals(t, filepath.Join(root, mappedUnique), "unique after\n")
	diskEquals(t, filepath.Join(root, mappedNew), "new file\n")
	diskEquals(t, filepath.Join(root, "other/banner.txt"), "banner before\n")
	if got := execGit(t, root, "diff", "--cached", "--name-only"); got != "" {
		t.Fatalf("mapped patch changed the index: %q", got)
	}
}

func startPatchProject(t *testing.T, root string) (*nsgotest.App, *core.Scope) {
	t.Helper()
	var scope *core.Scope
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		scope = cx
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w := newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(960, 640))
	app.WaitFor("id:git.head", uiWait)
	if nsgotest.Target() != "" {
		type clipboard struct {
			items []core.ClipboardItem
			err   error
		}
		read := make(chan clipboard, 1)
		app.Post(func() {
			scope.ReadClipboardItems(func(items []core.ClipboardItem, err error) { read <- clipboard{items, err} })
		})
		app.WaitUntil(uiWait, func() bool { return len(read) != 0 })
		saved := <-read
		if saved.err != nil {
			t.Fatal(saved.err)
		}
		t.Cleanup(func() {
			written := make(chan error, 1)
			app.Post(func() { scope.WriteClipboardItems(saved.items, func(err error) { written <- err }) })
			app.WaitUntil(uiWait, func() bool { return len(written) != 0 })
			if err := <-written; err != nil {
				t.Error(err)
			}
		})
	}
	return app, scope
}

func TestGitPatchReviewsClipboardAndAppliesSelectedFiles(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "a.txt", "A before\n")
	writeSearchFixture(t, root, "b.txt", "B before\n")
	execGit(t, root, "add", "a.txt", "b.txt")
	execGit(t, root, "commit", "-qm", "Initial")
	writeSearchFixture(t, root, "a.txt", "A after\n")
	writeSearchFixture(t, root, "b.txt", "B after\n")

	app, _ := startPatchProject(t, root)
	app.ChooseMenu("Git", "Patch", "Create Patch…")
	app.WaitFor("id:git-patch.export-files >> role:treeitem a.txt", uiWait)
	app.Press("id:git-patch.destination-clipboard")
	app.Press("id:git-patch.create")
	app.WaitFor("id:notifications.balloon >> text:Patch copied to the clipboard", uiWait)
	execGit(t, root, "restore", "--", "a.txt", "b.txt")

	app.Resize(485, 490)
	app.ChooseMenu("Git", "Patch", "Apply Patch from Clipboard…")
	const dialog = "id:git-patch-dialog"
	const files = "id:git-patch.apply-files"
	const apply = "id:git-patch.apply"
	app.WaitFor(files+" >> role:treeitem b.txt", uiWait)
	app.WaitUntil(uiWait, func() bool { return app.Find("id:git-patch.count").Text == "2 files" })
	source := app.Find("id:git-patch.source").Bounds()
	repository := app.Find("id:git-patch.repository").Bounds()
	list, submit := app.Find(files).Bounds(), app.Find(apply).Bounds()
	if !(source.Origin.Y < repository.Origin.Y && repository.Origin.Y < list.Origin.Y &&
		submit.Origin.Y >= list.Origin.Y+list.Size.Height && submit.Origin.Y+submit.Size.Height <= 490) {
		t.Fatalf("narrow dialog bounds source %v, repository %v, list %v, Apply %v", source, repository, list, submit)
	}
	app.Press("id:git-patch.show-diff")
	app.WaitUntil(uiWait, func() bool { return len(app.Surfaces()) == 2 })
	preview := app.Surface("index:1")
	preview.WaitFor("text:Local Version", uiWait)
	preview.WaitFor("text:Patched Version", uiWait)
	preview.WaitFor("id:git-patch.preview >> text:A before", uiWait)
	preview.WaitFor("id:git-patch.preview >> text:A after", uiWait)
	preview.Press("id:git-patch-diff.next")
	preview.WaitFor("id:git-patch.preview >> text:B after", uiWait)
	preview.Press("id:git-patch-diff.close")
	app.WaitUntil(uiWait, func() bool { return len(app.Surfaces()) == 1 })
	diskEquals(t, filepath.Join(root, "a.txt"), "A before\n")
	diskEquals(t, filepath.Join(root, "b.txt"), "B before\n")

	app.Press("id:git-patch.include-all")
	app.WaitUntil(uiWait, func() bool { return app.Find(apply).Props.Disabled })
	app.Press(files + " >> role:checkbox Include a.txt")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:git-patch.count").Text == "1 of 2 selected" })
	app.Press(apply)
	app.WaitForGone(dialog, uiWait)
	diskEquals(t, filepath.Join(root, "a.txt"), "A after\n")
	diskEquals(t, filepath.Join(root, "b.txt"), "B before\n")
	if got := execGit(t, root, "diff", "--cached", "--name-only"); got != "" {
		t.Fatalf("apply changed the index: %q", got)
	}
}

func TestGitPatchExportsReverseCommitIncludingBinary(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	const original = "\x00old data\n"
	const changed = "\x00new data\n"
	writeSearchFixture(t, root, "data.bin", original)
	writeSearchFixture(t, root, "notes.txt", "before\n")
	execGit(t, root, "add", "data.bin", "notes.txt")
	execGit(t, root, "commit", "-qm", "Initial")
	writeSearchFixture(t, root, "data.bin", changed)
	writeSearchFixture(t, root, "notes.txt", "after\n")
	execGit(t, root, "commit", "-qam", "Change data and notes")

	app, cx := startPatchProject(t, root)
	app.ChooseMenu("Git", "Show Git Log")
	const row = "id:git-log-commits >> text:Change data and notes"
	app.WaitFor(row, uiWait)
	app.RightClick(row)
	chooseWorkbenchMenu(app, "Copy Revision Number")
	copied := make(chan string, 1)
	app.Post(func() { cx.ReadClipboard(func(text string) { copied <- text }) })
	app.WaitUntil(uiWait, func() bool { return len(copied) != 0 })
	if got, want := <-copied, strings.TrimSpace(execGit(t, root, "rev-parse", "HEAD")); got != want {
		t.Fatalf("copied revision = %q, want %q", got, want)
	}
	app.RightClick(row)
	chooseWorkbenchMenu(app, "Create Patch…")
	app.Press("id:git-patch.export-reverse")
	app.Press("id:git-patch.destination-clipboard")
	app.Press("id:git-patch.create")
	app.WaitFor("id:notifications.balloon >> text:Patch copied to the clipboard", uiWait)

	app.ChooseMenu("Git", "Patch", "Apply Patch from Clipboard…")
	app.WaitFor("id:git-patch.apply-files >> text:Binary file", uiWait)
	app.Press("id:git-patch.apply")
	app.WaitForGone("id:git-patch-dialog", uiWait)
	diskEquals(t, filepath.Join(root, "data.bin"), original)
	diskEquals(t, filepath.Join(root, "notes.txt"), "before\n")
	if got := execGit(t, root, "show", ":data.bin"); got != changed {
		t.Fatalf("reverse patch changed the index to %q", got)
	}
}

func TestGitPatchOpensConflictsAndPreservesIndex(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	padding := strings.Repeat("keep this line\n", 12)
	before := "B before\n" + padding
	writeSearchFixture(t, root, "a.txt", "base\n")
	writeSearchFixture(t, root, "b.txt", before)
	execGit(t, root, "add", "a.txt", "b.txt")
	execGit(t, root, "commit", "-qm", "Initial")
	execGit(t, root, "switch", "-qc", "patch")
	writeSearchFixture(t, root, "a.txt", "patched\n")
	writeSearchFixture(t, root, "b.txt", "B after\n"+padding)
	execGit(t, root, "commit", "-qam", "Patch changes")
	patch := execGit(t, root, "show", "--format=", "--binary", "--full-index", "HEAD")
	execGit(t, root, "switch", "-q", "main")
	writeSearchFixture(t, root, "a.txt", "current\n")
	execGit(t, root, "commit", "-qam", "Local change")
	staged := before + "keep this staged change\n"
	writeSearchFixture(t, root, "b.txt", staged)
	execGit(t, root, "add", "b.txt")

	app, cx := startPatchProject(t, root)
	app.Post(func() { cx.SetClipboard(patch) })
	app.Settle()
	app.ChooseMenu("Git", "Patch", "Apply Patch from Clipboard…")
	const warning = "id:git-patch.merge-warning"
	const conflict = "id:git-patch.apply-files >> role:checkbox Include a.txt"
	app.WaitFor(warning, uiWait)
	app.Press(conflict)
	app.WaitForGone(warning, uiWait)
	app.Press(conflict)
	app.WaitFor(warning, uiWait)
	app.Press("id:git-patch.show-diff")
	app.WaitUntil(uiWait, func() bool { return len(app.Surfaces()) == 2 })
	preview := app.Surface("index:1")
	preview.WaitFor("id:git-patch-diff.local >> text:current", uiWait)
	preview.WaitFor("id:git-patch-diff.base >> text:base", uiWait)
	preview.WaitFor("id:git-patch-diff.patched >> text:patched", uiWait)
	preview.Press("id:git-patch-diff.close")
	app.WaitUntil(uiWait, func() bool { return len(app.Surfaces()) == 1 })
	diskEquals(t, filepath.Join(root, "a.txt"), "current\n")
	app.Press("id:git-patch.apply")
	app.WaitFor("id:git-conflicts.files >> text:a.txt", uiWait)
	if got := execGit(t, root, "show", ":b.txt"); got != staged {
		t.Fatalf("three-way apply changed the staging of b.txt: %q", got)
	}
	diskEquals(t, filepath.Join(root, "b.txt"), strings.Replace(staged, "B before", "B after", 1))
	app.Press("id:git-conflicts.merge")
	app.WaitFor("id:git-merge.yours >> text:current", uiWait)
	app.WaitFor("id:git-merge.theirs >> text:patched", uiWait)
	app.Press("id:git-merge.accept-theirs")
	app.WaitForGone("id:git-merge", uiWait)
	if got := execGit(t, root, "show", ":a.txt"); got != "patched\n" {
		t.Fatalf("conflict resolution staged %q", got)
	}
}
