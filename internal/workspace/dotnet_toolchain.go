package workspace

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
)

const dotnetGlobalJSONMaxBytes = 1 << 20

// DotnetBuildConfiguration selects the default MSBuild configuration.
type DotnetBuildConfiguration string

const (
	DotnetConfigurationDebug   DotnetBuildConfiguration = "Debug"
	DotnetConfigurationRelease DotnetBuildConfiguration = "Release"
)

// DotnetSettings configures the .NET CLI, SDK version, build configuration and restore behavior.
type DotnetSettings struct {
	CLIPath            string
	SDKVersion         string
	BuildConfiguration DotnetBuildConfiguration
	RestoreOnLoad      bool
}

// DefaultDotnetSettings returns default .NET SDK preferences.
func DefaultDotnetSettings() DotnetSettings {
	return DotnetSettings{
		BuildConfiguration: DotnetConfigurationDebug,
		RestoreOnLoad:      true,
	}
}

// NormalizeDotnetSettings trims paths and normalizes configuration names.
func NormalizeDotnetSettings(settings DotnetSettings) DotnetSettings {
	settings.CLIPath = strings.TrimSpace(settings.CLIPath)
	settings.SDKVersion = strings.TrimSpace(settings.SDKVersion)
	switch strings.ToLower(strings.TrimSpace(string(settings.BuildConfiguration))) {
	case "release":
		settings.BuildConfiguration = DotnetConfigurationRelease
	default:
		settings.BuildConfiguration = DotnetConfigurationDebug
	}
	return settings
}

// DotnetGlobalJSON represents the sdk section of a project's global.json.
type DotnetGlobalJSON struct {
	Path            string
	Version         string
	RollForward     string
	AllowPrerelease *bool
}

// DotnetSDK describes one installed .NET SDK from `dotnet --list-sdks`.
type DotnetSDK struct {
	Version string
	Path    string
}

// DotnetToolchainInfo reports the detected dotnet CLI, SDK inventory and global.json resolution.
type DotnetToolchainInfo struct {
	CLIPath       string
	Version       string
	Root          string
	SDKs          []DotnetSDK
	SelectedSDK   string
	GlobalJSON    *DotnetGlobalJSON
	GlobalMatched bool
	Warnings      []string
}

// ReadDotnetGlobalJSON reads global.json from the project root via os.Root without running any
// external process. Safe in Restricted Mode.
func (f *Folder) ReadDotnetGlobalJSON() (*DotnetGlobalJSON, error) {
	if f == nil || f.project == nil {
		return nil, nil
	}
	root, err := f.project.open()
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return readDotnetGlobalJSONFromRoot(root)
}

func readDotnetGlobalJSONFromRoot(root *os.Root) (*DotnetGlobalJSON, error) {
	info, err := root.Lstat("global.json")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil
	}
	file, err := root.Open("global.json")
	if err != nil {
		return nil, err
	}
	data, readErr := io.ReadAll(io.LimitReader(file, dotnetGlobalJSONMaxBytes))
	file.Close()
	if readErr != nil {
		return nil, readErr
	}
	parsed, err := ParseDotnetGlobalJSON(data)
	if err != nil {
		return nil, err
	}
	if parsed == nil {
		return nil, nil
	}
	parsed.Path = "global.json"
	return parsed, nil
}

// ParseDotnetGlobalJSON parses global.json content, tolerating single-line // comments.
func ParseDotnetGlobalJSON(data []byte) (*DotnetGlobalJSON, error) {
	cleaned := stripJSONLineComments(string(data))
	var doc struct {
		SDK *struct {
			Version         string `json:"version"`
			RollForward     string `json:"rollForward"`
			AllowPrerelease *bool  `json:"allowPrerelease"`
		} `json:"sdk"`
	}
	if err := json.Unmarshal([]byte(cleaned), &doc); err != nil {
		return nil, fmt.Errorf("parse global.json: %w", err)
	}
	if doc.SDK == nil {
		return nil, nil
	}
	return &DotnetGlobalJSON{
		Version:         strings.TrimSpace(doc.SDK.Version),
		RollForward:     strings.TrimSpace(doc.SDK.RollForward),
		AllowPrerelease: doc.SDK.AllowPrerelease,
	}, nil
}

