package workbench

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/docking"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func setupLargeSpringProjectFixture(t testing.TB, parent, name string, moduleCount, controllersPerModule, endpointsPerController int) (string, []string, []string) {
	t.Helper()
	root := filepath.Join(parent, name)
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile := func(rel, content string) {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	var modulesXML strings.Builder
	expandedDirs := []string{"."}
	var openFiles []string

	methods := []string{"Get", "Post", "Put", "Delete"}
	for m := 0; m < moduleCount; m++ {
		modName := fmt.Sprintf("module-%02d", m)
		modulesXML.WriteString(fmt.Sprintf("    <module>%s</module>\n", modName))
		writeFile(modName+"/pom.xml", fmt.Sprintf("<project><modelVersion>4.0.0</modelVersion><groupId>com.example</groupId><artifactId>%s</artifactId><version>1.0.0</version></project>\n", modName))
		writeFile(modName+"/src/main/resources/application.yml", fmt.Sprintf("server:\n  port: %d\nspring:\n  application:\n    name: %s\n", 8080+m, modName))
		expandedDirs = append(expandedDirs,
			modName,
			modName+"/src",
			modName+"/src/main",
			modName+"/src/main/java",
			modName+"/src/main/java/com",
			modName+"/src/main/java/com/example",
			modName+"/src/main/java/com/example/web",
			modName+"/src/main/resources",
		)
		for c := 0; c < controllersPerModule; c++ {
			cls := fmt.Sprintf("Resource%02d%02dController", m, c)
			var b strings.Builder
			b.WriteString("package com.example.web;\n\n")
			b.WriteString("import org.springframework.web.bind.annotation.*;\n\n")
			b.WriteString("@RestController\n")
			b.WriteString(fmt.Sprintf("@RequestMapping(\"/api/v1/m%02d/r%02d\")\n", m, c))
			b.WriteString(fmt.Sprintf("public class %s {\n", cls))
			for e := 0; e < endpointsPerController; e++ {
				httpVerb := methods[e%len(methods)]
				b.WriteString(fmt.Sprintf("    /** Operation %d for %s. */\n", e, cls))
				b.WriteString(fmt.Sprintf("    @%sMapping(\"/item-%02d/{id}\")\n", httpVerb, e))
				b.WriteString(fmt.Sprintf("    public String handle%02d(@PathVariable String id, @RequestParam(defaultValue = \"10\") int limit) {\n", e))
				b.WriteString(fmt.Sprintf("        return \"%s-%02d:\" + id + \":\" + limit;\n", cls, e))
				b.WriteString("    }\n\n")
			}
			b.WriteString("}\n")
			rel := fmt.Sprintf("%s/src/main/java/com/example/web/%s.java", modName, cls)
			writeFile(rel, b.String())
			if len(openFiles) < 5 && c == 0 {
				openFiles = append(openFiles, rel)
			}
		}
	}

	writeFile("pom.xml", fmt.Sprintf("<project><modelVersion>4.0.0</modelVersion><groupId>com.example</groupId><artifactId>%s</artifactId><packaging>pom</packaging><modules>\n%s  </modules></project>\n", name, modulesXML.String()))
	writeFile("README.md", "# Large Spring Workspace\n\nSynthetic multi-module benchmark project.\n")
	openFiles = append(openFiles, "module-00/src/main/resources/application.yml", "pom.xml")

	runGit := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Bench Test",
			"GIT_AUTHOR_EMAIL=bench@example.com",
			"GIT_COMMITTER_NAME=Bench Test",
			"GIT_COMMITTER_EMAIL=bench@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
	}
	runGit("init", "-q")
	runGit("add", ".")
	runGit("commit", "-q", "-m", "initial commit")

	firstFull := filepath.Join(root, filepath.FromSlash(openFiles[0]))
	data, err := os.ReadFile(firstFull)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(firstFull, append(data, []byte("// local modification\n")...), 0o600); err != nil {
		t.Fatal(err)
	}

	return root, openFiles, expandedDirs
}

