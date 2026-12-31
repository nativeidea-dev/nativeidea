package remoteserver

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
)

const (
	Version             = "0.2.0"
	ProtocolVersion     = 2
	maxHeaderBytes      = 8 << 10
	maxMessageBytes     = 32 << 20
	maxProjectFile      = 16 << 20
	maxDirectoryEntries = 10000
	remoteWatchInterval = 500 * time.Millisecond

	// ErrorCodeNotExist is the JSON-RPC server error code returned when a
	// remote filesystem operation fails with fs.ErrNotExist.
	ErrorCodeNotExist = -32004
)

var errRemoteSymbolicLink = errors.New("remote project paths cannot cross symbolic links")

type ServerInfo struct {
	Version         string `json:"version"`
	ProtocolVersion int    `json:"protocolVersion"`
	GOOS            string `json:"goos"`
	GOARCH          string `json:"goarch"`
	Home            string `json:"home"`
}

type ProjectInfo struct {
	Path string `json:"path"`
	Name string `json:"name"`
}

type DirectoryEntry struct {
	Name     string    `json:"name"`
	Path     string    `json:"path"`
	IsDir    bool      `json:"isDirectory"`
	Size     int64     `json:"size"`
	Modified time.Time `json:"modifiedAt"`
}

type FileContent struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
	Data   []byte `json:"data"`
}

type WriteFileResult struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func rpcErrorFromErr(err error) *rpcError {
	code := -32000
	if errors.Is(err, fs.ErrNotExist) {
		code = ErrorCodeNotExist
	}
	return &rpcError{Code: code, Message: err.Error()}
}

type serviceState struct {
	mu             sync.Mutex
	projectRoot    *os.Root
	projectPath    string
	projectTrusted bool
	tools          *toolRegistry
}

// Serve runs the remote workbench service over a Content-Length framed JSON-RPC stream.
// Logs and diagnostics must be written to stderr by the caller.
func Serve(input io.Reader, output io.Writer) error {
	reader := bufio.NewReader(input)
	state := &serviceState{tools: newToolRegistry()}
	defer state.close()
	var outputMu sync.Mutex
	var requestsMu sync.Mutex
	active := make(map[string]activeRemoteRequest)
	var workers sync.WaitGroup
	stateRequestsComplete := make(chan struct{})
	close(stateRequestsComplete)
	cancelActive := func() {
		requestsMu.Lock()
		defer requestsMu.Unlock()
		for _, request := range active {
			request.cancel()
		}
	}
	cancelWatchesAndStreams := func() {
		requestsMu.Lock()
		defer requestsMu.Unlock()
		for _, request := range active {
			if request.method == "watch_directory" || request.method == "read_tool" {
				request.cancel()
			}
		}
	}
	writeResponse := func(response rpcResponse) error {
		outputMu.Lock()
		defer outputMu.Unlock()
		return WriteFrame(output, response)
	}
	for {
		body, err := ReadFrame(reader)
		if err != nil {
			if errors.Is(err, io.EOF) {
				cancelActive()
				workers.Wait()
				return nil
			}
			return err
		}
		var request rpcRequest
		if err := json.Unmarshal(body, &request); err != nil {
			return fmt.Errorf("decode remote request: %w", err)
		}
		if request.Method == "$/cancelRequest" {
			var params struct {
				ID json.RawMessage `json:"id"`
			}
			if json.Unmarshal(request.Params, &params) == nil && len(params.ID) > 0 {
				requestsMu.Lock()
				request := active[string(params.ID)]
				requestsMu.Unlock()
				if request.cancel != nil {
					request.cancel()
				}
			}
			continue
		}
		if request.Method == "shutdown" {
			cancelWatchesAndStreams()
			workers.Wait()
			state.mu.Lock()
			response, _ := state.handleRPCRequest(context.Background(), request)
			state.mu.Unlock()
			if err := writeResponse(response); err != nil {
				return err
			}
			workers.Wait()
			return nil
		}
		key := string(request.ID)
		requestsMu.Lock()
		if _, exists := active[key]; exists && key != "" && key != "null" {
			requestsMu.Unlock()
			response := rpcResponse{JSONRPC: "2.0", ID: request.ID,
				Error: &rpcError{Code: -32600, Message: "duplicate JSON-RPC request ID"}}
			if err := writeResponse(response); err != nil {
				return err
			}
			continue
		}
		ctx, cancel := context.WithCancel(context.Background())
		if key != "" && key != "null" {
			active[key] = activeRemoteRequest{method: request.Method, cancel: cancel}
		}
		requestsMu.Unlock()
		var waitForStateRequest <-chan struct{}
		var stateRequestComplete chan struct{}
		if request.Method != "watch_directory" && request.Method != "read_tool" && request.Method != "host_metrics" {
			waitForStateRequest = stateRequestsComplete
			stateRequestComplete = make(chan struct{})
			stateRequestsComplete = stateRequestComplete
		}
		workers.Add(1)
		go func(request rpcRequest, key string, ctx context.Context, cancel context.CancelFunc,
			waitForStateRequest <-chan struct{}, stateRequestComplete chan struct{}) {
			defer workers.Done()
			defer cancel()
			if waitForStateRequest != nil {
				<-waitForStateRequest
				defer close(stateRequestComplete)
			}
			var response rpcResponse
			if request.Method == "watch_directory" || request.Method == "read_tool" || request.Method == "host_metrics" {
				response, _ = state.handleRPCRequest(ctx, request)
			} else {
				state.mu.Lock()
				response, _ = state.handleRPCRequest(ctx, request)
				state.mu.Unlock()
			}
			if ctx.Err() != nil {
				response.Result = nil
				response.Error = &rpcError{Code: -32800, Message: "request canceled"}
			}
			if len(response.ID) > 0 && string(response.ID) != "null" || response.Error != nil {
				_ = writeResponse(response)
			}
			requestsMu.Lock()
			delete(active, key)
			requestsMu.Unlock()
		}(request, key, ctx, cancel, waitForStateRequest, stateRequestComplete)
	}
}

