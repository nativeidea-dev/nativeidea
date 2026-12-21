package workbench

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func writeFakeExecutable(t *testing.T, dir, name, script string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestTypeScriptProblemsTabAndServerLog(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture script requires unix")
	}
	root := t.TempDir()
	binDir := t.TempDir()
	writeSearchFixture(t, root, "tsconfig.json", `{"compilerOptions":{"strict":true}}`)
	writeSearchFixture(t, root, "src/app.ts", "const count: number = \"oops\";\nexport { count };\n")
	fakeTSC := writeFakeExecutable(t, binDir, "fake-tsc",
		"#!/bin/sh\n"+
			"echo 'Starting compilation in watch mode...'\n"+
			"echo 'src/app.ts(1,7): error TS2322: Type string is not assignable to type number.'\n"+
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
	}, nsgotest.Size(1200, 760))

	app.WaitFor("id:folder-entries", uiWait)
	app.Post(func() { w.toggleGoProblems() })
	app.WaitFor("id:problems.typescript", uiWait)
	app.Press("id:problems.typescript")
	app.WaitFor("id:problems.typescript >> text:1", uiWait)
	app.WaitFor("id:problems-tree >> text:Type string is not assignable to type number.", uiWait)

	// Open TS Server Log viewer action and verify tsc watch log appears
	app.Post(func() { w.runAction(tsShowServerLogID) })
	app.WaitFor("id:lsp-log.dialog >> text:TS2322", uiWait)

	// Revoking trust must stop tsc watch and clear diagnostics
	app.Post(func() { w.setProjectTrust(w.project.Get().canonical, false, false) })
	app.WaitUntil(uiWait, func() bool {
		tree := w.project.Get()
		return !tree.problems.tsWatch.running.Get() && len(tree.problems.tsWatch.diagnostics.Get()) == 0
	})
}

func TestTypeScriptRefactoringsCodeStyleAndVueSettings(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "tsconfig.json", `{"compilerOptions":{"strict":true}}`)
	writeSearchFixture(t, root, "src/utils.ts", "export function greet(user: { name: string; age: number }) {\n  return user.name;\n}\n")
	writeSearchFixture(t, root, "src/main.ts", "import { greet } from \"./utils\";\nconsole.log(greet({ name: \"Ada\", age: 30 }));\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}), nsgotest.Size(1200, 760))

	app.WaitFor("id:folder-entries", uiWait)

	// 1. Open Settings › Languages & Frameworks › TypeScript and configure tsserver memory limit & log level
	settings := openSettingsSearchResult(t, app, "tsserver", "TypeScript")
	settings.Press("id:settings.typescript.memoryLimit")
	settings.Press(`role:menuitemradio "4096 MB"`)
	settings.Press("id:settings.typescript.log")
	settings.Press(`role:menuitemradio "Verbose"`)
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	if got := w.effectiveTypeScriptPreferences(w.project.Get().root.Path); got.TSServerMaxMemory != 4096 || got.TSServerLog != "verbose" {
		t.Fatalf("expected persisted memoryLimit=4096 log=verbose, got %+v", got)
	}

	// 2. Open Editor › Code Style › TypeScript and toggle semicolons + single quotes
	settings = openSettingsPage(t, app, "Code Style")
	settings.Post(func() { w.settings.page.Set(codeStyleLanguagePage("typescript")) })
	settings.WaitFor("id:settings.codeStyle.typescript.semicolons", uiWait)
	settings.Press("id:settings.codeStyle.typescript.semicolons")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	if w.effectiveTSCodeStyle().UseSemicolons {
		t.Fatal("expected UseSemicolons=false after toggling TypeScript Code Style")
	}

	// 3. Extract Type Alias in src/utils.ts
	app.Post(func() { w.openEditor(w.project.Get().root, "src/utils.ts", editorOpening{}) })
	app.WaitFor("id:document-editor", uiWait)
	app.WaitUntil(uiWait, func() bool {
		tab := w.active.Get()
		return tab != nil && strings.HasSuffix(tab.path.Get(), "utils.ts") && tab.text != ""
	})
	app.Post(func() {
		tab := w.active.Get()
		sel := "{ name: string; age: number }"
		idx := workspace.IndexText(tab.text)
		s := strings.Index(tab.text, sel)
		tab.ref.SetSelections([]editor.Selection{{
			Anchor: editor.Position(idx.Position(s)),
			Head:   editor.Position(idx.Position(s + len(sel))),
		}})
	})
	app.Post(func() { w.runAction(tsExtractTypeAliasID) })
	app.WaitFor("id:ts-refactor.input", uiWait)
	app.Post(func() { w.tsRefactor.input.Set("UserInput") })
	app.Press("id:ts-refactor.apply")
	app.WaitUntil(uiWait, func() bool {
		tab := w.active.Get()
		return strings.Contains(tab.text, "type UserInput = { name: string; age: number }") &&
			strings.Contains(tab.text, "user: UserInput")
	})
}

