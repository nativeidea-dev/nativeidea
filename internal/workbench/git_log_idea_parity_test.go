package workbench

import (
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/commitgraph"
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

	// 3. Self-hosted GitHub Enterprise remote reactively enables tabs and populates PR, Issues, and Actions targets
	gheRoot := t.TempDir()
	initGitFixture(t, gheRoot)
	writeSearchFixture(t, gheRoot, "readme.txt", "enterprise\n")
	execGit(t, gheRoot, "add", ".")
	execGit(t, gheRoot, "commit", "-qm", "Initial GHE commit")
	execGit(t, gheRoot, "remote", "add", "origin", "https://git.corp.example/acme/enterprise.git")

	var gheWB *workbench
	gheApp := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name()+"-ghe", 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		gheWB = newWorkbench(cx)
		openTrustedFixture(t, gheWB, gheRoot)
		return gheWB.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1200, 720))

	gheApp.WaitFor("id:git.head", uiWait)
	gheApp.Press("id:git.toggle")
	gheApp.WaitFor("id:git-log.tab", uiWait)
	if gheApp.Exists("id:git-pr.tab") {
		t.Fatal("Pull Requests tab should be hidden before enterprise host is configured")
	}
	gheApp.Post(func() {
		_ = gheWB.githubReviewPreferences.Set(githubReviewPreferences{
			Accounts: []githubEnterpriseAccount{{Host: "git.corp.example", Login: "corpuser"}},
		})
	})
	gheApp.WaitFor("id:git-pr.tab", uiWait)
	gheApp.WaitFor("id:git-issues.tab", uiWait)
	gheApp.WaitFor("id:git-actions.tab", uiWait)

	gheApp.Press("id:git-pr.tab")
	gheApp.WaitUntil(uiWait, func() bool {
		tree := gheWB.project.Get()
		if tree == nil || tree.git.pullRequests == nil {
			return false
		}
		for _, target := range tree.git.pullRequests.targets.Get() {
			if target.Repo.Host == "git.corp.example" && target.Repo.FullName() == "acme/enterprise" {
				return true
			}
		}
		return false
	})

	gheApp.Press("id:git-issues.tab")
	gheApp.WaitUntil(uiWait, func() bool {
		tree := gheWB.project.Get()
		if tree == nil || tree.git.issues == nil {
			return false
		}
		for _, target := range tree.git.issues.targets.Get() {
			if target.Repo.Host == "git.corp.example" && target.Repo.FullName() == "acme/enterprise" {
				return true
			}
		}
		return false
	})

	gheApp.Press("id:git-actions.tab")
	gheApp.WaitUntil(uiWait, func() bool {
		tree := gheWB.project.Get()
		if tree == nil || tree.git.actions == nil {
			return false
		}
		for _, target := range tree.git.actions.targets.Get() {
			if target.Repo.Host == "git.corp.example" && target.Repo.FullName() == "acme/enterprise" {
				return true
			}
		}
		return false
	})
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
	// Active local branch displays subtle Current tag and behind branch shows incoming count icon + 1
	app.WaitFor(`id:git-log.branches >> text:"Current"`, uiWait)
	app.WaitFor(`id:git-log.branches >> id:git-log.branch-behind >> text:"1"`, uiWait)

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

	// P2-3: Collapsing a directory in Changed Files is preserved across unrelated View Option toggles
	app.Press("id:git-log-files.collapse")
	app.WaitForGone(`id:git-log-files >> text:"OrderService.java"`, uiWait)
	app.Press("id:git-log.view-options")
	chooseWorkbenchMenu(app, "Show Hash Column")
	app.WaitFor(regularRow+" >> id:git-log.hash", uiWait)
	if app.Exists(`id:git-log-files >> text:"OrderService.java"`) {
		t.Fatal("toggling unrelated View Option reset user-collapsed Changed Files directory state")
	}
	app.Press("id:git-log.view-options")
	chooseWorkbenchMenu(app, "Show Hash Column")
	app.WaitForGone(regularRow+" >> id:git-log.hash", uiWait)
	app.Press("id:git-log-files.expand")
	app.WaitFor(`id:git-log-files >> text:"OrderService.java"`, uiWait)

	// Toggling Compact Middle Packages off expands individual folders
	app.Press("id:git-log.view-options")
	chooseWorkbenchMenu(app, "Compact Middle Packages")
	app.WaitFor(`id:git-log-files >> role:treeitem "src"`, uiWait)
	app.WaitFor(`id:git-log-files >> role:treeitem "main"`, uiWait)
	app.Press("id:git-log.view-options")
	chooseWorkbenchMenu(app, "Compact Middle Packages")
	app.WaitFor(`id:git-log-files >> role:treeitem "src/main/java/com/acme/service"`, uiWait)

	// 3. Clean merge commit shows 0 files under default combined diff (--cc) with calm uncluttered empty space
	app.Press(cleanMergeRow)
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:git-log-files.summary") && app.Find("id:git-log-files.summary").Text == "0 files"
	})
	if app.Exists(`id:git-log-files >> text:"guide.md"`) {
		t.Fatal("clean merge commit should not list merged-branch files under combined diff")
	}
	if app.Exists(`id:git-log-files.empty >> text:"Show Changes from First Parent"`) {
		t.Fatal("clean merge empty state should stay uncluttered without verbose instructional paragraph")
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
	// Compact inline ref pills show HEAD and main, and containing branches section shows main
	app.WaitFor(`id:git-log.meta-refs >> text:"HEAD"`, uiWait)
	app.WaitFor(`id:git-log.meta-refs >> text:"main"`, uiWait)
	app.WaitFor(`id:git-log.meta-branches >> text:"Branches containing this commit:"`, uiWait)
	app.WaitFor(`id:git-log.meta-branch.main`, uiWait)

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

func TestGitLogSubmoduleGitHubRemoteAndRemovalFallback(t *testing.T) {
	// 1. Submodule/nested Git root with a GitHub remote shows GitHub tabs even when root repo has none
	parentRoot := t.TempDir()
	initGitFixture(t, parentRoot)
	writeSearchFixture(t, parentRoot, "root.txt", "root\n")
	execGit(t, parentRoot, "add", ".")
	execGit(t, parentRoot, "commit", "-qm", "Root initial")
	execGit(t, parentRoot, "remote", "add", "origin", "http://192.168.50.10/team/parent.git")

	subDir := filepath.Join(parentRoot, "deps", "lib")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	initGitFixture(t, subDir)
	writeSearchFixture(t, subDir, "lib.go", "package lib\n")
	execGit(t, subDir, "add", ".")
	execGit(t, subDir, "commit", "-qm", "Lib initial")
	execGit(t, subDir, "remote", "add", "origin", "https://github.com/acme/lib.git")

	subApp := startLocalProject(t, parentRoot)
	subApp.WaitFor("id:git.head", uiWait)
	subApp.Press("id:git.toggle")
	subApp.WaitFor("id:git-pr.tab", uiWait)
	subApp.WaitFor("id:git-issues.tab", uiWait)
	subApp.WaitFor("id:git-actions.tab", uiWait)

	// 2. Removing the GitHub remote while Pull Requests tab is active falls back cleanly to Git Log
	ghRoot := t.TempDir()
	initGitFixture(t, ghRoot)
	writeSearchFixture(t, ghRoot, "app.txt", "app\n")
	execGit(t, ghRoot, "add", ".")
	execGit(t, ghRoot, "commit", "-qm", "App initial")
	execGit(t, ghRoot, "remote", "add", "origin", "https://github.com/acme/app.git")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, ghRoot)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1200, 720))

	app.WaitFor("id:git.head", uiWait)
	app.Press("id:git.toggle")
	app.WaitFor("id:git-pr.tab", uiWait)
	app.Press("id:git-pr.tab")
	app.WaitForGone("id:git-log-commits", uiWait)
	if !app.Find("id:git-pr.tab").Props.Selected {
		t.Fatal("Pull Requests tab did not become selected")
	}

	// Remove the GitHub remote and refresh Git
	execGit(t, ghRoot, "remote", "remove", "origin")
	app.Post(func() { w.refreshGit(w.project.Get()) })
	app.WaitForGone("id:git-pr.tab", uiWait)
	app.WaitForGone("id:git-issues.tab", uiWait)
	app.WaitForGone("id:git-actions.tab", uiWait)
	app.WaitFor(`id:git-log-commits >> role:option "App initial"`, uiWait)
}

