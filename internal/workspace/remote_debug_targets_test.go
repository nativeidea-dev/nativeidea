package workspace

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestRemotePythonAndNodeDebugTargetPlansAndPathMapping(t *testing.T) {
	localRoot := filepath.Join(t.TempDir(), "myproject")

	// 1. SSH Python debugpy
	pySSH, err := BuildRemotePythonDebugPlan(localRoot, RunTarget{
		Kind:        RunTargetSSH,
		SSHConfig:   "dev@box.internal",
		ProjectRoot: "/srv/myproject",
		Python:      "/opt/venv/bin/python",
	}, "app/main.py", false, []string{"--verbose"}, []string{"APP_ENV=dev"}, 15678, 5678)
	if err != nil {
		t.Fatalf("BuildRemotePythonDebugPlan SSH: %v", err)
	}
	if pySSH.Command != "ssh" || pySSH.AdapterID != "debugpy" {
		t.Fatalf("unexpected SSH python spec: %+v", pySSH)
	}
	if !slices.Contains(pySSH.Args, "127.0.0.1:15678:127.0.0.1:5678") {
		t.Fatalf("missing SSH loopback forward in args: %v", pySSH.Args)
	}
	remoteCmd := pySSH.Args[len(pySSH.Args)-1]
	if !strings.Contains(remoteCmd, "debugpy") || !strings.Contains(remoteCmd, "--wait-for-client") {
		t.Fatalf("missing debugpy launch in SSH remote cmd: %q", remoteCmd)
	}

	// 2. Docker Node.js --inspect-brk
	nodeDocker, err := BuildRemoteNodeDebugPlan(localRoot, RunTarget{
		Kind:          RunTargetDocker,
		Image:         "node:22-alpine",
		ContainerRoot: "/app",
	}, "src/index.js", []string{"--port", "3000"}, []string{"NODE_ENV=development"}, 19229, 9229)
	if err != nil {
		t.Fatalf("BuildRemoteNodeDebugPlan Docker: %v", err)
	}
	if nodeDocker.AdapterID != "js-debug" || !slices.Contains(nodeDocker.Args, "127.0.0.1:19229:9229") {
		t.Fatalf("unexpected Docker node spec: %+v", nodeDocker)
	}
	if !slices.Contains(nodeDocker.Args, "--inspect-brk=0.0.0.0:9229") {
		t.Fatalf("missing --inspect-brk in Docker node args: %v", nodeDocker.Args)
	}

	// 3. Compose Python module debug
	pyCompose, err := BuildRemotePythonDebugPlan(localRoot, RunTarget{
		Kind:          RunTargetCompose,
		ComposeFiles:  []string{"compose.yaml"},
		Service:       "worker",
		ContainerRoot: "/code",
	}, "pytest", true, []string{"-k", "smoke"}, nil, 15679, 5678)
	if err != nil {
		t.Fatalf("BuildRemotePythonDebugPlan Compose: %v", err)
	}
	if !slices.Contains(pyCompose.Args, "compose") || !slices.Contains(pyCompose.Args, "worker") || !slices.Contains(pyCompose.Args, "pytest") {
		t.Fatalf("unexpected Compose python args: %v", pyCompose.Args)
	}

	// 4. WSL Node.js debug
	nodeWSL, err := BuildRemoteNodeDebugPlan(localRoot, RunTarget{
		Kind:        RunTargetWSL,
		WSLDistro:   "Ubuntu-24.04",
		ProjectRoot: "/home/dev/myproject",
	}, "server.js", nil, nil, 19229, 9229)
	if err != nil {
		t.Fatalf("BuildRemoteNodeDebugPlan WSL: %v", err)
	}
	if nodeWSL.Command != "wsl.exe" || nodeWSL.LocalPort != 9229 || !slices.Contains(nodeWSL.Args, "Ubuntu-24.04") {
		t.Fatalf("unexpected WSL node spec: %+v", nodeWSL)
	}

	// 5. Path mapping round-trip
	mappedLocal := MapRemoteToLocalPath("/srv/myproject/app/routes.py", pySSH.PathMappings)
	wantLocal := filepath.Join(localRoot, "app", "routes.py")
	if mappedLocal != wantLocal {
		t.Fatalf("MapRemoteToLocalPath = %q, want %q", mappedLocal, wantLocal)
	}
	mappedRemote := MapLocalToRemotePath(wantLocal, pySSH.PathMappings)
	if mappedRemote != "/srv/myproject/app/routes.py" {
		t.Fatalf("MapLocalToRemotePath = %q", mappedRemote)
	}
}

func TestFindDevContainerConfigJSONC(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, ".devcontainer/devcontainer.json", `{
		// Go & Node workspace
		"name": "Acme Dev",
		/* container image */
		"image": "mcr.microsoft.com/devcontainers/go:1.24",
		"workspaceFolder": "/workspaces/acme",
	}`)
	cfg, err := FindDevContainerConfig(root)
	if err != nil {
		t.Fatalf("FindDevContainerConfig: %v", err)
	}
	if cfg.Name != "Acme Dev" || cfg.WorkspaceFolder != "/workspaces/acme" {
		t.Fatalf("unexpected devcontainer summary: %+v", cfg)
	}
}
