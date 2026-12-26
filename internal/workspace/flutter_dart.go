package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/nativeidea-dev/nativeidea/internal/toolpath"
)

// FlutterDartSettings stores Flutter SDK, Dart SDK, Analysis Server, and Pub preferences.
type FlutterDartSettings struct {
	EnableDartSupport     bool   `json:"enableDartSupport"`
	FlutterSDKPath        string `json:"flutterSDKPath"`
	DartSDKPath           string `json:"dartSDKPath"`
	AnalysisServerEnabled bool   `json:"analysisServerEnabled"`
	AnalysisServerArgs    string `json:"analysisServerArgs"`
	PubGetOnPubspecChange bool   `json:"pubGetOnPubspecChange"`
	PubOffline            bool   `json:"pubOffline"`
}

// FlutterSDKCandidate describes a discovered Flutter SDK directory on disk.
type FlutterSDKCandidate struct {
	Path        string
	Source      string
	DartSDKPath string
}

// DartSDKCandidate describes a discovered Dart SDK directory on disk.
type DartSDKCandidate struct {
	Path   string
	Source string
}

// FlutterDartProjectHints holds non-executing metadata read from pubspec.yaml and FVM config files.
type FlutterDartProjectHints struct {
	HasPubspec        bool
	PackageName       string
	SDKConstraint     string
	FlutterConstraint string
	UsesFlutter       bool
	FVMVersion        string
}

// FlutterDartSDKInfo reports validated Flutter and Dart SDK metadata.
type FlutterDartSDKInfo struct {
	FlutterSDKPath string
	FlutterVersion string
	FlutterChannel string
	DartSDKPath    string
	DartVersion    string
	RawOutput      string
}

func DefaultFlutterDartSettings() FlutterDartSettings {
	return FlutterDartSettings{
		EnableDartSupport:     true,
		AnalysisServerEnabled: true,
	}
}

func NormalizeFlutterDartSettings(s FlutterDartSettings) FlutterDartSettings {
	s.FlutterSDKPath = strings.TrimSpace(s.FlutterSDKPath)
	s.DartSDKPath = strings.TrimSpace(s.DartSDKPath)
	s.AnalysisServerArgs = strings.TrimSpace(s.AnalysisServerArgs)
	return s
}

func flutterBinaryName() string {
	if runtime.GOOS == "windows" {
		return "flutter.bat"
	}
	return "flutter"
}

func dartBinaryName() string {
	if runtime.GOOS == "windows" {
		return "dart.exe"
	}
	return "dart"
}

func flutterExecutableInSDK(sdkPath string) string {
	if sdkPath == "" {
		return ""
	}
	p := filepath.Join(sdkPath, "bin", flutterBinaryName())
	if isExecutableFile(p) {
		return p
	}
	if runtime.GOOS == "windows" {
		alt := filepath.Join(sdkPath, "bin", "flutter")
		if isExecutableFile(alt) {
			return alt
		}
	}
	return ""
}

func dartExecutableInSDK(sdkPath string) string {
	if sdkPath == "" {
		return ""
	}
	p := filepath.Join(sdkPath, "bin", dartBinaryName())
	if isExecutableFile(p) {
		return p
	}
	return ""
}

func embeddedDartSDKInFlutter(flutterSDK string) string {
	if flutterSDK == "" {
		return ""
	}
	embedded := filepath.Join(flutterSDK, "bin", "cache", "dart-sdk")
	if dartExecutableInSDK(embedded) != "" {
		return embedded
	}
	return ""
}

