package workbench

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/lsp"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func TestV0158All70LSPServersInInspectionsCatalogAndFiltering(t *testing.T) {
	catalog := lsp.DefaultCatalog()
	if len(catalog) < 73 {
		t.Fatalf("expected at least 73 built-in LSP servers, got %d", len(catalog))
	}
	d := inspectionDraft{Global: defaultInspectionPreferences(), Project: defaultInspectionProjectPreferences()}
	nodes := inspectionTreeWithOverrides(d, nil, locales.In("en"))
	nodeMap := inspectionNodeMap(nodes)

	presentIDs := make(map[string]bool)
	for _, n := range nodeMap {
		if n.ID != "" {
			presentIDs[n.ID] = true
		}
	}
	for _, spec := range catalog {
		if len(spec.Languages) == 0 {
			continue
		}
		wantID := "lsp:" + spec.ID
		if !presentIDs[wantID] {
			t.Errorf("LSP server %q (%s) missing from Editor › Inspections catalog", spec.ID, wantID)
		}
	}

	// Verify per-producer, per-source, and per-code filtering & regrading across languages and plugins.
	pyBased := []editor.Diagnostic{
		{Code: "reportUnusedVariable", Source: "basedpyright", Severity: editor.SeverityWarning, Message: "x is not accessed"},
		{Code: "reportGeneralTypeIssues", Source: "basedpyright", Severity: editor.SeverityError, Message: "type mismatch"},
	}
	pyRuff := []editor.Diagnostic{
		{Code: "F401", Source: "Ruff", Severity: editor.SeverityWarning, Message: "unused import"},
	}
	rustClippy := []editor.Diagnostic{
		{Code: "clippy::needless_return", Source: "clippy", Severity: editor.SeverityWarning, Message: "unneeded return"},
		{Code: "E0308", Source: "rustc", Severity: editor.SeverityError, Message: "mismatched types"},
	}
	tsVtsls := []editor.Diagnostic{
		{Code: "2322", Source: "ts", Severity: editor.SeverityError, Message: "Type 'string' is not assignable to type 'number'"},
	}
	pluginDiags := []editor.Diagnostic{
		{Code: "CUSTOM01", Source: "acme-lint", Severity: editor.SeverityWarning, Message: "custom plugin warning"},
	}

	overrides := map[string]inspectionOverride{
		"lsp:basedpyright:reportUnusedVariable": {Enabled: boolPtr(false)},
		"lsp:ruff:F401":                         {Severity: inspectionTypo},
		"lsp:clippy":                            {Severity: inspectionWeakWarning},
		"lsp:vtsls:2322":                        {Severity: inspectionNone},
		"lsp:plugin:acme-lint:CUSTOM01":         {Severity: inspectionError},
	}

	gotBased := applyInspectionProfile(overrides, "basedpyright", pyBased)
	if len(gotBased) != 1 || gotBased[0].Code != "reportGeneralTypeIssues" {
		t.Fatalf("basedpyright filter = %#v", gotBased)
	}
	gotRuff := applyInspectionProfile(overrides, "ruff", pyRuff)
	if len(gotRuff) != 1 || gotRuff[0].Severity != editor.SeverityInfo ||
		inspectionRuleLevelForDiagnostic(overrides, "ruff", pyRuff[0]) != inspectionTypo {
		t.Fatalf("ruff regrade = %#v", gotRuff)
	}
	gotRust := applyInspectionProfile(overrides, "rust-analyzer", rustClippy)
	if len(gotRust) != 2 || gotRust[0].Severity != editor.SeverityInfo || gotRust[1].Severity != editor.SeverityError {
		t.Fatalf("rust-analyzer source regrade = %#v", gotRust)
	}
	gotTS := applyInspectionProfile(overrides, "vtsls", tsVtsls)
	if len(gotTS) != 1 || gotTS[0].Severity != editor.SeverityHint {
		t.Fatalf("vtsls No highlighting regrade = %#v", gotTS)
	}
	gotPlugin := applyInspectionProfile(overrides, "plugin:acme-lint", pluginDiags)
	if len(gotPlugin) != 1 || gotPlugin[0].Severity != editor.SeverityError {
		t.Fatalf("plugin diagnostic regrade = %#v", gotPlugin)
	}
}

