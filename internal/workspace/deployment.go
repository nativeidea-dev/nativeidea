package workspace

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
)

// DeploymentType identifies the filesystem used by a deployment server.
type DeploymentType string

const (
	DeploymentSFTP  DeploymentType = "sftp"
	DeploymentFTP   DeploymentType = "ftp"
	DeploymentFTPS  DeploymentType = "ftps"
	DeploymentLocal DeploymentType = "local"
)

// AutoUpload controls when a saved document is sent to the default server.
type AutoUpload string

const (
	AutoUploadNever          AutoUpload = "never"
	AutoUploadOnExplicitSave AutoUpload = "onExplicitSave"
	AutoUploadAlways         AutoUpload = "always"
)

type FTPConnection struct {
	Host string `json:"host"`
	Port int    `json:"port,omitempty"`
	User string `json:"user,omitempty"`
	// Password is held only in memory. Callers must keep it in a secure
	// credential store when deployment settings are persisted.
	Password string `json:"-"`
	Passive  bool   `json:"passive"`
}

type DeploymentMapping struct {
	Local      string `json:"local,omitempty"`
	Deployment string `json:"deployment,omitempty"`
	Web        string `json:"web,omitempty"`
}

type DeploymentServer struct {
	Kind          DeploymentType        `json:"kind"`
	ID            string                `json:"id"`
	Name          string                `json:"name"`
	SSHConfig     string                `json:"sshConfig,omitempty"`
	SSHProfileID  string                `json:"sshProfileId,omitempty"`
	SSHProfile    *SSHProfileCredential `json:"-"`
	FTP           FTPConnection         `json:"ftp"`
	RootPath      string                `json:"rootPath,omitempty"`
	WebURL        string                `json:"webUrl,omitempty"`
	Mappings      []DeploymentMapping   `json:"mappings,omitempty"`
	ExcludedPaths []string              `json:"excludedPaths,omitempty"`
}

type DeploymentGroup struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Servers []string `json:"servers,omitempty"`
}

type DeploymentSettings struct {
	Servers            []DeploymentServer `json:"servers"`
	Groups             []DeploymentGroup  `json:"groups"`
	DefaultServer      string             `json:"defaultServer,omitempty"`
	AutoUpload         AutoUpload         `json:"autoUpload"`
	DeleteRemote       bool               `json:"deleteRemote"`
	PreserveTimestamps bool               `json:"preserveTimestamps"`
	Exclude            []string           `json:"exclude"`
}

// DeploymentSettingsState keeps global values and project-scoped overrides.
type DeploymentSettingsState struct {
	Global   DeploymentSettings            `json:"global"`
	Projects map[string]DeploymentSettings `json:"projects,omitempty"`
}

func DefaultDeploymentSettings() DeploymentSettings {
	return DeploymentSettings{
		Servers: []DeploymentServer{}, Groups: []DeploymentGroup{}, AutoUpload: AutoUploadNever,
		PreserveTimestamps: true,
		Exclude:            []string{".git", ".svn", ".hg", ".idea", ".nativeidea", ".DS_Store", "*.pyc", "__pycache__"},
	}
}

func DefaultDeploymentSettingsState() DeploymentSettingsState {
	return DeploymentSettingsState{Global: DefaultDeploymentSettings(), Projects: map[string]DeploymentSettings{}}
}

func NormalizeDeploymentSettings(settings DeploymentSettings) DeploymentSettings {
	if settings.AutoUpload != AutoUploadNever && settings.AutoUpload != AutoUploadOnExplicitSave && settings.AutoUpload != AutoUploadAlways {
		settings.AutoUpload = AutoUploadNever
	}
	settings.DefaultServer = strings.TrimSpace(settings.DefaultServer)
	settings.Exclude = cleanDeploymentStrings(settings.Exclude)
	settings.Servers = slicesCloneDeploymentServers(settings.Servers)
	seen := make(map[string]struct{}, len(settings.Servers))
	for index := range settings.Servers {
		server := &settings.Servers[index]
		server.Kind = normalizeDeploymentType(server.Kind)
		server.ID = uniqueDeploymentID(strings.TrimSpace(server.ID), "server", index, seen)
		server.Name = strings.TrimSpace(server.Name)
		if server.Name == "" {
			server.Name = server.ID
		}
		server.SSHConfig = strings.TrimSpace(server.SSHConfig)
		server.SSHProfileID = strings.TrimSpace(server.SSHProfileID)
		server.RootPath = strings.TrimSpace(server.RootPath)
		server.WebURL = strings.TrimSpace(server.WebURL)
		server.FTP.Host = strings.TrimSpace(server.FTP.Host)
		server.FTP.User = strings.TrimSpace(server.FTP.User)
		if server.FTP.Port < 0 || server.FTP.Port > 65535 {
			server.FTP.Port = 0
		}
		server.Mappings = slices.Clone(server.Mappings)
		for mapping := range server.Mappings {
			server.Mappings[mapping].Local = strings.TrimSpace(server.Mappings[mapping].Local)
			server.Mappings[mapping].Deployment = strings.TrimSpace(server.Mappings[mapping].Deployment)
			server.Mappings[mapping].Web = strings.Trim(strings.TrimSpace(server.Mappings[mapping].Web), "/")
		}
		server.ExcludedPaths = cleanDeploymentStrings(server.ExcludedPaths)
	}
	settings.Groups = slices.Clone(settings.Groups)
	groupIDs := make(map[string]struct{}, len(settings.Groups))
	for index := range settings.Groups {
		group := &settings.Groups[index]
		group.ID = uniqueDeploymentID(strings.TrimSpace(group.ID), "group", index, groupIDs)
		group.Name = strings.TrimSpace(group.Name)
		if group.Name == "" {
			group.Name = group.ID
		}
		group.Servers = cleanDeploymentStrings(group.Servers)
	}
	return settings
}

func NormalizeDeploymentSettingsState(state DeploymentSettingsState) DeploymentSettingsState {
	state.Global = NormalizeDeploymentSettings(state.Global)
	if state.Projects == nil {
		state.Projects = make(map[string]DeploymentSettings)
	}
	for root, settings := range state.Projects {
		state.Projects[root] = NormalizeDeploymentSettings(settings)
	}
	return state
}

func CloneDeploymentSettings(settings DeploymentSettings) DeploymentSettings {
	settings = NormalizeDeploymentSettings(settings)
	settings.Servers = slicesCloneDeploymentServers(settings.Servers)
	settings.Groups = slices.Clone(settings.Groups)
	settings.Exclude = slices.Clone(settings.Exclude)
	return settings
}

func CloneDeploymentSettingsState(state DeploymentSettingsState) DeploymentSettingsState {
	state = NormalizeDeploymentSettingsState(state)
	state.Global = CloneDeploymentSettings(state.Global)
	for root, settings := range state.Projects {
		state.Projects[root] = CloneDeploymentSettings(settings)
	}
	return state
}

func EffectiveDeploymentSettings(state DeploymentSettingsState, projectRoot string) DeploymentSettings {
	state = NormalizeDeploymentSettingsState(state)
	if projectRoot != "" {
		if settings, ok := state.Projects[projectRoot]; ok {
			return CloneDeploymentSettings(settings)
		}
	}
	return CloneDeploymentSettings(state.Global)
}

func normalizeDeploymentType(kind DeploymentType) DeploymentType {
	switch kind {
	case DeploymentSFTP, DeploymentFTP, DeploymentFTPS, DeploymentLocal:
		return kind
	default:
		return DeploymentSFTP
	}
}

func cleanDeploymentStrings(values []string) []string {
	clean := make([]string, 0, len(values))
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			clean = append(clean, value)
		}
	}
	return clean
}

func uniqueDeploymentID(id, prefix string, index int, seen map[string]struct{}) string {
	if id == "" {
		id = fmt.Sprintf("%s-%d", prefix, index+1)
	}
	base := id
	for suffix := 2; ; suffix++ {
		if _, exists := seen[id]; !exists {
			seen[id] = struct{}{}
			return id
		}
		id = fmt.Sprintf("%s-%d", base, suffix)
	}
}

func slicesCloneDeploymentServers(servers []DeploymentServer) []DeploymentServer {
	servers = slices.Clone(servers)
	for index := range servers {
		servers[index].Mappings = slices.Clone(servers[index].Mappings)
		servers[index].ExcludedPaths = slices.Clone(servers[index].ExcludedPaths)
	}
	return servers
}

// DeploymentCoverage reports which local paths are mapped to a server.
type DeploymentCoverage struct {
	Server  string
	Paths   []string
	Skipped []DeploymentTransferError
}

type DeploymentTransferError struct {
	Path    string
	Message string
}

type DeploymentTransferReport struct {
	Files   int
	Skipped int
	Errors  []DeploymentTransferError
}

