package workbench

import (
	"context"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/spelling"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func TestSpellingSyntaxRegions(t *testing.T) {
	service := spelling.NewService()
	for _, test := range []struct {
		language, source string
		words            []string
	}{
		{"go", "package main\r\n// Recieve\r\nvar mesage = \"welcomme\"\r\nvar raw = \x60\\wrng\r\ntext\x60\nfunc render() { println(mesage) }", []string{"Recieve", "mesage", "welcomme", "wrng"}},
		{"markdown", "Recieve \x60mesage\x60\n~~~go\n\x60\x60\x60\n~~~\nwelcomme \x60\x60wrng\x60\x60\n", []string{"Recieve", "welcomme", "wrng"}},
		{"markdown", "before\n\x60\x60\x60\nmesage\n\x60\x60\x60\nRecieve \x60unfinished\n", []string{"Recieve"}},
		{"python", "# Recieve\ndef mesage():\n    return 'welcomme'\nmesage()\n", []string{"Recieve", "mesage", "welcomme"}},
		{"javascript", "// Recieve\nfunction mesage() { return 'welcomme' }\nmesage()\n", []string{"Recieve", "mesage", "welcomme"}},
		{"django-html", "前置😀\n{# Recieve #}\n{{ user.name|default(\"welcomme\") }}\n", []string{"Recieve", "welcomme"}},
		{"helm-template", "前置😀\n{{- /* Recieve */ -}}\n{{ printf \"welcomme\" .Values.name }}\n", []string{"Recieve", "welcomme"}},
		{"gotmpl", "前置😀\n{{/* Recieve */}}\n{{ printf \"welcomme\" .Name }}\n", []string{"Recieve", "welcomme"}},
		{"freemarker", "前置😀\n<#-- Recieve -->\n<#assign label = \"welcomme\">\n<p title=\"${label} styll\">${label}</p>\n", []string{"Recieve", "welcomme", "styll"}},
		{"freemarker", "前置😀\n<#assign mesage = \"welcomme\"><#macro rendr person><#list people as userr>${userr}</#list></#macro>\n", []string{"mesage", "welcomme", "rendr", "userr"}},
		{"jsp", "前置😀\n<%-- Recieve --%>\n<% // Recieve\nString label = \"welcomme\"; %><p title=\"${label} styll\">${label}</p>\n", []string{"Recieve", "Recieve", "welcomme", "styll"}},
		{"jsp", "前置😀\n<% String mesage = \"welcomme\"; out.println(mesage); %>\n", []string{"mesage", "welcomme"}},
		{"jsp", "<%! String mesage = \"welcomme\"; %><%= \"welcomme\" %>", []string{"mesage", "welcomme", "welcomme"}},
		{"slint", "前置😀\n// Recieve\nexport component Demo { text: \"welcomme\"; }\n", []string{"Recieve", "welcomme"}},
		{"slint", "前置😀\nexport component Demo { in property <string> mesage; callback clicked(mesage: int); function render(mesage: string) -> string { return mesage; } }", []string{"mesage", "mesage", "mesage"}},
		{"yaml", "message: welcomme\n# Recieve\n", []string{"welcomme", "Recieve"}},
		{"text", "中文😀 mesage\n", []string{"mesage"}},
	} {
		t.Run(test.language+test.source[:min(8, len(test.source))], func(t *testing.T) {
			regions := spellingRegions(context.Background(), test.language, test.source)
			typos, err := service.Check(context.Background(), test.source, regions, spelling.Scope{Code: true, Literals: true, Comments: true}, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			var words []string
			for _, typo := range typos {
				if typo.Start < 0 || typo.End > len(test.source) || test.source[typo.Start:typo.End] != typo.Word {
					t.Fatalf("invalid source offsets %#v", typo)
				}
				words = append(words, typo.Word)
			}
			if !slices.Equal(words, test.words) {
				t.Fatalf("words = %v, want %v (regions %#v)", words, test.words, regions)
			}
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := spellingRegions(ctx, "go", "package main\nvar mesage = \"welcomme\"\n"); len(got) != 0 {
		t.Fatalf("canceled scan returned %v", got)
	}
}

func TestSpellingTemplateDialectBoundaries(t *testing.T) {
	for _, test := range []struct {
		language string
		source   string
		words    []string
	}{
		{"freemarker", "[#ftl]\n[#-- Recieve --]\n[#assign label = \"welcomme > wrldd\"]\n[=label!\"welcomme\"]\n", []string{"Recieve", "welcomme", "wrldd", "welcomme"}},
		{"freemarker", "[#assign mesage = \"welcomme\"][#macro rendr person][/#macro]", []string{"mesage", "welcomme", "rendr"}},
		{"freemarker", "<#if price gt 1>welcomme</#if> <#-- Recieve -->\n", []string{"Recieve"}},
		{"jsp", "<%-- Recieve --%><% String value = \"welcomme\"; %><p title=\"welcomme\">${fn:join(items, \"welcomme\")}</p>", []string{"Recieve", "welcomme", "welcomme", "welcomme"}},
		{"slint", "/* Recieve */\ncomponent Demo { text: \"welcomme\\\" styll texxt\"; }\n", []string{"Recieve", "welcomme", "styll", "texxt"}},
	} {
		t.Run(test.language+test.source[:min(6, len(test.source))], func(t *testing.T) {
			regions := spellingRegions(context.Background(), test.language, test.source)
			service := spelling.NewService()
			typos, err := service.Check(context.Background(), test.source, regions, spelling.Scope{Code: true, Literals: true, Comments: true}, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			words := make([]string, len(typos))
			for i, typo := range typos {
				words[i] = typo.Word
				if typo.Start < 0 || typo.End > len(test.source) || test.source[typo.Start:typo.End] != typo.Word {
					t.Fatalf("invalid source offsets %#v", typo)
				}
			}
			if !slices.Equal(words, test.words) {
				t.Fatalf("words = %v, want %v (regions %#v)", words, test.words, regions)
			}
		})
	}
}

func TestSpellingLocalGoRename(t *testing.T) {
	for _, test := range []struct {
		source string
		edits  int
	}{
		{"package p\nfunc render() { mesage := 1; println(mesage); func() { mesage := 2; println(mesage) }(); println(mesage) }", 3},
		{"package p\nfunc render(mesage string) { println(mesage) }", 2},
		{"package p\nvar mesage = 1\nfunc render() { println(mesage) }", 0},
		{"package p\nfunc render() { mesage := 1; func() { message := 2; println(message, mesage) }() }", 0},
		{"package p\nfunc render() { mesage := 1; println(message, mesage) }", 0},
		{"package p\nfunc render() { mesage := ", 0},
	} {
		start := strings.Index(test.source, "mesage")
		typo := spelling.Typo{Start: start, End: start + 6, Word: "mesage", Kind: spelling.Name, NameStart: start, NameEnd: start + 6}
		edits := localGoSpellingEdits(context.Background(), test.source, typo, "message")
		if len(edits) != test.edits {
			t.Errorf("local rename %q returned %d edits, want %d", test.source, len(edits), test.edits)
		}
	}
}

func spellingEditorFixture(t *testing.T, seed func(*workbench, string)) (*nsgotest.App, *workbench, string) {
	t.Helper()
	root := t.TempDir()
	root, _ = filepath.EvalSymlinks(root)
	writeSearchFixture(t, root, "note.txt", "中文😀 Recieve the mesage.\n")
	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) {
		w = value
		if seed != nil {
			seed(w, root)
		}
		openTrustedFixture(t, w, root)
	})
	app.WaitFor("id:folder-entries >> text:note.txt", uiWait)
	app.DoublePress("id:folder-entries >> text:note.txt")
	app.WaitFor("id:document-editor", uiWait)
	app.Advance(250 * time.Millisecond)
	app.WaitUntil(uiWait, func() bool { return len(w.active.Get().spelling.Get().typos) == 2 })
	return app, w, root
}

func spellingCaret(app *nsgotest.App, w *workbench, word string) {
	app.Post(func() {
		b := w.active.Get()
		position := editor.Position(workspace.IndexText(b.text).Position(strings.Index(b.text, word) + 1))
		b.ref.SetSelections([]editor.Selection{{Anchor: position, Head: position}})
		b.ref.Focus()
	})
	app.Settle()
}

func TestEditorSpellingCorrectionAndDictionaries(t *testing.T) {
	app, w, root := spellingEditorFixture(t, nil)
	app.WaitUntil(uiWait, func() bool {
		style := app.SpanStyle("id:document-editor >> text:Recieve")
		return style.DecorationStyle == core.DecorationZigzag && style.DecorationColor == core.RGB(0x3d9950)
	})
	app.Post(func() {
		diagnostics := w.spellingDiagnostics(w.active.Get())
		if len(diagnostics) != 2 || diagnostics[0].Range.Start.Column != 5 || diagnostics[0].Message != "Typo: In word 'Recieve'" {
			t.Errorf("spelling diagnostics or UTF-16 offsets differ: %#v", diagnostics)
		}
	})
	spellingCaret(app, w, "Recieve")
	app.Key("alt+enter")
	app.WaitFor("id:workbench-menu >> role:menuitem \"Typo: Change to…\"", uiWait)
	app.Press("id:workbench-menu >> role:menuitem \"Typo: Change to…\"")
	app.WaitFor("id:workbench-menu >> role:menuitem Receive", uiWait)
	app.Press("id:workbench-menu >> role:menuitem Receive")
	app.WaitFor("id:editor-text >> text:中文😀 Receive the mesage.", uiWait)
	diskEquals(t, filepath.Join(root, "note.txt"), "中文😀 Recieve the mesage.\n")
	app.Key("mod+z")
	app.WaitFor("id:editor-text >> text:中文😀 Recieve the mesage.", uiWait)
	app.Advance(time.Second)
	app.WaitUntil(uiWait, func() bool { return len(w.active.Get().spelling.Get().typos) == 2 })
	spellingCaret(app, w, "mesage")
	app.Key("alt+enter")
	app.WaitFor("id:workbench-menu >> role:menuitem \"Save 'mesage' to dictionary\"", uiWait)
	app.Key("Right")
	app.WaitFor("id:workbench-menu.submenu", uiWait)
	app.Press("id:workbench-menu.submenu >> role:menuitem \"Save to application-level dictionary\"")
	app.WaitUntil(uiWait, func() bool { return len(w.active.Get().spelling.Get().typos) == 1 })
	app.Post(func() {
		if !slices.Equal(w.spellingWords.Get(), []string{"mesage"}) || len(w.spellingProjectWords.Get()[root]) != 0 {
			t.Error("application quick fix wrote to the wrong dictionary")
		}
	})
	s := openSettingsPage(t, app, "Spelling")
	s.Press("id:settings.spelling.application")
	s.Press("id:settings.spelling.words.row.0")
	s.Press("id:settings.spelling.words.remove")
	s.Press("id:settings.apply")
	app.WaitUntil(uiWait, func() bool { return len(w.active.Get().spelling.Get().typos) == 2 })
	s.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	app.Post(func() { w.active.Get().disk.ReadOnly = true })
	spellingCaret(app, w, "mesage")
	app.Key("alt+enter")
	app.WaitFor("id:workbench-menu >> role:menuitem \"Save 'mesage' to dictionary\"", uiWait)
	if app.Exists("id:workbench-menu >> role:menuitem \"Typo: Change to…\"") {
		t.Fatal("read-only document offers an in-place correction")
	}
	app.Key("Enter")
	app.WaitUntil(uiWait, func() bool { return len(w.active.Get().spelling.Get().typos) == 1 })
	app.Post(func() {
		if !slices.Equal(w.spellingProjectWords.Get()[root], []string{"mesage"}) {
			t.Error("default save did not accept a word in the project dictionary")
		}
	})
	spellingCaret(app, w, "Recieve")
	app.Key("alt+enter")
	app.Key("Right")
	app.WaitFor("id:workbench-menu.submenu", uiWait)
	app.Press("id:workbench-menu.submenu >> role:menuitem \"Disable inspection\"")
	app.WaitUntil(uiWait, func() bool {
		return len(w.spellingDiagnostics(w.active.Get())) == 0 && len(w.active.Get().spelling.Get().typos) == 0
	})
}

func TestEditorSpellingCustomSave(t *testing.T) {
	app, w, root := spellingEditorFixture(t, func(w *workbench, root string) {
		w.spellingDictionaries.Set([]string{"dict/team.dic"})
		w.spellingDefault.Set("dict/team.dic")
	})
	spellingCaret(app, w, "mesage")
	app.Key("alt+enter")
	app.Press("id:workbench-menu >> role:menuitem \"Save 'mesage' to dictionary\"")
	app.WaitUntil(uiWait, func() bool { return len(w.active.Get().spelling.Get().typos) == 1 })
	diskEquals(t, filepath.Join(root, "dict/team.dic"), "mesage\n")
	app.Post(func() {
		if len(w.spellingWords.Get()) != 0 || len(w.spellingProjectWords.Get()[root]) != 0 {
			t.Error("custom save changed a settings-backed dictionary")
		}
	})
}

func TestUntitledSpelling(t *testing.T) {
	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) { w = value })
	app.Press("id:file.newUntitled")
	app.WaitFor("id:document-editor", uiWait)
	app.Focus("id:document-editor")
	app.Commit("id:document-editor", "Recieve the mesage.")
	app.Advance(time.Second)
	app.WaitUntil(uiWait, func() bool { return len(w.active.Get().spelling.Get().typos) == 2 })
	spellingCaret(app, w, "Recieve")
	app.Key("alt+enter")
	app.WaitFor("id:workbench-menu >> role:menuitem \"Typo: Change to…\"", uiWait)
	app.Press("id:workbench-menu >> role:menuitem \"Typo: Change to…\"")
	app.WaitFor("id:workbench-menu >> role:menuitem Receive", uiWait)
	app.Press("id:workbench-menu >> role:menuitem Receive")
	app.WaitFor("id:editor-text >> text:Receive the mesage.", uiWait)
	app.Key("mod+z")
	app.WaitFor("id:editor-text >> text:Recieve the mesage.", uiWait)
	app.Advance(time.Second)
	app.WaitUntil(uiWait, func() bool { return len(w.active.Get().spelling.Get().typos) == 2 })
	spellingCaret(app, w, "mesage")
	app.Key("alt+enter")
	app.WaitFor("id:workbench-menu >> role:menuitem \"Save 'mesage' to dictionary\"", uiWait)
	app.Press("id:workbench-menu >> role:menuitem \"Save 'mesage' to dictionary\"")
	app.WaitUntil(uiWait, func() bool { return len(w.active.Get().spelling.Get().typos) == 1 })
	app.Post(func() {
		if w.active.Get().disk != nil || w.project.Get() != nil || !slices.Equal(w.spellingWords.Get(), []string{"mesage"}) {
			t.Error("untitled correction lost the draft or used a project dictionary")
		}
	})
}

func TestGoSpellingSemanticRename(t *testing.T) {
	if _, err := exec.LookPath("gopls"); err != nil {
		t.Skip("gopls is needed for the semantic spelling correction")
	}
	t.Setenv("GOWORK", "off")
	t.Setenv("GOTOOLCHAIN", "local")
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOTELEMETRY", "off")
	t.Setenv("GOPLSCACHE", t.TempDir())
	root := t.TempDir()
	const source = "package sample\n\nimport \"fmt\"\n\n// Mesage returns a message.\nfunc Mesage() string { return \"mesage\" }\n"
	const usage = "package sample\n\nvar result = Mesage()\n"
	writeSearchFixture(t, root, "go.mod", "module example.org/spelling\n\ngo 1.22\n")
	writeSearchFixture(t, root, "source.go", source)
	writeSearchFixture(t, root, "usage.go", usage)
	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) {
		w = value
		openTrustedFixture(t, w, root)
	})
	app.WaitFor("id:folder-entries >> text:source.go", uiWait)
	app.DoublePress("id:folder-entries >> text:source.go")
	app.WaitFor("id:document-editor", uiWait)
	app.Advance(250 * time.Millisecond)
	app.WaitUntil(uiWait, func() bool { return len(w.active.Get().spelling.Get().typos) >= 2 })
	spellingCaret(app, w, "Mesage()")
	app.WaitUntil(uiWait, func() bool {
		typo, found := w.spellingAtCaret(w.active.Get())
		return found && typo.Kind == spelling.Name
	})
	app.Key("alt+enter")
	app.WaitFor("id:workbench-menu >> role:menuitem \"Typo: Rename to…\"", goLanguageWait)
	app.WaitFor("id:workbench-menu >> role:menuitem \"Organize Imports\"", goLanguageWait)
	app.Press("id:workbench-menu >> role:menuitem \"Typo: Rename to…\"")
	app.WaitFor("id:workbench-menu >> role:menuitem Message", uiWait)
	app.Press("id:workbench-menu >> role:menuitem Message")
	app.WaitFor("id:editor-text >> text:func Message()", goLanguageWait)
	diskEquals(t, filepath.Join(root, "usage.go"), strings.ReplaceAll(usage, "Mesage", "Message"))
	app.Post(func() {
		if !strings.Contains(w.active.Get().text, "return \"mesage\"") {
			t.Error("semantic rename changed an unrelated string literal")
		}
	})
	chooseActionByID(t, app, undoRefactoringID)
	app.WaitFor("id:editor-text >> text:func Mesage()", uiWait)
	diskEquals(t, filepath.Join(root, "usage.go"), usage)
}

