package updates

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	stagedMetadataFile  = "staged.json"
	pendingInstallFile  = "pending-install.json"
)

// StagedUpdate records a SHA-256-verified update artifact ready to be installed.
type StagedUpdate struct {
	Version         string    `json:"version"`
	PreviousVersion string    `json:"previousVersion"`
	Channel         Channel   `json:"channel"`
	AssetName       string    `json:"assetName"`
	StagedPath      string    `json:"stagedPath"`
	SHA256          string    `json:"sha256"`
	Size            int64     `json:"size"`
	SourceURL       string    `json:"sourceUrl"`
	MirrorPrefix    string    `json:"mirrorPrefix,omitempty"`
	ReleaseNotes    string    `json:"releaseNotes,omitempty"`
	StagedAt        time.Time `json:"stagedAt"`
}

// InstallResult describes the outcome of applying a verified staged update.
type InstallResult struct {
	InstalledVersion string `json:"installedVersion"`
	PreviousVersion  string `json:"previousVersion"`
	TargetPath       string `json:"targetPath"`
	RequiresRestart  bool   `json:"requiresRestart"`
	RolledBack       bool   `json:"rolledBack"`
	Message          string `json:"message,omitempty"`
}

// Installer applies a verified staged update.
type Installer interface {
	Install(ctx context.Context, staged StagedUpdate) (InstallResult, error)
}

// SaveStagedMetadata atomically persists StagedUpdate metadata into the
// owner-only staging directory.
func SaveStagedMetadata(stagingDir string, staged StagedUpdate) error {
	if err := ensureOwnerDir(stagingDir); err != nil {
		return err
	}
	data, err := json.MarshalIndent(staged, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(stagingDir, stagedMetadataFile), data, 0o600)
}

// LoadStagedMetadata loads staged update metadata if present. Returns (nil, nil)
// when no staged update exists.
func LoadStagedMetadata(stagingDir string) (*StagedUpdate, error) {
	metaPath := filepath.Join(stagingDir, stagedMetadataFile)
	data, err := os.ReadFile(metaPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var staged StagedUpdate
	if err := json.Unmarshal(data, &staged); err != nil {
		return nil, fmt.Errorf("invalid staged update metadata: %w", err)
	}
	if err := VerifyStagedUpdate(stagingDir, staged); err != nil {
		return nil, err
	}
	return &staged, nil
}

// VerifyStagedUpdate confirms staged.StagedPath lies inside stagingDir, is a
// regular file, and still matches staged.SHA256 on disk.
func VerifyStagedUpdate(stagingDir string, staged StagedUpdate) error {
	expected, err := NormalizeSHA256(staged.SHA256)
	if err != nil {
		return fmt.Errorf("staged metadata checksum invalid: %w", err)
	}
	if stagingDir != "" {
		cleanRoot := filepath.Clean(stagingDir)
		cleanFile := filepath.Clean(staged.StagedPath)
		rel, err := filepath.Rel(cleanRoot, cleanFile)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
			return fmt.Errorf("staged artifact path %q escapes staging directory", staged.StagedPath)
		}
	}
	actual, _, err := FileSHA256(staged.StagedPath)
	if err != nil {
		return fmt.Errorf("failed to read staged artifact: %w", err)
	}
	if actual != expected {
		return &ChecksumMismatchError{Expected: expected, Actual: actual, URL: staged.StagedPath}
	}
	return nil
}

// StagedHandoffInstaller is the default safe desktop installer strategy: it
// re-verifies the staged artifact's SHA-256 on disk and atomically writes an
// apply-on-restart handoff descriptor inside the owner-only staging directory
// without mutating the running executable or launching unverified binaries.
type StagedHandoffInstaller struct {
	StagingDir string
}

type pendingInstallDescriptor struct {
	Version         string    `json:"version"`
	PreviousVersion string    `json:"previousVersion"`
	StagedPath      string    `json:"stagedPath"`
	SHA256          string    `json:"sha256"`
	AssetName       string    `json:"assetName"`
	PreparedAt      time.Time `json:"preparedAt"`
}

func (i StagedHandoffInstaller) Install(ctx context.Context, staged StagedUpdate) (InstallResult, error) {
	if err := ctx.Err(); err != nil {
		return InstallResult{}, err
	}
	stagingDir := i.StagingDir
	if stagingDir == "" {
		stagingDir = filepath.Dir(filepath.Dir(staged.StagedPath))
	}
	if err := VerifyStagedUpdate(stagingDir, staged); err != nil {
		return InstallResult{}, err
	}
	desc := pendingInstallDescriptor{
		Version:         staged.Version,
		PreviousVersion: staged.PreviousVersion,
		StagedPath:      staged.StagedPath,
		SHA256:          staged.SHA256,
		AssetName:       staged.AssetName,
		PreparedAt:      time.Now().UTC(),
	}
	data, err := json.MarshalIndent(desc, "", "  ")
	if err != nil {
		return InstallResult{}, err
	}
	handoffPath := filepath.Join(stagingDir, pendingInstallFile)
	if err := writeFileAtomic(handoffPath, data, 0o600); err != nil {
		return InstallResult{}, err
	}
	return InstallResult{
		InstalledVersion: staged.Version,
		PreviousVersion:  staged.PreviousVersion,
		TargetPath:       handoffPath,
		RequiresRestart:  true,
		Message:          fmt.Sprintf("Update %s verified and ready to apply on restart.", staged.Version),
	}, nil
}

