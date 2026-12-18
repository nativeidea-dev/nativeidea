package workbench

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func assertWithinBounds(t *testing.T, name string, child, container core.Bounds) {
	t.Helper()
	const eps = 1.5
	if child.Size.Width <= 0 || child.Size.Height <= 0 {
		t.Fatalf("%s has non-positive bounds %v", name, child)
	}
	if child.Origin.X < container.Origin.X-eps || child.Origin.Y < container.Origin.Y-eps ||
		child.Origin.X+child.Size.Width > container.Origin.X+container.Size.Width+eps ||
		child.Origin.Y+child.Size.Height > container.Origin.Y+container.Size.Height+eps {
		t.Fatalf("%s bounds %v overflow container %v", name, child, container)
	}
}

func assertVerticalOrder(t *testing.T, names []string, boxes []core.Bounds) {
	t.Helper()
	for i := 1; i < len(boxes); i++ {
		prev, cur := boxes[i-1], boxes[i]
		if cur.Origin.Y < prev.Origin.Y+prev.Size.Height-1 {
			t.Fatalf("vertical order violation: %s (%v) overlaps or precedes %s (%v)", names[i], cur, names[i-1], prev)
		}
	}
}

func assertHorizontalOrder(t *testing.T, names []string, boxes []core.Bounds) {
	t.Helper()
	for i := 1; i < len(boxes); i++ {
		prev, cur := boxes[i-1], boxes[i]
		if cur.Origin.X < prev.Origin.X+prev.Size.Width-1 {
			t.Fatalf("horizontal order violation: %s (%v) overlaps or precedes %s (%v)", names[i], cur, names[i-1], prev)
		}
	}
}

func hasNonEmptyIconDescendant(node *nsgotest.View) bool {
	if node == nil {
		return false
	}
	if node.Kind == nsgotest.KindCanvas || node.Kind == nsgotest.KindImage || node.Props.Role == core.RoleImage {
		return node.Bounds().Size.Width > 0 && node.Bounds().Size.Height > 0
	}
	for _, child := range node.Children {
		if hasNonEmptyIconDescendant(child) {
			return true
		}
	}
	return false
}

