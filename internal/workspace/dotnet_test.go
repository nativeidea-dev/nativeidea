package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestDotnetGlobalJSONAndSDKMatching(t *testing.T) {
	sdks := []DotnetSDK{
		{Version: "8.0.100", Path: "/sdk"},
		{Version: "8.0.401", Path: "/sdk"},
		{Version: "8.0.404", Path: "/sdk"},
		{Version: "9.0.100-rc.1", Path: "/sdk"},
		{Version: "9.0.101", Path: "/sdk"},
	}

	// latestPatch (default) stays within 8.0.4xx feature band.
	if got, ok := MatchDotnetSDKVersion(sdks, DotnetGlobalJSON{Version: "8.0.400"}); !ok || got != "8.0.404" {
		t.Fatalf("latestPatch got %q (%v), want 8.0.404", got, ok)
	}
	// disable requires exact match.
	if _, ok := MatchDotnetSDKVersion(sdks, DotnetGlobalJSON{Version: "8.0.400", RollForward: "disable"}); ok {
		t.Fatal("disable policy unexpectedly matched non-exact version")
	}
	if got, ok := MatchDotnetSDKVersion(sdks, DotnetGlobalJSON{Version: "8.0.401", RollForward: "disable"}); !ok || got != "8.0.401" {
		t.Fatalf("exact disable got %q (%v), want 8.0.401", got, ok)
	}
	// latestFeature rolls from 8.0.100 to 8.0.404.
	if got, ok := MatchDotnetSDKVersion(sdks, DotnetGlobalJSON{Version: "8.0.100", RollForward: "latestFeature"}); !ok || got != "8.0.404" {
		t.Fatalf("latestFeature got %q (%v), want 8.0.404", got, ok)
	}
	// allowPrerelease=false skips prereleases.
	noPre := false
	if got, ok := MatchDotnetSDKVersion(sdks, DotnetGlobalJSON{Version: "9.0.100", RollForward: "latestPatch", AllowPrerelease: &noPre}); !ok || got != "9.0.101" {
		t.Fatalf("allowPrerelease=false got %q (%v), want 9.0.101", got, ok)
	}
}

