package toolchain

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
)

func (m *Manager) installFromPackage(ctx context.Context, spec ToolSpec, opts installOptions, targetVersion string, progress func(InstallProgress)) (ToolState, error) {
	if spec.PackageInstall == nil {
		return ToolState{}, fmt.Errorf("%w: %s has no package installer configured", ErrNoReleaseProvider, spec.ID)
	}
	if opts.policyCheck != nil {
		if err := opts.policyCheck(); err != nil {
			return ToolState{}, err
		}
	}
	toolsRoot, toolRoot, _, canonToolDir, err := openManagedToolDir(m.toolsDir, spec.ID, true)
	if err != nil {
		return ToolState{}, err
	}
	defer toolsRoot.Close()
	defer toolRoot.Close()

	stagingName := ".staging-" + randomHexToken(8)
	if err := toolRoot.Mkdir(stagingName, 0o700); err != nil {
		return ToolState{}, err
	}
	stagingDir := filepath.Join(canonToolDir, stagingName)
	defer func() { _ = toolRoot.RemoveAll(stagingName) }()

	unpackDir := filepath.Join(stagingDir, "unpacked")
	if err := os.MkdirAll(unpackDir, 0o755); err != nil {
		return ToolState{}, err
	}
	cacheDir := filepath.Join(stagingDir, "cache")
	_ = os.MkdirAll(cacheDir, 0o700)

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
	env = withEnvOverride(env, "npm_config_cache", filepath.Join(cacheDir, "npm"))
	env = withEnvOverride(env, "PIP_CACHE_DIR", filepath.Join(cacheDir, "pip"))
	env = withEnvOverride(env, "UV_CACHE_DIR", filepath.Join(cacheDir, "uv"))
	env = withEnvOverride(env, "XDG_CACHE_HOME", filepath.Join(cacheDir, "xdg"))
	env = withEnvOverride(env, "GOPATH", filepath.Join(cacheDir, "gopath"))
	env = withEnvOverride(env, "GOMODCACHE", filepath.Join(cacheDir, "gomodcache"))
	env = withEnvOverride(env, "GOCACHE", filepath.Join(cacheDir, "gocache"))
	env = withEnvOverride(env, "CARGO_HOME", filepath.Join(cacheDir, "cargo"))
	env = withEnvOverride(env, "GEM_SPEC_CACHE", filepath.Join(cacheDir, "gemspec"))
	env = withEnvOverride(env, "DOTNET_CLI_HOME", filepath.Join(cacheDir, "dotnet"))
	env = withEnvOverride(env, "NUGET_PACKAGES", filepath.Join(cacheDir, "nuget"))
	targetVersion = sanitizeInstalledVersion(targetVersion)
	if opts.candidate != nil && opts.candidate.Version != "" && targetVersion == "" {
		targetVersion = sanitizeInstalledVersion(opts.candidate.Version)
	}
	if targetVersion != "" {
		candPrerelease := isPrereleaseVersion(targetVersion)
		if opts.candidate != nil {
			candPrerelease = opts.candidate.Prerelease || candPrerelease
		}
		if err := validateCandidateForOptions(spec, targetVersion, candPrerelease, opts); err != nil {
			return ToolState{}, err
		}
	}

	var (
		version       string
		installed     bool
		isPythonVenv  bool
		isGemHome     bool
		stagingVenv   string
		stagingGems   string
		attemptErrors []error
	)

	// When a winning candidate ReleaseInfo is supplied by a provider (e.g.
	// CompositeReleaseProvider with both NPM and PyPI configured for pyright or
	// basedpyright), strictly dispatch ONLY to the package manager matching
	// candidate.Source so an npm tarball candidate is NEVER handed to uv/pip
	// and a PyPI wheel candidate is NEVER handed to npm.
	wantedSource := ReleaseSourceUnknown
	if opts.candidate != nil {
		wantedSource = opts.candidate.Source
	}

	if pkg.GoPackage != "" && !installed && (wantedSource == ReleaseSourceUnknown || wantedSource == ReleaseSourceGoProxy) {
		if goBin, err := m.lookPathFiltered("go"); err == nil && goBin != "" {
			goSpec := pinGoPackageVersion(pkg.GoPackage, targetVersion)
			if v, err := m.runGoPackageInstall(ctx, goBin, goSpec, unpackDir, env); err == nil {
				if opts.requireIntegrity {
					version = v
				}
				installed = true
			} else {
				attemptErrors = append(attemptErrors, fmt.Errorf("go install: %w", err))
			}
		} else {
			attemptErrors = append(attemptErrors, errors.New("go not found on PATH"))
		}
	}

	if len(pkg.NPMPackages) > 0 && !installed && wantedSource == ReleaseSourceNPM {
		if v, npmBinRel, err := m.installNPMWithIntegrity(ctx, spec, opts, targetVersion, stagingDir, unpackDir, env); err == nil {
			version = v
			installed = true
			_ = npmBinRel
		} else {
			attemptErrors = append(attemptErrors, fmt.Errorf("npm install: %w", err))
		}
	}

	if len(pkg.PipPackages) > 0 && !installed && (wantedSource == ReleaseSourceUnknown || wantedSource == ReleaseSourcePyPI) {
		stagingVenv = filepath.Join(unpackDir, "venv")
		if v, err := m.installPythonWithIntegrity(ctx, spec, opts, targetVersion, stagingDir, unpackDir, stagingVenv, env); err == nil {
			version = v
			installed = true
			isPythonVenv = true
		} else {
			attemptErrors = append(attemptErrors, err)
		}
	}

	if len(pkg.NPMPackages) > 0 && !installed && wantedSource == ReleaseSourceUnknown {
		if v, npmBinRel, err := m.installNPMWithIntegrity(ctx, spec, opts, targetVersion, stagingDir, unpackDir, env); err == nil {
			version = v
			installed = true
			if npmBinRel != "" {
				// Already located/wrapped directly from verified tarball.
				_ = npmBinRel
			}
		} else {
			attemptErrors = append(attemptErrors, fmt.Errorf("npm install: %w", err))
		}
	}

	if len(pkg.GemPackages) > 0 && !installed && wantedSource == ReleaseSourceUnknown {
		if gemBin, err := m.lookPathFiltered("gem"); err == nil && gemBin != "" {
			stagingGems = filepath.Join(unpackDir, "gems")
			if v, err := m.runGemPackageInstall(ctx, gemBin, pkg.GemPackages, unpackDir, stagingGems, env); err == nil {
				version = v
				installed = true
				isGemHome = true
			} else {
				attemptErrors = append(attemptErrors, fmt.Errorf("gem install: %w", err))
			}
		} else {
			attemptErrors = append(attemptErrors, errors.New("gem not found on PATH"))
		}
	}

	if pkg.DotnetTool != "" && !installed && wantedSource == ReleaseSourceUnknown {
		if dotnetBin, err := m.lookPathFiltered("dotnet"); err == nil && dotnetBin != "" {
			if v, err := m.runDotnetToolInstall(ctx, dotnetBin, pkg.DotnetTool, unpackDir, env); err == nil {
				version = v
				installed = true
			} else {
				attemptErrors = append(attemptErrors, fmt.Errorf("dotnet tool install: %w", err))
			}
		} else {
			attemptErrors = append(attemptErrors, errors.New("dotnet not found on PATH"))
		}
	}

	if (pkg.CargoPackage != "" || pkg.CargoGitURL != "") && !installed && wantedSource == ReleaseSourceUnknown {
		if cargoBin, err := m.lookPathFiltered("cargo"); err == nil && cargoBin != "" {
			if v, err := m.runCargoPackageInstall(ctx, cargoBin, pkg.CargoPackage, pkg.CargoGitURL, unpackDir, env); err == nil {
				version = v
				installed = true
			} else {
				attemptErrors = append(attemptErrors, fmt.Errorf("cargo install: %w", err))
			}
		} else {
			attemptErrors = append(attemptErrors, errors.New("cargo not found on PATH"))
		}
	}

	if !installed {
		if len(attemptErrors) == 0 {
			return ToolState{}, fmt.Errorf("%w: no supported package manager configured for %s", ErrNoReleaseProvider, spec.ID)
		}
		return ToolState{}, fmt.Errorf("install %s failed: %w", spec.ID, errors.Join(attemptErrors...))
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
	unpackedBin := filepath.Join(unpackDir, filepath.FromSlash(relBinary))
	resolvedBin, err := chmodConfinedExecutable(unpackDir, unpackedBin)
	if err != nil {
		return ToolState{}, err
	}
	if err := validateManagedExecutableWithinDir(unpackDir, unpackedBin, runtime.GOOS); err != nil {
		return ToolState{}, err
	}

	// Probe the actual installed binary version and verify strict consistency:
	// 1. Anti-downgrade check first (ErrDowngradeRejected) so downgrades always
	//    report ErrDowngradeRejected.
	// 2. Metadata / queried version consistency (ErrVersionMismatch) so a binary
	//    reporting e.g. 1.5.0 inside a 2.0.0 package is rejected on both fresh
	//    installs and upgrades.
	metaVer := sanitizeInstalledVersion(version)
	probedRaw, probeErr := m.probeBinaryVersionStrict(ctx, resolvedBin, stagingVenv, spec, env)
	if probeErr != nil {
		return ToolState{}, probeErr
	}
	probed := sanitizeInstalledVersion(probedRaw)
	effectiveCheckVer := probed
	if effectiveCheckVer == "" {
		effectiveCheckVer = metaVer
	}
	if opts.requireNewerThan != "" && effectiveCheckVer != "" && compareVersion(effectiveCheckVer, opts.requireNewerThan) <= 0 {
		return ToolState{}, fmt.Errorf("%w: installed %s version %q is not newer than %q", ErrDowngradeRejected, spec.ID, effectiveCheckVer, opts.requireNewerThan)
	}
	if metaVer != "" && targetVersion != "" && opts.requireIntegrity && metaVer != targetVersion && compareVersion(metaVer, targetVersion) != 0 {
		return ToolState{}, fmt.Errorf("%w: %s package metadata version %q conflicts with queried version %q", ErrVersionMismatch, spec.ID, metaVer, targetVersion)
	}
	if probed != "" {
		if metaVer != "" && probed != metaVer && compareVersion(probed, metaVer) != 0 {
			return ToolState{}, fmt.Errorf("%w: %s entrypoint reported %q, expected metadata version %q", ErrVersionMismatch, spec.ID, probed, metaVer)
		}
		if opts.requireIntegrity && targetVersion != "" && probed != targetVersion && compareVersion(probed, targetVersion) != 0 {
			return ToolState{}, fmt.Errorf("%w: %s entrypoint reported %q, expected queried version %q", ErrVersionMismatch, spec.ID, probed, targetVersion)
		}
		version = probed
	} else {
		version = metaVer
	}
	if version == "" {
		version = "managed-" + m.now().UTC().Format("20060102150405")
	}
	if opts.requireNewerThan != "" && compareVersion(version, opts.requireNewerThan) <= 0 {
		return ToolState{}, fmt.Errorf("%w: installed %s version %q is not newer than %q", ErrDowngradeRejected, spec.ID, version, opts.requireNewerThan)
	}
	if ctx.Err() != nil {
		return ToolState{}, ctx.Err()
	}
	if opts.policyCheck != nil {
		if err := opts.policyCheck(); err != nil {
			return ToolState{}, err
		}
	}

	// P1-1(4): Relocate Python venv shebangs to their FINAL version path BEFORE
	// hashing the binary and full runtime payload manifest so staged reuse and
	// activation verification see the exact relocated runtime files on disk.
	if isPythonVenv && stagingVenv != "" {
		finalVenv := filepath.Join(canonToolDir, version, "venv")
		relocateVenvShebangs(stagingVenv, stagingVenv, finalVenv)
	}

	binSHA, err := computeFileSHA256(resolvedBin)
	if err != nil {
		return ToolState{}, err
	}
	payloadManifest, err := computePayloadManifest(unpackDir, relBinary)
	if err != nil {
		return ToolState{}, err
	}

	if err := validateCandidateForOptions(spec, version, isPrereleaseVersion(version), opts); err != nil {
		return ToolState{}, err
	}

	var state ToolState
	if opts.stageOnly {
		report("staging")
		state, err = m.stageUnpacked(ctx, toolRoot, canonToolDir, stagingName, spec.ID, version, relBinary, "", binSHA, payloadManifest, opts)
	} else {
		report("activating")
		state, err = m.activateUnpacked(ctx, toolRoot, canonToolDir, stagingName, spec.ID, version, relBinary, "", binSHA, payloadManifest, opts)
	}
	if err != nil {
		return ToolState{}, err
	}
	return state, nil
}

// installNPMWithIntegrity resolves npm registry metadata (version + dist.tarball
// + dist.integrity / dist.shasum), downloads & cryptographically verifies the
// exact tarball, validates package.json version == queried version, and unpacks
// or installs from the verified local tarball.
func (m *Manager) installNPMWithIntegrity(
	ctx context.Context,
	spec ToolSpec,
	opts installOptions,
	targetVersion, stagingDir, unpackDir string,
	env []string,
) (string, string, error) {
	var npmInfo ReleaseInfo
	if opts.candidate != nil {
		if opts.candidate.Source != ReleaseSourceUnknown && opts.candidate.Source != ReleaseSourceNPM {
			return "", "", fmt.Errorf("refusing non-npm candidate source %q in npm installer for %s", opts.candidate.Source, spec.ID)
		}
		npmInfo = *opts.candidate
	} else if m.provider != nil && (opts.requireIntegrity || m.customProvider || !m.customLookPath) {
		if info, err := m.provider.LatestRelease(ctx, spec); err == nil && (info.Source == ReleaseSourceUnknown || info.Source == ReleaseSourceNPM) {
			npmInfo = info
		}
	}

	// If registry returned a downloadable tarball asset, verify its digest & version directly!
	// When opts.requireIntegrity is false (explicit manual InstallLatest without
	// integrity enforcement, e.g. offline proxy tests with mock npm), only use
	// direct tarball download if the tarball succeeds or fallback to npm CLI.
	if npmInfo.Asset != nil && strings.TrimSpace(npmInfo.Asset.URL) != "" {
		ver, binRel, err := m.installNPMFromVerifiedTarball(ctx, spec, opts, npmInfo, targetVersion, stagingDir, unpackDir, env)
		if err == nil {
			return ver, binRel, nil
		}
		if opts.requireIntegrity {
			return "", "", err
		}
	}

	if opts.requireIntegrity {
		return "", "", fmt.Errorf("%w: npm registry metadata for %s did not supply a verifiable tarball and integrity digest", ErrMissingChecksum, spec.ID)
	}
	npmBin, err := m.lookPathFiltered("npm")
	if err != nil || npmBin == "" {
		return "", "", errors.New("npm not found on PATH")
	}
	npmSpecs := pinNPMPackagesVersion(spec.PackageInstall.NPMPackages, targetVersion)
	v, err := m.runNPMPackageInstall(ctx, npmBin, npmSpecs, unpackDir, env)
	return v, "", err
}

func (m *Manager) installNPMFromVerifiedTarball(
	ctx context.Context,
	spec ToolSpec,
	opts installOptions,
	npmInfo ReleaseInfo,
	targetVersion, stagingDir, unpackDir string,
	env []string,
) (string, string, error) {
	asset := *npmInfo.Asset
	if opts.requireIntegrity && !hasTrustedIntegrity(asset) {
		return "", "", fmt.Errorf("%w: npm package %s %s missing dist.integrity or dist.shasum", ErrMissingChecksum, spec.ID, npmInfo.Version)
	}
	if _, err := validateDownloadURL(asset.URL); err != nil {
		return "", "", err
	}
	tarballPath := filepath.Join(stagingDir, "npm-package.tgz")
	resp, err := doHTTPGetWithRetry(ctx, m.httpClient, asset.URL, http.Header{"User-Agent": {"NativeIDEA"}})
	if err != nil {
		return "", "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_ = resp.Body.Close()
		return "", "", fmt.Errorf("npm tarball download for %s returned HTTP %d", spec.ID, resp.StatusCode)
	}
	f, err := os.OpenFile(tarballPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		_ = resp.Body.Close()
		return "", "", err
	}
	h := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, maxDownloadBytes+1))
	closeErr := f.Close()
	_ = resp.Body.Close()
	if copyErr != nil {
		return "", "", copyErr
	}
	if closeErr != nil {
		return "", "", closeErr
	}
	if n > maxDownloadBytes {
		return "", "", ErrDownloadTooLarge
	}
	actualSHA := hex.EncodeToString(h.Sum(nil))
	if err := verifyArchiveIntegrity(tarballPath, actualSHA, asset.SHA256, asset.Integrity, opts.requireIntegrity); err != nil {
		return "", "", err
	}

	// Inspect tarball package.json in an isolated subdir to bind queried version == unpacked package.json version!
	pkgInspectDir := filepath.Join(stagingDir, "npm-inspect")
	if err := os.MkdirAll(pkgInspectDir, 0o755); err != nil {
		return "", "", err
	}
	if err := unpackTarGz(tarballPath, pkgInspectDir); err != nil {
		return "", "", err
	}
	pkgJSONPath := filepath.Join(pkgInspectDir, "package", "package.json")
	pkgData, readErr := os.ReadFile(pkgJSONPath)
	if readErr != nil {
		return "", "", fmt.Errorf("npm tarball for %s missing package/package.json: %w", spec.ID, readErr)
	}
	var meta struct {
		Name         string            `json:"name"`
		Version      string            `json:"version"`
		Bin          json.RawMessage   `json:"bin"`
		Dependencies map[string]string `json:"dependencies"`
	}
	if err := json.Unmarshal(pkgData, &meta); err != nil {
		return "", "", fmt.Errorf("decode npm tarball package.json for %s: %w", spec.ID, err)
	}
	unpackedVer := sanitizeInstalledVersion(meta.Version)
	expectedVer := sanitizeInstalledVersion(npmInfo.Version)
	if targetVersion != "" {
		expectedVer = sanitizeInstalledVersion(targetVersion)
	}
	if unpackedVer == "" || (expectedVer != "" && unpackedVer != expectedVer) {
		return "", "", fmt.Errorf("%w: npm tarball package.json version %q does not match queried version %q", ErrChecksumMismatch, meta.Version, expectedVer)
	}

	// If the package has no external dependencies, wire directly from the verified unpacked tarball!
	pkgName := stripNPMPackageVersion(spec.PackageInstall.NPMPackages[0])
	if len(meta.Dependencies) == 0 && len(spec.PackageInstall.NPMPackages) == 1 {
		destPkgDir := filepath.Join(unpackDir, "node_modules", filepath.FromSlash(pkgName))
		if err := os.MkdirAll(filepath.Dir(destPkgDir), 0o755); err != nil {
			return "", "", err
		}
		if err := os.Rename(filepath.Join(pkgInspectDir, "package"), destPkgDir); err != nil {
			return "", "", err
		}
		if binRel := extractNPMBinRelPath(meta.Bin, spec.BinaryName); binRel != "" {
			targetRel := filepath.ToSlash(filepath.Join("node_modules", filepath.FromSlash(pkgName), filepath.FromSlash(binRel)))
			if targetAbs, joinErr := safeJoin(unpackDir, targetRel); joinErr == nil {
				if info, stErr := os.Stat(targetAbs); stErr == nil && !info.IsDir() {
					wrapped, wErr := writeManagedLauncher(unpackDir, platformBinaryName(spec.BinaryName), m.resolveIsolatedRuntimeCommand("node"), nil, targetRel)
					if wErr == nil {
						return unpackedVer, wrapped, nil
					}
				}
			}
		}
		return unpackedVer, "", nil
	}

	// Otherwise install via npm using the verified local tarball (and verify final package.json version).
	npmBin, lookErr := m.lookPathFiltered("npm")
	if lookErr != nil || npmBin == "" {
		return "", "", errors.New("npm not found on PATH")
	}
	installSpecs := []string{tarballPath}
	if len(spec.PackageInstall.NPMPackages) > 1 {
		installSpecs = append(installSpecs, spec.PackageInstall.NPMPackages[1:]...)
	}
	v, err := m.runNPMPackageInstallForName(ctx, npmBin, pkgName, installSpecs, unpackDir, env)
	if err != nil {
		return "", "", err
	}
	if installedVer := sanitizeInstalledVersion(v); installedVer != "" && expectedVer != "" && installedVer != expectedVer {
		return "", "", fmt.Errorf("%w: installed npm version %q != queried %q", ErrChecksumMismatch, installedVer, expectedVer)
	}
	return unpackedVer, "", nil
}

