package workspace

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
)

// GradleExecutionSettings selects the Gradle distribution, JVM, and Isolated Projects mode for a project run.
// Paths may be absolute or project-relative. Empty values use the project wrapper,
// Gradle on PATH and the current JAVA_HOME, respectively.
type GradleExecutionSettings struct {
	Distribution     string
	Home             string
	JVM              string
	UserHome         string
	IsolatedProjects bool
}

// RunGradle starts Gradle directly with argument and environment vectors.
func (f *Folder) RunGradle(ctx context.Context, settings GradleExecutionSettings, executable string,
	arguments []string, directory string, environment []string, encodingName string, emit func(GoEvent)) error {
	return f.RunGradleWithTerminationTimeout(ctx, settings, executable, arguments, directory, environment, encodingName, ProcessTerminationTimeout(ctx), emit)
}

// RunGradleWithTerminationTimeout starts Gradle with an explicit stop grace period.
func (f *Folder) RunGradleWithTerminationTimeout(ctx context.Context, settings GradleExecutionSettings, executable string,
	arguments []string, directory string, environment []string, encodingName string, grace time.Duration, emit func(GoEvent)) error {
	if err := f.RequireTrust(); err != nil {
		return err
	}
	if settings.Distribution != "" && settings.Distribution != "wrapper" && settings.Distribution != "local" {
		return fs.ErrInvalid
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
	if settings.JVM != "" {
		settings.JVM, err = f.gradlePath(settings.JVM, false)
		if err != nil {
			return err
		}
	}
	if settings.UserHome != "" {
		settings.UserHome, err = f.gradlePath(settings.UserHome, true)
		if err != nil {
			return err
		}
	}
	gradleUserHome := gradleUserHome(settings, environment, workingDirectory)
	commandPath, err := f.gradleCommand(settings, executable, filepath.Clean(directory), workingDirectory, gradleUserHome)
	if err != nil {
		return err
	}
	arguments = GradleArguments(settings, workingDirectory, arguments)
	cmd := procutil.CommandContext(ctx, commandPath, arguments...)
	cmd.Dir = workingDirectory
	cmd.Env = gradleEnvironment(cmd.Environ(), settings, environment)
	return runTaskCommandWithTerminationTimeout(ctx, cmd, false, encodingName, grace, emit)
}

// GradleArguments builds the effective Gradle CLI arguments, injecting
// -Dorg.gradle.unsafe.isolated-projects=true when Isolated Projects is active
// via settings or gradle.properties and not already specified in arguments.
func GradleArguments(settings GradleExecutionSettings, workingDirectory string, arguments []string) []string {
	out := make([]string, 0, len(arguments)+2)
	isolated := settings.IsolatedProjects || gradleDirIsolatedProjects(workingDirectory)
	if isolated && !hasGradleProperty(arguments, "org.gradle.unsafe.isolated-projects") {
		out = append(out, "-Dorg.gradle.unsafe.isolated-projects=true")
	}
	out = append(out, arguments...)
	return out
}

// GradleTaskArgumentsForIsolatedProjects formats task arguments for tasks, run, test, debug,
// coverage, or WAR builds, scoping to subproject (e.g. ":app:test") when provided.
func GradleTaskArgumentsForIsolatedProjects(subproject, task string, isolated bool, extra []string) []string {
	task = strings.TrimSpace(task)
	subproject = strings.TrimSpace(subproject)
	if subproject != "" && task != "" && !strings.HasPrefix(task, ":") {
		if !strings.HasPrefix(subproject, ":") {
			subproject = ":" + subproject
		}
		task = strings.TrimRight(subproject, ":") + ":" + task
	}
	var args []string
	if isolated && !hasGradleProperty(extra, "org.gradle.unsafe.isolated-projects") {
		args = append(args, "-Dorg.gradle.unsafe.isolated-projects=true")
	}
	if task != "" {
		args = append(args, task)
	}
	args = append(args, extra...)
	return args
}

func hasGradleProperty(arguments []string, name string) bool {
	prefix := "-D" + name + "="
	for _, arg := range arguments {
		if strings.HasPrefix(arg, prefix) {
			return true
		}
	}
	return false
}

func gradleDirIsolatedProjects(dir string) bool {
	if strings.TrimSpace(dir) == "" {
		return false
	}
	data, err := os.ReadFile(filepath.Join(dir, "gradle.properties"))
	if err != nil {
		return false
	}
	return parseGradleIsolatedProjectsProperty(string(data))
}

func gradlePropertiesIsolatedProjects(root *os.Root) bool {
	if root == nil {
		return false
	}
	data, err := readBoundedRootFile(root, "gradle.properties")
	if err != nil {
		return false
	}
	return parseGradleIsolatedProjectsProperty(string(data))
}

func parseGradleIsolatedProjectsProperty(content string) bool {
	for _, raw := range strings.Split(content, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "!") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			k, v, ok = strings.Cut(line, ":")
		}
		if !ok {
			continue
		}
		if strings.TrimSpace(k) == "org.gradle.unsafe.isolated-projects" {
			return strings.EqualFold(strings.TrimSpace(v), "true")
		}
	}
	return false
}

