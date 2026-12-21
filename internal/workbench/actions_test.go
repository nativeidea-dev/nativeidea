package workbench

import (
	"os"
	"strconv"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/locales"
)

const actionQuery = "id:find-action.query"

func TestGoToLine(t *testing.T) {
	app, path, input := editorFixture(t)
	const field = "id:goto-line.coordinates"
	app.Key("mod+l")
	app.WaitFor(field, uiWait)
	if v := app.Find(field); !v.Focused || v.Text != "1:1" {
		t.Fatalf("initial coordinates = %q, focused = %v", v.Text, v.Focused)
	}
	replaceCoordinates := func(text string) {
		t.Helper()
		if nsgotest.Target() == "" {
			// Headless Type appends at the end. The native target types over
			// the actual selection.
			v := app.Find(field)
			if v.Selection.Start != 0 || v.Selection.End != core.UTF16Len(v.Text) {
				t.Fatalf("coordinates %q selected %v", v.Text, v.Selection)
			}
			app.Clear(field)
		}
		app.Type(field, text)
	}
	replaceCoordinates("0:2")
	if v := app.Find(field); v.Text != "0:2" || !v.Props.Invalid || !app.Find("id:goto-line.ok").Props.Disabled {
		t.Fatalf("invalid coordinate = %q, invalid = %v", v.Text, v.Props.Invalid)
	}
	app.Submit(field)
	app.Find(field)
	app.Clear(field)
	app.Type(field, "1,5")
	app.Submit(field)
	app.WaitUntil(uiWait, func() bool { return !app.Exists(field) && app.Find(input).Focused })
	if got := app.Find("id:caret-position").Text; got != "1:5" {
		t.Fatalf("jumped to %s, want the end of 原文😀 at 1:5", got)
	}
	app.Commit(input, "!")
	app.WaitFor("id:document-editor >> text:原文😀!", uiWait)
	app.ChooseMenu("Navigate", "Line/Column…")
	app.WaitFor(field, uiWait)
	if got := app.Find(field).Text; got != "1:6" {
		t.Fatalf("reopened at %s, want 1:6", got)
	}
	replaceCoordinates("2")
	app.Key("Escape")
	app.WaitUntil(uiWait, func() bool { return !app.Exists(field) && app.Find(input).Focused })
	if got := app.Find("id:caret-position").Text; got != "1:6" {
		t.Fatalf("cancel moved caret to %s", got)
	}

	app.Press("id:goto-line.status")
	app.WaitFor(field, uiWait)
	replaceCoordinates("2")
	app.Press("id:goto-line.ok")
	app.WaitUntil(uiWait, func() bool { return !app.Exists(field) && app.Find(input).Focused })
	if got := app.Find("id:caret-position").Text; got != "2:1" {
		t.Fatalf("line-only jump = %s, want 2:1", got)
	}
	app.ChooseMenu("Help", "Find Action…")
	app.WaitFor(actionQuery, uiWait)
	app.Type(actionQuery, "navigate.gotoLine")
	app.Key("Enter")
	app.WaitFor(field, uiWait)
	replaceCoordinates(" 99999999999999999999 : 999 ")
	app.Submit(field)
	app.WaitUntil(uiWait, func() bool { return !app.Exists(field) && app.Find(input).Focused })
	if got := app.Find("id:caret-position").Text; got != "2:4" {
		t.Fatalf("out-of-range jump = %s, want end of document at 2:4", got)
	}
	app.Key("mod+z")
	app.WaitFor("id:document-editor >> text:原文😀", uiWait)
	if app.Exists("id:document-dirty") {
		t.Fatal("navigation changed undo history or left the buffer dirty")
	}
	diskEquals(t, path, "\uFEFF原文😀\r\nend")
}