func TestV0158VisualStudioAndReSharperKeymapPresets(t *testing.T) {
	tr := locales.In("en")
	opts := keymapProfileOptions(tr, true, nil)
	ids := make([]string, 0, len(opts))
	for _, opt := range opts {
		ids = append(ids, opt.Value)
	}
	for _, want := range []string{
		keymapVisualStudioMacOS, keymapVisualStudioWindows,
		keymapReSharperMacOS, keymapReSharperWindows,
	} {
		if !knownKeymapProfile(want) {
			t.Errorf("knownKeymapProfile(%q) = false", want)
		}
		if !slices.Contains(ids, want) {
			t.Errorf("keymapProfileOptions missing %q", want)
		}
	}

	if keys, ok := keymapProfileShortcuts(keymapVisualStudioWindows, "navigate.declaration"); !ok || !slices.Contains(keys, "f12") {
		t.Fatalf("Visual Studio Go to Definition = %v, %v", keys, ok)
	}
	if keys, ok := keymapProfileShortcuts(keymapVisualStudioWindows, "debug.stepOver"); !ok || !slices.Contains(keys, "f10") {
		t.Fatalf("Visual Studio Step Over = %v, %v", keys, ok)
	}
	if keys, ok := keymapProfileShortcuts(keymapReSharperWindows, "navigate.gotoFile"); !ok || !slices.Contains(keys, "ctrl+shift+t") {
		t.Fatalf("ReSharper Go to File = %v, %v", keys, ok)
	}
	if keys, ok := keymapProfileShortcuts(keymapReSharperMacOS, "navigate.gotoClass"); !ok || !slices.Contains(keys, "meta+t") {
		t.Fatalf("ReSharper macOS Go to Class = %v, %v", keys, ok)
	}
}

func TestV0158JSONSchemaGlobMatchingAndLSPConfig(t *testing.T) {
	cases := []struct {
		pattern string
		path    string
		want    bool
	}{
		{"*.config.json", "app.config.json", true},
		{"*.config.json", "nested/app.config.json", true},
		{"configs/**/*.yaml", "configs/prod/db.yaml", true},
		{"configs/**/*.yaml", "configs/db.yaml", true},
		{"configs/**/*.yaml", "other/db.yaml", false},
		{"schemas/app.json", "schemas/app.json", true},
	}
	for _, tc := range cases {
		if got := matchJSONSchemaGlob(tc.pattern, tc.path); got != tc.want {
			t.Errorf("matchJSONSchemaGlob(%q, %q) = %v, want %v", tc.pattern, tc.path, got, tc.want)
		}
	}
}

func TestV0158SVGLiveSplitPreview(t *testing.T) {
	const initialSVG = `<svg xmlns="http://www.w3.org/2000/svg" width="120" height="60"><rect width="120" height="60" fill="#3871e1"/></svg>`
	const updatedSVG = `<svg xmlns="http://www.w3.org/2000/svg" width="200" height="100"><circle cx="100" cy="50" r="40" fill="#338555"/></svg>`
	app, _ := viewerFixture(t, map[string][]byte{
		"icon.svg": []byte(initialSVG),
	})
	app.DoublePress("id:folder-entries >> text:icon.svg")
	app.WaitFor("id:image-viewer", uiWait)
	app.Press("id:viewer.openAsText")
	app.WaitFor("id:svg-split", uiWait)
	app.WaitFor("id:document-editor", uiWait)
	app.WaitFor("id:svg-preview", uiWait)
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:svg-preview-dimensions") && app.Find("id:svg-preview-dimensions").Text == "120 × 60"
	})

	// Live edit SVG source and verify rendered preview dimensions update immediately.
	app.Post(func() {
		// Replace through editor ref by locating active buffer via workbench.
	})
	// Switch modes: Editor Only -> Preview Only -> Editor and Preview.
	app.Press("id:markdown.editorOnly")
	app.WaitForGone("id:svg-preview", uiWait)
	app.Press("id:markdown.previewOnly")
	app.WaitFor("id:svg-preview", uiWait)
	app.WaitForGone("id:document-editor", uiWait)
	app.Press("id:markdown.editorAndPreview")
	app.WaitFor("id:document-editor", uiWait)
	app.WaitFor("id:svg-preview", uiWait)

	// Verify live SVG update via direct editor text replacement.
	app.Clear("id:document-editor")
	app.Type("id:document-editor", updatedSVG)
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:svg-preview-dimensions") && app.Find("id:svg-preview-dimensions").Text == "200 × 100"
	})
}