func extractNPMBinRelPath(raw json.RawMessage, binaryName string) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return ""
	}
	var single string
	if json.Unmarshal(trimmed, &single) == nil && single != "" {
		return strings.TrimPrefix(filepath.ToSlash(filepath.Clean(single)), "./")
	}
	var multi map[string]string
	if json.Unmarshal(trimmed, &multi) == nil {
		if p := strings.TrimSpace(multi[binaryName]); p != "" {
			return strings.TrimPrefix(filepath.ToSlash(filepath.Clean(p)), "./")
		}
		for _, p := range multi {
			if strings.TrimSpace(p) != "" {
				return strings.TrimPrefix(filepath.ToSlash(filepath.Clean(p)), "./")
			}
		}
	}
	return ""
}

func pinGoPackageVersion(goPkg, targetVersion string) string {
	if targetVersion == "" {
		return goPkg
	}
	mod, _, _ := strings.Cut(strings.TrimSpace(goPkg), "@")
	if mod == "" {
		return goPkg
	}
	if strings.HasPrefix(targetVersion, "v") {
		return mod + "@" + targetVersion
	}
	return mod + "@v" + targetVersion
}

func pinNPMPackagesVersion(packages []string, targetVersion string) []string {
	if targetVersion == "" || len(packages) == 0 {
		return packages
	}
	out := make([]string, len(packages))
	copy(out, packages)
	name := stripNPMPackageVersion(out[0])
	if name != "" {
		out[0] = name + "@" + targetVersion
	}
	return out
}