func TestGitLogMultiProjectTabKeepAliveLoadsWhileBackgrounded(t *testing.T) {
	rootA := t.TempDir()
	initGitFixture(t, rootA)
	writeSearchFixture(t, rootA, "a.txt", "a\n")
	execGit(t, rootA, "add", ".")
	execGit(t, rootA, "commit", "-qm", "Project A commit")

	rootB := t.TempDir()
	initGitFixture(t, rootB)
	writeSearchFixture(t, rootB, "b.txt", "b\n")
	execGit(t, rootB, "add", ".")
	execGit(t, rootB, "commit", "-qm", "Project B commit")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, rootA)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1200, 720))

	app.WaitFor("id:git.head", uiWait)
	app.ChooseMenu("Git", "Show Git Log")
	app.WaitFor(`id:git-log-commits >> role:option "Project A commit"`, uiWait)

	var treeA *projectTree
	app.Post(func() { treeA = w.project.Get() })
	app.Settle()

	// Open Project B as a second project tab while keeping Project A alive
	canonicalB, err := filepath.EvalSymlinks(rootB)
	if err != nil {
		canonicalB = rootB
	}
	app.Post(func() {
		w.setProjectTrust(canonicalB, true, false)
		w.openProjectInTab(rootB)
	})
	app.WaitUntil(uiWait, func() bool {
		cur := w.project.Get()
		return len(w.projectTabs.Get()) == 2 && cur != nil && cur != treeA
	})
	app.WaitFor("id:git.head", uiWait)

	// Add a new commit and untracked file in Project A, trigger refresh on Project A while keeping Project B active
	writeSearchFixture(t, rootA, "a.txt", "a2\n")
	execGit(t, rootA, "commit", "-qam", "Project A background commit")
	writeSearchFixture(t, rootA, "dirty.txt", "pending\n")
	var tabA *projectTab
	app.Post(func() {
		for _, pt := range w.projectTabs.Get() {
			if pt.tree == treeA {
				tabA = pt
				w.refreshGit(pt.tree)
				break
			}
		}
	})
	app.Settle()
	if tabA == nil {
		t.Fatal("missing Project A tab")
	}
	// Let Project A's async refresh complete while Project B is still the foreground project tab
	app.WaitUntil(uiWait, func() bool {
		st := tabA.tree.git.status.Get()
		if st == nil {
			return false
		}
		for _, ch := range st.Changes {
			if ch.Path == "dirty.txt" {
				return true
			}
		}
		return false
	})
	app.Settle()

	// Switch back to Project A and confirm background async callbacks populated commits & details without sticking on Loading
	app.Post(func() { w.switchProjectTab(tabA) })
	app.WaitFor(`id:git-log-commits >> role:option "Project A background commit"`, uiWait)
	app.Press(`id:git-log-commits >> role:option "Project A background commit"`)
	app.WaitFor(`id:git-log-files >> text:"a.txt"`, uiWait)
}

