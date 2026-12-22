package workspace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

type cachedJavaMajorEntry struct {
	modTime time.Time
	size    int64
	major   int
}

var (
	javaMajorCacheMu sync.RWMutex
	javaMajorCache   = make(map[string]cachedJavaMajorEntry)
)

// ProjectJDKResolution describes a resolved project JDK along with target-version match status.
type ProjectJDKResolution struct {
	SDK         JavaSDK
	TargetMajor int
	ExactMatch  bool
	Warning     string
}

// ProjectJavaTarget summarizes the Java major version declared by a project's build files
// and/or .idea/misc.xml metadata.
type ProjectJavaTarget struct {
	TargetMajor      int
	PreferredJDKName string
	Source           string
}

// JavaSDK describes a validated JDK installation discovered on the host or configured by the user.
type JavaSDK struct {
	Name            string
	Home            string
	Version         string
	Major           int
	Vendor          string
	Source          string
	JavaExecutable  string
	JavacExecutable string
}

// JavaSDKDiscoveryOptions configures the locations scanned by DiscoverJavaSDKs.
// Empty fields fall back to standard host defaults unless UseExplicitOnly is true.
type JavaSDKDiscoveryOptions struct {
	JavaHome         string
	PathEnv          string
	MacJVMsDir       string
	PlatformJVMsDirs []string
	SDKManDir        string
	MiseDir          string
	AsdfDir          string
	ExtraHomes       []string
	UseExplicitOnly  bool
}

// JavaLanguageServerHook holds the resolved JDK and workspace metadata that a
// future Java language-server (jdtls) adapter can consume once internal/lsp lands.
type JavaLanguageServerHook struct {
	JDK         JavaSDK
	ProjectRoot string
	BuildSystem string
}

