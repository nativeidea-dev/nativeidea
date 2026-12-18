package workbench

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestParseLaunchArgs(t *testing.T) {
	dir := t.TempDir()
	mainFile := filepath.Join(dir, "main.go")
	if err := os.WriteFile(mainFile, []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	colonFile := filepath.Join(dir, "file:10")
	if err := os.WriteFile(colonFile, []byte("literal\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Run("empty and launcher flags return nil payload", func(t *testing.T) {
		payload, err := parseLaunchArgs([]string{"-psn_0_12345", "nativeidea://open/foo"}, dir)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(payload.Targets) != 0 || payload.NewWindow {
			t.Fatalf("unexpected payload: %+v", payload)
		}
	})

	t.Run("line and column flags plus path:line:col", func(t *testing.T) {
		payload, err := parseLaunchArgs([]string{
			"--new-window",
			"--line", "12", "--column=4", "main.go",
			"other.go:30:7",
			"file:10",
			"--", "-weird.go:5",
		}, dir)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !payload.NewWindow {
			t.Fatal("expected NewWindow=true")
		}
		if len(payload.Targets) != 4 {
			t.Fatalf("targets = %+v, want 4", payload.Targets)
		}
		if got := payload.Targets[0]; got != (launchFileTarget{Path: mainFile, Line: 12, Column: 4}) {
			t.Fatalf("target[0] = %+v", got)
		}
		if got := payload.Targets[1]; got != (launchFileTarget{Path: filepath.Join(dir, "other.go"), Line: 30, Column: 7}) {
			t.Fatalf("target[1] = %+v", got)
		}
		if got := payload.Targets[2]; got != (launchFileTarget{Path: colonFile, Line: 0, Column: 0}) {
			t.Fatalf("target[2] = %+v, want literal colon file", got)
		}
		if got := payload.Targets[3]; got != (launchFileTarget{Path: filepath.Join(dir, "-weird.go"), Line: 5, Column: 0}) {
			t.Fatalf("target[3] = %+v", got)
		}
	})

	t.Run("invalid line returns parse error", func(t *testing.T) {
		if _, err := parseLaunchArgs([]string{"--line", "0", "main.go"}, dir); err == nil {
			t.Fatal("expected error for --line 0")
		}
		if _, err := parseLaunchArgs([]string{"--column"}, dir); err == nil {
			t.Fatal("expected error for missing --column value")
		}
	})
}

func TestDesktopOnLaunchDataSingleInstanceHandoff(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("uses headless nsgotest.App.Launch single-instance handoff")
	}
	dir := t.TempDir()
	writeSearchFixture(t, dir, "first.go", "package demo\n\nfunc First() {}\n")
	writeSearchFixture(t, dir, "second.go", "package demo\n\n// line 3\nfunc Second() {}\n")
	secondPath := filepath.Join(dir, "second.go")

	var coord *desktopLaunchCoordinator
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		coord = newDesktopLaunchCoordinator(cx)
		coord.wire()
		return coord.startupView(cx)
	}, nsgotest.Size(1120, 760), nsgotest.Environment(core.Environment{OS: core.OSMacOS}))

	// Wait for initial workbench to be ready on Welcome screen.
	app.WaitFor("id:workbench", uiWait)
	app.WaitUntil(uiWait, func() bool { return coord.activeWorkbench() != nil })

	// 1. Hand off a project directory + file:line:col payload (simulating a second CLI launch).
	payload, err := parseCLILaunchData([]string{dir, filepath.Join(dir, "first.go") + ":3:6"})
	if err != nil {
		t.Fatalf("parseCLILaunchData: %v", err)
	}
	app.Launch(nsgotest.Launch{Data: payload})
	app.WaitFor("id:project-trust.accept", uiWait)
	app.Press("id:project-trust.accept")
	app.WaitFor("id:document-editor", uiWait)
	app.WaitUntil(uiWait, func() bool {
		wb := coord.activeWorkbench()
		if wb == nil {
			return false
		}
		b := wb.active.Get()
		return b != nil && filepath.Base(b.path.Get()) == "first.go" && b.caret.Get() == (editor.Position{Line: 2, Column: 5})
	})

	// 2. Hand off a second file inside the already-open project with --line/--column.
	secondPayload, err := parseCLILaunchData([]string{"--line", "4", "--column", "2", secondPath})
	if err != nil {
		t.Fatalf("parseCLILaunchData second: %v", err)
	}
	app.Launch(nsgotest.Launch{Data: secondPayload})
	app.WaitUntil(uiWait, func() bool {
		wb := coord.activeWorkbench()
		if wb == nil {
			return false
		}
		b := wb.active.Get()
		return b != nil && filepath.Base(b.path.Get()) == "second.go" && b.caret.Get() == (editor.Position{Line: 3, Column: 1})
	})
}
