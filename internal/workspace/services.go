package workspace

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// ErrDockerUnavailable indicates the Docker CLI is missing or the daemon is unreachable.
var ErrDockerUnavailable = errors.New("Docker is not running or not installed")

// DockerContainer describes one local container or Compose service.
type DockerContainer struct {
	ID             string `json:"ID"`
	Name           string `json:"Names"`
	Image          string `json:"Image"`
	State          string `json:"State"`
	Status         string `json:"Status"`
	Ports          string `json:"Ports"`
	Labels         string `json:"Labels,omitempty"`
	ComposeProject string `json:"-"`
	ComposeService string `json:"-"`
}

func validateDockerIdentifier(value string) error {
	value = strings.TrimSpace(value)
	if value == "" || strings.HasPrefix(value, "-") || strings.ContainsAny(value, " \t\r\n\x00;|&`$()") {
		return fmt.Errorf("invalid Docker identifier %q", value)
	}
	return nil
}

func prependDockerContext(connection string, args []string) []string {
	connection = strings.TrimSpace(connection)
	if connection == "" {
		return args
	}
	out := make([]string, 0, len(args)+2)
	out = append(out, "--context", connection)
	out = append(out, args...)
	return out
}

// DockerPSArgs returns direct-argv arguments for listing local containers in JSON lines.
func DockerPSArgs(connection string) []string {
	return prependDockerContext(connection, []string{"ps", "-a", "--no-trunc", "--format", "{{json .}}"})
}

// DockerActionArgs returns direct-argv arguments for start, stop, or restart on a container.
func DockerActionArgs(connection, action, containerID string) ([]string, error) {
	switch action {
	case "start", "stop", "restart":
	default:
		return nil, fmt.Errorf("unsupported Docker container action %q", action)
	}
	if err := validateDockerIdentifier(containerID); err != nil {
		return nil, err
	}
	return prependDockerContext(connection, []string{action, strings.TrimSpace(containerID)}), nil
}

// DockerLogsArgs returns direct-argv arguments for streaming container logs.
func DockerLogsArgs(connection, containerID string, tail int, follow bool) ([]string, error) {
	if err := validateDockerIdentifier(containerID); err != nil {
		return nil, err
	}
	if tail <= 0 {
		tail = 200
	}
	args := []string{"logs", "--tail", strconv.Itoa(tail)}
	if follow {
		args = append(args, "--follow")
	}
	args = append(args, strings.TrimSpace(containerID))
	return prependDockerContext(connection, args), nil
}

// DockerRunDetachedArgs builds direct-argv arguments for `docker run -d ...`.
func DockerRunDetachedArgs(connection, image, name string, ports []string, extraArgs []string) ([]string, error) {
	image = strings.TrimSpace(image)
	if image == "" || strings.HasPrefix(image, "-") || strings.ContainsAny(image, "\r\n\x00") {
		return nil, errors.New("Docker image is required")
	}
	args := []string{"run", "-d"}
	if name = strings.TrimSpace(name); name != "" {
		if err := validateDockerIdentifier(name); err != nil {
			return nil, err
		}
		args = append(args, "--name", name)
	}
	for _, port := range ports {
		port = strings.TrimSpace(port)
		if port == "" {
			continue
		}
		if !validPublishedPort(port) {
			return nil, fmt.Errorf("invalid published port %q", port)
		}
		args = append(args, "-p", port)
	}
	args = append(args, extraArgs...)
	args = append(args, image)
	return prependDockerContext(connection, args), nil
}

// DockerComposeUpDetachedArgs builds direct-argv arguments for `docker compose up -d`.
func DockerComposeUpDetachedArgs(connection string, files []string, service string) ([]string, error) {
	args := []string{"compose"}
	for _, f := range files {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		if strings.ContainsAny(f, "\r\n\x00") {
			return nil, fmt.Errorf("invalid compose file %q", f)
		}
		args = append(args, "-f", f)
	}
	args = append(args, "up", "-d")
	if service = strings.TrimSpace(service); service != "" {
		if err := validateDockerIdentifier(service); err != nil {
			return nil, err
		}
		args = append(args, service)
	}
	return prependDockerContext(connection, args), nil
}

// ParseDockerPSJSONLines parses NDJSON lines emitted by `docker ps --format '{{json .}}'`.
func ParseDockerPSJSONLines(output []byte) ([]DockerContainer, error) {
	var containers []DockerContainer
	scanner := bufio.NewScanner(bytes.NewReader(output))
	scanner.Buffer(make([]byte, 0, 64<<10), 2<<20)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var c DockerContainer
		if err := json.Unmarshal([]byte(line), &c); err != nil {
			return nil, fmt.Errorf("parse docker ps line: %w", err)
		}
		c.Name = strings.TrimPrefix(strings.TrimSpace(c.Name), "/")
		if c.Labels != "" {
			for _, pair := range strings.Split(c.Labels, ",") {
				k, v, ok := strings.Cut(pair, "=")
				if !ok {
					continue
				}
				switch strings.TrimSpace(k) {
				case "com.docker.compose.project":
					c.ComposeProject = strings.TrimSpace(v)
				case "com.docker.compose.service":
					c.ComposeService = strings.TrimSpace(v)
				}
			}
		}
		containers = append(containers, c)
	}
	return containers, scanner.Err()
}

