package workbench

import (
	"testing"

	"github.com/nsgo-dev/nsgo/base/editor"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func TestStatusBreadcrumbChainUsesCurrentOutlineAndOmitsMatchingFileName(t *testing.T) {
	const source = "package p\n\nfunc File() {\n\t_ = 1\n}\n"
	outline := workspace.Outline("go", source)
	current := &fileOutline{path: "/project/file_types.go", language: "go", version: 4, symbols: outline.Symbols}
	chain := statusBreadcrumbChain(current, current.path, current.language, current.version, editor.Position{Line: 3, Column: 3})
	if len(chain) != 1 || chain[0].name != "File" || chain[0].kind != workspace.SymbolFunction {
		t.Fatalf("status breadcrumb chain = %#v, want function File", chain)
	}

	for _, test := range []struct {
		name     string
		path     string
		language string
		version  uint64
	}{
		{name: "path", path: "/project/other.go", language: "go", version: 4},
		{name: "language", path: current.path, language: "markdown", version: 4},
		{name: "version", path: current.path, language: "go", version: 5},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := statusBreadcrumbChain(current, test.path, test.language, test.version, editor.Position{Line: 3, Column: 3}); len(got) != 0 {
				t.Fatalf("stale outline produced status breadcrumbs: %#v", got)
			}
		})
	}

	mainOutline := workspace.Outline("go", "package main\n\nfunc main() {\n\t_ = 1\n}\n")
	main := &fileOutline{path: "/project/main.go", language: "go", version: 1, symbols: mainOutline.Symbols}
	if got := statusBreadcrumbChain(main, main.path, main.language, main.version, editor.Position{Line: 3, Column: 3}); len(got) != 0 {
		t.Fatalf("filename-matching top-level symbol was not omitted: %#v", got)
	}
}

func TestProjectBreadcrumbsFollowCaretSymbol(t *testing.T) {
	const source = "package p\n\nfunc File() {\n\t_ = 1\n}\n"
	app, w, _ := liveTemplateFileEditorFixture(t, "file_types.go", source)
	app.Post(func() {
		b := w.active.Get()
		position := editor.Position{Line: 3, Column: 3}
		b.ref.SetSelections([]editor.Selection{{Anchor: position, Head: position}})
	})
	const symbol = "id:breadcrumbs >> id:project-breadcrumb-symbol"
	app.WaitUntil(uiWait, func() bool { return app.Exists(symbol) && app.Find(symbol).Text == "File" })

	app.Post(func() {
		b := w.active.Get()
		b.ref.SetSelections([]editor.Selection{{}})
	})
	app.WaitForGone(symbol, uiWait)
}
