package workbench

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	dapclient "github.com/nativeidea-dev/nativeidea/internal/dap"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func TestWorkbenchIdeaMiscProfileFallbackAndMavenBuildTestDelegation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake mvnw fixture")
	}
	root := t.TempDir()
	pom := `<project xmlns="http://maven.apache.org/POM/4.0.0">
  <modelVersion>4.0.0</modelVersion>
  <groupId>com.example</groupId>
  <artifactId>demo-app</artifactId>
  <version>1.0.0</version>
  <profiles>
    <profile><id>dev_local</id><activation><activeByDefault>true</activeByDefault></activation></profile>
    <profile><id>staging</id></profile>
  </profiles>
</project>`
	writeSearchFixture(t, root, "pom.xml", pom)
	writeSearchFixture(t, root, ".idea/misc.xml", `<?xml version="1.0" encoding="UTF-8"?>
<project version="4">
  <component name="MavenProjectsManager">
    <option name="enabledProfiles"><list><option value="staging" /></list></option>
    <option name="disabledProfiles"><list><option value="dev_local" /><option value="settings_mirror" /></list></option>
  </component>
  <component name="ProjectRootManager" version="2" languageLevel="JDK_1_8" project-jdk-name="corretto-1.8" project-jdk-type="JavaSDK" />
</project>`)
	writeSearchFixture(t, root, "src/main/java/com/example/DemoApplication.java", `package com.example;
import org.springframework.boot.autoconfigure.SpringBootApplication;
@SpringBootApplication
public class DemoApplication { public static void main(String[] args) {} }
`)

	mvnLog := filepath.Join(t.TempDir(), "mvn-delegate.log")
	t.Setenv("DEMO_WB_MVN_LOG", mvnLog)
	mvnwPath := filepath.Join(root, "mvnw")
	if err := os.WriteFile(mvnwPath, []byte("#!/bin/sh\nprintf 'MVN:%s\\n' \"$*\" >> \"$DEMO_WB_MVN_LOG\"\nprintf 'mvn-delegated-ok: %s\\n' \"$*\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1120, 760))

	app.WaitFor("id:folder-entries >> text:pom.xml", uiWait)

	// 1. Without NativeIDEA overrides, effectiveMavenExecutionSettings reads .idea/misc.xml profile defaults.
	eff := readOnUI(app, func() workspace.MavenExecutionSettings {
		return w.effectiveMavenExecutionSettings(root)
	})
	if eff.ActiveProfiles != "staging,!dev_local" {
		t.Fatalf("effectiveMavenExecutionSettings().ActiveProfiles = %q, want %q", eff.ActiveProfiles, "staging,!dev_local")
	}

	// 2. Build Project on Maven project with DelegateBuild=true delegates to `mvnw -P staging,!dev_local compile`.
	app.Post(func() {
		w.updateMavenProjectPreferences(root, func(p *mavenPreferences) {
			p.DelegateBuild = true
			p.RunTestsUsing = "maven"
		})
		w.startJavaBuild(w.project.Get(), false)
	})
	app.WaitFor("id:build-output >> text:mvn-delegated-ok", executionWait)

	// 3. Build Project on pure Maven project with DelegateBuild=false falls through to IDE javac (NOT mvnw).
	app.Post(func() {
		w.updateMavenProjectPreferences(root, func(p *mavenPreferences) {
			p.DelegateBuild = false
		})
		w.startJavaBuild(w.project.Get(), false)
	})
	app.WaitUntil(executionWait, func() bool {
		return readOnUI(app, func() bool {
			b := w.project.Get().executions.build.Get()
			return b != nil && b.config.BuildTool == "javac" && !b.active.Get()
		})
	})

	// 4. JUnit run config with RunTestsUsing="maven" delegates to `mvnw ... test -Dtest=com.example.DemoTest`.
	app.Post(func() {
		w.startExecution(w.project.Get(), goRunConfig{
			ID:               "junit:demo",
			Name:             "DemoTest",
			TypeID:           "junit",
			Executable:       "java",
			ArgumentsText:    "com.example.DemoTest",
			WorkingDirectory: ".",
		})
	})
	app.WaitFor("id:run-output >> text:mvn-delegated-ok", executionWait)

	// 5. First Maven profile toggle materializes .idea/misc.xml defaults and inverts clicked profile.
	app.Post(func() {
		w.toggleMavenProfile(root, workspace.MavenProfile{ID: "staging", Active: true, ActiveByDefault: false})
	})
	afterFirstToggle := readOnUI(app, func() workspace.MavenExecutionSettings {
		return w.effectiveMavenExecutionSettings(root)
	})
	if workspace.NormalizeMavenProfilesKey(afterFirstToggle.ActiveProfiles) != "!dev_local,!staging" {
		t.Fatalf("after first toggle of .idea-enabled staging, ActiveProfiles = %q, want normalized !dev_local,!staging", afterFirstToggle.ActiveProfiles)
	}

	logged, err := os.ReadFile(mvnLog)
	if err != nil {
		t.Fatal(err)
	}
	text := string(logged)
	if !strings.Contains(text, "MVN:-P staging,!dev_local compile") {
		t.Fatalf("startJavaBuild did not delegate to Maven compile with .idea profile:\n%s", text)
	}
	if !strings.Contains(text, "MVN:-P staging,!dev_local test -Dtest=com.example.DemoTest") {
		t.Fatalf("JUnit run did not delegate to Maven test:\n%s", text)
	}
}

func TestBuildMavenJUnitArgsDeduplicatesProjectsAndAddsFailIfNoTests(t *testing.T) {
	// 1. Submodule + test class adds -pl <mod> -am and -DfailIfNoTests=false.
	args, err := buildMavenJUnitArgs("service-api", "com.example.FooTest", nil)
	if err != nil {
		t.Fatalf("buildMavenJUnitArgs: %v", err)
	}
	want := []string{"-pl", "service-api", "-am", "test", "-Dtest=com.example.FooTest", "-DfailIfNoTests=false"}
	if !slices.Equal(args, want) {
		t.Fatalf("args = %v, want %v", args, want)
	}

	// 2. Extra args already containing -pl or --projects must NOT prepend duplicate -pl.
	args2, err := buildMavenJUnitArgs("service-api", "com.example.FooTest", []string{"-pl", "other-mod", "-am"})
	if err != nil {
		t.Fatalf("buildMavenJUnitArgs(existing -pl): %v", err)
	}
	plCount := 0
	for _, a := range args2 {
		if a == "-pl" || strings.HasPrefix(a, "-pl=") || a == "--projects" || strings.HasPrefix(a, "--projects=") {
			plCount++
		}
	}
	if plCount != 1 {
		t.Fatalf("expected exactly one -pl flag, got %d in %v", plCount, args2)
	}
	if !slices.Contains(args2, "-DfailIfNoTests=false") {
		t.Fatalf("expected -DfailIfNoTests=false when -am and -Dtest= present: %v", args2)
	}

	// 3. Respects explicit -DfailIfNoTests=true.
	args3, err := buildMavenJUnitArgs("service-api", "com.example.FooTest", []string{"-DfailIfNoTests=true"})
	if err != nil {
		t.Fatalf("buildMavenJUnitArgs(explicit failIfNoTests): %v", err)
	}
	if slices.Contains(args3, "-DfailIfNoTests=false") {
		t.Fatalf("must not override explicit -DfailIfNoTests=true: %v", args3)
	}

	// 4. Rejects unsafe ModuleDir escaping project root or flag injection.
	for _, bad := range []string{"../outside", "-X", "mod\x00bad"} {
		if _, err := buildMavenJUnitArgs(bad, "FooTest", nil); err == nil {
			t.Fatalf("expected error for unsafe ModuleDir %q", bad)
		}
	}
}

func TestWorkbenchJavaDAPUsesStructuredParamsAndPreparesMavenClasspath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake mvnw/jdk fixture")
	}
	root := t.TempDir()
	pom := `<project xmlns="http://maven.apache.org/POM/4.0.0">
  <modelVersion>4.0.0</modelVersion>
  <groupId>com.example</groupId>
  <artifactId>demo-app</artifactId>
  <version>1.0.0</version>
  <build>
    <plugins>
      <plugin>
        <groupId>org.apache.maven.plugins</groupId>
        <artifactId>maven-compiler-plugin</artifactId>
        <configuration><source>8</source><target>8</target></configuration>
      </plugin>
    </plugins>
  </build>
</project>`
	writeSearchFixture(t, root, "pom.xml", pom)
	writeSearchFixture(t, root, "src/main/java/com/example/DemoApplication.java", `package com.example;
import org.springframework.boot.autoconfigure.SpringBootApplication;
@SpringBootApplication
public class DemoApplication { public static void main(String[] args) {} }
`)

	depJar := filepath.Join(t.TempDir(), "spring-boot-2.0.7.jar")
	if err := os.WriteFile(depJar, []byte("PK"), 0o600); err != nil {
		t.Fatal(err)
	}
	mvnwPath := filepath.Join(root, "mvnw")
	mvnwScript := `#!/bin/sh
mkdir -p target/classes
for a in "$@"; do
  case "$a" in
    -Dmdep.outputFile=*)
      out="${a#-Dmdep.outputFile=}"
      mkdir -p "$(dirname "$out")"
      printf '%s' "` + depJar + `" > "$out"
      ;;
  esac
done
printf 'maven-predebug-compile-ok\n'
exit 0
`
	if err := os.WriteFile(mvnwPath, []byte(mvnwScript), 0o700); err != nil {
		t.Fatal(err)
	}

	jdk8 := createWorkbenchFakeJDK(t, filepath.Join(t.TempDir(), "corretto-8"), "1.8.0_512", "Amazon Corretto", "", "")

	var mu sync.Mutex
	var capturedOpts dapclient.LaunchOptions
	capturedCh := make(chan struct{}, 1)

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.dapClientFactory = func(ctx context.Context, spec dapclient.AdapterSpec, binary string, opts dapclient.LaunchOptions) (*dapclient.Client, error) {
			mu.Lock()
			capturedOpts = opts
			mu.Unlock()
			select {
			case capturedCh <- struct{}{}:
			default:
			}
			return nil, context.Canceled
		}
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1120, 760))

	app.WaitFor("id:folder-entries >> text:pom.xml", uiWait)

	cfg := goRunConfig{
		ID:               "spring-boot:.:com.example.DemoApplication",
		Name:             "DemoApplication",
		TypeID:           "spring-boot",
		BuildTool:        "maven-java",
		ModuleDir:        ".",
		Executable:       "java",
		WorkingDirectory: ".",
		Params: map[string]string{
			"mainClass":      "com.example.DemoApplication",
			"vmOptions":      `-Xmx512m "-Dapp.title=Hello World"`,
			"activeProfiles": "staging",
			"programArgs":    "--server.port=8089",
			"jre":            jdk8,
		},
	}

	// Verify prepareUnifiedDAPPlan honors structured Params and passes vmArgs through BuildArgs (P0-2).
	plan := readOnUI(app, func() unifiedDAPPlan {
		return w.prepareUnifiedDAPPlan(w.project.Get(), cfg)
	})
	if plan.err != nil {
		t.Fatalf("prepareUnifiedDAPPlan err: %v", plan.err)
	}
	if plan.opts.MainClass != "com.example.DemoApplication" {
		t.Fatalf("plan.opts.MainClass = %q, want com.example.DemoApplication", plan.opts.MainClass)
	}
	if _, legacyExtra := plan.opts.Extra["vmArgs"]; legacyExtra {
		t.Fatalf("plan.opts.Extra[vmArgs] must not be used; got %v", plan.opts.Extra["vmArgs"])
	}
	if _, hasAdapterJDK := workspace.LookupEnvSlice(plan.adapterEnv, "JAVA_HOME"); hasAdapterJDK {
		t.Fatalf("plan.adapterEnv must not receive target JDK 8 JAVA_HOME: %v", plan.adapterEnv)
	}
	_, _, builtLaunchArgs, buildErr := plan.spec.BuildArgs(plan.opts)
	if buildErr != nil {
		t.Fatalf("plan.spec.BuildArgs err: %v", buildErr)
	}
	vmArgsStr, _ := builtLaunchArgs["vmArgs"].(string)
	for _, wantTok := range []string{"-Dfile.encoding=UTF-8", "-Xmx512m", `"-Dapp.title=Hello World"`} {
		if !strings.Contains(vmArgsStr, wantTok) {
			t.Fatalf("launchArgs[vmArgs] = %q, missing %q", vmArgsStr, wantTok)
		}
	}
	if !slices.Contains(plan.opts.Arguments, "--spring.profiles.active=staging") ||
		!slices.Contains(plan.opts.Arguments, "--server.port=8089") {
		t.Fatalf("plan.opts.Arguments = %v, want spring profile and server.port", plan.opts.Arguments)
	}

	// Launch DAP and verify pre-debug Maven compile + classpath generation ran before starting adapter,
	// and target JDK 8 JAVA_HOME is injected into opts.Environment (debuggee), NOT adapterEnv (P1-5).
	app.Post(func() {
		w.launchUnifiedDAPNow(w.project.Get(), cfg, nil)
	})
	app.WaitUntil(executionWait, func() bool {
		select {
		case <-capturedCh:
			return true
		default:
			return false
		}
	})

	mu.Lock()
	gotOpts := capturedOpts
	mu.Unlock()
	if !slices.Contains(gotOpts.Classpath, depJar) {
		t.Fatalf("DAP classpath missing Maven dependency JAR %q: %v", depJar, gotOpts.Classpath)
	}
	if !strings.HasPrefix(gotOpts.RuntimeExecutable, jdk8) {
		t.Fatalf("DAP RuntimeExecutable = %q, want under %q", gotOpts.RuntimeExecutable, jdk8)
	}
	if gotJDKHome, ok := workspace.LookupEnvSlice(gotOpts.Environment, "JAVA_HOME"); !ok || gotJDKHome != jdk8 {
		t.Fatalf("DAP debuggee opts.Environment JAVA_HOME = (%q, %v), want (%q, true)", gotJDKHome, ok, jdk8)
	}
	// Verify explicit user JAVA_HOME in run config is respected and not overwritten.
	customJDK := filepath.Join(t.TempDir(), "custom-user-jdk")
	cfgWithCustomEnv := cfg
	cfgWithCustomEnv.GenericEnvironment = "JAVA_HOME=" + customJDK
	app.Post(func() {
		w.launchUnifiedDAPNow(w.project.Get(), cfgWithCustomEnv, nil)
	})
	app.WaitUntil(executionWait, func() bool {
		select {
		case <-capturedCh:
			return true
		default:
			return false
		}
	})
	mu.Lock()
	gotCustomOpts := capturedOpts
	mu.Unlock()
	if gotJDKHome, ok := workspace.LookupEnvSlice(gotCustomOpts.Environment, "JAVA_HOME"); !ok || gotJDKHome != customJDK {
		t.Fatalf("DAP debuggee must respect explicit user JAVA_HOME: got (%q, %v), want (%q, true)", gotJDKHome, ok, customJDK)
	}
}

