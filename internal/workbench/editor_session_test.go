package workbench

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestReopenEditorGroups(t *testing.T) {
	app, path, input := editorFixture(t)
	raw := strings.Repeat("line\n", 100)
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	chooseActionByID(t, app, "document.reload")
	app.WaitFor("id:document-editor >> text:line >> nth=0", uiWait)
	app.DoublePress("id:folder-entries >> text:other.go")
	app.WaitFor("role:tab other.go", uiWait)
	app.Press("role:tab note.txt")
	app.RightClick("role:tab note.txt")
	chooseWorkbenchMenu(app, "Pin Tab")
	jump := func(coords string) {
		t.Helper()
		const field = "id:goto-line.coordinates"
		app.Key("mod+l")
		app.WaitFor(field, uiWait)
		app.Clear(field)
		app.Type(field, coords)
		app.Submit(field)
		app.WaitUntil(uiWait, func() bool { return !app.Exists(field) && app.Find("id:caret-position").Text == coords })
	}
	jump("45:2")
	app.ChooseMenu("Window", "Editor Tabs", "Split Right")
	const group = "id:editor-group"
	const left = group + " >> nth=0"
	const right = group + " >> nth=1"
	app.WaitFor(right+" >> "+input, uiWait)
	jump("85:3")
	app.Press("id:project.toggle")
	app.WaitForGone("id:project-pane", uiWait)
	app.ChooseMenu("File", "Close Project")
	app.WaitFor("id:welcome", uiWait)
	app.Submit("id:recent.search")
	app.WaitFor(right+" >> role:tab note.txt", uiWait)
	if app.Exists("id:project-pane") {
		t.Fatal("reopening the project showed its hidden Project tool window")
	}
	app.Find(left + ` >> role:tab "note.txt Pinned"`)
	app.Find(left + " >> role:tab other.go")
	app.WaitUntil(uiWait, func() bool {
		return app.Find(right+" >> "+input).Focused && app.Find("id:caret-position").Text == "85:3"
	})
	app.ChooseMenu("Window", "Editor Tabs", "Go to Previous Splitter")
	app.WaitUntil(uiWait, func() bool {
		return app.Find(left+" >> "+input).Focused && app.Find("id:caret-position").Text == "45:2"
	})
	app.ChooseMenu("File", "Close Project")
	app.WaitFor("id:welcome", uiWait)
	if err := os.Remove(filepath.Join(filepath.Dir(path), "other.go")); err != nil {
		t.Fatal(err)
	}
	app.Submit("id:recent.search")
	app.WaitFor(right+" >> role:tab note.txt", uiWait)
	if app.Exists(left + " >> role:tab other.go") {
		t.Fatal("restored a tab for a missing file")
	}
	diskEquals(t, path, raw)
}

