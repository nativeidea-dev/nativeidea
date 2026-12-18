package workspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
)

// RemotePathMapping translates source file paths between the local project tree
// and a remote SSH, Docker, Compose, or WSL execution environment.
type RemotePathMapping struct {
	LocalRoot  string `json:"localRoot"`
	RemoteRoot string `json:"remoteRoot"`
}

// RemoteDebugSpec describes the direct-argv launch command, loopback port
// forwarding, and DAP path mappings for debugging Python or Node.js on a remote RunTarget.
type RemoteDebugSpec struct {
	Language     string              // "python" or "node"
	AdapterID    string              // "debugpy" or "js-debug"
	Target       RunTarget
	LocalRoot    string
	RemoteRoot   string
	LocalPort    int
	RemotePort   int
	Command      string
	Args         []string
	Env          []string
	PathMappings []RemotePathMapping
}

// AllocateLoopbackPort finds an available TCP port on 127.0.0.1.
func AllocateLoopbackPort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port, nil
}

// BuildRemotePythonDebugPlan constructs the direct-argv launch command, port
// forwarding, and path mappings to debug Python via debugpy on SSH, Docker,
// Docker Compose, or WSL.
func BuildRemotePythonDebugPlan(localRoot string, target RunTarget, scriptOrModule string, isModule bool, appArgs, env []string, localPort, remotePort int) (RemoteDebugSpec, error) {
	target = NormalizeRunTarget(target)
	if strings.TrimSpace(localRoot) == "" {
		return RemoteDebugSpec{}, errors.New("local project root is required")
	}
	if strings.TrimSpace(scriptOrModule) == "" {
		return RemoteDebugSpec{}, errors.New("Python script or module is required")
	}
	if remotePort <= 0 {
		remotePort = 5678
	}
	if localPort <= 0 {
		localPort = remotePort
	}
	pythonBin := target.Python
	if pythonBin == "" {
		pythonBin = "python3"
	}

	buildPyArgs := func(bindHost string) []string {
		args := []string{
			"-m", "debugpy",
			"--listen", fmt.Sprintf("%s:%d", bindHost, remotePort),
			"--wait-for-client",
		}
		if isModule {
			args = append(args, "-m", strings.TrimSpace(scriptOrModule))
		} else {
			args = append(args, filepath.ToSlash(strings.TrimSpace(scriptOrModule)))
		}
		args = append(args, appArgs...)
		return args
	}

	return buildRemoteDebugTargetPlan("python", "debugpy", localRoot, target, pythonBin, buildPyArgs, env, localPort, remotePort)
}

// BuildRemoteNodeDebugPlan constructs the direct-argv launch command, port
// forwarding, and path mappings to debug Node.js via --inspect-brk + js-debug
// on SSH, Docker, Docker Compose, or WSL.
func BuildRemoteNodeDebugPlan(localRoot string, target RunTarget, program string, appArgs, env []string, localPort, remotePort int) (RemoteDebugSpec, error) {
	target = NormalizeRunTarget(target)
	if strings.TrimSpace(localRoot) == "" {
		return RemoteDebugSpec{}, errors.New("local project root is required")
	}
	if strings.TrimSpace(program) == "" {
		return RemoteDebugSpec{}, errors.New("Node.js entry script is required")
	}
	if remotePort <= 0 {
		remotePort = 9229
	}
	if localPort <= 0 {
		localPort = remotePort
	}
	nodeBin := target.Node
	if nodeBin == "" {
		nodeBin = "node"
	}

	buildNodeArgs := func(bindHost string) []string {
		args := []string{
			fmt.Sprintf("--inspect-brk=%s:%d", bindHost, remotePort),
			filepath.ToSlash(strings.TrimSpace(program)),
		}
		args = append(args, appArgs...)
		return args
	}

	return buildRemoteDebugTargetPlan("node", "js-debug", localRoot, target, nodeBin, buildNodeArgs, env, localPort, remotePort)
}