func (report *DeploymentTransferReport) fail(path string, err error) {
	report.Errors = append(report.Errors, DeploymentTransferError{Path: path, Message: err.Error()})
}

type DeploymentFileStamp struct {
	Size  int64
	MTime time.Time
}

const DeploymentTextPreviewLimit int64 = 8 * 1024 * 1024

var ErrDeploymentPreviewTooLarge = errors.New("file is too large for a text preview")

type DeploymentSyncStatus string

const (
	DeploymentLocalOnly   DeploymentSyncStatus = "localOnly"
	DeploymentRemoteOnly  DeploymentSyncStatus = "remoteOnly"
	DeploymentLocalNewer  DeploymentSyncStatus = "localNewer"
	DeploymentRemoteNewer DeploymentSyncStatus = "remoteNewer"
	DeploymentDifferent   DeploymentSyncStatus = "different"
	DeploymentSame        DeploymentSyncStatus = "same"
)

type DeploymentSyncEntry struct {
	Path       string
	RemotePath string
	Local      *DeploymentFileStamp
	Remote     *DeploymentFileStamp
	Status     DeploymentSyncStatus
}

// DeploymentRemoteEntry is a single item returned by a deployment server
// directory listing. Paths use slash separators so the same value can be
// passed through deployment mappings on every host platform.
type DeploymentRemoteEntry struct {
	Name  string
	Path  string
	IsDir bool
	Size  int64
	MTime time.Time
}

type DeploymentSyncAction string

const (
	DeploymentUpload       DeploymentSyncAction = "upload"
	DeploymentDownload     DeploymentSyncAction = "download"
	DeploymentDeleteRemote DeploymentSyncAction = "deleteRemote"
	DeploymentDeleteLocal  DeploymentSyncAction = "deleteLocal"
)

type DeploymentSyncStep struct {
	Path   string
	Action DeploymentSyncAction
}

func deploymentStatus(local, remote *DeploymentFileStamp) DeploymentSyncStatus {
	switch {
	case local != nil && remote == nil:
		return DeploymentLocalOnly
	case local == nil && remote != nil:
		return DeploymentRemoteOnly
	case local == nil && remote == nil:
		return DeploymentRemoteOnly
	case local.MTime.After(remote.MTime.Add(2 * time.Second)):
		return DeploymentLocalNewer
	case remote.MTime.After(local.MTime.Add(2 * time.Second)):
		return DeploymentRemoteNewer
	case local.Size != remote.Size:
		return DeploymentDifferent
	default:
		return DeploymentSame
	}
}

// DeploymentCoverage resolves mappings without contacting a remote host.
func (f *Folder) DeploymentCoverage(settings DeploymentSettings, paths []string) []DeploymentCoverage {
	settings = NormalizeDeploymentSettings(settings)
	coverage := make([]DeploymentCoverage, 0, len(settings.Servers))
	for _, server := range settings.Servers {
		result := DeploymentCoverage{Server: server.ID}
		for _, value := range paths {
			local, err := f.deploymentLocalPath(value)
			if err != nil {
				result.Skipped = append(result.Skipped, DeploymentTransferError{Path: value, Message: err.Error()})
				continue
			}
			if _, ok := f.deploymentRemotePath(server, local, settings); !ok {
				result.Skipped = append(result.Skipped, DeploymentTransferError{Path: value, Message: "Path is not covered by this server's mappings"})
				continue
			}
			result.Paths = append(result.Paths, value)
		}
		coverage = append(coverage, result)
	}
	return coverage
}

func (f *Folder) deploymentLocalPath(value string) (string, error) {
	if value == "" {
		return "", errors.New("deployment path is empty")
	}
	if !filepath.IsAbs(value) {
		value = filepath.Join(f.Path, filepath.FromSlash(value))
	}
	local, err := filepath.Abs(value)
	if err != nil {
		return "", err
	}
	relative, err := filepath.Rel(f.Path, local)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(os.PathSeparator)) || !filepath.IsLocal(relative) {
		return "", errors.New("path is outside the project")
	}
	return filepath.Clean(local), nil
}

func (f *Folder) deploymentServer(settings DeploymentSettings, id string) (DeploymentServer, error) {
	settings = NormalizeDeploymentSettings(settings)
	if id == "" {
		id = settings.DefaultServer
	}
	for _, server := range settings.Servers {
		if server.ID == id {
			return server, nil
		}
	}
	if id == "" && len(settings.Servers) == 1 {
		return settings.Servers[0], nil
	}
	return DeploymentServer{}, fmt.Errorf("deployment server %q is not configured", id)
}

func (f *Folder) deploymentGroup(settings DeploymentSettings, id string) (DeploymentGroup, error) {
	settings = NormalizeDeploymentSettings(settings)
	for _, group := range settings.Groups {
		if group.ID == id {
			members := make(map[string]struct{}, len(settings.Servers))
			for _, server := range settings.Servers {
				members[server.ID] = struct{}{}
			}
			group.Servers = slices.DeleteFunc(group.Servers, func(member string) bool {
				_, ok := members[member]
				return !ok
			})
			return group, nil
		}
	}
	return DeploymentGroup{}, fmt.Errorf("deployment group %q is not configured", id)
}

func (f *Folder) deploymentLocalRoot(server DeploymentServer) (string, error) {
	root := strings.TrimSpace(server.RootPath)
	if root == "" {
		return "", errors.New("deployment root path is required")
	}
	if !filepath.IsAbs(root) {
		root = filepath.Join(f.Path, root)
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	return filepath.Clean(root), nil
}

func deploymentMappingLocalRoot(projectRoot string, mapping DeploymentMapping) (string, bool) {
	local := strings.TrimSpace(mapping.Local)
	if local == "" || local == "." || local == string(filepath.Separator) {
		return projectRoot, true
	}
	if filepath.IsAbs(local) {
		candidate := filepath.Clean(local)
		relative, err := filepath.Rel(projectRoot, candidate)
		if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(os.PathSeparator)) || !filepath.IsLocal(relative) {
			return "", false
		}
		return candidate, true
	}
	candidate := filepath.Clean(filepath.Join(projectRoot, filepath.FromSlash(local)))
	relative, err := filepath.Rel(projectRoot, candidate)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(os.PathSeparator)) || !filepath.IsLocal(relative) {
		return "", false
	}
	return candidate, true
}

func deploymentRemoteRoot(root, deployment string) (string, bool) {
	deployment = strings.Trim(strings.TrimSpace(deployment), "/")
	if deployment == "." {
		deployment = ""
	}
	for _, part := range strings.Split(filepath.ToSlash(deployment), "/") {
		if part == ".." {
			return "", false
		}
	}
	if deployment == "" {
		cleanRoot := strings.TrimRight(filepath.ToSlash(root), "/")
		if cleanRoot == "" && strings.HasPrefix(filepath.ToSlash(root), "/") {
			cleanRoot = "/"
		}
		return cleanRoot, true
	}
	clean := path.Clean("/" + filepath.ToSlash(deployment))
	if clean == "/" || strings.HasPrefix(clean, "/../") || clean == "/.." {
		return "", false
	}
	return strings.TrimRight(filepath.ToSlash(root), "/") + clean, true
}

func (f *Folder) deploymentRemotePath(server DeploymentServer, local string, settings DeploymentSettings) (string, bool) {
	root := strings.TrimSpace(server.RootPath)
	if root == "" {
		root = "."
	}
	bestLocal := ""
	bestRemote := ""
	mappings := server.Mappings
	if len(mappings) == 0 {
		mappings = []DeploymentMapping{{}}
	}
	for _, mapping := range mappings {
		localRoot, ok := deploymentMappingLocalRoot(f.Path, mapping)
		if !ok || !pathWithinRoot(local, localRoot) || len(localRoot) < len(bestLocal) {
			continue
		}
		remoteRoot, ok := deploymentRemoteRoot(root, mapping.Deployment)
		if !ok {
			continue
		}
		bestLocal, bestRemote = localRoot, remoteRoot
	}
	if bestLocal == "" {
		return "", false
	}
	relative, err := filepath.Rel(bestLocal, local)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(os.PathSeparator)) || !filepath.IsLocal(relative) {
		return "", false
	}
	remote := bestRemote
	if relative != "." {
		remote += "/" + filepath.ToSlash(relative)
	}
	if deploymentExcluded(filepath.ToSlash(relative), remote, settings.Exclude, server.ExcludedPaths) {
		return "", false
	}
	return remote, true
}

