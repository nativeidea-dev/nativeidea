package postfix

import "testing"

func TestFindTargetGoExpressions(t *testing.T) {
	tests := []struct {
		name      string
		source    string
		wantKey   string
		wantExpr  string
		wantStart int
		wantStmt  bool
	}{
		{name: "identifier", source: "\tvalue.if", wantKey: "if", wantExpr: "value", wantStart: 1, wantStmt: true},
		{name: "index", source: "items[0].for", wantKey: "for", wantExpr: "items[0]", wantStart: 0, wantStmt: true},
		{name: "method call", source: "pkg.Make(value).nn", wantKey: "nn", wantExpr: "pkg.Make(value)", wantStart: 0, wantStmt: true},
		{name: "parenthesized", source: "(left + right).not", wantKey: "not", wantExpr: "(left + right)", wantStart: 0, wantStmt: true},
		{name: "string literal", source: `"hello".par`, wantKey: "par", wantExpr: `"hello"`, wantStart: 0, wantStmt: true},
		{name: "empty key", source: "value.", wantExpr: "value", wantStart: 0, wantStmt: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, ok := FindTarget(test.source, len(test.source), "go")
			if !ok {
				t.Fatal("FindTarget returned no target")
			}
			if got.Key != test.wantKey || got.Expression != test.wantExpr || got.Start != test.wantStart || got.Statement != test.wantStmt {
				t.Fatalf("target = %#v, want key %q expression %q start %d statement %t", got, test.wantKey, test.wantExpr, test.wantStart, test.wantStmt)
			}
		})
	}
}

func TestFindTargetRejectsNonCodeAndInvalidExpressions(t *testing.T) {
	for _, source := range []string{
		`// value.if`,
		`"value.if"`,
		"12.if",
		"value..if",
	} {
		t.Run(source, func(t *testing.T) {
			if _, ok := FindTarget(source, len(source), "go"); ok {
				t.Fatalf("FindTarget(%q) unexpectedly succeeded", source)
			}
		})
	}
	for _, language := range []string{"typescript", "rust", "python", "zig", "java", "kotlin"} {
		if _, ok := FindTarget("value.if", len("value.if"), language); !ok {
			t.Errorf("expression matcher rejected %s", language)
		}
	}
	if _, ok := FindTarget("value.if", len("value.if"), "html"); ok {
		t.Fatal("expression matcher accepted a language without postfix templates")
	}
}

func TestFindTargetIgnoresLanguageCommentsAndStrings(t *testing.T) {
	for _, test := range []struct {
		language string
		source   string
	}{
		{language: "typescript", source: "// value.if"},
		{language: "python", source: "# value.if"},
		{language: "rust", source: `r#"value.if"#`},
		{language: "kotlin", source: `"""value.if"""`},
	} {
		if _, ok := FindTarget(test.source, len(test.source), test.language); ok {
			t.Errorf("FindTarget(%q, %q) unexpectedly succeeded", test.language, test.source)
		}
	}
}

func TestSettingsAndPreview(t *testing.T) {
	settings := DefaultSettings()
	if !TemplateEnabled(settings, "go.if") {
		t.Fatal("built-in Go template should be enabled by default")
	}
	settings = SetTemplateEnabled(settings, "go.if", false)
	if TemplateEnabled(settings, "go.if") {
		t.Fatal("disabled template is still enabled")
	}
	if got := ExpandBody(Template{Body: "if $EXPR$ {}", WrapCompound: true}, "left == right"); got != "if (left == right) {}" {
		t.Fatalf("expanded body = %q", got)
	}
	if before, after := Preview(Template{Key: "if", Body: "if $EXPR$ {\n\t$END$\n}", Statement: true}); before != "expr.if" || after != "if expr {\n\t\n}" {
		t.Fatalf("preview = %q => %q", before, after)
	}
}
