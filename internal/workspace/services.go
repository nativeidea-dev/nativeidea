package workspace

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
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

const (
	dockerCommandMaxOutputBytes = 4 << 20
	dockerCommandWaitDelay      = 2 * time.Second
)

// UseProcessGroup configures cmd to run in its own process group so cancelling
// its context terminates child processes cleanly across platforms.
func UseProcessGroup(cmd *exec.Cmd) {
	useProcessGroup(cmd)
}

type cappedOutputBuffer struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (b *cappedOutputBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.limit <= 0 {
		return b.buf.Write(p)
	}
	rem := b.limit - b.buf.Len()
	if rem > 0 {
		if len(p) <= rem {
			_, _ = b.buf.Write(p)
		} else {
			_, _ = b.buf.Write(p[:rem])
			b.truncated = true
		}
	} else if len(p) > 0 {
		b.truncated = true
	}
	return len(p), nil
}

func (b *cappedOutputBuffer) Bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]byte(nil), b.buf.Bytes()...)
}

func (b *cappedOutputBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func configureDockerCmd(cmd *exec.Cmd) {
	useProcessGroup(cmd)
	cmd.WaitDelay = dockerCommandWaitDelay
}

func runDockerCapture(ctx context.Context, timeout time.Duration, dir, bin string, args []string) ([]byte, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := procutil.CommandContext(runCtx, bin, args...)
	configureDockerCmd(cmd)
	if dir != "" {
		cmd.Dir = dir
	}
	stdout := &cappedOutputBuffer{limit: dockerCommandMaxOutputBytes}
	stderr := &cappedOutputBuffer{limit: dockerCommandMaxOutputBytes}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	err := cmd.Run()
	return stdout.Bytes(), stderr.String(), err
}

func runDockerCombined(ctx context.Context, timeout time.Duration, dir, bin string, args []string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := procutil.CommandContext(runCtx, bin, args...)
	configureDockerCmd(cmd)
	if dir != "" {
		cmd.Dir = dir
	}
	out := &cappedOutputBuffer{limit: dockerCommandMaxOutputBytes}
	cmd.Stdout, cmd.Stderr = out, out
	err := cmd.Run()
	return out.String(), err
}

func hasControlChar(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func validateDockerIdentifier(value string) error {
	if hasControlChar(value) {
		return fmt.Errorf("invalid Docker identifier %q", value)
	}
	value = strings.TrimSpace(value)
	if value == "" || strings.HasPrefix(value, "-") || strings.ContainsAny(value, " \t\r\n\x00;|&`$()") {
		return fmt.Errorf("invalid Docker identifier %q", value)
	}
	return nil
}

func validateDockerContextName(connection string) (string, error) {
	if hasControlChar(connection) {
		return "", fmt.Errorf("invalid Docker context %q", connection)
	}
	connection = strings.TrimSpace(connection)
	if connection == "" {
		return "", nil
	}
	if err := validateDockerIdentifier(connection); err != nil {
		return "", fmt.Errorf("invalid Docker context %q: %w", connection, err)
	}
	return connection, nil
}

func prependDockerContext(connection string, args []string) []string {
	clean, err := validateDockerContextName(connection)
	if err != nil || clean == "" {
		return args
	}
	out := make([]string, 0, len(args)+2)
	out = append(out, "--context", clean)
	out = append(out, args...)
	return out
}

// DockerPSArgs returns direct-argv arguments for listing local containers in JSON lines.
func DockerPSArgs(connection string) []string {
	return prependDockerContext(connection, []string{"ps", "-a", "--no-trunc", "--format", "{{json .}}"})
}

// DockerActionArgs returns direct-argv arguments for start, stop, or restart on a container.
func DockerActionArgs(connection, action, containerID string) ([]string, error) {
	if _, err := validateDockerContextName(connection); err != nil {
		return nil, err
	}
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
	if _, err := validateDockerContextName(connection); err != nil {
		return nil, err
	}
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
	if _, err := validateDockerContextName(connection); err != nil {
		return nil, err
	}
	if hasControlChar(image) {
		return nil, errors.New("Docker image is invalid")
	}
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
	if _, err := validateDockerContextName(connection); err != nil {
		return nil, err
	}
	args := []string{"compose"}
	for _, f := range files {
		if hasControlChar(f) {
			return nil, fmt.Errorf("invalid compose file %q", f)
		}
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		if strings.HasPrefix(f, "-") || filepath.IsAbs(f) || strings.Contains(f, `\`) {
			return nil, fmt.Errorf("invalid compose file %q", f)
		}
		clean := filepath.Clean(f)
		if !filepath.IsLocal(clean) || clean == "." || strings.HasPrefix(clean, "-") {
			return nil, fmt.Errorf("compose file %q escapes project root", f)
		}
		args = append(args, "-f", clean)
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
	if _, err := validateDockerContextName(connection); err != nil {
		return nil, err
	}
	bin, err := resolveDockerBin(dockerBin)
	if err != nil {
		return nil, err
	}
	stdout, stderr, err := runDockerCapture(ctx, 10*time.Second, "", bin, DockerPSArgs(connection))
	if err != nil {
		return nil, classifyDockerError(err, stderr)
	}
	return ParseDockerPSJSONLines(stdout)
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
	out, err := runDockerCombined(ctx, 30*time.Second, "", bin, args)
	if err != nil {
		return out, classifyDockerError(err, out)
	}
	return strings.TrimSpace(out), nil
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
	out, err := runDockerCombined(ctx, 60*time.Second, "", bin, args)
	if err != nil {
		return out, classifyDockerError(err, out)
	}
	return strings.TrimSpace(out), nil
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
	out, err := runDockerCombined(ctx, 120*time.Second, dir, bin, args)
	if err != nil {
		return out, classifyDockerError(err, out)
	}
	return strings.TrimSpace(out), nil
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
	cmd := procutil.CommandContext(ctx, bin, args...)
	configureDockerCmd(cmd)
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

// DockerImage describes one local Docker image.
type DockerImage struct {
	ID           string `json:"ID"`
	Repository   string `json:"Repository"`
	Tag          string `json:"Tag"`
	Size         string `json:"Size"`
	CreatedSince string `json:"CreatedSince"`
}

// DockerVolume describes one local Docker volume.
type DockerVolume struct {
	Name       string `json:"Name"`
	Driver     string `json:"Driver"`
	Mountpoint string `json:"Mountpoint"`
	Scope      string `json:"Scope"`
}

// DockerNetwork describes one local Docker network.
type DockerNetwork struct {
	ID     string `json:"ID"`
	Name   string `json:"Name"`
	Driver string `json:"Driver"`
	Scope  string `json:"Scope"`
}

// DockerMount describes one mount point attached to a Docker container.
type DockerMount struct {
	Type        string
	Source      string
	Destination string
	Mode        string
	RW          bool
}

// DockerPortBinding describes one published or exposed container port.
type DockerPortBinding struct {
	ContainerPort string
	Protocol      string
	HostIP        string
	HostPort      string
	URL           string // loopback http/https URL when safely browsable
}

// DockerEnvEntry describes one container environment variable with secret masking applied.
type DockerEnvEntry struct {
	Key    string
	Value  string
	Masked bool
}

// DockerContainerInspect holds normalized details from `docker inspect <id>`.
type DockerContainerInspect struct {
	ID       string
	Name     string
	Image    string
	State    string
	Status   string
	Created  string
	Ports    []DockerPortBinding
	Mounts   []DockerMount
	Networks []string
	Env      []DockerEnvEntry
}

// DockerContainerStats holds one parsed snapshot from `docker stats --no-stream --format '{{json .}}'`.
type DockerContainerStats struct {
	Timestamp  time.Time
	CPUPercent float64
	MemUsedMB  float64
	MemLimitMB float64
	MemPercent float64
	NetIO      string
	BlockIO    string
	PIDs       int
}

// DockerImagesArgs returns direct-argv arguments for listing local images in JSON lines.
func DockerImagesArgs(connection string) []string {
	return prependDockerContext(connection, []string{"images", "--format", "{{json .}}"})
}

// DockerVolumesArgs returns direct-argv arguments for listing local volumes in JSON lines.
func DockerVolumesArgs(connection string) []string {
	return prependDockerContext(connection, []string{"volume", "ls", "--format", "{{json .}}"})
}

// DockerNetworksArgs returns direct-argv arguments for listing local networks in JSON lines.
func DockerNetworksArgs(connection string) []string {
	return prependDockerContext(connection, []string{"network", "ls", "--format", "{{json .}}"})
}

// DockerInspectArgs returns direct-argv arguments for inspecting a single container.
func DockerInspectArgs(connection, containerID string) ([]string, error) {
	if _, err := validateDockerContextName(connection); err != nil {
		return nil, err
	}
	if err := validateDockerIdentifier(containerID); err != nil {
		return nil, err
	}
	return prependDockerContext(connection, []string{"inspect", strings.TrimSpace(containerID)}), nil
}

// DockerStatsArgs returns direct-argv arguments for sampling one live stats point.
func DockerStatsArgs(connection, containerID string) ([]string, error) {
	if _, err := validateDockerContextName(connection); err != nil {
		return nil, err
	}
	if err := validateDockerIdentifier(containerID); err != nil {
		return nil, err
	}
	return prependDockerContext(connection, []string{"stats", "--no-stream", "--format", "{{json .}}", strings.TrimSpace(containerID)}), nil
}

// DockerContainersBatchActionArgs returns direct-argv arguments for batch start/stop/restart on containers.
func DockerContainersBatchActionArgs(connection, action string, containerIDs []string) ([]string, error) {
	if _, err := validateDockerContextName(connection); err != nil {
		return nil, err
	}
	switch action {
	case "start", "stop", "restart":
	default:
		return nil, fmt.Errorf("unsupported Docker container action %q", action)
	}
	if len(containerIDs) == 0 {
		return nil, errors.New("at least one Docker container ID is required")
	}
	args := make([]string, 0, len(containerIDs)+1)
	args = append(args, action)
	for _, id := range containerIDs {
		if err := validateDockerIdentifier(id); err != nil {
			return nil, err
		}
		args = append(args, strings.TrimSpace(id))
	}
	return prependDockerContext(connection, args), nil
}

// ParseDockerImagesJSONLines parses NDJSON lines emitted by `docker images --format '{{json .}}'`.
func ParseDockerImagesJSONLines(output []byte) ([]DockerImage, error) {
	var images []DockerImage
	scanner := bufio.NewScanner(bytes.NewReader(output))
	scanner.Buffer(make([]byte, 0, 64<<10), 2<<20)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var img DockerImage
		if err := json.Unmarshal([]byte(line), &img); err != nil {
			return nil, fmt.Errorf("parse docker images line: %w", err)
		}
		images = append(images, img)
	}
	return images, scanner.Err()
}

// ParseDockerVolumesJSONLines parses NDJSON lines emitted by `docker volume ls --format '{{json .}}'`.
func ParseDockerVolumesJSONLines(output []byte) ([]DockerVolume, error) {
	var volumes []DockerVolume
	scanner := bufio.NewScanner(bytes.NewReader(output))
	scanner.Buffer(make([]byte, 0, 64<<10), 2<<20)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var vol DockerVolume
		if err := json.Unmarshal([]byte(line), &vol); err != nil {
			return nil, fmt.Errorf("parse docker volume line: %w", err)
		}
		volumes = append(volumes, vol)
	}
	return volumes, scanner.Err()
}

// ParseDockerNetworksJSONLines parses NDJSON lines emitted by `docker network ls --format '{{json .}}'`.
func ParseDockerNetworksJSONLines(output []byte) ([]DockerNetwork, error) {
	var networks []DockerNetwork
	scanner := bufio.NewScanner(bytes.NewReader(output))
	scanner.Buffer(make([]byte, 0, 64<<10), 2<<20)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var netItem DockerNetwork
		if err := json.Unmarshal([]byte(line), &netItem); err != nil {
			return nil, fmt.Errorf("parse docker network line: %w", err)
		}
		networks = append(networks, netItem)
	}
	return networks, scanner.Err()
}

// ParseDockerInspectJSON parses the JSON array output of `docker inspect <container>`,
// masking sensitive environment variables and embedded connection credentials.
func ParseDockerInspectJSON(raw []byte) (DockerContainerInspect, error) {
	type rawPortBinding struct {
		HostIP   string `json:"HostIp"`
		HostPort string `json:"HostPort"`
	}
	type rawMount struct {
		Type        string `json:"Type"`
		Source      string `json:"Source"`
		Destination string `json:"Destination"`
		Mode        string `json:"Mode"`
		RW          bool   `json:"RW"`
	}
	type rawInspect struct {
		ID      string `json:"Id"`
		Name    string `json:"Name"`
		Created string `json:"Created"`
		State   struct {
			Status  string `json:"Status"`
			Running bool   `json:"Running"`
		} `json:"State"`
		Config struct {
			Image string   `json:"Image"`
			Env   []string `json:"Env"`
		} `json:"Config"`
		Mounts          []rawMount `json:"Mounts"`
		NetworkSettings struct {
			Ports    map[string][]rawPortBinding `json:"Ports"`
			Networks map[string]any              `json:"Networks"`
		} `json:"NetworkSettings"`
	}
	var list []rawInspect
	if err := json.Unmarshal(bytes.TrimSpace(raw), &list); err != nil {
		var single rawInspect
		if err2 := json.Unmarshal(bytes.TrimSpace(raw), &single); err2 != nil {
			return DockerContainerInspect{}, fmt.Errorf("parse docker inspect: %w", err)
		}
		list = []rawInspect{single}
	}
	if len(list) == 0 {
		return DockerContainerInspect{}, errors.New("empty docker inspect output")
	}
	item := list[0]
	out := DockerContainerInspect{
		ID:      item.ID,
		Name:    strings.TrimPrefix(strings.TrimSpace(item.Name), "/"),
		Image:   item.Config.Image,
		State:   item.State.Status,
		Status:  item.State.Status,
		Created: item.Created,
	}
	if out.State == "" {
		if item.State.Running {
			out.State = "running"
		} else {
			out.State = "exited"
		}
	}
	for _, m := range item.Mounts {
		out.Mounts = append(out.Mounts, DockerMount{
			Type:        m.Type,
			Source:      m.Source,
			Destination: m.Destination,
			Mode:        m.Mode,
			RW:          m.RW,
		})
	}
	for netName := range item.NetworkSettings.Networks {
		out.Networks = append(out.Networks, netName)
	}
	sort.Strings(out.Networks)

	portKeys := make([]string, 0, len(item.NetworkSettings.Ports))
	for k := range item.NetworkSettings.Ports {
		portKeys = append(portKeys, k)
	}
	sort.Strings(portKeys)
	for _, key := range portKeys {
		cPort, proto, hasProto := strings.Cut(key, "/")
		if !hasProto || proto == "" {
			proto = "tcp"
		}
		bindings := item.NetworkSettings.Ports[key]
		if len(bindings) == 0 {
			out.Ports = append(out.Ports, DockerPortBinding{
				ContainerPort: cPort,
				Protocol:      proto,
			})
			continue
		}
		for _, b := range bindings {
			pb := DockerPortBinding{
				ContainerPort: cPort,
				Protocol:      proto,
				HostIP:        strings.TrimSpace(b.HostIP),
				HostPort:      strings.TrimSpace(b.HostPort),
			}
			pb.URL = dockerPortBindingURL(pb)
			out.Ports = append(out.Ports, pb)
		}
	}

	for _, envPair := range item.Config.Env {
		k, v, hasEq := strings.Cut(envPair, "=")
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		if !hasEq {
			v = ""
		}
		display, masked := MaskActuatorEnvValue(k, v)
		out.Env = append(out.Env, DockerEnvEntry{
			Key:    k,
			Value:  display,
			Masked: masked,
		})
	}
	sort.Slice(out.Env, func(i, j int) bool { return out.Env[i].Key < out.Env[j].Key })
	return out, nil
}

func dockerPortBindingURL(pb DockerPortBinding) string {
	if !strings.EqualFold(pb.Protocol, "tcp") && pb.Protocol != "" {
		return ""
	}
	port, ok := parseValidPort(pb.HostPort)
	if !ok {
		return ""
	}
	host := "127.0.0.1"
	if ipRaw := strings.Trim(pb.HostIP, "[]"); ipRaw != "" {
		if ip := net.ParseIP(ipRaw); ip != nil && ip.IsUnspecified() {
			host = "127.0.0.1"
		} else {
			safeHost, ok := safeLoopbackHost(ipRaw)
			if !ok {
				return ""
			}
			host = safeHost
		}
	}
	scheme := "http"
	if pb.ContainerPort == "443" || pb.ContainerPort == "8443" {
		scheme = "https"
	}
	candidate := fmt.Sprintf("%s://%s:%d", scheme, host, port)
	if !IsLoopbackURL(candidate) {
		return ""
	}
	return candidate
}

// ParseDockerStatsJSON parses one JSON object emitted by `docker stats --no-stream --format '{{json .}}'`.
func ParseDockerStatsJSON(raw []byte) (DockerContainerStats, error) {
	var payload struct {
		CPUPerc  string `json:"CPUPerc"`
		MemUsage string `json:"MemUsage"`
		MemPerc  string `json:"MemPerc"`
		NetIO    string `json:"NetIO"`
		BlockIO  string `json:"BlockIO"`
		PIDs     string `json:"PIDs"`
	}
	line := strings.TrimSpace(string(raw))
	if nl := strings.IndexByte(line, '\n'); nl >= 0 {
		line = strings.TrimSpace(line[:nl])
	}
	if line == "" {
		return DockerContainerStats{}, errors.New("empty docker stats output")
	}
	if err := json.Unmarshal([]byte(line), &payload); err != nil {
		return DockerContainerStats{}, fmt.Errorf("parse docker stats: %w", err)
	}
	stats := DockerContainerStats{
		Timestamp:  time.Now(),
		CPUPercent: -1,
		MemUsedMB:  -1,
		MemLimitMB: -1,
		MemPercent: -1,
		NetIO:      strings.TrimSpace(payload.NetIO),
		BlockIO:    strings.TrimSpace(payload.BlockIO),
		PIDs:       -1,
	}
	if v, ok := parseDockerPercent(payload.CPUPerc); ok {
		stats.CPUPercent = v
	}
	if v, ok := parseDockerPercent(payload.MemPerc); ok {
		stats.MemPercent = v
	}
	if usedStr, limitStr, ok := strings.Cut(payload.MemUsage, "/"); ok {
		if u, ok := parseDockerSizeMB(usedStr); ok {
			stats.MemUsedMB = u
		}
		if l, ok := parseDockerSizeMB(limitStr); ok {
			stats.MemLimitMB = l
		}
	}
	if p, err := strconv.Atoi(strings.TrimSpace(payload.PIDs)); err == nil && p >= 0 {
		stats.PIDs = p
	}
	return stats, nil
}

func parseDockerPercent(raw string) (float64, bool) {
	s := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(raw), "%"))
	if s == "" || s == "--" {
		return 0, false
	}
	v, err := strconv.ParseFloat(strings.ReplaceAll(s, ",", "."), 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0, false
	}
	return v, true
}

func parseDockerSizeMB(raw string) (float64, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || s == "--" {
		return 0, false
	}
	cut := 0
	for cut < len(s) && ((s[cut] >= '0' && s[cut] <= '9') || s[cut] == '.' || s[cut] == ',') {
		cut++
	}
	if cut == 0 {
		return 0, false
	}
	val, err := strconv.ParseFloat(strings.ReplaceAll(s[:cut], ",", "."), 64)
	if err != nil || math.IsNaN(val) || math.IsInf(val, 0) || val < 0 {
		return 0, false
	}
	unit := strings.ToLower(strings.TrimSpace(s[cut:]))
	switch unit {
	case "b", "":
		return val / (1024 * 1024), true
	case "kb", "kib", "k":
		return val / 1024, true
	case "mb", "mib", "m":
		return val, true
	case "gb", "gib", "g":
		return val * 1024, true
	case "tb", "tib", "t":
		return val * 1024 * 1024, true
	default:
		return 0, false
	}
}

// ListDockerImages lists local Docker images via direct-argv `docker images`.
func ListDockerImages(ctx context.Context, dockerBin, connection string) ([]DockerImage, error) {
	if _, err := validateDockerContextName(connection); err != nil {
		return nil, err
	}
	bin, err := resolveDockerBin(dockerBin)
	if err != nil {
		return nil, err
	}
	stdout, stderr, err := runDockerCapture(ctx, 10*time.Second, "", bin, DockerImagesArgs(connection))
	if err != nil {
		return nil, classifyDockerError(err, stderr)
	}
	return ParseDockerImagesJSONLines(stdout)
}

// ListDockerVolumes lists local Docker volumes via direct-argv `docker volume ls`.
func ListDockerVolumes(ctx context.Context, dockerBin, connection string) ([]DockerVolume, error) {
	if _, err := validateDockerContextName(connection); err != nil {
		return nil, err
	}
	bin, err := resolveDockerBin(dockerBin)
	if err != nil {
		return nil, err
	}
	stdout, stderr, err := runDockerCapture(ctx, 10*time.Second, "", bin, DockerVolumesArgs(connection))
	if err != nil {
		return nil, classifyDockerError(err, stderr)
	}
	return ParseDockerVolumesJSONLines(stdout)
}

// ListDockerNetworks lists local Docker networks via direct-argv `docker network ls`.
func ListDockerNetworks(ctx context.Context, dockerBin, connection string) ([]DockerNetwork, error) {
	if _, err := validateDockerContextName(connection); err != nil {
		return nil, err
	}
	bin, err := resolveDockerBin(dockerBin)
	if err != nil {
		return nil, err
	}
	stdout, stderr, err := runDockerCapture(ctx, 10*time.Second, "", bin, DockerNetworksArgs(connection))
	if err != nil {
		return nil, classifyDockerError(err, stderr)
	}
	return ParseDockerNetworksJSONLines(stdout)
}

// InspectDockerContainer runs direct-argv `docker inspect <containerID>` and returns normalized details.
func InspectDockerContainer(ctx context.Context, dockerBin, connection, containerID string) (DockerContainerInspect, error) {
	bin, err := resolveDockerBin(dockerBin)
	if err != nil {
		return DockerContainerInspect{}, err
	}
	args, err := DockerInspectArgs(connection, containerID)
	if err != nil {
		return DockerContainerInspect{}, err
	}
	stdout, stderr, err := runDockerCapture(ctx, 10*time.Second, "", bin, args)
	if err != nil {
		return DockerContainerInspect{}, classifyDockerError(err, stderr)
	}
	return ParseDockerInspectJSON(stdout)
}

// SampleDockerContainerStats runs direct-argv `docker stats --no-stream --format '{{json .}}' <containerID>`.
func SampleDockerContainerStats(ctx context.Context, dockerBin, connection, containerID string) (DockerContainerStats, error) {
	bin, err := resolveDockerBin(dockerBin)
	if err != nil {
		return DockerContainerStats{}, err
	}
	args, err := DockerStatsArgs(connection, containerID)
	if err != nil {
		return DockerContainerStats{}, err
	}
	stdout, stderr, err := runDockerCapture(ctx, 2*time.Second, "", bin, args)
	if err != nil {
		return DockerContainerStats{}, classifyDockerError(err, stderr)
	}
	return ParseDockerStatsJSON(stdout)
}

// RunDockerContainersBatchAction runs start, stop, or restart across multiple containers (e.g. a Compose stack).
func RunDockerContainersBatchAction(ctx context.Context, dockerBin, connection, action string, containerIDs []string) (string, error) {
	bin, err := resolveDockerBin(dockerBin)
	if err != nil {
		return "", err
	}
	args, err := DockerContainersBatchActionArgs(connection, action, containerIDs)
	if err != nil {
		return "", err
	}
	out, err := runDockerCombined(ctx, 45*time.Second, "", bin, args)
	if err != nil {
		return out, classifyDockerError(err, out)
	}
	return strings.TrimSpace(out), nil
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

var reTomcatContextSegment = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

func tomcatDeployTargetName(artifactPath, contextPath string) (string, error) {
	if hasControlChar(contextPath) {
		return "", fmt.Errorf("invalid Tomcat context path %q", contextPath)
	}
	rawCtx := strings.TrimSpace(contextPath)
	var targetName string
	if rawCtx != "" {
		if strings.Contains(rawCtx, `\`) {
			return "", fmt.Errorf("invalid Tomcat context path %q", contextPath)
		}
		if rawCtx == "/" {
			targetName = "ROOT.war"
		} else {
			trimmed := strings.TrimPrefix(rawCtx, "/")
			trimmed = strings.TrimSuffix(trimmed, "/")
			if trimmed == "" {
				return "", fmt.Errorf("invalid Tomcat context path %q", contextPath)
			}
			segs := strings.Split(trimmed, "/")
			for _, seg := range segs {
				if seg == "" || seg == "." || seg == ".." || strings.HasPrefix(seg, "-") || !reTomcatContextSegment.MatchString(seg) {
					return "", fmt.Errorf("invalid Tomcat context path %q", contextPath)
				}
			}
			targetName = strings.Join(segs, "#") + ".war"
		}
	} else {
		targetName = filepath.Base(artifactPath)
	}
	if targetName == "" || targetName == "." || targetName == ".." ||
		hasControlChar(targetName) || strings.ContainsAny(targetName, `/\`) || !filepath.IsLocal(targetName) {
		return "", fmt.Errorf("invalid Tomcat deployment target %q", targetName)
	}
	return targetName, nil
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
	if home == "" || hasControlChar(home) {
		return "", errors.New("CATALINA_HOME is required")
	}
	targetName, err := tomcatDeployTargetName(artifact, cfg.ContextPath)
	if err != nil {
		return "", err
	}
	webapps := filepath.Join(home, "webapps")
	if err := os.MkdirAll(webapps, 0o755); err != nil {
		return "", err
	}
	webappsRoot, err := os.OpenRoot(webapps)
	if err != nil {
		return "", err
	}
	defer func() { _ = webappsRoot.Close() }()
	if st, err := webappsRoot.Lstat(targetName); err == nil {
		if st.Mode()&os.ModeSymlink != 0 || st.IsDir() {
			return "", fmt.Errorf("refusing to overwrite unsafe Tomcat deployment target %q", targetName)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	src, err := os.Open(artifact)
	if err != nil {
		return "", err
	}
	defer func() { _ = src.Close() }()
	dst, err := webappsRoot.OpenFile(targetName, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close()
		return "", err
	}
	if err := dst.Close(); err != nil {
		return "", err
	}
	return filepath.Join(webapps, targetName), nil
}

// --- Spring Boot Service ---

const (
	springConfigMaxBytes     = 512 << 10
	springYAMLMaxDepth       = 32
	springYAMLMaxNodes       = 4096
	springYAMLMaxAliasExpand = 64
)

// SpringBootServiceInfo represents a Spring Boot application's resolved HTTP and Actuator metadata.
type SpringBootServiceInfo struct {
	ConfigID          string
	Name              string
	Host              string
	Port              int
	ContextPath       string
	BaseURL           string
	Active            bool
	ManagementBaseURL string
	ActuatorBasePath  string
	ExposedEndpoints  []string
	ActiveProfiles    []string
	JVMPID            int
	SpringVersion     string
}

// ResolveSpringBootServiceOptions configures multi-module and profile-aware Spring Boot resolution.
type ResolveSpringBootServiceOptions struct {
	ProjectRoot    string
	ModuleDir      string
	ConfigID       string
	Name           string
	Args           []string
	Env            []string
	ActiveProfiles []string
	ConsoleOutput  string
	Active         bool
}

var (
	reSpringLogPort       = regexp.MustCompile(`(?i)(?:Tomcat|Netty|Jetty|Undertow)\s+started\s+on\s+port(?:\(s\))?\s+(\d+)(?:\s*\((https?)\))?(?:.*?context\s+path\s+['"]([^'"]*)['"])?`)
	reSpringLogExposing   = regexp.MustCompile(`(?i)Exposing\s+(\d+)\s+endpoint(?:\(s\)|s)?\s+beneath\s+base\s+path\s+['"]([^'"]*)['"]`)
	reSpringLogProfiles   = regexp.MustCompile(`(?i)The\s+following\s+\d+\s+profiles?\s+(?:is|are)\s+active:\s*([^\r\n]+)`)
	reSpringBannerVersion = regexp.MustCompile(`::\s*Spring\s+Boot\s*::\s*\(v?([0-9][0-9A-Za-z._-]+)\)`)
	reSpringSafeProfile   = regexp.MustCompile(`^[A-Za-z0-9_-]+(?:\.[A-Za-z0-9_-]+)*$`)
	// Kept for package-level callers such as endpoints.go.
	reSpringPropPort = regexp.MustCompile(`(?m)^\s*server\.port\s*[:=]\s*(\d+)`)
	reSpringPropCtx  = regexp.MustCompile(`(?m)^\s*server\.servlet\.context-path\s*[:=]\s*([^\s#]+)`)
	reSpringYAMLPort = regexp.MustCompile(`(?m)^\s+port\s*:\s*(\d+)`)
	reSpringYAMLCtx  = regexp.MustCompile(`(?m)^\s+context-path\s*:\s*([^\s#]+)`)
)

// ResolveSpringBootService resolves the HTTP scheme, host, port, context path, and Actuator metadata
// for a Spring Boot application from live console logs, CLI args, env vars, and
// application.properties / application.yml.
func ResolveSpringBootService(projectRoot, configID, name string, args, env []string, consoleOutput string, active bool) SpringBootServiceInfo {
	return ResolveSpringBootServiceWithOptions(ResolveSpringBootServiceOptions{
		ProjectRoot:   projectRoot,
		ConfigID:      configID,
		Name:          name,
		Args:          args,
		Env:           env,
		ConsoleOutput: consoleOutput,
		Active:        active,
	})
}

// ResolveSpringBootServiceWithOptions resolves Spring Boot HTTP and Actuator settings across
// multi-module resource directories, active profile overlays, environment variables, CLI args, and live logs.
func ResolveSpringBootServiceWithOptions(opts ResolveSpringBootServiceOptions) SpringBootServiceInfo {
	info := SpringBootServiceInfo{
		ConfigID:         opts.ConfigID,
		Name:             opts.Name,
		Host:             "localhost",
		Port:             8080,
		Active:           opts.Active,
		ActuatorBasePath: "/actuator",
	}
	scheme := "http"
	mgmtScheme := ""
	mgmtHost := "localhost"
	mgmtPort := 0
	mgmtBasePath := ""
	hasExplicitMgmtPort := false
	props := make(map[string]string)

	// 1. Read base application.{properties,yml,yaml} from module or root resources.
	searchDirs := springResourceSearchDirs(opts.ProjectRoot, opts.ModuleDir)
	var baseProfileDocs []springYAMLProfileDoc
	for _, dir := range searchDirs {
		if loaded, pDocs := loadSpringConfigInDir(opts.ProjectRoot, dir, ""); loaded != nil {
			for k, v := range loaded {
				props[k] = v
			}
			baseProfileDocs = pDocs
			break
		}
	}

	// Determine active profiles from base file < env < opts.ActiveProfiles < CLI args < live log.
	profiles := parseSpringProfileList(props["spring.profiles.active"])
	for _, entry := range opts.Env {
		k, v, ok := strings.Cut(entry, "=")
		if ok && strings.TrimSpace(k) == "SPRING_PROFILES_ACTIVE" {
			if p := parseSpringProfileList(v); len(p) > 0 {
				profiles = p
			}
		}
	}
	if len(opts.ActiveProfiles) > 0 {
		var clean []string
		for _, p := range opts.ActiveProfiles {
			clean = append(clean, parseSpringProfileList(p)...)
		}
		if len(clean) > 0 {
			profiles = clean
		}
	}
	if argProps := parseSpringCLIArgProperties(opts.Args); argProps["spring.profiles.active"] != "" {
		if p := parseSpringProfileList(argProps["spring.profiles.active"]); len(p) > 0 {
			profiles = p
		}
	}
	if logProfiles := parseSpringLogActiveProfiles(opts.ConsoleOutput); len(logProfiles) > 0 {
		profiles = logProfiles
	}
	info.ActiveProfiles = profiles

	// 2. Overlay profile-specific YAML documents and application-{profile}.* files.
	if len(profiles) > 0 {
		profileSet := make(map[string]bool, len(profiles))
		for _, p := range profiles {
			profileSet[p] = true
		}
		for _, doc := range baseProfileDocs {
			if springDocMatchesProfiles(doc.profiles, profileSet) {
				for k, v := range doc.props {
					props[k] = v
				}
			}
		}
		for _, profile := range profiles {
			if !isSafeSpringProfile(profile) {
				continue
			}
			for _, dir := range searchDirs {
				if loaded, _ := loadSpringConfigInDir(opts.ProjectRoot, dir, profile); loaded != nil {
					for k, v := range loaded {
						props[k] = v
					}
					break
				}
			}
		}
	}

	// 3. Environment variables override config files.
	for _, entry := range opts.Env {
		k, v, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		switch strings.TrimSpace(k) {
		case "SERVER_PORT":
			props["server.port"] = v
		case "SERVER_SERVLET_CONTEXT_PATH":
			props["server.servlet.context-path"] = v
		case "SERVER_SSL_ENABLED":
			props["server.ssl.enabled"] = v
		case "MANAGEMENT_SERVER_PORT":
			props["management.server.port"] = v
		case "MANAGEMENT_SERVER_ADDRESS":
			props["management.server.address"] = v
		case "MANAGEMENT_SERVER_SSL_ENABLED":
			props["management.server.ssl.enabled"] = v
		case "MANAGEMENT_SERVER_BASE_PATH":
			props["management.server.base-path"] = v
		case "MANAGEMENT_ENDPOINTS_WEB_BASE_PATH":
			props["management.endpoints.web.base-path"] = v
		case "MANAGEMENT_ENDPOINTS_WEB_EXPOSURE_INCLUDE":
			props["management.endpoints.web.exposure.include"] = v
		}
	}

	// 4. CLI arguments override environment variables.
	for k, v := range parseSpringCLIArgProperties(opts.Args) {
		props[k] = v
	}

	// Apply accumulated static + env + CLI properties.
	if p, ok := parseValidPort(props["server.port"]); ok {
		info.Port = p
	}
	if ctxPath := strings.TrimSpace(props["server.servlet.context-path"]); ctxPath != "" {
		info.ContextPath = ctxPath
	}
	if strings.EqualFold(strings.TrimSpace(props["server.ssl.enabled"]), "true") {
		scheme = "https"
	}
	if p, ok := parseValidPort(props["management.server.port"]); ok {
		mgmtPort = p
		hasExplicitMgmtPort = true
	}
	if addr := strings.TrimSpace(props["management.server.address"]); addr != "" {
		if host, ok := safeLoopbackHost(addr); ok {
			mgmtHost = host
		}
	}
	if strings.EqualFold(strings.TrimSpace(props["management.server.ssl.enabled"]), "true") {
		mgmtScheme = "https"
	} else if strings.EqualFold(strings.TrimSpace(props["management.server.ssl.enabled"]), "false") {
		mgmtScheme = "http"
	}
	if mp := strings.TrimSpace(props["management.server.base-path"]); mp != "" {
		mgmtBasePath = mp
	}
	if abp, ok := props["management.endpoints.web.base-path"]; ok {
		if sanitized, valid := sanitizeActuatorBasePath(abp); valid {
			info.ActuatorBasePath = sanitized
		}
	}
	if inc := strings.TrimSpace(props["management.endpoints.web.exposure.include"]); inc != "" {
		info.ExposedEndpoints = parseSpringCommaList(inc)
	}

	// 5. Live startup log output wins over static sources.
	if opts.ConsoleOutput != "" {
		info.JVMPID = ExtractSpringBootPID(opts.ConsoleOutput)
		if m := reSpringBannerVersion.FindStringSubmatch(opts.ConsoleOutput); len(m) > 1 {
			info.SpringVersion = strings.TrimSpace(m[1])
		}
		expMatches := reSpringLogExposing.FindAllStringSubmatch(opts.ConsoleOutput, -1)
		if len(expMatches) > 0 {
			lastExp := expMatches[len(expMatches)-1]
			if sanitized, valid := sanitizeActuatorBasePath(lastExp[2]); valid {
				info.ActuatorBasePath = sanitized
			}
		}
		portMatches := reSpringLogPort.FindAllStringSubmatch(opts.ConsoleOutput, -1)
		if len(portMatches) > 0 {
			mainIdx := len(portMatches) - 1
			if len(portMatches) >= 2 {
				last := portMatches[len(portMatches)-1]
				prev := portMatches[len(portMatches)-2]
				lastPort, okLast := parseValidPort(last[1])
				prevPort, okPrev := parseValidPort(prev[1])
				if okLast && okPrev && lastPort != prevPort {
					// When management.server.port is separate, Spring starts the management server
					// on a distinct port (either matching configured mgmtPort or logged with empty context path alongside Exposing endpoints).
					if (hasExplicitMgmtPort && lastPort == mgmtPort) ||
						(len(expMatches) > 0 && last[3] == "") {
						mgmtPort = lastPort
						if last[2] != "" {
							mgmtScheme = strings.ToLower(last[2])
						}
						if strings.Contains(strings.ToLower(last[0]), "context path") {
							mgmtBasePath = last[3]
						}
						mainIdx = len(portMatches) - 2
					}
				}
			}
			chosen := portMatches[mainIdx]
			if port, ok := parseValidPort(chosen[1]); ok {
				info.Port = port
			}
			if chosen[2] != "" {
				scheme = strings.ToLower(chosen[2])
			}
			if chosen[3] != "" {
				info.ContextPath = chosen[3]
			}
		}
	}

	if info.ContextPath != "" && !strings.HasPrefix(info.ContextPath, "/") {
		info.ContextPath = "/" + info.ContextPath
	}
	info.BaseURL = fmt.Sprintf("%s://%s:%d%s", scheme, info.Host, info.Port, strings.TrimRight(info.ContextPath, "/"))

	if mgmtScheme == "" {
		mgmtScheme = scheme
	}
	effectiveMgmtPort := info.Port
	effectiveMgmtPath := info.ContextPath
	if mgmtPort > 0 && mgmtPort != info.Port {
		effectiveMgmtPort = mgmtPort
		effectiveMgmtPath = mgmtBasePath
	} else if mgmtBasePath != "" {
		effectiveMgmtPath = mgmtBasePath
	}
	if effectiveMgmtPath != "" && !strings.HasPrefix(effectiveMgmtPath, "/") {
		effectiveMgmtPath = "/" + effectiveMgmtPath
	}
	info.ManagementBaseURL = fmt.Sprintf("%s://%s:%d%s", mgmtScheme, mgmtHost, effectiveMgmtPort, strings.TrimRight(effectiveMgmtPath, "/"))
	return info
}

func isSafeSpringProfile(profile string) bool {
	if profile == "" || profile == "." || strings.Contains(profile, "..") {
		return false
	}
	return reSpringSafeProfile.MatchString(profile)
}

func safeLoopbackHost(addr string) (string, bool) {
	host := strings.Trim(strings.TrimSpace(addr), "[]")
	if strings.EqualFold(host, "localhost") {
		return "localhost", true
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return "", false
	}
	if ip.To4() == nil {
		return "[" + ip.String() + "]", true
	}
	return ip.String(), true
}

// sanitizeActuatorBasePath validates and normalizes a Spring Boot management web base path.
// It rejects query/fragment/userinfo/whitespace/control characters and ".." segments,
// while preserving explicit root "/" exposure as distinct from unset default "/actuator".
func sanitizeActuatorBasePath(raw string) (string, bool) {
	if raw == "" || raw == "/" {
		return "/", true
	}
	for _, r := range raw {
		if r < 0x20 || r == 0x7f || r == ' ' || r == '\t' || r == '\r' || r == '\n' ||
			r == '?' || r == '#' || r == '@' || r == '\\' {
			return "", false
		}
	}
	s := raw
	if !strings.HasPrefix(s, "/") {
		s = "/" + s
	}
	for _, seg := range strings.Split(s, "/") {
		if seg == ".." {
			return "", false
		}
	}
	trimmed := strings.TrimRight(s, "/")
	if trimmed == "" {
		return "/", true
	}
	return trimmed, true
}

func parseValidPort(raw string) (int, bool) {
	p, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || p < 1 || p > 65535 {
		return 0, false
	}
	return p, true
}

func parseSpringCommaList(raw string) []string {
	var out []string
	seen := make(map[string]bool)
	for _, part := range strings.Split(raw, ",") {
		item := strings.TrimSpace(strings.Trim(strings.TrimSpace(part), `"'[]`))
		if item == "" || seen[item] {
			continue
		}
		seen[item] = true
		out = append(out, item)
	}
	return out
}

func parseSpringProfileList(raw string) []string {
	return parseSpringCommaList(raw)
}

func parseSpringLogActiveProfiles(output string) []string {
	matches := reSpringLogProfiles.FindAllStringSubmatch(output, -1)
	if len(matches) == 0 {
		return nil
	}
	raw := strings.TrimSpace(matches[len(matches)-1][1])
	// Trim trailing punctuation if any.
	raw = strings.TrimRight(raw, ".")
	return parseSpringCommaList(raw)
}

func parseSpringCLIArgProperties(args []string) map[string]string {
	out := make(map[string]string)
	for i := 0; i < len(args); i++ {
		arg := strings.TrimSpace(args[i])
		var kv string
		switch {
		case strings.HasPrefix(arg, "--"):
			kv = strings.TrimPrefix(arg, "--")
		case strings.HasPrefix(arg, "-D"):
			kv = strings.TrimPrefix(arg, "-D")
		default:
			continue
		}
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") && strings.HasPrefix(arg, "--") {
				k = kv
				v = args[i+1]
				i++
			} else {
				continue
			}
		}
		k = strings.TrimSpace(k)
		v = strings.Trim(strings.TrimSpace(v), `"'`)
		if k != "" {
			out[k] = v
		}
	}
	return out
}

func springResourceSearchDirs(projectRoot, moduleDir string) []string {
	if strings.TrimSpace(projectRoot) == "" {
		return nil
	}
	cleanRoot := filepath.Clean(projectRoot)
	var dirs []string
	addDir := func(d string) {
		d = filepath.Clean(d)
		for _, existing := range dirs {
			if existing == d {
				return
			}
		}
		dirs = append(dirs, d)
	}
	mod := strings.TrimSpace(moduleDir)
	if mod != "" && mod != "." {
		candidate := mod
		if !filepath.IsAbs(candidate) {
			candidate = filepath.Join(cleanRoot, filepath.FromSlash(mod))
		}
		candidate = filepath.Clean(candidate)
		if isPathWithinRoot(cleanRoot, candidate) {
			addDir(filepath.Join(candidate, "src", "main", "resources"))
			addDir(candidate)
		}
	}
	addDir(filepath.Join(cleanRoot, "src", "main", "resources"))
	addDir(cleanRoot)
	return dirs
}

func isPathWithinRoot(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func readBoundedSpringFile(projectRoot, path string) ([]byte, bool) {
	if strings.TrimSpace(projectRoot) == "" {
		return nil, false
	}
	cleanRoot := filepath.Clean(projectRoot)
	rel, err := filepath.Rel(cleanRoot, filepath.Clean(path))
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return nil, false
	}
	root, err := os.OpenRoot(cleanRoot)
	if err != nil {
		return nil, false
	}
	defer root.Close()

	// Check every path prefix via root.Lstat to reject symlinks at any directory or leaf level
	// while os.Root itself blocks any symlink escaping projectRoot without TOCTOU.
	relSlash := filepath.ToSlash(rel)
	parts := strings.Split(relSlash, "/")
	cur := ""
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return nil, false
		}
		if cur == "" {
			cur = part
		} else {
			cur = cur + "/" + part
		}
		st, lErr := root.Lstat(cur)
		if lErr != nil || st.Mode()&os.ModeSymlink != 0 {
			return nil, false
		}
	}

	f, err := root.Open(relSlash)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.IsDir() || info.Size() > springConfigMaxBytes {
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(f, springConfigMaxBytes+1))
	if err != nil || len(data) > springConfigMaxBytes {
		return nil, false
	}
	return data, true
}

type springYAMLProfileDoc struct {
	profiles []string
	props    map[string]string
}

func springDocMatchesProfiles(docProfiles []string, active map[string]bool) bool {
	for _, p := range docProfiles {
		if active[p] {
			return true
		}
	}
	return false
}

func loadSpringConfigInDir(projectRoot, dir, profile string) (map[string]string, []springYAMLProfileDoc) {
	baseName := "application"
	if profile != "" {
		baseName = "application-" + profile
	}
	for _, ext := range []string{".properties", ".yml", ".yaml"} {
		path := filepath.Join(dir, baseName+ext)
		data, ok := readBoundedSpringFile(projectRoot, path)
		if !ok {
			continue
		}
		if ext == ".properties" {
			return parseSpringProperties(string(data)), nil
		}
		return parseSpringYAML(data)
	}
	return nil, nil
}

func parseSpringProperties(text string) map[string]string {
	out := make(map[string]string)
	scanner := bufio.NewScanner(strings.NewReader(text))
	scanner.Buffer(make([]byte, 0, 16<<10), springConfigMaxBytes)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "!") {
			continue
		}
		sepIdx := strings.IndexAny(line, "=:")
		if sepIdx <= 0 {
			continue
		}
		k := strings.TrimSpace(line[:sepIdx])
		v := strings.TrimSpace(line[sepIdx+1:])
		if hashIdx := strings.Index(v, " #"); hashIdx >= 0 {
			v = strings.TrimSpace(v[:hashIdx])
		}
		v = strings.Trim(v, `"'`)
		if k != "" {
			out[k] = v
		}
	}
	return out
}

