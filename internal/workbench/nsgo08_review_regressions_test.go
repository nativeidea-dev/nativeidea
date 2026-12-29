package workbench

import (
	"bytes"
	"image"
	"image/png"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/base"
	baseeditor "github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea-plugin-sdk/pkg/pluginapi"
)

func onUI(app *nsgotest.App, fn func()) {
	app.Post(fn)
	app.Settle()
}

func testTinyPNGBytes(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func countFilesUnder(t *testing.T, root string) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		files = append(files, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestLockedMarkdownEditorBlocksImagePasteAndAsyncLock(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless regression test for locked markdown paste and async lock race")
	}
	pngBytes := testTinyPNGBytes(t)

	t.Run("LockBeforePaste", func(t *testing.T) {
		root := t.TempDir()
		const initialText = "# Locked\nbody\n"
		writeSearchFixture(t, root, "note.md", initialText)
		var w *workbench
		app := startWorkbenchProjectWithHandle(t, root, func(wb *workbench) { w = wb })

		app.DoublePress("id:folder-entries >> text:note.md")
		app.WaitFor("id:document-editor", uiWait)
		app.Focus("label:Code editor")

		// Lock the writable markdown editor via the status bar lock button.
		app.Press("id:editor-file-access")
		app.WaitUntil(uiWait, func() bool {
			var locked bool
			onUI(app, func() { locked = w.active.Get() != nil && w.active.Get().isReadOnly() })
			return locked
		})

		// Attempt image paste via clipboard shortcut (mod+v), Edit > Paste menu,
		// and direct pasteMarkdownImages entry (simulating a native paste/drop callback).
		app.ClipboardImage = pngBytes
		app.Key("mod+v")
		app.ChooseMenu("Edit", "Paste")
		onUI(app, func() {
			if w.pasteMarkdownImages(w.cx, w.active.Get(), core.PasteEvent{
				Files: []core.PastedFile{{MIME: "image/png", Data: pngBytes}},
			}) {
				t.Error("pasteMarkdownImages returned true for a user-locked markdown buffer")
			}
		})
		app.Settle()

		files := countFilesUnder(t, root)
		if len(files) != 1 || files[0] != "note.md" {
			t.Fatalf("expected zero image files created when locked, found files: %v", files)
		}
		var gotText string
		var dirty bool
		onUI(app, func() {
			b := w.active.Get()
			gotText = b.text
			dirty = b.dirty.Get()
		})
		if gotText != initialText {
			t.Fatalf("locked markdown text mutated: got %q, want %q", gotText, initialText)
		}
		if dirty {
			t.Fatal("locked markdown buffer became dirty after blocked paste")
		}
	})

	t.Run("LockDuringAsyncClipboardRead", func(t *testing.T) {
		root := t.TempDir()
		const initialText = "# AsyncLock\nbody\n"
		writeSearchFixture(t, root, "note.md", initialText)
		var w *workbench
		app := startWorkbenchProjectWithHandle(t, root, func(wb *workbench) { w = wb })

		app.DoublePress("id:folder-entries >> text:note.md")
		app.WaitFor("id:document-editor", uiWait)
		app.Focus("label:Code editor")
		app.ClipboardImage = pngBytes

		// Trigger pasteEditorClipboard and immediately lock the buffer in the same
		// UI turn before async ReadClipboardFiles / ReadClipboardImage callbacks fire.
		onUI(app, func() {
			b := w.active.Get()
			if b == nil || b.paste == nil {
				t.Error("expected active markdown buffer with paste handler")
				return
			}
			b.paste()
			w.toggleBufferReadOnly(b)
		})

		files := countFilesUnder(t, root)
		if len(files) != 1 || files[0] != "note.md" {
			t.Fatalf("expected zero image files created when locked during async clipboard read, found files: %v", files)
		}
		var gotText string
		var dirty bool
		onUI(app, func() {
			b := w.active.Get()
			gotText = b.text
			dirty = b.dirty.Get()
		})
		if gotText != initialText {
			t.Fatalf("markdown text mutated after async lock: got %q, want %q", gotText, initialText)
		}
		if dirty {
			t.Fatal("markdown buffer became dirty after async lock")
		}
	})
}

func TestSplitRightFocusAndCursorPositioning(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless regression test for split-right focus and line:col positioning")
	}

	const fileAText = "a1111\na2222\na3333\na4444\n"
	const fileBText = "b1111\nb2222\nb3333\nb4444\n"

	setupFixture := func(t *testing.T) (*nsgotest.App, *workbench, *buffer) {
		t.Helper()
		root := t.TempDir()
		writeSearchFixture(t, root, "a.txt", fileAText)
		writeSearchFixture(t, root, "b.txt", fileBText)
		var w *workbench
		app := startWorkbenchProjectWithHandle(t, root, func(wb *workbench) { w = wb })
		app.DoublePress("id:folder-entries >> text:a.txt")
		app.WaitFor("id:document-editor", uiWait)
		app.Focus("label:Code editor")

		var leftTab *buffer
		onUI(app, func() {
			leftTab = w.active.Get()
			pos := baseeditor.Position{Line: 2, Column: 2}
			leftTab.ref.SetSelections([]baseeditor.Selection{{Anchor: pos, Head: pos}})
			leftTab.caret.Set(pos)
			leftTab.ref.Focus()
		})
		app.WaitUntil(uiWait, func() bool {
			var ok bool
			onUI(app, func() {
				sels := leftTab.ref.Selections()
				ok = len(sels) > 0 && sels[0].Head == (baseeditor.Position{Line: 2, Column: 2}) && leftTab.editorFocus.Get()
			})
			return ok
		})
		return app, w, leftTab
	}

	verifySplitRight := func(t *testing.T, app *nsgotest.App, w *workbench, leftTab *buffer, wantTarget string, wantRightPos baseeditor.Position, sameFile bool) {
		t.Helper()
		var rightGroup *editorGroup
		var rightTab *buffer
		app.WaitUntil(uiWait, func() bool {
			var ready bool
			onUI(app, func() {
				groups := w.editorLayout.Get().groups()
				if len(groups) != 2 {
					return
				}
				rightGroup = groups[1]
				rightTab = rightGroup.active.Get()
				if w.group.Get() != rightGroup || rightTab == nil || rightTab == leftTab {
					return
				}
				sels := rightTab.ref.Selections()
				if len(sels) == 0 || sels[0].Head != wantRightPos {
					return
				}
				ready = rightTab.editorFocus.Get() && !leftTab.editorFocus.Get()
			})
			return ready
		})

		var activeIsRight bool
		var selectedPath string
		var leftPos, rightPos baseeditor.Position
		onUI(app, func() {
			groups := w.editorLayout.Get().groups()
			activeIsRight = len(groups) == 2 && w.group.Get() == groups[1] && w.active.Get() == rightTab
			selectedPath = w.project.Get().selected.Get()
			if sels := leftTab.ref.Selections(); len(sels) > 0 {
				leftPos = sels[0].Head
			}
			if sels := rightTab.ref.Selections(); len(sels) > 0 {
				rightPos = sels[0].Head
			}
		})
		if !activeIsRight {
			t.Fatal("expected right editor group and tab to be active")
		}
		if selectedPath != wantTarget {
			t.Fatalf("project tree selection = %q, want %q", selectedPath, wantTarget)
		}
		wantLeftPos := baseeditor.Position{Line: 2, Column: 2}
		if leftPos != wantLeftPos {
			t.Fatalf("left cursor = %+v, want %+v", leftPos, wantLeftPos)
		}
		if rightPos != wantRightPos {
			t.Fatalf("right cursor = %+v, want %+v", rightPos, wantRightPos)
		}

		// Typing a character must land in the right editor at wantRightPos, never in the left editor.
		app.Key("x")
		app.WaitUntil(uiWait, func() bool {
			var typed bool
			onUI(app, func() {
				typed = strings.Contains(rightTab.text, "x")
			})
			return typed
		})
		var leftText, rightText string
		var leftAfter, rightAfter baseeditor.Position
		onUI(app, func() {
			leftText = leftTab.text
			rightText = rightTab.text
			if sels := leftTab.ref.Selections(); len(sels) > 0 {
				leftAfter = sels[0].Head
			}
			if sels := rightTab.ref.Selections(); len(sels) > 0 {
				rightAfter = sels[0].Head
			}
		})
		wantRightAfter := baseeditor.Position{Line: wantRightPos.Line, Column: wantRightPos.Column + 1}
		if rightAfter != wantRightAfter {
			t.Fatalf("right cursor after typing 'x' = %+v, want %+v (left=%+v, rightText=%q)", rightAfter, wantRightAfter, leftAfter, rightText)
		}
		if !sameFile {
			if leftText != fileAText {
				t.Fatalf("left editor text was modified by typing into right split: %q", leftText)
			}
			if leftAfter != wantLeftPos {
				t.Fatalf("left cursor moved after typing into right split: %+v, want %+v", leftAfter, wantLeftPos)
			}
			if !strings.Contains(rightText, "b2x222") {
				t.Fatalf("expected 'x' at b.txt 2:3 (b2x222), got %q", rightText)
			}
		} else {
			wantLine := strings.Split(rightText, "\n")[wantRightPos.Line]
			if wantRightPos.Line == 1 && wantLine != "a2x222" {
				t.Fatalf("expected 'x' at a.txt 2:3 (a2x222), got line %q", wantLine)
			}
			if wantRightPos.Line == 2 && wantLine != "a3x333" {
				t.Fatalf("expected 'x' at a.txt 3:3 (a3x333), got line %q", wantLine)
			}
		}
	}

	openFilesSearch := func(app *nsgotest.App, query string) {
		app.Key("mod+shift+o")
		app.WaitFor(actionQuery, uiWait)
		app.Type(actionQuery, query)
		app.WaitFor("id:find-action.openRightSplit", uiWait)
	}

	t.Run("SearchEverywhereShiftEnter", func(t *testing.T) {
		app, w, leftTab := setupFixture(t)
		openFilesSearch(app, "b.txt:2:3")
		app.Key("shift+enter")
		app.WaitForGone(actionQuery, uiWait)
		verifySplitRight(t, app, w, leftTab, "b.txt", baseeditor.Position{Line: 1, Column: 2}, false)
	})

	t.Run("SearchEverywhereOpenRightButton", func(t *testing.T) {
		app, w, leftTab := setupFixture(t)
		openFilesSearch(app, "b.txt:2:3")
		app.Press("id:find-action.openRightSplit")
		app.WaitForGone(actionQuery, uiWait)
		verifySplitRight(t, app, w, leftTab, "b.txt", baseeditor.Position{Line: 1, Column: 2}, false)
	})

	t.Run("TargetAlreadyOpenInRightGroup", func(t *testing.T) {
		app, w, leftTab := setupFixture(t)
		// Open b.txt in the right split first, then return focus to left a.txt at 3:3.
		onUI(app, func() {
			w.openEditorInSplit(w.project.Get().root, "b.txt", editorOpening{}, true)
		})
		app.WaitUntil(uiWait, func() bool {
			var ready bool
			onUI(app, func() {
				groups := w.editorLayout.Get().groups()
				ready = len(groups) == 2 && groups[1].active.Get() != nil && groups[1].active.Get().path.Get() == "b.txt" && groups[1].active.Get().editorMounted
			})
			return ready
		})
		onUI(app, func() {
			w.activateTab(leftTab, true)
			pos := baseeditor.Position{Line: 2, Column: 2}
			leftTab.ref.SetSelections([]baseeditor.Selection{{Anchor: pos, Head: pos}})
			leftTab.caret.Set(pos)
		})
		app.WaitUntil(uiWait, func() bool {
			var ok bool
			onUI(app, func() { ok = w.active.Get() == leftTab && leftTab.editorFocus.Get() })
			return ok
		})

		openFilesSearch(app, "b.txt:2:3")
		app.Key("shift+enter")
		app.WaitForGone(actionQuery, uiWait)
		verifySplitRight(t, app, w, leftTab, "b.txt", baseeditor.Position{Line: 1, Column: 2}, false)
	})

	t.Run("SameFileSplitRight", func(t *testing.T) {
		app, w, leftTab := setupFixture(t)
		openFilesSearch(app, "a.txt:2:3")
		app.Key("shift+enter")
		app.WaitForGone(actionQuery, uiWait)
		verifySplitRight(t, app, w, leftTab, "a.txt", baseeditor.Position{Line: 1, Column: 2}, true)
	})

	t.Run("FindActionSplitRight", func(t *testing.T) {
		app, w, leftTab := setupFixture(t)
		app.Key("mod+shift+a")
		app.WaitFor(actionQuery, uiWait)
		app.Type(actionQuery, "Split Right")
		app.WaitFor(`id:find-action >> role:option >> text:Split Right`, uiWait)
		app.Key("enter")
		app.WaitForGone(actionQuery, uiWait)
		verifySplitRight(t, app, w, leftTab, "a.txt", baseeditor.Position{Line: 2, Column: 2}, true)
	})
}