func (f *Folder) gradleCommand(settings GradleExecutionSettings, configured, projectDirectory, workingDirectory, userHome string) (string, error) {
	if configured != "gradle" && configured != "gradlew" && configured != "./gradlew" && configured != ".\\gradlew" {
		return configured, nil
	}
	if settings.Distribution == "local" {
		if settings.Home != "" {
			home, err := f.gradlePath(settings.Home, false)
			if err != nil {
				return "", err
			}
			name := "gradle"
			if runtime.GOOS == "windows" {
				name = "gradle.bat"
			}
			return filepath.Join(home, "bin", name), nil
		}
	}

	name := "gradlew"
	if runtime.GOOS == "windows" {
		name = "gradlew.bat"
	}
	if !filepath.IsLocal(projectDirectory) {
		return "", fs.ErrInvalid
	}
	root, err := f.project.open()
	if err != nil {
		return "", err
	}
	defer root.Close()
	wrapperRelative := filepath.Join(projectDirectory, name)
	wrapper := filepath.Join(workingDirectory, name)
	if info, statErr := root.Stat(wrapperRelative); statErr == nil && !info.IsDir() {
		if info, jarErr := root.Stat(filepath.Join(projectDirectory, "gradle", "wrapper", "gradle-wrapper.jar")); jarErr == nil && !info.IsDir() {
			return wrapper, nil
		} else if jarErr != nil && !errors.Is(jarErr, fs.ErrNotExist) {
			return "", jarErr
		}
		if unpacked := unpackedWrapperGradle(root, projectDirectory, userHome); unpacked != "" {
			return unpacked, nil
		}
		return wrapper, nil
	} else if statErr != nil && !errors.Is(statErr, fs.ErrNotExist) {
		return "", statErr
	}
	if install := f.pinnedGradleInstall(projectDirectory); install != "" {
		name := "gradle"
		if runtime.GOOS == "windows" {
			name = "gradle.bat"
		}
		return filepath.Join(install, "bin", name), nil
	}
	if resolved := ResolveGradleExecutable(nil); resolved != "" {
		return resolved, nil
	}
	return configured, nil
}

// ResolveGradleExecutable locates a Gradle binary via GRADLE_HOME (process or login shell)
// or the merged effective PATH + well-known tool directories.
func ResolveGradleExecutable(environment []string) string {
	names := []string{"gradle"}
	if runtime.GOOS == "windows" {
		names = []string{"gradle.bat", "gradle.cmd", "gradle.exe", "gradle"}
	}
	loginEnv := LoginShellEnv()
	for _, home := range collectEnvValues("GRADLE_HOME", environment, os.Environ(), loginEnv) {
		expanded := expandMavenPath(home, "")
		for _, sub := range []string{"bin", ""} {
			dir := expanded
			if sub != "" {
				dir = filepath.Join(expanded, sub)
			}
			for _, n := range names {
				cand := filepath.Join(dir, n)
				if fileExecutableExists(cand) {
					return filepath.Clean(cand)
				}
			}
		}
	}
	return LookupInPATH(EffectivePATH(os.Getenv("PATH")), names...)
}

// ResolveEffectiveGradleUserHome returns the effective Gradle user home directory
// respecting IDE settings, GRADLE_USER_HOME, and the default ~/.gradle location.
func ResolveEffectiveGradleUserHome(projectRoot string, settings GradleExecutionSettings) string {
	return gradleUserHome(settings, nil, projectRoot)
}

