package workbench

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func TestGitLogContextualGitHubTabs(t *testing.T) {
	// 1. Non-GitHub repository (local + generic internal HTTP remote) hides GitHub tabs
	nonGHRoot := t.TempDir()
	initGitFixture(t, nonGHRoot)
	writeSearchFixture(t, nonGHRoot, "readme.txt", "local\n")
	execGit(t, nonGHRoot, "add", ".")
	execGit(t, nonGHRoot, "commit", "-qm", "Initial local commit")
	execGit(t, nonGHRoot, "remote", "add", "origin", "http://192.168.50.10/team/sample.git")

	app := startLocalProject(t, nonGHRoot)
	app.WaitFor("id:git.head", uiWait)
	app.Press("id:git.toggle")
	app.WaitFor("id:git-log.tab", uiWait)
	app.WaitFor("id:git-tool-window >> role:tab Console", uiWait)
	app.WaitFor("id:git-tool-window >> role:tab Worktrees", uiWait)
	if app.Exists("id:git-pr.tab") {
		t.Fatal("Pull Requests tab should be hidden on non-GitHub repositories")
	}
	if app.Exists("id:git-issues.tab") {
		t.Fatal("GitHub Issues tab should be hidden on non-GitHub repositories")
	}
	if app.Exists("id:git-actions.tab") {
		t.Fatal("GitHub Actions tab should be hidden on non-GitHub repositories")
	}

	// 2. GitHub repository shows Pull Requests, GitHub Issues, and GitHub Actions tabs
	ghRoot := t.TempDir()
	initGitFixture(t, ghRoot)
	writeSearchFixture(t, ghRoot, "readme.txt", "github\n")
	execGit(t, ghRoot, "add", ".")
	execGit(t, ghRoot, "commit", "-qm", "Initial GitHub commit")
	execGit(t, ghRoot, "remote", "add", "origin", "https://github.com/acme/sample.git")

	ghApp := startLocalProject(t, ghRoot)
	ghApp.WaitFor("id:git.head", uiWait)
	ghApp.Press("id:git.toggle")
	ghApp.WaitFor("id:git-log.tab", uiWait)
	ghApp.WaitFor("id:git-pr.tab", uiWait)
	ghApp.WaitFor("id:git-issues.tab", uiWait)
	ghApp.WaitFor("id:git-actions.tab", uiWait)
}