func TestRecentProjectsMenuRebindsSameBasenamePaths(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless regression test for recent projects menu action rebinding")
	}
	baseDir := t.TempDir()
	pathA := filepath.Join(baseDir, "a", "same")
	pathB := filepath.Join(baseDir, "b", "same")
	writeSearchFixture(t, pathA, "from_a.txt", "alpha\n")
	writeSearchFixture(t, pathB, "from_b.txt", "beta\n")

	var w *workbench
	app := startWelcomeFixture(t, func(wb *workbench) {
		w = wb
		canonA, _ := filepath.EvalSymlinks(pathA)
		canonB, _ := filepath.EvalSymlinks(pathB)
		w.setProjectTrust(canonA, true, false)
		w.setProjectTrust(canonB, true, false)
		_ = w.recent.Set([]string{pathA})
	})
	app.WaitFor("id:welcome", uiWait)

	// Replace a/same with b/same (identical visible menu label "same").
	onUI(app, func() {
		_ = w.recent.Set([]string{pathB})
	})

	app.ChooseMenu("File", "Open Recent", "same")
	app.WaitFor("id:folder-entries >> text:from_b.txt", uiWait)

	var openedRoot string
	onUI(app, func() {
		if tree := w.project.Get(); tree != nil {
			openedRoot = tree.root.Path
		}
	})
	wantB, _ := filepath.EvalSymlinks(pathB)
	gotRoot, _ := filepath.EvalSymlinks(openedRoot)
	if gotRoot != wantB {
		t.Fatalf("opened recent project = %q, want %q (stale a/same callback was not rebound)", gotRoot, wantB)
	}
}

