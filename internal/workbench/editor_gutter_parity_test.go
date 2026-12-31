package workbench

import (
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestEditorGutterBackgroundParityBuiltInThemes(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "go.mod", "module example.org/gutter-parity\n\ngo 1.24\n")
	writeSearchFixture(t, root, "Sample.java", "package demo;\n\npublic class Sample {\n    int value() { return 42; }\n}\n")

	var wb *workbench
	app := startLocalProjectWithWorkbench(t, root, func(w *workbench) { wb = w })
	app.DoublePress("id:folder-entries >> text:Sample.java")
	app.WaitFor("id:document-editor >> text:public class Sample", uiWait)

	cases := []struct {
		name        string
		setting     appearanceSetting
		wantSurface core.Color
		wantDivider core.Color
	}{
		{"Islands Light", islandsLight, core.RGB(0xffffff), core.RGB(0xebecf0)},
		{"Islands Dark", islandsDark, core.RGB(0x191a1c), core.RGB(0x26282c)},
		{"High Contrast", highContrast, core.RGB(0x000000), core.RGB(0x555861)},
		{"Solarized Light", solarizedLight, core.RGB(0xfdf6e3), core.RGB(0xe3dcc7)},
		{"Solarized Dark", solarizedDark, core.RGB(0x002b36), core.RGB(0x0d3f4d)},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app.Post(func() { wb.setAppearance(tc.setting) })
			app.WaitUntil(uiWait, func() bool {
				return app.Find("id:editor-gutter").Style.Background == tc.wantSurface &&
					app.Find("id:editor-gutter-divider").Style.Background == tc.wantDivider
			})
			gutter := app.Find("id:editor-gutter")
			island := app.Find("id:editor-island")
			divider := app.Find("id:editor-gutter-divider")
			if gutter.Style.Background != island.Style.Background {
				t.Fatalf("%s: gutter background %#08x != island background %#08x",
					tc.name, uint32(gutter.Style.Background), uint32(island.Style.Background))
			}
			// Regression guard for #148: never use an inset box shadow on the tall
			// scrollable gutter view (CoreAnimation overflows shadowPath tiles and
			// fills the entire gutter with editorGutterBorder on files > ~300 lines).
			var gutterShadowCount int
			var gutterStyleBg core.Color
			app.Post(func() {
				styles := wb.documentEditorStyles(wb.cx, wb.active.Get(), 13, 20)
				gutterShadowCount = len(styles.Gutter.Shadows)
				gutterStyleBg = styles.Gutter.Background
			})
			app.Settle()
			if gutterShadowCount != 0 {
				t.Fatalf("%s: documentEditorStyles.Gutter must not use BoxShadow/ui.Inner (got %d shadows)",
					tc.name, gutterShadowCount)
			}
			if gutterStyleBg != tc.wantSurface {
				t.Fatalf("%s: documentEditorStyles.Gutter.Background = %#08x, want %#08x",
					tc.name, uint32(gutterStyleBg), uint32(tc.wantSurface))
			}
			if divider.Style.Background != tc.wantDivider {
				t.Fatalf("%s: gutter divider background = %#08x, want %#08x",
					tc.name, uint32(divider.Style.Background), uint32(tc.wantDivider))
			}
		})
	}
}