func TestEditorSessionRestoreAppliesScrollAfterViewportLayout(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("inspects workbench state directly on the headless engine goroutine")
	}

	root := t.TempDir()
	var src strings.Builder
	src.WriteString("package demo;\n\npublic class SampleService {\n")
	for i := 4; i <= 160; i++ {
		fmt.Fprintf(&src, "    public int lineValue%03d() { return %d; }\n", i, i)
	}
	src.WriteString("}\n")
	writeSearchFixture(t, root, "SampleService.java", src.String())

	var wb *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		wb = newWorkbench(cx)
		return wb.view()
	}, nsgotest.Size(1120, 760), nsgotest.Environment(core.Environment{OS: core.OSMacOS}))

	app.Post(func() { wb.loadProject(root, false, nil, false) })
	app.WaitFor("id:project-trust.accept", uiWait)
	app.Press("id:project-trust.accept")
	app.WaitFor("id:folder-entries >> text:SampleService.java", uiWait)
	app.DoublePress("id:folder-entries >> text:SampleService.java")
	app.WaitFor("id:document-editor", uiWait)

	// Scroll to line 75 (middle of the class body) and save the session.
	var (
		hasBuffer   bool
		savedScroll core.Point
	)
	app.Post(func() {
		b := wb.active.Get()
		if b == nil {
			return
		}
		hasBuffer = true
		b.ref.SetSelections([]editor.Selection{{
			Anchor: editor.Position{Line: 74, Column: 4},
			Head:   editor.Position{Line: 74, Column: 4},
		}})
		b.ref.SetScrollOffset(core.Point{Y: 60 * 20})
		savedScroll = b.ref.ScrollOffset()
		wb.saveEditorSession()
	})
	app.Settle()
	if !hasBuffer {
		t.Fatal("expected active SampleService.java buffer")
	}
	if savedScroll.Y <= 0 {
		t.Fatalf("expected non-zero scroll offset, got %+v", savedScroll)
	}

	// Close and reopen the project so the session restores the scrolled file.
	app.ChooseMenu("File", "Close Project")
	app.WaitFor("id:welcome", uiWait)
	app.Submit("id:recent.search")
	app.WaitFor("id:document-editor", uiWait)
	app.WaitFor("id:editor-sticky-line >> text:public class SampleService", uiWait)

	// Verify scroll offset, lastScroll sync, visible range, and rendered rows
	// (gutter line numbers + text) across the restored viewport.
	var (
		restoredHasBuf  bool
		initialViewLeft bool
		gotScroll       core.Point
		gotLastScroll   core.Point
		gotVisible      editor.Range
	)
	app.Post(func() {
		b := wb.active.Get()
		if b == nil {
			return
		}
		restoredHasBuf = true
		initialViewLeft = b.initialView != nil
		gotScroll = b.ref.ScrollOffset()
		gotLastScroll = b.lastScroll
		gotVisible = b.ref.VisibleRange()
	})
	app.Settle()
	if !restoredHasBuf {
		t.Fatal("expected restored active buffer")
	}
	if initialViewLeft {
		t.Fatal("expected initialView to be applied on viewport layout")
	}
	if gotScroll != savedScroll {
		t.Fatalf("restored ScrollOffset = %+v, want %+v", gotScroll, savedScroll)
	}
	if gotLastScroll != gotScroll {
		t.Fatalf("lastScroll = %+v, want %+v", gotLastScroll, gotScroll)
	}
	if gotVisible.End.Line <= gotVisible.Start.Line+10 {
		t.Fatalf("restored VisibleRange = %+v, expected full viewport span", gotVisible)
	}
	app.Find("id:document-editor >> text:lineValue065")
	app.Find("id:document-editor >> text:lineValue075")
	app.Find(`id:editor-gutter >> text:"65"`)
	app.Find(`id:editor-gutter >> text:"75"`)

	// Also verify that an oversized saved scroll offset (e.g. if the file shrank
	// on disk before restart) is clamped against the real viewport height rather
	// than against an uninitialized 0-height viewport.
	app.ChooseMenu("File", "Close Project")
	app.WaitFor("id:welcome", uiWait)
	app.Post(func() {
		sessions := wb.sessions.GetUntracked()
		sess := sessions[root]
		sess.Layout.Tabs[0].View.Scroll = core.Point{Y: 999999}
		sessions[root] = sess
		_ = wb.sessions.Set(sessions)
	})
	app.Settle()
	app.Submit("id:recent.search")
	app.WaitFor("id:document-editor", uiWait)
	var reclamped core.Point
	app.Post(func() {
		b := wb.active.Get()
		if b == nil {
			return
		}
		gotScroll = b.ref.ScrollOffset()
		// Re-calling SetScrollOffset with the same huge Y after layout must
		// produce the exact same clamped offset (proving viewport height was
		// already populated when initialView restored).
		b.ref.SetScrollOffset(core.Point{Y: 999999})
		reclamped = b.ref.ScrollOffset()
	})
	app.Settle()
	if gotScroll != reclamped || gotScroll.Y <= 0 {
		t.Fatalf("restored scroll %+v was not clamped with real viewport (reclamped %+v)", gotScroll, reclamped)
	}
}
