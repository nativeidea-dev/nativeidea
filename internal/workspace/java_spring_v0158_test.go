package workspace

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSpringBeanInjectionAndAOPGutterResolution(t *testing.T) {
	files := []endpointSourceFile{
		{
			rel: "src/main/java/com/example/UserRepository.java",
			ext: ".java",
			text: `package com.example;
public interface UserRepository {
    void save(String name);
}
`,
		},
		{
			rel: "src/main/java/com/example/JdbcUserRepository.java",
			ext: ".java",
			text: `package com.example;
import org.springframework.stereotype.Repository;

@Repository("jdbcRepo")
public class JdbcUserRepository implements UserRepository {
    public void save(String name) {}
}
`,
		},
		{
			rel: "src/main/java/com/example/AppConfig.java",
			ext: ".java",
			text: `package com.example;
import org.springframework.context.annotation.Bean;
import org.springframework.context.annotation.Configuration;

@Configuration
public class AppConfig {
    @Bean
    public AuditClient auditClient() {
        return new AuditClient();
    }
}
`,
		},
		{
			rel: "src/main/java/com/example/UserService.java",
			ext: ".java",
			text: `package com.example;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.stereotype.Service;

@Service
public class UserService {
    @Autowired
    private AuditClient auditClient;

    private final UserRepository repo;

    public UserService(UserRepository repo) {
        this.repo = repo;
    }

    @Audited
    public void createUser(String name) {
        repo.save(name);
    }
}
`,
		},
		{
			rel: "src/main/java/com/example/LoggingAspect.java",
			ext: ".java",
			text: `package com.example;
import org.aspectj.lang.annotation.Aspect;
import org.aspectj.lang.annotation.Before;
import org.aspectj.lang.annotation.Around;
import org.aspectj.lang.annotation.Pointcut;
import org.springframework.stereotype.Component;

@Aspect
@Component
public class LoggingAspect {
    @Pointcut("execution(* com.example.UserService.create*(..))")
    public void serviceCreate() {}

    @Before("serviceCreate()")
    public void logBefore() {}

    @Around("@annotation(Audited)")
    public Object auditAround() { return null; }
}
`,
		},
	}

	model := AnalyzeSpringSources(files)
	if len(model.Beans) < 4 {
		t.Fatalf("discovered %d Spring beans, want >= 4: %+v", len(model.Beans), model.Beans)
	}

	// Verify JdbcUserRepository bean has gutter marker navigating to UserService constructor injection.
	repoMarkers := SpringGutterMarkersForFile(model, "src/main/java/com/example/JdbcUserRepository.java")
	foundRepoToInj := false
	for _, m := range repoMarkers {
		if m.Kind == SpringGutterBean {
			for _, tgt := range m.Targets {
				if tgt.File == "src/main/java/com/example/UserService.java" && strings.Contains(tgt.Label, "UserService.repo") {
					foundRepoToInj = true
				}
			}
		}
	}
	if !foundRepoToInj {
		t.Fatalf("expected JdbcUserRepository bean gutter to link to UserService constructor injection, got %+v", repoMarkers)
	}

	// Verify UserService has injection markers (field -> AppConfig.@Bean, constructor -> JdbcUserRepository)
	// and AOP target marker (-> LoggingAspect.logBefore & LoggingAspect.auditAround).
	svcMarkers := SpringGutterMarkersForFile(model, "src/main/java/com/example/UserService.java")
	var hasBeanInj, hasCtorInj, hasAOPTarget bool
	for _, m := range svcMarkers {
		switch m.Kind {
		case SpringGutterInjection:
			for _, tgt := range m.Targets {
				if tgt.File == "src/main/java/com/example/AppConfig.java" {
					hasBeanInj = true
				}
				if tgt.File == "src/main/java/com/example/JdbcUserRepository.java" {
					hasCtorInj = true
				}
			}
		case SpringGutterAOPTarget:
			if len(m.Targets) >= 2 {
				hasAOPTarget = true
			}
		}
	}
	if !hasBeanInj || !hasCtorInj || !hasAOPTarget {
		t.Fatalf("UserService markers incomplete: beanInj=%v ctorInj=%v aopTarget=%v markers=%+v",
			hasBeanInj, hasCtorInj, hasAOPTarget, svcMarkers)
	}

	// Verify LoggingAspect advices resolve to UserService.createUser.
	aspectMarkers := SpringGutterMarkersForFile(model, "src/main/java/com/example/LoggingAspect.java")
	adviceCount := 0
	for _, m := range aspectMarkers {
		if m.Kind == SpringGutterAOPAdvice {
			for _, tgt := range m.Targets {
				if tgt.File == "src/main/java/com/example/UserService.java" && strings.Contains(tgt.Label, "UserService.createUser") {
					adviceCount++
				}
			}
		}
	}
	if adviceCount < 2 {
		t.Fatalf("expected >= 2 AOP advice markers pointing to UserService.createUser, got %d (%+v)", adviceCount, aspectMarkers)
	}
}

