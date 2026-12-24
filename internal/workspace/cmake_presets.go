package workspace

import (
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

// CMakeConfigurePreset represents one resolved configurePreset from CMakePresets.json
// or CMakeUserPresets.json.
type CMakeConfigurePreset struct {
	Name           string            `json:"name"`
	DisplayName    string            `json:"displayName,omitempty"`
	Description    string            `json:"description,omitempty"`
	Hidden         bool              `json:"hidden,omitempty"`
	Inherits       []string          `json:"-"`
	Generator      string            `json:"generator,omitempty"`
	BinaryDir      string            `json:"binaryDir,omitempty"`
	CacheVariables map[string]string `json:"-"`
	Environment    map[string]string `json:"-"`
	UserPreset     bool              `json:"-"`
}

// CMakeBuildPreset represents a buildPreset entry referencing a configurePreset.
type CMakeBuildPreset struct {
	Name            string   `json:"name"`
	DisplayName     string   `json:"displayName,omitempty"`
	Hidden          bool     `json:"hidden,omitempty"`
	ConfigurePreset string   `json:"configurePreset,omitempty"`
	Configuration   string   `json:"configuration,omitempty"`
	Targets         []string `json:"-"`
	UserPreset      bool     `json:"-"`
}

// CMakeTestPreset represents a testPreset entry referencing a configurePreset.
type CMakeTestPreset struct {
	Name            string `json:"name"`
	DisplayName     string `json:"displayName,omitempty"`
	Hidden          bool   `json:"hidden,omitempty"`
	ConfigurePreset string `json:"configurePreset,omitempty"`
	Configuration   string `json:"configuration,omitempty"`
	UserPreset      bool   `json:"-"`
}

// CMakePresetsSummary holds all visible configure, build, and test presets loaded from
// CMakePresets.json and CMakeUserPresets.json.
type CMakePresetsSummary struct {
	ConfigurePresets []CMakeConfigurePreset
	BuildPresets     []CMakeBuildPreset
	TestPresets      []CMakeTestPreset
}

// ToCMakeProfile converts a resolved CMakeConfigurePreset into a CMakeProfile.
func (p CMakeConfigurePreset) ToCMakeProfile() CMakeProfile {
	name := strings.TrimSpace(p.DisplayName)
	if name == "" {
		name = p.Name
	}
	buildType := ""
	var cmakeArgs []string
	keys := make([]string, 0, len(p.CacheVariables))
	for k := range p.CacheVariables {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := p.CacheVariables[k]
		if k == "CMAKE_BUILD_TYPE" {
			buildType = v
			continue
		}
		cmakeArgs = append(cmakeArgs, "-D"+k+"="+v)
	}
	env := maps.Clone(p.Environment)
	if env == nil {
		env = map[string]string{}
	}
	return CMakeProfile{
		Name:      name,
		BuildType: buildType,
		Generator: p.Generator,
		BuildDir:  p.BinaryDir,
		CMakeArgs: cmakeArgs,
		Preset:    p.Name,
		Env:       env,
	}
}

type rawCMakePresetsFile struct {
	Version          int                      `json:"version"`
	ConfigurePresets []rawCMakeConfigureItem  `json:"configurePresets"`
	BuildPresets     []rawCMakeBuildItem      `json:"buildPresets"`
	TestPresets      []CMakeTestPreset        `json:"testPresets"`
}

type rawCMakeConfigureItem struct {
	Name           string                     `json:"name"`
	DisplayName    string                     `json:"displayName"`
	Description    string                     `json:"description"`
	Hidden         bool                       `json:"hidden"`
	Inherits       json.RawMessage            `json:"inherits"`
	Generator      string                     `json:"generator"`
	BinaryDir      string                     `json:"binaryDir"`
	CacheVariables map[string]json.RawMessage `json:"cacheVariables"`
	Environment    map[string]*string         `json:"environment"`
}

type rawCMakeBuildItem struct {
	Name            string          `json:"name"`
	DisplayName     string          `json:"displayName"`
	Hidden          bool            `json:"hidden"`
	ConfigurePreset string          `json:"configurePreset"`
	Configuration   string          `json:"configuration"`
	Targets         json.RawMessage `json:"targets"`
}

// ParseCMakePresets parses CMakePresets.json and optional CMakeUserPresets.json bytes
// (pure Go, safe in Restricted Mode) and resolves preset inheritance and standard macros.
func ParseCMakePresets(sourceDir string, baseJSON, userJSON []byte) (CMakePresetsSummary, error) {
	allConfigure := make(map[string]CMakeConfigurePreset)
	var configureOrder []string
	var buildPresets []CMakeBuildPreset
	var testPresets []CMakeTestPreset

	ingest := func(raw []byte, isUser bool) error {
		if len(strings.TrimSpace(string(raw))) == 0 {
			return nil
		}
		var doc rawCMakePresetsFile
		if err := json.Unmarshal(raw, &doc); err != nil {
			return err
		}
		for _, item := range doc.ConfigurePresets {
			name := strings.TrimSpace(item.Name)
			if name == "" {
				continue
			}
			preset := CMakeConfigurePreset{
				Name:           name,
				DisplayName:    strings.TrimSpace(item.DisplayName),
				Description:    strings.TrimSpace(item.Description),
				Hidden:         item.Hidden,
				Inherits:       parseStringOrSlice(item.Inherits),
				Generator:      strings.TrimSpace(item.Generator),
				BinaryDir:      strings.TrimSpace(item.BinaryDir),
				CacheVariables: parseCMakeCacheVariables(item.CacheVariables),
				Environment:    parseCMakeEnvMap(item.Environment),
				UserPreset:     isUser,
			}
			if _, exists := allConfigure[name]; !exists {
				configureOrder = append(configureOrder, name)
			}
			allConfigure[name] = preset
		}
		for _, item := range doc.BuildPresets {
			name := strings.TrimSpace(item.Name)
			if name == "" || item.Hidden {
				continue
			}
			buildPresets = append(buildPresets, CMakeBuildPreset{
				Name:            name,
				DisplayName:     strings.TrimSpace(item.DisplayName),
				Hidden:          item.Hidden,
				ConfigurePreset: strings.TrimSpace(item.ConfigurePreset),
				Configuration:   strings.TrimSpace(item.Configuration),
				Targets:         parseStringOrSlice(item.Targets),
				UserPreset:      isUser,
			})
		}
		for _, item := range doc.TestPresets {
			item.Name = strings.TrimSpace(item.Name)
			if item.Name == "" || item.Hidden {
				continue
			}
			item.DisplayName = strings.TrimSpace(item.DisplayName)
			item.ConfigurePreset = strings.TrimSpace(item.ConfigurePreset)
			item.Configuration = strings.TrimSpace(item.Configuration)
			item.UserPreset = isUser
			testPresets = append(testPresets, item)
		}
		return nil
	}

	if err := ingest(baseJSON, false); err != nil {
		return CMakePresetsSummary{}, err
	}
	if err := ingest(userJSON, true); err != nil {
		return CMakePresetsSummary{}, err
	}

	resolved := make(map[string]CMakeConfigurePreset, len(allConfigure))
	visiting := make(map[string]bool)
	var resolve func(name string) CMakeConfigurePreset
	resolve = func(name string) CMakeConfigurePreset {
		if r, ok := resolved[name]; ok {
			return r
		}
		raw, ok := allConfigure[name]
		if !ok || visiting[name] {
			return CMakeConfigurePreset{Name: name}
		}
		visiting[name] = true
		defer delete(visiting, name)

		merged := CMakeConfigurePreset{
			Name:           raw.Name,
			DisplayName:    raw.DisplayName,
			Description:    raw.Description,
			Hidden:         raw.Hidden,
			Inherits:       slices.Clone(raw.Inherits),
			CacheVariables: make(map[string]string),
			Environment:    make(map[string]string),
			UserPreset:     raw.UserPreset,
		}
		// Apply inherited presets in reverse order so earlier entries take priority, then overlay child.
		for i := len(raw.Inherits) - 1; i >= 0; i-- {
			parent := resolve(raw.Inherits[i])
			if parent.Generator != "" {
				merged.Generator = parent.Generator
			}
			if parent.BinaryDir != "" {
				merged.BinaryDir = parent.BinaryDir
			}
			maps.Copy(merged.CacheVariables, parent.CacheVariables)
			maps.Copy(merged.Environment, parent.Environment)
		}
		if raw.Generator != "" {
			merged.Generator = raw.Generator
		}
		if raw.BinaryDir != "" {
			merged.BinaryDir = raw.BinaryDir
		}
		maps.Copy(merged.CacheVariables, raw.CacheVariables)
		maps.Copy(merged.Environment, raw.Environment)
		resolved[name] = merged
		return merged
	}

	var summary CMakePresetsSummary
	for _, name := range configureOrder {
		preset := resolve(name)
		if preset.Hidden {
			continue
		}
		preset.BinaryDir = expandCMakePresetMacros(preset.BinaryDir, sourceDir, preset.Name)
		if sourceDir != "" && filepath.IsAbs(preset.BinaryDir) {
			if rel, err := filepath.Rel(sourceDir, preset.BinaryDir); err == nil && filepath.IsLocal(rel) {
				preset.BinaryDir = filepath.ToSlash(rel)
			}
		}
		for k, v := range preset.CacheVariables {
			preset.CacheVariables[k] = expandCMakePresetMacros(v, sourceDir, preset.Name)
		}
		for k, v := range preset.Environment {
			preset.Environment[k] = expandCMakePresetMacros(v, sourceDir, preset.Name)
		}
		summary.ConfigurePresets = append(summary.ConfigurePresets, preset)
	}
	summary.BuildPresets = buildPresets
	summary.TestPresets = testPresets
	return summary, nil
}

// ReadCMakePresets reads CMakePresets.json and CMakeUserPresets.json from the folder
// via os.Root (safe in Restricted Mode).
func (f *Folder) ReadCMakePresets() (CMakePresetsSummary, error) {
	if f == nil || f.project == nil {
		return CMakePresetsSummary{}, nil
	}
	baseData, _ := readRootRegularFile(f, "CMakePresets.json", maxToolchainConfigBytes)
	userData, _ := readRootRegularFile(f, "CMakeUserPresets.json", maxToolchainConfigBytes)
	if len(baseData) == 0 && len(userData) == 0 {
		return CMakePresetsSummary{}, nil
	}
	return ParseCMakePresets(f.Path, baseData, userData)
}

// ResolveCompileCommandsDir determines the compile_commands.json directory for clangd:
// 1. Explicit CppSettings.CompileCommandsDir
// 2. Active CMake profile build directory (if present or CMakeLists.txt exists)
// 3. First CMakePresets.json configure preset binaryDir
// 4. Existing compile_commands.json in root, build, cmake-build-debug, or out/build
func (f *Folder) ResolveCompileCommandsDir(settings CppSettings, profiles []CMakeProfile, activeProfile int) string {
	settings = NormalizeCppSettings(settings)
	if settings.CompileCommandsDir != "" {
		if filepath.IsAbs(settings.CompileCommandsDir) {
			return filepath.Clean(settings.CompileCommandsDir)
		}
		if f != nil {
			return filepath.Join(f.Path, filepath.FromSlash(settings.CompileCommandsDir))
		}
		return settings.CompileCommandsDir
	}
	if f == nil {
		return ""
	}

	// Check active CMake profile if the project has a CMakeLists.txt.
	hasCMake := false
	if _, ok := readRootRegularFile(f, "CMakeLists.txt", 64); ok {
		hasCMake = true
	}
	if activeProfile >= 0 && activeProfile < len(profiles) {
		p := profiles[activeProfile]
		if dir, err := f.cmakeBuildDirectory(p.BuildDir, p.BuildType); err == nil && dir != "" {
			full := filepath.Join(f.Path, dir)
			if _, statErr := os.Stat(filepath.Join(full, "compile_commands.json")); statErr == nil || hasCMake {
				return full
			}
		}
	}

	// Check CMakePresets.json / CMakeUserPresets.json.
	if presets, err := f.ReadCMakePresets(); err == nil && len(presets.ConfigurePresets) > 0 {
		for _, p := range presets.ConfigurePresets {
			if p.BinaryDir == "" {
				continue
			}
			cand := p.BinaryDir
			if !filepath.IsAbs(cand) {
				cand = filepath.Join(f.Path, filepath.FromSlash(cand))
			}
			if _, statErr := os.Stat(filepath.Join(cand, "compile_commands.json")); statErr == nil {
				return filepath.Clean(cand)
			}
		}
		if first := presets.ConfigurePresets[0].BinaryDir; first != "" {
			if filepath.IsAbs(first) {
				return filepath.Clean(first)
			}
			return filepath.Join(f.Path, filepath.FromSlash(first))
		}
	}

	// Fallback: probe standard build directories for compile_commands.json.
	for _, rel := range []string{".", "build", "cmake-build-debug", "cmake-build-release", "out/build"} {
		cand := f.Path
		if rel != "." {
			cand = filepath.Join(f.Path, filepath.FromSlash(rel))
		}
		if info, err := os.Stat(filepath.Join(cand, "compile_commands.json")); err == nil && !info.IsDir() {
			return cand
		}
	}
	return ""
}

// ResetCMakeCache removes CMakeCache.txt and CMakeFiles inside the profile's local
// build directory without leaving the project root.
func (f *Folder) ResetCMakeCache(profile CMakeProfile) error {
	if err := f.RequireTrust(); err != nil {
		return err
	}
	buildDir, err := f.cmakeBuildDirectory(profile.BuildDir, profile.BuildType)
	if err != nil {
		return err
	}
	root, err := f.project.open()
	if err != nil {
		return err
	}
	defer root.Close()

	cacheFile := filepath.Join(buildDir, "CMakeCache.txt")
	if err := root.Remove(cacheFile); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	cmakeFilesDir := filepath.Join(buildDir, "CMakeFiles")
	if err := removeTreeInRoot(root, cmakeFilesDir); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func removeTreeInRoot(root *os.Root, rel string) error {
	info, err := root.Lstat(rel)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&fs.ModeSymlink != 0 {
		return root.Remove(rel)
	}
	entries, err := fs.ReadDir(root.FS(), filepath.ToSlash(rel))
	if err != nil {
		return err
	}
	for _, entry := range entries {
		child := filepath.Join(rel, entry.Name())
		if err := removeTreeInRoot(root, child); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return root.Remove(rel)
}

func hasCompileCommandsFlag(args []string) bool {
	for _, arg := range args {
		if strings.HasPrefix(arg, "-DCMAKE_EXPORT_COMPILE_COMMANDS") {
			return true
		}
	}
	return false
}

func parseStringOrSlice(raw json.RawMessage) []string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	var single string
	if json.Unmarshal(raw, &single) == nil {
		single = strings.TrimSpace(single)
		if single == "" {
			return nil
		}
		return []string{single}
	}
	var list []string
	if json.Unmarshal(raw, &list) == nil {
		out := make([]string, 0, len(list))
		for _, item := range list {
			item = strings.TrimSpace(item)
			if item != "" {
				out = append(out, item)
			}
		}
		return out
	}
	return nil
}

func parseCMakeCacheVariables(raw map[string]json.RawMessage) map[string]string {
	out := make(map[string]string, len(raw))
	for k, v := range raw {
		trimmed := strings.TrimSpace(string(v))
		if trimmed == "" || trimmed == "null" {
			continue
		}
		var s string
		if json.Unmarshal(v, &s) == nil {
			out[k] = s
			continue
		}
		var b bool
		if json.Unmarshal(v, &b) == nil {
			if b {
				out[k] = "ON"
			} else {
				out[k] = "OFF"
			}
			continue
		}
		var obj struct {
			Value json.RawMessage `json:"value"`
		}
		if json.Unmarshal(v, &obj) == nil && len(obj.Value) > 0 {
			var sv string
			if json.Unmarshal(obj.Value, &sv) == nil {
				out[k] = sv
			} else {
				var bv bool
				if json.Unmarshal(obj.Value, &bv) == nil {
					if bv {
						out[k] = "ON"
					} else {
						out[k] = "OFF"
					}
				}
			}
		}
	}
	return out
}

func parseCMakeEnvMap(raw map[string]*string) map[string]string {
	out := make(map[string]string, len(raw))
	for k, v := range raw {
		if v != nil {
			out[k] = *v
		}
	}
	return out
}

func expandCMakePresetMacros(value, sourceDir, presetName string) string {
	if value == "" {
		return ""
	}
	sourceName := filepath.Base(sourceDir)
	replacer := strings.NewReplacer(
		"${sourceDir}", sourceDir,
		"${sourceParentDir}", filepath.Dir(sourceDir),
		"${sourceDirName}", sourceName,
		"${presetName}", presetName,
		"${dollar}", "$",
	)
	return replacer.Replace(value)
}
