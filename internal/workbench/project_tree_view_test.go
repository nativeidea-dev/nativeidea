package workbench

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func TestProjectTreeHeaderAndCompactFolders(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "docs", "research", "probe"), 0700); err != nil {
		t.Fatal(err)
	}
	for name, contents := range map[string]string{
		"go.mod":                       "module fixture\n\ngo 1.27\n",
		"main.go":                      "package main\n",
		"docs/research/notes.md":       "# Notes\n",
		"docs/research/probe/go.mod":   "module fixture/probe\n\ngo 1.27\n",
		"docs/research/probe/probe.go": "package probe\n",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}

	var tr locales.Messages
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		w := newWorkbench(cx)
		tr = locales.For(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Size(960, 640))

	app.WaitFor("id:project.view-switcher", uiWait)
	app.Find("id:project.select-opened")
	app.Find("id:project.expand-selected")
	app.Find("id:project.collapse-all")
	app.WaitFor("id:folder-entries >> text:"+tr.ProjectExternalLibraries(), uiWait)
	app.WaitFor("id:folder-entries >> text:"+tr.Scratches(), uiWait)
	app.DoublePress("id:folder-entries >> text:" + tr.ProjectExternalLibraries())
	app.WaitFor("id:folder-entries >> text:"+tr.ProjectGoSDK(strings.TrimPrefix(runtime.Version(), "go")), uiWait)
	app.WaitFor("id:folder-entries >> text:"+tr.ProjectGoModules(), uiWait)

	app.Press("id:project.view-switcher")
	app.WaitFor("id:"+popupMenuID+" >> text:"+tr.Project(), uiWait)
	app.Key("Escape")

	app.DoublePress("id:folder-entries >> text:docs")
	app.WaitFor("id:folder-entries >> text:docs/research", uiWait)
	app.WaitFor("id:folder-entries >> text:notes.md", uiWait)

	app.Press("id:project.window-options")
	app.Press("id:" + popupMenuID + " >> role:menuitem " + strconv.Quote(tr.ProjectAppearance()))
	app.WaitFor("id:"+popupMenuID+".submenu >> text:"+tr.ProjectCompactMiddlePackages(), uiWait)
	app.Press("id:" + popupMenuID + ".submenu >> role:menuitemcheckbox " + strconv.Quote(tr.ProjectCompactMiddlePackages()))
	app.WaitFor("id:folder-entries >> text:docs", uiWait)
	app.WaitFor("id:folder-entries >> text:research", uiWait)
	app.DoublePress("id:folder-entries >> text:research")
	app.WaitFor("id:folder-entries >> text:probe", uiWait)
	app.DoublePress("id:folder-entries >> text:probe")
	app.WaitFor("id:folder-entries >> text:probe.go", uiWait)
	if nsgotest.Target() == "macos" {
		app.Screenshot("project-tree-go-module")
	}
}

func TestProjectTreeSpecialIcons(t *testing.T) {
	for id, want := range map[string]icons.Name{
		".":                     icons.Module,
		externalLibrariesRootID: icons.Library,
		externalGoSDKID:         icons.Go,
		externalGoModulesID:     icons.GoMod,
		scratchRootID:           icons.Scratches,
	} {
		if got := projectTreeSpecialIcon(id); got != want {
			t.Errorf("project tree icon for %q = %q, want %q", id, got, want)
		}
	}
	if got := projectTreeSpecialIcon("docs/research/probe/"); got != "" {
		t.Fatalf("nested Go module folder icon = %q, want its normal themed folder icon", got)
	}
	for _, id := range []string{"docs/research/probe", "docs/research/probe/"} {
		if got := projectTreeEntrySpecialIcon(id, []string{"", "docs/research/probe"}); got != icons.SourceRoot {
			t.Errorf("nested Go module folder %q icon = %q, want %q", id, got, icons.SourceRoot)
		}
	}
	if got := projectTreeEntrySpecialIcon("docs/research", []string{"", "docs/research/probe"}); got != "" {
		t.Fatalf("ordinary parent folder icon = %q, want themed folder", got)
	}
}

