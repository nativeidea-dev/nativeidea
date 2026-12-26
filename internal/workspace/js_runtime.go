package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
	"github.com/nativeidea-dev/nativeidea/internal/toolpath"
)

const (
	JSRuntimeAuto = "auto"
	JSRuntimeNode = "node"
	JSRuntimeDeno = "deno"
	JSRuntimeBun  = "bun"

	JSPackageManagerAuto   = "auto"
	JSPackageManagerNPM    = "npm"
	JSPackageManagerPNPM   = "pnpm"
	JSPackageManagerYarn   = "yarn"
	JSPackageManagerBun    = "bun"
	JSPackageManagerCustom = "custom"
)

const jsMaxConfigBytes = 1 << 20 // 1 MiB

// JSRuntimeSettings stores the JavaScript runtime and package-manager configuration.
type JSRuntimeSettings struct {
	RuntimeKind        string
	RuntimePath        string
	PackageManager     string
	PackageManagerPath string
	RunTarget          string
}

// JSDetectedRuntime describes a discovered or validated JavaScript runtime binary.
type JSDetectedRuntime struct {
	Kind    string
	Path    string
	Version string
	Source  string
}

// JSDetectedPackageManager describes the resolved package manager for a project.
type JSDetectedPackageManager struct {
	Name    string
	Path    string
	Version string
	Source  string
}

// JSDiscoveryOptions controls environment and directory inputs for runtime discovery.
type JSDiscoveryOptions struct {
	Env          []string
	HomeDir      string
	PATH         string
	ProbeVersion bool
}

// DefaultJSRuntimeSettings returns the default runtime and package-manager settings.
func DefaultJSRuntimeSettings() JSRuntimeSettings {
	return JSRuntimeSettings{
		RuntimeKind:    JSRuntimeAuto,
		PackageManager: JSPackageManagerAuto,
	}
}

// NormalizeJSRuntimeSettings canonicalizes runtime and package-manager values.
func NormalizeJSRuntimeSettings(s JSRuntimeSettings) JSRuntimeSettings {
	s.RuntimeKind = strings.TrimSpace(strings.ToLower(s.RuntimeKind))
	switch s.RuntimeKind {
	case JSRuntimeAuto, JSRuntimeNode, JSRuntimeDeno, JSRuntimeBun:
	default:
		s.RuntimeKind = JSRuntimeAuto
	}
	s.RuntimePath = strings.TrimSpace(s.RuntimePath)
	s.PackageManager = strings.TrimSpace(strings.ToLower(s.PackageManager))
	switch s.PackageManager {
	case JSPackageManagerAuto, JSPackageManagerNPM, JSPackageManagerPNPM, JSPackageManagerYarn, JSPackageManagerBun, JSPackageManagerCustom:
	default:
		s.PackageManager = JSPackageManagerAuto
	}
	s.PackageManagerPath = strings.TrimSpace(s.PackageManagerPath)
	s.RunTarget = strings.TrimSpace(s.RunTarget)
	return s
}

var jsSemverPattern = regexp.MustCompile(`v?(\d+\.\d+\.\d+(?:[-+][0-9A-Za-z.-]+)?)`)

// ParseJSRuntimeVersion extracts a clean semantic version from --version output.
func ParseJSRuntimeVersion(kind, output string) string {
	text := strings.TrimSpace(output)
	if text == "" {
		return ""
	}
	firstLine, _, _ := strings.Cut(text, "\n")
	firstLine = strings.TrimSpace(firstLine)
	if m := jsSemverPattern.FindStringSubmatch(firstLine); len(m) > 1 {
		return m[1]
	}
	return firstLine
}

// DetectJSRuntimeKind infers node/deno/bun from an executable path.
func DetectJSRuntimeKind(path string) string {
	base := strings.ToLower(filepath.Base(path))
	base = strings.TrimSuffix(base, ".exe")
	base = strings.TrimSuffix(base, ".cmd")
	base = strings.TrimSuffix(base, ".bat")
	switch {
	case base == "deno" || strings.HasPrefix(base, "deno"):
		return JSRuntimeDeno
	case base == "bun" || strings.HasPrefix(base, "bun"):
		return JSRuntimeBun
	case base == "node" || base == "nodejs" || strings.HasPrefix(base, "node"):
		return JSRuntimeNode
	default:
		return JSRuntimeNode
	}
}

