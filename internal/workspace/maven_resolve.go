package workspace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
)

// ErrMavenNotFound is returned when no usable Maven (or Maven Daemon) executable can be located.
var ErrMavenNotFound = errors.New("maven executable not found")

// MavenNotFoundError provides actionable details about which locations were checked for Maven.
type MavenNotFoundError struct {
	Executable string
	IsDaemon   bool
	Checked    []string
}

func (e *MavenNotFoundError) Error() string {
	tool := "Maven"
	if e.IsDaemon {
		tool = "Maven Daemon (mvnd)"
	}
	if len(e.Checked) > 0 {
		return fmt.Sprintf("%s executable not found (checked: %s). Install %s or configure it in Settings > Build, Execution, Deployment > Build Tools > Maven.",
			tool, strings.Join(e.Checked, ", "), tool)
	}
	return fmt.Sprintf("%s executable not found. Install %s or configure it in Settings > Build, Execution, Deployment > Build Tools > Maven.", tool, tool)
}

func (e *MavenNotFoundError) Unwrap() error { return ErrMavenNotFound }

// MavenSource identifies where the unified Maven resolver located an executable.
type MavenSource string

const (
	MavenSourceSettings  MavenSource = "settings"
	MavenSourceWrapper   MavenSource = "wrapper"
	MavenSourceEnv       MavenSource = "env"
	MavenSourcePath      MavenSource = "path"
	MavenSourceWellKnown MavenSource = "well-known"
	MavenSourceExplicit  MavenSource = "explicit"
	MavenSourceDaemon    MavenSource = "daemon"
)

// ResolvedMaven describes a resolved Maven, Maven Wrapper, or Maven Daemon installation.
type ResolvedMaven struct {
	Executable string
	Home       string
	Source     MavenSource
	Version    string
	IsWrapper  bool
	IsDaemon   bool
}

// MavenResolveOptions configures unified Maven resolution across run, build, tool window, and Settings.
type MavenResolveOptions struct {
	Settings             MavenExecutionSettings
	Configured           string
	ProjectRoot          string
	WorkingDir           string
	Environment          []string
	BaseEnv              []string
	LoginEnv             map[string]string
	DisableLoginEnv      bool
	WellKnownDirs        []string
	UseExplicitWellKnown bool
	ProbeVersion         bool
	AllowProjectProbe    bool
	WrapperFinder        func() (string, error)
}

