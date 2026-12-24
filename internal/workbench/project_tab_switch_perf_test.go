package workbench

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/pprof"
	"slices"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	baseeditor "github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/locales"
)

func setupRealisticMultiProjectFixture(t *testing.T, parent, name, modPath string) (string, []string) {
	t.Helper()
	root := filepath.Join(parent, name)
	files := map[string]string{
		"go.mod":                         fmt.Sprintf("module %s\n\ngo 1.24\n", modPath),
		"pom.xml":                        fmt.Sprintf("<project><modelVersion>4.0.0</modelVersion><groupId>com.example</groupId><artifactId>%s</artifactId><version>1.0.0</version></project>\n", name),
		"cmd/server/main.go":             buildPerfGoFile("main", 45, false),
		"internal/service/handler.go":    buildPerfGoFile("service", 50, false),
		"internal/service/worker.py":     buildPerfPythonFile(55, false),
		"internal/model/Controller.java": buildPerfJavaFile(50, false),
		"web/dashboard.ts":               buildPerfTSFile(55, false),
		"README.md":                      buildPerfMarkdownFile(30),
		"config/settings.json":           buildPerfJSONFile(120),
		"internal/service/large.go":      buildPerfGoFile("service", 100, false),
	}
	for rel, content := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runGit := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Perf Test",
			"GIT_AUTHOR_EMAIL=perf@example.com",
			"GIT_COMMITTER_NAME=Perf Test",
			"GIT_COMMITTER_EMAIL=perf@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
	}
	runGit("init", "-q")
	runGit("add", ".")
	runGit("commit", "-q", "-m", "initial commit")

	// Modify working-tree files so Git status and diff gutter markers are active.
	modified := map[string]string{
		"cmd/server/main.go":          buildPerfGoFile("main", 45, true),
		"internal/service/handler.go": buildPerfGoFile("service", 50, true),
		"internal/service/worker.py":  buildPerfPythonFile(55, true),
		"web/dashboard.ts":            buildPerfTSFile(55, true),
	}
	for rel, content := range modified {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	openOrder := []string{
		"cmd/server/main.go",
		"internal/service/handler.go",
		"internal/service/worker.py",
		"internal/model/Controller.java",
		"web/dashboard.ts",
		"README.md",
		"config/settings.json",
		"internal/service/large.go",
	}
	return root, openOrder
}

func trustProjectPath(t *testing.T, w *workbench, path string) {
	t.Helper()
	canonical, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	trust := w.projectTrust.Get()
	if trust.Projects == nil {
		trust.Projects = map[string]bool{}
	}
	trust.Projects[canonical] = true
	trust.Initialized = true
	if err := w.projectTrust.Set(trust); err != nil {
		t.Fatal(err)
	}
}

