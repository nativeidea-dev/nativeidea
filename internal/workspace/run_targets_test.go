package workspace

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func writeRunTargetFixtureCommand(t *testing.T, directory, name, body string) {
	t.Helper()
	path := filepath.Join(directory, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\nset -eu\n"+body+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
}

func readRunTargetFixtureCalls(t *testing.T, path string) [][]string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var calls [][]string
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) > 0 && fields[0] == "CALL" {
			calls = append(calls, fields[1:])
		}
	}
	return calls
}

func runTargetFixtureCallContaining(calls [][]string, argument string) []string {
	for _, call := range calls {
		if slices.Contains(call, argument) {
			return call
		}
	}
	return nil
}

func TestNormalizeRunTargetsKeepsLegacySettingsUsable(t *testing.T) {
	settings := NormalizeRunTargetsSettings(RunTargetsSettings{
		Targets: []RunTarget{
			{ID: "", Name: "", Kind: "old"},
			{ID: "box", Name: "Box", Kind: RunTargetSSH},
			{ID: "box", Name: "Duplicate", Kind: RunTargetDocker},
		},
		Default: "box",
	})
	if got := settings.Targets[0]; got.ID != "target-1" || got.Name != "target-1" || got.Kind != RunTargetSSH {
		t.Fatalf("legacy target normalization = %#v", got)
	}
	if settings.Targets[2].ID != "box-2" {
		t.Fatalf("duplicate target ID was not repaired: %#v", settings.Targets)
	}
	if settings.Default != "box" {
		t.Fatalf("default target changed during normalization: %q", settings.Default)
	}
}

func TestEffectiveRunTargetSetUsesProjectOverrideAndFallsBackToGlobal(t *testing.T) {
	settings := RunTargetsSettings{
		Targets: []RunTarget{{ID: "global", Name: "Global"}},
		Default: "global",
		Projects: map[string]RunTargetSet{
			"/project": {Targets: []RunTarget{{ID: "project", Name: "Project"}}, Default: "project"},
		},
	}
	project := EffectiveRunTargetSet(settings, "/project")
	if project.Default != "project" || len(project.Targets) != 1 || project.Targets[0].ID != "project" {
		t.Fatalf("project target set = %#v", project)
	}
	global := EffectiveRunTargetSet(settings, "/other")
	if global.Default != "global" || len(global.Targets) != 1 || global.Targets[0].ID != "global" {
		t.Fatalf("global target set = %#v", global)
	}
	project.Targets[0].ComposeFiles = append(project.Targets[0].ComposeFiles, "changed")
	if settings.Projects["/project"].Targets[0].ComposeFiles != nil {
		t.Fatal("effective target set shares nested slices with persisted settings")
	}
}

func TestRunTargetDefaultsAndOptionParsing(t *testing.T) {
	if got := runTargetProjectName("my project"); got != "my-project" {
		t.Fatalf("project name = %q", got)
	}
	if got := runTargetProjectName("."); got != "project" {
		t.Fatalf("dot project name = %q", got)
	}
	for input, want := range map[string][]string{
		`--network host --label "a b"`: {"--network", "host", "--label", "a b"},
		`--label 'single quoted'`:      {"--label", "single quoted"},
		`--label a\ b`:                 {"--label", "a b"},
	} {
		got, err := parseTargetRunOptions(input)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("parseTargetRunOptions(%q) = %#v, %v, want %#v", input, got, err, want)
		}
	}
	if _, err := parseTargetRunOptions(`--label "unfinished`); err == nil {
		t.Fatal("unfinished run option quote was accepted")
	}
	for _, value := range []string{"8000:8000", "127.0.0.1:8000:8000", "8000:8000/tcp"} {
		if !validPublishedPort(value) {
			t.Fatalf("valid published port %q was rejected", value)
		}
	}
	for _, value := range []string{"0:8000", "70000:8000", "bad:8000", "8000\n8001"} {
		if validPublishedPort(value) {
			t.Fatalf("invalid published port %q was accepted", value)
		}
	}
}

