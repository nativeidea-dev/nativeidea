package workbench

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/pprof"
	"slices"
	"strings"
	"testing"
	"time"

	baseeditor "github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func buildPerfGoFile(pkg string, funcs int, modified bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "package %s\n\nimport (\n\t\"fmt\"\n\t\"strings\"\n)\n\n", pkg)
	fmt.Fprintf(&b, "// Service manages %s operations.\ntype Service struct {\n\tname string\n\tcount int\n\titems []string\n}\n\n", pkg)
	for i := range funcs {
		fmt.Fprintf(&b, "// Handle%d processes request %d.\n", i, i)
		if i%15 == 0 {
			fmt.Fprintf(&b, "// TODO: optimize batch path for handler %d\n", i)
		}
		fmt.Fprintf(&b, "func (s *Service) Handle%d(input string, limit int) (string, error) {\n", i)
		fmt.Fprintf(&b, "\tif limit <= 0 {\n\t\treturn \"\", fmt.Errorf(\"invalid limit %%d\", limit)\n\t}\n")
		fmt.Fprintf(&b, "\tparts := strings.Split(input, \",\")\n")
		fmt.Fprintf(&b, "\tvar out []string\n")
		fmt.Fprintf(&b, "\tfor idx, part := range parts {\n")
		fmt.Fprintf(&b, "\t\tif idx >= limit {\n\t\t\tbreak\n\t\t}\n")
		fmt.Fprintf(&b, "\t\ttrimmed := strings.TrimSpace(part)\n")
		fmt.Fprintf(&b, "\t\tif trimmed != \"\" {\n")
		fmt.Fprintf(&b, "\t\t\tout = append(out, fmt.Sprintf(\"%%s:%%d=%%s\", s.name, idx, trimmed))\n")
		fmt.Fprintf(&b, "\t\t}\n")
		fmt.Fprintf(&b, "\t}\n")
		if modified && i%10 == 0 {
			fmt.Fprintf(&b, "\ts.count += len(out) + 1 // modified line in git working tree\n")
		} else {
			fmt.Fprintf(&b, "\ts.count += len(out)\n")
		}
		fmt.Fprintf(&b, "\treturn strings.Join(out, \";\"), nil\n}\n\n")
	}
	return b.String()
}

func buildPerfPythonFile(methods int, modified bool) string {
	var b strings.Builder
	b.WriteString("from dataclasses import dataclass\nfrom typing import List, Dict, Optional\n\n")
	b.WriteString("@dataclass\nclass WorkerRecord:\n    key: str\n    value: int\n    tags: List[str]\n\n")
	b.WriteString("class PipelineWorker:\n    def __init__(self, name: str) -> None:\n        self.name = name\n        self.cache: Dict[str, WorkerRecord] = {}\n\n")
	for i := range methods {
		if i%12 == 0 {
			fmt.Fprintf(&b, "    # TODO: check retry budget for step %d\n", i)
		}
		fmt.Fprintf(&b, "    def process_step_%d(self, records: List[WorkerRecord], limit: int = 10) -> List[str]:\n", i)
		fmt.Fprintf(&b, "        results: List[str] = []\n")
		fmt.Fprintf(&b, "        for idx, rec in enumerate(records):\n")
		fmt.Fprintf(&b, "            if idx >= limit:\n")
		fmt.Fprintf(&b, "                break\n")
		fmt.Fprintf(&b, "            label = f\"{self.name}:{rec.key}:{rec.value}\"\n")
		if modified && i%8 == 0 {
			fmt.Fprintf(&b, "            results.append(label.upper())  # modified line\n")
		} else {
			fmt.Fprintf(&b, "            results.append(label)\n")
		}
		fmt.Fprintf(&b, "            self.cache[rec.key] = rec\n")
		fmt.Fprintf(&b, "        return results\n\n")
	}
	return b.String()
}

