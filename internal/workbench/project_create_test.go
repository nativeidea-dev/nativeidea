package workbench

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func TestWelcomeCreatesGoProject(t *testing.T) {
	t.Setenv("GOWORK", "off")
	t.Setenv("GOTELEMETRY", "off")
	parent := t.TempDir()
	app := startWelcomeFixture(t, func(w *workbench) {
		w.cx.SetLocale("zh-Hans")
		w.setAppearance(islandsDark)
		if err := w.defaultProjectDirectory.Set(parent); err != nil {
			panic(err)
		}
	})
	tr := locales.In("zh-Hans")
	const dialog, name, location = "id:new-project-dialog", "id:new-project.name", "id:new-project.parent"
	app.Press("id:file.newProject")
	app.WaitFor(name, uiWait)
	app.WaitUntil(uiWait, func() bool { return app.Find(name).Focused })
	if description := app.Find("id:new-project.description").Text; description != tr.NewProjectEmptyDescription() {
		t.Fatalf("initial project description = %q", description)
	}
	if value := app.Find(location).Text; value != parent {
		t.Fatalf("initial project location = %q, want %q", value, parent)
	}
	if bounds := app.Find(dialog).Bounds(); bounds.Size != (core.Size{Width: 860, Height: 602}) {
		t.Fatalf("New Project dialog bounds = %v", bounds)
	}
	app.WaitForGone("id:new-project.module", uiWait)
	app.Find("id:new-project.template.java")
	takeExecutionScreenshot(t, app, "new-project-empty")
	app.Type("id:new-project.search", "Go")
	app.WaitForGone("id:new-project.template.java", uiWait)
	app.Press("id:new-project.template.go")
	app.Clear(name)
	app.Type(name, "Sample")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:new-project.module").Text == "example.com/sample" })
	app.Clear("id:new-project.module")
	app.Type("id:new-project.module", "example.org/sample")
	takeExecutionScreenshot(t, app, "new-project-go")
	wide := app.Find("id:new-project.sidebar").Bounds()
	app.Drag("id:new-project.split-handle-0", core.Point{X: 26})
	app.WaitUntil(uiWait, func() bool { return app.Find("id:new-project.sidebar").Bounds().Size.Width > wide.Size.Width })
	app.Resize(550, 580)
	app.WaitUntil(uiWait, func() bool {
		sidebar, form := app.Find("id:new-project.sidebar").Bounds(), app.Find("id:new-project.form").Bounds()
		return sidebar.Origin.Y < form.Origin.Y && sidebar.Origin.X == form.Origin.X
	})
	if got := app.Find("id:new-project.module").Text; got != "example.org/sample" {
		t.Fatalf("resizing the wizard changed the module to %q", got)
	}
	takeExecutionScreenshot(t, app, "new-project-narrow")
	app.Resize(1120, 760)
	app.Press("id:new-project.apply")
	app.WaitForGone(dialog, uiWait)
	app.WaitFor("id:project-trust.accept", uiWait)
	app.Press("id:project-trust.accept")
	app.WaitFor("id:folder-entries >> text:main.go", uiWait)
	main := filepath.Join(parent, "Sample", "main.go")
	diskEquals(t, main, "package main\n\nimport \"fmt\"\n\nfunc main() {\n\tfmt.Println(\"Hello, World!\")\n}\n")
	mod, err := os.ReadFile(filepath.Join(parent, "Sample", "go.mod"))
	if err != nil || !strings.HasPrefix(string(mod), "module example.org/sample\n") {
		t.Fatalf("go.mod = %q, %v", mod, err)
	}
	if info, err := os.Stat(filepath.Join(parent, "Sample", ".git")); err != nil || !info.IsDir() {
		t.Fatalf("the Git repository was not created: %v", err)
	}
}