func resolveDockerBin(override string) (string, error) {
	if strings.TrimSpace(override) != "" {
		return override, nil
	}
	bin, err := exec.LookPath(dockerExecutable())
	if err != nil {
		return "", ErrDockerUnavailable
	}
	return bin, nil
}

func classifyDockerError(err error, stderr string) error {
	lower := strings.ToLower(stderr + " " + err.Error())
	if strings.Contains(lower, "cannot connect to the docker daemon") ||
		strings.Contains(lower, "is the docker daemon running") ||
		strings.Contains(lower, "error during connect") ||
		strings.Contains(lower, "executable file not found") ||
		strings.Contains(lower, "no such file or directory") {
		return fmt.Errorf("%w: %s", ErrDockerUnavailable, strings.TrimSpace(stderr))
	}
	if msg := strings.TrimSpace(stderr); msg != "" {
		return errors.New(msg)
	}
	return err
}

// ListDockerContainers lists local containers via direct-argv `docker ps`.
func ListDockerContainers(ctx context.Context, dockerBin, connection string) ([]DockerContainer, error) {
	bin, err := resolveDockerBin(dockerBin)
	if err != nil {
		return nil, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, bin, DockerPSArgs(connection)...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, classifyDockerError(err, stderr.String())
	}
	return ParseDockerPSJSONLines(stdout.Bytes())
}

// RunDockerContainerAction runs start, stop, or restart on a container.
func RunDockerContainerAction(ctx context.Context, dockerBin, connection, action, containerID string) (string, error) {
	bin, err := resolveDockerBin(dockerBin)
	if err != nil {
		return "", err
	}
	args, err := DockerActionArgs(connection, action, containerID)
	if err != nil {
		return "", err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, bin, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), classifyDockerError(err, string(out))
	}
	return strings.TrimSpace(string(out)), nil
}

// RunDockerDetached starts a detached container via `docker run -d`.
func RunDockerDetached(ctx context.Context, dockerBin, connection, image, name string, ports []string, extraArgs []string) (string, error) {
	bin, err := resolveDockerBin(dockerBin)
	if err != nil {
		return "", err
	}
	args, err := DockerRunDetachedArgs(connection, image, name, ports, extraArgs)
	if err != nil {
		return "", err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, bin, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), classifyDockerError(err, string(out))
	}
	return strings.TrimSpace(string(out)), nil
}

// RunDockerComposeUpDetached runs `docker compose up -d` in dir.
func RunDockerComposeUpDetached(ctx context.Context, dockerBin, dir, connection string, files []string, service string) (string, error) {
	bin, err := resolveDockerBin(dockerBin)
	if err != nil {
		return "", err
	}
	args, err := DockerComposeUpDetachedArgs(connection, files, service)
	if err != nil {
		return "", err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, bin, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), classifyDockerError(err, string(out))
	}
	return strings.TrimSpace(string(out)), nil
}