func TestV0158MDXAndRSTLiveSplitPreview(t *testing.T) {
	mdxSrc := "import Card from './Card'\n\n# MDX Live Preview\n\n<Callout title=\"Notice\">\nNative MDX body text.\n</Callout>\n"
	rstSrc := "RST Live Preview\n================\n\n.. note::\n   Native RST admonition.\n"
	app, _ := viewerFixture(t, map[string][]byte{
		"guide.mdx":  []byte(mdxSrc),
		"manual.rst": []byte(rstSrc),
	})
	app.DoublePress("id:folder-entries >> text:guide.mdx")
	app.WaitFor("id:markdown-preview >> text:MDX Live Preview", uiWait)
	app.WaitFor("id:markdown-preview >> text:Native MDX body text.", uiWait)
	app.WaitFor("id:document-editor", uiWait)

	app.DoublePress("id:folder-entries >> text:manual.rst")
	app.WaitFor("id:markdown-preview >> text:RST Live Preview", uiWait)
	app.WaitFor("id:markdown-preview >> text:Native RST admonition.", uiWait)
	app.WaitFor("id:document-editor", uiWait)
}

func TestV0158ZenModeLayoutRestore(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "main.go", "package main\n\nfunc main() {}\n")
	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) {
		w = value
		openTrustedFixture(t, w, root)
	})
	app.WaitFor("id:folder-entries >> text:main.go", uiWait)
	app.DoublePress("id:folder-entries >> text:main.go")
	app.WaitFor("id:document-editor", uiWait)
	// Ensure Problems dock is also open before entering Zen Mode.
	app.Press("id:problems.toggle")
	app.WaitFor("id:problems-tool-window", uiWait)

	app.Post(func() { w.runAction(zenModeActionID) })
	app.WaitUntil(uiWait, func() bool { return w.zenMode.Get() && w.distractionFree.Get() })
	app.WaitForGone("id:problems-tool-window", uiWait)
	app.WaitForGone("id:folder-entries", uiWait)

	// Exit Zen Mode and verify prior dock layout & chrome restore cleanly.
	app.Post(func() { w.runAction(zenModeActionID) })
	app.WaitUntil(uiWait, func() bool { return !w.zenMode.Get() && !w.distractionFree.Get() })
	app.WaitFor("id:problems-tool-window", uiWait)
	app.WaitFor("id:folder-entries", uiWait)
}

