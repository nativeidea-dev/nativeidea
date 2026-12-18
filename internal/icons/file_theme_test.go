package icons

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"
)

func TestFileIconThemeMapping(t *testing.T) {
	source := `{
		"file":"fallback", "folder":"fallback", "folderExpanded":"expanded", "folderOpen":"opened",
		"fileNames":{"BUILD.TS":"named"}, "fileExtensions":{"ts":"single","test.ts":"compound"},
		"folderNames":{"lib":"named"}, "groups":[{"id":"tests","name":"Tests","enabled":false}],
		"overrides":{"file":"named","method":"pattern","symbol-method":"pattern"},
		"patterns":[
			{"pattern":"^spec/","path":true,"icon":"pattern","group":"tests"},
			{"pattern":"^src$","target":"folder","ignoreCase":true,"icon":"named","openIcon":"opened"}
		],
		"iconDefinitions":{
			"fallback":"icons/fallback.svg","expanded":"icons/expanded.svg","opened":"icons/opened.svg",
			"compound":"icons/compound.svg","single":{"light":"icons/single.svg","dark":"icons/dark.svg"},
			"named":"icons/named.svg","pattern":"icons/pattern.svg"
		}
	}`
	files := map[string]string{
		"package/plugin.toml": `name = "Package"
[[contributes.iconThemes]]
id = "test"
label = "Project files"
path = "config/mapping.json"`,
		"package/config/mapping.json": source,
	}
	for _, name := range []string{"fallback", "expanded", "opened", "compound", "single", "dark", "named", "pattern"} {
		files["package/icons/"+name+".svg"] = `<svg viewBox="0 0 16 16"><rect id="` + name + `" width="16" height="16"/></svg>`
	}
	themes, err := ParseFileIconThemePackage("package.oiplugin", fileIconThemeZIP(t, files))
	if err != nil {
		t.Fatal(err)
	}
	if len(themes) != 1 || themes[0].Name != "Project files" {
		t.Fatalf("manifest themes = %+v", themes)
	}

	// The persisted form must retain both the mappings and the sanitized assets.
	data, err := json.Marshal(themes[0])
	if err != nil {
		t.Fatal(err)
	}
	var saved FileIconTheme
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	resolver := saved.Resolve(t.Context(), "", "")
	if resolver == nil || len(resolver.assets) != 7 {
		t.Fatalf("could not resolve saved theme %q", saved.Name)
	}
	on := FileIconThemeOptions{Groups: map[string]bool{"tests": true}}
	for _, test := range []struct {
		name, path, icon string
		dark, grouped    bool
	}{
		{"build.ts", "spec/build.ts", "named", false, false},
		{"build.ts", "spec/build.ts", "pattern", false, true},
		{"thing.TEST.TS", "thing.TEST.TS", "compound", false, false},
		{"thing.ts", "thing.ts", "single", true, false},
		{"thing.ts", "thing.ts", "single", false, false},
		{"noext", "noext", "fallback", true, false},
	} {
		options := FileIconThemeOptions{}
		if test.grouped {
			options = on
		}
		expected := resolver.svg(test.icon, test.dark)
		if got := resolver.File(test.name, test.path, test.dark, options); expected == nil || got != expected {
			t.Errorf("File(%s, %s, dark=%v) did not resolve %q", test.name, test.path, test.dark, test.icon)
		}
	}
	if resolver.svg("single", true) == resolver.svg("single", false) {
		t.Error("explicit dark variant was not loaded")
	}
	for _, name := range []string{"file", "method", "symbol-method"} {
		uiHidden := FileIconThemeOptions{Toggles: map[string]bool{HideUIIconsOption: true}}
		symbolsHidden := FileIconThemeOptions{Toggles: map[string]bool{HidePSIIconsOption: true}}
		if got := resolver.override(name, false, uiHidden); (got == nil) != (name == "file") {
			t.Errorf("hideUiIcons incorrectly affected %q", name)
		}
		if got := resolver.override(name, false, symbolsHidden); (got == nil) != (name != "file") {
			t.Errorf("hidePsiIcons incorrectly affected %q", name)
		}
	}
	for _, test := range []struct {
		name, icon         string
		expanded, fileOpen bool
	}{
		{"LIB", "named", true, false},
		{"SRC", "named", true, false},
		{"SRC", "opened", false, true},
		{"other", "expanded", true, false},
		{"other", "opened", true, true},
		{"other", "fallback", false, false},
	} {
		options := FileIconThemeOptions{Toggles: map[string]bool{HollowFoldersOption: true}}
		expected := resolver.svg(test.icon, false)
		if got := resolver.Folder(test.name, "project/"+test.name, test.expanded, test.fileOpen, false, options); expected == nil || got != expected {
			t.Errorf("Folder(%s, expanded=%v, holdsOpen=%v) did not resolve %q", test.name, test.expanded, test.fileOpen, test.icon)
		}
	}
}

