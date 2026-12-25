package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
)

// RunTargetKind identifies the host that receives a run configuration.
type RunTargetKind string

const (
	RunTargetSSH     RunTargetKind = "ssh"
	RunTargetDocker  RunTargetKind = "docker"
	RunTargetCompose RunTargetKind = "compose"
	RunTargetWSL     RunTargetKind = "wsl"
)

// RunTarget mirrors the Build, Execution, Deployment > Run Targets settings.
// Empty interpreter fields use the target's PATH.
type RunTarget struct {
	Kind             RunTargetKind         `json:"kind"`
	ID               string                `json:"id"`
	Name             string                `json:"name"`
	SSHConfig        string                `json:"sshConfig,omitempty"`
	SSHProfileID     string                `json:"sshProfileId,omitempty"`
	SSHProfile       *SSHProfileCredential `json:"-"`
	ProjectRoot      string                `json:"projectRoot,omitempty"`
	SyncBeforeRun    bool                  `json:"syncBeforeRun"`
	Python           string                `json:"python,omitempty"`
	Node             string                `json:"node,omitempty"`
	Java             string                `json:"java,omitempty"`
	PHP              string                `json:"php,omitempty"`
	DockerConnection string                `json:"dockerConnection,omitempty"`
	Image            string                `json:"image,omitempty"`
	ComposeFiles     []string              `json:"composeFiles,omitempty"`
	Service          string                `json:"service,omitempty"`
	ContainerRoot    string                `json:"containerRoot,omitempty"`
	Ports            []string              `json:"ports,omitempty"`
	RunOptions       string                `json:"runOptions,omitempty"`
	ImageUser        bool                  `json:"imageUser"`
	WSLDistro        string                `json:"wslDistro,omitempty"`
}

// RunTargetSet is the list and default selected by a Run Targets scope.
//
// RunTargetsSettings keeps Targets and Default at the top level for backwards
// compatibility with the first NativeIDEA implementation. Projects contains
// the project-scoped overrides used by the Run Targets settings page.
type RunTargetSet struct {
	Targets []RunTarget `json:"targets"`
	Default string      `json:"default,omitempty"`
}

type RunTargetsSettings struct {
	Targets  []RunTarget             `json:"targets"`
	Default  string                  `json:"default,omitempty"`
	Projects map[string]RunTargetSet `json:"projects,omitempty"`
}

func DefaultRunTargetsSettings() RunTargetsSettings {
	return RunTargetsSettings{Targets: []RunTarget{}}
}

func NormalizeRunTarget(target RunTarget) RunTarget {
	if target.Kind != RunTargetSSH && target.Kind != RunTargetDocker && target.Kind != RunTargetCompose && target.Kind != RunTargetWSL {
		target.Kind = RunTargetSSH
	}
	target.ID = strings.TrimSpace(target.ID)
	target.Name = strings.TrimSpace(target.Name)
	target.SSHConfig = strings.TrimSpace(target.SSHConfig)
	target.SSHProfileID = strings.TrimSpace(target.SSHProfileID)
	target.ProjectRoot = strings.TrimSpace(target.ProjectRoot)
	target.Python = strings.TrimSpace(target.Python)
	target.Node = strings.TrimSpace(target.Node)
	target.Java = strings.TrimSpace(target.Java)
	target.PHP = strings.TrimSpace(target.PHP)
	target.DockerConnection = strings.TrimSpace(target.DockerConnection)
	target.Image = strings.TrimSpace(target.Image)
	target.Service = strings.TrimSpace(target.Service)
	target.ContainerRoot = strings.TrimSpace(target.ContainerRoot)
	target.RunOptions = strings.TrimSpace(target.RunOptions)
	target.WSLDistro = strings.TrimSpace(target.WSLDistro)
	target.ComposeFiles = cleanRunTargetStrings(target.ComposeFiles)
	target.Ports = cleanRunTargetStrings(target.Ports)
	return target
}

func NormalizeRunTargetsSettings(settings RunTargetsSettings) RunTargetsSettings {
	global := NormalizeRunTargetSet(RunTargetSet{Targets: settings.Targets, Default: settings.Default})
	settings.Targets, settings.Default = global.Targets, global.Default
	settings.Projects = maps.Clone(settings.Projects)
	if settings.Projects == nil {
		settings.Projects = make(map[string]RunTargetSet)
	}
	for root, project := range settings.Projects {
		settings.Projects[root] = NormalizeRunTargetSet(project)
	}
	return settings
}

