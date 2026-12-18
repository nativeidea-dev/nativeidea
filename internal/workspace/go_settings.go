package workspace

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"unicode"
)

type GoBuildTags struct {
	OS, Arch, Version, Compiler, Cgo, Custom, Experiments string
}

var GoModuleEnvironmentKeys = [...]string{
	"GOPROXY", "GOPRIVATE", "GOFLAGS", "GONOPROXY", "GONOSUMDB", "GOSUMDB", "GOMODCACHE", "GOTOOLCHAIN", "GOWORK",
}

type GoModules struct {
	DisableAutoVendor bool
	Env               [len(GoModuleEnvironmentKeys)]string
}

type GoSettings struct {
	BuildTags GoBuildTags
	Modules   GoModules
	GoRoot    string
	GoPath    string
	Gofumpt   bool
}

type GoToolConfig struct {
	BuildFlags []string
	Env        map[string]string
	Gofumpt    bool
}

func (f *Folder) SetGoSettings(settings GoSettings) { f.project.goSettings.Store(&settings) }

func (f *Folder) GoSettings() GoSettings {
	if settings := f.project.goSettings.Load(); settings != nil {
		return *settings
	}
	return GoSettings{}
}

func (s GoSettings) Config(root, directory string) GoToolConfig {
	config := GoToolConfig{Env: make(map[string]string), Gofumpt: s.Gofumpt}
	env := config.Env
	for i, key := range GoModuleEnvironmentKeys {
		if value := strings.TrimSpace(s.Modules.Env[i]); value != "" && !strings.ContainsRune(value, 0) {
			env[key] = value
		}
	}
	for _, key := range []string{"GOMODCACHE", "GOWORK"} {
		if value := env[key]; value != "" && value != "off" && value != "auto" {
			env[key] = goSettingPath(root, value)
		}
	}
	if path := goSettingPath(root, s.GoRoot); path != "" {
		env["GOROOT"] = path
		env["PATH"] = filepath.Join(path, "bin") + string(os.PathListSeparator) + os.Getenv("PATH")
	}
	if path := goSettingPath(root, s.GoPath); path != "" {
		env["GOPATH"] = path
	}
	tags := s.BuildTags
	for _, item := range []struct{ key, value string }{
		{"GOOS", tags.OS}, {"GOARCH", tags.Arch}, {"CGO_ENABLED", tags.Cgo},
	} {
		if value := strings.TrimSpace(item.value); value != "" {
			env[item.key] = value
		}
	}
	if experiments := strings.FieldsFunc(tags.Experiments, func(r rune) bool { return r == ',' || unicode.IsSpace(r) }); len(experiments) != 0 {
		env["GOEXPERIMENT"] = strings.Join(experiments, ",")
	}
	selected := strings.FieldsFunc(tags.Custom, func(r rune) bool { return r == ',' || unicode.IsSpace(r) })
	if version := strings.TrimSpace(tags.Version); version != "" {
		selected = append(selected, version)
	}
	if len(selected) != 0 {
		config.BuildFlags = append(config.BuildFlags, "-tags="+strings.Join(selected, ","))
	}
	if compiler := strings.TrimSpace(tags.Compiler); compiler != "" {
		config.BuildFlags = append(config.BuildFlags, "-compiler="+compiler)
	}
	if s.Modules.DisableAutoVendor {
		flags := env["GOFLAGS"]
		if flags == "" {
			flags = os.Getenv("GOFLAGS")
		}
		if !slices.ContainsFunc(strings.Fields(flags), func(flag string) bool {
			return strings.HasPrefix(strings.Trim(flag, "'\""), "-mod=")
		}) {
			workspace := env["GOWORK"]
			if workspace == "" {
				workspace = os.Getenv("GOWORK")
			}
			mode := "mod"
			if goUsesWorkspace(directory, workspace) {
				mode = "readonly"
			}
			env["GOFLAGS"] = strings.TrimSpace(flags + " -mod=" + mode)
		}
	}
	return config
}

func goBinaryNameForOS(goos string) string {
	if goos == "windows" {
		return "go.exe"
	}
	return "go"
}

func (c GoToolConfig) Executable() (string, error) {
	if root := c.Env["GOROOT"]; root != "" {
		return exec.LookPath(filepath.Join(root, "bin", goBinaryNameForOS(runtime.GOOS)))
	}
	return goExecutable()
}

func (c GoToolConfig) CommandEnvironment(inherited []string, cache string) []string {
	env := maps.Clone(c.Env)
	if cache != "" {
		env["GOCACHE"] = cache
	}
	for _, key := range slices.Sorted(maps.Keys(env)) {
		inherited = append(inherited, key+"="+env[key])
	}
	return inherited
}

func goSettingPath(root, value string) string {
	value = strings.TrimSpace(value)
	if value == "" || strings.ContainsRune(value, 0) {
		return ""
	}
	if value == "~" || strings.HasPrefix(value, "~/") || strings.HasPrefix(value, "~\\") {
		if home, err := os.UserHomeDir(); err == nil {
			trimmed := strings.TrimPrefix(value, "~")
			trimmed = strings.TrimLeft(trimmed, "/\\")
			return filepath.Join(home, trimmed)
		}
	}
	if filepath.IsAbs(value) {
		return filepath.Clean(value)
	}
	return filepath.Join(root, value)
}

func goUsesWorkspace(directory, setting string) bool {
	if setting != "" && setting != "auto" {
		return setting != "off"
	}
	for dir := filepath.Clean(directory); ; dir = filepath.Dir(dir) {
		if info, err := os.Stat(filepath.Join(dir, "go.work")); err == nil && info.Mode().IsRegular() {
			return true
		}
		if filepath.Dir(dir) == dir {
			return false
		}
	}
}