func TestProjectTabSwitchLatency(t *testing.T) {
	parent := t.TempDir()
	projA, filesA := setupRealisticMultiProjectFixture(t, parent, "alpha-service", "example.com/alpha")
	projB, filesB := setupRealisticMultiProjectFixture(t, parent, "beta-engine", "example.com/beta")
	if raceDetectorEnabled {
		filesA = filesA[:5]
		filesB = filesB[:5]
	}

	var wb *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		wb = newWorkbench(cx)
		openTrustedFixture(t, wb, projA)
		return wb.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}),
		nsgotest.Size(1440, 900), nsgotest.PendingAlerts())

	postSync := func(fn func()) {
		app.Post(fn)
		app.Settle()
	}

	app.WaitFor("id:folder-entries >> text:go.mod", 10*time.Second)

	// Expand directories and open editor tabs in Project A.
	postSync(func() {
		tree := wb.project.Get()
		for _, dir := range []string{"cmd", "cmd/server", "internal", "internal/service", "internal/model", "web", "config"} {
			tree.read(dir)
		}
		tree.expanded.Set([]string{".", "cmd", "cmd/server", "internal", "internal/service", "internal/model", "web", "config"})
		for _, rel := range filesA {
			wb.openFile(tree.root, filepath.FromSlash(rel), false)
		}
	})
	lastA := filepath.Base(filesA[len(filesA)-1])
	app.WaitFor("role:tab "+lastA, 10*time.Second)

	// Open Project B in a second project tab, expand its tree, and open editor tabs.
	postSync(func() {
		trustProjectPath(t, wb, projB)
		wb.openProjectInTab(projB)
	})
	app.WaitFor("id:project-tabs >> role:tab beta-engine", 10*time.Second)
	app.WaitFor("id:folder-entries >> text:go.mod", 10*time.Second)

	postSync(func() {
		tree := wb.project.Get()
		for _, dir := range []string{"cmd", "cmd/server", "internal", "internal/service", "internal/model", "web", "config"} {
			tree.read(dir)
		}
		tree.expanded.Set([]string{".", "cmd", "cmd/server", "internal", "internal/service", "internal/model", "web", "config"})
		for _, rel := range filesB {
			wb.openFile(tree.root, filepath.FromSlash(rel), false)
		}
	})
	lastB := filepath.Base(filesB[len(filesB)-1])
	app.WaitFor("role:tab "+lastB, 10*time.Second)

	// Let background jobs settle before measuring switches.
	time.Sleep(500 * time.Millisecond)
	app.Settle()

	// Warm-up: visit both project tabs once.
	app.Press("id:project-tabs >> role:tab alpha-service")
	app.Press("id:project-tabs >> role:tab beta-engine")
	time.Sleep(200 * time.Millisecond)
	app.Settle()

	// Record node IDs before switching to verify zero view teardown/remount.
	app.Press("id:project-tabs >> role:tab alpha-service")
	alphaEditorIDBefore := app.Find("id:document-editor").ID
	alphaTreeIDBefore := app.Find("id:folder-entries").ID
	tabBarIDBefore := app.Find("id:project-tabs").ID

	var profFile *os.File
	if profPath := os.Getenv("PROJECT_TAB_SWITCH_CPUPROFILE"); profPath != "" {
		f, err := os.Create(profPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := pprof.StartCPUProfile(f); err != nil {
			f.Close()
			t.Fatal(err)
		}
		profFile = f
	}

	rounds := 5
	if raceDetectorEnabled {
		rounds = 2
	}
	names := []string{"beta-engine", "alpha-service"}
	var pressSamples []time.Duration
	for range rounds {
		for _, name := range names {
			start := time.Now()
			app.Press("id:project-tabs >> role:tab " + name)
			pressSamples = append(pressSamples, time.Since(start))
		}
	}

	// Measure direct UI-thread switchProjectTab execution time and commit/settle time.
	var pTabs []*projectTab
	postSync(func() {
		pTabs = slices.Clone(wb.projectTabs.Get())
	})
	var uiHandlerSamples []time.Duration
	var uiTotalSamples []time.Duration
	for range rounds {
		for _, pt := range pTabs {
			target := pt
			var handlerDur time.Duration
			totalStart := time.Now()
			app.Post(func() {
				start := time.Now()
				wb.switchProjectTab(target)
				handlerDur = time.Since(start)
			})
			app.Settle()
			uiTotalSamples = append(uiTotalSamples, time.Since(totalStart))
			uiHandlerSamples = append(uiHandlerSamples, handlerDur)
		}
	}

	if profFile != nil {
		pprof.StopCPUProfile()
		_ = profFile.Close()
	}

	app.Press("id:project-tabs >> role:tab alpha-service")
	alphaEditorIDAfter := app.Find("id:document-editor").ID
	alphaTreeIDAfter := app.Find("id:folder-entries").ID
	tabBarIDAfter := app.Find("id:project-tabs").ID

	summarize := func(samples []time.Duration) (mean, p50, p95, maxD time.Duration) {
		sorted := slices.Clone(samples)
		slices.Sort(sorted)
		var total time.Duration
		for _, d := range sorted {
			total += d
		}
		return total / time.Duration(len(sorted)),
			percentileDuration(sorted, 0.50),
			percentileDuration(sorted, 0.95),
			sorted[len(sorted)-1]
	}

	pMean, pP50, pP95, pMax := summarize(pressSamples)
	hMean, hP50, hP95, hMax := summarize(uiHandlerSamples)
	tMean, tP50, tP95, tMax := summarize(uiTotalSamples)

	t.Logf("Target=%q Switches=%d | Press mean=%.2fms p50=%.2fms p95=%.2fms max=%.2fms | UI-handler mean=%.2fms p50=%.2fms p95=%.2fms max=%.2fms | UI+Settle mean=%.2fms p50=%.2fms p95=%.2fms max=%.2fms",
		nsgotest.Target(), len(pressSamples),
		float64(pMean)/float64(time.Millisecond), float64(pP50)/float64(time.Millisecond), float64(pP95)/float64(time.Millisecond), float64(pMax)/float64(time.Millisecond),
		float64(hMean)/float64(time.Millisecond), float64(hP50)/float64(time.Millisecond), float64(hP95)/float64(time.Millisecond), float64(hMax)/float64(time.Millisecond),
		float64(tMean)/float64(time.Millisecond), float64(tP50)/float64(time.Millisecond), float64(tP95)/float64(time.Millisecond), float64(tMax)/float64(time.Millisecond),
	)

	if alphaEditorIDBefore != alphaEditorIDAfter {
		t.Fatalf("editor node ID changed from %d to %d across project tab switches (unexpected remount)", alphaEditorIDBefore, alphaEditorIDAfter)
	}
	if alphaTreeIDBefore != alphaTreeIDAfter {
		t.Fatalf("project tree node ID changed from %d to %d across project tab switches (unexpected remount)", alphaTreeIDBefore, alphaTreeIDAfter)
	}
	if tabBarIDBefore != tabBarIDAfter {
		t.Fatalf("project tab bar node ID changed from %d to %d across project tab switches (unexpected remount)", tabBarIDBefore, tabBarIDAfter)
	}

	// Regression gate: UI-thread switchProjectTab must remain well under a single
	// 60Hz frame (16ms) in non-race runs, with generous headroom under -race CI
	// and shared CI runners.
	if raceDetectorEnabled {
		if hP95 > 250*time.Millisecond {
			t.Fatalf("UI-thread switchProjectTab (-race) p95 = %v, want <= 250ms", hP95)
		}
	} else {
		if hP95 > 16*time.Millisecond {
			t.Fatalf("UI-thread switchProjectTab p95 = %v, want <= 16ms", hP95)
		}
		if tP95 > 55*time.Millisecond {
			t.Fatalf("UI+Settle switchProjectTab p95 = %v, want <= 55ms", tP95)
		}
	}
}