// AtomicFileInstaller replaces TargetPath with a verified staged update using
// same-directory atomic staging, backup, optional post-install verification,
// and automatic rollback if replacement or verification fails.
type AtomicFileInstaller struct {
	StagingDir string
	TargetPath string
	// Extract optionally unpacks staged.StagedPath into workDir and returns the
	// path to the extracted file or directory to swap into TargetPath. When nil,
	// staged.StagedPath is copied directly.
	Extract func(ctx context.Context, stagedPath, workDir string) (string, error)
	// VerifyInstalled runs after TargetPath is swapped. Returning a non-nil
	// error triggers automatic rollback to the backup of the previous TargetPath.
	VerifyInstalled func(ctx context.Context, targetPath string) error
	// PreserveMode sets permissions for direct file replacements (defaults to 0o755 if target existed with exec bit, else 0o600).
	PreserveMode os.FileMode
}

func (i AtomicFileInstaller) Install(ctx context.Context, staged StagedUpdate) (InstallResult, error) {
	if err := ctx.Err(); err != nil {
		return InstallResult{}, err
	}
	if strings.TrimSpace(i.TargetPath) == "" {
		return InstallResult{}, errors.New("installer target path is required")
	}
	if err := VerifyStagedUpdate(i.StagingDir, staged); err != nil {
		return InstallResult{}, err
	}

	targetDir := filepath.Dir(i.TargetPath)
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return InstallResult{}, err
	}

	suffix, err := randomHex(8)
	if err != nil {
		return InstallResult{}, err
	}
	workDir, err := os.MkdirTemp(targetDir, ".nativeidea-update-work-*")
	if err != nil {
		return InstallResult{}, err
	}
	defer os.RemoveAll(workDir)
	if err := os.Chmod(workDir, 0o700); err != nil {
		return InstallResult{}, err
	}

	var candidatePath string
	if i.Extract != nil {
		candidatePath, err = i.Extract(ctx, staged.StagedPath, workDir)
		if err != nil {
			return InstallResult{}, fmt.Errorf("extract update: %w", err)
		}
	} else {
		mode := i.PreserveMode
		if mode == 0 {
			mode = 0o600
			if info, statErr := os.Stat(i.TargetPath); statErr == nil {
				mode = info.Mode().Perm()
			}
		}
		candidatePath = filepath.Join(workDir, "payload")
		if err := copyFileSync(staged.StagedPath, candidatePath, mode); err != nil {
			return InstallResult{}, fmt.Errorf("prepare replacement: %w", err)
		}
	}

	if err := ctx.Err(); err != nil {
		return InstallResult{}, err
	}

	backupPath := i.TargetPath + ".rollback-" + suffix
	hadExisting := false
	if _, statErr := os.Lstat(i.TargetPath); statErr == nil {
		if err := os.Rename(i.TargetPath, backupPath); err != nil {
			return InstallResult{}, fmt.Errorf("backup existing target: %w", err)
		}
		hadExisting = true
	}

	rollback := func(cause error) (InstallResult, error) {
		_ = os.RemoveAll(i.TargetPath)
		rolledBack := false
		if hadExisting {
			if rbErr := os.Rename(backupPath, i.TargetPath); rbErr == nil {
				rolledBack = true
			} else {
				return InstallResult{
					PreviousVersion: staged.PreviousVersion,
					TargetPath:      i.TargetPath,
					RolledBack:      false,
				}, fmt.Errorf("%w (rollback also failed: %v)", cause, rbErr)
			}
		}
		return InstallResult{
			PreviousVersion: staged.PreviousVersion,
			TargetPath:      i.TargetPath,
			RolledBack:      rolledBack,
			Message:         fmt.Sprintf("Installation failed and rolled back to %s.", staged.PreviousVersion),
		}, cause
	}

	if err := os.Rename(candidatePath, i.TargetPath); err != nil {
		return rollback(fmt.Errorf("replace target: %w", err))
	}

	if i.VerifyInstalled != nil {
		if err := i.VerifyInstalled(ctx, i.TargetPath); err != nil {
			return rollback(fmt.Errorf("post-install verification failed: %w", err))
		}
	}

	if hadExisting {
		_ = os.RemoveAll(backupPath)
	}
	return InstallResult{
		InstalledVersion: staged.Version,
		PreviousVersion:  staged.PreviousVersion,
		TargetPath:       i.TargetPath,
		RequiresRestart:  true,
		Message:          fmt.Sprintf("Installed update %s.", staged.Version),
	}, nil
}

func writeFileAtomic(dest string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(dest)
	if err := ensureOwnerDir(dir); err != nil {
		return err
	}
	suffix, err := randomHex(8)
	if err != nil {
		return err
	}
	tmpPath := dest + "." + suffix + ".tmp"
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
	if err != nil {
		return err
	}
	promoted := false
	defer func() {
		if f != nil {
			_ = f.Close()
		}
		if !promoted {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := f.Write(data); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		f = nil
		return err
	}
	f = nil
	if err := os.Rename(tmpPath, dest); err != nil {
		return err
	}
	promoted = true
	return nil
}

func copyFileSync(src, dst string, perm os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		if out != nil {
			_ = out.Close()
		}
		if !ok {
			_ = os.Remove(dst)
		}
	}()
	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	if err := out.Sync(); err != nil {
		return err
	}
	if err := out.Close(); err != nil {
		out = nil
		return err
	}
	out = nil
	ok = true
	return nil
}

func sanitizePathSegment(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "." || trimmed == ".." {
		return "", fmt.Errorf("unsafe path segment %q", raw)
	}
	if strings.ContainsAny(trimmed, `/\`) || strings.ContainsRune(trimmed, 0) {
		return "", fmt.Errorf("unsafe path segment %q", raw)
	}
	return trimmed, nil
}