func TestEditorGutterBackgroundICLSAndCustomUITheme(t *testing.T) {
	t.Run("icls_distinct_gutter_and_canvas_round_trip", func(t *testing.T) {
		const xmlSrc = `<?xml version="1.0" encoding="UTF-8"?>
<scheme name="TwoToneCustom" version="142" parent_scheme="Darcula">
  <colors>
    <option name="GUTTER_BACKGROUND" value="2b2d30" />
    <option name="CARET_COLOR" value="ffcc00" />
  </colors>
  <attributes>
    <option name="TEXT">
      <value>
        <option name="FOREGROUND" value="bcbec4" />
        <option name="BACKGROUND" value="1e1f22" />
      </value>
    </option>
  </attributes>
</scheme>`
		_, parsed, _, err := parseIdeaEditorScheme([]byte(xmlSrc), "fallback")
		if err != nil {
			t.Fatal(err)
		}
		if got := parsed.Colors["editorSurface"]; got != core.RGB(0x1e1f22) {
			t.Fatalf("TEXT.BACKGROUND -> editorSurface = %#08x, want #1e1f22", uint32(got))
		}
		if got := parsed.Colors["editorGutterBackground"]; got != core.RGB(0x2b2d30) {
			t.Fatalf("GUTTER_BACKGROUND -> editorGutterBackground = %#08x, want #2b2d30", uint32(got))
		}

		exported, err := exportIdeaEditorScheme(parsed)
		if err != nil {
			t.Fatal(err)
		}
		xmlOut := string(exported)
		if !strings.Contains(xmlOut, `name="GUTTER_BACKGROUND" value="2b2d30"`) {
			t.Fatalf("exported XML missing GUTTER_BACKGROUND:\n%s", xmlOut)
		}
		if !strings.Contains(xmlOut, `name="BACKGROUND" value="1e1f22"`) {
			t.Fatalf("exported XML missing TEXT BACKGROUND:\n%s", xmlOut)
		}
		_, reparsed, _, err := parseIdeaEditorScheme(exported, "fallback")
		if err != nil {
			t.Fatal(err)
		}
		if reparsed.Colors["editorSurface"] != core.RGB(0x1e1f22) || reparsed.Colors["editorGutterBackground"] != core.RGB(0x2b2d30) {
			t.Fatalf("round-trip lost distinct colors: surface=%#08x gutter=%#08x",
				uint32(reparsed.Colors["editorSurface"]), uint32(reparsed.Colors["editorGutterBackground"]))
		}
	})

	t.Run("icls_gutter_only_does_not_overwrite_editor_canvas", func(t *testing.T) {
		const xmlSrc = `<scheme name="GutterOnly" parent_scheme="Darcula">
  <colors><option name="GUTTER_BACKGROUND" value="2b2d30" /></colors>
</scheme>`
		_, parsed, _, err := parseIdeaEditorScheme([]byte(xmlSrc), "fallback")
		if err != nil {
			t.Fatal(err)
		}
		if _, leaked := parsed.Colors["editorSurface"]; leaked {
			t.Fatalf("GUTTER_BACKGROUND leaked into editorSurface: %#08x", uint32(parsed.Colors["editorSurface"]))
		}
		if got := parsed.Colors["editorGutterBackground"]; got != core.RGB(0x2b2d30) {
			t.Fatalf("editorGutterBackground = %#08x, want #2b2d30", uint32(got))
		}
	})

	t.Run("mounted_editor_respects_icls_and_custom_ui_theme", func(t *testing.T) {
		root := t.TempDir()
		writeSearchFixture(t, root, "go.mod", "module example.org/custom-gutter\n\ngo 1.24\n")
		writeSearchFixture(t, root, "Sample.java", "package demo;\n\npublic class Sample {}\n")

		var wb *workbench
		app := startLocalProjectWithWorkbench(t, root, func(w *workbench) { wb = w })
		app.DoublePress("id:folder-entries >> text:Sample.java")
		app.WaitFor("id:document-editor >> text:public class Sample", uiWait)

		// 1. Custom .icls with TEXT.BACKGROUND only -> gutter matches canvas seamlessly.
		idCanvasOnly, schemeCanvasOnly, _, err := parseIdeaEditorScheme([]byte(`<scheme name="CanvasOnly" parent_scheme="Darcula">
  <attributes><option name="TEXT"><value><option name="FOREGROUND" value="bcbec4"/><option name="BACKGROUND" value="1e1f22"/></value></option></attributes>
</scheme>`), "CanvasOnly")
		if err != nil {
			t.Fatal(err)
		}
		// 2. Custom .icls with distinct GUTTER_BACKGROUND -> explicit override respected.
		idExplicitGutter, schemeExplicitGutter, _, err := parseIdeaEditorScheme([]byte(`<scheme name="ExplicitGutter" parent_scheme="Darcula">
  <colors><option name="GUTTER_BACKGROUND" value="2b2d30"/></colors>
  <attributes><option name="TEXT"><value><option name="FOREGROUND" value="bcbec4"/><option name="BACKGROUND" value="1e1f22"/></value></option></attributes>
</scheme>`), "ExplicitGutter")
		if err != nil {
			t.Fatal(err)
		}
		// 3. Custom .icls with language-scoped JAVA_TEXT background and no GUTTER_BACKGROUND -> gutter follows JAVA_TEXT background.
		idJavaScoped, schemeJavaScoped, _, err := parseIdeaEditorScheme([]byte(`<scheme name="JavaScoped" parent_scheme="Darcula">
  <attributes><option name="JAVA_TEXT"><value><option name="FOREGROUND" value="bcbec4"/><option name="BACKGROUND" value="141820"/></value></option></attributes>
</scheme>`), "JavaScoped")
		if err != nil {
			t.Fatal(err)
		}

		app.Post(func() {
			_ = wb.customEditorColorSchemes.Set(map[string]importedEditorScheme{
				idCanvasOnly:     schemeCanvasOnly,
				idExplicitGutter: schemeExplicitGutter,
				idJavaScoped:     schemeJavaScoped,
			})
			_ = wb.editorColorSchemeID.Set(idCanvasOnly)
		})
		app.WaitUntil(uiWait, func() bool {
			return app.Find("id:document-editor").Style.Background == core.RGB(0x1e1f22) &&
				app.Find("id:editor-gutter").Style.Background == core.RGB(0x1e1f22)
		})

		app.Post(func() { _ = wb.editorColorSchemeID.Set(idExplicitGutter) })
		app.WaitUntil(uiWait, func() bool {
			return app.Find("id:document-editor").Style.Background == core.RGB(0x1e1f22) &&
				app.Find("id:editor-gutter").Style.Background == core.RGB(0x2b2d30)
		})

		app.Post(func() { _ = wb.editorColorSchemeID.Set(idJavaScoped) })
		app.WaitUntil(uiWait, func() bool {
			return app.Find("id:document-editor").Style.Background == core.RGB(0x141820) &&
				app.Find("id:editor-gutter").Style.Background == core.RGB(0x141820)
		})

		// 4. Custom .theme.json UI theme where Panel.background (#2b2d30) != Editor.background (#1e1f22):
		// With default editor color scheme, both canvas and gutter use Editor.background (#1e1f22).
		uiThemeData := []byte(`{
  "name": "Custom Panel vs Editor",
  "dark": true,
  "ui": {
    "Panel.background": "#2b2d30",
    "ToolWindow.background": "#2b2d30",
    "Editor.background": "#1e1f22"
  }
}`)
		parsedUI, _, err := parseIdeaUITheme(uiThemeData, "Custom")
		if err != nil {
			t.Fatal(err)
		}
		uiID := ideaUIThemeID(uiThemeData)
		app.Post(func() {
			_ = wb.editorColorSchemeID.Set(defaultEditorSchemeID)
			_ = wb.editorColorScheme.Set(followSystem)
			_ = wb.customUIThemes.Set(map[string]importedIdeaUITheme{uiID: parsedUI})
			_ = wb.appearance.Set(islandsDark)
			_ = wb.uiThemeID.Set(uiID)
		})
		app.WaitUntil(uiWait, func() bool {
			return app.Find("id:document-editor").Style.Background == core.RGB(0x1e1f22) &&
				app.Find("id:editor-gutter").Style.Background == core.RGB(0x1e1f22)
		})
	})
}

