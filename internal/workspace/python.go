package workspace

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
	"github.com/nativeidea-dev/nativeidea/internal/toolpath"
)

// PythonInterpreterKind classifies how a local Python interpreter was installed or created.
type PythonInterpreterKind string

const (
	PythonKindVenv   PythonInterpreterKind = "venv"
	PythonKindConda  PythonInterpreterKind = "conda"
	PythonKindPyenv  PythonInterpreterKind = "pyenv"
	PythonKindMise   PythonInterpreterKind = "mise"
	PythonKindAsdf   PythonInterpreterKind = "asdf"
	PythonKindSystem PythonInterpreterKind = "system"
	PythonKindCustom PythonInterpreterKind = "custom"
)

// PythonInterpreterEntry is a persisted interpreter inventory entry.
type PythonInterpreterEntry struct {
	ID      string                `json:"id"`
	Name    string                `json:"name"`
	Path    string                `json:"path"`
	Kind    PythonInterpreterKind `json:"kind,omitempty"`
	Version string                `json:"version,omitempty"`
}

// PythonInterpreter holds resolved metadata for a local Python executable.
type PythonInterpreter struct {
	ID               string                `json:"id"`
	Name             string                `json:"name"`
	Path             string                `json:"path"`
	Version          string                `json:"version,omitempty"`
	Kind             PythonInterpreterKind `json:"kind"`
	VenvRoot         string                `json:"venvRoot,omitempty"`
	StdlibPath       string                `json:"stdlibPath,omitempty"`
	SitePackages     []string              `json:"sitePackages,omitempty"`
	ManagedByProject bool                  `json:"managedByProject,omitempty"`
	Valid            bool                  `json:"valid"`
}

// PythonPackage describes an installed Python distribution discovered from site-packages metadata.
type PythonPackage struct {
	Name           string `json:"name"`
	NormalizedName string `json:"normalizedName"`
	Version        string `json:"version"`
	LatestVersion  string `json:"latestVersion,omitempty"`
	Summary        string `json:"summary,omitempty"`
	Location       string `json:"location,omitempty"`
	Editable       bool   `json:"editable,omitempty"`
}

// PythonDiscoveryOptions configures local Python interpreter discovery.
type PythonDiscoveryOptions struct {
	ProjectRoot string
	CustomPaths []PythonInterpreterEntry
	HomeDir     string
	Env         map[string]string
	LookPath    func(string) (string, error)
}

var pep503NormalizeRe = regexp.MustCompile(`[-_.]+`)

// NormalizePythonPackageName applies PEP 503 distribution name normalization.
func NormalizePythonPackageName(name string) string {
	return pep503NormalizeRe.ReplaceAllString(strings.ToLower(strings.TrimSpace(name)), "-")
}

// ValidatePythonPackageSpec rejects empty specs, leading flag arguments, and control characters.
func ValidatePythonPackageSpec(spec string) error {
	trimmed := strings.TrimSpace(spec)
	if trimmed == "" {
		return errors.New("package specification is required")
	}
	if strings.HasPrefix(trimmed, "-") {
		return errors.New("package specification cannot start with '-'")
	}
	for _, r := range trimmed {
		if r < 0x20 || r == 0x7f {
			return errors.New("package specification contains invalid control characters")
		}
	}
	return nil
}

// IsPythonProject reports whether root contains common Python project markers or source files.
func IsPythonProject(root string) bool {
	if root == "" {
		return false
	}
	markers := []string{
		"pyproject.toml", "pyrightconfig.json", "requirements.txt",
		"setup.py", "setup.cfg", "Pipfile", "ruff.toml", ".ruff.toml", ".venv",
	}
	for _, m := range markers {
		if _, err := os.Stat(filepath.Join(root, m)); err == nil {
			return true
		}
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		ext := strings.ToLower(filepath.Ext(entry.Name()))
		if ext == ".py" || ext == ".pyi" {
			return true
		}
	}
	return false
}