func TestGitDialogsLayoutFieldOrderHeadersAndGlyphs(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, ".gitignore", "subrepo/\n")
	writeSearchFixture(t, root, "app.txt", "base\n")
	writeSearchFixture(t, root, "notes.txt", "notes base\n")
	execGit(t, root, "add", ".gitignore", "app.txt", "notes.txt")
	execGit(t, root, "commit", "-qm", "Initial root")
	execGit(t, root, "branch", "already-merged")
	execGit(t, root, "tag", "v1-base")
	execGit(t, root, "switch", "-qc", "feature/merge-check")
	writeSearchFixture(t, root, "feature.txt", "feature\n")
	execGit(t, root, "add", "feature.txt")
	execGit(t, root, "commit", "-qm", "Feature commit")
	execGit(t, root, "switch", "-q", "main")
	writeSearchFixture(t, root, "app.txt", "modified for patch\n")
	writeSearchFixture(t, root, "notes.txt", "notes modified\n")

	sub := filepath.Join(root, "subrepo")
	if err := os.MkdirAll(sub, 0700); err != nil {
		t.Fatal(err)
	}
	initGitFixture(t, sub)
	writeSearchFixture(t, sub, "sub.txt", "sub base\n")
	execGit(t, sub, "add", "sub.txt")
	execGit(t, sub, "commit", "-qm", "Initial sub")

	app, _ := startPatchProject(t, root)
	app.Resize(1200, 760)
	app.Settle()

	windowBox := core.Bounds{Size: core.Size{Width: 1200, Height: 760}}

	// 1. Merge dialog: field order, warning glyph, options chips, commit message, footer alignment and zero clipping.
	app.ChooseMenu("Git", "Merge…")
	const mergeDlg = "id:git-merge-dialog"
	app.WaitFor("id:git-merge.repository", uiWait)
	app.WaitFor("id:git-merge.already-merged", uiWait)
	if !hasNonEmptyIconDescendant(app.Find("id:git-merge.already-merged")) {
		t.Fatal("Merge already-merged status row is missing warning glyph")
	}
	if !hasNonEmptyIconDescendant(app.Find("id:git-merge.options")) {
		t.Fatal("Merge Modify options button is missing chevron glyph")
	}
	app.Press("id:git-merge.options")
	chooseWorkbenchMenu(app, "--no-ff")
	app.Press("id:git-merge.options")
	chooseWorkbenchMenu(app, "-m (commit message)")
	app.WaitFor("id:git-merge.flags", uiWait)
	app.WaitFor("id:git-merge.message-section", uiWait)

	mergeBox := app.Find(mergeDlg).Bounds()
	assertWithinBounds(t, "merge dialog", mergeBox, windowBox)
	mergeSections := []string{"repository", "command-row", "already-merged", "flags", "message-section", "footer"}
	mergeBoxes := []core.Bounds{
		app.Find("id:git-merge.repository").Bounds(),
		app.Find("id:git-merge.command-row").Bounds(),
		app.Find("id:git-merge.already-merged").Bounds(),
		app.Find("id:git-merge.flags").Bounds(),
		app.Find("id:git-merge.message-section").Bounds(),
		app.Find("id:git-merge.footer").Bounds(),
	}
	for i, box := range mergeBoxes {
		assertWithinBounds(t, "merge."+mergeSections[i], box, mergeBox)
	}
	assertVerticalOrder(t, mergeSections, mergeBoxes)
	assertHorizontalOrder(t, []string{"git merge", "branch select"}, []core.Bounds{
		app.Find(mergeDlg + " >> text:git merge").Bounds(),
		app.Find("id:git-merge.branch").Bounds(),
	})
	assertHorizontalOrder(t, []string{"options", "cancel", "apply"}, []core.Bounds{
		app.Find("id:git-merge.options").Bounds(),
		app.Find("id:git-merge.cancel").Bounds(),
		app.Find("id:git-merge.apply").Bounds(),
	})
	app.Press("id:git-merge.cancel")
	app.WaitForGone(mergeDlg, uiWait)

	// 2. Rebase dialog: field order, --onto & branch rows, top-aligned command verb during error, glyphs, zero clipping.
	app.ChooseMenu("Git", "Rebase…")
	const rebaseDlg = "id:git-rebase-dialog"
	app.WaitFor("id:git-rebase.repository", uiWait)
	app.WaitFor("id:git-rebase.upstream", uiWait)
	app.Press("id:git-rebase.options")
	chooseWorkbenchMenu(app, "Switch to branch")
	app.Press("id:git-rebase.options")
	chooseWorkbenchMenu(app, "--onto")
	app.Press("id:git-rebase.options")
	chooseWorkbenchMenu(app, "--rebase-merges")
	app.WaitFor("id:git-rebase.onto", uiWait)
	app.WaitFor("id:git-rebase.branch", uiWait)
	app.WaitFor("id:git-rebase.old-base", uiWait)
	app.WaitFor("id:git-rebase.flags", uiWait)

	// Verify command verb stays aligned with input top even when missing-commit status renders below input.
	app.Type("id:git-rebase.onto", "nonexistent-ref")
	app.WaitFor(rebaseDlg+" >> text:Commit ‘nonexistent-ref’ was not found.", uiWait)
	verbBox := app.Find(rebaseDlg + " >> text:git rebase").Bounds()
	ontoInputBox := app.Find("id:git-rebase.onto").Bounds()
	if verbBox.Origin.Y < ontoInputBox.Origin.Y || verbBox.Origin.Y > ontoInputBox.Origin.Y+ontoInputBox.Size.Height {
		t.Fatalf("rebase verb %v drifted out of alignment with onto input %v", verbBox, ontoInputBox)
	}
	if !hasNonEmptyIconDescendant(app.Find("id:git-rebase.onto.choose")) || !hasNonEmptyIconDescendant(app.Find("id:git-rebase.old-base.choose")) {
		t.Fatal("Rebase revision chooser buttons are missing chevron glyphs")
	}
	if !hasNonEmptyIconDescendant(app.Find("id:git-rebase.options")) {
		t.Fatal("Rebase Modify options button is missing chevron glyph")
	}

	rebaseBox := app.Find(rebaseDlg).Bounds()
	assertWithinBounds(t, "rebase dialog", rebaseBox, windowBox)
	rebaseSections := []string{"repository", "command-row", "branch", "old-base", "flags", "footer"}
	rebaseBoxes := []core.Bounds{
		app.Find("id:git-rebase.repository").Bounds(),
		app.Find("id:git-rebase.command-row").Bounds(),
		app.Find("id:git-rebase.branch").Bounds(),
		app.Find("id:git-rebase.old-base").Bounds(),
		app.Find("id:git-rebase.flags").Bounds(),
		app.Find("id:git-rebase.footer").Bounds(),
	}
	for i, box := range rebaseBoxes {
		assertWithinBounds(t, "rebase."+rebaseSections[i], box, rebaseBox)
	}
	assertVerticalOrder(t, rebaseSections, rebaseBoxes)
	assertHorizontalOrder(t, []string{"git rebase", "--onto", "onto input", "onto chooser"}, []core.Bounds{
		verbBox,
		app.Find(rebaseDlg + " >> text:--onto").Bounds(),
		ontoInputBox,
		app.Find("id:git-rebase.onto.choose").Bounds(),
	})
	assertHorizontalOrder(t, []string{"options", "cancel", "apply"}, []core.Bounds{
		app.Find("id:git-rebase.options").Bounds(),
		app.Find("id:git-rebase.cancel").Bounds(),
		app.Find("id:git-rebase.apply").Bounds(),
	})
	app.Press("id:git-rebase.cancel")
	app.WaitForGone(rebaseDlg, uiWait)

	// 3. Patch menu (including Copy as Patch to Clipboard), Create Patch list header/order/glyphs, and Apply Patch header/order/glyphs.
	app.ChooseMenu("Git", "Patch", "Create Patch…")
	const patchDlg = "id:git-patch-dialog"
	app.WaitFor("id:git-patch.export-header", uiWait)
	app.WaitFor("id:git-patch.export-files >> role:treeitem app.txt", uiWait)

	exportBox := app.Find(patchDlg).Bounds()
	assertWithinBounds(t, "create patch dialog", exportBox, windowBox)
	assertHorizontalOrder(t, []string{"export-include-all", "export-header-label", "export-count"}, []core.Bounds{
		app.Find("id:git-patch.export-include-all").Bounds(),
		app.Find("id:git-patch.export-header >> role:header").Bounds(),
		app.Find("id:git-patch.export-count").Bounds(),
	})
	if !hasNonEmptyIconDescendant(app.Find("id:git-patch.base.browse")) {
		t.Fatal("Create Patch base directory browse button is missing folder glyph")
	}
	assertVerticalOrder(t, []string{"export-header", "export-files", "base", "dest-file", "dest-clipboard", "encoding", "reverse", "create"}, []core.Bounds{
		app.Find("id:git-patch.export-header").Bounds(),
		app.Find("id:git-patch.export-files").Bounds(),
		app.Find("id:git-patch.base").Bounds(),
		app.Find("id:git-patch.destination-file").Bounds(),
		app.Find("id:git-patch.destination-clipboard").Bounds(),
		app.Find("id:git-patch.export-encoding").Bounds(),
		app.Find("id:git-patch.export-reverse").Bounds(),
		app.Find("id:git-patch.create").Bounds(),
	})
	app.Press("id:git-patch.destination-clipboard")
	app.Press("id:git-patch.create")
	app.WaitForGone(patchDlg, uiWait)
	app.WaitFor("id:notifications.balloon >> text:Patch copied to the clipboard", uiWait)
	app.Press("id:notifications.dismiss")
	app.WaitForGone("id:notifications.balloon", uiWait)

	// Also exercise the Git › Patch › Copy as Patch to Clipboard menu item directly.
	chooseActionByID(t, app, gitCopyPatchID)
	app.WaitFor("id:notifications.balloon >> text:Patch copied to the clipboard", uiWait)

	execGit(t, root, "restore", "--", "app.txt", "notes.txt")
	app.ChooseMenu("Git", "Patch", "Apply Patch from Clipboard…")
	app.WaitFor("id:git-patch.apply-header", uiWait)
	app.WaitFor("id:git-patch.apply-files >> role:treeitem app.txt", uiWait)

	applyBox := app.Find(patchDlg).Bounds()
	assertWithinBounds(t, "apply patch dialog", applyBox, windowBox)
	if !hasNonEmptyIconDescendant(app.Find("id:git-patch.show-diff")) {
		t.Fatal("Apply Patch header Show Diff button is missing diff glyph")
	}
	if !hasNonEmptyIconDescendant(app.Find("id:git-patch.path-options")) {
		t.Fatal("Apply Patch header Change Paths button is missing folder glyph")
	}
	assertHorizontalOrder(t, []string{"include-all", "header-label", "show-diff", "path-options", "count"}, []core.Bounds{
		app.Find("id:git-patch.include-all").Bounds(),
		app.Find("id:git-patch.apply-header >> role:header").Bounds(),
		app.Find("id:git-patch.show-diff").Bounds(),
		app.Find("id:git-patch.path-options").Bounds(),
		app.Find("id:git-patch.count").Bounds(),
	})
	assertVerticalOrder(t, []string{"source", "repository", "apply-header", "apply-files", "apply-button"}, []core.Bounds{
		app.Find("id:git-patch.source").Bounds(),
		app.Find("id:git-patch.repository").Bounds(),
		app.Find("id:git-patch.apply-header").Bounds(),
		app.Find("id:git-patch.apply-files").Bounds(),
		app.Find("id:git-patch.apply").Bounds(),
	})
	app.Press("id:git-patch.cancel")
	app.WaitForGone(patchDlg, uiWait)
}