// DiscoverFlutterSDKs locates Flutter SDK directories from custom path, project FVM link,
// FLUTTER_ROOT, PATH, FVM cache, asdf, mise, and Homebrew without executing any binaries.
func DiscoverFlutterSDKs(projectRoot, customPath string) []FlutterSDKCandidate {
	var candidates []FlutterSDKCandidate
	seen := make(map[string]struct{})
	add := func(sdkPath, source string) {
		sdkPath = expandUserPath(strings.TrimSpace(sdkPath))
		if sdkPath == "" || toolpath.IsThirdPartyIDEToolPath(sdkPath, "") {
			return
		}
		if flutterExecutableInSDK(sdkPath) == "" {
			return
		}
		key := canonicalPathKey(sdkPath)
		if _, exists := seen[key]; exists {
			return
		}
		seen[key] = struct{}{}
		cleaned := filepath.Clean(sdkPath)
		candidates = append(candidates, FlutterSDKCandidate{
			Path:        cleaned,
			Source:      source,
			DartSDKPath: embeddedDartSDKInFlutter(cleaned),
		})
	}

	if custom := strings.TrimSpace(customPath); custom != "" {
		p := expandUserPath(custom)
		if !filepath.IsAbs(p) && projectRoot != "" {
			p = filepath.Join(projectRoot, p)
		}
		add(p, "custom")
	}
	if projectRoot != "" {
		add(filepath.Join(projectRoot, ".fvm", "flutter_sdk"), "fvm")
	}
	if root := os.Getenv("FLUTTER_ROOT"); root != "" {
		add(root, "env")
	}
	if bin, err := toolpath.LookPathIsolated("flutter", ""); err == nil {
		resolved := canonicalPathKey(bin)
		if filepath.Base(filepath.Dir(resolved)) == "bin" {
			add(filepath.Dir(filepath.Dir(resolved)), "path")
		} else if filepath.Base(filepath.Dir(bin)) == "bin" {
			add(filepath.Dir(filepath.Dir(bin)), "path")
		}
	}
	// fvm
	fvmCache := os.Getenv("FVM_CACHE_PATH")
	if fvmCache == "" {
		fvmCache = expandUserPath("~/fvm/versions")
	}
	if fvmCache != "" {
		for _, match := range globSortedDesc(filepath.Join(fvmCache, "*")) {
			add(match, "fvm")
		}
	}
	// asdf
	asdfRoot := os.Getenv("ASDF_DATA_DIR")
	if asdfRoot == "" {
		asdfRoot = expandUserPath("~/.asdf")
	}
	if asdfRoot != "" {
		for _, match := range globSortedDesc(filepath.Join(asdfRoot, "installs", "flutter", "*")) {
			add(match, "asdf")
		}
	}
	// mise
	miseRoot := os.Getenv("MISE_DATA_DIR")
	if miseRoot == "" {
		miseRoot = expandUserPath("~/.local/share/mise")
	}
	if miseRoot != "" {
		for _, match := range globSortedDesc(filepath.Join(miseRoot, "installs", "flutter", "*")) {
			add(match, "mise")
		}
	}
	// Homebrew
	for _, dir := range []string{"/opt/homebrew/share/flutter", "/usr/local/share/flutter"} {
		add(dir, "homebrew")
	}
	return candidates
}

// DiscoverDartSDKs locates Dart SDK directories from custom path, embedded Flutter SDK,
// DART_SDK, PATH, Homebrew, asdf, and mise without executing any binaries.
func DiscoverDartSDKs(projectRoot, flutterSDKPath, customPath string) []DartSDKCandidate {
	var candidates []DartSDKCandidate
	seen := make(map[string]struct{})
	add := func(sdkPath, source string) {
		sdkPath = expandUserPath(strings.TrimSpace(sdkPath))
		if sdkPath == "" || toolpath.IsThirdPartyIDEToolPath(sdkPath, "") {
			return
		}
		if dartExecutableInSDK(sdkPath) == "" {
			return
		}
		key := canonicalPathKey(sdkPath)
		if _, exists := seen[key]; exists {
			return
		}
		seen[key] = struct{}{}
		candidates = append(candidates, DartSDKCandidate{Path: filepath.Clean(sdkPath), Source: source})
	}

	if custom := strings.TrimSpace(customPath); custom != "" {
		p := expandUserPath(custom)
		if !filepath.IsAbs(p) && projectRoot != "" {
			p = filepath.Join(projectRoot, p)
		}
		add(p, "custom")
	}
	if flutterSDKPath != "" {
		p := expandUserPath(flutterSDKPath)
		if !filepath.IsAbs(p) && projectRoot != "" {
			p = filepath.Join(projectRoot, p)
		}
		add(filepath.Join(p, "bin", "cache", "dart-sdk"), "flutter")
	}
	for _, flutter := range DiscoverFlutterSDKs(projectRoot, "") {
		if flutter.DartSDKPath != "" {
			add(flutter.DartSDKPath, "flutter")
		}
	}
	if sdk := os.Getenv("DART_SDK"); sdk != "" {
		add(sdk, "env")
	}
	if bin, err := toolpath.LookPathIsolated("dart", ""); err == nil {
		resolved := canonicalPathKey(bin)
		if filepath.Base(filepath.Dir(resolved)) == "bin" {
			add(filepath.Dir(filepath.Dir(resolved)), "path")
		} else if filepath.Base(filepath.Dir(bin)) == "bin" {
			add(filepath.Dir(filepath.Dir(bin)), "path")
		}
	}
	for _, dir := range []string{"/opt/homebrew/opt/dart/libexec", "/usr/local/opt/dart/libexec"} {
		add(dir, "homebrew")
	}
	asdfRoot := os.Getenv("ASDF_DATA_DIR")
	if asdfRoot == "" {
		asdfRoot = expandUserPath("~/.asdf")
	}
	if asdfRoot != "" {
		for _, match := range globSortedDesc(filepath.Join(asdfRoot, "installs", "dart", "*")) {
			add(match, "asdf")
		}
	}
	miseRoot := os.Getenv("MISE_DATA_DIR")
	if miseRoot == "" {
		miseRoot = expandUserPath("~/.local/share/mise")
	}
	if miseRoot != "" {
		for _, match := range globSortedDesc(filepath.Join(miseRoot, "installs", "dart", "*")) {
			add(match, "mise")
		}
	}
	return candidates
}