func stripJSONLineComments(raw string) string {
	var out strings.Builder
	out.Grow(len(raw))
	inString := false
	escaped := false
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if inString {
			out.WriteByte(c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
			out.WriteByte(c)
			continue
		}
		if c == '/' && i+1 < len(raw) && raw[i+1] == '/' {
			for i < len(raw) && raw[i] != '\n' {
				i++
			}
			if i < len(raw) {
				out.WriteByte('\n')
			}
			continue
		}
		out.WriteByte(c)
	}
	return out.String()
}

// DetectDotnetToolchain detects the dotnet CLI, installed SDKs and global.json SDK selection
// for a trusted project. Returns ErrRestricted if the project is not trusted.
func (f *Folder) DetectDotnetToolchain(ctx context.Context, settings DotnetSettings) (DotnetToolchainInfo, error) {
	if err := f.RequireTrust(); err != nil {
		return DotnetToolchainInfo{}, err
	}
	dir, err := f.taskDirectory(".")
	if err != nil {
		return DotnetToolchainInfo{}, err
	}
	globalJSON, err := f.ReadDotnetGlobalJSON()
	if err != nil {
		return DotnetToolchainInfo{}, err
	}
	return detectDotnetToolchain(ctx, dir, globalJSON, settings)
}

// DetectDotnetToolchainGlobal probes global .NET settings when no project is open.
func DetectDotnetToolchainGlobal(ctx context.Context, settings DotnetSettings) (DotnetToolchainInfo, error) {
	settings = NormalizeDotnetSettings(settings)
	if settings.CLIPath != "" && !filepath.IsAbs(expandUserHome(settings.CLIPath)) && filepath.Base(settings.CLIPath) != settings.CLIPath {
		return DotnetToolchainInfo{}, fs.ErrInvalid
	}
	return detectDotnetToolchain(ctx, "", nil, settings)
}

func detectDotnetToolchain(ctx context.Context, projectDir string, globalJSON *DotnetGlobalJSON, settings DotnetSettings) (DotnetToolchainInfo, error) {
	settings = NormalizeDotnetSettings(settings)
	info := DotnetToolchainInfo{GlobalJSON: globalJSON}

	if strings.ContainsAny(settings.CLIPath, "\x00\r\n") || strings.ContainsAny(settings.SDKVersion, "\x00\r\n") {
		return info, fs.ErrInvalid
	}

	cli, err := resolveDotnetCLI(projectDir, settings.CLIPath)
	if err != nil {
		return info, err
	}
	info.CLIPath = cli
	info.Root = inferDotnetRoot(cli)

	if out, err := runProbeCommand(ctx, projectDir, cli, "--list-sdks"); err == nil {
		info.SDKs = ParseDotnetSDKList(out)
	} else {
		info.Warnings = append(info.Warnings, fmt.Sprintf("dotnet --list-sdks failed: %v", err))
	}

	if out, err := runProbeCommand(ctx, projectDir, cli, "--info"); err == nil {
		if ver := parseDotnetInfoVersion(out); ver != "" {
			info.Version = ver
		}
		if len(info.SDKs) == 0 {
			info.SDKs = parseDotnetInfoSDKs(out)
		}
	} else if len(info.SDKs) == 0 {
		if out, verErr := runProbeCommand(ctx, projectDir, cli, "--version"); verErr == nil {
			info.Version = firstLine(out)
		} else {
			return info, fmt.Errorf("dotnet --info: %w", err)
		}
	}

	if info.Version == "" && len(info.SDKs) > 0 {
		info.Version = info.SDKs[len(info.SDKs)-1].Version
	}

	// Resolve selected SDK honoring explicit setting or global.json.
	if settings.SDKVersion != "" {
		info.SelectedSDK = settings.SDKVersion
		if !slices.ContainsFunc(info.SDKs, func(sdk DotnetSDK) bool { return sdk.Version == settings.SDKVersion }) {
			info.Warnings = append(info.Warnings, fmt.Sprintf("configured SDK %s was not found in installed SDKs", settings.SDKVersion))
		}
	} else if globalJSON != nil && globalJSON.Version != "" {
		if matched, ok := MatchDotnetSDKVersion(info.SDKs, *globalJSON); ok {
			info.SelectedSDK = matched
			info.GlobalMatched = true
		} else {
			info.SelectedSDK = globalJSON.Version
			info.Warnings = append(info.Warnings, fmt.Sprintf("global.json pins SDK %s, which is not installed", globalJSON.Version))
		}
	} else if info.Version != "" {
		info.SelectedSDK = info.Version
	}

	return info, nil
}

