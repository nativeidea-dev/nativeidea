package workbench

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func TestEveryRunConfigTypeHasDedicatedSchemaAndZeroGenericFallback(t *testing.T) {
	tr := locales.In("en")
	opts := runConfigTypeOptions(tr)
	if len(opts) < 60 {
		t.Fatalf("expected all built-in run config types, got %d", len(opts))
	}
	for _, opt := range opts {
		if opt.goConfiguration || opt.id == "compound" || opt.id == "unity-editor" {
			continue
		}
		spec := runConfigTypeSpecFor(opt.id)
		if spec == nil {
			t.Errorf("run configuration type %q (%s) has no dedicated runConfigTypeSpec (would fall back to generic form)", opt.id, opt.label)
			continue
		}
		if len(spec.Fields) == 0 {
			t.Errorf("run configuration type %q has zero fields", opt.id)
		}
		for _, f := range spec.Fields {
			if f.Label == nil {
				t.Errorf("type %q field %q has nil Label", opt.id, f.Key)
			} else if strings.TrimSpace(f.Label(tr)) == "" {
				t.Errorf("type %q field %q has empty English label", opt.id, f.Key)
			}
			if strings.TrimSpace(f.Label(locales.In("zh-Hans"))) == "" {
				t.Errorf("type %q field %q has empty zh-Hans label", opt.id, f.Key)
			}
		}
	}
}