// NormalizeRunTargetSet trims fields, repairs ids and keeps the default id as
// an opaque value so Settings can show a missing target for user repair.
func NormalizeRunTargetSet(set RunTargetSet) RunTargetSet {
	set.Targets = slices.Clone(set.Targets)
	seen := make(map[string]struct{}, len(set.Targets))
	for index := range set.Targets {
		target := NormalizeRunTarget(set.Targets[index])
		if target.ID == "" {
			target.ID = fmt.Sprintf("target-%d", index+1)
		}
		base := target.ID
		for suffix := 2; ; suffix++ {
			if _, exists := seen[target.ID]; !exists {
				break
			}
			target.ID = fmt.Sprintf("%s-%d", base, suffix)
		}
		seen[target.ID] = struct{}{}
		if target.Name == "" {
			target.Name = target.ID
		}
		set.Targets[index] = target
	}
	set.Default = strings.TrimSpace(set.Default)
	return set
}

func CloneRunTargetsSettings(settings RunTargetsSettings) RunTargetsSettings {
	settings = NormalizeRunTargetsSettings(settings)
	settings.Targets = cloneRunTargets(settings.Targets)
	for root, project := range settings.Projects {
		project.Targets = cloneRunTargets(project.Targets)
		settings.Projects[root] = project
	}
	return settings
}

func CloneRunTargetSet(set RunTargetSet) RunTargetSet {
	set = NormalizeRunTargetSet(set)
	set.Targets = cloneRunTargets(set.Targets)
	return set
}

// EffectiveRunTargetSet returns the project's target set when one is saved,
// falling back to the global set otherwise.
func EffectiveRunTargetSet(settings RunTargetsSettings, projectRoot string) RunTargetSet {
	settings = NormalizeRunTargetsSettings(settings)
	if projectRoot != "" {
		if project, ok := settings.Projects[projectRoot]; ok {
			return CloneRunTargetSet(project)
		}
	}
	return CloneRunTargetSet(RunTargetSet{Targets: settings.Targets, Default: settings.Default})
}

func cloneRunTargets(targets []RunTarget) []RunTarget {
	targets = slices.Clone(targets)
	for index := range targets {
		targets[index].ComposeFiles = slices.Clone(targets[index].ComposeFiles)
		targets[index].Ports = slices.Clone(targets[index].Ports)
	}
	return targets
}

func cleanRunTargetStrings(values []string) []string {
	clean := make([]string, 0, len(values))
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			clean = append(clean, value)
		}
	}
	return clean
}

// RunGoOnTarget runs a Go task through SSH, Docker or Docker Compose. It uses
// direct argv construction for local tools and a quoted command only inside
// the remote SSH shell.
func (f *Folder) RunGoOnTarget(ctx context.Context, task GoTask, target RunTarget, emit func(GoEvent)) error {
	if err := f.RequireTrust(); err != nil {
		return err
	}
	target = NormalizeRunTarget(target)
	args, environment, directory, err := f.remoteGoCommand(task)
	if err != nil {
		return err
	}
	switch target.Kind {
	case RunTargetSSH:
		return f.runGoSSH(ctx, task, target, args, environment, directory, emit)
	case RunTargetDocker:
		return f.runGoDocker(ctx, task, target, args, environment, directory, emit)
	case RunTargetCompose:
		return f.runGoCompose(ctx, task, target, args, environment, directory, emit)
	case RunTargetWSL:
		return f.runGoWSL(ctx, task, target, args, environment, directory, emit)
	default:
		return errors.New("unsupported run target")
	}
}

func wslGoCommandArgs(target RunTarget, workDir string, goArgs, environment []string) ([]string, error) {
	distro := strings.TrimSpace(target.WSLDistro)
	if distro != "" {
		if err := ValidateWSLDistroName(distro); err != nil {
			return nil, err
		}
	}
	if strings.ContainsAny(workDir, "\r\n\x00") {
		return nil, errors.New("WSL project folder contains an invalid character")
	}
	cmdArgs := make([]string, 0, len(goArgs)+len(environment)+8)
	if distro != "" {
		cmdArgs = append(cmdArgs, "-d", distro)
	}
	if workDir != "" {
		cmdArgs = append(cmdArgs, "--cd", workDir)
	}
	cmdArgs = append(cmdArgs, "--")
	if len(environment) > 0 {
		cmdArgs = append(cmdArgs, "env")
		cmdArgs = append(cmdArgs, environment...)
	}
	cmdArgs = append(cmdArgs, "go")
	cmdArgs = append(cmdArgs, goArgs...)
	return cmdArgs, nil
}

