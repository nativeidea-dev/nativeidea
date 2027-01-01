package workbench

import (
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
	"maps"
	"os"
	"os/exec"
	pathpkg "path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/remoteserver"
	"github.com/nativeidea-dev/nativeidea/internal/toolchain"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type remoteProjectSession struct {
	server         remoteProjectService
	profile        workspace.SSHProfileCredential
	identity       string
	hostKind       string
	wslDistro      string
	wslLauncher    string
	dockerPath     string
	container      workspace.RemoteDevContainer
	cacheRoot      string
	remotePath     string
	baselines      map[string]string
	drafts         map[string]remoteDraftSnapshot
	draftConflicts map[string]bool
	ownerCancel    context.CancelFunc

	mu                sync.Mutex
	syncMu            sync.Mutex
	draftWriteMu      sync.Mutex
	tree              *projectTree
	ctx               context.Context
	cancel            context.CancelFunc
	watches           map[string]context.CancelFunc
	watchTokens       map[string]uint64
	nextWatchTok      uint64
	syncSeq           uint64
	dirSyncSeq        map[string]uint64
	dirSubtreeSyncSeq map[string]uint64
	dirPrunedSeq      map[string]uint64
	dirSnapshots      map[string]string
	trusted           bool
	trustKnown        bool
	protected         map[string]bool
	preferences       remoteDevelopmentPreferences
	ports             map[int]remotePortHandle
	closed            bool
}

type remoteProjectSaveError struct{ err error }

type remotePortHandle struct {
	forward workspace.RemotePortForward
	cancel  context.CancelFunc
}

type remotePortEntry struct {
	remotePort int
	localPort  int
}

func (e *remoteProjectSaveError) Error() string { return e.err.Error() }

func (e *remoteProjectSaveError) Unwrap() error { return e.err }

type remoteProjectCacheMetadata struct {
	Version            int    `json:"version"`
	Identity           string `json:"identity"`
	SSHConfigurationID string `json:"sshConfigurationID"`
	HostKind           string `json:"hostKind,omitempty"`
	LocalPath          string `json:"localPath,omitempty"`
	WSLDistro          string `json:"wslDistro,omitempty"`
	ProjectPath        string `json:"projectPath"`
}

type remoteProjectService interface {
	OpenProject(context.Context, string) (remoteserver.ProjectInfo, error)
	ListDirectory(context.Context, string) ([]remoteserver.DirectoryEntry, error)
	WatchDirectory(context.Context, string, func([]remoteserver.DirectoryEntry)) error
	ReadFile(context.Context, string) (remoteserver.FileContent, error)
	SetProjectTrusted(context.Context, bool) error
	WriteFile(context.Context, string, string, []byte) (remoteserver.WriteFileResult, error)
	RunGo(context.Context, workspace.GoTask, func(workspace.GoEvent)) error
	StartGoLanguageService(context.Context) (io.ReadWriteCloser, error)
	StartGoDebug(context.Context, workspace.GoTask) (workspace.RemoteDebugTarget, error)
	StopRemoteTool(context.Context, string) error
	ForwardPort(context.Context, int, int) (workspace.RemotePortForward, error)
	HostResources(context.Context) (remoteserver.HostResourceSnapshot, error)
	Close() error
}

func (s *remoteProjectSession) startGoLanguageService(ctx context.Context) (io.ReadWriteCloser, error) {
	if err := s.syncTrust(ctx); err != nil {
		return nil, err
	}
	return s.server.StartGoLanguageService(ctx)
}

func (s *remoteProjectSession) startGoDebug(ctx context.Context, task workspace.GoTask) (workspace.RemoteDebugTarget, error) {
	operationContext, cancel := s.operationContext(ctx)
	defer cancel()
	if err := s.syncTrust(operationContext); err != nil {
		return workspace.RemoteDebugTarget{}, err
	}
	s.mu.Lock()
	tree, remoteRoot := s.tree, s.remotePath
	s.mu.Unlock()
	if tree == nil {
		return workspace.RemoteDebugTarget{}, errors.New("remote project is not attached to the workbench")
	}
	prepared, err := tree.root.PrepareRemoteGoTask(task, remoteRoot)
	if err != nil {
		return workspace.RemoteDebugTarget{}, err
	}
	return s.server.StartGoDebug(operationContext, prepared)
}

func (w *workbench) connectRemoteProject() {
	w.connectRemoteProjectWithPreferences(w.remoteDevelopment.Get())
}

func (w *workbench) connectRemoteProjectWithPreferences(preferences remoteDevelopmentPreferences) {
	w.connectRemoteProjectWithPreferencesAttempt(preferences, false)
}

func (w *workbench) connectRemoteProjectWithPreferencesAttempt(preferences remoteDevelopmentPreferences, reconnect bool) {
	if w.remoteConnectCancel != nil || w.confirming || w.closing.Get() {
		return
	}
	preferences = normalizeRemoteDevelopmentPreferences(preferences, w.sshConfigurations.Get())
	var sshConfig workspace.SSHConfiguration
	var localFolder *workspace.Folder
	var containerFolder, containerCanonical, cliPath, dockerPath, wslLauncher string
	if preferences.HostKind == remoteDevelopmentDevContainer {
		var err error
		localFolder, containerFolder, containerCanonical, err = resolveDevContainerProjectFolder(preferences.ProjectPath)
		if err != nil {
			w.reportFolderError(err.Error())
			w.showSettingsPage(remoteDevelopmentSettingsPage)
			return
		}
		if err := w.projectTrust.Err(); err != nil {
			w.reportFolderError(err.Error())
			return
		}
		trusted, _ := w.projectTrust.Get().Decision(containerCanonical)
		if !trusted {
			w.trustPromptFor(containerCanonical, func() {
				w.connectRemoteProjectWithPreferencesAttempt(preferences, reconnect)
			})
			return
		}
		devRes := w.toolchainManager().Resolve(toolchain.DevContainerSpec(), toolchain.ResolveOptions{ProjectRoot: containerCanonical})
		if !devRes.Found {
			w.reportFolderError(locales.For(w.cx).RemoteDevContainerCLIUnavailable())
			w.showSettingsPage(remoteDevelopmentSettingsPage)
			return
		}
		cliPath = devRes.Path
		dockerPath, err = exec.LookPath("docker")
		if err != nil {
			w.reportFolderError(locales.For(w.cx).RemoteDevContainerDockerUnavailable())
			w.showSettingsPage(remoteDevelopmentSettingsPage)
			return
		}
		preferences.ProjectPath = containerFolder
	} else if preferences.HostKind == remoteDevelopmentWSL {
		var err error
		if err := workspace.ValidateWSLDistroName(preferences.WSLDistro); err != nil {
			w.reportFolderError(err.Error())
			w.showSettingsPage(remoteDevelopmentSettingsPage)
			return
		}
		wslLauncher, err = exec.LookPath("wsl.exe")
		if err != nil {
			w.reportFolderError(locales.For(w.cx).SettingsRemoteWSLUnavailable())
			w.showSettingsPage(remoteDevelopmentSettingsPage)
			return
		}
	} else {
		var err error
		sshConfig, err = w.remoteDevelopmentSSHConfig(preferences)
		if err != nil {
			w.reportFolderError(err.Error())
			w.showSettingsPage(remoteDevelopmentSettingsPage)
			return
		}
	}
	w.projectRequest++
	request := w.projectRequest
	type localDraftState struct {
		protected map[string]bool
		baselines map[string]string
		drafts    map[string]remoteDraftSnapshot
	}
	previousRemote := make(map[string]localDraftState)
	for _, window := range *w.workbenches {
		if tree := window.project.Get(); tree != nil && tree.remote != nil {
			protected := tree.remoteProtectedDocuments()
			tree.remote.mu.Lock()
			state := previousRemote[tree.remote.identity]
			if state.protected == nil {
				state.protected = make(map[string]bool)
				state.baselines = make(map[string]string)
				state.drafts = make(map[string]remoteDraftSnapshot)
			}
			maps.Copy(state.protected, protected)
			maps.Copy(state.baselines, tree.remote.baselines)
			for _, tab := range window.allTabs() {
				if tab.disk == nil || !tab.dirty.Get() || !filepath.IsLocal(tab.disk.Path) || tab.disk.Kind != workspace.TextFile {
					continue
				}
				name := filepath.ToSlash(filepath.Clean(tab.disk.Path))
				state.protected[name] = true
				baseline := tree.remote.baselines[name]
				state.drafts[name] = remoteDraftSnapshot{Path: name, Text: tab.text, Baseline: baseline,
					Encoding: tab.encoding, Endings: tab.endings.Get(), HasBOM: tab.hasBOM, NativeToASCII: tab.nativeToASCII}
			}
			previousRemote[tree.remote.identity] = state
			tree.remote.mu.Unlock()
		}
	}
	ctx, cancel := context.WithCancel(w.cx.Context())
	w.remoteConnectCancel = cancel
	w.openingRecentProject.Set("remote:" + preferences.ProjectPath)
	w.clearFolderError()
	secrets := w.cx.Secrets()
	go func() {
		var profile workspace.SSHProfileCredential
		var server remoteProjectService
		var project remoteserver.ProjectInfo
		var identity, trustPath string
		var wslSession *workspace.WSLRemoteSession
		var containerSession *workspace.RemoteDevContainerSession
		if preferences.HostKind == remoteDevelopmentDevContainer {
			if _, err := localFolder.CanonicalPath(); err != nil {
				cancel()
				w.finishRemoteProjectConnect(request, err, preferences, reconnect)
				return
			}
			container, err := workspace.ConnectRemoteDevContainer(ctx, cliPath, dockerPath, containerFolder, "")
			if err != nil {
				cancel()
				w.finishRemoteProjectConnect(request, err, preferences, reconnect)
				return
			}
			server = container
			project, err = server.OpenProject(ctx, container.ProjectPath())
			if err != nil {
				_ = server.Close()
				cancel()
				w.finishRemoteProjectConnect(request, err, preferences, reconnect)
				return
			}
			if err := server.SetProjectTrusted(ctx, true); err != nil {
				_ = server.Close()
				cancel()
				w.finishRemoteProjectConnect(request, err, preferences, reconnect)
				return
			}
			identity = remoteDevContainerIdentity(containerCanonical, "")
			trustPath = containerCanonical
			containerSession = container
		} else if preferences.HostKind == remoteDevelopmentWSL {
			wsl, err := workspace.ConnectRemoteWSL(ctx, wslLauncher, preferences.WSLDistro)
			if err != nil {
				cancel()
				w.finishRemoteProjectConnect(request, err, preferences, reconnect)
				return
			}
			wslSession = wsl
			server = wsl
			project, err = server.OpenProject(ctx, preferences.ProjectPath)
			if err != nil {
				_ = server.Close()
				cancel()
				w.finishRemoteProjectConnect(request, err, preferences, reconnect)
				return
			}
			identity = remoteWSLIdentity(preferences.WSLDistro, project.Path)
			trustPath = identity
		} else {
			var err error
			profile, err = resolveSSHProfileCredential(secrets, sshConfig)
			if err != nil {
				cancel()
				w.finishRemoteProjectConnect(request, err, preferences, reconnect)
				return
			}
			remoteServer, err := workspace.ConnectRemoteGoServer(ctx, profile)
			if err != nil {
				cancel()
				w.finishRemoteProjectConnect(request, err, preferences, reconnect)
				return
			}
			server = remoteServer
			project, err = server.OpenProject(ctx, preferences.ProjectPath)
			if err != nil {
				_ = server.Close()
				cancel()
				w.finishRemoteProjectConnect(request, err, preferences, reconnect)
				return
			}
			identity = remoteProjectIdentity(profile.Configuration, project.Path)
			trustPath = identity
		}
		cacheRoot := remoteProjectCachePath(w.cx.DataDir(), identity)
		previous := previousRemote[identity]
		drafts, draftErr := readRemoteDraftSnapshots(cacheRoot)
		if draftErr != nil {
			_ = server.Close()
			cancel()
			w.finishRemoteProjectConnect(request, draftErr, preferences, reconnect)
			return
		}
		if previous.protected == nil {
			previous.protected = make(map[string]bool)
		}
		for path, draft := range previous.drafts {
			if err := writeRemoteDraftSnapshot(cacheRoot, draft); err != nil {
				_ = server.Close()
				cancel()
				w.finishRemoteProjectConnect(request, err, preferences, reconnect)
				return
			}
			drafts[path] = draft
		}
		for path := range drafts {
			previous.protected[path] = true
		}
		session := &remoteProjectSession{server: server, profile: profile, identity: identity, hostKind: preferences.HostKind,
			ownerCancel: cancel, remotePath: project.Path, cacheRoot: cacheRoot,
			baselines: maps.Clone(previous.baselines), drafts: drafts, draftConflicts: make(map[string]bool),
			watches: make(map[string]context.CancelFunc), protected: maps.Clone(previous.protected),
			preferences: preferences, ports: make(map[int]remotePortHandle)}
		if wslSession != nil {
			session.wslDistro, session.wslLauncher = preferences.WSLDistro, wslLauncher
		}
		if containerSession != nil {
			session.dockerPath, session.container = dockerPath, containerSession.ContainerInfo()
		}
		if session.baselines == nil {
			session.baselines = make(map[string]string)
		}
		if session.protected == nil {
			session.protected = make(map[string]bool)
		}
		if err := session.materialize(ctx, session.protected); err != nil {
			session.close()
			w.finishRemoteProjectConnect(request, err, preferences, reconnect)
			return
		}
		metadata := remoteProjectCacheMetadata{Version: 1, Identity: identity,
			SSHConfigurationID: preferences.SSHConfigurationID, ProjectPath: project.Path}
		if preferences.HostKind == remoteDevelopmentDevContainer {
			metadata = remoteProjectCacheMetadata{Version: 2, Identity: identity, HostKind: remoteDevelopmentDevContainer,
				LocalPath: containerFolder, ProjectPath: project.Path}
		} else if preferences.HostKind == remoteDevelopmentWSL {
			metadata = remoteProjectCacheMetadata{Version: 3, Identity: identity, HostKind: remoteDevelopmentWSL,
				WSLDistro: preferences.WSLDistro, ProjectPath: project.Path}
		}
		if err := writeRemoteProjectCacheMetadata(cacheRoot, metadata); err != nil {
			session.close()
			w.finishRemoteProjectConnect(request, err, preferences, reconnect)
			return
		}
		root, err := workspace.OpenFolder(cacheRoot)
		if err != nil {
			session.close()
			w.finishRemoteProjectConnect(request, err, preferences, reconnect)
			return
		}
		w.cx.Post(func() {
			if request != w.projectRequest || w.closing.Get() {
				w.remoteConnectCancel = nil
				w.clearProjectOpening()
				session.close()
				return
			}
			w.remoteConnectCancel = nil
			w.clearProjectOpening()
			for _, window := range *w.workbenches {
				for _, tab := range window.projectTabs.Get() {
					if tree := tab.tree; tree != nil && tree.remote != nil && tree.remote.identity == identity {
						previousSession := tree.remote
						session.attach(tree)
						previousSession.close()
						if window.project.Get() != tree {
							window.switchProjectTab(tab)
						}
						window.cx.CurrentWindow().Focus()
						w.cx.Post(func() {
							if window.project.Get() == tree {
								window.syncProject(tree)
							}
						})
						return
					}
				}
			}
			if w.projectTrust.Err() != nil {
				session.close()
				w.reportFolderError(w.projectTrust.Err().Error())
				return
			}
			canonical := trustPath
			afterOpen := func(_ *workbench, tree *projectTree) { session.attach(tree) }
			open := func() { w.readProjectSession(request, root, canonical, afterOpen) }
			openNewTab := func() { w.readProjectSessionWithMode(request, root, canonical, afterOpen, true) }
			openNewWindow := func() {
				session.close()
				w.openProjectInWindow(root.Path, nil)
			}
			if _, decided := w.projectTrust.Get().Decision(canonical); decided {
				if w.project.Get() != nil || w.lightEdit.Get() {
					var tabHandler func()
					if w.project.Get() != nil {
						tabHandler = openNewTab
					}
					w.routeProjectOpenWithTab(root.Path, open, openNewWindow, tabHandler, session.close)
				} else {
					open()
				}
				return
			}
			openRemote := func() {
				if w.project.Get() != nil || w.lightEdit.Get() {
					var tabHandler func()
					if w.project.Get() != nil {
						tabHandler = openNewTab
					}
					w.routeProjectOpenWithTab(root.Path, open, openNewWindow, tabHandler, session.close)
				} else {
					open()
				}
			}
			w.trustPromptForRemote(canonical, openRemote, func() {
				session.close()
				w.remoteConnectCancel = nil
			})
		})
	}()
}

func shellQuoteRemotePath(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

func remoteTerminalStartLine(directory string) string {
	return "cd " + shellQuoteRemotePath(directory)
}

func (s *remoteProjectSession) terminalCommand(relativeDirectory string) ([]string, string, bool) {
	remoteDirectory := s.remotePath
	if relativeDirectory != "" {
		if filepath.IsAbs(relativeDirectory) || !filepath.IsLocal(relativeDirectory) {
			return nil, "", false
		}
		remoteDirectory = pathpkg.Join(remoteDirectory, filepath.ToSlash(filepath.Clean(relativeDirectory)))
	}
	switch s.hostKind {
	case remoteDevelopmentWSL:
		return []string{s.wslLauncher, "-d", s.wslDistro, "--cd", remoteDirectory}, "WSL: " + s.wslDistro, true
	case remoteDevelopmentDevContainer:
		return []string{s.dockerPath, "exec", "-it", "-u", s.container.User, "-w", remoteDirectory,
			s.container.ContainerID, "/bin/sh", "-l"}, "Dev Container", true
	default:
		return nil, "", false
	}
}

func (w *workbench) cancelRemoteProjectConnect() {
	if w.remoteConnectCancel != nil {
		w.remoteConnectCancel()
		w.remoteConnectCancel = nil
	}
}

func (w *workbench) remoteDevelopmentSSHConfig(preferences remoteDevelopmentPreferences) (workspace.SSHConfiguration, error) {
	tr := locales.For(w.cx)
	if preferences.SSHConfigurationID == "" {
		return workspace.SSHConfiguration{}, errors.New(tr.SettingsRemoteNoSSHConfigurations())
	}
	for _, configuration := range workspace.NormalizeSSHConfigurations(w.sshConfigurations.Get()) {
		if configuration.ID == preferences.SSHConfigurationID {
			return configuration, nil
		}
	}
	return workspace.SSHConfiguration{}, fmt.Errorf("SSH profile %q is no longer configured", preferences.SSHConfigurationID)
}

func resolveSSHProfileCredential(secrets core.Secrets, configuration workspace.SSHConfiguration) (workspace.SSHProfileCredential, error) {
	secret := ""
	if configuration.Auth != workspace.SSHAuthenticationOpenSSH {
		stored, found, err := secrets.Get(sshSecretAccount(configuration.ID, configuration.Auth))
		if err != nil {
			return workspace.SSHProfileCredential{}, err
		}
		if !found {
			return workspace.SSHProfileCredential{}, fmt.Errorf("SSH profile %q has no saved credential", sshConfigurationName(configuration))
		}
		secret = stored
	}
	return workspace.SSHProfileCredential{Configuration: configuration, Secret: secret}, nil
}

func (w *workbench) finishRemoteProjectConnect(request uint64, err error, preferences remoteDevelopmentPreferences, reconnect bool) {
	w.cx.Post(func() {
		if request != w.projectRequest || w.closing.Get() {
			return
		}
		w.remoteConnectCancel = nil
		w.clearProjectOpening()
		if err != nil {
			w.reportFolderError(locales.OpenFailed(w.cx, w.reason(err)))
			if reconnect && preferences.ReconnectOnDisconnect {
				w.cx.AfterFunc(5*time.Second, func() {
					if !w.closing.Get() && w.remoteConnectCancel == nil {
						w.connectRemoteProjectWithPreferencesAttempt(preferences, true)
					}
				})
			}
		}
	})
}

func (w *workbench) openRemoteProjectCache(path, metadataPath string) {
	if w.confirming || w.closing.Get() {
		return
	}
	w.cancelRemoteProjectConnect()
	w.projectRequest++
	request := w.projectRequest
	w.openingStartupProject.Set(path)
	go func() {
		metadata, err := readRemoteProjectCacheMetadata(metadataPath)
		w.cx.Post(func() {
			if request != w.projectRequest || w.closing.Get() {
				return
			}
			w.clearProjectOpening()
			if err != nil || remoteProjectCachePath(w.cx.DataDir(), metadata.Identity) != filepath.Clean(path) {
				w.loadProject(path, false, nil, true)
				return
			}
			preferences := w.remoteDevelopment.Get()
			if metadata.HostKind == remoteDevelopmentDevContainer {
				preferences.HostKind = remoteDevelopmentDevContainer
				preferences.ProjectPath = metadata.LocalPath
			} else if metadata.HostKind == remoteDevelopmentWSL {
				preferences.HostKind = remoteDevelopmentWSL
				preferences.WSLDistro = metadata.WSLDistro
				preferences.ProjectPath = metadata.ProjectPath
			} else {
				preferences.HostKind = remoteDevelopmentSSH
				preferences.SSHConfigurationID = metadata.SSHConfigurationID
				preferences.ProjectPath = metadata.ProjectPath
			}
			w.connectRemoteProjectWithPreferences(preferences)
		})
	}()
}

func remoteProjectCacheMetadataPath(dataDirectory, projectPath string) (string, bool) {
	root := filepath.Join(dataDirectory, "remote-workspaces")
	relative, err := filepath.Rel(root, filepath.Clean(projectPath))
	if err != nil || !filepath.IsLocal(relative) || len(relative) != 64 {
		return "", false
	}
	if _, err := hex.DecodeString(relative); err != nil {
		return "", false
	}
	return filepath.Clean(projectPath) + ".json", true
}

func writeRemoteProjectCacheMetadata(cacheRoot string, metadata remoteProjectCacheMetadata) error {
	path := cacheRoot + ".json"
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(metadata)
	if err != nil {
		return err
	}
	identifier := make([]byte, 8)
	if _, err := rand.Read(identifier); err != nil {
		return err
	}
	temporary := path + "." + hex.EncodeToString(identifier) + ".tmp"
	file, err := os.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	removeTemporary := true
	defer func() {
		if removeTemporary {
			_ = os.Remove(temporary)
		}
	}()
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := os.Rename(temporary, path); err != nil {
		return err
	}
	removeTemporary = false
	return nil
}

func readRemoteProjectCacheMetadata(path string) (remoteProjectCacheMetadata, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return remoteProjectCacheMetadata{}, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || info.Size() > 16<<10 {
		return remoteProjectCacheMetadata{}, errors.New("remote project metadata is not a regular bounded file")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return remoteProjectCacheMetadata{}, err
	}
	var metadata remoteProjectCacheMetadata
	if err := json.Unmarshal(data, &metadata); err != nil {
		return remoteProjectCacheMetadata{}, err
	}
	switch metadata.Version {
	case 1:
		if metadata.Identity == "" || metadata.SSHConfigurationID == "" || metadata.ProjectPath == "" {
			return remoteProjectCacheMetadata{}, errors.New("remote project metadata is incomplete")
		}
	case 2:
		if metadata.Identity == "" || metadata.HostKind != remoteDevelopmentDevContainer || !filepath.IsAbs(metadata.LocalPath) ||
			strings.ContainsAny(metadata.LocalPath, "\x00\r\n") || metadata.ProjectPath == "" {
			return remoteProjectCacheMetadata{}, errors.New("remote project metadata is incomplete")
		}
	case 3:
		if metadata.Identity == "" || metadata.HostKind != remoteDevelopmentWSL ||
			workspace.ValidateWSLDistroName(metadata.WSLDistro) != nil || metadata.ProjectPath == "" {
			return remoteProjectCacheMetadata{}, errors.New("remote project metadata is incomplete")
		}
	default:
		return remoteProjectCacheMetadata{}, errors.New("remote project metadata version is unsupported")
	}
	return metadata, nil
}

func remoteProjectIdentity(configuration workspace.SSHConfiguration, projectPath string) string {
	endpoint := fmt.Sprintf("%s\x00%s\x00%d\x00%s\x00%s", configuration.Host, configuration.User,
		configuration.Port, configuration.Auth, configuration.KeyFile)
	digest := sha256.Sum256([]byte(endpoint))
	return "remote://" + configuration.ID + "/" + hex.EncodeToString(digest[:]) + "/" + projectPath
}

func remoteWSLIdentity(distro, projectPath string) string {
	return "wsl://" + distro + "/" + filepath.ToSlash(filepath.Clean(projectPath))
}

func remoteProjectCachePath(dataDirectory, identity string) string {
	digest := sha256.Sum256([]byte(identity))
	return filepath.Join(dataDirectory, "remote-workspaces", hex.EncodeToString(digest[:]))
}

func (s *remoteProjectSession) materialize(ctx context.Context, protected map[string]bool) error {
	if err := os.MkdirAll(s.cacheRoot, 0o700); err != nil {
		return err
	}
	return s.loadDirectory(ctx, ".", protected)
}

var errStaleRemoteParentSync = errors.New("stale remote parent directory sync superseded by newer descendant")

func normalizeRemoteDirPath(directory string) string {
	cleaned := pathpkg.Clean(filepath.ToSlash(strings.TrimSpace(directory)))
	if cleaned == "" || cleaned == "/" {
		return "."
	}
	return cleaned
}

func (s *remoteProjectSession) nextSyncSeq() uint64 {
	s.mu.Lock()
	s.syncSeq++
	seq := s.syncSeq
	s.mu.Unlock()
	return seq
}

func (s *remoteProjectSession) recordSubtreeSyncLocked(dirKey string, seq uint64) {
	if seq == 0 {
		return
	}
	if s.dirSubtreeSyncSeq == nil {
		s.dirSubtreeSyncSeq = make(map[string]uint64)
	}
	for cur := dirKey; ; {
		if seq > s.dirSubtreeSyncSeq[cur] {
			s.dirSubtreeSyncSeq[cur] = seq
		}
		if cur == "." {
			break
		}
		slash := strings.LastIndexByte(cur, '/')
		if slash <= 0 {
			cur = "."
		} else {
			cur = cur[:slash]
		}
	}
}

func (s *remoteProjectSession) hasNewerDescendantSyncLocked(dirKey string, seq uint64) bool {
	if seq == 0 || len(s.dirSubtreeSyncSeq) == 0 {
		return false
	}
	return s.dirSubtreeSyncSeq[dirKey] > seq
}

func (s *remoteProjectSession) scheduleParentRefresh(dirKey string) {
	s.mu.Lock()
	tree := s.tree
	closed := s.closed
	s.mu.Unlock()
	if closed || tree == nil || tree.w == nil || tree.w.disposedAtomic.Load() || tree.w.cx.Disposed() || tree.ctx.Err() != nil {
		return
	}
	target := filepath.FromSlash(dirKey)
	tree.w.cx.Post(func() {
		if tree.w.disposed || tree.w.cx.Disposed() || tree.ctx.Err() != nil || tree.w.project.Get() != tree || tree.remote != s {
			return
		}
		tree.readDirsBatch([]string{target})
	})
}

func (s *remoteProjectSession) isStaleSyncSeqLocked(dirKey string, seq uint64) bool {
	if seq == 0 {
		return false
	}
	if last := s.dirSyncSeq[dirKey]; last > 0 && seq <= last {
		return true
	}
	if len(s.dirPrunedSeq) == 0 || dirKey == "." || dirKey == "" {
		return false
	}
	for cur := dirKey; cur != "" && cur != "."; {
		if pruned := s.dirPrunedSeq[cur]; pruned > 0 && seq <= pruned {
			return true
		}
		slash := strings.LastIndexByte(cur, '/')
		if slash <= 0 {
			break
		}
		cur = cur[:slash]
	}
	return false
}

func (s *remoteProjectSession) recordDirPrunedLocked(dirKey string, seq uint64) {
	if dirKey == "" || dirKey == "." {
		return
	}
	if s.dirPrunedSeq == nil {
		s.dirPrunedSeq = make(map[string]uint64)
	}
	if seq > 0 {
		for existingPath, existingSeq := range s.dirPrunedSeq {
			if existingSeq <= seq && pathEqualsOrDescendant(existingPath, dirKey) {
				delete(s.dirPrunedSeq, existingPath)
			}
		}
		if seq > s.dirPrunedSeq[dirKey] {
			s.dirPrunedSeq[dirKey] = seq
		}
	}
	for snapPath := range s.dirSnapshots {
		if pathEqualsOrDescendant(snapPath, dirKey) {
			delete(s.dirSnapshots, snapPath)
		}
	}
}

func (s *remoteProjectSession) matchesSyncedSnapshot(dirKey, snapshotHash string) bool {
	if snapshotHash == "" {
		return false
	}
	s.syncMu.Lock()
	matched := s.dirSnapshots[dirKey] == snapshotHash
	s.syncMu.Unlock()
	return matched
}

func (s *remoteProjectSession) loadDirectory(ctx context.Context, directory string, protected map[string]bool) error {
	return s.loadDirectoryWithSeq(ctx, directory, protected, s.nextSyncSeq())
}

func (s *remoteProjectSession) loadDirectoryWithSeq(ctx context.Context, directory string, protected map[string]bool, seq uint64) error {
	if seq == 0 {
		seq = s.nextSyncSeq()
	}
	dirKey := normalizeRemoteDirPath(directory)
	s.syncMu.Lock()
	stale := s.isStaleSyncSeqLocked(dirKey, seq)
	s.syncMu.Unlock()
	if stale {
		return nil
	}
	entries, err := s.server.ListDirectory(ctx, dirKey)
	if err != nil {
		if dirKey != "." && errors.Is(err, fs.ErrNotExist) {
			s.syncMu.Lock()
			newerDescendant := s.hasNewerDescendantSyncLocked(dirKey, seq)
			stale := s.isStaleSyncSeqLocked(dirKey, seq)
			if !stale && !newerDescendant {
				s.recordDirPrunedLocked(dirKey, seq)
				s.cancelWatchesUnder(dirKey)
			}
			s.syncMu.Unlock()
			if newerDescendant {
				s.scheduleParentRefresh(dirKey)
				return errStaleRemoteParentSync
			}
		}
		return err
	}
	_, err = s.syncDirectoryWithSeq(ctx, dirKey, entries, protected, seq, false)
	return err
}

func remoteCacheRelative(name string) (string, error) {
	if name == "" || name == "." || filepath.IsAbs(name) || filepath.VolumeName(name) != "" {
		return "", fs.ErrInvalid
	}
	path := filepath.Clean(filepath.FromSlash(name))
	if !filepath.IsLocal(path) || path == "." {
		return "", fs.ErrInvalid
	}
	return path, nil
}

func writeRemoteCacheFile(root *os.Root, name string, data []byte) error {
	directory := filepath.Dir(name)
	if directory != "." {
		if err := root.MkdirAll(directory, 0o700); err != nil {
			return err
		}
	}
	identifier := make([]byte, 8)
	if _, err := rand.Read(identifier); err != nil {
		return err
	}
	temporary := filepath.Join(directory, ".nativeidea-remote-"+hex.EncodeToString(identifier)+".tmp")
	file, err := root.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	removeTemporary := true
	defer func() {
		if removeTemporary {
			_ = root.Remove(temporary)
		}
	}()
	if _, err := io.Copy(file, bytes.NewReader(data)); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := root.Rename(temporary, name); err != nil {
		return err
	}
	removeTemporary = false
	return nil
}

func (s *remoteProjectSession) attach(tree *projectTree) {
	if tree == nil || tree.ctx.Err() != nil {
		s.close()
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.tree = tree
	s.trusted, s.trustKnown = tree.trusted.Get(), true
	s.ctx, s.cancel = context.WithCancel(tree.ctx)
	tree.remote = s
	s.mu.Unlock()
	s.restoreDrafts(tree)
	tree.remoteProtectedDocuments()
	s.watchDrafts(tree)
	s.startWatch(tree, ".")
}

func (s *remoteProjectSession) startWatch(tree *projectTree, directory string) {
	dirKey := normalizeRemoteDirPath(directory)
	s.mu.Lock()
	if s.closed || s.ctx == nil || s.watches[dirKey] != nil {
		s.mu.Unlock()
		return
	}
	if s.watches == nil {
		s.watches = make(map[string]context.CancelFunc)
	}
	if s.watchTokens == nil {
		s.watchTokens = make(map[string]uint64)
	}
	ctx, cancel := context.WithCancel(s.ctx)
	s.nextWatchTok++
	token := s.nextWatchTok
	s.watches[dirKey] = cancel
	s.watchTokens[dirKey] = token
	s.mu.Unlock()
	go func() {
		defer func() {
			s.mu.Lock()
			if s.watchTokens[dirKey] == token {
				delete(s.watches, dirKey)
				delete(s.watchTokens, dirKey)
			}
			s.mu.Unlock()
		}()
		err := s.server.WatchDirectory(ctx, dirKey, func(entries []remoteserver.DirectoryEntry) {
			watchSeq := s.nextSyncSeq()
			incomingHash := remoteserver.DirectorySnapshotHash(entries)
			if s.matchesSyncedSnapshot(dirKey, incomingHash) {
				return
			}
			tree.w.cx.Post(func() {
				if tree.w.project.Get() != tree || tree.ctx.Err() != nil {
					return
				}
				protected := tree.remoteProtectedDocuments()
				go func() {
					applied, err := s.syncDirectoryWithSeq(ctx, dirKey, entries, protected, watchSeq, true)
					if err != nil {
						s.reportWatchError(tree, err)
						return
					}
					if !applied {
						return
					}
					tree.w.cx.Post(func() {
						if tree.w.project.Get() == tree && tree.ctx.Err() == nil {
							tree.w.syncProject(tree)
						}
					})
				}()
			})
		})
		if err != nil && ctx.Err() == nil {
			if dirKey != "." && errors.Is(err, fs.ErrNotExist) {
				return
			}
			s.reportWatchError(tree, err)
		}
	}()
}

func (s *remoteProjectSession) syncDirectory(ctx context.Context, directory string, entries []remoteserver.DirectoryEntry, protected map[string]bool) error {
	_, err := s.syncDirectoryWithSeq(ctx, directory, entries, protected, s.nextSyncSeq(), false)
	return err
}

func (s *remoteProjectSession) syncDirectoryWithSeq(ctx context.Context, directory string, entries []remoteserver.DirectoryEntry, protected map[string]bool, seq uint64, skipIfSnapshotUnchanged bool) (bool, error) {
	dirKey := normalizeRemoteDirPath(directory)
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	if err := ctx.Err(); err != nil {
		return false, err
	}
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return false, nil
	}
	if s.isStaleSyncSeqLocked(dirKey, seq) {
		return false, nil
	}
	snapshotHash := remoteserver.DirectorySnapshotHash(entries)
	if skipIfSnapshotUnchanged && s.dirSnapshots[dirKey] == snapshotHash {
		return false, nil
	}
	root, err := os.OpenRoot(s.cacheRoot)
	if err != nil {
		return false, err
	}
	defer root.Close()
	directoryPath := "."
	if dirKey != "." {
		directoryPath, err = remoteCacheRelative(dirKey)
		if err != nil {
			return false, err
		}
		if err := root.MkdirAll(directoryPath, 0o700); err != nil {
			return false, err
		}
	}
	remoteNames := make(map[string]bool, len(entries))
	remoteFiles := make(map[string]bool, len(entries))
	remoteDirectories := make(map[string]bool, len(entries))
	survivingEntries := make([]remoteserver.DirectoryEntry, 0, len(entries))
	fileVanished := false
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		remoteNames[entry.Name] = true
		relative, err := remoteCacheRelative(entry.Path)
		if err != nil {
			return false, err
		}
		if entry.IsDir {
			remoteDirectories[entry.Name] = true
			if err := root.MkdirAll(relative, 0o700); err != nil {
				return false, err
			}
			survivingEntries = append(survivingEntries, entry)
			continue
		}
		remoteFiles[entry.Path] = true
		if protected[entry.Path] {
			s.mu.Lock()
			draft, recovered := s.drafts[entry.Path]
			baseline := s.baselines[entry.Path]
			if baseline == "" && recovered {
				baseline = draft.Baseline
			}
			s.mu.Unlock()
			content, err := s.server.ReadFile(ctx, entry.Path)
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return false, err
			}
			changed := errors.Is(err, fs.ErrNotExist) && baseline != ""
			if err == nil {
				changed = baseline == "" || content.SHA256 != baseline
			}
			s.mu.Lock()
			if s.draftConflicts == nil {
				s.draftConflicts = make(map[string]bool)
			}
			if changed {
				s.draftConflicts[entry.Path] = true
			} else {
				delete(s.draftConflicts, entry.Path)
			}
			if s.baselines[entry.Path] == "" && recovered {
				s.baselines[entry.Path] = draft.Baseline
			}
			s.mu.Unlock()
			survivingEntries = append(survivingEntries, entry)
			continue
		}
		content, err := s.server.ReadFile(ctx, entry.Path)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				// A single regular file vanished between ListDirectory and ReadFile:
				// remove only that file from cache/baselines instead of failing the
				// whole directory sync with fs.ErrNotExist.
				delete(remoteNames, entry.Name)
				delete(remoteFiles, entry.Path)
				fileVanished = true
				continue
			}
			return false, err
		}
		if err := writeRemoteCacheFile(root, relative, content.Data); err != nil {
			return false, err
		}
		s.mu.Lock()
		s.baselines[entry.Path] = content.SHA256
		s.mu.Unlock()
		survivingEntries = append(survivingEntries, entry)
	}
	localEntries, err := fs.ReadDir(root.FS(), filepath.ToSlash(directoryPath))
	if err != nil {
		return false, err
	}
	skippedNewerChild := false
	var skippedDirs map[string]bool
	for _, entry := range localEntries {
		if !remoteNames[entry.Name()] {
			entryPath := pathpkg.Join(dirKey, entry.Name())
			if protected[entryPath] || entry.IsDir() && hasProtectedDescendant(protected, entryPath) {
				continue
			}
			if entry.IsDir() && s.hasNewerDescendantSyncLocked(entryPath, seq) {
				skippedNewerChild = true
				if skippedDirs == nil {
					skippedDirs = make(map[string]bool)
				}
				skippedDirs[entry.Name()] = true
				continue
			}
			if entry.IsDir() {
				s.recordDirPrunedLocked(entryPath, seq)
				s.cancelWatchesUnder(entryPath)
			}
			if err := root.RemoveAll(filepath.Join(directoryPath, entry.Name())); err != nil {
				return false, err
			}
		}
	}
	prefix := ""
	if dirKey != "." {
		prefix = strings.TrimSuffix(dirKey, "/") + "/"
	}
	s.mu.Lock()
	for remotePath := range s.baselines {
		if !strings.HasPrefix(remotePath, prefix) {
			continue
		}
		remainder := strings.TrimPrefix(remotePath, prefix)
		if strings.Contains(remainder, "/") {
			firstDirectory := strings.SplitN(remainder, "/", 2)[0]
			if !remoteDirectories[firstDirectory] && !skippedDirs[firstDirectory] && !protected[remotePath] {
				delete(s.baselines, remotePath)
			}
		} else if !remoteFiles[remotePath] && !protected[remotePath] {
			delete(s.baselines, remotePath)
		}
	}
	s.mu.Unlock()
	if s.dirSyncSeq == nil {
		s.dirSyncSeq = make(map[string]uint64)
	}
	if s.dirSnapshots == nil {
		s.dirSnapshots = make(map[string]string)
	}
	if seq > s.dirSyncSeq[dirKey] {
		s.dirSyncSeq[dirKey] = seq
	}
	s.recordSubtreeSyncLocked(dirKey, seq)
	if skippedNewerChild {
		s.scheduleParentRefresh(dirKey)
	} else {
		effectiveHash := snapshotHash
		if fileVanished {
			effectiveHash = remoteserver.DirectorySnapshotHash(survivingEntries)
		}
		s.dirSnapshots[dirKey] = effectiveHash
	}
	return true, nil
}