func resolveDotnetCLI(projectDir, configured string) (string, error) {
	if configured != "" {
		resolved := resolveExecutableCandidate(projectDir, configured, "dotnet")
		if resolved == "" {
			return "", fmt.Errorf("dotnet executable %q was not found", configured)
		}
		return resolved, nil
	}
	var priorityDirs []string
	if dotnetRoot := strings.TrimSpace(os.Getenv("DOTNET_ROOT")); dotnetRoot != "" {
		priorityDirs = append(priorityDirs, dotnetRoot)
	}
	if found := findToolBinary("dotnet", priorityDirs, dotnetStandardBinDirs()); found != "" {
		return found, nil
	}
	return "", exec.ErrNotFound
}

func dotnetStandardBinDirs() []string {
	var dirs []string
	if runtime.GOOS == "windows" {
		if progFiles := os.Getenv("ProgramFiles"); progFiles != "" {
			dirs = append(dirs, filepath.Join(progFiles, "dotnet"))
		}
	} else {
		dirs = append(dirs, "/usr/local/share/dotnet", "/opt/homebrew/bin", "/usr/local/bin", "/usr/share/dotnet")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		dirs = append(dirs, filepath.Join(home, ".dotnet"))
	}
	return dirs
}

func inferDotnetRoot(cliPath string) string {
	if root := strings.TrimSpace(os.Getenv("DOTNET_ROOT")); root != "" && filepath.Clean(cliPath) == filepath.Join(root, executableFileName("dotnet")) {
		return root
	}
	if resolved, err := filepath.EvalSymlinks(cliPath); err == nil {
		dir := filepath.Dir(resolved)
		if stat, err := os.Stat(filepath.Join(dir, "sdk")); err == nil && stat.IsDir() {
			return dir
		}
	}
	dir := filepath.Dir(cliPath)
	if stat, err := os.Stat(filepath.Join(dir, "sdk")); err == nil && stat.IsDir() {
		return dir
	}
	return ""
}

var dotnetSDKLine = regexp.MustCompile(`^([0-9]+\.[0-9]+\.[0-9]+(?:-[^\s\[]+)?)\s+\[(.+)\]$`)

// ParseDotnetSDKList parses the output of `dotnet --list-sdks`.
func ParseDotnetSDKList(output string) []DotnetSDK {
	var sdks []DotnetSDK
	for rawLine := range strings.SplitSeq(output, "\n") {
		line := strings.TrimSpace(rawLine)
		if match := dotnetSDKLine.FindStringSubmatch(line); match != nil {
			sdks = append(sdks, DotnetSDK{
				Version: strings.TrimSpace(match[1]),
				Path:    strings.TrimSpace(match[2]),
			})
		}
	}
	slices.SortFunc(sdks, func(a, b DotnetSDK) int {
		return compareDotnetSemver(a.Version, b.Version)
	})
	return sdks
}

func parseDotnetInfoVersion(output string) string {
	inSDKSection := false
	for rawLine := range strings.SplitSeq(output, "\n") {
		trimmed := strings.TrimSpace(rawLine)
		if strings.HasPrefix(trimmed, ".NET SDK") && strings.HasSuffix(trimmed, ":") {
			inSDKSection = true
			continue
		}
		if inSDKSection && trimmed == "" {
			inSDKSection = false
			continue
		}
		if key, val, ok := strings.Cut(trimmed, ":"); ok && strings.TrimSpace(key) == "Version" {
			ver := strings.TrimSpace(val)
			if ver != "" {
				return ver
			}
		}
	}
	return ""
}

