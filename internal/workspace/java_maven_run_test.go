package workspace

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func createMultiModuleSampleFixture(t *testing.T, root string) {
	t.Helper()
	writeFile := func(rel, content string) {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	writeFile("pom.xml", `<project xmlns="http://maven.apache.org/POM/4.0.0">
  <modelVersion>4.0.0</modelVersion>
  <groupId>com.example.sample</groupId>
  <artifactId>sample</artifactId>
  <version>1.0.0-SNAPSHOT</version>
  <packaging>pom</packaging>
  <properties>
    <maven.compiler.source>17</maven.compiler.source>
    <maven.compiler.target>17</maven.compiler.target>
    <project.build.sourceEncoding>UTF-8</project.build.sourceEncoding>
  </properties>
  <modules>
    <module>sample-common</module>
    <module>sample-starter</module>
  </modules>
</project>
`)
	writeFile("sample-common/pom.xml", `<project xmlns="http://maven.apache.org/POM/4.0.0">
  <modelVersion>4.0.0</modelVersion>
  <parent>
    <groupId>com.example.sample</groupId>
    <artifactId>sample</artifactId>
    <version>1.0.0-SNAPSHOT</version>
  </parent>
  <artifactId>sample-common</artifactId>
</project>
`)
	writeFile("sample-starter/pom.xml", `<project xmlns="http://maven.apache.org/POM/4.0.0">
  <modelVersion>4.0.0</modelVersion>
  <parent>
    <groupId>com.example.sample</groupId>
    <artifactId>sample</artifactId>
    <version>1.0.0-SNAPSHOT</version>
  </parent>
  <artifactId>sample-starter</artifactId>
  <dependencies>
    <dependency>
      <groupId>com.example.sample</groupId>
      <artifactId>sample-common</artifactId>
      <version>1.0.0-SNAPSHOT</version>
    </dependency>
  </dependencies>
</project>
`)
	writeFile("sample-common/src/main/java/com/example/sample/common/Greeting.java", `package com.example.sample.common;

public class Greeting {
    public static String message() {
        return "来自 sample-common 的问候";
    }
}
`)
	// Define lightweight @SpringBootApplication marker in sample-common so real javac/mvn compiles cleanly offline.
	writeFile("sample-common/src/main/java/org/springframework/boot/autoconfigure/SpringBootApplication.java", `package org.springframework.boot.autoconfigure;

import java.lang.annotation.Retention;
import java.lang.annotation.RetentionPolicy;

@Retention(RetentionPolicy.RUNTIME)
public @interface SpringBootApplication {}
`)
	writeFile("sample-starter/src/main/java/com/example/sample/starter/SampleApplication.java", `package com.example.sample.starter;

import com.example.sample.common.Greeting;
import org.springframework.boot.autoconfigure.SpringBootApplication;

@SpringBootApplication
public class SampleApplication {
    public static void main(String[] args) {
        System.out.println("SAMPLE_STARTED:" + Greeting.message());
    }
}
`)
}

func TestMultiModuleMavenDiscoveryCommandsClasspathAndArgFile(t *testing.T) {
	root := t.TempDir()
	createMultiModuleSampleFixture(t, root)

	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}

	// 1. DiscoverJavaRunTargets finds SampleApplication as Spring Boot in sample-starter.
	targets := folder.DiscoverJavaRunTargets(context.Background())
	if len(targets) != 1 {
		t.Fatalf("DiscoverJavaRunTargets() = %+v, want 1 target", targets)
	}
	got := targets[0]
	if got.ClassName != "com.example.sample.starter.SampleApplication" ||
		got.SimpleName != "SampleApplication" ||
		got.ModuleDir != "sample-starter" ||
		!got.IsSpringBoot ||
		got.BuildSystem != "maven" {
		t.Fatalf("discovered target = %+v", got)
	}

	// 2. ResolveJavaSourceModule distinguishes Maven module sources from standalone root .java files.
	modInfo := folder.ResolveJavaSourceModule("sample-starter/src/main/java/com/example/sample/starter/SampleApplication.java")
	if !modInfo.InBuildModule || modInfo.BuildSystem != "maven" || modInfo.ModuleDir != "sample-starter" || modInfo.RootBuildDir != "." {
		t.Fatalf("ResolveJavaSourceModule(SampleApplication) = %+v", modInfo)
	}
	standalone := folder.ResolveJavaSourceModule("Scratch.java")
	if standalone.InBuildModule {
		t.Fatalf("ResolveJavaSourceModule(Scratch.java) = %+v, want InBuildModule=false", standalone)
	}

	// 3. ResolveMavenModuleContext auto-detects sample-starter from MainClass and lists sample-common as sibling.
	mCtx, err := folder.ResolveMavenModuleContext("", "com.example.sample.starter.SampleApplication")
	if err != nil {
		t.Fatal(err)
	}
	if !mCtx.IsMultiModule || mCtx.RootPomDir != "." || mCtx.OwningModuleDir != "sample-starter" || !slices.Equal(mCtx.SiblingModules, []string{"sample-common"}) {
		t.Fatalf("ResolveMavenModuleContext() = %+v", mCtx)
	}

	// 4. Multi-module Maven compile command uses `-pl sample-starter -am compile`.
	compileDir, compileArgs := BuildMavenCompileArgs(mCtx, MavenExecutionSettings{}, false)
	if compileDir != "." || !slices.Equal(compileArgs, []string{"-pl", "sample-starter", "-am", "compile"}) {
		t.Fatalf("BuildMavenCompileArgs() = (%q, %v)", compileDir, compileArgs)
	}

	// 5. Multi-module Maven classpath command uses `-pl sample-starter -am compile dependency:build-classpath ...`.
	cpDir, cpArgs := BuildMavenClasspathArgs(mCtx, MavenExecutionSettings{}, "", "runtime", true)
	wantCPArgs := []string{
		"-pl", "sample-starter", "-am", "compile",
		"dependency:build-classpath",
		"-Dmdep.outputFile=target/nativeidea-runtime-cp.txt",
		"-DincludeScope=runtime",
	}
	if cpDir != "." || !slices.Equal(cpArgs, wantCPArgs) {
		t.Fatalf("BuildMavenClasspathArgs() = (%q, %v), want %v", cpDir, cpArgs, wantCPArgs)
	}

	// 6. AssembleMavenRuntimeClasspath places owning target/classes + sibling target/classes ahead of dependency JARs.
	depCP := `D:\m2\org\springframework\spring-boot-3.2.jar;D:\Program Files\libs\lombok 1.18.jar`
	entries := AssembleMavenRuntimeClasspath(root, mCtx, false, depCP, nil)
	wantStarterClasses := filepath.Join(root, "sample-starter", "target", "classes")
	wantCommonClasses := filepath.Join(root, "sample-common", "target", "classes")
	if len(entries) != 4 ||
		entries[0] != wantStarterClasses ||
		entries[1] != wantCommonClasses ||
		entries[2] != `D:\m2\org\springframework\spring-boot-3.2.jar` ||
		entries[3] != `D:\Program Files\libs\lombok 1.18.jar` {
		t.Fatalf("AssembleMavenRuntimeClasspath() = %#v", entries)
	}

	// 7. Windows-safe @argfile escapes backslashes and preserves spaces cleanly.
	winCP := `D:\git\My Project\sample-starter\target\classes;D:\git\My Project\sample-common\target\classes;C:\Users\My User\.m2\spring-boot.jar`
	argText := FormatJavaArgFile(winCP)
	wantArgText := "-cp\n\"D:\\\\git\\\\My Project\\\\sample-starter\\\\target\\\\classes;D:\\\\git\\\\My Project\\\\sample-common\\\\target\\\\classes;C:\\\\Users\\\\My User\\\\.m2\\\\spring-boot.jar\"\n"
	if argText != wantArgText {
		t.Fatalf("FormatJavaArgFile() =\n%s\nwant:\n%s", argText, wantArgText)
	}

	// 8. Java launch args include UTF-8 encoding properties + @argfile + FQCN.
	launchArgs := BuildMavenJavaLaunchArgs("/tmp/cp.argfile", nil, "com.example.sample.starter.SampleApplication", []string{"--server.port=8080"})
	wantLaunch := []string{
		"-Dfile.encoding=UTF-8",
		"-Dsun.stdout.encoding=UTF-8",
		"-Dsun.stderr.encoding=UTF-8",
		"@/tmp/cp.argfile",
		"com.example.sample.starter.SampleApplication",
		"--server.port=8080",
	}
	if !slices.Equal(launchArgs, wantLaunch) {
		t.Fatalf("BuildMavenJavaLaunchArgs() = %#v, want %#v", launchArgs, wantLaunch)
	}
}