func (f *Folder) runGoWSL(ctx context.Context, task GoTask, target RunTarget, args, environment []string, directory string, emit func(GoEvent)) error {
	if runtime.GOOS != "windows" {
		return errors.New("WSL run targets require Windows")
	}
	wslRoot := strings.TrimSpace(target.ProjectRoot)
	if wslRoot == "" {
		wslRoot = f.Path
	}
	workDir := wslRoot
	if directory != "" && directory != "." {
		workDir = joinRemotePath(wslRoot, directory)
	}
	cmdArgs, err := wslGoCommandArgs(target, workDir, args, environment)
	if err != nil {
		return err
	}
	return runExternalTask(ctx, f.Path, "wsl.exe", cmdArgs, nil, nil,
		task.Kind == GoTest, task.OutputEncoding, emit)
}

func (f *Folder) remoteGoCommand(task GoTask) ([]string, []string, string, error) {
	if task.OutputDirectory != "" {
		return nil, nil, "", errors.New("output directories are not supported on a remote run target")
	}
	directory := task.workingDirectory()
	if strings.TrimSpace(directory) == "" {
		directory = "."
	}
	if _, err := f.taskDirectory(directory); err != nil {
		return nil, nil, "", err
	}
	tool := f.GoSettings().Config(f.Path, directory)
	targets, err := f.goTaskTargets(task, tool.Env["GOWORK"])
	if err != nil {
		return nil, nil, "", err
	}
	flags := task.buildFlags(tool)
	args := []string{}
	switch task.Kind {
	case GoRun:
		args = append(args, "run")
		args = append(args, flags...)
		args = append(args, targets...)
		args = append(args, task.Arguments...)
	case GoBuild:
		args = append(args, "build")
		if task.Rebuild {
			args = append(args, "-a")
		}
		args = append(args, flags...)
		args = append(args, targets...)
		args = append(args, task.Arguments...)
	case GoTest:
		args = append(args, "test", "-json")
		if task.Test != "" {
			args = append(args, "-run", task.Test)
		}
		args = append(args, flags...)
		args = append(args, targets...)
		if task.TestProgramArgs && len(task.Arguments) > 0 {
			args = append(args, "-args")
		}
		args = append(args, task.Arguments...)
	default:
		return nil, nil, "", errors.New("unsupported Go task")
	}
	return args, slices.Clone(task.Environment), directory, nil
}

func (f *Folder) runGoSSH(ctx context.Context, task GoTask, target RunTarget, args, environment []string, directory string, emit func(GoEvent)) error {
	if target.SSHProfile != nil {
		return f.runGoSSHProfile(ctx, task, target, args, environment, directory, emit)
	}
	destination := strings.TrimSpace(target.SSHConfig)
	if destination == "" || strings.ContainsAny(destination, "\r\n\x00") {
		return errors.New("SSH configuration is required")
	}
	remoteRoot := strings.TrimSpace(target.ProjectRoot)
	if remoteRoot == "" {
		remoteRoot = "~/" + runTargetProjectName(f.Path)
	}
	if strings.ContainsAny(remoteRoot, "\r\n\x00") {
		return errors.New("project folder on target contains an invalid character")
	}
	if target.SyncBeforeRun {
		mkdir := strings.Join([]string{shellQuote("mkdir"), shellQuote("-p"), shellPath(remoteRoot)}, " ")
		if err := runExternal(ctx, f.Path, "ssh", []string{"--", destination, mkdir}, emit); err != nil {
			return err
		}
		syncArgs := []string{"-az"}
		for _, excluded := range runTargetSyncExcludes {
			syncArgs = append(syncArgs, "--exclude", excluded)
		}
		syncArgs = append(syncArgs, "--", f.Path+string(os.PathSeparator), destination+":"+remoteRoot+"/")
		if err := runExternal(ctx, f.Path, "rsync", syncArgs, emit); err != nil {
			return err
		}
	}
	remoteDirectory := joinRemotePath(remoteRoot, directory)
	line := remoteCommandLine(remoteDirectory, environment, "go", args)
	displayLine := remoteCommandLine(remoteDirectory, nil, "go", args)
	return runExternalTask(ctx, f.Path, "ssh", []string{"--", destination, line}, nil,
		[]string{"--", destination, displayLine}, false, "", emit)
}

