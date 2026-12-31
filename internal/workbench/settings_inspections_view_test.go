package workbench

import (
	"os"
	"strconv"
	"testing"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestSettingsInspections(t *testing.T) {
	app := startWelcomeFixture(t, nil)
	const prefix = "id:settings.inspections."
	open := func() *nsgotest.Surface {
		s := openSettingsPage(t, app, "Inspections")
		s.WaitFor(prefix+"tree", uiWait)
		return s
	}
	close := func(s *nsgotest.Surface) {
		s.Press("id:settings.cancel")
		waitSettingsWindowClosed(app)
	}
	s := open()
	action := func(label string) {
		s.Press(prefix + "actions")
		s.Press("role:menuitem " + strconv.Quote(label))
	}
	searchTypo := func() {
		s.Clear(prefix + "search")
		s.Type(prefix+"search", "Typo")
		s.WaitFor(prefix+"rule.builtin:spelling", uiWait)
		s.Press(prefix + `tree >> role:treeitem Typo >> text:Typo`)
		s.WaitFor(prefix+"option.processCode", uiWait)
	}
	if !s.Find(prefix+"profile").Props.Disabled || s.Exists(prefix+"detailTitle") || s.Exists(prefix+"rule.builtin:spelling") {
		t.Fatal("initial profile availability, selection or expansion differs")
	}
	s.Press(prefix + "actions")
	for _, label := range []string{"Rename…", "Restore Defaults", "Copy to Project…"} {
		if !s.Find("role:menuitem " + strconv.Quote(label)).Props.Disabled {
			t.Fatalf("%s is enabled on the initial welcome-page profile", label)
		}
	}
	if s.Exists("role:menuitem Delete") || len(app.PopupMenu) != 0 {
		t.Fatal("default profile actions or menu host differ")
	}
	s.Key("Escape")
	searchTypo()
	if !s.Find(prefix+"option.processCode").Props.Checked || s.Find(prefix+"severity").Props.Disabled {
		t.Fatal("default proofreading controls differ")
	}
	s.Focus(prefix + "tree")
	s.Key("Space")
	if s.Find(prefix+"rule.builtin:spelling").Props.Checked || !s.Find(prefix+"option.processCode").Props.Disabled || !s.Find(prefix+"severity").Props.Disabled {
		t.Fatal("Space did not disable the selected inspection and its controls")
	}
	s.Key("Space")
	s.Press(prefix + "option.processCode")
	s.Press(prefix + "severity")
	s.Press(prefix + `severity.options >> role:option Error`)
	if s.Find(prefix+"option.processCode").Props.Checked || s.Find(prefix+"resetRule").Props.Disabled {
		t.Fatal("editing severity remounted or reset the inspection options")
	}
	if os.Getenv("NATIVEIDEA_INSPECTIONS_SCREENSHOTS") != "" {
		s.Screenshot("native-inspections-detail")
	}
	s.Press(prefix + "resetRule")
	if !s.Find(prefix+"option.processCode").Props.Checked || !s.Find(prefix+"resetRule").Props.Disabled {
		t.Fatal("rule reset did not restore its default options")
	}
	s.Press(prefix + "option.processComments")
	action("Duplicate…")
	s.WaitUntil(uiWait, func() bool {
		input := s.Find(prefix + "profileName")
		return input.Focused && input.Text == "Default copy" && input.Selection.End == len("Default copy")
	})
	s.Clear(prefix + "profileName")
	if !s.Find(prefix+"profileSave").Props.Disabled || !s.Find(prefix+"profileName").Props.Invalid {
		t.Fatal("empty profile name was accepted")
	}
	s.Type(prefix+"profileName", "Default")
	s.WaitFor(prefix+"profileNameError", uiWait)
	if !s.Find(prefix + "profileSave").Props.Disabled {
		t.Fatal("duplicate profile name was accepted")
	}
	s.Clear(prefix + "profileName")
	s.Type(prefix+"profileName", "Team")
	s.Press(prefix + "profileSave")
	s.WaitFor(prefix+`profile >> text:Team`, uiWait)
	if s.Find(prefix+"profile").Props.Disabled || s.Find(prefix+"option.processComments").Props.Checked {
		t.Fatal("copy lost the source overrides or did not enable profile switching")
	}
	action("Rename…")
	s.Clear(prefix + "profileName")
	s.Type(prefix+"profileName", "Strict")
	s.Press(prefix + "profileSave")
	s.WaitFor(prefix+`profile >> text:Strict`, uiWait)
	s.Press("id:settings.apply")
	if !s.Find("id:settings.apply").Props.Disabled {
		t.Fatal("Apply left a saved profile dirty")
	}
	action("Restore Defaults")
	if !s.Find(prefix + "option.processComments").Props.Checked {
		t.Fatal("profile restore did not reset overrides")
	}
	close(s)
	s = open()
	s.WaitFor(prefix+`profile >> text:Strict`, uiWait)
	searchTypo()
	if s.Find(prefix + "option.processComments").Props.Checked {
		t.Fatal("Cancel persisted the profile restore draft")
	}
	s.Press(prefix + "clearSearch")
	if s.Find(prefix+"search").Text != "" || !s.Find(prefix+"search").Focused {
		t.Fatal("clearing the search did not restore its input focus")
	}
	s.Press(prefix + "expandAll")
	s.Press(prefix + "collapseAll")
	s.WaitForGone(prefix+"rule.builtin:spelling", uiWait)
	searchTypo()
	s.Resize(900, 700)
	window := s.Find("id:settings.window").Bounds()
	for _, id := range []string{"profile", "treePane", "detailsPane", "severity"} {
		bounds := s.Find(prefix + id).Bounds()
		if bounds.Origin.X+bounds.Size.Width > window.Size.Width || bounds.Origin.Y+bounds.Size.Height > window.Size.Height {
			t.Fatalf("%s overflowed the minimum Settings window", id)
		}
	}
	s.Resize(1100, 760)
	s.WaitUntil(uiWait, func() bool {
		tree := s.Find(prefix + "treePane").Bounds()
		details := s.Find(prefix + "detailsPane").Bounds()
		return details.Origin.X >= tree.Origin.X+tree.Size.Width && details.Origin.Y == tree.Origin.Y
	})
	rule := s.Find(prefix + "ruleSplit").Bounds()
	description := s.Find(prefix + "descriptionPane").Bounds()
	ratio := description.Size.Height / rule.Size.Height
	if ratio < .43 || ratio > .47 {
		t.Fatalf("description split ratio = %v", ratio)
	}
	s.Drag("id:settings.inspections.ruleSplit-handle-0", core.Point{Y: 400})
	if height := s.Find(prefix + "optionsPane").Bounds().Size.Height; height < rule.Size.Height*.25-1 {
		t.Fatalf("description handle ignored the options minimum, height %v", height)
	}
	action("Delete")
	s.Press(prefix + "deleteCancel")
	s.WaitFor(prefix+`profile >> text:Strict`, uiWait)
	action("Delete")
	s.Press(prefix + "deleteConfirm")
	s.WaitFor(prefix+`profile >> text:Default`, uiWait)
	s.Press("id:settings.apply")
	close(s)
	s = open()
	if !s.Find(prefix + "profile").Props.Disabled {
		t.Fatal("deleted profile returned after reopening Settings")
	}
	close(s)
}

func TestSettingsInspectionsVisualReview(t *testing.T) {
	if nsgotest.Target() == "" {
		t.Skip("the reference-sized appearance review uses a native macOS window")
	}
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("zh-Hans")
		return newWorkbench(cx).view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-Hans"}), nsgotest.Size(982, 720), nsgotest.PendingAlerts())
	chooseActionByID(t, app, "appearance.dark")
	s := openSettingsPage(t, app, "检查")
	const prefix = "id:settings.inspections."
	s.Type(prefix+"search", "拼写错误")
	s.WaitFor(prefix+"rule.builtin:spelling", uiWait)
	s.Press(prefix + `tree >> role:treeitem "拼写错误" >> text:"拼写错误"`)
	s.WaitFor(prefix+"option.processCode", uiWait)
	s.Clear("id:settings.search")
	s.Type("id:settings.search", "Inspections")
	s.Screenshot("native-inspections-zh-dark-reference-size")
}

func TestSettingsInspectionDiagnostics(t *testing.T) {
	root := t.TempDir()
	const text = "A fixture without a language-server process.\n"
	writeSearchFixture(t, root, "note.txt", text)
	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) {
		w = value
		openTrustedFixture(t, w, root)
	})
	app.WaitFor("id:folder-entries >> text:note.txt", uiWait)
	app.DoublePress("id:folder-entries >> text:note.txt")
	app.WaitFor("id:document-editor", uiWait)
	app.Post(func() {
		items := []editor.Diagnostic{{Code: `"SA1000"`, Severity: editor.SeverityError, Message: "Fixture diagnostic",
			Range: editor.Range{Start: editor.Position{}, End: editor.Position{Column: 1}}}}
		w.inspectionSeenCodes.Set(noteInspectionCodes(nil, "gopls", items))
		w.project.Get().problems.reports.Set(map[string]goProblemFile{"note.txt": {text: text, items: items}})
	})
	app.Press("id:problems.toggle")
	const problem = `id:problems-tree >> role:treeitem "Fixture diagnostic"`
	app.WaitFor(problem, uiWait)
	const prefix = "id:settings.inspections."
	s := openSettingsPage(t, app, "Inspections")
	s.Type(prefix+"search", "Go SA1000")
	s.Press(prefix + `tree >> role:treeitem SA1000 >> nth=0 >> text:SA1000`)
	s.WaitFor(prefix+"severity", uiWait)
	s.Press(prefix + "severity")
	s.Press(prefix + `severity.options >> role:option "Warning"`)
	s.Press("id:settings.apply")
	app.Post(func() {
		items := w.editorProblems(w.active.Get())
		if len(items) != 1 || items[0].Severity != editor.SeverityWarning || items[0].Code != `"SA1000"` {
			t.Errorf("Apply did not re-grade the raw diagnostic: %#v", items)
		}
	})
	for _, level := range []struct {
		label    string
		severity editor.Severity
	}{
		{"Weak Warning", editor.SeverityInfo},
		{"Typo", editor.SeverityInfo},
		{"No highlighting", editor.SeverityHint},
		{"Warning", editor.SeverityWarning},
	} {
		s.Press(prefix + "severity")
		s.Press(prefix + "severity.options >> role:option " + strconv.Quote(level.label))
		s.Press("id:settings.apply")
		app.Post(func() {
			b := w.active.Get()
			items := w.editorProblems(b)
			if len(items) != 1 || items[0].Severity != level.severity {
				t.Errorf("%s did not re-grade the editor report: %#v", level.label, items)
			}
			w.cx.Run(func() {
				marks := w.inspectionTypoDecorations(w.cx, b)
				if level.label == "Typo" {
					if len(marks) != 1 || marks[0].Style.TextDecorationStyle != core.DecorationZigzag || marks[0].Style.TextDecorationColor != core.RGB(0x3d9950) ||
						marks[0].Style.TextDecorationThickness != core.Pt(diagnosticWavyThickness) || marks[0].Style.TextUnderlineOffset != core.Pt(diagnosticUnderlineOffset) {
						t.Error("Typo did not apply its green zigzag effect")
					}
				} else if len(marks) != 0 {
					t.Errorf("%s retained typo highlighting", level.label)
				}
				styles := w.documentEditorStyles(w.cx, b, 13, 20)
				if styles.DiagnosticInfo.TextDecorationStyle != core.DecorationZigzag || styles.DiagnosticInfo.TextDecorationThickness != core.Pt(diagnosticWavyThickness) || styles.DiagnosticInfo.TextUnderlineOffset != core.Pt(diagnosticUnderlineOffset) || styles.DiagnosticHint.TextDecoration != core.TextDecorationNone {
					t.Error("weak warning or no-highlighting style differs")
				}
			})
		})
		app.WaitUntil(uiWait, func() bool {
			style := app.SpanStyle("id:document-editor >> text:A fixture without")
			switch level.label {
			case "Weak Warning":
				return style.Decoration == core.TextDecorationUnderline && style.DecorationStyle == core.DecorationZigzag && style.DecorationColor == core.RGB(0xb8bcc4) &&
					style.DecorationThickness == diagnosticWavyThickness && style.UnderlineOffset == core.Pt(diagnosticUnderlineOffset)
			case "Typo":
				return style.Decoration == core.TextDecorationUnderline && style.DecorationStyle == core.DecorationZigzag && style.DecorationColor == core.RGB(0x3d9950) &&
					style.DecorationThickness == diagnosticWavyThickness && style.UnderlineOffset == core.Pt(diagnosticUnderlineOffset)
			default:
				return style.Decoration == 0
			}
		})
	}
	s.Press(prefix + "rule.lsp:gopls:SA1000 >> nth=0")
	s.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	app.WaitFor(problem, uiWait)
	app.WaitFor("id:problems-tree >> text:1 warning", uiWait)
	app.Post(func() { w.showSettingsPage(inspectionsSettingsPage + "#lsp:gopls:SA1000") })
	s = app.Surface("id:settings.window")
	s.WaitFor(prefix+"detailTitle", uiWait)
	s.WaitUntil(uiWait, func() bool { return s.Find(prefix+"detailTitle").Text == "SA1000" })
	if !s.Find(prefix + "rule.lsp:gopls:SA1000 >> nth=0").Props.Checked {
		t.Fatal("Cancel persisted a disabled inspection")
	}
	s.Press(prefix + "rule.lsp:gopls:SA1000 >> nth=0")
	s.Press("id:settings.apply")
	s.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	app.WaitForGone(problem, uiWait)
	s = openSettingsPage(t, app, "Inspections")
	s.Press(prefix + "profile")
	s.Press(prefix + `profile.options >> role:option "Project Default"`)
	s.Press("id:settings.apply")
	s.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	app.WaitFor(problem, uiWait)
	app.WaitFor("id:problems-tree >> text:1 error", uiWait)
	app.Post(func() {
		if got := w.project.Get().problems.reports.Get()["note.txt"].items[0]; got.Severity != editor.SeverityError || got.Code != `"SA1000"` {
			t.Error("inspection edits changed the received diagnostic")
		}
		style := w.documentEditorStyles(w.cx, w.active.Get(), 13, 20)
		if style.DiagnosticError.TextDecorationColor != core.RGB(0xf50000) || style.DiagnosticWarning.TextDecoration != core.TextDecorationNone || style.DiagnosticWarning.Background != core.RGB(0xfcf4d4) {
			t.Error("light editor error or warning effect differs")
		}
		const data = `<scheme name="Diagnostic effects"><attributes><option name="NATIVEIDEA_typo"><value><option name="EFFECT_COLOR" value="123456"/><option name="EFFECT_TYPE" value="1"/><option name="FONT_TYPE" value="3"/></value></option></attributes></scheme>`
		id, scheme, _, err := parseIdeaEditorScheme([]byte(data), "effects.icls")
		if err != nil {
			t.Error(err)
			return
		}
		w.customEditorColorSchemes.Set(map[string]importedEditorScheme{id: scheme})
		w.editorColorSchemeID.Set(id)
		typo := w.inspectionTextStyle(w.cx, "diagnosticTypo", "go")
		if typo.TextDecorationColor != core.RGB(0x123456) || typo.TextDecoration != core.TextDecorationUnderline || typo.TextDecorationStyle != core.DecorationSolid || typo.FontWeight != core.FontWeightBold || typo.FontStyle != core.FontStyleItalic {
			t.Errorf("imported diagnostic effect was ignored: %#v", typo)
		}
	})
}