func pinPipPackagesVersion(packages []string, targetVersion string) []string {
	if targetVersion == "" || len(packages) == 0 {
		return packages
	}
	out := make([]string, len(packages))
	copy(out, packages)
	name := stripPipPackageSpec(out[0])
	if name != "" {
		out[0] = name + "==" + targetVersion
	}
	return out
}

func (m *Manager) runGoPackageInstall(ctx context.Context, goBin, goPkg, unpackDir string, baseEnv []string) (string, error) {
	cmdEnv := withEnvOverride(baseEnv, "GOBIN", unpackDir)
	cmd := procutil.CommandContext(ctx, goBin, "install", goPkg)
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
	pkgName := ""
	if len(packages) > 0 {
		pkgName = stripNPMPackageVersion(packages[0])
	}
	return m.runNPMPackageInstallForName(ctx, npmBin, pkgName, packages, unpackDir, baseEnv)
}

func (m *Manager) runNPMPackageInstallForName(ctx context.Context, npmBin, pkgName string, packages []string, unpackDir string, baseEnv []string) (string, error) {
	args := []string{"install", "--prefix", unpackDir, "--no-audit", "--no-fund"}
	args = append(args, packages...)
	cmd := procutil.CommandContext(ctx, npmBin, args...)
	cmd.Dir = unpackDir
	cmd.Env = baseEnv
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", formatSubprocessError(err, out)
	}
	if pkgName != "" {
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

// installPythonWithIntegrity downloads and SHA-256 verifies the PyPI wheel/sdist
// artifact when PyPI metadata supplies one (or when opts.requireIntegrity is true),
// installing directly from the cryptographically verified local artifact into the
// isolated venv so forged/tampered PyPI wheels are rejected before pip runs.
func (m *Manager) installPythonWithIntegrity(
	ctx context.Context,
	spec ToolSpec,
	opts installOptions,
	targetVersion, stagingDir, unpackDir, venvDir string,
	baseEnv []string,
) (string, error) {
	var pypiInfo ReleaseInfo
	if opts.candidate != nil {
		if opts.candidate.Source != ReleaseSourceUnknown && opts.candidate.Source != ReleaseSourcePyPI {
			return "", fmt.Errorf("refusing non-PyPI candidate source %q in Python installer for %s", opts.candidate.Source, spec.ID)
		}
		pypiInfo = *opts.candidate
	} else if m.provider != nil && (opts.requireIntegrity || m.customProvider || !m.customLookPath) {
		if info, err := m.provider.LatestRelease(ctx, spec); err == nil && (info.Source == ReleaseSourceUnknown || info.Source == ReleaseSourcePyPI) {
			pypiInfo = info
		}
	}
	if pypiInfo.Asset != nil && strings.TrimSpace(pypiInfo.Asset.URL) != "" {
		ver, err := m.installPythonFromVerifiedArtifact(ctx, spec, opts, pypiInfo, targetVersion, stagingDir, unpackDir, venvDir, baseEnv)
		if err == nil {
			return ver, nil
		}
		if opts.requireIntegrity || errors.Is(err, ErrChecksumMismatch) || errors.Is(err, ErrMissingChecksum) {
			return "", err
		}
	}
	if opts.requireIntegrity {
		return "", fmt.Errorf("%w: PyPI metadata for %s did not supply a verifiable wheel/sdist SHA-256 digest", ErrMissingChecksum, spec.ID)
	}
	pipSpecs := pinPipPackagesVersion(spec.PackageInstall.PipPackages, targetVersion)
	v, err := m.runPythonPackageInstall(ctx, pipSpecs, unpackDir, venvDir, baseEnv)
	if err != nil {
		return "", err
	}
	if v == "" && targetVersion != "" {
		v = targetVersion
	}
	return v, nil
}

func (m *Manager) installPythonFromVerifiedArtifact(
	ctx context.Context,
	spec ToolSpec,
	opts installOptions,
	pypiInfo ReleaseInfo,
	targetVersion, stagingDir, unpackDir, venvDir string,
	baseEnv []string,
) (string, error) {
	asset := *pypiInfo.Asset
	if opts.requireIntegrity && !hasTrustedIntegrity(asset) {
		return "", fmt.Errorf("%w: PyPI package %s %s missing SHA-256 digest", ErrMissingChecksum, spec.ID, pypiInfo.Version)
	}
	parsedURL, err := validateDownloadURL(asset.URL)
	if err != nil {
		return "", err
	}
	artifactName := filepath.Base(parsedURL.Path)
	if artifactName == "" || artifactName == "." || artifactName == "/" || validateSegment(artifactName) != nil {
		artifactName = stripPipPackageSpec(spec.PackageInstall.PipPackages[0]) + "-" + sanitizeInstalledVersion(pypiInfo.Version) + "-py3-none-any.whl"
	}
	wheelDir := filepath.Join(stagingDir, "pypi-verified")
	if err := os.MkdirAll(wheelDir, 0o700); err != nil {
		return "", err
	}
	artifactPath := filepath.Join(wheelDir, artifactName)
	resp, err := doHTTPGetWithRetry(ctx, m.httpClient, asset.URL, http.Header{"User-Agent": {"NativeIDEA"}})
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_ = resp.Body.Close()
		return "", fmt.Errorf("PyPI artifact download for %s returned HTTP %d", spec.ID, resp.StatusCode)
	}
	f, err := os.OpenFile(artifactPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		_ = resp.Body.Close()
		return "", err
	}
	h := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, maxDownloadBytes+1))
	closeErr := f.Close()
	_ = resp.Body.Close()
	if copyErr != nil {
		return "", copyErr
	}
	if closeErr != nil {
		return "", closeErr
	}
	if n > maxDownloadBytes {
		return "", ErrDownloadTooLarge
	}
	actualSHA := hex.EncodeToString(h.Sum(nil))
	if err := verifyArchiveIntegrity(artifactPath, actualSHA, asset.SHA256, asset.Integrity, opts.requireIntegrity); err != nil {
		return "", err
	}

	ver := sanitizeInstalledVersion(pypiInfo.Version)
	if targetVersion != "" && ver != "" && ver != targetVersion && compareVersion(ver, targetVersion) != 0 {
		return "", fmt.Errorf("%w: PyPI artifact version %q does not match queried version %q", ErrVersionMismatch, ver, targetVersion)
	}

	// Only use --no-index --no-deps when the wheel is verified self-contained
	// (explicit SelfContained flag, or a single-package wheel whose
	// .dist-info/METADATA declares zero required non-extra Requires-Dist deps).
	// Wheels with external Requires-Dist dependencies MUST resolve and install
	// those dependencies instead of skipping them with --no-deps.
	isWheel := strings.HasSuffix(strings.ToLower(artifactName), ".whl")
	selfContained := spec.PackageInstall.SelfContained
	if !selfContained && len(spec.PackageInstall.PipPackages) == 1 && isWheel {
		needsDeps, _, metaErr := wheelRequiresExternalDeps(artifactPath)
		if metaErr != nil {
			if opts.requireIntegrity {
				return "", fmt.Errorf("inspect PyPI wheel metadata for %s: %w", spec.ID, metaErr)
			}
		} else if !needsDeps {
			selfContained = true
		}
	}

	if selfContained && len(spec.PackageInstall.PipPackages) == 1 {
		if _, err := m.runPythonLocalArtifactInstall(ctx, artifactPath, wheelDir, unpackDir, venvDir, baseEnv, true); err != nil {
			return "", err
		}
		return ver, nil
	}

	installTargets := []string{artifactPath}
	if len(spec.PackageInstall.PipPackages) > 1 {
		installTargets = append(installTargets, spec.PackageInstall.PipPackages[1:]...)
	}
	if _, err := m.runPythonPackageInstall(ctx, installTargets, unpackDir, venvDir, baseEnv); err != nil {
		return "", err
	}
	return ver, nil
}