func TestSpringEndpointsInheritedFromInterfacesAndBaseControllers(t *testing.T) {
	dir := t.TempDir()
	writeFile := func(rel, body string) {
		t.Helper()
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeFile("src/main/java/com/example/OrderApi.java", `package com.example;
import org.springframework.web.bind.annotation.*;
@RequestMapping("/api/v1/orders")
public interface OrderApi {
    @GetMapping("/{id}")
    String getOrder(String id);
}
`)
	writeFile("src/main/java/com/example/OrderController.java", `package com.example;
import org.springframework.web.bind.annotation.RestController;
@RestController
public class OrderController implements OrderApi {
    @Override
    public String getOrder(String id) { return id; }
}
`)
	writeFile("src/main/java/com/example/BaseHealthController.java", `package com.example;
import org.springframework.web.bind.annotation.GetMapping;
public abstract class BaseHealthController {
    @GetMapping("/health")
    public String health() { return "ok"; }
}
`)
	writeFile("src/main/java/com/example/AdminHealthController.java", `package com.example;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RestController;
@RestController
@RequestMapping("/admin")
public class AdminHealthController extends BaseHealthController {}
`)

	folder, err := OpenFolder(dir)
	if err != nil {
		t.Fatal(err)
	}
	endpoints, err := DiscoverEndpoints(context.Background(), folder, nil)
	if err != nil {
		t.Fatal(err)
	}
	var gotOrder, gotHealth bool
	for _, ep := range endpoints {
		if ep.Method == "GET" && ep.Path == "/api/v1/orders/{id}" && ep.Handler == "OrderController.getOrder" &&
			ep.File == "src/main/java/com/example/OrderController.java" {
			gotOrder = true
		}
		if ep.Method == "GET" && ep.Path == "/admin/health" && ep.Handler == "AdminHealthController.health" {
			gotHealth = true
		}
	}
	if !gotOrder || !gotHealth {
		t.Fatalf("missing inherited Spring routes: gotOrder=%v gotHealth=%v endpoints=%+v", gotOrder, gotHealth, endpoints)
	}
}

func TestMavenConfigConditionalProfilesSourceEncodingAndEffectiveRepo(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".mvn"), 0o755); err != nil {
		t.Fatal(err)
	}
	// .mvn/maven.config sets property env=staging, activates -Pcfg-prof, and sets local repo override.
	customRepo := filepath.Join(dir, "custom-m2-repo")
	mvnConfig := "# Project Maven defaults\n-Denv=staging\n-Pcfg-prof\n-Dmaven.repo.local=" + customRepo + "\n-T 2C\n-U\n"
	if err := os.WriteFile(filepath.Join(dir, ".mvn", "maven.config"), []byte(mvnConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "marker.flag"), []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Create a system-scope JAR and a multi-module child POM.
	sysJar := filepath.Join(dir, "vendor", "legacy.jar")
	if err := os.MkdirAll(filepath.Dir(sysJar), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sysJar, []byte("PK\x05\x06"+strings.Repeat("\x00", 18)), 0o600); err != nil {
		t.Fatal(err)
	}
	modDir := filepath.Join(dir, "service-core")
	if err := os.MkdirAll(filepath.Join(modDir, "target", "classes"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modDir, "pom.xml"), []byte(`<?xml version="1.0"?>
<project>
  <artifactId>service-core</artifactId>
  <dependencies>
    <dependency>
      <groupId>com.legacy</groupId>
      <artifactId>legacy-sdk</artifactId>
      <version>1.0</version>
      <scope>system</scope>
      <systemPath>${project.basedir}/../vendor/legacy.jar</systemPath>
    </dependency>
  </dependencies>
</project>`), 0o600); err != nil {
		t.Fatal(err)
	}

	pomXML := `<?xml version="1.0"?>
<project>
  <groupId>com.example</groupId>
  <artifactId>parent-app</artifactId>
  <version>2.0.0</version>
  <packaging>pom</packaging>
  <properties>
    <project.build.sourceEncoding>ISO-8859-1</project.build.sourceEncoding>
  </properties>
  <modules>
    <module>service-core</module>
  </modules>
  <profiles>
    <profile>
      <id>prop-profile</id>
      <activation>
        <property>
          <name>env</name>
          <value>staging</value>
        </property>
      </activation>
    </profile>
    <profile>
      <id>file-profile</id>
      <activation>
        <file>
          <exists>marker.flag</exists>
        </file>
      </activation>
    </profile>
    <profile>
      <id>jdk21-profile</id>
      <activation>
        <jdk>[17,)</jdk>
      </activation>
    </profile>
    <profile>
      <id>os-profile</id>
      <activation>
        <os>
          <family>unix</family>
        </os>
      </activation>
    </profile>
    <profile>
      <id>cfg-prof</id>
    </profile>
    <profile>
      <id>default-only</id>
      <activation>
        <activeByDefault>true</activeByDefault>
      </activation>
    </profile>
  </profiles>
</project>`
	if err := os.WriteFile(filepath.Join(dir, "pom.xml"), []byte(pomXML), 0o600); err != nil {
		t.Fatal(err)
	}

	folder, err := OpenFolder(dir)
	if err != nil {
		t.Fatal(err)
	}
	actCtx := MavenProfileActivationContext{
		ProjectDir: dir,
		JDKVersion: "21.0.5",
		OSName:     "mac os x",
		OSFamily:   "mac",
		OSArch:     "arm64",
	}
	model, err := folder.InspectMavenProjectWithOptions(actCtx, MavenExecutionSettings{})
	if err != nil {
		t.Fatal(err)
	}
	if model.SourceEncoding != "ISO-8859-1" {
		t.Fatalf("SourceEncoding = %q, want ISO-8859-1", model.SourceEncoding)
	}
	if model.EffectiveLocalRepo != filepath.Clean(customRepo) {
		t.Fatalf("EffectiveLocalRepo = %q, want %q", model.EffectiveLocalRepo, filepath.Clean(customRepo))
	}
	for _, wantActive := range []string{"prop-profile", "file-profile", "jdk21-profile", "os-profile", "cfg-prof"} {
		if !slices.Contains(model.ActiveProfiles, wantActive) {
			t.Errorf("expected profile %q active, got active=%v", wantActive, model.ActiveProfiles)
		}
	}
	if slices.Contains(model.ActiveProfiles, "default-only") {
		t.Errorf("activeByDefault profile should not activate when other profiles are active: %v", model.ActiveProfiles)
	}

	// Verify effective local repository precedence: explicit setting > .mvn/maven.config > settings.xml > default.
	settingsXML := filepath.Join(dir, "user-settings.xml")
	xmlRepo := filepath.Join(dir, "xml-repo")
	if err := os.WriteFile(settingsXML, []byte("<settings><localRepository>"+xmlRepo+"</localRepository></settings>"), 0o600); err != nil {
		t.Fatal(err)
	}
	repoFromConfig, srcConfig := ResolveEffectiveMavenLocalRepository(dir, MavenExecutionSettings{UserSettings: settingsXML})
	if repoFromConfig != filepath.Clean(customRepo) || srcConfig != ".mvn/maven.config" {
		t.Fatalf("expected .mvn/maven.config repo %q, got %q (%s)", customRepo, repoFromConfig, srcConfig)
	}
	overrideRepo := filepath.Join(dir, "ide-override-repo")
	repoFromIDE, srcIDE := ResolveEffectiveMavenLocalRepository(dir, MavenExecutionSettings{LocalRepository: overrideRepo})
	if repoFromIDE != filepath.Clean(overrideRepo) || srcIDE != "Maven settings" {
		t.Fatalf("expected explicit IDE repo %q, got %q (%s)", overrideRepo, repoFromIDE, srcIDE)
	}

	// Verify multi-module target/classes and system-scope JAR appear in launch classpath.
	layout, err := folder.ResolveJavaProjectClasspath(JavaBuildOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if layout.SourceEncoding != "ISO-8859-1" {
		t.Fatalf("layout.SourceEncoding = %q, want ISO-8859-1", layout.SourceEncoding)
	}
	wantModClasses := filepath.Join(modDir, "target", "classes")
	if !slices.Contains(layout.MainClasspath, wantModClasses) {
		t.Errorf("MainClasspath missing multi-module classes %q: %v", wantModClasses, layout.MainClasspath)
	}
	if !slices.Contains(layout.MainClasspath, filepath.Clean(sysJar)) {
		t.Errorf("MainClasspath missing system-scope JAR %q: %v", sysJar, layout.MainClasspath)
	}
}

func TestGradleIsolatedProjectsWARAndAnnotationGeneratedSources(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "settings.gradle.kts"), []byte(`rootProject.name = "iso-demo"
include(":web", ":core")
`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "gradle.properties"), []byte("org.gradle.unsafe.isolated-projects=true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "build.gradle.kts"), []byte(`plugins {
    java
    id("war")
}
dependencies {
    annotationProcessor("org.mapstruct:mapstruct-processor:1.5.5.Final")
}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	genDir := filepath.Join(dir, "build", "generated", "sources", "annotationProcessor", "java", "main", "com", "example")
	if err := os.MkdirAll(genDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(genDir, "GeneratedMapper.java"), []byte("package com.example;\npublic class GeneratedMapper {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	folder, err := OpenFolder(dir)
	if err != nil {
		t.Fatal(err)
	}
	model, err := folder.InspectGradleProject()
	if err != nil {
		t.Fatal(err)
	}
	if !model.IsolatedProjects {
		t.Fatal("expected model.IsolatedProjects = true from gradle.properties")
	}
	if !model.HasWarPlugin {
		t.Fatal("expected model.HasWarPlugin = true")
	}
	if !model.AnnotationProcessors || len(model.GeneratedSourceDirs) == 0 {
		t.Fatalf("expected annotation-generated source dir detected, got %+v", model.GeneratedSourceDirs)
	}
	hasWarTask := false
	for _, g := range model.TaskGroups {
		for _, task := range g.Tasks {
			if task.Name == "war" {
				hasWarTask = true
			}
		}
	}
	if !hasWarTask {
		t.Fatal("expected 'war' task in GradleProjectModel.TaskGroups")
	}

	// Verify Isolated Projects CLI argv construction.
	args := GradleArguments(GradleExecutionSettings{}, dir, []string{"test"})
	if !slices.Contains(args, "-Dorg.gradle.unsafe.isolated-projects=true") {
		t.Fatalf("GradleArguments missing isolated-projects flag: %v", args)
	}
	warArgs := GradleTaskArgumentsForIsolatedProjects("web", "war", true, nil)
	if !slices.Equal(warArgs, []string{"-Dorg.gradle.unsafe.isolated-projects=true", ":web:war"}) {
		t.Fatalf("GradleTaskArgumentsForIsolatedProjects = %v", warArgs)
	}

	// Verify ResolveJavaProjectClasspath includes annotation-generated sources.
	layout, err := folder.ResolveJavaProjectClasspath(JavaBuildOptions{})
	if err != nil {
		t.Fatal(err)
	}
	wantGen := filepath.Join(dir, "build", "generated", "sources", "annotationProcessor", "java", "main")
	if !slices.Contains(layout.GeneratedSourceDirs, wantGen) || !slices.Contains(layout.MainSourceDirs, wantGen) {
		t.Fatalf("expected generated source dir %q in layout: gen=%v main=%v", wantGen, layout.GeneratedSourceDirs, layout.MainSourceDirs)
	}
}

func TestJavaClassDecompilationAndJarBrowsing(t *testing.T) {
	// 1. FormatDecompiledJavaClass wraps javap output cleanly.
	formatted := FormatDecompiledJavaClass("/tmp/target/classes/com/example/Demo.class", "public class com.example.Demo {\n  public Demo();\n}")
	if !strings.Contains(formatted, "// Decompiled .class file (read-only view via javap -c -p)") ||
		!strings.Contains(formatted, "public class com.example.Demo") {
		t.Fatalf("unexpected formatted decompilation:\n%s", formatted)
	}

	// 2. Pure-Go JVM binary classfile decompiler handles valid synthetic .class bytes (major 65 = Java 21).
	classBytes := buildSyntheticClassFile("com/example/Hello", "java/lang/Object")
	binaryView, err := InspectJavaClassBinary(classBytes, "Hello.class")
	if err != nil {
		t.Fatalf("InspectJavaClassBinary failed: %v", err)
	}
	if !strings.Contains(binaryView, "Java 21") || !strings.Contains(binaryView, "package com.example;") || !strings.Contains(binaryView, "public class Hello") {
		t.Fatalf("unexpected binary class view:\n%s", binaryView)
	}

	// 3. Trusted DecompileJavaClass with fake javap script uses `javap -c -p`.
	if runtime.GOOS != "windows" {
		jdkDir := t.TempDir()
		binDir := filepath.Join(jdkDir, "bin")
		if err := os.MkdirAll(binDir, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, tool := range []string{"java", "javac"} {
			if err := os.WriteFile(filepath.Join(binDir, tool), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		javapScript := "#!/bin/sh\nprintf 'Compiled from \"Hello.java\"\\npublic class com.example.Hello {\\n  Code:\\n    0: return\\n}\\n'\n"
		if err := os.WriteFile(filepath.Join(binDir, "javap"), []byte(javapScript), 0o755); err != nil {
			t.Fatal(err)
		}
		classPath := filepath.Join(t.TempDir(), "Hello.class")
		if err := os.WriteFile(classPath, classBytes, 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := DecompileJavaClass(context.Background(), jdkDir, classPath, true)
		if err != nil {
			t.Fatalf("DecompileJavaClass failed: %v", err)
		}
		if !strings.Contains(out, "javap -c -p") || !strings.Contains(out, "0: return") {
			t.Fatalf("expected javap bytecode output, got:\n%s", out)
		}
		// Untrusted falls back to safe binary inspection without executing javap.
		untrustedOut, err := DecompileJavaClass(context.Background(), jdkDir, classPath, false)
		if err != nil {
			t.Fatalf("untrusted DecompileJavaClass failed: %v", err)
		}
		if !strings.Contains(untrustedOut, "Java 21") || strings.Contains(untrustedOut, "javap -c -p") {
			t.Fatalf("untrusted decompile should not run javap, got:\n%s", untrustedOut)
		}
	}

	// 4. JAR entry listing, reading, and sibling -sources.jar resolution.
	jarDir := t.TempDir()
	binJar := filepath.Join(jarDir, "demo-1.0.jar")
	srcJar := filepath.Join(jarDir, "demo-1.0-sources.jar")
	createTestZip(t, binJar, map[string][]byte{"com/example/Hello.class": classBytes})
	createTestZip(t, srcJar, map[string][]byte{"com/example/Hello.java": []byte("package com.example;\npublic class Hello {}\n")})

	if found := LocateDependencySourcesJar(binJar); found != srcJar {
		t.Fatalf("LocateDependencySourcesJar = %q, want %q", found, srcJar)
	}
	entries, err := ListJarEntries(srcJar, 50)
	if err != nil || !slices.Equal(entries, []string{"com/example/Hello.java"}) {
		t.Fatalf("ListJarEntries = %v, err=%v", entries, err)
	}
	content, err := ReadJarEntry(srcJar, "com/example/Hello.java")
	if err != nil || !strings.Contains(string(content), "public class Hello") {
		t.Fatalf("ReadJarEntry = %q, err=%v", string(content), err)
	}
}

func TestSingleJavaFileRunAndImportOnDemandThreshold(t *testing.T) {
	// OptimizeJavaImports respects ClassCountToUseImportOnDemand.
	src := `package com.example;

import java.util.List;
import java.util.Map;
import java.util.Set;

public class Demo {}
`
	opts := DefaultJavaFormatOptions()
	opts.ClassCountToUseImportOnDemand = 3
	rewritten := OptimizeJavaImports(src, opts)
	if !strings.Contains(rewritten, "import java.util.*;") {
		t.Fatalf("expected star import with threshold 3, got:\n%s", rewritten)
	}

	if runtime.GOOS == "windows" {
		return
	}
	dir := t.TempDir()
	javaFile := filepath.Join(dir, "Script.java")
	if err := os.WriteFile(javaFile, []byte("public class Script {\n  public static void main(String[] args) { System.out.println(\"ok\"); }\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	lines := DetectJavaMainMethods("public class Script {\n  public static void main(String[] args) {}\n}\n")
	if !slices.Equal(lines, []int{1}) {
		t.Fatalf("DetectJavaMainMethods = %v, want [1]", lines)
	}

	jdkDir := t.TempDir()
	binDir := filepath.Join(jdkDir, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	logFile := filepath.Join(t.TempDir(), "single-java.log")
	javaStub := "#!/bin/sh\nprintf 'ARGS:%s\\n' \"$*\" > " + logFile + "\nprintf 'ran single java file\\n'\n"
	if err := os.WriteFile(filepath.Join(binDir, "java"), []byte(javaStub), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "javac"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	folder, err := OpenFolder(dir)
	if err != nil {
		t.Fatal(err)
	}
	var output strings.Builder
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err = folder.RunSingleJavaFile(ctx, SingleJavaFileRunOptions{
		JDKHome:     jdkDir,
		FilePath:    "Script.java",
		ProgramArgs: []string{"--flag"},
	}, func(ev GoEvent) {
		output.WriteString(ev.Output)
	})
	if err != nil {
		t.Fatalf("RunSingleJavaFile failed: %v", err)
	}
	logged, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(logged), "Script.java --flag") {
		t.Fatalf("expected single-file java args, got %q", string(logged))
	}
}

func buildSyntheticClassFile(thisInternalName, superInternalName string) []byte {
	var b bytes.Buffer
	_ = binary.Write(&b, binary.BigEndian, uint32(0xCAFEBABE))
	_ = binary.Write(&b, binary.BigEndian, uint16(0))  // minor
	_ = binary.Write(&b, binary.BigEndian, uint16(65)) // major = Java 21
	_ = binary.Write(&b, binary.BigEndian, uint16(5))  // cp_count = 4 entries + 1
	// #1 Utf8 thisInternalName
	b.WriteByte(1)
	_ = binary.Write(&b, binary.BigEndian, uint16(len(thisInternalName)))
	b.WriteString(thisInternalName)
	// #2 Class -> #1
	b.WriteByte(7)
	_ = binary.Write(&b, binary.BigEndian, uint16(1))
	// #3 Utf8 superInternalName
	b.WriteByte(1)
	_ = binary.Write(&b, binary.BigEndian, uint16(len(superInternalName)))
	b.WriteString(superInternalName)
	// #4 Class -> #3
	b.WriteByte(7)
	_ = binary.Write(&b, binary.BigEndian, uint16(3))

	_ = binary.Write(&b, binary.BigEndian, uint16(0x0021)) // ACC_PUBLIC | ACC_SUPER
	_ = binary.Write(&b, binary.BigEndian, uint16(2))      // this_class = #2
	_ = binary.Write(&b, binary.BigEndian, uint16(4))      // super_class = #4
	_ = binary.Write(&b, binary.BigEndian, uint16(0))      // interfaces_count
	_ = binary.Write(&b, binary.BigEndian, uint16(0))      // fields_count
	_ = binary.Write(&b, binary.BigEndian, uint16(0))      // methods_count
	return b.Bytes()
}

func createTestZip(t *testing.T, zipPath string, files map[string][]byte) {
	t.Helper()
	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
}
