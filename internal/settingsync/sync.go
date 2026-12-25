package settingsync

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
)

const (
	DefaultBranch = "main"
	settingsFile  = "settings.json"
	pluginsFile   = "plugins.json"
	metaFile      = "sync-meta.json"
	schemaVersion = 1
)

// Config holds user Settings Sync preferences.
type Config struct {
	Enabled        bool   `json:"enabled"`
	RepoURL        string `json:"repoUrl"`
	Branch         string `json:"branch"`
	AutoSyncStart  bool   `json:"autoSyncStart"`
	AutoSyncChange bool   `json:"autoSyncChange"`
	SyncPlugins    bool   `json:"syncPlugins"`
	SkipAppearance bool   `json:"skipAppearance,omitempty"`
	SkipEditor     bool   `json:"skipEditor,omitempty"`
	SkipKeymaps    bool   `json:"skipKeymaps,omitempty"`
	SkipTemplates  bool   `json:"skipTemplates,omitempty"`
	SkipMacros     bool   `json:"skipMacros,omitempty"`
	SkipUI         bool   `json:"skipUI,omitempty"`
	SkipOther      bool   `json:"skipOther,omitempty"`
}

// AllowsKey reports whether a persisted settings key is enabled by Config's category toggles.
func (c Config) AllowsKey(key string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	switch {
	case strings.Contains(lower, "theme") || strings.Contains(lower, "accent") || strings.Contains(lower, "appearance") || strings.Contains(lower, "zoom") || strings.Contains(lower, "background") || strings.Contains(lower, "font") && strings.Contains(lower, "interface"):
		return !c.SkipAppearance
	case strings.Contains(lower, "keymap"):
		return !c.SkipKeymaps
	case strings.Contains(lower, "template") || strings.Contains(lower, "postfix"):
		return !c.SkipTemplates
	case strings.Contains(lower, "macro"):
		return !c.SkipMacros
	case strings.Contains(lower, "dock") || strings.Contains(lower, "layout") || strings.Contains(lower, "chrome") || strings.Contains(lower, "toolwindow") || strings.Contains(lower, "toolnames"):
		return !c.SkipUI
	case strings.Contains(lower, "editor") || strings.Contains(lower, "codestyle") || strings.Contains(lower, "inspection") || strings.Contains(lower, "spelling") || strings.Contains(lower, "inlay") || strings.Contains(lower, "breadcrumb") || strings.Contains(lower, "folding") || strings.Contains(lower, "smartkey") || strings.Contains(lower, "completion") || strings.Contains(lower, "gutter") || strings.Contains(lower, "vim") || strings.Contains(lower, "todo"):
		return !c.SkipEditor
	default:
		return !c.SkipOther
	}
}

// FilterSyncSettingsForConfig removes secret keys and any categories disabled in cfg.
func FilterSyncSettingsForConfig(raw map[string]json.RawMessage, cfg Config) map[string]json.RawMessage {
	filtered := FilterSyncSettings(raw)
	out := make(map[string]json.RawMessage, len(filtered))
	for k, v := range filtered {
		if cfg.AllowsKey(k) {
			out[k] = v
		}
	}
	return out
}

// DefaultConfig returns safe default Settings Sync preferences.
func DefaultConfig() Config {
	return Config{
		Branch:      DefaultBranch,
		SyncPlugins: true,
	}
}

// Normalize fills defaults and trims whitespace.
func (c Config) Normalize() Config {
	c.RepoURL = strings.TrimSpace(c.RepoURL)
	c.Branch = strings.TrimSpace(c.Branch)
	if c.Branch == "" {
		c.Branch = DefaultBranch
	}
	return c
}

// Validate checks that RepoURL and Branch are safe for direct-argv git execution.
func (c Config) Validate() error {
	c = c.Normalize()
	if c.RepoURL == "" {
		return errors.New("git repository URL is required")
	}
	if strings.HasPrefix(c.RepoURL, "-") || strings.ContainsAny(c.RepoURL, "\x00\n\r") {
		return errors.New("invalid git repository URL")
	}
	if strings.HasPrefix(c.Branch, "-") || strings.ContainsAny(c.Branch, " \t\x00\n\r~^:?*[\\") || strings.Contains(c.Branch, "..") {
		return errors.New("invalid git branch name")
	}
	return nil
}

