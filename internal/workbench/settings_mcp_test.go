package workbench

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"

	"github.com/nativeidea-dev/nativeidea/locales"
)

func TestMCPServerSettingsBackwardCompatAndRemovedFromUI(t *testing.T) {
	cleaned := filepath.Clean("projects/../projects")
	prefs := normalizeMCPServerSettings(mcpServerSettings{
		Address:                "  ",
		Port:                   0,
		AgentTabLimit:          0,
		AgentArchiveLimit:      0,
		BackgroundMode:         99,
		BackgroundPaths:        []string{" projects/../projects ", "projects", "", "projects/./", "other/./project", "other/project"},
		BackgroundIdleMinutes:  -1,
		BackgroundProjectLimit: 0,
	})
	if prefs.Address != defaultMCPAddress || prefs.Port != defaultMCPPort ||
		prefs.AgentTabLimit != defaultMCPAgentTabLimit || prefs.AgentArchiveLimit != defaultMCPArchiveLimit ||
		prefs.BackgroundMode != mcpBackgroundOff || prefs.BackgroundIdleMinutes != 0 || prefs.BackgroundProjectLimit != 1 {
		t.Fatalf("normalized MCP defaults = %#v", prefs)
	}
	if !slices.Equal(prefs.BackgroundPaths, []string{cleaned, filepath.Clean("other/project")}) {
		t.Fatalf("normalized background paths = %#v", prefs.BackgroundPaths)
	}

	// Persisted config JSON from earlier builds must continue unmarshaling cleanly.
	raw := []byte(`{"Enabled":true,"Address":"0.0.0.0","FixedPort":true,"Port":4000,"BackgroundMode":1}`)
	var loaded mcpServerSettings
	if err := json.Unmarshal(raw, &loaded); err != nil {
		t.Fatalf("unmarshal legacy mcpServerSettings: %v", err)
	}
	loaded = normalizeMCPServerSettings(loaded)
	if !loaded.Enabled || loaded.Address != "0.0.0.0" || loaded.Port != 4000 || loaded.BackgroundMode != mcpBackgroundTrusted {
		t.Fatalf("loaded legacy MCP settings = %#v", loaded)
	}

	// Agents and IDE MCP Server must not appear in the Settings navigation or search index.
	for _, lang := range []string{"en", "zh-Hans"} {
		tr := locales.In(lang)
		for _, query := range []string{"", "agents", "智能体", "mcp", "IDE MCP Server", "background project"} {
			sections := settingsSections(tr, query, true, fileIconThemeSettings{}, actionCatalog{})
			if findSettingsTreeItem(sections, "agents") != nil || settingsContainsPage(sections, mcpServerSettingsPage) {
				t.Fatalf("lang=%s query=%q unexpectedly included Agents/MCP in Settings tree", lang, query)
			}
		}
	}
}