func buildPerfJavaFile(methods int, modified bool) string {
	var b strings.Builder
	b.WriteString("package com.example.demo;\n\nimport java.util.ArrayList;\nimport java.util.List;\n\n")
	b.WriteString("public class AppController {\n    private final String prefix;\n\n")
	b.WriteString("    public AppController(String prefix) {\n        this.prefix = prefix;\n    }\n\n")
	for i := range methods {
		if i%12 == 0 {
			fmt.Fprintf(&b, "    // TODO: validate pagination parameter for endpoint %d\n", i)
		}
		fmt.Fprintf(&b, "    public List<String> handleEndpoint%d(List<String> items, int limit) {\n", i)
		fmt.Fprintf(&b, "        List<String> result = new ArrayList<>();\n")
		fmt.Fprintf(&b, "        for (int i = 0; i < items.size() && i < limit; i++) {\n")
		fmt.Fprintf(&b, "            String item = items.get(i).trim();\n")
		fmt.Fprintf(&b, "            if (!item.isEmpty()) {\n")
		if modified && i%9 == 0 {
			fmt.Fprintf(&b, "                result.add(prefix + \"#\" + i + \":\" + item);\n")
		} else {
			fmt.Fprintf(&b, "                result.add(prefix + \":\" + i + \":\" + item);\n")
		}
		fmt.Fprintf(&b, "            }\n")
		fmt.Fprintf(&b, "        }\n")
		fmt.Fprintf(&b, "        return result;\n")
		fmt.Fprintf(&b, "    }\n\n")
	}
	b.WriteString("}\n")
	return b.String()
}

func buildPerfTSFile(funcs int, modified bool) string {
	var b strings.Builder
	b.WriteString("export interface DashboardItem {\n  id: string;\n  title: string;\n  score: number;\n  tags: string[];\n}\n\n")
	for i := range funcs {
		if i%14 == 0 {
			fmt.Fprintf(&b, "// TODO: memoize selector %d\n", i)
		}
		fmt.Fprintf(&b, "export function selectWidget%d(items: DashboardItem[], threshold: number): DashboardItem[] {\n", i)
		fmt.Fprintf(&b, "  const matched: DashboardItem[] = [];\n")
		fmt.Fprintf(&b, "  for (const item of items) {\n")
		fmt.Fprintf(&b, "    if (item.score >= threshold) {\n")
		if modified && i%7 == 0 {
			fmt.Fprintf(&b, "      matched.push({ ...item, title: item.title.toUpperCase() });\n")
		} else {
			fmt.Fprintf(&b, "      matched.push({ ...item, title: item.title.trim() });\n")
		}
		fmt.Fprintf(&b, "    }\n")
		fmt.Fprintf(&b, "  }\n")
		fmt.Fprintf(&b, "  return matched.sort((a, b) => b.score - a.score);\n")
		fmt.Fprintf(&b, "}\n\n")
	}
	return b.String()
}

func buildPerfMarkdownFile(sections int) string {
	var b strings.Builder
	b.WriteString("# Architecture Overview\n\nThis document describes the workbench architecture and design choices.\n\n")
	for i := range sections {
		fmt.Fprintf(&b, "## Section %d: Subsystem Details\n\n", i)
		fmt.Fprintf(&b, "Paragraph describing component %d with `inline_code`, **bold text**, and [a link](https://example.com/%d).\n\n", i, i)
		fmt.Fprintf(&b, "```go\nfunc component%d(v int) int {\n\treturn v*2 + %d\n}\n```\n\n", i, i)
		fmt.Fprintf(&b, "| Metric | Value | Notes |\n| --- | --- | --- |\n| Latency %d | %dms | Target < 16ms |\n\n", i, i+1)
	}
	return b.String()
}

