package workbench

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func TestEditorTopBannerNoDeclarationUsesStatusBarWithoutLayoutShift(t *testing.T) {
	for _, tc := range []struct {
		name   string
		locale string
		want   string
	}{
		{name: "zh-CN", locale: "zh-CN", want: locales.In("zh-CN").NoGoDeclaration()},
		{name: "en", locale: "en", want: locales.In("en").NoGoDeclaration()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			const source = "function demo() {\n\treturn missingDeclarationTarget()\n}\n"
			writeSearchFixture(t, root, "demo.js", source)
			var w *workbench
			app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
				cx.ProvideStorage(t.Name(), 0)
				cx.Storage().Clear()
				cx.SetLocale(tc.locale)
				w = newWorkbench(cx)
				openTrustedFixture(t, w, root)
				return w.view()
			}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Locale: tc.locale, Idiom: core.IdiomDesktop}))

			app.WaitFor("id:folder-entries >> text:demo.js", uiWait)
			app.DoublePress("id:folder-entries >> text:demo.js")
			app.WaitFor("id:tab-bar >> role:tab demo.js", uiWait)
			app.WaitFor("id:editor-text >> text:missingDeclarationTarget", uiWait)
			app.Settle()

			islandBefore := app.Find("id:editor-island").Bounds()
			groupBefore := app.Find("id:editor-group").Bounds()
			tabBarBefore := app.Find("id:tab-bar").Bounds()
			statusBefore := app.Find("id:status-bar").Bounds()

			app.Post(func() {
				b := w.active.Get()
				pos := editor.Position{Line: 1, Column: 12}
				b.ref.SetSelections([]editor.Selection{{Anchor: pos, Head: pos}})
				b.caret.Set(pos)
			})
			app.Settle()
			app.Focus("id:document-editor")
			app.Key("mod+b")

			app.WaitFor("id:status-bar.message", uiWait)
			if got := app.Find("id:status-bar.message").Text; got != tc.want {
				t.Fatalf("status-bar.message = %q, want %q", got, tc.want)
			}
			app.Settle()

			if app.Exists("id:document-error") {
				t.Fatalf("top document-error banner should not render above editor tab bar, got %q", app.Find("id:document-error").Text)
			}
			if app.Exists("id:folder-error") {
				t.Fatalf("top folder-error banner should not render above editor tab bar, got %q", app.Find("id:folder-error").Text)
			}
			if alerts := app.Query("id:editor-island >> role:alert"); len(alerts) != 0 {
				t.Fatalf("unexpected alert node inside editor-island: %+v", alerts)
			}
			if got := app.Find("id:tab-bar").Bounds(); got != tabBarBefore {
				t.Fatalf("editor tab bar bounds shifted from %+v to %+v", tabBarBefore, got)
			}
			if got := app.Find("id:editor-group").Bounds(); got != groupBefore {
				t.Fatalf("editor-group bounds shifted from %+v to %+v", groupBefore, got)
			}
			if got := app.Find("id:editor-island").Bounds(); got != islandBefore {
				t.Fatalf("editor-island bounds shifted from %+v to %+v", islandBefore, got)
			}
			if got := app.Find("id:status-bar").Bounds(); got != statusBefore {
				t.Fatalf("status bar bounds shifted from %+v to %+v", statusBefore, got)
			}

			// Transient status message auto-clears after timeout.
			app.Advance(statusMessageTimeout + 100*time.Millisecond)
			app.WaitForGone("id:status-bar.message", uiWait)

			// Trigger again and confirm editing clears the status message immediately.
			app.Key("mod+b")
			app.WaitFor("id:status-bar.message", uiWait)
			app.Commit("id:document-editor", " ")
			app.WaitForGone("id:status-bar.message", uiWait)
		})
	}
}