func (f *Folder) runGoDocker(ctx context.Context, task GoTask, target RunTarget, args, environment []string, directory string, emit func(GoEvent)) error {
	if strings.TrimSpace(target.Image) == "" {
		return errors.New("Docker image is required")
	}
	if err := validateDockerConnection(ctx, target.DockerConnection); err != nil {
		return err
	}
	containerRoot := target.ContainerRoot
	if containerRoot == "" {
		containerRoot = "/workspaces/" + runTargetProjectName(f.Path)
	}
	if !strings.HasPrefix(containerRoot, "/") || strings.ContainsAny(containerRoot, "\r\n\x00") {
		return errors.New("Docker container folder must be an absolute path")
	}
	command := []string{"run", "--rm", "--interactive", "--init", "--volume", filepath.ToSlash(f.Path) + ":" + containerRoot,
		"--workdir", joinRemotePath(containerRoot, directory)}
	if target.DockerConnection != "" {
		command = append([]string{"--context", target.DockerConnection}, command...)
	}
	environmentArgs, processEnvironment, err := containerEnvironment(environment)
	if err != nil {
		return err
	}
	command = append(command, environmentArgs...)
	for _, port := range target.Ports {
		if !validPublishedPort(port) {
			return fmt.Errorf("invalid published port %q", port)
		}
		command = append(command, "--publish", port)
	}
	if user, ok := projectOwner(f.Path); ok && !target.ImageUser {
		command = append(command, "--user", user)
	}
	options, err := parseTargetRunOptions(target.RunOptions)
	if err != nil {
		return err
	}
	command = append(command, options...)
	command = append(command, target.Image, "go")
	command = append(command, args...)
	return runExternalTask(ctx, f.Path, dockerExecutable(), command, processEnvironment, nil,
		task.Kind == GoTest, task.OutputEncoding, emit)
}

func (f *Folder) runGoCompose(ctx context.Context, task GoTask, target RunTarget, args, environment []string, directory string, emit func(GoEvent)) error {
	if strings.TrimSpace(target.Service) == "" {
		return errors.New("Compose service is required")
	}
	if err := validateDockerConnection(ctx, target.DockerConnection); err != nil {
		return err
	}
	composeFiles, err := f.composeFiles(target.ComposeFiles)
	if err != nil {
		return err
	}
	containerRoot := strings.TrimSpace(target.ContainerRoot)
	if containerRoot == "" {
		config, configErr := f.composeConfig(ctx, target.DockerConnection, composeFiles, emit)
		if configErr != nil {
			return configErr
		}
		containerRoot, configErr = composeContainerRoot(config, target.Service, f.Path)
		if configErr != nil {
			return configErr
		}
	}
	if !strings.HasPrefix(containerRoot, "/") || strings.ContainsAny(containerRoot, "\r\n\x00") {
		return errors.New("Compose container folder must be an absolute path")
	}
	command := []string{}
	if target.DockerConnection != "" {
		command = append(command, "--context", target.DockerConnection)
	}
	command = append(command, "compose")
	for _, file := range composeFiles {
		command = append(command, "--file", file)
	}
	command = append(command, "run", "--rm")
	command = append(command, "--no-TTY")
	command = append(command, "--workdir", joinRemotePath(containerRoot, directory))
	environmentArgs, processEnvironment, err := containerEnvironment(environment)
	if err != nil {
		return err
	}
	command = append(command, environmentArgs...)
	for _, port := range target.Ports {
		if !validPublishedPort(port) {
			return fmt.Errorf("invalid published port %q", port)
		}
		command = append(command, "--publish", port)
	}
	if user, ok := projectOwner(f.Path); ok && !target.ImageUser {
		command = append(command, "--user", user)
	}
	options, err := parseTargetRunOptions(target.RunOptions)
	if err != nil {
		return err
	}
	command = append(command, options...)
	command = append(command, target.Service, "go")
	command = append(command, args...)
	return runExternalTask(ctx, f.Path, dockerExecutable(), command, processEnvironment, nil,
		task.Kind == GoTest, task.OutputEncoding, emit)
}