func TestDiscoverDotnetWorkspacePureGoInRestrictedMode(t *testing.T) {
	root := t.TempDir()
	mustWrite := func(rel, content string) {
		t.Helper()
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	mustWrite("global.json", "// pinned SDK\n{\"sdk\": {\"version\": \"8.0.400\", \"rollForward\": \"latestFeature\"}}\n")
	mustWrite("Sample.sln", `Microsoft Visual Studio Solution File, Format Version 12.00
Project("{FAE04EC0-301F-11D3-BF4B-00C04F79EFBC}") = "App", "src\App\App.csproj", "{11111111-1111-1111-1111-111111111111}"
EndProject
Project("{2150E333-8FDC-42A3-9474-1A3956D46DE8}") = "Solution Items", "Solution Items", "{22222222-2222-2222-2222-222222222222}"
EndProject
Project("{F2A71F9B-5D33-465A-A702-920D77279786}") = "Core", "src\Core\Core.fsproj", "{33333333-3333-3333-3333-333333333333}"
EndProject
Project("{FAE04EC0-301F-11D3-BF4B-00C04F79EFBC}") = "App.Tests", "tests\App.Tests\App.Tests.csproj", "{44444444-4444-4444-4444-444444444444}"
EndProject
`)
	mustWrite("Modern.slnx", `<Solution>
  <Folder Name="/src/">
    <Project Path="src/App/App.csproj" />
  </Folder>
  <Project Path="src/Legacy/Legacy.vbproj" />
</Solution>`)
	mustWrite("src/App/App.csproj", `<Project Sdk="Microsoft.NET.Sdk">
  <PropertyGroup>
    <OutputType>Exe</OutputType>
    <TargetFramework>net8.0</TargetFramework>
  </PropertyGroup>
  <ItemGroup>
    <PackageReference Include="Serilog" Version="4.1.0" />
    <ProjectReference Include="..\Core\Core.fsproj" />
  </ItemGroup>
</Project>`)
	mustWrite("src/Core/Core.fsproj", `<Project Sdk="Microsoft.NET.Sdk">
  <PropertyGroup>
    <TargetFrameworks>net8.0;net9.0</TargetFrameworks>
  </PropertyGroup>
  <ItemGroup>
    <PackageReference Include="FSharp.Core">
      <Version>8.0.400</Version>
    </PackageReference>
  </ItemGroup>
</Project>`)
	mustWrite("src/Legacy/Legacy.vbproj", `<Project Sdk="Microsoft.NET.Sdk">
  <PropertyGroup>
    <OutputType>Library</OutputType>
    <TargetFramework>net8.0</TargetFramework>
  </PropertyGroup>
</Project>`)
	mustWrite("tests/App.Tests/App.Tests.csproj", `<Project Sdk="Microsoft.NET.Sdk">
  <PropertyGroup>
    <TargetFramework>net8.0</TargetFramework>
    <IsTestProject>true</IsTestProject>
  </PropertyGroup>
  <ItemGroup>
    <PackageReference Include="Microsoft.NET.Test.Sdk" Version="17.11.1" />
    <PackageReference Include="xunit" Version="2.9.2" />
    <ProjectReference Include="..\..\src\App\App.csproj" />
  </ItemGroup>
</Project>`)
	// Ensure build outputs under obj/ and bin/ are ignored.
	mustWrite("src/App/obj/Ignored.csproj", `<Project Sdk="Microsoft.NET.Sdk"></Project>`)

	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	folder.SetRestricted(true)

	model, err := folder.DiscoverDotnetWorkspace()
	if err != nil {
		t.Fatalf("DiscoverDotnetWorkspace failed: %v", err)
	}
	if model.GlobalJSON == nil || model.GlobalJSON.Version != "8.0.400" || model.GlobalJSON.RollForward != "latestFeature" {
		t.Fatalf("unexpected GlobalJSON: %+v", model.GlobalJSON)
	}
	if len(model.Solutions) != 2 {
		t.Fatalf("Solutions = %+v, want 2", model.Solutions)
	}
	if model.Solutions[0].Path != "Modern.slnx" || !slices.Equal(model.Solutions[0].Projects, []string{"src/App/App.csproj", "src/Legacy/Legacy.vbproj"}) {
		t.Fatalf("Modern.slnx parsed unexpectedly: %+v", model.Solutions[0])
	}
	if model.Solutions[1].Path != "Sample.sln" || !slices.Equal(model.Solutions[1].Projects, []string{"src/App/App.csproj", "src/Core/Core.fsproj", "tests/App.Tests/App.Tests.csproj"}) {
		t.Fatalf("Sample.sln parsed unexpectedly: %+v", model.Solutions[1])
	}
	if len(model.Projects) != 4 {
		t.Fatalf("Projects count = %d (%+v), want 4", len(model.Projects), model.Projects)
	}

	byPath := map[string]DotnetProject{}
	for _, p := range model.Projects {
		byPath[p.Path] = p
	}
	app := byPath["src/App/App.csproj"]
	if app.Kind != "csharp" || app.OutputType != "Exe" || !app.IsExecutable() || !slices.Equal(app.TargetFrameworks, []string{"net8.0"}) {
		t.Fatalf("unexpected App project: %+v", app)
	}
	if !slices.Equal(app.ProjectReferences, []string{"src/Core/Core.fsproj"}) || len(app.PackageReferences) != 1 || app.PackageReferences[0].Include != "Serilog" {
		t.Fatalf("unexpected App references: %+v", app)
	}
	core := byPath["src/Core/Core.fsproj"]
	if core.Kind != "fsharp" || !slices.Equal(core.TargetFrameworks, []string{"net8.0", "net9.0"}) || len(core.PackageReferences) != 1 || core.PackageReferences[0].Version != "8.0.400" {
		t.Fatalf("unexpected Core project: %+v", core)
	}
	testsProj := byPath["tests/App.Tests/App.Tests.csproj"]
	if !testsProj.IsTestProject || testsProj.IsExecutable() {
		t.Fatalf("unexpected Tests project: %+v", testsProj)
	}
	if model.DefaultRunTarget() != "src/App/App.csproj" || model.DefaultTestTarget() != "tests/App.Tests/App.Tests.csproj" {
		t.Fatalf("defaults run=%q test=%q", model.DefaultRunTarget(), model.DefaultTestTarget())
	}
}

func TestDotnetToolchainAndTasksRequireTrustAndExecute(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "global.json"), []byte(`{"sdk":{"version":"8.0.400","rollForward":"latestPatch"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "App.csproj"), []byte(`<Project Sdk="Microsoft.NET.Sdk"><PropertyGroup><OutputType>Exe</OutputType><TargetFramework>net8.0</TargetFramework></PropertyGroup></Project>`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "Program.cs"), []byte("Console.WriteLine(\"hi\");\nint x = \n"), 0o644); err != nil {
		t.Fatal(err)
	}

	binDir := t.TempDir()
	marker := filepath.Join(t.TempDir(), "dotnet-invoked")
	dotnetPath := writeFakeToolchainExecutable(t, binDir, "dotnet", `
touch "`+marker+`"
case "$1" in
  --list-sdks)
    printf "8.0.401 [/usr/local/share/dotnet/sdk]\n8.0.404 [/usr/local/share/dotnet/sdk]\n9.0.100 [/usr/local/share/dotnet/sdk]\n"
    ;;
  --info)
    printf ".NET SDK:\n Version:           9.0.100\n Commit:            abc123\n"
    ;;
  restore)
    echo "Restored App.csproj (in 42 ms)."
    ;;
  build)
    echo "Build succeeded for $*."
    ;;
  run)
    echo "Hello from dotnet run: $*"
    ;;
  test)
    printf "  Passed App.Tests.MathTests.Adds [12 ms]\n"
    printf "  Failed App.Tests.MathTests.Divides [5 ms]\n"
    printf "     at App.Tests.MathTests.Divides() in %s/Program.cs:line 2\n" "$(pwd)"
    printf "  Skipped App.Tests.MathTests.Pending\n"
    printf "Failed!  - Failed: 1, Passed: 1, Skipped: 1, Total: 3\n"
    exit 1
    ;;
  sleep)
    sleep 10
    ;;
