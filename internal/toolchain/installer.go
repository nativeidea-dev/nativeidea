package toolchain

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

func (m *Manager) installFromPackage(ctx context.Context, spec ToolSpec, stageOnly bool, progress func(InstallProgress)) (ToolState, error) {
	if spec.PackageInstall == nil {
		return ToolState{}, fmt.Errorf("%w: %s has no package installer configured", ErrNoReleaseProvider, spec.ID)
	}
	toolDir, err := m.ToolDir(spec.ID)
	if err != nil {
		return ToolState{}, err
	}
	if err := os.MkdirAll(toolDir, 0o755); err != nil {
		return ToolState{}, err
	}
	stagingDir, err := os.MkdirTemp(toolDir, ".staging-*")
	if err != nil {
		return ToolState{}, err
	}
	defer func() { _ = os.RemoveAll(stagingDir) }()

	unpackDir := filepath.Join(stagingDir, "unpacked")
	if err := os.MkdirAll(unpackDir, 0o755); err != nil {
		return ToolState{}, err
	}

	report := func(stage string) {
		if progress != nil {
			progress(InstallProgress{
				ToolID: spec.ID,
				Stage:  stage,
			})
		}
	}
	report("downloading")

	pkg := spec.PackageInstall
	env := m.commandEnv(ctx)
	var (
		version       string
		installed     bool
		isPythonVenv  bool
		isGemHome     bool
		stagingVenv   string
		stagingGems   string
		attemptErrors []string
	)

	if pkg.GoPackage != "" && !installed {
		if goBin, err := m.lookPathFiltered("go"); err == nil && goBin != "" {
			if v, err := m.runGoPackageInstall(ctx, goBin, pkg.GoPackage, unpackDir, env); err == nil {
				version = v
				installed = true
			} else {
				attemptErrors = append(attemptErrors, "go install: "+err.Error())
			}
		} else {
			attemptErrors = append(attemptErrors, "go not found on PATH")
		}
	}

	if len(pkg.PipPackages) > 0 && !installed {
		stagingVenv = filepath.Join(unpackDir, "venv")
		if v, err := m.runPythonPackageInstall(ctx, pkg.PipPackages, unpackDir, stagingVenv, env); err == nil {
			version = v
			installed = true
			isPythonVenv = true
		} else {
			attemptErrors = append(attemptErrors, err.Error())
		}
	}

	if len(pkg.NPMPackages) > 0 && !installed {
		if npmBin, err := m.lookPathFiltered("npm"); err == nil && npmBin != "" {
			if v, err := m.runNPMPackageInstall(ctx, npmBin, pkg.NPMPackages, unpackDir, env); err == nil {
				version = v
				installed = true
			} else {
				attemptErrors = append(attemptErrors, "npm install: "+err.Error())
			}
		} else {
			attemptErrors = append(attemptErrors, "npm not found on PATH")
		}
	}

	if len(pkg.GemPackages) > 0 && !installed {
		if gemBin, err := m.lookPathFiltered("gem"); err == nil && gemBin != "" {
			stagingGems = filepath.Join(unpackDir, "gems")
			if v, err := m.runGemPackageInstall(ctx, gemBin, pkg.GemPackages, unpackDir, stagingGems, env); err == nil {
				version = v
				installed = true
				isGemHome = true
			} else {
				attemptErrors = append(attemptErrors, "gem install: "+err.Error())
			}
		} else {
			attemptErrors = append(attemptErrors, "gem not found on PATH")
		}
	}

	if pkg.DotnetTool != "" && !installed {
		if dotnetBin, err := m.lookPathFiltered("dotnet"); err == nil && dotnetBin != "" {
			if v, err := m.runDotnetToolInstall(ctx, dotnetBin, pkg.DotnetTool, unpackDir, env); err == nil {
				version = v
				installed = true
			} else {
				attemptErrors = append(attemptErrors, "dotnet tool install: "+err.Error())
			}
		} else {
			attemptErrors = append(attemptErrors, "dotnet not found on PATH")
		}
	}

	if (pkg.CargoPackage != "" || pkg.CargoGitURL != "") && !installed {
		if cargoBin, err := m.lookPathFiltered("cargo"); err == nil && cargoBin != "" {
			if v, err := m.runCargoPackageInstall(ctx, cargoBin, pkg.CargoPackage, pkg.CargoGitURL, unpackDir, env); err == nil {
				version = v
				installed = true
			} else {
				attemptErrors = append(attemptErrors, "cargo install: "+err.Error())
			}
		} else {
			attemptErrors = append(attemptErrors, "cargo not found on PATH")
		}
	}

	if !installed {
		if len(attemptErrors) == 0 {
			return ToolState{}, fmt.Errorf("%w: no supported package manager configured for %s", ErrNoReleaseProvider, spec.ID)
		}
		return ToolState{}, fmt.Errorf("install %s failed: %s", spec.ID, strings.Join(attemptErrors, "; "))
	}

	binaryName := platformBinaryName(spec.BinaryName)
	relBinary, err := locateUnpackedBinaryForSpec(unpackDir, binaryName, spec.BinaryAliases, spec.BinaryPrefixes)
	if err != nil && isPythonVenv && pkg.PythonModule != "" {
		if wrapped, wrapErr := writePythonModuleLauncher(unpackDir, stagingVenv, binaryName, pkg.PythonModule); wrapErr == nil {
			relBinary, err = wrapped, nil
		}
	}
	if err != nil {
		return ToolState{}, err
	}
	if isGemHome && stagingGems != "" {
		if wrapped, wrapErr := writeGemLauncher(unpackDir, binaryName, relBinary); wrapErr == nil {
			relBinary = wrapped
		}
	}
	if runtime.GOOS != "windows" {
		_ = os.Chmod(filepath.Join(unpackDir, filepath.FromSlash(relBinary)), 0o755)
	}

	version = sanitizeInstalledVersion(version)
	if version == "" {
		version = m.probeBinaryVersion(ctx, filepath.Join(unpackDir, filepath.FromSlash(relBinary)), spec.VersionArgs, env)
	}
	if version == "" {
		version = "managed-" + m.now().UTC().Format("20060102150405")
	}

	var state ToolState
	if stageOnly {
		report("staging")
		state, err = m.stageUnpacked(toolDir, stagingDir, unpackDir, spec.ID, version, relBinary, "")
	} else {
		report("activating")
		state, err = m.activateUnpacked(toolDir, stagingDir, unpackDir, spec.ID, version, relBinary, "")
	}
	if err != nil {
		return ToolState{}, err
	}
	if isPythonVenv && stagingVenv != "" {
		finalVenv := filepath.Join(toolDir, version, "venv")
		relocateVenvShebangs(finalVenv, stagingVenv, finalVenv)
	}
	return state, nil
}