func hasProtectedDescendant(protected map[string]bool, directory string) bool {
	prefix := strings.TrimSuffix(directory, "/") + "/"
	for path, keep := range protected {
		if keep && strings.HasPrefix(path, prefix) {
			return true
		}
	}
	return false
}

func (s *remoteProjectSession) reportWatchError(tree *projectTree, err error) {
	tree.w.cx.Post(func() {
		if tree.w.project.Get() != tree || tree.ctx.Err() != nil || tree.remote != s {
			return
		}
		tree.w.reportFolderError(locales.OpenFailed(tree.w.cx, tree.w.reason(err)))
		if s.preferences.ReconnectOnDisconnect {
			tree.w.cx.AfterFunc(5*time.Second, func() {
				if tree.w.project.Get() == tree && tree.remote == s && tree.ctx.Err() == nil && tree.w.remoteConnectCancel == nil {
					tree.w.connectRemoteProjectWithPreferencesAttempt(s.preferences, true)
				}
			})
		}
	})
}

func (s *remoteProjectSession) saveDocument(ctx context.Context, document *workspace.Document, text string) (*workspace.Document, error) {
	operationContext, cancel := s.operationContext(ctx)
	defer cancel()
	ctx = operationContext
	if err := s.syncTrust(ctx); err != nil {
		return nil, &remoteProjectSaveError{err: err}
	}
	remotePath := filepath.ToSlash(filepath.Clean(document.Path))
	s.mu.Lock()
	baseline := s.baselines[remotePath]
	s.mu.Unlock()
	if baseline == "" {
		return nil, &remoteProjectSaveError{err: fmt.Errorf("remote baseline is unavailable for %s", document.Path)}
	}
	data, err := document.EncodedBytes(text)
	if err != nil {
		return document, &remoteProjectSaveError{err: err}
	}
	result, err := s.server.WriteFile(ctx, remotePath, baseline, data)
	if err != nil {
		s.mu.Lock()
		if s.protected == nil {
			s.protected = make(map[string]bool)
		}
		s.protected[remotePath] = true
		s.mu.Unlock()
		return document, &remoteProjectSaveError{err: err}
	}
	s.mu.Lock()
	s.baselines[remotePath] = result.SHA256
	delete(s.protected, remotePath)
	delete(s.draftConflicts, remotePath)
	s.mu.Unlock()
	s.draftWriteMu.Lock()
	removeErr := removeRemoteDraftSnapshot(s.cacheRoot, remotePath)
	var savedDraft remoteDraftSnapshot
	if removeErr != nil {
		savedDraft = remoteDraftSnapshot{Path: remotePath, Text: text, Baseline: result.SHA256,
			Encoding: document.Encoding, Endings: document.LineEndings, HasBOM: document.HasBOM,
			NativeToASCII: document.NativeToASCII}
		removeErr = writeRemoteDraftSnapshot(s.cacheRoot, savedDraft)
	}
	s.draftWriteMu.Unlock()
	s.mu.Lock()
	if removeErr == nil {
		delete(s.drafts, remotePath)
		delete(s.protected, remotePath)
	} else if savedDraft.Path != "" {
		if s.drafts == nil {
			s.drafts = make(map[string]remoteDraftSnapshot)
		}
		s.drafts[remotePath] = savedDraft
	}
	s.mu.Unlock()
	return document, nil
}