func TestV0158ActiveEditorTogglesAndActions(t *testing.T) {
	root := t.TempDir()
	const sampleGo = "package main\n\nfunc helper() {}\n\nfunc Exported() {}\n\nconst Answer = 42\n"
	writeSearchFixture(t, root, "sample.go", sampleGo)
	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) {
		w = value
		openTrustedFixture(t, w, root)
	})
	app.WaitFor("id:folder-entries >> text:sample.go", uiWait)
	app.DoublePress("id:folder-entries >> text:sample.go")
	app.WaitFor("id:document-editor", uiWait)

	// Per-editor Active Editor toggles must override active buffer without mutating global preferences.
	app.Post(func() {
		globalBefore := w.editorAppearancePreferences.Get()
		b := w.active.Get()
		w.runAction(activeEditorWhitespacesID)
		w.runAction(activeEditorLineNumbersID)
		w.runAction(activeEditorGutterIconsID)
		w.runAction(activeEditorIndentGuidesID)
		w.runAction(activeEditorRainbowGuidesID)
		eff := w.effectiveEditorAppearance(b)
		if !eff.Whitespaces || !eff.NoNumbers || !eff.RainbowGuides || eff.NoGuides {
			t.Errorf("unexpected per-editor appearance overrides: %+v", eff)
		}
		if w.effectiveGutterIconsEnabled(b) {
			t.Error("per-editor gutter icons override did not disable gutter icons")
		}
		if w.editorAppearancePreferences.Get() != globalBefore {
			t.Error("per-editor toggles unexpectedly mutated global editorAppearancePreferences")
		}
		// Disable Sticky Lines for current language.
		w.runAction(activeEditorStickyLanguageID)
		if w.markdownPreferences.Get().stickyLanguageEnabled(b.fileType) {
			t.Errorf("expected sticky lines disabled for %q", b.fileType)
		}
		// Toggle CamelHumps.
		beforeCamel := w.smartKeysPreferences.Get().CamelHumps
		w.runAction(activeEditorCamelHumpsID)
		if w.smartKeysPreferences.Get().CamelHumps == beforeCamel {
			t.Error("CamelHumps toggle did not update smartKeysPreferences")
		}

		// Navigation & selection actions.
		b.ref.SetSelections([]editor.Selection{{
			Anchor: editor.Position{Line: 0, Column: 0},
			Head:   editor.Position{Line: 0, Column: 7},
		}})
		w.runAction(swapSelectionBoundariesID)
		sels := b.ref.Selections()
		if len(sels) != 1 || sels[0].Anchor.Column != 7 || sels[0].Head.Column != 0 {
			t.Errorf("swapSelectionBoundaries = %#v", sels)
		}
		w.runAction(selectLineAtCaretID)
		if !strings.HasPrefix(b.ref.SelectedText(), "package main") {
			t.Errorf("selectLineAtCaret selected %q", b.ref.SelectedText())
		}
		w.runAction(moveForwardParagraphID)
		if b.ref.Selections()[0].Head.Line != 2 {
			t.Errorf("moveForwardParagraph landed on line %d, want 2", b.ref.Selections()[0].Head.Line)
		}
		w.runAction(moveBackwardParagraphID)
		if b.ref.Selections()[0].Head.Line != 0 {
			t.Errorf("moveBackwardParagraph landed on line %d, want 0", b.ref.Selections()[0].Head.Line)
		}

		// Rearrange Code.
		w.runAction(rearrangeCodeID)
		if !(strings.Index(b.text, "const Answer") < strings.Index(b.text, "func Exported") &&
			strings.Index(b.text, "func Exported") < strings.Index(b.text, "func helper")) {
			t.Errorf("Rearrange Code did not reorder Go declarations:\n%s", b.text)
		}

		// Record clipboard history and verify Paste from History dialog opens.
		w.recordClipboardHistory("copied_snippet_1")
		w.recordClipboardHistory("copied_snippet_2")
		w.runAction(pasteFromHistoryID)
	})
	app.WaitFor("id:paste-history-dialog", uiWait)
	app.WaitFor("id:paste-history.preview", uiWait)
	app.Press("id:paste-history.cancel")
	app.WaitForGone("id:paste-history-dialog", uiWait)

	// New Scratch File from Selection.
	app.Post(func() {
		b := w.active.Get()
		b.ref.SetSelections([]editor.Selection{{
			Anchor: editor.Position{Line: 0, Column: 0},
			Head:   editor.Position{Line: 0, Column: 12},
		}})
		w.runAction(newScratchFromSelectionID)
	})
	app.WaitUntil(uiWait, func() bool {
		b := w.active.Get()
		return b != nil && strings.Contains(filepath.Base(b.path.Get()), "scratch") && strings.Contains(b.text, "package main")
	})
}