func TestProjectTreeExternalLibrariesVirtualNodesDoNotOpenOrFlicker(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "docs"), 0700); err != nil {
		t.Fatal(err)
	}
	for name, contents := range map[string]string{
		"go.mod":        "module fixture\n\ngo 1.27\n",
		"main.go":       "package main\n\nfunc main() {}\n",
		"docs/notes.md": "# Notes\n",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}

	var (
		w  *workbench
		tr locales.Messages
	)
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		w = newWorkbench(cx)
		tr = locales.For(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Size(960, 640))

	app.WaitFor("id:folder-entries >> text:main.go", uiWait)
	app.DoublePress("id:folder-entries >> text:main.go")
	app.WaitFor("id:document-editor", uiWait)

	var (
		activeBefore  *buffer
		requestBefore uint64
		reloadBefore  uint64
		boundsBefore  core.Bounds
	)
	app.WaitUntil(uiWait, func() bool {
		activeBefore = w.active.Get()
		if activeBefore == nil || activeBefore.path.Get() != "main.go" {
			return false
		}
		boundsBefore = activeBefore.editorFrame
		return boundsBefore.Size.Width > 0 && boundsBefore.Size.Height > 0
	})
	requestBefore = w.request
	reloadBefore = activeBefore.document.reload.Get()

	sdkLabel := tr.ProjectGoSDK(strings.TrimPrefix(runtime.Version(), "go"))
	modulesLabel := tr.ProjectGoModules()
	externalRootSel := "id:folder-entries >> text:" + tr.ProjectExternalLibraries()
	sdkSel := "id:folder-entries >> text:" + sdkLabel
	modulesSel := "id:folder-entries >> text:" + modulesLabel
	scratchesSel := "id:folder-entries >> text:" + tr.Scratches()

	app.WaitFor(externalRootSel, uiWait)
	app.DoublePress(externalRootSel)
	app.WaitFor(sdkSel, uiWait)
	app.WaitFor(modulesSel, uiWait)

	assertNoOpenOrFlicker := func(step, wantSelected string) {
		t.Helper()
		app.WaitUntil(uiWait, func() bool {
			tree := w.project.Get()
			return tree != nil && tree.selected.Get() == wantSelected
		})
		app.Settle()
		var (
			errText    string
			requestNow uint64
			activeNow  *buffer
			reloadNow  uint64
			boundsNow  core.Bounds
		)
		app.Post(func() {
			errText = w.statusMessage.Get()
			requestNow = w.request
			activeNow = w.active.Get()
			reloadNow = activeBefore.document.reload.Get()
			boundsNow = activeBefore.editorFrame
		})
		app.Settle()
		if errText != "" {
			t.Fatalf("%s: unexpected statusMessage %q", step, errText)
		}
		if app.Exists("id:document-error") {
			t.Fatalf("%s: unexpected document-error banner %q", step, app.Find("id:document-error").Text)
		}
		if app.Exists("id:notifications.balloon") {
			t.Fatalf("%s: unexpected error notification balloon", step)
		}
		if requestNow != requestBefore {
			t.Fatalf("%s: open request count changed from %d to %d", step, requestBefore, requestNow)
		}
		if activeNow != activeBefore {
			t.Fatalf("%s: active buffer changed from %v to %v", step, activeBefore, activeNow)
		}
		if reloadNow != reloadBefore {
			t.Fatalf("%s: document reload changed from %d to %d", step, reloadBefore, reloadNow)
		}
		if boundsNow != boundsBefore {
			t.Fatalf("%s: editor layout frame shifted from %+v to %+v", step, boundsBefore, boundsNow)
		}
	}

	// Single-click (preview tabs enabled by default), double-click, and keyboard Enter on Go SDK.
	app.Press(sdkSel)
	assertNoOpenOrFlicker("single-click Go SDK", externalGoSDKID)
	app.DoublePress(sdkSel)
	assertNoOpenOrFlicker("double-click Go SDK", externalGoSDKID)
	app.Key("Enter")
	assertNoOpenOrFlicker("Enter on Go SDK", externalGoSDKID)

	// Single-click, double-click, and keyboard Enter on Go Modules.
	app.Press(modulesSel)
	assertNoOpenOrFlicker("single-click Go Modules", externalGoModulesID)
	app.DoublePress(modulesSel)
	assertNoOpenOrFlicker("double-click Go Modules", externalGoModulesID)
	app.Key("Enter")
	assertNoOpenOrFlicker("Enter on Go Modules", externalGoModulesID)

	// Container virtual nodes: External Libraries root and Scratches root.
	app.Press(externalRootSel)
	assertNoOpenOrFlicker("single-click External Libraries", externalLibrariesRootID)
	app.Press(scratchesSel)
	assertNoOpenOrFlicker("single-click Scratches", scratchRootID)
	app.DoublePress(scratchesSel)
	assertNoOpenOrFlicker("double-click Scratches expand", scratchRootID)
	app.DoublePress(scratchesSel)
	assertNoOpenOrFlicker("double-click Scratches collapse", scratchRootID)

	// Modifier-clicking a virtual node must not register it as a deployment target.
	app.PressWith(sdkSel, core.Modifiers{Platform: true})
	var targets []string
	app.Post(func() {
		targets = w.project.Get().deploymentTargets.Get()
	})
	app.Settle()
	if len(targets) != 0 {
		t.Fatalf("deployment targets after modifier click on Go SDK = %v, want empty", targets)
	}

	// Direct openEditor guard for virtual IDs must not clear an existing status message or issue a read.
	var (
		preservedStatus string
		requestAfter    uint64
	)
	app.Post(func() {
		w.showStatusMessage("keep-existing-status")
		w.openEditor(w.project.Get().root, externalGoSDKID, editorOpening{preview: true})
		preservedStatus = w.statusMessage.Get()
		requestAfter = w.request
		w.clearStatusMessage()
	})
	app.Settle()
	if preservedStatus != "keep-existing-status" {
		t.Fatalf("openEditor on virtual ID mutated statusMessage to %q, want preserved", preservedStatus)
	}
	if requestAfter != requestBefore {
		t.Fatalf("openEditor on virtual ID incremented request count from %d to %d", requestBefore, requestAfter)
	}

	// With preview tabs disabled, double-clicking virtual nodes still must not open them.
	var prefErr error
	app.Post(func() {
		prefs := w.editorTabPreferences.Get()
		prefs.Preview = false
		prefErr = w.setEditorTabPreferences(prefs)
	})
	app.Settle()
	if prefErr != nil {
		t.Fatal(prefErr)
	}
	app.DoublePress(sdkSel)
	assertNoOpenOrFlicker("double-click Go SDK with preview disabled", externalGoSDKID)
	app.DoublePress(modulesSel)
	assertNoOpenOrFlicker("double-click Go Modules with preview disabled", externalGoModulesID)

	// Normal directory expansion and file opening must continue working.
	app.Post(func() {
		prefs := w.editorTabPreferences.Get()
		prefs.Preview = true
		prefErr = w.setEditorTabPreferences(prefs)
	})
	app.Settle()
	if prefErr != nil {
		t.Fatal(prefErr)
	}
	app.DoublePress("id:folder-entries >> text:docs")
	app.WaitFor("id:folder-entries >> text:notes.md", uiWait)
	app.Press("id:folder-entries >> text:notes.md")
	app.WaitUntil(uiWait, func() bool {
		tab := w.active.Get()
		return tab != nil && tab.path.Get() == filepath.Join("docs", "notes.md") && tab.preview.Get()
	})
	app.DoublePress("id:folder-entries >> text:notes.md")
	app.WaitUntil(uiWait, func() bool {
		tab := w.active.Get()
		return tab != nil && tab.path.Get() == filepath.Join("docs", "notes.md") && !tab.preview.Get()
	})
	if errText := w.statusMessage.Get(); errText != "" {
		t.Fatalf("unexpected statusMessage after opening real file: %q", errText)
	}
}
