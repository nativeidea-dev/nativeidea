package toolchain

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// isSymlinkOrJunction reports whether path is a POSIX symbolic link or a
// Windows reparse point / directory junction.
func isSymlinkOrJunction(path string) (bool, error) {
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return true, nil
	}
	// On Windows, directory junctions may report ModeIrregular or be readable via
	// os.Readlink even when ModeSymlink is not set on older filesystems.
	if _, linkErr := os.Readlink(path); linkErr == nil {
		return true, nil
	}
	return false, nil
}

// isRootEntrySymlinkOrJunction checks whether name inside root is a symlink or junction.
func isRootEntrySymlinkOrJunction(root *os.Root, name string) (bool, os.FileInfo, error) {
	info, err := root.Lstat(name)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil, nil
		}
		return false, nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return true, info, nil
	}
	if _, linkErr := root.Readlink(name); linkErr == nil {
		return true, info, nil
	}
	return false, info, nil
}

func isAllowedOSSystemRootSymlink(p string) bool {
	if runtime.GOOS != "darwin" {
		return false
	}
	clean := filepath.Clean(p)
	return clean == "/var" || clean == "/tmp" || clean == "/etc"
}

// validateManagedRootAncestors walks every existing ancestor component from
// toolsDir all the way up to the filesystem root, rejecting any symlink or
// Windows junction (other than standard macOS root aliases /var, /tmp, /etc)
// so no upper ancestor redirect can send managed state or files outside the
// intended directory tree.
func validateManagedRootAncestors(toolsDir string) error {
	cleanTools := filepath.Clean(toolsDir)
	if cleanTools == "" || !filepath.IsAbs(cleanTools) {
		return ErrInvalidToolsDir
	}
	appDataDir := filepath.Dir(cleanTools)

	// Walk every ancestor component up to the filesystem root and reject any
	// existing symlink/junction (excluding macOS /var, /tmp, /etc OS aliases).
	probe := cleanTools
	for {
		info, err := os.Lstat(probe)
		if err == nil {
			isSym := info.Mode()&os.ModeSymlink != 0
			if !isSym {
				if _, linkErr := os.Readlink(probe); linkErr == nil {
					isSym = true
				}
			}
			if isSym && !isAllowedOSSystemRootSymlink(probe) {
				return fmt.Errorf("%w: managed tools path ancestor %q is a symbolic link or junction", ErrUnsafeToolBoundary, probe)
			}
			if !isSym && !info.IsDir() {
				return fmt.Errorf("%w: managed tools path ancestor %q is not a directory", ErrUnsafeToolBoundary, probe)
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		parent := filepath.Dir(probe)
		if parent == probe {
			break
		}
		probe = parent
	}

	// Also verify canonical resolution of toolsDir (when existing) remains inside
	// the canonical appDataDir.
	if _, err := os.Lstat(cleanTools); err == nil {
		canonApp, err1 := filepath.EvalSymlinks(appDataDir)
		canonTools, err2 := filepath.EvalSymlinks(cleanTools)
		if err1 == nil && err2 == nil {
			want := filepath.Join(filepath.Clean(canonApp), filepath.Base(cleanTools))
			if filepath.Clean(canonTools) != filepath.Clean(want) {
				return fmt.Errorf("%w: managed tools root %q resolves outside %q", ErrUnsafeToolBoundary, cleanTools, appDataDir)
			}
		}
	}
	return nil
}

// openManagedToolsRoot validates toolsDir boundaries (rejecting symlinks and
// junctions on the parent or root) and returns a confined *os.Root handle.
func openManagedToolsRoot(toolsDir string, create bool) (*os.Root, string, error) {
	if err := validateManagedRootAncestors(toolsDir); err != nil {
		return nil, "", err
	}
	cleanTools := filepath.Clean(toolsDir)
	if create {
		if err := os.MkdirAll(cleanTools, 0o755); err != nil {
			return nil, "", err
		}
		// Re-validate after creation in case of concurrent races.
		if err := validateManagedRootAncestors(cleanTools); err != nil {
			return nil, "", err
		}
	}
	root, err := os.OpenRoot(cleanTools)
	if err != nil {
		return nil, "", err
	}
	canonTools, err := filepath.EvalSymlinks(cleanTools)
	if err != nil {
		canonTools = cleanTools
	}
	return root, filepath.Clean(canonTools), nil
}

// openManagedToolDir opens a strictly confined *os.Root for tools/<toolID>/,
// rejecting any symlink, Windows junction, or escape outside toolsDir.
// Caller must close both returned *os.Root handles when non-nil.
func openManagedToolDir(toolsDir, toolID string, create bool) (toolsRoot *os.Root, toolRoot *os.Root, canonToolsDir string, canonToolDir string, err error) {
	if err := validateSegment(toolID); err != nil {
		return nil, nil, "", "", fmt.Errorf("%w: %q", ErrInvalidToolID, toolID)
	}
	toolsRoot, canonToolsDir, err = openManagedToolsRoot(toolsDir, create)
	if err != nil {
		return nil, nil, "", "", err
	}
	cleanupTools := true
	defer func() {
		if cleanupTools && toolsRoot != nil {
			_ = toolsRoot.Close()
		}
	}()

	sym, info, err := isRootEntrySymlinkOrJunction(toolsRoot, toolID)
	if err != nil {
		return nil, nil, "", "", err
	}
	if sym {
		return nil, nil, "", "", fmt.Errorf("%w: tool directory %q is a symlink or junction", ErrUnsafeToolBoundary, toolID)
	}
	if info == nil {
		if !create {
			return nil, nil, "", "", os.ErrNotExist
		}
		if err := toolsRoot.Mkdir(toolID, 0o755); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, nil, "", "", err
		}
		sym, info, err = isRootEntrySymlinkOrJunction(toolsRoot, toolID)
		if err != nil {
			return nil, nil, "", "", err
		}
		if sym {
			return nil, nil, "", "", fmt.Errorf("%w: tool directory %q is a symlink or junction", ErrUnsafeToolBoundary, toolID)
		}
	}
	if info == nil || !info.IsDir() {
		return nil, nil, "", "", fmt.Errorf("%w: tool directory %q is not a directory", ErrUnsafeToolBoundary, toolID)
	}

	toolRoot, err = toolsRoot.OpenRoot(toolID)
	if err != nil {
		return nil, nil, "", "", fmt.Errorf("%w: open tool root %q: %v", ErrUnsafeToolBoundary, toolID, err)
	}
	rawToolDir := filepath.Join(filepath.Clean(toolsDir), toolID)
	canonToolDir, err = filepath.EvalSymlinks(rawToolDir)
	if err != nil {
		_ = toolRoot.Close()
		return nil, nil, "", "", err
	}
	canonToolDir = filepath.Clean(canonToolDir)
	expectedToolDir := filepath.Clean(filepath.Join(canonToolsDir, toolID))
	if canonToolDir != expectedToolDir {
		_ = toolRoot.Close()
		return nil, nil, "", "", fmt.Errorf("%w: tool directory %q escaped managed root", ErrUnsafeToolBoundary, toolID)
	}
	cleanupTools = false
	return toolsRoot, toolRoot, canonToolsDir, canonToolDir, nil
}

// verifyToolSubdirSafe verifies that subName inside toolRoot (if present) is a
// real directory (not a symlink or Windows junction) whose canonical path is
// strictly filepath.Join(canonToolDir, subName).
func verifyToolSubdirSafe(toolRoot *os.Root, canonToolDir, subName string) (exists bool, err error) {
	if err := validateSegment(subName); err != nil {
		return false, fmt.Errorf("%w: %q", ErrUnsafeToolBoundary, subName)
	}
	sym, info, err := isRootEntrySymlinkOrJunction(toolRoot, subName)
	if err != nil {
		return false, err
	}
	if sym {
		return true, fmt.Errorf("%w: %q is a symlink or junction", ErrUnsafeToolBoundary, subName)
	}
	if info == nil {
		return false, nil
	}
	if !info.IsDir() {
		return true, fmt.Errorf("%w: %q is not a directory", ErrUnsafeToolBoundary, subName)
	}
	full := filepath.Join(canonToolDir, subName)
	canon, err := filepath.EvalSymlinks(full)
	if err != nil {
		return true, err
	}
	if filepath.Clean(canon) != filepath.Clean(full) {
		return true, fmt.Errorf("%w: %q resolves outside managed tool dir", ErrUnsafeToolBoundary, subName)
	}
	return true, nil
}

func readStateFromToolRoot(toolRoot *os.Root, toolID string) (ToolState, error) {
	sym, info, err := isRootEntrySymlinkOrJunction(toolRoot, "state.json")
	if err != nil {
		return ToolState{}, err
	}
	if sym {
		return ToolState{}, fmt.Errorf("%w: state.json for %s is a symlink", ErrUnsafeToolBoundary, toolID)
	}
	if info == nil {
		return ToolState{ToolID: toolID}, nil
	}
	data, err := toolRoot.ReadFile("state.json")
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ToolState{ToolID: toolID}, nil
		}
		return ToolState{}, err
	}
	var state ToolState
	if err := json.Unmarshal(data, &state); err != nil {
		return ToolState{}, fmt.Errorf("decode toolchain state for %s: %w", toolID, err)
	}
	if state.ToolID == "" {
		state.ToolID = toolID
	}
	return state, nil
}