func TestInspectionResponsiveLayout(t *testing.T) {
	opts := []nsgotest.Option{nsgotest.Size(520, 700)}
	if nsgotest.Target() == "" {
		opts = append(opts, welcomeTestEnvironment)
	}
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w := newWorkbench(cx)
		d := &settingsDialog{inspections: core.NewSignalFunc(cx, w.inspectionDraft(""), nil), inspectionFocus: core.NewSignal(cx, "")}
		return w.inspectionsSettingsView(cx, d)
	}, opts...)
	const prefix = "id:settings.inspections."
	app.Type(prefix+"search", "Typo")
	app.Press(prefix + "tree >> role:treeitem Typo >> text:Typo")
	app.WaitFor(prefix+"option.processComments", uiWait)
	app.WaitUntil(uiWait, func() bool {
		tree := app.Find(prefix + "treePane").Bounds()
		details := app.Find(prefix + "detailsPane").Bounds()
		return details.Origin.Y >= tree.Origin.Y+tree.Size.Height
	})
	app.Resize(800, 700)
	app.WaitUntil(uiWait, func() bool {
		tree := app.Find(prefix + "treePane").Bounds()
		details := app.Find(prefix + "detailsPane").Bounds()
		return details.Origin.X >= tree.Origin.X+tree.Size.Width && details.Origin.Y == tree.Origin.Y
	})
	app.Drag("id:settings.inspections.split-handle-0", core.Point{X: 300})
	split := app.Find(prefix + "split").Bounds()
	if width := app.Find(prefix + "detailsPane").Bounds().Size.Width; width < split.Size.Width*.35-1 {
		t.Fatalf("inspection handle ignored the details minimum, width %v", width)
	}
}