func deploymentExcluded(relative, remote string, global, server []string) bool {
	for _, pattern := range append(slices.Clone(global), server...) {
		pattern = strings.TrimSpace(pattern)
		if pattern == "" {
			continue
		}
		if strings.Contains(pattern, "/") {
			target := strings.Trim(relative, "/")
			if remote != "" {
				target = strings.Trim(remote, "/")
			}
			if matched, _ := path.Match(strings.Trim(pattern, "/"), target); matched {
				return true
			}
			continue
		}
		for _, part := range strings.Split(strings.Trim(relative, "/"), "/") {
			if matched, _ := path.Match(pattern, part); matched {
				return true
			}
		}
	}
	return false
}

func (f *Folder) deploymentFiles(root string, settings DeploymentSettings, server DeploymentServer) ([]string, error) {
	root = filepath.Clean(root)
	var files []string
	err := filepath.WalkDir(root, func(current string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 || !entry.Type().IsRegular() {
			return nil
		}
		if pathWithinRoot(current, f.Path) {
			if _, ok := f.deploymentRemotePath(server, current, settings); ok {
				files = append(files, current)
			}
			return nil
		}
		relative, relErr := filepath.Rel(root, current)
		if relErr != nil {
			return relErr
		}
		if deploymentExcluded(filepath.ToSlash(relative), "", settings.Exclude, server.ExcludedPaths) {
			return nil
		}
		files = append(files, current)
		return nil
	})
	return files, err
}

func resolveDeploymentRoot(root string) (string, error) {
	root = filepath.Clean(root)
	current := root
	var suffix []string
	for {
		resolved, err := filepath.EvalSymlinks(current)
		if err == nil {
			for index := len(suffix) - 1; index >= 0; index-- {
				resolved = filepath.Join(resolved, suffix[index])
			}
			return filepath.Clean(resolved), nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(current)
		if parent == current {
			return "", fs.ErrNotExist
		}
		suffix = append(suffix, filepath.Base(current))
		current = parent
	}
}

func deploymentPathWithin(base, candidate string) bool {
	relative, err := filepath.Rel(base, candidate)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(os.PathSeparator)) && filepath.IsLocal(relative)
}

func validateDeploymentDestination(root, destination string) error {
	resolvedRoot, err := resolveDeploymentRoot(root)
	if err != nil {
		return err
	}
	parent := filepath.Dir(destination)
	resolvedParent, err := resolveDeploymentRoot(parent)
	if err != nil {
		return err
	}
	candidate := filepath.Join(resolvedParent, filepath.Base(destination))
	if !deploymentPathWithin(resolvedRoot, candidate) {
		return errors.New("deployment destination escapes its root through a symbolic link")
	}
	if info, statErr := os.Lstat(destination); statErr == nil && info.Mode()&os.ModeSymlink != 0 {
		resolved, evalErr := filepath.EvalSymlinks(destination)
		if evalErr != nil {
			return evalErr
		}
		if !deploymentPathWithin(resolvedRoot, resolved) {
			return errors.New("deployment destination escapes its root through a symbolic link")
		}
	} else if statErr != nil && !errors.Is(statErr, fs.ErrNotExist) {
		return statErr
	}
	return nil
}

func validateExplicitDeploymentDestination(destination string) error {
	destination, err := filepath.Abs(destination)
	if err != nil {
		return err
	}
	if info, statErr := os.Lstat(destination); statErr == nil && info.Mode()&os.ModeSymlink != 0 {
		return errors.New("deployment destination cannot be a symbolic link")
	} else if statErr != nil && !errors.Is(statErr, fs.ErrNotExist) {
		return statErr
	}
	_, err = resolveDeploymentRoot(filepath.Dir(destination))
	return err
}

func deploymentLocalRemotePath(root, remote string) (string, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	root = filepath.Clean(root)
	remote = strings.TrimSpace(remote)
	relative := ""
	if remote != "" && remote != "." {
		remoteSlash := filepath.ToSlash(remote)
		rootSlash := filepath.ToSlash(root)
		switch {
		case remoteSlash == rootSlash:
			relative = ""
		case strings.HasPrefix(remoteSlash, rootSlash+"/"):
			relative = strings.TrimPrefix(remoteSlash, rootSlash+"/")
		case filepath.IsAbs(filepath.FromSlash(remoteSlash)):
			candidate := filepath.Clean(filepath.FromSlash(remoteSlash))
			relative, err = filepath.Rel(root, candidate)
			if err != nil || !filepath.IsLocal(relative) || relative == ".." || strings.HasPrefix(relative, ".."+string(os.PathSeparator)) {
				return "", errors.New("remote path is outside the deployment root")
			}
		default:
			relative = strings.TrimPrefix(remoteSlash, "./")
		}
	}
	destination := filepath.Join(root, filepath.FromSlash(relative))
	if !deploymentPathWithin(root, destination) {
		return "", errors.New("remote path is outside the deployment root")
	}
	if err := validateDeploymentDestination(root, destination); err != nil {
		return "", err
	}
	return destination, nil
}

func (f *Folder) deploymentLocalPathForRemote(server DeploymentServer, remote string, settings DeploymentSettings) (string, bool) {
	root := strings.TrimSpace(server.RootPath)
	if root == "" {
		root = "."
	}
	var bestRemote, bestLocal string
	mappings := server.Mappings
	if len(mappings) == 0 {
		mappings = []DeploymentMapping{{}}
	}
	for _, mapping := range mappings {
		localRoot, ok := deploymentMappingLocalRoot(f.Path, mapping)
		if !ok {
			continue
		}
		remoteRoot, ok := deploymentRemoteRoot(root, mapping.Deployment)
		if !ok {
			continue
		}
		candidate := strings.TrimRight(filepath.ToSlash(remote), "/")
		base := strings.TrimRight(filepath.ToSlash(remoteRoot), "/")
		if candidate != base && !strings.HasPrefix(candidate, base+"/") {
			continue
		}
		if len(base) < len(bestRemote) {
			continue
		}
		bestRemote, bestLocal = base, localRoot
	}
	if bestRemote == "" {
		return "", false
	}
	relative := strings.TrimPrefix(strings.TrimRight(filepath.ToSlash(remote), "/"), bestRemote)
	relative = strings.TrimPrefix(relative, "/")
	local := filepath.Join(bestLocal, filepath.FromSlash(relative))
	if !pathWithinRoot(local, f.Path) || deploymentExcluded(filepath.ToSlash(relative), remote, settings.Exclude, server.ExcludedPaths) {
		return "", false
	}
	return filepath.Clean(local), true
}

// DeploymentLocalPathForRemote resolves a deployed path through the server's
// mappings. It is used by the Remote Host view for mapped downloads.
func (f *Folder) DeploymentLocalPathForRemote(settings DeploymentSettings, serverID, remote string) (string, bool) {
	server, err := f.deploymentServer(settings, serverID)
	if err != nil {
		return "", false
	}
	return f.deploymentLocalPathForRemote(server, remote, NormalizeDeploymentSettings(settings))
}

func copyDeploymentFile(source, destination string, preserve bool) error {
	sourceAbs, err := filepath.Abs(source)
	if err != nil {
		return err
	}
	destinationAbs, err := filepath.Abs(destination)
	if err != nil {
		return err
	}
	if sourceAbs == destinationAbs {
		return nil
	}
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer input.Close()
	info, err := input.Stat()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(destination), 0700); err != nil {
		return err
	}
	output, err := os.OpenFile(destination, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, info.Mode().Perm())
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(output, input)
	closeErr := output.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	if preserve {
		return os.Chtimes(destination, info.ModTime(), info.ModTime())
	}
	return nil
}

func (f *Folder) DeployUpload(ctx context.Context, settings DeploymentSettings, serverID string, paths []string, emit func(GoEvent)) (DeploymentTransferReport, error) {
	if err := f.RequireTrust(); err != nil {
		return DeploymentTransferReport{}, err
	}
	server, err := f.deploymentServer(settings, serverID)
	if err != nil {
		if group, groupErr := f.deploymentGroup(settings, serverID); groupErr == nil {
			var combined DeploymentTransferReport
			for _, member := range group.Servers {
				report, transferErr := f.DeployUpload(ctx, settings, member, paths, emit)
				combined.Files += report.Files
				combined.Skipped += report.Skipped
				combined.Errors = append(combined.Errors, report.Errors...)
				if transferErr != nil {
					combined.fail(group.Name, transferErr)
				}
			}
			return combined, nil
		}
		return DeploymentTransferReport{}, err
	}
	if server.Kind == DeploymentLocal {
		return f.deployLocalUpload(ctx, settings, server, paths)
	}
	if server.Kind == DeploymentSFTP {
		return f.deploySFTPUpload(ctx, settings, server, paths, emit)
	}
	if server.Kind == DeploymentFTP || server.Kind == DeploymentFTPS {
		return f.deployFTPUpload(ctx, settings, server, paths, emit)
	}
	return DeploymentTransferReport{}, fmt.Errorf("%s deployment is not supported", server.Kind)
}