func TestGitLogRemoteBranchGroupingSingleRowToolbarAndNonOverlappingColumns(t *testing.T) {
	bare := t.TempDir()
	execGit(t, bare, "init", "--bare", "-b", "main")

	seed := t.TempDir()
	initGitFixture(t, seed)
	writeSearchFixture(t, seed, "shared.txt", "base\n")
	execGit(t, seed, "add", ".")
	execGit(t, seed, "commit", "-qm", "Initial base")
	execGit(t, seed, "remote", "add", "origin", bare)
	execGit(t, seed, "push", "-q", "origin", "main")

	root := t.TempDir()
	execGit(t, root, "clone", "-q", bare, root)
	execGit(t, root, "config", "user.name", "Local Dev")
	execGit(t, root, "config", "user.email", "local@example.com")

	// Create remote-only branch and an upstream commit on origin/main (incoming ↓1 for local main)
	peer := t.TempDir()
	execGit(t, peer, "clone", "-q", bare, peer)
	execGit(t, peer, "config", "user.name", "Remote Dev")
	execGit(t, peer, "config", "user.email", "remote@example.com")
	execGit(t, peer, "switch", "-qc", "feature-alpha")
	writeSearchFixture(t, peer, "alpha.txt", "alpha\n")
	execGit(t, peer, "add", ".")
	execGit(t, peer, "commit", "-qm", "Remote alpha work")
	execGit(t, peer, "push", "-q", "origin", "feature-alpha")
	execGit(t, peer, "switch", "-q", "main")
	writeSearchFixture(t, peer, "incoming.txt", "incoming\n")
	execGit(t, peer, "add", ".")
	execGit(t, peer, "commit", "-qm", "Incoming upstream commit")
	execGit(t, peer, "push", "-q", "origin", "main")

	// Fetch in local repo so origin/main is 1 commit ahead of local main, and create active work branch
	execGit(t, root, "fetch", "-q", "origin")
	execGit(t, root, "switch", "-qc", "work-branch")
	writeSearchFixture(t, root, "work.txt", "work\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Very long commit subject intended to verify ref pill clipping and non-overlapping author column")
	execGit(t, root, "branch", "extra-ref-one")
	execGit(t, root, "branch", "extra-ref-two")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1280, 760))

	app.WaitFor("id:git.head", uiWait)
	app.Press("id:git.toggle")

	// 1. Remote branches grouped under collapsible "origin" folder without "origin/" prefix
	app.WaitFor(`id:git-log.branches >> role:treeitem "origin"`, uiWait)
	app.WaitFor(`id:git-log.branches >> role:treeitem "feature-alpha"`, uiWait)
	if app.Exists(`id:git-log.branches >> role:treeitem "origin/feature-alpha"`) {
		t.Fatal("remote branch should be grouped under origin folder without flat origin/ prefix")
	}
	// Active local branch displays subtle Current tag and behind branch shows ↓1
	app.WaitFor(`id:git-log.branches >> text:"Current"`, uiWait)
	app.WaitFor(`id:git-log.branches >> text:"↓1"`, uiWait)

	// Collapse/expand branch tree hides and restores remote child under origin
	app.Press("id:git-log.collapse-branches")
	app.WaitForGone(`id:git-log.branches >> role:treeitem "feature-alpha"`, uiWait)
	app.Press("id:git-log.expand-branches")
	app.WaitFor(`id:git-log.branches >> role:treeitem "feature-alpha"`, uiWait)

	// 2. Single-row compact toolbar: inline .* and Cc sit inside search box, all controls share one row
	app.WaitFor("id:git-log.filter-bar", uiWait)
	searchBox := app.Find("id:git-log.search-box").Bounds()
	regexBounds := app.Find("id:git-log.regex").Bounds()
	caseBounds := app.Find("id:git-log.match-case").Bounds()
	if regexBounds.Origin.X < searchBox.Origin.X || regexBounds.Origin.X+regexBounds.Size.Width > searchBox.Origin.X+searchBox.Size.Width+1 {
		t.Fatalf("regex toggle %v is not inside search box %v", regexBounds, searchBox)
	}
	if caseBounds.Origin.X < searchBox.Origin.X || caseBounds.Origin.X+caseBounds.Size.Width > searchBox.Origin.X+searchBox.Size.Width+1 {
		t.Fatalf("match-case toggle %v is not inside search box %v", caseBounds, searchBox)
	}
	toolbarIDs := []string{
		"id:git-log.search-box",
		"id:git-log.filter-branch",
		"id:git-log.filter-user",
		"id:git-log.filter-date",
		"id:git-log.filter-paths",
		"id:git-log.bookmarks",
		"id:git-log.refresh",
		"id:git-log.graph-options",
		"id:git-log.view-options",
		"id:git-log.go-to-ref",
	}
	baseY := searchBox.Origin.Y
	for _, id := range toolbarIDs {
		b := app.Find(id).Bounds()
		if dy := b.Origin.Y - baseY; dy < -6 || dy > 6 {
			t.Fatalf("toolbar control %s wrapped onto another row: y=%.1f vs baseY=%.1f", id, b.Origin.Y, baseY)
		}
	}

	// 3. Headers & Hash hidden by default, Load More button eliminated, compact ~22px row height, zero ref/author collision
	const longRow = `id:git-log-commits >> role:option "Very long commit subject intended to verify ref pill clipping and non-overlapping author column"`
	app.WaitFor(longRow, uiWait)
	if app.Exists("id:git-log.headers") {
		t.Fatal("table column header row should be hidden by default")
	}
	if app.Exists(longRow + " >> id:git-log.hash") {
		t.Fatal("Hash column should be hidden by default")
	}
	if app.Exists("id:git-log.load-more") {
		t.Fatal("clunky Load More button should not exist")
	}
	rowBounds := app.Find(longRow).Bounds()
	if rowBounds.Size.Height > 24.5 {
		t.Fatalf("commit row height = %.1f, want compact <= 24px", rowBounds.Size.Height)
	}
	subjectCell := app.Find(longRow + " >> id:git-log.subject-cell").Bounds()
	authorCell := app.Find(longRow + " >> id:git-log.author").Bounds()
	if subjectCell.Origin.X+subjectCell.Size.Width > authorCell.Origin.X+0.5 {
		t.Fatalf("subject/ref cell (%v) overlaps author column (%v)", subjectCell, authorCell)
	}
}

