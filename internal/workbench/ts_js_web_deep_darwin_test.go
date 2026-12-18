//go:build darwin

package workbench

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func TestTypeScriptProblemsTabNativeWindow(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires a native macOS test window")
	}
	root := t.TempDir()
	binDir := t.TempDir()
	writeSearchFixture(t, root, "tsconfig.json", `{"compilerOptions":{"strict":true}}`)
	writeSearchFixture(t, root, "src/index.ts", "const value: number = \"broken\";\nexport { value };\n")
	fakeTSC := writeFakeExecutable(t, binDir, "fake-tsc",
		"#!/bin/sh\n"+
			"echo 'Starting compilation in watch mode...'\n"+
			"echo 'src/index.ts(1,7): error TS2322: Type string is not assignable to type number.'\n"+
			"echo 'Found 1 error. Watching for file changes.'\n"+
			"sleep 30\n",
	)

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		ts := workspace.DefaultTypeScriptSettings()
		ts.ServerPath = fakeTSC
		_ = w.typescriptSettings.Set(typescriptSettingsStore{Global: ts})
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Size(1240, 780))

	app.WaitFor("id:folder-entries", uiWait)
	app.Post(func() { w.toggleGoProblems() })
	app.WaitFor("id:problems.typescript", uiWait)
	app.Press("id:problems.typescript")
	app.WaitFor("id:problems.typescript >> text:1", uiWait)
	app.WaitFor("id:problems-tree >> text:Type string is not assignable to type number.", uiWait)
}

func TestJSTestTreeSnapshotAndRerunNativeWindow(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires a native macOS test window")
	}
	root := t.TempDir()
	binDir := t.TempDir()
	writeSearchFixture(t, root, "src/App.test.tsx", "test('matches snapshot', () => {});\n")
	fakeJest := writeFakeExecutable(t, binDir, "fake-jest",
		"#!/bin/sh\n"+
			"UPDATE=0\n"+
			"for arg in \"$@\"; do\n"+
			"  if [ \"$arg\" = \"-u\" ]; then UPDATE=1; fi\n"+
			"done\n"+
			"if [ \"$UPDATE\" = \"1\" ]; then\n"+
			"  echo 'PASS src/App.test.tsx'\n"+
			"  echo '  App'\n"+
			"  echo '    ✓ matches snapshot (5 ms)'\n"+
			"  exit 0\n"+
			"fi\n"+
			"echo 'FAIL src/App.test.tsx'\n"+
			"echo '  App'\n"+
			"echo '    ✓ renders header (3 ms)'\n"+
			"echo '    ✕ matches snapshot (7 ms)'\n"+
			"echo '  ● App › matches snapshot'\n"+
			"echo '    expect(received).toMatchSnapshot()'\n"+
			"echo '    Snapshot name: App matches snapshot 1'\n"+
			"exit 1\n",
	)

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Size(1240, 780))

	app.WaitFor("id:folder-entries", uiWait)
	app.Post(func() {
		w.startExecution(w.project.Get(), goRunConfig{
			ID:               "jest-native-1",
			Name:             "Jest Tests",
			TypeID:           "jest",
			Executable:       fakeJest,
			WorkingDirectory: ".",
		})
	})

	app.WaitFor("id:go-test-tree >> text:matches snapshot", uiWait)
	app.WaitFor("id:run.test.update-snapshot", uiWait)
	app.WaitFor("id:run.rerun-failed", uiWait)
	app.WaitUntil(uiWait, func() bool {
		sess := w.project.Get().executions.run.Get()
		return sess != nil && !sess.active.Get()
	})
	app.Press("id:run.test.update-snapshot")
	app.WaitUntil(uiWait, func() bool {
		sess := w.project.Get().executions.run.Get()
		if sess == nil || sess.active.Get() {
			return false
		}
		for _, item := range sess.tests {
			if item.name == "App/matches snapshot" && item.action == "pass" {
				return true
			}
		}
		return false
	})
}

func TestNewProjectFastifyHonoElysiaNativeWindow(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires a native macOS test window")
	}
	targetParent := t.TempDir()

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		return w.view()
	}, nsgotest.Size(1180, 760))

	app.Post(func() {
		w.showProjectWizard()
		w.newProject.location.Set(targetParent)
		w.newProject.name.Set("native-elysia")
		w.newProject.nameEdited.Set(true)
		w.newProject.git.Set(false)
		w.newProject.selected.Set(workspace.ElysiaProjectTemplate)
	})
	app.WaitFor("id:new-project-dialog", uiWait)
	app.WaitFor("id:new-project.template.fastify", uiWait)
	app.WaitFor("id:new-project.template.hono", uiWait)
	app.WaitFor("id:new-project.template.elysia", uiWait)
	app.WaitFor("id:new-project.description", uiWait)
	app.Press("id:new-project.apply")
	app.WaitUntil(uiWait, func() bool {
		data, err := os.ReadFile(filepath.Join(targetParent, "native-elysia", "src", "index.ts"))
		return err == nil && strings.Contains(string(data), "new Elysia()")
	})
}