type activeRemoteRequest struct {
	method string
	cancel context.CancelFunc
}

func (s *serviceState) handleRPCRequest(ctx context.Context, request rpcRequest) (rpcResponse, bool) {
	response := rpcResponse{JSONRPC: "2.0", ID: request.ID}
	if request.JSONRPC != "2.0" || len(request.ID) == 0 || string(request.ID) == "null" {
		response.Error = &rpcError{Code: -32600, Message: "invalid JSON-RPC request"}
		return response, false
	}
	if err := ctx.Err(); err != nil {
		response.Error = &rpcError{Code: -32800, Message: "request canceled"}
		return response, false
	}
	switch request.Method {
	case "initialize":
		home, err := os.UserHomeDir()
		if err != nil {
			response.Error = &rpcError{Code: -32603, Message: "cannot resolve remote home directory"}
			return response, false
		}
		response.Result = ServerInfo{
			Version: Version, ProtocolVersion: ProtocolVersion,
			GOOS: runtime.GOOS, GOARCH: runtime.GOARCH, Home: home,
		}
	case "ping":
		response.Result = map[string]bool{"pong": true}
	case "open_project":
		var params struct {
			Path string `json:"path"`
		}
		if err := json.Unmarshal(request.Params, &params); err != nil {
			response.Error = &rpcError{Code: -32602, Message: "invalid open_project parameters"}
			break
		}
		if s.tools != nil {
			s.tools.stopAll()
		}
		project, err := s.openProject(params.Path)
		if err != nil {
			response.Error = &rpcError{Code: -32000, Message: err.Error()}
			break
		}
		response.Result = project
	case "list_directory":
		var params struct {
			Path string `json:"path"`
		}
		if err := json.Unmarshal(request.Params, &params); err != nil {
			response.Error = &rpcError{Code: -32602, Message: "invalid list_directory parameters"}
			break
		}
		entries, err := s.listDirectory(params.Path)
		if err != nil {
			response.Error = rpcErrorFromErr(err)
			break
		}
		response.Result = entries
	case "watch_directory":
		var params struct {
			Path         string `json:"path"`
			SnapshotHash string `json:"snapshotHash"`
		}
		if err := json.Unmarshal(request.Params, &params); err != nil || params.SnapshotHash == "" {
			response.Error = &rpcError{Code: -32602, Message: "invalid watch_directory parameters"}
			break
		}
		entries, err := s.waitForDirectoryChange(ctx, params.Path, params.SnapshotHash)
		if err != nil {
			response.Error = rpcErrorFromErr(err)
			break
		}
		response.Result = entries
	case "read_file":
		var params struct {
			Path string `json:"path"`
		}
		if err := json.Unmarshal(request.Params, &params); err != nil {
			response.Error = &rpcError{Code: -32602, Message: "invalid read_file parameters"}
			break
		}
		content, err := s.readFile(params.Path)
		if err != nil {
			response.Error = rpcErrorFromErr(err)
			break
		}
		response.Result = content
	case "set_project_trust":
		var params struct {
			Trusted bool `json:"trusted"`
		}
		if err := json.Unmarshal(request.Params, &params); err != nil {
			response.Error = &rpcError{Code: -32602, Message: "invalid set_project_trust parameters"}
			break
		}
		if s.projectRoot == nil {
			response.Error = &rpcError{Code: -32000, Message: "no remote project is open"}
			break
		}
		s.projectTrusted = params.Trusted
		if !s.projectTrusted && s.tools != nil {
			s.tools.stopAll()
		}
		response.Result = map[string]bool{"trusted": s.projectTrusted}
	case "write_file":
		var params struct {
			Path           string `json:"path"`
			ExpectedSHA256 string `json:"expectedSha256"`
			Data           []byte `json:"data"`
		}
		if err := json.Unmarshal(request.Params, &params); err != nil {
			response.Error = &rpcError{Code: -32602, Message: "invalid write_file parameters"}
			break
		}
		written, err := s.writeFile(params.Path, params.ExpectedSHA256, params.Data)
		if err != nil {
			response.Error = &rpcError{Code: -32000, Message: err.Error()}
			break
		}
		response.Result = written
	case "run_go":
		var params struct {
			Kind            int      `json:"kind"`
			Directory       string   `json:"directory"`
			Package         string   `json:"package"`
			Test            string   `json:"test"`
			Arguments       []string `json:"arguments"`
			ToolArguments   []string `json:"toolArguments"`
			Environment     []string `json:"environment"`
			Scope           string   `json:"scope"`
			Rebuild         bool     `json:"rebuild"`
			TestProgramArgs bool     `json:"testProgramArgs"`
		}
		if err := json.Unmarshal(request.Params, &params); err != nil {
			response.Error = &rpcError{Code: -32602, Message: "invalid run_go parameters"}
			break
		}
		result, err := s.runGo(ctx, params)
		if err != nil {
			response.Error = &rpcError{Code: -32000, Message: err.Error()}
			break
		}
		response.Result = result
	case "start_gopls":
		var params struct{}
		if err := json.Unmarshal(request.Params, &params); err != nil {
			response.Error = &rpcError{Code: -32602, Message: "invalid start_gopls parameters"}
			break
		}
		id, err := s.startGoLanguageService(ctx)
		if err != nil {
			response.Error = &rpcError{Code: -32000, Message: err.Error()}
			break
		}
		response.Result = map[string]string{"toolID": id}
	case "read_tool":
		var params struct {
			ToolID string `json:"toolID"`
		}
		if err := json.Unmarshal(request.Params, &params); err != nil || params.ToolID == "" {
			response.Error = &rpcError{Code: -32602, Message: "invalid read_tool parameters"}
			break
		}
		tool, err := s.toolRegistry().get(params.ToolID)
		if err != nil {
			response.Error = &rpcError{Code: -32000, Message: err.Error()}
			break
		}
		output, err := tool.read(ctx)
		if err != nil {
			response.Error = &rpcError{Code: -32000, Message: err.Error()}
			break
		}
		message := ""
		if output.err != nil {
			message = output.err.Error()
		}
		response.Result = map[string]any{"data": output.data, "eof": output.eof, "error": message}
	case "write_tool":
		var params struct {
			ToolID     string `json:"toolID"`
			Data       []byte `json:"data"`
			CloseInput bool   `json:"closeInput"`
		}
		if err := json.Unmarshal(request.Params, &params); err != nil || params.ToolID == "" {
			response.Error = &rpcError{Code: -32602, Message: "invalid write_tool parameters"}
			break
		}
		tool, err := s.toolRegistry().get(params.ToolID)
		if err == nil {
			err = tool.write(params.Data, params.CloseInput)
		}
		if err != nil {
			response.Error = &rpcError{Code: -32000, Message: err.Error()}
		}
	case "stop_tool":
		var params struct {
			ToolID string `json:"toolID"`
		}
		if err := json.Unmarshal(request.Params, &params); err != nil || params.ToolID == "" {
			response.Error = &rpcError{Code: -32602, Message: "invalid stop_tool parameters"}
			break
		}
		if err := s.toolRegistry().stop(params.ToolID); err != nil {
			response.Error = &rpcError{Code: -32000, Message: err.Error()}
		}
	case "start_go_debug":
		var params remoteDebugParams
		if err := json.Unmarshal(request.Params, &params); err != nil {
			response.Error = &rpcError{Code: -32602, Message: "invalid start_go_debug parameters"}
			break
		}
		result, err := s.startGoDebug(ctx, params)
		if err != nil {
			response.Error = &rpcError{Code: -32000, Message: err.Error()}
			break
		}
		response.Result = result
	case "host_metrics":
		s.mu.Lock()
		projectPath := s.projectPath
		s.mu.Unlock()
		response.Result = CollectHostResources(ctx, projectPath)
	case "shutdown":
		response.Result = map[string]bool{"stopped": true}
		return response, true
	default:
		response.Error = &rpcError{Code: -32601, Message: "method not found"}
	}
	if ctx.Err() != nil {
		response.Result = nil
		response.Error = &rpcError{Code: -32800, Message: "request canceled"}
	}
	return response, false
}

