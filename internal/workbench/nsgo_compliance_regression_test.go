package workbench

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/viewer"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func TestTerminalFindEscapeIgnoredDuringIMEComposition(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "main.go", "package main\nfunc main() {}\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.terminalPreferences.Update(func(p terminalPreferences) terminalPreferences {
			p.DisableIntegration = true
			return p
		})
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1120, 740))
	app.WaitFor("id:folder-entries", uiWait)

	app.Press("id:terminal.toggle")
	app.WaitFor("id:terminal-session", uiWait)
	app.RightClick("id:terminal-session")
	chooseWorkbenchMenu(app, "Find in Terminal")
	app.WaitFor("id:terminal.find.query", uiWait)

	app.Compose("id:terminal.find.query", "ceshi")
	app.Key("Escape")
	app.Settle()
	if !app.Exists("id:terminal.find") {
		t.Fatal("terminal find bar closed on Escape during active IME composition")
	}

	app.Commit("id:terminal.find.query", "测试")
	app.Key("Escape")
	app.WaitUntil(uiWait, func() bool { return !app.Exists("id:terminal.find") })
}

func TestNotebookCellTypingPreservesInputNodeAndFocus(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	nbJSON := `{"nbformat":4,"nbformat_minor":5,"metadata":{},"cells":[{"cell_type":"code","source":["x = 1"],"outputs":[],"metadata":{}}]}`
	writeSearchFixture(t, root, "demo.ipynb", nbJSON)

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1200, 800))
	app.WaitFor("id:folder-entries", uiWait)

	app.Post(func() {
		w.openFile(w.project.Get().root, "demo.ipynb", false)
	})
	app.WaitFor("id:jupyter.cell.0.source", uiWait)

	beforeID := app.Find("id:jupyter.cell.0.source").ID
	app.Type("id:jupyter.cell.0.source", " + 2")
	app.Settle()

	after := app.Find("id:jupyter.cell.0.source")
	if after.ID != beforeID {
		t.Fatalf("notebook cell input remounted on keystroke: node ID %d -> %d", beforeID, after.ID)
	}
	if !after.Focused {
		t.Fatal("notebook cell input lost focus after typing")
	}
	if !strings.Contains(after.Text, "x = 1 + 2") {
		t.Fatalf("notebook cell value = %q, want substring %q", after.Text, "x = 1 + 2")
	}
}

func TestProjectStructureArtifactTypingPreservesInputNode(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "go.mod", "module example.com/psdemo\n\ngo 1.24.2\n")
	writeSearchFixture(t, root, "main.go", "package main\nfunc main() {}\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1240, 800))
	app.WaitFor("id:folder-entries >> text:go.mod", uiWait)

	app.Key("mod+;")
	app.WaitFor("id:project-structure.nav.artifacts", uiWait)
	app.Press("id:project-structure.nav.artifacts")
	app.WaitFor("id:project-structure.artifacts.addJar", uiWait)
	app.Press("id:project-structure.artifacts.addJar")

	tr := locales.In("en")
	nameSel := `role:textbox "` + tr.ProjectStructureArtifactName() + `"`
	app.WaitFor(nameSel, uiWait)

	beforeID := app.Find(nameSel).ID
	app.Type(nameSel, "-v2")
	app.Settle()

	after := app.Find(nameSel)
	if after.ID != beforeID {
		t.Fatalf("artifact name input remounted on keystroke: node ID %d -> %d", beforeID, after.ID)
	}
	if !after.Focused {
		t.Fatal("artifact name input lost focus after typing")
	}
	if !strings.HasSuffix(after.Text, "-v2") {
		t.Fatalf("artifact name value = %q, want suffix -v2", after.Text)
	}
}

func TestProjectStructureArtifactDeleteFirstUpdatesDetailState(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "go.mod", "module example.com/psdelete\n\ngo 1.24.2\n")
	writeSearchFixture(t, root, "main.go", "package main\nfunc main() {}\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1240, 800))
	app.WaitFor("id:folder-entries >> text:go.mod", uiWait)

	app.Key("mod+;")
	app.WaitFor("id:project-structure.nav.artifacts", uiWait)
	app.Press("id:project-structure.nav.artifacts")
	app.WaitFor("id:project-structure.artifacts.addJar", uiWait)

	tr := locales.In("en")
	nameSel := `role:textbox "` + tr.ProjectStructureArtifactName() + `"`

	// Add first artifact and give it a distinct prefix.
	app.Press("id:project-structure.artifacts.addJar")
	app.WaitFor(nameSel, uiWait)
	app.Type(nameSel, "-Alpha")
	app.Settle()
	alphaName := app.Find(nameSel).Text

	// Add second artifact and give it a distinct prefix.
	app.Press("id:project-structure.artifacts.addJar")
	app.WaitUntil(uiWait, func() bool { return app.Find(nameSel).Text != alphaName })
	app.Type(nameSel, "-Beta")
	app.Settle()
	betaName := app.Find(nameSel).Text

	// Select the first artifact (alphaName) and delete it.
	app.Press("id:project-structure.section.artifacts >> text:" + alphaName)
	app.WaitUntil(uiWait, func() bool { return app.Find(nameSel).Text == alphaName })
	app.Press("id:project-structure.artifacts.remove")

	// betaName should immediately become the active selection and stay editable without remounting.
	app.WaitUntil(uiWait, func() bool { return app.Find(nameSel).Text == betaName })
	beforeID := app.Find(nameSel).ID
	app.Type(nameSel, "-next")
	app.Settle()

	after := app.Find(nameSel)
	if after.ID != beforeID {
		t.Fatalf("artifact input remounted after deleting first item and typing: %d -> %d", beforeID, after.ID)
	}
	if !strings.Contains(after.Text, "-next") {
		t.Fatalf("artifact name after delete + type = %q, want substring -next", after.Text)
	}
}

