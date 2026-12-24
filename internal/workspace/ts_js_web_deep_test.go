package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestTSCWatchParsingAndProcessLifecycle(t *testing.T) {
	root := t.TempDir()

	// Standard format + pretty ANSI format + global error
	d1, ok := ParseTSCOutputLine(root, "src/app.ts(12,5): error TS2322: Type 'string' is not assignable to type 'number'.")
	if !ok || d1.File != "src/app.ts" || d1.Line != 11 || d1.Column != 4 || d1.Code != "TS2322" || d1.Severity != "error" {
		t.Fatalf("unexpected standard tsc parse: %+v ok=%v", d1, ok)
	}
	d2, ok := ParseTSCOutputLine(root, "\x1b[96msrc/ui.tsx\x1b[0m:\x1b[93m4\x1b[0m:\x1b[93m9\x1b[0m - \x1b[91merror\x1b[0m TS2304: Cannot find name 'Foo'.")
	if !ok || d2.File != "src/ui.tsx" || d2.Line != 3 || d2.Column != 8 || d2.Code != "TS2304" {
		t.Fatalf("unexpected pretty tsc parse: %+v ok=%v", d2, ok)
	}

	parser := NewTypeScriptWatchParser(root)
	snap, changed := parser.Feed("10:00:01 AM - Starting compilation in watch mode...")
	if !changed || !snap.Compiling {
		t.Fatalf("expected compiling start snapshot, got %+v changed=%v", snap, changed)
	}
	parser.Feed("src/a.ts(2,3): error TS2322: Bad type.")
	snap, changed = parser.Feed("10:00:02 AM - Found 1 error. Watching for file changes.")
	if !changed || snap.Compiling || snap.ErrorCount != 1 || len(snap.Diagnostics) != 1 {
		t.Fatalf("expected 1 error ready snapshot, got %+v", snap)
	}
	// Next incremental cycle clears errors
	parser.Feed("10:00:05 AM - File change detected. Starting incremental compilation...")
	snap, changed = parser.Feed("10:00:06 AM - Found 0 errors. Watching for file changes.")
	if !changed || snap.ErrorCount != 0 || len(snap.Diagnostics) != 0 {
		t.Fatalf("expected 0 errors after fix, got %+v", snap)
	}

	// Trust gate check
	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	folder.SetRestricted(true)
	if err := folder.StartTypeScriptWatch(context.Background(), DefaultTypeScriptSettings(), nil); !errors.Is(err, ErrRestricted) {
		t.Fatalf("expected ErrRestricted for untrusted folder, got %v", err)
	}

	if runtime.GOOS == "windows" {
		return
	}
	// Live fake tsc watch process + cancellation teardown check
	folder.SetRestricted(false)
	fakeBin := filepath.Join(t.TempDir(), "fake-tsc")
	script := "#!/bin/sh\n" +
		"echo 'Starting compilation in watch mode...'\n" +
		"echo 'src/main.ts(3,7): error TS2322: Type string is not assignable to number.'\n" +
		"echo 'Found 1 error. Watching for file changes.'\n" +
		"sleep 30\n"
	if err := os.WriteFile(fakeBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var mu sync.Mutex
	var last TypeScriptWatchSnapshot
	done := make(chan error, 1)
	go func() {
		settings := DefaultTypeScriptSettings()
		settings.ServerPath = fakeBin
		done <- folder.StartTypeScriptWatch(ctx, settings, func(s TypeScriptWatchSnapshot) {
			mu.Lock()
			last = s
			mu.Unlock()
			if s.ErrorCount == 1 && !s.Compiling {
				cancel()
			}
		})
	}()

	select {
	case err := <-done:
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Fatalf("unexpected tsc watch exit error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("tsc watch did not tear down cleanly on cancel")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(last.Diagnostics) != 1 || last.Diagnostics[0].Code != "TS2322" {
		t.Fatalf("expected 1 streamed diagnostic TS2322, got %+v", last)
	}
}

func TestTypeScriptRefactoringsAndRearrange(t *testing.T) {
	// 1. Extract Type Alias
	src := "function greet(user: { name: string; age: number }) {\n  return user.name;\n}\n"
	sel := "{ name: string; age: number }"
	start := strings.Index(src, sel)
	plan, err := PlanTSExtractTypeAlias(src, start, start+len(sel), "UserInfo", DefaultTypeScriptCodeStyle())
	if err != nil {
		t.Fatal(err)
	}
	after, err := ApplyTextEdits(src, plan.Edits)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(after, "type UserInfo = { name: string; age: number };") || !strings.Contains(after, "function greet(user: UserInfo)") {
		t.Fatalf("unexpected extract type alias result:\n%s", after)
	}

	// 2. Extract Interface (with no-semicolon style)
	noSemi := DefaultTypeScriptCodeStyle()
	noSemi.UseSemicolons = false
	ifacePlan, err := PlanTSExtractInterface(src, start, start+len(sel), "UserProps", noSemi)
	if err != nil {
		t.Fatal(err)
	}
	afterIface, err := ApplyTextEdits(src, ifacePlan.Edits)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(afterIface, "interface UserProps {\n  name: string\n  age: number\n}") || !strings.Contains(afterIface, "user: UserProps") {
		t.Fatalf("unexpected extract interface result:\n%s", afterIface)
	}

	// 3. Move to File with relative & aliased import updates
	root := t.TempDir()
	files := map[string]string{
		"src/utils.ts":      "export function formatDate(d: Date): string {\n  return d.toISOString();\n}\n\nexport function helper() {\n  return formatDate(new Date());\n}\n",
		"src/app.ts":        "import { formatDate, helper } from \"./utils\";\n\nconsole.log(formatDate(new Date()), helper());\n",
		"src/pages/home.ts": "import { formatDate } from \"@/utils\";\n\nexport const now = formatDate(new Date());\n",
	}
	aliases := []BundlerAlias{{Find: "@", Replacement: "src", Source: "vite.config.ts"}}
	movePlan, err := PlanTSMoveToFile(root, "src/utils.ts", "src/date.ts", files, "formatDate", aliases, DefaultTypeScriptCodeStyle())
	if err != nil {
		t.Fatal(err)
	}
	if !movePlan.CreateTarget || !strings.Contains(movePlan.TargetContent, "export function formatDate") {
		t.Fatalf("expected moved declaration in target, got %+v", movePlan)
	}
	edited := make(map[string]string)
	for _, fe := range movePlan.FileEdits {
		out, err := ApplyTextEdits(files[fe.Path], fe.Edits)
		if err != nil {
			t.Fatal(err)
		}
		edited[fe.Path] = out
	}
	if !strings.Contains(edited["src/utils.ts"], `import { formatDate } from "./date";`) {
		t.Fatalf("expected source file to import moved symbol:\n%s", edited["src/utils.ts"])
	}
	if !strings.Contains(edited["src/app.ts"], `import { helper } from "./utils";`) || !strings.Contains(edited["src/app.ts"], `import { formatDate } from "./date";`) {
		t.Fatalf("expected app.ts imports split cleanly:\n%s", edited["src/app.ts"])
	}
	if !strings.Contains(edited["src/pages/home.ts"], `import { formatDate } from "../date";`) {
		t.Fatalf("expected aliased importer updated to ../date:\n%s", edited["src/pages/home.ts"])
	}

	// 4. Rearrange Code for TS/JS class members
	classSrc := `import { z } from "./z";
import React from "react";

export class Service {
  private secret() {
    return 1;
  }
  public run() {
    return this.secret();
  }
  constructor(private readonly id: string) {}
  static version = "1.0";
  name = "svc";
}
`
	rearranged := RearrangeCode("src/service.ts", "typescript", classSrc)
	staticIdx := strings.Index(rearranged, `static version = "1.0";`)
	fieldIdx := strings.Index(rearranged, `name = "svc";`)
	ctorIdx := strings.Index(rearranged, `constructor(`)
	pubIdx := strings.Index(rearranged, `public run()`)
	privIdx := strings.Index(rearranged, `private secret()`)
	if !(staticIdx < fieldIdx && fieldIdx < ctorIdx && ctorIdx < pubIdx && pubIdx < privIdx) {
		t.Fatalf("TS class members not rearranged in canonical order:\n%s", rearranged)
	}
	if strings.Index(rearranged, `import React`) > strings.Index(rearranged, `import { z }`) {
		t.Fatalf("ES imports not sorted before relative imports:\n%s", rearranged)
	}
}

func TestBundlerAliasesAndSourceDefinition(t *testing.T) {
	root := t.TempDir()
	mustWrite := func(rel, content string) {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	mustWrite("vite.config.ts", `
import { defineConfig } from 'vite';
import path from 'path';
export default defineConfig({
  resolve: {
    alias: {
      '@': path.resolve(__dirname, 'src'),
      '@ui': fileURLToPath(new URL('./src/ui', import.meta.url)),
    },
  },
});
`)
	mustWrite("rollup.config.mjs", `
import alias from '@rollup/plugin-alias';
export default {
  plugins: [
    alias({
      entries: [
        { find: '~lib', replacement: './packages/lib' },
      ],
    }),
  ],
};
`)
	mustWrite("esbuild.config.js", `
export default {
  bundle: true,
  alias: {
    '#shared': './shared',
  },
};
`)
	mustWrite("tsconfig.json", `{
  // comment
  "compilerOptions": {
    "baseUrl": ".",
    "paths": {
      "@core/*": ["src/core/*"],
    }
  }
}`)
	mustWrite("src/utils/math.ts", "export function add(a: number, b: number) { return a + b; }\n")
	mustWrite("src/ui/Button.tsx", "export function Button() { return null; }\n")
	mustWrite("packages/lib/index.ts", "export const VERSION = 1;\n")
	mustWrite("shared/env.ts", "export const ENV = 'prod';\n")
	mustWrite("src/core/engine.ts", "export class Engine {}\n")
	mustWrite("src/core/engine.d.ts", "export declare class Engine {}\n")

	aliases := LoadProjectBundlerAliases(root)
	cases := []struct {
		spec string
		want string
	}{
		{"@/utils/math", "src/utils/math.ts"},
		{"@ui/Button", "src/ui/Button.tsx"},
		{"~lib", "packages/lib/index.ts"},
		{"#shared/env", "shared/env.ts"},
		{"@core/engine", "src/core/engine.ts"},
	}
	for _, tc := range cases {
		got, ok := ResolveBundlerImport(root, "src/index.ts", tc.spec, aliases)
		if !ok || got != tc.want {
			t.Fatalf("ResolveBundlerImport(%q) = (%q, %v), want (%q, true)", tc.spec, got, ok, tc.want)
		}
	}

	// Go to Source Definition from .d.ts resolves sibling .ts
	target, ok := ResolveTSSourceDefinition(root, "src/core/engine.d.ts", "", "Engine", aliases)
	if !ok || target.Path != "src/core/engine.ts" {
		t.Fatalf("expected sibling .ts source definition, got %+v ok=%v", target, ok)
	}
}

func TestDprintFormatProvider(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "dprint.json"), []byte(`{"typescript": {}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if cfg := DetectDprintConfig(root, ""); cfg != "dprint.json" {
		t.Fatalf("DetectDprintConfig = %q, want dprint.json", cfg)
	}
	prov, reason := DetectJSProjectFormatter(root, "")
	if prov != FormatProviderDprint || !strings.Contains(reason, "dprint.json") {
		t.Fatalf("DetectJSProjectFormatter = (%q, %q), want dprint", prov, reason)
	}

	settings := DefaultJSFormattersSettings()
	settings.Dprint.Mode = JSFormatterAutomatic
	settings.Dprint.RunOnSave = true
	plan := ResolveLanguageFormatPlan(LanguageFormatResolutionInput{
		LanguageID:   "typescript",
		ProjectRoot:  root,
		FilePath:     "src/index.ts",
		Action:       FormatActionReformat,
		OnSave:       true,
		Trusted:      true,
		JSFormatters: settings,
	})
	if plan.Primary.ProviderID != FormatProviderDprint || plan.Primary.Backend != FormatBackendCLI {
		t.Fatalf("expected primary dprint CLI step, got %+v", plan)
	}

	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	folder.SetRestricted(true)
	if _, err := folder.FormatWithDprint(context.Background(), settings.Dprint, JSFormatRequest{
		RelativePath: "src/index.ts", Content: "const x=1\n", Trigger: JSFormatTriggerSave,
	}); !errors.Is(err, ErrRestricted) {
		t.Fatalf("expected ErrRestricted for untrusted dprint format, got %v", err)
	}

	if runtime.GOOS == "windows" {
		return
	}
	folder.SetRestricted(false)
	fakeDprint := filepath.Join(t.TempDir(), "dprint")
	if err := os.WriteFile(fakeDprint, []byte("#!/bin/sh\ncat | sed 's/const x=1/const x = 1;/'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	settings.Dprint.Mode = JSFormatterManual
	settings.Dprint.ExecutablePath = fakeDprint
	res, err := folder.FormatWithDprint(context.Background(), settings.Dprint, JSFormatRequest{
		RelativePath: "src/index.ts", Content: "const x=1\n", Trigger: JSFormatTriggerSave,
	})
	if err != nil || !res.Changed || res.Formatted != "const x = 1;\n" {
		t.Fatalf("unexpected dprint result: %+v err=%v", res, err)
	}
}

func TestCSSVarsTailwindAndStyledComponents(t *testing.T) {
	cssVars := ScanCSSCustomProperties(map[string]string{
		"src/tokens.css": `:root {
  --brand-primary: #3871e1;
  --brand-accent: var(--brand-primary);
  --spacing-md: 12px;
}`,
	})
	if p, ok := cssVars["--brand-accent"]; !ok || !p.HasColor || p.Color.HexString() != "#3871e1" {
		t.Fatalf("expected chained CSS var color #3871e1, got %+v ok=%v", p, ok)
	}

	// Tailwind color utility swatches
	blue, ok := ResolveTailwindColorClass("bg-blue-500")
	if !ok || blue.HexString() != "#3b82f6" {
		t.Fatalf("expected bg-blue-500=#3b82f6, got %+v ok=%v", blue, ok)
	}
	emerald, ok := ResolveTailwindColorClass("hover:text-emerald-400/50")
	if !ok || emerald.R != 0x34 || emerald.G != 0xd3 || emerald.B != 0x99 || emerald.Alpha < 0.49 || emerald.Alpha > 0.51 {
		t.Fatalf("expected hover:text-emerald-400/50, got %+v ok=%v", emerald, ok)
	}
	arb, ok := ResolveTailwindColorClass("border-[#ff00aa]")
	if !ok || arb.HexString() != "#ff00aa" {
		t.Fatalf("expected arbitrary tailwind color, got %+v ok=%v", arb, ok)
	}

	// Styled-components completions, diagnostics, and swatches
	tsx := `import styled from "styled-components";
const Card = styled.div` + "`\n  background-color: var(--brand-accent);\n  color: var(--missing-token);\n  brokenline;\n  border-color: #10b981;\n`" + `;
export const Box = () => <div className="bg-blue-500 text-emerald-400" />;
`
	occs := FindWebColorOccurrences("typescriptreact", tsx, cssVars)
	kinds := make([]string, 0, len(occs))
	for _, o := range occs {
		kinds = append(kinds, o.Kind)
	}
	for _, want := range []string{"css-var", "styled-css", "tailwind"} {
		if !slices.Contains(kinds, want) {
			t.Fatalf("expected color occurrence kind %q in %v", want, kinds)
		}
	}

	diags := DiagnoseStyledComponents(tsx, cssVars)
	var codes []string
	for _, d := range diags {
		codes = append(codes, d.Code)
	}
	if !slices.Contains(codes, "css-missing-colon") || !slices.Contains(codes, "css-unknown-var") {
		t.Fatalf("expected styled CSS diagnostics css-missing-colon and css-unknown-var, got %+v", diags)
	}

	// Completion inside styled-components template literal
	atVar := strings.Index(tsx, "--brand") + len("--brand")
	comps := StyledCSSCompletionsAt(tsx, atVar, cssVars)
	if len(comps) == 0 || comps[0].Label != "--brand-accent" {
		t.Fatalf("expected CSS var completion inside styled template, got %+v", comps)
	}
}

func TestJSTestRunnersSnapshotAndCommands(t *testing.T) {
	// 1. Jest verbose output + snapshot failure
	jestParser := NewJSTestStreamParser(JSTestRunnerJest)
	var jestEvents []GoEvent
	jestLines := []string{
		"FAIL src/App.test.tsx",
		"  App",
		"    ✓ renders title (14 ms)",
		"    ✕ matches snapshot (8 ms)",
		"  ● App › matches snapshot",
		"    expect(received).toMatchSnapshot()",
		"    Snapshot name: `App matches snapshot 1`",
		"      at Object.<anonymous> (src/App.test.tsx:22:17)",
	}
	for _, line := range jestLines {
		jestParser.FeedLine(line, GoStdout, func(ev GoEvent) { jestEvents = append(jestEvents, ev) })
	}
	var sawPass, sawFail, sawSnap bool
	for _, ev := range jestEvents {
		if ev.Action == "pass" && ev.Test == "App/renders title" {
			sawPass = true
		}
		if ev.Action == "fail" && ev.Test == "App/matches snapshot" {
			sawFail = true
		}
		if ev.Action == "output" && ev.Test == "App/matches snapshot" && IsJSSnapshotFailure(ev.Output) {
			sawSnap = true
		}
	}
	if !sawPass || !sawFail || !sawSnap {
		t.Fatalf("Jest parse missing events: pass=%v fail=%v snap=%v", sawPass, sawFail, sawSnap)
	}

	// 2. Vitest output
	vitestParser := NewJSTestStreamParser(JSTestRunnerVitest)
	var vitestEvents []GoEvent
	vitestParser.FeedLine(" ✓ src/math.test.ts > Math > adds 5ms", GoStdout, func(ev GoEvent) { vitestEvents = append(vitestEvents, ev) })
	vitestParser.FeedLine(" × src/math.test.ts > Math > subtracts 3ms", GoStdout, func(ev GoEvent) { vitestEvents = append(vitestEvents, ev) })
	if !slices.ContainsFunc(vitestEvents, func(e GoEvent) bool {
		return e.Action == "pass" && e.Package == "src/math.test.ts" && e.Test == "Math/adds"
	}) {
		t.Fatalf("missing vitest pass event: %+v", vitestEvents)
	}
	if !slices.ContainsFunc(vitestEvents, func(e GoEvent) bool { return e.Action == "fail" && e.Test == "Math/subtracts" }) {
		t.Fatalf("missing vitest fail event: %+v", vitestEvents)
	}

	// 3. Cypress output
	cyParser := NewJSTestStreamParser(JSTestRunnerCypress)
	var cyEvents []GoEvent
	for _, line := range []string{
		"  Running:  cypress/e2e/auth.cy.ts (1 of 1)",
		"  Authentication",
		"    ✓ logs in successfully (210ms)",
		"    1) rejects invalid password",
		"    - skips 2FA in dev",
	} {
		cyParser.FeedLine(line, GoStdout, func(ev GoEvent) { cyEvents = append(cyEvents, ev) })
	}
	if !slices.ContainsFunc(cyEvents, func(e GoEvent) bool {
		return e.Action == "pass" && e.Package == "cypress/e2e/auth.cy.ts" && e.Test == "Authentication/logs in successfully"
	}) {
		t.Fatalf("missing cypress pass event: %+v", cyEvents)
	}
	if !slices.ContainsFunc(cyEvents, func(e GoEvent) bool { return e.Action == "fail" && e.Test == "Authentication/rejects invalid password" }) {
		t.Fatalf("missing cypress fail event: %+v", cyEvents)
	}
	if !slices.ContainsFunc(cyEvents, func(e GoEvent) bool { return e.Action == "skip" && e.Test == "Authentication/skips 2FA in dev" }) {
		t.Fatalf("missing cypress skip event: %+v", cyEvents)
	}

	// 4. Jasmine output
	jasParser := NewJSTestStreamParser(JSTestRunnerJasmine)
	var jasEvents []GoEvent
	for _, line := range []string{
		"Started",
		"Calculator",
		"  ✓ multiplies numbers",
		"  ✗ divides by zero",
		"  * handles NaN",
	} {
		jasParser.FeedLine(line, GoStdout, func(ev GoEvent) { jasEvents = append(jasEvents, ev) })
	}
	if !slices.ContainsFunc(jasEvents, func(e GoEvent) bool { return e.Action == "pass" && e.Test == "Calculator/multiplies numbers" }) ||
		!slices.ContainsFunc(jasEvents, func(e GoEvent) bool { return e.Action == "fail" && e.Test == "Calculator/divides by zero" }) ||
		!slices.ContainsFunc(jasEvents, func(e GoEvent) bool { return e.Action == "skip" && e.Test == "Calculator/handles NaN" }) {
		t.Fatalf("missing jasmine events: %+v", jasEvents)
	}

	// 5. Command builders for Watch Mode & Update Snapshot
	_, args, err := BuildJSTestCommand(t.TempDir(), JSTestTask{
		Runner: JSTestRunnerVitest, WatchMode: true, Target: "src/app.test.ts",
	})
	if err != nil || !slices.Contains(args, "watch") || !slices.Contains(args, "src/app.test.ts") {
		t.Fatalf("unexpected vitest watch args: %v err=%v", args, err)
	}
	_, args, err = BuildJSTestCommand(t.TempDir(), JSTestTask{
		Runner: JSTestRunnerJest, UpdateSnapshots: true, TestNamePattern: "matches snapshot",
	})
	if err != nil || !slices.Contains(args, "-u") || !slices.Contains(args, "-t") {
		t.Fatalf("unexpected jest update snapshot args: %v err=%v", args, err)
	}

	// 6. JS Debug Attach auto-reconnect DAP args
	folder, err := OpenFolder(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_, reqType, dapArgs, err := folder.BuildJSDebugSessionArgs(JSDebugLaunchConfig{
		Mode: JSDebugModeAttach, Host: "127.0.0.1", Port: 9229, AutoReconnect: true,
	})
	if err != nil || reqType != "attach" || dapArgs["restart"] != true {
		t.Fatalf("expected restart=true for auto-reconnect attach, got req=%q args=%v err=%v", reqType, dapArgs, err)
	}
}

func TestJSDocStubGeneration(t *testing.T) {
	tsSrc := "/**\nexport async function fetchUser(id: string, includeRoles?: boolean): Promise<User> {\n  return load(id);\n}\n"
	_, _, rep, _, ok := JSDocStubForTrigger(tsSrc, 3, true)
	if !ok {
		t.Fatal("expected JSDoc trigger stub to match")
	}
	if !strings.Contains(rep, "@param id ") || !strings.Contains(rep, "@param [includeRoles] ") || !strings.Contains(rep, "@returns ") {
		t.Fatalf("unexpected TS JSDoc stub:\n%s", rep)
	}

	jsSrc := "const sum = (a, b = 1) => a + b;\n"
	insertAt, full, _, ok := JSDocStubForDeclaration(jsSrc, 6, false)
	if !ok || insertAt != 0 {
		t.Fatalf("expected JS arrow JSDoc declaration stub at 0, got %d ok=%v", insertAt, ok)
	}
	if !strings.Contains(full, "@param {*} a ") || !strings.Contains(full, "@param {*} [b] ") || !strings.Contains(full, "@returns ") {
		t.Fatalf("unexpected JS JSDoc stub:\n%s", full)
	}
}

func TestWebBackendProjectGeneratorsAndDeps(t *testing.T) {
	parent := t.TempDir()
	for _, tc := range []struct {
		name     string
		template ProjectTemplate
		options  map[string]string
		wantDep  string
		wantSrc  string
	}{
		{"my-fastify", FastifyProjectTemplate, nil, "fastify", "Fastify"},
		{"my-hono", HonoProjectTemplate, map[string]string{"runtime": "node"}, "hono", "@hono/node-server"},
		{"my-hono-bun", HonoProjectTemplate, map[string]string{"runtime": "bun"}, "hono", "export default"},
		{"my-elysia", ElysiaProjectTemplate, nil, "elysia", "new Elysia()"},
	} {
		dir, err := CreateProject(context.Background(), ProjectCreation{
			Parent:   parent,
			Name:     tc.name,
			Template: tc.template,
			Options:  tc.options,
			Git:      false,
		}, func(ProjectCreationStep) {}, func(string) {})
		if err != nil {
			t.Fatalf("CreateProject(%s) failed: %v", tc.template, err)
		}
		pkgBytes, err := os.ReadFile(filepath.Join(dir, "package.json"))
		if err != nil {
			t.Fatal(err)
		}
		var pkg map[string]any
		if err := json.Unmarshal(pkgBytes, &pkg); err != nil {
			t.Fatalf("invalid package.json for %s: %v", tc.template, err)
		}
		deps, _ := pkg["dependencies"].(map[string]any)
		if _, ok := deps[tc.wantDep]; !ok {
			t.Fatalf("expected dependency %q in %s package.json: %s", tc.wantDep, tc.template, string(pkgBytes))
		}
		idxBytes, err := os.ReadFile(filepath.Join(dir, "src", "index.ts"))
		if err != nil || !strings.Contains(string(idxBytes), tc.wantSrc) {
			t.Fatalf("unexpected src/index.ts for %s: err=%v content=%s", tc.template, err, string(idxBytes))
		}
	}

	// Dependency fingerprint changes when package.json dependencies change
	depRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(depRoot, "package.json"), []byte(`{"name":"demo","dependencies":{"hono":"^4.0.0"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	s1 := ReadJSDependencyState(depRoot)
	if !s1.Present || s1.Fingerprint == "" {
		t.Fatalf("expected valid initial dependency state: %+v", s1)
	}
	if err := os.WriteFile(filepath.Join(depRoot, "package.json"), []byte(`{"name":"demo","dependencies":{"hono":"^4.7.0","zod":"^3.0.0"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	s2 := ReadJSDependencyState(depRoot)
	if s2.Fingerprint == s1.Fingerprint {
		t.Fatal("expected dependency fingerprint to change when package.json dependencies change")
	}
}