// ResolveMaven locates a Maven, Maven Wrapper, or Maven Daemon executable following
// NativeIDEA's unified cross-platform resolution priority:
//  1. Explicit Maven home / binary in Settings > Build Tools > Maven
//  2. Project Maven Wrapper (./mvnw or mvnw.cmd, walking up to project root)
//  3. MAVEN_HOME / M2_HOME (run config env, process env, cached login-shell env)
//  4. Merged effective PATH (process PATH + login-shell PATH)
//  5. Standard OS well-known installation directories (Homebrew, SDKMAN, mise, asdf, Windows/Linux)
func ResolveMaven(opts MavenResolveOptions) (ResolvedMaven, error) {
	baseEnv := opts.BaseEnv
	if baseEnv == nil {
		baseEnv = os.Environ()
	}
	loginEnv := opts.LoginEnv
	if loginEnv == nil && !opts.DisableLoginEnv {
		loginEnv = LoginShellEnv()
	}

	var wellKnown []string
	if opts.UseExplicitWellKnown {
		wellKnown = opts.WellKnownDirs
	} else if len(opts.WellKnownDirs) > 0 {
		wellKnown = opts.WellKnownDirs
	} else {
		userHome, _ := os.UserHomeDir()
		wellKnown = MavenWellKnownDirs(runtime.GOOS, userHome)
	}

	if opts.Settings.Daemon {
		return resolveMavenDaemon(opts, baseEnv, loginEnv, wellKnown)
	}

	configured := strings.TrimSpace(opts.Configured)
	if configured == "" {
		configured = "mvn"
	}

	var checked []string
	addChecked := func(label string) {
		label = strings.TrimSpace(label)
		if label == "" {
			return
		}
		for _, existing := range checked {
			if existing == label {
				return
			}
		}
		checked = append(checked, label)
	}

	// 1. Explicit Maven home or binary configured in Settings > Build Tools > Maven.
	if home := strings.TrimSpace(opts.Settings.Home); home != "" && isDefaultMavenExecutable(configured) {
		expanded := expandMavenPath(home, opts.ProjectRoot)
		if exe, resolvedHome, ok := resolveMavenFromLocation(expanded, false); ok {
			return ResolvedMaven{
				Executable: exe,
				Home:       resolvedHome,
				Source:     MavenSourceSettings,
			}, nil
		}
		addChecked("Settings Maven home (" + expanded + ")")
		return ResolvedMaven{}, &MavenNotFoundError{Executable: expanded, Checked: checked}
	}

	// 1b. Explicit non-default executable in a run configuration.
	if !isDefaultMavenExecutable(configured) {
		if exe, ok := resolveExplicitExecutable(configured, opts.WorkingDir, opts.ProjectRoot, baseEnv, opts.Environment, loginEnv, wellKnown); ok {
			return ResolvedMaven{
				Executable: exe,
				Home:       inferMavenHome(exe),
				Source:     MavenSourceExplicit,
			}, nil
		}
		addChecked(configured)
		return ResolvedMaven{}, &MavenNotFoundError{Executable: configured, Checked: checked}
	}

	// 2. Project Maven Wrapper (./mvnw / mvnw.cmd), walking upward to project root.
	if opts.WrapperFinder != nil {
		wrapper, err := opts.WrapperFinder()
		if err != nil {
			return ResolvedMaven{}, err
		}
		if wrapper != "" {
			return ResolvedMaven{
				Executable: wrapper,
				Source:     MavenSourceWrapper,
				IsWrapper:  true,
			}, nil
		}
	} else if opts.WorkingDir != "" || opts.ProjectRoot != "" {
		startDir := opts.WorkingDir
		if startDir == "" {
			startDir = opts.ProjectRoot
		}
		if wrapper := findMavenWrapperInDirs(startDir, opts.ProjectRoot); wrapper != "" {
			return ResolvedMaven{
				Executable: wrapper,
				Source:     MavenSourceWrapper,
				IsWrapper:  true,
			}, nil
		}
	}
	if opts.ProjectRoot != "" || opts.WorkingDir != "" {
		addChecked(mavenWrapperName())
	}

	// 3. MAVEN_HOME / M2_HOME from configured env, process env, and login-shell env.
	for _, key := range []string{"MAVEN_HOME", "M2_HOME"} {
		candidates := collectEnvValues(key, opts.Environment, baseEnv, loginEnv)
		for _, raw := range candidates {
			expanded := expandMavenPath(raw, opts.ProjectRoot)
			if exe, resolvedHome, ok := resolveMavenFromLocation(expanded, false); ok {
				return ResolvedMaven{
					Executable: exe,
					Home:       resolvedHome,
					Source:     MavenSourceEnv,
				}, nil
			}
			addChecked(key + "=" + expanded)
		}
	}

	// 4. Merged effective PATH (run config PATH + process PATH + login-shell PATH).
	names := mavenExecutableCandidates(false)
	var pathParts []string
	if v, ok := LookupEnvSlice(opts.Environment, "PATH"); ok && v != "" {
		pathParts = append(pathParts, v)
	}
	if v, ok := LookupEnvSlice(baseEnv, "PATH"); ok && v != "" {
		pathParts = append(pathParts, v)
	}
	if v := strings.TrimSpace(loginEnv["PATH"]); v != "" {
		pathParts = append(pathParts, v)
	}
	if merged := MergePATH(pathParts...); merged != "" {
		if exe := LookupInPATH(merged, names...); exe != "" {
			return ResolvedMaven{
				Executable: exe,
				Home:       inferMavenHome(exe),
				Source:     MavenSourcePath,
			}, nil
		}
	}
	addChecked("PATH")

	// 5. Well-known cross-platform installation locations.
	if len(wellKnown) > 0 {
		wellKnownPath := MergePATH(wellKnown...)
		if exe := LookupInPATH(wellKnownPath, names...); exe != "" {
			return ResolvedMaven{
				Executable: exe,
				Home:       inferMavenHome(exe),
				Source:     MavenSourceWellKnown,
			}, nil
		}
		addChecked("standard Maven directories")
	}

	return ResolvedMaven{}, &MavenNotFoundError{
		Executable: mavenExecutable(),
		Checked:    checked,
	}
}