func jsLookupEnv(env []string, key string) string {
	prefix := key + "="
	for _, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			return entry[len(prefix):]
		}
	}
	return ""
}

func jsExecutableNames(base string) []string {
	if runtime.GOOS == "windows" {
		return []string{base + ".exe", base + ".cmd", base + ".bat", base}
	}
	return []string{base}
}

func isRegularExecutable(path string) bool {
	if path == "" || strings.ContainsRune(path, 0) {
		return false
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || !info.Mode().IsRegular() {
		return false
	}
	if runtime.GOOS == "windows" {
		return true
	}
	return info.Mode()&0o111 != 0
}

func jsProbeBinaryVersion(ctx context.Context, path, kind string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := procutil.CommandContext(probeCtx, path, "--version")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("probe %s --version: %s", filepath.Base(path), msg)
	}
	output := strings.TrimSpace(stdout.String())
	if output == "" {
		output = strings.TrimSpace(stderr.String())
	}
	return ParseJSRuntimeVersion(kind, output), nil
}

// ValidateJSRuntimePath verifies that path points to a runnable Node/Deno/Bun
// executable and returns its detected kind and version.
func ValidateJSRuntimePath(ctx context.Context, path string) (JSDetectedRuntime, error) {
	path = strings.TrimSpace(path)
	if path == "" || strings.ContainsRune(path, 0) {
		return JSDetectedRuntime{}, errors.New("runtime path is empty or invalid")
	}
	resolved := path
	if !filepath.IsAbs(resolved) {
		looked, err := toolpath.LookPathIsolated(resolved, "")
		if err != nil {
			return JSDetectedRuntime{}, fmt.Errorf("runtime executable not found: %w", err)
		}
		resolved = looked
	}
	if !isRegularExecutable(resolved) {
		return JSDetectedRuntime{}, fmt.Errorf("runtime path is not an executable file: %s", resolved)
	}
	kind := DetectJSRuntimeKind(resolved)
	version, err := jsProbeBinaryVersion(ctx, resolved, kind)
	if err != nil {
		return JSDetectedRuntime{}, err
	}
	return JSDetectedRuntime{
		Kind:    kind,
		Path:    resolved,
		Version: version,
		Source:  "custom",
	}, nil
}