// PluginEntry describes an installed plugin entry synced in plugins.json.
type PluginEntry struct {
	ID      string `json:"id"`
	Version string `json:"version,omitempty"`
	Enabled bool   `json:"enabled"`
	Source  string `json:"source,omitempty"`
}

type syncMeta struct {
	SchemaVersion int       `json:"schemaVersion"`
	UpdatedAt     time.Time `json:"updatedAt"`
}

// SyncResult describes the outcome of a Push, Pull, or SyncNow operation.
type SyncResult struct {
	PulledSettings    map[string]json.RawMessage
	PulledPlugins     []PluginEntry
	HasPulledPlugins  bool
	Pushed            bool
	Pulled            bool
	ConflictsResolved int
	CommitSHA         string
	SyncedAt          time.Time
	Summary           string
}

var secretKeySubstrings = []string{
	"secret",
	"password",
	"passwd",
	"token",
	"credential",
	"apikey",
	"api_key",
	"api-key",
	"privatekey",
	"private_key",
	"passphrase",
	"auth",
	"cookie",
	"bearer",
}

var excludedSettingKeys = map[string]bool{
	"settingsSyncConfig":     true,
	"settingsSyncLastSynced": true,
	"recentProjects":         true,
	"editorSessions":         true,
	"windowFrame":            true,
	"updateLastChecked":      true,
	"inspectionSeenCodes":    true,
	"sshConfigurations":      true,
	"deployment":             true,
	"githubAccounts":         true,
	"mcpServer":              true,
}

// IsSecretOrExcludedKey reports whether a top-level setting key must never be synced.
func IsSecretOrExcludedKey(key string) bool {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" || excludedSettingKeys[trimmed] {
		return true
	}
	lower := strings.ToLower(trimmed)
	for _, sub := range secretKeySubstrings {
		if strings.Contains(lower, sub) {
			return true
		}
	}
	return false
}

// FilterSyncSettings returns a deep-sanitized copy of settings with all secret,
// credential, token, password, and machine-local keys stripped at every JSON level.
func FilterSyncSettings(in map[string]json.RawMessage) map[string]json.RawMessage {
	out := make(map[string]json.RawMessage, len(in))
	for k, raw := range in {
		if IsSecretOrExcludedKey(k) {
			continue
		}
		sanitized, ok := sanitizeJSONRaw(raw)
		if !ok {
			continue
		}
		out[k] = sanitized
	}
	return out
}

func sanitizeJSONRaw(raw json.RawMessage) (json.RawMessage, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, false
	}
	var val any
	if err := json.Unmarshal(trimmed, &val); err != nil {
		return nil, false
	}
	cleaned := sanitizeValue(val)
	encoded, err := json.Marshal(cleaned)
	if err != nil {
		return nil, false
	}
	return json.RawMessage(encoded), true
}

func sanitizeValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, child := range x {
			if isSecretFieldName(k) {
				continue
			}
			out[k] = sanitizeValue(child)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, child := range x {
			out[i] = sanitizeValue(child)
		}
		return out
	default:
		return v
	}
}

func isSecretFieldName(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	for _, sub := range secretKeySubstrings {
		if strings.Contains(lower, sub) {
			return true
		}
	}
	return false
}

