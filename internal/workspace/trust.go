package workspace

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
)

var ErrRestricted = errors.New("project commands and tools are disabled in Restricted Mode")

// TrustDecisions belongs to application storage outside every project.
type TrustDecisions struct {
	Initialized bool
	Projects    map[string]bool
	Locations   []string
}

func (d TrustDecisions) Decision(root string) (trusted, decided bool) {
	if value, ok := d.Projects[root]; ok {
		return value, true
	}
	for _, location := range d.Locations {
		if relative, err := filepath.Rel(location, root); err == nil && filepath.IsLocal(relative) {
			return true, true
		}
	}
	return false, false
}

func (d *TrustDecisions) SetProject(root string, trusted bool) {
	d.Projects = maps.Clone(d.Projects)
	if d.Projects == nil {
		d.Projects = make(map[string]bool)
	}
	d.Projects[root] = trusted
	d.Initialized = true
}

func (d *TrustDecisions) AddLocation(path string) {
	if !slices.Contains(d.Locations, path) {
		d.Locations = append(slices.Clone(d.Locations), path)
	}
}

func (d *TrustDecisions) RemoveLocation(path string) {
	if i := slices.Index(d.Locations, path); i >= 0 {
		d.Locations = slices.Delete(slices.Clone(d.Locations), i, i+1)
	}
}

func (f *Folder) CanonicalPath() (string, error) {
	path, err := filepath.EvalSymlinks(f.Path)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !os.SameFile(info, f.project.info) {
		return "", ErrChanged
	}
	return path, nil
}

func (f *Folder) SetRestricted(restricted bool) { f.project.rootOwner().restricted.Store(restricted) }

func (f *Folder) RequireTrust() error {
	if f.project.rootOwner().restricted.Load() {
		return ErrRestricted
	}
	return nil
}