func TestProjectTabSwitchPreservesStateAndDisposesCleanly(t *testing.T) {
	parent := t.TempDir()
	projA, _ := setupRealisticMultiProjectFixture(t, parent, "alpha-service", "example.com/alpha")
	projB, _ := setupRealisticMultiProjectFixture(t, parent, "beta-engine", "example.com/beta")
	projC, _ := setupRealisticMultiProjectFixture(t, parent, "gamma-worker", "example.com/gamma")

	var wb *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		wb = newWorkbench(cx)
		openTrustedFixture(t, wb, projA)
		return wb.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}),
		nsgotest.Size(1440, 900), nsgotest.PendingAlerts())

	postSync := func(fn func()) {
		app.Post(fn)
		app.Settle()
	}

	app.WaitFor("id:folder-entries >> text:go.mod", 10*time.Second)

	// Project A: open two files, select handler.go, move caret/scroll, make unsaved edit, select go.mod in tree.
	postSync(func() {
		tree := wb.project.Get()
		wb.openFile(tree.root, filepath.FromSlash("cmd/server/main.go"), false)
		wb.openFile(tree.root, filepath.FromSlash("internal/service/handler.go"), false)
	})
	app.WaitFor("role:tab handler.go", 10*time.Second)
	alphaEditorID := app.Find("id:document-editor").ID
	alphaTreeID := app.Find("id:folder-entries").ID
	wantAlphaPos := baseeditor.Position{Line: 27, Column: 2}
	wantAlphaScroll := core.Point{Y: 420}
	postSync(func() {
		tab := wb.active.Get()
		tab.ref.SetSelections([]baseeditor.Selection{{Anchor: wantAlphaPos, Head: wantAlphaPos}})
		tab.ref.SetScrollOffset(wantAlphaScroll)
		wb.project.Get().selected.Set("go.mod")
	})
	app.WaitUntil(uiWait, func() bool { return app.Find("id:caret-position").Text == "28:3" })
	app.Focus("label:Code editor")
	app.Commit("label:Code editor", "// alpha-edit ")
	app.WaitUntil(uiWait, func() bool { return app.Exists("id:document-dirty") })
	wantAlphaCaret := app.Find("id:caret-position").Text

	// Project B: open in tab, open worker.py and large.go, set distinct caret/scroll/tree selection.
	postSync(func() {
		trustProjectPath(t, wb, projB)
		wb.openProjectInTab(projB)
	})
	app.WaitFor("id:project-tabs >> role:tab beta-engine", 10*time.Second)
	app.WaitFor("id:folder-entries >> text:go.mod", 10*time.Second)
	postSync(func() {
		tree := wb.project.Get()
		wb.openFile(tree.root, filepath.FromSlash("internal/service/worker.py"), false)
		wb.openFile(tree.root, filepath.FromSlash("internal/service/large.go"), false)
	})
	app.WaitFor("role:tab large.go", 10*time.Second)
	betaEditorID := app.Find("id:document-editor").ID
	betaTreeID := app.Find("id:folder-entries").ID
	wantBetaPos := baseeditor.Position{Line: 95, Column: 2}
	wantBetaScroll := core.Point{Y: 1200}
	postSync(func() {
		tab := wb.active.Get()
		tab.ref.SetSelections([]baseeditor.Selection{{Anchor: wantBetaPos, Head: wantBetaPos}})
		tab.ref.SetScrollOffset(wantBetaScroll)
		wb.project.Get().selected.Set("pom.xml")
	})
	app.WaitUntil(uiWait, func() bool { return app.Find("id:caret-position").Text == "96:3" })

	// Project C: open in tab, open dashboard.ts, set distinct caret/tree selection.
	postSync(func() {
		trustProjectPath(t, wb, projC)
		wb.openProjectInTab(projC)
	})
	app.WaitFor("id:project-tabs >> role:tab gamma-worker", 10*time.Second)
	app.WaitFor("id:folder-entries >> text:go.mod", 10*time.Second)
	postSync(func() {
		tree := wb.project.Get()
		wb.openFile(tree.root, filepath.FromSlash("web/dashboard.ts"), false)
	})
	app.WaitFor("role:tab dashboard.ts", 10*time.Second)
	gammaEditorID := app.Find("id:document-editor").ID
	wantGammaPos := baseeditor.Position{Line: 20, Column: 2}
	postSync(func() {
		tab := wb.active.Get()
		tab.ref.SetSelections([]baseeditor.Selection{{Anchor: wantGammaPos, Head: wantGammaPos}})
		wb.project.Get().selected.Set("README.md")
	})
	app.WaitUntil(uiWait, func() bool { return app.Find("id:caret-position").Text == "21:3" })

	tabBarID := app.Find("id:project-tabs").ID

	// Capture tab pointers to verify clean disposal later.
	var tabA, tabB, tabC *projectTab
	postSync(func() {
		for _, pt := range wb.projectTabs.Get() {
			switch filepath.Base(pt.tree.root.Path) {
			case "alpha-service":
				tabA = pt
			case "beta-engine":
				tabB = pt
			case "gamma-worker":
				tabC = pt
			}
		}
	})
	if tabA == nil || tabB == nil || tabC == nil {
		t.Fatalf("expected all 3 project tabs, got (%v, %v, %v)", tabA, tabB, tabC)
	}

	// Bounce repeatedly across all 3 projects via clicks and menu cycling.
	for range 2 {
		app.Press("id:project-tabs >> role:tab alpha-service")
		app.Press("id:project-tabs >> role:tab beta-engine")
		app.Press("id:project-tabs >> role:tab gamma-worker")
	}
	app.ChooseMenu("Window", "Next Project Tab")
	app.WaitUntil(uiWait, func() bool { return wb.windowTitle == "alpha-service – handler.go" })
	app.ChooseMenu("Window", "Previous Project Tab")
	app.WaitUntil(uiWait, func() bool { return wb.windowTitle == "gamma-worker – dashboard.ts" })

	// Verify Project A preserved editor node ID, tree node ID, caret, scroll, dirty state, unsaved text, and tree selection.
	app.Press("id:project-tabs >> role:tab alpha-service")
	if got := app.Find("id:project-tabs").ID; got != tabBarID {
		t.Fatalf("project-tabs node ID changed from %d to %d", tabBarID, got)
	}
	if got := app.Find("id:document-editor").ID; got != alphaEditorID {
		t.Fatalf("alpha-service editor node ID changed from %d to %d", alphaEditorID, got)
	}
	if got := app.Find("id:folder-entries").ID; got != alphaTreeID {
		t.Fatalf("alpha-service tree node ID changed from %d to %d", alphaTreeID, got)
	}
	if got := app.Find("id:caret-position").Text; got != wantAlphaCaret {
		t.Fatalf("alpha-service caret = %q, want %q", got, wantAlphaCaret)
	}
	if !app.Exists("id:document-dirty") {
		t.Fatal("alpha-service lost dirty indicator across project tab switches")
	}
	var alphaScroll core.Point
	var alphaSel string
	postSync(func() {
		alphaScroll = wb.active.Get().ref.ScrollOffset()
		alphaSel = wb.project.Get().selected.Get()
	})
	if alphaScroll.Y != wantAlphaScroll.Y {
		t.Fatalf("alpha-service scroll Y = %v, want %v", alphaScroll.Y, wantAlphaScroll.Y)
	}
	if alphaSel != "go.mod" {
		t.Fatalf("alpha-service tree selection = %q, want go.mod", alphaSel)
	}

	// Verify Project B preserved editor node ID, tree node ID, caret, scroll, and tree selection.
	app.Press("id:project-tabs >> role:tab beta-engine")
	if got := app.Find("id:document-editor").ID; got != betaEditorID {
		t.Fatalf("beta-engine editor node ID changed from %d to %d", betaEditorID, got)
	}
	if got := app.Find("id:folder-entries").ID; got != betaTreeID {
		t.Fatalf("beta-engine tree node ID changed from %d to %d", betaTreeID, got)
	}
	if got := app.Find("id:caret-position").Text; got != "96:3" {
		t.Fatalf("beta-engine caret = %q, want 96:3", got)
	}
	var betaScroll core.Point
	var betaSel string
	postSync(func() {
		betaScroll = wb.active.Get().ref.ScrollOffset()
		betaSel = wb.project.Get().selected.Get()
	})
	if betaScroll.Y != wantBetaScroll.Y {
		t.Fatalf("beta-engine scroll Y = %v, want %v", betaScroll.Y, wantBetaScroll.Y)
	}
	if betaSel != "pom.xml" {
		t.Fatalf("beta-engine tree selection = %q, want pom.xml", betaSel)
	}

	// Verify Project C preserved editor node ID, caret, and tree selection.
	app.Press("id:project-tabs >> role:tab gamma-worker")
	if got := app.Find("id:document-editor").ID; got != gammaEditorID {
		t.Fatalf("gamma-worker editor node ID changed from %d to %d", gammaEditorID, got)
	}
	if got := app.Find("id:caret-position").Text; got != "21:3" {
		t.Fatalf("gamma-worker caret = %q, want 21:3", got)
	}

	// Wait for debounced startupProject persistence to flush after settling on gamma-worker.
	app.WaitUntil(2*time.Second, func() bool {
		return wb.startupProject.GetUntracked() == tabC.tree.root.Path
	})

	// Close background project B cleanly and verify its Holder and project context are disposed.
	app.Post(func() { wb.closeProjectTab(tabB) })
	app.WaitForGone("id:project-tabs >> role:tab beta-engine", uiWait)
	var betaDisposed bool
	postSync(func() {
		betaDisposed = tabB.content == nil && tabB.tree.ctx.Err() != nil && !slices.Contains(wb.projectTabs.Get(), tabB)
	})
	if !betaDisposed {
		t.Fatal("closing background project tab beta-engine did not dispose its Holder and context")
	}

	// Close active project C cleanly; should fall back to alpha-service, hide project-tabs, and dispose C.
	app.Post(func() { wb.closeProjectTab(tabC) })
	app.WaitForGone("id:project-tabs", uiWait)
	app.WaitUntil(uiWait, func() bool { return wb.windowTitle == "alpha-service – handler.go" })
	var gammaDisposed bool
	postSync(func() {
		gammaDisposed = tabC.content == nil && tabC.tree.ctx.Err() != nil && len(wb.projectTabs.Get()) == 1
	})
	if !gammaDisposed {
		t.Fatal("closing active project tab gamma-worker did not dispose its Holder and context")
	}
	if got := app.Find("id:document-editor").ID; got != alphaEditorID {
		t.Fatalf("alpha-service editor node ID changed after closing sibling project tabs: %d -> %d", alphaEditorID, got)
	}
}

