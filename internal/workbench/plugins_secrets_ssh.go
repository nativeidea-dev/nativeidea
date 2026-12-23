package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nativeext"

	"github.com/nativeidea-dev/nativeidea-plugin-sdk/pkg/pluginapi"
	"github.com/nativeidea-dev/nativeidea/internal/plugins"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

const (
	maxPluginSecretKeyLen        = 256
	maxPluginSecretValueLen      = 2048
	maxPluginSSHHostLen          = 255
	pluginSSHDialTimeout         = 15 * time.Second
	maxPluginSSHTunnelsPerPlugin = 16
	maxPluginSSHTunnelsGlobal    = 64
)

type pluginSSHDialFunc func(ctx context.Context, cfg workspace.SSHConfiguration, secret string) (*workspace.SSHConnection, error)

type pluginSecretsSSHState struct {
	mu             sync.RWMutex
	closed         bool
	baseCtx        context.Context
	secrets        core.Secrets
	profiles       []workspace.SSHConfiguration
	tunnels        map[string]*pluginSSHTunnel
	byHandle       map[nativeext.Handle]*pluginSSHTunnel
	perPluginSlots map[string]int
	globalSlots    int
	maxPerPlugin   int
	maxGlobal      int
	dialFunc       pluginSSHDialFunc
	nextSeq        atomic.Uint64
}

func newPluginSecretsSSHState(baseCtx context.Context, secrets core.Secrets) *pluginSecretsSSHState {
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	return &pluginSecretsSSHState{
		baseCtx:        baseCtx,
		secrets:        secrets,
		tunnels:        make(map[string]*pluginSSHTunnel),
		byHandle:       make(map[nativeext.Handle]*pluginSSHTunnel),
		perPluginSlots: make(map[string]int),
		maxPerPlugin:   maxPluginSSHTunnelsPerPlugin,
		maxGlobal:      maxPluginSSHTunnelsGlobal,
		dialFunc:       workspace.ConnectSSH,
	}
}

func (s *pluginSecretsSSHState) secretsStore() core.Secrets {
	if s == nil {
		return core.Secrets{}
	}
	s.mu.RLock()
	store := s.secrets
	s.mu.RUnlock()
	return store
}

func (s *pluginSecretsSSHState) setSecretsStore(store core.Secrets) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.secrets = store
	s.mu.Unlock()
}

func (s *pluginSecretsSSHState) setProfiles(profiles []workspace.SSHConfiguration) {
	if s == nil {
		return
	}
	cloned := workspace.CloneSSHConfigurations(workspace.NormalizeSSHConfigurations(profiles))
	s.mu.Lock()
	s.profiles = cloned
	s.mu.Unlock()
}

func (s *pluginSecretsSSHState) snapshotProfiles() []workspace.SSHConfiguration {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	cloned := workspace.CloneSSHConfigurations(s.profiles)
	s.mu.RUnlock()
	return cloned
}

