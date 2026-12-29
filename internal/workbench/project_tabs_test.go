package workbench

import (
	"path/filepath"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/locales"
)

func TestProjectTabBarVisibilityAndSwitching(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("substitutes the directory picker's project path")
	}
	parent := t.TempDir()
	p1 := filepath.Join(parent, "nativeidea")
	p2 := filepath.Join(parent, "djeasyorder")
	p3 := filepath.Join(parent, "dj-entity-recognition")
	writeSearchFixture(t, p1, "main.go", "package main\n\nfunc main() {}\n")
	writeSearchFixture(t, p2, "order.go", "package order\n\nfunc Process() {}\n")
	writeSearchFixture(t, p3, "recognizer.go", "package entity\n\nfunc Recognize() {}\n")

	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) {
		w = value
		openTrustedFixture(t, w, p1)
	})
	app.WaitFor("id:folder-entries >> text:main.go", uiWait)
	if app.Exists("id:project-tabs") {
		t.Fatal("project tab bar should be hidden when only 1 project is open")
	}

	// Open a file in project 1 so we can verify per-project editor state is preserved.
	app.DoublePress("id:folder-entries >> text:main.go")
	app.WaitFor("id:document-editor >> text:func main()", uiWait)

	// Open project 2 via File > Open Folder and choose New Tab in the prompt.
	app.PickDirectories = func(nsgotest.DirectoryPick) []core.Directory { return []core.Directory{{Path: p2}} }
	app.ChooseMenu("File", "Open…")
	app.WaitFor("id:project.open.prompt", uiWait)
	app.Press("id:project.open.tab")
	app.WaitFor("id:project-trust.accept", uiWait)
	app.Press("id:project-trust.accept")
	app.WaitFor("id:project-tabs", uiWait)
	app.WaitFor("id:folder-entries >> text:order.go", uiWait)

	app.DoublePress("id:folder-entries >> text:order.go")
	app.WaitFor("id:document-editor >> text:func Process()", uiWait)

	// Open project 3 directly in a new tab.
	app.PickDirectories = func(nsgotest.DirectoryPick) []core.Directory { return []core.Directory{{Path: p3}} }
	app.ChooseMenu("File", "Open…")
	app.WaitFor("id:project.open.prompt", uiWait)
	app.Press("id:project.open.tab")
	app.WaitFor("id:project-trust.accept", uiWait)
	app.Press("id:project-trust.accept")
	app.WaitFor("id:folder-entries >> text:recognizer.go", uiWait)

	app.DoublePress("id:folder-entries >> text:recognizer.go")
	app.WaitFor("id:document-editor >> text:func Recognize()", uiWait)

	// All 3 project tabs are visible; dj-entity-recognition is active.
	tab1 := app.Find("id:project-tabs >> role:tab nativeidea")
	tab2 := app.Find("id:project-tabs >> role:tab djeasyorder")
	tab3 := app.Find("id:project-tabs >> role:tab dj-entity-recognition")
	if tab1.Props.Selected || tab2.Props.Selected || !tab3.Props.Selected {
		t.Fatalf("selected tabs = (%v, %v, %v), want (false, false, true)", tab1.Props.Selected, tab2.Props.Selected, tab3.Props.Selected)
	}

	// Clicking nativeidea tab restores its tree, active editor, and window title.
	app.Press("id:project-tabs >> role:tab nativeidea")
	app.WaitFor("id:folder-entries >> text:main.go", uiWait)
	app.WaitFor("id:document-editor >> text:func main()", uiWait)
	app.WaitUntil(uiWait, func() bool { return w.windowTitle == "nativeidea – main.go" })
	if !app.Find("id:project-tabs >> role:tab nativeidea").Props.Selected {
		t.Fatal("nativeidea tab should be selected after click")
	}

	// Next / Previous Project Tab menu items cycle tabs cleanly.
	app.ChooseMenu("Window", "Next Project Tab")
	app.WaitFor("id:folder-entries >> text:order.go", uiWait)
	app.WaitFor("id:document-editor >> text:func Process()", uiWait)
	app.ChooseMenu("Window", "Previous Project Tab")
	app.WaitFor("id:folder-entries >> text:main.go", uiWait)

	// Project switcher dropdown lists all 3 open projects and switches on select.
	app.Press("id:project.menu")
	app.WaitFor("id:project-picker", uiWait)
	app.Find("id:project-picker >> role:option djeasyorder")
	app.Find("id:project-picker >> role:option dj-entity-recognition")
	app.Press("id:project-picker >> role:option dj-entity-recognition")
	app.WaitFor("id:folder-entries >> text:recognizer.go", uiWait)
	app.WaitFor("id:document-editor >> text:func Recognize()", uiWait)

	// Hovering a tab reveals its close button and clicking it closes only that tab.
	app.Hover("id:project-tabs >> role:tab djeasyorder")
	app.WaitFor(`id:project-tabs >> label:"Close djeasyorder"`, uiWait)
	app.Press(`id:project-tabs >> label:"Close djeasyorder"`)
	app.WaitForGone("id:project-tabs >> role:tab djeasyorder", uiWait)
	app.Find("id:project-tabs >> role:tab nativeidea")
	app.Find("id:project-tabs >> role:tab dj-entity-recognition")
	app.Find("id:folder-entries >> text:recognizer.go")

	// Closing active project leaves 1 project open and hides the project tab bar.
	app.ChooseMenu("File", "Close Project")
	app.WaitForGone("id:project-tabs", uiWait)
	app.WaitFor("id:folder-entries >> text:main.go", uiWait)
	app.WaitFor("id:document-editor >> text:func main()", uiWait)
}