esac
`)

	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	settings := DefaultDotnetSettings()
	settings.CLIPath = dotnetPath

	// Untrusted project MUST block detection and execution without launching dotnet.
	folder.SetRestricted(true)
	if _, err := folder.DetectDotnetToolchain(context.Background(), settings); !errors.Is(err, ErrRestricted) {
		t.Fatalf("DetectDotnetToolchain restricted err = %v, want ErrRestricted", err)
	}
	if err := folder.RunDotnet(context.Background(), settings, DotnetTask{Kind: DotnetBuild, Target: "App.csproj"}, func(GoEvent) {}); !errors.Is(err, ErrRestricted) {
		t.Fatalf("RunDotnet restricted err = %v, want ErrRestricted", err)
	}
	if _, statErr := os.Stat(marker); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatal("dotnet stub executed while project was restricted")
	}

	// Trust project and verify detection + global.json resolution.
	folder.SetRestricted(false)
	info, err := folder.DetectDotnetToolchain(context.Background(), settings)
	if err != nil {
		t.Fatalf("DetectDotnetToolchain failed: %v", err)
	}
	if info.CLIPath != dotnetPath || len(info.SDKs) != 3 || info.SelectedSDK != "8.0.404" || !info.GlobalMatched {
		t.Fatalf("unexpected dotnet toolchain info: %+v", info)
	}

	// Trusted restore, build, run.
	collect := func(task DotnetTask) (string, []GoEvent, error) {
		var out strings.Builder
		var events []GoEvent
		err := folder.RunDotnet(context.Background(), settings, task, func(e GoEvent) {
			events = append(events, e)
			out.WriteString(e.Output)
		})
		return out.String(), events, err
	}

	if out, _, err := collect(DotnetTask{Kind: DotnetRestore, Target: "App.csproj"}); err != nil || !strings.Contains(out, "Restored App.csproj") {
		t.Fatalf("restore failed: err=%v out=%q", err, out)
	}
	if out, _, err := collect(DotnetTask{Kind: DotnetBuild, Target: "App.csproj", Configuration: "Release"}); err != nil || !strings.Contains(out, "-c Release") {
		t.Fatalf("build failed: err=%v out=%q", err, out)
	}
	if out, _, err := collect(DotnetTask{Kind: DotnetRun, Target: "App.csproj", Arguments: []string{"--flag"}}); err != nil || !strings.Contains(out, "--project App.csproj") || !strings.Contains(out, "-- --flag") {
		t.Fatalf("run failed: err=%v out=%q", err, out)
	}

	// Trusted test with structured pass/fail/skip events.
	testOut, events, testErr := collect(DotnetTask{Kind: DotnetTest, Target: "App.csproj"})
	if testErr == nil {
		t.Fatal("expected non-zero exit from failing dotnet test stub")
	}
	summary := ParseDotnetTestOutput(testOut)
	if summary.Passed != 1 || summary.Failed != 1 || summary.Skipped != 1 || summary.Total != 3 {
		t.Fatalf("unexpected test summary: %+v", summary)
	}
	if summary.Cases[1].Line != 2 || !strings.HasSuffix(summary.Cases[1].File, "Program.cs") {
		t.Fatalf("failed test stack trace not parsed: %+v", summary.Cases[1])
	}
	var actions []string
	for _, ev := range events {
		if ev.Test != "" && ev.Action != "output" {
			actions = append(actions, ev.Action+":"+ev.Package+"."+ev.Test)
		}
	}
	wantActions := []string{
		"pass:App.Tests.MathTests.Adds",
		"fail:App.Tests.MathTests.Divides",
		"skip:App.Tests.MathTests.Pending",
	}
	if !slices.Equal(actions, wantActions) {
		t.Fatalf("streamed test events = %v, want %v", actions, wantActions)
	}

	// MSBuild build diagnostics parsing.
	msgs := folder.DotnetBuildMessages("Program.cs(2,9): error CS1525: Invalid expression term '' [/tmp/App.csproj]\n")
	if len(msgs) != 1 || msgs[0].Path != "Program.cs" || msgs[0].Start.Line != 1 || !strings.Contains(msgs[0].Text, "CS1525") {
		t.Fatalf("unexpected MSBuild diagnostics: %+v", msgs)
	}

	// Cancellation check.
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()
	sleepBin := writeFakeToolchainExecutable(t, binDir, "dotnet-sleep", `sleep 10`)
	sleepSettings := settings
	sleepSettings.CLIPath = sleepBin
	if err := folder.RunDotnet(ctx, sleepSettings, DotnetTask{Kind: DotnetBuild, Target: "App.csproj"}, func(GoEvent) {}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded on cancelled dotnet task, got %v", err)
	}
}
