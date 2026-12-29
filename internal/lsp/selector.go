package lsp

import (
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/nativeidea-dev/nativeidea/internal/toolchain"
)

// ServerConfig holds user/project configuration for an individual server ID.
type ServerConfig struct {
	Disabled      *bool                    `json:"disabled,omitempty"`
	Mode          toolchain.ResolutionMode `json:"mode,omitempty"`
	CustomPath    string                   `json:"customPath,omitempty"`
	PinnedVersion string                   `json:"pinnedVersion,omitempty"`
}

// SelectionRequest supplies all inputs needed for deterministic multi-LSP selection.
type SelectionRequest struct {
	LanguageID  string
	FilePath    string
	ProjectRoot string
	// MarkerRoots lists optional additional subproject/submodule directories
	// (discovered during workspace scan) to evaluate ActivationMarkers against.
	MarkerRoots []string
	Catalog     []ServerSpec

	// Explicit Primary overrides keyed by languageID -> serverID.
	ProjectPrimary map[string]string
	GlobalPrimary  map[string]string

	// Per-server enable/disable and custom path overrides.
	ProjectOverrides map[string]ServerConfig
	GlobalOverrides  map[string]ServerConfig

	// Resolver resolves a ServerSpec's executable and provenance.
	Resolver func(spec ServerSpec, opts toolchain.ResolveOptions) toolchain.Resolution

	// MatchMarkers optionally overrides marker evaluation (for example, to
	// cache filesystem probes per project revision on the UI thread).
	MatchMarkers func(projectRoot string, markers []MarkerRule) (string, bool)
}

// SelectionEntry records a candidate server's selection outcome and human-readable reason.
type SelectionEntry struct {
	Spec       ServerSpec           `json:"spec"`
	Resolution toolchain.Resolution `json:"resolution"`
	Active     bool                 `json:"active"`
	Disabled   bool                 `json:"disabled"`
	Missing    bool                 `json:"missing"`
	Reason     string               `json:"reason"`
}

// SelectionPlan is the deterministic result of evaluating multi-LSP rules for a language/file.
type SelectionPlan struct {
	LanguageID  string           `json:"languageId"`
	Primary     *SelectionEntry  `json:"primary,omitempty"`
	Auxiliaries []SelectionEntry `json:"auxiliaries,omitempty"`
	Candidates  []SelectionEntry `json:"candidates,omitempty"`
}

// ActiveServers returns the active Primary (first, if any and found) followed by active Auxiliaries.
func (p SelectionPlan) ActiveServers() []SelectionEntry {
	var out []SelectionEntry
	if p.Primary != nil && p.Primary.Active {
		out = append(out, *p.Primary)
	}
	for _, aux := range p.Auxiliaries {
		if aux.Active {
			out = append(out, aux)
		}
	}
	return out
}

