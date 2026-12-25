package toolchain

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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

func isRootLevelPath(p string) bool {
	clean := filepath.Clean(p)
	parent := filepath.Dir(clean)
	if parent == clean {
		return true
	}
	return filepath.Dir(parent) == parent
}

// validateManagedRootAncestors ensures neither toolsDir, its app-data parent,
// nor the nearest existing ancestor of a not-yet-created app-data parent is a
// symlink or Windows junction redirecting managed storage elsewhere.
func validateManagedRootAncestors(toolsDir string) error {
	cleanTools := filepath.Clean(toolsDir)
	if cleanTools == "" || !filepath.IsAbs(cleanTools) {
		return ErrInvalidToolsDir
	}
	appDataDir := filepath.Dir(cleanTools)

	// Walk up from appDataDir until we hit the first existing directory and
	// verify that directory is not a symlink/junction (e.g. a symlinked parent
	// directory pointing outside). Stop at filesystem root.
	probe := appDataDir
	for {
		info, err := os.Lstat(probe)
		if err == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("%w: managed tools parent %q is a symbolic link", ErrUnsafeToolBoundary, probe)
			}
			if _, linkErr := os.Readlink(probe); linkErr == nil {
				return fmt.Errorf("%w: managed tools parent %q is a link or junction", ErrUnsafeToolBoundary, probe)
			}
			if !info.IsDir() {
				return fmt.Errorf("%w: managed tools parent %q is not a directory", ErrUnsafeToolBoundary, probe)
			}
			break
		}
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		parent := filepath.Dir(probe)
		if parent == probe {
			break
		}
		probe = parent
	}

	// Also check immediate grandparent of toolsDir (parent of appDataDir) if it
	// is not a root-level OS alias (e.g. /var or /tmp on macOS), so a symlinked
	// parent directory containing a pre-existing appDataDir subdir is rejected.
	grandParent := filepath.Dir(appDataDir)
	if grandParent != appDataDir && !isRootLevelPath(grandParent) {
		if sym, err := isSymlinkOrJunction(grandParent); err != nil {
			return err
		} else if sym {
			return fmt.Errorf("%w: managed tools ancestor %q is a symbolic link or junction", ErrUnsafeToolBoundary, grandParent)
		}
	}

	// If toolsDir itself already exists, it MUST be a real directory (not a symlink/junction).
	if sym, err := isSymlinkOrJunction(cleanTools); err != nil {
		return err
	} else if sym {
		return fmt.Errorf("%w: managed tools root %q is a symbolic link or junction", ErrUnsafeToolBoundary, cleanTools)
	}
	if info, err := os.Lstat(cleanTools); err == nil && !info.IsDir() {
		return fmt.Errorf("%w: managed tools root %q is not a directory", ErrUnsafeToolBoundary, cleanTools)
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

func writeStateToToolRoot(toolRoot *os.Root, state ToolState) error {
	if sym, _, err := isRootEntrySymlinkOrJunction(toolRoot, "state.json"); err != nil {
		return err
	} else if sym {
		return fmt.Errorf("%w: state.json for %s is a symlink", ErrUnsafeToolBoundary, state.ToolID)
	}
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')

	tmpName := ".state-" + randomHexToken(8) + ".tmp"
	f, err := toolRoot.OpenFile(tmpName, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		if !ok {
			_ = toolRoot.Remove(tmpName)
		}
	}()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := toolRoot.Rename(tmpName, "state.json"); err != nil {
		return err
	}
	ok = true
	return nil
}

// isOwnedVersionDirName reports whether a child directory inside tools/<id>/
// looks like a NativeIDEA-managed version directory rather than an unrelated
// or unknown external folder.
func isOwnedVersionDirName(name string) bool {
	if validateSegment(name) != nil {
		return false
	}
	if strings.HasPrefix(name, "managed-") {
		return true
	}
	// Version directories start with a digit (semver / date-ver) or 'v'+digit.
	if name[0] >= '0' && name[0] <= '9' {
		return true
	}
	if len(name) >= 2 && (name[0] == 'v' || name[0] == 'V') && name[1] >= '0' && name[1] <= '9' {
		return true
	}
	return false
}

// safePruneOldVersions removes only obsolete NativeIDEA-owned version
// directories strictly inside toolRoot, never following symlinks/junctions,
// never touching ActiveVersion/PreviousVersion/PendingVersion, and never
// removing versions currently in use by any Manager sharing this directory.
func safePruneOldVersions(toolRoot *os.Root, canonToolDir string, state ToolState, isInUse func(version string) bool) {
	dirFile, err := toolRoot.Open(".")
	if err != nil {
		return
	}
	entries, err := dirFile.ReadDir(-1)
	_ = dirFile.Close()
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || strings.HasPrefix(name, ".") {
			continue
		}
		if name == state.ActiveVersion || name == state.PreviousVersion || name == state.PendingVersion {
			continue
		}
		if isInUse != nil && isInUse(name) {
			continue
		}
		if !isOwnedVersionDirName(name) {
			continue
		}
		if exists, err := verifyToolSubdirSafe(toolRoot, canonToolDir, name); err != nil || !exists {
			continue
		}
		_ = toolRoot.RemoveAll(name)
	}
}
