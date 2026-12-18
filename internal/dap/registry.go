package dap

import (
	"fmt"
	"slices"
	"strings"
	"sync"
)

// Registry stores declarative AdapterSpecs and resolves them by ID or language.
type Registry struct {
	mu    sync.RWMutex
	order []string
	byID  map[string]AdapterSpec
}

// NewRegistry builds a Registry from specs, validating and normalizing each entry.
func NewRegistry(specs ...AdapterSpec) (*Registry, error) {
	r := &Registry{
		byID: make(map[string]AdapterSpec, len(specs)),
	}
	for _, spec := range specs {
		if err := r.Register(spec); err != nil {
			return nil, err
		}
	}
	return r, nil
}

// DefaultRegistry returns a Registry populated with all built-in DebugAdapter specs.
func DefaultRegistry() *Registry {
	r, err := NewRegistry(DefaultAdapters()...)
	if err != nil {
		panic(fmt.Sprintf("internal/dap: invalid built-in adapter catalog: %v", err))
	}
	return r
}

// Register adds or replaces an AdapterSpec in the registry.
func (r *Registry) Register(spec AdapterSpec) error {
	spec = spec.Normalize()
	if err := spec.Validate(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.byID[spec.ID]; !exists {
		r.order = append(r.order, spec.ID)
	}
	r.byID[spec.ID] = spec
	return nil
}

// ByID looks up an AdapterSpec by its unique ID.
func (r *Registry) ByID(id string) (AdapterSpec, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	spec, ok := r.byID[strings.TrimSpace(id)]
	return spec, ok
}

// ForLanguage returns the first registered AdapterSpec matching languageID.
func (r *Registry) ForLanguage(languageID string) (AdapterSpec, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, id := range r.order {
		spec := r.byID[id]
		if spec.MatchesLanguage(languageID) {
			return spec, true
		}
	}
	return AdapterSpec{}, false
}

// AllForLanguage returns every registered AdapterSpec matching languageID.
func (r *Registry) AllForLanguage(languageID string) []AdapterSpec {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []AdapterSpec
	for _, id := range r.order {
		spec := r.byID[id]
		if spec.MatchesLanguage(languageID) {
			out = append(out, spec)
		}
	}
	return out
}

// Specs returns all registered AdapterSpecs in registration order.
func (r *Registry) Specs() []AdapterSpec {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]AdapterSpec, 0, len(r.order))
	for _, id := range r.order {
		out = append(out, r.byID[id])
	}
	return out
}

// BuildArgs delegates to the matching adapter's launch or attach argument builder.
func (s AdapterSpec) BuildArgs(opts LaunchOptions) (adapterID, requestType string, args map[string]any, err error) {
	mode := strings.ToLower(strings.TrimSpace(opts.Mode))
	if mode == "attach" || mode == "remote" {
		if s.BuildAttachArgs == nil {
			return "", "", nil, fmt.Errorf("%w: %s does not support attach", ErrUnsupportedMode, s.ID)
		}
		return s.BuildAttachArgs(opts)
	}
	if s.BuildLaunchArgs == nil {
		return "", "", nil, fmt.Errorf("%w: %s does not support launch", ErrUnsupportedMode, s.ID)
	}
	return s.BuildLaunchArgs(opts)
}

// AllToolIDs returns the primary ToolID followed by any FallbackToolIDs.
func (s AdapterSpec) AllToolIDs() []string {
	out := make([]string, 0, 1+len(s.FallbackToolIDs))
	if s.ToolID != "" {
		out = append(out, s.ToolID)
	}
	for _, fb := range s.FallbackToolIDs {
		if fb != "" && !slices.Contains(out, fb) {
			out = append(out, fb)
		}
	}
	return out
}