type remoteGoTaskResult struct {
	Stdout    string `json:"stdout"`
	Stderr    string `json:"stderr"`
	ExitCode  int    `json:"exitCode"`
	Truncated bool   `json:"truncated"`
}

func (s *serviceState) runGo(ctx context.Context, params struct {
	Kind            int      `json:"kind"`
	Directory       string   `json:"directory"`
	Package         string   `json:"package"`
	Test            string   `json:"test"`
	Arguments       []string `json:"arguments"`
	ToolArguments   []string `json:"toolArguments"`
	Environment     []string `json:"environment"`
	Scope           string   `json:"scope"`
	Rebuild         bool     `json:"rebuild"`
	TestProgramArgs bool     `json:"testProgramArgs"`
}) (remoteGoTaskResult, error) {
	if s.projectRoot == nil {
		return remoteGoTaskResult{}, errors.New("no remote project is open")
	}
	if !s.projectTrusted {
		return remoteGoTaskResult{}, errors.New("running a remote project requires project trust")
	}
	if err := ctx.Err(); err != nil {
		return remoteGoTaskResult{}, err
	}
	directory, err := cleanProjectRelativePath(params.Directory)
	if err != nil {
		return remoteGoTaskResult{}, err
	}
	info, err := s.lstatProjectPath(directory)
	if err != nil || !info.IsDir() {
		if err != nil {
			return remoteGoTaskResult{}, err
		}
		return remoteGoTaskResult{}, errors.New("remote Go task directory is not a directory")
	}
	var args []string
	switch params.Kind {
	case 0:
		args = []string{"run"}
	case 1:
		args = []string{"test", "-json"}
		if params.Test != "" {
			args = append(args, "-run", params.Test)
		}
	case 2:
		args = []string{"build"}
		if params.Rebuild {
			args = append(args, "-a")
		}
	default:
		return remoteGoTaskResult{}, errors.New("remote Go task kind is unsupported")
	}
	for _, argument := range append(append([]string(nil), params.ToolArguments...), params.Arguments...) {
		if strings.ContainsAny(argument, "\x00\r\n") {
			return remoteGoTaskResult{}, errors.New("remote Go task argument is invalid")
		}
	}
	args = append(args, params.ToolArguments...)
	target := strings.TrimSpace(params.Package)
	if target == "" {
		if params.Kind != 0 && params.Scope == "" {
			target = "./..."
		} else {
			target = "."
		}
	}
	if params.Scope == "directory" && target != "." && target != ".." && !filepath.IsAbs(target) && filepath.IsLocal(target) && !strings.HasPrefix(target, "./") {
		target = "./" + filepath.ToSlash(target)
	}
	for _, packagePath := range strings.Split(target, "|") {
		if packagePath == "" || strings.HasPrefix(packagePath, "-") || strings.ContainsAny(packagePath, "\x00\r\n") {
			return remoteGoTaskResult{}, errors.New("remote Go package target is invalid")
		}
	}
	args = append(args, target)
	if params.Kind == 1 && params.TestProgramArgs && len(params.Arguments) != 0 {
		args = append(args, "-args")
	}
	args = append(args, params.Arguments...)
	command := procutil.CommandContext(ctx, "go", args...)
	command.Dir = filepath.Join(s.projectPath, filepath.FromSlash(directory))
	command.Env = append(os.Environ(), params.Environment...)
	var stdout, stderr boundedRemoteOutput
	command.Stdout, command.Stderr = &stdout, &stderr
	err = command.Run()
	if ctx.Err() != nil {
		return remoteGoTaskResult{}, ctx.Err()
	}
	result := remoteGoTaskResult{Stdout: stdout.String(), Stderr: stderr.String(), Truncated: stdout.truncated || stderr.truncated}
	if err == nil {
		return result, nil
	}
	var exitError *exec.ExitError
	if errors.As(err, &exitError) {
		result.ExitCode = exitError.ExitCode()
		return result, nil
	}
	return remoteGoTaskResult{}, fmt.Errorf("start remote Go task: %w", err)
}

