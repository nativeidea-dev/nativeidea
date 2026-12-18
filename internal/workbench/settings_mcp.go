package workbench

import (
	"path/filepath"
	"slices"
	"strings"
)

const mcpServerSettingsPage = "agents.mcpServer"

type mcpBackgroundMode uint8

const (
	mcpBackgroundOff mcpBackgroundMode = iota
	mcpBackgroundTrusted
	mcpBackgroundListed
)

const (
	defaultMCPAddress       = "127.0.0.1"
	defaultMCPPort          = 26371
	defaultMCPAgentTabLimit = 20
	defaultMCPArchiveLimit  = 50
	maxMCPPort              = 65535
	maxMCPBackgroundIdle    = 1440
	maxMCPProjectLimit      = 32
)

// mcpServerSettings is retained so persisted user configs written by earlier
// builds continue to load cleanly while AI Agents / MCP UI is deferred.
type mcpServerSettings struct {
	Enabled                bool
	RunWithoutConfirmation bool
	Address                string
	FixedPort              bool
	Port                   int
	FixedToken             bool
	AgentTabLimit          int
	AgentArchiveLimit      int
	BackgroundMode         mcpBackgroundMode
	BackgroundPaths        []string
	BackgroundIdleMinutes  int
	BackgroundProjectLimit int
}

var defaultMCPServerSettings = mcpServerSettings{
	Address:                defaultMCPAddress,
	Port:                   defaultMCPPort,
	AgentTabLimit:          defaultMCPAgentTabLimit,
	AgentArchiveLimit:      defaultMCPArchiveLimit,
	BackgroundMode:         mcpBackgroundOff,
	BackgroundProjectLimit: 1,
}

func normalizeMCPServerSettings(p mcpServerSettings) mcpServerSettings {
	p.Address = strings.TrimSpace(p.Address)
	if p.Address == "" {
		p.Address = defaultMCPAddress
	}
	p.Port = min(maxMCPPort, max(1, p.Port))
	if p.Port == 1 && !p.FixedPort {
		p.Port = defaultMCPPort
	}
	if p.AgentTabLimit <= 0 {
		p.AgentTabLimit = defaultMCPAgentTabLimit
	} else {
		p.AgentTabLimit = min(10_000, p.AgentTabLimit)
	}
	if p.AgentArchiveLimit <= 0 {
		p.AgentArchiveLimit = defaultMCPArchiveLimit
	} else {
		p.AgentArchiveLimit = min(10_000, p.AgentArchiveLimit)
	}
	if p.BackgroundMode > mcpBackgroundListed {
		p.BackgroundMode = mcpBackgroundOff
	}
	p.BackgroundIdleMinutes = min(maxMCPBackgroundIdle, max(0, p.BackgroundIdleMinutes))
	p.BackgroundProjectLimit = min(maxMCPProjectLimit, max(1, p.BackgroundProjectLimit))
	paths := make([]string, 0, len(p.BackgroundPaths))
	for _, path := range p.BackgroundPaths {
		path = strings.TrimSpace(path)
		if path == "" {
			continue
		}
		path = filepath.Clean(path)
		if !slices.Contains(paths, path) {
			paths = append(paths, path)
		}
	}
	p.BackgroundPaths = paths
	return p
}