func (f *Folder) composeFiles(files []string) ([]string, error) {
	projectRoot, err := filepath.Abs(f.Path)
	if err != nil {
		return nil, err
	}
	projectRoot = filepath.Clean(projectRoot)
	canonicalRoot, err := filepath.EvalSymlinks(projectRoot)
	if err != nil {
		return nil, err
	}
	resolved := make([]string, 0, len(files))
	for _, file := range files {
		file = strings.TrimSpace(file)
		if file == "" {
			continue
		}
		if strings.ContainsAny(file, "\r\n\x00") {
			return nil, fmt.Errorf("Compose file contains an invalid character: %q", file)
		}
		clean := filepath.Clean(file)
		if filepath.IsAbs(clean) || !filepath.IsLocal(clean) {
			return nil, fmt.Errorf("Compose file must be inside the project: %q", file)
		}
		candidate := filepath.Join(projectRoot, clean)
		canonical, err := resolveExistingPath(candidate)
		if err != nil {
			return nil, fmt.Errorf("cannot resolve Compose file %q: %w", file, err)
		}
		if !pathWithinRoot(canonical, canonicalRoot) {
			return nil, fmt.Errorf("Compose file must be inside the project: %q", file)
		}
		resolved = append(resolved, candidate)
	}
	return resolved, nil
}

// resolveExistingPath evaluates all existing path components, preserving any
// trailing components that have not been created yet. This lets Compose report
// its own missing-file error while still rejecting a symlink that escapes the
// project root.
func resolveExistingPath(path string) (string, error) {
	path = filepath.Clean(path)
	current := path
	var suffix []string
	for {
		if _, err := os.Lstat(current); err == nil {
			resolved, err := filepath.EvalSymlinks(current)
			if err != nil {
				return "", err
			}
			for index := len(suffix) - 1; index >= 0; index-- {
				resolved = filepath.Join(resolved, suffix[index])
			}
			return filepath.Clean(resolved), nil
		} else if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(current)
		if parent == current {
			return "", fs.ErrNotExist
		}
		suffix = append(suffix, filepath.Base(current))
		current = parent
	}
}

func pathWithinRoot(path, root string) bool {
	relative, err := filepath.Rel(root, path)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(os.PathSeparator)) && filepath.IsLocal(relative)
}

func (f *Folder) composeConfig(ctx context.Context, connection string, files []string, emit func(GoEvent)) (string, error) {
	command := []string{}
	if connection != "" {
		command = append(command, "--context", connection)
	}
	command = append(command, "compose")
	for _, file := range files {
		command = append(command, "--file", file)
	}
	command = append(command, "config", "--format", "json")
	emit(GoEvent{Action: "command", Output: renderTaskCommand(append([]string{dockerExecutable()}, command...))})
	commandContext, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := procutil.CommandContext(commandContext, dockerExecutable(), command...)
	cmd.Dir = f.Path
	output, err := cmd.Output()
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			message := strings.TrimSpace(string(exitErr.Stderr))
			if message != "" {
				return "", fmt.Errorf("docker compose config failed: %s", message)
			}
		}
		return "", fmt.Errorf("docker compose config failed: %w", err)
	}
	return string(output), nil
}

func composeContainerRoot(configJSON, service, projectRoot string) (string, error) {
	var model struct {
		Services map[string]struct {
			Volumes []struct {
				Type   string `json:"type"`
				Source string `json:"source"`
				Target string `json:"target"`
			} `json:"volumes"`
		} `json:"services"`
	}
	if err := json.Unmarshal([]byte(configJSON), &model); err != nil {
		return "", fmt.Errorf("cannot read docker compose config: %w", err)
	}
	serviceConfig, ok := model.Services[service]
	if !ok {
		return "", fmt.Errorf("Compose files have no service %q", service)
	}
	root, err := filepath.Abs(projectRoot)
	if err != nil {
		return "", err
	}
	root = filepath.Clean(root)
	bestDepth := -1
	best := ""
	for _, volume := range serviceConfig.Volumes {
		if volume.Type != "bind" || volume.Source == "" || volume.Target == "" {
			continue
		}
		source, err := filepath.Abs(volume.Source)
		if err != nil {
			continue
		}
		source = filepath.Clean(source)
		relative, err := filepath.Rel(source, root)
		if err != nil || !filepath.IsLocal(relative) {
			continue
		}
		if relative == ".." || strings.HasPrefix(relative, ".."+string(os.PathSeparator)) {
			continue
		}
		depth := len(filepath.VolumeName(source))
		for _, part := range strings.FieldsFunc(filepath.ToSlash(source), func(r rune) bool { return r == '/' }) {
			if part != "" {
				depth++
			}
		}
		if depth <= bestDepth {
			continue
		}
		target := strings.TrimRight(filepath.ToSlash(volume.Target), "/")
		relative = filepath.ToSlash(relative)
		switch {
		case relative == "." && target == "":
			best = "/"
		case relative == ".":
			best = target
		case target == "":
			best = "/" + relative
		default:
			best = target + "/" + relative
		}
		bestDepth = depth
	}
	if bestDepth < 0 {
		return "", fmt.Errorf("Compose service %q does not mount the project folder", service)
	}
	return filepath.ToSlash(best), nil
}