func (f *Folder) deployLocalUpload(_ context.Context, settings DeploymentSettings, server DeploymentServer, paths []string) (DeploymentTransferReport, error) {
	root, err := f.deploymentLocalRoot(server)
	if err != nil {
		return DeploymentTransferReport{}, err
	}
	var report DeploymentTransferReport
	for _, value := range paths {
		local, err := f.deploymentLocalPath(value)
		if err != nil {
			report.fail(value, err)
			continue
		}
		files, err := f.deploymentFiles(local, settings, server)
		if err != nil {
			report.fail(value, err)
			continue
		}
		for _, file := range files {
			remote, ok := f.deploymentRemotePath(server, file, settings)
			if !ok {
				report.Skipped++
				continue
			}
			destination, pathErr := deploymentLocalRemotePath(root, remote)
			if pathErr != nil {
				report.fail(file, pathErr)
				continue
			}
			if pathErr := validateDeploymentDestination(root, destination); pathErr != nil {
				report.fail(file, pathErr)
				continue
			}
			if err := copyDeploymentFile(file, destination, settings.PreserveTimestamps); err != nil {
				report.fail(file, err)
			} else {
				report.Files++
			}
		}
	}
	return report, nil
}

func (f *Folder) DeployDownload(ctx context.Context, settings DeploymentSettings, serverID string, paths []string, emit func(GoEvent)) (DeploymentTransferReport, error) {
	if err := f.RequireTrust(); err != nil {
		return DeploymentTransferReport{}, err
	}
	server, err := f.deploymentServer(settings, serverID)
	if err != nil {
		return DeploymentTransferReport{}, err
	}
	if server.Kind == DeploymentLocal {
		return f.deployLocalDownload(ctx, settings, server, paths)
	}
	if server.Kind == DeploymentSFTP {
		return f.deploySFTPDownload(ctx, settings, server, paths, emit)
	}
	if server.Kind == DeploymentFTP || server.Kind == DeploymentFTPS {
		return f.deployFTPDownload(ctx, settings, server, paths, emit)
	}
	return DeploymentTransferReport{}, fmt.Errorf("%s deployment is not supported", server.Kind)
}

func (f *Folder) deployLocalDownload(_ context.Context, settings DeploymentSettings, server DeploymentServer, paths []string) (DeploymentTransferReport, error) {
	root, err := f.deploymentLocalRoot(server)
	if err != nil {
		return DeploymentTransferReport{}, err
	}
	var report DeploymentTransferReport
	for _, value := range paths {
		local, err := f.deploymentLocalPath(value)
		if err != nil {
			report.fail(value, err)
			continue
		}
		remote, ok := f.deploymentRemotePath(server, local, settings)
		if !ok {
			report.Skipped++
			continue
		}
		source, pathErr := deploymentLocalRemotePath(root, remote)
		if pathErr != nil {
			report.fail(value, pathErr)
			continue
		}
		if info, statErr := os.Stat(source); statErr == nil && info.IsDir() {
			files, walkErr := f.deploymentFiles(source, settings, server)
			if walkErr != nil {
				report.fail(value, walkErr)
				continue
			}
			for _, remoteFile := range files {
				relative, relErr := filepath.Rel(root, remoteFile)
				if relErr != nil || !filepath.IsLocal(relative) {
					report.fail(remoteFile, errors.New("remote file is outside the deployment root"))
					continue
				}
				remotePath := path.Join(filepath.ToSlash(server.RootPath), filepath.ToSlash(relative))
				if server.RootPath == "" {
					remotePath = path.Join(".", filepath.ToSlash(relative))
				}
				target, ok := f.deploymentLocalPathForRemote(server, remotePath, settings)
				if !ok {
					report.Skipped++
					continue
				}
				if err := validateDeploymentDestination(f.Path, target); err != nil {
					report.fail(target, err)
					continue
				}
				if err := copyDeploymentFile(remoteFile, target, false); err != nil {
					report.fail(target, err)
				} else {
					report.Files++
				}
			}
			continue
		}
		if err := copyDeploymentFile(source, local, false); err != nil {
			report.fail(value, err)
		} else {
			report.Files++
		}
	}
	return report, nil
}

func (f *Folder) DeployDeleteRemote(ctx context.Context, settings DeploymentSettings, serverID string, paths []string, emit func(GoEvent)) (DeploymentTransferReport, error) {
	if err := f.RequireTrust(); err != nil {
		return DeploymentTransferReport{}, err
	}
	server, err := f.deploymentServer(settings, serverID)
	if err != nil {
		return DeploymentTransferReport{}, err
	}
	if server.Kind == DeploymentLocal {
		root, err := f.deploymentLocalRoot(server)
		if err != nil {
			return DeploymentTransferReport{}, err
		}
		var report DeploymentTransferReport
		for _, value := range paths {
			local, pathErr := f.deploymentLocalPath(value)
			if pathErr != nil {
				report.fail(value, pathErr)
				continue
			}
			remote, ok := f.deploymentRemotePath(server, local, settings)
			if !ok || remote == filepath.ToSlash(root) {
				report.Skipped++
				continue
			}
			target, pathErr := deploymentLocalRemotePath(root, remote)
			if pathErr != nil {
				report.fail(value, pathErr)
				continue
			}
			if err := os.RemoveAll(target); err != nil {
				report.fail(value, err)
			} else {
				report.Files++
			}
		}
		return report, nil
	}
	if server.Kind == DeploymentSFTP {
		return f.deploySFTPDelete(ctx, settings, server, paths, emit)
	}
	if server.Kind == DeploymentFTP || server.Kind == DeploymentFTPS {
		return f.deployFTPDelete(ctx, settings, server, paths, emit)
	}
	return DeploymentTransferReport{}, fmt.Errorf("%s deployment is not supported", server.Kind)
}

