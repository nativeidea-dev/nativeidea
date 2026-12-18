package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
)

// ZigSemanticTokensMode selects ZLS semantic token granularity.
type ZigSemanticTokensMode string

const (
	ZigSemanticTokensFull    ZigSemanticTokensMode = "full"
	ZigSemanticTokensPartial ZigSemanticTokensMode = "partial"
	ZigSemanticTokensNone    ZigSemanticTokensMode = "none"
)

// ZLSSettings configures the Zig Language Server (zls).
type ZLSSettings struct {
	ExecutablePath string
	BuildOnSave    bool
	SemanticTokens ZigSemanticTokensMode
	InlayHints     bool
	ZigLibPath     string
}

// ZigSettings configures the Zig compiler and ZLS language server.
type ZigSettings struct {
	ExecutablePath string
	ZLS            ZLSSettings
}

// DefaultZigSettings returns default Zig and ZLS preferences.
func DefaultZigSettings() ZigSettings {
	return ZigSettings{
		ZLS: ZLSSettings{
			BuildOnSave:    true,
			SemanticTokens: ZigSemanticTokensFull,
			InlayHints:     true,
		},
	}
}

// NormalizeZigSettings trims paths and normalizes semantic token modes.
func NormalizeZigSettings(settings ZigSettings) ZigSettings {
	settings.ExecutablePath = strings.TrimSpace(settings.ExecutablePath)
	settings.ZLS.ExecutablePath = strings.TrimSpace(settings.ZLS.ExecutablePath)
	settings.ZLS.ZigLibPath = strings.TrimSpace(settings.ZLS.ZigLibPath)
	switch ZigSemanticTokensMode(strings.ToLower(strings.TrimSpace(string(settings.ZLS.SemanticTokens)))) {
	case ZigSemanticTokensPartial:
		settings.ZLS.SemanticTokens = ZigSemanticTokensPartial
	case ZigSemanticTokensNone:
		settings.ZLS.SemanticTokens = ZigSemanticTokensNone
	default:
		settings.ZLS.SemanticTokens = ZigSemanticTokensFull
	}
	return settings
}

// ZigEnvInfo holds parsed fields from `zig env`.
type ZigEnvInfo struct {
	ZigExe         string `json:"zig_exe"`
	LibDir         string `json:"lib_dir"`
	StdDir         string `json:"std_dir"`
	GlobalCacheDir string `json:"global_cache_dir"`
	Version        string `json:"version"`
	Target         string `json:"target"`
}

// ZigToolchainInfo reports discovered Zig and ZLS executables, versions and paths.
type ZigToolchainInfo struct {
	ZigPath    string
	ZigVersion string
	Env        ZigEnvInfo
	StdlibPath string
	ZLSPath    string
	ZLSVersion string
	Warnings   []string
}

var zigEnvZONField = regexp.MustCompile(`\.([a-z_]+)\s*=\s*("((?:\\.|[^"\\])*)")`)

// ParseZigEnv parses the output of `zig env` in either JSON or ZON format.
func ParseZigEnv(output string) (ZigEnvInfo, error) {
	trimmed := strings.TrimSpace(output)
	if trimmed == "" {
		return ZigEnvInfo{}, fmt.Errorf("empty zig env output")
	}
	var env ZigEnvInfo
	if strings.HasPrefix(trimmed, "{") {
		if err := json.Unmarshal([]byte(trimmed), &env); err != nil {
			return ZigEnvInfo{}, fmt.Errorf("parse zig env json: %w", err)
		}
		return env, nil
	}
	if strings.HasPrefix(trimmed, ".{") {
		matches := zigEnvZONField.FindAllStringSubmatch(trimmed, -1)
		if len(matches) == 0 {
			return ZigEnvInfo{}, fmt.Errorf("parse zig env zon: no recognized fields")
		}
		for _, match := range matches {
			key := match[1]
			val, err := strconv.Unquote(match[2])
			if err != nil {
				val = match[3]
			}
			switch key {
			case "zig_exe":
				env.ZigExe = val
			case "lib_dir":
				env.LibDir = val
			case "std_dir":
				env.StdDir = val
			case "global_cache_dir":
				env.GlobalCacheDir = val
			case "version":
				env.Version = val
			case "target":
				env.Target = val
			}
		}
		return env, nil
	}
	return ZigEnvInfo{}, fmt.Errorf("unrecognized zig env format")
}

// DetectZigToolchain detects zig, parses `zig version` and `zig env`, and detects zls
// for a trusted project. Returns ErrRestricted if the project is not trusted.
func (f *Folder) DetectZigToolchain(ctx context.Context, settings ZigSettings) (ZigToolchainInfo, error) {
	if err := f.RequireTrust(); err != nil {
		return ZigToolchainInfo{}, err
	}
	dir, err := f.taskDirectory(".")
	if err != nil {
		return ZigToolchainInfo{}, err
	}
	return detectZigToolchain(ctx, dir, settings)
}

