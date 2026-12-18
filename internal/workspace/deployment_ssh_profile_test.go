package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDeploymentSSHProfileSFTPOperations(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	server := startRunTargetSSHServer(t)
	configuration := SSHConfiguration{
		ID: "deploy", Name: "Deploy host", Host: server.host(), Port: server.port(), User: "dev",
		Auth: SSHAuthenticationPassword,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_, err := SSHTestConnection(ctx, configuration, "correct password")
	var hostKeyError *SSHConnectionError
	if !errors.As(err, &hostKeyError) || !hostKeyError.Trustable {
		t.Fatalf("initial SSH profile connection error = %v, want host-key confirmation", err)
	}
	if _, err := SSHTrustHostAndRetry(ctx, configuration, "correct password", hostKeyError.Fingerprint); err != nil {
		t.Fatalf("trust SSH profile host: %v", err)
	}

	project := t.TempDir()
	localSource := filepath.Join(project, "local file.txt")
	if err := os.WriteFile(localSource, []byte("deployment upload\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	folder, err := OpenFolder(project)
	if err != nil {
		t.Fatal(err)
	}
	remoteRoot := filepath.Join(server.home, "deployment")
	if err := os.Mkdir(remoteRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	settings := DeploymentSettings{Servers: []DeploymentServer{{
		ID: "sftp", Name: "Deployment host", Kind: DeploymentSFTP, SSHProfileID: configuration.ID,
		SSHProfile: &SSHProfileCredential{Configuration: configuration, Secret: "correct password"},
		RootPath:   "deployment", Mappings: []DeploymentMapping{{Local: ".", Deployment: "."}},
	}}}

	report, err := folder.DeployUpload(ctx, settings, "sftp", []string{"local file.txt"}, nil)
	if err != nil || report.Files != 1 || len(report.Errors) != 0 {
		t.Fatalf("profile-backed deployment upload = %#v, %v", report, err)
	}
	remoteSource := filepath.Join(remoteRoot, "local file.txt")
	if contents, err := os.ReadFile(remoteSource); err != nil || string(contents) != "deployment upload\n" {
		t.Fatalf("uploaded file = %q, %v", contents, err)
	}

	entries, err := folder.DeployRemoteList(ctx, settings, "sftp", "deployment", nil)
	if err != nil || len(entries) != 1 || entries[0].Name != "local file.txt" || entries[0].IsDir {
		t.Fatalf("profile-backed Remote Host listing = %#v, %v", entries, err)
	}
	if err := folder.DeployRemoteMkdir(ctx, settings, "sftp", "deployment", "created", nil); err != nil {
		t.Fatalf("create remote directory through SSH profile: %v", err)
	}
	remoteUpload := filepath.Join(t.TempDir(), "remote upload.txt")
	if err := os.WriteFile(remoteUpload, []byte("remote host upload\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	report, err = folder.DeployRemoteUpload(ctx, settings, "sftp", []string{remoteUpload}, "deployment/created", nil)
	if err != nil || report.Files != 1 || len(report.Errors) != 0 {
		t.Fatalf("profile-backed Remote Host upload = %#v, %v", report, err)
	}
	createdFile := filepath.Join(remoteRoot, "created", filepath.Base(remoteUpload))
	if contents, err := os.ReadFile(createdFile); err != nil || string(contents) != "remote host upload\n" {
		t.Fatalf("Remote Host uploaded file = %q, %v", contents, err)
	}

	renamed := "deployment/renamed file.txt"
	if err := folder.DeployRemoteRename(ctx, settings, "sftp", "deployment/local file.txt", renamed, nil); err != nil {
		t.Fatalf("rename remote file through SSH profile: %v", err)
	}
	if _, err := os.Stat(filepath.Join(remoteRoot, "local file.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old remote name still exists, stat error = %v", err)
	}
	downloaded := filepath.Join(t.TempDir(), "downloaded file.txt")
	if err := folder.DeployRemoteDownload(ctx, settings, "sftp", renamed, downloaded, nil); err != nil {
		t.Fatalf("download remote file through SSH profile: %v", err)
	}
	if contents, err := os.ReadFile(downloaded); err != nil || string(contents) != "deployment upload\n" {
		t.Fatalf("downloaded file = %q, %v", contents, err)
	}
	report, err = folder.DeployDownload(ctx, settings, "sftp", []string{"renamed file.txt"}, nil)
	if err != nil || report.Files != 1 || len(report.Errors) != 0 {
		t.Fatalf("mapped download through SSH profile = %#v, %v", report, err)
	}
	if contents, err := os.ReadFile(filepath.Join(project, "renamed file.txt")); err != nil || string(contents) != "deployment upload\n" {
		t.Fatalf("mapped downloaded file = %q, %v", contents, err)
	}
	if err := folder.DeployRemoteDelete(ctx, settings, "sftp", "deployment/created", true, nil); err != nil {
		t.Fatalf("delete remote directory through SSH profile: %v", err)
	}
	if _, err := os.Stat(filepath.Join(remoteRoot, "created")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("deleted remote directory still exists, stat error = %v", err)
	}
	if err := folder.DeployRemoteDelete(ctx, settings, "sftp", renamed, false, nil); err != nil {
		t.Fatalf("delete remote file through SSH profile: %v", err)
	}
	if _, err := os.Stat(filepath.Join(remoteRoot, "renamed file.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("deleted remote file still exists, stat error = %v", err)
	}

	encoded, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"sshProfileId":"deploy"`) || strings.Contains(string(encoded), "correct password") {
		t.Fatalf("deployment settings JSON contains unexpected SSH profile data: %s", encoded)
	}
}