func randomHexToken(nBytes int) string {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return "tmp"
	}
	return hex.EncodeToString(b)
}

type preparedStateFile struct {
	toolRoot *os.Root
	tmpName  string
	done     bool
}

// prepareStateFileToToolRoot performs ALL slow serialization, temp-file creation,
// write, fsync, and close BEFORE the short atomic rename critical section (P1-B).
func prepareStateFileToToolRoot(toolRoot *os.Root, state ToolState) (*preparedStateFile, error) {
	if sym, _, err := isRootEntrySymlinkOrJunction(toolRoot, "state.json"); err != nil {
		return nil, err
	} else if sym {
		return nil, fmt.Errorf("%w: state.json for %s is a symlink", ErrUnsafeToolBoundary, state.ToolID)
	}
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return nil, err
	}
	data = append(data, '\n')

	tmpName := ".state-" + randomHexToken(8) + ".tmp"
	f, err := toolRoot.OpenFile(tmpName, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = toolRoot.Remove(tmpName)
		return nil, err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = toolRoot.Remove(tmpName)
		return nil, err
	}
	if err := f.Close(); err != nil {
		_ = toolRoot.Remove(tmpName)
		return nil, err
	}
	return &preparedStateFile{toolRoot: toolRoot, tmpName: tmpName}, nil
}

