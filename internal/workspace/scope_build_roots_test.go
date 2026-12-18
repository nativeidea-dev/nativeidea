package workspace

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestScopeBuildRoots(t *testing.T) {
	for _, tc := range []struct {
		name  string
		parse func(string) []ScopeRoot
		text  string
		want  []ScopeRoot
	}{
		{name: "maven", parse: mavenScopeRoots, text: `<project><build>
			<sourceDirectory>src/java</sourceDirectory>
			<testSourceDirectory>${project.basedir}/test</testSourceDirectory>
			<!-- <sourceDirectory>old</sourceDirectory> -->
			<plugins><plugin><artifactId>build-helper-maven-plugin</artifactId><executions>
			<execution><goals><goal>add-source</goal></goals><configuration><sources>
			<source>gen/main</source><source>${build.dir}/x</source></sources></configuration></execution>
			<execution><goals><goal>add-test-source</goal></goals><configuration><sources>
			<source>gen/test</source><source>../outside</source></sources></configuration></execution>
			</executions></plugin><plugin><configuration><sourceDirectory>no</sourceDirectory></configuration></plugin></plugins>
			</build></project>`, want: []ScopeRoot{{"src/java", "source"}, {"test", "test"}, {"gen/main", "source"}, {"gen/test", "test"}}},
		{name: "gradle-groovy", parse: gradleScopeRoots, text: `sourceSets {
			main { java { srcDirs = ['src/gen', "src/extra"] } resources.srcDir 'conf' }
			integrationTest { java.srcDir(file('it/java')) }
			}
			sourceSets.test.java.srcDirs += 'test-gen'
			// sourceSets.main.java.srcDirs = ['commented']
			/* sourceSets.test.java.srcDir 'commented-test' */
			task foo { srcDir 'not-a-source-set' }`,
			want: []ScopeRoot{{"src/gen", "source"}, {"src/extra", "source"}, {"conf", "resources"}, {"it/java", "test"}, {"test-gen", "test"}}},
		{name: "gradle-kotlin", parse: gradleScopeRoots, text: `sourceSets {
			named("main") { kotlin.srcDirs("gen/kotlin", "$buildDir/x") }
			getByName("test").resources.srcDir("fixtures")
			}
			kotlin { sourceSets { val commonTest by getting { kotlin.srcDir("shared-test") } } }
			sourceSets { named("test") { resources.srcDirs(listOf("test-resources")) } }`,
			want: []ScopeRoot{{"gen/kotlin", "source"}, {"shared-test", "test"}, {"test-resources", "testResources"}}},
		{name: "eclipse", parse: eclipseScopeRoots, text: `<classpath>
			<classpathentry kind="src" path="src"/>
			<classpathentry kind="src" path="test"><attributes><attribute name="test" value="true"/></attributes></classpathentry>
			<classpathentry kind="src" path="/OtherProject"/>
			<classpathentry kind="lib" path="lib/example.jar"/>
			<classpathentry kind="output" path="bin"/>
			</classpath>`, want: []ScopeRoot{{"src", "source"}, {"test", "test"}, {"bin", "excluded"}}},
		{name: "composer", parse: composerScopeRoots, text: `{
			"name": "acme/app",
			"autoload": {"psr-4": {"App\\": "app/", "Library\\": ["lib", "./extra/", null, 2], "Vendor\\": "vendor/acme", "Outside\\": "../outside"}},
			"autoload-dev": {"psr-4": {"Tests\\": "tests/", "Invalid\\": null}}
			}`, want: []ScopeRoot{{"app", "source"}, {"lib", "source"}, {"extra", "source"}, {"tests", "test"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.parse(tc.text); !slices.Equal(got, tc.want) {
				t.Fatalf("roots = %#v, want %#v", got, tc.want)
			}
			if got := tc.parse("unrelated or malformed text"); len(got) != 0 {
				t.Fatalf("invalid metadata acquired roots = %#v", got)
			}
		})
	}
}

func TestScopeBuildRootDiscovery(t *testing.T) {
	root := t.TempDir()
	for name, content := range map[string]string{
		"go.mod":                                  "module fixture\n",
		"nested/src/service/go.mod":               "module service\n",
		"nested/src/service/main.go":              "package main\n",
		"maven/pom.xml":                           `<project><build><testSourceDirectory>${basedir}/checks</testSourceDirectory></build></project>`,
		"maven/checks/A.java":                     "",
		"gradle/build.gradle.kts":                 `sourceSets { named("integrationTest") { java.srcDir("checks") } }`,
		"gradle/checks/A.java":                    "",
		"eclipse/.classpath":                      `<classpath><classpathentry kind="src" path="checks"><attributes><attribute name="test" value="true"/></attributes></classpathentry><classpathentry kind="output" path="bin"/></classpath>`,
		"eclipse/checks/A.java":                   "",
		"eclipse/bin/A.class":                     "",
		"php/composer.json":                       `{"name":"acme/app","autoload-dev":{"psr-4":{"Tests\\":"checks/"}}}`,
		"php/checks/A.php":                        "",
		"game/Assets/Scripts/Game.cs":             "",
		"game/Assets/Plugins/package.json":        "{}",
		"game/ProjectSettings/ProjectVersion.txt": "m_EditorVersion: 6000.1\n",
		"game/Library/PackageCache/go.mod":        "module cache\n",
	} {
		absolute := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(absolute), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(absolute, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := folder.ScopeContext(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"maven/checks/A.java", "gradle/checks/A.java", "eclipse/checks/A.java", "php/checks/A.php"} {
		if DefaultFileColors().FileColor(filepath.Join(root, filepath.FromSlash(name)), ctx, false) != "green" {
			t.Errorf("declared test root missed %s", name)
		}
	}
	for _, name := range []string{"eclipse/bin/A.class", "game/Library/PackageCache/go.mod", "game/Temp/later.txt"} {
		if ctx.InScope("Project Files", filepath.Join(root, filepath.FromSlash(name)), false) {
			t.Errorf("excluded root included %s", name)
		}
	}
	if !slices.Contains(ctx.Modules, ScopeModule{Name: "service", Path: "nested/src/service"}) {
		t.Fatal("top-level Go root suppressed nested src module discovery")
	}
	if !slices.Equal(ctx.GoModules, []string{"", "nested/src/service"}) {
		t.Fatalf("Go modules = %q", ctx.GoModules)
	}
	if slices.ContainsFunc(ctx.Modules, func(module ScopeModule) bool { return module.Path == "game/Assets/Plugins" }) {
		t.Fatal("Unity asset acquired a nested module")
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := folder.ScopeContext(cancelled); err != context.Canceled {
		t.Fatalf("cancelled discovery error = %v", err)
	}
}