func (m *Manager) runGoPackageInstall(ctx context.Context, goBin, goPkg, unpackDir string, baseEnv []string) (string, error) {
	cmdEnv := withEnvOverride(baseEnv, "GOBIN", unpackDir)
	cmd := exec.CommandContext(ctx, goBin, "install", goPkg)
	cmd.Dir = unpackDir
	cmd.Env = cmdEnv
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", formatSubprocessError(err, out)
	}
	if _, ver, ok := strings.Cut(goPkg, "@"); ok && ver != "" && ver != "latest" {
		return strings.TrimPrefix(ver, "v"), nil
	}
	return "", nil
}

func (m *Manager) runNPMPackageInstall(ctx context.Context, npmBin string, packages []string, unpackDir string, baseEnv []string) (string, error) {
	args := []string{"install", "--prefix", unpackDir, "--no-audit", "--no-fund"}
	args = append(args, packages...)
	cmd := exec.CommandContext(ctx, npmBin, args...)
	cmd.Dir = unpackDir
	cmd.Env = baseEnv
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", formatSubprocessError(err, out)
	}
	if len(packages) > 0 {
		pkgName := stripNPMPackageVersion(packages[0])
		pkgJSON := filepath.Join(unpackDir, "node_modules", filepath.FromSlash(pkgName), "package.json")
		if data, readErr := os.ReadFile(pkgJSON); readErr == nil {
			var meta struct {
				Version string `json:"version"`
			}
			if json.Unmarshal(data, &meta) == nil && meta.Version != "" {
				return meta.Version, nil
			}
		}
	}
	return "", nil
}

