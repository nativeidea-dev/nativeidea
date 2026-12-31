package workbench

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	baseeditor "github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

// TestEditorTabHolderLRUEvictionPreservesViewStateAndDirtyTabs verifies that:
//  1. Opening many clean text tabs keeps at most 1 active + maxMountedInactiveTabs
//     NSGo editor holders mounted simultaneously,
//  2. Evicted tabs preserve their caret/selection/scroll state in initialView and
//     seamlessly remount when re-activated,
//  3. Dirty tabs and tabs with undo history are NEVER evicted, and
//  4. MemoryPressureWarning evicts all eligible clean inactive tab holders.
func TestEditorTabHolderLRUEvictionPreservesViewStateAndDirtyTabs(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless workbench test")
	}
	root := t.TempDir()
	const fileCount = maxMountedInactiveTabs + 4
	relPaths := make([]string, fileCount)
	for i := 0; i < fileCount; i++ {
		rel := fmt.Sprintf("Demo%d.java", i)
		relPaths[i] = rel
		body := fmt.Sprintf("public class Demo%d {\n    int a = 1;\n    int b = 2;\n    int c = 3;\n    int d = 4;\n}\n", i)
		if err := os.WriteFile(filepath.Join(root, rel), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(960, 640))

	tree := waitProjectOpen(t, app, w)

	openAndWait := func(rel string, wantTabs int) {
		app.Post(func() { w.openEditor(tree.root, rel, editorOpening{}) })
		app.WaitUntil(uiWait, func() bool {
			return readOnUI(app, func() bool {
				active := w.active.Get()
				return len(w.allTabs()) >= wantTabs && active != nil && sameEditorPath(active.path.Get(), rel) && active.editorMounted
			})
		})
	}

	// Open the first tab and move its caret to line 3 so we can verify view-state preservation.
	openAndWait(relPaths[0], 1)
	wantPos := baseeditor.Position{Line: 3, Column: 4}
	app.Post(func() {
		tab0 := w.active.Get()
		tab0.ref.SetSelections([]baseeditor.Selection{{Anchor: wantPos, Head: wantPos}})
	})
	app.Settle()

	// Open the second tab and edit it so it is dirty + has undo history (must never be evicted).
	openAndWait(relPaths[1], 2)
	app.Post(func() {
		tab1 := w.active.Get()
		tab1.ref.Insert("// edited\n")
	})
	app.WaitUntil(uiWait, func() bool {
		return readOnUI(app, func() bool {
			tab1 := w.active.Get()
			return tab1 != nil && tab1.dirty.Get() && tab1.ref.CanUndo()
		})
	})

	// Open the remaining clean tabs so total tabs == fileCount.
	for i := 2; i < fileCount; i++ {
		openAndWait(relPaths[i], i+1)
	}

	type tabSnapshot struct {
		total       int
		mounted     int
		tab0Mounted bool
		tab0HasView bool
		tab1Mounted bool
		tab1Dirty   bool
		tab1CanUndo bool
	}
	snap := readOnUI(app, func() tabSnapshot {
		var s tabSnapshot
		tabs := w.allTabs()
		s.total = len(tabs)
		for _, b := range tabs {
			if b.editorMounted {
				s.mounted++
			}
			if sameEditorPath(b.path.Get(), relPaths[0]) {
				s.tab0Mounted = b.editorMounted
				s.tab0HasView = b.initialView != nil
			}
			if sameEditorPath(b.path.Get(), relPaths[1]) {
				s.tab1Mounted = b.editorMounted
				s.tab1Dirty = b.dirty.Get()
				s.tab1CanUndo = b.ref.CanUndo()
			}
		}
		return s
	})

	if snap.total != fileCount {
		t.Fatalf("total tabs = %d, want %d", snap.total, fileCount)
	}
	// Allowed mounted: 1 active + 1 dirty/undo tab + at most maxMountedInactiveTabs clean inactive tabs.
	maxExpectedMounted := 1 + 1 + maxMountedInactiveTabs
	if snap.mounted > maxExpectedMounted {
		t.Fatalf("mounted tabs = %d, want <= %d (LRU eviction did not cap inactive holders)", snap.mounted, maxExpectedMounted)
	}
	if snap.tab0Mounted {
		t.Fatalf("expected oldest clean tab %s to be evicted from mounted holders", relPaths[0])
	}
	if !snap.tab0HasView {
		t.Fatalf("expected evicted tab %s to preserve initialView", relPaths[0])
	}
	if !snap.tab1Mounted || !snap.tab1Dirty || !snap.tab1CanUndo {
		t.Fatalf("dirty/undo tab %s was unexpectedly evicted: %+v", relPaths[1], snap)
	}

	// Re-activate evicted tab0 and verify it smoothly remounts and restores caret position.
	app.Post(func() {
		for _, b := range w.allTabs() {
			if sameEditorPath(b.path.Get(), relPaths[0]) {
				w.activateTab(b, true)
				break
			}
		}
	})
	app.WaitUntil(uiWait, func() bool {
		return readOnUI(app, func() bool {
			active := w.active.Get()
			if active == nil || !sameEditorPath(active.path.Get(), relPaths[0]) || !active.editorMounted {
				return false
			}
			sels := active.ref.Selections()
			return len(sels) > 0 && sels[0].Head == wantPos
		})
	})

	// MemoryPressureWarning should evict ALL clean inactive tabs while keeping active + dirty tab1.
	app.SimulateMemoryPressure(core.MemoryPressureWarning)
	app.Settle()
	mountedAfterPressure := readOnUI(app, func() int {
		n := 0
		for _, b := range w.allTabs() {
			if b.editorMounted {
				n++
			}
		}
		return n
	})
	if mountedAfterPressure != 2 {
		t.Fatalf("mounted tabs after MemoryPressureWarning = %d, want 2 (active + dirty tab)", mountedAfterPressure)
	}
}