func TestDockerDaemonURLLocality(t *testing.T) {
	for _, value := range []string{"", "/var/run/docker.sock", "unix:///var/run/docker.sock", "unix://remote/socket", "npipe:////./pipe/docker_engine", "tcp://localhost:2375", "http://127.0.0.1:2375", "https://[::1]:2376"} {
		if !daemonURLIsLocal(value) {
			t.Errorf("daemonURLIsLocal(%q) = false", value)
		}
	}
	for _, value := range []string{"tcp://build.example:2375", "http://192.168.1.20:2375", "ssh://user@host", "file:///var/run/docker.sock"} {
		if daemonURLIsLocal(value) {
			t.Errorf("daemonURLIsLocal(%q) = true", value)
		}
	}
}

func TestComposeContainerRootFollowsClosestProjectBindMount(t *testing.T) {
	root := t.TempDir()
	parent := filepath.Dir(root)
	config := `{"services":{"web":{"volumes":[
		{"type":"volume","source":"data","target":"/data"},
		{"type":"bind","source":"` + parent + `","target":"/src"},
		{"type":"bind","source":"` + root + `","target":"/app/"}
	]},"worker":{"volumes":[{"type":"bind","source":"` + parent + `","target":"/src"}]},"db":{}}}`
	if got, err := composeContainerRoot(config, "web", root); err != nil || got != "/app" {
		t.Fatalf("web compose root = %q, %v", got, err)
	}
	if got, err := composeContainerRoot(config, "worker", root); err != nil || got != "/src/"+filepath.Base(root) {
		t.Fatalf("worker compose root = %q, %v", got, err)
	}
	if _, err := composeContainerRoot(config, "db", root); err == nil {
		t.Fatal("service without project mount was accepted")
	}
	if _, err := composeContainerRoot(config, "missing", root); err == nil {
		t.Fatal("missing Compose service was accepted")
	}
}

func TestComposeFilesStayInsideProjectAndUseAbsolutePaths(t *testing.T) {
	root := t.TempDir()
	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	files, err := folder.composeFiles([]string{"compose.yaml", "./compose.dev.yaml"})
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if !filepath.IsAbs(file) || filepath.Dir(file) != root {
			t.Fatalf("Compose file path = %q", file)
		}
	}
	for _, file := range []string{"../compose.yaml", filepath.Join(os.TempDir(), "compose.yaml")} {
		if _, err := folder.composeFiles([]string{file}); err == nil {
			t.Fatalf("outside Compose file %q was accepted", file)
		}
	}
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "compose.yaml"), []byte("services: {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "compose.yaml"), filepath.Join(root, "linked.yaml")); err != nil {
		t.Fatal(err)
	}
	if _, err := folder.composeFiles([]string{"linked.yaml"}); err == nil {
		t.Fatal("Compose symlink escaping the project was accepted")
	}
	if err := os.Mkdir(filepath.Join(root, "configs"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "configs", "external")); err != nil {
		t.Fatal(err)
	}
	if _, err := folder.composeFiles([]string{"configs/external/compose.yaml"}); err == nil {
		t.Fatal("Compose path through an escaping directory symlink was accepted")
	}
}