func TestPluginInputPreservesTypingAcrossReadOnlyAndSubmitToggles(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless regression test for plugin Input state key stability")
	}

	var surf *pluginViewSurface
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		surf = newPluginViewSurface(
			cx,
			pluginapi.SurfaceKindToolWindow,
			"plugin-input-test",
			"acme.test",
			pluginapi.LayoutModeFill,
			nil,
			pluginapi.ViewNode{
				ID:       "root",
				Type:     pluginapi.NodeColumn,
				Children: []pluginapi.ViewNode{{ID: "filter", Type: pluginapi.NodeInput, Value: "", Placeholder: "Filter"}},
			},
			nil,
		)
		return w.renderPluginViewNodeSlot(cx, surf, &popupMenu{}, surf.root.Get, false)
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(480, 240))

	const sel = "id:plugin-view.plugin-input-test.filter"
	app.WaitFor(sel, uiWait)
	app.Focus(sel)
	app.Key("a")
	app.Key("b")
	app.Key("c")
	app.WaitUntil(uiWait, func() bool { return app.Find(sel).Text == "abc" })

	// Plugin returns stale echo "ab" while toggling ReadOnly and SubmitOnEnter.
	// Because :ro and :sub are not in the node state key, the Input must stay
	// mounted in place, retain its pendingEchoes queue, and preserve "abc".
	onUI(app, func() {
		surf.root.Set(pluginapi.ViewNode{
			ID:   "root",
			Type: pluginapi.NodeColumn,
			Children: []pluginapi.ViewNode{{
				ID:            "filter",
				Type:          pluginapi.NodeInput,
				Value:         "ab",
				ReadOnly:      true,
				SubmitOnEnter: true,
				Placeholder:   "Filter",
			}},
		})
	})

	if got := app.Find(sel).Text; got != "abc" {
		t.Fatalf("plugin Input text after stale echo + readonly/submit toggle = %q, want %q", got, "abc")
	}

	// Toggling ReadOnly/SubmitOnEnter back must also keep "abc" intact.
	onUI(app, func() {
		surf.root.Set(pluginapi.ViewNode{
			ID:   "root",
			Type: pluginapi.NodeColumn,
			Children: []pluginapi.ViewNode{{
				ID:            "filter",
				Type:          pluginapi.NodeInput,
				Value:         "ab",
				ReadOnly:      false,
				SubmitOnEnter: false,
				Placeholder:   "Filter",
			}},
		})
	})

	if got := app.Find(sel).Text; got != "abc" {
		t.Fatalf("plugin Input text after second toggle = %q, want %q", got, "abc")
	}
}