// DiscoverJSRuntimes scans PATH and common version-manager installations
// (nvm, fnm, volta, mise, asdf, deno, bun) for Node.js, Deno, and Bun binaries.
func DiscoverJSRuntimes(ctx context.Context, opts JSDiscoveryOptions) []JSDetectedRuntime {
	env := opts.Env
	if env == nil {
		env = os.Environ()
	}
	home := opts.HomeDir
	if home == "" {
		if h := jsLookupEnv(env, "HOME"); h != "" {
			home = h
		} else if h, err := os.UserHomeDir(); err == nil {
			home = h
		}
	}
	pathEnv := opts.PATH
	if pathEnv == "" {
		pathEnv = jsLookupEnv(env, "PATH")
	}

	seen := make(map[string]bool)
	var results []JSDetectedRuntime
	addCandidate := func(kind, candidate, source, fallbackVersion string) {
		if candidate == "" {
			return
		}
		cleaned := filepath.Clean(candidate)
		if !isRegularExecutable(cleaned) {
			return
		}
		key := cleaned
		if canonical, err := filepath.EvalSymlinks(cleaned); err == nil {
			key = canonical
		}
		if seen[key] {
			return
		}
		seen[key] = true
		version := fallbackVersion
		if opts.ProbeVersion {
			if probed, err := jsProbeBinaryVersion(ctx, cleaned, kind); err == nil && probed != "" {
				version = probed
			}
		}
		results = append(results, JSDetectedRuntime{
			Kind:    kind,
			Path:    cleaned,
			Version: version,
			Source:  source,
		})
	}

	// 1. Scan PATH for node, deno, bun.
	for _, dir := range filepath.SplitList(pathEnv) {
		if dir == "" {
			continue
		}
		for _, kind := range []string{JSRuntimeNode, JSRuntimeDeno, JSRuntimeBun} {
			for _, name := range jsExecutableNames(kind) {
				addCandidate(kind, filepath.Join(dir, name), "PATH", "")
			}
		}
	}

	scanVersionDir := func(baseDir, kind, source string, buildBin func(entry string) string) {
		entries, err := os.ReadDir(baseDir)
		if err != nil {
			return
		}
		// Sort descending so newer versions appear first.
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			if entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
				names = append(names, entry.Name())
			}
		}
		slices.SortFunc(names, func(a, b string) int { return strings.Compare(b, a) })
		for _, name := range names {
			ver := strings.TrimPrefix(name, "v")
			addCandidate(kind, buildBin(name), source, ver)
		}
	}

	binName := func(kind string) string {
		if runtime.GOOS == "windows" {
			return kind + ".exe"
		}
		return kind
	}

	// 2. nvm: $NVM_DIR/versions/node/<ver>/bin/node
	nvmDirs := []string{jsLookupEnv(env, "NVM_DIR")}
	if home != "" {
		nvmDirs = append(nvmDirs, filepath.Join(home, ".nvm"))
	}
	for _, nvmDir := range nvmDirs {
		if nvmDir == "" {
			continue
		}
		base := filepath.Join(nvmDir, "versions", "node")
		scanVersionDir(base, JSRuntimeNode, "nvm", func(ver string) string {
			return filepath.Join(base, ver, "bin", binName(JSRuntimeNode))
		})
	}

	// 3. fnm: $FNM_DIR/node-versions/<ver>/installation/bin/node
	fnmDirs := []string{jsLookupEnv(env, "FNM_DIR")}
	if home != "" {
		fnmDirs = append(fnmDirs,
			filepath.Join(home, ".local", "share", "fnm"),
			filepath.Join(home, "Library", "Application Support", "fnm"),
			filepath.Join(home, ".fnm"),
		)
	}
	for _, fnmDir := range fnmDirs {
		if fnmDir == "" {
			continue
		}
		base := filepath.Join(fnmDir, "node-versions")
		scanVersionDir(base, JSRuntimeNode, "fnm", func(ver string) string {
			return filepath.Join(base, ver, "installation", "bin", binName(JSRuntimeNode))
		})
	}

	// 4. volta: $VOLTA_HOME/tools/image/node/<ver>/bin/node and $VOLTA_HOME/bin/node
	voltaDirs := []string{jsLookupEnv(env, "VOLTA_HOME")}
	if home != "" {
		voltaDirs = append(voltaDirs, filepath.Join(home, ".volta"))
	}
	for _, voltaDir := range voltaDirs {
		if voltaDir == "" {
			continue
		}
		imageBase := filepath.Join(voltaDir, "tools", "image", "node")
		scanVersionDir(imageBase, JSRuntimeNode, "volta", func(ver string) string {
			return filepath.Join(imageBase, ver, "bin", binName(JSRuntimeNode))
		})
		addCandidate(JSRuntimeNode, filepath.Join(voltaDir, "bin", binName(JSRuntimeNode)), "volta", "")
	}

	// 5. mise: $MISE_DATA_DIR/installs/{node,deno,bun}/<ver>/bin/<kind>
	miseDirs := []string{jsLookupEnv(env, "MISE_DATA_DIR")}
	if home != "" {
		miseDirs = append(miseDirs, filepath.Join(home, ".local", "share", "mise"))
	}
	for _, miseDir := range miseDirs {
		if miseDir == "" {
			continue
		}
		for _, kind := range []string{JSRuntimeNode, JSRuntimeDeno, JSRuntimeBun} {
			base := filepath.Join(miseDir, "installs", kind)
			scanVersionDir(base, kind, "mise", func(ver string) string {
				return filepath.Join(base, ver, "bin", binName(kind))
			})
		}
	}

	// 6. asdf: $ASDF_DATA_DIR/installs/{nodejs,deno,bun}/<ver>/bin/<kind>
	asdfDirs := []string{jsLookupEnv(env, "ASDF_DATA_DIR")}
	if home != "" {
		asdfDirs = append(asdfDirs, filepath.Join(home, ".asdf"))
	}
	for _, asdfDir := range asdfDirs {
		if asdfDir == "" {
			continue
		}
		for _, pair := range []struct{ plugin, kind string }{
			{"nodejs", JSRuntimeNode},
			{"deno", JSRuntimeDeno},
			{"bun", JSRuntimeBun},
		} {
			base := filepath.Join(asdfDir, "installs", pair.plugin)
			scanVersionDir(base, pair.kind, "asdf", func(ver string) string {
				return filepath.Join(base, ver, "bin", binName(pair.kind))
			})
		}
	}

	// 7. Standalone Deno / Bun home installs
	denoDir := jsLookupEnv(env, "DENO_INSTALL")
	if denoDir == "" && home != "" {
		denoDir = filepath.Join(home, ".deno")
	}
	if denoDir != "" {
		addCandidate(JSRuntimeDeno, filepath.Join(denoDir, "bin", binName(JSRuntimeDeno)), "deno", "")
	}
	bunDir := jsLookupEnv(env, "BUN_INSTALL")
	if bunDir == "" && home != "" {
		bunDir = filepath.Join(home, ".bun")
	}
	if bunDir != "" {
		addCandidate(JSRuntimeBun, filepath.Join(bunDir, "bin", binName(JSRuntimeBun)), "bun", "")
	}

	return results
}

