package remoteserver

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func TestServeInitializesPingsAndShutsDown(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	var input bytes.Buffer
	for _, request := range []rpcRequest{
		{JSONRPC: "2.0", ID: json.RawMessage("1"), Method: "initialize"},
		{JSONRPC: "2.0", ID: json.RawMessage("2"), Method: "ping"},
		{JSONRPC: "2.0", ID: json.RawMessage("3"), Method: "shutdown"},
	} {
		if err := WriteFrame(&input, request); err != nil {
			t.Fatal(err)
		}
	}

	var output bytes.Buffer
	if err := Serve(&input, &output); err != nil {
		t.Fatalf("serve remote requests: %v", err)
	}
	reader := bufio.NewReader(&output)
	var info ServerInfo
	if response := readTestResponse(t, reader, 1); json.Unmarshal(response.Result, &info) != nil {
		t.Fatalf("initialize result = %s", response.Result)
	}
	if info.Version != Version || info.ProtocolVersion != ProtocolVersion || info.GOOS != runtime.GOOS || info.GOARCH != runtime.GOARCH || info.Home != home {
		t.Fatalf("server info = %#v", info)
	}
	ping := readTestResponse(t, reader, 2)
	var pingResult struct {
		Pong bool `json:"pong"`
	}
	if err := json.Unmarshal(ping.Result, &pingResult); err != nil || !pingResult.Pong {
		t.Fatalf("ping result = %s, %v", ping.Result, err)
	}
	if response := readTestResponse(t, reader, 3); response.Error != nil {
		t.Fatalf("shutdown returned error: %#v", response.Error)
	}
	if _, err := reader.ReadByte(); !errors.Is(err, io.EOF) {
		t.Fatalf("bytes after shutdown = %v", err)
	}
}

func TestReadRPCFrameRejectsInvalidLength(t *testing.T) {
	for _, input := range []string{
		"Content-Length: invalid\r\n\r\n",
		"Content-Length: 1\r\nContent-Length: 1\r\n\r\nx",
		"Content-Length: 33554433\r\n\r\n",
	} {
		if _, err := ReadFrame(bufio.NewReader(bytes.NewBufferString(input))); err == nil {
			t.Fatalf("accepted invalid frame %q", input)
		}
	}
}

func TestRemoteProjectOperationsStayWithinOpenedRoot(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	projectRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(projectRoot, "main.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(projectRoot, "src"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectRoot, "src", "lib.go"), []byte("package src\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(projectRoot, "linked-secret.txt")); err != nil {
		t.Skipf("symlinks are unavailable: %v", err)
	}

	var input bytes.Buffer
	requests := []rpcRequest{
		projectRequest(1, "open_project", map[string]string{"path": projectRoot}),
		projectRequest(2, "list_directory", map[string]string{"path": "."}),
		projectRequest(3, "read_file", map[string]string{"path": "main.go"}),
		projectRequest(4, "read_file", map[string]string{"path": "../secret.txt"}),
		projectRequest(5, "read_file", map[string]string{"path": "linked-secret.txt"}),
		projectRequest(6, "shutdown", struct{}{}),
	}
	for _, request := range requests {
		if err := WriteFrame(&input, request); err != nil {
			t.Fatal(err)
		}
	}
	var output bytes.Buffer
	if err := Serve(&input, &output); err != nil {
		t.Fatalf("serve project requests: %v", err)
	}
	reader := bufio.NewReader(&output)
	var project ProjectInfo
	if err := json.Unmarshal(readTestResponse(t, reader, 1).Result, &project); err != nil {
		t.Fatalf("decode opened project: %v", err)
	}
	canonicalProjectRoot, err := filepath.EvalSymlinks(projectRoot)
	if err != nil {
		t.Fatal(err)
	}
	if project.Path != canonicalProjectRoot || project.Name != filepath.Base(projectRoot) {
		t.Fatalf("opened project = %#v", project)
	}
	var entries []DirectoryEntry
	if err := json.Unmarshal(readTestResponse(t, reader, 2).Result, &entries); err != nil {
		t.Fatalf("decode directory entries: %v", err)
	}
	if len(entries) != 2 || entries[0].Name != "main.go" || entries[1].Name != "src" || !entries[1].IsDir {
		t.Fatalf("directory entries = %#v", entries)
	}
	var file FileContent
	if err := json.Unmarshal(readTestResponse(t, reader, 3).Result, &file); err != nil {
		t.Fatalf("decode file content: %v", err)
	}
	if file.Path != "main.go" || string(file.Data) != "package main\n" || int64(len(file.Data)) != file.Size || file.SHA256 == "" {
		t.Fatalf("remote file content = %#v", file)
	}
	if response := readTestResponse(t, reader, 4); response.Error == nil || !strings.Contains(response.Error.Message, "escapes") {
		t.Fatalf("path traversal response = %#v", response)
	}
	if response := readTestResponse(t, reader, 5); response.Error == nil || !strings.Contains(response.Error.Message, "symbolic links") {
		t.Fatalf("symbolic link response = %#v", response)
	}
	if response := readTestResponse(t, reader, 6); response.Error != nil {
		t.Fatalf("shutdown returned error: %#v", response.Error)
	}
}