func dockerExecutable() string {
	if path, err := exec.LookPath("docker"); err == nil {
		return path
	}
	return "docker"
}

var runTargetSyncExcludes = []string{".git", ".svn", ".hg", ".idea", ".nativeidea", ".DS_Store", "*.pyc", "__pycache__"}

func runTargetProjectName(path string) string {
	name := filepath.Base(filepath.Clean(path))
	var builder strings.Builder
	for _, character := range name {
		if (character >= 'a' && character <= 'z') || (character >= 'A' && character <= 'Z') ||
			(character >= '0' && character <= '9') || character == '_' || character == '-' || character == '.' {
			builder.WriteRune(character)
		} else {
			builder.WriteByte('-')
		}
	}
	if builder.Len() == 0 || builder.String() == "." || builder.String() == ".." {
		return "project"
	}
	return builder.String()
}

func validateDockerConnection(ctx context.Context, connection string) error {
	connection = strings.TrimSpace(connection)
	if strings.ContainsAny(connection, "\r\n\x00") {
		return errors.New("Docker connection contains an invalid character")
	}
	if strings.Contains(connection, "://") {
		return errors.New("Docker connection must be a Docker context name")
	}
	contextName := connection
	if contextName == "" {
		contextName = strings.TrimSpace(os.Getenv("DOCKER_CONTEXT"))
	}
	host := strings.TrimSpace(os.Getenv("DOCKER_HOST"))
	if contextName != "" || host == "" {
		args := []string{"context", "inspect", "--format", "{{.Endpoints.docker.Host}}"}
		if contextName != "" {
			args = append(args, contextName)
		}
		command := procutil.CommandContext(ctx, dockerExecutable(), args...)
		output, err := command.Output()
		if err != nil {
			if contextName == "" {
				return fmt.Errorf("cannot inspect the active Docker context: %w", err)
			}
			return fmt.Errorf("cannot inspect Docker connection %q: %w", contextName, err)
		}
		host = strings.TrimSpace(string(output))
	}
	if daemonURLIsLocal(host) {
		return nil
	}
	return fmt.Errorf("Docker connection %q uses a remote daemon. Run targets require a local Docker daemon", contextName)
}

func daemonURLIsLocal(value string) bool {
	value = strings.TrimSpace(value)
	if value == "" || !strings.Contains(value, "://") {
		return true
	}
	parsed, err := url.Parse(value)
	if err != nil {
		return false
	}
	switch strings.ToLower(parsed.Scheme) {
	case "unix", "npipe":
		return true
	case "tcp", "http", "https":
		host := parsed.Hostname()
		return strings.EqualFold(host, "localhost") || host == "127.0.0.1" || host == "::1"
	default:
		return false
	}
}

func projectOwner(path string) (string, bool) {
	if runtime.GOOS != "linux" {
		return "", false
	}
	info, err := os.Stat(path)
	if err != nil || info.Sys() == nil {
		return "", false
	}
	value := reflect.ValueOf(info.Sys())
	if value.Kind() == reflect.Pointer {
		value = value.Elem()
	}
	if value.Kind() != reflect.Struct {
		return "", false
	}
	uid, gid := value.FieldByName("Uid"), value.FieldByName("Gid")
	if !uid.IsValid() || !gid.IsValid() || !uid.CanUint() || !gid.CanUint() {
		return "", false
	}
	return strconv.FormatUint(uid.Uint(), 10) + ":" + strconv.FormatUint(gid.Uint(), 10), true
}

func runExternal(ctx context.Context, directory, executable string, args []string, emit func(GoEvent)) error {
	return runExternalTask(ctx, directory, executable, args, nil, nil, false, "", emit)
}