func TestNewProjectGeneratorSelectionUpdatesForm(t *testing.T) {
	generatorCount := 0
	for _, group := range projectGenerators {
		for _, generator := range group.generators {
			generatorCount++
			definition, ok := projectGeneratorCatalog[generator.id]
			if !ok || definition.DescriptionKey == "" || projectGeneratorDescription(generator.id, locales.In("en")) == "" {
				t.Fatalf("generator %q has no matching catalog description", generator.id)
			}
		}
	}
	if len(projectGeneratorCatalog) != generatorCount {
		t.Fatalf("generator catalog entries = %d, sidebar generators = %d", len(projectGeneratorCatalog), generatorCount)
	}
	app := startWelcomeFixture(t, func(w *workbench) {
		w.setAppearance(islandsDark)
	})
	app.Press("id:file.newProject")
	app.Press("id:new-project.template.java")
	app.WaitFor("id:new-project.field.build.gradle", uiWait)
	assertSegmentedChoice := func(field, selected, unselected string) {
		t.Helper()
		group := app.Find("id:new-project.field." + field)
		if group.Props.Role != core.RoleGroup {
			t.Fatalf("%s role = %v, want group", field, group.Props.Role)
		}
		if group.Style.BorderWidth != 0 {
			t.Fatalf("%s group border width = %v, want the inset border not to affect layout", field, group.Style.BorderWidth)
		}
		if group.Style.Background != core.Transparent || group.Style.Effects == nil ||
			len(group.Style.Effects.Shadows) != 1 ||
			group.Style.Effects.Shadows[0].Color != core.RGB(schemeColors["border"][1]) ||
			group.Style.Effects.Shadows[0].Spread != 1 || !group.Style.Effects.Shadows[0].Inset {
			t.Fatalf("%s group frame style = %+v", field, group.Style)
		}
		selectedButton := app.Find("id:new-project.field." + field + "." + selected)
		if !selectedButton.Props.Selected || selectedButton.Style.Background != core.RGB(schemeColors["tabFill"][1]) ||
			selectedButton.Style.CornerRadius != 4 || selectedButton.Style.Effects == nil ||
			len(selectedButton.Style.Effects.Shadows) != 1 ||
			selectedButton.Style.Effects.Shadows[0].Color != core.RGB(schemeColors["tabEdge"][1]) ||
			selectedButton.Style.Effects.Shadows[0].Spread != 1 || !selectedButton.Style.Effects.Shadows[0].Inset {
			t.Fatalf("%s selected option style = %+v, props = %+v", field, selectedButton.Style, selectedButton.Props)
		}
		selectedText := app.SpanStyle("id:new-project.field." + field + "." + selected + " >> text:" + selectedButton.Text)
		if selectedText.Color != core.RGB(schemeColors["strong"][1]) {
			t.Fatalf("%s selected option text color = %#x", field, selectedText.Color)
		}
		unselectedButton := app.Find("id:new-project.field." + field + "." + unselected)
		if unselectedButton.Props.Selected || unselectedButton.Style.Background != core.Transparent {
			t.Fatalf("%s option %s remained selected", field, unselected)
		}
	}
	assertSegmentedChoice("build", "maven", "gradle")
	if description := app.Find("id:new-project.description").Text; description != "A plain Java application built with Maven or Gradle." {
		t.Fatalf("Java project description = %q", description)
	}
	for _, id := range []string{
		"id:new-project.field.jdk",
		"id:new-project.field.release",
		"id:new-project.field.group",
		"id:new-project.field.artifact",
		"id:new-project.field.package",
		"id:new-project.field.sample",
	} {
		app.Find(id)
	}

	app.Clear("id:new-project.name")
	app.Type("id:new-project.name", "Native Sample")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:new-project.field.artifact").Text == "native-sample" })
	app.Press("id:new-project.field.build.gradle")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:new-project.field.build.gradle").Props.Selected })
	assertSegmentedChoice("build", "gradle", "maven")
	takeExecutionScreenshot(t, app, "new-project-java")

	app.Press("id:new-project.template.go")
	app.WaitFor("id:new-project.module", uiWait)
	app.WaitForGone("id:new-project.field.build", uiWait)
	app.Press("id:new-project.template.node")
	app.WaitFor("id:new-project.field.lang.ts", uiWait)
	assertSegmentedChoice("lang", "ts", "js")
	app.Press("id:new-project.field.lang.js")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:new-project.field.lang.js").Props.Selected })
	assertSegmentedChoice("lang", "js", "ts")
	if description := app.Find("id:new-project.description").Text; description != projectGeneratorDescription("node", locales.In("en")) {
		t.Fatalf("Node.js project description = %q", description)
	}
	app.Press("id:new-project.template.quarkus")
	app.WaitFor("id:new-project.field.build.GRADLE_KOTLIN_DSL", uiWait)
	assertSegmentedChoice("build", "MAVEN", "GRADLE")
	app.Press("id:new-project.template.angular")
	app.WaitFor("id:new-project.field.pm.bun", uiWait)
	assertSegmentedChoice("pm", "npm", "pnpm")
	app.Press("id:new-project.template.cpp")
	app.WaitFor("id:new-project.field.cxx", uiWait)
	app.WaitForGone("id:new-project.field.cstd", uiWait)
	app.Press("id:new-project.field.lang.c")
	app.WaitFor("id:new-project.field.cstd", uiWait)
	app.WaitForGone("id:new-project.field.cxx", uiWait)
	app.Press("id:new-project.template.dotnet")
	app.WaitFor("id:new-project.field.solution-name", uiWait)
	app.Press("id:new-project.field.solution")
	app.WaitForGone("id:new-project.field.solution-name", uiWait)
	app.Press("id:new-project.template.java")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:new-project.field.build.gradle").Props.Selected })
	if got := app.Find("id:new-project.field.artifact").Text; got != "native-sample" {
		t.Fatalf("Java artifact changed after switching generators = %q", got)
	}
}