func buildRemoteDebugTargetPlan(language, adapterID, localRoot string, target RunTarget, runtimeBin string, buildRuntimeArgs func(bindHost string) []string, env []string, localPort, remotePort int) (RemoteDebugSpec, error) {
	cleanLocal := filepath.Clean(localRoot)
	spec := RemoteDebugSpec{
		Language:   language,
		AdapterID:  adapterID,
		Target:     target,
		LocalRoot:  cleanLocal,
		LocalPort:  localPort,
		RemotePort: remotePort,
	}

	switch target.Kind {
	case RunTargetSSH:
		destination := strings.TrimSpace(target.SSHConfig)
		if destination == "" && target.SSHProfile != nil {
			destination = SSHConfigurationLabel(target.SSHProfile.Configuration)
		}
		if destination == "" || strings.ContainsAny(destination, "\r\n\x00") {
			return RemoteDebugSpec{}, errors.New("SSH configuration is required for remote debug target")
		}
		remoteRoot := strings.TrimSpace(target.ProjectRoot)
		if remoteRoot == "" {
			remoteRoot = "/home/workspace/" + runTargetProjectName(cleanLocal)
		}
		if strings.ContainsAny(remoteRoot, "\r\n\x00") {
			return RemoteDebugSpec{}, errors.New("remote project root contains an invalid character")
		}
		rtArgs := buildRuntimeArgs("127.0.0.1")
		remoteLine := remoteCommandLine(remoteRoot, env, runtimeBin, rtArgs)
		forwardSpec := fmt.Sprintf("127.0.0.1:%d:127.0.0.1:%d", localPort, remotePort)
		spec.RemoteRoot = remoteRoot
		spec.Command = "ssh"
		spec.Args = []string{"-o", "ExitOnForwardFailure=yes", "-L", forwardSpec, "--", destination, remoteLine}
		spec.PathMappings = []RemotePathMapping{{LocalRoot: cleanLocal, RemoteRoot: remoteRoot}}
		return spec, nil

	case RunTargetDocker:
		if strings.TrimSpace(target.Image) == "" {
			return RemoteDebugSpec{}, errors.New("Docker image is required for remote debug target")
		}
		containerRoot := strings.TrimSpace(target.ContainerRoot)
		if containerRoot == "" {
			containerRoot = "/workspaces/" + runTargetProjectName(cleanLocal)
		}
		if !strings.HasPrefix(containerRoot, "/") || strings.ContainsAny(containerRoot, "\r\n\x00") {
			return RemoteDebugSpec{}, errors.New("Docker container root must be an absolute path")
		}
		args := []string{
			"run", "--rm", "--interactive", "--init",
			"--volume", filepath.ToSlash(cleanLocal) + ":" + containerRoot,
			"--workdir", containerRoot,
			"--publish", fmt.Sprintf("127.0.0.1:%d:%d", localPort, remotePort),
		}
		if target.DockerConnection != "" {
			args = append([]string{"--context", target.DockerConnection}, args...)
		}
		for _, port := range target.Ports {
			if !validPublishedPort(port) {
				return RemoteDebugSpec{}, fmt.Errorf("invalid published port %q", port)
			}
			args = append(args, "--publish", port)
		}
		envArgs, procEnv, err := containerEnvironment(env)
		if err != nil {
			return RemoteDebugSpec{}, err
		}
		args = append(args, envArgs...)
		if opts, err := parseTargetRunOptions(target.RunOptions); err != nil {
			return RemoteDebugSpec{}, err
		} else {
			args = append(args, opts...)
		}
		args = append(args, target.Image, runtimeBin)
		args = append(args, buildRuntimeArgs("0.0.0.0")...)
		spec.RemoteRoot = containerRoot
		spec.Command = dockerExecutable()
		spec.Args = args
		spec.Env = procEnv
		spec.PathMappings = []RemotePathMapping{{LocalRoot: cleanLocal, RemoteRoot: containerRoot}}
		return spec, nil

	case RunTargetCompose:
		if strings.TrimSpace(target.Service) == "" {
			return RemoteDebugSpec{}, errors.New("Compose service is required for remote debug target")
		}
		containerRoot := strings.TrimSpace(target.ContainerRoot)
		if containerRoot == "" {
			containerRoot = "/workspaces/" + runTargetProjectName(cleanLocal)
		}
		args := []string{"compose"}
		for _, f := range target.ComposeFiles {
			args = append(args, "-f", f)
		}
		args = append(args, "run", "--rm", "--publish", fmt.Sprintf("127.0.0.1:%d:%d", localPort, remotePort))
		if target.DockerConnection != "" {
			args = append([]string{"--context", target.DockerConnection}, args...)
		}
		envArgs, procEnv, err := containerEnvironment(env)
		if err != nil {
			return RemoteDebugSpec{}, err
		}
		args = append(args, envArgs...)
		args = append(args, target.Service, runtimeBin)
		args = append(args, buildRuntimeArgs("0.0.0.0")...)
		spec.RemoteRoot = containerRoot
		spec.Command = dockerExecutable()
		spec.Args = args
		spec.Env = procEnv
		spec.PathMappings = []RemotePathMapping{{LocalRoot: cleanLocal, RemoteRoot: containerRoot}}
		return spec, nil

	case RunTargetWSL:
		distro := strings.TrimSpace(target.WSLDistro)
		if err := ValidateWSLDistroName(distro); err != nil {
			return RemoteDebugSpec{}, err
		}
		remoteRoot := strings.TrimSpace(target.ProjectRoot)
		if remoteRoot == "" {
			remoteRoot = localPathToWSLPath(cleanLocal)
		}
		if strings.ContainsAny(remoteRoot, "\r\n\x00") {
			return RemoteDebugSpec{}, errors.New("WSL project path contains an invalid character")
		}
		// WSL2 mirrors loopback 127.0.0.1 directly onto the Windows host.
		spec.LocalPort = remotePort
		spec.RemoteRoot = remoteRoot
		spec.Command = "wsl.exe"
		args := []string{"-d", distro, "--cd", remoteRoot, "--"}
		if len(env) > 0 {
			args = append(args, "env")
			args = append(args, env...)
		}
		args = append(args, runtimeBin)
		args = append(args, buildRuntimeArgs("127.0.0.1")...)
		spec.Args = args
		spec.PathMappings = []RemotePathMapping{{LocalRoot: cleanLocal, RemoteRoot: remoteRoot}}
		return spec, nil

	default:
		return RemoteDebugSpec{}, fmt.Errorf("unsupported run target kind %q", target.Kind)
	}
}