func TestEditorTopBannerRuntimeErrorsUseNotificationBalloonWithoutLayoutShift(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "note.txt", "hello world\n")
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Locale: "en", Idiom: core.IdiomDesktop}))

	app.WaitFor("id:folder-entries >> text:note.txt", uiWait)
	app.DoublePress("id:folder-entries >> text:note.txt")
	app.WaitFor("id:tab-bar >> role:tab note.txt", uiWait)
	app.Settle()

	islandBefore := app.Find("id:editor-island").Bounds()
	groupBefore := app.Find("id:editor-group").Bounds()
	tabBarBefore := app.Find("id:tab-bar").Bounds()

	// Operational file/tool error surfaces via deduplicated bottom-right notification balloon.
	app.Post(func() {
		w.showWorkbenchError("", "Failed to open fixture.txt: permission denied")
		w.showWorkbenchError("", "Failed to open fixture.txt: permission denied")
	})
	app.WaitFor("id:notifications.balloon >> id:notifications.body", uiWait)
	if balloons := app.Query("id:notifications.balloon"); len(balloons) != 1 {
		t.Fatalf("duplicate workbench errors created %d balloons, want 1", len(balloons))
	}
	if got := app.Find("id:notifications.balloon >> id:notifications.body").Text; got != "Failed to open fixture.txt: permission denied" {
		t.Fatalf("notification body = %q", got)
	}
	if app.Exists("id:document-error") || app.Exists("id:folder-error") {
		t.Fatal("workbench error rendered a top banner instead of a notification balloon")
	}
	if got := app.Find("id:tab-bar").Bounds(); got != tabBarBefore {
		t.Fatalf("editor tab bar bounds shifted on workbench error: before=%+v after=%+v", tabBarBefore, got)
	}
	if got := app.Find("id:editor-group").Bounds(); got != groupBefore {
		t.Fatalf("editor-group bounds shifted on workbench error: before=%+v after=%+v", groupBefore, got)
	}
	if got := app.Find("id:editor-island").Bounds(); got != islandBefore {
		t.Fatalf("editor-island bounds shifted on workbench error: before=%+v after=%+v", islandBefore, got)
	}

	// Runtime folder error in an open project also routes to notification balloon, never a top folder-error bar.
	app.Post(func() {
		w.reportFolderError("Failed to save file color settings")
	})
	app.WaitUntil(uiWait, func() bool {
		return len(app.Query("id:notifications.balloon")) == 2
	})
	if app.Exists("id:folder-error") {
		t.Fatalf("open project rendered top folder-error banner: %q", app.Find("id:folder-error").Text)
	}
	if got := app.Find("id:tab-bar").Bounds(); got != tabBarBefore {
		t.Fatalf("editor tab bar bounds shifted on runtime folder error: before=%+v after=%+v", tabBarBefore, got)
	}
}