func buildPerfJSONFile(entries int) string {
	var b strings.Builder
	b.WriteString("{\n  \"service\": \"nativeidea-perf\",\n  \"items\": [\n")
	for i := range entries {
		comma := ","
		if i == entries-1 {
			comma = ""
		}
		fmt.Fprintf(&b, "    {\n      \"id\": \"item-%04d\",\n      \"name\": \"Configuration Entry %d\",\n      \"enabled\": %v,\n      \"retries\": %d,\n      \"tags\": [\"alpha\", \"beta\", \"tier-%d\"]\n    }%s\n",
			i, i, i%2 == 0, i%5+1, i%3, comma)
	}
	b.WriteString("  ]\n}\n")
	return b.String()
}

func setupPerfGitProject(t *testing.T) (string, []string) {
	t.Helper()
	root := t.TempDir()
	initialFiles := map[string]string{
		"go.mod":             "module example.com/perftest\n\ngo 1.24\n",
		"server.go":          buildPerfGoFile("main", 65, false),     // ~1150 lines
		"service.go":         buildPerfGoFile("main", 55, false),     // ~970 lines
		"worker.py":          buildPerfPythonFile(75, false),         // ~900 lines
		"AppController.java": buildPerfJavaFile(65, false),           // ~900 lines
		"dashboard.ts":       buildPerfTSFile(75, false),             // ~950 lines
		"README.md":          buildPerfMarkdownFile(45),              // ~600 lines
		"config.json":        buildPerfJSONFile(160),                 // ~1120 lines
		"large.go":           buildPerfGoFile("main", 160, false),    // ~2800 lines
		"analytics.ts":       buildPerfTSFile(65, false),             // ~820 lines
	}
	for name, content := range initialFiles {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0600); err != nil {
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

	// Modify several files in the working tree so git status / diff gutter markers are active.
	modifiedFiles := map[string]string{
		"server.go":          buildPerfGoFile("main", 65, true),
		"worker.py":          buildPerfPythonFile(75, true),
		"AppController.java": buildPerfJavaFile(65, true),
		"dashboard.ts":       buildPerfTSFile(75, true),
		"large.go":           buildPerfGoFile("main", 160, true),
	}
	for name, content := range modifiedFiles {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}

	tabOrder := []string{
		"server.go",
		"service.go",
		"worker.py",
		"AppController.java",
		"dashboard.ts",
		"README.md",
		"config.json",
		"large.go",
		"analytics.ts",
	}
	return root, tabOrder
}

func percentileDuration(sorted []time.Duration, pct float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(float64(len(sorted)-1) * pct)
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

func TestEditorTabSwitchLatency(t *testing.T) {
	root, files := setupPerfGitProject(t)
	var wb *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		wb = newWorkbench(cx)
		openTrustedFixture(t, wb, root)
		return wb.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}),
		nsgotest.Size(1280, 800), nsgotest.PendingAlerts())

	app.WaitFor("id:folder-entries >> text:server.go", 10*time.Second)

	// Open all files as non-preview tabs.
	for _, name := range files {
		app.DoublePress("id:folder-entries >> text:" + name)
		app.WaitFor("role:tab "+name, 10*time.Second)
	}
	// Let background jobs (git status, outlines, syntax, spelling) settle before measuring switches.
	time.Sleep(500 * time.Millisecond)

	// Warm-up: visit every tab once so tabs are already opened.
	for _, name := range files {
		app.Press("role:tab " + name)
	}
	time.Sleep(250 * time.Millisecond)

	var profFile *os.File
	if profPath := os.Getenv("TAB_SWITCH_CPUPROFILE"); profPath != "" {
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

	rounds := 3
	if os.Getenv("TAB_SWITCH_ONE_ROUND") != "" {
		rounds = 1
	}
	var samples []time.Duration
	perFile := make(map[string][]time.Duration)
	for r := range rounds {
		for _, name := range files {
			start := time.Now()
			app.Press("role:tab " + name)
			elapsed := time.Since(start)
			samples = append(samples, elapsed)
			perFile[name] = append(perFile[name], elapsed)
			_ = r
		}
	}

	if profFile != nil {
		pprof.StopCPUProfile()
		_ = profFile.Close()
	}

	// Measure direct UI-thread activateTab execution time (excluding nsgotest's checkCommit verifier).
	postSync := func(fn func()) {
		app.Post(fn)
		app.Settle()
	}
	var tabs []*buffer
	postSync(func() {
		tabs = slices.Clone(wb.allTabs())
	})
	var uiSamples []time.Duration
	for range rounds {
		for _, tab := range tabs {
			target := tab
			var d time.Duration
			postSync(func() {
				start := time.Now()
				wb.activateTab(target, true)
				d = time.Since(start)
			})
			uiSamples = append(uiSamples, d)
		}
	}
	uiSorted := slices.Clone(uiSamples)
	slices.Sort(uiSorted)
	var uiTotal time.Duration
	for _, d := range uiSamples {
		uiTotal += d
	}
	uiMean := uiTotal / time.Duration(len(uiSamples))
	uiP50 := percentileDuration(uiSorted, 0.50)
	uiP95 := percentileDuration(uiSorted, 0.95)
	uiMax := uiSorted[len(uiSorted)-1]

	sorted := slices.Clone(samples)
	slices.Sort(sorted)
	var total time.Duration
	for _, d := range samples {
		total += d
	}
	mean := total / time.Duration(len(samples))
	p50 := percentileDuration(sorted, 0.50)
	p95 := percentileDuration(sorted, 0.95)
	maxD := sorted[len(sorted)-1]

	var report strings.Builder
	fmt.Fprintf(&report, "Target=%q Files=%d Switches=%d | Press mean=%.2fms p50=%.2fms p95=%.2fms max=%.2fms | UI-thread activateTab mean=%.2fms p50=%.2fms p95=%.2fms max=%.2fms\n",
		nsgotest.Target(), len(files), len(samples),
		float64(mean)/float64(time.Millisecond),
		float64(p50)/float64(time.Millisecond),
		float64(p95)/float64(time.Millisecond),
		float64(maxD)/float64(time.Millisecond),
		float64(uiMean)/float64(time.Millisecond),
		float64(uiP50)/float64(time.Millisecond),
		float64(uiP95)/float64(time.Millisecond),
		float64(uiMax)/float64(time.Millisecond))
	for _, name := range files {
		ds := perFile[name]
		var sum time.Duration
		for _, d := range ds {
			sum += d
		}
		fmt.Fprintf(&report, "  %-20s avg=%.2fms samples=%v\n", name, float64(sum/time.Duration(len(ds)))/float64(time.Millisecond), ds)
	}
	t.Log(report.String())
	if outPath := os.Getenv("TAB_SWITCH_METRICS_FILE"); outPath != "" {
		_ = os.WriteFile(outPath, []byte(report.String()), 0600)
	}

	// Regression guard: synchronous UI-thread tab activation must stay well under one 60Hz frame (16ms).
	if uiP95 > 16*time.Millisecond {
		t.Fatalf("UI-thread activateTab p95 = %v, want <= 16ms", uiP95)
	}
}