func TestGitLogNarrowViewportToolbarRightActionsReachable(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "file.txt", "v1\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "First commit")
	writeSearchFixture(t, root, "file.txt", "v2\n")
	execGit(t, root, "commit", "-qam", "Second commit")

	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w := newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(960, 640))

	app.WaitFor("id:git.head", uiWait)
	app.Press("id:git.toggle")
	// Select a commit and enable Diff Preview so all 4 columns (Branches, Commits, Details, Diff Preview)
	// are visible at 960x640 while the default "Branch: HEAD" pill is active!
	app.WaitFor(`id:git-log-commits >> role:option "Second commit"`, uiWait)
	app.Press(`id:git-log-commits >> role:option "Second commit"`)
	app.Press("id:git-log-files.toggle-preview")
	app.WaitFor("id:git-log.diff-column", uiWait)

	bar := app.Find("id:git-log.filter-bar").Bounds()
	actions := app.Find("id:git-log.toolbar-actions").Bounds()
	if actions.Origin.X+actions.Size.Width > bar.Origin.X+bar.Size.Width+1 {
		t.Fatalf("right toolbar actions (%v) clipped outside filter bar (%v)", actions, bar)
	}
	for _, id := range []string{
		"id:git-log.bookmarks",
		"id:git-log.refresh",
		"id:git-log.graph-options",
		"id:git-log.view-options",
		"id:git-log.go-to-ref",
	} {
		b := app.Find(id).Bounds()
		if dy := b.Origin.Y - bar.Origin.Y; dy < -2 || dy > 10 {
			t.Fatalf("action %s wrapped vertically: y=%.1f barY=%.1f", id, b.Origin.Y, bar.Origin.Y)
		}
		if b.Origin.X+b.Size.Width > bar.Origin.X+bar.Size.Width+1 {
			t.Fatalf("action %s (%v) clipped past filter bar right edge (%v)", id, b, bar)
		}
	}
	// Verify rightmost buttons are actually pressable at 960x640
	app.Press("id:git-log.view-options")
	app.WaitFor("id:"+popupMenuID, uiWait)
	app.Key("Escape")
	app.WaitForGone("id:"+popupMenuID, uiWait)
	app.Press("id:git-log.go-to-ref")
	app.WaitFor("id:git-log-prompt-dialog", uiWait)
	app.Key("Escape")
	app.WaitForGone("id:git-log-prompt-dialog", uiWait)

	// P2-1: Activating a long paths filter keeps active pill inside scrollable leftFilters so rightActions never clip at 960x640
	app.Press("id:git-log.filter-paths")
	chooseWorkbenchMenu(app, "Select…")
	app.WaitFor("id:git-log-prompt-dialog", uiWait)
	app.Type("id:git-log-prompt.input", "src/very/long/nested/path/file.txt")
	app.Press("id:git-log-prompt.apply")
	app.WaitForGone("id:git-log-prompt-dialog", uiWait)
	app.WaitFor("id:git-log.clear-paths", uiWait)

	barAfter := app.Find("id:git-log.filter-bar").Bounds()
	for _, id := range []string{"id:git-log.view-options", "id:git-log.go-to-ref"} {
		b := app.Find(id).Bounds()
		if b.Origin.X+b.Size.Width > barAfter.Origin.X+barAfter.Size.Width+1 {
			t.Fatalf("with active paths filter at 960x640, action %s (%v) clipped past filter bar (%v)", id, b, barAfter)
		}
	}
	app.Press("id:git-log.view-options")
	app.WaitFor("id:"+popupMenuID, uiWait)
	app.Key("Escape")
	app.WaitForGone("id:"+popupMenuID, uiWait)
	app.Press("id:git-log.clear-paths")
	app.WaitForGone("id:git-log.clear-paths", uiWait)
}

