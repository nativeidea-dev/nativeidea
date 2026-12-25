package workbench

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func setupSmallGitProjectFixture(t *testing.T, parent, name string) string {
	t.Helper()
	root := filepath.Join(parent, name)
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/"+name+"\n\ngo 1.24\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "util.go"), []byte("package main\n\nfunc util() int { return 1 }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
	}
	runGit("init", "-b", "main")
	runGit("add", ".")
	runGit("commit", "-m", "initial")
	return root
}

func TestChangeSplitterOrientationUpdatesActiveTreeLayoutImmediately(t *testing.T) {
	parent := t.TempDir()
	projA := setupSmallGitProjectFixture(t, parent, "split-alpha")

	var wb *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		wb = newWorkbench(cx)
		trustProjectPath(t, wb, projA)
		wb.openProject(projA)
		return wb.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}),
		nsgotest.Size(1280, 800), nsgotest.PendingAlerts())

	app.WaitFor("id:folder-entries >> text:main.go", 10*time.Second)

	app.Post(func() {
		tree := wb.project.Get()
		wb.openFile(tree.root, "main.go", false)
		wb.openFile(tree.root, "util.go", false)
	})
	app.Settle()
	app.WaitFor("role:tab util.go", 10*time.Second)

	app.Post(func() {
		wb.runAction(splitRightID)
	})
	app.Settle()

	var beforeGlobalAxis, beforeTreeAxis base.Axis
	app.Post(func() {
		tree := wb.project.Get()
		beforeGlobalAxis = wb.editorLayout.Get().axis
		beforeTreeAxis = tree.editorLayout.Get().axis
		if beforeGlobalAxis != base.Horizontal || beforeTreeAxis != base.Horizontal {
			t.Fatalf("expected Horizontal split before rotation, got global=%v tree=%v", beforeGlobalAxis, beforeTreeAxis)
		}
		wb.runAction(splitRotateID)
	})
	app.Settle()

	// Verify both global and per-tree editorLayout rotated immediately without switching tabs.
	app.Post(func() {
		tree := wb.project.Get()
		gotGlobal := wb.editorLayout.Get().axis
		gotTree := tree.editorLayout.Get().axis
		if gotGlobal != base.Vertical {
			t.Fatalf("global editorLayout axis after Change Splitter Orientation = %v, want Vertical", gotGlobal)
		}
		if gotTree != base.Vertical {
			t.Fatalf("tree.editorLayout axis after Change Splitter Orientation = %v, want Vertical (stale tree layout)", gotTree)
		}
	})
	app.Settle()
}

func TestToolbarCustomizationRunToggleUpdatesKeptAliveTabImmediately(t *testing.T) {
	parent := t.TempDir()
	projA := setupSmallGitProjectFixture(t, parent, "toolbar-alpha")
	projB := setupSmallGitProjectFixture(t, parent, "toolbar-beta")

	var wb *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		wb = newWorkbench(cx)
		trustProjectPath(t, wb, projA)
		wb.openProject(projA)
		return wb.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}),
		nsgotest.Size(1280, 800), nsgotest.PendingAlerts())

	app.WaitFor("id:run.configurations", 10*time.Second)

	app.Post(func() {
		trustProjectPath(t, wb, projB)
		wb.openProjectInTab(projB)
	})
	app.Settle()
	app.WaitFor("id:project-tabs >> role:tab toolbar-beta", 10*time.Second)
	app.WaitFor("id:run.configurations", 10*time.Second)

	var tabA, tabB *projectTab
	app.Post(func() {
		for _, pt := range wb.projectTabs.Get() {
			switch filepath.Base(pt.tree.root.Path) {
			case "toolbar-alpha":
				tabA = pt
			case "toolbar-beta":
				tabB = pt
			}
		}
	})
	app.Settle()
	if tabA == nil || tabB == nil {
		t.Fatalf("expected both project tabs, got A=%v B=%v", tabA, tabB)
	}

	// Hide Run widget via Toolbar Customization while on B.
	app.Post(func() {
		items := wb.mainToolbarItems.Get()
		items.Run = false
		_ = wb.mainToolbarItems.Set(items)
	})
	app.Settle()

	if app.Exists("id:run.configurations") {
		t.Fatal("expected run.configurations to hide immediately on active tab B after toggling Run=false")
	}

	// Switch to kept-alive tab A; its toolbar Holder must also reflect Run=false immediately.
	app.Post(func() { wb.switchProjectTab(tabA) })
	app.Settle()
	if app.Exists("id:run.configurations") {
		t.Fatal("expected run.configurations to be hidden on kept-alive tab A after toggling Run=false")
	}

	// Show Run widget again while on A; verify immediate update on A and when switching back to B.
	app.Post(func() {
		items := wb.mainToolbarItems.Get()
		items.Run = true
		_ = wb.mainToolbarItems.Set(items)
	})
	app.Settle()
	app.WaitFor("id:run.configurations", 5*time.Second)

	app.Post(func() { wb.switchProjectTab(tabB) })
	app.Settle()
	app.WaitFor("id:run.configurations", 5*time.Second)
}

