package workspace

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
)

const (
	shellEnvBeginMarker = "__NATIVEIDEA_SHELL_ENV_BEGIN__"
	shellEnvEndMarker   = "__NATIVEIDEA_SHELL_ENV_END__"
	shellEnvTimeout     = 3 * time.Second
)

var (
	loginShellEnvMu     sync.Mutex
	loginShellEnvLoaded bool
	loginShellEnvCache  map[string]string
	loginShellWarmOnce  sync.Once
	loginShellOverride  *map[string]string
)

// WarmLoginShellEnv asynchronously loads and caches the user's login-shell environment
// on Unix platforms so GUI launches (macOS .app / Linux desktop entries) have full
// PATH, JAVA_HOME, MAVEN_HOME, and tool manager paths without blocking the UI thread.
func WarmLoginShellEnv() {
	if runtime.GOOS == "windows" {
		return
	}
	loginShellWarmOnce.Do(func() {
		go func() {
			_ = LoginShellEnv()
		}()
	})
}

// LoginShellEnv returns a copy of the cached login-shell environment variables on Unix.
// On Windows, GUI processes already inherit user/system environment variables, so this returns nil.
func LoginShellEnv() map[string]string {
	loginShellEnvMu.Lock()
	if loginShellOverride != nil {
		out := copyStringMap(*loginShellOverride)
		loginShellEnvMu.Unlock()
		return out
	}
	if loginShellEnvLoaded {
		out := copyStringMap(loginShellEnvCache)
		loginShellEnvMu.Unlock()
		return out
	}
	loginShellEnvMu.Unlock()

	if runtime.GOOS == "windows" || strings.EqualFold(strings.TrimSpace(os.Getenv("NATIVEIDEA_DISABLE_LOGIN_SHELL_ENV")), "1") {
		loginShellEnvMu.Lock()
		loginShellEnvLoaded = true
		loginShellEnvCache = nil
		loginShellEnvMu.Unlock()
		return nil
	}

	probed := probeLoginShellEnv()

	loginShellEnvMu.Lock()
	if loginShellOverride != nil {
		out := copyStringMap(*loginShellOverride)
		loginShellEnvMu.Unlock()
		return out
	}
	loginShellEnvCache = probed
	loginShellEnvLoaded = true
	out := copyStringMap(loginShellEnvCache)
	loginShellEnvMu.Unlock()
	return out
}

// SetLoginShellEnvForTest overrides the cached login-shell environment for deterministic tests
// and returns a restore function.
func SetLoginShellEnvForTest(env map[string]string) func() {
	loginShellEnvMu.Lock()
	prevOverride := loginShellOverride
	prevLoaded := loginShellEnvLoaded
	prevCache := loginShellEnvCache
	copied := copyStringMap(env)
	loginShellOverride = &copied
	loginShellEnvMu.Unlock()
	return func() {
		loginShellEnvMu.Lock()
		loginShellOverride = prevOverride
		loginShellEnvLoaded = prevLoaded
		loginShellEnvCache = prevCache
		loginShellEnvMu.Unlock()
	}
}