func TestRunTargetDockerAndComposeArgv(t *testing.T) {
	root := t.TempDir()
	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	tools := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "commands.log")
	if err := os.WriteFile(logPath, nil, 0600); err != nil {
		t.Fatal(err)
	}
	writeRunTargetFixtureCommand(t, tools, "docker", `
printf 'CALL' >> "$RUN_TARGET_LOG"
for arg in "$@"; do printf '\t%s' "$arg" >> "$RUN_TARGET_LOG"; done
printf '\n' >> "$RUN_TARGET_LOG"
printf 'ENV\tAPP_MODE=%s\n' "${APP_MODE:-<unset>}" >> "$RUN_TARGET_LOG"
if [ "${1:-}" = "context" ] && [ "${2:-}" = "inspect" ]; then
    printf '%s\n' "${RUN_TARGET_DAEMON:-unix:///var/run/docker.sock}"
    exit 0
fi
has_config=0
for arg in "$@"; do
    if [ "$arg" = "config" ]; then has_config=1; fi
done
if [ "$has_config" = "1" ]; then
    printf '%s\n' '{"services":{"web":{"volumes":[{"type":"bind","source":"'"$RUN_TARGET_PROJECT"'","target":"/app"}]}}}'
    exit 0
fi
printf 'docker fixture output\n'`)
	t.Setenv("PATH", tools+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("RUN_TARGET_LOG", logPath)
	t.Setenv("RUN_TARGET_PROJECT", root)
	t.Setenv("RUN_TARGET_DAEMON", "unix:///var/run/docker.sock")
	t.Setenv("DOCKER_HOST", "")
	t.Setenv("DOCKER_CONTEXT", "")
	task := GoTask{
		Kind:        GoRun,
		Arguments:   []string{"--port", "8080"},
		Environment: []string{"APP_MODE=dev"},
	}
	dockerTarget := RunTarget{
		Kind:             RunTargetDocker,
		DockerConnection: "local",
		Image:            "golang:1.25",
		ContainerRoot:    "/workspaces/project",
		Ports:            []string{"127.0.0.1:8080:8080"},
		RunOptions:       `--network host --label "a b"`,
	}
	var dockerEvents []GoEvent
	if err := folder.RunGoOnTarget(context.Background(), task, dockerTarget, func(event GoEvent) {
		dockerEvents = append(dockerEvents, event)
	}); err != nil {
		t.Fatal(err)
	}
	calls := readRunTargetFixtureCalls(t, logPath)
	dockerCall := runTargetFixtureCallContaining(calls, "run")
	if dockerCall == nil {
		t.Fatalf("Docker run call missing from %#v", calls)
	}
	wantDocker := []string{
		"--context", "local", "run", "--rm", "--interactive", "--init",
		"--volume", filepath.ToSlash(root) + ":/workspaces/project",
		"--workdir", "/workspaces/project",
		"--env", "APP_MODE",
		"--publish", "127.0.0.1:8080:8080",
	}
	if user, ok := projectOwner(root); ok {
		wantDocker = append(wantDocker, "--user", user)
	}
	wantDocker = append(wantDocker, "--network", "host", "--label", "a b", "golang:1.25", "go", "run", ".", "--port", "8080")
	if !reflect.DeepEqual(dockerCall, wantDocker) {
		t.Fatalf("Docker argv = %#v, want %#v", dockerCall, wantDocker)
	}
	assertRunTargetEnvironmentWasPassed(t, logPath)
	assertRunTargetCommandLogHidesEnvironment(t, dockerEvents)

	if err := os.WriteFile(logPath, nil, 0600); err != nil {
		t.Fatal(err)
	}
	composeTarget := RunTarget{
		Kind:             RunTargetCompose,
		DockerConnection: "local",
		ComposeFiles:     []string{"compose.yaml", "compose.dev.yaml"},
		Service:          "web",
		Ports:            []string{"8000:8000"},
		RunOptions:       "--network bridge",
	}
	var composeEvents []GoEvent
	if err := folder.RunGoOnTarget(context.Background(), task, composeTarget, func(event GoEvent) {
		composeEvents = append(composeEvents, event)
	}); err != nil {
		t.Fatal(err)
	}
	calls = readRunTargetFixtureCalls(t, logPath)
	composeConfigCall := runTargetFixtureCallContaining(calls, "config")
	wantComposeConfig := []string{
		"--context", "local", "compose", "--file", filepath.Join(root, "compose.yaml"), "--file", filepath.Join(root, "compose.dev.yaml"),
		"config", "--format", "json",
	}
	if !reflect.DeepEqual(composeConfigCall, wantComposeConfig) {
		t.Fatalf("Compose config argv = %#v, want %#v", composeConfigCall, wantComposeConfig)
	}
	composeCall := runTargetFixtureCallContaining(calls, "run")
	if composeCall == nil {
		t.Fatalf("Compose run call missing from %#v", calls)
	}
	wantCompose := []string{
		"--context", "local", "compose", "--file", filepath.Join(root, "compose.yaml"), "--file", filepath.Join(root, "compose.dev.yaml"),
		"run", "--rm", "--no-TTY", "--workdir", "/app", "--env", "APP_MODE", "--publish", "8000:8000",
	}
	if user, ok := projectOwner(root); ok {
		wantCompose = append(wantCompose, "--user", user)
	}
	wantCompose = append(wantCompose, "--network", "bridge", "web", "go", "run", ".", "--port", "8080")
	if !reflect.DeepEqual(composeCall, wantCompose) {
		t.Fatalf("Compose argv = %#v, want %#v", composeCall, wantCompose)
	}
	assertRunTargetEnvironmentWasPassed(t, logPath)
	assertRunTargetCommandLogHidesEnvironment(t, composeEvents)

	t.Setenv("RUN_TARGET_DAEMON", "tcp://build.example:2375")
	if err := folder.RunGoOnTarget(context.Background(), task, dockerTarget, func(GoEvent) {}); err == nil || !strings.Contains(err.Error(), "remote daemon") {
		t.Fatalf("remote Docker daemon was accepted: %v", err)
	}
}