const maxWheelMetadataBytes = 4 << 20

// wheelRequiresExternalDeps inspects a Python wheel's .dist-info/METADATA
// Requires-Dist headers and reports whether any non-extra dependency applicable
// to the current platform is required.
func wheelRequiresExternalDeps(wheelPath string) (bool, []string, error) {
	zr, err := zip.OpenReader(wheelPath)
	if err != nil {
		return true, nil, err
	}
	defer zr.Close()

	var metaFile *zip.File
	for _, f := range zr.File {
		name := strings.TrimPrefix(filepath.ToSlash(f.Name), "./")
		parts := strings.Split(name, "/")
		if len(parts) == 2 && strings.HasSuffix(parts[0], ".dist-info") && parts[1] == "METADATA" {
			metaFile = f
			break
		}
	}
	if metaFile == nil {
		return true, nil, errors.New("wheel missing .dist-info/METADATA")
	}
	rc, err := metaFile.Open()
	if err != nil {
		return true, nil, err
	}
	raw, readErr := io.ReadAll(io.LimitReader(rc, maxWheelMetadataBytes+1))
	_ = rc.Close()
	if readErr != nil {
		return true, nil, readErr
	}
	if len(raw) > maxWheelMetadataBytes {
		return true, nil, errors.New("wheel METADATA exceeds size limit")
	}

	var required []string
	var curKey, curVal string
	flushHeader := func() {
		if strings.EqualFold(curKey, "Requires-Dist") {
			val := strings.TrimSpace(curVal)
			if val != "" && requiresDistApplies(val, runtime.GOOS) {
				required = append(required, val)
			}
		}
		curKey, curVal = "", ""
	}

	scanner := bufio.NewScanner(bytes.NewReader(raw))
	scanner.Buffer(make([]byte, 0, 16*1024), 256*1024)
	for scanner.Scan() {
		line := strings.TrimRight(scanner.Text(), "\r")
		if line == "" {
			// RFC 822 / PEP 566: first blank line terminates headers.
			break
		}
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
			if curKey != "" {
				curVal += " " + strings.TrimSpace(line)
			}
			continue
		}
		flushHeader()
		if k, v, ok := strings.Cut(line, ":"); ok {
			curKey = strings.TrimSpace(k)
			curVal = strings.TrimSpace(v)
		}
	}
	flushHeader()
	if scanErr := scanner.Err(); scanErr != nil {
		return true, nil, scanErr
	}
	return len(required) > 0, required, nil
}

