package workspace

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
	"sort"
	"strings"
	"time"
)

// CreatePythonVenvOptions configures virtualenv creation.
type CreatePythonVenvOptions struct {
	BasePython         string
	TargetDir          string
	SystemSitePackages bool
}

// CreatePythonVenvWithOptions creates a virtual environment with optional --system-site-packages.
func CreatePythonVenvWithOptions(ctx context.Context, opts CreatePythonVenvOptions, trusted bool) (PythonInterpreter, error) {
	if !trusted {
		return PythonInterpreter{}, ErrRestricted
	}
	basePython := filepath.Clean(strings.TrimSpace(opts.BasePython))
	targetDir := filepath.Clean(strings.TrimSpace(opts.TargetDir))
	if basePython == "" || !isExecutableFile(basePython) {
		return PythonInterpreter{}, fmt.Errorf("base Python executable not found: %s", basePython)
	}
	if targetDir == "" || targetDir == "." || targetDir == string(filepath.Separator) {
		return PythonInterpreter{}, errors.New("valid virtual environment directory is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	args := BuildPythonVenvArgs(opts)
	cmd := exec.CommandContext(ctx, basePython, args...)
	cmd.WaitDelay = time.Second
	var combined bytes.Buffer
	cmd.Stdout = &combined
	cmd.Stderr = &combined
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(combined.String())
		if msg != "" {
			return PythonInterpreter{}, fmt.Errorf("create virtualenv failed: %w: %s", err, msg)
		}
		return PythonInterpreter{}, fmt.Errorf("create virtualenv failed: %w", err)
	}
	pyBin := pythonBinaryInEnv(targetDir)
	if pyBin == "" {
		return PythonInterpreter{}, fmt.Errorf("virtualenv created at %s, but python executable was not found", targetDir)
	}
	interp, err := ProbePythonInterpreter(ctx, pyBin, true)
	if err != nil {
		interp = inspectPythonStatic(pyBin, PythonKindVenv, "", true)
	}
	interp.Kind = PythonKindVenv
	interp.VenvRoot = targetDir
	interp.Name = formatPythonInterpreterName(interp.Version, interp.Kind, interp.VenvRoot, interp.Path)
	return interp, nil
}

// BuildPythonVenvArgs returns the exact argv passed to `<basePython>` for venv creation.
func BuildPythonVenvArgs(opts CreatePythonVenvOptions) []string {
	args := []string{"-m", "venv"}
	if opts.SystemSitePackages {
		args = append(args, "--system-site-packages")
	}
	args = append(args, filepath.Clean(strings.TrimSpace(opts.TargetDir)))
	return args
}

// PythonPackageInstallOptions configures pip/uv/conda package installation, including VCS URLs and local dirs.
type PythonPackageInstallOptions struct {
	Spec     string // PyPI spec, VCS URL (git+https://...), or local directory path
	Editable bool   // pass -e for local directory or VCS URL editable installs
}

// IsVCSPythonPackageSpec reports whether spec is a pip VCS URL (git+https://, git+ssh://, hg+, svn+, bzr+).
func IsVCSPythonPackageSpec(spec string) bool {
	lower := strings.ToLower(strings.TrimSpace(spec))
	for _, prefix := range []string{"git+https://", "git+http://", "git+ssh://", "git+git://", "git+file://", "hg+", "svn+", "bzr+"} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

// IsLocalPathPythonPackageSpec reports whether spec references a local directory or wheel/sdist path.
func IsLocalPathPythonPackageSpec(spec string) bool {
	s := strings.TrimSpace(spec)
	if s == "" {
		return false
	}
	if strings.HasPrefix(s, "./") || strings.HasPrefix(s, "../") || strings.HasPrefix(s, "/") ||
		strings.HasPrefix(s, `.\`) || strings.HasPrefix(s, `..\`) || strings.HasPrefix(s, "file://") ||
		filepath.IsAbs(s) {
		return true
	}
	if strings.HasSuffix(strings.ToLower(s), ".whl") || strings.HasSuffix(strings.ToLower(s), ".tar.gz") {
		return true
	}
	return false
}

// ValidatePythonPackageInstallOptions validates a PyPI spec, VCS URL, or local directory spec.
func ValidatePythonPackageInstallOptions(opts PythonPackageInstallOptions) error {
	spec := strings.TrimSpace(opts.Spec)
	if err := ValidatePythonPackageSpec(spec); err != nil {
		return err
	}
	if opts.Editable && !IsVCSPythonPackageSpec(spec) && !IsLocalPathPythonPackageSpec(spec) {
		return errors.New("editable install requires a local directory path or VCS URL")
	}
	return nil
}

// BuildPythonPackageInstallArgs builds direct pip and uv argv for PyPI, VCS URL, or local directory installs.
func BuildPythonPackageInstallArgs(pythonPath string, opts PythonPackageInstallOptions) (pipArgs, uvArgs []string, err error) {
	if err := ValidatePythonPackageInstallOptions(opts); err != nil {
		return nil, nil, err
	}
	spec := strings.TrimSpace(opts.Spec)
	pipArgs = []string{"-m", "pip", "install"}
	uvArgs = []string{"pip", "install", "--python", filepath.Clean(pythonPath)}
	if opts.Editable {
		pipArgs = append(pipArgs, "-e")
		uvArgs = append(uvArgs, "-e")
	}
	pipArgs = append(pipArgs, spec)
	uvArgs = append(uvArgs, spec)
	return pipArgs, uvArgs, nil
}

// InstallPythonPackageWithOptions installs a PyPI spec, VCS URL, or local directory into pythonPath.
func InstallPythonPackageWithOptions(ctx context.Context, pythonPath string, opts PythonPackageInstallOptions, trusted bool) (string, error) {
	if !trusted {
		return "", ErrRestricted
	}
	pipArgs, uvArgs, err := BuildPythonPackageInstallArgs(pythonPath, opts)
	if err != nil {
		return "", err
	}
	pythonPath = filepath.Clean(strings.TrimSpace(pythonPath))
	if pythonPath == "" || !isExecutableFile(pythonPath) {
		return "", fmt.Errorf("python executable not found: %s", pythonPath)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	out, err := execCombined(ctx, pythonPath, pipArgs...)
	if err == nil {
		return out, nil
	}
	if strings.Contains(out, "No module named pip") {
		if uvPath, lookErr := exec.LookPath("uv"); lookErr == nil && uvPath != "" {
			return execCombined(ctx, uvPath, uvArgs...)
		}
	}
	return out, err
}

// --- Conda Environment Support ---

// CondaCreateOptions configures creation of a Conda environment.
type CondaCreateOptions struct {
	CondaExecutable string // optional; auto-discovered if empty
	EnvName         string // -n <name>
	PrefixDir       string // optional -p <prefix> (overrides EnvName if set)
	PythonVersion   string // e.g. "3.12"
	Packages        []string
}

// FindCondaExecutable locates conda or mamba via CONDA_EXE, PATH, or standard installation roots.
func FindCondaExecutable(home string, env map[string]string, lookPath func(string) (string, error)) string {
	getEnv := func(k string) string {
		if env != nil {
			return env[k]
		}
		return os.Getenv(k)
	}
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	if condaExe := strings.TrimSpace(getEnv("CONDA_EXE")); condaExe != "" && isExecutableFile(condaExe) {
		return filepath.Clean(condaExe)
	}
	for _, name := range []string{"conda", "mamba"} {
		if p, err := lookPath(name); err == nil && p != "" && isExecutableFile(p) {
			return filepath.Clean(p)
		}
	}
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	if home == "" {
		return ""
	}
	var binRel []string
	if runtime.GOOS == "windows" {
		binRel = []string{filepath.Join("condabin", "conda.bat"), filepath.Join("Scripts", "conda.exe")}
	} else {
		binRel = []string{filepath.Join("condabin", "conda"), filepath.Join("bin", "conda")}
	}
	for _, base := range []string{"miniconda3", "anaconda3", "miniforge3", "mambaforge", "opt/miniconda3", "opt/anaconda3"} {
		for _, rel := range binRel {
			cand := filepath.Join(home, filepath.FromSlash(base), rel)
			if isExecutableFile(cand) {
				return filepath.Clean(cand)
			}
		}
	}
	return ""
}

// IsCondaEnvRoot reports whether envRoot contains a Conda `conda-meta` directory.
func IsCondaEnvRoot(envRoot string) bool {
	if strings.TrimSpace(envRoot) == "" {
		return false
	}
	info, err := os.Stat(filepath.Join(filepath.Clean(envRoot), "conda-meta"))
	return err == nil && info.IsDir()
}

// BuildCondaCreateCommand builds direct argv for `conda create -y (-n name | -p prefix) python=<ver>`.
func BuildCondaCreateCommand(opts CondaCreateOptions) (PythonCommandSpec, error) {
	condaExe := strings.TrimSpace(opts.CondaExecutable)
	if condaExe == "" {
		condaExe = "conda"
	}
	envName := strings.TrimSpace(opts.EnvName)
	prefix := strings.TrimSpace(opts.PrefixDir)
	if envName == "" && prefix == "" {
		return PythonCommandSpec{}, errors.New("conda environment name or prefix directory is required")
	}
	if envName != "" && (strings.HasPrefix(envName, "-") || strings.ContainsAny(envName, " \t\r\n/\\")) {
		return PythonCommandSpec{}, errors.New("invalid conda environment name")
	}
	args := []string{"create", "-y"}
	if prefix != "" {
		args = append(args, "-p", filepath.Clean(prefix))
	} else {
		args = append(args, "-n", envName)
	}
	pyVer := strings.TrimSpace(opts.PythonVersion)
	if pyVer != "" {
		if strings.HasPrefix(pyVer, "-") || strings.ContainsAny(pyVer, " \t\r\n") {
			return PythonCommandSpec{}, errors.New("invalid Python version specification")
		}
		if strings.HasPrefix(pyVer, "python=") {
			args = append(args, pyVer)
		} else {
			args = append(args, "python="+pyVer)
		}
	} else {
		args = append(args, "python")
	}
	for _, pkg := range opts.Packages {
		if err := ValidatePythonPackageSpec(pkg); err != nil {
			return PythonCommandSpec{}, err
		}
		args = append(args, strings.TrimSpace(pkg))
	}
	return PythonCommandSpec{Executable: condaExe, Args: args}, nil
}

// BuildCondaInstallCommand builds `conda install -y -p <envPrefix> <pkgSpec>`.
func BuildCondaInstallCommand(condaExe, envPrefix, pkgSpec string) (PythonCommandSpec, error) {
	if strings.TrimSpace(envPrefix) == "" {
		return PythonCommandSpec{}, errors.New("conda environment prefix is required")
	}
	if err := ValidatePythonPackageSpec(pkgSpec); err != nil {
		return PythonCommandSpec{}, err
	}
	if strings.TrimSpace(condaExe) == "" {
		condaExe = "conda"
	}
	return PythonCommandSpec{
		Executable: condaExe,
		Args:       []string{"install", "-y", "-p", filepath.Clean(envPrefix), strings.TrimSpace(pkgSpec)},
	}, nil
}

// BuildCondaUninstallCommand builds `conda remove -y -p <envPrefix> <pkgName>`.
func BuildCondaUninstallCommand(condaExe, envPrefix, pkgName string) (PythonCommandSpec, error) {
	if strings.TrimSpace(envPrefix) == "" {
		return PythonCommandSpec{}, errors.New("conda environment prefix is required")
	}
	if err := ValidatePythonPackageSpec(pkgName); err != nil {
		return PythonCommandSpec{}, err
	}
	if strings.TrimSpace(condaExe) == "" {
		condaExe = "conda"
	}
	return PythonCommandSpec{
		Executable: condaExe,
		Args:       []string{"remove", "-y", "-p", filepath.Clean(envPrefix), strings.TrimSpace(pkgName)},
	}, nil
}

// BuildCondaListCommand builds `conda list -p <envPrefix> --json`.
func BuildCondaListCommand(condaExe, envPrefix string) (PythonCommandSpec, error) {
	if strings.TrimSpace(envPrefix) == "" {
		return PythonCommandSpec{}, errors.New("conda environment prefix is required")
	}
	if strings.TrimSpace(condaExe) == "" {
		condaExe = "conda"
	}
	return PythonCommandSpec{
		Executable: condaExe,
		Args:       []string{"list", "-p", filepath.Clean(envPrefix), "--json"},
	}, nil
}

// CreateCondaEnvironment executes `conda create` in a trusted project and probes the resulting Python interpreter.
func CreateCondaEnvironment(ctx context.Context, opts CondaCreateOptions, trusted bool) (PythonInterpreter, string, error) {
	if !trusted {
		return PythonInterpreter{}, "", ErrRestricted
	}
	if strings.TrimSpace(opts.CondaExecutable) == "" {
		opts.CondaExecutable = FindCondaExecutable("", nil, nil)
	}
	if strings.TrimSpace(opts.CondaExecutable) == "" {
		return PythonInterpreter{}, "", errors.New("conda executable not found on PATH or standard install locations")
	}
	spec, err := BuildCondaCreateCommand(opts)
	if err != nil {
		return PythonInterpreter{}, "", err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	out, err := execCombined(ctx, spec.Executable, spec.Args...)
	if err != nil {
		return PythonInterpreter{}, out, fmt.Errorf("conda create failed: %w: %s", err, out)
	}
	envDir := strings.TrimSpace(opts.PrefixDir)
	if envDir == "" {
		// Derive env directory relative to conda base root.
		condaRoot := filepath.Dir(filepath.Dir(spec.Executable))
		envDir = filepath.Join(condaRoot, "envs", strings.TrimSpace(opts.EnvName))
	}
	pyBin := pythonBinaryInEnv(envDir)
	if pyBin == "" {
		return PythonInterpreter{Kind: PythonKindConda, VenvRoot: envDir, Name: "Python (conda: " + filepath.Base(envDir) + ")"}, out, nil
	}
	interp, probeErr := ProbePythonInterpreter(ctx, pyBin, true)
	if probeErr != nil {
		interp = inspectPythonStatic(pyBin, PythonKindConda, "", false)
	}
	interp.Kind = PythonKindConda
	interp.VenvRoot = envDir
	interp.Name = formatPythonInterpreterName(interp.Version, PythonKindConda, envDir, interp.Path)
	return interp, out, nil
}

// InstallCondaPackage installs a package into a Conda environment via `conda install`.
func InstallCondaPackage(ctx context.Context, condaExe, envPrefix, pkgSpec string, trusted bool) (string, error) {
	if !trusted {
		return "", ErrRestricted
	}
	if strings.TrimSpace(condaExe) == "" {
		condaExe = FindCondaExecutable("", nil, nil)
	}
	spec, err := BuildCondaInstallCommand(condaExe, envPrefix, pkgSpec)
	if err != nil {
		return "", err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return execCombined(ctx, spec.Executable, spec.Args...)
}

// UninstallCondaPackage removes a package from a Conda environment via `conda remove`.
func UninstallCondaPackage(ctx context.Context, condaExe, envPrefix, pkgName string, trusted bool) (string, error) {
	if !trusted {
		return "", ErrRestricted
	}
	if strings.TrimSpace(condaExe) == "" {
		condaExe = FindCondaExecutable("", nil, nil)
	}
	spec, err := BuildCondaUninstallCommand(condaExe, envPrefix, pkgName)
	if err != nil {
		return "", err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return execCombined(ctx, spec.Executable, spec.Args...)
}

// ListCondaPackages queries `conda list -p <envPrefix> --json` and returns sorted PythonPackage entries.
func ListCondaPackages(ctx context.Context, condaExe, envPrefix string, trusted bool) ([]PythonPackage, error) {
	if !trusted {
		return nil, ErrRestricted
	}
	if strings.TrimSpace(condaExe) == "" {
		condaExe = FindCondaExecutable("", nil, nil)
	}
	spec, err := BuildCondaListCommand(condaExe, envPrefix)
	if err != nil {
		return nil, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	out, err := execCombined(ctx, spec.Executable, spec.Args...)
	if err != nil {
		return nil, err
	}
	return ParseCondaListJSON([]byte(out), envPrefix)
}

// ParseCondaListJSON parses JSON output from `conda list --json`.
func ParseCondaListJSON(data []byte, envPrefix string) ([]PythonPackage, error) {
	var raw []struct {
		Name    string `json:"name"`
		Version string `json:"version"`
		Channel string `json:"channel"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(data), &raw); err != nil {
		return nil, fmt.Errorf("parse conda list output: %w", err)
	}
	out := make([]PythonPackage, 0, len(raw))
	for _, r := range raw {
		if strings.TrimSpace(r.Name) == "" {
			continue
		}
		summary := ""
		if r.Channel != "" {
			summary = "conda:" + r.Channel
		}
		out = append(out, PythonPackage{
			Name:           r.Name,
			NormalizedName: NormalizePythonPackageName(r.Name),
			Version:        r.Version,
			Summary:        summary,
			Location:       envPrefix,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, nil
}