func defaultPlatformJVMsDirs(goos, userHome string, getenv func(string) string) []string {
	var dirs []string
	add := func(dir string) {
		dir = strings.TrimSpace(dir)
		if dir != "" && !slices.Contains(dirs, dir) {
			dirs = append(dirs, dir)
		}
	}
	switch goos {
	case "linux":
		add("/usr/lib/jvm")
		add("/usr/lib64/jvm")
		add("/usr/java")
		add("/opt/java")
		add("/opt/jdk")
	case "windows":
		vendors := []string{
			"Java",
			"Eclipse Adoptium",
			"AdoptOpenJDK",
			"Amazon Corretto",
			"Zulu",
			"Microsoft",
			"BellSoft",
			"Semeru",
			"SapMachine",
			"GraalVM",
			"OpenJDK",
		}
		var bases []string
		pf := strings.TrimSpace(getenv("ProgramFiles"))
		if pf == "" {
			pf = `C:\Program Files`
		}
		bases = append(bases, pf)
		if pf86 := strings.TrimSpace(getenv("ProgramFiles(x86)")); pf86 != "" && !strings.EqualFold(pf86, pf) {
			bases = append(bases, pf86)
		}
		if localAppData := strings.TrimSpace(getenv("LOCALAPPDATA")); localAppData != "" {
			bases = append(bases, localAppData+`\Programs`)
		}
		for _, base := range bases {
			base = strings.TrimRight(base, `\/`)
			for _, vendor := range vendors {
				add(base + `\` + vendor)
			}
		}
	}
	if userHome != "" {
		if goos == "windows" {
			add(strings.TrimRight(userHome, `\/`) + `\.jdks`)
		} else {
			add(filepath.Join(userHome, ".jdks"))
		}
	}
	return dirs
}

// DefaultJavaSDKDiscoveryOptions returns standard host discovery paths.
func DefaultJavaSDKDiscoveryOptions() JavaSDKDiscoveryOptions {
	userHome, _ := os.UserHomeDir()
	javaHome := strings.TrimSpace(os.Getenv("JAVA_HOME"))
	if javaHome == "" {
		if loginEnv := LoginShellEnv(); loginEnv != nil {
			javaHome = strings.TrimSpace(loginEnv["JAVA_HOME"])
		}
	}
	opts := JavaSDKDiscoveryOptions{
		JavaHome:         javaHome,
		PathEnv:          EffectivePATH(os.Getenv("PATH")),
		PlatformJVMsDirs: defaultPlatformJVMsDirs(runtime.GOOS, userHome, os.Getenv),
	}
	if runtime.GOOS == "darwin" {
		opts.MacJVMsDir = "/Library/Java/JavaVirtualMachines"
		for _, pattern := range []string{
			"/opt/homebrew/opt/openjdk*/libexec/openjdk.jdk/Contents/Home",
			"/usr/local/opt/openjdk*/libexec/openjdk.jdk/Contents/Home",
		} {
			if matches, err := filepath.Glob(pattern); err == nil {
				opts.ExtraHomes = append(opts.ExtraHomes, matches...)
			}
		}
	}
	if userHome != "" {
		opts.SDKManDir = filepath.Join(userHome, ".sdkman", "candidates", "java")
		opts.MiseDir = filepath.Join(userHome, ".local", "share", "mise", "installs", "java")
		opts.AsdfDir = filepath.Join(userHome, ".asdf", "installs", "java")
	}
	return opts
}

// DiscoverJavaSDKs scans JAVA_HOME, platform JVM directories, version managers
// (SDKMAN, mise, asdf), PATH, and configured custom homes for valid JDKs.
func DiscoverJavaSDKs(opts JavaSDKDiscoveryOptions) []JavaSDK {
	if !opts.UseExplicitOnly {
		defaults := DefaultJavaSDKDiscoveryOptions()
		if opts.JavaHome == "" {
			opts.JavaHome = defaults.JavaHome
		}
		if opts.PathEnv == "" {
			opts.PathEnv = defaults.PathEnv
		}
		if opts.MacJVMsDir == "" {
			opts.MacJVMsDir = defaults.MacJVMsDir
		}
		if len(opts.PlatformJVMsDirs) == 0 {
			opts.PlatformJVMsDirs = defaults.PlatformJVMsDirs
		}
		if opts.SDKManDir == "" {
			opts.SDKManDir = defaults.SDKManDir
		}
		if opts.MiseDir == "" {
			opts.MiseDir = defaults.MiseDir
		}
		if opts.AsdfDir == "" {
			opts.AsdfDir = defaults.AsdfDir
		}
	}

	type candidate struct {
		home   string
		source string
	}
	var candidates []candidate
	add := func(home, source string) {
		home = strings.TrimSpace(home)
		if home == "" {
			return
		}
		if expanded, err := expandJavaHomePath(home); err == nil {
			home = expanded
		}
		candidates = append(candidates, candidate{home: filepath.Clean(home), source: source})
	}

	for _, extra := range opts.ExtraHomes {
		add(extra, "Custom")
	}
	if opts.JavaHome != "" {
		add(opts.JavaHome, "JAVA_HOME")
	}
	if opts.MacJVMsDir != "" {
		if entries, err := os.ReadDir(opts.MacJVMsDir); err == nil {
			for _, entry := range entries {
				if !entry.IsDir() {
					continue
				}
				home := filepath.Join(opts.MacJVMsDir, entry.Name(), "Contents", "Home")
				add(home, "macOS")
			}
		}
	}
	platformSource := "System"
	switch runtime.GOOS {
	case "linux":
		platformSource = "Linux"
	case "windows":
		platformSource = "Windows"
	case "darwin":
		platformSource = "macOS"
	}
	for _, jvmDir := range opts.PlatformJVMsDirs {
		if strings.TrimSpace(jvmDir) == "" {
			continue
		}
		entries, err := os.ReadDir(jvmDir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			full := filepath.Join(jvmDir, entry.Name())
			info, statErr := os.Stat(full)
			if statErr != nil || !info.IsDir() {
				continue
			}
			if contentsHome := filepath.Join(full, "Contents", "Home"); dirExists(contentsHome) {
				add(contentsHome, platformSource)
			} else {
				add(full, platformSource)
			}
		}
	}
	for _, root := range []struct {
		dir    string
		source string
	}{
		{opts.SDKManDir, "SDKMAN"},
		{opts.MiseDir, "mise"},
		{opts.AsdfDir, "asdf"},
	} {
		if root.dir == "" {
			continue
		}
		entries, err := os.ReadDir(root.dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.Name() == "current" {
				continue
			}
			full := filepath.Join(root.dir, entry.Name())
			if info, statErr := os.Stat(full); statErr == nil && info.IsDir() {
				// Some macOS tarballs unpack into Contents/Home under version managers.
				if contentsHome := filepath.Join(full, "Contents", "Home"); dirExists(contentsHome) {
					add(contentsHome, root.source)
				} else {
					add(full, root.source)
				}
			}
		}
	}
	if opts.PathEnv != "" {
		javaName := javaBinaryName("java")
		javacName := javaBinaryName("javac")
		for _, dir := range filepath.SplitList(opts.PathEnv) {
			if strings.TrimSpace(dir) == "" {
				continue
			}
			for _, bin := range []string{javacName, javaName} {
				binPath := filepath.Join(dir, bin)
				info, err := os.Stat(binPath)
				if err != nil || info.IsDir() {
					continue
				}
				resolved := binPath
				if realPath, err := filepath.EvalSymlinks(binPath); err == nil {
					resolved = realPath
				}
				if filepath.Base(filepath.Dir(resolved)) == "bin" {
					add(filepath.Dir(filepath.Dir(resolved)), "PATH")
				}
			}
		}
	}

	seen := make(map[string]bool, len(candidates))
	sdks := make([]JavaSDK, 0, len(candidates))
	for _, cand := range candidates {
		canonical := cand.home
		if realPath, err := filepath.EvalSymlinks(cand.home); err == nil {
			canonical = realPath
		}
		if seen[canonical] {
			continue
		}
		sdk, err := ValidateJavaSDK(cand.home)
		if err != nil {
			continue
		}
		seen[canonical] = true
		sdk.Source = cand.source
		sdks = append(sdks, sdk)
	}

	slices.SortFunc(sdks, func(a, b JavaSDK) int {
		if a.Major != b.Major {
			if a.Major > b.Major {
				return -1
			}
			return 1
		}
		if c := strings.Compare(a.Version, b.Version); c != 0 {
			return -c
		}
		if c := strings.Compare(a.Name, b.Name); c != 0 {
			return c
		}
		return strings.Compare(a.Home, b.Home)
	})
	return sdks
}

// ValidateJavaSDK validates that home contains usable java and javac executables
// and parses version/vendor metadata from the release file or `java -version`.
func ValidateJavaSDK(home string) (JavaSDK, error) {
	home = strings.TrimSpace(home)
	if home == "" || strings.ContainsRune(home, 0) {
		return JavaSDK{}, fs.ErrInvalid
	}
	expanded, err := expandJavaHomePath(home)
	if err != nil {
		return JavaSDK{}, err
	}
	home = filepath.Clean(expanded)
	info, err := os.Stat(home)
	if err != nil {
		return JavaSDK{}, err
	}
	if !info.IsDir() {
		return JavaSDK{}, fmt.Errorf("JDK home is not a directory: %s", home)
	}
	// Support macOS bundle root passed directly (e.g. /Library/Java/JavaVirtualMachines/jdk.jdk).
	if contentsHome := filepath.Join(home, "Contents", "Home"); !fileExecutableExists(filepath.Join(home, "bin", javaBinaryName("java"))) && dirExists(contentsHome) {
		home = contentsHome
	}

	javaBin := filepath.Join(home, "bin", javaBinaryName("java"))
	javacBin := filepath.Join(home, "bin", javaBinaryName("javac"))
	if !fileExecutableExists(javaBin) {
		return JavaSDK{}, fmt.Errorf("java executable not found in %s", filepath.Join(home, "bin"))
	}
	if !fileExecutableExists(javacBin) {
		return JavaSDK{}, fmt.Errorf("javac executable not found in %s", filepath.Join(home, "bin"))
	}

	version, vendor := readJavaReleaseFile(filepath.Join(home, "release"))
	if version == "" {
		probedVersion, probedVendor := probeJavaVersion(javaBin)
		if probedVersion != "" {
			version = probedVersion
		}
		if vendor == "" && probedVendor != "" {
			vendor = probedVendor
		}
	}
	major := parseJavaMajorVersion(version)
	name := formatJavaSDKName(vendor, version, major, home)
	return JavaSDK{
		Name:            name,
		Home:            home,
		Version:         version,
		Major:           major,
		Vendor:          vendor,
		JavaExecutable:  javaBin,
		JavacExecutable: javacBin,
	}, nil
}

// ResolveEffectiveJavaHome returns the best JAVA_HOME directory for spawning Java/Maven/Gradle tools
// without overriding explicit user Run Configuration environment entries.
func ResolveEffectiveJavaHome(preferred string, configured, base []string) string {
	return resolveEffectiveJavaHomeWithEnv(preferred, configured, base, LoginShellEnv())
}

func resolveEffectiveJavaHomeWithEnv(preferred string, configured, base []string, loginEnv map[string]string) string {
	if val, ok := LookupEnvSlice(configured, "JAVA_HOME"); ok && strings.TrimSpace(val) != "" {
		return strings.TrimSpace(val)
	}
	if home := strings.TrimSpace(preferred); home != "" {
		if expanded, err := expandJavaHomePath(home); err == nil {
			clean := filepath.Clean(expanded)
			if contentsHome := filepath.Join(clean, "Contents", "Home"); !fileExecutableExists(filepath.Join(clean, "bin", javaBinaryName("java"))) && dirExists(contentsHome) {
				return contentsHome
			}
			return clean
		}
		return home
	}
	if val, ok := LookupEnvSlice(base, "JAVA_HOME"); ok && strings.TrimSpace(val) != "" {
		home := strings.TrimSpace(val)
		if expanded, err := expandJavaHomePath(home); err == nil {
			clean := filepath.Clean(expanded)
			if dirExists(clean) {
				if contentsHome := filepath.Join(clean, "Contents", "Home"); !fileExecutableExists(filepath.Join(clean, "bin", javaBinaryName("java"))) && dirExists(contentsHome) {
					return contentsHome
				}
				return clean
			}
		}
	}
	if loginEnv != nil {
		if home := strings.TrimSpace(loginEnv["JAVA_HOME"]); home != "" {
			if expanded, err := expandJavaHomePath(home); err == nil {
				clean := filepath.Clean(expanded)
				if contentsHome := filepath.Join(clean, "Contents", "Home"); !fileExecutableExists(filepath.Join(clean, "bin", javaBinaryName("java"))) && dirExists(contentsHome) {
					clean = contentsHome
				}
				if fileExecutableExists(filepath.Join(clean, "bin", javaBinaryName("java"))) {
					return clean
				}
			}
		}
	}
	if sdks := DiscoverJavaSDKs(DefaultJavaSDKDiscoveryOptions()); len(sdks) > 0 {
		return sdks[0].Home
	}
	return ""
}

// JavaToolExecutable resolves java or javac from jdkHome, JAVA_HOME (process or login shell),
// merged effective PATH, or auto-discovered JDKs.
func JavaToolExecutable(jdkHome, tool string) (string, error) {
	binName := javaBinaryName(tool)
	checkHome := func(home string) (string, error) {
		expanded, err := expandJavaHomePath(home)
		if err != nil {
			return "", err
		}
		home = filepath.Clean(expanded)
		if contentsHome := filepath.Join(home, "Contents", "Home"); !fileExecutableExists(filepath.Join(home, "bin", binName)) && dirExists(contentsHome) {
			home = contentsHome
		}
		candidate := filepath.Join(home, "bin", binName)
		if fileExecutableExists(candidate) {
			return candidate, nil
		}
		return "", fmt.Errorf("%s not found in JDK %s", binName, home)
	}
	if home := strings.TrimSpace(jdkHome); home != "" {
		return checkHome(home)
	}
	if envHome := strings.TrimSpace(os.Getenv("JAVA_HOME")); envHome != "" {
		if candidate, err := checkHome(envHome); err == nil {
			return candidate, nil
		}
	}
	if loginEnv := LoginShellEnv(); loginEnv != nil {
		if envHome := strings.TrimSpace(loginEnv["JAVA_HOME"]); envHome != "" {
			if candidate, err := checkHome(envHome); err == nil {
				return candidate, nil
			}
		}
	}
	// Search effective PATH, deprioritizing macOS /usr/bin/<tool> stub when a real JDK is available.
	var macStub string
	for _, dir := range filepath.SplitList(EffectivePATH(os.Getenv("PATH"))) {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			continue
		}
		candidate := filepath.Join(dir, binName)
		if !fileExecutableExists(candidate) {
			continue
		}
		if runtime.GOOS == "darwin" && filepath.Clean(dir) == "/usr/bin" {
			if macStub == "" {
				macStub = candidate
			}
			continue
		}
		return candidate, nil
	}
	if sdks := DiscoverJavaSDKs(DefaultJavaSDKDiscoveryOptions()); len(sdks) > 0 {
		candidate := filepath.Join(sdks[0].Home, "bin", binName)
		if fileExecutableExists(candidate) {
			return candidate, nil
		}
	}
	if macStub != "" {
		return macStub, nil
	}
	found, err := exec.LookPath(binName)
	if err != nil {
		return "", fmt.Errorf("%s not found on PATH: %w", binName, err)
	}
	return found, nil
}

func javaBinaryName(tool string) string {
	if runtime.GOOS == "windows" {
		return tool + ".exe"
	}
	return tool
}

func expandJavaHomePath(path string) (string, error) {
	if path == "~" || strings.HasPrefix(path, "~/") || strings.HasPrefix(path, "~\\") {
		userHome, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(userHome, strings.TrimLeft(path[1:], "/\\")), nil
	}
	return path, nil
}

func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func fileExecutableExists(path string) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	if runtime.GOOS == "windows" {
		return true
	}
	return info.Mode()&0111 != 0
}

func readJavaReleaseFile(path string) (version, vendor string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", ""
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		line = strings.TrimSpace(line)
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		value = strings.Trim(strings.TrimSpace(value), `"`)
		switch key {
		case "JAVA_VERSION":
			version = value
		case "IMPLEMENTOR":
			vendor = value
		}
	}
	return version, vendor
}

var javaVersionQuotePattern = regexp.MustCompile(`version\s+"([^"]+)"`)

func probeJavaVersion(javaBin string) (version, vendor string) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, javaBin, "-version")
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil && out.Len() == 0 {
		return "", ""
	}
	return ParseJavaVersionOutput(out.String())
}

// ParseJavaVersionOutput extracts the version string and vendor from `java -version` output.
func ParseJavaVersionOutput(output string) (version, vendor string) {
	lines := strings.Split(strings.ReplaceAll(output, "\r\n", "\n"), "\n")
	var fallbackVendor string
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if version == "" {
			if match := javaVersionQuotePattern.FindStringSubmatch(line); match != nil {
				version = match[1]
			}
		}
		if vendor == "" {
			lower := strings.ToLower(line)
			switch {
			case strings.Contains(lower, "temurin") || strings.Contains(lower, "adoptium"):
				vendor = "Eclipse Adoptium"
			case strings.Contains(lower, "corretto"):
				vendor = "Amazon Corretto"
			case strings.Contains(lower, "zulu"):
				vendor = "Azul Zulu"
			case strings.Contains(lower, "graalvm"):
				vendor = "GraalVM"
			case strings.Contains(lower, "oracle"):
				vendor = "Oracle"
			case strings.Contains(lower, "openjdk") && fallbackVendor == "":
				fallbackVendor = "OpenJDK"
			}
		}
	}
	if vendor == "" {
		vendor = fallbackVendor
	}
	return version, vendor
}