func TestGitLogMergeStylingCompactDetailsAndCompactMiddlePackages(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "conflict.txt", "base\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Base commit")

	// Deep single-child directory chain for Compact Middle Packages
	writeSearchFixture(t, root, "src/main/java/com/acme/service/OrderService.java", "class OrderService {}\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Add OrderService")

	// Branch + clean merge commit
	execGit(t, root, "switch", "-qc", "feature-clean")
	writeSearchFixture(t, root, "docs/specs/feature/guide.md", "guide\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Add feature guide")

	execGit(t, root, "switch", "-q", "main")
	writeSearchFixture(t, root, "main.txt", "main work\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Main update")
	execGit(t, root, "merge", "--no-ff", "-m", "Clean merge feature-clean into main", "feature-clean")
	cleanMergeHash := strings.TrimSpace(execGit(t, root, "rev-parse", "HEAD"))
	cleanParents := strings.Fields(execGit(t, root, "show", "--no-patch", "--format=%P", cleanMergeHash))

	// Conflict-resolution merge commit
	execGit(t, root, "switch", "-qc", "feature-conflict")
	writeSearchFixture(t, root, "conflict.txt", "side line\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Side conflict edit")
	execGit(t, root, "switch", "-q", "main")
	writeSearchFixture(t, root, "conflict.txt", "main line\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Main conflict edit")
	mergeCmd := exec.Command("git", "merge", "--no-ff", "feature-conflict")
	mergeCmd.Dir = root
	_ = mergeCmd.Run()
	writeSearchFixture(t, root, "conflict.txt", "merged line\n")
	execGit(t, root, "add", "conflict.txt")
	execGit(t, root, "commit", "-qm", "Resolve merge conflict")
	conflictMergeHash := strings.TrimSpace(execGit(t, root, "rev-parse", "HEAD"))
	conflictParents := strings.Fields(execGit(t, root, "show", "--no-patch", "--format=%P", conflictMergeHash))

	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w := newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1280, 760))

	app.WaitFor("id:git.head", uiWait)
	app.ChooseMenu("Git", "Show Git Log")

	const commits = "id:git-log-commits"
	const regularRow = commits + ` >> role:option "Add OrderService"`
	const cleanMergeRow = commits + ` >> role:option "Clean merge feature-clean into main"`
	const conflictMergeRow = commits + ` >> role:option "Resolve merge conflict"`
	app.WaitFor(regularRow, uiWait)
	app.WaitFor(cleanMergeRow, uiWait)
	app.WaitFor(conflictMergeRow, uiWait)

	// 1. Merge commits use muted secondary text color distinct from regular commits
	regularColor := app.Find(regularRow + " >> id:git-log.subject").TextStyle.Color
	mergeColor := app.Find(cleanMergeRow + " >> id:git-log.subject").TextStyle.Color
	if regularColor == mergeColor {
		t.Fatalf("merge commit text color (%v) should be muted and distinct from regular commit color (%v)", mergeColor, regularColor)
	}

	// 2. Compact Middle Packages collapses src/main/java/com/acme/service onto ONE tree node by default
	app.Press(regularRow)
	app.WaitFor(`id:git-log-files >> role:treeitem "src/main/java/com/acme/service"`, uiWait)
	app.WaitFor(`id:git-log-files >> text:"OrderService.java"`, uiWait)
	if app.Exists(`id:git-log-files >> role:treeitem "main"`) {
		t.Fatal("single-child directory chain should be compacted into one node by default")
	}

	// Toggling Compact Middle Packages off expands individual folders
	app.Press("id:git-log.view-options")
	chooseWorkbenchMenu(app, "Compact Middle Packages")
	app.WaitFor(`id:git-log-files >> role:treeitem "src"`, uiWait)
	app.WaitFor(`id:git-log-files >> role:treeitem "main"`, uiWait)
	app.Press("id:git-log.view-options")
	chooseWorkbenchMenu(app, "Compact Middle Packages")
	app.WaitFor(`id:git-log-files >> role:treeitem "src/main/java/com/acme/service"`, uiWait)

	// 3. Clean merge commit shows 0 files under default combined diff (--cc)
	app.Press(cleanMergeRow)
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:git-log-files.summary") && app.Find("id:git-log-files.summary").Text == "0 files"
	})
	if app.Exists(`id:git-log-files >> text:"guide.md"`) {
		t.Fatal("clean merge commit should not list merged-branch files under combined diff")
	}

	// Toggling Show Changes from First Parent reveals the merged branch's file
	app.Press("id:git-log.view-options")
	chooseWorkbenchMenu(app, "Show Changes from First Parent")
	app.WaitFor(`id:git-log-files >> text:"guide.md"`, uiWait)
	app.Press("id:git-log.view-options")
	chooseWorkbenchMenu(app, "Show Changes from First Parent")
	app.WaitForGone(`id:git-log-files >> text:"guide.md"`, uiWait)

	// 4. Conflict-resolution merge commit shows ONLY conflict.txt and compact IntelliJ details layout
	app.Press(conflictMergeRow)
	app.WaitFor(`id:git-log-files >> text:"conflict.txt"`, uiWait)
	app.WaitFor("id:git-log.meta-hash >> text:"+conflictMergeHash[:8], uiWait)
	app.Press("id:git-log.meta-hash")
	if got := app.Clipboard; got != conflictMergeHash {
		t.Fatalf("clicking short hash copied %q, want %q", got, conflictMergeHash)
	}
	if got := app.Find("id:git-log.meta-date").Text; !strings.HasPrefix(got, "on ") {
		t.Fatalf("compact meta date = %q, want prefix 'on '", got)
	}
	if got := app.Find("id:git-log.meta-parents-label").Text; got != "Merged from" {
		t.Fatalf("merge parents label = %q, want 'Merged from'", got)
	}
	app.WaitFor("id:git-log.parent."+conflictParents[0][:7], uiWait)
	app.WaitFor("id:git-log.parent."+conflictParents[1][:7], uiWait)
	// Compact inline ref pills show HEAD and main
	app.WaitFor(`id:git-log.meta-refs >> text:"HEAD"`, uiWait)
	app.WaitFor(`id:git-log.meta-refs >> text:"main"`, uiWait)

	// Also verify clicking parent link jumps cleanly
	app.Press(cleanMergeRow)
	app.WaitFor("id:git-log.parent."+cleanParents[0][:7], uiWait)
	app.Press("id:git-log.parent." + cleanParents[0][:7])
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:git-log-message") && strings.Contains(app.Find("id:git-log-message").Text, "Main update")
	})
}