// ResolveDartExecutable returns the dart executable path for the configured Flutter/Dart SDK paths.
func ResolveDartExecutable(projectRoot, flutterSDKPath, dartSDKPath string) string {
	resolveDir := func(p string) string {
		p = expandUserPath(strings.TrimSpace(p))
		if p != "" && !filepath.IsAbs(p) && projectRoot != "" {
			return filepath.Join(projectRoot, p)
		}
		return p
	}
	if dartDir := resolveDir(dartSDKPath); dartDir != "" {
		if exe := dartExecutableInSDK(dartDir); exe != "" {
			return exe
		}
	}
	if flutterDir := resolveDir(flutterSDKPath); flutterDir != "" {
		if embedded := embeddedDartSDKInFlutter(flutterDir); embedded != "" {
			if exe := dartExecutableInSDK(embedded); exe != "" {
				return exe
			}
		}
	}
	if candidates := DiscoverDartSDKs(projectRoot, "", ""); len(candidates) > 0 {
		if exe := dartExecutableInSDK(candidates[0].Path); exe != "" {
			return exe
		}
	}
	if path, err := toolpath.LookPathIsolated("dart", ""); err == nil {
		return filepath.Clean(path)
	}
	return ""
}

// ReadFlutterDartProjectHints reads pubspec.yaml and FVM config files through the project root without executing anything.
func (f *Folder) ReadFlutterDartProjectHints() FlutterDartProjectHints {
	var hints FlutterDartProjectHints
	if data, ok := readRootRegularFile(f, "pubspec.yaml", maxToolchainConfigBytes); ok {
		hints.HasPubspec = true
		parsePubspecHints(string(data), &hints)
	}
	for _, fvmFile := range []string{".fvmrc", ".fvm/fvm_config.json"} {
		if data, ok := readRootRegularFile(f, fvmFile, 8192); ok {
			var cfg struct {
				Flutter    string `json:"flutter"`
				FlutterSDK string `json:"flutterSdkVersion"`
			}
			if json.Unmarshal(data, &cfg) == nil {
				if v := strings.TrimSpace(cfg.Flutter); v != "" {
					hints.FVMVersion = v
					break
				}
				if v := strings.TrimSpace(cfg.FlutterSDK); v != "" {
					hints.FVMVersion = v
					break
				}
			}
		}
	}
	return hints
}

func parsePubspecHints(content string, hints *FlutterDartProjectHints) {
	section := ""
	for _, rawLine := range strings.Split(content, "\n") {
		line := strings.TrimRight(rawLine, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " \t"))
		if indent == 0 {
			key, val, ok := strings.Cut(trimmed, ":")
			if !ok {
				continue
			}
			key = strings.TrimSpace(key)
			val = trimYAMLValue(val)
			section = key
			if key == "name" && val != "" {
				hints.PackageName = val
			}
			continue
		}
		switch section {
		case "environment":
			if key, val, ok := strings.Cut(trimmed, ":"); ok {
				key = strings.TrimSpace(key)
				val = trimYAMLValue(val)
				if key == "sdk" && val != "" {
					hints.SDKConstraint = val
				} else if key == "flutter" && val != "" {
					hints.FlutterConstraint = val
					hints.UsesFlutter = true
				}
			}
		case "dependencies", "dev_dependencies":
			if key, _, ok := strings.Cut(trimmed, ":"); ok {
				if strings.TrimSpace(key) == "flutter" {
					hints.UsesFlutter = true
				}
			}
		}
	}
}

func trimYAMLValue(val string) string {
	val = strings.TrimSpace(val)
	if idx := strings.Index(val, " #"); idx >= 0 {
		val = strings.TrimSpace(val[:idx])
	}
	return strings.Trim(val, `"'`)
}

var (
	flutterVersionPattern = regexp.MustCompile(`(?i)Flutter\s+([0-9]+\.[0-9]+(?:\.[0-9]+)?(?:-[^\s•]+)?)`)
	flutterChannelPattern = regexp.MustCompile(`(?i)channel\s+([a-z0-9._-]+)`)
	flutterDartPattern    = regexp.MustCompile(`(?i)\bDart\s+([0-9]+\.[0-9]+(?:\.[0-9]+)?(?:-[^\s•]+)?)`)
	dartVersionPattern    = regexp.MustCompile(`(?i)Dart\s+SDK\s+version:\s*([0-9]+\.[0-9]+(?:\.[0-9]+)?(?:-[^\s]+)?)`)
)