func setupSmallFastAPIProjectFixture(t testing.TB, parent, name string) (string, []string) {
	t.Helper()
	root := filepath.Join(parent, name)
	files := map[string]string{
		"main.py": `from fastapi import FastAPI

app = FastAPI()

@app.get("/health")
def health():
    return {"status": "ok"}

@app.get("/items/{item_id}")
def read_item(item_id: int):
    return {"item_id": item_id}
`,
		"requirements.txt": "fastapi==0.115.0\nuvicorn==0.30.0\n",
		"README.md":        "# Small FastAPI Service\n",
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
	return root, []string{"main.py"}
}

type largeVsSmallTabFixture struct {
	app      *nsgotest.App
	wb       *workbench
	largeTab *projectTab
	smallTab *projectTab
}

func startLargeVsSmallProjectTabsFixture(t testing.TB, endpointTarget int) largeVsSmallTabFixture {
	t.Helper()
	parent := t.TempDir()
	modules := 5
	controllersPerModule := 20
	endpointsPerController := 20
	if endpointTarget < 2000 {
		modules = 2
		controllersPerModule = 10
		endpointsPerController = 20
	}
	wantEndpoints := modules * controllersPerModule * endpointsPerController
	largeRoot, largeOpenFiles, largeExpanded := setupLargeSpringProjectFixture(t, parent, "large-spring-app", modules, controllersPerModule, endpointsPerController)
	smallRoot, smallOpenFiles := setupSmallFastAPIProjectFixture(t, parent, "small-fastapi-app")

	var wb *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		wb = newWorkbench(cx)
		canonical, err := filepath.EvalSymlinks(largeRoot)
		if err != nil {
			t.Fatal(err)
		}
		if err := wb.projectTrust.Set(workspace.TrustDecisions{
			Initialized: true,
			Projects:    map[string]bool{canonical: true},
		}); err != nil {
			t.Fatal(err)
		}
		wb.openProject(largeRoot)
		return wb.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}),
		nsgotest.Size(1440, 900), nsgotest.PendingAlerts())

	postSync := func(fn func()) {
		app.Post(fn)
		app.Settle()
	}

	app.WaitFor("id:folder-entries >> text:pom.xml", 15*time.Second)
	app.WaitFor("id:git.head", 15*time.Second)

	postSync(func() {
		tree := wb.project.Get()
		for _, dir := range largeExpanded {
			if dir != "." {
				tree.read(dir)
			}
		}
		tree.expanded.Set(largeExpanded)
		for _, rel := range largeOpenFiles {
			wb.openFile(tree.root, filepath.FromSlash(rel), false)
		}
		wb.openFile(tree.root, filepath.FromSlash(largeOpenFiles[0]), false)
		wb.runAction(endpointsToolID)
		wb.runAction(servicesToolID)
		tree.docks.layout.Update(func(l docking.Layout) docking.Layout {
			l.Move(gitPaneID, docking.BottomLeft, docking.BottomRight)
			return l
		})
		wb.runAction(gitShowLogID)
	})
	app.WaitFor("id:endpoints-tool-window", 15*time.Second)
	app.WaitFor("id:services-tool-window", 15*time.Second)
	app.WaitFor("id:git-tool-window", 15*time.Second)
	app.WaitUntil(30*time.Second, func() bool {
		var ready bool
		postSync(func() {
			tree := wb.project.GetUntracked()
			if tree != nil && tree.endpoints != nil {
				ready = tree.endpoints.loaded && !tree.endpoints.loading.GetUntracked() &&
					len(tree.endpoints.items.GetUntracked()) >= wantEndpoints
			}
		})
		return ready
	})

	postSync(func() {
		canonical, err := filepath.EvalSymlinks(smallRoot)
		if err != nil {
			t.Fatal(err)
		}
		trust := wb.projectTrust.Get()
		if trust.Projects == nil {
			trust.Projects = map[string]bool{}
		}
		trust.Projects[canonical] = true
		trust.Initialized = true
		if err := wb.projectTrust.Set(trust); err != nil {
			t.Fatal(err)
		}
		wb.openProjectInTab(smallRoot)
	})
	app.WaitFor("id:project-tabs >> role:tab small-fastapi-app", 15*time.Second)
	app.WaitFor("id:folder-entries >> text:main.py", 15*time.Second)
	postSync(func() {
		tree := wb.project.Get()
		for _, rel := range smallOpenFiles {
			wb.openFile(tree.root, filepath.FromSlash(rel), false)
		}
	})
	app.WaitFor("role:tab main.py", 15*time.Second)

	var largeTab, smallTab *projectTab
	postSync(func() {
		for _, pt := range wb.projectTabs.Get() {
			switch filepath.Base(pt.tree.root.Path) {
			case "large-spring-app":
				largeTab = pt
			case "small-fastapi-app":
				smallTab = pt
			}
		}
	})
	if largeTab == nil || smallTab == nil {
		t.Fatalf("missing project tabs: large=%v small=%v", largeTab, smallTab)
	}

	// Let initial background jobs settle, then warm both tabs once.
	time.Sleep(500 * time.Millisecond)
	app.Settle()
	postSync(func() { wb.switchProjectTab(largeTab) })
	postSync(func() { wb.switchProjectTab(smallTab) })
	postSync(func() { wb.switchProjectTab(largeTab) })
	time.Sleep(300 * time.Millisecond)
	app.Settle()

	return largeVsSmallTabFixture{
		app:      app,
		wb:       wb,
		largeTab: largeTab,
		smallTab: smallTab,
	}
}