func TestMultiModuleMavenEndToEndRealCompileAndRun(t *testing.T) {
	if _, err := exec.LookPath("mvn"); err != nil {
		t.Skip("mvn not available in PATH")
	}
	if _, err := exec.LookPath("java"); err != nil {
		t.Skip("java not available in PATH")
	}

	root := t.TempDir()
	createMultiModuleSampleFixture(t, root)

	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}

	var firstRunOutput strings.Builder
	var commands []string
	err = folder.RunMavenJavaApplication(context.Background(), MavenJavaRunOptions{
		ModuleDir:      "sample-starter",
		Directory:      ".",
		MainClass:      "com.example.sample.starter.SampleApplication",
		BuildBeforeRun: true,
	}, func(ev GoEvent) {
		if ev.Action == "command" {
			commands = append(commands, ev.Output)
		}
		firstRunOutput.WriteString(ev.Output)
	})
	if err != nil {
		t.Fatalf("RunMavenJavaApplication() failed: %v\noutput:\n%s", err, firstRunOutput.String())
	}
	if !strings.Contains(firstRunOutput.String(), "SAMPLE_STARTED:来自 sample-common 的问候") {
		t.Fatalf("missing expected multi-module Chinese output:\n%s", firstRunOutput.String())
	}
	if len(commands) < 2 {
		t.Fatalf("expected Maven build + java @argfile commands, got %v", commands)
	}
	if !strings.Contains(commands[0], "-pl sample-starter -am") || !strings.Contains(commands[0], "dependency:build-classpath") {
		t.Fatalf("first run Maven command = %q, want -pl sample-starter -am + dependency:build-classpath", commands[0])
	}
	if !strings.Contains(commands[1], "-Dfile.encoding=UTF-8") || (!strings.Contains(commands[1], "@") && !strings.Contains(commands[1], "-cp")) || !strings.Contains(commands[1], "com.example.sample.starter.SampleApplication") {
		t.Fatalf("java launch command = %q", commands[1])
	}

	// Second run with unmodified pom.xml should hit the classpath cache (skip dependency:build-classpath!).
	var secondCommands []string
	var secondOutput strings.Builder
	err = folder.RunMavenJavaApplication(context.Background(), MavenJavaRunOptions{
		ModuleDir:      "sample-starter",
		Directory:      ".",
		MainClass:      "com.example.sample.starter.SampleApplication",
		BuildBeforeRun: true,
	}, func(ev GoEvent) {
		if ev.Action == "command" {
			secondCommands = append(secondCommands, ev.Output)
		}
		secondOutput.WriteString(ev.Output)
	})
	if err != nil {
		t.Fatalf("second RunMavenJavaApplication() failed: %v\noutput:\n%s", err, secondOutput.String())
	}
	if !strings.Contains(secondOutput.String(), "SAMPLE_STARTED:来自 sample-common 的问候") {
		t.Fatalf("second run output missing expected marker:\n%s", secondOutput.String())
	}
	if len(secondCommands) < 2 || strings.Contains(secondCommands[0], "dependency:build-classpath") {
		t.Fatalf("expected second run to hit classpath cache without dependency:build-classpath, commands=%v", secondCommands)
	}
}
