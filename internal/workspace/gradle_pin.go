package workspace

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

var gradleVersionFiles = [...]string{
	"mise.local.toml",
	".mise.local.toml",
	"mise.toml",
	".mise.toml",
	"mise/config.toml",
	".mise/config.toml",
	".config/mise.toml",
	".config/mise/config.toml",
	".tool-versions",
}

func (f *Folder) pinnedGradleInstall(projectDirectory string) string {
	root, err := f.project.open()
	if err != nil {
		return ""
	}
	defer root.Close()
	version := pinnedGradleVersion(root, projectDirectory)
	if version == "" {
		return ""
	}
	return resolveGradleInstall(version, gradleManagerDirectories(), filepath.Join(f.Path, projectDirectory))
}

func pinnedGradleVersion(root *os.Root, projectDirectory string) string {
	directory := filepath.Clean(projectDirectory)
	if !filepath.IsLocal(directory) {
		return ""
	}
	for {
		for _, name := range gradleVersionFiles {
			path := filepath.ToSlash(filepath.Join(directory, name))
			contents, err := fs.ReadFile(root.FS(), path)
			if err != nil {
				continue
			}
			if version := gradleVersionFromConfig(string(contents), name); version != "" {
				return version
			}
		}
		parent := filepath.Dir(directory)
		if parent == directory || !filepath.IsLocal(parent) {
			break
		}
		directory = parent
	}
	if contents, ok := globalGradleConfig(); ok {
		return gradleVersionFromConfig(string(contents), "config.toml")
	}
	return ""
}

func globalGradleConfig() ([]byte, bool) {
	if path := os.Getenv("MISE_GLOBAL_CONFIG_FILE"); path != "" {
		contents, err := os.ReadFile(path)
		return contents, err == nil
	}
	directory := os.Getenv("MISE_CONFIG_DIR")
	if directory == "" {
		if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
			directory = filepath.Join(xdg, "mise")
		} else if home, err := os.UserHomeDir(); err == nil {
			directory = filepath.Join(home, ".config", "mise")
		}
	}
	if directory == "" {
		return nil, false
	}
	contents, err := os.ReadFile(filepath.Join(directory, "config.toml"))
	return contents, err == nil
}

func gradleVersionFromConfig(contents, filename string) string {
	if filepath.Base(filename) == ".tool-versions" {
		for _, line := range strings.Split(contents, "\n") {
			line, _, _ = strings.Cut(line, "#")
			fields := strings.Fields(line)
			if len(fields) > 1 && isGradleToolName(fields[0]) {
				return fields[1]
			}
		}
		return ""
	}
	var configuration struct {
		Tools map[string]any `toml:"tools"`
	}
	if err := toml.Unmarshal([]byte(contents), &configuration); err != nil {
		return ""
	}
	for name, value := range configuration.Tools {
		if !isGradleToolName(name) {
			continue
		}
		switch value := value.(type) {
		case string:
			return strings.TrimSpace(value)
		case []any:
			if len(value) > 0 {
				if version, ok := value[0].(string); ok {
					return strings.TrimSpace(version)
				}
			}
		case map[string]any:
			if version, ok := value["version"].(string); ok {
				return strings.TrimSpace(version)
			}
		}
	}
	return ""
}

func isGradleToolName(name string) bool {
	if separator := strings.LastIndexByte(name, ':'); separator >= 0 {
		name = name[separator+1:]
	}
	if separator := strings.LastIndexByte(name, '/'); separator >= 0 {
		name = name[separator+1:]
	}
	return name == "gradle"
}

func gradleManagerDirectories() []string {
	home, _ := os.UserHomeDir()
	mise := os.Getenv("MISE_DATA_DIR")
	if mise == "" {
		if xdg := os.Getenv("XDG_DATA_HOME"); xdg != "" {
			mise = filepath.Join(xdg, "mise")
		} else if runtime.GOOS == "windows" {
			if local := os.Getenv("LOCALAPPDATA"); local != "" {
				mise = filepath.Join(local, "mise")
			}
		} else if home != "" {
			mise = filepath.Join(home, ".local", "share", "mise")
		}
	}
	asdf := os.Getenv("ASDF_DATA_DIR")
	if asdf == "" && home != "" {
		asdf = filepath.Join(home, ".asdf")
	}
	var directories []string
	for _, directory := range []string{mise, asdf} {
		if directory != "" {
			directories = append(directories, directory)
		}
	}
	return directories
}

func resolveGradleInstall(version string, managerDirectories []string, projectDirectory string) string {
	if path, ok := strings.CutPrefix(version, "path:"); ok {
		path = strings.TrimSpace(path)
		if !filepath.IsAbs(path) {
			path = filepath.Join(projectDirectory, path)
		}
		if info, err := os.Stat(path); err == nil && info.IsDir() {
			return path
		}
		return ""
	}
	for _, manager := range managerDirectories {
		installRoot := filepath.Join(manager, "installs", "gradle")
		if info, err := os.Stat(filepath.Join(installRoot, version)); err == nil && info.IsDir() {
			return filepath.Join(installRoot, version)
		}
		entries, err := os.ReadDir(installRoot)
		if err != nil {
			continue
		}
		best := ""
		for _, entry := range entries {
			path := filepath.Join(installRoot, entry.Name())
			info, err := os.Stat(path)
			if err != nil || !info.IsDir() {
				continue
			}
			if version != "latest" && !gradleVersionMatches(entry.Name(), version) {
				continue
			}
			if best == "" || compareGradleVersions(entry.Name(), filepath.Base(best)) > 0 {
				best = path
			}
		}
		if best != "" {
			return best
		}
	}
	return ""
}

func gradleVersionMatches(name, version string) bool {
	if name == version {
		return true
	}
	remainder, ok := strings.CutPrefix(name, version)
	return ok && remainder != "" && strings.ContainsRune(".-+_", rune(remainder[0]))
}

func compareGradleVersions(left, right string) int {
	leftParts, rightParts := numericGradleVersion(left), numericGradleVersion(right)
	for index := 0; index < len(leftParts) && index < len(rightParts); index++ {
		if leftParts[index] < rightParts[index] {
			return -1
		}
		if leftParts[index] > rightParts[index] {
			return 1
		}
	}
	if len(leftParts) < len(rightParts) {
		return -1
	}
	if len(leftParts) > len(rightParts) {
		return 1
	}
	return strings.Compare(left, right)
}

func numericGradleVersion(version string) []int {
	var parts []int
	for _, part := range strings.FieldsFunc(version, func(r rune) bool { return r < '0' || r > '9' }) {
		value, err := strconv.Atoi(part)
		if err == nil {
			parts = append(parts, value)
		}
	}
	return parts
}