func resolveMavenDaemon(opts MavenResolveOptions, baseEnv []string, loginEnv map[string]string, wellKnown []string) (ResolvedMaven, error) {
	var checked []string
	addChecked := func(label string) {
		if label != "" {
			checked = append(checked, label)
		}
	}

	// 1. Explicit Settings DaemonHome.
	if daemonHome := strings.TrimSpace(opts.Settings.DaemonHome); daemonHome != "" {
		expanded := expandMavenPath(daemonHome, opts.ProjectRoot)
		if exe, resolvedHome, ok := resolveMavenFromLocation(expanded, true); ok {
			return ResolvedMaven{
				Executable: exe,
				Home:       resolvedHome,
				Source:     MavenSourceDaemon,
				IsDaemon:   true,
			}, nil
		}
		addChecked("Settings Daemon home (" + expanded + ")")
		return ResolvedMaven{}, &MavenNotFoundError{Executable: expanded, IsDaemon: true, Checked: checked}
	}

	// 2. MVND_HOME from run config env, process env, or login-shell env.
	for _, raw := range collectEnvValues("MVND_HOME", opts.Environment, baseEnv, loginEnv) {
		expanded := expandMavenPath(raw, opts.ProjectRoot)
		if exe, resolvedHome, ok := resolveMavenFromLocation(expanded, true); ok {
			return ResolvedMaven{
				Executable: exe,
				Home:       resolvedHome,
				Source:     MavenSourceDaemon,
				IsDaemon:   true,
			}, nil
		}
		addChecked("MVND_HOME=" + expanded)
	}

	// 3. Merged PATH + well-known dirs.
	names := mavenExecutableCandidates(true)
	var pathParts []string
	if v, ok := LookupEnvSlice(opts.Environment, "PATH"); ok && v != "" {
		pathParts = append(pathParts, v)
	}
	if v, ok := LookupEnvSlice(baseEnv, "PATH"); ok && v != "" {
		pathParts = append(pathParts, v)
	}
	if v := strings.TrimSpace(loginEnv["PATH"]); v != "" {
		pathParts = append(pathParts, v)
	}
	if merged := MergePATH(pathParts...); merged != "" {
		if exe := LookupInPATH(merged, names...); exe != "" {
			return ResolvedMaven{
				Executable: exe,
				Home:       inferMavenHome(exe),
				Source:     MavenSourceDaemon,
				IsDaemon:   true,
			}, nil
		}
	}
	addChecked("PATH")

	if len(wellKnown) > 0 {
		if exe := LookupInPATH(MergePATH(wellKnown...), names...); exe != "" {
			return ResolvedMaven{
				Executable: exe,
				Home:       inferMavenHome(exe),
				Source:     MavenSourceDaemon,
				IsDaemon:   true,
			}, nil
		}
		addChecked("standard Maven directories")
	}

	return ResolvedMaven{}, &MavenNotFoundError{
		Executable: mavenDaemonExecutable(),
		IsDaemon:   true,
		Checked:    checked,
	}
}