func (s *pluginSecretsSSHState) findProfile(profileID string) (workspace.SSHConfiguration, bool) {
	if s == nil || profileID == "" {
		return workspace.SSHConfiguration{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, cfg := range s.profiles {
		if cfg.ID == profileID {
			return cfg, true
		}
	}
	return workspace.SSHConfiguration{}, false
}

func (s *pluginSecretsSSHState) dialSSH(ctx context.Context, cfg workspace.SSHConfiguration, secret string) (*workspace.SSHConnection, error) {
	s.mu.RLock()
	fn := s.dialFunc
	s.mu.RUnlock()
	if fn == nil {
		fn = workspace.ConnectSSH
	}
	return fn(ctx, cfg, secret)
}

func (s *pluginSecretsSSHState) reserveTunnelSlot(pluginID string) error {
	if s == nil {
		return nativeext.ErrDisposed
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nativeext.ErrDisposed
	}
	maxGlobal := s.maxGlobal
	if maxGlobal <= 0 {
		maxGlobal = maxPluginSSHTunnelsGlobal
	}
	maxPerPlugin := s.maxPerPlugin
	if maxPerPlugin <= 0 {
		maxPerPlugin = maxPluginSSHTunnelsPerPlugin
	}
	if s.globalSlots >= maxGlobal {
		return fmt.Errorf("%w: global SSH tunnel limit (%d) reached", nativeext.ErrBusy, maxGlobal)
	}
	if s.perPluginSlots == nil {
		s.perPluginSlots = make(map[string]int)
	}
	if s.perPluginSlots[pluginID] >= maxPerPlugin {
		return fmt.Errorf("%w: plugin %q SSH tunnel limit (%d) reached", nativeext.ErrBusy, pluginID, maxPerPlugin)
	}
	s.globalSlots++
	s.perPluginSlots[pluginID]++
	return nil
}

func (s *pluginSecretsSSHState) releaseTunnelSlot(pluginID string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.globalSlots > 0 {
		s.globalSlots--
	}
	if n := s.perPluginSlots[pluginID]; n <= 1 {
		delete(s.perPluginSlots, pluginID)
	} else {
		s.perPluginSlots[pluginID] = n - 1
	}
	s.mu.Unlock()
}

func (s *pluginSecretsSSHState) registerTunnel(
	t *pluginSSHTunnel,
	handle nativeext.Handle,
	checkPerm func() bool,
) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		t.Close()
		return nativeext.ErrDisposed
	}
	if t.isClosed() {
		s.mu.Unlock()
		t.Close()
		return nativeext.ErrCancelled
	}
	if checkPerm != nil && !checkPerm() {
		s.mu.Unlock()
		t.Close()
		return fmt.Errorf("%w: plugin %q lacks %q permission",
			nativeext.ErrCapabilityDenied, t.pluginID, plugins.PermissionSSHTunnel)
	}
	if s.tunnels == nil {
		s.tunnels = make(map[string]*pluginSSHTunnel)
	}
	if s.byHandle == nil {
		s.byHandle = make(map[nativeext.Handle]*pluginSSHTunnel)
	}
	t.handle = handle
	s.tunnels[t.id] = t
	if handle.Valid() {
		s.byHandle[handle] = t
	}
	s.mu.Unlock()
	return nil
}

func (s *pluginSecretsSSHState) unregisterAndCloseTunnel(t *pluginSSHTunnel) {
	if t == nil {
		return
	}
	if s != nil {
		s.mu.Lock()
		if cur, ok := s.tunnels[t.id]; ok && cur == t {
			delete(s.tunnels, t.id)
		}
		if t.handle.Valid() {
			if cur, ok := s.byHandle[t.handle]; ok && cur == t {
				delete(s.byHandle, t.handle)
			}
		}
		s.mu.Unlock()
	}
	t.Close()
}

func (s *pluginSecretsSSHState) closeOwned(pluginID, tunnelID string, handle nativeext.Handle) error {
	if s == nil {
		return nativeext.ErrDisposed
	}
	s.mu.Lock()
	var byID, byH *pluginSSHTunnel
	if tunnelID != "" {
		byID = s.tunnels[tunnelID]
	}
	if handle.Valid() {
		byH = s.byHandle[handle]
	}
	var target *pluginSSHTunnel
	switch {
	case tunnelID != "" && handle.Valid():
		if byID != nil && byID == byH {
			target = byID
		}
	case tunnelID != "":
		target = byID
	case handle.Valid():
		target = byH
	}
	if target == nil || target.pluginID != pluginID {
		s.mu.Unlock()
		return nativeext.ErrNotFound
	}
	delete(s.tunnels, target.id)
	if target.handle.Valid() {
		delete(s.byHandle, target.handle)
	}
	s.mu.Unlock()

	target.Close()
	return nil
}

func (s *pluginSecretsSSHState) closeAllTunnels() {
	if s == nil {
		return
	}
	s.mu.Lock()
	active := make([]*pluginSSHTunnel, 0, len(s.tunnels))
	for _, t := range s.tunnels {
		active = append(active, t)
	}
	s.tunnels = make(map[string]*pluginSSHTunnel)
	s.byHandle = make(map[nativeext.Handle]*pluginSSHTunnel)
	s.mu.Unlock()
	for _, t := range active {
		t.Close()
	}
}

func (s *pluginSecretsSSHState) dispose() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.closed = true
	active := make([]*pluginSSHTunnel, 0, len(s.tunnels))
	for _, t := range s.tunnels {
		active = append(active, t)
	}
	s.tunnels = make(map[string]*pluginSSHTunnel)
	s.byHandle = make(map[nativeext.Handle]*pluginSSHTunnel)
	s.mu.Unlock()
	for _, t := range active {
		t.Close()
	}
}