// Commit performs ONLY the fast atomic rename of the pre-synced temp file to state.json.
func (p *preparedStateFile) Commit() error {
	if p == nil || p.done {
		return nil
	}
	if err := p.toolRoot.Rename(p.tmpName, "state.json"); err != nil {
		return err
	}
	p.done = true
	return nil
}

// Cleanup removes the uncommitted temp file if Commit did not succeed.
func (p *preparedStateFile) Cleanup() {
	if p == nil || p.done {
		return
	}
	p.done = true
	_ = p.toolRoot.Remove(p.tmpName)
}

func writeStateToToolRoot(toolRoot *os.Root, state ToolState) error {
	prepared, err := prepareStateFileToToolRoot(toolRoot, state)
	if err != nil {
		return err
	}
	defer prepared.Cleanup()
	return prepared.Commit()
}

const ownedMarkerFilename = ".nativeidea-owned.json"

type ownedDirMarker struct {
	ToolID      string `json:"toolId"`
	Version     string `json:"version"`
	ManagedRoot string `json:"managedRoot"`
}

func writeOwnedDirMarker(dir, canonToolsDir, toolID, version string) error {
	marker := ownedDirMarker{
		ToolID:      toolID,
		Version:     version,
		ManagedRoot: filepath.Clean(canonToolsDir),
	}
	data, err := json.Marshal(marker)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return os.WriteFile(filepath.Join(dir, ownedMarkerFilename), data, 0o600)
}