// requiresDistApplies evaluates a PEP 508 Requires-Dist line for the current
// target OS without any optional extras enabled. Unknown or ambiguous markers
// conservatively return true so required dependencies are never silently skipped.
func requiresDistApplies(reqLine, goos string) bool {
	_, marker, hasMarker := strings.Cut(reqLine, ";")
	if !hasMarker {
		return true
	}
	marker = strings.TrimSpace(marker)
	if marker == "" {
		return true
	}
	// Split on top-level "or" clauses: if ANY or-branch applies, the dep is required.
	orClauses := splitMarkerKeyword(marker, "or")
	for _, clause := range orClauses {
		if markerAndClauseApplies(clause, goos) {
			return true
		}
	}
	return false
}

func markerAndClauseApplies(clause, goos string) bool {
	andTerms := splitMarkerKeyword(clause, "and")
	for _, term := range andTerms {
		t := strings.TrimSpace(strings.Trim(term, "()"))
		if t == "" {
			continue
		}
		lower := strings.ToLower(t)
		// Any term requiring an optional extra (extra == '...' or '...' in extra)
		// cannot be satisfied when no extras were requested.
		if isExtraRequirementTerm(lower) {
			return false
		}
		// Evaluate definite OS mismatches so Windows-only deps on Unix (or Unix-only
		// deps on Windows) do not force unnecessary dependency resolution.
		if known, matches := evaluateOSMarkerTerm(lower, goos); known && !matches {
			return false
		}
	}
	return true
}