func TestProjectTabSwitchLargeSpringProjectLatencyAndNoRescanStorm(t *testing.T) {
	targetEndpoints := 2000
	if raceDetectorEnabled {
		targetEndpoints = 400
	}
	fx := startLargeVsSmallProjectTabsFixture(t, targetEndpoints)
	app, wb, largeTab, smallTab := fx.app, fx.wb, fx.largeTab, fx.smallTab

	postSync := func(fn func()) {
		app.Post(fn)
		app.Settle()
	}

	// Capture node IDs and background counters before repeated switches.
	largeEditorIDBefore := app.Find("id:document-editor").ID
	largeTreeIDBefore := app.Find("id:folder-entries").ID
	largeEndpointsIDBefore := app.Find("id:endpoints.list").ID
	largeServicesIDBefore := app.Find("id:services-tool-window").ID
	largeToolbarIDBefore := app.Find("id:project.menu").ID

	var (
		epReqBefore     uint64
		epSeqBefore     uint64
		gitRefreshBef   uint64
		treeRevBefore   int
		epCountBefore   int
		largeJavaBuffer *buffer
	)
	postSync(func() {
		epReqBefore = largeTab.tree.endpoints.requestID
		epSeqBefore = largeTab.tree.endpoints.refreshSeq.GetUntracked()
		gitRefreshBef = largeTab.tree.git.refresh.GetUntracked()
		treeRevBefore = largeTab.tree.revision.GetUntracked()
		epCountBefore = len(largeTab.tree.endpoints.items.GetUntracked())
		largeJavaBuffer = wb.active.GetUntracked()
	})
	if epCountBefore < targetEndpoints {
		t.Fatalf("expected >= %d endpoints, got %d", targetEndpoints, epCountBefore)
	}
	if largeJavaBuffer == nil {
		t.Fatal("expected active Java buffer on large tab")
	}

	rounds := 8
	if raceDetectorEnabled {
		rounds = 3
	}

	var (
		l2rPress, r2lPress     []time.Duration
		l2rHandler, r2lHandler []time.Duration
		l2rTotal, r2lTotal     []time.Duration
		l2rAllocs, r2lAllocs   uint64
	)

	for range rounds {
		s := time.Now()
		app.Press("id:project-tabs >> role:tab small-fastapi-app")
		l2rPress = append(l2rPress, time.Since(s))

		s = time.Now()
		app.Press("id:project-tabs >> role:tab large-spring-app")
		r2lPress = append(r2lPress, time.Since(s))
	}

	for range rounds {
		var m0, m1 runtime.MemStats
		var hDur time.Duration

		runtime.ReadMemStats(&m0)
		s := time.Now()
		app.Post(func() {
			hs := time.Now()
			wb.switchProjectTab(smallTab)
			hDur = time.Since(hs)
		})
		app.Settle()
		l2rTotal = append(l2rTotal, time.Since(s))
		l2rHandler = append(l2rHandler, hDur)
		runtime.ReadMemStats(&m1)
		l2rAllocs += m1.Mallocs - m0.Mallocs

		runtime.ReadMemStats(&m0)
		s = time.Now()
		app.Post(func() {
			hs := time.Now()
			wb.switchProjectTab(largeTab)
			hDur = time.Since(hs)
		})
		app.Settle()
		r2lTotal = append(r2lTotal, time.Since(s))
		r2lHandler = append(r2lHandler, hDur)
		runtime.ReadMemStats(&m1)
		r2lAllocs += m1.Mallocs - m0.Mallocs
	}

	// Advance past the old 120ms Spring gutter and 200ms watchWindowActivation
	// debounce timers to prove tab switches do NOT schedule spurious rescans.
	app.Advance(450 * time.Millisecond)
	app.Settle()

	var (
		epReqAfter   uint64
		epSeqAfter   uint64
		gitRefreshAf uint64
		treeRevAfter int
		epCountAfter int
		epDirtyAfter bool
	)
	postSync(func() {
		epReqAfter = largeTab.tree.endpoints.requestID
		epSeqAfter = largeTab.tree.endpoints.refreshSeq.GetUntracked()
		gitRefreshAf = largeTab.tree.git.refresh.GetUntracked()
		treeRevAfter = largeTab.tree.revision.GetUntracked()
		epCountAfter = len(largeTab.tree.endpoints.items.GetUntracked())
		epDirtyAfter = largeTab.tree.endpoints.dirty
	})

	if epReqAfter != epReqBefore {
		t.Fatalf("switching project tabs triggered spurious Endpoints discovery (%d -> %d)", epReqBefore, epReqAfter)
	}
	if epSeqAfter != epSeqBefore {
		t.Fatalf("switching project tabs invalidated Endpoints index (%d -> %d)", epSeqBefore, epSeqAfter)
	}
	if gitRefreshAf != gitRefreshBef {
		t.Fatalf("switching project tabs triggered spurious Git refresh (%d -> %d)", gitRefreshBef, gitRefreshAf)
	}
	if treeRevAfter != treeRevBefore {
		t.Fatalf("switching project tabs triggered spurious project tree re-reads (%d -> %d)", treeRevBefore, treeRevAfter)
	}
	if epCountAfter != epCountBefore || epDirtyAfter {
		t.Fatalf("endpoints state disturbed across switches: count=%d (want %d), dirty=%v", epCountAfter, epCountBefore, epDirtyAfter)
	}

	// Verify zero view teardown/remount across switches.
	if got := app.Find("id:document-editor").ID; got != largeEditorIDBefore {
		t.Fatalf("large editor remounted across project tab switches (%d -> %d)", largeEditorIDBefore, got)
	}
	if got := app.Find("id:folder-entries").ID; got != largeTreeIDBefore {
		t.Fatalf("large project tree remounted across project tab switches (%d -> %d)", largeTreeIDBefore, got)
	}
	if got := app.Find("id:endpoints.list").ID; got != largeEndpointsIDBefore {
		t.Fatalf("endpoints list remounted across project tab switches (%d -> %d)", largeEndpointsIDBefore, got)
	}
	if got := app.Find("id:services-tool-window").ID; got != largeServicesIDBefore {
		t.Fatalf("services tool window remounted across project tab switches (%d -> %d)", largeServicesIDBefore, got)
	}
	if got := app.Find("id:project.menu").ID; got != largeToolbarIDBefore {
		t.Fatalf("project toolbar widget remounted across project tab switches (%d -> %d)", largeToolbarIDBefore, got)
	}

	summarize := func(samples []time.Duration) (p50, p95, maxD time.Duration) {
		sorted := slices.Clone(samples)
		slices.Sort(sorted)
		return percentileDuration(sorted, 0.50), percentileDuration(sorted, 0.95), sorted[len(sorted)-1]
	}
	l2rHP50, l2rHP95, l2rHMax := summarize(l2rHandler)
	r2lHP50, r2lHP95, r2lHMax := summarize(r2lHandler)
	l2rTP50, l2rTP95, l2rTMax := summarize(l2rTotal)
	r2lTP50, r2lTP95, r2lTMax := summarize(r2lTotal)
	l2rPP50, l2rPP95, l2rPMax := summarize(l2rPress)
	r2lPP50, r2lPP95, r2lPMax := summarize(r2lPress)

	t.Logf("Endpoints=%d Rounds=%d | L->R Press p50=%.2fms p95=%.2fms max=%.2fms | Handler p50=%.2fms p95=%.2fms max=%.2fms | UI+Settle p50=%.2fms p95=%.2fms max=%.2fms | allocs/op=%d",
		epCountBefore, rounds,
		float64(l2rPP50)/float64(time.Millisecond), float64(l2rPP95)/float64(time.Millisecond), float64(l2rPMax)/float64(time.Millisecond),
		float64(l2rHP50)/float64(time.Millisecond), float64(l2rHP95)/float64(time.Millisecond), float64(l2rHMax)/float64(time.Millisecond),
		float64(l2rTP50)/float64(time.Millisecond), float64(l2rTP95)/float64(time.Millisecond), float64(l2rTMax)/float64(time.Millisecond),
		l2rAllocs/uint64(rounds))
	t.Logf("Endpoints=%d Rounds=%d | R->L Press p50=%.2fms p95=%.2fms max=%.2fms | Handler p50=%.2fms p95=%.2fms max=%.2fms | UI+Settle p50=%.2fms p95=%.2fms max=%.2fms | allocs/op=%d",
		epCountBefore, rounds,
		float64(r2lPP50)/float64(time.Millisecond), float64(r2lPP95)/float64(time.Millisecond), float64(r2lPMax)/float64(time.Millisecond),
		float64(r2lHP50)/float64(time.Millisecond), float64(r2lHP95)/float64(time.Millisecond), float64(r2lHMax)/float64(time.Millisecond),
		float64(r2lTP50)/float64(time.Millisecond), float64(r2lTP95)/float64(time.Millisecond), float64(r2lTMax)/float64(time.Millisecond),
		r2lAllocs/uint64(rounds))

	if raceDetectorEnabled {
		if r2lHP95 > 250*time.Millisecond {
			t.Fatalf("R->L UI-thread handler (-race) p95 = %v, want <= 250ms", r2lHP95)
		}
	} else {
		if r2lHP95 > 16*time.Millisecond {
			t.Fatalf("R->L UI-thread handler p95 = %v, want <= 16ms", r2lHP95)
		}
		if nsgotest.Target() == "headless" && r2lTP95 > 80*time.Millisecond {
			t.Fatalf("R->L UI+Settle p95 = %v, want <= 80ms", r2lTP95)
		}
	}
}

func BenchmarkProjectTabSwitchLargeProject(b *testing.B) {
	fx := startLargeVsSmallProjectTabsFixture(b, 2000)
	app, wb, largeTab, smallTab := fx.app, fx.wb, fx.largeTab, fx.smallTab

	b.Run("L2R_LargeToSmall", func(b *testing.B) {
		app.Post(func() { wb.switchProjectTab(largeTab) })
		app.Settle()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			b.StopTimer()
			app.Post(func() { wb.switchProjectTab(largeTab) })
			app.Settle()
			b.StartTimer()
			app.Post(func() { wb.switchProjectTab(smallTab) })
			app.Settle()
		}
	})

	b.Run("R2L_SmallToLarge", func(b *testing.B) {
		app.Post(func() { wb.switchProjectTab(smallTab) })
		app.Settle()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			b.StopTimer()
			app.Post(func() { wb.switchProjectTab(smallTab) })
			app.Settle()
			b.StartTimer()
			app.Post(func() { wb.switchProjectTab(largeTab) })
			app.Settle()
		}
	})
}