// DetectZigToolchainGlobal probes global Zig/ZLS settings when no project is open.
func DetectZigToolchainGlobal(ctx context.Context, settings ZigSettings) (ZigToolchainInfo, error) {
	settings = NormalizeZigSettings(settings)
	for _, path := range []string{settings.ExecutablePath, settings.ZLS.ExecutablePath, settings.ZLS.ZigLibPath} {
		if path != "" && !filepath.IsAbs(expandUserHome(path)) && filepath.Base(path) != path {
			return ZigToolchainInfo{}, fs.ErrInvalid
		}
	}
	return detectZigToolchain(ctx, "", settings)
}

func detectZigToolchain(ctx context.Context, projectDir string, settings ZigSettings) (ZigToolchainInfo, error) {
	settings = NormalizeZigSettings(settings)
	var info ZigToolchainInfo

	for _, candidate := range []string{settings.ExecutablePath, settings.ZLS.ExecutablePath, settings.ZLS.ZigLibPath} {
		if strings.ContainsAny(candidate, "\x00\r\n") {
			return info, fs.ErrInvalid
		}
	}

	if settings.ExecutablePath != "" {
		resolved := resolveExecutableCandidate(projectDir, settings.ExecutablePath, "zig")
		if resolved == "" {
			return info, fmt.Errorf("zig executable %q was not found", settings.ExecutablePath)
		}
		info.ZigPath = resolved
	} else {
		info.ZigPath = findToolBinary("zig", nil, zigStandardBinDirs())
	}

	if info.ZigPath != "" {
		if out, err := runProbeCommand(ctx, projectDir, info.ZigPath, "version"); err == nil {
			info.ZigVersion = firstLine(out)
		} else {
			return info, fmt.Errorf("zig version: %w", err)
		}
		if out, err := runProbeCommand(ctx, projectDir, info.ZigPath, "env"); err == nil {
			if parsed, parseErr := ParseZigEnv(out); parseErr == nil {
				info.Env = parsed
				if info.ZigVersion == "" && parsed.Version != "" {
					info.ZigVersion = parsed.Version
				}
			} else {
				info.Warnings = append(info.Warnings, parseErr.Error())
			}
		} else {
			info.Warnings = append(info.Warnings, fmt.Sprintf("zig env failed: %v", err))
		}
	} else {
		info.Warnings = append(info.Warnings, "zig not found")
	}

	if settings.ZLS.ZigLibPath != "" {
		resolvedStdlib := resolveToolPath(projectDir, settings.ZLS.ZigLibPath)
		stat, err := os.Stat(resolvedStdlib)
		if err != nil || !stat.IsDir() {
			return info, fmt.Errorf("zig standard library path %q is not an accessible directory", settings.ZLS.ZigLibPath)
		}
		info.StdlibPath = resolvedStdlib
	} else if info.Env.StdDir != "" {
		info.StdlibPath = info.Env.StdDir
	} else if info.Env.LibDir != "" {
		info.StdlibPath = filepath.Join(info.Env.LibDir, "std")
	}

	var zlsPriorityDirs []string
	if info.ZigPath != "" {
		zlsPriorityDirs = append(zlsPriorityDirs, filepath.Dir(info.ZigPath))
	}
	if settings.ZLS.ExecutablePath != "" {
		resolved := resolveExecutableCandidate(projectDir, settings.ZLS.ExecutablePath, "zls")
		if resolved == "" {
			return info, fmt.Errorf("zls executable %q was not found", settings.ZLS.ExecutablePath)
		}
		info.ZLSPath = resolved
	} else {
		info.ZLSPath = findToolBinary("zls", zlsPriorityDirs, zigStandardBinDirs())
	}

	if info.ZLSPath != "" {
		if out, err := runProbeCommand(ctx, projectDir, info.ZLSPath, "--version"); err == nil {
			info.ZLSVersion = firstLine(out)
		} else if settings.ZLS.ExecutablePath != "" {
			return info, fmt.Errorf("zls --version: %w", err)
		} else {
			info.Warnings = append(info.Warnings, fmt.Sprintf("zls --version failed: %v", err))
		}
	} else {
		info.Warnings = append(info.Warnings, "zls not found")
	}

	if info.ZigPath == "" && info.ZLSPath == "" {
		return info, exec.ErrNotFound
	}
	return info, nil
}

func zigStandardBinDirs() []string {
	var dirs []string
	if runtime.GOOS != "windows" {
		dirs = append(dirs, "/opt/homebrew/bin", "/usr/local/bin", "/usr/bin")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		dirs = append(dirs, filepath.Join(home, ".local", "bin"), filepath.Join(home, "zig"))
	}
	return dirs
}

// ZLSConfiguration produces ZLS configuration options from ZigSettings.
func ZLSConfiguration(settings ZigSettings) map[string]any {
	settings = NormalizeZigSettings(settings)
	cfg := map[string]any{
		"enable_build_on_save": settings.ZLS.BuildOnSave,
		"semantic_tokens":      string(settings.ZLS.SemanticTokens),
		"enable_inlay_hints":   settings.ZLS.InlayHints,
	}
	if settings.ExecutablePath != "" {
		cfg["zig_exe_path"] = settings.ExecutablePath
	}
	if settings.ZLS.ZigLibPath != "" {
		cfg["zig_lib_path"] = settings.ZLS.ZigLibPath
	}
	return cfg
}