func (f *Folder) DeployCompare(ctx context.Context, settings DeploymentSettings, serverID, value string, emit func(GoEvent)) ([]DeploymentSyncEntry, error) {
	if err := f.RequireTrust(); err != nil {
		return nil, err
	}
	server, err := f.deploymentServer(settings, serverID)
	if err != nil {
		return nil, err
	}
	if server.Kind == DeploymentSFTP {
		return f.deploySFTPCompare(ctx, settings, server, value, emit)
	}
	if server.Kind == DeploymentFTP || server.Kind == DeploymentFTPS {
		return f.deployFTPCompare(ctx, settings, server, value, emit)
	}
	if server.Kind != DeploymentLocal {
		return nil, errors.New("Sync with Deployed currently requires a local, mounted, SFTP, FTP or FTPS deployment folder")
	}
	local, err := f.deploymentLocalPath(value)
	if err != nil {
		return nil, err
	}
	root, err := f.deploymentLocalRoot(server)
	if err != nil {
		return nil, err
	}
	remoteRoot, ok := f.deploymentRemotePath(server, local, settings)
	if !ok {
		return nil, errors.New("path is not covered by the deployment mappings")
	}
	remoteRootPath, err := deploymentLocalRemotePath(root, remoteRoot)
	if err != nil {
		return nil, err
	}
	entries := make(map[string]DeploymentSyncEntry)
	addLocal := func(file string) {
		remote, ok := f.deploymentRemotePath(server, file, settings)
		if !ok {
			return
		}
		info, statErr := os.Stat(file)
		if statErr != nil {
			return
		}
		relative, _ := filepath.Rel(f.Path, file)
		stamp := &DeploymentFileStamp{Size: info.Size(), MTime: info.ModTime()}
		key := filepath.ToSlash(relative)
		entries[key] = DeploymentSyncEntry{Path: key, RemotePath: remote, Local: stamp}
	}
	if info, statErr := os.Stat(local); statErr == nil && info.IsDir() {
		files, walkErr := f.deploymentFiles(local, settings, server)
		if walkErr != nil {
			return nil, walkErr
		}
		for _, file := range files {
			addLocal(file)
		}
	} else {
		addLocal(local)
	}
	remoteFiles, walkErr := deploymentWalkFiles(remoteRootPath, settings.Exclude)
	if walkErr != nil && !errors.Is(walkErr, fs.ErrNotExist) {
		return nil, walkErr
	}
	for _, file := range remoteFiles {
		relative, relErr := filepath.Rel(root, file)
		if relErr != nil || !filepath.IsLocal(relative) {
			continue
		}
		remotePath := path.Join(filepath.ToSlash(server.RootPath), filepath.ToSlash(relative))
		if server.RootPath == "" {
			remotePath = path.Join(".", filepath.ToSlash(relative))
		}
		localPath, ok := f.deploymentLocalPathForRemote(server, remotePath, settings)
		if !ok {
			continue
		}
		projectRelative, relErr := filepath.Rel(f.Path, localPath)
		if relErr != nil || !filepath.IsLocal(projectRelative) {
			continue
		}
		key := filepath.ToSlash(projectRelative)
		info, statErr := os.Stat(file)
		if statErr != nil {
			continue
		}
		stamp := &DeploymentFileStamp{Size: info.Size(), MTime: info.ModTime()}
		entry := entries[key]
		entry.Path, entry.RemotePath, entry.Remote = key, remotePath, stamp
		entries[key] = entry
	}
	out := make([]DeploymentSyncEntry, 0, len(entries))
	for _, entry := range entries {
		entry.Status = deploymentStatus(entry.Local, entry.Remote)
		out = append(out, entry)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

func (f *Folder) deploySFTPCompare(ctx context.Context, settings DeploymentSettings, server DeploymentServer, value string, emit func(GoEvent)) ([]DeploymentSyncEntry, error) {
	local, err := f.deploymentLocalPath(value)
	if err != nil {
		return nil, err
	}
	remoteRoot, ok := f.deploymentRemotePath(server, local, settings)
	if !ok {
		return nil, errors.New("path is not covered by the deployment mappings")
	}
	entries := make(map[string]DeploymentSyncEntry)
	addLocal := func(file string) {
		remote, covered := f.deploymentRemotePath(server, file, settings)
		if !covered {
			return
		}
		info, statErr := os.Stat(file)
		if statErr != nil || !info.Mode().IsRegular() {
			return
		}
		relative, relErr := filepath.Rel(f.Path, file)
		if relErr != nil || !filepath.IsLocal(relative) {
			return
		}
		key := filepath.ToSlash(relative)
		entries[key] = DeploymentSyncEntry{Path: key, RemotePath: remote, Local: &DeploymentFileStamp{Size: info.Size(), MTime: info.ModTime()}}
	}
	if info, statErr := os.Stat(local); statErr == nil && info.IsDir() {
		files, walkErr := f.deploymentFiles(local, settings, server)
		if walkErr != nil {
			return nil, walkErr
		}
		for _, file := range files {
			addLocal(file)
		}
	} else {
		addLocal(local)
	}
	remoteFiles, walkErr := f.deploymentSFTPWalkFiles(ctx, settings, server, deploymentSFTPPath(server.RootPath, remoteRoot), emit)
	if walkErr != nil {
		return nil, walkErr
	}
	for _, remoteFile := range remoteFiles {
		localPath, covered := f.deploymentLocalPathForRemote(server, remoteFile.Path, settings)
		if !covered {
			continue
		}
		projectRelative, relErr := filepath.Rel(f.Path, localPath)
		if relErr != nil || !filepath.IsLocal(projectRelative) {
			continue
		}
		key := filepath.ToSlash(projectRelative)
		entry := entries[key]
		entry.Path, entry.RemotePath = key, remoteFile.Path
		entry.Remote = &DeploymentFileStamp{Size: remoteFile.Size, MTime: remoteFile.MTime}
		entries[key] = entry
	}
	out := make([]DeploymentSyncEntry, 0, len(entries))
	for _, entry := range entries {
		entry.Status = deploymentStatus(entry.Local, entry.Remote)
		out = append(out, entry)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

func (f *Folder) deploymentSFTPWalkFiles(ctx context.Context, settings DeploymentSettings, server DeploymentServer, root string, emit func(GoEvent)) ([]DeploymentRemoteEntry, error) {
	queue := []string{root}
	seen := make(map[string]struct{})
	var files []DeploymentRemoteEntry
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		if _, ok := seen[current]; ok {
			continue
		}
		seen[current] = struct{}{}
		entries, err := f.DeployRemoteList(ctx, settings, server.ID, current, emit)
		if err != nil {
			if len(files) == 0 {
				return nil, err
			}
			continue
		}
		for _, entry := range entries {
			relative := strings.TrimPrefix(strings.TrimPrefix(entry.Path, root), "/")
			if deploymentExcluded(relative, entry.Path, settings.Exclude, server.ExcludedPaths) {
				continue
			}
			if entry.IsDir {
				queue = append(queue, entry.Path)
			} else {
				files = append(files, entry)
			}
		}
	}
	return files, nil
}

func deploymentWalkFiles(root string, excludes []string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(root, func(current string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if current != root {
				if deploymentExcluded(filepath.Base(current), "", excludes, nil) {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if entry.Type().IsRegular() {
			files = append(files, current)
		}
		return nil
	})
	return files, err
}

func deploymentSFTPPath(root, remote string) string {
	root = strings.TrimRight(strings.TrimSpace(root), "/")
	if root == "" {
		root = "."
	}
	if remote == root || remote == "." {
		return root
	}
	return remote
}

// DeployRemoteList reads one directory from a deployment server. SFTP uses
// the OpenSSH client already used by transfers, while local servers read the
// mounted deployment root with the same path validation rules as transfers.
func (f *Folder) DeployRemoteList(ctx context.Context, settings DeploymentSettings, serverID, remotePath string, emit func(GoEvent)) ([]DeploymentRemoteEntry, error) {
	if err := f.RequireTrust(); err != nil {
		return nil, err
	}
	server, err := f.deploymentServer(settings, serverID)
	if err != nil {
		return nil, err
	}
	if server.Kind == DeploymentLocal {
		root, rootErr := f.deploymentLocalRoot(server)
		if rootErr != nil {
			return nil, rootErr
		}
		pathValue, pathErr := deploymentLocalRemotePath(root, remotePath)
		if pathErr != nil {
			return nil, pathErr
		}
		entries, readErr := os.ReadDir(pathValue)
		if readErr != nil {
			return nil, readErr
		}
		result := make([]DeploymentRemoteEntry, 0, len(entries))
		for _, entry := range entries {
			info, infoErr := entry.Info()
			if infoErr != nil {
				return nil, infoErr
			}
			result = append(result, DeploymentRemoteEntry{Name: entry.Name(), Path: path.Join(filepath.ToSlash(remotePath), entry.Name()), IsDir: entry.IsDir(), Size: info.Size(), MTime: info.ModTime()})
		}
		sort.Slice(result, func(i, j int) bool {
			if result[i].IsDir != result[j].IsDir {
				return result[i].IsDir
			}
			return result[i].Name < result[j].Name
		})
		return result, nil
	}
	if server.Kind == DeploymentFTP || server.Kind == DeploymentFTPS {
		return f.deployFTPRemoteList(ctx, server, remotePath, emit)
	}
	if server.Kind != DeploymentSFTP {
		return nil, fmt.Errorf("%s remote browsing is not supported", server.Kind)
	}
	quoted, quoteErr := sftpQuote(deploymentSFTPPath(server.RootPath, remotePath))
	if quoteErr != nil {
		return nil, quoteErr
	}
	output, runErr := runSFTPBatchOutput(ctx, server, []string{"ls -l " + quoted}, emit)
	if runErr != nil {
		return nil, runErr
	}
	return parseSFTPListing(output, deploymentSFTPPath(server.RootPath, remotePath)), nil
}

// DeployRemoteMkdir creates a folder below the configured deployment root.
func (f *Folder) DeployRemoteMkdir(ctx context.Context, settings DeploymentSettings, serverID, parent, name string, emit func(GoEvent)) error {
	if err := f.RequireTrust(); err != nil {
		return err
	}
	if err := validateDeploymentEntryName(name); err != nil {
		return err
	}
	server, err := f.deploymentServer(settings, serverID)
	if err != nil {
		return err
	}
	target := path.Join(deploymentSFTPPath(server.RootPath, parent), name)
	if !deploymentRemoteWithinRoot(server.RootPath, target) {
		return errors.New("remote path is outside the deployment root")
	}
	if server.Kind == DeploymentLocal {
		root, rootErr := f.deploymentLocalRoot(server)
		if rootErr != nil {
			return rootErr
		}
		local, pathErr := deploymentLocalRemotePath(root, target)
		if pathErr != nil {
			return pathErr
		}
		return os.Mkdir(local, 0700)
	}
	if server.Kind == DeploymentFTP || server.Kind == DeploymentFTPS {
		return f.deployFTPRemoteMkdir(ctx, server, target, emit)
	}
	if server.Kind != DeploymentSFTP {
		return fmt.Errorf("%s remote browsing is not supported", server.Kind)
	}
	quoted, quoteErr := sftpQuote(target)
	if quoteErr != nil {
		return quoteErr
	}
	_, err = runSFTPBatchOutput(ctx, server, []string{"mkdir " + quoted}, emit)
	return err
}

// DeployRemoteRename changes one remote entry's name below the deployment root.
func (f *Folder) DeployRemoteRename(ctx context.Context, settings DeploymentSettings, serverID, oldPath, newPath string, emit func(GoEvent)) error {
	if err := f.RequireTrust(); err != nil {
		return err
	}
	server, err := f.deploymentServer(settings, serverID)
	if err != nil {
		return err
	}
	oldPath = deploymentSFTPPath(server.RootPath, oldPath)
	newPath = deploymentSFTPPath(server.RootPath, newPath)
	if !deploymentRemoteWithinRoot(server.RootPath, oldPath) || !deploymentRemoteWithinRoot(server.RootPath, newPath) {
		return errors.New("remote path is outside the deployment root")
	}
	if server.Kind == DeploymentLocal {
		root, rootErr := f.deploymentLocalRoot(server)
		if rootErr != nil {
			return rootErr
		}
		oldLocal, oldErr := deploymentLocalRemotePath(root, oldPath)
		if oldErr != nil {
			return oldErr
		}
		newLocal, newErr := deploymentLocalRemotePath(root, newPath)
		if newErr != nil {
			return newErr
		}
		if err := validateDeploymentDestination(root, newLocal); err != nil {
			return err
		}
		return os.Rename(oldLocal, newLocal)
	}
	if server.Kind == DeploymentFTP || server.Kind == DeploymentFTPS {
		return f.deployFTPRemoteRename(ctx, server, oldPath, newPath, emit)
	}
	if server.Kind != DeploymentSFTP {
		return fmt.Errorf("%s remote browsing is not supported", server.Kind)
	}
	quotedOld, quoteErr := sftpQuote(oldPath)
	if quoteErr != nil {
		return quoteErr
	}
	quotedNew, quoteErr := sftpQuote(newPath)
	if quoteErr != nil {
		return quoteErr
	}
	_, err = runSFTPBatchOutput(ctx, server, []string{"rename " + quotedOld + " " + quotedNew}, emit)
	return err
}

// DeployRemoteDelete removes a file or folder below the deployment root.
func (f *Folder) DeployRemoteDelete(ctx context.Context, settings DeploymentSettings, serverID, remotePath string, directory bool, emit func(GoEvent)) error {
	if err := f.RequireTrust(); err != nil {
		return err
	}
	server, err := f.deploymentServer(settings, serverID)
	if err != nil {
		return err
	}
	remotePath = deploymentSFTPPath(server.RootPath, remotePath)
	if !deploymentRemoteWithinRoot(server.RootPath, remotePath) || path.Clean(remotePath) == path.Clean(deploymentSFTPPath(server.RootPath, ".")) {
		return errors.New("remote path is outside the deployment root")
	}
	if server.Kind == DeploymentLocal {
		root, rootErr := f.deploymentLocalRoot(server)
		if rootErr != nil {
			return rootErr
		}
		local, pathErr := deploymentLocalRemotePath(root, remotePath)
		if pathErr != nil {
			return pathErr
		}
		if directory {
			return os.RemoveAll(local)
		}
		return os.Remove(local)
	}
	if server.Kind == DeploymentFTP || server.Kind == DeploymentFTPS {
		return f.deployFTPRemoteDelete(ctx, server, remotePath, directory, emit)
	}
	if server.Kind != DeploymentSFTP {
		return fmt.Errorf("%s remote browsing is not supported", server.Kind)
	}
	quoted, quoteErr := sftpQuote(remotePath)
	if quoteErr != nil {
		return quoteErr
	}
	command := "rm " + quoted
	if directory {
		command = "rm -r " + quoted
	}
	_, err = runSFTPBatchOutput(ctx, server, []string{command}, emit)
	return err
}

// DeployRemoteDownload downloads one remote file to a caller-selected local path.
func (f *Folder) DeployRemoteDownload(ctx context.Context, settings DeploymentSettings, serverID, remotePath, destination string, emit func(GoEvent)) error {
	if err := f.RequireTrust(); err != nil {
		return err
	}
	server, err := f.deploymentServer(settings, serverID)
	if err != nil {
		return err
	}
	remotePath = deploymentSFTPPath(server.RootPath, remotePath)
	if !deploymentRemoteWithinRoot(server.RootPath, remotePath) {
		return errors.New("remote path is outside the deployment root")
	}
	if err := validateExplicitDeploymentDestination(destination); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(destination), 0700); err != nil {
		return err
	}
	if server.Kind == DeploymentLocal {
		root, rootErr := f.deploymentLocalRoot(server)
		if rootErr != nil {
			return rootErr
		}
		source, pathErr := deploymentLocalRemotePath(root, remotePath)
		if pathErr != nil {
			return pathErr
		}
		info, statErr := os.Stat(source)
		if statErr != nil {
			return statErr
		}
		if !info.IsDir() {
			return copyDeploymentFile(source, destination, false)
		}
		return copyDeploymentDirectory(source, destination)
	}
	if server.Kind == DeploymentFTP || server.Kind == DeploymentFTPS {
		return f.deployFTPRemoteDownload(ctx, server, remotePath, destination, emit)
	}
	if server.Kind != DeploymentSFTP {
		return fmt.Errorf("%s remote browsing is not supported", server.Kind)
	}
	quotedRemote, quoteErr := sftpQuote(remotePath)
	if quoteErr != nil {
		return quoteErr
	}
	quotedLocal, quoteErr := sftpQuote(destination)
	if quoteErr != nil {
		return quoteErr
	}
	command := "get -p " + quotedRemote + " " + quotedLocal
	if info, statErr := f.DeployRemoteList(ctx, settings, serverID, remotePath, emit); statErr == nil && info != nil {
		command = "get -r -p " + quotedRemote + " " + quotedLocal
	}
	_, err = runSFTPBatchOutput(ctx, server, []string{command}, emit)
	return err
}

// DeployReadRemoteFile reads a bounded remote snapshot for a text comparison.
// It does not write into the project or modify the deployment server.
func (f *Folder) DeployReadRemoteFile(ctx context.Context, settings DeploymentSettings, serverID, remotePath string, emit func(GoEvent)) ([]byte, error) {
	if err := f.RequireTrust(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	server, err := f.deploymentServer(settings, serverID)
	if err != nil {
		return nil, err
	}
	remotePath = deploymentSFTPPath(server.RootPath, remotePath)
	if !deploymentRemoteWithinRoot(server.RootPath, remotePath) {
		return nil, errors.New("remote path is outside the deployment root")
	}
	if _, mapped := f.deploymentLocalPathForRemote(server, remotePath, settings); !mapped {
		return nil, errors.New("remote path is not covered by the deployment mappings")
	}
	switch server.Kind {
	case DeploymentLocal:
		rootPath, err := f.deploymentLocalRoot(server)
		if err != nil {
			return nil, err
		}
		filePath, err := deploymentLocalRemotePath(rootPath, remotePath)
		if err != nil {
			return nil, err
		}
		relative, err := filepath.Rel(rootPath, filePath)
		if err != nil || !filepath.IsLocal(relative) {
			return nil, errors.New("remote path is outside the deployment folder")
		}
		root, err := os.OpenRoot(rootPath)
		if err != nil {
			return nil, err
		}
		defer root.Close()
		file, _, err := openRegular(root, relative, os.O_RDONLY)
		if err != nil {
			return nil, err
		}
		return readDeploymentPreviewFile(file)
	case DeploymentSFTP:
		return f.deploySFTPReadRemoteFile(ctx, server, remotePath, emit)
	case DeploymentFTP, DeploymentFTPS:
		return f.deployFTPReadRemoteFile(ctx, server, remotePath, emit)
	default:
		return nil, fmt.Errorf("%s remote file preview is not supported", server.Kind)
	}
}

func readDeploymentPreviewFile(file *os.File) ([]byte, error) {
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, ErrRegular
	}
	if info.Size() > DeploymentTextPreviewLimit {
		return nil, ErrDeploymentPreviewTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(file, DeploymentTextPreviewLimit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > DeploymentTextPreviewLimit {
		return nil, ErrDeploymentPreviewTooLarge
	}
	return data, nil
}

func (f *Folder) deploySFTPReadRemoteFile(ctx context.Context, server DeploymentServer, remotePath string, emit func(GoEvent)) ([]byte, error) {
	quotedRemote, err := sftpQuote(remotePath)
	if err != nil {
		return nil, err
	}
	temporaryDirectory, err := os.MkdirTemp("", "nativeidea-deployment-preview-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(temporaryDirectory)
	destination := filepath.Join(temporaryDirectory, "remote")
	quotedDestination, err := sftpQuote(destination)
	if err != nil {
		return nil, err
	}
	if _, err := runSFTPBatchOutput(ctx, server, []string{"get -p " + quotedRemote + " " + quotedDestination}, emit); err != nil {
		return nil, err
	}
	file, err := os.Open(destination)
	if err != nil {
		return nil, err
	}
	return readDeploymentPreviewFile(file)
}

func copyDeploymentDirectory(source, destination string) error {
	return filepath.WalkDir(source, func(current string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		relative, relErr := filepath.Rel(source, current)
		if relErr != nil {
			return relErr
		}
		target := destination
		if relative != "." {
			target = filepath.Join(destination, relative)
		}
		if entry.IsDir() {
			return os.MkdirAll(target, 0700)
		}
		if entry.Type()&os.ModeSymlink != 0 || !entry.Type().IsRegular() {
			return nil
		}
		return copyDeploymentFile(current, target, false)
	})
}

// DeployRemoteUpload uploads local files into a remote directory.
func (f *Folder) DeployRemoteUpload(ctx context.Context, settings DeploymentSettings, serverID string, paths []string, target string, emit func(GoEvent)) (DeploymentTransferReport, error) {
	if err := f.RequireTrust(); err != nil {
		return DeploymentTransferReport{}, err
	}
	server, err := f.deploymentServer(settings, serverID)
	if err != nil {
		return DeploymentTransferReport{}, err
	}
	target = deploymentSFTPPath(server.RootPath, target)
	if !deploymentRemoteWithinRoot(server.RootPath, target) {
		return DeploymentTransferReport{}, errors.New("remote path is outside the deployment root")
	}
	type uploadFile struct {
		local  string
		remote string
	}
	var report DeploymentTransferReport
	files := make([]uploadFile, 0, len(paths))
	for _, value := range paths {
		local := value
		if !filepath.IsAbs(local) {
			local = filepath.Join(f.Path, filepath.FromSlash(local))
		}
		local, err = filepath.Abs(local)
		if err != nil {
			report.fail(value, err)
			continue
		}
		info, statErr := os.Stat(local)
		if statErr != nil {
			report.fail(value, statErr)
			continue
		}
		if info.IsDir() {
			base := filepath.Base(local)
			walkErr := filepath.WalkDir(local, func(current string, entry fs.DirEntry, walkErr error) error {
				if walkErr != nil {
					return walkErr
				}
				if entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
					return nil
				}
				if !entry.Type().IsRegular() {
					return nil
				}
				relative, relErr := filepath.Rel(local, current)
				if relErr != nil {
					return relErr
				}
				files = append(files, uploadFile{local: current, remote: path.Join(base, filepath.ToSlash(relative))})
				return nil
			})
			if walkErr != nil {
				report.fail(value, walkErr)
			}
			continue
		}
		if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			report.fail(value, errors.New("remote host upload accepts regular files only"))
			continue
		}
		files = append(files, uploadFile{local: local, remote: filepath.Base(local)})
	}
	lines := make([]string, 0, len(files)*2+1)
	seenDirs := make(map[string]struct{})
	sftpUploads := 0
	if server.Kind == DeploymentFTP || server.Kind == DeploymentFTPS {
		return f.deployFTPRemoteUpload(ctx, server, paths, target, emit)
	}
	if server.Kind == DeploymentSFTP {
		quotedTarget, quoteErr := sftpQuote(target)
		if quoteErr != nil {
			return report, quoteErr
		}
		lines = append(lines, "mkdir -p "+quotedTarget)
	}
	for _, file := range files {
		remote := path.Join(target, file.remote)
		directory := path.Dir(remote)
		if directory != "." && directory != "/" {
			if _, seen := seenDirs[directory]; !seen {
				if server.Kind == DeploymentSFTP {
					quotedDirectory, quoteErr := sftpQuote(directory)
					if quoteErr != nil {
						report.fail(file.local, quoteErr)
						continue
					}
					lines = append(lines, "mkdir -p "+quotedDirectory)
				}
				seenDirs[directory] = struct{}{}
			}
		}
		if server.Kind == DeploymentLocal {
			root, rootErr := f.deploymentLocalRoot(server)
			if rootErr != nil {
				return report, rootErr
			}
			destination, destinationErr := deploymentLocalRemotePath(root, remote)
			if destinationErr != nil {
				report.fail(file.local, destinationErr)
				continue
			}
			if copyErr := copyDeploymentFile(file.local, destination, settings.PreserveTimestamps); copyErr != nil {
				report.fail(file.local, copyErr)
			} else {
				report.Files++
			}
			continue
		}
		if server.Kind != DeploymentSFTP {
			report.fail(file.local, fmt.Errorf("%s remote browsing is not supported", server.Kind))
			continue
		}
		quotedLocal, quoteErr := sftpQuote(file.local)
		if quoteErr != nil {
			report.fail(file.local, quoteErr)
			continue
		}
		quotedRemote, quoteErr := sftpQuote(remote)
		if quoteErr != nil {
			report.fail(file.local, quoteErr)
			continue
		}
		lines = append(lines, "put -p "+quotedLocal+" "+quotedRemote)
		sftpUploads++
	}
	if server.Kind == DeploymentSFTP {
		if _, runErr := runSFTPBatchOutput(ctx, server, lines, emit); runErr != nil {
			return report, runErr
		}
		report.Files += sftpUploads
	}
	return report, nil
}

func validateDeploymentEntryName(name string) error {
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\\r\n\x00") {
		return errors.New("remote entry name is invalid")
	}
	return nil
}

func deploymentRemoteWithinRoot(root, target string) bool {
	root = path.Clean(deploymentSFTPPath(root, "."))
	target = path.Clean(deploymentSFTPPath(root, target))
	if root == "." {
		return target == "." || !strings.HasPrefix(target, "../") && target != ".."
	}
	return target == root || strings.HasPrefix(target, root+"/")
}

func parseSFTPListing(output, directory string) []DeploymentRemoteEntry {
	currentYear := time.Now().Year()
	entries := make([]DeploymentRemoteEntry, 0)
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "sftp>") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 9 || len(fields[0]) == 0 {
			continue
		}
		mode := fields[0][0]
		if mode != '-' && mode != 'd' && mode != 'l' {
			continue
		}
		name := strings.Join(fields[8:], " ")
		name = path.Base(strings.TrimSpace(name))
		if name == "." || name == ".." || name == "" {
			continue
		}
		var size int64
		_, _ = fmt.Sscan(fields[4], &size)
		modified := parseSFTPTime(fields[5], fields[6], fields[7], currentYear)
		entries = append(entries, DeploymentRemoteEntry{Name: name, Path: path.Join(directory, name), IsDir: mode == 'd', Size: size, MTime: modified})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir
		}
		return entries[i].Name < entries[j].Name
	})
	return entries
}