type boundedRemoteOutput struct {
	bytes.Buffer
	truncated bool
}

func (b *boundedRemoteOutput) Write(data []byte) (int, error) {
	const limit = 8 << 20
	remaining := limit - b.Len()
	if remaining > 0 {
		count := min(len(data), remaining)
		_, _ = b.Buffer.Write(data[:count])
		if count < len(data) {
			b.truncated = true
		}
	} else if len(data) > 0 {
		b.truncated = true
	}
	return len(data), nil
}

func (s *serviceState) waitForDirectoryChange(ctx context.Context, relativePath, snapshotHash string) ([]DirectoryEntry, error) {
	ticker := time.NewTicker(remoteWatchInterval)
	defer ticker.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		s.mu.Lock()
		entries, err := s.listDirectory(relativePath)
		s.mu.Unlock()
		if err != nil {
			return nil, err
		}
		currentHash := DirectorySnapshotHash(entries)
		if currentHash != snapshotHash {
			return entries, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ticker.C:
		}
	}
}

// DirectorySnapshotHash returns a stable comparison key for a directory listing.
func DirectorySnapshotHash(entries []DirectoryEntry) string {
	encoded, _ := json.Marshal(entries)
	digest := sha256.Sum256(encoded)
	return hex.EncodeToString(digest[:])
}

