package workspace

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestCppSwitchHeaderSourceAndCodegenAndJNI(t *testing.T) {
	dir := t.TempDir()
	mustWrite := func(rel, content string) {
		t.Helper()
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite("include/engine/math.hpp", "class Vec2 {\n    int m_x;\n    std::string name;\n};\n")
	mustWrite("src/engine/math.cpp", "#include \"math.hpp\"\n")
	mustWrite("local.h", "void hi();\n")
	mustWrite("local.c", "void hi() {}\n")
	mustWrite("java/com/acme/NativeBridge.java", "package com.acme;\npublic class NativeBridge {\n    public native int add_nums(int a, int b);\n}\n")
	mustWrite("jni/bridge.cpp", "#include <jni.h>\nJNIEXPORT jint JNICALL Java_com_acme_NativeBridge_add_1nums(JNIEnv*, jobject, jint a, jint b) { return a + b; }\n")

	folder, err := OpenFolder(dir)
	if err != nil {
		t.Fatal(err)
	}

	if peer, ok := folder.SwitchHeaderSource("local.h"); !ok || peer != "local.c" {
		t.Fatalf("SwitchHeaderSource(local.h) = %q, %v; want local.c, true", peer, ok)
	}
	if peer, ok := folder.SwitchHeaderSource("local.c"); !ok || peer != "local.h" {
		t.Fatalf("SwitchHeaderSource(local.c) = %q, %v; want local.h, true", peer, ok)
	}
	if peer, ok := folder.SwitchHeaderSource("include/engine/math.hpp"); !ok || peer != "src/engine/math.cpp" {
		t.Fatalf("SwitchHeaderSource(include/engine/math.hpp) = %q, %v; want src/engine/math.cpp, true", peer, ok)
	}
	if peer, ok := folder.SwitchHeaderSource("src/engine/math.cpp"); !ok || peer != "include/engine/math.hpp" {
		t.Fatalf("SwitchHeaderSource(src/engine/math.cpp) = %q, %v; want include/engine/math.hpp, true", peer, ok)
	}

	// Code generation helpers.
	cppSrc := "class Vec2 {\n    int m_x;\n    std::string name;\n};\n"
	info, ok := ParseCppClassAtLine(cppSrc, 2)
	if !ok || info.Name != "Vec2" || len(info.Fields) != 2 {
		t.Fatalf("ParseCppClassAtLine = %+v, %v", info, ok)
	}
	ctor := GenerateCppConstructor(info)
	if !strings.Contains(ctor, "Vec2(int x, const std::string& name)") || !strings.Contains(ctor, "m_x(x)") {
		t.Fatalf("unexpected constructor:\n%s", ctor)
	}
	gs := GenerateCppGettersSetters(info)
	if !strings.Contains(gs, "int getX() const") || !strings.Contains(gs, "void setName(const std::string& value)") {
		t.Fatalf("unexpected getters/setters:\n%s", gs)
	}
	eq := GenerateCppEqualityOperators(info)
	if !strings.Contains(eq, "bool operator==(const Vec2& other) const") || !strings.Contains(eq, "operator!=") {
		t.Fatalf("unexpected equality operators:\n%s", eq)
	}
	stream := GenerateCppStreamOperator(info)
	if !strings.Contains(stream, "operator<<(std::ostream& os, const Vec2& value)") {
		t.Fatalf("unexpected stream operator:\n%s", stream)
	}

	// JNI mangling, demangling, and bidirectional navigation.
	mangled := JNIMangle("com.acme", "NativeBridge", "add_nums")
	if mangled != "Java_com_acme_NativeBridge_add_1nums" {
		t.Fatalf("JNIMangle = %q", mangled)
	}
	pkg, cls, meth, ok := JNIDemangle(mangled)
	if !ok || pkg != "com.acme" || cls != "NativeBridge" || meth != "add_nums" {
		t.Fatalf("JNIDemangle = %q %q %q %v", pkg, cls, meth, ok)
	}
	javaSrc := "package com.acme;\npublic class NativeBridge {\n    public native int add_nums(int a, int b);\n}\n"
	loc, ok := folder.FindJNITarget("java/com/acme/NativeBridge.java", javaSrc, 2)
	if !ok || loc.Path != "jni/bridge.cpp" || loc.Start.Line != 1 {
		t.Fatalf("Java->JNI FindJNITarget = %+v, %v", loc, ok)
	}
	jniSrc := "#include <jni.h>\nJNIEXPORT jint JNICALL Java_com_acme_NativeBridge_add_1nums(JNIEnv*, jobject, jint a, jint b) { return a + b; }\n"
	backLoc, ok := folder.FindJNITarget("jni/bridge.cpp", jniSrc, 1)
	if !ok || backLoc.Path != "java/com/acme/NativeBridge.java" || backLoc.Start.Line != 2 {
		t.Fatalf("JNI->Java FindJNITarget = %+v, %v", backLoc, ok)
	}
}

func TestCMakePresetsAndResetCacheAndCppTests(t *testing.T) {
	dir := t.TempDir()
	presetsJSON := `{
		"version": 6,
		"configurePresets": [
			{"name": "base", "hidden": true, "generator": "Ninja", "binaryDir": "${sourceDir}/out/build/${presetName}", "cacheVariables": {"CMAKE_EXPORT_COMPILE_COMMANDS": true}},
			{"name": "debug", "displayName": "Debug Ninja", "inherits": "base", "cacheVariables": {"CMAKE_BUILD_TYPE": "Debug"}}
		],
		"buildPresets": [{"name": "build-debug", "configurePreset": "debug"}],
		"testPresets": [{"name": "test-debug", "configurePreset": "debug"}]
	}`
	userPresetsJSON := `{
		"version": 6,
		"configurePresets": [
			{"name": "local-asan", "inherits": "debug", "cacheVariables": {"ENABLE_ASAN": "ON"}}
		]
	}`
	if err := os.WriteFile(filepath.Join(dir, "CMakeLists.txt"), []byte("cmake_minimum_required(VERSION 3.20)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "CMakePresets.json"), []byte(presetsJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "CMakeUserPresets.json"), []byte(userPresetsJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	folder, err := OpenFolder(dir)
	if err != nil {
		t.Fatal(err)
	}
	folder.SetRestricted(false)

	summary, err := folder.ReadCMakePresets()
	if err != nil {
		t.Fatal(err)
	}
	if len(summary.ConfigurePresets) != 2 {
		t.Fatalf("ConfigurePresets count = %d, want 2 (hidden excluded)", len(summary.ConfigurePresets))
	}
	dbg := summary.ConfigurePresets[0]
	if dbg.Name != "debug" || dbg.Generator != "Ninja" || dbg.BinaryDir != "out/build/debug" {
		t.Fatalf("unexpected debug preset: %+v", dbg)
	}
	asan := summary.ConfigurePresets[1]
	if asan.Generator != "Ninja" || asan.CacheVariables["CMAKE_BUILD_TYPE"] != "Debug" || asan.CacheVariables["ENABLE_ASAN"] != "ON" {
		t.Fatalf("unexpected inherited user preset: %+v", asan)
	}
	profile := dbg.ToCMakeProfile()
	if profile.BuildType != "Debug" || profile.Preset != "debug" || profile.BuildDir != "out/build/debug" {
		t.Fatalf("ToCMakeProfile = %+v", profile)
	}

	// Verify compile_commands.json resolution from preset binaryDir.
	ccDir := filepath.Join(dir, "out", "build", "debug")
	if err := os.MkdirAll(filepath.Join(ccDir, "CMakeFiles"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ccDir, "compile_commands.json"), []byte("[]"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ccDir, "CMakeCache.txt"), []byte("# cache"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := folder.ResolveCompileCommandsDir(DefaultCppSettings(), nil, -1); got != ccDir {
		t.Fatalf("ResolveCompileCommandsDir = %q, want %q", got, ccDir)
	}

	// Verify ResetCMakeCache removes CMakeCache.txt and CMakeFiles safely.
	if err := folder.ResetCMakeCache(profile); err != nil {
		t.Fatalf("ResetCMakeCache failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(ccDir, "CMakeCache.txt")); !os.IsNotExist(err) {
		t.Fatal("CMakeCache.txt still exists after ResetCMakeCache")
	}
	if _, err := os.Stat(filepath.Join(ccDir, "CMakeFiles")); !os.IsNotExist(err) {
		t.Fatal("CMakeFiles still exists after ResetCMakeCache")
	}

	// Verify GoogleTest, Catch2, doctest, and CTest parsers.
	gtestOut := "[ RUN      ] MathSuite.Add\n[       OK ] MathSuite.Add (12 ms)\n[ RUN      ] MathSuite.Div\n[  FAILED  ] MathSuite.Div (3 ms)\n"
	gtestEvents := ParseCppTestOutput(gtestOut)
	hasEvent := func(events []GoEvent, action, pkg, test string) bool {
		return slices.ContainsFunc(events, func(e GoEvent) bool {
			return e.Action == action && e.Package == pkg && e.Test == test
		})
	}
	if !hasEvent(gtestEvents, "pass", "MathSuite", "Add") || !hasEvent(gtestEvents, "fail", "MathSuite", "Div") {
		t.Fatalf("GoogleTest parse failed: %+v", gtestEvents)
	}

	ctestOut := "1/2 Test #1: core_unit ........................   Passed    0.04 sec\n2/2 Test #2: net_unit .........................***Failed    0.15 sec\n"
	ctestEvents := ParseCppTestOutput(ctestOut)
	if !hasEvent(ctestEvents, "pass", "CTest", "core_unit") || !hasEvent(ctestEvents, "fail", "CTest", "net_unit") {
		t.Fatalf("CTest parse failed: %+v", ctestEvents)
	}

	catch2Out := "-------------------------------------------------------------------------------\nVector push_back\n-------------------------------------------------------------------------------\ntests/vec.cpp:42: FAILED:\n"
	catch2Events := ParseCppTestOutput(catch2Out)
	if !hasEvent(catch2Events, "fail", "Catch2", "Vector push_back") {
		t.Fatalf("Catch2 parse failed: %+v", catch2Events)
	}

	doctestOut := "TEST CASE:  factorial computes values\ntests/math.cpp:10: ERROR: CHECK( fact(3) == 7 ) is NOT correct!\n[doctest] test cases: 1 | 0 passed | 1 failed\n"
	doctestEvents := ParseCppTestOutput(doctestOut)
	if !hasEvent(doctestEvents, "fail", "doctest", "factorial computes values") {
		t.Fatalf("doctest parse failed: %+v", doctestEvents)
	}
}

func TestSwiftPMAndXcodeAndSwiftLint(t *testing.T) {
	dir := t.TempDir()
	pkgSwift := `// swift-tools-version: 6.0
import PackageDescription
let package = Package(
    name: "DemoKit",
    products: [.executable(name: "DemoCLI", targets: ["DemoCLI"])],
    targets: [
        .executableTarget(name: "DemoCLI"),
        .target(name: "DemoCore"),
        .testTarget(name: "DemoCoreTests", dependencies: ["DemoCore"])
    ]
)`
	schemeXML := `<?xml version="1.0" encoding="UTF-8"?>
<Scheme version="1.7">
  <BuildAction><BuildActionEntries>
    <BuildActionEntry><BuildableReference BuildableName="DemoApp.app" BlueprintName="DemoApp"/></BuildActionEntry>
  </BuildActionEntries></BuildAction>
  <TestAction><Testables>
    <TestableReference><BuildableReference BlueprintName="DemoAppTests"/></TestableReference>
  </Testables></TestAction>
</Scheme>`
	if err := os.WriteFile(filepath.Join(dir, "Package.swift"), []byte(pkgSwift), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Podfile"), []byte("platform :ios, '17.0'\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	schemeDir := filepath.Join(dir, "DemoApp.xcodeproj", "xcshareddata", "xcschemes")
	if err := os.MkdirAll(schemeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(schemeDir, "DemoApp.xcscheme"), []byte(schemeXML), 0o644); err != nil {
		t.Fatal(err)
	}

	folder, err := OpenFolder(dir)
	if err != nil {
		t.Fatal(err)
	}
	folder.SetRestricted(false)

	model, err := folder.DiscoverSwiftWorkspace()
	if err != nil {
		t.Fatal(err)
	}
	if !model.Package.HasPackage || model.Package.Name != "DemoKit" || !slices.Contains(model.Package.Executables, "DemoCLI") {
		t.Fatalf("unexpected SwiftPM model: %+v", model.Package)
	}
	if !model.HasPodfile || len(model.Schemes) != 1 || model.Schemes[0].Name != "DemoApp" || !slices.Contains(model.Schemes[0].TestTargets, "DemoAppTests") {
		t.Fatalf("unexpected Xcode workspace model: %+v", model)
	}

	// simctl JSON parsing.
	simJSON := `{"devices":{"com.apple.CoreSimulator.SimRuntime.iOS-18-2":[{"udid":"AAA-111","name":"iPhone 16 Pro","state":"Shutdown","isAvailable":true}]}}`
	dests, err := ParseSimctlDevicesJSON([]byte(simJSON))
	if err != nil || len(dests) != 2 || dests[0].DestinationArg() != "platform=macOS" || dests[1].DestinationArg() != "platform=iOS Simulator,id=AAA-111" {
		t.Fatalf("ParseSimctlDevicesJSON = %+v, %v", dests, err)
	}

	// Swift test parsing (XCTest + Swift Testing) & single-test gutter detection.
	swiftOut := "Test Case '-[DemoCoreTests.MathTests testAdd]' passed (0.002 seconds).\n✘ Test \"division by zero\" failed after 0.004 seconds.\n"
	events := ParseSwiftTestOutput(swiftOut)
	if len(events) < 2 || events[0].Action != "pass" || events[0].Test != "testAdd" || events[1].Action != "fail" || events[1].Test != "division by zero" {
		t.Fatalf("ParseSwiftTestOutput = %+v", events)
	}
	markers := FindSwiftTestsInSource("final class MathTests: XCTestCase {\n    func testAdd() {}\n    @Test\n    func subtractWorks() {}\n}\n")
	if len(markers) != 2 || markers[0].Filter != "MathTests/testAdd" || markers[1].Filter != "MathTests/subtractWorks" {
		t.Fatalf("FindSwiftTestsInSource = %+v", markers)
	}

	// xcodebuild diagnostics & SwiftLint parsing.
	xbMsgs := folder.XcodeBuildMessages(filepath.Join(dir, "Sources/App.swift") + ":12:5: error: cannot find 'foo' in scope\n")
	if len(xbMsgs) != 1 || xbMsgs[0].Path != "Sources/App.swift" || xbMsgs[0].Start.Line != 11 {
		t.Fatalf("XcodeBuildMessages = %+v", xbMsgs)
	}
	lintFindings := ParseSwiftLintOutput(`[{"file":"Sources/App.swift","line":5,"character":1,"severity":"Warning","rule_id":"line_length","reason":"Line too long"}]`)
	if len(lintFindings) != 1 || lintFindings[0].RuleID != "line_length" {
		t.Fatalf("ParseSwiftLintOutput = %+v", lintFindings)
	}

	// DeleteXcodeDerivedData in isolated temp dir.
	ddRoot := t.TempDir()
	ddTarget := filepath.Join(ddRoot, "DemoApp-abcdef123")
	if err := os.MkdirAll(ddTarget, 0o755); err != nil {
		t.Fatal(err)
	}
	removed, err := folder.DeleteXcodeDerivedData("DemoApp", ddRoot)
	if err != nil || removed != 1 {
		t.Fatalf("DeleteXcodeDerivedData = %d, %v", removed, err)
	}
	if _, err := os.Stat(ddTarget); !os.IsNotExist(err) {
		t.Fatal("DerivedData directory still exists")
	}
}

func TestDotnetSolutionNuGetCoverageAndCSharpier(t *testing.T) {
	dir := t.TempDir()
	slnContent := `Microsoft Visual Studio Solution File, Format Version 12.00
Project("{2150E333-8FDC-42A3-9474-1A3956D46DE8}") = "Solution Items", "Solution Items", "{11111111-1111-1111-1111-111111111111}"
	ProjectSection(SolutionItems) = preProject
		Directory.Packages.props = Directory.Packages.props
	EndProjectSection
EndProject
Project("{FAE04EC0-301F-11D3-BF4B-00C04F79EFBC}") = "App", "src\App\App.csproj", "{22222222-2222-2222-2222-222222222222}"
EndProject
Global
	GlobalSection(NestedProjects) = preSolution
		{22222222-2222-2222-2222-222222222222} = {11111111-1111-1111-1111-111111111111}
	EndGlobalSection
EndGlobal`
	csproj := `<Project Sdk="Microsoft.NET.Sdk">
  <PropertyGroup><OutputType>Exe</OutputType><TargetFramework>net9.0</TargetFramework></PropertyGroup>
  <ItemGroup><PackageReference Include="Newtonsoft.Json" /></ItemGroup>
</Project>`
	nugetCfg := `<?xml version="1.0" encoding="utf-8"?>
<configuration><packageSources><add key="nuget.org" value="https://api.nuget.org/v3/index.json" /></packageSources></configuration>`
	cpmProps := `<Project><PropertyGroup><ManagePackageVersionsCentrally>true</ManagePackageVersionsCentrally></PropertyGroup>
  <ItemGroup><PackageVersion Include="Newtonsoft.Json" Version="13.0.3" /></ItemGroup></Project>`
	launchJSON := `{"profiles":{"https":{"commandName":"Project","applicationUrl":"https://localhost:5001"}}}`

	if err := os.MkdirAll(filepath.Join(dir, "src", "App"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "Properties"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(dir, "Demo.sln"), []byte(slnContent), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "src", "App", "App.csproj"), []byte(csproj), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "src", "App", "Program.cs"), []byte("Console.WriteLine(1);\nConsole.WriteLine(2);\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "NuGet.Config"), []byte(nugetCfg), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "Directory.Packages.props"), []byte(cpmProps), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "Properties", "launchSettings.json"), []byte(launchJSON), 0o644)

	folder, err := OpenFolder(dir)
	if err != nil {
		t.Fatal(err)
	}
	model, err := folder.DiscoverDotnetWorkspace()
	if err != nil {
		t.Fatal(err)
	}
	if len(model.Solutions) != 1 || len(model.Solutions[0].Folders) != 1 {
		t.Fatalf("expected 1 solution with 1 folder: %+v", model.Solutions)
	}
	sf := model.Solutions[0].Folders[0]
	if sf.Name != "Solution Items" || !slices.Contains(sf.Items, "Directory.Packages.props") || !slices.Contains(sf.Projects, "src/App/App.csproj") {
		t.Fatalf("unexpected solution folder: %+v", sf)
	}
	if len(model.NuGetSources) != 1 || !model.ManagePackageVersionsCentrally || len(model.CentralPackages) != 1 {
		t.Fatalf("unexpected NuGet/CPM metadata: %+v", model)
	}
	if len(model.LaunchProfiles) != 1 || model.LaunchProfiles[0].Name != "https" {
		t.Fatalf("unexpected launchSettings: %+v", model.LaunchProfiles)
	}

	// Pin global.json SDK.
	if err := folder.WriteDotnetGlobalJSON("9.0.100", "latestFeature"); err != nil {
		t.Fatal(err)
	}
	gj, err := folder.ReadDotnetGlobalJSON()
	if err != nil || gj == nil || gj.Version != "9.0.100" {
		t.Fatalf("ReadDotnetGlobalJSON after WriteDotnetGlobalJSON = %+v, %v", gj, err)
	}

	// Vulnerable packages JSON parsing.
	vulnJSON := `{"projects":[{"path":"src/App/App.csproj","frameworks":[{"framework":"net9.0","topLevelPackages":[{"id":"System.Text.Json","resolvedVersion":"8.0.0","vulnerabilities":[{"severity":"High","advisoryurl":"https://github.com/advisories/GHSA-123"}]}]}]}]}`
	rep, err := ParseDotnetVulnerableJSON([]byte(vulnJSON))
	if err != nil || len(rep.Packages) != 1 || rep.Packages[0].Severity != "High" {
		t.Fatalf("ParseDotnetVulnerableJSON = %+v, %v", rep, err)
	}

	// Cobertura .NET test coverage XML import.
	cobertura := `<?xml version="1.0" encoding="utf-8"?>
<coverage line-rate="0.5"><packages><package name="App"><classes>
  <class name="Program" filename="src/App/Program.cs"><lines>
    <line number="1" hits="1" branch="true" condition-coverage="50% (1/2)"/>
    <line number="2" hits="0" branch="false"/>
  </lines></class>
</classes></package></packages></coverage>`
	covFile := filepath.Join(t.TempDir(), "coverage.cobertura.xml")
	if err := os.WriteFile(covFile, []byte(cobertura), 0o644); err != nil {
		t.Fatal(err)
	}
	covReport, err := folder.ReadCoverage(context.Background(), covFile)
	if err != nil {
		t.Fatalf("ReadCoverage(Cobertura) failed: %v", err)
	}
	csCov := covReport[filepath.Join("src", "App", "Program.cs")]
	if csCov == nil || csCov.Covered != 1 || !csCov.Lines[1] || csCov.Lines[2] || csCov.Branches != 2 || csCov.CoveredBranches != 1 {
		t.Fatalf("unexpected Cobertura coverage: %+v", csCov)
	}

	// CSharpier FormatProvider selection.
	plan := ResolveLanguageFormatPlan(LanguageFormatResolutionInput{
		LanguageID:       "csharp",
		Action:           FormatActionReformat,
		CSharpierPath:    "/usr/local/bin/csharpier",
		DotnetPath:       "/usr/local/bin/dotnet",
		ActiveLSPServers: []string{"roslyn"},
	})
	if plan.Primary.ProviderID != FormatProviderCSharpier || plan.Primary.Backend != FormatBackendCLI {
		t.Fatalf("expected CSharpier primary formatter, got %+v", plan)
	}
}

func TestPHPTemplatesDockerAndUnrealProject(t *testing.T) {
	dir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(dir, "resources", "views", "layouts"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "resources", "views", "layouts", "app.blade.php"), []byte("<html>@yield('body')</html>"), 0o644)
	_ = os.MkdirAll(filepath.Join(dir, "templates"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "templates", "base.html.twig"), []byte("{% block body %}{% endblock %}"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "symfony.lock"), []byte("{}"), 0o644)

	folder, err := OpenFolder(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !folder.HasSymfonyProject() {
		t.Fatal("expected HasSymfonyProject() == true")
	}
	if target, ok := folder.FindPHPTemplateTarget("resources/views/home.blade.php", "@extends('layouts.app')\n", 0); !ok || target != "resources/views/layouts/app.blade.php" {
		t.Fatalf("Blade FindPHPTemplateTarget = %q, %v", target, ok)
	}
	if target, ok := folder.FindPHPTemplateTarget("templates/home.html.twig", "{% extends 'base.html.twig' %}\n", 0); !ok || target != "templates/base.html.twig" {
		t.Fatalf("Twig FindPHPTemplateTarget = %q, %v", target, ok)
	}
	phpPrefs := PHPSettings{DockerComposeFile: "docker-compose.yml", DockerService: "php", XdebugPort: 9003}
	if cmd, ok := BuildPHPDockerCommand(phpPrefs, "xdebug", []string{"artisan", "test"}); !ok || cmd.Executable != "docker" || !slices.Contains(cmd.Args, "XDEBUG_MODE=debug") {
		t.Fatalf("BuildPHPDockerCommand(xdebug) = %+v, %v", cmd, ok)
	}
	if cmd, ok := BuildPHPDockerCommand(phpPrefs, "phpstan", nil); !ok || !slices.Contains(cmd.Args, "vendor/bin/phpstan") {
		t.Fatalf("BuildPHPDockerCommand(phpstan) = %+v, %v", cmd, ok)
	}
	if cmd, ok := BuildPHPDockerCommand(phpPrefs, "php-cs-fixer", nil); !ok || !slices.Contains(cmd.Args, "vendor/bin/php-cs-fixer") {
		t.Fatalf("BuildPHPDockerCommand(php-cs-fixer) = %+v, %v", cmd, ok)
	}

	// Unreal Engine .uproject detection & build targets.
	uDir := t.TempDir()
	uproject := `{"FileVersion":3,"EngineAssociation":"5.5","Modules":[{"Name":"StarQuest","Type":"Runtime","LoadingPhase":"Default"}],"Plugins":[{"Name":"EnhancedInput","Enabled":true}]}`
	_ = os.WriteFile(filepath.Join(uDir, "StarQuest.uproject"), []byte(uproject), 0o644)
	_ = os.MkdirAll(filepath.Join(uDir, "Source"), 0o755)
	_ = os.WriteFile(filepath.Join(uDir, "Source", "StarQuestEditor.Target.cs"), []byte("public class StarQuestEditorTarget {}"), 0o644)
	_ = os.WriteFile(filepath.Join(uDir, "Source", "StarQuest.Target.cs"), []byte("public class StarQuestTarget {}"), 0o644)

	uFolder, err := OpenFolder(uDir)
	if err != nil {
		t.Fatal(err)
	}
	uProj, ok := uFolder.DiscoverUnrealProject()
	if !ok || uProj.Name != "StarQuest" || uProj.EngineAssociation != "5.5" || len(uProj.BuildTargets) != 2 {
		t.Fatalf("DiscoverUnrealProject = %+v, %v", uProj, ok)
	}
	ubtArgs := UnrealBuildToolArgs(uProj.Path, "StarQuestEditor", "Mac", "Development")
	if !slices.Contains(ubtArgs, "StarQuestEditor") || !slices.Contains(ubtArgs, "Mac") {
		t.Fatalf("UnrealBuildToolArgs = %v", ubtArgs)
	}
}