func (s *remoteProjectSession) runGo(ctx context.Context, task workspace.GoTask, emit func(workspace.GoEvent)) error {
	operationContext, cancel := s.operationContext(ctx)
	defer cancel()
	ctx = operationContext
	if err := s.syncTrust(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	tree, remoteRoot := s.tree, s.remotePath
	s.mu.Unlock()
	if tree == nil {
		return errors.New("remote project is not attached to the workbench")
	}
	prepared, err := tree.root.PrepareRemoteGoTask(task, remoteRoot)
	if err != nil {
		return err
	}
	return s.server.RunGo(ctx, prepared, emit)
}

func (s *remoteProjectSession) forwardPort(ctx context.Context, remotePort int) (workspace.RemotePortForward, error) {
	operationContext, cancel := s.operationContext(ctx)
	if err := s.syncTrust(operationContext); err != nil {
		cancel()
		return nil, err
	}
	forward, err := s.server.ForwardPort(operationContext, remotePort, 0)
	if err != nil {
		cancel()
		return nil, err
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		cancel()
		_ = forward.Close()
		return nil, errors.New("remote project is closed")
	}
	if s.ports == nil {
		s.ports = make(map[int]remotePortHandle)
	}
	s.ports[forward.LocalPort()] = remotePortHandle{forward: forward, cancel: cancel}
	s.mu.Unlock()
	return forward, nil
}

func (s *remoteProjectSession) stopForwardedPort(localPort int) {
	s.mu.Lock()
	port := s.ports[localPort]
	delete(s.ports, localPort)
	s.mu.Unlock()
	if port.forward != nil {
		port.cancel()
		_ = port.forward.Close()
	}
}

func (s *remoteProjectSession) operationContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	operation, cancel := context.WithCancel(ctx)
	s.mu.Lock()
	session := s.ctx
	s.mu.Unlock()
	if session == nil {
		return operation, cancel
	}
	stop := context.AfterFunc(session, cancel)
	return operation, func() {
		stop()
		cancel()
	}
}