func TestGoToLineInputOwnership(t *testing.T) {
	for _, tc := range []struct {
		name, shortcut, projectKey string
		os                         core.OS
	}{
		{"macOS", "mod+l", "mod+1", core.OSMacOS},
		{"Windows", "ctrl+g", "alt+1", core.OSWindows},
		{"Linux", "ctrl+g", "alt+1", core.OSLinux},
	} {
		if nsgotest.Target() != "" && string(tc.os) != nsgotest.Target() {
			continue
		}
		t.Run(tc.name, func(t *testing.T) {
			app, _, input := editorFixtureOn(t, core.Environment{OS: tc.os, Idiom: core.IdiomDesktop, Locale: "zh-CN"})
			const field = "id:goto-line.coordinates"
			app.Compose(input, "xin")
			app.Key(tc.shortcut)
			if app.Exists(field) {
				t.Fatal("Go to Line interrupted composition in the editor")
			}
			app.Commit(input, "新")
			app.Key(tc.shortcut)
			app.WaitFor(field, uiWait)
			app.Find("id:goto-line >> role:header 转到行和列")
			app.Compose(field, "yi")
			app.Key("Escape")
			app.Find(field)
			if nsgotest.Target() == "" {
				app.Compose(field, "")
			}
			app.Key("Escape")
			app.WaitUntil(uiWait, func() bool { return !app.Exists(field) && app.Find(input).Focused })
			app.Key(tc.projectKey)
			app.Key(tc.shortcut)
			if app.Exists(field) {
				t.Fatal("Go to Line took the Project tree's shortcut")
			}
			app.Key("mod+shift+a")
			app.WaitFor(actionQuery, uiWait)
			app.Type(actionQuery, gotoLineID)
			app.Press("id:find-action.includeDisabled")
			app.WaitFor("role:option 转到行和列… >> text:请先将焦点移到编辑器。", uiWait)
			app.Key("Escape")
			app.WaitUntil(uiWait, func() bool { return !app.Exists(actionQuery) })
			app.Press("id:goto-line.status")
			app.WaitFor(field, uiWait)
			app.Find("role:button 确定")
		})
	}
}

func TestFindAction(t *testing.T) {
	app, path, input := editorFixture(t)
	editor := app.Find("id:document-editor").ID
	app.Commit(input, "draft")
	app.Key("shift+left")
	pos := app.Find("id:caret-position").Text

	app.Key("mod+shift+a")
	app.WaitFor(actionQuery, uiWait)
	app.Find("text:Type to search")
	app.Type(actionQuery, "no action with this name")
	app.WaitFor("id:find-action.empty", uiWait)
	app.Key("mod+s")
	diskEquals(t, path, "\uFEFF原文😀\r\nend")
	app.Key("Escape")
	app.WaitUntil(uiWait, func() bool { return !app.Exists(actionQuery) && app.Find(input).Focused })
	if got := app.Find("id:caret-position").Text; got != pos {
		t.Fatalf("dismissing Find Action moved the caret from %s to %s", pos, got)
	}
	app.Commit(input, "T")
	app.Find("id:document-editor >> text:drafT原文😀")

	app.ChooseMenu("Help", "Find Action…")
	app.WaitFor(actionQuery, uiWait)
	app.Type(actionQuery, "save all")
	app.WaitFor("role:option Save All >> text:⌘S", uiWait)
	app.Key("Enter")
	app.WaitUntil(uiWait, func() bool {
		data, err := os.ReadFile(path)
		return err == nil && string(data) == "\uFEFFdrafT原文😀\r\nend\r\n" &&
			!app.Exists(actionQuery) && !app.Exists("id:document-dirty") && app.Find(input).Focused
	})
	if got := app.Find("id:document-editor").ID; got != editor {
		t.Fatal("executing Save from Find Action replaced the editor")
	}
	app.Key("mod+z")
	app.Key("mod+z")
	app.WaitFor("id:document-editor >> text:draft原文😀", uiWait)

	app.ChooseMenu("Help", "Find Action…")
	app.WaitFor(actionQuery, uiWait)
	app.Find("text:Recent Actions")
	app.Find(`role:option "Save All"`)
	app.Type(actionQuery, "islands")
	app.WaitFor("role:option Islands Light", uiWait)
	app.Key("Down")
	app.Key("Enter")
	app.WaitUntil(uiWait, func() bool {
		return !app.Exists(actionQuery) && app.Find("id:editor-island").Style.Background == core.RGB(0x191a1c)
	})

	// A dirty file opened the picker. Closing through the action must
	// first present the existing save/discard alert and respect cancellation.
	app.Key("mod+shift+a")
	app.WaitFor(actionQuery, uiWait)
	app.Type(actionQuery, "close project")
	app.Key("Enter")
	waitAlert(t, app, "Keep Editing")
	app.WaitFor("id:document-editor >> text:draft原文😀", uiWait)
	if !app.Exists("id:document-dirty") {
		t.Fatal("cancelling Close Project lost the draft")
	}
}

