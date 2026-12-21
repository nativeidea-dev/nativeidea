package workbench

import (
	"strconv"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
)

func TestGitChangelistDragDropMoveReorderAndReopen(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	for _, name := range []string{"alpha.txt", "beta.txt", "gamma.txt", "delta.txt"} {
		writeSearchFixture(t, root, name, name+" before\n")
	}
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Initial")
	for _, name := range []string{"alpha.txt", "beta.txt", "gamma.txt", "delta.txt"} {
		writeSearchFixture(t, root, name, name+" after\n")
	}
	writeSearchFixture(t, root, "untracked.txt", "untracked\n")

	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	app.Key("mod+k")
	const tree = "id:commit-changes"
	row := func(label string) string { return tree + " >> role:treeitem " + label }
	rowY := func(label string) core.Points {
		t.Helper()
		return app.Find(row(label)).Bounds().Origin.Y
	}
	app.WaitFor(row("alpha.txt"), uiWait)
	app.WaitFor(row("delta.txt"), uiWait)
	app.WaitFor(row("untracked.txt"), uiWait)

	// Create a second changelist "Review" while keeping "Changes" active.
	app.Press("id:commit.view-options")
	chooseWorkbenchMenu(app, "New Changelist…")
	app.WaitFor("id:git-changelist.name", uiWait)
	app.Type("id:git-changelist.name", "Review")
	app.Press("id:git-changelist.apply")
	app.WaitForGone("id:git-changelist-dialog", uiWait)
	app.WaitFor(row("Review"), uiWait)

	// 1. Drag gamma.txt onto the empty "Review" changelist header.
	app.DragTo(row("gamma.txt"), row("Review"))
	app.WaitUntil(uiWait, func() bool {
		return rowY("gamma.txt") > rowY("Review") && rowY("gamma.txt") < rowY("Unversioned Files")
	})
	if !app.Find(row("gamma.txt")).Props.Selected {
		t.Fatal("gamma.txt did not remain selected after dragging to Review")
	}

	// 2. Drag alpha.txt onto the "Review" header -> appends after gamma.txt ([gamma.txt, alpha.txt]).
	app.DragTo(row("alpha.txt"), row("Review"))
	app.WaitUntil(uiWait, func() bool {
		return rowY("gamma.txt") > rowY("Review") && rowY("alpha.txt") > rowY("gamma.txt") && rowY("alpha.txt") < rowY("Unversioned Files")
	})

	// 3. Reorder within "Review": drag alpha.txt upward onto gamma.txt -> [alpha.txt, gamma.txt].
	app.DragTo(row("alpha.txt"), row("gamma.txt"))
	app.WaitUntil(uiWait, func() bool {
		return rowY("alpha.txt") > rowY("Review") && rowY("alpha.txt") < rowY("gamma.txt") && rowY("gamma.txt") < rowY("Unversioned Files")
	})

	// 4. Reorder within "Changes": drag delta.txt upward onto beta.txt -> [delta.txt, beta.txt].
	app.DragTo(row("delta.txt"), row("beta.txt"))
	app.WaitUntil(uiWait, func() bool {
		return rowY("delta.txt") > rowY("Changes") && rowY("delta.txt") < rowY("beta.txt") && rowY("beta.txt") < rowY("Review")
	})

	// 5. Edge cases: untracked files cannot be dragged into a changelist,
	// dropping onto Unversioned Files does nothing, and dropping onto own header keeps order.
	app.DragTo(row("untracked.txt"), row("Review"))
	app.Settle()
	if rowY("untracked.txt") <= rowY("Unversioned Files") {
		t.Fatal("untracked file moved out of Unversioned Files")
	}
	app.DragTo(row("beta.txt"), row("Unversioned Files"))
	app.Settle()
	if rowY("beta.txt") >= rowY("Review") {
		t.Fatal("tracked file dropped onto Unversioned Files changed changelist")
	}
	app.DragTo(row("beta.txt"), row("Changes"))
	app.Settle()
	if !(rowY("delta.txt") < rowY("beta.txt") && rowY("beta.txt") < rowY("Review")) {
		t.Fatal("dropping onto own changelist header altered file order")
	}

	// Select gamma.txt (by dragging gamma.txt above alpha.txt so Review becomes [gamma.txt, alpha.txt] with gamma.txt selected).
	app.DragTo(row("gamma.txt"), row("alpha.txt"))
	app.WaitUntil(uiWait, func() bool {
		return rowY("gamma.txt") > rowY("Review") && rowY("gamma.txt") < rowY("alpha.txt") && app.Find(row("gamma.txt")).Props.Selected
	})

	// 6. Close and reopen the project -> verify selection, order, and assignment persist.
	app.ChooseMenu("File", "Close Project")
	app.WaitFor("id:recent.search", uiWait)
	app.Press("label:" + strconv.Quote(root))
	app.WaitFor("id:git.head", uiWait)
	app.Key("mod+k")
	app.WaitFor(row("gamma.txt"), uiWait)
	app.WaitFor(row("Review"), uiWait)
	app.WaitUntil(uiWait, func() bool {
		changesY := rowY("Changes")
		reviewY := rowY("Review")
		unversionedY := rowY("Unversioned Files")
		return changesY < rowY("delta.txt") && rowY("delta.txt") < rowY("beta.txt") && rowY("beta.txt") < reviewY &&
			reviewY < rowY("gamma.txt") && rowY("gamma.txt") < rowY("alpha.txt") && rowY("alpha.txt") < unversionedY
	})
	if !app.Find(row("gamma.txt")).Props.Selected {
		t.Fatal("selected changelist row was not preserved across project reopen")
	}
}

