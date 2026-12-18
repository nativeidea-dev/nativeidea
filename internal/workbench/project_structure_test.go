package workbench

import (
	"math"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func TestProjectStructureFullFlowAndLayout(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "go.mod", "module example.com/nativeapp\n\ngo 1.24.2\n\nrequire (\n\tgithub.com/gin-gonic/gin v1.10.0\n\tgolang.org/x/sync v0.10.0 // indirect\n)\n")
	writeSearchFixture(t, root, "cmd/app/main.go", "package main\n\nfunc main() {}\n")
	writeSearchFixture(t, root, "internal/service/svc.go", "package service\n")
	writeSearchFixture(t, root, "tests/app_test.go", "package tests\n")
	writeSearchFixture(t, root, "resources/app.yaml", "env: dev\n")
	writeSearchFixture(t, root, "web/package.json", `{"name":"web-client","dependencies":{"react":"^19.0.0","vite":"^6.0.0"},"devDependencies":{"vitest":"^3.0.0"}}`)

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

	// 1. Open Project Structure via macOS shortcut Cmd+;.
	app.Key("mod+;")
	app.WaitFor("id:project-structure.dialog", uiWait)
	app.WaitFor("id:project-structure.sidebar", uiWait)
	app.WaitFor("id:project-structure.content", uiWait)

	// 2. Assert full-height, top-aligned layout (no vertical-centering bug!).
	headerB := app.Find("id:project-structure.header").Bounds()
	sidebarB := app.Find("id:project-structure.sidebar").Bounds()
	contentB := app.Find("id:project-structure.content").Bounds()
	footerB := app.Find("id:project-structure.footer").Bounds()
	navProjB := app.Find("id:project-structure.nav.project").Bounds()
	nameInputB := app.Find("id:project-structure.project.name").Bounds()

	middleTop := headerB.Origin.Y + headerB.Size.Height
	middleHeight := footerB.Origin.Y - middleTop
	if math.Abs(float64(sidebarB.Origin.Y-middleTop)) > 4 {
		t.Fatalf("sidebar is not top-aligned: sidebar.Y=%v, headerBottom=%v", sidebarB.Origin.Y, middleTop)
	}
	if math.Abs(float64(sidebarB.Size.Height-middleHeight)) > 6 {
		t.Fatalf("sidebar does not stretch full height: sidebar.H=%v, middleH=%v", sidebarB.Size.Height, middleHeight)
	}
	if math.Abs(float64(contentB.Origin.Y-middleTop)) > 4 {
		t.Fatalf("content pane is not top-aligned: content.Y=%v, headerBottom=%v", contentB.Origin.Y, middleTop)
	}
	if navProjB.Origin.Y-sidebarB.Origin.Y > 90 {
		t.Fatalf("first nav item floats too far down in sidebar: offset=%v", navProjB.Origin.Y-sidebarB.Origin.Y)
	}
	if nameInputB.Origin.Y-contentB.Origin.Y > 100 {
		t.Fatalf("first Project form field floats too far down in content pane: offset=%v", nameInputB.Origin.Y-contentB.Origin.Y)
	}

	// 3. Apply is initially disabled; editing Project Name + Compiler Output enables Apply.
	if !app.Find("id:project-structure.apply").Props.Disabled {
		t.Fatal("Apply button should start disabled before any edits")
	}
	app.Type("id:project-structure.project.name", "NativeAppRenamed")
	app.Type("id:project-structure.project.compilerOutput", "build/out")
	app.WaitUntil(uiWait, func() bool {
		return !app.Find("id:project-structure.apply").Props.Disabled
	})
	app.WaitFor("id:project-structure.dirty-indicator", uiWait)

	// Click Apply: persists without closing dialog and disables Apply again.
	app.Press("id:project-structure.apply")
	app.WaitFor("id:project-structure.status", uiWait)
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:project-structure.apply").Props.Disabled
	})
	savedCfg := w.projectStructureConfig(root)
	if !strings.Contains(savedCfg.DisplayName, "NativeAppRenamed") {
		t.Fatalf("saved DisplayName = %q, expected to contain NativeAppRenamed", savedCfg.DisplayName)
	}
	if !strings.Contains(savedCfg.CompilerOutput, "build/out") {
		t.Fatalf("saved CompilerOutput = %q, expected to contain build/out", savedCfg.CompilerOutput)
	}

	// 4. Modules section: verify detected modules, folder marking, Paths & Dependencies sub-tabs.
	app.Press("id:project-structure.nav.modules")
	app.WaitFor("id:project-structure.section.modules", uiWait)
	app.WaitFor("id:project-structure.dialog >> text:go.mod", uiWait)
	app.WaitFor("id:project-structure.folder.web", uiWait)

	// Mark 'web' folder as Excluded and verify persisted after OK.
	app.Press("id:project-structure.folder.web")
	app.Press("id:project-structure.mark.excluded")
	app.WaitUntil(uiWait, func() bool {
		return !app.Find("id:project-structure.apply").Props.Disabled
	})

	// Switch to Module Paths sub-tab.
	app.Press("id:project-structure.module.tab.paths")
	app.WaitFor("id:project-structure.module.paths", uiWait)
	app.Type("id:project-structure.module.outputPath", "out/main")

	// Switch to Module Dependencies sub-tab and confirm real go.mod dependency is shown.
	app.Press("id:project-structure.module.tab.dependencies")
	app.WaitFor("id:project-structure.module.deps", uiWait)
	app.WaitFor("id:project-structure.module.deps >> text:github.com/gin-gonic/gin", uiWait)

	// 5. Libraries section: verify real resolved libraries + search filtering.
	app.Press("id:project-structure.nav.libraries")
	app.WaitFor("id:project-structure.section.libraries", uiWait)
	app.WaitFor("id:project-structure.libraries.resolved >> text:github.com/gin-gonic/gin >> nth=0", uiWait)
	app.WaitFor("id:project-structure.libraries.resolved >> text:react >> nth=0", uiWait)
	app.Type("id:project-structure.libraries.search", "gin-gonic")
	app.WaitFor("id:project-structure.libraries.resolved >> text:github.com/gin-gonic/gin >> nth=0", uiWait)
	app.WaitForGone("id:project-structure.libraries.resolved >> text:react", uiWait)

	// 6. Facets & Artifacts sections.
	app.Press("id:project-structure.nav.facets")
	app.WaitFor("id:project-structure.section.facets", uiWait)
	app.WaitFor("id:project-structure.section.facets >> text:Web >> nth=0", uiWait)
	app.Press("id:project-structure.facets.addSpring")

	app.Press("id:project-structure.nav.artifacts")
	app.WaitFor("id:project-structure.section.artifacts", uiWait)
	app.Press("id:project-structure.artifacts.addJar")

	// 7. SDKs section: wait for real SDK scan to populate at least Go SDK on this machine.
	app.Press("id:project-structure.nav.sdks")
	app.WaitFor("id:project-structure.section.sdks", uiWait)
	app.WaitFor("id:project-structure.sdks.item.0", uiWait)
	app.WaitFor("id:project-structure.sdks.detail", uiWait)

	// 8. Click OK: saves all edits and closes dialog.
	app.Press("id:project-structure.ok")
	app.WaitForGone("id:project-structure.dialog", uiWait)

	persisted := w.projectStructureConfig(root)
	if got := workspace.EffectiveFolderRole(persisted, nil, "web"); got != workspace.FolderRoleExcluded {
		t.Fatalf("persisted role for web = %q, want excluded", got)
	}
	if len(persisted.Facets) != 1 || persisted.Facets[0].Kind != "spring" {
		t.Fatalf("persisted facets = %+v, want 1 spring facet", persisted.Facets)
	}
	if len(persisted.Artifacts) != 1 || persisted.Artifacts[0].Kind != "jar" {
		t.Fatalf("persisted artifacts = %+v, want 1 jar artifact", persisted.Artifacts)
	}

	// 9. Reopen, make an edit, click Cancel -> verify Cancel discards unsaved changes.
	app.Key("mod+;")
	app.WaitFor("id:project-structure.dialog", uiWait)
	app.Type("id:project-structure.project.compilerOutput", "-DISCARD")
	app.Press("id:project-structure.cancel")
	app.WaitForGone("id:project-structure.dialog", uiWait)
	afterCancel := w.projectStructureConfig(root)
	if strings.Contains(afterCancel.CompilerOutput, "-DISCARD") {
		t.Fatalf("Cancel did not discard unsaved CompilerOutput edit: %q", afterCancel.CompilerOutput)
	}
}