func parseSFTPTime(month, day, clockOrYear string, year int) time.Time {
	parsed, err := time.Parse("Jan 2 15:04", month+" "+day+" "+clockOrYear)
	if err == nil {
		parsed = parsed.AddDate(year-parsed.Year(), 0, 0)
		if parsed.After(time.Now().Add(24 * time.Hour)) {
			parsed = parsed.AddDate(-1, 0, 0)
		}
		return parsed
	}
	if parsedYear, yearErr := strconv.Atoi(clockOrYear); yearErr == nil {
		if parsed, parseErr := time.Parse("Jan 2 2006", month+" "+day+" "+strconv.Itoa(parsedYear)); parseErr == nil {
			return parsed
		}
	}
	return time.Time{}
}

func runSFTPBatchOutput(ctx context.Context, server DeploymentServer, lines []string, emit func(GoEvent)) (string, error) {
	if server.SSHProfile != nil {
		return runSFTPProfileBatchOutput(ctx, server, lines, emit)
	}
	destination := strings.TrimSpace(server.SSHConfig)
	if destination == "" || strings.ContainsAny(destination, "\r\n\x00") {
		return "", errors.New("SFTP SSH configuration is required")
	}
	if len(lines) == 0 {
		return "", nil
	}
	args := []string{"-b", "-", destination}
	if emit != nil {
		emit(GoEvent{Action: "command", Output: renderTaskCommand(append([]string{"sftp"}, args...))})
	}
	command := procutil.CommandContext(ctx, "sftp", args...)
	command.Dir = "."
	command.Stdin = strings.NewReader(strings.Join(lines, "\n") + "\n")
	var output bytes.Buffer
	command.Stdout = &output
	var stderr bytes.Buffer
	command.Stderr = &stderr
	err := command.Run()
	if emit != nil && output.Len() > 0 {
		scanner := bufio.NewScanner(bytes.NewReader(output.Bytes()))
		for scanner.Scan() {
			emit(GoEvent{Action: "output", Output: scanner.Text(), Stream: GoStdout})
		}
	}
	if err != nil {
		message := strings.TrimSpace(stderr.String())
		if message == "" {
			message = strings.TrimSpace(output.String())
		}
		if message != "" {
			return "", fmt.Errorf("sftp failed: %s", message)
		}
		return "", fmt.Errorf("sftp failed: %w", err)
	}
	return output.String(), nil
}