func localPathToWSLPath(local string) string {
	slash := filepath.ToSlash(filepath.Clean(local))
	if len(slash) >= 2 && slash[1] == ':' {
		drive := strings.ToLower(string(slash[0]))
		return "/mnt/" + drive + slash[2:]
	}
	return slash
}

// MapRemoteToLocalPath converts a remote debugger path into a local workspace path.
func MapRemoteToLocalPath(remotePath string, mappings []RemotePathMapping) string {
	remote := path.Clean(strings.ReplaceAll(strings.TrimSpace(remotePath), "\\", "/"))
	for _, m := range mappings {
		rr := path.Clean(strings.ReplaceAll(strings.TrimSpace(m.RemoteRoot), "\\", "/"))
		if rr == "" || m.LocalRoot == "" {
			continue
		}
		if remote == rr {
			return filepath.Clean(m.LocalRoot)
		}
		prefix := strings.TrimRight(rr, "/") + "/"
		if strings.HasPrefix(remote, prefix) {
			rel := strings.TrimPrefix(remote, prefix)
			return filepath.Join(filepath.Clean(m.LocalRoot), filepath.FromSlash(rel))
		}
	}
	return remotePath
}

// MapLocalToRemotePath converts a local workspace file path into the corresponding remote path.
func MapLocalToRemotePath(localPath string, mappings []RemotePathMapping) string {
	cleanLocal := filepath.Clean(localPath)
	for _, m := range mappings {
		if m.LocalRoot == "" || m.RemoteRoot == "" {
			continue
		}
		base := filepath.Clean(m.LocalRoot)
		if rel, err := filepath.Rel(base, cleanLocal); err == nil && filepath.IsLocal(rel) {
			rr := strings.TrimRight(strings.ReplaceAll(m.RemoteRoot, "\\", "/"), "/")
			if rel == "." {
				return rr
			}
			return rr + "/" + filepath.ToSlash(rel)
		}
	}
	return localPath
}