func TestEditorTabSwitchPreservesState(t *testing.T) {
	root, files := setupPerfGitProject(t)
	var wb *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		wb = newWorkbench(cx)
		openTrustedFixture(t, wb, root)
		return wb.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}),
		nsgotest.Size(1280, 800), nsgotest.PendingAlerts())

	app.WaitFor("id:folder-entries >> text:server.go", 10*time.Second)

	subset := files[:4] // server.go, service.go, worker.py, AppController.java
	for _, name := range subset {
		app.DoublePress("id:folder-entries >> text:" + name)
		app.WaitFor("role:tab "+name, 10*time.Second)
	}
	app.DoublePress("id:folder-entries >> text:large.go")
	app.WaitFor("role:tab large.go", 10*time.Second)
	subset = append(subset, "large.go")

	postSync := func(fn func()) {
		app.Post(fn)
		app.Settle()
	}

	// Set distinct carets, scroll offsets, and an unsaved edit on server.go & large.go.
	app.Press("role:tab server.go")
	serverEditorID := app.Find("id:document-editor").ID
	wantServerPos := baseeditor.Position{Line: 40, Column: 8}
	wantServerScroll := core.Point{Y: 640}
	postSync(func() {
		tab := wb.active.Get()
		tab.ref.SetSelections([]baseeditor.Selection{{Anchor: wantServerPos, Head: wantServerPos}})
		tab.ref.SetScrollOffset(wantServerScroll)
	})
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:caret-position").Text == "41:9"
	})
	app.Focus("label:Code editor")
	app.Commit("label:Code editor", "// edited ")
	app.WaitUntil(uiWait, func() bool { return app.Exists("id:document-dirty") })
	wantServerCaretText := app.Find("id:caret-position").Text

	app.Press("role:tab large.go")
	largeEditorID := app.Find("id:document-editor").ID
	wantLargePos := baseeditor.Position{Line: 180, Column: 4}
	wantLargeScroll := core.Point{Y: 2400}
	postSync(func() {
		tab := wb.active.Get()
		tab.ref.SetSelections([]baseeditor.Selection{{Anchor: wantLargePos, Head: wantLargePos}})
		tab.ref.SetScrollOffset(wantLargeScroll)
	})
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:caret-position").Text == "181:5"
	})

	// Rapidly bounce back and forth across all 5 tabs.
	for range 3 {
		for _, name := range subset {
			app.Press("role:tab " + name)
		}
	}

	// Verify server.go kept exact node ID, caret, scroll offset, dirty state, and breadcrumbs.
	app.Press("role:tab server.go")
	if got := app.Find("id:document-editor").ID; got != serverEditorID {
		t.Fatalf("server.go editor node ID changed from %d to %d across tab switches", serverEditorID, got)
	}
	if got := app.Find("id:caret-position").Text; got != wantServerCaretText {
		t.Fatalf("server.go caret position = %q, want %q", got, wantServerCaretText)
	}
	if !app.Exists("id:document-dirty") {
		t.Fatal("server.go lost dirty indicator after tab switches")
	}
	var gotServerScroll core.Point
	postSync(func() {
		gotServerScroll = wb.active.Get().ref.ScrollOffset()
	})
	if gotServerScroll.Y != wantServerScroll.Y {
		t.Fatalf("server.go scroll Y = %v, want %v", gotServerScroll.Y, wantServerScroll.Y)
	}
	app.Find("id:breadcrumbs >> text:server.go")

	// Verify large.go kept exact node ID, caret, scroll offset, and breadcrumbs.
	app.Press("role:tab large.go")
	if got := app.Find("id:document-editor").ID; got != largeEditorID {
		t.Fatalf("large.go editor node ID changed from %d to %d across tab switches", largeEditorID, got)
	}
	if got := app.Find("id:caret-position").Text; got != "181:5" {
		t.Fatalf("large.go caret position = %q, want 181:5", got)
	}
	var gotLargeScroll core.Point
	postSync(func() {
		gotLargeScroll = wb.active.Get().ref.ScrollOffset()
	})
	if gotLargeScroll.Y != wantLargeScroll.Y {
		t.Fatalf("large.go scroll Y = %v, want %v", gotLargeScroll.Y, wantLargeScroll.Y)
	}
	app.Find("id:breadcrumbs >> text:large.go")

	// Verify worker.py status bar & breadcrumbs update cleanly.
	app.Press("role:tab worker.py")
	app.Find("id:breadcrumbs >> text:worker.py")
	if !app.Find("role:tab worker.py").Props.Selected {
		t.Fatal("worker.py tab should be selected")
	}
}
