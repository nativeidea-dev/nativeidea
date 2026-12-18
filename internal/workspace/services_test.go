package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestDockerCommandBuildersAndFakeFixture(t *testing.T) {
	psArgs := DockerPSArgs("remote-ctx")
	if !slices.Equal(psArgs, []string{"--context", "remote-ctx", "ps", "-a", "--no-trunc", "--format", "{{json .}}"}) {
		t.Fatalf("DockerPSArgs = %v", psArgs)
	}

	actArgs, err := DockerActionArgs("", "restart", "abc123def456")
	if err != nil || !slices.Equal(actArgs, []string{"restart", "abc123def456"}) {
		t.Fatalf("DockerActionArgs = %v, %v", actArgs, err)
	}
	if _, err := DockerActionArgs("", "rm", "abc123"); err == nil {
		t.Fatal("expected unsupported action error")
	}

	runArgs, err := DockerRunDetachedArgs("", "nginx:alpine", "web", []string{"8080:80"}, nil)
	if err != nil || !slices.Equal(runArgs, []string{"run", "-d", "--name", "web", "-p", "8080:80", "nginx:alpine"}) {
		t.Fatalf("DockerRunDetachedArgs = %v, %v", runArgs, err)
	}

	composeArgs, err := DockerComposeUpDetachedArgs("", []string{"compose.yaml"}, "api")
	if err != nil || !slices.Equal(composeArgs, []string{"compose", "-f", "compose.yaml", "up", "-d", "api"}) {
		t.Fatalf("DockerComposeUpDetachedArgs = %v, %v", composeArgs, err)
	}

	if runtime.GOOS == "windows" {
		return
	}
	dir := t.TempDir()
	fakeDocker := filepath.Join(dir, "docker")
	script := `#!/bin/sh
case "$1" in
  ps)
    echo '{"ID":"aaa111bbb222","Names":"/demo-web","Image":"nginx:alpine","State":"running","Status":"Up 5 minutes","Ports":"0.0.0.0:8080->80/tcp","Labels":"com.docker.compose.project=demo,com.docker.compose.service=web"}'
    ;;
  start|stop|restart)
    echo "$2"
    ;;
  logs)
    echo "line-1: server ready"
    echo "line-2: listening on :80"
    ;;
  *)
    echo "unexpected $*" >&2
    exit 1
    ;;
esac
`
	if err := os.WriteFile(fakeDocker, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	containers, err := ListDockerContainers(context.Background(), fakeDocker, "")
	if err != nil {
		t.Fatalf("ListDockerContainers: %v", err)
	}
	if len(containers) != 1 || containers[0].Name != "demo-web" || containers[0].ComposeService != "web" {
		t.Fatalf("unexpected containers: %+v", containers)
	}
	out, err := RunDockerContainerAction(context.Background(), fakeDocker, "", "restart", "aaa111bbb222")
	if err != nil || out != "aaa111bbb222" {
		t.Fatalf("RunDockerContainerAction = %q, %v", out, err)
	}

	var logLines []string
	if err := StreamDockerLogs(context.Background(), fakeDocker, "", "aaa111bbb222", 50, func(line string) {
		logLines = append(logLines, line)
	}); err != nil {
		t.Fatalf("StreamDockerLogs: %v", err)
	}
	if len(logLines) != 2 || logLines[0] != "line-1: server ready" {
		t.Fatalf("unexpected log lines: %v", logLines)
	}

	// Verify unavailable daemon classification.
	downDocker := filepath.Join(dir, "docker-down")
	if err := os.WriteFile(downDocker, []byte("#!/bin/sh\necho 'Cannot connect to the Docker daemon' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := ListDockerContainers(context.Background(), downDocker, ""); !errors.Is(err, ErrDockerUnavailable) {
		t.Fatalf("expected ErrDockerUnavailable, got %v", err)
	}
}

func TestTomcatCommandAndDeployAndSpringBootResolution(t *testing.T) {
	root := t.TempDir()
	catalinaHome := filepath.Join(root, "apache-tomcat")
	if err := os.MkdirAll(filepath.Join(catalinaHome, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	warPath := filepath.Join(root, "target", "demo.war")
	if err := os.MkdirAll(filepath.Dir(warPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(warPath, []byte("PK-fake-war"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := TomcatConfig{
		ID:                "tc-1",
		Name:              "Local Tomcat",
		CatalinaHome:      catalinaHome,
		Port:              8090,
		ArtifactPath:      "target/demo.war",
		ContextPath:       "/shop",
		BeforeLaunchTool:  "maven",
		BeforeLaunchGoals: "clean package",
	}
	exe, args, err := BuildTomcatBeforeLaunchCommand(cfg, root)
	if err != nil || exe != "mvn" || !slices.Equal(args, []string{"clean", "package"}) {
		t.Fatalf("BuildTomcatBeforeLaunchCommand = (%q, %v, %v)", exe, args, err)
	}

	scriptExe, runArgs, env, err := BuildTomcatCommand(cfg, "run")
	if err != nil {
		t.Fatalf("BuildTomcatCommand: %v", err)
	}
	if !strings.HasSuffix(scriptExe, "catalina.sh") && !strings.HasSuffix(scriptExe, "catalina.bat") {
		t.Fatalf("unexpected catalina script path: %q", scriptExe)
	}
	if !slices.Equal(runArgs, []string{"run"}) {
		t.Fatalf("runArgs = %v", runArgs)
	}
	if !slices.ContainsFunc(env, func(e string) bool { return strings.Contains(e, "-Dtomcat.http.port=8090") }) {
		t.Fatalf("expected port flag in JAVA_OPTS, got %v", env)
	}

	deployed, err := DeployTomcatArtifact(cfg, root)
	if err != nil {
		t.Fatalf("DeployTomcatArtifact: %v", err)
	}
	if filepath.Base(deployed) != "shop.war" {
		t.Fatalf("deployed = %q, want shop.war", deployed)
	}

	// Spring Boot resolution priority: application.properties < CLI args < live log
	writeTestFile(t, root, "src/main/resources/application.properties", "server.port=8082\nserver.servlet.context-path=/store\n")
	sb1 := ResolveSpringBootService(root, "sb1", "ShopApp", nil, nil, "", false)
	if sb1.BaseURL != "http://localhost:8082/store" {
		t.Fatalf("sb1.BaseURL = %q", sb1.BaseURL)
	}
	sb2 := ResolveSpringBootService(root, "sb1", "ShopApp", []string{"--server.port=8085"}, nil, "", false)
	if sb2.BaseURL != "http://localhost:8085/store" {
		t.Fatalf("sb2.BaseURL = %q", sb2.BaseURL)
	}
	sb3 := ResolveSpringBootService(root, "sb1", "ShopApp", nil, nil,
		"2026-12-09 INFO Tomcat started on port 9091 (http) with context path '/v2'\n", true)
	if sb3.BaseURL != "http://localhost:9091/v2" || !sb3.Active {
		t.Fatalf("sb3 = %+v", sb3)
	}
}