var (
	reExtraEq = regexp.MustCompile(`\bextra\s*==\s*['"][^'"]+['"]|['"][^'"]+['"]\s*==\s*extra\b`)
	reExtraIn = regexp.MustCompile(`['"][^'"]+['"]\s+in\s+extra\b`)
	reOSCmp   = regexp.MustCompile(`^(sys_platform|os_name|platform_system)\s*(==|!=)\s*['"]([^'"]+)['"]$`)
)

func isExtraRequirementTerm(lowerTerm string) bool {
	return reExtraEq.MatchString(lowerTerm) || reExtraIn.MatchString(lowerTerm)
}

func evaluateOSMarkerTerm(lowerTerm, goos string) (known bool, matches bool) {
	m := reOSCmp.FindStringSubmatch(lowerTerm)
	if len(m) != 4 {
		return false, true
	}
	var current string
	switch m[1] {
	case "sys_platform":
		switch goos {
		case "windows":
			current = "win32"
		case "darwin":
			current = "darwin"
		case "linux":
			current = "linux"
		default:
			return false, true
		}
	case "os_name":
		if goos == "windows" {
			current = "nt"
		} else {
			current = "posix"
		}
	case "platform_system":
		switch goos {
		case "windows":
			current = "windows"
		case "darwin":
			current = "darwin"
		case "linux":
			current = "linux"
		default:
			return false, true
		}
	default:
		return false, true
	}
	eq := current == m[3]
	if m[2] == "!=" {
		return true, !eq
	}
	return true, eq
}

// splitMarkerKeyword splits a PEP 508 environment marker expression on top-level
// boolean keyword ("or" / "and") outside quotes and parentheses.
func splitMarkerKeyword(expr, kw string) []string {
	var parts []string
	depth := 0
	var quote byte
	start := 0
	n := len(expr)
	kwLen := len(kw)
	isWordByte := func(b byte) bool {
		return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
	}
	for i := 0; i < n; i++ {
		c := expr[i]
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			continue
		}
		if c == '(' {
			depth++
			continue
		}
		if c == ')' {
			if depth > 0 {
				depth--
			}
			continue
		}
		if depth == 0 && i+kwLen <= n && strings.EqualFold(expr[i:i+kwLen], kw) {
			leftOK := i == 0 || !isWordByte(expr[i-1])
			rightOK := i+kwLen == n || !isWordByte(expr[i+kwLen])
			if leftOK && rightOK {
				parts = append(parts, strings.TrimSpace(expr[start:i]))
				start = i + kwLen
				i += kwLen - 1
			}
		}
	}
	parts = append(parts, strings.TrimSpace(expr[start:]))
	return parts
}

