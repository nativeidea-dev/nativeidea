package workbench

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func TestRunConfigurationChooserAndDialog(t *testing.T) {
	app, root := executionPanelFixture(t, "RunConfig", "zh-Hans", executionFixtureSource)
	writeSearchFixture(t, root, "main_test.go", "package main\n\nimport \"testing\"\n\nfunc TestExample(t *testing.T) {}\n")
	tr := locales.In("zh-Hans")
	const chooser, search, edit = "id:run-chooser", "id:run-chooser.search", "id:run-chooser.edit"
	const widget, dialog, name = "id:run.configurations", "id:run-config-dialog", "id:run-config.name"
	shot := func(name string) { takeExecutionScreenshot(t, app, name) }
	app.DoublePress("id:folder-entries >> text:main.go")
	app.WaitFor("id:editor-text >> text:fixture result", uiWait)
	app.Press(widget)
	app.WaitFor(search, uiWait)
	app.WaitUntil(uiWait, func() bool { return app.Find(search).Focused })
	app.WaitFor("id:run-chooser.run", uiWait)
	app.WaitFor("id:run-chooser.current", uiWait)
	if width := app.Find(chooser).Bounds().Size.Width; width < 304 || width > 316 {
		t.Fatalf("chooser width = %v", width)
	}
	if len(app.PopupMenu) != 0 {
		t.Fatal("the configuration picker opened a platform menu")
	}
	shot("run-configuration-chooser")
	app.Type(search, "test")
	app.WaitFor(chooser+` >> role:option "go test ./..."`, uiWait)
	app.WaitForGone(chooser+` >> role:option "go run ."`, uiWait)
	app.Key("Enter")
	app.WaitForGone(chooser, uiWait)
	app.WaitFor(widget+" >> text:go test ./...", uiWait)
	app.Key("ctrl+alt+r")
	app.WaitFor(search, uiWait)
	app.Key("Escape")
	app.WaitForGone(chooser, uiWait)

	app.Press(widget)
	app.Press(chooser + ` >> role:option "go run ."`)
	app.Press(widget)
	app.Press(edit)
	app.WaitFor(dialog, uiWait)
	app.WaitFor("id:run-config.tree >> role:treeitem "+strconv.Quote(tr.GoBuildConfiguration()), uiWait)
	app.WaitFor("id:run-config.run", uiWait)
	shot("run-configuration-dialog")
	form := app.Find("id:run-config.form").Bounds()
	tree := app.Find("id:run-config.tree").Bounds()
	bounds := app.Find(dialog).Bounds()
	if bounds.Size.Width < 850 || bounds.Size.Width > 870 || bounds.Size.Height < 590 ||
		tree.Size.Width < 245 || tree.Size.Width > 265 || tree.Origin.X+tree.Size.Width > form.Origin.X {
		t.Fatalf("unexpected dialog and panel bounds %v, %v, %v", bounds, tree, form)
	}
	if !app.Find("id:run-config.apply").Props.Disabled {
		t.Fatal("Apply was enabled for an unchanged draft")
	}
	nameBefore := app.Find(name).Bounds().Origin.Y
	footerBefore := app.Find("id:run-config.footer").Bounds().Origin.Y
	app.Scroll("id:run-config.settings", 280)
	if app.Find(name).Bounds().Origin.Y != nameBefore || app.Find("id:run-config.footer").Bounds().Origin.Y != footerBefore {
		t.Fatal("scrolling settings moved the fixed name or footer")
	}
	app.Resize(900, 560)
	app.WaitFor("id:run-config.save", uiWait)
	if got := app.Find(dialog).Bounds(); got.Size.Height > 510 || got.Origin.Y+got.Size.Height > 560 {
		t.Fatalf("configuration dialog exceeds short window: %v", got)
	}
	app.Resize(1200, 760)

	app.Clear(name)
	app.Type(name, "Applied main")
	if app.Find(name).Bounds().Origin.Y != nameBefore {
		t.Fatal("editing a detected configuration moved the name field")
	}
	app.Press("id:run-config.apply")
	app.WaitFor(widget+" >> text:Applied main", uiWait)
	app.WaitFor(dialog, uiWait)
	app.Clear(name)
	app.Type(name, "Cancelled main")
	app.Press("id:run-config.cancel")
	app.WaitForGone(dialog, uiWait)
	app.WaitFor(widget+" >> text:Applied main", uiWait)
	app.Press(widget)
	app.Press(edit)
	app.WaitFor(dialog, uiWait)
	if value := app.Find(name).Text; value != "Applied main" {
		t.Fatalf("reopened name = %q", value)
	}
	app.Press("id:run-config.shared")
	app.Press("id:run-config.save")
	app.WaitForGone(dialog, uiWait)
	data, err := os.ReadFile(filepath.Join(root, sharedRunConfigDirectory, sharedRunConfigName))
	if err != nil {
		t.Fatal(err)
	}
	var shared []goRunConfig
	if err := json.Unmarshal(data, &shared); err != nil || len(shared) != 1 || shared[0].Name != "Applied main" {
		t.Fatalf("saved project configuration = %s (%v)", data, err)
	}
	app.Press(widget)
	app.Press(edit)
	app.WaitFor(dialog, uiWait)
	if err := os.Mkdir(filepath.Join(root, "bin"), 0755); err != nil {
		t.Fatal(err)
	}
	app.Type("id:run-config.output", "bin")
	app.Type("id:run-config.env", "RUN_CONFIG_FIXTURE=on")
	app.Press("id:run-config.run")
	app.WaitForGone(dialog, uiWait)
	app.WaitFor("id:run-output >> text:fixture result 42", executionWait)
	binary := "RunConfig"
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	if info, err := os.Stat(filepath.Join(root, "bin", binary)); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("configured output was not published: %v (%v)", info, err)
	}
}