// DetectMaven resolves Maven using the unified resolver and extracts its version.
// Version extraction prefers fast, offline, zero-subprocess inspection of wrapper
// properties or <home>/lib/maven-core-*.jar, falling back to `mvn -version` with
// enriched PATH/JAVA_HOME only when needed and allowed.
func DetectMaven(ctx context.Context, opts MavenResolveOptions) (ResolvedMaven, error) {
	resolved, err := ResolveMaven(opts)
	if err != nil {
		return ResolvedMaven{}, err
	}

	if resolved.IsWrapper {
		resolved.Version = readMavenWrapperVersion(filepath.Dir(resolved.Executable))
		return resolved, nil
	}

	if resolved.Home != "" {
		if ver := readMavenHomeVersion(resolved.Home); ver != "" {
			resolved.Version = ver
			return resolved, nil
		}
	}

	if opts.ProbeVersion && shouldProbeMavenExecutable(resolved, opts) {
		ver, home := probeMavenVersion(ctx, resolved, opts)
		if ver != "" {
			resolved.Version = ver
		}
		if resolved.Home == "" && home != "" && dirExists(home) {
			resolved.Home = home
		}
	}
	return resolved, nil
}

func shouldProbeMavenExecutable(resolved ResolvedMaven, opts MavenResolveOptions) bool {
	if resolved.IsWrapper || resolved.Executable == "" {
		return false
	}
	if opts.AllowProjectProbe || opts.ProjectRoot == "" {
		return true
	}
	// Never execute a project-local file during read-only inspection unless explicitly allowed.
	rel, err := filepath.Rel(filepath.Clean(opts.ProjectRoot), filepath.Clean(resolved.Executable))
	if err == nil && filepath.IsLocal(rel) && !strings.HasPrefix(rel, "..") {
		return false
	}
	return true
}

var (
	mavenVersionLinePattern = regexp.MustCompile(`(?i)(?:Apache\s+Maven(?:\s+Daemon\s+\(mvnd\))?|mvnd)\s+([0-9]+(?:\.[0-9]+)+(?:-[A-Za-z0-9._-]+)?)`)
	mavenHomeLinePattern    = regexp.MustCompile(`(?m)^Maven home:\s*(.+?)\s*$`)
	mavenCoreJarPattern     = regexp.MustCompile(`^maven-core-([0-9]+(?:\.[0-9]+)+(?:-[A-Za-z0-9._-]+)?)\.jar$`)
	mavenWrapperURLPattern  = regexp.MustCompile(`apache-maven-([0-9]+(?:\.[0-9]+)+(?:-[A-Za-z0-9._-]+)?)(?:-bin)?\.zip`)
)

// ParseMavenVersionOutput extracts the Maven version and reported Maven home from `mvn -version` output.
func ParseMavenVersionOutput(output string) (version, home string) {
	text := strings.ReplaceAll(output, "\r\n", "\n")
	if m := mavenVersionLinePattern.FindStringSubmatch(text); len(m) > 1 {
		version = strings.TrimSpace(m[1])
	}
	if m := mavenHomeLinePattern.FindStringSubmatch(text); len(m) > 1 {
		home = strings.TrimSpace(m[1])
	}
	return version, home
}

func readMavenHomeVersion(home string) string {
	if home == "" {
		return ""
	}
	for _, libDir := range []string{
		filepath.Join(home, "lib"),
		filepath.Join(home, "libexec", "lib"),
	} {
		entries, err := os.ReadDir(libDir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			if m := mavenCoreJarPattern.FindStringSubmatch(entry.Name()); len(m) > 1 {
				return m[1]
			}
		}
	}
	return ""
}

func readMavenWrapperVersion(wrapperDir string) string {
	data, err := os.ReadFile(filepath.Join(wrapperDir, ".mvn", "wrapper", "maven-wrapper.properties"))
	if err != nil {
		return ""
	}
	if m := mavenWrapperURLPattern.FindStringSubmatch(string(data)); len(m) > 1 {
		ver := m[1]
		ver = strings.TrimSuffix(ver, "-bin")
		ver = strings.TrimSuffix(ver, "-src")
		return ver
	}
	return ""
}