func TestEditorSplitGutterParityAndFocusCaretRow(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "go.mod", "module example.org/split-gutter\n\ngo 1.24\n")
	writeSearchFixture(t, root, "main.go", "package main\n\nfunc main() {\n\tprintln(\"hi\")\n}\n")

	var wb *workbench
	app := startLocalProjectWithWorkbench(t, root, func(w *workbench) { wb = w })
	app.Post(func() { wb.setAppearance(islandsDark) })
	app.DoublePress("id:folder-entries >> text:main.go")
	app.WaitFor("id:document-editor >> text:package main", uiWait)

	app.Post(func() { wb.splitTab(wb.active.Get(), base.Horizontal, false) })
	app.WaitFor("id:editor-gutter >> nth=1", uiWait)

	for i, sel := range []string{"id:editor-gutter >> nth=0", "id:editor-gutter >> nth=1"} {
		g := app.Find(sel)
		if g.Style.Background != core.RGB(0x191a1c) {
			t.Fatalf("split pane %d gutter background = %#08x, want #191a1c", i, uint32(g.Style.Background))
		}
	}
	for i, sel := range []string{"id:editor-gutter-divider >> nth=0", "id:editor-gutter-divider >> nth=1"} {
		d := app.Find(sel)
		if d.Style.Background != core.RGB(0x26282c) {
			t.Fatalf("split pane %d gutter divider = %#08x, want #26282c", i, uint32(d.Style.Background))
		}
	}
	// Verify diff styles keep gutter transparent so diff views inherit canvas background seamlessly.
	var diffGutterBg core.Color
	app.Post(func() {
		diffGutterBg = wb.gitDiffStyles(wb.cx)().Gutter.Background
	})
	app.Settle()
	if diffGutterBg != 0 && diffGutterBg != core.Transparent {
		t.Fatalf("gitDiffStyles.Gutter.Background = %#08x, want transparent/unset", uint32(diffGutterBg))
	}
}

