package workspace

import (
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

// MavenExecutionSettings configures the Maven CLI for a project run.
// Empty paths defer to Maven's standard project, user-home and environment defaults.
type MavenExecutionSettings struct {
	Home, UserSettings, LocalRepository, Toolchains string
	RunnerJRE, ActiveProfiles, Threads, DaemonHome  string
	UpdateSnapshots, Daemon, Offline, SkipTests     bool
}

// RunMaven starts Maven or Maven Daemon with argument and environment vectors.
func (f *Folder) RunMaven(ctx context.Context, settings MavenExecutionSettings, executable string,
	arguments []string, directory string, environment []string, encodingName string, emit func(GoEvent)) error {
	return f.RunMavenWithTerminationTimeout(ctx, settings, executable, arguments, directory, environment, encodingName, ProcessTerminationTimeout(ctx), emit)
}

// RunMavenWithTerminationTimeout starts Maven with an explicit stop grace period.
func (f *Folder) RunMavenWithTerminationTimeout(ctx context.Context, settings MavenExecutionSettings, executable string,
	arguments []string, directory string, environment []string, encodingName string, grace time.Duration, emit func(GoEvent)) error {
	if err := f.RequireTrust(); err != nil {
		return err
	}
	if strings.TrimSpace(executable) == "" || strings.ContainsRune(executable, 0) {
		return fs.ErrInvalid
	}
	for _, argument := range arguments {
		if strings.ContainsRune(argument, 0) {
			return fs.ErrInvalid
		}
	}
	for _, entry := range environment {
		key, _, ok := strings.Cut(entry, "=")
		if !ok || key == "" || strings.ContainsAny(entry, "\x00\r\n") {
			return fs.ErrInvalid
		}
	}

	workingDirectory, err := f.taskDirectory(directory)
	if err != nil {
		return err
	}
	settings, err = f.resolveMavenSettings(settings)
	if err != nil {
		return err
	}
	command, err := f.mavenCommand(settings, executable, filepath.Clean(directory), workingDirectory, environment)
	if err != nil {
		return err
	}
	arguments = mavenArguments(settings, arguments)
	cmd := exec.CommandContext(ctx, command, arguments...)
	cmd.Dir = workingDirectory
	cmd.Env = mavenEnvironment(cmd.Environ(), settings, environment)
	return runTaskCommandWithTerminationTimeout(ctx, cmd, false, encodingName, grace, emit)
}

func (f *Folder) resolveMavenSettings(settings MavenExecutionSettings) (MavenExecutionSettings, error) {
	paths := []*string{&settings.Home, &settings.UserSettings, &settings.LocalRepository, &settings.Toolchains,
		&settings.RunnerJRE, &settings.DaemonHome}
	for _, path := range paths {
		if strings.TrimSpace(*path) == "" {
			continue
		}
		resolved, err := f.mavenPath(*path)
		if err != nil {
			return MavenExecutionSettings{}, err
		}
		*path = resolved
	}
	return settings, nil
}

func (f *Folder) mavenPath(name string) (string, error) {
	if strings.ContainsRune(name, 0) {
		return "", fs.ErrInvalid
	}
	if name == "~" || strings.HasPrefix(name, "~/") || strings.HasPrefix(name, "~\\") {
		userHome, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		name = filepath.Join(userHome, strings.TrimLeft(name[1:], "/\\"))
	}
	if filepath.IsAbs(name) {
		return filepath.Clean(name), nil
	}
	clean := filepath.Clean(name)
	if !filepath.IsLocal(clean) {
		return "", fs.ErrInvalid
	}
	return filepath.Join(f.Path, clean), nil
}

func (f *Folder) mavenCommand(settings MavenExecutionSettings, configured, projectDirectory, workingDirectory string,
	environment []string) (string, error) {
	if settings.Daemon {
		daemonHome := settings.DaemonHome
		for _, entry := range environment {
			key, value, ok := strings.Cut(entry, "=")
			if ok && key == "MVND_HOME" {
				daemonHome = value
			}
		}
		if daemonHome == "" {
			daemonHome = os.Getenv("MVND_HOME")
		}
		if daemonHome != "" {
			resolved, err := f.mavenPath(daemonHome)
			if err != nil {
				return "", err
			}
			return filepath.Join(resolved, "bin", mavenDaemonExecutable()), nil
		}
		return "mvnd", nil
	}
	if settings.Home != "" && isDefaultMavenExecutable(configured) {
		return filepath.Join(settings.Home, "bin", mavenExecutable()), nil
	}
	if !isDefaultMavenExecutable(configured) {
		return configured, nil
	}
	if settings.Home == "" {
		wrapper, err := f.findMavenWrapper(projectDirectory)
		if err != nil {
			return "", err
		}
		if wrapper != "" {
			return filepath.Join(f.Path, filepath.FromSlash(wrapper)), nil
		}
	}
	return configured, nil
}

func (f *Folder) findMavenWrapper(projectDirectory string) (string, error) {
	if !filepath.IsLocal(projectDirectory) {
		return "", fs.ErrInvalid
	}
	root, err := f.project.open()
	if err != nil {
		return "", err
	}
	defer root.Close()
	name := "mvnw"
	if runtime.GOOS == "windows" {
		name = "mvnw.cmd"
	}
	for directory := projectDirectory; ; directory = filepath.Dir(directory) {
		candidate := filepath.ToSlash(filepath.Join(directory, name))
		info, statErr := root.Stat(candidate)
		if statErr == nil && !info.IsDir() {
			return candidate, nil
		}
		if statErr != nil && !os.IsNotExist(statErr) {
			return "", statErr
		}
		parent := filepath.Dir(directory)
		if parent == directory || !filepath.IsLocal(parent) {
			break
		}
	}
	return "", nil
}

func isDefaultMavenExecutable(executable string) bool {
	return executable == "mvn" || executable == "mvnw" || executable == "./mvnw" || executable == ".\\mvnw"
}

func mavenExecutable() string {
	if runtime.GOOS == "windows" {
		return "mvn.cmd"
	}
	return "mvn"
}

func mavenDaemonExecutable() string {
	if runtime.GOOS == "windows" {
		return "mvnd.cmd"
	}
	return "mvnd"
}

func mavenArguments(settings MavenExecutionSettings, arguments []string) []string {
	options := make([]string, 0, 12)
	if settings.Offline && !hasMavenOption(arguments, "-o", "--offline") {
		options = append(options, "-o")
	}
	if settings.SkipTests && !hasMavenProperty(arguments, "skipTests") && !slices.Contains(arguments, "-DskipTests") {
		options = append(options, "-DskipTests")
	}
	if settings.UpdateSnapshots && !hasMavenOption(arguments, "-U", "--update-snapshots") {
		options = append(options, "-U")
	}
	if threads := strings.TrimSpace(settings.Threads); ValidMavenThreadCount(threads) && !hasMavenOption(arguments, "-T", "--threads") {
		options = append(options, "-T", threads)
	}
	if settings.UserSettings != "" && !hasMavenOption(arguments, "-s", "--settings") {
		options = append(options, "-s", settings.UserSettings)
	}
	if settings.Toolchains != "" && !hasMavenOption(arguments, "-t", "--toolchains") {
		options = append(options, "-t", settings.Toolchains)
	}
	if settings.LocalRepository != "" && !hasMavenProperty(arguments, "maven.repo.local") {
		options = append(options, "-Dmaven.repo.local="+settings.LocalRepository)
	}
	if profiles := strings.TrimSpace(settings.ActiveProfiles); profiles != "" && !hasMavenOption(arguments, "-P", "--activate-profiles") {
		options = append(options, "-P", profiles)
	}
	return append(options, arguments...)
}

func hasMavenOption(arguments []string, short, long string) bool {
	for _, argument := range arguments {
		if argument == short || argument == long || strings.HasPrefix(argument, short+"=") || strings.HasPrefix(argument, long+"=") {
			return true
		}
		if !strings.HasPrefix(argument, short) || len(argument) <= len(short) {
			continue
		}
		value := argument[len(short):]
		switch short {
		case "-P":
			return true
		case "-T":
			if value[0] >= '0' && value[0] <= '9' {
				return true
			}
		case "-s", "-t":
			if strings.ContainsAny(value, `/\\`) || strings.HasPrefix(value, "~") || strings.HasPrefix(value, ".") ||
				strings.HasSuffix(strings.ToLower(value), ".xml") {
				return true
			}
		}
	}
	return false
}

func hasMavenProperty(arguments []string, name string) bool {
	prefix := "-D" + name + "="
	for _, argument := range arguments {
		if strings.HasPrefix(argument, prefix) {
			return true
		}
	}
	return false
}

// ValidMavenThreadCount reports whether value is an accepted Maven -T value.
func ValidMavenThreadCount(value string) bool {
	if value == "" {
		return false
	}
	value = strings.TrimSuffix(value, "C")
	if value == "" {
		return false
	}
	decimal := false
	validDigit := false
	for _, r := range value {
		switch {
		case r >= '0' && r <= '9':
			validDigit = true
		case r == '.' && !decimal:
			decimal = true
		default:
			return false
		}
	}
	if !validDigit || value[0] == '.' || value[len(value)-1] == '.' {
		return false
	}
	count, err := strconv.ParseFloat(value, 64)
	return err == nil && count > 0
}

func mavenEnvironment(base []string, settings MavenExecutionSettings, configured []string) []string {
	values := make(map[string]string, len(base)+len(configured)+1)
	configuredKeys := make(map[string]bool, len(configured))
	for _, entry := range base {
		key, value, ok := strings.Cut(entry, "=")
		if ok {
			values[key] = value
		}
	}
	for _, entry := range configured {
		key, value, _ := strings.Cut(entry, "=")
		values[key] = value
		configuredKeys[key] = true
	}
	if settings.RunnerJRE != "" && !configuredKeys["JAVA_HOME"] {
		values["JAVA_HOME"] = settings.RunnerJRE
	}
	if javaHome := values["JAVA_HOME"]; javaHome != "" {
		values["PATH"] = filepath.Join(javaHome, "bin") + string(filepath.ListSeparator) + values["PATH"]
	}
	if !strings.Contains(values["MAVEN_OPTS"], "-Dfile.encoding=") {
		if existing := strings.TrimSpace(values["MAVEN_OPTS"]); existing != "" {
			values["MAVEN_OPTS"] = existing + " -Dfile.encoding=UTF-8"
		} else {
			values["MAVEN_OPTS"] = "-Dfile.encoding=UTF-8"
		}
	}
	result := make([]string, 0, len(values))
	for key, value := range values {
		result = append(result, key+"="+value)
	}
	return result
}