func probeMavenVersion(ctx context.Context, resolved ResolvedMaven, opts MavenResolveOptions) (version, home string) {
	if ctx == nil {
		ctx = context.Background()
	}
	probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := procutil.CommandContext(probeCtx, resolved.Executable, "-version")
	baseEnv := opts.BaseEnv
	if baseEnv == nil {
		baseEnv = os.Environ()
	}
	cmd.Env = EnrichSubprocessEnv(baseEnv, opts.Environment, SubprocessEnvOptions{
		PreferredJDKHome: opts.Settings.RunnerJRE,
		ResolvedMaven:    resolved,
		LoginEnv:         opts.LoginEnv,
		DisableLoginEnv:  opts.DisableLoginEnv,
	})
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil && out.Len() == 0 {
		return "", ""
	}
	return ParseMavenVersionOutput(out.String())
}

// resolveMavenFromLocation accepts:
//   - a direct executable path (e.g. /opt/homebrew/bin/mvn or C:\...\mvn.cmd)
//   - a Maven home directory containing bin/mvn (or libexec/bin/mvn)
//   - a Maven bin directory directly containing mvn
func resolveMavenFromLocation(location string, daemon bool) (executable, home string, ok bool) {
	location = strings.TrimSpace(location)
	if location == "" {
		return "", "", false
	}
	info, err := os.Stat(location)
	if err != nil {
		return "", "", false
	}
	names := mavenExecutableCandidates(daemon)
	if !info.IsDir() {
		if fileExecutableExists(location) {
			return filepath.Clean(location), inferMavenHome(location), true
		}
		return "", "", false
	}
	for _, sub := range []string{"bin", filepath.Join("libexec", "bin"), ""} {
		dir := location
		if sub != "" {
			dir = filepath.Join(location, sub)
		}
		for _, name := range names {
			cand := filepath.Join(dir, name)
			if fileExecutableExists(cand) {
				inferred := inferMavenHome(cand)
				if inferred == "" && sub == "bin" {
					inferred = filepath.Clean(location)
				}
				return filepath.Clean(cand), inferred, true
			}
		}
	}
	return "", "", false
}

func inferMavenHome(executable string) string {
	if executable == "" {
		return ""
	}
	checkPath := func(path string) string {
		baseLower := strings.ToLower(filepath.Base(path))
		// Shims (e.g. ~/.local/share/mise/shims/mvn -> ~/.local/bin/mise) do not live inside a Maven home.
		if !strings.HasPrefix(baseLower, "mvn") {
			return ""
		}
		binDir := filepath.Dir(path)
		if !strings.EqualFold(filepath.Base(binDir), "bin") {
			return ""
		}
		parent := filepath.Dir(binDir)
		if dirExists(filepath.Join(parent, "libexec", "conf")) || dirExists(filepath.Join(parent, "libexec", "lib")) {
			return filepath.Clean(filepath.Join(parent, "libexec"))
		}
		if dirExists(filepath.Join(parent, "conf")) || dirExists(filepath.Join(parent, "lib")) || dirExists(filepath.Join(parent, "boot")) {
			return filepath.Clean(parent)
		}
		return ""
	}
	// Check the configured/un-dereferenced path first (preserves user-provided symlinked roots like /tmp or .../latest),
	// then dereference symlinks (handles Homebrew /opt/homebrew/bin/mvn -> ../Cellar/maven/...).
	if realPath, err := filepath.EvalSymlinks(executable); err == nil {
		// Guard against shims (mise/asdf) whose symlink target is not a mvn binary.
		if !strings.HasPrefix(strings.ToLower(filepath.Base(realPath)), "mvn") {
			return ""
		}
		if home := checkPath(executable); home != "" {
			return home
		}
		return checkPath(realPath)
	}
	return checkPath(executable)
}