func (m *Manager) runPythonPackageInstall(ctx context.Context, packages []string, unpackDir, venvDir string, baseEnv []string) (string, error) {
	venvPython := filepath.Join(venvDir, "bin", "python")
	if runtime.GOOS == "windows" {
		venvPython = filepath.Join(venvDir, "Scripts", "python.exe")
	}
	if uvBin, err := m.lookPathFiltered("uv"); err == nil && uvBin != "" {
		venvCmd := exec.CommandContext(ctx, uvBin, "venv", venvDir)
		venvCmd.Dir = unpackDir
		venvCmd.Env = baseEnv
		if out, err := venvCmd.CombinedOutput(); err == nil {
			args := append([]string{"pip", "install", "--python", venvPython}, packages...)
			pipCmd := exec.CommandContext(ctx, uvBin, args...)
			pipCmd.Dir = unpackDir
			pipCmd.Env = baseEnv
			if out, err := pipCmd.CombinedOutput(); err == nil {
				return "", nil
			} else {
				return "", fmt.Errorf("uv pip install: %w", formatSubprocessError(err, out))
			}
		} else if ctx.Err() != nil {
			return "", formatSubprocessError(err, out)
		}
	}

	var pyBin string
	for _, cand := range []string{"python3", "python"} {
		if p, err := m.lookPathFiltered(cand); err == nil && p != "" {
			pyBin = p
			break
		}
	}
	if pyBin == "" {
		return "", errors.New("python3/uv not found on PATH")
	}
	venvCmd := exec.CommandContext(ctx, pyBin, "-m", "venv", venvDir)
	venvCmd.Dir = unpackDir
	venvCmd.Env = baseEnv
	if out, err := venvCmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("python -m venv: %w", formatSubprocessError(err, out))
	}
	args := append([]string{"-m", "pip", "install", "--disable-pip-version-check"}, packages...)
	pipCmd := exec.CommandContext(ctx, venvPython, args...)
	pipCmd.Dir = unpackDir
	pipCmd.Env = baseEnv
	if out, err := pipCmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("pip install: %w", formatSubprocessError(err, out))
	}
	return "", nil
}

func (m *Manager) runGemPackageInstall(ctx context.Context, gemBin string, packages []string, unpackDir, gemHome string, baseEnv []string) (string, error) {
	binDir := filepath.Join(unpackDir, "bin")
	if err := os.MkdirAll(gemHome, 0o755); err != nil {
		return "", err
	}
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		return "", err
	}
	args := []string{"install", "--no-document", "--install-dir", gemHome, "--bindir", binDir}
	args = append(args, packages...)
	cmd := exec.CommandContext(ctx, gemBin, args...)
	cmd.Dir = unpackDir
	cmd.Env = withEnvOverride(withEnvOverride(baseEnv, "GEM_HOME", gemHome), "GEM_PATH", gemHome)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", formatSubprocessError(err, out)
	}
	return "", nil
}

func (m *Manager) runDotnetToolInstall(ctx context.Context, dotnetBin, pkg, unpackDir string, baseEnv []string) (string, error) {
	cmd := exec.CommandContext(ctx, dotnetBin, "tool", "install", "--tool-path", unpackDir, pkg)
	cmd.Dir = unpackDir
	cmd.Env = baseEnv
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", formatSubprocessError(err, out)
	}
	return "", nil
}

func (m *Manager) runCargoPackageInstall(ctx context.Context, cargoBin, pkg, gitURL, unpackDir string, baseEnv []string) (string, error) {
	args := []string{"install", "--locked", "--root", unpackDir}
	if gitURL != "" {
		args = append(args, "--git", gitURL)
	}
	if pkg != "" {
		args = append(args, pkg)
	}
	cmd := exec.CommandContext(ctx, cargoBin, args...)
	cmd.Dir = unpackDir
	cmd.Env = baseEnv
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", formatSubprocessError(err, out)
	}
	return "", nil
}