func TestCrossPlatformWheelNormalizationAndBubbling(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless regression test for cross-platform wheel normalization and scroll bubbling")
	}

	// Verify keymapWheelStroke maps content-space Delta.Y identically across OSes.
	upEvent := core.WheelEvent{Delta: core.Point{Y: 40}, Modifiers: core.Modifiers{Control: true}}
	downEvent := core.WheelEvent{Delta: core.Point{Y: -40}, Modifiers: core.Modifiers{Control: true}}
	if got := keymapWheelStroke(upEvent); got != "ctrl+wheelup" {
		t.Fatalf("keymapWheelStroke(+40) = %q, want ctrl+wheelup", got)
	}
	if got := keymapWheelStroke(downEvent); got != "ctrl+wheeldown" {
		t.Fatalf("keymapWheelStroke(-40) = %q, want ctrl+wheeldown", got)
	}

	pngBytes := viewerPNG(t, 180, 120)

	for _, tc := range []struct {
		name     string
		os       core.OS
		zoomMods core.Modifiers
	}{
		{"macos", core.OSMacOS, core.Modifiers{Platform: true}},
		{"linux", core.OSLinux, core.Modifiers{Control: true}},
		{"windows", core.OSWindows, core.Modifiers{Control: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeSearchFixture(t, root, "main.txt", "line 1\nline 2\n")
			if err := os.WriteFile(filepath.Join(root, "pic.png"), pngBytes, 0o644); err != nil {
				t.Fatal(err)
			}
			var md strings.Builder
			md.WriteString("# Wheel Test\n\n![one](pic.png)\n\n")
			for i := 0; i < 40; i++ {
				md.WriteString("Filler paragraph line for scroll bubbling verification.\n\n")
			}
			writeSearchFixture(t, root, "doc.md", md.String())

			var w *workbench
			app := nsgotest.StartApp(t, func(cx *core.Scope) {
				cx.ProvideStorage(t.Name(), 0)
				cx.Storage().Clear()
				cx.SetLocale("en")
				cx.SetMainView(func(cx *core.Scope) core.Node {
					cx.SetLocale("en")
					w = newWorkbench(cx)
					openTrustedFixture(t, w, root)
					return w.view()
				})
			}, nsgotest.Environment(core.Environment{OS: tc.os, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1120, 760), nsgotest.PendingAlerts())

			app.WaitFor("id:folder-entries", uiWait)

			// 1. Editor wheel zoom: content-space Delta.Y=+40 zooms IN (+1), -40 zooms OUT (-1).
			onUI(app, func() {
				prefs := w.editorGeneralPreferences.Get()
				prefs.WheelZoom = true
				_ = w.editorGeneralPreferences.Set(prefs)
			})
			app.DoublePress("id:folder-entries >> text:main.txt")
			app.WaitFor("id:editor-text", uiWait)

			var zoomBefore int
			onUI(app, func() { zoomBefore = w.active.Get().fontZoom })
			app.Wheel("id:editor-text", core.Point{Y: 40}, tc.zoomMods)
			app.WaitUntil(uiWait, func() bool {
				var z int
				onUI(app, func() { z = w.active.Get().fontZoom })
				return z == zoomBefore+1
			})
			app.Wheel("id:editor-text", core.Point{Y: -40}, tc.zoomMods)
			app.WaitUntil(uiWait, func() bool {
				var z int
				onUI(app, func() { z = w.active.Get().fontZoom })
				return z == zoomBefore
			})

			// 2. Markdown image viewport: Delta.Y=+120 zooms IN, plain Delta.Y=-80 bubbles to scroll ancestor.
			app.DoublePress("id:folder-entries >> text:doc.md")
			app.WaitFor("id:markdown.previewOnly", uiWait)
			app.Press("id:markdown.previewOnly")
			const box = "id:markdown-image.viewport >> nth=0"
			const img = "id:markdown-image >> nth=0"
			app.WaitUntil(uiWait, func() bool { return app.Exists(img) && app.Find(img).Bounds().Size.Width == 180 })
			beforeWidth := app.Find(img).Bounds().Size.Width
			app.Wheel(box, core.Point{Y: 120}, tc.zoomMods)
			app.WaitUntil(uiWait, func() bool { return app.Find(img).Bounds().Size.Width > beforeWidth })

			scrollBefore := app.Find("id:markdown-scroll").Offset.Y
			app.Wheel(box, core.Point{Y: -80}, core.Modifiers{})
			app.WaitUntil(uiWait, func() bool { return app.Find("id:markdown-scroll").Offset.Y > scrollBefore })

			// 3. Image viewer: Delta.Y=+40 zooms IN (> 100%), Delta.Y=-40 zooms OUT (< 100%).
			app.DoublePress("id:folder-entries >> text:pic.png")
			app.WaitFor("id:image-canvas", uiWait)
			app.WaitUntil(uiWait, func() bool { return app.Find("id:image-zoom").Text == "100%" })
			app.Wheel("id:image-canvas", core.Point{Y: 40}, tc.zoomMods)
			app.WaitUntil(uiWait, func() bool {
				var z float64
				onUI(app, func() { z = w.active.Get().image.view.Get().Zoom })
				return z > 1.0
			})
			app.Press("id:image.actualSize")
			app.WaitUntil(uiWait, func() bool { return app.Find("id:image-zoom").Text == "100%" })
			app.Wheel("id:image-canvas", core.Point{Y: -40}, tc.zoomMods)
			app.WaitUntil(uiWait, func() bool {
				var z float64
				onUI(app, func() { z = w.active.Get().image.view.Get().Zoom })
				return z < 1.0
			})
		})
	}
}

