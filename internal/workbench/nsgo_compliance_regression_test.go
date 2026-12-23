package workbench

import (
	"bytes"
	"image"
	"image/png"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/viewer"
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
