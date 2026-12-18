//go:build darwin

package workbench

import (
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestMultiProjectTabBarNativeMacOS(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires a native macOS test window")
	}
	parent := t.TempDir()
	p1 := filepath.Join(parent, "nativeidea")
	p2 := filepath.Join(parent, "djeasyorder")
	p3 := filepath.Join(parent, "dj-entity-recognition")
	writeSearchFixture(t, p1, "main.go", "package main\n\nimport \"fmt\"\n\nfunc main() {\n\tfmt.Println(\"NativeIDEA\")\n}\n")
	writeSearchFixture(t, p2, "order.go", "package order\n\ntype Order struct {\n\tID     string\n\tAmount int\n}\n")
	writeSearchFixture(t, p3, "recognizer.go", "package entity\n\ntype Entity struct {\n\tLabel string\n\tScore float64\n}\n\nfunc Recognize(text string) []Entity {\n\treturn nil\n}\n")

	var w *workbench
	app := nsgotest.StartApp(t, func(scope *core.Scope) {
		nsgo.SetMainView(scope, func(cx *core.Scope) core.Node {
			cx.SetLocale("en")
			cx.ProvideStorage(t.Name(), 0)
			cx.Storage().Clear()
			registerWorkbenchFonts(cx)
			w = newWorkbench(cx)
			w.windowOwner = scope
			w.setAppearance(islandsDark)
			// Pre-trust all 3 temp fixtures.
			trust := w.projectTrust.Get()
			if trust.Projects == nil {
				trust.Projects = map[string]bool{}
			}
			for _, dir := range []string{p1, p2, p3} {
				if canonical, err := filepath.EvalSymlinks(dir); err == nil {
					trust.Projects[canonical] = true
				}
			}
			trust.Initialized = true
			_ = w.projectTrust.Set(trust)
			w.openProject(p1)
			return w.view()
		})
	}, nsgotest.Size(1200, 760), nsgotest.PendingAlerts())

	// Single project: tab bar must stay hidden.
	app.WaitFor("id:folder-entries >> text:main.go", uiWait)
	if app.Exists("id:project-tabs") {
		t.Fatal("project tab bar should be hidden when only 1 project is open")
	}
	app.DoublePress("id:folder-entries >> text:main.go")
	app.WaitFor("id:document-editor", uiWait)

	// Open 2nd project in tab.
	app.Post(func() { w.openProjectInTab(p2) })
	app.WaitFor("id:project-tabs", uiWait)
	app.WaitFor("id:folder-entries >> text:order.go", uiWait)
	app.DoublePress("id:folder-entries >> text:order.go")
	app.WaitFor("id:document-editor", uiWait)

	// Open 3rd project in tab (active = dj-entity-recognition, matching Image #1).
	app.Post(func() { w.openProjectInTab(p3) })
	app.WaitFor("id:folder-entries >> text:recognizer.go", uiWait)
	app.DoublePress("id:folder-entries >> text:recognizer.go")
	app.WaitFor("id:document-editor", uiWait)

	tab1 := app.Find("id:project-tabs >> role:tab nativeidea")
	tab2 := app.Find("id:project-tabs >> role:tab djeasyorder")
	tab3 := app.Find("id:project-tabs >> role:tab dj-entity-recognition")
	if tab1.Props.Selected || tab2.Props.Selected || !tab3.Props.Selected {
		t.Fatalf("selected tabs = (%v, %v, %v), want (false, false, true)", tab1.Props.Selected, tab2.Props.Selected, tab3.Props.Selected)
	}
	// Verify all 3 tabs have equal widths across the full bar.
	w1, w2, w3 := tab1.Bounds().Size.Width, tab2.Bounds().Size.Width, tab3.Bounds().Size.Width
	if math.Abs(float64(w1-w2)) > 2 || math.Abs(float64(w2-w3)) > 2 {
		t.Fatalf("project tab widths are not equal: %.1f, %.1f, %.1f", w1, w2, w3)
	}

	app.WaitUntil(uiWait, func() bool { return w.windowTitle == "dj-entity-recognition – recognizer.go" })
	if shotPath := os.Getenv("NATIVEIDEA_MULTI_PROJECT_SCREENSHOT"); shotPath != "" {
		time.Sleep(250 * time.Millisecond)
		captureWindowWithOverlaysPNG(t, "dj-entity-recognition – recognizer.go", shotPath)
	}

	// Click nativeidea tab and verify isolated state switches cleanly.
	app.Press("id:project-tabs >> role:tab nativeidea")
	app.WaitFor("id:folder-entries >> text:main.go", uiWait)
	app.WaitUntil(uiWait, func() bool { return w.windowTitle == "nativeidea – main.go" })

	// Click djeasyorder tab.
	app.Press("id:project-tabs >> role:tab djeasyorder")
	app.WaitFor("id:folder-entries >> text:order.go", uiWait)
	app.WaitUntil(uiWait, func() bool { return w.windowTitle == "djeasyorder – order.go" })

	// Close djeasyorder via File > Close Project: 2 tabs remain.
	app.ChooseMenu("File", "Close Project")
	app.WaitForGone("id:project-tabs >> role:tab djeasyorder", uiWait)
	app.Find("id:project-tabs >> role:tab nativeidea")
	app.Find("id:project-tabs >> role:tab dj-entity-recognition")

	// Close one more tab: only 1 project remains and tab bar hides again.
	app.ChooseMenu("File", "Close Project")
	app.WaitForGone("id:project-tabs", uiWait)
}