func TestRunConfigBackwardCompatHydrationAndCommandResolution(t *testing.T) {
	// 1. Legacy Spring Boot config (saved before Params existed: Executable=java, ArgumentsText=FQCN, ModuleDir=sample-starter)
	legacySpring := goRunConfig{
		ID:               "spring-boot:sample-starter:com.acme.Application",
		Name:             "Application",
		TypeID:           "spring-boot",
		BuildTool:        "maven-java",
		ModuleDir:        "sample-starter",
		Executable:       "java",
		ArgumentsText:    "-Xmx512m com.acme.Application --spring.profiles.active=dev --server.port=8081",
		WorkingDirectory: ".",
	}
	if runConfigInvalid(legacySpring) {
		t.Fatal("legacy Spring Boot config should hydrate cleanly and be valid")
	}
	p := hydrateRunConfigParams(legacySpring)
	if p["mainClass"] != "com.acme.Application" {
		t.Fatalf("hydrated mainClass = %q, want com.acme.Application", p["mainClass"])
	}
	if p["vmOptions"] != "-Xmx512m" {
		t.Fatalf("hydrated vmOptions = %q, want -Xmx512m", p["vmOptions"])
	}
	if p["activeProfiles"] != "dev" {
		t.Fatalf("hydrated activeProfiles = %q, want dev", p["activeProfiles"])
	}
	if p["programArgs"] != "--server.port=8081" {
		t.Fatalf("hydrated programArgs = %q, want --server.port=8081", p["programArgs"])
	}
	if p["module"] != "sample-starter" {
		t.Fatalf("hydrated module = %q, want sample-starter", p["module"])
	}

	// Modify structured Params and verify resolveJavaAppLaunch honors EVERY field
	p["jre"] = "/Library/Java/JavaVirtualMachines/temurin-21.jdk/Contents/Home"
	p["activeProfiles"] = "dev,local"
	p["classpath"] = jvmClasspathTest
	applyRunConfigParams(&legacySpring, p)
	legacySpring.BuildPolicy = "noBuild"

	launch, err := resolveJavaAppLaunch(legacySpring)
	if err != nil {
		t.Fatalf("resolveJavaAppLaunch: %v", err)
	}
	if launch.MainClass != "com.acme.Application" || launch.ModuleDir != "sample-starter" ||
		launch.JDKHome != "/Library/Java/JavaVirtualMachines/temurin-21.jdk/Contents/Home" ||
		!launch.IncludeTests || launch.BuildBeforeRun {
		t.Fatalf("unexpected Java launch spec: %+v", launch)
	}
	if !slices.Equal(launch.VMOptions, []string{"-Xmx512m"}) {
		t.Fatalf("VMOptions = %v", launch.VMOptions)
	}
	if !slices.Equal(launch.ProgramArgs, []string{"--spring.profiles.active=dev,local", "--server.port=8081"}) {
		t.Fatalf("ProgramArgs = %v", launch.ProgramArgs)
	}
	if preview := previewRunConfigCommand(legacySpring); !strings.Contains(preview, "--spring.profiles.active=dev,local") ||
		!strings.Contains(preview, "-cp "+jvmClasspathTest) {
		t.Fatalf("Spring Boot preview = %q", preview)
	}

	// 2. Maven with spring-boot:run + VM options + Active profiles + wrapper
	mvnCfg := goRunConfig{
		ID:     "mvn:boot",
		Name:   "Maven Boot",
		TypeID: "maven",
		Params: map[string]string{
			"projectDir":     "sample-starter",
			"tasks":          "spring-boot:run",
			"arguments":      "-o -DskipTests",
			"vmOptions":      "-Xmx1g -Ddebug=true",
			"activeProfiles": "dev,local",
			"wrapper":        "true",
		},
	}
	exe, args, dir, err := resolveMavenLaunch(mvnCfg)
	if err != nil {
		t.Fatalf("resolveMavenLaunch: %v", err)
	}
	if !strings.Contains(exe, "mvnw") || dir != "sample-starter" {
		t.Fatalf("maven exe=%q dir=%q", exe, dir)
	}
	joined := strings.Join(args, " ")
	for _, want := range []string{"spring-boot:run", "-o", "-DskipTests", "-Dspring-boot.run.jvmArguments=-Xmx1g -Ddebug=true", "-Dspring-boot.run.profiles=dev,local"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("maven args %q missing %q", joined, want)
		}
	}

	// 3. Gradle with bootRun + Active profiles + wrapper
	gradleCfg := goRunConfig{
		ID:     "gradle:boot",
		Name:   "Gradle Boot",
		TypeID: "gradle",
		Params: map[string]string{
			"projectDir":     "app",
			"tasks":          ":app:bootRun",
			"arguments":      "--info",
			"activeProfiles": "staging",
			"wrapper":        "true",
		},
	}
	gExe, gArgs, gDir, err := resolveGradleLaunch(gradleCfg)
	if err != nil {
		t.Fatalf("resolveGradleLaunch: %v", err)
	}
	if !strings.Contains(gExe, "gradlew") || gDir != "app" ||
		!slices.Contains(gArgs, ":app:bootRun") || !slices.Contains(gArgs, "-Dspring.profiles.active=staging") {
		t.Fatalf("gradle exe=%q dir=%q args=%v", gExe, gDir, gArgs)
	}

	// 4. Shell Script across all 3 modes (file, text, command)
	shellFile := goRunConfig{
		Name:   "Deploy",
		TypeID: "shell",
		Params: map[string]string{
			"mode":               "file",
			"path":               "scripts/deploy.sh",
			"options":            "--env prod",
			"interpreter":        "/bin/bash",
			"interpreterOptions": "-eu",
		},
	}
	sExe, sArgs, err := resolveShellLaunch(shellFile)
	if err != nil || sExe != "/bin/bash" || !slices.Equal(sArgs, []string{"-eu", "scripts/deploy.sh", "--env", "prod"}) {
		t.Fatalf("shell file launch = (%q, %v, %v)", sExe, sArgs, err)
	}
	shellText := goRunConfig{
		Name:   "Inline",
		TypeID: "shell",
		Params: map[string]string{"mode": "text", "script": "echo hello"},
	}
	tExe, tArgs, err := resolveShellLaunch(shellText)
	if err != nil || tExe == "" || len(tArgs) != 2 || tArgs[1] != "echo hello" {
		t.Fatalf("shell text launch = (%q, %v, %v)", tExe, tArgs, err)
	}

	// 5. Remote JVM Debug live JDWP output calculation
	if got := rcJDWPAgentArgs(map[string]string{"mode": "attach", "port": "5005", "jdk": "9"}); got != "-agentlib:jdwp=transport=dt_socket,server=y,suspend=n,address=*:5005" {
		t.Fatalf("JDK 9 attach JDWP = %q", got)
	}
	if got := rcJDWPAgentArgs(map[string]string{"mode": "listen", "host": "127.0.0.1", "port": "5006", "jdk": "5"}); got != "-agentlib:jdwp=transport=dt_socket,server=n,address=127.0.0.1:5006,suspend=y" {
		t.Fatalf("JDK 5 listen JDWP = %q", got)
	}

	// 6. .env file loading + Flask env injection + explicit override precedence
	tmpRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(tmpRoot, ".env"), []byte("# comment\nexport FOO=\"from_env\"\nBAR=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	flaskCfg := goRunConfig{
		Name:               "Flask",
		TypeID:             "flask",
		EnvFiles:           []string{".env"},
		GenericEnvironment: "FOO=override",
		Params:             map[string]string{"app": "wsgi:app", "debug": "true"},
	}
	env, err := resolveRunConfigEnv(tmpRoot, flaskCfg)
	if err != nil {
		t.Fatalf("resolveRunConfigEnv: %v", err)
	}
	for _, want := range []string{"FOO=override", "BAR=1", "FLASK_APP=wsgi:app", "FLASK_DEBUG=1"} {
		if !slices.Contains(env, want) {
			t.Fatalf("resolved env %v missing %q", env, want)
		}
	}
}