func TestProjectTabSwitchFlushesStartupProjectOnImmediateClose(t *testing.T) {
	parent := t.TempDir()
	projA := filepath.Join(parent, "proj-a")
	projB := filepath.Join(parent, "proj-b")
	writeSearchFixture(t, projA, "a.go", "package a\n\nfunc A() {}\n")
	writeSearchFixture(t, projB, "b.go", "package b\n\nfunc B() {}\n")

	var wb *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		wb = newWorkbench(cx)
		openTrustedFixture(t, wb, projA)
		return wb.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}),
		nsgotest.Size(1280, 800), nsgotest.PendingAlerts())

	app.WaitFor("id:folder-entries >> text:a.go", uiWait)
	app.Post(func() {
		trustProjectPath(t, wb, projB)
		wb.openProjectInTab(projB)
	})
	app.WaitFor("id:project-tabs >> role:tab proj-b", uiWait)
	app.WaitFor("id:folder-entries >> text:b.go", uiWait)

	// Switch back to proj-a and immediately close/save sessions well within the
	// 400ms debounce window; startupProject must flush synchronously.
	var wantPath, gotPath string
	var stillDirty bool
	app.Post(func() {
		tabs := wb.projectTabs.Get()
		var tabA *projectTab
		for _, pt := range tabs {
			if filepath.Base(pt.tree.root.Path) == "proj-a" {
				tabA = pt
				break
			}
		}
		if tabA == nil {
			t.Fatal("missing proj-a tab")
		}
		wantPath = tabA.tree.root.Path
		wb.switchProjectTab(tabA)
		wb.saveAllClosingEditorSessions()
		gotPath = wb.startupProject.GetUntracked()
		stillDirty = wb.pendingStartupProjectDirty
	})
	app.Settle()

	if gotPath != wantPath {
		t.Fatalf("startupProject after immediate close = %q, want %q", gotPath, wantPath)
	}
	if stillDirty {
		t.Fatal("pendingStartupProjectDirty remained true after saveAllClosingEditorSessions")
	}
}

