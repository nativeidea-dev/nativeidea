//go:build darwin

package workbench

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	baseeditor "github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/locales"
)

func TestPerfGlobalAuditVisualMacOS(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires a native macOS test window")
	}

	outDir := os.Getenv("NATIVEIDEA_PERF_VERIFY_DIR")
	if outDir == "" {
		outDir = t.TempDir()
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}

	root, _ := setupPerfGitProject(t)
	// Add a synthetic .venv with 200 packages for Settings › Python visual check.
	fakeVenv := filepath.Join(root, ".venv")
	fakeBin := filepath.Join(fakeVenv, "bin")
	fakeSite := filepath.Join(fakeVenv, "lib", "python3.12", "site-packages")
	if err := os.MkdirAll(fakeBin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(fakeSite, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fakeVenv, "pyvenv.cfg"), []byte("version = 3.12.0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fakeBin, "python3"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for i := range 200 {
		dist := filepath.Join(fakeSite, fmt.Sprintf("pkg_%03d-1.0.%d.dist-info", i, i))
		if err := os.MkdirAll(dist, 0o755); err != nil {
			t.Fatal(err)
		}
		meta := fmt.Sprintf("Metadata-Version: 2.1\nName: pkg-%03d\nVersion: 1.0.%d\nSummary: Sample package %d\n", i, i, i)
		if err := os.WriteFile(filepath.Join(dist, "METADATA"), []byte(meta), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	var wb *workbench
	app := startLocalProjectWithWorkbench(t, root, func(w *workbench) { wb = w }, nsgotest.Size(1280, 800))
	app.WaitFor("id:folder-entries >> text:large.go", 10*time.Second)
	app.Post(func() { wb.appearance.Set(islandsDark) })
	app.DoublePress("id:folder-entries >> text:large.go")
	app.WaitFor("id:document-editor >> text:package main", 10*time.Second)

	plainTextColor := core.RGB(schemeColors["editorText"][1])
	app.WaitUntil(10*time.Second, func() bool {
		c := app.SpanStyle("id:document-editor >> text:package").Color
		return c != 0 && c != plainTextColor
	})

	var tab *buffer
	app.WaitUntil(5*time.Second, func() bool {
		var matched bool
		readOnEngine(app, func() {
			t := wb.active.Get()
			if t != nil && t.path.Get() == "large.go" {
				tab = t
				matched = true
			}
		})
		return matched
	})

	// 1. Capture workbench with lazy docks + virtualized 500-item completion popup.
	compItems := make([]baseeditor.CompletionItem, 500)
	for i := range compItems {
		compItems[i] = baseeditor.CompletionItem{
			Label:  fmt.Sprintf("HandleRequest%03d", i),
			Detail: fmt.Sprintf("func(ctx context.Context) error // #%d", i),
			Kind:   "function",
		}
	}
	app.Post(func() {
		tab.ref.Focus()
		tab.ref.SetSelections([]baseeditor.Selection{{
			Anchor: baseeditor.Position{Line: 8, Column: 6},
			Head:   baseeditor.Position{Line: 8, Column: 6},
		}})
		tab.completion.Set(&editorCompletion{
			position: baseeditor.Position{Line: 8, Column: 6},
			start:    baseeditor.Position{Line: 8, Column: 6},
			version:  tab.version.GetUntracked(),
			items:    compItems,
		})
	})
	app.WaitFor("id:editor.completion", 5*time.Second)
	app.Settle()
	time.Sleep(150 * time.Millisecond)
	if err := os.WriteFile(filepath.Join(outDir, "01_workbench_lazy_docks_and_completion.png"), app.CapturePNG(), 0o600); err != nil {
		t.Fatal(err)
	}
	app.Post(func() { tab.completion.Set(nil) })
	app.Settle()

	// 2. Capture side-by-side Diff editor scrolled to line ~400.
	leftText := buildPerfGoFile("main", 160, false)
	rightText := buildPerfGoFile("main", 160, true)
	app.Post(func() {
		if tree := wb.project.Get(); tree != nil {
			wb.openFileComparison(fileComparison{
				tree:  tree,
				key:   "perf:diff:visual",
				title: func(locales.Messages) string { return "large.go (HEAD ↔ Working Tree)" },
				left:  comparisonSide{label: func(locales.Messages) string { return "HEAD" }, language: "large.go", text: leftText},
				right: comparisonSide{label: func(locales.Messages) string { return "Working Tree" }, language: "large.go", text: rightText},
			})
		}
	})
	app.WaitFor("id:comparison.editor.right", 5*time.Second)
	app.Scroll("id:comparison.editor.right", core.Points(400*codeLine))
	app.Settle()
	time.Sleep(250 * time.Millisecond)
	if err := os.WriteFile(filepath.Join(outDir, "02_diff_scrolled_line400.png"), app.CapturePNG(), 0o600); err != nil {
		t.Fatal(err)
	}

	// 3. Capture Settings › Python with 200 virtualized packages.
	app.Key("mod+,")
	settings := app.Surface("id:settings.window")
	settings.WaitFor("id:settings.appearance.mainToolbar", uiWait)
	app.Post(func() { wb.showSettingsPage(pythonDependenciesSettingsPage) })
	settings.WaitFor("id:settings.python.packages.row.pkg-000", 5*time.Second)
	settings.Settle()
	time.Sleep(150 * time.Millisecond)
	if err := os.WriteFile(filepath.Join(outDir, "03_settings_python_200pkgs_virtualized.png"), settings.CapturePNG(), 0o600); err != nil {
		t.Fatal(err)
	}

	// 4. Capture Settings › File Types with virtualized language list.
	app.Post(func() { wb.showSettingsPage(fileTypesSettingsPage) })
	settings.WaitFor("id:settings.filetype.filter", 5*time.Second)
	settings.Settle()
	time.Sleep(150 * time.Millisecond)
	if err := os.WriteFile(filepath.Join(outDir, "04_settings_file_types_virtualized.png"), settings.CapturePNG(), 0o600); err != nil {
		t.Fatal(err)
	}
}