func TestGitLogPaginationResetAndRTLMergeButton(t *testing.T) {
	// Generate 115 commits quickly via git fast-import so we cross gitLogPage (100)
	root := t.TempDir()
	initGitFixture(t, root)
	var importBuf strings.Builder
	const total = 115
	for i := 1; i <= total; i++ {
		msg := fmt.Sprintf("Bulk commit %03d", i)
		fmt.Fprintf(&importBuf, "commit refs/heads/main\nmark :%d\nauthor Dev <dev@example.com> %d +0000\ncommitter Dev <dev@example.com> %d +0000\ndata %d\n%s\n",
			i, 1700000000+i*60, 1700000000+i*60, len(msg), msg)
		if i > 1 {
			fmt.Fprintf(&importBuf, "from :%d\n", i-1)
		}
		content := fmt.Sprintf("v%d\n", i)
		fmt.Fprintf(&importBuf, "M 100644 inline counter.txt\ndata %d\n%s\n", len(content), content)
	}
	cmd := exec.Command("git", "fast-import", "--quiet")
	cmd.Dir = root
	cmd.Stdin = strings.NewReader(importBuf.String())
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git fast-import failed: %v\n%s", err, string(out))
	}
	execGit(t, root, "reset", "--hard", "-q", "HEAD")
	execGit(t, root, "branch", "side-branch", "HEAD~114")

	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w := newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1200, 720))

	app.WaitFor("id:git.head", uiWait)
	app.ChooseMenu("Git", "Show Git Log")
	app.WaitFor(`id:git-log-commits >> role:option "Bulk commit 115"`, uiWait)
	if app.Exists(`id:git-log-commits >> role:option "Bulk commit 001"`) {
		t.Fatal("initial page should not load past gitLogPage (100)")
	}

	scrollToBottomAndFind := func(target string) {
		t.Helper()
		app.WaitUntil(uiWait, func() bool {
			if app.Exists(target) {
				return true
			}
			app.Scroll("id:git-log-commits", 5000)
			return app.Exists(target)
		})
	}

	// Scroll to bottom to trigger ui.List.OnLoadMore and fetch page 2
	scrollToBottomAndFind(`id:git-log-commits >> role:option "Bulk commit 001"`)

	// Switching branch via left branch tree resets limit back to gitLogPage
	app.WaitFor(`id:git-log.branches >> role:treeitem "side-branch"`, uiWait)
	app.Press(`id:git-log.branches >> role:treeitem "side-branch"`)
	app.WaitForGone(`id:git-log-commits >> role:option "Bulk commit 115"`, uiWait)
	app.WaitFor(`id:git-log-commits >> role:option "Bulk commit 001"`, uiWait)
	app.Press(`id:git-log.branches >> role:treeitem "main"`)
	app.WaitFor(`id:git-log-commits >> role:option "Bulk commit 115"`, uiWait)
	if app.Exists(`id:git-log-commits >> role:option "Bulk commit 001"`) {
		t.Fatal("branch switch did not reset pagination limit to gitLogPage")
	}

	// Paginate again, then toggle Graph Option (Sort Topologically) and verify limit and scroll reset
	scrollToBottomAndFind(`id:git-log-commits >> role:option "Bulk commit 001"`)
	app.Press("id:git-log.graph-options")
	chooseWorkbenchMenu(app, "Sort Topologically")
	app.WaitForGone(`id:git-log-commits >> role:option "Bulk commit 001"`, uiWait)
	app.WaitFor(`id:git-log-commits >> role:option "Bulk commit 115"`, uiWait)
	if app.Exists(`id:git-log-commits >> role:option "Bulk commit 001"`) {
		t.Fatal("sort order change did not reset pagination limit to gitLogPage")
	}

	// P2-4: Verify 22px merge collapse button hit area and RTL Left/Right mirroring
	gApp := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		commitsSig := core.NewSignalFunc(cx, []commitgraph.Commit{
			{Hash: "m1", Parents: []string{"p1", "p2"}},
			{Hash: "p1"},
			{Hash: "p2"},
		}, nil)
		history := commitgraph.NewHistory(cx, commitsSig.Get, nil)
		return gitLogCommitGraph(cx, history, func() commitgraph.Item { return history.At(0) }, func() bool { return false }, func() core.Color { return cx.Palette().Surface })
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(200, 40))
	hitBtn := gApp.WaitFor("role:button", uiWait).Bounds()
	if hitBtn.Size.Width != gitLogRowHeight || hitBtn.Size.Height != gitLogRowHeight {
		t.Fatalf("merge hit button size = %v, want %vx%v", hitBtn.Size, gitLogRowHeight, gitLogRowHeight)
	}
	ltrStyle := gitLogMergeButtonStyle(2, false)
	rtlStyle := gitLogMergeButtonStyle(2, true)
	wantOffset := core.Pt(gitLogGraphInset + 2*gitLogLaneWidth - gitLogRowHeight/2)
	if ltrStyle.Left != wantOffset || ltrStyle.Right != (core.Length{}) {
		t.Fatalf("LTR merge button style = %+v, want Left=%v Right=zero", ltrStyle, wantOffset)
	}
	if rtlStyle.Right != wantOffset || rtlStyle.Left != (core.Length{}) {
		t.Fatalf("RTL merge button style = %+v, want Right=%v Left=zero", rtlStyle, wantOffset)
	}

	// P1-3 / R2 P1-2: Verify pendingLoadMore gate when OnLoadMore fires during initial empty load or in-flight pagination
	var gate gitLogLoadMoreGate
	if gate.request(true, false) {
		t.Fatal("initial empty-list request while loading with hasMore=false should return false")
	}
	if gate.finish(true) {
		t.Fatal("initial empty-list request with hasMore=false must not arm pending load-more")
	}
	if gate.request(true, true) {
		t.Fatal("request while loading with hasMore=true should defer rather than fire immediately")
	}
	if !gate.finish(true) {
		t.Fatal("finish with more=true should consume pending load-more request")
	}
	if gate.finish(true) {
		t.Fatal("pending load-more should be consumed only once")
	}
	_ = gate.request(true, true)
	if gate.finish(false) {
		t.Fatal("finish with more=false should clear pending without loading")
	}
	_ = gate.request(true, true)
	gate.reset()
	if gate.finish(true) {
		t.Fatal("reset should clear pending load-more before finish")
	}
	if !gate.request(false, true) {
		t.Fatal("idle request with more=true should load immediately")
	}
	if gate.request(false, false) {
		t.Fatal("idle request with more=false should not load")
	}
}