func writePythonModuleLauncher(unpackDir, venvDir, binaryName, moduleName string) (string, error) {
	return writePythonModuleLauncherForOS(unpackDir, venvDir, binaryName, moduleName, runtime.GOOS)
}

func writePythonModuleLauncherForOS(unpackDir, venvDir, binaryName, moduleName, goos string) (string, error) {
	if err := validatePythonModuleName(moduleName); err != nil {
		return "", err
	}
	stem := strings.TrimSuffix(strings.TrimSuffix(binaryName, ".exe"), ".EXE")
	if err := validateSegment(stem); err != nil {
		return "", fmt.Errorf("%w: invalid launcher name %q", ErrUnsafeArchiveEntry, binaryName)
	}
	if err := validateLauncherRelPath(stem); err != nil {
		return "", err
	}
	if goos == "windows" {
		rel := filepath.ToSlash(filepath.Join("venv", "Scripts", stem+".cmd"))
		dest := filepath.Join(unpackDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return "", err
		}
		script := fmt.Sprintf("@echo off\r\nsetlocal DisableDelayedExpansion\r\n\"%%~dp0python.exe\" -m %s %%*\r\n", moduleName)
		if err := os.WriteFile(dest, []byte(script), 0o755); err != nil {
			return "", err
		}
		return rel, nil
	}
	rel := filepath.ToSlash(filepath.Join("venv", "bin", stem))
	dest := filepath.Join(unpackDir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return "", err
	}
	script := fmt.Sprintf("#!/bin/sh\nDIR=$(CDPATH= cd -- \"$(dirname -- \"$0\")\" && pwd)\nexec \"$DIR/python\" -m '%s' \"$@\"\n", posixSingleQuoteEscape(moduleName))
	if err := os.WriteFile(dest, []byte(script), 0o755); err != nil {
		return "", err
	}
	return rel, nil
}

func writeGemLauncher(unpackDir, binaryName, targetRel string) (string, error) {
	return writeGemLauncherForOS(unpackDir, binaryName, targetRel, runtime.GOOS)
}

func writeGemLauncherForOS(unpackDir, binaryName, targetRel, goos string) (string, error) {
	relSlash := filepath.ToSlash(filepath.Clean(targetRel))
	if err := validateLauncherRelPath(relSlash); err != nil {
		return "", err
	}
	stem := strings.TrimSuffix(strings.TrimSuffix(binaryName, ".exe"), ".EXE")
	if err := validateSegment(stem); err != nil {
		return "", fmt.Errorf("%w: invalid launcher name %q", ErrUnsafeArchiveEntry, binaryName)
	}
	if err := validateLauncherRelPath(stem); err != nil {
		return "", err
	}
	if goos == "windows" {
		launcher := stem + ".cmd"
		winTarget := strings.ReplaceAll(relSlash, "/", "\\")
		script := fmt.Sprintf("@echo off\r\nsetlocal DisableDelayedExpansion\r\nset \"GEM_HOME=%%~dp0gems\"\r\nset \"GEM_PATH=%%~dp0gems\"\r\n\"%%~dp0%s\" %%*\r\n", winTarget)
		if err := os.WriteFile(filepath.Join(unpackDir, launcher), []byte(script), 0o755); err != nil {
			return "", err
		}
		return launcher, nil
	}
	launcher := stem
	script := fmt.Sprintf("#!/bin/sh\nDIR=$(CDPATH= cd -- \"$(dirname -- \"$0\")\" && pwd)\nexport GEM_HOME=\"$DIR/gems\"\nexport GEM_PATH=\"$DIR/gems\"\nexec \"$DIR/\"'%s' \"$@\"\n", posixSingleQuoteEscape(relSlash))
	if err := os.WriteFile(filepath.Join(unpackDir, launcher), []byte(script), 0o755); err != nil {
		return "", err
	}
	return launcher, nil
}