func TestProjectTabOpenPolicyMergeAndDetach(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("substitutes the directory picker's project path")
	}
	parent := t.TempDir()
	first := filepath.Join(parent, "alpha")
	second := filepath.Join(parent, "beta")
	writeSearchFixture(t, first, "alpha.txt", "alpha\n")
	writeSearchFixture(t, second, "beta.txt", "beta\n")

	app := startLocalProject(t, first)
	app.WaitFor("id:folder-entries >> text:alpha.txt", uiWait)

	// Set policy to New Tab via Settings > System Settings.
	app.Key("mod+,")
	settings := app.Surface("id:settings.window")
	settings.Press(`role:treeitem "System Settings"`)
	settings.Press("id:settings.system.openIn.tab")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	app.PickDirectories = func(nsgotest.DirectoryPick) []core.Directory { return []core.Directory{{Path: second}} }
	app.Key("mod+o")
	app.WaitFor("id:project-trust.accept", uiWait)
	app.Press("id:project-trust.accept")
	app.WaitFor("id:project-tabs", uiWait)
	app.WaitFor("id:folder-entries >> text:beta.txt", uiWait)
	app.Find("id:project-tabs >> role:tab alpha")
	app.Find("id:project-tabs >> role:tab beta")

	// Move active tab (beta) to a new window.
	app.ChooseMenu("Window", "Move Tab to New Window")
	app.WaitUntil(uiWait, func() bool { return len(app.Surfaces()) == 2 })
	app.WaitForGone("id:project-tabs", uiWait)
	app.WaitFor("id:folder-entries >> text:alpha.txt", uiWait)
	secondWindow := app.Surface("index:1")
	secondWindow.WaitFor("id:folder-entries >> text:beta.txt", uiWait)

	// Focus alpha's window so macOS's shared menu bar targets alpha, then Merge All Project Windows
	// brings beta back into alpha's tab bar and closes the extra window.
	app.Surface("index:0").Press("id:folder-entries >> text:alpha.txt")
	app.ChooseMenu("Window", "Merge All Project Windows")
	app.WaitUntil(uiWait, func() bool { return len(app.Surfaces()) == 1 })
	app.WaitFor("id:project-tabs", uiWait)
	app.Find("id:project-tabs >> role:tab alpha")
	app.Find("id:project-tabs >> role:tab beta")
}