func copyStringMap(src map[string]string) map[string]string {
	if len(src) == 0 {
		return nil
	}
	dst := make(map[string]string, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

func probeLoginShellEnv() map[string]string {
	shell := resolveUserLoginShell()
	if shell == "" {
		return nil
	}
	// Interactive login shell (-l -i -c) loads both profile files (.zprofile/.bash_profile)
	// and rc files (.zshrc/.bashrc) where Homebrew, mise, SDKMAN, asdf, JAVA_HOME, and
	// MAVEN_HOME are commonly configured. Fall back to non-interactive (-l -c) if it fails.
	baseName := strings.ToLower(filepath.Base(shell))
	var attempts [][]string
	switch baseName {
	case "zsh", "bash", "fish":
		attempts = [][]string{
			{"-l", "-i", "-c", loginShellPrintCommand(baseName)},
			{"-l", "-c", loginShellPrintCommand(baseName)},
		}
	default:
		attempts = [][]string{
			{"-l", "-c", loginShellPrintCommand(baseName)},
		}
	}

	for _, args := range attempts {
		if env := runLoginShellProbe(shell, args); len(env) > 0 {
			return env
		}
	}
	return nil
}

func loginShellPrintCommand(shellName string) string {
	if shellName == "fish" {
		return "printf '" + shellEnvBeginMarker + "\\n'; command env -0; printf '" + shellEnvEndMarker + "\\n'"
	}
	return "printf '" + shellEnvBeginMarker + "\\n'; (command env -0 2>/dev/null || command env); printf '" + shellEnvEndMarker + "\\n'"
}

func runLoginShellProbe(shell string, args []string) map[string]string {
	ctx, cancel := context.WithTimeout(context.Background(), shellEnvTimeout)
	defer cancel()
	cmd := procutil.CommandContext(ctx, shell, args...)
	cmd.Stdin = nil
	if home, err := os.UserHomeDir(); err == nil && dirExists(home) {
		cmd.Dir = home
	}
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = nil
	_ = cmd.Run()
	return parseMarkedShellEnv(stdout.Bytes())
}

func parseMarkedShellEnv(raw []byte) map[string]string {
	begin := []byte(shellEnvBeginMarker + "\n")
	end := []byte(shellEnvEndMarker)
	startIdx := bytes.Index(raw, begin)
	if startIdx < 0 {
		return nil
	}
	payload := raw[startIdx+len(begin):]
	if endIdx := bytes.LastIndex(payload, end); endIdx >= 0 {
		payload = payload[:endIdx]
	}
	if len(payload) == 0 {
		return nil
	}
	var entries [][]byte
	if bytes.IndexByte(payload, 0) >= 0 {
		entries = bytes.Split(payload, []byte{0})
	} else {
		entries = bytes.Split(payload, []byte{'\n'})
	}
	out := make(map[string]string, len(entries))
	for _, entry := range entries {
		entry = bytes.TrimSuffix(entry, []byte{'\r'})
		if len(entry) == 0 {
			continue
		}
		key, val, ok := strings.Cut(string(entry), "=")
		if !ok || key == "" || strings.ContainsAny(key, " \t\r\n") {
			continue
		}
		out[key] = val
	}
	return out
}

func resolveUserLoginShell() string {
	candidates := []string{strings.TrimSpace(os.Getenv("SHELL"))}
	if runtime.GOOS == "darwin" {
		candidates = append(candidates, "/bin/zsh", "/bin/bash", "/bin/sh")
	} else {
		candidates = append(candidates, "/bin/bash", "/bin/zsh", "/bin/sh")
	}
	for _, cand := range candidates {
		if cand == "" || !filepath.IsAbs(cand) {
			continue
		}
		if fileExecutableExists(cand) {
			return cand
		}
	}
	return ""
}

// MergePATH joins multiple PATH-like lists (or single directories), removing duplicates
// while preserving first-seen order.
func MergePATH(parts ...string) string {
	sep := string(filepath.ListSeparator)
	var out []string
	seen := make(map[string]bool)
	for _, part := range parts {
		if strings.TrimSpace(part) == "" {
			continue
		}
		for _, dir := range filepath.SplitList(part) {
			dir = strings.TrimSpace(dir)
			if dir == "" {
				continue
			}
			clean := filepath.Clean(dir)
			key := clean
			if runtime.GOOS == "windows" {
				key = strings.ToLower(clean)
			}
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, clean)
		}
	}
	return strings.Join(out, sep)
}

// EffectivePATH returns a merged PATH combining basePATH, the user's cached login-shell PATH,
// and existing well-known tool directories for the current OS.
func EffectivePATH(basePATH string) string {
	loginPath := ""
	if env := LoginShellEnv(); env != nil {
		loginPath = env["PATH"]
	}
	userHome, _ := os.UserHomeDir()
	wellKnown := existingDirs(WellKnownToolDirs(runtime.GOOS, userHome))
	parts := []string{basePATH, loginPath}
	parts = append(parts, wellKnown...)
	return MergePATH(parts...)
}

// WellKnownToolDirs returns standard cross-platform developer tool bin directories
// (Homebrew, SDKMAN, mise, asdf, Scoop, Chocolatey, Apache Maven, etc.).
func WellKnownToolDirs(goos, userHome string) []string {
	var dirs []string
	add := func(p string) {
		if p = strings.TrimSpace(p); p != "" {
			dirs = append(dirs, filepath.Clean(p))
		}
	}
	addGlob := func(pattern string) {
		matches, err := filepath.Glob(pattern)
		if err != nil {
			return
		}
		slices.Sort(matches)
		// Reverse so higher versions (e.g. 3.9.16 over 3.9.9) come first.
		for i := len(matches) - 1; i >= 0; i-- {
			add(matches[i])
		}
	}

	switch goos {
	case "darwin":
		add("/opt/homebrew/bin")
		add("/opt/homebrew/sbin")
		add("/usr/local/bin")
		add("/opt/local/bin")
		if userHome != "" {
			add(filepath.Join(userHome, ".sdkman", "candidates", "maven", "current", "bin"))
			add(filepath.Join(userHome, ".sdkman", "candidates", "java", "current", "bin"))
			add(filepath.Join(userHome, ".sdkman", "candidates", "gradle", "current", "bin"))
			add(filepath.Join(userHome, ".local", "share", "mise", "shims"))
			add(filepath.Join(userHome, ".mise", "shims"))
			add(filepath.Join(userHome, ".asdf", "shims"))
			add(filepath.Join(userHome, ".local", "bin"))
			addGlob(filepath.Join(userHome, ".local", "share", "mise", "installs", "maven", "latest", "apache-maven-*", "bin"))
			addGlob(filepath.Join(userHome, ".local", "share", "mise", "installs", "maven", "*", "apache-maven-*", "bin"))
			addGlob(filepath.Join(userHome, ".local", "share", "mise", "installs", "maven", "*", "bin"))
			addGlob(filepath.Join(userHome, "apache-maven*", "bin"))
		}
		addGlob("/opt/homebrew/Cellar/maven/*/libexec/bin")
		addGlob("/usr/local/Cellar/maven/*/libexec/bin")
		addGlob("/opt/apache-maven*/bin")
		add("/opt/maven/bin")
	case "windows":
		if userHome != "" {
			add(filepath.Join(userHome, "scoop", "shims"))
			add(filepath.Join(userHome, ".local", "share", "mise", "shims"))
			add(filepath.Join(userHome, ".mise", "shims"))
			addGlob(filepath.Join(userHome, "apache-maven*", "bin"))
		}
		if localAppData := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); localAppData != "" {
			add(filepath.Join(localAppData, "mise", "shims"))
		}
		if choco := strings.TrimSpace(os.Getenv("ChocolateyInstall")); choco != "" {
			add(filepath.Join(choco, "bin"))
		}
		add(`C:\ProgramData\chocolatey\bin`)
		add(`C:\Program Files\Apache\maven\bin`)
		addGlob(`C:\Program Files\Apache\apache-maven*\bin`)
		add(`C:\Program Files\Maven\bin`)
		addGlob(`C:\apache-maven*\bin`)
	default: // linux and other unix
		add("/usr/local/bin")
		add("/usr/bin")
		add("/snap/bin")
		add("/opt/maven/bin")
		addGlob("/opt/apache-maven*/bin")
		if userHome != "" {
			add(filepath.Join(userHome, ".sdkman", "candidates", "maven", "current", "bin"))
			add(filepath.Join(userHome, ".sdkman", "candidates", "java", "current", "bin"))
			add(filepath.Join(userHome, ".sdkman", "candidates", "gradle", "current", "bin"))
			add(filepath.Join(userHome, ".local", "share", "mise", "shims"))
			add(filepath.Join(userHome, ".mise", "shims"))
			add(filepath.Join(userHome, ".asdf", "shims"))
			add(filepath.Join(userHome, ".local", "bin"))
			addGlob(filepath.Join(userHome, ".local", "share", "mise", "installs", "maven", "latest", "apache-maven-*", "bin"))
			addGlob(filepath.Join(userHome, ".local", "share", "mise", "installs", "maven", "*", "apache-maven-*", "bin"))
			addGlob(filepath.Join(userHome, ".local", "share", "mise", "installs", "maven", "*", "bin"))
			addGlob(filepath.Join(userHome, "apache-maven*", "bin"))
		}
	}
	return dirs
}