// StreamDockerLogs streams stdout and stderr lines from `docker logs --follow`.
func StreamDockerLogs(ctx context.Context, dockerBin, connection, containerID string, tail int, emit func(string)) error {
	bin, err := resolveDockerBin(dockerBin)
	if err != nil {
		return err
	}
	args, err := DockerLogsArgs(connection, containerID, tail, true)
	if err != nil {
		return err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	pr, pw := io.Pipe()
	cmd.Stdout = pw
	cmd.Stderr = pw
	if err := cmd.Start(); err != nil {
		_ = pr.Close()
		_ = pw.Close()
		return classifyDockerError(err, err.Error())
	}
	go func() {
		_ = cmd.Wait()
		_ = pw.Close()
	}()
	scanner := bufio.NewScanner(pr)
	scanner.Buffer(make([]byte, 0, 16<<10), 1<<20)
	for scanner.Scan() {
		if emit != nil {
			emit(DecodeConsoleLine(scanner.Bytes(), ""))
		}
	}
	_ = pr.Close()
	if ctx.Err() != nil {
		return nil
	}
	return scanner.Err()
}

// --- Tomcat Service ---

// TomcatConfig describes a managed local Apache Tomcat server configuration.
type TomcatConfig struct {
	ID                string   `json:"id"`
	Name              string   `json:"name"`
	CatalinaHome      string   `json:"catalinaHome"`
	Port              int      `json:"port"`
	ArtifactPath      string   `json:"artifactPath,omitempty"`
	ContextPath       string   `json:"contextPath,omitempty"`
	BeforeLaunchTool  string   `json:"beforeLaunchTool,omitempty"`  // "", "maven", "gradle"
	BeforeLaunchGoals string   `json:"beforeLaunchGoals,omitempty"` // e.g. "clean package" or "war"
	Env               []string `json:"env,omitempty"`
}

// BuildTomcatBeforeLaunchCommand resolves the before-launch Maven or Gradle command.
func BuildTomcatBeforeLaunchCommand(cfg TomcatConfig, projectRoot string) (string, []string, error) {
	tool := strings.ToLower(strings.TrimSpace(cfg.BeforeLaunchTool))
	goals := strings.Fields(strings.TrimSpace(cfg.BeforeLaunchGoals))
	if tool == "" || len(goals) == 0 {
		return "", nil, nil
	}
	switch tool {
	case "maven":
		exe := "mvn"
		wrapper := "mvnw"
		if runtime.GOOS == "windows" {
			wrapper = "mvnw.cmd"
		}
		if projectRoot != "" {
			if candidate := filepath.Join(projectRoot, wrapper); fileExists(candidate) {
				exe = candidate
			}
		}
		return exe, goals, nil
	case "gradle":
		exe := "gradle"
		wrapper := "gradlew"
		if runtime.GOOS == "windows" {
			wrapper = "gradlew.bat"
		}
		if projectRoot != "" {
			if candidate := filepath.Join(projectRoot, wrapper); fileExists(candidate) {
				exe = candidate
			}
		}
		return exe, goals, nil
	default:
		return "", nil, fmt.Errorf("unsupported Tomcat before-launch build tool %q", cfg.BeforeLaunchTool)
	}
}

// BuildTomcatCommand constructs the direct-argv catalina command and environment
// for action ("run", "start", or "stop").
func BuildTomcatCommand(cfg TomcatConfig, action string) (string, []string, []string, error) {
	home := strings.TrimSpace(cfg.CatalinaHome)
	if home == "" || strings.ContainsAny(home, "\r\n\x00") {
		return "", nil, nil, errors.New("CATALINA_HOME is required")
	}
	switch action {
	case "run", "start", "stop":
	default:
		return "", nil, nil, fmt.Errorf("unsupported Tomcat action %q", action)
	}
	port := cfg.Port
	if port == 0 {
		port = 8080
	}
	if port < 1 || port > 65535 {
		return "", nil, nil, fmt.Errorf("invalid Tomcat port %d", port)
	}

	scriptName := "catalina.sh"
	if runtime.GOOS == "windows" {
		scriptName = "catalina.bat"
	}
	scriptPath := filepath.Join(home, "bin", scriptName)
	env := append([]string(nil), cfg.Env...)
	env = append(env,
		"CATALINA_HOME="+home,
		"CATALINA_BASE="+home,
		fmt.Sprintf("JAVA_OPTS=-Dtomcat.http.port=%d -Dserver.port=%d", port, port),
	)
	return scriptPath, []string{action}, env, nil
}

// DeployTomcatArtifact copies the configured WAR artifact into CATALINA_HOME/webapps.
func DeployTomcatArtifact(cfg TomcatConfig, projectRoot string) (string, error) {
	artifact := strings.TrimSpace(cfg.ArtifactPath)
	if artifact == "" {
		return "", nil
	}
	if !filepath.IsAbs(artifact) && projectRoot != "" {
		artifact = filepath.Join(projectRoot, artifact)
	}
	info, err := os.Stat(artifact)
	if err != nil {
		return "", fmt.Errorf("Tomcat artifact not found: %w", err)
	}
	if info.IsDir() {
		return "", errors.New("Tomcat artifact path must be a WAR file")
	}
	home := strings.TrimSpace(cfg.CatalinaHome)
	if home == "" {
		return "", errors.New("CATALINA_HOME is required")
	}
	webapps := filepath.Join(home, "webapps")
	if err := os.MkdirAll(webapps, 0o755); err != nil {
		return "", err
	}
	targetName := filepath.Base(artifact)
	if ctx := strings.Trim(strings.TrimSpace(cfg.ContextPath), "/"); ctx != "" {
		targetName = ctx + ".war"
	}
	dest := filepath.Join(webapps, targetName)
	data, err := os.ReadFile(artifact)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(dest, data, 0o644); err != nil {
		return "", err
	}
	return dest, nil
}

// --- Spring Boot Service ---

// SpringBootServiceInfo represents a Spring Boot application's resolved HTTP endpoint.
type SpringBootServiceInfo struct {
	ConfigID    string
	Name        string
	Host        string
	Port        int
	ContextPath string
	BaseURL     string
	Active      bool
}

var (
	reSpringLogPort    = regexp.MustCompile(`(?i)(?:Tomcat|Netty|Jetty|Undertow)\s+started\s+on\s+port(?:\(s\))?\s+(\d+)(?:\s*\((https?)\))?(?:.*?context\s+path\s+['"]([^'"]*)['"])?`)
	reSpringArgPort    = regexp.MustCompile(`--server\.port=(\d+)`)
	reSpringArgContext = regexp.MustCompile(`--server\.servlet\.context-path=(\S+)`)
	reSpringPropPort   = regexp.MustCompile(`(?m)^\s*server\.port\s*[:=]\s*(\d+)`)
	reSpringPropCtx    = regexp.MustCompile(`(?m)^\s*server\.servlet\.context-path\s*[:=]\s*([^\s#]+)`)
	reSpringYAMLPort   = regexp.MustCompile(`(?m)^\s+port\s*:\s*(\d+)`)
	reSpringYAMLCtx    = regexp.MustCompile(`(?m)^\s+context-path\s*:\s*([^\s#]+)`)
)

// ResolveSpringBootService resolves the HTTP scheme, host, port, and context path
// for a Spring Boot application from live console logs, CLI args, env vars, and
// application.properties / application.yml.
func ResolveSpringBootService(projectRoot, configID, name string, args, env []string, consoleOutput string, active bool) SpringBootServiceInfo {
	info := SpringBootServiceInfo{
		ConfigID: configID,
		Name:     name,
		Host:     "localhost",
		Port:     8080,
		Active:   active,
	}
	scheme := "http"

	// 1. Read application.properties / application.yml / application.yaml defaults.
	if projectRoot != "" {
		candidates := []string{
			filepath.Join(projectRoot, "src", "main", "resources", "application.properties"),
			filepath.Join(projectRoot, "src", "main", "resources", "application.yml"),
			filepath.Join(projectRoot, "src", "main", "resources", "application.yaml"),
			filepath.Join(projectRoot, "application.properties"),
			filepath.Join(projectRoot, "application.yml"),
		}
		for _, p := range candidates {
			data, err := os.ReadFile(p)
			if err != nil {
				continue
			}
			text := string(data)
			if strings.HasSuffix(p, ".properties") {
				if m := reSpringPropPort.FindStringSubmatch(text); len(m) > 1 {
					if port, err := strconv.Atoi(m[1]); err == nil && port > 0 && port <= 65535 {
						info.Port = port
					}
				}
				if m := reSpringPropCtx.FindStringSubmatch(text); len(m) > 1 {
					info.ContextPath = strings.Trim(m[1], `"'`)
				}
			} else {
				if m := reSpringYAMLPort.FindStringSubmatch(text); len(m) > 1 {
					if port, err := strconv.Atoi(m[1]); err == nil && port > 0 && port <= 65535 {
						info.Port = port
					}
				}
				if m := reSpringYAMLCtx.FindStringSubmatch(text); len(m) > 1 {
					info.ContextPath = strings.Trim(m[1], `"'`)
				}
			}
			break
		}
	}

	// 2. Environment variables override config files.
	for _, entry := range env {
		k, v, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		switch strings.TrimSpace(k) {
		case "SERVER_PORT":
			if port, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && port > 0 && port <= 65535 {
				info.Port = port
			}
		case "SERVER_SERVLET_CONTEXT_PATH":
			info.ContextPath = strings.TrimSpace(v)
		}
	}

	// 3. CLI arguments override environment.
	joinedArgs := strings.Join(args, " ")
	if m := reSpringArgPort.FindStringSubmatch(joinedArgs); len(m) > 1 {
		if port, err := strconv.Atoi(m[1]); err == nil && port > 0 && port <= 65535 {
			info.Port = port
		}
	}
	if m := reSpringArgContext.FindStringSubmatch(joinedArgs); len(m) > 1 {
		info.ContextPath = strings.Trim(m[1], `"'`)
	}

	// 4. Live startup log output wins over all static sources.
	if consoleOutput != "" {
		matches := reSpringLogPort.FindAllStringSubmatch(consoleOutput, -1)
		if len(matches) > 0 {
			last := matches[len(matches)-1]
			if port, err := strconv.Atoi(last[1]); err == nil && port > 0 && port <= 65535 {
				info.Port = port
			}
			if last[2] != "" {
				scheme = strings.ToLower(last[2])
			}
			if last[3] != "" {
				info.ContextPath = last[3]
			}
		}
	}

	if info.ContextPath != "" && !strings.HasPrefix(info.ContextPath, "/") {
		info.ContextPath = "/" + info.ContextPath
	}
	info.BaseURL = fmt.Sprintf("%s://%s:%d%s", scheme, info.Host, info.Port, strings.TrimRight(info.ContextPath, "/"))
	return info
}
