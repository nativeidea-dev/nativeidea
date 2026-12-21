package workbench

import (
	"os/exec"
	"runtime"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/base/terminal"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestRound3EscapeReturnsFocusToEditorAcrossPopups(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "go.mod", "module example.com/focus\n\ngo 1.24\n")
	writeSearchFixture(t, root, "main.go", "package main\n\nfunc hello() {}\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1200, 760), nsgotest.PendingAlerts())

	app.WaitFor("id:folder-entries >> text:main.go", uiWait)
	app.DoublePress("id:folder-entries >> text:main.go")
	app.WaitFor("id:document-editor", uiWait)

	focusEditor := func() {
		app.Post(func() { w.focusActiveEditor() })
		app.WaitUntil(uiWait, func() bool {
			b := w.active.Get()
			return b != nil && b.editorFocus.Get()
		})
	}
	assertEditorFocused := func(label string) {
		t.Helper()
		app.WaitUntil(uiWait, func() bool {
			b := w.active.Get()
			return b != nil && b.editorFocus.Get() && w.openDialog.Get() == ""
		})
		app.Post(func() {
			b := w.active.Get()
			if b == nil || !b.editorFocus.Get() {
				t.Errorf("%s: active editor did not regain focus after Escape", label)
			}
		})
	}

	// 1. Editor Find bar (⌘F -> Esc -> editor focused)
	focusEditor()
	app.Key("meta+f")
	app.WaitFor("id:editor-find.find", uiWait)
	app.Key("Escape")
	app.WaitForGone("id:editor-find.find", uiWait)
	assertEditorFocused("Editor Find bar")

	// 2. Editor Replace bar (⌘R -> Esc -> editor focused)
	focusEditor()
	app.Key("meta+r")
	app.WaitFor("id:editor-find.replace", uiWait)
	app.Key("Escape")
	app.WaitForGone("id:editor-find.replace", uiWait)
	assertEditorFocused("Editor Replace bar")

	// 3. Find in Files (⇧⌘F -> Esc -> editor focused)
	focusEditor()
	app.Key("meta+shift+f")
	app.WaitFor("id:project-find", uiWait)
	app.Key("Escape")
	app.WaitForGone("id:project-find", uiWait)
	assertEditorFocused("Find in Files")

	// 4. Search Everywhere (⇧⇧ / showSearch -> Esc -> editor focused)
	focusEditor()
	app.Post(func() { w.runModifierAction("shift") })
	app.WaitFor("id:find-action", uiWait)
	app.Key("Escape")
	app.WaitForGone("id:find-action", uiWait)
	assertEditorFocused("Search Everywhere")

	// 5. Recent Files (⌘E -> Esc -> editor focused)
	focusEditor()
	app.Key("meta+e")
	app.WaitFor("id:find-action", uiWait)
	app.Key("Escape")
	app.WaitForGone("id:find-action", uiWait)
	assertEditorFocused("Recent Files")

	// 6. File Structure (⌘F12 -> Esc -> editor focused)
	focusEditor()
	app.Key("meta+f12")
	app.WaitFor("id:file-structure", uiWait)
	app.Key("Escape")
	app.WaitForGone("id:file-structure", uiWait)
	assertEditorFocused("File Structure")

	// 7. Project Structure (⌘; -> Esc -> editor focused)
	focusEditor()
	app.Key("meta+;")
	app.WaitFor("id:project-structure.dialog", uiWait)
	app.Key("Escape")
	app.WaitForGone("id:project-structure.dialog", uiWait)
	assertEditorFocused("Project Structure")

	// 8. Run Anything (^^ -> Esc -> editor focused)
	focusEditor()
	app.Post(func() { w.runModifierAction("ctrl") })
	app.WaitFor("id:run-anything", uiWait)
	app.Key("Escape")
	app.WaitForGone("id:run-anything", uiWait)
	assertEditorFocused("Run Anything")

	// 9. Gear menu -> Esc -> editor focused
	focusEditor()
	app.Press("id:appearance.menu")
	app.WaitFor("role:menu", uiWait)
	app.Key("Escape")
	app.WaitForGone("role:menu", uiWait)
	assertEditorFocused("Gear menu")

	// 10. Completion popup -> Esc -> editor focused
	focusEditor()
	app.Post(func() {
		b := w.active.Get()
		pos := b.caret.Get()
		b.completion.Set(&editorCompletion{
			position: pos,
			start:    pos,
			version:  b.version.Get(),
			items:    []editor.CompletionItem{{Label: "hello", InsertText: "hello"}},
		})
	})
	app.WaitFor("id:editor.completion", uiWait)
	app.Key("Escape")
	app.WaitForGone("id:editor.completion", uiWait)
	assertEditorFocused("Completion popup")

	// Verify typing immediately lands in the editor after all Escape dismissals!
	app.Post(func() {
		b := w.active.Get()
		b.ref.SetSelections([]editor.Selection{{Anchor: editor.Position{Line: 0, Column: 0}, Head: editor.Position{Line: 0, Column: 0}}})
	})
	app.Key("x")
	app.WaitUntil(uiWait, func() bool {
		return strings.HasPrefix(w.active.Get().text, "xpackage main")
	})
}

func TestRound3KeymapPresetsShortcutsAndNoDeadBindings(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "main.go", "package main\nfunc main() {}\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1200, 760), nsgotest.PendingAlerts())

	app.WaitFor("id:folder-entries >> text:main.go", uiWait)
	app.DoublePress("id:folder-entries >> text:main.go")
	app.WaitFor("id:document-editor", uiWait)

	// Verify core macOS shortcuts work directly from editor: ⌘F, ⌘R, ⌘E, ⌘;, ⌘\, ⇧⌘F, ⌘W
	app.Post(func() { w.focusActiveEditor() })
	app.WaitUntil(uiWait, func() bool { return w.active.Get().editorFocus.Get() })

	// ⌘\ splits right!
	app.Key("meta+\\")
	app.WaitUntil(uiWait, func() bool { return len(w.editorLayout.Get().groups()) == 2 })

	// ⌘W closes active split tab!
	app.Key("meta+w")
	app.WaitUntil(uiWait, func() bool { return len(w.editorLayout.Get().groups()) == 1 })

	// Verify Visual Studio macOS & ReSharper macOS presets have no unintentional inherited conflicts on key actions.
	for _, profile := range []string{
		keymapIntelliJMacOS, keymapIntelliJWindows,
		keymapVSCodeMacOS, keymapVSCodeWindows,
		keymapVisualStudioMacOS, keymapVisualStudioWindows,
		keymapReSharperMacOS, keymapReSharperWindows,
	} {
		macOS := strings.HasSuffix(profile, "macos")
		settings := map[string]string{keymapProfileSetting: profile}
		required := []string{findInFileID, findInFilesID, closeTabID, settingsActionID, goDeclarationID}
		if profile != keymapVSCodeMacOS && profile != keymapVSCodeWindows {
			required = append(required, projectStructureActionID)
		}
		for _, id := range required {
			a := w.actions.byID(id)
			keys := a.shortcuts(settings, macOS)
			if len(keys) == 0 {
				t.Errorf("profile %q action %q unexpectedly unbound", profile, id)
			}
		}
	}

	// Verify Visual Studio macOS preset no longer has debug.rerun shadowing refactor.rename on mod+r
	// and no longer has debug.toggleBreakpoint shadowing editor.splitRight on mod+\.
	vsMacSettings := map[string]string{keymapProfileSetting: keymapVisualStudioMacOS}
	if conflicts := w.actions.keymapConflicts(vsMacSettings, renameGoID, "meta+r", true); len(conflicts) != 0 {
		t.Errorf("Visual Studio macOS refactor.rename (meta+r) conflicts: %+v", conflicts)
	}
	if conflicts := w.actions.keymapConflicts(vsMacSettings, splitRightID, "meta+\\", true); len(conflicts) != 0 {
		t.Errorf("Visual Studio macOS editor.splitRight (meta+\\) conflicts: %+v", conflicts)
	}
}

func TestRound3TerminalShortcutIsolation(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("uses a POSIX shell")
	}
	shell, err := exec.LookPath("zsh")
	if err != nil {
		t.Skip("requires zsh")
	}
	root := t.TempDir()
	writeSearchFixture(t, root, "main.go", "package main\nfunc main() {}\n")
	startup := t.TempDir()
	writeSearchFixture(t, startup, ".zshrc", "PROMPT='term-iso> '\nRPROMPT=''\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.terminalPreferences.Update(func(p terminalPreferences) terminalPreferences {
			p.ShellPath = shell
			p.OverrideIDEShortcuts = true
			return p
		})
		w.terminalProjects.Set(map[string]terminalProjectPreferences{root: {Environment: "ZDOTDIR=" + startup}})
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1200, 760), nsgotest.PendingAlerts())

	app.WaitFor("id:folder-entries >> text:main.go", uiWait)
	app.DoublePress("id:folder-entries >> text:main.go")
	app.WaitFor("id:document-editor", uiWait)

	beforeEditor := ""
	app.Post(func() { beforeEditor = w.active.Get().text })

	app.Press("id:terminal.toggle")
	app.WaitFor("id:terminal-session-screen", uiWait)
	var term *terminal.Terminal
	app.Post(func() { term = w.project.Get().terminals.active.Get().terminal.Get() })
	app.WaitUntil(uiWait, func() bool { return term != nil && strings.Contains(term.Text(), "term-iso>") })

	// Type a command containing Vim normal-mode keys + Ctrl+H/Ctrl+K/etc. and verify terminal receives it & editor is untouched.
	for _, k := range []string{"e", "c", "h", "o", "space", "h", "j", "k", "l", "Enter"} {
		app.Key(k)
	}
	app.WaitUntil(uiWait, func() bool { return strings.Contains(term.Text(), "\nhjkl\n") })
	app.Post(func() {
		if got := w.active.Get().text; got != beforeEditor {
			t.Errorf("terminal input mutated editor text: got %q, want %q", got, beforeEditor)
		}
	})
}