func (s *serviceState) openProject(requestedPath string) (ProjectInfo, error) {
	if requestedPath == "" || strings.ContainsAny(requestedPath, "\x00\r\n") {
		return ProjectInfo{}, errors.New("remote project path is invalid")
	}
	if requestedPath == "~" || strings.HasPrefix(requestedPath, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return ProjectInfo{}, fmt.Errorf("resolve remote home directory: %w", err)
		}
		if requestedPath == "~" {
			requestedPath = home
		} else {
			requestedPath = filepath.Join(home, strings.TrimPrefix(requestedPath, "~/"))
		}
	} else if strings.HasPrefix(requestedPath, "~") {
		return ProjectInfo{}, errors.New("remote project path supports only ~ and ~/ paths")
	}
	absolutePath, err := filepath.Abs(requestedPath)
	if err != nil {
		return ProjectInfo{}, fmt.Errorf("resolve remote project path: %w", err)
	}
	absolutePath, err = filepath.EvalSymlinks(absolutePath)
	if err != nil {
		return ProjectInfo{}, fmt.Errorf("resolve remote project directory: %w", err)
	}
	root, err := os.OpenRoot(absolutePath)
	if err != nil {
		return ProjectInfo{}, fmt.Errorf("open remote project: %w", err)
	}
	info, err := root.Stat(".")
	if err != nil || !info.IsDir() {
		_ = root.Close()
		if err != nil {
			return ProjectInfo{}, fmt.Errorf("inspect remote project: %w", err)
		}
		return ProjectInfo{}, errors.New("remote project path is not a directory")
	}
	if s.projectRoot != nil {
		_ = s.projectRoot.Close()
	}
	s.projectRoot = root
	s.projectPath = filepath.Clean(absolutePath)
	s.projectTrusted = false
	return ProjectInfo{Path: s.projectPath, Name: filepath.Base(s.projectPath)}, nil
}