// ResolveTrustedUserGradleUserHome returns a user/IDE-level absolute Gradle user
// home directory for security-sensitive lookups (such as JDT.LS Lombok agent
// resolution). Relative paths that would resolve inside a project directory are
// ignored in favor of ~/.gradle.
func ResolveTrustedUserGradleUserHome(settings GradleExecutionSettings) string {
	expandAbsOnly := func(raw string) string {
		raw = strings.TrimSpace(raw)
		if raw == "" || strings.ContainsRune(raw, 0) {
			return ""
		}
		expanded, err := expandGradleHome(raw)
		if err != nil || !filepath.IsAbs(expanded) {
			return ""
		}
		return filepath.Clean(expanded)
	}
	if configured := expandAbsOnly(settings.UserHome); configured != "" {
		return configured
	}
	if envHome := expandAbsOnly(os.Getenv("GRADLE_USER_HOME")); envHome != "" {
		return envHome
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return ""
	}
	return filepath.Join(home, ".gradle")
}

func gradleUserHome(settings GradleExecutionSettings, environment []string, workingDirectory string) string {
	configured := settings.UserHome
	for _, entry := range environment {
		key, value, ok := strings.Cut(entry, "=")
		if ok && key == "GRADLE_USER_HOME" {
			configured = value
		}
	}
	if configured != "" {
		if name, err := expandGradleHome(configured); err == nil {
			if !filepath.IsAbs(name) {
				name = filepath.Join(workingDirectory, name)
			}
			return filepath.Clean(name)
		}
	}
	if home := os.Getenv("GRADLE_USER_HOME"); home != "" {
		if name, err := expandGradleHome(home); err == nil {
			if !filepath.IsAbs(name) {
				name = filepath.Join(workingDirectory, name)
			}
			return filepath.Clean(name)
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".gradle")
}

func expandGradleHome(name string) (string, error) {
	if name == "~" || strings.HasPrefix(name, "~/") || strings.HasPrefix(name, "~\\") {
		userHome, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(userHome, strings.TrimLeft(name[1:], "/\\")), nil
	}
	return name, nil
}

func unpackedWrapperGradle(root *os.Root, projectDirectory, userHome string) string {
	if userHome == "" {
		return ""
	}
	properties, err := fs.ReadFile(root.FS(), filepath.ToSlash(filepath.Join(projectDirectory, "gradle", "wrapper", "gradle-wrapper.properties")))
	if err != nil {
		return ""
	}
	var distributionURL string
	for _, line := range strings.Split(string(properties), "\n") {
		line = strings.TrimSpace(line)
		if value, ok := strings.CutPrefix(line, "distributionUrl="); ok {
			distributionURL = strings.ReplaceAll(value, `\:`, ":")
			break
		}
	}
	zip := filepath.Base(distributionURL)
	if !strings.HasPrefix(zip, "gradle-") || !strings.HasSuffix(zip, ".zip") {
		return ""
	}
	distribution := strings.TrimSuffix(zip, ".zip")
	distributionRoot := filepath.Join(userHome, "wrapper", "dists", distribution)
	hashes, err := os.ReadDir(distributionRoot)
	if err != nil {
		return ""
	}
	launcher := "gradle"
	if runtime.GOOS == "windows" {
		launcher = "gradle.bat"
	}
	for _, hash := range hashes {
		if !hash.IsDir() {
			continue
		}
		hashDirectory := filepath.Join(distributionRoot, hash.Name())
		if _, err := os.Stat(filepath.Join(hashDirectory, zip+".ok")); err != nil {
			continue
		}
		installations, err := os.ReadDir(hashDirectory)
		if err != nil {
			continue
		}
		for _, installation := range installations {
			if !installation.IsDir() {
				continue
			}
			candidate := filepath.Join(hashDirectory, installation.Name(), "bin", launcher)
			if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
				return candidate
			}
		}
	}
	return ""
}

func (f *Folder) gradlePath(name string, allowMissing bool) (string, error) {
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
	if !allowMissing {
		return f.taskDirectory(name)
	}
	clean := filepath.Clean(name)
	if !filepath.IsLocal(clean) {
		return "", fs.ErrInvalid
	}
	root, err := f.project.open()
	if err != nil {
		return "", err
	}
	defer root.Close()
	for candidate := clean; ; candidate = filepath.Dir(candidate) {
		directory, openErr := root.OpenRoot(candidate)
		if openErr == nil {
			directory.Close()
			return filepath.Join(f.Path, clean), nil
		}
		if !errors.Is(openErr, fs.ErrNotExist) {
			return "", openErr
		}
		if candidate == "." || filepath.Dir(candidate) == candidate {
			return "", openErr
		}
	}
}

func gradleEnvironment(base []string, settings GradleExecutionSettings, configured []string) []string {
	return EnrichSubprocessEnv(base, configured, SubprocessEnvOptions{
		PreferredJDKHome: settings.JVM,
		GradleUserHome:   settings.UserHome,
	})
}