// MavenWellKnownDirs returns standard cross-platform directories where Maven binaries commonly live.
func MavenWellKnownDirs(goos, userHome string) []string {
	dirs := WellKnownToolDirs(goos, userHome)
	if goos == "darwin" {
		if matches, err := filepath.Glob("/Applications/IntelliJ IDEA*.app/Contents/plugins/maven/lib/maven3/bin"); err == nil {
			slices.Sort(matches)
			for i := len(matches) - 1; i >= 0; i-- {
				dirs = append(dirs, filepath.Clean(matches[i]))
			}
		}
		if userHome != "" {
			if matches, err := filepath.Glob(filepath.Join(userHome, "Applications", "IntelliJ IDEA*.app", "Contents", "plugins", "maven", "lib", "maven3", "bin")); err == nil {
				slices.Sort(matches)
				for i := len(matches) - 1; i >= 0; i-- {
					dirs = append(dirs, filepath.Clean(matches[i]))
				}
			}
		}
	}
	return dirs
}

func existingDirs(dirs []string) []string {
	out := make([]string, 0, len(dirs))
	for _, d := range dirs {
		if dirExists(d) {
			out = append(out, d)
		}
	}
	return out
}

// LookupInPATH searches pathEnv for the first executable matching any of names.
func LookupInPATH(pathEnv string, names ...string) string {
	for _, dir := range filepath.SplitList(pathEnv) {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			continue
		}
		for _, name := range names {
			if name == "" {
				continue
			}
			candidate := filepath.Join(dir, name)
			if fileExecutableExists(candidate) {
				return candidate
			}
		}
	}
	return ""
}