// DiscoverPythonInterpreters scans project-local virtualenvs, version managers
// (pyenv, mise, asdf, conda), system PATH, and custom user entries using filesystem
// inspection only (no subprocess execution).
func DiscoverPythonInterpreters(opts PythonDiscoveryOptions) []PythonInterpreter {
	home := opts.HomeDir
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	getEnv := func(key string) string {
		if opts.Env != nil {
			return opts.Env[key]
		}
		return os.Getenv(key)
	}
	lookPath := opts.LookPath
	if lookPath == nil {
		lookPath = func(name string) (string, error) {
			return toolpath.LookPathIsolated(name, "")
		}
	}

	var result []PythonInterpreter
	seenPath := make(map[string]bool)
	seenSystemReal := make(map[string]bool)

	addCandidate := func(path string, kind PythonInterpreterKind, customName string, projectLocal bool) {
		path = strings.TrimSpace(path)
		if path == "" || (kind != PythonKindCustom && toolpath.IsThirdPartyIDEToolPath(path, "")) {
			return
		}
		clean := filepath.Clean(path)
		if !isExecutableFile(clean) {
			return
		}
		if seenPath[clean] {
			return
		}
		if kind == PythonKindSystem {
			real := clean
			if resolved, err := filepath.EvalSymlinks(clean); err == nil {
				real = filepath.Clean(resolved)
			}
			if seenSystemReal[real] {
				return
			}
			seenSystemReal[real] = true
		}
		seenPath[clean] = true
		interp := inspectPythonStatic(clean, kind, customName, projectLocal)
		result = append(result, interp)
	}

	// 1. Project-local virtual environments (.venv, venv, .conda, env, poetry/uv hints)
	if opts.ProjectRoot != "" {
		localDirs := []string{".venv", "venv", ".conda", "env"}
		for _, dirName := range localDirs {
			envDir := filepath.Join(opts.ProjectRoot, dirName)
			kind := PythonKindVenv
			if dirName == ".conda" {
				kind = PythonKindConda
			}
			if py := pythonBinaryInEnv(envDir); py != "" {
				addCandidate(py, kind, "", true)
			}
		}
		// Check active VIRTUAL_ENV / CONDA_PREFIX if located inside project root.
		if venv := strings.TrimSpace(getEnv("VIRTUAL_ENV")); venv != "" {
			if rel, err := filepath.Rel(opts.ProjectRoot, venv); err == nil && !strings.HasPrefix(rel, "..") {
				if py := pythonBinaryInEnv(venv); py != "" {
					addCandidate(py, PythonKindVenv, "", true)
				}
			}
		}
		// Poetry virtualenvs cache matching project base name.
		if poetryEnvs := discoverPoetryVirtualenvs(opts.ProjectRoot, home, getEnv); len(poetryEnvs) > 0 {
			for _, envDir := range poetryEnvs {
				if py := pythonBinaryInEnv(envDir); py != "" {
					addCandidate(py, PythonKindVenv, "", false)
				}
			}
		}
	}

	// 2. Custom user-added interpreters (preserve explicit names and priority)
	for _, custom := range opts.CustomPaths {
		kind := custom.Kind
		if kind == "" {
			kind = PythonKindCustom
		}
		projectLocal := false
		if opts.ProjectRoot != "" && custom.Path != "" {
			if rel, err := filepath.Rel(opts.ProjectRoot, custom.Path); err == nil && !strings.HasPrefix(rel, "..") {
				projectLocal = true
			}
		}
		addCandidate(custom.Path, kind, custom.Name, projectLocal)
	}

	// 3. Version managers: pyenv, mise, asdf, conda
	if opts.ProjectRoot != "" {
		// Prioritize project .python-version if present for pyenv/mise/asdf.
		if pinned := readPythonVersionPin(opts.ProjectRoot); pinned != "" {
			for _, py := range versionManagerPinnedBinaries(pinned, home, getEnv) {
				addCandidate(py.path, py.kind, "", false)
			}
		}
	}

	// pyenv
	pyenvRoot := strings.TrimSpace(getEnv("PYENV_ROOT"))
	if pyenvRoot == "" && home != "" {
		pyenvRoot = filepath.Join(home, ".pyenv")
	}
	for _, py := range scanVersionDir(filepath.Join(pyenvRoot, "versions")) {
		addCandidate(py, PythonKindPyenv, "", false)
	}

	// mise
	miseData := strings.TrimSpace(getEnv("MISE_DATA_DIR"))
	if miseData == "" && home != "" {
		miseData = filepath.Join(home, ".local", "share", "mise")
	}
	for _, py := range scanVersionDir(filepath.Join(miseData, "installs", "python")) {
		addCandidate(py, PythonKindMise, "", false)
	}

	// asdf
	asdfData := strings.TrimSpace(getEnv("ASDF_DATA_DIR"))
	if asdfData == "" && home != "" {
		asdfData = filepath.Join(home, ".asdf")
	}
	for _, py := range scanVersionDir(filepath.Join(asdfData, "installs", "python")) {
		addCandidate(py, PythonKindAsdf, "", false)
	}

	// conda
	if condaPrefix := strings.TrimSpace(getEnv("CONDA_PREFIX")); condaPrefix != "" {
		if py := pythonBinaryInEnv(condaPrefix); py != "" {
			addCandidate(py, PythonKindConda, "", false)
		}
	}
	for _, condaDir := range discoverCondaEnvDirs(home) {
		if py := pythonBinaryInEnv(condaDir); py != "" {
			addCandidate(py, PythonKindConda, "", false)
		}
	}

	// 4. System PATH (python3, python)
	for _, name := range []string{"python3", "python"} {
		if found, err := lookPath(name); err == nil && found != "" {
			addCandidate(found, PythonKindSystem, "", false)
		}
	}
	if pathEnv := getEnv("PATH"); pathEnv != "" {
		for _, dir := range filepath.SplitList(pathEnv) {
			if dir == "" {
				continue
			}
			for _, name := range systemPythonBinNames() {
				addCandidate(filepath.Join(dir, name), PythonKindSystem, "", false)
			}
		}
	}

	return result
}