func TestMultiTabToolbarAnchorsRemainIsolatedAcrossSwitchAndClose(t *testing.T) {
	parent := t.TempDir()
	projA := setupSmallGitProjectFixture(t, parent, "anchor-alpha")
	projB := setupSmallGitProjectFixture(t, parent, "anchor-beta")

	var wb *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		wb = newWorkbench(cx)
		trustProjectPath(t, wb, projA)
		wb.openProject(projA)
		return wb.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}),
		nsgotest.Size(1280, 800), nsgotest.PendingAlerts())

	app.WaitFor("id:git.branch", 10*time.Second)
	app.WaitFor("id:run.configurations", 10*time.Second)

	var tabA, tabB *projectTab
	var branchAnchorA, runAnchorA *core.Ref
	app.Post(func() {
		tabA = wb.activeProjectTab()
		if tabA == nil || tabA.tree == nil {
			t.Fatal("expected active project tab A")
		}
		branchAnchorA = tabA.tree.branchWidgetAnchor
		runAnchorA = tabA.tree.runChooserAnchor
		if branchAnchorA == nil {
			t.Fatal("expected tab A branchWidgetAnchor to be attached")
		}
		if _, ok := branchAnchorA.Bounds(); !ok {
			t.Fatal("expected tab A branchWidgetAnchor bounds to be valid")
		}
		if runAnchorA == nil {
			t.Fatal("expected tab A runChooserAnchor to be attached")
		}
		if _, ok := runAnchorA.Bounds(); !ok {
			t.Fatal("expected tab A runChooserAnchor bounds to be valid")
		}
	})
	app.Settle()

	// Open project B in a second tab and wait for its own toolbar widgets to mount.
	app.Post(func() {
		trustProjectPath(t, wb, projB)
		wb.openProjectInTab(projB)
	})
	app.Settle()
	app.WaitFor("id:project-tabs >> role:tab anchor-beta", 10*time.Second)
	app.WaitFor("id:git.branch", 10*time.Second)
	app.WaitFor("id:run.configurations", 10*time.Second)

	app.Post(func() {
		tabB = wb.activeProjectTab()
		if tabB == nil || tabB == tabA {
			t.Fatalf("expected active tab B distinct from tab A, got %v", tabB)
		}
		if tabB.tree.branchWidgetAnchor == nil || tabB.tree.branchWidgetAnchor == branchAnchorA {
			t.Fatalf("expected distinct branchWidgetAnchor for tab B, got A=%p B=%p", branchAnchorA, tabB.tree.branchWidgetAnchor)
		}
		if tabB.tree.runChooserAnchor == nil || tabB.tree.runChooserAnchor == runAnchorA {
			t.Fatalf("expected distinct runChooserAnchor for tab B, got A=%p B=%p", runAnchorA, tabB.tree.runChooserAnchor)
		}
		// Switch back to A and close B.
		wb.switchProjectTab(tabA)
	})
	app.Settle()

	app.Post(func() {
		wb.closeProjectTab(tabB)
	})
	app.Settle()

	// Closing B must NOT clear or detach A's toolbar anchors.
	app.Post(func() {
		if tabA.tree.branchWidgetAnchor != branchAnchorA {
			t.Fatalf("tab A branchWidgetAnchor changed after closing tab B: got %p want %p", tabA.tree.branchWidgetAnchor, branchAnchorA)
		}
		if _, ok := tabA.tree.branchWidgetAnchor.Bounds(); !ok {
			t.Fatal("tab A branchWidgetAnchor lost attached bounds after closing tab B")
		}
		if tabA.tree.runChooserAnchor != runAnchorA {
			t.Fatalf("tab A runChooserAnchor changed after closing tab B: got %p want %p", tabA.tree.runChooserAnchor, runAnchorA)
		}
		if _, ok := tabA.tree.runChooserAnchor.Bounds(); !ok {
			t.Fatal("tab A runChooserAnchor lost attached bounds after closing tab B")
		}
		// Verify Git Branches popup uses A's branchWidgetAnchor.
		wb.runAction(gitBranchesID)
	})
	app.Settle()

	app.Post(func() {
		if wb.branchDialog == nil || wb.branchDialog.anchor != branchAnchorA {
			t.Fatalf("branchDialog.anchor = %p, want tab A anchor %p", wb.branchDialog.anchor, branchAnchorA)
		}
		wb.openDialog.Set("")
		wb.toggleRunChooser(runChooserSelect)
	})
	app.Settle()
	app.WaitFor("id:run-chooser", 5*time.Second)

	app.Post(func() {
		wb.toggleRunChooser(runChooserClosed)
	})
	app.Settle()
}