func TestGitChangelistMultiFileDragAndDrop(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	for _, name := range []string{"a.txt", "b.txt", "c.txt"} {
		writeSearchFixture(t, root, name, name+" before\n")
	}
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Initial")
	for _, name := range []string{"a.txt", "b.txt", "c.txt"} {
		writeSearchFixture(t, root, name, name+" after\n")
	}

	app := startLocalProject(t, root)
	app.WaitFor("id:git.head", uiWait)
	app.Key("mod+k")
	const tree = "id:commit-changes"
	row := func(label string) string { return tree + " >> role:treeitem " + label }
	rowY := func(label string) core.Points {
		t.Helper()
		return app.Find(row(label)).Bounds().Origin.Y
	}
	app.WaitFor(row("c.txt"), uiWait)

	app.Press("id:commit.view-options")
	chooseWorkbenchMenu(app, "New Changelist…")
	app.WaitFor("id:git-changelist.name", uiWait)
	app.Type("id:git-changelist.name", "Batch")
	app.Press("id:git-changelist.apply")
	app.WaitForGone("id:git-changelist-dialog", uiWait)
	app.WaitFor(row("Batch"), uiWait)

	// Select a.txt, then Cmd+click c.txt to multi-select [a.txt, c.txt].
	app.Press(row("a.txt"))
	app.MouseDownWith(row("c.txt"), core.MouseButtonLeft, core.Modifiers{Platform: true})
	app.MouseUpWith(row("c.txt"), core.MouseButtonLeft, core.Modifiers{Platform: true})

	// Drag c.txt onto "Batch" header -> moves both a.txt and c.txt together.
	app.DragTo(row("c.txt"), row("Batch"))
	app.WaitUntil(uiWait, func() bool {
		changesY, batchY := rowY("Changes"), rowY("Batch")
		return changesY < rowY("b.txt") && rowY("b.txt") < batchY &&
			batchY < rowY("a.txt") && rowY("a.txt") < rowY("c.txt")
	})

	// Close and reopen -> verify both files stay in Batch in exact order.
	app.ChooseMenu("File", "Close Project")
	app.WaitFor("id:recent.search", uiWait)
	app.Press("label:" + strconv.Quote(root))
	app.WaitFor("id:git.head", uiWait)
	app.Key("mod+k")
	app.WaitFor(row("Batch"), uiWait)
	app.WaitUntil(uiWait, func() bool {
		changesY, batchY := rowY("Changes"), rowY("Batch")
		return changesY < rowY("b.txt") && rowY("b.txt") < batchY &&
			batchY < rowY("a.txt") && rowY("a.txt") < rowY("c.txt")
	})
}
