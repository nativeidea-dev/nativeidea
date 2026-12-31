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

func writeTestFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", full, err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", full, err)
	}
}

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

func TestDockerImagesVolumesNetworksInspectMaskingAndStats(t *testing.T) {
	// 1. Images / Volumes / Networks parsers
	imgs, err := ParseDockerImagesJSONLines([]byte("{\"ID\":\"img123456789\",\"Repository\":\"nginx\",\"Tag\":\"alpine\",\"Size\":\"42.1MB\",\"CreatedSince\":\"2 days ago\"}\n"))
	if err != nil || len(imgs) != 1 || imgs[0].Repository != "nginx" || imgs[0].Tag != "alpine" {
		t.Fatalf("ParseDockerImagesJSONLines = %+v, %v", imgs, err)
	}
	vols, err := ParseDockerVolumesJSONLines([]byte("{\"Name\":\"pg_data\",\"Driver\":\"local\",\"Mountpoint\":\"/var/lib/docker/volumes/pg_data/_data\",\"Scope\":\"local\"}\n"))
	if err != nil || len(vols) != 1 || vols[0].Name != "pg_data" {
		t.Fatalf("ParseDockerVolumesJSONLines = %+v, %v", vols, err)
	}
	nets, err := ParseDockerNetworksJSONLines([]byte("{\"ID\":\"net987654321\",\"Name\":\"shop_default\",\"Driver\":\"bridge\",\"Scope\":\"local\"}\n"))
	if err != nil || len(nets) != 1 || nets[0].Name != "shop_default" {
		t.Fatalf("ParseDockerNetworksJSONLines = %+v, %v", nets, err)
	}

	// 2. Inspect parser: properties, mounts, networks, loopback port URLs, AND Batch 2 secret/URL redaction.
	inspectRaw := []byte(`[{
		"Id": "abc123456789deadbeef",
		"Name": "/shop-api",
		"Created": "2026-12-20T10:00:00Z",
		"State": {"Status": "running", "Running": true},
		"Config": {
			"Image": "shop/api:1.2",
			"Env": [
				"APP_ENV=prod",
				"DB_PASSWORD=superSecretPassword1",
				"API_TOKEN=tok_live_987",
				"SESSION_COOKIE=sid=cookieSecret",
				"DATABASE_URL=postgres://admin:dbPass42@db.internal:5432/shop?password=qSecret&sslmode=disable",
				"REDIS_URL=redis://:redisPass88@127.0.0.1:6379/0",
				"AZURE_CONNECTION_STRING=AccountKey=connSecret"
			]
		},
		"Mounts": [
			{"Type": "bind", "Source": "/srv/data", "Destination": "/app/data", "Mode": "rw", "RW": true}
		],
		"NetworkSettings": {
			"Ports": {
				"8080/tcp": [{"HostIp": "0.0.0.0", "HostPort": "18080"}],
				"8081/tcp": [{"HostIp": "::", "HostPort": "18081"}],
				"8443/tcp": [{"HostIp": "127.0.0.1", "HostPort": "18443"}],
				"9000/tcp": [{"HostIp": "10.20.30.40", "HostPort": "19000"}]
			},
			"Networks": {"shop_default": {}, "bridge": {}}
		}
	}]`)
	insp, err := ParseDockerInspectJSON(inspectRaw)
	if err != nil {
		t.Fatalf("ParseDockerInspectJSON: %v", err)
	}
	if insp.Name != "shop-api" || insp.Image != "shop/api:1.2" || len(insp.Mounts) != 1 || len(insp.Networks) != 2 {
		t.Fatalf("unexpected inspect metadata: %+v", insp)
	}
	portURLs := map[string]string{}
	for _, pb := range insp.Ports {
		portURLs[pb.ContainerPort] = pb.URL
	}
	if portURLs["8080"] != "http://127.0.0.1:18080" {
		t.Fatalf("8080 URL = %q, want http://127.0.0.1:18080", portURLs["8080"])
	}
	if portURLs["8081"] != "http://127.0.0.1:18081" {
		t.Fatalf("8081 URL = %q, want http://127.0.0.1:18081", portURLs["8081"])
	}
	if portURLs["8443"] != "https://127.0.0.1:18443" {
		t.Fatalf("8443 URL = %q, want https://127.0.0.1:18443", portURLs["8443"])
	}
	if portURLs["9000"] != "" {
		t.Fatalf("non-loopback HostIp must not produce clickable URL, got %q", portURLs["9000"])
	}
	envMap := map[string]DockerEnvEntry{}
	for _, e := range insp.Env {
		envMap[e.Key] = e
	}
	for _, leaked := range []string{"superSecretPassword1", "tok_live_987", "cookieSecret", "dbPass42", "qSecret", "redisPass88", "connSecret"} {
		for _, e := range insp.Env {
			if strings.Contains(e.Value, leaked) {
				t.Fatalf("Docker inspect env leaked secret %q in %s=%q", leaked, e.Key, e.Value)
			}
		}
	}
	if envMap["APP_ENV"].Value != "prod" || envMap["APP_ENV"].Masked {
		t.Fatalf("non-sensitive APP_ENV should stay unmasked: %+v", envMap["APP_ENV"])
	}
	if !strings.Contains(envMap["DATABASE_URL"].Value, "admin:******@db.internal") || !envMap["DATABASE_URL"].Masked {
		t.Fatalf("DATABASE_URL should redact credentials: %+v", envMap["DATABASE_URL"])
	}
	if !strings.Contains(envMap["REDIS_URL"].Value, "redis://:******@127.0.0.1:6379/0") || !envMap["REDIS_URL"].Masked {
		t.Fatalf("REDIS_URL should redact empty-user password: %+v", envMap["REDIS_URL"])
	}

	// 3. Stats parser (valid + NaN/Inf rejection)
	stats, err := ParseDockerStatsJSON([]byte(`{"CPUPerc":"14.25%","MemUsage":"256MiB / 2GiB","MemPerc":"12.50%","NetIO":"1.2MB / 340kB","BlockIO":"4MB / 0B","PIDs":"18"}`))
	if err != nil {
		t.Fatalf("ParseDockerStatsJSON: %v", err)
	}
	if stats.CPUPercent != 14.25 || stats.MemUsedMB != 256 || stats.MemLimitMB != 2048 || stats.PIDs != 18 {
		t.Fatalf("unexpected parsed stats: %+v", stats)
	}
	badStats, err := ParseDockerStatsJSON([]byte(`{"CPUPerc":"NaN%","MemUsage":"InfMiB / --","MemPerc":"--","PIDs":"--"}`))
	if err != nil {
		t.Fatalf("ParseDockerStatsJSON bad values: %v", err)
	}
	if badStats.CPUPercent >= 0 || badStats.MemUsedMB >= 0 || badStats.PIDs >= 0 {
		t.Fatalf("NaN/Inf/-- stats must stay unavailable (-1), got %+v", badStats)
	}

	// 4. Batch container action arg validation
	batchArgs, err := DockerContainersBatchActionArgs("", "restart", []string{"c1", "c2"})
	if err != nil || len(batchArgs) != 3 || batchArgs[0] != "restart" {
		t.Fatalf("DockerContainersBatchActionArgs = %v, %v", batchArgs, err)
	}
	if _, err := DockerContainersBatchActionArgs("", "rm", []string{"c1"}); err == nil {
		t.Fatal("unsupported batch action must be rejected")
	}
	if _, err := DockerContainersBatchActionArgs("", "stop", []string{"--bad"}); err == nil {
		t.Fatal("flag-like container ID must be rejected")
	}
}