func (s *serviceState) listDirectory(requestedPath string) ([]DirectoryEntry, error) {
	if s.projectRoot == nil {
		return nil, errors.New("no remote project is open")
	}
	relativePath, err := cleanProjectRelativePath(requestedPath)
	if err != nil {
		return nil, err
	}
	info, err := s.lstatProjectPath(relativePath)
	if err != nil {
		return nil, fmt.Errorf("inspect remote directory: %w", err)
	}
	if !info.IsDir() {
		return nil, errors.New("remote directory path is not a directory")
	}
	directory, err := s.projectRoot.Open(relativePath)
	if err != nil {
		return nil, fmt.Errorf("open remote directory: %w", err)
	}
	defer directory.Close()
	entries, err := directory.ReadDir(maxDirectoryEntries + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("read remote directory: %w", err)
	}
	if len(entries) > maxDirectoryEntries {
		return nil, fmt.Errorf("remote directory contains more than %d entries", maxDirectoryEntries)
	}
	result := make([]DirectoryEntry, 0, len(entries))
	for _, entry := range entries {
		childPath := path.Join(relativePath, entry.Name())
		childInfo, err := s.lstatProjectPath(childPath)
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, errRemoteSymbolicLink) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("inspect remote entry %s: %w", childPath, err)
		}
		if !childInfo.IsDir() && !childInfo.Mode().IsRegular() {
			continue
		}
		result = append(result, DirectoryEntry{
			Name: entry.Name(), Path: childPath, IsDir: childInfo.IsDir(),
			Size: childInfo.Size(), Modified: childInfo.ModTime().UTC(),
		})
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Name < result[j].Name })
	return result, nil
}