func normalizePlugins(in []PluginEntry) []PluginEntry {
	if len(in) == 0 {
		return []PluginEntry{}
	}
	out := make([]PluginEntry, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, p := range in {
		p.ID = strings.TrimSpace(p.ID)
		p.Version = strings.TrimSpace(p.Version)
		p.Source = strings.TrimSpace(p.Source)
		if p.ID == "" || seen[p.ID] {
			continue
		}
		seen[p.ID] = true
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Engine executes Settings Sync Git operations in an isolated local working directory.
type Engine struct {
	WorkDir string
	GitPath string
	Now     func() time.Time
}

// NewEngine creates a Settings Sync Git engine rooted at workDir.
func NewEngine(workDir string) *Engine {
	return &Engine{
		WorkDir: workDir,
		GitPath: "git",
		Now:     time.Now,
	}
}

func (e *Engine) now() time.Time {
	if e.Now != nil {
		return e.Now().UTC()
	}
	return time.Now().UTC()
}

func (e *Engine) git(ctx context.Context, dir string, args ...string) (string, error) {
	bin := e.GitPath
	if bin == "" {
		bin = "git"
	}
	cmd := procutil.CommandContext(ctx, bin, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = append(os.Environ(),
		"GIT_TERMINAL_PROMPT=0",
		"LC_ALL=C",
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		if msg == "" {
			msg = err.Error()
		}
		return stdout.String(), fmt.Errorf("git %s: %s", strings.Join(args, " "), msg)
	}
	return stdout.String(), nil
}

func (e *Engine) ensureRepo(ctx context.Context, cfg Config) error {
	cfg = cfg.Normalize()
	if err := cfg.Validate(); err != nil {
		return err
	}
	if strings.TrimSpace(e.WorkDir) == "" {
		return errors.New("settings sync working directory is not configured")
	}
	if err := os.MkdirAll(e.WorkDir, 0o700); err != nil {
		return err
	}
	gitDir := filepath.Join(e.WorkDir, ".git")
	if _, err := os.Stat(gitDir); os.IsNotExist(err) {
		if _, err := e.git(ctx, e.WorkDir, "init", "-b", cfg.Branch); err != nil {
			// Fallback for older git versions without -b.
			if _, err2 := e.git(ctx, e.WorkDir, "init"); err2 != nil {
				return err2
			}
			_, _ = e.git(ctx, e.WorkDir, "symbolic-ref", "HEAD", "refs/heads/"+cfg.Branch)
		}
	}
	// Ensure local commit identity exists so commits never fail on fresh machines.
	if name, err := e.git(ctx, e.WorkDir, "config", "--get", "user.name"); err != nil || strings.TrimSpace(name) == "" {
		_, _ = e.git(ctx, e.WorkDir, "config", "user.name", "NativeIDEA Settings Sync")
	}
	if email, err := e.git(ctx, e.WorkDir, "config", "--get", "user.email"); err != nil || strings.TrimSpace(email) == "" {
		_, _ = e.git(ctx, e.WorkDir, "config", "user.email", "settings-sync@nativeidea.local")
	}
	// Configure origin remote safely.
	if _, err := e.git(ctx, e.WorkDir, "remote", "get-url", "origin"); err == nil {
		if _, err := e.git(ctx, e.WorkDir, "remote", "set-url", "origin", "--", cfg.RepoURL); err != nil {
			return err
		}
	} else {
		if _, err := e.git(ctx, e.WorkDir, "remote", "add", "origin", "--", cfg.RepoURL); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) fetchRemoteBranch(ctx context.Context, branch string) (hasRemote bool, err error) {
	// Check whether remote has the branch via ls-remote first so an empty bare repo succeeds cleanly.
	out, err := e.git(ctx, e.WorkDir, "ls-remote", "--heads", "origin", branch)
	if err != nil {
		return false, err
	}
	if strings.TrimSpace(out) == "" {
		return false, nil
	}
	if _, err := e.git(ctx, e.WorkDir, "fetch", "origin", branch); err != nil {
		return false, err
	}
	return true, nil
}

func (e *Engine) hasHeadCommit(ctx context.Context) bool {
	_, err := e.git(ctx, e.WorkDir, "rev-parse", "--verify", "HEAD")
	return err == nil
}

func (e *Engine) headSHA(ctx context.Context) string {
	out, err := e.git(ctx, e.WorkDir, "rev-parse", "--short", "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

func (e *Engine) writePayload(settings map[string]json.RawMessage, plugins []PluginEntry, syncPlugins bool) error {
	filtered := FilterSyncSettings(settings)
	settingsBytes, err := marshalSortedMap(filtered)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(e.WorkDir, settingsFile), settingsBytes, 0o600); err != nil {
		return err
	}
	if syncPlugins {
		pBytes, err := json.MarshalIndent(normalizePlugins(plugins), "", "  ")
		if err != nil {
			return err
		}
		pBytes = append(pBytes, '\n')
		if err := os.WriteFile(filepath.Join(e.WorkDir, pluginsFile), pBytes, 0o600); err != nil {
			return err
		}
	}
	metaBytes, err := json.MarshalIndent(syncMeta{
		SchemaVersion: schemaVersion,
		UpdatedAt:     e.now(),
	}, "", "  ")
	if err != nil {
		return err
	}
	metaBytes = append(metaBytes, '\n')
	return os.WriteFile(filepath.Join(e.WorkDir, metaFile), metaBytes, 0o600)
}

func marshalSortedMap(m map[string]json.RawMessage) ([]byte, error) {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var buf bytes.Buffer
	buf.WriteString("{\n")
	for i, k := range keys {
		keyJSON, err := json.Marshal(k)
		if err != nil {
			return nil, err
		}
		var pretty bytes.Buffer
		if err := json.Indent(&pretty, m[k], "  ", "  "); err != nil {
			pretty.Write(m[k])
		}
		buf.WriteString("  ")
		buf.Write(keyJSON)
		buf.WriteString(": ")
		buf.Write(pretty.Bytes())
		if i < len(keys)-1 {
			buf.WriteByte(',')
		}
		buf.WriteByte('\n')
	}
	buf.WriteString("}\n")
	return buf.Bytes(), nil
}

func (e *Engine) readPayload(syncPlugins bool) (map[string]json.RawMessage, []PluginEntry, bool, error) {
	var settings map[string]json.RawMessage
	data, err := os.ReadFile(filepath.Join(e.WorkDir, settingsFile))
	if err != nil && !os.IsNotExist(err) {
		return nil, nil, false, err
	}
	if len(bytes.TrimSpace(data)) > 0 {
		if err := json.Unmarshal(data, &settings); err != nil {
			return nil, nil, false, fmt.Errorf("parse remote settings.json: %w", err)
		}
	}
	settings = FilterSyncSettings(settings)

	var plugins []PluginEntry
	hasPlugins := false
	if syncPlugins {
		pdata, perr := os.ReadFile(filepath.Join(e.WorkDir, pluginsFile))
		if perr == nil && len(bytes.TrimSpace(pdata)) > 0 {
			if err := json.Unmarshal(pdata, &plugins); err != nil {
				return nil, nil, false, fmt.Errorf("parse remote plugins.json: %w", err)
			}
			plugins = normalizePlugins(plugins)
			hasPlugins = true
		} else if perr != nil && !os.IsNotExist(perr) {
			return nil, nil, false, perr
		}
	}
	return settings, plugins, hasPlugins, nil
}

func (e *Engine) readJSONFromRef(ctx context.Context, ref, file string) ([]byte, bool) {
	out, err := e.git(ctx, e.WorkDir, "show", ref+":"+file)
	if err != nil {
		return nil, false
	}
	return []byte(out), true
}

func (e *Engine) commitIfDirty(ctx context.Context, message string) (bool, error) {
	if _, err := e.git(ctx, e.WorkDir, "add", "-A"); err != nil {
		return false, err
	}
	status, err := e.git(ctx, e.WorkDir, "status", "--porcelain")
	if err != nil {
		return false, err
	}
	if strings.TrimSpace(status) == "" {
		return false, nil
	}
	if _, err := e.git(ctx, e.WorkDir, "commit", "-m", message); err != nil {
		return false, err
	}
	return true, nil
}

// Push writes filtered local settings & plugin list and pushes them to the configured Git branch.
func (e *Engine) Push(ctx context.Context, cfg Config, localSettings map[string]json.RawMessage, localPlugins []PluginEntry) (SyncResult, error) {
	cfg = cfg.Normalize()
	if err := e.ensureRepo(ctx, cfg); err != nil {
		return SyncResult{}, err
	}
	hasRemote, err := e.fetchRemoteBranch(ctx, cfg.Branch)
	if err != nil {
		return SyncResult{}, err
	}
	conflicts := 0
	if hasRemote {
		if !e.hasHeadCommit(ctx) {
			if _, err := e.git(ctx, e.WorkDir, "checkout", "-B", cfg.Branch, "FETCH_HEAD"); err != nil {
				return SyncResult{}, err
			}
		} else {
			if _, err := e.git(ctx, e.WorkDir, "merge", "--no-edit", "FETCH_HEAD"); err != nil {
				// Conflict while integrating remote before push: resolve safely by
				// aborting merge, advancing to FETCH_HEAD, then applying local payload.
				conflicts++
				_, _ = e.git(ctx, e.WorkDir, "merge", "--abort")
				if _, rerr := e.git(ctx, e.WorkDir, "reset", "--hard", "FETCH_HEAD"); rerr != nil {
					return SyncResult{}, rerr
				}
			}
		}
	}
	if err := e.writePayload(localSettings, localPlugins, cfg.SyncPlugins); err != nil {
		return SyncResult{}, err
	}
	committed, err := e.commitIfDirty(ctx, "Push NativeIDEA settings")
	if err != nil {
		return SyncResult{}, err
	}
	if committed || !hasRemote {
		if _, err := e.git(ctx, e.WorkDir, "push", "-u", "origin", "HEAD:refs/heads/"+cfg.Branch); err != nil {
			return SyncResult{}, err
		}
	}
	now := e.now()
	summary := "up to date"
	if committed || !hasRemote {
		summary = "pushed"
	}
	return SyncResult{
		Pushed:            committed || !hasRemote,
		ConflictsResolved: conflicts,
		CommitSHA:         e.headSHA(ctx),
		SyncedAt:          now,
		Summary:           summary,
	}, nil
}

// Pull fetches the configured Git branch and returns the sanitized remote settings & plugins.
func (e *Engine) Pull(ctx context.Context, cfg Config) (SyncResult, error) {
	cfg = cfg.Normalize()
	if err := e.ensureRepo(ctx, cfg); err != nil {
		return SyncResult{}, err
	}
	hasRemote, err := e.fetchRemoteBranch(ctx, cfg.Branch)
	if err != nil {
		return SyncResult{}, err
	}
	if !hasRemote {
		return SyncResult{
			PulledSettings: map[string]json.RawMessage{},
			SyncedAt:       e.now(),
			Summary:        "remote branch empty",
		}, nil
	}
	conflicts := 0
	if !e.hasHeadCommit(ctx) {
		if _, err := e.git(ctx, e.WorkDir, "checkout", "-B", cfg.Branch, "FETCH_HEAD"); err != nil {
			return SyncResult{}, err
		}
	} else {
		if _, err := e.git(ctx, e.WorkDir, "merge", "--ff-only", "FETCH_HEAD"); err != nil {
			if _, merr := e.git(ctx, e.WorkDir, "merge", "--no-edit", "FETCH_HEAD"); merr != nil {
				conflicts++
				_, _ = e.git(ctx, e.WorkDir, "merge", "--abort")
				if _, rerr := e.git(ctx, e.WorkDir, "reset", "--hard", "FETCH_HEAD"); rerr != nil {
					return SyncResult{}, rerr
				}
			}
		}
	}
	settings, plugins, hasPlugins, err := e.readPayload(cfg.SyncPlugins)
	if err != nil {
		return SyncResult{}, err
	}
	return SyncResult{
		PulledSettings:    settings,
		PulledPlugins:     plugins,
		HasPulledPlugins:  hasPlugins,
		Pulled:            true,
		ConflictsResolved: conflicts,
		CommitSHA:         e.headSHA(ctx),
		SyncedAt:          e.now(),
		Summary:           fmt.Sprintf("pulled %d settings", len(settings)),
	}, nil
}

// SyncNow performs a bidirectional key-level merge between local settings/plugins
// and the remote Git branch, recovering cleanly from any Git merge conflicts.
func (e *Engine) SyncNow(ctx context.Context, cfg Config, localSettings map[string]json.RawMessage, localPlugins []PluginEntry) (SyncResult, error) {
	cfg = cfg.Normalize()
	if err := e.ensureRepo(ctx, cfg); err != nil {
		return SyncResult{}, err
	}
	hasRemote, err := e.fetchRemoteBranch(ctx, cfg.Branch)
	if err != nil {
		return SyncResult{}, err
	}

	filteredLocal := FilterSyncSettings(localSettings)
	mergedSettings := maps.Clone(filteredLocal)
	if mergedSettings == nil {
		mergedSettings = map[string]json.RawMessage{}
	}
	mergedPlugins := normalizePlugins(localPlugins)
	hasMergedPlugins := cfg.SyncPlugins
	conflicts := 0
	pulled := false

	if hasRemote {
		// Read remote payload before mutating working tree.
		var remoteSettings map[string]json.RawMessage
		if rawBytes, ok := e.readJSONFromRef(ctx, "FETCH_HEAD", settingsFile); ok && len(bytes.TrimSpace(rawBytes)) > 0 {
			if err := json.Unmarshal(rawBytes, &remoteSettings); err == nil {
				remoteSettings = FilterSyncSettings(remoteSettings)
			}
		}
		var remotePlugins []PluginEntry
		if cfg.SyncPlugins {
			if rawBytes, ok := e.readJSONFromRef(ctx, "FETCH_HEAD", pluginsFile); ok && len(bytes.TrimSpace(rawBytes)) > 0 {
				if err := json.Unmarshal(rawBytes, &remotePlugins); err == nil {
					remotePlugins = normalizePlugins(remotePlugins)
				}
			}
		}

		// Bring local HEAD in sync with FETCH_HEAD safely.
		if !e.hasHeadCommit(ctx) {
			if _, err := e.git(ctx, e.WorkDir, "checkout", "-B", cfg.Branch, "FETCH_HEAD"); err != nil {
				return SyncResult{}, err
			}
		} else {
			if _, err := e.git(ctx, e.WorkDir, "merge", "--no-edit", "FETCH_HEAD"); err != nil {
				conflicts++
				_, _ = e.git(ctx, e.WorkDir, "merge", "--abort")
				if _, rerr := e.git(ctx, e.WorkDir, "reset", "--hard", "FETCH_HEAD"); rerr != nil {
					return SyncResult{}, rerr
				}
			}
		}

		// Merge remote keys that are absent locally, and detect divergent values.
		for k, rv := range remoteSettings {
			lv, exists := mergedSettings[k]
			if !exists {
				mergedSettings[k] = rv
				pulled = true
			} else if !bytes.Equal(bytes.TrimSpace(lv), bytes.TrimSpace(rv)) {
				// Local wins for active workstation edits; count key conflict resolved.
				conflicts++
			}
		}
		if cfg.SyncPlugins && len(remotePlugins) > 0 {
			byID := make(map[string]PluginEntry, len(mergedPlugins)+len(remotePlugins))
			for _, p := range remotePlugins {
				byID[p.ID] = p
			}
			for _, p := range mergedPlugins {
				byID[p.ID] = p
			}
			mergedPlugins = make([]PluginEntry, 0, len(byID))
			for _, p := range byID {
				mergedPlugins = append(mergedPlugins, p)
			}
			mergedPlugins = normalizePlugins(mergedPlugins)
			if !slices.Equal(mergedPlugins, normalizePlugins(localPlugins)) {
				pulled = true
			}
		}
	}

	if err := e.writePayload(mergedSettings, mergedPlugins, cfg.SyncPlugins); err != nil {
		return SyncResult{}, err
	}
	committed, err := e.commitIfDirty(ctx, "Sync NativeIDEA settings")
	if err != nil {
		return SyncResult{}, err
	}
	pushed := false
	if committed || !hasRemote {
		if _, err := e.git(ctx, e.WorkDir, "push", "-u", "origin", "HEAD:refs/heads/"+cfg.Branch); err != nil {
			return SyncResult{}, err
		}
		pushed = true
	}

	summary := "up to date"
	switch {
	case pushed && pulled:
		summary = fmt.Sprintf("merged & pushed (%d settings)", len(mergedSettings))
	case pushed:
		summary = fmt.Sprintf("pushed %d settings", len(mergedSettings))
	case pulled:
		summary = fmt.Sprintf("pulled %d settings", len(mergedSettings))
	}
	if conflicts > 0 {
		summary += fmt.Sprintf(", %d conflict(s) resolved", conflicts)
	}

	return SyncResult{
		PulledSettings:    mergedSettings,
		PulledPlugins:     mergedPlugins,
		HasPulledPlugins:  hasMergedPlugins,
		Pushed:            pushed,
		Pulled:            pulled,
		ConflictsResolved: conflicts,
		CommitSHA:         e.headSHA(ctx),
		SyncedAt:          e.now(),
		Summary:           summary,
	}, nil
}