// SelectServers evaluates the deterministic Primary selection chain (mutually exclusive:
// at most 1 active primary per language/root) and coexisting Auxiliary activation rules.
func SelectServers(req SelectionRequest) SelectionPlan {
	plan := SelectionPlan{LanguageID: req.LanguageID}
	var primaries []SelectionEntry
	var auxiliaries []SelectionEntry

	for _, raw := range req.Catalog {
		if !raw.MatchesLanguage(req.LanguageID, req.FilePath) {
			continue
		}
		spec := raw.Normalize()
		disabled, resolveOpts := effectiveServerConfig(spec.ID, req)
		var res toolchain.Resolution
		if req.Resolver != nil {
			res = req.Resolver(spec, resolveOpts)
		}
		entry := SelectionEntry{
			Spec:       spec,
			Resolution: res,
			Disabled:   disabled,
			Missing:    !res.Found,
		}
		if spec.Role == RoleAuxiliary {
			auxiliaries = append(auxiliaries, entry)
		} else {
			primaries = append(primaries, entry)
		}
	}

	// Sort primaries deterministically by descending Priority, then ID.
	sort.SliceStable(primaries, func(i, j int) bool {
		if primaries[i].Spec.Priority != primaries[j].Spec.Priority {
			return primaries[i].Spec.Priority > primaries[j].Spec.Priority
		}
		return primaries[i].Spec.ID < primaries[j].Spec.ID
	})

	// Deterministic Primary Selection Chain (at most 1 active primary):
	// 1. Project-scoped explicit selection override
	// 2. High-confidence project marker detection
	// 3. Global user preference
	// 4. Built-in priority order preferring already-installed binary before top managed default.
	chosenIdx := -1
	chosenReason := ""

	if targetID := strings.TrimSpace(req.ProjectPrimary[req.LanguageID]); targetID != "" {
		if idx := findEnabledCandidate(primaries, targetID); idx >= 0 {
			chosenIdx = idx
			chosenReason = "Project override"
		}
	}
	matchMarkers := req.MatchMarkers
	if matchMarkers == nil {
		matchMarkers = matchActivationMarkers
	}
	if chosenIdx < 0 && req.ProjectRoot != "" {
		for i := range primaries {
			if primaries[i].Disabled {
				continue
			}
			if reason, ok := matchMarkers(req.ProjectRoot, primaries[i].Spec.ActivationMarkers); ok {
				chosenIdx = i
				chosenReason = reason
				break
			}
		}
	}
	if chosenIdx < 0 {
		if targetID := strings.TrimSpace(req.GlobalPrimary[req.LanguageID]); targetID != "" {
			if idx := findEnabledCandidate(primaries, targetID); idx >= 0 {
				chosenIdx = idx
				chosenReason = "Global preference"
			}
		}
	}
	if chosenIdx < 0 {
		// Prefer already-installed (project-env / PATH / IDE-managed / custom) by priority.
		for i := range primaries {
			if primaries[i].Disabled {
				continue
			}
			if primaries[i].Resolution.Found {
				chosenIdx = i
				chosenReason = resolutionSelectionReason(primaries[i].Resolution)
				break
			}
		}
	}
	if chosenIdx < 0 {
		// Fall back to top enabled managed/built-in default so missing-LSP prompt can offer install.
		for i := range primaries {
			if primaries[i].Disabled {
				continue
			}
			chosenIdx = i
			chosenReason = "Default (not installed)"
			break
		}
	}

	for i := range primaries {
		if primaries[i].Disabled {
			primaries[i].Reason = "Disabled"
			continue
		}
		if i == chosenIdx {
			primaries[i].Active = true
			primaries[i].Reason = chosenReason
			copied := primaries[i]
			plan.Primary = &copied
		} else if primaries[i].Resolution.Found {
			primaries[i].Reason = "Available (" + resolutionSelectionReason(primaries[i].Resolution) + ")"
		} else {
			primaries[i].Reason = "Not installed"
		}
	}

	// Sort auxiliaries deterministically by descending Priority, then ID.
	sort.SliceStable(auxiliaries, func(i, j int) bool {
		if auxiliaries[i].Spec.Priority != auxiliaries[j].Spec.Priority {
			return auxiliaries[i].Spec.Priority > auxiliaries[j].Spec.Priority
		}
		return auxiliaries[i].Spec.ID < auxiliaries[j].Spec.ID
	})

	for i := range auxiliaries {
		aux := &auxiliaries[i]
		if aux.Disabled {
			aux.Reason = "Disabled"
			continue
		}
		explicitlyEnabled := isExplicitlyEnabled(aux.Spec.ID, req)
		markerReason, markerMatched := "", false
		if len(aux.Spec.ActivationMarkers) > 0 {
			if req.ProjectRoot != "" {
				markerReason, markerMatched = matchMarkers(req.ProjectRoot, aux.Spec.ActivationMarkers)
			}
			if !markerMatched {
				for _, subRoot := range req.MarkerRoots {
					if subRoot == "" || subRoot == req.ProjectRoot {
						continue
					}
					if r, ok := matchMarkers(subRoot, aux.Spec.ActivationMarkers); ok {
						markerReason, markerMatched = r, true
						break
					}
				}
			}
		}
		switch {
		case explicitlyEnabled:
			aux.Active = true
			aux.Reason = explicitEnableReason(aux.Spec.ID, req)
		case markerMatched:
			aux.Active = true
			aux.Reason = markerReason
		case len(aux.Spec.ActivationMarkers) == 0:
			aux.Active = true
			if aux.Resolution.Found {
				aux.Reason = resolutionSelectionReason(aux.Resolution)
			} else {
				aux.Reason = "Enabled"
			}
		default:
			aux.Active = false
			aux.Reason = "No matching project marker"
		}
	}
	plan.Auxiliaries = auxiliaries
	plan.Candidates = append(slices.Clone(primaries), auxiliaries...)
	return plan
}