func parseDotnetInfoSDKs(output string) []DotnetSDK {
	inInstalled := false
	var sdks []DotnetSDK
	for rawLine := range strings.SplitSeq(output, "\n") {
		trimmed := strings.TrimSpace(rawLine)
		if strings.HasPrefix(trimmed, ".NET SDKs installed:") {
			inInstalled = true
			continue
		}
		if inInstalled {
			if trimmed == "" || strings.HasSuffix(trimmed, ":") {
				inInstalled = false
				continue
			}
			if match := dotnetSDKLine.FindStringSubmatch(trimmed); match != nil {
				sdks = append(sdks, DotnetSDK{Version: match[1], Path: match[2]})
			}
		}
	}
	return sdks
}

type dotnetSemver struct {
	major, minor, patch int
	prerelease          string
	valid               bool
}

func parseDotnetSemver(v string) dotnetSemver {
	v = strings.TrimSpace(v)
	corePart, pre, _ := strings.Cut(v, "-")
	parts := strings.Split(corePart, ".")
	if len(parts) < 3 {
		return dotnetSemver{}
	}
	maj, err1 := strconv.Atoi(parts[0])
	minV, err2 := strconv.Atoi(parts[1])
	pat, err3 := strconv.Atoi(parts[2])
	if err1 != nil || err2 != nil || err3 != nil {
		return dotnetSemver{}
	}
	return dotnetSemver{major: maj, minor: minV, patch: pat, prerelease: pre, valid: true}
}

func compareDotnetSemver(a, b string) int {
	pa, pb := parseDotnetSemver(a), parseDotnetSemver(b)
	if !pa.valid || !pb.valid {
		return strings.Compare(a, b)
	}
	if c := cmp.Compare(pa.major, pb.major); c != 0 {
		return c
	}
	if c := cmp.Compare(pa.minor, pb.minor); c != 0 {
		return c
	}
	if c := cmp.Compare(pa.patch, pb.patch); c != 0 {
		return c
	}
	if pa.prerelease == pb.prerelease {
		return 0
	}
	if pa.prerelease == "" {
		return 1
	}
	if pb.prerelease == "" {
		return -1
	}
	return strings.Compare(pa.prerelease, pb.prerelease)
}

// MatchDotnetSDKVersion selects an installed SDK matching a global.json pin and rollForward rule.
func MatchDotnetSDKVersion(installed []DotnetSDK, pin DotnetGlobalJSON) (string, bool) {
	if pin.Version == "" || len(installed) == 0 {
		return "", false
	}
	target := parseDotnetSemver(pin.Version)
	if !target.valid {
		for _, sdk := range installed {
			if sdk.Version == pin.Version {
				return sdk.Version, true
			}
		}
		return "", false
	}
	allowPre := true
	if pin.AllowPrerelease != nil {
		allowPre = *pin.AllowPrerelease
	}
	policy := strings.ToLower(strings.TrimSpace(pin.RollForward))
	if policy == "" {
		policy = "latestpatch"
	}

	var candidates []DotnetSDK
	for _, sdk := range installed {
		cand := parseDotnetSemver(sdk.Version)
		if !cand.valid {
			continue
		}
		if !allowPre && cand.prerelease != "" && target.prerelease == "" {
			continue
		}
		if compareDotnetSemver(sdk.Version, pin.Version) < 0 {
			continue
		}
		switch policy {
		case "disable":
			if sdk.Version == pin.Version {
				candidates = append(candidates, sdk)
			}
		case "patch", "latestpatch":
			if cand.major == target.major && cand.minor == target.minor && cand.patch/100 == target.patch/100 {
				candidates = append(candidates, sdk)
			}
		case "feature", "latestfeature":
			if cand.major == target.major && cand.minor == target.minor {
				candidates = append(candidates, sdk)
			}
		case "minor", "latestminor":
			if cand.major == target.major {
				candidates = append(candidates, sdk)
			}
		case "major", "latestmajor":
			candidates = append(candidates, sdk)
		default:
			if cand.major == target.major && cand.minor == target.minor && cand.patch/100 == target.patch/100 {
				candidates = append(candidates, sdk)
			}
		}
	}
	if len(candidates) == 0 {
		return "", false
	}
	slices.SortFunc(candidates, func(a, b DotnetSDK) int {
		return compareDotnetSemver(a.Version, b.Version)
	})
	if strings.HasPrefix(policy, "latest") {
		return candidates[len(candidates)-1].Version, true
	}
	return candidates[0].Version, true
}
