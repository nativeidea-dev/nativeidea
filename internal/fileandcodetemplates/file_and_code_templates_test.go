package fileandcodetemplates

import (
	"errors"
	"slices"
	"testing"
	"time"
)

func TestRenderFileAndCodeTemplates(t *testing.T) {
	goTemplate := BuiltinTemplates()[8]
	kind := goTemplate.Kinds[1]
	rendered := Render(kind.Body, Variables{
		Name: "ParseConfig", FileName: "parse_config_test.go", PackageName: "config", ProjectName: "nativeidea",
		User: "Alice", Now: time.Date(2026, time.December, 3, 9, 7, 0, 0, time.Local),
	}, BuiltinIncludes(), BuiltinCodeTemplates())
	want := "package config\n\nimport \"testing\"\n\nfunc TestParseConfig(t *testing.T) {\n\t\n}\n"
	if rendered.Text != want {
		t.Fatalf("rendered text = %q, want %q", rendered.Text, want)
	}
	if rendered.Caret != len("package config\n\nimport \"testing\"\n\nfunc TestParseConfig(t *testing.T) {\n\t") {
		t.Fatalf("caret = %d, want offset after the function indentation", rendered.Caret)
	}
}

func TestRenderTemplateVariablesAndEmptyPackage(t *testing.T) {
	rendered := Render("package ${PACKAGE_NAME}\n\n// $DATE$ $TIME$ $YEAR$ $USER$ $FILE_NAME$ $PROJECT_NAME$ $$\n$END$tail", Variables{
		Name: "Widget", FileName: "widget.go", ProjectName: "nativeidea", User: "Alice",
		Now: time.Date(2026, time.December, 3, 9, 7, 0, 0, time.Local),
	}, nil, nil)
	want := "// 2026-12-03 09:07 2026 Alice widget.go nativeidea $\ntail"
	if rendered.Text != want {
		t.Fatalf("rendered text = %q, want %q", rendered.Text, want)
	}
	if rendered.Caret != len(want)-len("tail") {
		t.Fatalf("caret = %d, want %d", rendered.Caret, len(want)-len("tail"))
	}
}

func TestPlanFile(t *testing.T) {
	goTemplate := BuiltinTemplates()[8]
	plan, err := PlanFile(goTemplate, "src", "HTTPServer.go")
	if err != nil {
		t.Fatal(err)
	}
	if plan.Path != "src/http_server.go" || plan.Directory != "src" || plan.Name != "http_server" || plan.FileName != "http_server.go" {
		t.Fatalf("Go plan = %+v", plan)
	}
	javaTemplate := BuiltinTemplates()[13]
	plan, err = PlanFile(javaTemplate, "src/main/java", "com.acme.Report")
	if err != nil {
		t.Fatal(err)
	}
	if plan.Path != "src/main/java/com/acme/Report.java" || plan.Directory != "src/main/java/com/acme" || plan.Name != "Report" {
		t.Fatalf("Java plan = %+v", plan)
	}
	dockerfile := BuiltinTemplates()[23]
	plan, err = PlanFile(dockerfile, "config", dockerfile.DefaultName)
	if err != nil || plan.Path != "config/Dockerfile" {
		t.Fatalf("fixed-name plan = %+v, %v", plan, err)
	}
	stylesheet := BuiltinTemplates()[18]
	stylesheet = WithKind(stylesheet, stylesheet.Kinds[0])
	if stylesheet.Extension != "css" {
		t.Fatalf("default kind extension = %q, want css", stylesheet.Extension)
	}
	stylesheet = WithKind(stylesheet, stylesheet.Kinds[1])
	if stylesheet.Extension != "scss" {
		t.Fatalf("SCSS kind extension = %q, want scss", stylesheet.Extension)
	}
}

func TestPlanFileRejectsUnsafeNames(t *testing.T) {
	file := BuiltinTemplates()[0]
	for _, name := range []string{"", "../outside", "a/../../outside", ".git/config", "foo/../bar", "CON.txt"} {
		if _, err := PlanFile(file, ".", name); !errors.Is(err, ErrInvalidName) {
			t.Errorf("PlanFile(%q) error = %v, want ErrInvalidName", name, err)
		}
	}
}

func TestTemplateMergingAndClone(t *testing.T) {
	preferences := Preferences{
		Templates: map[string]Template{"go": {ID: "go", Name: "Custom Go", Kinds: []Kind{{ID: "one", Body: "$END$"}}, Enabled: false},
			"user.zz": {ID: "user.zz", Name: "Custom", Kinds: []Kind{{ID: "one", Body: "$END$"}}, Enabled: true}},
		Deleted:  []string{"markdown"},
		Includes: map[string]Fragment{"File Header": {Name: "File Header", Body: "// header\n"}, "User": {Name: "User", Body: "custom"}},
		Code:     map[string]string{"Go Test Function": "func TestCustom() {}"},
	}
	templates := MergeTemplates(preferences)
	if len(templates) == 0 || templates[0].ID != "file" {
		t.Fatalf("merged templates have unexpected ordering: %+v", templates[:min(2, len(templates))])
	}
	goTemplate := slices.IndexFunc(templates, func(template Template) bool { return template.ID == "go" })
	if goTemplate < 0 || templates[goTemplate].Name != "Custom Go" || templates[goTemplate].Enabled {
		t.Fatalf("merged Go template does not reflect its override: %+v", templates)
	}
	for _, template := range templates {
		if template.ID == "markdown" {
			t.Fatal("deleted built-in template is visible")
		}
	}
	clone := ClonePreferences(preferences)
	clone.Templates["go"].Kinds[0].Body = "changed"
	if preferences.Templates["go"].Kinds[0].Body == "changed" {
		t.Fatal("cloning preferences shared a template kind slice")
	}
}

func TestCaretAfterReformat(t *testing.T) {
	before := "func f() {\n    $END$\n}"
	caret := len("func f() {\n    ")
	after := "func f() {\n\t\n}"
	if got, want := CaretAfterReformat(before, caret, after), len("func f() {\n\t"); got != want {
		t.Fatalf("CaretAfterReformat = %d, want %d", got, want)
	}
}