func TestEditorTopBannerLightEditRuntimeErrorUsesBalloonWithoutLayoutShift(t *testing.T) {
	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) { w = value })
	app.Press("id:file.newUntitled")
	app.WaitFor("id:light-edit", uiWait)
	app.WaitFor("id:tab-bar", uiWait)
	app.Settle()

	tabBarBefore := app.Find("id:tab-bar").Bounds()
	groupBefore := app.Find("id:editor-group").Bounds()
	openProjectBefore := app.Find("id:" + lightProjectID).Bounds()

	// Long status message in LightEdit must not squash fixed left status bar controls.
	app.Post(func() {
		w.showStatusMessage("A very long transient status bar message that should ellipsize cleanly without squashing LightEdit controls")
	})
	app.WaitFor("id:status-bar.message", uiWait)
	if got := app.Find("id:" + lightProjectID).Bounds().Size.Width; got != openProjectBefore.Size.Width {
		t.Fatalf("LightEdit Open Project button width squashed from %.1f to %.1f", openProjectBefore.Size.Width, got)
	}
	app.Post(func() { w.clearStatusMessage() })
	app.WaitForGone("id:status-bar.message", uiWait)

	app.Post(func() {
		w.reportFolderError("Failed to open missing.txt: not found")
	})
	app.WaitFor("id:notifications.balloon >> id:notifications.body", uiWait)
	if got := app.Find("id:notifications.balloon >> id:notifications.body").Text; got != "Failed to open missing.txt: not found" {
		t.Fatalf("LightEdit notification body = %q", got)
	}
	if app.Exists("id:folder-error") || app.Exists("id:document-error") {
		t.Fatal("LightEdit rendered a top banner above editor tab bar")
	}
	if got := app.Find("id:tab-bar").Bounds(); got != tabBarBefore {
		t.Fatalf("LightEdit tab bar bounds shifted from %+v to %+v", tabBarBefore, got)
	}
	if got := app.Find("id:editor-group").Bounds(); got != groupBefore {
		t.Fatalf("LightEdit editor-group bounds shifted from %+v to %+v", groupBefore, got)
	}

	// Entering and exiting a project must clear sticky LightEdit windowNotifications so they do not reappear.
	root := t.TempDir()
	writeSearchFixture(t, root, "main.go", "package main\n")
	app.Post(func() {
		canonical, err := filepath.EvalSymlinks(root)
		if err != nil {
			t.Errorf("eval symlinks: %v", err)
			return
		}
		if err := w.projectTrust.Update(func(d workspace.TrustDecisions) workspace.TrustDecisions {
			d.SetProject(canonical, true)
			return d
		}); err != nil {
			t.Errorf("trust project: %v", err)
			return
		}
		w.loadProject(root, false, nil, false)
	})
	app.WaitFor("id:folder-entries >> text:main.go", uiWait)
	app.ChooseMenu("File", "Close Project")
	app.WaitFor("id:welcome", uiWait)
	app.Press("id:file.newUntitled")
	app.WaitFor("id:light-edit", uiWait)
	app.Settle()
	if app.Exists("id:notifications.balloon") {
		t.Fatal("stale LightEdit notification balloon reappeared after entering and exiting a project")
	}
}

func TestEditorTopBannerStatusMessageAutoClearsAfterClosingDialogScope(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "hello.go", "package main\n")
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Locale: "en", Idiom: core.IdiomDesktop}))

	app.WaitFor("id:folder-entries >> text:hello.go", uiWait)
	app.DoublePress("id:folder-entries >> text:hello.go")
	app.WaitFor("id:tab-bar >> role:tab hello.go", uiWait)

	// 1. Trigger showStatusMessage inside a real closing dialog (Save as Template) whose scope disposes on close.
	app.Post(func() { w.runAction(fileSaveAsTemplateID) })
	app.WaitFor("id:save-as-template-dialog", uiWait)
	app.Press("id:save-as-template.save")
	app.WaitForGone("id:save-as-template-dialog", uiWait)
	app.WaitFor("id:status-bar.message", uiWait)

	app.Advance(statusMessageTimeout + 100*time.Millisecond)
	app.WaitForGone("id:status-bar.message", uiWait)

	// 2. Also verify a disposed transient child scope never cancels the root-owned status message timer.
	app.Post(func() {
		child := w.cx.Child()
		child.Run(func() {
			w.showStatusMessage("transient child scope message")
		})
		child.Dispose()
	})
	app.WaitFor("id:status-bar.message", uiWait)
	app.Advance(statusMessageTimeout + 100*time.Millisecond)
	app.WaitForGone("id:status-bar.message", uiWait)
}