func sftpQuote(value string) (string, error) {
	if strings.ContainsAny(value, "\r\n\x00") {
		return "", errors.New("SFTP paths cannot contain newlines or NUL bytes")
	}
	value = strings.ReplaceAll(value, "\\", "\\\\")
	value = strings.ReplaceAll(value, "\"", "\\\"")
	return "\"" + value + "\"", nil
}

func (f *Folder) deploySFTPUpload(ctx context.Context, settings DeploymentSettings, server DeploymentServer, paths []string, emit func(GoEvent)) (DeploymentTransferReport, error) {
	files, report, err := f.deploymentSFTPFiles(settings, server, paths)
	if err != nil {
		return report, err
	}
	lines := make([]string, 0, len(files)*2)
	seenDirs := make(map[string]struct{})
	for _, file := range files {
		remote, _ := f.deploymentRemotePath(server, file, settings)
		directory := filepath.ToSlash(path.Dir(remote))
		quotedDirectory, quoteErr := sftpQuote(directory)
		if quoteErr != nil {
			report.fail(file, quoteErr)
			continue
		}
		if directory != "." && directory != "/" {
			if _, seen := seenDirs[directory]; !seen {
				lines = append(lines, "mkdir -p "+quotedDirectory)
				seenDirs[directory] = struct{}{}
			}
		}
		quotedFile, quoteErr := sftpQuote(file)
		if quoteErr != nil {
			report.fail(file, quoteErr)
			continue
		}
		quotedRemote, quoteErr := sftpQuote(deploymentSFTPPath(server.RootPath, remote))
		if quoteErr != nil {
			report.fail(file, quoteErr)
			continue
		}
		lines = append(lines, "put -p "+quotedFile+" "+quotedRemote)
	}
	if err := runSFTPBatch(ctx, server, lines, emit); err != nil {
		return report, err
	}
	report.Files += len(files)
	return report, nil
}