func TestFindActionDisabledAndComposition(t *testing.T) {
	env := core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-CN"}
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale(env.Locale)
		return Root(cx)
	}, nsgotest.Environment(env), nsgotest.Size(960, 640))
	tr := locales.In(env.Locale)
	app.ChooseMenu(tr.HelpMenu(), tr.FindAction())
	app.WaitFor(actionQuery, uiWait)
	app.Type(actionQuery, "save")
	app.WaitFor("id:find-action.empty", uiWait)
	app.Press("id:find-action.includeDisabled")
	option := "role:option " + strconv.Quote(tr.Save())
	app.WaitFor(option+" >> text:"+tr.RequiresFile(), uiWait)
	if !app.Find(option).Props.Disabled {
		t.Fatal("Save was enabled on Welcome")
	}
	app.Key("Enter")
	app.Find(actionQuery)
	app.Clear(actionQuery)
	app.Compose(actionQuery, "shense")
	app.Key("Escape")
	app.Find(actionQuery)
	app.Clear(actionQuery)
	app.Compose(actionQuery, "shense")
	app.Commit(actionQuery, "深色")
	app.WaitFor("role:option "+tr.IslandsDark(), uiWait)
	app.Key("Enter")
	app.WaitUntil(uiWait, func() bool {
		return !app.Exists(actionQuery) && app.Find("id:welcome").Style.Background == core.RGB(0x212326)
	})
}

func TestProjectStripe(t *testing.T) {
	app, path, input := editorFixture(t)
	app.Commit(input, "draft")
	editor := app.Find("id:document-editor").ID
	app.Key("mod+1")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:folder-entries").Focused })
	app.Find("id:project-pane")
	app.Key("mod+1")
	app.WaitUntil(uiWait, func() bool { return !app.Exists("id:project-pane") && app.Find(input).Focused })
	app.Key("mod+1")
	app.WaitFor("id:project-pane", uiWait)
	app.Key("mod+shift+a")
	app.WaitFor(actionQuery, uiWait)
	app.Type(actionQuery, "toolwindow.project")
	app.Key("Enter")
	app.WaitUntil(uiWait, func() bool { return !app.Exists("id:project-pane") && app.Find(input).Focused })
	app.Key("mod+1")
	app.WaitFor("id:project-pane", uiWait)
	app.RightClick("id:project.toggle")
	chooseWorkbenchMenu(app, "Show Tool Window Names")
	app.WaitFor("id:project.stripeName", uiWait)
	check := func(width, buttonHeight core.Points) {
		t.Helper()
		button, stripe := app.Find("id:project.toggle"), app.Find("id:project-stripe")
		if stripe.Frame.Size.Width != width || button.Frame.Size.Width != 56 || button.Frame.Size.Height != buttonHeight {
			t.Fatalf("named stripe width = %v, button = %v, want %v and 56 × %v", stripe.Frame.Size.Width, button.Frame.Size, width, buttonHeight)
		}
	}
	check(66, 44)
	app.ChooseMenu("View", "Appearance", "Compact Mode")
	check(64, 40)
	app.Press("id:document-tab")
	if app.Find("id:document-editor").ID != editor || app.Find("id:document-status").Text != "Unsaved" {
		t.Fatal("changing the tool stripe lost the mounted draft")
	}
	app.Key("mod+z")
	app.WaitUntil(uiWait, func() bool { return !app.Exists("id:document-dirty") })
	diskEquals(t, path, "\uFEFF原文😀\r\nend")
	app.ChooseMenu("File", "Close Project")
	app.WaitFor("id:recent.search", uiWait)
	app.Key("mod+shift+a")
	app.WaitFor(actionQuery, uiWait)
	app.Type(actionQuery, "appearance.toolNames")
	app.Key("Enter")
	app.WaitForGone(actionQuery, uiWait)
	app.Submit("id:recent.search")
	app.WaitFor("id:project-pane", uiWait)
	if app.Exists("id:project.stripeName") || app.Find("id:project-stripe").Frame.Size.Width != 32 {
		t.Fatal("reopening a compact project did not apply the icon-only preference")
	}
}