func twoToneTestICLS(t *testing.T) (string, importedEditorScheme) {
	t.Helper()
	const xmlSrc = `<scheme name="TwoToneAux" parent_scheme="Darcula">
  <colors><option name="GUTTER_BACKGROUND" value="2b2d30"/></colors>
  <attributes><option name="TEXT"><value><option name="FOREGROUND" value="bcbec4"/><option name="BACKGROUND" value="1e1f22"/></value></option></attributes>
</scheme>`
	id, scheme, _, err := parseIdeaEditorScheme([]byte(xmlSrc), "TwoToneAux")
	if err != nil {
		t.Fatal(err)
	}
	return id, scheme
}

func TestEditorStickyLinesGutterBackgroundParity(t *testing.T) {
	root := t.TempDir()
	source := "package main\n\nfunc work(flag bool) {\n\tif flag {\n" +
		strings.Repeat("\t\tprintln(\"fixture\")\n", 90) + "\t}\n}\n"
	writeSearchFixture(t, root, "main.go", source)

	var wb *workbench
	app := startLocalProjectWithWorkbench(t, root, func(w *workbench) { wb = w })
	app.Post(func() { wb.setAppearance(islandsDark) })
	app.DoublePress("id:folder-entries >> text:main.go")
	app.WaitFor("id:document-editor", uiWait)
	app.Press("id:goto-line.status")
	app.Clear("id:goto-line.coordinates")
	app.Type("id:goto-line.coordinates", "65")
	app.Submit("id:goto-line.coordinates")
	app.WaitFor("id:editor-sticky-lines", uiWait)
	app.WaitFor("id:editor-sticky-gutter >> nth=0", uiWait)
	app.WaitFor("id:editor-sticky-gutter >> nth=1", uiWait)

	// Built-in Islands Dark: sticky lines canvas and sticky gutter cells match 1:1.
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:editor-sticky-lines").Style.Background == core.RGB(0x191a1c) &&
			app.Find("id:editor-sticky-gutter >> nth=0").Style.Background == core.RGB(0x191a1c) &&
			app.Find("id:editor-sticky-gutter >> nth=1").Style.Background == core.RGB(0x191a1c)
	})

	// Built-in Islands Light: sticky lines canvas and sticky gutter cells match 1:1.
	app.Post(func() { wb.setAppearance(islandsLight) })
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:editor-sticky-lines").Style.Background == core.RGB(0xffffff) &&
			app.Find("id:editor-sticky-gutter >> nth=0").Style.Background == core.RGB(0xffffff) &&
			app.Find("id:editor-sticky-gutter >> nth=1").Style.Background == core.RGB(0xffffff)
	})

	// Custom two-tone .icls: sticky lines canvas uses TEXT.BACKGROUND and gutter cells use GUTTER_BACKGROUND.
	id, scheme := twoToneTestICLS(t)
	app.Post(func() {
		_ = wb.customEditorColorSchemes.Set(map[string]importedEditorScheme{id: scheme})
		_ = wb.editorColorSchemeID.Set(id)
	})
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:editor-sticky-lines").Style.Background == core.RGB(0x1e1f22) &&
			app.Find("id:editor-sticky-gutter >> nth=0").Style.Background == core.RGB(0x2b2d30) &&
			app.Find("id:editor-sticky-gutter >> nth=1").Style.Background == core.RGB(0x2b2d30)
	})
}

