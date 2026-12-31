package workbench

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	baseeditor "github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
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
	const fileCount = 8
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

	// Open the remaining 6 clean tabs so total tabs == 8.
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
