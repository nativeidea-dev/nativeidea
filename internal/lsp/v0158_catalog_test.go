package lsp

import (
	"slices"
	"testing"

	"github.com/nativeidea-dev/nativeidea/internal/filetypes"
	"github.com/nativeidea-dev/nativeidea/internal/livetemplates"
	"github.com/nativeidea-dev/nativeidea/internal/toolchain"
)

func TestV0158CatalogEntriesOdinPHPantomAndFileTypes(t *testing.T) {
	catalog := DefaultCatalog()
	findServer := func(id string) (ServerSpec, bool) {
		for _, s := range catalog {
			if s.ID == id {
				return s, true
			}
		}
		return ServerSpec{}, false
	}

	// Odin: ols ServerSpec + ToolSpec + .odin filetype.
	ols, ok := findServer("ols")
	if !ok {
		t.Fatal("missing ols ServerSpec in DefaultCatalog")
	}
	if !slices.Contains(ols.Languages, "odin") || ols.Command != "ols" || ols.ToolID != "ols" {
		t.Fatalf("unexpected ols ServerSpec: %+v", ols)
	}
	if _, ok := toolchain.LookupSpec("ols"); !ok {
		t.Fatal("missing ols ToolSpec in toolchain.BuiltinSpecs")
	}

	// PHPantom: phpantom ServerSpec + ToolSpec alongside intelephense & phpactor.
	phpantom, ok := findServer("phpantom")
	if !ok {
		t.Fatal("missing phpantom ServerSpec in DefaultCatalog")
	}
	if !slices.Contains(phpantom.Languages, "php") || phpantom.ToolID != "phpantom" {
		t.Fatalf("unexpected phpantom ServerSpec: %+v", phpantom)
	}
	if _, ok := toolchain.LookupSpec("phpantom"); !ok {
		t.Fatal("missing phpantom ToolSpec in toolchain.BuiltinSpecs")
	}

	// CSharpier + GDB ToolSpecs.
	if _, ok := toolchain.LookupSpec("csharpier"); !ok {
		t.Fatal("missing csharpier ToolSpec in toolchain.BuiltinSpecs")
	}
	if _, ok := toolchain.LookupSpec("gdb"); !ok {
		t.Fatal("missing gdb ToolSpec in toolchain.BuiltinSpecs")
	}

	// File types detection.
	var ft filetypes.Settings
	cases := map[string]string{
		"main.odin":             "odin",
		"welcome.blade.php":     "blade",
		"index.html.twig":       "twig",
		"Index.cshtml":          "razor",
		"Module.vb":             "vb",
		"App.entitlements":      "xml",
		"PrivacyInfo.xcprivacy": "xml",
		"Localizable.xcstrings": "json",
		"Release.xcconfig":      "ini",
		"MyGame.uproject":       "json",
	}
	for filename, want := range cases {
		if got := ft.Detect(filename, ""); got != want {
			t.Errorf("filetypes.Detect(%q) = %q, want %q", filename, got, want)
		}
	}

	// C/C++ live templates group.
	builtins := livetemplates.BuiltinTemplates()
	hasCppMain := false
	hasCppGTest := false
	for _, tpl := range builtins {
		if tpl.Group == "C / C++" && tpl.Abbrev == "main" {
			hasCppMain = true
		}
		if tpl.Group == "C / C++" && tpl.Abbrev == "gtest" {
			hasCppGTest = true
		}
	}
	if !hasCppMain || !hasCppGTest {
		t.Fatalf("missing C / C++ live templates (main=%v, gtest=%v)", hasCppMain, hasCppGTest)
	}
}
