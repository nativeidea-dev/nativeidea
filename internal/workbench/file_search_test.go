package workbench

import (
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestGoToFile(t *testing.T) {
	app, path, input := editorFixture(t)
	root := filepath.Dir(filepath.Dir(path))
	if err := os.Mkdir(filepath.Join(root, "second folder"), 0700); err != nil {
		t.Fatal(err)
	}
	second := filepath.Join(root, "second folder", "note.txt")
	if err := os.WriteFile(second, []byte("another note\nnext line"), 0600); err != nil {
		t.Fatal(err)
	}
	app.Commit(input, "unsaved ")
	app.Key("mod+shift+o")
	app.WaitFor(actionQuery, uiWait)
	if !app.Find("role:tab Files").Props.Selected {
		t.Fatal("Go to File did not select Files")
	}
	app.Type(actionQuery, "note")
	app.WaitFor("role:option note.txt >> text:pkg", uiWait)
	app.WaitFor("role:option note.txt >> text:second folder", uiWait)
	app.Clear(actionQuery)
	app.Type(actionQuery, "second folder/nt.txt:2:5")
	app.WaitFor("role:option note.txt:2:5 >> text:second folder", uiWait)
	if app.Exists("role:option note.txt:2:5 >> text:pkg") {
		t.Fatal("the result set still contains a result for the previous query")
	}
	app.Key("Enter")
	app.WaitFor("id:document-editor >> text:another note", uiWait)
	app.WaitUntil(uiWait, func() bool { return app.Find("id:caret-position").Text == "2:5" && app.Find(input).Focused })
	app.Key("mod+[")
	app.WaitFor("id:document-editor >> text:unsaved 原文😀", uiWait)
	app.WaitUntil(uiWait, func() bool { return app.Find("id:caret-position").Text == "1:9" && app.Find(input).Focused })
	app.ChooseMenu("Navigate", "Forward")
	app.WaitFor("id:document-editor >> text:another note", uiWait)
	app.WaitUntil(uiWait, func() bool { return app.Find("id:caret-position").Text == "2:5" && app.Find(input).Focused })
	app.ChooseMenu("Navigate", "File…")
	app.WaitFor(actionQuery, uiWait)
	uri := url.URL{Scheme: "file", Path: path}
	app.Type(actionQuery, uri.String()+"(1,3)")
	app.WaitFor("role:option note.txt:1:3 >> text:pkg", uiWait)
	app.Key("Enter")
	app.WaitFor("id:document-editor >> text:unsaved 原文😀", uiWait)
	if got := app.Find("id:caret-position").Text; got != "1:3" {
		t.Fatalf("file URI selection = %s, want 1:3", got)
	}
	app.Key("mod+shift+o")
	app.WaitFor(actionQuery, uiWait)
	app.Type(actionQuery, "second folder/")
	app.WaitFor("role:option second folder", uiWait)
	app.Key("Enter")
	app.WaitForGone(actionQuery, uiWait)
	app.WaitFor("id:folder-entries >> text:second folder", uiWait)
	diskEquals(t, path, "\uFEFF原文😀\r\nend")
}

func TestSearchEverywhere(t *testing.T) {
	app, _, input := editorFixture(t)
	app.Press("id:navigate.searchEverywhere")
	app.WaitFor(actionQuery, uiWait)
	if !app.Find("role:tab All").Props.Selected {
		t.Fatal("Search Everywhere did not open the All scope")
	}
	app.Type(actionQuery, "other")
	app.WaitFor("role:option other.go", uiWait)
	app.Clear(actionQuery)
	app.Press("role:tab Actions")
	app.Type(actionQuery, "go to line")
	app.WaitFor("role:option Go to Line:Column…", uiWait)
	app.Key("Escape")
	app.WaitUntil(uiWait, func() bool { return !app.Exists(actionQuery) && app.Find(input).Focused })
}

func TestDoubleShift(t *testing.T) {
	if nsgotest.Target() == "macos" && os.Getenv("NSGO_TEST_ACTIVATE") != "1" {
		t.Skip("AppKit delivers modifier taps to local monitors when the test window is key; use -activate")
	}
	app, _, input := editorFixture(t)
	if nsgotest.Target() == "" {
		app.Key("mod+1")
		app.WaitUntil(uiWait, func() bool { return !app.Find(input).Focused })
	}
	app.Advance(150 * time.Millisecond)
	tapShift := func() {
		app.KeyDown("shift")
		app.KeyUp("shift")
	}
	tapShift()
	if app.Exists(actionQuery) {
		t.Fatal("a single Shift opened Search Everywhere")
	}
	tapShift()
	app.WaitFor(actionQuery, uiWait)
	if !app.Find("role:tab All").Props.Selected {
		t.Fatal("Double Shift did not open the All scope")
	}
	app.Key("Escape")
	app.WaitForGone(actionQuery, uiWait)

	tapShift()
	app.Advance(350 * time.Millisecond)
	tapShift()
	if app.Exists(actionQuery) {
		t.Fatal("two Shift presses outside the interval opened Search Everywhere")
	}
}

func TestDoubleShiftComposition(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("the headless host controls marked input and tap timing")
	}
	app, _, input := editorFixture(t)
	app.Compose(input, "xin")
	for range 2 {
		app.KeyDown("shift")
		app.KeyUp("shift")
	}
	if app.Exists(actionQuery) {
		t.Fatal("Double Shift interrupted composition")
	}
	app.Commit(input, "新")
	app.WaitFor("id:document-editor >> text:新原文😀", uiWait)
}