func TestRunConfigurationAddTypesAndRunProgram(t *testing.T) {
	app, _ := executionPanelFixture(t, "RunConfigTypes", "en", executionFixtureSource)
	app.Press("id:run.configurations")
	app.Press("id:run-chooser.edit")
	app.WaitFor("id:run-config-dialog", uiWait)
	app.Press("id:run-config.add")
	app.WaitFor("id:run-config.add.popup", uiWait)
	takeExecutionScreenshot(t, app, "run-configuration-add-types")
	search := `id:run-config.add.types >> label:"Search configuration types"`
	app.Type(search, "docker")
	app.WaitFor("id:run-config.add.types >> role:option "+strconv.Quote(locales.In("en").RunConfigTypeDockerCompose()), uiWait)
	app.Key("Escape")
	app.Type(search, "remote")
	for _, label := range []string{"Go Remote", "PHP Remote Debug (Xdebug)", "Python Remote Debug (debugpy)", "Remote JVM Debug"} {
		app.WaitFor("id:run-config.add.types >> role:option "+strconv.Quote(label), uiWait)
	}
	app.Key("Escape")
	app.Type(search, "servers")
	app.WaitFor("id:run-config.add.types >> role:option \"Tomcat Server\"", uiWait)
	app.WaitForGone("id:run-config.add.types >> role:option \"Program\"", uiWait)
	app.Key("Escape")
	app.WaitFor("id:run-config.add.types >> role:option \"Application\"", uiWait)
	if len(app.PopupMenu) != 0 {
		t.Fatal("adding a configuration opened a platform menu")
	}
	chooseRunConfigType(app, "Program")
	app.WaitFor("id:run-config.executable", uiWait)
	app.Type("id:run-config.executable", "go")
	app.Type("id:run-config.generic-args", "version")
	app.Press("id:run-config.save")
	app.WaitForGone("id:run-config-dialog", uiWait)
	app.Press("id:run.configurations")
	app.Press("id:run-chooser.edit")
	app.WaitFor("id:run-config-dialog", uiWait)
	if executable := app.Find("id:run-config.executable").Text; executable != "go" {
		t.Fatalf("saved executable = %q", executable)
	}
	if arguments := app.Find("id:run-config.generic-args").Text; arguments != "version" {
		t.Fatalf("saved arguments = %q", arguments)
	}
	app.Press("id:run-config.cancel")
	app.WaitForGone("id:run-config-dialog", uiWait)
	app.Press("id:run.start")
	app.WaitFor("id:run-output >> text:go version >> nth=0", executionWait)
	app.WaitUntil(uiWait, func() bool { return app.Find("id:run-status").Props.Label == "Finished successfully" })
}

func TestCompoundRunConfigurationStartsSelectedChildren(t *testing.T) {
	app, _ := executionPanelFixture(t, "CompoundRunConfig", "en", executionFixtureSource)
	app.Press("id:run.configurations")
	app.Press("id:run-chooser.edit")
	app.WaitFor("id:run-config-dialog", uiWait)
	app.Press("id:run-config.add")
	chooseRunConfigType(app, "Compound")
	app.WaitFor("id:run-config.compound.members", uiWait)
	member := "role:checkbox \"go run .\""
	app.WaitFor(member, uiWait)
	app.Press(member)
	if !app.Find(member).Props.Checked {
		t.Fatal("the Go run configuration was not selected as a compound member")
	}
	app.Press("id:run-config.save")
	app.WaitForGone("id:run-config-dialog", uiWait)
	app.Press("id:run.start")
	app.WaitFor("id:run-output >> text:fixture result 42", executionWait)
	app.WaitUntil(uiWait, func() bool { return app.Find("id:run-status").Props.Label == "Finished successfully" })
}