func parseJavaMajorVersion(version string) int {
	version = strings.TrimSpace(version)
	if version == "" {
		return 0
	}
	parts := strings.FieldsFunc(version, func(r rune) bool {
		return r == '.' || r == '_' || r == '-' || r == '+'
	})
	if len(parts) == 0 {
		return 0
	}
	first, err := strconv.Atoi(parts[0])
	if err != nil {
		return 0
	}
	if first == 1 && len(parts) > 1 {
		if second, err := strconv.Atoi(parts[1]); err == nil {
			return second
		}
	}
	return first
}

func formatJavaSDKName(vendor, version string, major int, home string) string {
	shortVendor := vendor
	switch {
	case strings.Contains(strings.ToLower(vendor), "adoptium") || strings.Contains(strings.ToLower(vendor), "temurin"):
		shortVendor = "Temurin"
	case strings.Contains(strings.ToLower(vendor), "corretto"):
		shortVendor = "Corretto"
	case strings.Contains(strings.ToLower(vendor), "zulu"):
		shortVendor = "Zulu"
	case strings.Contains(strings.ToLower(vendor), "oracle"):
		shortVendor = "Oracle JDK"
	case shortVendor == "" || strings.EqualFold(shortVendor, "N/A"):
		shortVendor = "JDK"
	}
	if version != "" {
		return shortVendor + " " + version
	}
	if major > 0 {
		return fmt.Sprintf("%s %d", shortVendor, major)
	}
	base := filepath.Base(home)
	if base != "" && base != "." {
		return base
	}
	return "JDK"
}