func TestPluginCodeLanguageAndLabelUpdateInPlaceAndHandleStyleOf(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("headless unit test for plugin NodeCode Func props and HandleStyleOf")
	}

	// Verify pluginViewNodeLocalKey stays invariant across Input ReadOnly/SubmitOnEnter and Code Language changes.
	in1 := pluginapi.ViewNode{ID: "q", Type: pluginapi.NodeInput, ReadOnly: false, SubmitOnEnter: false}
	in2 := pluginapi.ViewNode{ID: "q", Type: pluginapi.NodeInput, ReadOnly: true, SubmitOnEnter: true}
	if pluginViewNodeLocalKey(in1) != pluginViewNodeLocalKey(in2) {
		t.Fatalf("NodeInput local key changed across ReadOnly/SubmitOnEnter: %q != %q", pluginViewNodeLocalKey(in1), pluginViewNodeLocalKey(in2))
	}
	code1 := pluginapi.ViewNode{ID: "c", Type: pluginapi.NodeCode, Language: "go"}
	code2 := pluginapi.ViewNode{ID: "c", Type: pluginapi.NodeCode, Language: "python"}
	if pluginViewNodeLocalKey(code1) != pluginViewNodeLocalKey(code2) {
		t.Fatalf("NodeCode local key changed across Language change: %q != %q", pluginViewNodeLocalKey(code1), pluginViewNodeLocalKey(code2))
	}

	// Verify HandleStyleOf callbacks produce distinct state styles for idle, hovered, pressed, dragging.
	for _, tc := range []struct {
		name string
		fn   func(base.ResizeHandleContext) core.Style
		idle core.Color
	}{
		{"splitHandleStyle", splitHandleStyle, core.ThemeColor("line")},
		{"dockHandleStyle", dockHandleStyle, core.ColorBackground},
	} {
		if got := tc.fn(base.ResizeHandleContext{State: base.HandleIdle}).Background; got != tc.idle {
			t.Errorf("%s idle bg = %v, want %v", tc.name, got, tc.idle)
		}
		if got := tc.fn(base.ResizeHandleContext{State: base.HandleHovered}).Background; got != core.ColorBorder {
			t.Errorf("%s hovered bg = %v, want ColorBorder", tc.name, got)
		}
		if got := tc.fn(base.ResizeHandleContext{State: base.HandlePressed}).Background; got != core.ColorAccent {
			t.Errorf("%s pressed bg = %v, want ColorAccent", tc.name, got)
		}
		if got := tc.fn(base.ResizeHandleContext{State: base.HandleDragging}).Background; got != core.ColorAccent {
			t.Errorf("%s dragging bg = %v, want ColorAccent", tc.name, got)
		}
	}

	// Verify NodeCode updates LabelFunc and LanguageFunc in place without remounting the editor.
	var surf *pluginViewSurface
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		surf = newPluginViewSurface(
			cx,
			pluginapi.SurfaceKindToolWindow,
			"plugin-code-test",
			"acme.test",
			pluginapi.LayoutModeFill,
			nil,
			pluginapi.ViewNode{
				ID:   "root",
				Type: pluginapi.NodeColumn,
				Children: []pluginapi.ViewNode{{
					ID:       "snippet",
					Type:     pluginapi.NodeCode,
					Language: "go",
					Label:    "Go Snippet",
					Text:     "package main\nfunc main() {}\n",
				}},
			},
			nil,
		)
		return w.renderPluginViewNodeSlot(cx, surf, &popupMenu{}, surf.root.Get, false)
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(480, 240))

	const boxSel = "id:plugin-view.plugin-code-test.snippet"
	const edSel = "id:plugin-view.plugin-code-test.snippet.editor"
	app.WaitFor(edSel, uiWait)
	editorIDBefore := app.Find(edSel).ID
	if got := app.Find(boxSel).Props.Label; got != "Go Snippet" {
		t.Fatalf("initial code container label = %q, want %q", got, "Go Snippet")
	}

	onUI(app, func() {
		surf.root.Set(pluginapi.ViewNode{
			ID:   "root",
			Type: pluginapi.NodeColumn,
			Children: []pluginapi.ViewNode{{
				ID:       "snippet",
				Type:     pluginapi.NodeCode,
				Language: "python",
				Label:    "Python Snippet",
				Text:     "def main():\n    return 42\n",
			}},
		})
	})
	app.WaitUntil(uiWait, func() bool { return app.Find(boxSel).Props.Label == "Python Snippet" })
	if got := app.Find(edSel).ID; got != editorIDBefore {
		t.Fatalf("NodeCode editor remounted across Language/Label update: id %v != %v", got, editorIDBefore)
	}
}