func (s *remoteProjectSession) syncTrust(ctx context.Context) error {
	s.mu.Lock()
	trusted, trustKnown := s.trusted, s.trustKnown
	s.mu.Unlock()
	if !trustKnown {
		return errors.New("remote project is not attached to the workbench")
	}
	return s.server.SetProjectTrusted(ctx, trusted)
}

func (s *remoteProjectSession) setTrustState(trusted bool) {
	s.mu.Lock()
	s.trusted, s.trustKnown = trusted, true
	s.mu.Unlock()
}

func (s *remoteProjectSession) close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	if s.cancel != nil {
		s.cancel()
	}
	for _, cancel := range s.watches {
		cancel()
	}
	for port, forward := range s.ports {
		delete(s.ports, port)
		forward.cancel()
		_ = forward.forward.Close()
	}
	server := s.server
	cancel := s.ownerCancel
	s.mu.Unlock()
	go func() {
		_ = server.Close()
		if cancel != nil {
			cancel()
		}
	}()
}

func (s *remoteProjectSession) cancelWatchesUnder(directory string) {
	dirKey := normalizeRemoteDirPath(directory)
	prefix := strings.TrimSuffix(dirKey, "/") + "/"
	s.mu.Lock()
	var cancel []context.CancelFunc
	for path, stop := range s.watches {
		if path == dirKey || strings.HasPrefix(path, prefix) {
			cancel = append(cancel, stop)
			delete(s.watches, path)
			delete(s.watchTokens, path)
		}
	}
	s.mu.Unlock()
	for _, stop := range cancel {
		stop()
	}
}
