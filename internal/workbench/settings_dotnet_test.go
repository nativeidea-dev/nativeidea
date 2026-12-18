package workbench

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nativeidea-dev/nativeidea/locales"
)

func createDotnetFixtureProject(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeSearchFixture(t, root, "global.json", `{"sdk":{"version":"8.0.400","rollForward":"latestPatch"}}`)
	writeSearchFixture(t, root, "Sample.sln", `Microsoft Visual Studio Solution File, Format Version 12.00
Project("{FAE04EC0-301F-11D3-BF4B-00C04F79EFBC}") = "App", "src\App\App.csproj", "{11111111-1111-1111-1111-111111111111}"
EndProject
Project("{FAE04EC0-301F-11D3-BF4B-00C04F79EFBC}") = "App.Tests", "tests\App.Tests\App.Tests.csproj", "{22222222-2222-2222-2222-222222222222}"
EndProject
`)
	writeSearchFixture(t, root, "src/App/App.csproj", `<Project Sdk="Microsoft.NET.Sdk">
  <PropertyGroup>
    <OutputType>Exe</OutputType>
    <TargetFramework>net8.0</TargetFramework>
  </PropertyGroup>
</Project>`)
	writeSearchFixture(t, root, "src/App/Program.cs", "Console.WriteLine(\"Hello\");\n")
	writeSearchFixture(t, root, "tests/App.Tests/App.Tests.csproj", `<Project Sdk="Microsoft.NET.Sdk">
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
	return root
}

func writeFakeDotnetCLI(t *testing.T, marker string) string {
	t.Helper()
	binDir := t.TempDir()
	touchLine := ""
	if marker != "" {
		touchLine = `touch "` + marker + `"`
	}
	return writeFakeToolScript(t, binDir, "dotnet", touchLine+`
case "$1" in
  --list-sdks)
    printf "8.0.401 [/usr/local/share/dotnet/sdk]\n8.0.404 [/usr/local/share/dotnet/sdk]\n9.0.100 [/usr/local/share/dotnet/sdk]\n"
    ;;
  --info)
    printf ".NET SDK:\n Version:           9.0.100\n"
    ;;
  restore)
    echo "Restored solution successfully: $*"
    ;;
  build)
    echo "Build succeeded cleanly: $*"
    ;;
  run)
    echo "Hello from dotnet app: $*"
    ;;
  test)
    printf "  Passed App.Tests.MathTests.Adds [8 ms]\n"
    printf "  Failed App.Tests.MathTests.Divides [3 ms]\n"
    printf "     at App.Tests.MathTests.Divides() in src/App/Program.cs:line 1\n"
    printf "  Skipped App.Tests.MathTests.Pending\n"
    printf "Failed!  - Failed: 1, Passed: 1, Skipped: 1, Total: 3\n"
    exit 1
    ;;
