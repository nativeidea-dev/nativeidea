package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/secsy/goftp"
)

func TestFTPDeploymentValidationAndAddress(t *testing.T) {
	tests := []struct {
		name string
		host string
		port int
		want string
		bad  bool
	}{
		{name: "default port", host: "example.test", want: "example.test:21"},
		{name: "custom port", host: "example.test", port: 2121, want: "example.test:2121"},
		{name: "IPv6", host: "2001:db8::1", want: "[2001:db8::1]:21"},
		{name: "invalid host", host: "example.test/path", bad: true},
		{name: "invalid port", host: "example.test", port: 65536, bad: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := DeploymentServer{Kind: DeploymentFTP, FTP: FTPConnection{Host: test.host, Port: test.port}}
			address, err := deploymentFTPAddress(server)
			if test.bad {
				if err == nil {
					t.Fatalf("deploymentFTPAddress(%#v) succeeded, want an error", server.FTP)
				}
				return
			}
			if err != nil || address != test.want {
				t.Fatalf("deploymentFTPAddress(%#v) = %q, %v, want %q", server.FTP, address, err, test.want)
			}
		})
	}
}

func TestDeploymentFTPPasswordIsNotPersisted(t *testing.T) {
	settings := DeploymentSettings{Servers: []DeploymentServer{{
		ID: "ftp", Name: "FTP", Kind: DeploymentFTP,
		FTP: FTPConnection{Host: "example.test", User: "deploy", Password: "do-not-persist"},
	}}}
	data, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte("do-not-persist")) || bytes.Contains(data, []byte("password")) {
		t.Fatalf("deployment settings JSON contains a password: %s", data)
	}
	var restored DeploymentSettings
	if err := json.Unmarshal(data, &restored); err != nil {
		t.Fatal(err)
	}
	if restored.Servers[0].FTP.Password != "" {
		t.Fatalf("restored FTP password = %q, want empty", restored.Servers[0].FTP.Password)
	}
}

func TestValidateDeploymentFTPPath(t *testing.T) {
	for _, remote := range []string{"file name.go", "/srv/app/file.go", "folder/child.go"} {
		if err := validateDeploymentFTPPath(remote); err != nil {
			t.Errorf("validateDeploymentFTPPath(%q): %v", remote, err)
		}
	}
	for _, remote := range []string{"file\r\nDELE *", "folder\x00file", "../outside", "folder/../../outside"} {
		if err := validateDeploymentFTPPath(remote); err == nil {
			t.Errorf("validateDeploymentFTPPath(%q) succeeded, want an error", remote)
		}
	}
}

type fakeFTPClient struct {
	root string
}

func (client fakeFTPClient) Close() error { return nil }

func (client fakeFTPClient) Delete(remote string) error {
	return os.Remove(client.local(remote))
}

func (client fakeFTPClient) Getwd() (string, error) { return "/", nil }

func (client fakeFTPClient) Mkdir(remote string) (string, error) {
	local := client.local(remote)
	return local, os.Mkdir(local, 0700)
}

func (client fakeFTPClient) OpenRawConn() (goftp.RawConn, error) { return fakeFTPControl{}, nil }

func (client fakeFTPClient) ReadDir(remote string) ([]os.FileInfo, error) {
	entries, err := os.ReadDir(client.local(remote))
	if err != nil {
		return nil, err
	}
	result := make([]os.FileInfo, 0, len(entries))
	for _, entry := range entries {
		info, infoErr := entry.Info()
		if infoErr != nil {
			return nil, infoErr
		}
		result = append(result, info)
	}
	return result, nil
}

func (client fakeFTPClient) Rename(oldRemote, newRemote string) error {
	return os.Rename(client.local(oldRemote), client.local(newRemote))
}

func (client fakeFTPClient) Retrieve(remote string, destination io.Writer) error {
	input, err := os.Open(client.local(remote))
	if err != nil {
		return err
	}
	defer input.Close()
	_, err = io.Copy(destination, input)
	return err
}

func (client fakeFTPClient) Rmdir(remote string) error {
	return os.Remove(client.local(remote))
}

func (client fakeFTPClient) Stat(remote string) (os.FileInfo, error) {
	return os.Stat(client.local(remote))
}