func TestWelcomeCreatesEmptyProject(t *testing.T) {
	parent := t.TempDir()
	writeSearchFixture(t, parent, "untitled/note.txt", "keep this\n")
	if err := os.Mkdir(filepath.Join(parent, "Blank"), 0755); err != nil {
		t.Fatal(err)
	}
	app := startWelcomeFixture(t, func(w *workbench) {
		if err := w.defaultProjectDirectory.Set(parent); err != nil {
			panic(err)
		}
	})
	const name, dialog, apply = "id:new-project.name", "id:new-project-dialog", "id:new-project.apply"
	app.Press("id:file.newProject")
	app.WaitFor(name, uiWait)
	app.Advance(200 * time.Millisecond)
	app.WaitUntil(uiWait, func() bool { return app.Find(name).Text == "untitled1" })
	app.Clear(name)
	app.Type(name, "untitled")
	app.Advance(200 * time.Millisecond)
	app.WaitUntil(uiWait, func() bool { return app.Find(apply).Props.Disabled })
	app.Key("Escape")
	app.WaitForGone(dialog, uiWait)
	diskEquals(t, filepath.Join(parent, "untitled", "note.txt"), "keep this\n")
	app.Press("id:file.newProject")
	app.Clear(name)
	app.Type(name, "Blank")
	app.Press("id:new-project.git")
	app.Press(apply)
	app.WaitForGone(dialog, uiWait)
	app.WaitFor("id:project-trust.accept", uiWait)
	app.Press("id:project-trust.accept")
	entries, err := os.ReadDir(filepath.Join(parent, "Blank"))
	if err != nil || len(entries) != 0 {
		t.Fatalf("empty project contents = %v, %v", entries, err)
	}
}