func TestGitLogPixelParityLayoutToolbarsAndContainingBranches(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "src/app/service.go", "package app\n\nfunc Run() {}\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Initial service implementation")
	execGit(t, root, "branch", "release-2.0")

	writeSearchFixture(t, root, "src/app/service.go", "package app\n\nfunc Run() { println(\"v2\") }\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Update service runner")

	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w := newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1400, 760))

	app.WaitFor("id:git.head", uiWait)
	app.ChooseMenu("Git", "Show Git Log")

	const commits = "id:git-log-commits"
	app.WaitFor(commits+` >> role:option "Update service runner"`, uiWait)
	app.Press(commits + ` >> role:option "Update service runner"`)
	app.WaitFor("id:git-log-files.toolbar", uiWait)
	app.WaitFor("id:git-log.meta-branches", uiWait)

	// 1. Default 3-column layout: Diff Preview is hidden by default, opens when toggled
	if app.Exists("id:git-log-diff") {
		t.Fatal("Diff Preview column should be hidden by default for 3-column Git Log layout")
	}

	// 2. Flush 3-column toolbar alignment across Branch Search Bar, Center Filter Bar, and Right Files Toolbar
	branchBar := app.Find("id:git-log.branch-search-bar").Bounds()
	filterBar := app.Find("id:git-log.filter-bar").Bounds()
	filesBar := app.Find("id:git-log-files.toolbar").Bounds()
	if math.Abs(float64(branchBar.Origin.Y-filterBar.Origin.Y)) > 1.0 || math.Abs(float64(filesBar.Origin.Y-filterBar.Origin.Y)) > 1.0 {
		t.Fatalf("3-column toolbars not Y-aligned: branch=%.1f filter=%.1f files=%.1f", branchBar.Origin.Y, filterBar.Origin.Y, filesBar.Origin.Y)
	}
	if math.Abs(float64(branchBar.Size.Height-filterBar.Size.Height)) > 1.0 || math.Abs(float64(filesBar.Size.Height-filterBar.Size.Height)) > 1.0 {
		t.Fatalf("3-column toolbars heights differ: branch=%.1f filter=%.1f files=%.1f", branchBar.Size.Height, filterBar.Size.Height, filesBar.Size.Height)
	}

	// 3. All left mini-toolbar, center action toolbar, and right files toolbar controls exist
	for _, id := range []string{
		"id:git-log.hide-branches",
		"id:git-log.new-branch",
		"id:git-log.fetch-branches",
		"id:git-log.delete-branch",
		"id:git-log.locate-branch",
		"id:git-log.favorite-branch",
		"id:git-log.refresh-branches",
		"id:git-log.expand-branches",
		"id:git-log.collapse-branches",
		"id:git-log.new-tab",
		"id:git-log.sort-order",
		"id:git-log.cherry-pick",
		"id:git-log-files.jump-source",
		"id:git-log-files.diff",
		"id:git-log-files.group-dir",
		"id:git-log-files.revert",
		"id:git-log-files.view-options",
		"id:git-log-files.toggle-preview",
	} {
		app.WaitFor(id, uiWait)
	}

	// 4. Locate button filters to current branch; clicking containing branch link filters by that branch
	app.Press("id:git-log.locate-branch")
	app.WaitFor(`id:git-log.filter-branch >> text:"Branch: main"`, uiWait)

	app.Press(commits + ` >> role:option "Initial service implementation"`)
	app.WaitFor("id:git-log.meta-branch.release-2.0", uiWait)
	app.Press("id:git-log.meta-branch.release-2.0")
	app.WaitFor(`id:git-log.filter-branch >> text:"Branch: release-2.0"`, uiWait)
	app.WaitForGone(commits+` >> role:option "Update service runner"`, uiWait)

	// 5. Toggle Diff Preview ON reveals inline diff for selected changed file
	app.Press(commits + ` >> role:option "Initial service implementation"`)
	app.WaitFor(`id:git-log-files >> text:"service.go"`, uiWait)
	app.Press(`id:git-log-files >> text:"service.go"`)
	app.Press("id:git-log-files.toggle-preview")
	app.WaitFor(`id:git-log-diff >> text:"func Run() {}"`, uiWait)
	app.Press("id:git-log-files.toggle-preview")
	app.WaitForGone("id:git-log-diff", uiWait)

	// 6. Slash-named local branch + remote branch classification, sorting, clicking, and secondary-tab navigation (P1-1, P1-2)
	bare := t.TempDir()
	execGit(t, bare, "init", "--bare", "-b", "main")
	slashRoot := t.TempDir()
	initGitFixture(t, slashRoot)
	writeSearchFixture(t, slashRoot, "base.txt", "base\n")
	execGit(t, slashRoot, "add", ".")
	execGit(t, slashRoot, "commit", "-qm", "Shared base commit")
	execGit(t, slashRoot, "remote", "add", "origin", bare)
	execGit(t, slashRoot, "push", "-q", "origin", "main")

	execGit(t, slashRoot, "switch", "-qc", "fix/alpha")
	writeSearchFixture(t, slashRoot, "fix.txt", "fix\n")
	execGit(t, slashRoot, "add", ".")
	execGit(t, slashRoot, "commit", "-qm", "Slash local branch commit")

	execGit(t, slashRoot, "switch", "-q", "main")
	writeSearchFixture(t, slashRoot, "main.txt", "main\n")
	execGit(t, slashRoot, "add", ".")
	execGit(t, slashRoot, "commit", "-qm", "Main only commit")

	var slashWB *workbench
	slashApp := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name()+"-slash", 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		slashWB = newWorkbench(cx)
		openTrustedFixture(t, slashWB, slashRoot)
		return slashWB.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1400, 760))

	slashApp.WaitFor("id:git.head", uiWait)
	slashApp.ChooseMenu("Git", "Show Git Log")
	slashApp.WaitFor(commits+` >> role:option "Shared base commit"`, uiWait)
	slashApp.Press(commits + ` >> role:option "Shared base commit"`)
	slashApp.WaitFor("id:git-log.meta-branch.fix/alpha", uiWait)
	slashApp.WaitFor("id:git-log.meta-branch.origin/main", uiWait)

	// Local slash branch sorts before remote origin/main
	localSlashBounds := slashApp.Find("id:git-log.meta-branch.fix/alpha").Bounds()
	remoteMainBounds := slashApp.Find("id:git-log.meta-branch.origin/main").Bounds()
	if localSlashBounds.Origin.Y > remoteMainBounds.Origin.Y ||
		(localSlashBounds.Origin.Y == remoteMainBounds.Origin.Y && localSlashBounds.Origin.X >= remoteMainBounds.Origin.X) {
		t.Fatalf("local slash branch (%v) should sort before remote origin/main (%v)", localSlashBounds, remoteMainBounds)
	}

	readLogBranchRef := func() string {
		ch := make(chan string, 1)
		slashApp.Post(func() { ch <- slashWB.project.Get().git.logBranch.Get().ref })
		var got string
		slashApp.WaitUntil(uiWait, func() bool {
			select {
			case got = <-ch:
				return true
			default:
				return false
			}
		})
		return got
	}
	readGitTabKind := func() gitTabKind {
		ch := make(chan gitTabKind, 1)
		slashApp.Post(func() { ch <- slashWB.project.Get().git.tab.Get().kind })
		var got gitTabKind
		slashApp.WaitUntil(uiWait, func() bool {
			select {
			case got = <-ch:
				return true
			default:
				return false
			}
		})
		return got
	}

	// Clicking slash-named local branch filters by refs/heads/fix/alpha (NOT refs/remotes/...)
	slashApp.Press("id:git-log.meta-branch.fix/alpha")
	slashApp.WaitFor(`id:git-log.filter-branch >> text:"Branch: fix/alpha"`, uiWait)
	slashApp.WaitFor(commits+` >> role:option "Slash local branch commit"`, uiWait)
	slashApp.WaitForGone(commits+` >> role:option "Main only commit"`, uiWait)
	if gotRef := readLogBranchRef(); gotRef != "refs/heads/fix/alpha" {
		t.Fatalf("logBranch.ref after clicking slash local branch = %q, want refs/heads/fix/alpha", gotRef)
	}

	// Clicking remote containing branch filters by refs/remotes/origin/main
	slashApp.Press(commits + ` >> role:option "Shared base commit"`)
	slashApp.WaitFor("id:git-log.meta-branch.origin/main", uiWait)
	slashApp.Press("id:git-log.meta-branch.origin/main")
	slashApp.WaitFor(`id:git-log.filter-branch >> text:"Branch: origin/main"`, uiWait)
	slashApp.WaitForGone(commits+` >> role:option "Slash local branch commit"`, uiWait)
	if gotRef := readLogBranchRef(); gotRef != "refs/remotes/origin/main" {
		t.Fatalf("logBranch.ref after clicking remote branch = %q, want refs/remotes/origin/main", gotRef)
	}

	// P1-2: Clicking a containing branch from a secondary gitBranchHistoryTab switches to main gitLogTab and applies filter
	slashApp.Press("id:git-log.new-tab")
	slashApp.WaitFor(`role:tab "Log: origin/main"`, uiWait)
	slashApp.WaitFor(commits+` >> role:option "Shared base commit"`, uiWait)
	slashApp.Press(commits + ` >> role:option "Shared base commit"`)
	slashApp.WaitFor("id:git-log.meta-branch.fix/alpha", uiWait)
	slashApp.Press("id:git-log.meta-branch.fix/alpha")
	slashApp.WaitFor(`id:git-log.filter-branch >> text:"Branch: fix/alpha"`, uiWait)
	slashApp.WaitFor(commits+` >> role:option "Slash local branch commit"`, uiWait)
	if gotKind := readGitTabKind(); gotKind != gitLogTab {
		t.Fatalf("clicking containing branch from secondary tab stayed on tab kind %v, want gitLogTab", gotKind)
	}

	// 7. gitLogFormatDate: zh-Hans 24h zero-padding, midnight, en 12h safety, zero time, future date, and 12h override
	now := time.Date(2026, 12, 25, 14, 0, 0, 0, time.UTC)
	morning := time.Date(2026, 12, 24, 9, 5, 0, 0, time.UTC)
	midnight := time.Date(2026, 12, 20, 0, 5, 0, 0, time.UTC)
	future := time.Date(2027, 1, 15, 8, 7, 0, 0, time.UTC)

	var zhMorning, zhMidnight, zhFuture, zhZero, enMorning, override12h string
	nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.SetLocale("zh-Hans")
		zhMorning = gitLogFormatDate(cx, defaultDatePreferences, morning, now)
		zhMidnight = gitLogFormatDate(cx, defaultDatePreferences, midnight, now)
		zhFuture = gitLogFormatDate(cx, defaultDatePreferences, future, now)
		zhZero = gitLogFormatDate(cx, defaultDatePreferences, time.Time{}, now)
		override12h = gitLogFormatDate(cx, datePreferences{Pattern: "dd.MM.yyyy", Override: true, Use24Hour: false, Pretty: false}, morning, now)
		return core.View{}
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-Hans"}))
	nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.SetLocale("en")
		enMorning = gitLogFormatDate(cx, defaultDatePreferences, morning, now)
		return core.View{}
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}))

	if !strings.HasSuffix(zhMorning, "09:05") {
		t.Fatalf("zh morning gitLogFormatDate() = %q, want 09:05 suffix", zhMorning)
	}
	if !strings.HasSuffix(zhMidnight, "00:05") {
		t.Fatalf("zh midnight gitLogFormatDate() = %q, want 00:05 suffix", zhMidnight)
	}
	if !strings.HasSuffix(zhFuture, "08:07") {
		t.Fatalf("zh future gitLogFormatDate() = %q, want 08:07 suffix", zhFuture)
	}
	if zhZero != "" {
		t.Fatalf("zero time gitLogFormatDate() = %q, want empty string", zhZero)
	}
	if strings.Contains(enMorning, "09:05\u202fAM") || strings.Contains(enMorning, "09:05 AM") {
		t.Fatalf("en 12-hour date was wrongly zero-padded: %q", enMorning)
	}
	if strings.Contains(override12h, "09:05 AM") {
		t.Fatalf("12-hour override date was wrongly zero-padded: %q", override12h)
	}

	// 8. persistedGitLogViewOptions v1 -> v2 migration sets HideDiffPreview=true while preserving other options
	const migrateKey = "/synthetic/migration-repo"
	var migrated gitLogViewOptions
	nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name()+"-migrate", 0)
		cx.Storage().Clear()
		v1 := core.NewPersisted(cx, "gitLogViewOptions:"+migrateKey, gitLogViewOptions{}, core.PersistOptions{Version: 1})
		if err := v1.Set(gitLogViewOptions{
			HideColumnHeaders:     true,
			HideHash:              true,
			HideDiffPreview:       false,
			FirstParent:           true,
			HighlightMergeCommits: true,
		}); err != nil {
			t.Fatalf("seed v1 gitLogViewOptions: %v", err)
		}
		migrated = persistedGitLogViewOptions(cx, migrateKey).Get()
		return core.View{}
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}))
	if !migrated.HideDiffPreview {
		t.Fatalf("v1 -> v2 migration did not set HideDiffPreview=true: %+v", migrated)
	}
	if !migrated.FirstParent {
		t.Fatalf("v1 -> v2 migration lost preserved FirstParent option: %+v", migrated)
	}
}