// ProbePythonInterpreter returns metadata for the interpreter at path.
// When trusted is false, it performs filesystem-only inspection without spawning any subprocess.
// When trusted is true, it invokes `python -I -c ...` to query exact version, stdlib, and site-packages.
func ProbePythonInterpreter(ctx context.Context, path string, trusted bool) (PythonInterpreter, error) {
	clean := filepath.Clean(strings.TrimSpace(path))
	if clean == "" || !isExecutableFile(clean) {
		return PythonInterpreter{Path: clean, Valid: false}, os.ErrNotExist
	}
	kind := inferPythonKind(clean)
	interp := inspectPythonStatic(clean, kind, "", false)
	if !trusted {
		return interp, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	probeCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()

	const script = `import json, site, sys, sysconfig
sp = []
try:
    sp.extend(site.getsitepackages())
except Exception:
    pass
try:
    usp = site.getusersitepackages()
    if usp:
        sp.append(usp)
except Exception:
    pass
purelib = sysconfig.get_path("purelib")
if purelib:
    sp.append(purelib)
platlib = sysconfig.get_path("platlib")
if platlib:
    sp.append(platlib)
print(json.dumps({
    "version": ".".join(str(x) for x in sys.version_info[:3]),
    "prefix": sys.prefix,
    "basePrefix": getattr(sys, "base_prefix", sys.prefix),
    "stdlib": sysconfig.get_path("stdlib") or "",
    "sitePackages": sp,
}))`

	cmd := procutil.CommandContext(probeCtx, clean, "-I", "-c", script)
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil {
		// Fall back to static metadata if interpreter rejected -I or returned non-zero.
		return interp, fmt.Errorf("probe python %s: %w", clean, err)
	}
	var payload struct {
		Version      string   `json:"version"`
		Prefix       string   `json:"prefix"`
		BasePrefix   string   `json:"basePrefix"`
		Stdlib       string   `json:"stdlib"`
		SitePackages []string `json:"sitePackages"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(out), &payload); err != nil {
		return interp, fmt.Errorf("parse python probe output: %w", err)
	}
	if payload.Version != "" {
		interp.Version = payload.Version
	}
	if payload.Prefix != "" && payload.BasePrefix != "" && filepath.Clean(payload.Prefix) != filepath.Clean(payload.BasePrefix) {
		interp.VenvRoot = filepath.Clean(payload.Prefix)
		if interp.Kind == PythonKindSystem || interp.Kind == PythonKindCustom {
			interp.Kind = PythonKindVenv
		}
	}
	if payload.Stdlib != "" {
		interp.StdlibPath = filepath.Clean(payload.Stdlib)
	}
	if len(payload.SitePackages) > 0 {
		interp.SitePackages = dedupeExistingDirs(payload.SitePackages)
	}
	interp.Name = formatPythonInterpreterName(interp.Version, interp.Kind, interp.VenvRoot, interp.Path)
	interp.Valid = true
	return interp, nil
}

// ScanPythonPackages reads installed distribution metadata directly from
// *.dist-info/METADATA and *.egg-info/PKG-INFO across sitePackages directories.
// This requires zero subprocesses and works even when pip is not installed.
func ScanPythonPackages(sitePackages []string) ([]PythonPackage, error) {
	byNorm := make(map[string]PythonPackage)
	for _, root := range sitePackages {
		root = filepath.Clean(strings.TrimSpace(root))
		if root == "" {
			continue
		}
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			name := entry.Name()
			full := filepath.Join(root, name)
			var metaPath string
			var editable bool
			switch {
			case strings.HasSuffix(name, ".dist-info") && entry.IsDir():
				metaPath = filepath.Join(full, "METADATA")
				editable = isDirectURLEditable(filepath.Join(full, "direct_url.json"))
			case strings.HasSuffix(name, ".egg-info"):
				if entry.IsDir() {
					metaPath = filepath.Join(full, "PKG-INFO")
				} else {
					metaPath = full
				}
			default:
				continue
			}
			pkg, ok := parsePythonMetadataFile(metaPath, root, editable)
			if !ok {
				continue
			}
			if _, exists := byNorm[pkg.NormalizedName]; !exists {
				byNorm[pkg.NormalizedName] = pkg
			}
		}
	}
	out := make([]PythonPackage, 0, len(byNorm))
	for _, pkg := range byNorm {
		out = append(out, pkg)
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, nil
}

// CheckOutdatedPythonPackages queries `python -m pip list --outdated --format=json`
// for a trusted project and returns a map of normalized package name -> latest version.
func CheckOutdatedPythonPackages(ctx context.Context, pythonPath string, trusted bool) (map[string]string, error) {
	if !trusted {
		return nil, ErrRestricted
	}
	if strings.TrimSpace(pythonPath) == "" {
		return nil, errors.New("python interpreter path is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	cmd := procutil.CommandContext(ctx, pythonPath, "-m", "pip", "list", "--outdated", "--format=json")
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("check outdated packages: %w", err)
	}
	var entries []struct {
		Name          string `json:"name"`
		LatestVersion string `json:"latest_version"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(out), &entries); err != nil {
		return nil, fmt.Errorf("parse pip outdated output: %w", err)
	}
	res := make(map[string]string, len(entries))
	for _, e := range entries {
		if norm := NormalizePythonPackageName(e.Name); norm != "" && e.LatestVersion != "" {
			res[norm] = e.LatestVersion
		}
	}
	return res, nil
}

// CreatePythonVenv creates a new virtual environment at targetDir using basePython.
// Only permitted in trusted projects.
func CreatePythonVenv(ctx context.Context, basePython, targetDir string, trusted bool) (PythonInterpreter, error) {
	if !trusted {
		return PythonInterpreter{}, ErrRestricted
	}
	basePython = filepath.Clean(strings.TrimSpace(basePython))
	targetDir = filepath.Clean(strings.TrimSpace(targetDir))
	if basePython == "" || !isExecutableFile(basePython) {
		return PythonInterpreter{}, fmt.Errorf("base Python executable not found: %s", basePython)
	}
	if targetDir == "" || targetDir == "." || targetDir == string(filepath.Separator) {
		return PythonInterpreter{}, errors.New("valid virtual environment directory is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	cmd := procutil.CommandContext(ctx, basePython, "-m", "venv", targetDir)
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

// InstallPythonPackage installs pkgSpec into the selected interpreter's environment.
func InstallPythonPackage(ctx context.Context, pythonPath, pkgSpec string, trusted bool) (string, error) {
	if !trusted {
		return "", ErrRestricted
	}
	if err := ValidatePythonPackageSpec(pkgSpec); err != nil {
		return "", err
	}
	return runPythonPackageOp(ctx, pythonPath, "install", strings.TrimSpace(pkgSpec))
}

// UpgradePythonPackage upgrades pkgName in the selected interpreter's environment.
func UpgradePythonPackage(ctx context.Context, pythonPath, pkgName string, trusted bool) (string, error) {
	if !trusted {
		return "", ErrRestricted
	}
	if err := ValidatePythonPackageSpec(pkgName); err != nil {
		return "", err
	}
	return runPythonPackageOp(ctx, pythonPath, "upgrade", strings.TrimSpace(pkgName))
}

// UninstallPythonPackage uninstalls pkgName from the selected interpreter's environment.
func UninstallPythonPackage(ctx context.Context, pythonPath, pkgName string, trusted bool) (string, error) {
	if !trusted {
		return "", ErrRestricted
	}
	if err := ValidatePythonPackageSpec(pkgName); err != nil {
		return "", err
	}
	return runPythonPackageOp(ctx, pythonPath, "uninstall", strings.TrimSpace(pkgName))
}

func runPythonPackageOp(ctx context.Context, pythonPath, op, pkg string) (string, error) {
	pythonPath = filepath.Clean(strings.TrimSpace(pythonPath))
	if pythonPath == "" || !isExecutableFile(pythonPath) {
		return "", fmt.Errorf("python executable not found: %s", pythonPath)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var pipArgs []string
	var uvArgs []string
	switch op {
	case "install":
		pipArgs = []string{"-m", "pip", "install", pkg}
		uvArgs = []string{"pip", "install", "--python", pythonPath, pkg}
	case "upgrade":
		pipArgs = []string{"-m", "pip", "install", "--upgrade", pkg}
		uvArgs = []string{"pip", "install", "--upgrade", "--python", pythonPath, pkg}
	case "uninstall":
		pipArgs = []string{"-m", "pip", "uninstall", "-y", pkg}
		uvArgs = []string{"pip", "uninstall", "--python", pythonPath, pkg}
	default:
		return "", fmt.Errorf("unsupported package operation: %s", op)
	}

	out, err := execCombined(ctx, pythonPath, pipArgs...)
	if err == nil {
		return out, nil
	}
	// If pip is missing (common in uv-created virtualenvs), fall back to uv if installed.
	if strings.Contains(out, "No module named pip") {
		if uvPath, lookErr := exec.LookPath("uv"); lookErr == nil && uvPath != "" {
			return execCombined(ctx, uvPath, uvArgs...)
		}
	}
	return out, err
}

func execCombined(ctx context.Context, bin string, args ...string) (string, error) {
	cmd := procutil.CommandContext(ctx, bin, args...)
	cmd.WaitDelay = time.Second
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	return strings.TrimSpace(buf.String()), err
}

// --- Static inspection & discovery helpers ---

func inspectPythonStatic(path string, kind PythonInterpreterKind, customName string, projectLocal bool) PythonInterpreter {
	interp := PythonInterpreter{
		ID:               path,
		Path:             path,
		Kind:             kind,
		ManagedByProject: projectLocal,
		Valid:            isExecutableFile(path),
	}

	binDir := filepath.Dir(path)
	envRoot := filepath.Dir(binDir)
	if cfg, ok := parsePyvenvCfg(filepath.Join(envRoot, "pyvenv.cfg")); ok {
		interp.VenvRoot = envRoot
		if interp.Kind == PythonKindSystem || interp.Kind == PythonKindCustom {
			interp.Kind = PythonKindVenv
		}
		if v := cfg["version"]; v != "" {
			interp.Version = extractSemverPrefix(v)
		} else if v := cfg["version_info"]; v != "" {
			interp.Version = extractSemverPrefix(v)
		}
		if home := cfg["home"]; home != "" {
			basePrefix := filepath.Dir(home)
			if stdlib := findStdlibUnder(basePrefix); stdlib != "" {
				interp.StdlibPath = stdlib
			}
		}
	} else if _, err := os.Stat(filepath.Join(envRoot, "conda-meta")); err == nil {
		interp.VenvRoot = envRoot
		if interp.Kind == PythonKindSystem || interp.Kind == PythonKindCustom {
			interp.Kind = PythonKindConda
		}
	}

	if interp.Version == "" {
		interp.Version = inferVersionFromPath(path)
	}
	interp.SitePackages = findSitePackagesUnder(envRoot)
	if interp.StdlibPath == "" {
		interp.StdlibPath = findStdlibUnder(envRoot)
	}
	if customName != "" {
		interp.Name = customName
	} else {
		interp.Name = formatPythonInterpreterName(interp.Version, interp.Kind, interp.VenvRoot, interp.Path)
	}
	return interp
}

func inferPythonKind(path string) PythonInterpreterKind {
	clean := filepath.Clean(path)
	envRoot := filepath.Dir(filepath.Dir(clean))
	if _, err := os.Stat(filepath.Join(envRoot, "pyvenv.cfg")); err == nil {
		return PythonKindVenv
	}
	if _, err := os.Stat(filepath.Join(envRoot, "conda-meta")); err == nil {
		return PythonKindConda
	}
	slash := filepath.ToSlash(clean)
	switch {
	case strings.Contains(slash, "/.pyenv/") || strings.Contains(slash, "/pyenv/"):
		return PythonKindPyenv
	case strings.Contains(slash, "/mise/installs/python/"):
		return PythonKindMise
	case strings.Contains(slash, "/.asdf/installs/python/") || strings.Contains(slash, "/asdf/installs/python/"):
		return PythonKindAsdf
	default:
		return PythonKindSystem
	}
}

func formatPythonInterpreterName(version string, kind PythonInterpreterKind, venvRoot, path string) string {
	label := "Python"
	if version != "" {
		label = "Python " + version
	}
	switch kind {
	case PythonKindVenv:
		if venvRoot != "" {
			return fmt.Sprintf("%s (%s)", label, filepath.Base(venvRoot))
		}
		return label + " (venv)"
	case PythonKindConda:
		if venvRoot != "" {
			return fmt.Sprintf("%s (conda: %s)", label, filepath.Base(venvRoot))
		}
		return label + " (conda)"
	case PythonKindPyenv:
		return label + " (pyenv)"
	case PythonKindMise:
		return label + " (mise)"
	case PythonKindAsdf:
		return label + " (asdf)"
	case PythonKindCustom:
		return fmt.Sprintf("%s (%s)", label, filepath.Base(filepath.Dir(path)))
	default:
		return label
	}
}

func parsePyvenvCfg(cfgPath string) (map[string]string, bool) {
	f, err := os.Open(cfgPath)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	out := make(map[string]string)
	scanner := bufio.NewScanner(io.LimitReader(f, 64*1024))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		out[strings.TrimSpace(strings.ToLower(k))] = strings.TrimSpace(v)
	}
	return out, true
}

func extractSemverPrefix(s string) string {
	s = strings.TrimSpace(s)
	fields := strings.FieldsFunc(s, func(r rune) bool {
		return r == ' ' || r == ',' || r == '-' || r == '+'
	})
	if len(fields) == 0 {
		return ""
	}
	parts := strings.Split(fields[0], ".")
	if len(parts) >= 3 {
		return strings.Join(parts[:3], ".")
	}
	return fields[0]
}

var pathVersionRe = regexp.MustCompile(`python(\d+\.\d+(?:\.\d+)?)`)

func inferVersionFromPath(path string) string {
	slash := filepath.ToSlash(path)
	if m := pathVersionRe.FindStringSubmatch(slash); len(m) > 1 {
		return m[1]
	}
	// Check pyenv/mise/asdf version directory segment: .../versions/3.12.4/bin/python
	parts := strings.Split(slash, "/")
	for i, p := range parts {
		if (p == "versions" || p == "python") && i+1 < len(parts) {
			cand := parts[i+1]
			if len(cand) > 0 && cand[0] >= '2' && cand[0] <= '9' && strings.Contains(cand, ".") {
				return extractSemverPrefix(cand)
			}
		}
	}
	return ""
}

func findSitePackagesUnder(prefix string) []string {
	if prefix == "" {
		return nil
	}
	var candidates []string
	// POSIX: <prefix>/lib/python3.X/site-packages
	if matches, err := filepath.Glob(filepath.Join(prefix, "lib", "python*", "site-packages")); err == nil {
		candidates = append(candidates, matches...)
	}
	if matches, err := filepath.Glob(filepath.Join(prefix, "lib64", "python*", "site-packages")); err == nil {
		candidates = append(candidates, matches...)
	}
	// Windows: <prefix>/Lib/site-packages
	candidates = append(candidates, filepath.Join(prefix, "Lib", "site-packages"))
	return dedupeExistingDirs(candidates)
}

func findStdlibUnder(prefix string) string {
	if prefix == "" {
		return ""
	}
	if matches, err := filepath.Glob(filepath.Join(prefix, "lib", "python*")); err == nil {
		sort.Strings(matches)
		for _, m := range matches {
			if info, err := os.Stat(filepath.Join(m, "os.py")); err == nil && !info.IsDir() {
				return filepath.Clean(m)
			}
		}
	}
	winLib := filepath.Join(prefix, "Lib")
	if info, err := os.Stat(filepath.Join(winLib, "os.py")); err == nil && !info.IsDir() {
		return filepath.Clean(winLib)
	}
	return ""
}

func dedupeExistingDirs(dirs []string) []string {
	var out []string
	seen := make(map[string]bool)
	for _, d := range dirs {
		d = strings.TrimSpace(d)
		if d == "" {
			continue
		}
		clean := filepath.Clean(d)
		if seen[clean] {
			continue
		}
		info, err := os.Stat(clean)
		if err != nil || !info.IsDir() {
			continue
		}
		seen[clean] = true
		out = append(out, clean)
	}
	return out
}

func pythonBinaryInEnv(envDir string) string {
	var candidates []string
	if runtime.GOOS == "windows" {
		candidates = []string{
			filepath.Join(envDir, "Scripts", "python.exe"),
			filepath.Join(envDir, "python.exe"),
		}
	} else {
		candidates = []string{
			filepath.Join(envDir, "bin", "python"),
			filepath.Join(envDir, "bin", "python3"),
		}
	}
	for _, c := range candidates {
		if isExecutableFile(c) {
			return filepath.Clean(c)
		}
	}
	return ""
}

func systemPythonBinNames() []string {
	if runtime.GOOS == "windows" {
		return []string{"python.exe", "python3.exe"}
	}
	return []string{"python3", "python"}
}

func scanVersionDir(dir string) []string {
	if dir == "" {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() || e.Type()&os.ModeSymlink != 0 {
			names = append(names, e.Name())
		}
	}
	// Prefer newer versions first (reverse lexicographical order).
	slices.Sort(names)
	slices.Reverse(names)
	var bins []string
	for _, name := range names {
		if py := pythonBinaryInEnv(filepath.Join(dir, name)); py != "" {
			bins = append(bins, py)
		}
	}
	return bins
}

type pinnedPythonCandidate struct {
	path string
	kind PythonInterpreterKind
}

func readPythonVersionPin(projectRoot string) string {
	data, err := os.ReadFile(filepath.Join(projectRoot, ".python-version"))
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "#") {
			return line
		}
	}
	return ""
}

func versionManagerPinnedBinaries(version, home string, getEnv func(string) string) []pinnedPythonCandidate {
	var out []pinnedPythonCandidate
	pyenvRoot := strings.TrimSpace(getEnv("PYENV_ROOT"))
	if pyenvRoot == "" && home != "" {
		pyenvRoot = filepath.Join(home, ".pyenv")
	}
	if py := pythonBinaryInEnv(filepath.Join(pyenvRoot, "versions", version)); py != "" {
		out = append(out, pinnedPythonCandidate{path: py, kind: PythonKindPyenv})
	}
	miseData := strings.TrimSpace(getEnv("MISE_DATA_DIR"))
	if miseData == "" && home != "" {
		miseData = filepath.Join(home, ".local", "share", "mise")
	}
	if py := pythonBinaryInEnv(filepath.Join(miseData, "installs", "python", version)); py != "" {
		out = append(out, pinnedPythonCandidate{path: py, kind: PythonKindMise})
	}
	asdfData := strings.TrimSpace(getEnv("ASDF_DATA_DIR"))
	if asdfData == "" && home != "" {
		asdfData = filepath.Join(home, ".asdf")
	}
	if py := pythonBinaryInEnv(filepath.Join(asdfData, "installs", "python", version)); py != "" {
		out = append(out, pinnedPythonCandidate{path: py, kind: PythonKindAsdf})
	}
	return out
}

func discoverCondaEnvDirs(home string) []string {
	if home == "" {
		return nil
	}
	var dirs []string
	seen := make(map[string]bool)
	add := func(d string) {
		d = filepath.Clean(strings.TrimSpace(d))
		if d != "" && !seen[d] {
			seen[d] = true
			dirs = append(dirs, d)
		}
	}
	// ~/.conda/environments.txt lists known conda environments one per line.
	if data, err := os.ReadFile(filepath.Join(home, ".conda", "environments.txt")); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			if line = strings.TrimSpace(line); line != "" {
				add(line)
			}
		}
	}
	for _, base := range []string{"miniconda3", "anaconda3", "miniforge3", "mambaforge", "opt/miniconda3", "opt/anaconda3"} {
		envsRoot := filepath.Join(home, filepath.FromSlash(base), "envs")
		entries, err := os.ReadDir(envsRoot)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() {
				add(filepath.Join(envsRoot, e.Name()))
			}
		}
	}
	return dirs
}