func (m *Manager) probeBinaryVersion(ctx context.Context, binPath string, args []string, env []string) string {
	if binPath == "" || len(args) == 0 {
		return ""
	}
	cmd := exec.CommandContext(ctx, binPath, args...)
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		return ""
	}
	for _, field := range strings.Fields(string(out)) {
		trimmed := strings.Trim(field, "vV(),;:")
		if len(trimmed) > 0 && trimmed[0] >= '0' && trimmed[0] <= '9' && strings.Contains(trimmed, ".") {
			if cleaned := sanitizeInstalledVersion(trimmed); cleaned != "" {
				return cleaned
			}
		}
	}
	return ""
}

func sanitizeInstalledVersion(raw string) string {
	raw = strings.TrimPrefix(strings.TrimSpace(raw), "v")
	if raw == "" {
		return ""
	}
	var b strings.Builder
	for _, r := range raw {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_' || r == '+' {
			b.WriteRune(r)
		}
	}
	out := strings.Trim(b.String(), ".")
	if validateSegment(out) != nil {
		return ""
	}
	return out
}

func stripNPMPackageVersion(pkg string) string {
	pkg = strings.TrimSpace(pkg)
	if strings.HasPrefix(pkg, "@") {
		if idx := strings.LastIndex(pkg, "@"); idx > 0 {
			return pkg[:idx]
		}
		return pkg
	}
	if name, _, ok := strings.Cut(pkg, "@"); ok {
		return name
	}
	return pkg
}

func withEnvOverride(baseEnv []string, key, value string) []string {
	out := make([]string, 0, len(baseEnv)+1)
	for _, entry := range baseEnv {
		k, _, ok := strings.Cut(entry, "=")
		if ok && strings.EqualFold(k, key) {
			continue
		}
		out = append(out, entry)
	}
	return append(out, key+"="+value)
}

func formatSubprocessError(err error, output []byte) error {
	trimmed := strings.TrimSpace(string(output))
	if trimmed == "" {
		return err
	}
	lines := strings.Split(trimmed, "\n")
	if len(lines) > 4 {
		lines = lines[len(lines)-4:]
	}
	summary := strings.TrimSpace(strings.Join(lines, " | "))
	if len(summary) > 360 {
		summary = summary[len(summary)-360:]
	}
	return fmt.Errorf("%w: %s", err, summary)
}

func relocateVenvShebangs(venvDir, oldPrefix, newPrefix string) {
	if runtime.GOOS == "windows" || oldPrefix == "" || newPrefix == "" || oldPrefix == newPrefix {
		return
	}
	binDir := filepath.Join(venvDir, "bin")
	entries, err := os.ReadDir(binDir)
	if err != nil {
		return
	}
	oldShebang := []byte("#!" + oldPrefix)
	newShebang := []byte("#!" + newPrefix)
	oldBytes := []byte(oldPrefix)
	newBytes := []byte(newPrefix)
	shHeaderLF := []byte("#!/bin/sh\n")
	shHeaderCRLF := []byte("#!/bin/sh\r\n")
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		p := filepath.Join(binDir, entry.Name())
		info, err := os.Lstat(p)
		if err != nil || info.Mode()&os.ModeSymlink != 0 || info.Size() == 0 || info.Size() > 512*1024 {
			continue
		}
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		if bytes.HasPrefix(data, oldShebang) {
			updated := append(append([]byte(nil), newShebang...), data[len(oldShebang):]...)
			_ = os.WriteFile(p, updated, info.Mode().Perm())
			continue
		}
		// Handle space-safe pip/uv wrapper scripts (e.g. macOS "Application Support"):
		// #!/bin/sh
		// '''exec' '/path/with spaces/venv/bin/python' "$0" "$@"
		// ' '''
		if bytes.HasPrefix(data, shHeaderLF) || bytes.HasPrefix(data, shHeaderCRLF) {
			headerEnd := min(len(data), 512)
			head := data[:headerEnd]
			if bytes.Contains(head, []byte("exec")) && bytes.Contains(head, oldBytes) {
				replacedHead := bytes.ReplaceAll(head, oldBytes, newBytes)
				updated := append(replacedHead, data[headerEnd:]...)
				_ = os.WriteFile(p, updated, info.Mode().Perm())
			}
		}
	}
}