func TestSpellingInRestrictedProject(t *testing.T) {
	root := t.TempDir()
	const source = "package sample\ntype renderer struct{}\nfunc (renderer) render(mesage int) { println(mesage) }\n"
	writeSearchFixture(t, root, "source.go", source)
	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) { w = value; w.openProject(root) })
	app.WaitFor("id:project-trust.dialog", uiWait)
	app.Press("id:project-trust.preview")
	app.WaitFor("id:project-trust.banner", uiWait)
	app.DoublePress("id:folder-entries >> text:source.go")
	app.WaitFor("id:document-editor", uiWait)
	app.Advance(250 * time.Millisecond)
	app.WaitUntil(uiWait, func() bool { return len(w.active.Get().spelling.Get().typos) == 1 })
	spellingCaret(app, w, "mesage")
	openSpellingRenameSuggestion(app)
	app.WaitFor("id:"+workbenchAlertDialogID, uiWait)
	if got := app.Find("id:" + workbenchAlertMessageID).Text; !strings.Contains(got, "only occurrences in the current file") {
		t.Fatalf("Go parameter rename warning = %q", got)
	}
	waitAlert(t, app, "Cancel")
	if got := w.active.Get().text; got != source {
		t.Fatalf("cancelled Go parameter rename changed the buffer to %q", got)
	}
	spellingCaret(app, w, "mesage")
	openSpellingRenameSuggestion(app)
	waitAlert(t, app, "Rename in This File")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().text == strings.ReplaceAll(source, "mesage", "message") })
	diskEquals(t, filepath.Join(root, "source.go"), source)
	app.Key("mod+z")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().text == source })
	app.Post(func() {
		if w.project.Get().tools != nil || w.project.Get().trusted.Get() {
			t.Error("local spelling correction started a trusted tool session")
		}
	})
}