func TestDeployTomcatArtifactValidationAndSymlinkRejection(t *testing.T) {
	root := t.TempDir()
	catalinaHome := filepath.Join(root, "tomcat")
	webapps := filepath.Join(catalinaHome, "webapps")
	if err := os.MkdirAll(webapps, 0o755); err != nil {
		t.Fatal(err)
	}
	warPath := filepath.Join(root, "app.war")
	warBody := []byte("PK-streamed-war-payload")
	if err := os.WriteFile(warPath, warBody, 0o644); err != nil {
		t.Fatal(err)
	}

	// Reject traversal, backslashes, control chars, empty segments, and leading hyphens.
	badContexts := []string{
		"../evil",
		"/../evil",
		"/shop/../other",
		"..",
		"shop\\evil",
		"/shop//v1",
		"/-bad",
		"/shop\x01",
		"/shop\n",
	}
	for _, ctxPath := range badContexts {
		_, err := DeployTomcatArtifact(TomcatConfig{
			CatalinaHome: catalinaHome,
			ArtifactPath: warPath,
			ContextPath:  ctxPath,
		}, root)
		if err == nil {
			t.Fatalf("expected DeployTomcatArtifact to reject context path %q", ctxPath)
		}
	}

	// Valid single, nested, and root context paths succeed via streaming io.Copy.
	for _, tc := range []struct {
		ctxPath  string
		wantBase string
	}{
		{ctxPath: "/shop", wantBase: "shop.war"},
		{ctxPath: "/api/v1", wantBase: "api#v1.war"},
		{ctxPath: "/", wantBase: "ROOT.war"},
	} {
		dest, err := DeployTomcatArtifact(TomcatConfig{
			CatalinaHome: catalinaHome,
			ArtifactPath: warPath,
			ContextPath:  tc.ctxPath,
		}, root)
		if err != nil {
			t.Fatalf("DeployTomcatArtifact(%q): %v", tc.ctxPath, err)
		}
		if filepath.Base(dest) != tc.wantBase {
			t.Fatalf("DeployTomcatArtifact(%q) base = %q, want %q", tc.ctxPath, filepath.Base(dest), tc.wantBase)
		}
		got, err := os.ReadFile(dest)
		if err != nil || string(got) != string(warBody) {
			t.Fatalf("deployed file mismatch: %q, %v", string(got), err)
		}
	}

	// Symlink escape inside webapps must be refused without overwriting outside file.
	if runtime.GOOS != "windows" {
		outside := filepath.Join(t.TempDir(), "outside.txt")
		if err := os.WriteFile(outside, []byte("keep-intact"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(webapps, "escape.war")); err != nil {
			t.Fatal(err)
		}
		if _, err := DeployTomcatArtifact(TomcatConfig{
			CatalinaHome: catalinaHome,
			ArtifactPath: warPath,
			ContextPath:  "/escape",
		}, root); err == nil {
			t.Fatal("expected DeployTomcatArtifact to reject symlink target in webapps")
		}
		got, err := os.ReadFile(outside)
		if err != nil || string(got) != "keep-intact" {
			t.Fatalf("symlink target outside webapps was modified: %q, %v", string(got), err)
		}
	}
}

func TestDockerValidationAndOutputCap(t *testing.T) {
	// Control characters and leading hyphens rejected in identifiers and connections.
	for _, bad := range []string{"-flag", "--host=evil", "abc\x01def", "abc\x1b[31m", "abc\x7f", "a b"} {
		if err := validateDockerIdentifier(bad); err == nil {
			t.Fatalf("validateDockerIdentifier(%q) should fail", bad)
		}
		if args := DockerPSArgs(bad); slices.Contains(args, "--context") {
			t.Fatalf("DockerPSArgs(%q) must not prepend invalid --context: %v", bad, args)
		}
		if _, err := DockerActionArgs(bad, "start", "c1"); err == nil {
			t.Fatalf("DockerActionArgs(%q) should fail", bad)
		}
		if _, err := DockerInspectArgs(bad, "c1"); err == nil {
			t.Fatalf("DockerInspectArgs(%q) should fail", bad)
		}
		if _, err := DockerStatsArgs(bad, "c1"); err == nil {
			t.Fatalf("DockerStatsArgs(%q) should fail", bad)
		}
		if _, err := DockerLogsArgs(bad, "c1", 50, false); err == nil {
			t.Fatalf("DockerLogsArgs(%q) should fail", bad)
		}
		if _, err := ListDockerContainers(context.Background(), "docker", bad); err == nil {
			t.Fatalf("ListDockerContainers(%q) should fail", bad)
		}
	}

	// Compose file validation rejects leading '-', traversal, absolute paths, and control chars.
	for _, badFile := range []string{"-evil.yml", "../compose.yml", "/etc/compose.yml", "a\\b.yml", "compose\x01.yml"} {
		if _, err := DockerComposeUpDetachedArgs("", []string{badFile}, ""); err == nil {
			t.Fatalf("DockerComposeUpDetachedArgs(%q) should fail", badFile)
		}
	}
	if args, err := DockerComposeUpDetachedArgs("remote-ctx", []string{"deploy/compose.yml"}, "web"); err != nil {
		t.Fatalf("DockerComposeUpDetachedArgs valid failed: %v", err)
	} else if !slices.Equal(args, []string{"--context", "remote-ctx", "compose", "-f", filepath.Clean("deploy/compose.yml"), "up", "-d", "web"}) {
		t.Fatalf("unexpected compose args: %v", args)
	}

	// Capped output buffer bounds memory without failing writes.
	capBuf := &cappedOutputBuffer{limit: 16}
	n, err := capBuf.Write([]byte("0123456789abcdef-overflow"))
	if err != nil || n != len("0123456789abcdef-overflow") {
		t.Fatalf("cappedOutputBuffer.Write = (%d, %v)", n, err)
	}
	if !capBuf.truncated || capBuf.String() != "0123456789abcdef" {
		t.Fatalf("cappedOutputBuffer = (%q, truncated=%v)", capBuf.String(), capBuf.truncated)
	}
}