func (m *Manager) runPythonLocalArtifactInstall(ctx context.Context, artifactPath, wheelDir, unpackDir, venvDir string, baseEnv []string, offlineNoDeps bool) (string, error) {
	venvPython := filepath.Join(venvDir, "bin", "python")
	if runtime.GOOS == "windows" {
		venvPython = filepath.Join(venvDir, "Scripts", "python.exe")
	}
	_ = os.RemoveAll(venvDir)
	extraFlags := []string{"--no-index", "--find-links", wheelDir}
	if offlineNoDeps {
		extraFlags = append(extraFlags, "--no-deps")
	}
	if uvBin, err := m.lookPathFiltered("uv"); err == nil && uvBin != "" {
		venvCmd := procutil.CommandContext(ctx, uvBin, "venv", venvDir)
		venvCmd.Dir = unpackDir
		venvCmd.Env = baseEnv
		if out, err := venvCmd.CombinedOutput(); err == nil {
			args := append([]string{"pip", "install", "--python", venvPython}, extraFlags...)
			args = append(args, artifactPath)
			pipCmd := procutil.CommandContext(ctx, uvBin, args...)
			pipCmd.Dir = unpackDir
			pipCmd.Env = baseEnv
			if out, err := pipCmd.CombinedOutput(); err == nil {
				return "", nil
			} else {
				return "", fmt.Errorf("uv pip install verified wheel: %w", formatSubprocessError(err, out))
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
	venvCmd := procutil.CommandContext(ctx, pyBin, "-m", "venv", venvDir)
	venvCmd.Dir = unpackDir
	venvCmd.Env = baseEnv
	if out, err := venvCmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("python -m venv: %w", formatSubprocessError(err, out))
	}
	args := append([]string{"-m", "pip", "install", "--disable-pip-version-check"}, extraFlags...)
	args = append(args, artifactPath)
	pipCmd := procutil.CommandContext(ctx, venvPython, args...)
	pipCmd.Dir = unpackDir
	pipCmd.Env = baseEnv
	if out, err := pipCmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("pip install verified wheel: %w", formatSubprocessError(err, out))
	}
	return "", nil
}

func (m *Manager) runPythonPackageInstall(ctx context.Context, packages []string, unpackDir, venvDir string, baseEnv []string) (string, error) {
	venvPython := filepath.Join(venvDir, "bin", "python")
	if runtime.GOOS == "windows" {
		venvPython = filepath.Join(venvDir, "Scripts", "python.exe")
	}
	_ = os.RemoveAll(venvDir)
	if uvBin, err := m.lookPathFiltered("uv"); err == nil && uvBin != "" {
		venvCmd := procutil.CommandContext(ctx, uvBin, "venv", venvDir)
		venvCmd.Dir = unpackDir
		venvCmd.Env = baseEnv
		if out, err := venvCmd.CombinedOutput(); err == nil {
			args := append([]string{"pip", "install", "--python", venvPython}, packages...)
			pipCmd := procutil.CommandContext(ctx, uvBin, args...)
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
	venvCmd := procutil.CommandContext(ctx, pyBin, "-m", "venv", venvDir)
	venvCmd.Dir = unpackDir
	venvCmd.Env = baseEnv
	if out, err := venvCmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("python -m venv: %w", formatSubprocessError(err, out))
	}
	args := append([]string{"-m", "pip", "install", "--disable-pip-version-check"}, packages...)
	pipCmd := procutil.CommandContext(ctx, venvPython, args...)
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
	cmd := procutil.CommandContext(ctx, gemBin, args...)
	cmd.Dir = unpackDir
	cmd.Env = withEnvOverride(withEnvOverride(baseEnv, "GEM_HOME", gemHome), "GEM_PATH", gemHome)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", formatSubprocessError(err, out)
	}
	return "", nil
}

func (m *Manager) runDotnetToolInstall(ctx context.Context, dotnetBin, pkg, unpackDir string, baseEnv []string) (string, error) {
	cmd := procutil.CommandContext(ctx, dotnetBin, "tool", "install", "--tool-path", unpackDir, pkg)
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
	cmd := procutil.CommandContext(ctx, cargoBin, args...)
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
	cmd := procutil.CommandContext(ctx, binPath, args...)
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		return ""
	}
	return parseVersionFromOutput(out)
}