func isMacOSJavaShim(goos, resolved string) bool {
	return goos == "darwin" && filepath.Clean(resolved) == "/usr/bin/java"
}

// DetectJavaMajorVersion returns the major version (e.g. 8, 11, 17, 21) for a java executable
// path, caching successful (major > 0) results per canonical executable path and file metadata.
func DetectJavaMajorVersion(javaBin string) int {
	javaBin = strings.TrimSpace(javaBin)
	if javaBin == "" {
		return 0
	}
	resolved := javaBin
	if !filepath.IsAbs(resolved) {
		if looked, err := exec.LookPath(resolved); err == nil {
			resolved = looked
		}
	}
	if realPath, err := filepath.EvalSymlinks(resolved); err == nil {
		resolved = realPath
	}
	resolved = filepath.Clean(resolved)
	if isMacOSJavaShim(runtime.GOOS, resolved) {
		return 0
	}
	info, err := os.Stat(resolved)
	if err != nil || info.IsDir() {
		return 0
	}

	javaMajorCacheMu.RLock()
	if cached, ok := javaMajorCache[resolved]; ok && cached.modTime.Equal(info.ModTime()) && cached.size == info.Size() {
		javaMajorCacheMu.RUnlock()
		return cached.major
	}
	javaMajorCacheMu.RUnlock()

	major := 0
	if filepath.Base(filepath.Dir(resolved)) == "bin" {
		home := filepath.Dir(filepath.Dir(resolved))
		if version, _ := readJavaReleaseFile(filepath.Join(home, "release")); version != "" {
			major = parseJavaMajorVersion(version)
		}
	}
	if major == 0 {
		if version, _ := probeJavaVersion(resolved); version != "" {
			major = parseJavaMajorVersion(version)
		}
	}

	if major > 0 {
		javaMajorCacheMu.Lock()
		javaMajorCache[resolved] = cachedJavaMajorEntry{
			modTime: info.ModTime(),
			size:    info.Size(),
			major:   major,
		}
		javaMajorCacheMu.Unlock()
	}
	return major
}