// --- Dev Container config reader for Welcome Open Dev Container ---

// DevContainerConfigSummary summarizes a local devcontainer.json file.
type DevContainerConfigSummary struct {
	ConfigPath      string `json:"-"`
	Name            string `json:"name"`
	Image           string `json:"image"`
	WorkspaceFolder string `json:"workspaceFolder"`
	RemoteUser      string `json:"remoteUser"`
}

// FindDevContainerConfig discovers and parses .devcontainer/devcontainer.json or
// .devcontainer.json inside projectDir (supporting JSONC comments and trailing commas).
func FindDevContainerConfig(projectDir string) (DevContainerConfigSummary, error) {
	dir := filepath.Clean(strings.TrimSpace(projectDir))
	if dir == "" {
		return DevContainerConfigSummary{}, errors.New("project directory is empty")
	}
	candidates := []string{
		filepath.Join(dir, ".devcontainer", "devcontainer.json"),
		filepath.Join(dir, ".devcontainer.json"),
	}
	var configPath string
	var raw []byte
	for _, cand := range candidates {
		data, err := os.ReadFile(cand)
		if err == nil {
			configPath = cand
			raw = data
			break
		}
	}
	if configPath == "" {
		return DevContainerConfigSummary{}, errors.New("no devcontainer.json found in the selected folder")
	}
	cleaned := stripJSONC(string(raw))
	var summary DevContainerConfigSummary
	if err := json.Unmarshal([]byte(cleaned), &summary); err != nil {
		return DevContainerConfigSummary{}, fmt.Errorf("parse %s: %w", filepath.Base(configPath), err)
	}
	summary.ConfigPath = configPath
	if summary.Name == "" {
		summary.Name = filepath.Base(dir)
	}
	return summary, nil
}

func stripJSONC(input string) string {
	var out strings.Builder
	inString, escaped := false, false
	for i := 0; i < len(input); i++ {
		c := input[i]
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
		if c == '/' && i+1 < len(input) && input[i+1] == '/' {
			for i < len(input) && input[i] != '\n' {
				i++
			}
			if i < len(input) {
				out.WriteByte('\n')
			}
			continue
		}
		if c == '/' && i+1 < len(input) && input[i+1] == '*' {
			i += 2
			for i+1 < len(input) && !(input[i] == '*' && input[i+1] == '/') {
				i++
			}
			i++
			continue
		}
		out.WriteByte(c)
	}
	// Strip trailing commas before } or ].
	s := out.String()
	var final strings.Builder
	inString, escaped = false, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inString {
			final.WriteByte(c)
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
			final.WriteByte(c)
			continue
		}
		if c == ',' {
			j := i + 1
			for j < len(s) && (s[j] == ' ' || s[j] == '\t' || s[j] == '\r' || s[j] == '\n') {
				j++
			}
			if j < len(s) && (s[j] == '}' || s[j] == ']') {
				continue
			}
		}
		final.WriteByte(c)
	}
	return final.String()
}

// FormatRemoteDebugSummary returns a readable banner string for the Debug console.
func (s RemoteDebugSpec) Summary() string {
	return fmt.Sprintf("Remote %s debug (%s) -> 127.0.0.1:%d (remote :%d, %s <-> %s)",
		s.Language, s.Target.Kind, s.LocalPort, s.RemotePort, s.LocalRoot, s.RemoteRoot)
}

// IsValidRemotePort validates a TCP port string.
func IsValidRemotePort(portStr string) (int, bool) {
	p, err := strconv.Atoi(strings.TrimSpace(portStr))
	return p, err == nil && p > 0 && p <= 65535
}