func (f *Folder) deploySFTPDownload(ctx context.Context, settings DeploymentSettings, server DeploymentServer, paths []string, emit func(GoEvent)) (DeploymentTransferReport, error) {
	var report DeploymentTransferReport
	lines := make([]string, 0, len(paths))
	for _, value := range paths {
		local, err := f.deploymentLocalPath(value)
		if err != nil {
			report.fail(value, err)
			continue
		}
		remote, ok := f.deploymentRemotePath(server, local, settings)
		if !ok {
			report.Skipped++
			continue
		}
		info, statErr := os.Stat(local)
		if statErr == nil && info.IsDir() {
			if err := validateDeploymentDestination(f.Path, local); err != nil {
				report.fail(value, err)
				continue
			}
			if err := os.MkdirAll(local, 0700); err != nil {
				report.fail(value, err)
				continue
			}
			quotedRemote, quoteErr := sftpQuote(deploymentSFTPPath(server.RootPath, remote))
			if quoteErr != nil {
				report.fail(value, quoteErr)
				continue
			}
			quotedLocal, quoteErr := sftpQuote(local)
			if quoteErr != nil {
				report.fail(value, quoteErr)
				continue
			}
			lines = append(lines, "get -r -p "+quotedRemote+" "+quotedLocal)
			continue
		}
		if err := validateDeploymentDestination(f.Path, local); err != nil {
			report.fail(value, err)
			continue
		}
		if err := os.MkdirAll(filepath.Dir(local), 0700); err != nil {
			report.fail(value, err)
			continue
		}
		quotedRemote, quoteErr := sftpQuote(deploymentSFTPPath(server.RootPath, remote))
		if quoteErr != nil {
			report.fail(value, quoteErr)
			continue
		}
		quotedLocal, quoteErr := sftpQuote(local)
		if quoteErr != nil {
			report.fail(value, quoteErr)
			continue
		}
		lines = append(lines, "get -p "+quotedRemote+" "+quotedLocal)
	}
	if err := runSFTPBatch(ctx, server, lines, emit); err != nil {
		return report, err
	}
	report.Files = len(lines)
	return report, nil
}

func (f *Folder) deploySFTPDelete(ctx context.Context, settings DeploymentSettings, server DeploymentServer, paths []string, emit func(GoEvent)) (DeploymentTransferReport, error) {
	lines := make([]string, 0, len(paths))
	var report DeploymentTransferReport
	for _, value := range paths {
		local, err := f.deploymentLocalPath(value)
		if err != nil {
			report.fail(value, err)
			continue
		}
		remote, ok := f.deploymentRemotePath(server, local, settings)
		root, rootOK := deploymentRemoteRoot(server.RootPath, "")
		if !ok || rootOK && remote == root {
			report.Skipped++
			continue
		}
		quotedRemote, quoteErr := sftpQuote(deploymentSFTPPath(server.RootPath, remote))
		if quoteErr != nil {
			report.fail(value, quoteErr)
			continue
		}
		lines = append(lines, "rm "+quotedRemote)
	}
	if err := runSFTPBatch(ctx, server, lines, emit); err != nil {
		return report, err
	}
	report.Files = len(lines)
	return report, nil
}

func (f *Folder) deploymentSFTPFiles(settings DeploymentSettings, server DeploymentServer, paths []string) ([]string, DeploymentTransferReport, error) {
	var files []string
	var report DeploymentTransferReport
	for _, value := range paths {
		local, err := f.deploymentLocalPath(value)
		if err != nil {
			report.fail(value, err)
			continue
		}
		found, walkErr := f.deploymentFiles(local, settings, server)
		if walkErr != nil {
			report.fail(value, walkErr)
			continue
		}
		files = append(files, found...)
	}
	return files, report, nil
}

func runSFTPBatch(ctx context.Context, server DeploymentServer, lines []string, emit func(GoEvent)) error {
	_, err := runSFTPBatchOutput(ctx, server, lines, emit)
	return err
}

// DeploymentSync applies the selected actions for a local deployment server.
func (f *Folder) DeploymentSync(ctx context.Context, settings DeploymentSettings, serverID string, steps []DeploymentSyncStep, emit func(GoEvent)) (DeploymentTransferReport, error) {
	if err := f.RequireTrust(); err != nil {
		return DeploymentTransferReport{}, err
	}
	server, err := f.deploymentServer(settings, serverID)
	if err != nil {
		return DeploymentTransferReport{}, err
	}
	if server.Kind == DeploymentSFTP || server.Kind == DeploymentFTP || server.Kind == DeploymentFTPS {
		var report DeploymentTransferReport
		for _, step := range steps {
			if ctx.Err() != nil {
				return report, ctx.Err()
			}
			var current DeploymentTransferReport
			var operation error
			switch step.Action {
			case DeploymentUpload:
				current, operation = f.DeployUpload(ctx, settings, serverID, []string{step.Path}, emit)
			case DeploymentDownload:
				current, operation = f.DeployDownload(ctx, settings, serverID, []string{step.Path}, emit)
			case DeploymentDeleteRemote:
				current, operation = f.DeployDeleteRemote(ctx, settings, serverID, []string{step.Path}, emit)
			case DeploymentDeleteLocal:
				local, pathErr := f.deploymentLocalPath(step.Path)
				if pathErr != nil {
					operation = pathErr
				} else {
					operation = os.Remove(local)
				}
			default:
				operation = errors.New("unsupported deployment sync action")
			}
			report.Files += current.Files
			report.Skipped += current.Skipped
			report.Errors = append(report.Errors, current.Errors...)
			if operation != nil {
				report.fail(step.Path, operation)
			}
		}
		return report, nil
	}
	if server.Kind != DeploymentLocal {
		return DeploymentTransferReport{}, errors.New("sync actions currently require a local or mounted deployment folder")
	}
	root, err := f.deploymentLocalRoot(server)
	if err != nil {
		return DeploymentTransferReport{}, err
	}
	var report DeploymentTransferReport
	for _, step := range steps {
		local, pathErr := f.deploymentLocalPath(step.Path)
		if pathErr != nil {
			report.fail(step.Path, pathErr)
			continue
		}
		remote, ok := f.deploymentRemotePath(server, local, settings)
		if !ok {
			report.Skipped++
			continue
		}
		remoteFile, pathErr := deploymentLocalRemotePath(root, remote)
		if pathErr != nil {
			report.fail(step.Path, pathErr)
			continue
		}
		var operation error
		switch step.Action {
		case DeploymentUpload:
			operation = copyDeploymentFile(local, remoteFile, settings.PreserveTimestamps)
		case DeploymentDownload:
			operation = copyDeploymentFile(remoteFile, local, false)
		case DeploymentDeleteRemote:
			if remote == filepath.ToSlash(root) {
				report.Skipped++
				continue
			}
			operation = os.RemoveAll(remoteFile)
		case DeploymentDeleteLocal:
			operation = os.Remove(local)
		default:
			operation = errors.New("unsupported deployment sync action")
		}
		if operation != nil {
			report.fail(step.Path, operation)
		} else {
			report.Files++
		}
	}
	return report, nil
}
