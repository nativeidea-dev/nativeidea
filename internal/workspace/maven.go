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
	if strings.ContainsAny(settings.ActiveProfiles, "\x00\r\n") {
		return fs.ErrInvalid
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
	if strings.TrimSpace(settings.RunnerJRE) == "" {
		if _, explicitEnvJDK := LookupEnvSlice(environment, "JAVA_HOME"); !explicitEnvJDK {
			if target := f.DetectProjectJavaTarget(settings.LocalRepository); target.TargetMajor > 0 {
				if res, resErr := ResolveProjectJDKForTarget("", target.TargetMajor, target.PreferredJDKName, JavaSDKDiscoveryOptions{}); resErr == nil {
					settings.RunnerJRE = res.SDK.Home
					if res.Warning != "" && emit != nil {
						emit(GoEvent{Action: "output", Stream: GoStderr, Output: "[NativeIDEA] " + res.Warning + "\n"})
					}
				}
			}
		}
	}
	settings, err = f.resolveMavenSettings(settings)
	if err != nil {
		return err
	}
	resolved, err := f.resolveMavenCommand(settings, executable, filepath.Clean(directory), workingDirectory, environment)
	if err != nil {
		return err
	}
	arguments = mavenArguments(settings, arguments)
	cmd := exec.CommandContext(ctx, resolved.Executable, arguments...)
	cmd.Dir = workingDirectory
	cmd.Env = mavenEnvironmentWithResolved(cmd.Environ(), settings, resolved, environment)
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

func (f *Folder) resolveMavenCommand(settings MavenExecutionSettings, configured, projectDirectory, workingDirectory string,
	environment []string) (ResolvedMaven, error) {
	return ResolveMaven(MavenResolveOptions{
		Settings:    settings,
		Configured:  configured,
		ProjectRoot: f.Path,
		WorkingDir:  workingDirectory,
		Environment: environment,
		WrapperFinder: func() (string, error) {
			wrapper, err := f.findMavenWrapper(projectDirectory)
			if err != nil || wrapper == "" {
				return "", err
			}
			return filepath.Join(f.Path, filepath.FromSlash(wrapper)), nil
		},
	})
}

func (f *Folder) mavenCommand(settings MavenExecutionSettings, configured, projectDirectory, workingDirectory string,
	environment []string) (string, error) {
	resolved, err := f.resolveMavenCommand(settings, configured, projectDirectory, workingDirectory, environment)
	if err != nil {
		return "", err
	}
	return resolved.Executable, nil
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
	switch strings.ToLower(strings.TrimSpace(executable)) {
	case "", "mvn", "mvn.cmd", "mvn.bat", "mvnw", "./mvnw", `.\mvnw`, "mvnw.cmd", "./mvnw.cmd", `.\mvnw.cmd`:
		return true
	default:
		return false
	}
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
	exact := "-D" + name
	prefix := exact + "="
	for _, argument := range arguments {
		if argument == exact || strings.HasPrefix(argument, prefix) {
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
	return mavenEnvironmentWithResolved(base, settings, ResolvedMaven{}, configured)
}

func mavenEnvironmentWithResolved(base []string, settings MavenExecutionSettings, resolved ResolvedMaven, configured []string) []string {
	enriched := EnrichSubprocessEnv(base, configured, SubprocessEnvOptions{
		PreferredJDKHome: settings.RunnerJRE,
		ResolvedMaven:    resolved,
	})
	// Ensure UTF-8 encoding in MAVEN_OPTS unless already explicitly configured.
	mavenOptsIdx := -1
	mavenOptsVal := ""
	for i, entry := range enriched {
		if k, v, ok := strings.Cut(entry, "="); ok && envKeyEqual(k, "MAVEN_OPTS") {
			mavenOptsIdx = i
			mavenOptsVal = v
			break
		}
	}
	if !strings.Contains(mavenOptsVal, "-Dfile.encoding=") {
		next := "-Dfile.encoding=UTF-8"
		if existing := strings.TrimSpace(mavenOptsVal); existing != "" {
			next = existing + " -Dfile.encoding=UTF-8"
		}
		if mavenOptsIdx >= 0 {
			enriched[mavenOptsIdx] = "MAVEN_OPTS=" + next
		} else {
			enriched = append(enriched, "MAVEN_OPTS="+next)
		}
	}
	return enriched
}