func TestWelcomeClonesLocalRepository(t *testing.T) {
	source := t.TempDir()
	execGit(t, source, "init", "-qb", "main")
	execGit(t, source, "config", "user.name", "NativeIDEA Fixture")
	execGit(t, source, "config", "user.email", "fixture@example.invalid")
	execGit(t, source, "config", "commit.gpgsign", "false")
	writeSearchFixture(t, source, "note.txt", "clone fixture\n")
	execGit(t, source, "add", "note.txt")
	execGit(t, source, "commit", "-qm", "Fixture")
	parent := t.TempDir()
	app := startWelcomeFixture(t, func(w *workbench) {
		if err := w.defaultProjectDirectory.Set(parent); err != nil {
			panic(err)
		}
	})
	app.Press("id:vcs.clone")
	app.WaitFor("id:clone-project.url", uiWait)
	if bounds := app.Find("id:clone-project.dialog").Bounds(); bounds.Size != (core.Size{Width: 920, Height: 660}) {
		t.Fatalf("Clone Repository dialog bounds = %v", bounds)
	}
	url := "file://" + filepath.ToSlash(source)
	app.Type("id:clone-project.url", url)
	automaticDirectory := filepath.Join(parent, filepath.Base(source))
	app.WaitUntil(uiWait, func() bool { return app.Find("id:clone-project.directory").Text == automaticDirectory })
	sidebar, form := app.Find("id:clone-project.sidebar").Bounds(), app.Find("id:clone-project.form").Bounds()
	if sidebar.Size.Width != 200 || form.Origin.X < sidebar.Origin.X+sidebar.Size.Width {
		t.Fatalf("wide clone layout sidebar = %v, form = %v", sidebar, form)
	}
	app.Resize(550, 580)
	app.WaitUntil(uiWait, func() bool {
		sidebar, form = app.Find("id:clone-project.sidebar").Bounds(), app.Find("id:clone-project.form").Bounds()
		return sidebar.Origin.Y < form.Origin.Y && sidebar.Origin.X == form.Origin.X
	})
	if form.Origin.X+form.Size.Width > app.Find("id:clone-project.dialog").Bounds().Origin.X+app.Find("id:clone-project.dialog").Bounds().Size.Width {
		t.Fatalf("narrow clone form overflows the dialog: %v", form)
	}
	app.Resize(1120, 760)
	app.WaitUntil(uiWait, func() bool {
		sidebar, form = app.Find("id:clone-project.sidebar").Bounds(), app.Find("id:clone-project.form").Bounds()
		return form.Origin.X >= sidebar.Origin.X+sidebar.Size.Width
	})
	app.Press("id:clone-project.shallow")
	app.Clear("id:clone-project.depth")
	app.Type("id:clone-project.depth", "0")
	if !app.Find("id:clone-project.apply").Props.Disabled {
		t.Fatal("Clone stayed enabled with a zero shallow depth")
	}
	app.Clear("id:clone-project.depth")
	app.Type("id:clone-project.depth", "1")
	app.Clear("id:clone-project.directory")
	app.Type("id:clone-project.directory", filepath.Join(parent, "Checkout"))
	app.Press("id:clone-project.apply")
	app.WaitForGone("id:clone-project.dialog", uiWait)
	app.WaitFor("id:project-trust.accept", uiWait)
	app.Press("id:project-trust.accept")
	app.WaitFor("id:folder-entries >> text:note.txt", uiWait)
	checkout := filepath.Join(parent, "Checkout")
	diskEquals(t, filepath.Join(checkout, "note.txt"), "clone fixture\n")
	if got := execGit(t, checkout, "log", "-1", "--format=%s"); got != "Fixture\n" {
		t.Fatalf("clone HEAD = %q", got)
	}
	if got := execGit(t, checkout, "rev-parse", "--is-shallow-repository"); got != "true\n" {
		t.Fatalf("shallow clone state = %q", got)
	}
	app.ChooseMenu("Git", "Get from Version Control…")
	app.WaitFor("id:clone-project.url-history", uiWait)
	if app.Find("id:clone-project.url-history").Props.Disabled {
		t.Fatal("successful clone URL was not saved in recent URLs")
	}
	app.Press("id:clone-project.url-history")
	app.WaitFor("text:"+url, uiWait)
	app.Press("id:clone-project.cancel")
	app.WaitForGone("id:clone-project.dialog", uiWait)
}

func TestCloneDirectoryHelpers(t *testing.T) {
	for _, test := range []struct {
		remote string
		name   string
	}{
		{"https://github.com/team/billing-service.git?ref=main", "billing-service"},
		{"git@github.com:team/native idea.git", "native-idea"},
		{"https://example.test/team/repository/", "repository"},
	} {
		if got := cloneDirectoryName(test.remote); got != test.name {
			t.Errorf("cloneDirectoryName(%q) = %q, want %q", test.remote, got, test.name)
		}
	}
	if got := cloneDirectoryPath("/tmp/work", ""); got != "/tmp/work" {
		t.Fatalf("empty clone URL target = %q", got)
	}
	for _, depth := range []struct {
		input string
		want  uint32
	}{{"1", 1}, {"4294967295", ^uint32(0)}, {"0", 0}, {"1.5", 0}, {"4294967296", 0}} {
		if got := parseCloneDepth(depth.input); got != depth.want {
			t.Errorf("parseCloneDepth(%q) = %d, want %d", depth.input, got, depth.want)
		}
	}
	if !githubCloneMatches("NativeIDEA/Editor", "nidea/ed") || githubCloneMatches("NativeIDEA/Editor", "zzz") {
		t.Fatal("GitHub repository fuzzy matching returned an unexpected result")
	}
}