func TestRemoteProjectWritesRequireTrustAndMatchTheReadBaseline(t *testing.T) {
	projectRoot := t.TempDir()
	initial := []byte("package main\n")
	if err := os.WriteFile(filepath.Join(projectRoot, "main.go"), initial, 0o640); err != nil {
		t.Fatal(err)
	}
	initialDigest := sha256.Sum256(initial)
	initialHash := hex.EncodeToString(initialDigest[:])
	updated := []byte("package main\n\nfunc main() {}\n")
	updatedDigest := sha256.Sum256(updated)
	updatedHash := hex.EncodeToString(updatedDigest[:])
	created := []byte("created remotely\n")
	createdDigest := sha256.Sum256(created)
	createdHash := hex.EncodeToString(createdDigest[:])

	var input bytes.Buffer
	requests := []rpcRequest{
		projectRequest(1, "open_project", map[string]string{"path": projectRoot}),
		projectRequest(2, "write_file", map[string]any{"path": "main.go", "expectedSha256": initialHash, "data": updated}),
		projectRequest(3, "set_project_trust", map[string]bool{"trusted": true}),
		projectRequest(4, "write_file", map[string]any{"path": "main.go", "expectedSha256": strings.Repeat("0", 64), "data": updated}),
		projectRequest(5, "write_file", map[string]any{"path": "main.go", "expectedSha256": initialHash, "data": updated}),
		projectRequest(6, "read_file", map[string]string{"path": "main.go"}),
		projectRequest(7, "write_file", map[string]any{"path": "new.txt", "expectedSha256": "", "data": created}),
		projectRequest(8, "read_file", map[string]string{"path": "new.txt"}),
		projectRequest(9, "set_project_trust", map[string]bool{"trusted": false}),
		projectRequest(10, "write_file", map[string]any{"path": "main.go", "expectedSha256": updatedHash, "data": initial}),
		projectRequest(11, "shutdown", struct{}{}),
	}
	for _, request := range requests {
		if err := WriteFrame(&input, request); err != nil {
			t.Fatal(err)
		}
	}
	var output bytes.Buffer
	if err := Serve(&input, &output); err != nil {
		t.Fatalf("serve remote write requests: %v", err)
	}
	reader := bufio.NewReader(&output)
	if response := readTestResponse(t, reader, 1); response.Error != nil {
		t.Fatalf("open project returned error: %#v", response.Error)
	}
	if response := readTestResponse(t, reader, 2); response.Error == nil || !strings.Contains(response.Error.Message, "requires project trust") {
		t.Fatalf("untrusted write response = %#v", response)
	}
	if response := readTestResponse(t, reader, 3); response.Error != nil {
		t.Fatalf("set trust response = %#v", response.Error)
	}
	if response := readTestResponse(t, reader, 4); response.Error == nil || !strings.Contains(response.Error.Message, "changed since") {
		t.Fatalf("stale baseline response = %#v", response)
	}
	var saved WriteFileResult
	if err := json.Unmarshal(readTestResponse(t, reader, 5).Result, &saved); err != nil {
		t.Fatalf("decode saved file result: %v", err)
	}
	if saved.Path != "main.go" || saved.Size != int64(len(updated)) || saved.SHA256 != updatedHash {
		t.Fatalf("saved file result = %#v", saved)
	}
	var savedContent FileContent
	if err := json.Unmarshal(readTestResponse(t, reader, 6).Result, &savedContent); err != nil {
		t.Fatalf("decode updated file: %v", err)
	}
	if !bytes.Equal(savedContent.Data, updated) {
		t.Fatalf("updated remote file = %q", savedContent.Data)
	}
	if err := json.Unmarshal(readTestResponse(t, reader, 7).Result, &saved); err != nil {
		t.Fatalf("decode created file result: %v", err)
	}
	if saved.Path != "new.txt" || saved.SHA256 != createdHash {
		t.Fatalf("created file result = %#v", saved)
	}
	if err := json.Unmarshal(readTestResponse(t, reader, 8).Result, &savedContent); err != nil || !bytes.Equal(savedContent.Data, created) {
		t.Fatalf("read created file = %#v, %v", savedContent, err)
	}
	if response := readTestResponse(t, reader, 9); response.Error != nil {
		t.Fatalf("revoke trust response = %#v", response.Error)
	}
	if response := readTestResponse(t, reader, 10); response.Error == nil || !strings.Contains(response.Error.Message, "requires project trust") {
		t.Fatalf("write after trust revocation response = %#v", response)
	}
	if response := readTestResponse(t, reader, 11); response.Error != nil {
		t.Fatalf("shutdown returned error: %#v", response.Error)
	}
	entries, err := os.ReadDir(projectRoot)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".nativeidea-save-") {
			t.Fatalf("temporary save file remains: %s", entry.Name())
		}
	}
}