func parseVersionFromOutput(out []byte) string {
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

// probeBinaryVersionStrict verifies that an installed package entrypoint runs
// cleanly and extracts its reported version when available. Unlike
// probeBinaryVersion, non-zero runtime crashes (ModuleNotFoundError,
// ImportError, missing shared libraries, segfaults, or silent non-zero exits)
// fail installation instead of silently falling back to metadata version.
// Tools that genuinely do not support --version (explicit spec.NoVersionFlag or
// a known usage/unknown-flag rejection) are validated via a minimal
// startup/health probe.
func (m *Manager) probeBinaryVersionStrict(ctx context.Context, binPath, stagingVenv string, spec ToolSpec, env []string) (string, error) {
	if binPath == "" {
		return "", nil
	}
	probeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	// Helper to run binPath (falling back to invoking its staging venv
	// shebang interpreter explicitly ONLY if direct exec returns ENOEXEC due
	// to long staging shebang paths or nested-#! test stubs).
	runProbe := func(runCtx context.Context, args ...string) ([]byte, error) {
		cmd := procutil.CommandContext(runCtx, binPath, args...)
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if err != nil && stagingVenv != "" && errors.Is(err, syscall.ENOEXEC) {
			if interp := shebangInterpreterWithinDir(binPath, stagingVenv); interp != "" {
				interpArgs := append([]string{binPath}, args...)
				retry := procutil.CommandContext(runCtx, interp, interpArgs...)
				retry.Env = env
				return retry.CombinedOutput()
			}
		}
		return out, err
	}

	if spec.NoVersionFlag || len(spec.VersionArgs) == 0 {
		if err := m.probeBinaryMinimalHealth(probeCtx, binPath, stagingVenv, spec.ID, env); err != nil {
			return "", err
		}
		return "", nil
	}

	out, err := runProbe(probeCtx, spec.VersionArgs...)
	if err == nil {
		if hasEntrypointRuntimeCrashOutput(out) {
			return "", fmt.Errorf("%w: %s entrypoint reported runtime error during version probe: %s", ErrInvalidExecutable, spec.ID, strings.TrimSpace(string(out)))
		}
		return parseVersionFromOutput(out), nil
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if isEntrypointRuntimeCrash(err, out) || !isUnsupportedVersionFlagOutput(out) {
		return "", fmt.Errorf("%w: %s entrypoint version probe failed: %w", ErrInvalidExecutable, spec.ID, formatSubprocessError(err, out))
	}
	if healthErr := m.probeBinaryMinimalHealth(probeCtx, binPath, stagingVenv, spec.ID, env); healthErr != nil {
		return "", fmt.Errorf("%w: %s does not support %v and failed health probe: %w", ErrInvalidExecutable, spec.ID, spec.VersionArgs, healthErr)
	}
	return "", nil
}

func shebangInterpreterWithinDir(scriptPath, baseDir string) string {
	f, err := os.Open(scriptPath)
	if err != nil {
		return ""
	}
	defer f.Close()
	buf := make([]byte, 512)
	n, _ := f.Read(buf)
	line := string(buf[:n])
	if !strings.HasPrefix(line, "#!") {
		return ""
	}
	if idx := strings.IndexAny(line, "\r\n"); idx >= 0 {
		line = line[:idx]
	}
	interp := strings.TrimSpace(strings.TrimPrefix(line, "#!"))
	if fields := strings.Fields(interp); len(fields) > 0 {
		interp = fields[0]
	}
	if interp == "" || !filepath.IsAbs(interp) || !isPathWithinDir(baseDir, interp) || !isExecutableFile(interp) {
		return ""
	}
	return interp
}

func (m *Manager) probeBinaryMinimalHealth(ctx context.Context, binPath, stagingVenv, toolID string, env []string) error {
	// 1. Try standard --help / -h flags.
	var lastErr error
	for _, flag := range []string{"--help", "-h"} {
		helpCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		cmd := procutil.CommandContext(helpCtx, binPath, flag)
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if err != nil && stagingVenv != "" && errors.Is(err, syscall.ENOEXEC) {
			if interp := shebangInterpreterWithinDir(binPath, stagingVenv); interp != "" {
				retry := procutil.CommandContext(helpCtx, interp, binPath, flag)
				retry.Env = env
				out, err = retry.CombinedOutput()
			}
		}
		cancel()
		if err == nil && !hasEntrypointRuntimeCrashOutput(out) {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			if hasEntrypointRuntimeCrashOutput(out) {
				return fmt.Errorf("%w: %s health probe crashed: %w", ErrInvalidExecutable, toolID, formatSubprocessError(err, out))
			}
			lastErr = formatSubprocessError(err, out)
		}
	}

	// 2. Fallback minimal stdio JSON-RPC / EOF startup handshake probe for servers
	//    that accept neither --version nor --help.
	stdioCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	initReq := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"processId":null,"rootUri":null,"capabilities":{}}}`
	framed := fmt.Sprintf("Content-Length: %d\r\n\r\n%s", len(initReq), initReq)
	runStdio := func(exe string, args ...string) (string, []byte, error) {
		cmd := procutil.CommandContext(stdioCtx, exe, args...)
		cmd.Env = env
		cmd.Stdin = strings.NewReader(framed)
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		err := cmd.Run()
		combined := append(append([]byte(nil), stdout.Bytes()...), stderr.Bytes()...)
		return stdout.String(), combined, err
	}
	stdoutStr, combined, err := runStdio(binPath)
	if err != nil && stagingVenv != "" && errors.Is(err, syscall.ENOEXEC) {
		if interp := shebangInterpreterWithinDir(binPath, stagingVenv); interp != "" {
			stdoutStr, combined, err = runStdio(interp, binPath)
		}
	}
	if hasEntrypointRuntimeCrashOutput(combined) {
		return fmt.Errorf("%w: %s stdio startup crashed: %w", ErrInvalidExecutable, toolID, formatSubprocessError(err, combined))
	}
	if strings.Contains(stdoutStr, "Content-Length:") || err == nil {
		return nil
	}
	if lastErr != nil {
		return fmt.Errorf("%w: %s minimal health probe failed: %w", ErrInvalidExecutable, toolID, lastErr)
	}
	return fmt.Errorf("%w: %s minimal health probe failed: %w", ErrInvalidExecutable, toolID, formatSubprocessError(err, combined))
}

func isEntrypointRuntimeCrash(err error, out []byte) bool {
	if strings.TrimSpace(string(out)) == "" {
		return true
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		code := exitErr.ExitCode()
		if code < 0 || code > 128 {
			return true
		}
	}
	return hasEntrypointRuntimeCrashOutput(out)
}

func hasEntrypointRuntimeCrashOutput(out []byte) bool {
	lower := strings.ToLower(string(out))
	crashMarkers := []string{
		"modulenotfounderror",
		"importerror",
		"traceback (most recent call last)",
		"syntaxerror:",
		"nameerror:",
		"attributeerror:",
		"cannot find module",
		"err_module_not_found",
		"library not loaded",
		"error while loading shared libraries",
		"segmentation fault",
		"fatal error:",
		"panic:",
		"exec format error",
		"bad interpreter",
		"cannot execute binary file",
		"no such file or directory",
		"permission denied",
	}
	for _, marker := range crashMarkers {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func isUnsupportedVersionFlagOutput(out []byte) bool {
	lower := strings.ToLower(string(out))
	usageMarkers := []string{
		"usage:",
		"unknown option",
		"unknown flag",
		"unrecognized option",
		"unrecognized arguments",
		"invalid option",
		"invalid flag",
		"flag provided but not defined",
		"unexpected argument",
		"no such option",
		"illegal option",
		"unknown command",
		"not recognized",
		"--help",
	}
	for _, marker := range usageMarkers {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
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

var (
	subprocURLRe    = regexp.MustCompile(`https?://[^\s)"'<>]+`)
	subprocSecretRe = regexp.MustCompile(`(?i)\b(authorization\s*[:=]\s*(?:bearer|basic|token)|bearer|token\s*[:=]|password\s*[:=]|secret\s*[:=]|api[_-]?key\s*[:=])\s*([A-Za-z0-9._~+/=-]+)`)
)

func sanitizeSubprocessOutput(raw string) string {
	cleaned := subprocURLRe.ReplaceAllStringFunc(raw, func(uStr string) string {
		u, err := url.Parse(uStr)
		if err != nil || u == nil {
			return uStr
		}
		if u.User != nil {
			u.User = url.User("redacted")
		}
		u.RawQuery = ""
		u.Fragment = ""
		return u.String()
	})
	cleaned = subprocSecretRe.ReplaceAllString(cleaned, "$1 [redacted]")
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		cleaned = strings.ReplaceAll(cleaned, filepath.Clean(home), "~")
		cleaned = strings.ReplaceAll(cleaned, filepath.ToSlash(filepath.Clean(home)), "~")
	}
	return cleaned
}

func formatSubprocessError(err error, output []byte) error {
	trimmed := strings.TrimSpace(sanitizeSubprocessOutput(string(output)))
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