// ResolveProjectJDK returns the validated JDK from configuredHome if provided,
// or the highest-version discovered JDK when configuredHome is empty.
func ResolveProjectJDK(configuredHome string, opts JavaSDKDiscoveryOptions) (JavaSDK, error) {
	if strings.TrimSpace(configuredHome) != "" {
		return ValidateJavaSDK(configuredHome)
	}
	sdks := DiscoverJavaSDKs(opts)
	if len(sdks) == 0 {
		return JavaSDK{}, errors.New("no valid Java SDK found")
	}
	return sdks[0], nil
}

// ResolveProjectJDKForTarget resolves the best JDK for a project targeting targetMajor:
//  1. Explicit configuredHome always takes precedence.
//  2. When targetMajor > 0, prefers an installed JDK with the exact same major version
//     (matching preferredName tokens such as "corretto" when multiple candidates share the major)
//     rather than letting a newer shell JAVA_HOME override it.
//  3. When targetMajor > 0 and no matching JDK is installed, falls back cleanly and populates
//     Warning with an actionable diagnostic message.
func ResolveProjectJDKForTarget(configuredHome string, targetMajor int, preferredName string, opts JavaSDKDiscoveryOptions) (ProjectJDKResolution, error) {
	if strings.TrimSpace(configuredHome) != "" {
		sdk, err := ValidateJavaSDK(configuredHome)
		if err != nil {
			return ProjectJDKResolution{}, err
		}
		return ProjectJDKResolution{
			SDK:         sdk,
			TargetMajor: targetMajor,
			ExactMatch:  targetMajor <= 0 || sdk.Major == targetMajor,
		}, nil
	}

	sdks := DiscoverJavaSDKs(opts)
	if len(sdks) == 0 {
		return ProjectJDKResolution{}, errors.New("no valid Java SDK found")
	}

	if targetMajor > 0 {
		var matches []JavaSDK
		for _, sdk := range sdks {
			if sdk.Major == targetMajor {
				matches = append(matches, sdk)
			}
		}
		if len(matches) > 0 {
			chosen := pickPreferredJavaSDK(matches, preferredName)
			return ProjectJDKResolution{
				SDK:         chosen,
				TargetMajor: targetMajor,
				ExactMatch:  true,
			}, nil
		}
		fallback := pickFallbackJavaSDK(sdks)
		warn := fmt.Sprintf(
			"Project targets Java %d, but no JDK %d installation was found; falling back to %s (%s). Install JDK %d or configure a project JDK in Settings > Languages & Frameworks > Java.",
			targetMajor, targetMajor, fallback.Name, fallback.Home, targetMajor,
		)
		return ProjectJDKResolution{
			SDK:         fallback,
			TargetMajor: targetMajor,
			ExactMatch:  false,
			Warning:     warn,
		}, nil
	}

	chosen := pickFallbackJavaSDK(sdks)
	return ProjectJDKResolution{
		SDK:        chosen,
		ExactMatch: true,
	}, nil
}