func (s *pluginSecretsSSHState) activeTunnelCount() int {
	if s == nil {
		return 0
	}
	s.mu.RLock()
	n := len(s.tunnels)
	s.mu.RUnlock()
	return n
}

func (s *pluginSecretsSSHState) reservedSlotCounts(pluginID string) (pluginSlots, globalSlots int) {
	if s == nil {
		return 0, 0
	}
	s.mu.RLock()
	pluginSlots = s.perPluginSlots[pluginID]
	globalSlots = s.globalSlots
	s.mu.RUnlock()
	return pluginSlots, globalSlots
}

type pluginSSHTunnel struct {
	id          string
	pluginID    string
	handle      nativeext.Handle // guarded by pluginSecretsSSHState.mu
	remoteAddr  string
	listener    net.Listener
	sshConn     *workspace.SSHConnection
	ctx         context.Context
	cancel      context.CancelFunc
	releaseSlot func()

	mu        sync.Mutex
	started   bool
	closed    bool
	active    map[net.Conn]struct{}
	wg        sync.WaitGroup
	closeOnce sync.Once
	slotOnce  sync.Once
}

func newPluginSSHTunnel(
	parentCtx context.Context,
	id, pluginID, remoteAddr string,
	listener net.Listener,
	sshConn *workspace.SSHConnection,
	releaseSlot func(),
) *pluginSSHTunnel {
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	ctx, cancel := context.WithCancel(parentCtx)
	return &pluginSSHTunnel{
		id:          id,
		pluginID:    pluginID,
		remoteAddr:  remoteAddr,
		listener:    listener,
		sshConn:     sshConn,
		ctx:         ctx,
		cancel:      cancel,
		releaseSlot: releaseSlot,
		active:      make(map[net.Conn]struct{}),
	}
}

func (t *pluginSSHTunnel) isClosed() bool {
	if t == nil {
		return true
	}
	t.mu.Lock()
	closed := t.closed
	t.mu.Unlock()
	return closed
}

// start launches the accept loop under t.mu so wg.Add(1) can never race with
// Close()'s wg.Wait(). Must be called before exposing t to BindHandle or state maps.
func (t *pluginSSHTunnel) start() bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	if t.closed || t.started {
		t.mu.Unlock()
		return false
	}
	t.started = true
	t.wg.Add(1)
	t.mu.Unlock()
	go t.acceptLoop()
	return true
}

func (t *pluginSSHTunnel) acceptLoop() {
	defer t.wg.Done()
	stop := context.AfterFunc(t.ctx, func() { _ = t.listener.Close() })
	defer stop()
	for {
		localConn, err := t.listener.Accept()
		if err != nil {
			return
		}
		t.mu.Lock()
		if t.closed || t.ctx.Err() != nil {
			t.mu.Unlock()
			_ = localConn.Close()
			return
		}
		t.active[localConn] = struct{}{}
		t.wg.Add(1)
		t.mu.Unlock()
		go t.forwardConn(localConn)
	}
}

func (t *pluginSSHTunnel) forwardConn(localConn net.Conn) {
	defer t.wg.Done()
	defer func() {
		t.mu.Lock()
		delete(t.active, localConn)
		t.mu.Unlock()
		_ = localConn.Close()
	}()

	dialCtx, cancel := context.WithTimeout(t.ctx, pluginSSHDialTimeout)
	remoteConn, err := t.sshConn.DialContext(dialCtx, "tcp", t.remoteAddr)
	cancel()
	if err != nil {
		return
	}

	t.mu.Lock()
	if t.closed || t.ctx.Err() != nil {
		t.mu.Unlock()
		_ = remoteConn.Close()
		return
	}
	t.active[remoteConn] = struct{}{}
	t.mu.Unlock()
	defer func() {
		t.mu.Lock()
		delete(t.active, remoteConn)
		t.mu.Unlock()
		_ = remoteConn.Close()
	}()

	c2rDone := make(chan struct{})
	go func() {
		defer close(c2rDone)
		_, _ = io.Copy(remoteConn, localConn)
		if hc, ok := remoteConn.(interface{ CloseWrite() error }); ok {
			_ = hc.CloseWrite()
		}
	}()
	_, _ = io.Copy(localConn, remoteConn)
	if hc, ok := localConn.(interface{ CloseWrite() error }); ok {
		_ = hc.CloseWrite()
	}
	<-c2rDone
}