func TestEditorTopBannerPerEditorBannersRemainBelowTabBar(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "note.txt", "hello world\n")
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Locale: "en", Idiom: core.IdiomDesktop}))

	app.WaitFor("id:folder-entries >> text:note.txt", uiWait)
	app.DoublePress("id:folder-entries >> text:note.txt")
	app.WaitFor("id:tab-bar >> role:tab note.txt", uiWait)
	app.Settle()

	tabBarBefore := app.Find("id:tab-bar").Bounds()
	tabBarBottom := tabBarBefore.Origin.Y + tabBarBefore.Size.Height

	// Per-buffer operation error banner must still render below the editor tab bar.
	app.Post(func() {
		w.active.Get().message.Set("save failed test")
	})
	app.WaitFor("id:document-operation-error", uiWait)
	opBounds := app.Find("id:document-operation-error").Bounds()
	if opBounds.Origin.Y < tabBarBottom {
		t.Fatalf("document-operation-error rendered above tab bar bottom: op=%+v tabBar=%+v", opBounds, tabBarBefore)
	}
	if got := app.Find("id:tab-bar").Bounds(); got != tabBarBefore {
		t.Fatalf("tab bar shifted when per-buffer operation banner appeared: before=%+v after=%+v", tabBarBefore, got)
	}

	// Per-buffer external disk conflict banner must still render below the editor tab bar.
	app.Post(func() {
		b := w.active.Get()
		b.message.Set("")
		b.conflict.Set(true)
	})
	app.WaitFor("id:document-conflict", uiWait)
	conflictBounds := app.Find("id:document-conflict").Bounds()
	if conflictBounds.Origin.Y < tabBarBottom {
		t.Fatalf("document-conflict rendered above tab bar bottom: conflict=%+v tabBar=%+v", conflictBounds, tabBarBefore)
	}
	if got := app.Find("id:tab-bar").Bounds(); got != tabBarBefore {
		t.Fatalf("tab bar shifted when per-buffer conflict banner appeared: before=%+v after=%+v", tabBarBefore, got)
	}
}

func TestEditorTopBannerDetachedEditorWindowFeedbackWithoutLayoutShift(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "note.txt", "hello world\n")
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Locale: "en", Idiom: core.IdiomDesktop}))

	app.WaitFor("id:folder-entries >> text:note.txt", uiWait)
	app.DoublePress("id:folder-entries >> text:note.txt")
	app.WaitFor("id:tab-bar >> role:tab note.txt", uiWait)
	app.Press("id:editor.splitRight")
	const right = "id:editor-group >> nth=1"
	app.RightClick(right + " >> role:tab note.txt")
	chooseWorkbenchMenu(app, "Open in New Window")
	app.WaitUntil(uiWait, func() bool { return len(app.Surfaces()) == 2 })

	child := app.Surface("index:1")
	child.WaitFor("id:tab-bar >> role:tab note.txt", uiWait)
	child.Settle()

	tabBarBefore := child.Find("id:tab-bar").Bounds()
	groupBefore := child.Find("id:editor-group").Bounds()

	app.Post(func() {
		for _, wb := range *w.workbenches {
			if wb.auxiliaryEditor {
				wb.showStatusMessage(locales.In("en").NoGoDeclaration())
				wb.showWorkbenchError("", "Detached window action failed")
			}
		}
	})
	child.WaitFor("id:status-bar.message", uiWait)
	child.WaitFor("id:notifications.balloon >> id:notifications.body", uiWait)

	if got := child.Find("id:status-bar.message").Text; got != locales.In("en").NoGoDeclaration() {
		t.Fatalf("detached status-bar.message = %q", got)
	}
	if got := child.Find("id:notifications.balloon >> id:notifications.body").Text; got != "Detached window action failed" {
		t.Fatalf("detached notification body = %q", got)
	}
	if child.Exists("id:document-error") || child.Exists("id:folder-error") {
		t.Fatal("detached editor window rendered a top banner above tab bar")
	}
	if got := child.Find("id:tab-bar").Bounds(); got != tabBarBefore {
		t.Fatalf("detached editor tab bar bounds shifted from %+v to %+v", tabBarBefore, got)
	}
	if got := child.Find("id:editor-group").Bounds(); got != groupBefore {
		t.Fatalf("detached editor-group bounds shifted from %+v to %+v", groupBefore, got)
	}
}