// hasValidOwnedDirMarker checks whether toolRoot/<version>/.nativeidea-owned.json
// is a regular file (never a symlink) whose contents match (toolID, version, canonToolsDir).
// This enables safe recovery when a previous install renamed the staging directory
// into place and failed or crashed before state.json was persisted, while still
// refusing to touch unowned user/external directories that happen to look like versions.
func hasValidOwnedDirMarker(toolRoot *os.Root, canonToolDir, canonToolsDir, toolID, version string) bool {
	if toolRoot == nil || validateSegment(version) != nil {
		return false
	}
	markerRel := filepath.Join(version, ownedMarkerFilename)
	sym, info, err := isRootEntrySymlinkOrJunction(toolRoot, markerRel)
	if err != nil || sym || info == nil || !info.Mode().IsRegular() {
		return false
	}
	data, err := toolRoot.ReadFile(markerRel)
	if err != nil {
		return false
	}
	var marker ownedDirMarker
	if err := json.Unmarshal(data, &marker); err != nil {
		return false
	}
	return marker.ToolID == toolID &&
		marker.Version == version &&
		filepath.Clean(marker.ManagedRoot) == filepath.Clean(canonToolsDir)
}

// isVersionOwned reports whether version directory name is owned by NativeIDEA,
// either via an explicit state.json record or via a valid internal ownership
// marker written before rename (for crash/write-failure recovery).
func isVersionOwned(toolRoot *os.Root, canonToolDir, canonToolsDir string, state ToolState, toolID, name string) bool {
	return isVersionOwnedByState(state, name) || hasValidOwnedDirMarker(toolRoot, canonToolDir, canonToolsDir, toolID, name)
}

// isVersionOwnedByState reports whether version directory name has an explicit
// NativeIDEA managed ownership record in state. Directories that merely look
// like version numbers (e.g. "1.2.3") without an ownership record return false.
func isVersionOwnedByState(state ToolState, name string) bool {
	if validateSegment(name) != nil {
		return false
	}
	if state.OwnedVersions != nil {
		if _, ok := state.OwnedVersions[name]; ok {
			return true
		}
	}
	// Preserve backward compatibility with pre-existing state.json records
	// created before OwnedVersions existed: only the exact versions explicitly
	// recorded in state.json are considered owned.
	return name == state.ActiveVersion ||
		name == state.PreviousVersion ||
		name == state.PendingVersion ||
		name == state.LastKnownGoodVersion
}

// safePruneOldVersions removes ONLY obsolete version directories strictly inside
// toolRoot that have an explicit NativeIDEA ownership record in state.OwnedVersions,
// never following symlinks/junctions, never touching unowned/unknown directories
// (even if their name looks like a version), never touching ActiveVersion,
// PreviousVersion, PendingVersion, or LastKnownGoodVersion, and never removing
// versions currently in use by any Manager sharing this directory.
// Returns the list of pruned version names so callers can drop them from OwnedVersions.
func safePruneOldVersions(toolRoot *os.Root, canonToolDir string, state ToolState, isInUse func(version string) bool) []string {
	if len(state.OwnedVersions) == 0 {
		return nil
	}
	dirFile, err := toolRoot.Open(".")
	if err != nil {
		return nil
	}
	entries, err := dirFile.ReadDir(-1)
	_ = dirFile.Close()
	if err != nil {
		return nil
	}
	var pruned []string
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || strings.HasPrefix(name, ".") {
			continue
		}
		if name == state.ActiveVersion ||
			name == state.PreviousVersion ||
			name == state.PendingVersion ||
			name == state.LastKnownGoodVersion {
			continue
		}
		if _, owned := state.OwnedVersions[name]; !owned {
			// Strictly preserve any directory not explicitly registered as owned!
			continue
		}
		if isInUse != nil && isInUse(name) {
			continue
		}
		if exists, err := verifyToolSubdirSafe(toolRoot, canonToolDir, name); err != nil || !exists {
			continue
		}
		if err := toolRoot.RemoveAll(name); err == nil {
			pruned = append(pruned, name)
		}
	}
	return pruned
}