func TestWorkbenchDAPCancelStopsCleanlyAndBeforeLaunchSnapshotsSignals(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake mvnw fixture")
	}
	root := t.TempDir()
	writeSearchFixture(t, root, "pom.xml", `<project><artifactId>cancel-demo</artifactId></project>`)
	writeSearchFixture(t, root, "src/main/java/com/example/CancelApp.java", `package com.example;
public class CancelApp { public static void main(String[] args) {} }
`)
	mvnw := filepath.Join(root, "mvnw")
	if err := os.WriteFile(mvnw, []byte("#!/bin/sh\necho before-launch-ok\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}

	startedFactory := make(chan struct{}, 1)
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.dapClientFactory = func(ctx context.Context, spec dapclient.AdapterSpec, binary string, opts dapclient.LaunchOptions) (*dapclient.Client, error) {
			select {
			case startedFactory <- struct{}{}:
			default:
			}
			<-ctx.Done()
			return nil, ctx.Err()
		}
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1120, 760))

	app.WaitFor("id:folder-entries >> text:pom.xml", uiWait)

	// 1. BeforeLaunch task executes cleanly under -race using UI-snapshotted settings.
	app.Post(func() {
		w.startExecution(w.project.Get(), goRunConfig{
			ID:               "maven:before-launch",
			Name:             "BeforeLaunchTest",
			TypeID:           "maven",
			Executable:       "mvn",
			ArgumentsText:    "validate",
			WorkingDirectory: ".",
			BeforeLaunch: []runBeforeLaunchTask{
				{Kind: "build"},
			},
		})
	})
	app.WaitFor("id:run-output >> text:before-launch-ok >> nth=0", executionWait)

	// 2. Cancelling launchUnifiedDAPNow finishes with ExecutionStopped, not DebugFailed.
	app.Post(func() {
		w.launchUnifiedDAPNow(w.project.Get(), goRunConfig{
			ID:               "java-app:.:com.example.CancelApp",
			Name:             "CancelApp",
			TypeID:           "application",
			BuildTool:        "maven-java",
			ModuleDir:        ".",
			Executable:       "java",
			WorkingDirectory: ".",
			Params: map[string]string{
				"mainClass": "com.example.CancelApp",
			},
		}, nil)
	})
	app.WaitUntil(executionWait, func() bool {
		select {
		case <-startedFactory:
			return true
		default:
			return false
		}
	})
	app.Post(func() {
		if s := w.project.Get().debug.session.Get(); s != nil {
			s.cancel()
		}
	})
	wantStopped := locales.In("en").ExecutionStopped()
	app.WaitUntil(executionWait, func() bool {
		return readOnUI(app, func() bool {
			s := w.project.Get().debug.session.Get()
			return s != nil && !s.active.Get() && s.status.Get() == wantStopped
		})
	})
}