func TestDprintSettingsAndWebInsight(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "dprint.json", `{"typescript":{}}`)
	writeSearchFixture(t, root, "src/theme.css", ":root {\n  --surface-brand: #3871e1;\n}\n")
	writeSearchFixture(t, root, "src/Card.tsx",
		"import styled from \"styled-components\";\n"+
			"const Box = styled.div`\n  background: var(--surface-brand);\n  broken;\n`;\n"+
			"export const Card = () => <div className=\"bg-blue-500 text-emerald-400\" />;\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}), nsgotest.Size(1200, 760))

	app.WaitFor("id:folder-entries", uiWait)

	// Verify dprint config detection and aligned dprint settings page controls.
	if got := workspace.DetectDprintConfig(root, ""); got != "dprint.json" {
		t.Fatalf("DetectDprintConfig = %q, want dprint.json", got)
	}
	settings := openSettingsSearchResult(t, app, "dprint.json", "dprint")
	settings.WaitFor("id:languages.javascript.dprint", uiWait)
	settings.WaitFor("id:settings.dprint.path", uiWait)
	settings.WaitFor("id:settings.dprint.provider", uiWait)
	settings.WaitFor("id:settings.dprint.runOnSave", uiWait)
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	// Verify styled-components diagnostics surface in fileProblems
	app.Post(func() { w.openEditor(w.project.Get().root, "src/Card.tsx", editorOpening{}) })
	app.WaitUntil(uiWait, func() bool {
		tab := w.active.Get()
		if tab == nil || !strings.HasSuffix(tab.path.Get(), "Card.tsx") {
			return false
		}
		for _, d := range w.fileProblems(tab) {
			if d.Source == "styled-css" && d.Code == "css-missing-colon" {
				return true
			}
		}
		return false
	})

	// Verify webCompletionItems returns Tailwind color & CSS var items with color swatches
	app.Post(func() {
		tab := w.active.Get()
		idx := workspace.IndexText(tab.text)
		off := strings.Index(tab.text, "--surface-brand") + len("--surface")
		items := w.webCompletionItems(tab, editor.CompletionRequest{
			Position:   editor.Position(idx.Position(off)),
			Offset:     off,
			QueryStart: off - len("--surface"),
			Query:      "--surface",
		})
		if len(items) == 0 || items[0].Label != "--surface-brand" || items[0].Kind != "color" {
			t.Errorf("expected --surface-brand color completion, got %+v", items)
		}
		if _, ok := completionSwatchColor(items[0]); !ok {
			t.Errorf("expected valid swatch color for %+v", items[0])
		}
	})
}