func TestProjectTabSwitchDialogIsolationAndKeyboardFocus(t *testing.T) {
	parent := t.TempDir()
	projA := filepath.Join(parent, "proj-alpha")
	projB := filepath.Join(parent, "proj-beta")
	writeSearchFixture(t, projA, "alpha.go", "package alpha\n\nfunc Alpha() {}\n")
	writeSearchFixture(t, projB, "beta.go", "package beta\n\nfunc Beta() {}\n")

	var wb *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		wb = newWorkbench(cx)
		openTrustedFixture(t, wb, projA)
		return wb.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}),
		nsgotest.Size(1280, 800), nsgotest.PendingAlerts())

	app.WaitFor("id:folder-entries >> text:alpha.go", uiWait)
	app.DoublePress("id:folder-entries >> text:alpha.go")
	app.WaitFor("id:document-editor >> text:func Alpha()", uiWait)
	app.Focus("label:Code editor")

	app.Post(func() {
		trustProjectPath(t, wb, projB)
		wb.openProjectInTab(projB)
	})
	app.WaitFor("id:project-tabs >> role:tab proj-beta", uiWait)
	app.WaitFor("id:folder-entries >> text:beta.go", uiWait)
	app.DoublePress("id:folder-entries >> text:beta.go")
	app.WaitFor("id:document-editor >> text:func Beta()", uiWait)
	app.Focus("label:Code editor")

	// Switch via keyboard shortcut (Next Project Tab -> proj-alpha) and verify
	// editor focus restores so IME/text input commits straight into alpha.go.
	app.Key("mod+alt+pagedown")
	app.WaitUntil(uiWait, func() bool { return wb.windowTitle == "proj-alpha – alpha.go" })
	app.WaitUntil(uiWait, func() bool {
		b := wb.active.GetUntracked()
		return b != nil && b.editorFocus.GetUntracked()
	})
	app.Commit("label:Code editor", "// kbd-a\n")
	app.WaitUntil(uiWait, func() bool { return app.Exists("id:document-dirty") })

	// Switch via keyboard shortcut back to proj-beta and verify focus restores there too.
	app.Key("mod+alt+pagedown")
	app.WaitUntil(uiWait, func() bool { return wb.windowTitle == "proj-beta – beta.go" })
	app.WaitUntil(uiWait, func() bool {
		b := wb.active.GetUntracked()
		return b != nil && b.editorFocus.GetUntracked()
	})

	// P1-3: Opening duplicates dialog in proj-beta must mount only once (not in detached proj-alpha)
	// and closing it must return focus cleanly to proj-beta's editor.
	app.Post(func() { wb.openDialog.Set(locateDuplicatesID) })
	app.WaitFor("id:duplicates-dialog", uiWait)
	if count := len(app.Query("id:duplicates-dialog")); count != 1 {
		t.Fatalf("duplicates-dialog count = %d, want 1", count)
	}
	app.Post(func() { wb.openDialog.Set("") })
	app.WaitForGone("id:duplicates-dialog", uiWait)
	app.WaitUntil(uiWait, func() bool {
		b := wb.active.GetUntracked()
		return wb.project.GetUntracked() != nil &&
			filepath.Base(wb.project.GetUntracked().root.Path) == "proj-beta" &&
			b != nil && b.editorFocus.GetUntracked()
	})

	// P1-3: Opening remote ports dialog in proj-beta must mount only once and close cleanly.
	app.Post(func() { wb.openDialog.Set(remoteForwardPortID) })
	app.WaitFor("id:remote-ports.dialog", uiWait)
	if count := len(app.Query("id:remote-ports.dialog")); count != 1 {
		t.Fatalf("remote-ports.dialog count = %d, want 1", count)
	}
	app.Post(func() { wb.openDialog.Set("") })
	app.WaitForGone("id:remote-ports.dialog", uiWait)
}

