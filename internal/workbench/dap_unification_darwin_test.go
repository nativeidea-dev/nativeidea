package workbench

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestUnifiedDAPAndRunConfigsNativeMacOS(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires the native macOS window host")
	}

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "src/main.rs", "fn main() {\n    let answer = 42;\n    println!(\"{}\", answer);\n}\n")
	writeSearchFixture(t, root, "index.php", "<?php\n$answer = 42;\necho $answer;\n")

	binDir := t.TempDir()
	logDir := t.TempDir()
	rustLog := filepath.Join(logDir, "rust-macos.jsonl")

	// Provide codelldb for Rust, intentionally omit php-debug so we exercise both live debugging AND missing-adapter UX!
	mgr, _ := newTestToolchainFixture(t, map[string]string{
		"codelldb": writeMockDAPWrapper(t, binDir, "codelldb", "rust-codelldb", rustLog, filepath.Join(root, "src/main.rs")),
	})

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.toolchain = mgr
		w.setProjectTrust(root, true, false)
		return w.view()
	}, nsgotest.Size(1120, 740))

	app.Post(func() { w.openProject(root) })
	app.WaitFor("id:folder-entries >> text:index.php", uiWait)

	// 1. Debug Rust Cargo Run through unified internal/dap in a real macOS window.
	app.Post(func() {
		tree := w.project.Get()
		w.openEditor(tree.root, "src/main.rs", editorOpening{})
		w.toggleGoBreakpointAt(tree, "src/main.rs", 1)
		w.debugGoConfig(tree, goRunConfig{
			ID: "macos-rust-dbg", Name: "Cargo Run", TypeID: "cargo-run",
			Executable: "cargo", ArgumentsText: "run", WorkingDirectory: ".",
		})
	})

	app.WaitFor("id:debug-tool-window", uiWait)
	app.WaitUntil(goLanguageWait, func() bool {
		s := w.goDebugSession()
		return s != nil && s.stopped.Get() != nil && len(s.vars.Get()) > 0
	})
	app.WaitFor("id:debug.inline.value", uiWait)
	if got := app.Find("id:debug.inline.value").Text; !strings.Contains(got, "answer: 42") {
		t.Fatalf("macOS native inline value = %q, want answer: 42", got)
	}

	// Step Over in real macOS window.
	app.Press("id:debug.stepOver")
	app.WaitUntil(goLanguageWait, func() bool {
		var ok bool
		readOnEngine(app, func() {
			s := w.goDebugSession()
			ok = s != nil && s.stopped.Get() != nil && len(s.vars.Get()) > 0 && s.vars.Get()[0].Value == "43"
		})
		return ok
	})

	// Resume to completion.
	app.Press("id:debug.resume")
	app.WaitUntil(goLanguageWait, func() bool {
		var ok bool
		readOnEngine(app, func() {
			s := w.goDebugSession()
			ok = s != nil && !s.active.Get()
		})
		return ok
	})

	// 2. Launch PHP debug without php-debug-adapter installed -> verify missing-adapter banner & Settings button in real macOS window.
	app.Post(func() {
		w.debugGoConfig(w.project.Get(), goRunConfig{
			ID: "macos-php-missing", Name: "PHP Script", TypeID: "php-script",
			Executable: "php", ArgumentsText: "index.php", WorkingDirectory: ".",
		})
	})
	app.WaitFor("id:debug.adapter.missing", uiWait)
	app.WaitFor("id:debug.adapter.settings", uiWait)
}