// ParseFlutterVersionOutput parses Flutter version, channel, and bundled Dart version from `flutter --version`.
func ParseFlutterVersionOutput(output string) (version, channel, dartVersion string) {
	if match := flutterVersionPattern.FindStringSubmatch(output); len(match) >= 2 {
		version = match[1]
	}
	if match := flutterChannelPattern.FindStringSubmatch(output); len(match) >= 2 {
		channel = match[1]
	}
	if match := flutterDartPattern.FindStringSubmatch(output); len(match) >= 2 {
		dartVersion = match[1]
	}
	return version, channel, dartVersion
}

// ParseDartVersionOutput parses the Dart SDK version from `dart --version`.
func ParseDartVersionOutput(output string) string {
	if match := dartVersionPattern.FindStringSubmatch(output); len(match) >= 2 {
		return match[1]
	}
	if match := flutterDartPattern.FindStringSubmatch(output); len(match) >= 2 {
		return match[1]
	}
	return ""
}

// ProbeFlutterDartSDK validates the configured or discovered Flutter and Dart SDKs for a trusted project.
// It strictly enforces RequireTrust before invoking any external binary.
func (f *Folder) ProbeFlutterDartSDK(ctx context.Context, settings FlutterDartSettings) (FlutterDartSDKInfo, error) {
	if f == nil {
		return FlutterDartSDKInfo{}, ErrRestricted
	}
	if err := f.RequireTrust(); err != nil {
		return FlutterDartSDKInfo{}, err
	}
	settings = NormalizeFlutterDartSettings(settings)
	resolveDir := func(p string) string {
		p = expandUserPath(strings.TrimSpace(p))
		if p != "" && !filepath.IsAbs(p) {
			return filepath.Join(f.Path, p)
		}
		return p
	}

	var info FlutterDartSDKInfo
	var outputs []string

	// Resolve Flutter SDK
	flutterSDK := resolveDir(settings.FlutterSDKPath)
	if flutterSDK != "" {
		if flutterExecutableInSDK(flutterSDK) == "" {
			return FlutterDartSDKInfo{}, fmt.Errorf("Flutter SDK path is invalid: %s", flutterSDK)
		}
	} else if candidates := DiscoverFlutterSDKs(f.Path, ""); len(candidates) > 0 {
		flutterSDK = candidates[0].Path
	}

	if flutterSDK != "" {
		flutterBin := flutterExecutableInSDK(flutterSDK)
		out, err := runToolCommand(ctx, f.Path, flutterBin, "--version")
		if err != nil {
			return FlutterDartSDKInfo{}, fmt.Errorf("failed to run Flutter binary %s: %w", flutterBin, err)
		}
		fVer, fChan, fDart := ParseFlutterVersionOutput(out)
		if fVer == "" {
			return FlutterDartSDKInfo{}, fmt.Errorf("could not parse Flutter version from %s", flutterBin)
		}
		info.FlutterSDKPath = filepath.Clean(flutterSDK)
		info.FlutterVersion = fVer
		info.FlutterChannel = fChan
		if fDart != "" {
			info.DartVersion = fDart
		}
		outputs = append(outputs, strings.TrimSpace(out))
	}

	// Resolve Dart SDK
	dartSDK := resolveDir(settings.DartSDKPath)
	if dartSDK != "" {
		if dartExecutableInSDK(dartSDK) == "" {
			return FlutterDartSDKInfo{}, fmt.Errorf("Dart SDK path is invalid: %s", dartSDK)
		}
	} else {
		if info.FlutterSDKPath != "" {
			dartSDK = embeddedDartSDKInFlutter(info.FlutterSDKPath)
		}
		if dartSDK == "" {
			if candidates := DiscoverDartSDKs(f.Path, info.FlutterSDKPath, ""); len(candidates) > 0 {
				dartSDK = candidates[0].Path
			}
		}
	}

	if dartSDK != "" {
		dartBin := dartExecutableInSDK(dartSDK)
		out, err := runToolCommand(ctx, f.Path, dartBin, "--version")
		if err != nil {
			return FlutterDartSDKInfo{}, fmt.Errorf("failed to run Dart binary %s: %w", dartBin, err)
		}
		dVer := ParseDartVersionOutput(out)
		if dVer == "" {
			return FlutterDartSDKInfo{}, fmt.Errorf("could not parse Dart version from %s", dartBin)
		}
		info.DartSDKPath = filepath.Clean(dartSDK)
		info.DartVersion = dVer
		outputs = append(outputs, strings.TrimSpace(out))
	}

	if info.FlutterSDKPath == "" && info.DartSDKPath == "" {
		return FlutterDartSDKInfo{}, fmt.Errorf("neither Flutter SDK nor Dart SDK was found")
	}
	info.RawOutput = strings.Join(outputs, "\n")
	return info, nil
}