func discoverPoetryVirtualenvs(projectRoot, home string, getEnv func(string) string) []string {
	if projectRoot == "" || home == "" {
		return nil
	}
	projectName := strings.ToLower(filepath.Base(projectRoot))
	if projectName == "" {
		return nil
	}
	var cacheDirs []string
	if custom := strings.TrimSpace(getEnv("POETRY_VIRTUALENVS_PATH")); custom != "" {
		cacheDirs = append(cacheDirs, custom)
	}
	switch runtime.GOOS {
	case "darwin":
		cacheDirs = append(cacheDirs, filepath.Join(home, "Library", "Caches", "pypoetry", "virtualenvs"))
	case "windows":
		if localApp := getEnv("LOCALAPPDATA"); localApp != "" {
			cacheDirs = append(cacheDirs, filepath.Join(localApp, "pypoetry", "Cache", "virtualenvs"))
		}
	default:
		cacheDirs = append(cacheDirs, filepath.Join(home, ".cache", "pypoetry", "virtualenvs"))
	}
	var matches []string
	for _, dir := range cacheDirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() && strings.HasPrefix(strings.ToLower(e.Name()), projectName+"-") {
				matches = append(matches, filepath.Join(dir, e.Name()))
			}
		}
	}
	return matches
}

func parsePythonMetadataFile(metaPath, siteDir string, editable bool) (PythonPackage, bool) {
	f, err := os.Open(metaPath)
	if err != nil {
		return PythonPackage{}, false
	}
	defer f.Close()
	// Metadata headers are always at the top of METADATA / PKG-INFO before the first blank line.
	scanner := bufio.NewScanner(io.LimitReader(f, 128*1024))
	var pkg PythonPackage
	pkg.Location = siteDir
	pkg.Editable = editable
	for scanner.Scan() {
		line := scanner.Text()
		if strings.TrimSpace(line) == "" {
			break
		}
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
			continue
		}
		key, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		val = strings.TrimSpace(val)
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "name":
			if pkg.Name == "" {
				pkg.Name = val
			}
		case "version":
			if pkg.Version == "" {
				pkg.Version = val
			}
		case "summary":
			if pkg.Summary == "" {
				pkg.Summary = val
			}
		}
	}
	if pkg.Name == "" {
		return PythonPackage{}, false
	}
	pkg.NormalizedName = NormalizePythonPackageName(pkg.Name)
	return pkg, true
}

func isDirectURLEditable(path string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var payload struct {
		DirInfo struct {
			Editable bool `json:"editable"`
		} `json:"dir_info"`
	}
	return json.Unmarshal(data, &payload) == nil && payload.DirInfo.Editable
}
