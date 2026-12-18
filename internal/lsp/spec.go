package lsp

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

// ServerRole distinguishes mutually exclusive primary servers from coexisting auxiliary servers.
type ServerRole string

const (
	RolePrimary   ServerRole = "primary"
	RoleAuxiliary ServerRole = "auxiliary"
)

// CapabilityMask restricts which capabilities a server is allowed to handle.
// If Allow is non-empty, only capabilities in Allow are permitted.
// Any capability in Deny is always excluded.
type CapabilityMask struct {
	Allow []Capability `json:"allow,omitempty"`
	Deny  []Capability `json:"deny,omitempty"`
}

// Permits reports whether cap passes the allow/deny mask.
func (m CapabilityMask) Permits(cap Capability) bool {
	if slices.Contains(m.Deny, cap) {
		return false
	}
	if len(m.Allow) > 0 {
		return slices.Contains(m.Allow, cap)
	}
	return true
}

// MarkerRule detects high-confidence project markers for server selection or activation.
type MarkerRule struct {
	// File is a project-root-relative filename (e.g. "deno.json", "pyproject.toml").
	File string `json:"file"`
	// Contains, when non-empty, requires the file content to contain this substring
	// (e.g. "[tool.ruff]" inside pyproject.toml).
	Contains string `json:"contains,omitempty"`
	// Reason is a human-readable explanation recorded when this marker matches.
	Reason string `json:"reason,omitempty"`
}

// ServerSpec declaratively defines a built-in or user-defined custom language server.
type ServerSpec struct {
	ID                 string         `json:"id"`
	Name               string         `json:"name"`
	Languages          []string       `json:"languages"`
	FileTypes          []string       `json:"fileTypes,omitempty"`
	Role               ServerRole     `json:"role"`
	Command            string         `json:"command"`
	Args               []string       `json:"args,omitempty"`
	RootMarkers        []string       `json:"rootMarkers,omitempty"`
	ActivationMarkers  []MarkerRule   `json:"activationMarkers,omitempty"`
	InitOptions        map[string]any `json:"initOptions,omitempty"`
	Capabilities       CapabilityMask `json:"capabilities,omitempty"`
	Priority           int            `json:"priority,omitempty"`
	Custom             bool           `json:"custom,omitempty"`
	ToolID             string         `json:"toolId,omitempty"`
	ManagedInstallable bool           `json:"managedInstallable,omitempty"`
}

// MatchesLanguage reports whether the spec applies to a language ID or file path.
func (s ServerSpec) MatchesLanguage(languageID, relPath string) bool {
	if languageID != "" {
		for _, lang := range s.Languages {
			if strings.EqualFold(strings.TrimSpace(lang), languageID) {
				return true
			}
		}
	}
	if relPath != "" && len(s.FileTypes) > 0 {
		base := filepath.Base(relPath)
		ext := strings.ToLower(filepath.Ext(base))
		for _, pat := range s.FileTypes {
			pat = strings.TrimSpace(pat)
			if pat == "" {
				continue
			}
			if strings.EqualFold(pat, ext) || strings.EqualFold(pat, "."+ext) {
				return true
			}
			if ok, _ := filepath.Match(strings.ToLower(pat), strings.ToLower(base)); ok {
				return true
			}
		}
	}
	return false
}

// Validate checks that a ServerSpec has the minimum required fields.
func (s ServerSpec) Validate() error {
	if strings.TrimSpace(s.ID) == "" {
		return fmt.Errorf("%w: missing server ID", ErrInvalidSpec)
	}
	if strings.TrimSpace(s.Name) == "" {
		return fmt.Errorf("%w: missing server name", ErrInvalidSpec)
	}
	if strings.TrimSpace(s.Command) == "" && strings.TrimSpace(s.ToolID) == "" {
		return fmt.Errorf("%w: missing command", ErrInvalidSpec)
	}
	if len(s.Languages) == 0 && len(s.FileTypes) == 0 {
		return fmt.Errorf("%w: at least one language or file type is required", ErrInvalidSpec)
	}
	if s.Role != "" && s.Role != RolePrimary && s.Role != RoleAuxiliary {
		return fmt.Errorf("%w: unknown role %q", ErrInvalidSpec, s.Role)
	}
	return nil
}

// Normalize returns a cleaned copy of ServerSpec with safe defaults.
func (s ServerSpec) Normalize() ServerSpec {
	out := s
	out.ID = strings.TrimSpace(out.ID)
	out.Name = strings.TrimSpace(out.Name)
	out.Command = strings.TrimSpace(out.Command)
	out.ToolID = strings.TrimSpace(out.ToolID)
	if out.Role == "" {
		out.Role = RolePrimary
	}
	out.Languages = cleanStringSlice(out.Languages)
	out.FileTypes = cleanStringSlice(out.FileTypes)
	out.RootMarkers = cleanStringSlice(out.RootMarkers)
	if len(out.Args) > 0 {
		out.Args = slices.Clone(out.Args)
	}
	out.Capabilities = CapabilityMask{
		Allow: slices.Clone(out.Capabilities.Allow),
		Deny:  slices.Clone(out.Capabilities.Deny),
	}
	if len(out.ActivationMarkers) > 0 {
		out.ActivationMarkers = slices.Clone(out.ActivationMarkers)
	}
	if out.InitOptions != nil {
		copied := make(map[string]any, len(out.InitOptions))
		for k, v := range out.InitOptions {
			copied[k] = v
		}
		out.InitOptions = copied
	}
	return out
}

func cleanStringSlice(in []string) []string {
	var out []string
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}