func (s *serviceState) readFile(requestedPath string) (FileContent, error) {
	if s.projectRoot == nil {
		return FileContent{}, errors.New("no remote project is open")
	}
	relativePath, err := cleanProjectRelativePath(requestedPath)
	if err != nil {
		return FileContent{}, err
	}
	info, err := s.lstatProjectPath(relativePath)
	if err != nil {
		return FileContent{}, fmt.Errorf("inspect remote file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return FileContent{}, errors.New("remote path is not a regular file")
	}
	if info.Size() > maxProjectFile {
		return FileContent{}, fmt.Errorf("remote file exceeds the %d-byte read limit", maxProjectFile)
	}
	file, err := s.projectRoot.Open(relativePath)
	if err != nil {
		return FileContent{}, fmt.Errorf("open remote file: %w", err)
	}
	defer file.Close()
	openedInfo, err := file.Stat()
	if err != nil {
		return FileContent{}, fmt.Errorf("inspect opened remote file: %w", err)
	}
	if !openedInfo.Mode().IsRegular() {
		return FileContent{}, errors.New("remote path is not a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(file, maxProjectFile+1))
	if err != nil {
		return FileContent{}, fmt.Errorf("read remote file: %w", err)
	}
	if len(data) > maxProjectFile {
		return FileContent{}, fmt.Errorf("remote file exceeds the %d-byte read limit", maxProjectFile)
	}
	digest := sha256.Sum256(data)
	return FileContent{Path: relativePath, Size: int64(len(data)), SHA256: hex.EncodeToString(digest[:]), Data: data}, nil
}

func (s *serviceState) writeFile(requestedPath, expectedSHA256 string, data []byte) (WriteFileResult, error) {
	if s.projectRoot == nil {
		return WriteFileResult{}, errors.New("no remote project is open")
	}
	if !s.projectTrusted {
		return WriteFileResult{}, errors.New("writing a remote project requires project trust")
	}
	if len(data) > maxProjectFile {
		return WriteFileResult{}, fmt.Errorf("remote file exceeds the %d-byte write limit", maxProjectFile)
	}
	relativePath, err := cleanProjectRelativePath(requestedPath)
	if err != nil {
		return WriteFileResult{}, err
	}
	if relativePath == "." {
		return WriteFileResult{}, errors.New("remote file path must name a file")
	}
	currentHash, exists, mode, err := s.fileBaseline(relativePath)
	if err != nil {
		return WriteFileResult{}, err
	}
	if exists && (expectedSHA256 == "" || currentHash != expectedSHA256) {
		return WriteFileResult{}, errors.New("remote file changed since it was read")
	}
	if !exists && expectedSHA256 != "" {
		return WriteFileResult{}, errors.New("remote file no longer exists")
	}
	if !exists {
		mode = 0o600
	}
	temporaryID := make([]byte, 12)
	if _, err := rand.Read(temporaryID); err != nil {
		return WriteFileResult{}, fmt.Errorf("create remote save identifier: %w", err)
	}
	temporaryPath := path.Join(path.Dir(relativePath), ".nativeidea-save-"+hex.EncodeToString(temporaryID)+".tmp")
	file, err := s.projectRoot.OpenFile(temporaryPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return WriteFileResult{}, fmt.Errorf("create remote save file: %w", err)
	}
	removeTemporary := true
	defer func() {
		if removeTemporary {
			_ = s.projectRoot.Remove(temporaryPath)
		}
	}()
	if _, err := io.Copy(file, bytes.NewReader(data)); err != nil {
		_ = file.Close()
		return WriteFileResult{}, fmt.Errorf("write remote save file: %w", err)
	}
	if err := file.Chmod(mode); err != nil {
		_ = file.Close()
		return WriteFileResult{}, fmt.Errorf("preserve remote file permissions: %w", err)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return WriteFileResult{}, fmt.Errorf("sync remote save file: %w", err)
	}
	if err := file.Close(); err != nil {
		return WriteFileResult{}, fmt.Errorf("close remote save file: %w", err)
	}
	latestHash, stillExists, _, err := s.fileBaseline(relativePath)
	if err != nil {
		return WriteFileResult{}, err
	}
	if stillExists != exists || exists && latestHash != expectedSHA256 {
		return WriteFileResult{}, errors.New("remote file changed while it was being saved")
	}
	if err := s.projectRoot.Rename(temporaryPath, relativePath); err != nil {
		return WriteFileResult{}, fmt.Errorf("replace remote file: %w", err)
	}
	removeTemporary = false
	digest := sha256.Sum256(data)
	return WriteFileResult{Path: relativePath, Size: int64(len(data)), SHA256: hex.EncodeToString(digest[:])}, nil
}

func (s *serviceState) fileBaseline(relativePath string) (string, bool, os.FileMode, error) {
	info, err := s.lstatProjectPath(relativePath)
	if errors.Is(err, os.ErrNotExist) {
		return "", false, 0, nil
	}
	if err != nil {
		return "", false, 0, err
	}
	if !info.Mode().IsRegular() {
		return "", true, 0, errors.New("remote path is not a regular file")
	}
	content, err := s.readFile(relativePath)
	if err != nil {
		return "", true, 0, err
	}
	return content.SHA256, true, info.Mode().Perm(), nil
}

func (s *serviceState) lstatProjectPath(relativePath string) (os.FileInfo, error) {
	if relativePath == "." {
		return s.projectRoot.Lstat(".")
	}
	components := strings.Split(relativePath, "/")
	current := ""
	var info os.FileInfo
	for index, component := range components {
		current = path.Join(current, component)
		var err error
		info, err = s.projectRoot.Lstat(current)
		if err != nil {
			return nil, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, errRemoteSymbolicLink
		}
		if index < len(components)-1 && !info.IsDir() {
			return nil, errors.New("remote project path contains a non-directory parent")
		}
	}
	return info, nil
}

func cleanProjectRelativePath(value string) (string, error) {
	if value == "" || value == "." {
		return ".", nil
	}
	if strings.ContainsAny(value, "\x00\r\n") || path.IsAbs(value) {
		return "", errors.New("remote project path must be relative")
	}
	cleaned := path.Clean(value)
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", errors.New("remote project path escapes the project root")
	}
	return cleaned, nil
}

func (s *serviceState) close() {
	if s.tools != nil {
		s.tools.stopAll()
	}
	if s.projectRoot != nil {
		_ = s.projectRoot.Close()
		s.projectRoot = nil
	}
	s.projectPath = ""
	s.projectTrusted = false
}

// ReadFrame reads one Content-Length framed JSON-RPC message.
func ReadFrame(reader *bufio.Reader) ([]byte, error) {
	contentLength := -1
	headerBytes := 0
	for {
		line, err := readBoundedLine(reader, maxHeaderBytes-headerBytes)
		headerBytes += len(line)
		if headerBytes > maxHeaderBytes {
			return nil, errors.New("remote JSON-RPC headers exceed the size limit")
		}
		if err != nil {
			if errors.Is(err, io.EOF) && headerBytes == 0 {
				return nil, io.EOF
			}
			return nil, fmt.Errorf("read remote JSON-RPC headers: %w", err)
		}
		line = strings.TrimSpace(line)
		if line == "" {
			break
		}
		name, value, found := strings.Cut(line, ":")
		if found && strings.EqualFold(strings.TrimSpace(name), "Content-Length") {
			if contentLength >= 0 {
				return nil, errors.New("remote JSON-RPC frame has duplicate Content-Length headers")
			}
			length, err := strconv.Atoi(strings.TrimSpace(value))
			if err != nil || length < 0 || length > maxMessageBytes {
				return nil, errors.New("remote JSON-RPC frame has an invalid Content-Length")
			}
			contentLength = length
		}
	}
	if contentLength < 0 {
		return nil, errors.New("remote JSON-RPC frame is missing Content-Length")
	}
	body := make([]byte, contentLength)
	if _, err := io.ReadFull(reader, body); err != nil {
		return nil, fmt.Errorf("read remote JSON-RPC body: %w", err)
	}
	return body, nil
}

func readBoundedLine(reader *bufio.Reader, limit int) (string, error) {
	var line []byte
	for {
		part, err := reader.ReadSlice('\n')
		if len(line)+len(part) > limit {
			return "", errors.New("remote JSON-RPC header line exceeds the size limit")
		}
		line = append(line, part...)
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if err != nil {
			return string(line), err
		}
		return string(line), nil
	}
}

// WriteFrame writes one Content-Length framed JSON-RPC message.
func WriteFrame(writer io.Writer, message any) error {
	body, err := json.Marshal(message)
	if err != nil {
		return err
	}
	if len(body) > maxMessageBytes {
		return errors.New("remote JSON-RPC response exceeds the size limit")
	}
	if err := writeFull(writer, []byte(fmt.Sprintf("Content-Length: %d\r\n\r\n", len(body)))); err != nil {
		return err
	}
	return writeFull(writer, body)
}

func writeFull(writer io.Writer, content []byte) error {
	for len(content) > 0 {
		written, err := writer.Write(content)
		content = content[written:]
		if err != nil {
			return err
		}
		if written == 0 {
			return io.ErrShortWrite
		}
	}
	return nil
}
