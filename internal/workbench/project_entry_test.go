package workbench

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestProjectCreatesAndRenamesPreservingDraft(t *testing.T) {
	app, path, input := editorFixture(t)
	pkg := filepath.Dir(path)
	chooseActionByID(t, app, newDirectoryID)
	const name = "id:project-entry.name"
	app.WaitFor(name, uiWait)
	app.Type(name, "notes")
	app.Key("Enter")
	app.WaitFor("id:folder-entries >> text:notes", uiWait)
	app.WaitForGone(name, uiWait)
	app.Key("mod+n")
	app.WaitFor(name, uiWait)
	app.Type(name, "draft.txt")
	app.Key("Enter")
	app.WaitFor("role:tab draft.txt", uiWait)
	app.WaitUntil(uiWait, func() bool { return app.Find(input).Focused })
	app.Commit(input, "draft content")
	app.WaitFor("id:editor-text >> text:draft content", uiWait)
	app.RightClick("id:folder-entries >> text:draft.txt")
	chooseWorkbenchMenu(app, "Rename…")
	app.WaitFor(name, uiWait)
	app.Clear(name)
	app.Type(name, "renamed.txt")
	app.Key("Enter")
	app.WaitFor("role:tab renamed.txt", uiWait)
	app.WaitFor("id:editor-text >> text:draft content", uiWait)
	app.Key("mod+s")
	final := filepath.Join(pkg, "notes", "renamed.txt")
	app.WaitUntil(uiWait, func() bool {
		text, err := os.ReadFile(final)
		return err == nil && string(text) == "draft content\n"
	})
	if _, err := os.Stat(filepath.Join(pkg, "notes", "draft.txt")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("original path after rename: %v", err)
	}
	diskEquals(t, path, "\uFEFF原文😀\r\nend")
}

func TestProjectNewFileUsesEncodingAndEditorConfigBOM(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".editorconfig"), []byte("root = true\n[*.txt]\ncharset = utf-8-bom\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) {
		w = value
		openTrustedFixture(t, w, root)
	})
	app.WaitFor("id:folder-entries >> text:main.go", uiWait)
	app.Post(func() {
		if err := w.fileEncodingPreferences.Update(func(p fileEncodingPreferences) fileEncodingPreferences {
			p.UTF8BOM = "never"
			return p
		}); err != nil {
			panic(err)
		}
		w.project.Get().selected.Set(".")
		w.showProjectEntry(newFileID)
	})
	app.Settle()
	app.WaitFor("id:project-entry.name", uiWait)
	app.Type("id:project-entry.name", "created.txt")
	app.Key("Enter")
	app.WaitFor("role:tab created.txt", uiWait)
	diskEquals(t, filepath.Join(root, "created.txt"), "\xef\xbb\xbf")
	app.WaitFor("id:editor-encoding.status >> text:UTF-8 BOM", uiWait)
}

func TestProjectNewFileUsesFileAndCodeTemplate(t *testing.T) {
	root := t.TempDir()
	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) {
		w = value
		openTrustedFixture(t, w, root)
	})
	waitProjectOpen(t, app, w)
	app.Post(func() {
		w.project.Get().selected.Set(".")
		w.showProjectEntry(newFileID)
	})
	app.WaitFor("id:project-entry.template", uiWait)
	app.Press("id:project-entry.template")
	app.WaitFor("id:project-entry.template.options >> role:option Go File", uiWait)
	app.Press("id:project-entry.template.options >> role:option Go File")
	app.WaitFor("id:project-entry.template-kind", uiWait)
	app.Press("id:project-entry.template-kind")
	app.WaitFor("id:project-entry.template-kind.options >> role:option Test file", uiWait)
	app.Press("id:project-entry.template-kind.options >> role:option Test file")
	app.Type("id:project-entry.name", "widget")
	app.Key("Enter")
	app.WaitFor("role:tab widget.go", uiWait)
	content, err := os.ReadFile(filepath.Join(root, "widget.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(content), "import \"testing\"") || !strings.Contains(string(content), "func Testwidget(t *testing.T)") {
		t.Fatalf("generated template content = %q", content)
	}
}

func TestProjectMovesSelectedFileToTrash(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("the filesystem move stands in for the desktop Trash service")
	}
	app, path, _ := editorFixture(t)
	trash := filepath.Join(t.TempDir(), "note.txt")
	app.TrashFile = func(name string) (string, error) { return trash, os.Rename(name, trash) }
	app.RightClick("id:folder-entries >> text:note.txt")
	chooseWorkbenchMenu(app, "Move to Trash")
	waitAlert(t, app, "Move to Trash")
	app.WaitForGone("id:folder-entries >> text:note.txt", uiWait)
	app.WaitForGone("role:tab note.txt", uiWait)
	diskEquals(t, trash, "\uFEFF原文😀\r\nend")
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("trashed file remains at %s: %v", path, err)
	}
}