func projectRequest(id uint64, method string, params any) rpcRequest {
	encoded, _ := json.Marshal(params)
	return rpcRequest{JSONRPC: "2.0", ID: json.RawMessage(strconv.FormatUint(id, 10)), Method: method, Params: encoded}
}

type testRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *rpcError       `json:"error"`
}

func readTestResponse(t *testing.T, reader *bufio.Reader, id uint64) testRPCResponse {
	t.Helper()
	body, err := ReadFrame(reader)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	var response testRPCResponse
	if err := json.Unmarshal(body, &response); err != nil {
		t.Fatalf("decode response %s: %v", body, err)
	}
	var gotID uint64
	if response.JSONRPC != "2.0" || json.Unmarshal(response.ID, &gotID) != nil || gotID != id {
		t.Fatalf("response id = %s, want %d", response.ID, id)
	}
	return response
}

func TestRemoteListAndReadMissingReturnNotExistErrorCode(t *testing.T) {
	projectRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(projectRoot, "main.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var input bytes.Buffer
	requests := []rpcRequest{
		projectRequest(1, "open_project", map[string]string{"path": projectRoot}),
		projectRequest(2, "list_directory", map[string]string{"path": "target"}),
		projectRequest(3, "read_file", map[string]string{"path": "target/missing.txt"}),
		projectRequest(4, "list_directory", map[string]string{"path": "main.go"}),
		projectRequest(5, "list_directory", map[string]string{"path": "../escape"}),
		projectRequest(6, "shutdown", struct{}{}),
	}
	for _, request := range requests {
		if err := WriteFrame(&input, request); err != nil {
			t.Fatal(err)
		}
	}
	var output bytes.Buffer
	if err := Serve(&input, &output); err != nil {
		t.Fatalf("serve remote requests: %v", err)
	}
	reader := bufio.NewReader(&output)
	if response := readTestResponse(t, reader, 1); response.Error != nil {
		t.Fatalf("open_project error: %#v", response.Error)
	}
	if response := readTestResponse(t, reader, 2); response.Error == nil || response.Error.Code != ErrorCodeNotExist {
		t.Fatalf("missing list_directory response = %#v, want code %d", response.Error, ErrorCodeNotExist)
	}
	if response := readTestResponse(t, reader, 3); response.Error == nil || response.Error.Code != ErrorCodeNotExist {
		t.Fatalf("missing read_file response = %#v, want code %d", response.Error, ErrorCodeNotExist)
	}
	if response := readTestResponse(t, reader, 4); response.Error == nil || response.Error.Code == ErrorCodeNotExist {
		t.Fatalf("non-directory list_directory response = %#v, want non-NotExist error code", response.Error)
	}
	if response := readTestResponse(t, reader, 5); response.Error == nil || response.Error.Code == ErrorCodeNotExist {
		t.Fatalf("escaping path list_directory response = %#v, want non-NotExist error code", response.Error)
	}
	if response := readTestResponse(t, reader, 6); response.Error != nil {
		t.Fatalf("shutdown error: %#v", response.Error)
	}
}