func TestCompactGitChangeFoldersAndRemoteTreeGrouping(t *testing.T) {
	raw := organizeGitChangeFolders("logfiles", []base.TreeItem{
		{ID: "src/main/java/com/acme/A.java", Label: "src/main/java/com/acme/A.java"},
		{ID: "src/main/java/com/acme/B.java", Label: "src/main/java/com/acme/B.java"},
		{ID: "docs/index.md", Label: "docs/index.md"},
		{ID: "docs/sub/deep/spec.md", Label: "docs/sub/deep/spec.md"},
	})
	compacted := compactGitChangeFolders(raw)
	if len(compacted) != 2 {
		t.Fatalf("compacted root count = %d, want 2", len(compacted))
	}
	if compacted[0].Label != "src/main/java/com/acme" || len(compacted[0].Children) != 2 {
		t.Fatalf("compacted[0] = %+v, want label 'src/main/java/com/acme' with 2 children", compacted[0])
	}
	if compacted[1].Label != "docs" || len(compacted[1].Children) != 2 {
		t.Fatalf("compacted[1] = %+v, want label 'docs' with 2 children", compacted[1])
	}
	if compacted[1].Children[1].Label != "sub/deep" {
		t.Fatalf("compacted nested folder = %q, want 'sub/deep'", compacted[1].Children[1].Label)
	}

	remoteTree := buildGitLogRemoteTreeItems([]workspace.GitRef{
		{Name: "upstream/dev", FullName: "refs/remotes/upstream/dev", Kind: workspace.GitRemoteBranch},
		{Name: "origin/zeta", FullName: "refs/remotes/origin/zeta", Kind: workspace.GitRemoteBranch},
		{Name: "origin/main", FullName: "refs/remotes/origin/main", Kind: workspace.GitRemoteBranch},
		{Name: "origin/alpha", FullName: "refs/remotes/origin/alpha", Kind: workspace.GitRemoteBranch},
	}, "", isDefaultFavoriteGitRef)
	if len(remoteTree.Children) != 2 {
		t.Fatalf("remote folders = %d, want 2 (origin, upstream)", len(remoteTree.Children))
	}
	if remoteTree.Children[0].Label != "origin" || remoteTree.Children[1].Label != "upstream" {
		t.Fatalf("remote folder order = [%s, %s], want [origin, upstream]", remoteTree.Children[0].Label, remoteTree.Children[1].Label)
	}
	originChildren := remoteTree.Children[0].Children
	if len(originChildren) != 3 || originChildren[0].Label != "main" || originChildren[1].Label != "alpha" || originChildren[2].Label != "zeta" {
		t.Fatalf("origin children = %+v, want [main, alpha, zeta] (favorite first, then alpha)", originChildren)
	}
}