func TestEmptyCompoundRunConfigurationCannotRun(t *testing.T) {
	app, _ := executionPanelFixture(t, "EmptyCompoundRunConfig", "en", executionFixtureSource)
	app.Press("id:run.configurations")
	app.Press("id:run-chooser.edit")
	app.WaitFor("id:run-config-dialog", uiWait)
	app.Press("id:run-config.add")
	chooseRunConfigType(app, "Compound")
	app.WaitFor("id:run-config.compound.members", uiWait)
	if !app.Find("id:run-config.run").Props.Disabled {
		t.Fatal("an empty compound could be run before it had any members")
	}
	app.Press("id:run-config.save")
	app.WaitForGone("id:run-config-dialog", uiWait)
	if !app.Find("id:run.start").Props.Disabled {
		t.Fatal("the toolbar allowed an empty compound to run")
	}
}

func TestUnityEditorConfigurationDoesNotLaunchAsAProgram(t *testing.T) {
	app, _ := executionPanelFixture(t, "UnityRunConfig", "en", executionFixtureSource)
	app.Press("id:run.configurations")
	app.Press("id:run-chooser.edit")
	app.WaitFor("id:run-config-dialog", uiWait)
	app.Press("id:run-config.add")
	chooseRunConfigType(app, "Unity Editor")
	app.WaitFor("id:run-config.unity.note", uiWait)
	if !app.Find("id:run-config.run").Props.Disabled || !app.Find("id:run-config.debug").Props.Disabled {
		t.Fatal("Unity Editor was offered as a runnable command without a Unity debugger adapter")
	}
	app.Press("id:run-config.save")
	app.WaitForGone("id:run-config-dialog", uiWait)
	if !app.Find("id:run.start").Props.Disabled {
		t.Fatal("the Unity Editor configuration could be started as an empty executable")
	}
}