func (client fakeFTPClient) Store(remote string, source io.Reader) error {
	local := client.local(remote)
	if err := os.MkdirAll(filepath.Dir(local), 0700); err != nil {
		return err
	}
	output, err := os.OpenFile(local, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(output, source)
	closeErr := output.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

func (client fakeFTPClient) local(remote string) string {
	remote = path.Clean("/" + strings.TrimLeft(filepath.ToSlash(remote), "/"))
	return filepath.Join(client.root, filepath.FromSlash(strings.TrimPrefix(remote, "/")))
}

type fakeFTPControl struct{}

func (fakeFTPControl) SendCommand(command string, _ ...interface{}) (int, string, error) {
	if strings.HasPrefix(command, "FEAT") {
		return 211, "Features\n MFMT\n End", nil
	}
	if strings.HasPrefix(command, "MFMT") {
		return 213, "timestamp updated", nil
	}
	return 200, "ok", nil
}

func (fakeFTPControl) PrepareDataConn() (func() (net.Conn, error), error) {
	return nil, errors.New("data connection is not used in timestamp tests")
}

func (fakeFTPControl) ReadResponse() (int, string, error) { return 200, "ok", nil }
func (fakeFTPControl) Close() error                       { return nil }

func TestFTPDeploymentOperations(t *testing.T) {
	project := t.TempDir()
	remoteRoot := t.TempDir()
	if err := os.MkdirAll(filepath.Join(remoteRoot, "srv", "app"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "main.go"), []byte("package main\n"), 0600); err != nil {
		t.Fatal(err)
	}
	folder, err := OpenFolder(project)
	if err != nil {
		t.Fatal(err)
	}
	folder.SetRestricted(false)
	var configs []goftp.Config
	dial := dialDeploymentFTP
	dialDeploymentFTP = func(config goftp.Config, address string) (deploymentFTPClient, error) {
		configs = append(configs, config)
		if address == "" {
			return nil, fmt.Errorf("empty FTP address")
		}
		return fakeFTPClient{root: remoteRoot}, nil
	}
	t.Cleanup(func() { dialDeploymentFTP = dial })
	settings := DeploymentSettings{Servers: []DeploymentServer{{
		ID: "ftp", Name: "FTP", Kind: DeploymentFTP, RootPath: "/srv/app",
		FTP: FTPConnection{Host: "ftp.example.test", User: "deploy", Password: "secret", Passive: true},
	}}, PreserveTimestamps: true}
	ctx := context.Background()
	if err := DeploymentTestConnection(ctx, settings.Servers[0]); err != nil {
		t.Fatal(err)
	}
	report, err := folder.DeployUpload(ctx, settings, "ftp", []string{"main.go"}, nil)
	if err != nil || report.Files != 1 {
		t.Fatalf("upload report=%#v err=%v", report, err)
	}
	remoteFile := filepath.Join(remoteRoot, "srv", "app", "main.go")
	if data, readErr := os.ReadFile(remoteFile); readErr != nil || string(data) != "package main\n" {
		t.Fatalf("uploaded data=%q err=%v", data, readErr)
	}
	entries, err := folder.DeployRemoteList(ctx, settings, "ftp", "/srv/app", nil)
	if err != nil || len(entries) != 1 || entries[0].Name != "main.go" {
		t.Fatalf("remote entries=%#v err=%v", entries, err)
	}
	if err := folder.DeployRemoteRename(ctx, settings, "ftp", "/srv/app/main.go", "/srv/app/renamed.go", nil); err != nil {
		t.Fatal(err)
	}
	if err := folder.DeployRemoteMkdir(ctx, settings, "ftp", "/srv/app", "created", nil); err != nil {
		t.Fatal(err)
	}
	preview, err := folder.DeployReadRemoteFile(ctx, settings, "ftp", "/srv/app/renamed.go", nil)
	if err != nil || string(preview) != "package main\n" {
		t.Fatalf("FTP preview=%q err=%v", preview, err)
	}
	destination := filepath.Join(t.TempDir(), "downloaded.go")
	if err := folder.DeployRemoteDownload(ctx, settings, "ftp", "/srv/app/renamed.go", destination, nil); err != nil {
		t.Fatal(err)
	}
	if data, readErr := os.ReadFile(destination); readErr != nil || string(data) != "package main\n" {
		t.Fatalf("downloaded data=%q err=%v", data, readErr)
	}
	comparison, err := folder.DeployCompare(ctx, settings, "ftp", ".", nil)
	if err != nil || len(comparison) != 2 {
		t.Fatalf("FTP comparison=%#v err=%v", comparison, err)
	}
	if _, err := folder.DeploymentSync(ctx, settings, "ftp", []DeploymentSyncStep{{Path: "main.go", Action: DeploymentUpload}, {Path: "renamed.go", Action: DeploymentDeleteRemote}}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(remoteRoot, "srv", "app", "renamed.go")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("renamed remote file remains, stat err=%v", err)
	}
	if len(configs) == 0 {
		t.Fatal("FTP dialer did not receive a client configuration")
	}
	if configs[0].ActiveTransfers || configs[0].TLSConfig != nil {
		t.Fatalf("FTP client config = %#v, want passive plaintext FTP", configs[0])
	}
	ftps := settings.Servers[0]
	ftps.Kind = DeploymentFTPS
	if err := DeploymentTestConnection(ctx, ftps); err != nil {
		t.Fatal(err)
	}
	if config := configs[len(configs)-1]; config.TLSConfig == nil || config.TLSConfig.ServerName != "ftp.example.test" {
		t.Fatalf("FTPS config TLS = %#v, want hostname-verified TLS", config.TLSConfig)
	}
	active := settings.Servers[0]
	active.FTP.Passive = false
	if err := DeploymentTestConnection(ctx, active); err != nil {
		t.Fatal(err)
	}
	if config := configs[len(configs)-1]; !config.ActiveTransfers {
		t.Fatal("active FTP mode did not enable active transfers")
	}
	if configs[0].Timeout != deploymentFTPTimeout {
		t.Fatalf("FTP timeout = %s, want %s", configs[0].Timeout, deploymentFTPTimeout)
	}
}

func TestParseSFTPListing(t *testing.T) {
	entries := parseSFTPListing("-rw-r--r--    1 user group       12 Jan  2 2026 file with spaces.txt\ndrwxr-xr-x    2 user group     4096 Feb 12 08:15 folder\n", "/srv/app")
	if len(entries) != 2 {
		t.Fatalf("parsed %d entries, want 2", len(entries))
	}
	if entries[0].Name != "folder" || !entries[0].IsDir {
		t.Fatalf("first entry = %#v, want folder directory", entries[0])
	}
	if entries[1].Name != "file with spaces.txt" || entries[1].Size != 12 {
		t.Fatalf("second entry = %#v, want spaced file", entries[1])
	}
	if entries[1].MTime.IsZero() {
		t.Fatal("file timestamp was not parsed")
	}
}

func TestLocalDeploymentRemoteHostOperations(t *testing.T) {
	project := t.TempDir()
	remote := filepath.Join(t.TempDir(), "deployed")
	if err := os.MkdirAll(remote, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "main.go"), []byte("package main\n"), 0600); err != nil {
		t.Fatal(err)
	}
	folder, err := OpenFolder(project)
	if err != nil {
		t.Fatal(err)
	}
	folder.SetRestricted(false)
	settings := DeploymentSettings{Servers: []DeploymentServer{{ID: "local", Name: "Local", Kind: DeploymentLocal, RootPath: remote, Mappings: []DeploymentMapping{{Local: ".", Deployment: "."}}}}, PreserveTimestamps: true}
	ctx := context.Background()
	if report, uploadErr := folder.DeployUpload(ctx, settings, "local", []string{"main.go"}, nil); uploadErr != nil || report.Files != 1 {
		t.Fatalf("upload report=%#v err=%v", report, uploadErr)
	}
	preview, err := folder.DeployReadRemoteFile(ctx, settings, "local", filepath.Join(remote, "main.go"), nil)
	if err != nil || string(preview) != "package main\n" {
		t.Fatalf("local deployment preview=%q err=%v", preview, err)
	}
	if err := os.WriteFile(filepath.Join(remote, "large.txt"), make([]byte, DeploymentTextPreviewLimit+1), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := folder.DeployReadRemoteFile(ctx, settings, "local", filepath.Join(remote, "large.txt"), nil); !errors.Is(err, ErrDeploymentPreviewTooLarge) {
		t.Fatalf("oversized deployment preview error = %v, want %v", err, ErrDeploymentPreviewTooLarge)
	}
	if err := os.Remove(filepath.Join(remote, "large.txt")); err != nil {
		t.Fatal(err)
	}
	entries, err := folder.DeployRemoteList(ctx, settings, "local", remote, nil)
	if err != nil || len(entries) != 1 || entries[0].Name != "main.go" {
		t.Fatalf("remote list=%#v err=%v", entries, err)
	}
	if err := folder.DeployRemoteRename(ctx, settings, "local", filepath.Join(remote, "main.go"), filepath.Join(remote, "renamed.go"), nil); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(project, "downloaded.go")
	if err := folder.DeployRemoteDownload(ctx, settings, "local", filepath.Join(remote, "renamed.go"), destination, nil); err != nil {
		t.Fatal(err)
	}
	if data, readErr := os.ReadFile(destination); readErr != nil || string(data) != "package main\n" {
		t.Fatalf("downloaded data=%q err=%v", data, readErr)
	}
	if err := folder.DeployRemoteDelete(ctx, settings, "local", filepath.Join(remote, "renamed.go"), false, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(remote, "renamed.go")); !os.IsNotExist(err) {
		t.Fatalf("remote file remains, stat err=%v", err)
	}
	uploadRoot := filepath.Join(project, "assets")
	if err := os.MkdirAll(filepath.Join(uploadRoot, "nested"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(uploadRoot, "nested", "note.txt"), []byte("remote host\n"), 0600); err != nil {
		t.Fatal(err)
	}
	report, uploadErr := folder.DeployRemoteUpload(ctx, settings, "local", []string{uploadRoot}, remote, nil)
	if uploadErr != nil || report.Files != 1 {
		t.Fatalf("folder upload report=%#v err=%v", report, uploadErr)
	}
	if data, readErr := os.ReadFile(filepath.Join(remote, "assets", "nested", "note.txt")); readErr != nil || string(data) != "remote host\n" {
		t.Fatalf("folder upload data=%q err=%v", data, readErr)
	}
	outside := filepath.Join(t.TempDir(), "downloaded")
	if err := folder.DeployRemoteDownload(ctx, settings, "local", filepath.Join(remote, "assets"), outside, nil); err != nil {
		t.Fatal(err)
	}
	if data, readErr := os.ReadFile(filepath.Join(outside, "nested", "note.txt")); readErr != nil || string(data) != "remote host\n" {
		t.Fatalf("folder download data=%q err=%v", data, readErr)
	}
}