func (t *pluginSSHTunnel) Close() {
	if t == nil {
		return
	}
	t.closeOnce.Do(func() {
		t.cancel()
		t.mu.Lock()
		t.closed = true
		conns := make([]net.Conn, 0, len(t.active))
		for c := range t.active {
			conns = append(conns, c)
		}
		t.mu.Unlock()

		if t.listener != nil {
			_ = t.listener.Close()
		}
		for _, c := range conns {
			_ = c.Close()
		}
		if t.sshConn != nil {
			_ = t.sshConn.Close()
		}
		t.wg.Wait()
		if t.releaseSlot != nil {
			t.slotOnce.Do(t.releaseSlot)
		}
	})
}

func (ph *pluginHost) hasPluginPermission(pluginID, permission string) bool {
	if ph == nil {
		return false
	}
	mgr := ph.managerRef.Load()
	if mgr == nil {
		return false
	}
	return mgr.HasPermission(pluginID, permission)
}

func pluginInvalidArgError(op, msg string) error {
	return fmt.Errorf("%w: %s", &nativeext.StatusError{Op: op, Status: nativeext.StatusInvalidArg}, msg)
}

func validatePluginSecretKey(key string) error {
	if key == "" {
		return pluginInvalidArgError("secrets", "key must not be empty")
	}
	if len(key) > maxPluginSecretKeyLen {
		return pluginInvalidArgError("secrets", fmt.Sprintf("key length exceeds %d bytes", maxPluginSecretKeyLen))
	}
	if !utf8.ValidString(key) {
		return pluginInvalidArgError("secrets", "key must be valid UTF-8")
	}
	for _, r := range key {
		if r < 0x20 || r == 0x7f {
			return pluginInvalidArgError("secrets", "key must not contain control characters")
		}
	}
	return nil
}

func pluginSecretAccount(extensionID, key string) (string, error) {
	seg, err := plugins.SanitizePluginDirID(extensionID)
	if err != nil {
		return "", pluginInvalidArgError("secrets", "invalid extension id")
	}
	if err := validatePluginSecretKey(key); err != nil {
		return "", err
	}
	return "plugin:" + seg + ":" + key, nil
}

func validatePluginSSHRemoteHost(host string) (string, error) {
	if !utf8.ValidString(host) {
		return "", pluginInvalidArgError("ssh", "remote_host must be valid UTF-8")
	}
	for _, r := range host {
		if r < 0x20 || r == 0x7f {
			return "", pluginInvalidArgError("ssh", "remote_host must not contain control characters")
		}
	}
	trimmed := strings.TrimSpace(host)
	if trimmed == "" {
		return "", pluginInvalidArgError("ssh", "remote_host must not be empty")
	}
	if len(trimmed) > maxPluginSSHHostLen {
		return "", pluginInvalidArgError("ssh", fmt.Sprintf("remote_host length exceeds %d bytes", maxPluginSSHHostLen))
	}
	for _, r := range trimmed {
		if r <= 0x20 || r == 0x7f {
			return "", pluginInvalidArgError("ssh", "remote_host must not contain whitespace or control characters")
		}
	}
	return trimmed, nil
}

func validatePluginSSHProfileID(profileID string) (string, error) {
	if !utf8.ValidString(profileID) {
		return "", pluginInvalidArgError("ssh", "profile_id must be valid UTF-8")
	}
	for _, r := range profileID {
		if r < 0x20 || r == 0x7f {
			return "", pluginInvalidArgError("ssh", "profile_id must not contain control characters")
		}
	}
	trimmed := strings.TrimSpace(profileID)
	if trimmed == "" {
		return "", pluginInvalidArgError("ssh", "profile_id must not be empty")
	}
	return trimmed, nil
}

func pluginSSHAuthType(auth workspace.SSHAuthentication) string {
	switch auth {
	case workspace.SSHAuthenticationPassword:
		return pluginapi.SSHAuthTypePassword
	case workspace.SSHAuthenticationKeyPair:
		return pluginapi.SSHAuthTypeKey
	case workspace.SSHAuthenticationOpenSSH:
		return pluginapi.SSHAuthTypeAgent
	default:
		return pluginapi.SSHAuthTypeAgent
	}
}