func pickPreferredJavaSDK(matches []JavaSDK, preferredName string) JavaSDK {
	if len(matches) == 1 {
		return matches[0]
	}
	if pref := strings.ToLower(strings.TrimSpace(preferredName)); pref != "" {
		bestIdx := -1
		bestScore := 0
		tokens := strings.FieldsFunc(pref, func(r rune) bool {
			return r == '-' || r == '_' || r == ' ' || r == '.'
		})
		for i, sdk := range matches {
			score := 0
			haystack := strings.ToLower(sdk.Name + " " + sdk.Vendor + " " + filepath.Base(sdk.Home))
			for _, tok := range tokens {
				if len(tok) < 2 || (tok[0] >= '0' && tok[0] <= '9') {
					continue
				}
				if strings.Contains(haystack, tok) {
					score += 2
				}
			}
			if score > bestScore {
				bestScore = score
				bestIdx = i
			}
		}
		if bestIdx >= 0 {
			return matches[bestIdx]
		}
	}
	for _, sdk := range matches {
		if sdk.Source == "JAVA_HOME" {
			return sdk
		}
	}
	return matches[0]
}

func pickFallbackJavaSDK(sdks []JavaSDK) JavaSDK {
	for _, sdk := range sdks {
		if sdk.Source == "JAVA_HOME" {
			return sdk
		}
	}
	return sdks[0]
}