func TestEditorCompareGutterBackgroundParity(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("the selected file fixture uses the headless picker")
	}
	app, wb, _, other := comparisonFixture(t)
	app.PickFiles = func(nsgotest.FilePick) []core.File { return []core.File{{Path: other}} }
	app.Press("id:folder-entries >> text:note.txt")
	app.Key("mod+d")
	app.WaitFor("id:comparison.editor.left", uiWait)
	app.WaitFor("id:comparison.editor.right", uiWait)
	app.WaitFor("id:comparison.gutter.left", uiWait)
	app.WaitFor("id:comparison.gutter.right", uiWait)

	// Built-in Islands Dark: both compare panes and gutters match 1:1.
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:comparison.editor.left").Style.Background == core.RGB(0x191a1c) &&
			app.Find("id:comparison.gutter.left").Style.Background == core.RGB(0x191a1c) &&
			app.Find("id:comparison.editor.right").Style.Background == core.RGB(0x191a1c) &&
			app.Find("id:comparison.gutter.right").Style.Background == core.RGB(0x191a1c)
	})

	// Custom two-tone .icls: compare canvases use TEXT.BACKGROUND and gutters use GUTTER_BACKGROUND.
	id, scheme := twoToneTestICLS(t)
	app.Post(func() {
		_ = wb.customEditorColorSchemes.Set(map[string]importedEditorScheme{id: scheme})
		_ = wb.editorColorSchemeID.Set(id)
	})
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:comparison.editor.left").Style.Background == core.RGB(0x1e1f22) &&
			app.Find("id:comparison.gutter.left").Style.Background == core.RGB(0x2b2d30) &&
			app.Find("id:comparison.editor.right").Style.Background == core.RGB(0x1e1f22) &&
			app.Find("id:comparison.gutter.right").Style.Background == core.RGB(0x2b2d30)
	})
}

func TestGitMergeThreeWayGutterBackgroundParity(t *testing.T) {
	root := gitMergeConnectorFixture(t)
	var wb *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		wb = newWorkbench(cx)
		wb.appearance.Set(islandsDark)
		openTrustedFixture(t, wb, root)
		return wb.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Locale: "en", Idiom: core.IdiomDesktop}), nsgotest.Size(1200, 760))

	app.WaitFor("id:git.head", uiWait)
	app.ChooseMenu("Git", "Resolve Conflicts…")
	app.WaitFor("id:git-conflicts.files >> text:merge_long.txt", uiWait)
	app.Press("id:git-conflicts.merge")
	app.WaitFor("id:git-merge.yours.gutter", uiWait)
	app.WaitFor("id:git-merge.result.gutter", uiWait)
	app.WaitFor("id:git-merge.theirs.gutter", uiWait)
	app.WaitFor("id:git-merge.result.resolve-gutter", uiWait)

	// Built-in Islands Dark: all three merge canvases, gutters, and resolve gutter match 1:1.
	app.WaitUntil(uiWait, func() bool {
		want := core.RGB(0x191a1c)
		return app.Find("id:git-merge.yours").Style.Background == want &&
			app.Find("id:git-merge.yours.gutter").Style.Background == want &&
			app.Find("id:git-merge.result").Style.Background == want &&
			app.Find("id:git-merge.result.gutter").Style.Background == want &&
			app.Find("id:git-merge.result.resolve-gutter").Style.Background == want &&
			app.Find("id:git-merge.theirs").Style.Background == want &&
			app.Find("id:git-merge.theirs.gutter").Style.Background == want
	})

	// Custom two-tone .icls: merge canvases use TEXT.BACKGROUND and all gutters use GUTTER_BACKGROUND.
	id, scheme := twoToneTestICLS(t)
	app.Post(func() {
		_ = wb.customEditorColorSchemes.Set(map[string]importedEditorScheme{id: scheme})
		_ = wb.editorColorSchemeID.Set(id)
	})
	app.WaitUntil(uiWait, func() bool {
		wantCanvas := core.RGB(0x1e1f22)
		wantGutter := core.RGB(0x2b2d30)
		return app.Find("id:git-merge.yours").Style.Background == wantCanvas &&
			app.Find("id:git-merge.yours.gutter").Style.Background == wantGutter &&
			app.Find("id:git-merge.result").Style.Background == wantCanvas &&
			app.Find("id:git-merge.result.gutter").Style.Background == wantGutter &&
			app.Find("id:git-merge.result.resolve-gutter").Style.Background == wantGutter &&
			app.Find("id:git-merge.theirs").Style.Background == wantCanvas &&
			app.Find("id:git-merge.theirs.gutter").Style.Background == wantGutter
	})
}