func TestAsyncDecodedImageCacheBoundedLRUAndPerKeySignal(t *testing.T) {
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, image.NewRGBA(image.Rect(0, 0, 16, 16))); err != nil {
		t.Fatal(err)
	}
	pngBytes := pngBuf.Bytes()

	gateA := make(chan struct{})
	gateB := make(chan struct{})
	var renderA, renderB atomic.Int32
	var cache *asyncDecodedImageCache

	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cache = newAsyncDecodedImageCache(cx)
		cache.maxEntries = 2
		return core.View{
			Children: []core.Node{
				core.Dynamic(func(cx *core.Scope) core.Node {
					renderA.Add(1)
					_, _, ready := cache.get("key-a", func() (*viewer.Image, error) {
						<-gateA
						return viewer.DecodeImage(pngBytes, "a.png")
					})
					if ready {
						return core.Text{TestID: "cache-a-ready", Content: "ready"}
					}
					return core.Text{TestID: "cache-a-loading", Content: "loading"}
				}),
				core.Dynamic(func(cx *core.Scope) core.Node {
					renderB.Add(1)
					_, _, ready := cache.get("key-b", func() (*viewer.Image, error) {
						<-gateB
						return viewer.DecodeImage(pngBytes, "b.png")
					})
					if ready {
						return core.Text{TestID: "cache-b-ready", Content: "ready"}
					}
					return core.Text{TestID: "cache-b-loading", Content: "loading"}
				}),
			},
		}
	})

	app.WaitFor("id:cache-a-loading", uiWait)
	app.WaitFor("id:cache-b-loading", uiWait)
	bBefore := renderB.Load()

	// Completing key-a must re-render key-a without cascading to key-b.
	close(gateA)
	app.WaitFor("id:cache-a-ready", uiWait)
	if got := renderB.Load(); got != bBefore {
		t.Fatalf("key-a completion cascaded re-render to key-b: renderB %d -> %d", bBefore, got)
	}

	close(gateB)
	app.WaitFor("id:cache-b-ready", uiWait)

	// Requesting a 3rd key with maxEntries=2 must evict the LRU entry (key-a).
	var decodeCDone atomic.Bool
	app.Post(func() {
		_, _, _ = cache.get("key-c", func() (*viewer.Image, error) {
			defer decodeCDone.Store(true)
			return viewer.DecodeImage(pngBytes, "c.png")
		})
	})
	app.WaitUntil(uiWait, func() bool {
		if !decodeCDone.Load() {
			return false
		}
		var ready bool
		app.Post(func() {
			if e, ok := cache.entries["key-c"]; ok {
				ready = e.ready
			}
		})
		app.Settle()
		return ready
	})

	var count int
	var hasA, hasB, hasC bool
	app.Post(func() {
		count = len(cache.entries)
		_, hasA = cache.entries["key-a"]
		_, hasB = cache.entries["key-b"]
		_, hasC = cache.entries["key-c"]
	})
	app.Settle()
	if count != 2 || hasA || !hasB || !hasC {
		t.Fatalf("LRU eviction state = (count=%d, a=%v, b=%v, c=%v), want (2, false, true, true)", count, hasA, hasB, hasC)
	}
}