func runExternalTask(ctx context.Context, directory, executable string, args, environment, displayArgs []string,
	tests bool, encoding string, emit func(GoEvent)) error {
	if strings.ContainsRune(executable, 0) {
		return errors.New("invalid executable")
	}
	cmd := procutil.CommandContext(ctx, executable, args...)
	cmd.Dir = directory
	if len(environment) > 0 {
		cmd.Env = append(cmd.Environ(), environment...)
	}
	if displayArgs == nil {
		displayArgs = args
	}
	report := func(event GoEvent) {
		if event.Action == "command" {
			event.Output = renderTaskCommand(append([]string{executable}, displayArgs...))
		}
		emit(event)
	}
	return runTaskCommandWithTerminationTimeout(ctx, cmd, tests, encoding, ProcessTerminationTimeout(ctx), report)
}

func remoteCommandLine(directory string, environment []string, executable string, args []string) string {
	parts := []string{"cd", shellPath(directory), "&&"}
	for _, item := range environment {
		key, value, ok := strings.Cut(item, "=")
		if ok && validEnvironmentKey(key) {
			parts = append(parts, key+"="+shellQuote(value))
		}
	}
	parts = append(parts, shellQuote(executable))
	for _, arg := range args {
		parts = append(parts, shellQuote(arg))
	}
	return strings.Join(parts, " ")
}

func shellPath(value string) string {
	if value == "~" {
		return "$HOME"
	}
	if strings.HasPrefix(value, "~/") {
		return "$HOME/" + shellQuote(strings.TrimPrefix(value, "~/"))
	}
	return shellQuote(value)
}

func validEnvironmentKey(key string) bool {
	if key == "" {
		return false
	}
	for index, r := range key {
		if !(r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || index > 0 && r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

func containerEnvironment(environment []string) ([]string, []string, error) {
	var arguments []string
	var processEnvironment []string
	for _, item := range environment {
		if strings.TrimSpace(item) == "" {
			continue
		}
		key, _, ok := strings.Cut(item, "=")
		if !ok || !validEnvironmentKey(key) {
			return nil, nil, fmt.Errorf("invalid environment variable %q", item)
		}
		arguments = append(arguments, "--env", key)
		processEnvironment = append(processEnvironment, item)
	}
	return arguments, processEnvironment, nil
}

func shellQuote(value string) string {
	if value == "" {
		return "''"
	}
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

func joinRemotePath(root, relative string) string {
	relative = filepath.ToSlash(relative)
	if relative == "" || relative == "." {
		return strings.TrimRight(root, "/")
	}
	return strings.TrimRight(root, "/") + "/" + strings.TrimLeft(relative, "/")
}

func parseTargetRunOptions(value string) ([]string, error) {
	var arguments []string
	var current strings.Builder
	var quote rune
	escaped, started := false, false
	for _, character := range value {
		if escaped {
			current.WriteRune(character)
			escaped, started = false, true
			continue
		}
		if character == '\\' && quote != '\'' {
			escaped = true
			started = true
			continue
		}
		if quote != 0 {
			if character == quote {
				quote = 0
			} else {
				current.WriteRune(character)
			}
			continue
		}
		if character == '\'' || character == '"' {
			quote = character
			started = true
			continue
		}
		if character == ' ' || character == '\t' || character == '\n' {
			if started {
				arguments = append(arguments, current.String())
				current.Reset()
				started = false
			}
			continue
		}
		current.WriteRune(character)
		started = true
	}
	if escaped || quote != 0 {
		return nil, errors.New("Run options contain an unfinished quote or escape")
	}
	if started {
		arguments = append(arguments, current.String())
	}
	return arguments, nil
}

func validPublishedPort(value string) bool {
	value = strings.TrimSpace(value)
	if value == "" || strings.ContainsAny(value, "\r\n\x00") {
		return false
	}
	for _, component := range strings.Split(value, ":") {
		if component == "" || component == "0.0.0.0" || component == "127.0.0.1" || component == "localhost" {
			continue
		}
		port := component
		if strings.Contains(component, "/") {
			port, _, _ = strings.Cut(component, "/")
		}
		if _, err := strconv.Atoi(port); err != nil {
			return false
		}
		if parsed, _ := strconv.Atoi(port); parsed < 1 || parsed > 65535 {
			return false
		}
	}
	return true
}
