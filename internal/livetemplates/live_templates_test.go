package livetemplates

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestParseBodyEscapesAndSpecialSegments(t *testing.T) {
	got := ParseBody(`$$ $NAME$ $END$ $SELECTION$ $invalid-name$`)
	want := []Segment{
		{Kind: TextSegment, Text: "$ "},
		{Kind: VariableSegment, Name: "NAME"},
		{Kind: TextSegment, Text: " "},
		{Kind: EndSegment},
		{Kind: TextSegment, Text: " "},
		{Kind: SelectionSegment},
		{Kind: TextSegment, Text: " $invalid-name$"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ParseBody = %#v, want %#v", got, want)
	}
}

func TestExpandLinksRepeatedVariablesAndEnd(t *testing.T) {
	template := Template{Body: "func $NAME$() {\n\t$NAME$\n\t$END$\n}", Variables: []Variable{{Name: "NAME", DefaultValue: "run"}}}
	got := Expand(template, Environment{Now: time.Date(2026, time.December, 3, 9, 7, 0, 0, time.Local)})
	if got.Text != "func run() {\n\trun\n\t\n}" {
		t.Fatalf("expanded text = %q", got.Text)
	}
	if got.End != len("func run() {\n\trun\n\t") {
		t.Fatalf("end = %d", got.End)
	}
	if len(got.Fields) != 1 || len(got.Fields[0].Occurrences) != 2 {
		t.Fatalf("fields = %#v", got.Fields)
	}
}

func TestExpandSelectionUsesSurroundingIndent(t *testing.T) {
	template := Template{Body: "if $COND$ {\n\t$SELECTION$\n}$END$", Variables: []Variable{{Name: "COND", DefaultValue: "ready"}}}
	got := Expand(template, Environment{Selection: "first\n\tsecond", SelectionIndent: "\t", Language: "go"})
	want := "if ready {\n\t\tfirst\n\t\tsecond\n\t}"
	if got.Text != want {
		t.Fatalf("expanded selection = %q, want %q", got.Text, want)
	}
}

func TestExpandSelectionPreservesRelativeIndentation(t *testing.T) {
	template := Template{Body: "if ready {\n\t$SELECTION$\n}$END$"}
	got := Expand(template, Environment{
		Selection:       "first\n    second\n        third\n",
		SelectionIndent: "    ",
	})
	want := "if ready {\n    \tfirst\n    \tsecond\n    \t    third\n    }"
	if got.Text != want {
		t.Fatalf("expanded selection = %q, want %q", got.Text, want)
	}
}

func TestExpandExpressionsAndPredefinedVariables(t *testing.T) {
	template := Template{Body: "$COMMENT_START$ $DATE$ $NAME$", Variables: []Variable{{Name: "NAME", Expression: `camelCase("hello world")`, SkipIfDefined: true}}}
	got := Expand(template, Environment{Language: "go", Now: time.Date(2026, time.December, 3, 9, 7, 0, 0, time.Local)})
	if got.Text != "// 2026-12-03 helloWorld" {
		t.Fatalf("expanded expression = %q", got.Text)
	}
	if len(got.Fields) != 0 {
		t.Fatalf("predefined or expression field became editable: %#v", got.Fields)
	}
}

func TestBuiltinCatalogMatchesSupportedLanguageSets(t *testing.T) {
	templates := BuiltinTemplates()
	ids := make(map[string]bool, len(templates))
	for _, template := range templates {
		if template.ID == "" || template.Abbrev == "" || template.Group == "" || template.Description == "" {
			t.Fatalf("incomplete built-in template: %#v", template)
		}
		if ids[template.ID] {
			t.Fatalf("duplicate built-in template id %q", template.ID)
		}
		ids[template.ID] = true
	}
	for _, id := range []string{"rust.fn", "ts.useEffect", "py.ifmain", "go.bench", "zig.iferr", "java.soutm", "kt.dcls", "php.forek", "sql.selw", "general.todo", "surround.html.tag", "surround.java.callable", "surround.java.readLock", "surround.java.writeLock", "surround.java.iterate"} {
		if !ids[id] {
			t.Errorf("built-in template %q is missing", id)
		}
	}
	if ids["surround.go.if"] || ids["python.if"] {
		t.Fatal("fixed language surrounders must not appear in the live-template catalog")
	}
	for _, id := range []string{"ts.iter", "ts.itin", "ts.imp", "ts.impd", "java.iter", "kt.iter"} {
		var template Template
		for _, candidate := range templates {
			if candidate.ID == id {
				template = candidate
				break
			}
		}
		if template.ID == "" || len(template.Variables) < 2 {
			t.Errorf("template %q has incomplete declared variables: %#v", id, template)
		}
	}
	for _, template := range templates {
		if strings.HasPrefix(template.ID, "sql.") && len(template.Contexts) != 1 {
			t.Errorf("SQL template %q contexts = %v, want one precise context", template.ID, template.Contexts)
		}
	}
}

func TestExpandCommentFunctionsAndSimpleDatePatterns(t *testing.T) {
	now := time.Date(2026, time.December, 3, 9, 7, 5, 0, time.Local)
	template := Template{Body: "$START$TODO$END$$CLOSE$ $D$", Variables: []Variable{
		{Name: "START", Expression: "commentStart()", SkipIfDefined: true},
		{Name: "CLOSE", Expression: "commentEnd()", SkipIfDefined: true},
		{Name: "D", Expression: `date("EEE, MMM d yyyy 'at' HH:mm:ss")`, SkipIfDefined: true},
	}}
	got := Expand(template, Environment{Language: "html", Now: now})
	if got.Text != "<!-- TODO --> Thu, Dec 3 2026 at 09:07:05" {
		t.Fatalf("expanded comment and date = %q", got.Text)
	}
	insideComment := Expand(template, Environment{Language: "go", InComment: true, Now: now})
	if insideComment.Text != "TODO Thu, Dec 3 2026 at 09:07:05" {
		t.Fatalf("expanded inside comment = %q", insideComment.Text)
	}
}

func TestApplicableAndMerge(t *testing.T) {
	templates := BuiltinTemplates()
	goTemplates := Applicable(templates, "go", false)
	if len(goTemplates) == 0 {
		t.Fatal("no Go templates")
	}
	custom := SaveTemplate(Customizations{}, Template{ID: "user.x", Group: "User", Abbrev: "x", Body: "$END$", Contexts: []string{"any"}, Enabled: true})
	custom = RemoveTemplate(custom, "go.for")
	merged := MergeTemplates(custom)
	for _, template := range merged {
		if template.ID == "go.for" {
			t.Fatal("removed template is still visible")
		}
	}
	custom = SaveTemplate(custom, Template{ID: "go.switch", Group: "Go", Abbrev: "switch", Body: "custom", Contexts: []string{"go"}, Enabled: true})
	merged = MergeTemplates(custom)
	if findTemplate(merged, "go.switch").Body != "custom" {
		t.Fatal("saved customization of a retired built-in template was lost")
	}
}

func findTemplate(templates []Template, id string) Template {
	for _, template := range templates {
		if template.ID == id {
			return template
		}
	}
	return Template{}
}

func TestSurroundersMatchSelectionShape(t *testing.T) {
	statements := SurroundersFor("go", true, false)
	if len(statements) != 6 || statements[0].Description != "if" || statements[4].Description != "{ }" {
		t.Fatalf("Go statement surrounders = %#v", statements)
	}
	expressions := SurroundersFor("go", false, true)
	if len(expressions) != 2 || expressions[0].Description != "(expr)" || expressions[1].Description != "!(expr)" {
		t.Fatalf("Go expression surrounders = %#v", expressions)
	}
	if got := SurroundersFor("typescriptreact", true, false); len(got) != 13 {
		t.Fatalf("TypeScript React statement surrounder count = %d, want 13", len(got))
	}
}