func TestFileIconThemeRejectsInvalidAssets(t *testing.T) {
	const goodMap = `{"iconDefinitions":{"file":"file.svg"},"file":"file"}`
	const goodSVG = `<svg viewBox="0 0 16 16"><rect width="16" height="16"/></svg>`
	for _, test := range []struct{ name, mapping, svg, extraPath, reason string }{
		{"traversal", goodMap, goodSVG, "../outside.svg", "invalid path"},
		{"missing file", `{"iconDefinitions":{"file":"missing.svg"}}`, goodSVG, "", "is missing"},
		{"invalid mapping", `{"iconDefinitions":{"file":"file.svg"},"file":"unavailable"}`, goodSVG, "", "unknown icon"},
		{"duplicate variants", `{"iconDefinitions":{"file":"file.svg"},"fileNames":{"Foo":"file","foo":"file"}}`, goodSVG, "", "duplicate case-insensitive"},
		{"duplicate keys", `{"iconDefinitions":{"file":"file.svg"},"file":"file","file":"file"}`, goodSVG, "", "duplicate"},
		{"unknown choice", `{"iconDefinitions":{"file":"file.svg"},"settings":[{"items":[{"option":"choice","choice":"unavailable"}]}]}`, goodSVG, "", "unknown icon choice"},
		{"unknown override", `{"iconDefinitions":{"file":"file.svg"},"overrides":{"chevron-right":"unavailable"}}`, goodSVG, "", "unknown icon"},
		{"unsupported setting", `{"iconDefinitions":{"file":"file.svg"},"settings":[{"items":[{"option":"unavailable"}]}]}`, goodSVG, "", "unsupported icon theme setting"},
		{"unsupported mask", goodMap, `<svg><mask/></svg>`, "", "unsupported SVG element"},
		{"oversize SVG", goodMap, goodSVG + strings.Repeat(" ", maxFileIconThemeSVGBytes), "", "exceeds"},
		{"script", goodMap, `<svg><script/></svg>`, "", "unsupported SVG element"},
		{"event handler", goodMap, `<svg onload="noop"/>`, "", "unsupported SVG attribute"},
		{"external paint", goodMap, `<svg><path fill="url(https://example.invalid/paint)"/></svg>`, "", "must be local"},
		{"external link", goodMap, `<svg><use href="https://example.invalid/icon.svg#name"/></svg>`, "", "must be local"},
		{"document type", goodMap, `<!DOCTYPE svg><svg/>`, "", "directives"},
		{"multiple roots", goodMap, goodSVG + goodSVG, "", "after its root"},
	} {
		t.Run(test.name, func(t *testing.T) {
			files := map[string]string{"theme.json": test.mapping, "file.svg": test.svg}
			if test.extraPath != "" {
				files[test.extraPath] = goodSVG
			}
			if _, err := ParseFileIconThemePackage("fixture.zip", fileIconThemeZIP(t, files)); err == nil || !strings.Contains(err.Error(), test.reason) {
				t.Fatalf("import error = %v, want %q", err, test.reason)
			}
		})
	}
	if _, err := ParseFileIconThemePackage("fixture.zip", fileIconThemeZIP(t, map[string]string{
		"theme.json": goodMap,
		"file.svg":   `<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink" viewBox="0 0 16 16"><defs><path id="p" d="M1 1h8v8z"/></defs><use xlink:href="#p"/></svg>`,
	})); err != nil {
		t.Fatalf("import rejected a local reference: %v", err)
	}
	themes, err := ParseFileIconThemePackage("fixture.zip", fileIconThemeZIP(t, map[string]string{
		"theme.json": goodMap,
		"file.svg":   `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><text x="2" y="12" fill="#3292be" font-weight="700">Lua</text></svg>`,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !themes[0].Resolve(t.Context(), "", "").File("test", "", false, FileIconThemeOptions{}).HasText() {
		t.Fatal("the sanitized SVG lost its text")
	}
}

func fileIconThemeZIP(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var data bytes.Buffer
	archive := zip.NewWriter(&data)
	for _, path := range slices.Sorted(maps.Keys(files)) {
		entry, err := archive.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write([]byte(files[path])); err != nil {
			t.Fatal(err)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}