func TestRunConfigTypeOptionsBuiltins(t *testing.T) {
	want := []string{
		"application", "bun", "cargo-run", "cargo-test", "celery", "cmake-app", "compound", "ctest", "cypress",
		"dart-run", "dart-test", "django-server", "django-test", "docker-compose", "docker-image", "docker-dockerfile", "doctest",
		"dotnet-project", "dotnet-publish", "dotnet-test", "dotnet-watch", "fastapi", "flask", "flutter", "go", "go-remote", "go-test", "godot", "godot-attach",
		"gradle", "jasmine", "jest", "junit", "jar-application", "js-browser", "kotlin", "kotlin-test", "maven", "node", "node-remote", "npm", "odin-run", "odin-test",
		"php-remote", "php-script", "phpunit", "program", "python", "python-debug-server", "python-remote", "python-unittest", "pytest",
		"remote-jvm", "rake", "rspec", "ruby-script", "shell", "spring-boot", "swift-run", "swift-test", "symfony-server",
		"tomcat", "unity-editor", "unreal-build", "unreal-editor", "vitest", "xcode-build", "zig-run", "zig-test",
	}
	var got []string
	for _, option := range runConfigTypeOptions(locales.In("en")) {
		got = append(got, option.id)
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("run configuration types = %v, want %v", got, want)
	}
	wantIcons := map[string]icons.Name{
		"application":         icons.Class,
		"bun":                 "nativeidea/fileTypes/bun",
		"cargo-run":           icons.File("main.rs"),
		"cargo-test":          icons.File("main.rs"),
		"celery":              icons.File("main.py"),
		"cmake-app":           icons.File("CMakeLists.txt"),
		"compound":            icons.RunAll,
		"ctest":               icons.File("CMakeLists.txt"),
		"cypress":             "expui/nodes/test",
		"dart-run":            icons.File("main.dart"),
		"dart-test":           icons.File("main.dart"),
		"django-server":       "brands/django",
		"django-test":         icons.File("main.py"),
		"docker-compose":      icons.File("Dockerfile"),
		"docker-image":        icons.File("Dockerfile"),
		"docker-dockerfile":   icons.File("Dockerfile"),
		"doctest":             icons.File("main.py"),
		"dotnet-project":      icons.File("Program.cs"),
		"dotnet-publish":      icons.File("Program.cs"),
		"dotnet-test":         icons.File("Program.cs"),
		"dotnet-watch":        icons.File("Program.cs"),
		"fastapi":             "brands/fastapi",
		"flask":               "brands/flask",
		"flutter":             "brands/flutter",
		"go":                  icons.File("main.go"),
		"go-remote":           icons.File("main.go"),
		"go-test":             icons.File("main.go"),
		"godot":               "nativeidea/fileTypes/gdscript",
		"godot-attach":        "nativeidea/fileTypes/gdscript",
		"gradle":              icons.File("build.gradle"),
		"jasmine":             "expui/nodes/test",
		"jest":                "expui/nodes/test",
		"junit":               "expui/nodes/test",
		"jar-application":     icons.File("program.bin"),
		"js-browser":          "nativeidea/browsers/chrome",
		"kotlin":              icons.File("Main.kt"),
		"kotlin-test":         icons.File("Main.kt"),
		"maven":               icons.File("pom.xml"),
		"node":                icons.File("app.js"),
		"node-remote":         icons.File("app.js"),
		"npm":                 icons.File("package.json"),
		"odin-run":            icons.File("main.odin"),
		"odin-test":           icons.File("main.odin"),
		"php-remote":          icons.File("index.php"),
		"php-script":          icons.File("index.php"),
		"phpunit":             icons.File("index.php"),
		"program":             icons.File("program.bin"),
		"python":              icons.File("main.py"),
		"python-debug-server": icons.File("main.py"),
		"python-remote":       icons.File("main.py"),
		"python-unittest":     icons.File("main.py"),
		"pytest":              icons.File("main.py"),
		"remote-jvm":          "expui/run/attachToProcess",
		"rake":                icons.File("Rakefile"),
		"rspec":               icons.File("main.rb"),
		"ruby-script":         icons.File("main.rb"),
		"shell":               icons.File("script.sh"),
		"spring-boot":         "nativeidea/runConfigurations/springBoot",
		"swift-run":           icons.File("main.swift"),
		"swift-test":          icons.File("main.swift"),
		"symfony-server":      icons.File("index.php"),
		"tomcat":              "nativeidea/runConfigurations/tomcat",
		"unity-editor":        "expui/run/attachToProcess",
		"unreal-build":        icons.File("Game.uproject"),
		"unreal-editor":       icons.File("Game.uproject"),
		"vitest":              "expui/nodes/test",
		"xcode-build":         icons.File("main.swift"),
		"zig-run":             icons.File("main.zig"),
		"zig-test":            icons.File("main.zig"),
	}
	if len(wantIcons) != len(got) {
		t.Fatalf("run configuration icon expectations = %d, types = %d", len(wantIcons), len(got))
	}
	for _, option := range runConfigTypeOptions(locales.In("en")) {
		if want, ok := wantIcons[option.id]; !ok || option.icon != want {
			t.Errorf("run configuration icon %q = %q, want %q", option.id, option.icon, want)
		}
		if option.icon.SVG(false, 16) == nil {
			t.Errorf("run configuration icon %q (%s) has no SVG asset", option.id, option.icon)
		}
	}
}

func TestCompoundRunConfigurationExpansionAndCycleCheck(t *testing.T) {
	items := []goRunConfig{
		{ID: "compound:root", TypeID: "compound", CompoundIDs: []string{"go:run", "compound:nested", "go:run", "missing"}},
		{ID: "compound:nested", TypeID: "compound", CompoundIDs: []string{"go:run", "program"}},
		{ID: "go:run", Name: "go run ."},
		{ID: "program", TypeID: "program", Executable: "echo"},
	}
	got := compoundRunConfigurations(items[0], items)
	want := []string{"go:run", "program"}
	ids := make([]string, len(got))
	for i, config := range got {
		ids[i] = config.ID
	}
	if !slices.Equal(ids, want) {
		t.Fatalf("compound children = %v, want %v", ids, want)
	}
	if !compoundWouldCycle("compound:nested", "compound:root", items) {
		t.Fatal("adding the root compound to its nested member did not detect a cycle")
	}
	if compoundWouldCycle("compound:root", "go:run", items) {
		t.Fatal("a regular configuration was incorrectly treated as a cycle")
	}
}

func TestRunConfigurationArgumentQuoting(t *testing.T) {
	args, err := parseRunArguments(`-count=1 "two words" 'three words' "" path\ with\ spaces`)
	if err != nil || strings.Join(args, "|") != "-count=1|two words|three words||path with spaces" {
		t.Fatalf("parsed %q, %v", args, err)
	}
	if _, err := parseRunArguments(`"unfinished`); err == nil {
		t.Fatal("unclosed quote was accepted")
	}
}