func resolvePluginSSHProfileSecret(store core.Secrets, cfg workspace.SSHConfiguration) (string, error) {
	if cfg.Auth == workspace.SSHAuthenticationOpenSSH {
		return "", nil
	}
	account := sshSecretAccount(cfg.ID, cfg.Auth)
	val, found, err := store.Get(account)
	if err != nil {
		if cfg.Auth == workspace.SSHAuthenticationKeyPair && errors.Is(err, core.ErrSecretsUnavailable) {
			return "", nil
		}
		return "", fmt.Errorf("resolve SSH credential for profile %q: %w", cfg.ID, err)
	}
	if cfg.Auth == workspace.SSHAuthenticationPassword && (!found || val == "") {
		return "", fmt.Errorf("SSH profile %q has no saved credential", cfg.ID)
	}
	if !found {
		return "", nil
	}
	return val, nil
}

// registerSecretsAndSSHServices registers nativeidea.secrets.v1 and
// nativeidea.ssh.v1 with ThreadSafe: true so OS keychain prompts and SSH
// network dialing never block the NSGo engine goroutine.
func (ph *pluginHost) registerSecretsAndSSHServices() {
	tsOpts := nativeext.ServiceOptions{ThreadSafe: true}

	// nativeidea.secrets.v1
	_ = ph.host.RegisterService(pluginapi.ServiceSecrets, pluginapi.MethodSecretsAvailable, tsOpts,
		func(_ *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			if !ph.hasPluginPermission(req.ExtensionID, plugins.PermissionSecrets) {
				return json.Marshal(pluginapi.SecretsAvailableResponse{Available: false})
			}
			seg, err := plugins.SanitizePluginDirID(req.ExtensionID)
			if err != nil {
				return json.Marshal(pluginapi.SecretsAvailableResponse{Available: false})
			}
			store := ph.secretsSSH.secretsStore()
			_, _, err = store.Get("plugin-probe:" + seg)
			return json.Marshal(pluginapi.SecretsAvailableResponse{Available: err == nil})
		})

	_ = ph.host.RegisterService(pluginapi.ServiceSecrets, pluginapi.MethodSecretsGet, tsOpts,
		func(_ *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			if !ph.hasPluginPermission(req.ExtensionID, plugins.PermissionSecrets) {
				return nil, fmt.Errorf("%w: plugin %q requires %q permission",
					nativeext.ErrCapabilityDenied, req.ExtensionID, plugins.PermissionSecrets)
			}
			var payload pluginapi.SecretsGetRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, pluginInvalidArgError("secrets.get", "invalid JSON payload")
			}
			account, err := pluginSecretAccount(req.ExtensionID, payload.Key)
			if err != nil {
				return nil, err
			}
			store := ph.secretsSSH.secretsStore()
			val, found, err := store.Get(account)
			if err != nil {
				if errors.Is(err, core.ErrSecretsUnavailable) {
					return nil, fmt.Errorf("%w: secret store unavailable", nativeext.ErrUnsupported)
				}
				return nil, fmt.Errorf("read plugin secret: %w", err)
			}
			if !found {
				return json.Marshal(pluginapi.SecretsGetResponse{Found: false})
			}
			return json.Marshal(pluginapi.SecretsGetResponse{Value: val, Found: true})
		})

	_ = ph.host.RegisterService(pluginapi.ServiceSecrets, pluginapi.MethodSecretsSet, tsOpts,
		func(_ *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			if !ph.hasPluginPermission(req.ExtensionID, plugins.PermissionSecrets) {
				return nil, fmt.Errorf("%w: plugin %q requires %q permission",
					nativeext.ErrCapabilityDenied, req.ExtensionID, plugins.PermissionSecrets)
			}
			var payload pluginapi.SecretsSetRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, pluginInvalidArgError("secrets.set", "invalid JSON payload")
			}
			account, err := pluginSecretAccount(req.ExtensionID, payload.Key)
			if err != nil {
				return nil, err
			}
			if len(payload.Value) > maxPluginSecretValueLen {
				return nil, pluginInvalidArgError("secrets.set",
					fmt.Sprintf("value length exceeds %d bytes", maxPluginSecretValueLen))
			}
			store := ph.secretsSSH.secretsStore()
			if err := store.Set(account, payload.Value); err != nil {
				if errors.Is(err, core.ErrSecretsUnavailable) {
					return nil, fmt.Errorf("%w: secret store unavailable", nativeext.ErrUnsupported)
				}
				return nil, fmt.Errorf("write plugin secret: %w", err)
			}
			return nil, nil
		})

	_ = ph.host.RegisterService(pluginapi.ServiceSecrets, pluginapi.MethodSecretsDelete, tsOpts,
		func(_ *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			if !ph.hasPluginPermission(req.ExtensionID, plugins.PermissionSecrets) {
				return nil, fmt.Errorf("%w: plugin %q requires %q permission",
					nativeext.ErrCapabilityDenied, req.ExtensionID, plugins.PermissionSecrets)
			}
			var payload pluginapi.SecretsDeleteRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, pluginInvalidArgError("secrets.delete", "invalid JSON payload")
			}
			account, err := pluginSecretAccount(req.ExtensionID, payload.Key)
			if err != nil {
				return nil, err
			}
			store := ph.secretsSSH.secretsStore()
			if err := store.Delete(account); err != nil {
				if errors.Is(err, core.ErrSecretsUnavailable) {
					return nil, fmt.Errorf("%w: secret store unavailable", nativeext.ErrUnsupported)
				}
				return nil, fmt.Errorf("delete plugin secret: %w", err)
			}
			return nil, nil
		})

	// nativeidea.ssh.v1
	_ = ph.host.RegisterService(pluginapi.ServiceSSH, pluginapi.MethodSSHListProfiles, tsOpts,
		func(_ *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			if !ph.hasPluginPermission(req.ExtensionID, plugins.PermissionSSHTunnel) {
				return nil, fmt.Errorf("%w: plugin %q requires %q permission",
					nativeext.ErrCapabilityDenied, req.ExtensionID, plugins.PermissionSSHTunnel)
			}
			configs := ph.secretsSSH.snapshotProfiles()
			profiles := make([]pluginapi.SSHProfileInfo, 0, len(configs))
			for _, cfg := range configs {
				name := strings.TrimSpace(cfg.Name)
				if name == "" {
					name = workspace.SSHConfigurationLabel(cfg)
				}
				if name == "" {
					name = cfg.ID
				}
				port := cfg.Port
				if port == 0 {
					port = 22
				}
				profiles = append(profiles, pluginapi.SSHProfileInfo{
					ID:       cfg.ID,
					Name:     name,
					Host:     cfg.Host,
					Port:     port,
					User:     cfg.User,
					AuthType: pluginSSHAuthType(cfg.Auth),
				})
			}
			return json.Marshal(pluginapi.SSHListProfilesResponse{Profiles: profiles})
		})

	_ = ph.host.RegisterService(pluginapi.ServiceSSH, pluginapi.MethodSSHOpenTunnel, tsOpts,
		func(sctx *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			extID := req.ExtensionID
			if !ph.hasPluginPermission(extID, plugins.PermissionSSHTunnel) {
				return nil, fmt.Errorf("%w: plugin %q requires %q permission",
					nativeext.ErrCapabilityDenied, extID, plugins.PermissionSSHTunnel)
			}
			var payload pluginapi.SSHOpenTunnelRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, pluginInvalidArgError("ssh.openTunnel", "invalid JSON payload")
			}
			profileID, err := validatePluginSSHProfileID(payload.ProfileID)
			if err != nil {
				return nil, err
			}
			remoteHost, err := validatePluginSSHRemoteHost(payload.RemoteHost)
			if err != nil {
				return nil, err
			}
			if payload.RemotePort < 1 || payload.RemotePort > 65535 {
				return nil, pluginInvalidArgError("ssh.openTunnel", "remote_port must be between 1 and 65535")
			}

			cfg, ok := ph.secretsSSH.findProfile(profileID)
			if !ok {
				return nil, fmt.Errorf("%w: SSH profile %q", nativeext.ErrNotFound, profileID)
			}

			if err := ph.secretsSSH.reserveTunnelSlot(extID); err != nil {
				return nil, err
			}
			slotOwnedByHandler := true
			defer func() {
				if slotOwnedByHandler {
					ph.secretsSSH.releaseTunnelSlot(extID)
				}
			}()

			secret, err := resolvePluginSSHProfileSecret(ph.secretsSSH.secretsStore(), cfg)
			if err != nil {
				return nil, err
			}

			dialCtx, dialCancel := context.WithTimeout(ph.secretsSSH.baseCtx, pluginSSHDialTimeout)
			sshConn, err := ph.secretsSSH.dialSSH(dialCtx, cfg, secret)
			dialCancel()
			if err != nil {
				return nil, fmt.Errorf("dial SSH profile %q: %w", cfg.ID, err)
			}

			// Re-verify permission/active state after potentially blocking SSH dial.
			if !ph.hasPluginPermission(extID, plugins.PermissionSSHTunnel) {
				_ = sshConn.Close()
				return nil, fmt.Errorf("%w: plugin %q no longer has %q permission",
					nativeext.ErrCapabilityDenied, extID, plugins.PermissionSSHTunnel)
			}

			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				_ = sshConn.Close()
				return nil, fmt.Errorf("listen local loopback for SSH tunnel: %w", err)
			}

			tunnelID := fmt.Sprintf("ssh-tunnel-%d", ph.secretsSSH.nextSeq.Add(1))
			remoteAddr := net.JoinHostPort(remoteHost, strconv.Itoa(payload.RemotePort))
			tunnel := newPluginSSHTunnel(
				ph.secretsSSH.baseCtx,
				tunnelID,
				extID,
				remoteAddr,
				listener,
				sshConn,
				func() { ph.secretsSSH.releaseTunnelSlot(extID) },
			)
			// Quota slot ownership transfers to tunnel.Close() from this point onward.
			slotOwnedByHandler = false

			// Start acceptLoop under t.mu BEFORE exposing tunnel to BindHandle or
			// state maps so wg.Add(1) can never race with an early Close()'s wg.Wait().
			if !tunnel.start() {
				tunnel.Close()
				return nil, nativeext.ErrCancelled
			}

			handle, _, err := sctx.BindHandle(func() {
				ph.secretsSSH.unregisterAndCloseTunnel(tunnel)
			})
			if err != nil {
				tunnel.Close()
				return nil, err
			}

			permCheck := func() bool {
				return ph.hasPluginPermission(extID, plugins.PermissionSSHTunnel)
			}
			if err := ph.secretsSSH.registerTunnel(tunnel, handle, permCheck); err != nil {
				return nil, err
			}
			if !permCheck() {
				ph.secretsSSH.unregisterAndCloseTunnel(tunnel)
				return nil, fmt.Errorf("%w: plugin %q no longer has %q permission",
					nativeext.ErrCapabilityDenied, extID, plugins.PermissionSSHTunnel)
			}

			tcpAddr := listener.Addr().(*net.TCPAddr)
			resp := pluginapi.SSHOpenTunnelResponse{
				TunnelID:  tunnelID,
				LocalAddr: tcpAddr.String(),
				LocalHost: tcpAddr.IP.String(),
				LocalPort: tcpAddr.Port,
				Handle:    pluginapi.Handle(handle),
			}
			out, err := json.Marshal(resp)
			if err != nil {
				ph.secretsSSH.unregisterAndCloseTunnel(tunnel)
				return nil, err
			}
			return out, nil
		})

	// closeTunnel intentionally checks strict per-plugin tunnel ownership without
	// re-gating on the "ssh_tunnel" permission so a plugin whose permissions are
	// being revoked can still tear down tunnels it already owns.
	//
	// Note on nsgo@v0.7.0 nativeext handle boundary: nativeext does not expose a
	// host-side ReleaseHandle API to proactively evict an entry from the
	// extension's private handle table. Instead, closeTunnel immediately closes
	// the tunnel listener, active sockets, SSH session, and quota slot, leaving
	// the bound handle's onRelease callback as an idempotent O(1) no-op until
	// the extension calls release_handle or deactivates.
	_ = ph.host.RegisterService(pluginapi.ServiceSSH, pluginapi.MethodSSHCloseTunnel, tsOpts,
		func(_ *nativeext.ServiceContext, req nativeext.ServiceRequest) ([]byte, error) {
			var payload pluginapi.SSHCloseTunnelRequest
			if err := json.Unmarshal(req.Payload, &payload); err != nil {
				return nil, pluginInvalidArgError("ssh.closeTunnel", "invalid JSON payload")
			}
			tunnelID := strings.TrimSpace(payload.TunnelID)
			handle := nativeext.Handle(payload.Handle)
			if tunnelID == "" && !handle.Valid() {
				return nil, pluginInvalidArgError("ssh.closeTunnel", "tunnel_id or handle is required")
			}
			if err := ph.secretsSSH.closeOwned(req.ExtensionID, tunnelID, handle); err != nil {
				return nil, err
			}
			return nil, nil
		})
}