func jsFindOnPath(name, pathEnv string) string {
	for _, dir := range filepath.SplitList(pathEnv) {
		if dir == "" {
			continue
		}
		for _, candidate := range jsExecutableNames(name) {
			full := filepath.Join(dir, candidate)
			if isRegularExecutable(full) {
				return full
			}
		}
	}
	return ""
}

func readBoundedRegularFile(path string, maxBytes int64) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.IsDir() || !info.Mode().IsRegular() {
		return nil, fs.ErrInvalid
	}
	if info.Size() > maxBytes {
		return nil, fmt.Errorf("file exceeds %d bytes", maxBytes)
	}
	return os.ReadFile(path)
}

func parsePackageManagerField(root string) (name, version string) {
	if root == "" {
		return "", ""
	}
	data, err := readBoundedRegularFile(filepath.Join(root, "package.json"), jsMaxConfigBytes)
	if err != nil {
		return "", ""
	}
	var pkg struct {
		PackageManager string `json:"packageManager"`
	}
	if err := json.Unmarshal(data, &pkg); err != nil {
		return "", ""
	}
	raw := strings.TrimSpace(pkg.PackageManager)
	if raw == "" {
		return "", ""
	}
	pm, ver, _ := strings.Cut(raw, "@")
	pm = strings.ToLower(strings.TrimSpace(pm))
	ver, _, _ = strings.Cut(strings.TrimSpace(ver), "+")
	switch pm {
	case JSPackageManagerNPM, JSPackageManagerPNPM, JSPackageManagerYarn, JSPackageManagerBun:
		return pm, ver
	default:
		return "", ""
	}
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// DetectJSPackageManager resolves the project's package manager from settings,
// package.json's packageManager field, or lockfiles without executing processes.
func DetectJSPackageManager(root string, settings JSRuntimeSettings, opts JSDiscoveryOptions) JSDetectedPackageManager {
	settings = NormalizeJSRuntimeSettings(settings)
	env := opts.Env
	if env == nil {
		env = os.Environ()
	}
	pathEnv := opts.PATH
	if pathEnv == "" {
		pathEnv = jsLookupEnv(env, "PATH")
	}

	resolveExplicitPath := func(configured string) string {
		if configured == "" {
			return ""
		}
		if filepath.IsAbs(configured) {
			return configured
		}
		if root != "" {
			return filepath.Join(root, configured)
		}
		return configured
	}

	if settings.PackageManager != JSPackageManagerAuto {
		if settings.PackageManager == JSPackageManagerCustom {
			return JSDetectedPackageManager{
				Name:   JSPackageManagerCustom,
				Path:   resolveExplicitPath(settings.PackageManagerPath),
				Source: "configured",
			}
		}
		resolved := resolveExplicitPath(settings.PackageManagerPath)
		if resolved == "" {
			resolved = jsFindOnPath(settings.PackageManager, pathEnv)
		}
		return JSDetectedPackageManager{
			Name:   settings.PackageManager,
			Path:   resolved,
			Source: "configured",
		}
	}

	if root != "" {
		if pm, ver := parsePackageManagerField(root); pm != "" {
			return JSDetectedPackageManager{
				Name:    pm,
				Path:    jsFindOnPath(pm, pathEnv),
				Version: ver,
				Source:  "package.json",
			}
		}
		for _, lock := range []struct {
			file string
			pm   string
		}{
			{"pnpm-lock.yaml", JSPackageManagerPNPM},
			{"yarn.lock", JSPackageManagerYarn},
			{"bun.lock", JSPackageManagerBun},
			{"bun.lockb", JSPackageManagerBun},
			{"package-lock.json", JSPackageManagerNPM},
			{"npm-shrinkwrap.json", JSPackageManagerNPM},
		} {
			if fileExists(filepath.Join(root, lock.file)) {
				return JSDetectedPackageManager{
					Name:   lock.pm,
					Path:   jsFindOnPath(lock.pm, pathEnv),
					Source: lock.file,
				}
			}
		}
	}

	return JSDetectedPackageManager{
		Name:   JSPackageManagerNPM,
		Path:   jsFindOnPath(JSPackageManagerNPM, pathEnv),
		Source: "default",
	}
}

// ResolveJSRuntime selects the executable for a trusted project using settings
// and discovered installations. It enforces RequireTrust before running probes.
func (f *Folder) ResolveJSRuntime(ctx context.Context, settings JSRuntimeSettings, opts JSDiscoveryOptions) (JSDetectedRuntime, error) {
	if err := f.RequireTrust(); err != nil {
		return JSDetectedRuntime{}, err
	}
	settings = NormalizeJSRuntimeSettings(settings)
	if settings.RuntimePath != "" {
		candidate := settings.RuntimePath
		if !filepath.IsAbs(candidate) && strings.ContainsAny(candidate, `/\`) {
			candidate = filepath.Join(f.Path, candidate)
		}
		return ValidateJSRuntimePath(ctx, candidate)
	}
	discovered := DiscoverJSRuntimes(ctx, opts)
	for _, rt := range discovered {
		if settings.RuntimeKind == JSRuntimeAuto || rt.Kind == settings.RuntimeKind {
			return rt, nil
		}
	}
	return JSDetectedRuntime{}, fmt.Errorf("no JavaScript runtime found for %s", settings.RuntimeKind)
}

// ProbeJSRuntime validates a configured runtime path for a trusted project.
func (f *Folder) ProbeJSRuntime(ctx context.Context, path string) (JSDetectedRuntime, error) {
	if err := f.RequireTrust(); err != nil {
		return JSDetectedRuntime{}, err
	}
	path = strings.TrimSpace(path)
	if path != "" && !filepath.IsAbs(path) && strings.ContainsAny(path, `/\`) {
		path = filepath.Join(f.Path, path)
	}
	return ValidateJSRuntimePath(ctx, path)
}

// ReadPackageJSONScripts parses the top-level "scripts" object from root/package.json read-only.
func ReadPackageJSONScripts(root string) map[string]string {
	data, err := readBoundedRegularFile(filepath.Join(root, "package.json"), jsMaxConfigBytes)
	if err != nil {
		return nil
	}
	var doc struct {
		Scripts map[string]string `json:"scripts"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil
	}
	return doc.Scripts
}