func TestProjectTabSwitchSplitGroupsAndCustomEditorTabs(t *testing.T) {
	parent := t.TempDir()
	projA := filepath.Join(parent, "split-alpha")
	projB := filepath.Join(parent, "split-beta")
	writeSearchFixture(t, projA, "left.go", "package alpha\n\nfunc Left() {}\n")
	writeSearchFixture(t, projA, "right.go", "package alpha\n\nfunc Right() {}\n")
	writeSearchFixture(t, projB, "solo.go", "package beta\n\nfunc Solo() {}\n")

	var wb *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		wb = newWorkbench(cx)
		openTrustedFixture(t, wb, projA)
		return wb.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}),
		nsgotest.Size(1440, 900), nsgotest.PendingAlerts())

	app.WaitFor("id:folder-entries >> text:left.go", uiWait)
	app.DoublePress("id:folder-entries >> text:left.go")
	app.WaitFor("role:tab left.go", uiWait)
	app.DoublePress("id:folder-entries >> text:right.go")
	app.WaitFor("role:tab right.go", uiWait)

	// Split right.go into a second editor group and open a custom input tab in split-alpha.
	app.Post(func() {
		wb.splitTab(wb.active.Get(), base.Horizontal, true)
		custom := &editorInput{
			key:   "custom-test-tab",
			title: func(locales.Messages) string { return "Custom Inspector" },
			view: func(cx *core.Scope, _ *buffer) core.Node {
				return core.View{TestID: "custom-project-tab-view", Style: fill, Children: []core.Node{
					core.Text{Content: "Inspector Ready"},
				}}
			},
		}
		wb.openInput(custom)
	})
	app.WaitFor("id:custom-project-tab-view >> text:Inspector Ready", uiWait)
	if splits := len(app.Query("id:editor-group")); splits != 2 {
		t.Fatalf("split-alpha editor groups = %d, want 2", splits)
	}
	customViewID := app.Find("id:custom-project-tab-view").ID

	// Open split-beta in a second project tab and open solo.go.
	app.Post(func() {
		trustProjectPath(t, wb, projB)
		wb.openProjectInTab(projB)
	})
	app.WaitFor("id:project-tabs >> role:tab split-beta", uiWait)
	app.WaitFor("id:folder-entries >> text:solo.go", uiWait)
	app.DoublePress("id:folder-entries >> text:solo.go")
	app.WaitFor("id:document-editor >> text:func Solo()", uiWait)
	if splits := len(app.Query("id:editor-group")); splits != 1 {
		t.Fatalf("split-beta editor groups = %d, want 1", splits)
	}

	// Switch back and forth repeatedly; split-alpha keeps 2 groups and exact custom tab node ID.
	for range 3 {
		app.Press("id:project-tabs >> role:tab split-alpha")
		app.Press("id:project-tabs >> role:tab split-beta")
	}
	app.Press("id:project-tabs >> role:tab split-alpha")
	if splits := len(app.Query("id:editor-group")); splits != 2 {
		t.Fatalf("split-alpha editor groups after switch = %d, want 2", splits)
	}
	if got := app.Find("id:custom-project-tab-view").ID; got != customViewID {
		t.Fatalf("custom tab view node ID changed across project switches: %d -> %d", customViewID, got)
	}

	// Closing split-alpha must cleanly dispose its Holder and leave split-beta intact.
	var tabA *projectTab
	app.Post(func() {
		tabA = wb.activeProjectTab()
		wb.closeProjectTab(tabA)
	})
	app.WaitForGone("id:project-tabs", uiWait)
	app.WaitFor("id:document-editor >> text:func Solo()", uiWait)
	var disposed bool
	app.Post(func() {
		disposed = tabA.content == nil && tabA.tree.ctx.Err() != nil
	})
	app.Settle()
	if !disposed {
		t.Fatal("split-alpha did not dispose Holder and project context on close")
	}
}