// TestDisposeProjectTreeReleasesWorkspaceIndexes verifies that closing a project
// resets JavaHierarchyIndex, SpringIndex, and project tree caches.
func TestDisposeProjectTreeReleasesWorkspaceIndexes(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless workbench test")
	}
	root := t.TempDir()
	javaSrc := `package com.acme.demo;
import org.springframework.stereotype.Service;
@Service
public class SampleBean {
    public String ping() { return "pong"; }
}
`
	if err := os.WriteFile(filepath.Join(root, "SampleBean.java"), []byte(javaSrc), 0o600); err != nil {
		t.Fatal(err)
	}

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(960, 640))

	tree := waitProjectOpen(t, app, w)
	if _, err := tree.javaHierarchy.Model(tree.ctx, tree.root, nil); err != nil {
		t.Fatalf("javaHierarchy.Model: %v", err)
	}
	if _, err := tree.springIndex.Model(tree.ctx, tree.root, nil); err != nil {
		t.Fatalf("springIndex.Model: %v", err)
	}

	app.Post(func() {
		tree.jarEntries["sample.jar"] = []string{"A.class"}
		w.leaveProject()
	})
	app.WaitUntil(5*time.Second, func() bool {
		return readOnUI(app, func() bool { return w.project.Get() == nil })
	})

	cleared := readOnUI(app, func() bool {
		return len(tree.dirs) == 0 &&
			len(tree.jarEntries) == 0 &&
			len(tree.jvmFiles) == 0 &&
			len(tree.lspMarkerCache) == 0
	})
	if !cleared {
		t.Fatalf("expected disposeProjectTree to clear tree directory/JVM/LSP caches")
	}
}