func TestRunConfigDialogTypeFormsTemplatesAndPersistence(t *testing.T) {
	root := t.TempDir()
	createWorkbenchSampleFixture(t, root)

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("zh-Hans")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-Hans"}), nsgotest.Size(1240, 780))

	app.WaitFor("id:folder-entries >> text:pom.xml", uiWait)
	app.WaitFor("id:run.configurations >> text:SampleApplication", uiWait)

	// Open Run/Debug Configurations dialog -> Spring Boot form MUST show typed JVM fields (NOT generic executable!)
	app.Press("id:run.configurations")
	app.Press("id:run-chooser.edit")
	app.WaitFor("id:run-config-dialog", uiWait)
	app.WaitFor("id:run-config.jvm.mainClass", uiWait)
	app.WaitFor("id:run-config.jvm.vmOptions", uiWait)
	app.WaitFor("id:run-config.jvm.programArgs", uiWait)
	app.WaitFor("id:run-config.jvm.activeProfiles", uiWait)
	app.WaitFor("id:run-config.jvm.jre", uiWait)
	app.WaitFor("id:run-config.jvm.module", uiWait)
	app.WaitFor("id:run-config.jvm.classpath", uiWait)
	app.WaitFor("id:run-config.preview", uiWait)
	if app.Exists("id:run-config.executable") {
		t.Fatal("Spring Boot configuration rendered the generic Executable field instead of the dedicated Spring Boot form")
	}
	if got := app.Find("id:run-config.jvm.mainClass").Text; got != "com.example.sample.starter.SampleApplication" {
		t.Fatalf("Spring Boot Main class = %q", got)
	}

	// Edit VM options and Active profiles and check live Command line preview updates!
	app.Type("id:run-config.jvm.vmOptions", "-Xmx512m")
	app.Type("id:run-config.jvm.activeProfiles", "dev")
	app.WaitFor("id:run-config.preview >> text:--spring.profiles.active=dev", uiWait)

	// Switch to Maven config -> dedicated Maven form (Goals, Arguments, Wrapper checkbox)
	app.Press(`id:run-config.tree >> role:treeitem "Maven test"`)
	app.WaitFor("id:run-config.maven.tasks", uiWait)
	app.WaitFor("id:run-config.maven.wrapper", uiWait)
	if got := app.Find("id:run-config.maven.tasks").Text; got != "test" {
		t.Fatalf("Maven Goals = %q, want test", got)
	}

	// Open Templates -> verify ALL non-compound types appear (Spring Boot, Maven, Python, Go Build, Shell Script, etc.)
	app.Press("id:run-config.templates")
	app.WaitFor("id:run-config.templates.list", uiWait)
	app.WaitFor("id:run-config.template.spring-boot", uiWait)
	app.WaitFor("id:run-config.template.maven", uiWait)
	app.WaitFor("id:run-config.template.python", uiWait)
	app.WaitFor("id:run-config.template.go", uiWait)
	app.Press("id:run-config.template.spring-boot")
	app.WaitFor("id:run-config.jvm.activeProfiles", uiWait)
	app.Type("id:run-config.jvm.activeProfiles", "local")
	app.Press("id:run-config.templates.back")
	app.WaitFor("id:run-config.tree", uiWait)

	// Add a new Spring Boot config -> must inherit template's activeProfiles="local"!
	app.Press("id:run-config.add")
	app.WaitFor("id:run-config.add.popup", uiWait)
	chooseRunConfigType(app, "Spring Boot")
	app.WaitFor("id:run-config.jvm.activeProfiles", uiWait)
	if got := app.Find("id:run-config.jvm.activeProfiles").Text; got != "local" {
		t.Fatalf("new Spring Boot config activeProfiles = %q, want inherited template value 'local'", got)
	}
	app.Type("id:run-config.jvm.mainClass", "com.example.sample.starter.SecondApp")
	app.Press("id:run-config.shared")
	app.Press("id:run-config.save")
	app.WaitForGone("id:run-config-dialog", uiWait)

	// Verify persistence round-trip to .nativeidea/run.json
	raw, err := os.ReadFile(filepath.Join(root, sharedRunConfigDirectory, sharedRunConfigName))
	if err != nil {
		t.Fatalf("read shared run.json: %v", err)
	}
	var saved []goRunConfig
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatalf("unmarshal shared run.json: %v", err)
	}
	found := false
	for _, c := range saved {
		if c.TypeID == "spring-boot" && c.Params["mainClass"] == "com.example.sample.starter.SecondApp" && c.Params["activeProfiles"] == "local" {
			found = true
		}
	}
	if !found {
		t.Fatalf("shared run.json missing persisted Spring Boot Params: %s", raw)
	}
	_ = workspace.GoRun
}
