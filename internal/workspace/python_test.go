package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func makeMockPythonBinary(t *testing.T, path, scriptBody string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if scriptBody == "" {
		scriptBody = "#!/bin/sh\nexit 0\n"
	}
	if err := os.WriteFile(path, []byte(scriptBody), 0o755); err != nil {
		t.Fatalf("write mock python %s: %v", path, err)
	}
}

func TestPythonDiscoveryPriorityAndSources(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX script fixture")
	}
	tmp := t.TempDir()
	project := filepath.Join(tmp, "myproj")
	home := filepath.Join(tmp, "home")

	// 1. Project-local .venv
	venvPy := filepath.Join(project, ".venv", "bin", "python")
	makeMockPythonBinary(t, venvPy, "")
	if err := os.WriteFile(filepath.Join(project, ".venv", "pyvenv.cfg"),
		[]byte("home = /usr/bin\nversion = 3.12.4\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	venvSite := filepath.Join(project, ".venv", "lib", "python3.12", "site-packages")
	if err := os.MkdirAll(venvSite, 0o755); err != nil {
		t.Fatal(err)
	}

	// 2. pyenv version
	pyenvPy := filepath.Join(home, ".pyenv", "versions", "3.11.9", "bin", "python")
	makeMockPythonBinary(t, pyenvPy, "")

	// 3. mise version
	misePy := filepath.Join(home, ".local", "share", "mise", "installs", "python", "3.13.0", "bin", "python3")
	makeMockPythonBinary(t, misePy, "")

	// 4. asdf version
	asdfPy := filepath.Join(home, ".asdf", "installs", "python", "3.10.14", "bin", "python3")
	makeMockPythonBinary(t, asdfPy, "")

	// 5. conda env via ~/.conda/environments.txt
	condaEnv := filepath.Join(home, "envs", "ml")
	condaPy := filepath.Join(condaEnv, "bin", "python")
	makeMockPythonBinary(t, condaPy, "")
	if err := os.MkdirAll(filepath.Join(condaEnv, "conda-meta"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".conda"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".conda", "environments.txt"), []byte(condaEnv+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 6. System PATH python3
	sysBinDir := filepath.Join(tmp, "sysbin")
	sysPy := filepath.Join(sysBinDir, "python3")
	makeMockPythonBinary(t, sysPy, "")

	// 7. Custom user-added path
	customPy := filepath.Join(tmp, "custom", "bin", "python3.12")
	makeMockPythonBinary(t, customPy, "")

	found := DiscoverPythonInterpreters(PythonDiscoveryOptions{
		ProjectRoot: project,
		HomeDir:     home,
		Env: map[string]string{
			"PATH": sysBinDir,
		},
		LookPath: func(name string) (string, error) {
			if name == "python3" {
				return sysPy, nil
			}
			return "", errors.New("not found")
		},
		CustomPaths: []PythonInterpreterEntry{
			{ID: "custom-1", Name: "My Custom Python", Path: customPy, Kind: PythonKindCustom},
		},
	})

	if len(found) < 7 {
		t.Fatalf("discovered %d interpreters, want at least 7: %+v", len(found), found)
	}
	// First discovered must be project-local .venv
	if found[0].Path != venvPy || found[0].Kind != PythonKindVenv || !found[0].ManagedByProject || found[0].Version != "3.12.4" {
		t.Fatalf("first interpreter = %+v, want project .venv 3.12.4", found[0])
	}
	if len(found[0].SitePackages) != 1 || found[0].SitePackages[0] != venvSite {
		t.Fatalf("venv site-packages = %v, want [%s]", found[0].SitePackages, venvSite)
	}

	kinds := make(map[PythonInterpreterKind]bool)
	names := make(map[string]bool)
	for _, it := range found {
		kinds[it.Kind] = true
		names[it.Name] = true
	}
	for _, want := range []PythonInterpreterKind{
		PythonKindVenv, PythonKindCustom, PythonKindPyenv, PythonKindMise, PythonKindAsdf, PythonKindConda, PythonKindSystem,
	} {
		if !kinds[want] {
			t.Errorf("missing expected interpreter kind %q in %+v", want, found)
		}
	}
	if !names["My Custom Python"] {
		t.Errorf("custom interpreter name not preserved: %+v", found)
	}
}

func TestPythonScanDistInfoAndEggInfoPackages(t *testing.T) {
	site := t.TempDir()

	// dist-info package
	reqDir := filepath.Join(site, "requests-2.32.3.dist-info")
	if err := os.MkdirAll(reqDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(reqDir, "METADATA"), []byte(
		"Metadata-Version: 2.1\nName: requests\nVersion: 2.32.3\nSummary: Python HTTP for Humans.\n\nLong README body\nName: FakeBodyName\n",
	), 0o644); err != nil {
		t.Fatal(err)
	}

	// Editable dist-info package with mixed punctuation
	myPkgDir := filepath.Join(site, "my_local_pkg-0.1.0.dist-info")
	if err := os.MkdirAll(myPkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(myPkgDir, "METADATA"), []byte(
		"Metadata-Version: 2.1\nName: My_Local.Pkg\nVersion: 0.1.0\nSummary: Local editable package\n",
	), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(myPkgDir, "direct_url.json"), []byte(`{"url":"file:///src","dir_info":{"editable":true}}`), 0o644); err != nil {
		t.Fatal(err)
	}

	// Legacy egg-info directory
	eggDir := filepath.Join(site, "legacy_tool-1.2.0.egg-info")
	if err := os.MkdirAll(eggDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(eggDir, "PKG-INFO"), []byte(
		"Metadata-Version: 1.1\nName: legacy-tool\nVersion: 1.2.0\nSummary: Legacy egg\n",
	), 0o644); err != nil {
		t.Fatal(err)
	}

	pkgs, err := ScanPythonPackages([]string{site})
	if err != nil {
		t.Fatalf("ScanPythonPackages: %v", err)
	}
	if len(pkgs) != 3 {
		t.Fatalf("got %d packages, want 3: %+v", len(pkgs), pkgs)
	}
	// Sorted alphabetically: legacy-tool, My_Local.Pkg, requests
	if pkgs[0].Name != "legacy-tool" || pkgs[0].Version != "1.2.0" {
		t.Fatalf("pkg[0] = %+v", pkgs[0])
	}
	if pkgs[1].Name != "My_Local.Pkg" || pkgs[1].NormalizedName != "my-local-pkg" || !pkgs[1].Editable {
		t.Fatalf("pkg[1] = %+v", pkgs[1])
	}
	if pkgs[2].Name != "requests" || pkgs[2].Version != "2.32.3" || pkgs[2].Summary != "Python HTTP for Humans." {
		t.Fatalf("pkg[2] = %+v", pkgs[2])
	}
}

func TestPythonProbeAndOperationsRespectRestrictedMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX script fixture")
	}
	tmp := t.TempDir()
	marker := filepath.Join(tmp, "ran.txt")
	py := filepath.Join(tmp, ".venv", "bin", "python")
	makeMockPythonBinary(t, py, "#!/bin/sh\necho ran > "+marker+"\necho '{\"version\":\"3.12.5\",\"prefix\":\""+filepath.Join(tmp, ".venv")+"\",\"basePrefix\":\"/usr\",\"stdlib\":\"/usr/lib/python3.12\",\"sitePackages\":[]}'\n")
	if err := os.WriteFile(filepath.Join(tmp, ".venv", "pyvenv.cfg"), []byte("version = 3.12.5\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Untrusted probe MUST NOT execute the binary.
	interp, err := ProbePythonInterpreter(context.Background(), py, false)
	if err != nil {
		t.Fatalf("untrusted static probe failed: %v", err)
	}
	if interp.Version != "3.12.5" || interp.Kind != PythonKindVenv {
		t.Fatalf("untrusted static probe = %+v", interp)
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("untrusted probe executed python subprocess!")
	}

	// Untrusted package / venv operations must fail with ErrRestricted.
	if _, err := CreatePythonVenv(context.Background(), py, filepath.Join(tmp, "v2"), false); !errors.Is(err, ErrRestricted) {
		t.Fatalf("CreatePythonVenv untrusted err = %v, want ErrRestricted", err)
	}
	if _, err := InstallPythonPackage(context.Background(), py, "requests", false); !errors.Is(err, ErrRestricted) {
		t.Fatalf("InstallPythonPackage untrusted err = %v, want ErrRestricted", err)
	}
	if _, err := UninstallPythonPackage(context.Background(), py, "requests", false); !errors.Is(err, ErrRestricted) {
		t.Fatalf("UninstallPythonPackage untrusted err = %v, want ErrRestricted", err)
	}
	if _, err := UpgradePythonPackage(context.Background(), py, "requests", false); !errors.Is(err, ErrRestricted) {
		t.Fatalf("UpgradePythonPackage untrusted err = %v, want ErrRestricted", err)
	}
	if _, err := CheckOutdatedPythonPackages(context.Background(), py, false); !errors.Is(err, ErrRestricted) {
		t.Fatalf("CheckOutdatedPythonPackages untrusted err = %v, want ErrRestricted", err)
	}

	// Package spec validation rejects flag injection.
	if err := ValidatePythonPackageSpec("--index-url=http://evil"); err == nil {
		t.Fatal("expected ValidatePythonPackageSpec to reject leading '-'")
	}

	// Trusted probe executes the binary and returns live metadata.
	live, err := ProbePythonInterpreter(context.Background(), py, true)
	if err != nil {
		t.Fatalf("trusted live probe failed: %v", err)
	}
	if live.Version != "3.12.5" || live.StdlibPath != "/usr/lib/python3.12" {
		t.Fatalf("trusted live probe = %+v", live)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("trusted probe did not execute binary: %v", err)
	}
}