func TestProjectTabCloseProtectsUnsavedChanges(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("exercises background tab close confirmation in headless host")
	}
	parent := t.TempDir()
	first := filepath.Join(parent, "proj-a")
	second := filepath.Join(parent, "proj-b")
	writeSearchFixture(t, first, "a.txt", "original\n")
	writeSearchFixture(t, second, "b.txt", "second\n")

	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) {
		w = value
		openTrustedFixture(t, w, first)
	})
	app.WaitFor("id:folder-entries >> text:a.txt", uiWait)
	app.DoublePress("id:folder-entries >> text:a.txt")
	app.WaitFor("id:document-editor", uiWait)
	const editorInput = "label:Code editor"
	app.Focus(editorInput)
	app.Commit(editorInput, "unsaved edit\n")
	app.WaitFor("id:document-dirty", uiWait)

	app.Post(func() {
		trust := w.projectTrust.Get()
		if canonical, err := filepath.EvalSymlinks(second); err == nil {
			if trust.Projects == nil {
				trust.Projects = map[string]bool{}
			}
			trust.Projects[canonical] = true
			trust.Initialized = true
			_ = w.projectTrust.Set(trust)
		}
		w.openProjectInTab(second)
	})
	app.WaitFor("id:project-tabs", uiWait)
	app.WaitFor("id:folder-entries >> text:b.txt", uiWait)

	// Hovering inactive dirty tab proj-a and pressing Close switches to it and prompts before discarding.
	app.Hover("id:project-tabs >> role:tab proj-a")
	app.WaitFor(`id:project-tabs >> label:"Close proj-a"`, uiWait)
	app.Press(`id:project-tabs >> label:"Close proj-a"`)
	waitAlert(t, app, "Discard Changes")
	app.WaitForGone("id:project-tabs", uiWait)
	app.WaitFor("id:folder-entries >> text:b.txt", uiWait)
}

func TestProjectTabBarHiddenInFocusedViewModes(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless regression check for focused view modes")
	}
	parent := t.TempDir()
	first := filepath.Join(parent, "proj-one")
	second := filepath.Join(parent, "proj-two")
	writeSearchFixture(t, first, "one.go", "package one\n")
	writeSearchFixture(t, second, "two.go", "package two\n")

	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) {
		w = value
		openTrustedFixture(t, w, first)
	})
	app.WaitFor("id:folder-entries >> text:one.go", uiWait)
	app.Post(func() {
		trust := w.projectTrust.Get()
		if canonical, err := filepath.EvalSymlinks(second); err == nil {
			if trust.Projects == nil {
				trust.Projects = map[string]bool{}
			}
			trust.Projects[canonical] = true
			trust.Initialized = true
			_ = w.projectTrust.Set(trust)
		}
		w.openProjectInTab(second)
	})
	app.WaitFor("id:project-tabs", uiWait)

	// Presentation Mode hides project-tabs and restores it on exit.
	app.Post(func() { w.runAction(presentationModeActionID) })
	app.WaitForGone("id:project-tabs", uiWait)
	app.Post(func() { w.runAction(presentationModeActionID) })
	app.WaitFor("id:project-tabs", uiWait)

	// Zen Mode hides project-tabs and restores it on exit.
	app.Post(func() { w.runAction(zenModeActionID) })
	app.WaitForGone("id:project-tabs", uiWait)
	app.Post(func() { w.runAction(zenModeActionID) })
	app.WaitFor("id:project-tabs", uiWait)
}

func TestLocalizeLSPReasonZhHans(t *testing.T) {
	tr := locales.In("zh-Hans")
	cases := map[string]string{
		"Default (not installed)":       "默认（未安装）",
		"Not installed":                 "未安装",
		"No matching project marker":    "无匹配的项目标记",
		"Global preference":             "全局首选项",
		"Project preference":            "项目首选项",
		"Available (Found on PATH)":     "可用（在 PATH 中找到）",
		"Matched pyproject.toml [ruff]": "匹配 pyproject.toml [ruff]",
	}
	for input, want := range cases {
		if got := localizeLSPReason(tr, input); got != want {
			t.Errorf("localizeLSPReason(zh-Hans, %q) = %q, want %q", input, got, want)
		}
	}
}
