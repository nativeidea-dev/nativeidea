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

	// 3. JUnit run config with RunTestsUsing="maven" delegates to `mvnw ... test -Dtest=com.example.DemoTest`.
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
			"vmOptions":      "-Xmx512m",
			"activeProfiles": "staging",
			"programArgs":    "--server.port=8089",
			"jre":            jdk8,
		},
	}

	// Verify prepareUnifiedDAPPlan honors structured Params (mainClass, vmOptions, activeProfiles, programArgs, jre).
	plan := readOnUI(app, func() unifiedDAPPlan {
		return w.prepareUnifiedDAPPlan(w.project.Get(), cfg)
	})
	if plan.err != nil {
		t.Fatalf("prepareUnifiedDAPPlan err: %v", plan.err)
	}
	if plan.opts.MainClass != "com.example.DemoApplication" {
		t.Fatalf("plan.opts.MainClass = %q, want com.example.DemoApplication", plan.opts.MainClass)
	}
	if plan.opts.Extra["vmArgs"] != "-Xmx512m" {
		t.Fatalf("plan.opts.Extra[vmArgs] = %v, want -Xmx512m", plan.opts.Extra["vmArgs"])
	}
	if !slices.Contains(plan.opts.Arguments, "--spring.profiles.active=staging") ||
		!slices.Contains(plan.opts.Arguments, "--server.port=8089") {
		t.Fatalf("plan.opts.Arguments = %v, want spring profile and server.port", plan.opts.Arguments)
	}

	// Launch DAP and verify pre-debug Maven compile + classpath generation ran before starting adapter.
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
}