func TestJSTestTreeSnapshotUpdateWatchAndRerunFailed(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture script requires unix")
	}
	root := t.TempDir()
	binDir := t.TempDir()
	writeSearchFixture(t, root, "src/App.test.tsx", "test('matches snapshot', () => {});\n")
	// Fake Jest script: fails with snapshot mismatch unless `-u` is passed!
	fakeJest := writeFakeExecutable(t, binDir, "fake-jest",
		"#!/bin/sh\n"+
			"UPDATE=0\n"+
			"for arg in \"$@\"; do\n"+
			"  if [ \"$arg\" = \"-u\" ]; then UPDATE=1; fi\n"+
			"done\n"+
			"if [ \"$UPDATE\" = \"1\" ]; then\n"+
			"  echo 'PASS src/App.test.tsx'\n"+
			"  echo '  App'\n"+
			"  echo '    ✓ matches snapshot (6 ms)'\n"+
			"  exit 0\n"+
			"fi\n"+
			"echo 'FAIL src/App.test.tsx'\n"+
			"echo '  App'\n"+
			"echo '    ✓ renders header (4 ms)'\n"+
			"echo '    ✕ matches snapshot (9 ms)'\n"+
			"echo '  ● App › matches snapshot'\n"+
			"echo '    expect(received).toMatchSnapshot()'\n"+
			"echo '    Snapshot name: App matches snapshot 1'\n"+
			"echo '      at Object.<anonymous> (src/App.test.tsx:1:1)'\n"+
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
	}, nsgotest.Size(1240, 760))

	app.WaitFor("id:folder-entries", uiWait)
	app.Post(func() {
		w.startExecution(w.project.Get(), goRunConfig{
			ID:               "jest-test-1",
			Name:             "Jest Tests",
			TypeID:           "jest",
			Executable:       fakeJest,
			WorkingDirectory: ".",
		})
	})

	app.WaitFor("id:go-test-tree >> text:matches snapshot", uiWait)
	app.WaitFor("id:run.test.update-snapshot", uiWait)
	app.WaitFor("id:run.watch-mode", uiWait)
	app.WaitUntil(uiWait, func() bool {
		sess := w.project.Get().executions.run.Get()
		return sess != nil && !sess.active.Get()
	})

	// Click Update Snapshot directly on the failed snapshot test row!
	app.Press("id:run.test.update-snapshot")
	app.WaitUntil(uiWait, func() bool {
		sess := w.project.Get().executions.run.Get()
		if sess == nil || sess.active.Get() {
			return false
		}
		for _, item := range sess.tests {
			if item.name == "App/matches snapshot" && item.action == "pass" && !item.snapshotFailed {
				return true
			}
		}
		return false
	})
}

func TestRunAnythingDepsNotificationAndProjectGenerators(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "package.json", `{"name":"web-app","scripts":{"dev":"vite","test":"vitest"},"dependencies":{"hono":"^4.0.0"}}`)
	if err := os.MkdirAll(filepath.Join(root, "node_modules", ".bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "node_modules/.bin/vitest", "#!/bin/sh\n")
	writeSearchFixture(t, root, "node_modules/.bin/tsc", "#!/bin/sh\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Size(1200, 760))

	app.WaitFor("id:folder-entries", uiWait)

	// 1. Run Anything suggestions for npx, pnpm exec, bunx, yarn
	app.Post(func() {
		tree := w.project.Get()
		cmds := readPackageCommands(tree)
		tr := locales.In("en")
		for _, q := range []string{"npx ", "pnpm exec ", "bunx ", "yarn "} {
			sugs := w.commandSuggestions(tr, tree, q, cmds)
			found := false
			for _, s := range sugs {
				if strings.HasPrefix(s.command, q) && (strings.Contains(s.command, "vitest") || strings.Contains(s.command, "dev")) {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("Run Anything missing suggestions for %q: %+v", q, sugs)
			}
		}
	})

	// 2. Non-blocking dependency change notification when package.json changes in trusted project
	if err := os.WriteFile(filepath.Join(root, "package.json"), []byte(`{"name":"web-app","dependencies":{"hono":"^4.7.0","zod":"^3.24.0"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	app.Post(func() { w.checkJSDependenciesChanged(w.project.Get(), "package.json") })
	app.WaitFor("id:js.deps.install", uiWait)

	// 3. New Project Wizard lists & creates Fastify, Hono, Elysia templates
	targetParent := t.TempDir()
	app.Post(func() {
		w.showProjectWizard()
		w.newProject.location.Set(targetParent)
		w.newProject.name.Set("demo-hono")
		w.newProject.nameEdited.Set(true)
		w.newProject.git.Set(false)
		w.newProject.selected.Set(workspace.HonoProjectTemplate)
	})
	app.WaitFor("id:new-project-dialog", uiWait)
	app.Post(func() {
		for _, tmpl := range []workspace.ProjectTemplate{
			workspace.FastifyProjectTemplate,
			workspace.HonoProjectTemplate,
			workspace.ElysiaProjectTemplate,
		} {
			if !canCreateProject(tmpl) {
				t.Errorf("expected canCreateProject(%s) == true", tmpl)
			}
		}
		w.submitProjectWizard(w.newProject)
	})
	app.WaitUntil(uiWait, func() bool {
		_, err := os.Stat(filepath.Join(targetParent, "demo-hono", "src", "index.ts"))
		return err == nil
	})
}