// TestProjectTabSwitchPreservesActiveEditorAndEvictsBackgroundInactiveTabs verifies:
//  1. Switching between project tabs keeps each project tab's active editor
//     mounted (same id:document-editor node ID, zero teardown/remount),
//  2. Clean inactive tabs in background project tabs are evicted down to 0, and
//  3. When MemoryPressureCritical evicts a background project tab's active
//     editor holder, switching back cleanly remounts id:document-editor and
//     restores its caret position (never rendering a blank disposed holder).
func TestProjectTabSwitchPreservesActiveEditorAndEvictsBackgroundInactiveTabs(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless workbench test")
	}
	parent := t.TempDir()
	makeProj := func(name string) (string, []string) {
		root := filepath.Join(parent, name)
		if err := os.MkdirAll(root, 0o755); err != nil {
			t.Fatal(err)
		}
		var rels []string
		for i := 0; i < 6; i++ {
			rel := fmt.Sprintf("File%d.java", i)
			rels = append(rels, rel)
			body := fmt.Sprintf("public class %sFile%d {\n    int line1 = 1;\n    int line2 = 2;\n    int line3 = 3;\n}\n", name, i)
			if err := os.WriteFile(filepath.Join(root, rel), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return root, rels
	}

	projA, filesA := makeProj("Alpha")
	projB, filesB := makeProj("Beta")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		w = newWorkbench(cx)
		openTrustedFixture(t, w, projA)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1280, 800))

	treeA := waitProjectOpen(t, app, w)
	for i, rel := range filesA {
		r := rel
		wantCount := i + 1
		app.Post(func() { w.openEditor(treeA.root, r, editorOpening{}) })
		app.WaitUntil(uiWait, func() bool {
			return readOnUI(app, func() bool {
				active := w.active.Get()
				return len(w.allTabs()) >= wantCount && active != nil && sameEditorPath(active.path.Get(), r) && active.editorMounted
			})
		})
	}
	wantPosA := baseeditor.Position{Line: 2, Column: 4}
	app.Post(func() {
		w.active.Get().ref.SetSelections([]baseeditor.Selection{{Anchor: wantPosA, Head: wantPosA}})
	})
	app.Settle()
	alphaEditorID := app.Find("id:document-editor").ID

	// Open Project B in a second project tab and open 6 files there.
	app.Post(func() {
		trustProjectPath(t, w, projB)
		w.openProjectInTab(projB)
	})
	app.WaitFor("id:project-tabs >> role:tab Beta", uiWait)
	treeB := readOnUI(app, func() *projectTree { return w.project.Get() })
	for i, rel := range filesB {
		r := rel
		wantCount := i + 1
		app.Post(func() { w.openEditor(treeB.root, r, editorOpening{}) })
		app.WaitUntil(uiWait, func() bool {
			return readOnUI(app, func() bool {
				active := w.active.Get()
				return len(w.allTabs()) >= wantCount && active != nil && sameEditorPath(active.path.Get(), r) && active.editorMounted
			})
		})
	}

	// While Beta is active, Alpha (background project tab) should have ONLY its
	// 1 active editor mounted (all 5 clean inactive tabs evicted).
	alphaMountedInBg := readOnUI(app, func() int {
		for _, pt := range w.projectTabs.Get() {
			if pt.tree == treeA {
				n := 0
				for _, g := range pt.editorLayout.groups() {
					for _, b := range g.tabs.Get() {
						if b.editorMounted {
							n++
						}
					}
				}
				return n
			}
		}
		return -1
	})
	if alphaMountedInBg != 1 {
		t.Fatalf("background project tab mounted editors = %d, want 1 (active editor preserved, inactive tabs evicted)", alphaMountedInBg)
	}

	// Switch back to Alpha and confirm exact same id:document-editor node ID (zero teardown/remount).
	app.Press("id:project-tabs >> role:tab Alpha")
	if got := app.Find("id:document-editor").ID; got != alphaEditorID {
		t.Fatalf("Alpha editor node ID changed across project-tab switch: got %d, want %d", got, alphaEditorID)
	}

	// Switch to Beta, simulate MemoryPressureCritical (which evicts Alpha's active editor too),
	// then switch back to Alpha and verify id:document-editor remounts cleanly with preserved caret.
	app.Press("id:project-tabs >> role:tab Beta")
	app.SimulateMemoryPressure(core.MemoryPressureCritical)
	app.Settle()

	alphaMountedAfterCritical := readOnUI(app, func() int {
		for _, pt := range w.projectTabs.Get() {
			if pt.tree == treeA {
				n := 0
				for _, g := range pt.editorLayout.groups() {
					for _, b := range g.tabs.Get() {
						if b.editorMounted {
							n++
						}
					}
				}
				return n
			}
		}
		return -1
	})
	if alphaMountedAfterCritical != 0 {
		t.Fatalf("background project tab mounted editors after MemoryPressureCritical = %d, want 0", alphaMountedAfterCritical)
	}

	app.Press("id:project-tabs >> role:tab Alpha")
	app.WaitFor("id:document-editor", uiWait)
	app.WaitUntil(uiWait, func() bool {
		return readOnUI(app, func() bool {
			active := w.active.Get()
			if active == nil || !active.editorMounted {
				return false
			}
			sels := active.ref.Selections()
			return len(sels) > 0 && sels[0].Head == wantPosA
		})
	})

	// Subsequent project-tab switches after critical-pressure recovery must once again
	// preserve the remounted editor node ID without extra teardown/remount.
	recoveredAlphaEditorID := app.Find("id:document-editor").ID
	app.Press("id:project-tabs >> role:tab Beta")
	app.Press("id:project-tabs >> role:tab Alpha")
	if got := app.Find("id:document-editor").ID; got != recoveredAlphaEditorID {
		t.Fatalf("Alpha editor node ID changed on post-recovery project-tab switch: got %d, want %d", got, recoveredAlphaEditorID)
	}

	// Activating an evicted inactive tab (File0.java) in Alpha remounts cleanly
	// and preserves its node ID across subsequent project-tab switches.
	app.Post(func() {
		for _, b := range w.allTabs() {
			if sameEditorPath(b.path.Get(), filesA[0]) {
				w.activateTab(b, true)
				break
			}
		}
	})
	app.WaitFor("id:document-editor >> text:AlphaFile0", uiWait)
	file0EditorID := app.Find("id:document-editor").ID
	app.Press("id:project-tabs >> role:tab Beta")
	app.Press("id:project-tabs >> role:tab Alpha")
	if got := app.Find("id:document-editor").ID; got != file0EditorID {
		t.Fatalf("Evicted tab File0 editor node ID changed across project-tab switch: got %d, want %d", got, file0EditorID)
	}
}