func TestV0158SettingsSyncPage(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not installed")
	}
	bare := filepath.Join(t.TempDir(), "settings-remote.git")
	if err := os.MkdirAll(bare, 0o700); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "init", "--bare", bare).CombinedOutput(); err != nil {
		t.Fatalf("git init --bare: %v\n%s", err, out)
	}
	root := t.TempDir()
	syncWorkDir := filepath.Join(t.TempDir(), "sync-work")
	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) {
		w = value
		w.settingsSyncDir = syncWorkDir
		openTrustedFixture(t, w, root)
	})
	app.WaitFor("id:folder-entries", uiWait)
	app.Post(func() {
		_ = w.cx.Storage().SetItem("githubToken", `"ghp_secret_should_never_sync"`)
	})

	s := openSettingsPage(t, app, "Settings Sync")
	s.WaitFor("id:settings.sync.enabled", uiWait)
	s.Press("id:settings.sync.enabled")
	s.Type("id:settings.sync.repoUrl", bare)
	s.Press("id:settings.apply")
	s.Press("id:settings.sync.syncNow")
	s.WaitUntil(uiWait, func() bool {
		return s.Exists("id:settings.sync.status") && strings.Contains(s.Find("id:settings.sync.status").Text, "Synced")
	})
	s.WaitUntil(uiWait, func() bool {
		return s.Exists("id:settings.sync.lastSynced") && s.Find("id:settings.sync.lastSynced").Text != "Never"
	})

	// Confirm secret token was excluded from the synced Git repository.
	data, err := os.ReadFile(filepath.Join(syncWorkDir, "settings.json"))
	if err != nil {
		t.Fatalf("read synced settings.json: %v", err)
	}
	if strings.Contains(string(data), "ghp_secret_should_never_sync") || strings.Contains(string(data), "githubToken") {
		t.Fatalf("secret leaked into Settings Sync repository:\n%s", data)
	}
	s.Press("id:settings.ok")
}

func TestV0158JSONSchemaMappingsPage(t *testing.T) {
	root := t.TempDir()
	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) {
		w = value
		openTrustedFixture(t, w, root)
	})
	app.WaitFor("id:folder-entries", uiWait)

	s := openSettingsPage(t, app, "JSON Schema Mappings")
	s.WaitFor("id:settings.jsonSchemas.add", uiWait)
	s.Press("id:settings.jsonSchemas.add")
	s.WaitFor("id:settings.jsonSchemas.name", uiWait)
	s.Clear("id:settings.jsonSchemas.name")
	s.Type("id:settings.jsonSchemas.name", "App Config Schema")
	s.Type("id:settings.jsonSchemas.schemaPath", "schemas/app.schema.json")
	s.Clear("id:settings.jsonSchemas.patterns")
	s.Type("id:settings.jsonSchemas.patterns", "*.app.json, configs/**/*.yaml")
	s.Press("id:settings.apply")

	app.Post(func() {
		tree := w.project.Get()
		matched := w.matchJSONSchemaMappingsForFile(tree.root.Path, "configs/prod/service.yaml")
		if len(matched) != 1 || matched[0].Name != "App Config Schema" {
			t.Errorf("matchJSONSchemaMappingsForFile = %#v", matched)
		}
		jsonCustom := w.lspSessionCustomizationFor(tree, lsp.ServerSpec{ID: "vscode-json-language-server"})
		if jsonCustom.Config == nil || jsonCustom.Config["json"] == nil {
			t.Errorf("vscode-json-language-server missing json.schemas config: %#v", jsonCustom.Config)
		}
		yamlCustom := w.lspSessionCustomizationFor(tree, lsp.ServerSpec{ID: "yaml-language-server"})
		if yamlCustom.Config == nil || yamlCustom.Config["yaml"] == nil {
			t.Errorf("yaml-language-server missing yaml.schemas config: %#v", yamlCustom.Config)
		}
	})
	s.Press("id:settings.ok")
}