func findEnabledCandidate(entries []SelectionEntry, serverID string) int {
	for i := range entries {
		if entries[i].Spec.ID == serverID && !entries[i].Disabled {
			return i
		}
	}
	return -1
}

func effectiveServerConfig(serverID string, req SelectionRequest) (disabled bool, opts toolchain.ResolveOptions) {
	opts.ProjectRoot = req.ProjectRoot
	if g, ok := req.GlobalOverrides[serverID]; ok {
		if g.Disabled != nil {
			disabled = *g.Disabled
		}
		if g.Mode != "" {
			opts.Mode = g.Mode
		}
		opts.GlobalCustomPath = g.CustomPath
	}
	if p, ok := req.ProjectOverrides[serverID]; ok {
		if p.Disabled != nil {
			disabled = *p.Disabled
		}
		if p.Mode != "" {
			opts.Mode = p.Mode
		}
		if p.CustomPath != "" {
			opts.ProjectCustomPath = p.CustomPath
		}
	}
	return disabled, opts
}

func isExplicitlyEnabled(serverID string, req SelectionRequest) bool {
	if p, ok := req.ProjectOverrides[serverID]; ok && p.Disabled != nil && !*p.Disabled {
		return true
	}
	if g, ok := req.GlobalOverrides[serverID]; ok && g.Disabled != nil && !*g.Disabled {
		return true
	}
	return false
}

func explicitEnableReason(serverID string, req SelectionRequest) string {
	if p, ok := req.ProjectOverrides[serverID]; ok && p.Disabled != nil && !*p.Disabled {
		return "Enabled in project"
	}
	return "Enabled globally"
}

// MatchActivationMarker evaluates a single marker rule against projectRoot.
func MatchActivationMarker(projectRoot string, rule MarkerRule) (string, bool) {
	if rule.File == "" {
		return "", false
	}
	target := filepath.Join(projectRoot, filepath.FromSlash(rule.File))
	info, err := os.Stat(target)
	if err != nil || info.IsDir() {
		return "", false
	}
	if rule.Contains != "" {
		// Cap marker file reads at 1 MiB.
		data, err := os.ReadFile(target)
		if err != nil || len(data) > 1<<20 {
			return "", false
		}
		if !strings.Contains(string(data), rule.Contains) {
			return "", false
		}
	}
	if rule.Reason != "" {
		return rule.Reason, true
	}
	if rule.Contains != "" {
		return "Matched " + rule.File + " " + rule.Contains, true
	}
	return "Matched " + rule.File, true
}

func matchActivationMarkers(projectRoot string, markers []MarkerRule) (string, bool) {
	for _, rule := range markers {
		if reason, ok := MatchActivationMarker(projectRoot, rule); ok {
			return reason, true
		}
	}
	return "", false
}

func resolutionSelectionReason(res toolchain.Resolution) string {
	if res.Reason != "" {
		return res.Reason
	}
	switch res.Source {
	case toolchain.SourceProjectEnv:
		return "Detected in project environment"
	case toolchain.SourceIDEManaged:
		return "IDE-managed"
	case toolchain.SourceSystemPATH:
		return "Found on PATH"
	case toolchain.SourceCustom:
		return "Custom path"
	default:
		return "Default"
	}
}