func resolveExplicitExecutable(configured, workingDir, projectRoot string, baseEnv, configuredEnv []string, loginEnv map[string]string, wellKnown []string) (string, bool) {
	expanded := expandMavenPath(configured, workingDir)
	if strings.ContainsAny(configured, `/\`) || filepath.IsAbs(expanded) {
		if fileExecutableExists(expanded) {
			return filepath.Clean(expanded), true
		}
		if projectRoot != "" && !filepath.IsAbs(configured) {
			alt := filepath.Join(projectRoot, filepath.Clean(configured))
			if fileExecutableExists(alt) {
				return filepath.Clean(alt), true
			}
		}
		return "", false
	}
	var pathParts []string
	if v, ok := LookupEnvSlice(configuredEnv, "PATH"); ok && v != "" {
		pathParts = append(pathParts, v)
	}
	if v, ok := LookupEnvSlice(baseEnv, "PATH"); ok && v != "" {
		pathParts = append(pathParts, v)
	}
	if v := strings.TrimSpace(loginEnv["PATH"]); v != "" {
		pathParts = append(pathParts, v)
	}
	pathParts = append(pathParts, wellKnown...)
	names := []string{configured}
	if runtime.GOOS == "windows" && filepath.Ext(configured) == "" {
		names = []string{configured + ".cmd", configured + ".bat", configured + ".exe", configured}
	}
	if exe := LookupInPATH(MergePATH(pathParts...), names...); exe != "" {
		return exe, true
	}
	return "", false
}

func findMavenWrapperInDirs(startDir, stopDir string) string {
	startDir = filepath.Clean(strings.TrimSpace(startDir))
	if startDir == "" || startDir == "." {
		return ""
	}
	if stopDir != "" {
		stopDir = filepath.Clean(stopDir)
	}
	name := mavenWrapperName()
	for cur := startDir; ; cur = filepath.Dir(cur) {
		cand := filepath.Join(cur, name)
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			return cand
		}
		if stopDir != "" && sameCleanedPath(cur, stopDir) {
			break
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		if stopDir == "" {
			break
		}
	}
	return ""
}

func sameCleanedPath(a, b string) bool {
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}

func expandMavenPath(name, baseDir string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	if name == "~" || strings.HasPrefix(name, "~/") || strings.HasPrefix(name, "~\\") {
		if userHome, err := os.UserHomeDir(); err == nil && userHome != "" {
			name = filepath.Join(userHome, strings.TrimLeft(name[1:], "/\\"))
		}
	} else if !filepath.IsAbs(name) && baseDir != "" {
		name = filepath.Join(baseDir, name)
	}
	return filepath.Clean(name)
}

func collectEnvValues(key string, configured, base []string, login map[string]string) []string {
	var out []string
	add := func(v string) {
		v = strings.TrimSpace(v)
		if v == "" {
			return
		}
		for _, existing := range out {
			if existing == v {
				return
			}
		}
		out = append(out, v)
	}
	if v, ok := LookupEnvSlice(configured, key); ok {
		add(v)
	}
	if v, ok := LookupEnvSlice(base, key); ok {
		add(v)
	}
	if login != nil {
		add(login[key])
	}
	return out
}

func mavenWrapperName() string {
	if runtime.GOOS == "windows" {
		return "mvnw.cmd"
	}
	return "mvnw"
}

func mavenExecutableCandidates(daemon bool) []string {
	if daemon {
		if runtime.GOOS == "windows" {
			return []string{"mvnd.cmd", "mvnd.bat", "mvnd.exe", "mvnd"}
		}
		return []string{"mvnd"}
	}
	if runtime.GOOS == "windows" {
		return []string{"mvn.cmd", "mvn.bat", "mvn.exe", "mvn"}
	}
	return []string{"mvn"}
}