func TestRunTargetSSHArgvAndSync(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "cmd"), 0700); err != nil {
		t.Fatal(err)
	}
	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	tools := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "commands.log")
	if err := os.WriteFile(logPath, nil, 0600); err != nil {
		t.Fatal(err)
	}
	callLogger := `printf 'CALL' >> "$RUN_TARGET_LOG"
for arg in "$@"; do printf '\t%s' "$arg" >> "$RUN_TARGET_LOG"; done
printf '\n' >> "$RUN_TARGET_LOG"`
	writeRunTargetFixtureCommand(t, tools, "ssh", callLogger+"\nprintf 'ssh fixture output\\n'")
	writeRunTargetFixtureCommand(t, tools, "rsync", callLogger+"\nprintf 'rsync fixture output\\n'")
	t.Setenv("PATH", tools+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("RUN_TARGET_LOG", logPath)
	task := GoTask{
		Kind:        GoRun,
		Directory:   "cmd",
		Arguments:   []string{"--name", "hello world"},
		Environment: []string{"APP_MODE=dev"},
	}
	target := RunTarget{Kind: RunTargetSSH, SSHConfig: "dev@host", SyncBeforeRun: true}
	var events []GoEvent
	if err := folder.RunGoOnTarget(context.Background(), task, target, func(event GoEvent) {
		events = append(events, event)
	}); err != nil {
		t.Fatal(err)
	}
	calls := readRunTargetFixtureCalls(t, logPath)
	var sshCalls, rsyncCalls [][]string
	for _, call := range calls {
		if len(call) == 0 {
			continue
		}
		switch call[0] {
		case "--":
			sshCalls = append(sshCalls, call)
		case "-az":
			rsyncCalls = append(rsyncCalls, call)
		}
	}
	if len(sshCalls) != 2 || len(rsyncCalls) != 1 {
		t.Fatalf("SSH and rsync calls = %#v, want two SSH and one rsync call", calls)
	}
	projectName := runTargetProjectName(root)
	wantMkdir := []string{"--", "dev@host", "'mkdir' '-p' " + shellPath("~/"+projectName)}
	if !reflect.DeepEqual(sshCalls[0], wantMkdir) {
		t.Fatalf("SSH mkdir argv = %#v, want %#v", sshCalls[0], wantMkdir)
	}
	wantRsync := []string{"-az"}
	for _, excluded := range runTargetSyncExcludes {
		wantRsync = append(wantRsync, "--exclude", excluded)
	}
	wantRsync = append(wantRsync, "--", root+string(os.PathSeparator), "dev@host:~/"+projectName+"/")
	if !reflect.DeepEqual(rsyncCalls[0], wantRsync) {
		t.Fatalf("rsync argv = %#v, want %#v", rsyncCalls[0], wantRsync)
	}
	wantRun := []string{
		"--", "dev@host",
		"cd " + shellPath("~/"+projectName+"/cmd") + " && APP_MODE='dev' 'go' 'run' '.' '--name' 'hello world'",
	}
	if !reflect.DeepEqual(sshCalls[1], wantRun) {
		t.Fatalf("SSH run argv = %#v, want %#v", sshCalls[1], wantRun)
	}
	assertRunTargetCommandLogHidesEnvironment(t, events)
}

func assertRunTargetEnvironmentWasPassed(t *testing.T, logPath string) {
	t.Helper()
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "ENV\tAPP_MODE=dev\n") {
		t.Fatalf("target process did not receive APP_MODE: %s", data)
	}
}

func assertRunTargetCommandLogHidesEnvironment(t *testing.T, events []GoEvent) {
	t.Helper()
	for _, event := range events {
		if event.Action == "command" && strings.Contains(event.Output, "APP_MODE=dev") {
			t.Fatalf("command event exposed the environment value: %q", event.Output)
		}
	}
}