// DetectProjectJavaTarget inspects pom.xml, build.gradle(.kts), and .idea/misc.xml read-only
// to determine the project's declared Java target major version and optional preferred JDK name.
func (f *Folder) DetectProjectJavaTarget(localRepo string) ProjectJavaTarget {
	if f == nil || f.Path == "" {
		return ProjectJavaTarget{}
	}
	var target ProjectJavaTarget
	if f.HasMavenProject() {
		settings := MavenExecutionSettings{LocalRepository: localRepo}
		actCtx := DefaultMavenProfileActivationContext(f.Path, "", "")
		if model, err := f.InspectMavenProjectWithOptions(actCtx, settings); err == nil && model != nil && model.TargetJavaMajor > 0 {
			target.TargetMajor = model.TargetJavaMajor
			target.Source = "pom.xml"
		}
	}
	if target.TargetMajor == 0 && f.HasGradleProject() {
		if model, err := f.InspectGradleProject(); err == nil && model != nil && model.TargetJavaMajor > 0 {
			target.TargetMajor = model.TargetJavaMajor
			target.Source = "build.gradle"
		}
	}
	if idea, ok := ReadIdeaProjectDefaults(f.Path); ok {
		target.PreferredJDKName = idea.JDKName
		if target.TargetMajor == 0 && idea.TargetJavaMajor > 0 {
			target.TargetMajor = idea.TargetJavaMajor
			target.Source = ".idea/misc.xml"
		}
	}
	return target
}

// ResolveProjectJDKForTarget resolves the best JDK for this folder by combining configuredHome,
// build-file/IDEA Java target detection, and host JDK discovery.
func (f *Folder) ResolveProjectJDKForTarget(configuredHome, localRepo string) (ProjectJDKResolution, error) {
	return f.ResolveProjectJDKForTargetWithOptions(configuredHome, localRepo, JavaSDKDiscoveryOptions{})
}

// ResolveProjectJDKForTargetWithOptions resolves the best JDK for this folder using custom discovery options.
func (f *Folder) ResolveProjectJDKForTargetWithOptions(configuredHome, localRepo string, opts JavaSDKDiscoveryOptions) (ProjectJDKResolution, error) {
	target := f.DetectProjectJavaTarget(localRepo)
	return ResolveProjectJDKForTarget(configuredHome, target.TargetMajor, target.PreferredJDKName, opts)
}