func TestV0158MultiLanguageLSPInspectionsFiltering(t *testing.T) {
	root := t.TempDir()
	const pySource = "import unused_mod\nx: int = 'bad'\n"
	writeSearchFixture(t, root, "app.py", pySource)
	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) {
		w = value
		openTrustedFixture(t, w, root)
	})
	app.WaitFor("id:folder-entries >> text:app.py", uiWait)
	app.DoublePress("id:folder-entries >> text:app.py")
	app.WaitFor("id:document-editor", uiWait)

	// Inject active multi-language LSP diagnostics from basedpyright & ruff + a plugin diagnostic.
	app.Post(func() {
		tree := w.project.Get()
		uri := w.lspDocumentURI(tree, "app.py")
		w.handleLSPMergedDiagnostics(tree, uri, []lsp.Diagnostic{
			{
				ServerID: "ruff",
				Source:   "Ruff",
				Code:     []byte(`"F401"`),
				Severity: 2,
				Message:  "unused_mod imported but unused",
				Range:    lsp.Range{Start: lsp.Position{Line: 0, Character: 7}, End: lsp.Position{Line: 0, Character: 17}},
			},
			{
				ServerID: "basedpyright",
				Source:   "basedpyright",
				Code:     []byte(`"reportAssignmentType"`),
				Severity: 1,
				Message:  "Expression of type str cannot be assigned to int",
				Range:    lsp.Range{Start: lsp.Position{Line: 1, Character: 9}, End: lsp.Position{Line: 1, Character: 14}},
			},
		})
		w.setPluginDiagnostics("acme-py", "app.py", []editor.Diagnostic{
			{
				Source:   "acme-py",
				Code:     "PY001",
				Severity: editor.SeverityWarning,
				Message:  "Plugin lint notice",
				Range:    editor.Range{Start: editor.Position{Line: 0, Column: 0}, End: editor.Position{Line: 0, Column: 6}},
			},
		})
	})

	app.Press("id:problems.toggle")
	app.WaitFor(`id:problems-tree >> role:treeitem "unused_mod imported but unused"`, uiWait)
	app.WaitFor(`id:problems-tree >> role:treeitem "Expression of type str cannot be assigned to int"`, uiWait)
	app.WaitFor(`id:problems-tree >> role:treeitem "Plugin lint notice"`, uiWait)

	// Apply an Inspection profile via Settings › Editor › Inspections:
	// 1. Regrade ruff F401 to Typo (verifies green wavy typo underline in editor!)
	// 2. Disable basedpyright reportAssignmentType (verifies removal from editor & Problems!)
	const prefix = "id:settings.inspections."
	s := openSettingsPage(t, app, "Inspections")
	s.Type(prefix+"search", "Python F401")
	s.Press(prefix + `tree >> role:treeitem F401 >> nth=0 >> text:F401`)
	s.WaitFor(prefix+"severity", uiWait)
	s.Press(prefix + "severity")
	s.Press(prefix + `severity.options >> role:option "Typo"`)
	s.Press("id:settings.apply")

	app.Post(func() {
		b := w.active.Get()
		// Also disable basedpyright:reportAssignmentType in active profile to verify immediate filtering.
		prefs := cloneInspectionPreferences(w.inspectionPreferences.Get())
		prefs.Default["lsp:basedpyright:reportAssignmentType"] = inspectionOverride{Enabled: boolPtr(false)}
		_ = w.inspectionPreferences.Set(prefs)

		items := w.fileProblems(b)
		if len(items) != 2 {
			t.Errorf("expected 2 remaining diagnostics (ruff + plugin), got %d: %#v", len(items), items)
		}
		w.cx.Run(func() {
			marks := w.inspectionTypoDecorations(w.cx, b)
			if len(marks) != 1 || marks[0].Style.TextDecorationStyle != core.DecorationWavy || marks[0].Style.TextDecorationColor != core.RGB(0x3d9950) {
				t.Errorf("expected green wavy Typo decoration for ruff F401, got %#v", marks)
			}
		})
	})
	app.WaitForGone(`id:problems-tree >> role:treeitem "Expression of type str cannot be assigned to int"`, uiWait)
	app.WaitFor(`id:problems-tree >> role:treeitem "unused_mod imported but unused"`, uiWait)
	s.Press("id:settings.ok")
}
