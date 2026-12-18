package workbench

import (
	"path/filepath"
	"testing"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestEditorTabStartDragReorderAndSplitMove(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("drives headless nsgotest desktop ValueDrag sessions")
	}
	dir := t.TempDir()
	writeSearchFixture(t, dir, "alpha.go", "package demo\n\nvar Alpha = 1\n")
	writeSearchFixture(t, dir, "beta.go", "package demo\n\nvar Beta = 2\n")
	writeSearchFixture(t, dir, "gamma.go", "package demo\n\nvar Gamma = 3\n")

	var wb *workbench
	app := startWelcomeFixture(t, func(w *workbench) {
		wb = w
		openTrustedFixture(t, w, dir)
	})
	app.WaitFor("id:project-pane", uiWait)
	for i, name := range []string{"alpha.go", "beta.go", "gamma.go"} {
		file := name
		wantCount := i + 1
		app.Post(func() {
			tree := wb.project.Get()
			wb.openEditor(tree.root, file, editorOpening{inEditor: true})
		})
		app.WaitUntil(uiWait, func() bool { return len(wb.group.Get().tabs.Get()) == wantCount })
	}
	app.WaitFor("id:document-editor", uiWait)

	tabNames := func(g *editorGroup) []string {
		tabs := g.tabs.Get()
		out := make([]string, len(tabs))
		for i, b := range tabs {
			out[i] = filepath.Base(b.path.Get())
		}
		return out
	}

	startTabDrag := func(tabSelector string) *nsgotest.ValueDrag {
		t.Helper()
		b := app.Find(tabSelector).Bounds()
		app.MouseDown(tabSelector, core.MouseButtonLeft)
		app.HoverAt(tabSelector, core.Point{X: b.Size.Width/2 + 16, Y: b.Size.Height / 2})
		return app.ValueDrag()
	}

	// Initial order: alpha.go, beta.go, gamma.go.
	if got := tabNames(wb.group.Get()); len(got) != 3 || got[0] != "alpha.go" || got[1] != "beta.go" || got[2] != "gamma.go" {
		t.Fatalf("initial tab order = %v", got)
	}

	// 1. Start native desktop drag on gamma.go, verify metadata, then cancel — order stays intact.
	drag := startTabDrag(`id:document-tab-slot >> text:gamma.go`)
	if drag.Type() != editorTabDragType || drag.Actions() != desktop.DragActionMove {
		t.Fatalf("unexpected drag metadata: type=%q actions=%v", drag.Type(), drag.Actions())
	}
	res := drag.Cancel()
	if res.Reason != desktop.DragEndCancelled {
		t.Fatalf("cancel result = %+v", res)
	}
	if got := tabNames(wb.group.Get()); got[0] != "alpha.go" || got[1] != "beta.go" || got[2] != "gamma.go" {
		t.Fatalf("order changed after cancel: %v", got)
	}

	// 2. Drag gamma.go onto the left half of alpha.go -> reorders to [gamma.go, alpha.go, beta.go].
	drag = startTabDrag(`id:document-tab-slot >> text:gamma.go`)
	res = drag.DropAt(nil, `id:document-tab-slot >> text:alpha.go`, core.Point{X: 4, Y: 10})
	if res != (desktop.DragResult{Operation: desktop.DragMoved, Reason: desktop.DragEndCompleted}) {
		t.Fatalf("reorder drop result = %+v", res)
	}
	app.WaitUntil(uiWait, func() bool {
		got := tabNames(wb.group.Get())
		return len(got) == 3 && got[0] == "gamma.go" && got[1] == "alpha.go" && got[2] == "beta.go"
	})

	// 3. Split editor right (moving gamma.go) and drag beta.go from left group onto right group's gamma.go tab.
	app.Post(func() { wb.splitTab(wb.group.Get().active.Get(), base.Horizontal, true) })
	app.WaitUntil(uiWait, func() bool { return len(wb.editorLayout.Get().groups()) == 2 })
	groups := wb.editorLayout.Get().groups()
	leftGroup, rightGroup := groups[0], groups[1]

	if got := tabNames(rightGroup); len(got) != 1 || got[0] != "gamma.go" {
		t.Fatalf("rightGroup initial = %v, want [gamma.go]", got)
	}

	drag = startTabDrag(`id:document-tab-slot >> text:beta.go`)
	res = drag.DropAt(nil, `id:document-tab-slot >> text:gamma.go`, core.Point{X: 40, Y: 10})
	if res != (desktop.DragResult{Operation: desktop.DragMoved, Reason: desktop.DragEndCompleted}) {
		t.Fatalf("cross-group drop result = %+v", res)
	}
	app.WaitUntil(uiWait, func() bool {
		lg := tabNames(leftGroup)
		rg := tabNames(rightGroup)
		return len(lg) == 1 && lg[0] == "alpha.go" && len(rg) == 2 && rg[0] == "gamma.go" && rg[1] == "beta.go"
	})
}