func parseSpringYAML(data []byte) (map[string]string, []springYAMLProfileDoc) {
	base := make(map[string]string)
	var profileDocs []springYAMLProfileDoc
	dec := yaml.NewDecoder(bytes.NewReader(data))
	visitedNodes := 0
	aliasExpansions := 0
	for {
		var doc yaml.Node
		err := dec.Decode(&doc)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			break
		}
		docProps := make(map[string]string)
		seenAliases := make(map[*yaml.Node]bool)
		flattenSpringYAMLNode(&doc, "", 0, docProps, &visitedNodes, &aliasExpansions, seenAliases)
		if visitedNodes > springYAMLMaxNodes || aliasExpansions > springYAMLMaxAliasExpand {
			break
		}
		onProfile := firstNonEmptyString(docProps["spring.config.activate.on-profile"], docProps["spring.profiles"])
		if onProfile != "" {
			profileDocs = append(profileDocs, springYAMLProfileDoc{
				profiles: parseSpringProfileList(onProfile),
				props:    docProps,
			})
		} else {
			for k, v := range docProps {
				base[k] = v
			}
		}
	}
	return base, profileDocs
}

func firstNonEmptyString(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func flattenSpringYAMLNode(n *yaml.Node, prefix string, depth int, out map[string]string, visited, aliases *int, activeAliases map[*yaml.Node]bool) {
	if n == nil || depth > springYAMLMaxDepth || *visited > springYAMLMaxNodes || *aliases > springYAMLMaxAliasExpand {
		return
	}
	*visited++
	switch n.Kind {
	case yaml.DocumentNode:
		for _, ch := range n.Content {
			flattenSpringYAMLNode(ch, prefix, depth+1, out, visited, aliases, activeAliases)
		}
	case yaml.AliasNode:
		if n.Alias == nil || activeAliases[n.Alias] {
			return
		}
		*aliases++
		if *aliases > springYAMLMaxAliasExpand {
			return
		}
		activeAliases[n.Alias] = true
		flattenSpringYAMLNode(n.Alias, prefix, depth+1, out, visited, aliases, activeAliases)
		delete(activeAliases, n.Alias)
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			kNode := n.Content[i]
			vNode := n.Content[i+1]
			key := strings.TrimSpace(kNode.Value)
			if key == "" {
				continue
			}
			fullKey := key
			if prefix != "" {
				fullKey = prefix + "." + key
			}
			flattenSpringYAMLNode(vNode, fullKey, depth+1, out, visited, aliases, activeAliases)
		}
	case yaml.SequenceNode:
		if prefix == "" {
			return
		}
		var parts []string
		for _, item := range n.Content {
			if *visited > springYAMLMaxNodes {
				return
			}
			*visited++
			if item.Kind == yaml.ScalarNode {
				if val := strings.TrimSpace(item.Value); val != "" {
					parts = append(parts, val)
				}
			}
		}
		if len(parts) > 0 {
			out[prefix] = strings.Join(parts, ",")
		}
	case yaml.ScalarNode:
		if prefix != "" && n.Tag != "!!null" {
			out[prefix] = strings.TrimSpace(n.Value)
		}
	}
}