esac
`)
}

func TestDotnetSettingsDetectionAndLifecycle(t *testing.T) {
	root := createDotnetFixtureProject(t)
	dotnetPath := writeFakeDotnetCLI(t, "")

	app := startLocalProject(t, root)
	settings := openSettingsSearchResult(t, app, "global.json", ".NET")
	settings.WaitFor("id:languages.dotnet", uiWait)
	waitTextContains(t, settings, "id:settings.dotnet.globalJSON", "8.0.400")
	settings.WaitFor("id:settings.dotnet.workspace >> text:Sample.sln", uiWait)
	settings.WaitFor("id:settings.dotnet.workspace >> text:src/App/App.csproj", uiWait)
	settings.WaitFor("id:settings.dotnet.workspace >> text:tests/App.Tests/App.Tests.csproj", uiWait)

	// Detect SDKs and verify global.json matching.
	settings.Type("id:settings.dotnet.cliPath", dotnetPath)
	settings.Press("id:settings.dotnet.detect")
	gotStatus := waitTextContains(t, settings, "id:settings.dotnet.status", "SDK 8.0.404")
	if !strings.Contains(gotStatus, "global.json matched") {
		t.Fatalf("unexpected dotnet status: %q", gotStatus)
	}

	// Reset discards draft changes.
	settings.Press("id:settings.dotnet.restoreOnLoad")
	settings.WaitFor("id:settings.reset", uiWait)
	settings.Press("id:settings.reset")
	if got := settings.Find("id:settings.dotnet.cliPath").Text; got != "" {
		t.Fatalf("Reset did not restore cliPath, got %q", got)
	}
	if !settings.Find("id:settings.dotnet.restoreOnLoad").Props.Checked {
		t.Fatal("Reset did not restore restoreOnLoad")
	}

	// Cancel discards draft edits.
	settings.Type("id:settings.dotnet.cliPath", dotnetPath)
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	settings = openSettingsSearchResult(t, app, "global.json", ".NET")
	settings.WaitFor("id:languages.dotnet", uiWait)
	if got := settings.Find("id:settings.dotnet.cliPath").Text; got != "" {
		t.Fatalf("Cancel persisted cliPath = %q", got)
	}

	// Apply, OK, and Reopen persist CLI path, SDK version, Release configuration and restoreOnLoad.
	settings.Type("id:settings.dotnet.cliPath", dotnetPath)
	settings.Press("id:settings.dotnet.detect")
	waitTextContains(t, settings, "id:settings.dotnet.status", "SDK 8.0.404")
	settings.Press("id:settings.dotnet.sdkVersion")
	settings.Press(`role:option "9.0.100"`)
	settings.Press("id:settings.dotnet.configuration")
	settings.Press(`role:option "Release"`)
	settings.Press("id:settings.dotnet.restoreOnLoad")
	settings.Press("id:settings.apply")
	if !settings.Find("id:settings.apply").Props.Disabled {
		t.Fatal("Apply left .NET settings pending")
	}
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	settings = openSettingsSearchResult(t, app, "global.json", ".NET")
	settings.WaitFor("id:languages.dotnet", uiWait)
	if got := settings.Find("id:settings.dotnet.cliPath").Text; got != dotnetPath {
		t.Fatalf("reopened cliPath = %q, want %q", got, dotnetPath)
	}
	if settings.Find("id:settings.dotnet.restoreOnLoad").Props.Checked {
		t.Fatal("reopened restoreOnLoad did not persist false")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func TestDotnetProjectIntegrationRunBuildTestAndTrust(t *testing.T) {
	// Part 1: Untrusted project discovers .sln/.csproj in pure Go, but blocks all external dotnet actions.
	restrictedRoot := createDotnetFixtureProject(t)
	marker := filepath.Join(t.TempDir(), "dotnet-restricted-ran")
	restrictedDotnet := writeFakeDotnetCLI(t, marker)

	var restrictedWB *workbench
	restrictedApp := startWelcomeFixture(t, func(value *workbench) { restrictedWB = value; restrictedWB.openProject(restrictedRoot) })
	restrictedApp.WaitFor("id:project-trust.dialog", uiWait)
	restrictedApp.Press("id:project-trust.preview")
	restrictedApp.WaitFor("id:project-trust.banner", uiWait)

	// Verify actions are blocked by Restricted Mode.
	tr := locales.In("en")
	for _, actionID := range []string{dotnetRestoreID, dotnetBuildID, dotnetRunID, dotnetTestID} {
		var reason string
		restrictedApp.Post(func() {
			reason = restrictedWB.actions.byID(actionID).unavailable(tr, "")
		})
		restrictedApp.Settle()
		if reason != tr.ProjectRestricted() {
			t.Fatalf("action %s restricted reason = %q, want %q", actionID, reason, tr.ProjectRestricted())
		}
	}

	// Settings › .NET still shows pure-Go discovered project model, while Detect is blocked.
	settings := openSettingsSearchResult(t, restrictedApp, "global.json", ".NET")
	settings.WaitFor("id:settings.dotnet.workspace >> text:Sample.sln", uiWait)
	settings.Type("id:settings.dotnet.cliPath", restrictedDotnet)
	settings.Press("id:settings.dotnet.detect")
	waitTextContains(t, settings, "id:settings.dotnet.status", "Restricted Mode")
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("dotnet stub was invoked while project was in Restricted Mode")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(restrictedApp)

	// Part 2: Trusted project runs restore, build, run, and test with structured test tree output.
	trustedRoot := createDotnetFixtureProject(t)
	dotnetPath := writeFakeDotnetCLI(t, "")

	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) {
		w = value
		openTrustedFixture(t, w, trustedRoot)
	})
	app.WaitFor("id:folder-entries", uiWait)

	// Configure fake dotnet CLI and Release build configuration via Settings.
	settings = openSettingsSearchResult(t, app, "global.json", ".NET")
	settings.WaitFor("id:settings.dotnet.workspace >> text:Sample.sln", uiWait)
	settings.Type("id:settings.dotnet.cliPath", dotnetPath)
	settings.Press("id:settings.dotnet.configuration")
	settings.Press(`role:option "Release"`)
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	// Run dotnet restore.
	app.Post(func() { w.runAction(dotnetRestoreID) })
	app.WaitFor("id:build-tool-window", uiWait)
	app.WaitFor("id:build-tool-window >> text:Restored solution successfully", executionWait)

	// Run dotnet build (using configured Release configuration).
	app.Post(func() { w.runAction(dotnetBuildID) })
	app.WaitFor("id:build-tool-window >> text:Build succeeded cleanly", executionWait)
	app.WaitFor("id:build-tool-window >> text:-c Release", executionWait)

	// Run dotnet run.
	app.Post(func() { w.runAction(dotnetRunID) })
	app.WaitFor("id:run-output >> text:Hello from dotnet app", executionWait)

	// Run dotnet test and verify structured pass/fail/skip test tree in Run tool window.
	app.Post(func() { w.runAction(dotnetTestID) })
	app.WaitFor("id:go-test-tree >> role:treeitem Adds", executionWait)
	app.WaitFor("id:go-test-tree >> role:treeitem Divides", executionWait)
	app.WaitFor("id:go-test-tree >> role:treeitem Pending", executionWait)
}
