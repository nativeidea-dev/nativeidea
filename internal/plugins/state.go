package plugins

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

const stateFileName = "state.json"

// PluginSource identifies how a plugin was installed or discovered.
type PluginSource string

const (
	SourceMarketplace PluginSource = "marketplace"
	SourceLocal       PluginSource = "local"
	SourceLinked      PluginSource = "linked"
	SourceProject     PluginSource = "project"
)

// PendingAction records deferred lifecycle transitions for resident plugins
// whose native module cannot be unmapped until IDE restart.
const (
	PendingNone     = ""
	PendingActivate = "activate"
	PendingRemove   = "remove"
)

// PluginState is the persisted record for one installed or linked plugin.
type PluginState struct {
	ID              string       `json:"id"`
	ActiveVersion   string       `json:"activeVersion"`
	PreviousVersion string       `json:"previousVersion,omitempty"`
	Enabled         bool         `json:"enabled"`
	BootPending     bool         `json:"bootPending,omitempty"`
	PendingAction   string       `json:"pendingAction,omitempty"`
	PendingVersion  string       `json:"pendingVersion,omitempty"`
	Source          PluginSource `json:"source"`
	LinkedDir       string       `json:"linkedDir,omitempty"`
	TrustTier       TrustTier    `json:"trustTier"`
	PackageSHA256   string       `json:"packageSha256,omitempty"`
	ArtifactSHA256  string       `json:"artifactSha256,omitempty"`
	LastError       string       `json:"lastError,omitempty"`
	RevokedReason   string       `json:"revokedReason,omitempty"`
	InstalledAt     time.Time    `json:"installedAt,omitempty"`
	UpdatedAt       time.Time    `json:"updatedAt,omitempty"`
}

// RegistryState is persisted as JSON under <pluginsRoot>/state.json.
type RegistryState struct {
	SchemaVersion int                    `json:"schemaVersion"`
	Plugins       map[string]PluginState `json:"plugins"`
}

func loadRegistryState(rootDir string) (RegistryState, error) {
	st := RegistryState{
		SchemaVersion: 1,
		Plugins:       make(map[string]PluginState),
	}
	path := filepath.Join(rootDir, stateFileName)
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return st, nil
		}
		return st, err
	}
	if err := json.Unmarshal(data, &st); err != nil {
		return st, err
	}
	if st.Plugins == nil {
		st.Plugins = make(map[string]PluginState)
	}
	if st.SchemaVersion == 0 {
		st.SchemaVersion = 1
	}
	return st, nil
}

func saveRegistryState(rootDir string, st RegistryState) error {
	if err := os.MkdirAll(rootDir, 0o755); err != nil {
		return err
	}
	if st.SchemaVersion == 0 {
		st.SchemaVersion = 1
	}
	if st.Plugins == nil {
		st.Plugins = make(map[string]PluginState)
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp := filepath.Join(rootDir, stateFileName+".tmp")
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(rootDir, stateFileName))
}