func TestLeaveProjectDisposesAllProjectTabHolders(t *testing.T) {
	parent := t.TempDir()
	projA := setupSmallGitProjectFixture(t, parent, "leave-alpha")
	projB := setupSmallGitProjectFixture(t, parent, "leave-beta")

	var wb *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		wb = newWorkbench(cx)
		trustProjectPath(t, wb, projA)
		wb.openProject(projA)
		return wb.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}),
		nsgotest.Size(1280, 800), nsgotest.PendingAlerts())

	app.WaitFor("id:run.configurations", 10*time.Second)

	app.Post(func() {
		trustProjectPath(t, wb, projB)
		wb.openProjectInTab(projB)
	})
	app.Settle()
	app.WaitFor("id:project-tabs >> role:tab leave-beta", 10*time.Second)

	var tabs []*projectTab
	app.Post(func() {
		tabs = append(tabs, wb.projectTabs.Get()...)
		if len(tabs) != 2 {
			t.Fatalf("expected 2 tabs before leaveProject, got %d", len(tabs))
		}
		for _, pt := range tabs {
			if pt.content == nil || pt.toolbarLeft == nil || pt.toolbarRight == nil {
				t.Fatalf("expected all 3 holders populated for %s before leaveProject, got content=%v left=%v right=%v",
					filepath.Base(pt.tree.root.Path), pt.content != nil, pt.toolbarLeft != nil, pt.toolbarRight != nil)
			}
		}
		wb.leaveProject()
	})
	app.Settle()

	for _, pt := range tabs {
		if pt.content != nil || pt.toolbarLeft != nil || pt.toolbarRight != nil {
			t.Fatalf("expected leaveProject to dispose all holders for %s, got content=%v left=%v right=%v",
				filepath.Base(pt.tree.root.Path), pt.content != nil, pt.toolbarLeft != nil, pt.toolbarRight != nil)
		}
	}
}

func TestKeptAliveToolbarUpdatesLabelsOnLocaleSwitch(t *testing.T) {
	parent := t.TempDir()
	projA := setupSmallGitProjectFixture(t, parent, "locale-alpha")
	projB := setupSmallGitProjectFixture(t, parent, "locale-beta")

	var wb *workbench
	var rootCX *core.Scope
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		rootCX = cx
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		wb = newWorkbench(cx)
		trustProjectPath(t, wb, projA)
		wb.openProject(projA)
		return wb.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}),
		nsgotest.Size(1280, 800), nsgotest.PendingAlerts())

	app.WaitFor("id:git.branch", 10*time.Second)
	app.WaitFor("id:run.configurations", 10*time.Second)

	// Open B then switch back to A so A's toolbar Holders have survived a keep-alive cycle.
	app.Post(func() {
		trustProjectPath(t, wb, projB)
		wb.openProjectInTab(projB)
	})
	app.Settle()
	app.WaitFor("id:project-tabs >> role:tab locale-beta", 10*time.Second)

	app.Post(func() {
		for _, pt := range wb.projectTabs.Get() {
			if filepath.Base(pt.tree.root.Path) == "locale-alpha" {
				wb.switchProjectTab(pt)
				break
			}
		}
	})
	app.Settle()

	// Switch locale to zh-Hans without switching tabs or remounting the toolbar Holders.
	var wantRunCfgZH, wantRunZH, wantBranchesZH string
	app.Post(func() {
		rootCX.SetLocale("zh-Hans")
		tr := locales.For(rootCX)
		wantRunCfgZH = tr.RunDebugConfigurations()
		wantRunZH = tr.Run()
		wantBranchesZH = tr.GitBranches()
	})
	app.Settle()

	if got := app.Find("id:run.configurations").Props.Label; got != wantRunCfgZH {
		t.Fatalf("run.configurations label after locale switch = %q, want %q", got, wantRunCfgZH)
	}
	if got := app.Find("id:run.start").Props.Label; got != wantRunZH {
		t.Fatalf("run.start label after locale switch = %q, want %q", got, wantRunZH)
	}
	if got := app.Find("id:git.branch").Props.Label; got != wantBranchesZH {
		t.Fatalf("git.branch label after locale switch = %q, want %q", got, wantBranchesZH)
	}

	// Ensure gitOperationWidget updates locale dynamically as well when a conflict state is shown.
	var wantResolveZH string
	app.Post(func() {
		tree := wb.project.Get()
		tree.git.conflicts.Set(gitOperationState{
			context:    workspace.GitConflictContext{Operation: "merge"},
			unresolved: 1,
		})
		wantResolveZH = locales.For(rootCX).GitResolveConflicts()
	})
	app.Settle()

	if got := app.Find("id:git.operation.conflicts").Props.Label; got != wantResolveZH {
		t.Fatalf("git.operation.conflicts label after locale switch = %q, want %q", got, wantResolveZH)
	}
}