func TestCloneGitHubSourceRetainsSourceURLs(t *testing.T) {
	if os.PathSeparator == '\\' {
		t.Skip("the fixture uses a shell script")
	}
	bin, parent := t.TempDir(), t.TempDir()
	gh := filepath.Join(bin, "gh")
	script := "#!/bin/sh\n" +
		"if [ \"$1\" = api ] && [ \"$2\" = user ]; then echo fixture-login; exit 0; fi\n" +
		"if [ \"$1\" = config ]; then echo https; exit 0; fi\n" +
		"if [ \"$1\" = api ]; then printf '%s\\n' '[[{\"full_name\":\"team/clone-me\",\"description\":\"A test repository\",\"private\":false,\"fork\":true,\"archived\":false,\"clone_url\":\"https://github.com/team/clone-me.git\",\"ssh_url\":\"git@github.com:team/clone-me.git\"}]]'; exit 0; fi\n" +
		"exit 2\n"
	if err := os.WriteFile(gh, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	path := bin
	if existing := os.Getenv("PATH"); existing != "" {
		path += string(os.PathListSeparator) + existing
	}
	t.Setenv("PATH", path)

	app := startWelcomeFixture(t, func(w *workbench) {
		if err := w.defaultProjectDirectory.Set(parent); err != nil {
			panic(err)
		}
	})
	app.Press("id:vcs.clone")
	app.Type("id:clone-project.url", "https://example.test/team/url-repository.git")
	app.Press("id:clone-project.source.github")
	app.WaitFor("id:clone-project.github.repo.0", uiWait)
	app.Press("id:clone-project.github.repo.0")
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:clone-project.directory").Text == filepath.Join(parent, "clone-me")
	})
	app.Press("id:clone-project.source.url")
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:clone-project.url").Text == "https://example.test/team/url-repository.git"
	})
	app.Press("id:clone-project.source.github")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:clone-project.github.repo.0").Props.Selected })
	search := "id:clone-project.github.search"
	app.Type(search, "unmatched")
	app.WaitFor("text:No matching repositories", uiWait)
	app.Clear(search)
	app.WaitFor("id:clone-project.github.repo.0", uiWait)
	app.Press("id:clone-project.cancel")
	app.WaitForGone("id:clone-project.dialog", uiWait)
}

func TestNewProjectJavaUsesClassicIconPreservesMicronaut(t *testing.T) {
	found := make(map[string]icons.Name)
	for _, group := range projectGenerators {
		if group.name != "Java" {
			continue
		}
		for _, g := range group.generators {
			found[string(g.id)] = g.icon
		}
	}
	if got := found["java"]; got != icons.JavaBrand {
		t.Fatalf("New Project Java template icon = %q, want %q", got, icons.JavaBrand)
	}
	if got := found["micronaut"]; got != icons.Java {
		t.Fatalf("New Project Micronaut template icon = %q, want %q (must remain untouched)", got, icons.Java)
	}
	if got := found["spring-boot"]; got != icons.Name("brands/spring-boot") {
		t.Fatalf("New Project Spring Boot template icon = %q, want brands/spring-boot", got)
	}
	if got := found["quarkus"]; got != icons.Name("brands/quarkus") {
		t.Fatalf("New Project Quarkus template icon = %q, want brands/quarkus", got)
	}
	if found["java"] == found["micronaut"] {
		t.Fatal("Java and Micronaut templates must not share the same icon asset")
	}

	// Verify both dark and light appearances render New Project sidebar with Java & Micronaut intact.
	for _, tc := range []struct {
		name       string
		appearance appearanceSetting
	}{
		{"dark", islandsDark},
		{"light", islandsLight},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := startWelcomeFixture(t, func(w *workbench) {
				w.setAppearance(tc.appearance)
			})
			app.Press("id:file.newProject")
			app.WaitFor("id:new-project.template.java", uiWait)
			app.WaitFor("id:new-project.template.micronaut", uiWait)
			takeExecutionScreenshot(t, app, "new-project-java-unselected-"+tc.name)
			app.Press("id:new-project.template.java")
			app.WaitUntil(uiWait, func() bool { return app.Find("id:new-project.template.java").Props.Selected })
			takeExecutionScreenshot(t, app, "new-project-java-selected-"+tc.name)
		})
	}
}