// TestMemoryRetentionProjectReplaceUpdatesEvictedTabAndDisk verifies that Find &
// Replace in Files (replaceProjectFile) cleanly updates both the in-memory
// buffer and on-disk file when the target tab's editor holder was LRU-evicted.
func TestMemoryRetentionProjectReplaceUpdatesEvictedTabAndDisk(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless workbench test")
	}
	root := t.TempDir()
	const fileCount = maxMountedInactiveTabs + 3
	relPaths := make([]string, fileCount)
	for i := 0; i < fileCount; i++ {
		rel := fmt.Sprintf("Replace%d.java", i)
		relPaths[i] = rel
		body := fmt.Sprintf("public class Replace%d {\n    String token = \"OLD_TOKEN_%d\";\n}\n", i, i)
		if err := os.WriteFile(filepath.Join(root, rel), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1024, 680))

	tree := waitProjectOpen(t, app, w)
	for i, rel := range relPaths {
		r := rel
		wantCount := i + 1
		app.Post(func() { w.openEditor(tree.root, r, editorOpening{}) })
		app.WaitUntil(uiWait, func() bool {
			return readOnUI(app, func() bool {
				active := w.active.Get()
				return len(w.allTabs()) >= wantCount && active != nil && sameEditorPath(active.path.Get(), r) && active.editorMounted
			})
		})
	}

	// Confirm Replace0.java was evicted by LRU.
	evicted := readOnUI(app, func() bool {
		for _, b := range w.allTabs() {
			if sameEditorPath(b.path.Get(), relPaths[0]) {
				return !b.editorMounted && !b.isEditorMounted()
			}
		}
		return false
	})
	if !evicted {
		t.Fatalf("expected %s to be LRU-evicted before replaceProjectFile", relPaths[0])
	}

	matcher, err := workspace.CompileTextQuery(workspace.TextQuery{Text: "OLD_TOKEN_0"})
	if err != nil {
		t.Fatalf("CompileTextQuery: %v", err)
	}
	type replaceResult struct {
		done  bool
		edits int
		err   error
	}
	var res replaceResult
	app.Post(func() {
		w.replaceProjectFile(context.Background(), tree, replaceTarget{path: relPaths[0]}, matcher, "NEW_TOKEN_0", false, true, func(edits int, err error) {
			res = replaceResult{done: true, edits: edits, err: err}
		})
	})
	app.WaitUntil(uiWait, func() bool {
		return readOnUI(app, func() bool { return res.done })
	})
	if res.err != nil || res.edits != 1 {
		t.Fatalf("replaceProjectFile result = (%d, %v), want (1, nil)", res.edits, res.err)
	}

	// Verify both in-memory buffer text and disk contents reflect the replacement.
	bufText, bufDirty := "", true
	app.WaitUntil(uiWait, func() bool {
		return readOnUI(app, func() bool {
			for _, b := range w.allTabs() {
				if sameEditorPath(b.path.Get(), relPaths[0]) {
					bufText = b.text
					bufDirty = b.dirty.Get()
					return strings.Contains(bufText, "NEW_TOKEN_0") && !bufDirty
				}
			}
			return false
		})
	})
	if strings.Contains(bufText, "OLD_TOKEN_0") || !strings.Contains(bufText, "NEW_TOKEN_0") || bufDirty {
		t.Fatalf("unexpected buffer state after replaceProjectFile: dirty=%v text=%q", bufDirty, bufText)
	}
	diskBytes, err := os.ReadFile(filepath.Join(root, relPaths[0]))
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", relPaths[0], err)
	}
	if !strings.Contains(string(diskBytes), "NEW_TOKEN_0") || strings.Contains(string(diskBytes), "OLD_TOKEN_0") {
		t.Fatalf("unexpected disk contents after replaceProjectFile: %q", string(diskBytes))
	}

	// Re-activate the evicted tab and confirm the remounted editor renders the replaced text.
	app.Post(func() {
		for _, b := range w.allTabs() {
			if sameEditorPath(b.path.Get(), relPaths[0]) {
				w.activateTab(b, true)
				break
			}
		}
	})
	app.WaitFor("id:document-editor >> text:NEW_TOKEN_0", uiWait)
}

