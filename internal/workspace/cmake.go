package workspace

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
)

// CMakeProfile configures a CMake source tree and its native build tool.
type CMakeProfile struct {
	Name, BuildType, Generator string
	Toolchain                  string
	Disabled                   bool
	CMakeArgs, BuildArgs       []string
	BuildDir                   string
	Preset                     string
	Env                        map[string]string
}

// RunCMake configures a project and optionally builds its selected profile.
// Arguments and environment are passed directly to cmake without a shell.
func (f *Folder) RunCMake(ctx context.Context, profile CMakeProfile, build bool, emit func(GoEvent)) error {
	if err := f.RequireTrust(); err != nil {
		return err
	}
	sourceDirectory, err := f.taskDirectory(".")
	if err != nil {
		return err
	}
	buildDirectory, err := f.cmakeBuildDirectory(profile.BuildDir, profile.BuildType)
	if err != nil {
		return err
	}
	environment, err := cmakeEnvironment(profile.Env)
	if err != nil {
		return err
	}
	for _, argument := range slices.Concat(profile.CMakeArgs, profile.BuildArgs) {
		if strings.ContainsRune(argument, 0) {
			return fs.ErrInvalid
		}
	}

	var configureArguments []string
	if strings.TrimSpace(profile.Preset) != "" {
		configureArguments = []string{"--preset", strings.TrimSpace(profile.Preset)}
		if !hasCompileCommandsFlag(profile.CMakeArgs) {
			configureArguments = append(configureArguments, "-DCMAKE_EXPORT_COMPILE_COMMANDS=ON")
		}
		configureArguments = append(configureArguments, profile.CMakeArgs...)
	} else {
		configureArguments = []string{"-S", ".", "-B", filepath.ToSlash(buildDirectory)}
		if profile.Generator != "" {
			configureArguments = append(configureArguments, "-G", profile.Generator)
		}
		if profile.BuildType != "" {
			configureArguments = append(configureArguments, "-DCMAKE_BUILD_TYPE="+profile.BuildType)
		}
		if !hasCompileCommandsFlag(profile.CMakeArgs) {
			configureArguments = append(configureArguments, "-DCMAKE_EXPORT_COMPILE_COMMANDS=ON")
		}
		configureArguments = append(configureArguments, profile.CMakeArgs...)
	}
	if err := runCMakeCommand(ctx, sourceDirectory, environment, configureArguments, emit); err != nil {
		return err
	}
	if !build {
		return nil
	}
	buildArguments := []string{"--build", filepath.ToSlash(buildDirectory)}
	if len(profile.BuildArgs) != 0 {
		buildArguments = append(buildArguments, "--")
		buildArguments = append(buildArguments, profile.BuildArgs...)
	}
	return runCMakeCommand(ctx, sourceDirectory, environment, buildArguments, emit)
}

func runCMakeCommand(ctx context.Context, directory string, environment, arguments []string, emit func(GoEvent)) error {
	command := procutil.CommandContext(ctx, "cmake", arguments...)
	command.Dir = directory
	command.Env = append(command.Environ(), environment...)
	return runTaskCommand(ctx, command, false, "", emit)
}

func (f *Folder) cmakeBuildDirectory(configured, buildType string) (string, error) {
	configured = strings.TrimSpace(configured)
	if configured == "" {
		buildType = strings.ToLower(strings.TrimSpace(buildType))
		if buildType == "" {
			buildType = "debug"
		}
		configured = "cmake-build-" + buildType
	}
	if !filepath.IsLocal(configured) || configured == "." || filepath.Clean(configured) != configured ||
		strings.ContainsRune(configured, 0) || strings.ContainsAny(configured, "\r\n") {
		return "", fs.ErrInvalid
	}
	segments := strings.Split(filepath.Clean(configured), string(filepath.Separator))
	root, err := f.project.open()
	if err != nil {
		return "", err
	}
	defer root.Close()
	current := ""
	for _, segment := range segments {
		if segment == "" {
			return "", fs.ErrInvalid
		}
		current = filepath.Join(current, segment)
		info, err := root.Lstat(current)
		if errors.Is(err, fs.ErrNotExist) {
			break
		}
		if err != nil {
			return "", err
		}
		if info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() {
			return "", fs.ErrInvalid
		}
	}
	return filepath.Clean(configured), nil
}

func cmakeEnvironment(values map[string]string) ([]string, error) {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	entries := make([]string, 0, len(keys))
	for _, key := range keys {
		value := values[key]
		if key == "" || strings.ContainsAny(key, "=\x00\r\n") || strings.ContainsAny(value, "\x00\r\n") {
			return nil, fs.ErrInvalid
		}
		entries = append(entries, key+"="+value)
	}
	return entries, nil
}