func writeTestPNG(t *testing.T, path string, base color.RGBA, changedPixels int, accent color.RGBA) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for y := range 4 {
		for x := range 4 {
			img.SetRGBA(x, y, base)
		}
	}
	for i := range changedPixels {
		img.SetRGBA(i%4, i/4, accent)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCommitDialogPartiallyStagedImageDiffRefreshesOnToggle(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	initGitFixture(t, root)
	imgPath := filepath.Join(root, "icon.png")
	red := color.RGBA{R: 220, G: 40, B: 40, A: 255}
	green := color.RGBA{R: 40, G: 200, B: 60, A: 255}
	blue := color.RGBA{R: 40, G: 90, B: 230, A: 255}

	// HEAD: solid red 4x4 PNG.
	writeTestPNG(t, imgPath, red, 0, red)
	execGit(t, root, "add", "icon.png")
	execGit(t, root, "commit", "-qm", "Add icon")

	// Staged (:0): 1 pixel changed from HEAD.
	writeTestPNG(t, imgPath, red, 1, green)
	execGit(t, root, "add", "icon.png")

	// Worktree: 3 pixels changed relative to :0 (pixels 0, 1, 2 -> blue).
	writeTestPNG(t, imgPath, red, 3, blue)

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1200, 800))
	app.WaitFor("id:git.head", uiWait)

	change := workspace.GitChange{Path: "icon.png", Index: 'M', Worktree: 'M'}
	app.Post(func() {
		tree := w.project.Get()
		tree.git.selected.Set(trackedGitSelection{change: change, index: true})
		w.openGitCommitDialog(tree)
	})
	app.WaitFor("id:commit.dialog.diff-preview", uiWait)
	app.WaitFor("id:git-image-diff >> text:1 / 16 pixels changed", uiWait)

	// Switch to the unstaged entry for the exact same partially-staged image path.
	app.Post(func() {
		tree := w.project.Get()
		tree.git.selected.Set(trackedGitSelection{change: change, index: false})
	})
	app.WaitFor("id:git-image-diff >> text:3 / 16 pixels changed", uiWait)
}

func TestTerminalEscapeToEditorGlobalAndProjectOverride(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "main.go", "package main\nfunc main() {}\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.terminalPreferences.Update(func(p terminalPreferences) terminalPreferences {
			p.DisableIntegration = true
			p.EscapeToEditor = true
			return p
		})
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1120, 740))
	app.WaitFor("id:folder-entries >> text:main.go", uiWait)

	// Open an editor file so Focus Editor has a target.
	app.Post(func() { w.openFile(w.project.Get().root, "main.go", false) })
	app.WaitFor("id:document-editor", uiWait)

	paneNow := func() string {
		var p string
		readOnEngine(app, func() { p = w.pane.GetUntracked() })
		return p
	}

	focusTerminal := func() {
		app.WaitFor("id:terminal-session-screen", uiWait)
		app.Post(func() {
			if tab := w.project.Get().terminals.active.Get(); tab != nil {
				tab.ref.Focus()
			}
		})
		app.WaitUntil(uiWait, func() bool { return paneNow() == terminalPaneID })
	}

	// Open and focus the terminal.
	app.Press("id:terminal.toggle")
	focusTerminal()

	// 1. Global EscapeToEditor=true: Escape passes through terminal and focuses editor.
	app.Key("Escape")
	app.WaitUntil(uiWait, func() bool { return paneNow() == "editor" })

	// 2. Global EscapeToEditor=false: Escape stays inside terminal.
	app.Post(func() {
		w.terminalPreferences.Update(func(p terminalPreferences) terminalPreferences {
			p.EscapeToEditor = false
			return p
		})
	})
	app.Settle()
	focusTerminal()
	app.Key("Escape")
	app.Settle()
	if pane := paneNow(); pane != terminalPaneID {
		t.Fatalf("Escape left terminal when EscapeToEditor=false: pane = %q, want %q", pane, terminalPaneID)
	}

	// 3. Project override EscapeToEditor=true overrides global false.
	app.Post(func() {
		override := w.terminalPreferences.GetUntracked()
		override.EscapeToEditor = true
		w.terminalProjectApps.Set(map[string]terminalPreferences{root: override})
	})
	app.Settle()
	focusTerminal()
	app.Key("Escape")
	app.WaitUntil(uiWait, func() bool { return paneNow() == "editor" })
}

func TestGitFileDiffBusyToggleDoesNotRemountDiffView(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	initGitFixture(t, root)
	writeSearchFixture(t, root, "main.go", "package main\n\nfunc main() {\n\tprintln(\"v1\")\n}\n")
	execGit(t, root, "add", "main.go")
	execGit(t, root, "commit", "-qm", "Initial")
	writeSearchFixture(t, root, "main.go", "package main\n\nfunc main() {\n\tprintln(\"v2\")\n}\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1200, 800))
	app.WaitFor("id:git.head", uiWait)

	app.Post(func() {
		tree := w.project.Get()
		w.openGitChangeDiff(tree, trackedGitSelection{
			change: workspace.GitChange{Path: "main.go", Index: ' ', Worktree: 'M'},
			index:  false,
		})
	})
	app.WaitFor("id:git-file-diff.patch", uiWait)

	beforeID := app.Find("id:git-file-diff.patch").ID
	app.Post(func() {
		tree := w.project.Get()
		tree.git.busy.Set(true)
	})
	app.Settle()
	app.Post(func() {
		tree := w.project.Get()
		tree.git.busy.Set(false)
	})
	app.Settle()

	afterID := app.Find("id:git-file-diff.patch").ID
	if afterID != beforeID {
		t.Fatalf("git file diff view remounted on git.busy toggle: node ID %d -> %d", beforeID, afterID)
	}
}