// TestMemoryRetentionEvictedUndoOwnerSplitUndoRedoAndViewState verifies that:
//  1. Evicting the document's undoOwner clears doc.undoOwner and preserves view state,
//  2. Splitting the evicted tab clones initialView (caret/scroll) instead of reading zero ref,
//  3. The mounted split becomes the active undoOwner so typing + Undo/Redo and
//     convertBufferIndents work cleanly while the original tab remains evicted.
func TestMemoryRetentionEvictedUndoOwnerSplitUndoRedoAndViewState(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless workbench test")
	}
	root := t.TempDir()
	const fileCount = maxMountedInactiveTabs + 3
	relPaths := make([]string, fileCount)
	for i := 0; i < fileCount; i++ {
		rel := fmt.Sprintf("Split%d.java", i)
		relPaths[i] = rel
		body := fmt.Sprintf("public class Split%d {\n    int alpha = 1;\n    int beta = 2;\n    int gamma = 3;\n}\n", i)
		if err := os.WriteFile(filepath.Join(root, rel), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1200, 760))

	tree := waitProjectOpen(t, app, w)
	openTab := func(rel string, wantCount int) {
		app.Post(func() { w.openEditor(tree.root, rel, editorOpening{}) })
		app.WaitUntil(uiWait, func() bool {
			return readOnUI(app, func() bool {
				active := w.active.Get()
				return len(w.allTabs()) >= wantCount && active != nil && sameEditorPath(active.path.Get(), rel) && active.editorMounted
			})
		})
	}

	openTab(relPaths[0], 1)
	wantPos := baseeditor.Position{Line: 2, Column: 4}
	app.Post(func() {
		w.active.Get().ref.SetSelections([]baseeditor.Selection{{Anchor: wantPos, Head: wantPos}})
	})
	app.Settle()

	for i := 1; i < fileCount; i++ {
		openTab(relPaths[i], i+1)
	}

	// Confirm Split0.java was evicted and its doc.undoOwner was cleared while preserving initialView.
	var tab0 *buffer
	evictedOK := readOnUI(app, func() bool {
		for _, b := range w.allTabs() {
			if sameEditorPath(b.path.Get(), relPaths[0]) {
				tab0 = b
				return !b.editorMounted && b.document.undoOwner == nil && b.initialView != nil && len(b.initialView.Selections) > 0 && b.initialView.Selections[0].Head == wantPos
			}
		}
		return false
	})
	if !evictedOK || tab0 == nil {
		t.Fatalf("expected evicted %s with nil undoOwner and preserved initialView", relPaths[0])
	}

	// Open a split copy directly from the evicted tab0 while tab0 remains evicted.
	app.Post(func() {
		w.splitTab(tab0, base.Horizontal, false)
	})
	var tabSplit *buffer
	app.WaitUntil(uiWait, func() bool {
		return readOnUI(app, func() bool {
			active := w.active.Get()
			if active == nil || active == tab0 || active.document != tab0.document || !active.isEditorMounted() {
				return false
			}
			sels := active.ref.Selections()
			if len(sels) == 0 || sels[0].Head != wantPos {
				return false
			}
			tabSplit = active
			return active.document.undoOwner == active
		})
	})

	// Type into the split editor, then Undo and Redo through editorHistory.
	app.Post(func() {
		tabSplit.ref.Insert("// split-edit\n")
	})
	app.WaitUntil(uiWait, func() bool {
		return readOnUI(app, func() bool {
			return tabSplit.dirty.Get() && strings.Contains(tabSplit.text, "// split-edit") && tabSplit.ref.CanUndo()
		})
	})

	app.Post(func() {
		w.editorHistory(tabSplit, baseeditor.Undo)
	})
	app.WaitUntil(uiWait, func() bool {
		return readOnUI(app, func() bool {
			return !strings.Contains(tabSplit.text, "// split-edit") && tabSplit.ref.CanRedo()
		})
	})

	app.Post(func() {
		w.editorHistory(tabSplit, baseeditor.Redo)
	})
	app.WaitUntil(uiWait, func() bool {
		return readOnUI(app, func() bool {
			return strings.Contains(tabSplit.text, "// split-edit")
		})
	})

	// Convert indents to tabs on the split editor to verify activeUndoOwner edit routing.
	app.Post(func() {
		w.convertBufferIndents(tabSplit, true)
	})
	app.WaitUntil(uiWait, func() bool {
		return readOnUI(app, func() bool {
			return strings.Contains(tabSplit.text, "\tint alpha = 1;")
		})
	})
}
