package workbench

import (
	"testing"

	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/resources"
)

func TestEditorFontLigaturesDisabledForAllFontFamilies(t *testing.T) {
	for _, name := range []string{"JetBrainsMono.ttf", "NativeIDEAMono.ttf"} {
		font, err := resources.Fonts.ReadFile("fonts/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if err := nsgotest.RegisterFont(font); err != nil {
			t.Fatal(err)
		}
	}

	root := t.TempDir()
	writeSearchFixture(t, root, "go.mod", "module example.com/ligatures\n\ngo 1.24\n")
	writeSearchFixture(t, root, "sample.go", "package main\n\nfunc check(t *struct{ PinnedTabName *string }) bool {\n\tif t.PinnedTabName != nil {\n\t\treturn true\n\t}\n\treturn false\n}\n")

	var wb *workbench
	app := startLocalProjectWithWorkbench(t, root, func(w *workbench) { wb = w }, nsgotest.Size(1100, 720))
	app.WaitFor("id:folder-entries >> text:sample.go", uiWait)
	app.DoublePress("id:folder-entries >> text:sample.go")
	app.WaitFor("id:editor-text >> text:PinnedTabName >> nth=0", uiWait)

	// Default: JetBrains Mono with Ligatures=false disables OpenType ligature features.
	if defaultEditorFontPreferences.Ligatures {
		t.Fatal("defaultEditorFontPreferences.Ligatures = true, want false")
	}
	checkNoLigatures := func(label string, features map[string]int) {
		t.Helper()
		for _, tag := range []string{"calt", "liga", "clig", "dlig"} {
			v, ok := features[tag]
			if !ok || v != 0 {
				t.Fatalf("%s: Font.Features[%q] = (%d, %v), want (0, true); full=%+v", label, tag, v, ok, features)
			}
		}
	}

	sel := "id:editor-text >> text:PinnedTabName >> nth=0"
	checkNoLigatures("default JetBrains Mono (Ligatures=false)", app.SpanStyle(sel).Font.Features)

	// Switch to a third-party ligature font (Fira Code) with Ligatures=false:
	// FontFeatures must still explicitly disable calt/liga/clig/dlig.
	app.Post(func() {
		_ = wb.editorFonts.Update(func(s editorFontSettings) editorFontSettings {
			s.Global.Family = "Fira Code"
			s.Global.Ligatures = false
			return s
		})
	})
	app.Settle()
	checkNoLigatures("Fira Code (Ligatures=false)", app.SpanStyle(sel).Font.Features)

	// Enable ligatures live: FontFeatures must clear so the font's ligatures apply.
	app.Post(func() {
		_ = wb.editorFonts.Update(func(s editorFontSettings) editorFontSettings {
			s.Global.Ligatures = true
			return s
		})
	})
	app.Settle()
	if feats := app.SpanStyle(sel).Font.Features; len(feats) != 0 {
		t.Fatalf("Fira Code (Ligatures=true): Font.Features = %+v, want empty", feats)
	}

	// Disable ligatures live again: calt/liga/clig/dlig must be disabled again.
	app.Post(func() {
		_ = wb.editorFonts.Update(func(s editorFontSettings) editorFontSettings {
			s.Global.Ligatures = false
			return s
		})
	})
	app.Settle()
	checkNoLigatures("Fira Code toggled back to Ligatures=false", app.SpanStyle(sel).Font.Features)
}