// LookupEnvSlice returns the last value for key in an env slice (case-insensitive on Windows).
func LookupEnvSlice(env []string, key string) (string, bool) {
	found := false
	val := ""
	for _, entry := range env {
		k, v, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		if envKeyEqual(k, key) {
			found = true
			val = v
		}
	}
	return val, found
}

func envKeyEqual(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func canonicalEnvKey(key string) string {
	if runtime.GOOS == "windows" {
		return strings.ToUpper(key)
	}
	return key
}

// SubprocessEnvOptions controls how EnrichSubprocessEnv augments a child process environment.
type SubprocessEnvOptions struct {
	PreferredJDKHome string
	ResolvedMaven    ResolvedMaven
	ExtraPATHDirs    []string
	GradleUserHome   string
	LoginEnv         map[string]string // Optional override; defaults to LoginShellEnv() when nil and !DisableLoginEnv
	DisableLoginEnv  bool
}

// EnrichSubprocessEnv merges base process environment, cached login-shell developer vars
// (PATH, JAVA_HOME, MAVEN_HOME, M2_HOME, MVND_HOME, GRADLE_HOME, etc.), resolved tool homes,
// and user-configured Run Configuration overrides (which always take highest precedence).
func EnrichSubprocessEnv(base, configured []string, opts SubprocessEnvOptions) []string {
	type envPair struct {
		key   string
		value string
	}
	entries := make(map[string]envPair, len(base)+len(configured)+8)
	set := func(key, value string) {
		if key == "" {
			return
		}
		ck := canonicalEnvKey(key)
		if existing, ok := entries[ck]; ok {
			entries[ck] = envPair{key: existing.key, value: value}
		} else {
			entries[ck] = envPair{key: key, value: value}
		}
	}
	get := func(key string) (string, bool) {
		p, ok := entries[canonicalEnvKey(key)]
		return p.value, ok
	}

	for _, entry := range base {
		if k, v, ok := strings.Cut(entry, "="); ok && k != "" {
			set(k, v)
		}
	}

	configuredKeys := make(map[string]bool, len(configured))
	for _, entry := range configured {
		if k, v, ok := strings.Cut(entry, "="); ok && k != "" {
			set(k, v)
			configuredKeys[canonicalEnvKey(k)] = true
		}
	}
	isConfigured := func(key string) bool {
		return configuredKeys[canonicalEnvKey(key)]
	}

	loginEnv := opts.LoginEnv
	if loginEnv == nil && !opts.DisableLoginEnv {
		loginEnv = LoginShellEnv()
	}

	// Copy useful non-PATH developer variables from login shell only when missing in base/configured.
	for _, key := range []string{"MVND_HOME", "GRADLE_HOME", "GRADLE_USER_HOME", "SDKMAN_DIR", "MISE_DATA_DIR", "ASDF_DATA_DIR"} {
		if isConfigured(key) {
			continue
		}
		if cur, _ := get(key); strings.TrimSpace(cur) != "" {
			continue
		}
		if v := strings.TrimSpace(loginEnv[key]); v != "" {
			set(key, v)
		}
	}

	// Resolve effective JAVA_HOME without overriding explicit user Run Config env.
	if !isConfigured("JAVA_HOME") {
		if javaHome := resolveEffectiveJavaHomeWithEnv(opts.PreferredJDKHome, configured, base, loginEnv); javaHome != "" {
			set("JAVA_HOME", javaHome)
		}
	}

	// Enrich MAVEN_HOME / M2_HOME without overriding user Run Config env and without propagating stale paths.
	if !isConfigured("MAVEN_HOME") {
		curMavenHome, _ := get("MAVEN_HOME")
		curMavenHome = strings.TrimSpace(curMavenHome)
		if opts.ResolvedMaven.Home != "" && (curMavenHome == "" || !dirExists(curMavenHome)) {
			set("MAVEN_HOME", opts.ResolvedMaven.Home)
		} else if curMavenHome == "" {
			if candidate := strings.TrimSpace(loginEnv["MAVEN_HOME"]); candidate != "" && dirExists(candidate) {
				set("MAVEN_HOME", candidate)
			}
		}
	}
	if !isConfigured("M2_HOME") {
		curM2Home, _ := get("M2_HOME")
		if strings.TrimSpace(curM2Home) == "" {
			if candidate := strings.TrimSpace(loginEnv["M2_HOME"]); candidate != "" && dirExists(candidate) {
				set("M2_HOME", candidate)
			}
		}
	}

	if opts.GradleUserHome != "" && !isConfigured("GRADLE_USER_HOME") {
		set("GRADLE_USER_HOME", opts.GradleUserHome)
	}

	// Build effective PATH.
	pathKey := "PATH"
	if existing, ok := entries[canonicalEnvKey("PATH")]; ok {
		pathKey = existing.key
	}
	curPATH, _ := get("PATH")
	var pathParts []string
	if javaHome, _ := get("JAVA_HOME"); strings.TrimSpace(javaHome) != "" {
		pathParts = append(pathParts, filepath.Join(strings.TrimSpace(javaHome), "bin"))
	}
	if opts.ResolvedMaven.Executable != "" && filepath.IsAbs(opts.ResolvedMaven.Executable) {
		pathParts = append(pathParts, filepath.Dir(opts.ResolvedMaven.Executable))
	}
	for _, dir := range opts.ExtraPATHDirs {
		if d := strings.TrimSpace(dir); d != "" {
			pathParts = append(pathParts, d)
		}
	}
	if isConfigured("PATH") {
		// Respect explicit user PATH override while still keeping JAVA_HOME/bin prepended.
		pathParts = append(pathParts, curPATH)
	} else {
		pathParts = append(pathParts, curPATH)
		if loginPath := strings.TrimSpace(loginEnv["PATH"]); loginPath != "" {
			pathParts = append(pathParts, loginPath)
		}
		userHome, _ := os.UserHomeDir()
		pathParts = append(pathParts, existingDirs(WellKnownToolDirs(runtime.GOOS, userHome))...)
	}
	if merged := MergePATH(pathParts...); merged != "" {
		set(pathKey, merged)
	}

	keys := make([]string, 0, len(entries))
	for ck := range entries {
		keys = append(keys, ck)
	}
	slices.Sort(keys)
	result := make([]string, 0, len(entries))
	for _, ck := range keys {
		p := entries[ck]
		result = append(result, p.key+"="+p.value)
	}
	return result
}
