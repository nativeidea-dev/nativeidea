package toolchain

import (
	"bytes"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// hasTrustedIntegrity reports whether asset carries a valid SHA-256 hex digest
// or Subresource Integrity (SRI) digest (e.g. sha512-... / sha256-...).
func hasTrustedIntegrity(asset ReleaseAsset) bool {
	if isValidSHA256Hex(strings.TrimSpace(asset.SHA256)) {
		return true
	}
	return isValidSRIDigest(strings.TrimSpace(asset.Integrity))
}

func isValidSRIDigest(s string) bool {
	alg, b64, ok := strings.Cut(strings.TrimSpace(s), "-")
	if !ok || b64 == "" {
		return false
	}
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return false
	}
	switch strings.ToLower(alg) {
	case "sha512":
		return len(raw) == sha512.Size
	case "sha256":
		return len(raw) == sha256.Size
	case "sha384":
		return len(raw) == sha512.Size384
	case "sha1":
		return len(raw) == sha1.Size
	default:
		return false
	}
}

// verifyArchiveIntegrity verifies a downloaded file against expected SHA-256
// and/or SRI integrity strings. When requireIntegrity is true, at least one
// valid expected digest MUST be provided (fail-closed).
func verifyArchiveIntegrity(archivePath, actualSHA256, expectedSHA256, expectedIntegrity string, requireIntegrity bool) error {
	expSHA := strings.ToLower(strings.TrimSpace(expectedSHA256))
	expSRI := strings.TrimSpace(expectedIntegrity)
	if expSHA == "" && expSRI == "" {
		if requireIntegrity {
			return fmt.Errorf("%w: no trusted sha256 or integrity digest supplied", ErrMissingChecksum)
		}
		return nil
	}
	if expSHA != "" {
		if !isValidSHA256Hex(expSHA) {
			return fmt.Errorf("%w: malformed sha256 %q", ErrChecksumMismatch, expectedSHA256)
		}
		if strings.ToLower(actualSHA256) != expSHA {
			return fmt.Errorf("%w: got %s, want %s", ErrChecksumMismatch, actualSHA256, expSHA)
		}
	}
	if expSRI != "" {
		alg, b64, ok := strings.Cut(expSRI, "-")
		if !ok || b64 == "" {
			return fmt.Errorf("%w: malformed integrity %q", ErrChecksumMismatch, expSRI)
		}
		wantBytes, err := base64.StdEncoding.DecodeString(b64)
		if err != nil {
			return fmt.Errorf("%w: invalid base64 in integrity %q", ErrChecksumMismatch, expSRI)
		}
		var h hash.Hash
		switch strings.ToLower(alg) {
		case "sha512":
			h = sha512.New()
		case "sha384":
			h = sha512.New384()
		case "sha256":
			h = sha256.New()
		case "sha1":
			h = sha1.New()
		default:
			return fmt.Errorf("%w: unsupported integrity algorithm %q", ErrChecksumMismatch, alg)
		}
		f, err := os.Open(archivePath)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(h, f)
		_ = f.Close()
		if copyErr != nil {
			return copyErr
		}
		gotBytes := h.Sum(nil)
		if !bytes.Equal(gotBytes, wantBytes) {
			return fmt.Errorf("%w: %s integrity mismatch", ErrChecksumMismatch, alg)
		}
	}
	return nil
}

func computeFileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// resolveConfinedTarget resolves candidate inside rootDir, allowing ONLY safe
// relative symlinks whose final resolved target remains strictly inside rootDir.
// Rejects absolute symlinks, escaping symlinks, and non-regular files BEFORE any
// chmod or read is performed.
func resolveConfinedTarget(rootDir, candidate string) (string, os.FileInfo, error) {
	canonRoot, err := filepath.EvalSymlinks(filepath.Clean(rootDir))
	if err != nil {
		return "", nil, fmt.Errorf("%w: %v", ErrUnsafeToolBoundary, err)
	}
	canonRoot = filepath.Clean(canonRoot)

	cur := filepath.Clean(candidate)
	const maxHops = 16
	for hop := 0; hop < maxHops; hop++ {
		if !isPathWithinDir(canonRoot, cur) {
			return "", nil, fmt.Errorf("%w: %q escapes %q", ErrUnsafeToolBoundary, candidate, rootDir)
		}
		info, err := os.Lstat(cur)
		if err != nil {
			return "", nil, fmt.Errorf("%w: %v", ErrInvalidExecutable, err)
		}
		isSym := info.Mode()&os.ModeSymlink != 0
		if !isSym {
			if _, linkErr := os.Readlink(cur); linkErr == nil {
				isSym = true
			}
		}
		if !isSym {
			canonTarget, evalErr := filepath.EvalSymlinks(cur)
			if evalErr != nil {
				return "", nil, fmt.Errorf("%w: %v", ErrUnsafeToolBoundary, evalErr)
			}
			if !isSubpathForOS(canonRoot, filepath.Clean(canonTarget), runtime.GOOS) {
				return "", nil, fmt.Errorf("%w: %q resolves outside %q", ErrUnsafeToolBoundary, candidate, rootDir)
			}
			return filepath.Clean(canonTarget), info, nil
		}
		linkTarget, err := os.Readlink(cur)
		if err != nil {
			return "", nil, fmt.Errorf("%w: readlink %q: %v", ErrUnsafeToolBoundary, cur, err)
		}
		if filepath.IsAbs(linkTarget) || strings.HasPrefix(linkTarget, "/") || strings.HasPrefix(linkTarget, "\\") || (len(linkTarget) >= 2 && linkTarget[1] == ':') {
			return "", nil, fmt.Errorf("%w: absolute symlink %q -> %q", ErrUnsafeToolBoundary, cur, linkTarget)
		}
		next := filepath.Clean(filepath.Join(filepath.Dir(cur), linkTarget))
		if !isSubpathForOS(canonRoot, next, runtime.GOOS) {
			return "", nil, fmt.Errorf("%w: symlink %q escapes %q", ErrUnsafeToolBoundary, cur, rootDir)
		}
		cur = next
	}
	return "", nil, fmt.Errorf("%w: too many symlink hops for %q", ErrUnsafeToolBoundary, candidate)
}

// chmodConfinedExecutable safely ensures candidate (which may be a regular file
// or a safe in-package relative symlink strictly inside rootDir) has execute
// permissions on Unix ONLY AFTER verifying the resolved target is a regular
// file strictly inside rootDir. Never calls Chmod on external paths or symlinks.
func chmodConfinedExecutable(rootDir, candidate string) (string, error) {
	resolved, info, err := resolveConfinedTarget(rootDir, candidate)
	if err != nil {
		return "", err
	}
	if info.IsDir() || !info.Mode().IsRegular() {
		return "", fmt.Errorf("%w: %q is not a regular file", ErrInvalidExecutable, candidate)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(resolved, 0o755); err != nil {
			return "", err
		}
	}
	return resolved, nil
}

// validateManagedExecutableWithinDir verifies candidate inside rootDir,
// permitting safe in-package relative symlinks (e.g. node_modules/.bin/*)
// while strictly rejecting symlinks escaping rootDir, 0-byte files, and
// invalid/wrong-platform executables.
func validateManagedExecutableWithinDir(rootDir, path, goos string) error {
	resolved, _, err := resolveConfinedTarget(rootDir, path)
	if err != nil {
		return err
	}
	return validateManagedExecutable(resolved, goos)
}

const (
	maxPayloadManifestFiles = 512
	maxPayloadManifestBytes = 64 << 20 // 64 MiB cap across non-critical auxiliary files
	maxCriticalPayloadBytes = 256 << 20
)

func isCriticalPayloadFile(relSlash string, info fs.FileInfo) bool {
	base := strings.ToLower(filepath.Base(relSlash))
	if base == "package.json" || base == "metadata" || base == "record" || base == "entry_points.txt" || base == "manifest.mf" {
		return true
	}
	ext := strings.ToLower(filepath.Ext(base))
	switch ext {
	case ".exe", ".dll", ".so", ".dylib", ".jar", ".phar", ".js", ".mjs", ".cjs", ".py", ".sh", ".cmd", ".bat", ".ps1", ".rb":
		return true
	}
	if info != nil && info.Mode()&0o111 != 0 {
		return true
	}
	return false
}

// computePayloadManifest hashes relBinary, ALL critical executable/script/JAR/manifest
// payload files inside versionDir (never silently skipping critical runtime payloads),
// and remaining regular payload files up to safety limits so tampered underlying
// scripts, JARs, JS bundles, or venv runtime files are caught before staging reuse
// or activation.
func computePayloadManifest(versionDir, relBinary string) (map[string]string, error) {
	canonDir, err := filepath.EvalSymlinks(filepath.Clean(versionDir))
	if err != nil {
		return nil, err
	}
	canonDir = filepath.Clean(canonDir)
	manifest := make(map[string]string)

	// Always hash the resolved entrypoint binary/script first.
	if relBinary != "" {
		cand := filepath.Join(canonDir, filepath.FromSlash(relBinary))
		resolved, info, rErr := resolveConfinedTarget(canonDir, cand)
		if rErr != nil {
			return nil, rErr
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("%w: entrypoint %s is not a regular file", ErrInvalidExecutable, relBinary)
		}
		rel, relErr := filepath.Rel(canonDir, resolved)
		if relErr != nil {
			return nil, relErr
		}
		sum, hErr := computeFileSHA256(resolved)
		if hErr != nil {
			return nil, hErr
		}
		manifest[filepath.ToSlash(rel)] = sum
	}

	type walkEntry struct {
		path     string
		relSlash string
		size     int64
		critical bool
	}
	var criticalFiles, extraFiles []walkEntry

	walkErr := filepath.WalkDir(canonDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == canonDir {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if d.IsDir() {
			lower := strings.ToLower(d.Name())
			if lower == "__pycache__" || lower == ".git" || lower == "doc" || lower == "docs" || lower == "man" {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(canonDir, path)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(rel)
		if relSlash == ownedMarkerFilename {
			return nil
		}
		if _, already := manifest[relSlash]; already {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		entry := walkEntry{
			path:     path,
			relSlash: relSlash,
			size:     info.Size(),
			critical: isCriticalPayloadFile(relSlash, info),
		}
		if entry.critical {
			criticalFiles = append(criticalFiles, entry)
		} else {
			extraFiles = append(extraFiles, entry)
		}
		return nil
	})
	if walkErr != nil {
		return nil, walkErr
	}

	var criticalBytes int64
	for _, entry := range criticalFiles {
		criticalBytes += entry.size
		if criticalBytes > maxCriticalPayloadBytes {
			return nil, fmt.Errorf("%w: critical runtime payload exceeds %d bytes", ErrArchiveTooLarge, maxCriticalPayloadBytes)
		}
		sum, err := computeFileSHA256(entry.path)
		if err != nil {
			return nil, err
		}
		manifest[entry.relSlash] = sum
	}

	var (
		extraCount int
		extraBytes int64
	)
	for _, entry := range extraFiles {
		if extraCount >= maxPayloadManifestFiles || extraBytes+entry.size > maxPayloadManifestBytes {
			break
		}
		sum, err := computeFileSHA256(entry.path)
		if err != nil {
			return nil, err
		}
		manifest[entry.relSlash] = sum
		extraCount++
		extraBytes += entry.size
	}
	return manifest, nil
}

// verifyPayloadManifest confirms that every file recorded in manifest still
// exists as a regular file strictly inside versionDir with matching SHA-256.
func verifyPayloadManifest(versionDir string, manifest map[string]string) error {
	if len(manifest) == 0 {
		return nil
	}
	canonDir, err := filepath.EvalSymlinks(filepath.Clean(versionDir))
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnsafeToolBoundary, err)
	}
	canonDir = filepath.Clean(canonDir)
	for rel, wantSHA := range manifest {
		full, joinErr := safeJoin(canonDir, rel)
		if joinErr != nil {
			return joinErr
		}
		resolved, info, rErr := resolveConfinedTarget(canonDir, full)
		if rErr != nil {
			return rErr
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%w: payload %s is not a regular file", ErrChecksumMismatch, rel)
		}
		gotSHA, hErr := computeFileSHA256(resolved)
		if hErr != nil {
			return hErr
		}
		if !strings.EqualFold(gotSHA, strings.TrimSpace(wantSHA)) {
			return fmt.Errorf("%w: runtime payload %s tampered (got %s, want %s)", ErrChecksumMismatch, rel, gotSHA, wantSHA)
		}
	}
	return nil
}

// validateManagedExecutable verifies that candidate is a non-empty regular file
// matching an executable format valid for goos (native ELF/Mach-O/PE binary,
// script/batch launcher, or JAR/ZIP archive). Rejects 0-byte empty files,
// symlinks, and corrupt/wrong-platform binaries.
func validateManagedExecutable(path, goos string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidExecutable, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: %q is a symlink", ErrUnsafeToolBoundary, path)
	}
	if info.IsDir() || !info.Mode().IsRegular() {
		return fmt.Errorf("%w: %q is not a regular file", ErrInvalidExecutable, path)
	}
	if info.Size() == 0 {
		return fmt.Errorf("%w: %q is empty (0 bytes)", ErrInvalidExecutable, path)
	}
	if goos != "windows" && info.Mode()&0o111 == 0 {
		return fmt.Errorf("%w: %q lacks execute permission", ErrInvalidExecutable, path)
	}

	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidExecutable, err)
	}
	var hdr [16]byte
	n, readErr := io.ReadFull(f, hdr[:])
	_ = f.Close()
	if readErr != nil && readErr != io.EOF && readErr != io.ErrUnexpectedEOF {
		return fmt.Errorf("%w: read header: %v", ErrInvalidExecutable, readErr)
	}
	if n == 0 {
		return fmt.Errorf("%w: %q is empty", ErrInvalidExecutable, path)
	}
	head := hdr[:n]
	lowerExt := strings.ToLower(filepath.Ext(path))

	// Accept script/batch/node/python/jar/phar launchers.
	if n >= 2 && head[0] == '#' && head[1] == '!' {
		return nil
	}
	if goos == "windows" && (lowerExt == ".cmd" || lowerExt == ".bat" || lowerExt == ".ps1") {
		return nil
	}
	if n >= 4 && head[0] == 'P' && head[1] == 'K' && head[2] == 0x03 && head[3] == 0x04 {
		return nil // ZIP/JAR/PHAR
	}

	// Native binary headers per OS.
	switch goos {
	case "windows":
		if n >= 2 && head[0] == 'M' && head[1] == 'Z' {
			return nil
		}
		// Allow plain batch/script content in Windows tests/launchers with @echo / rem / #!/bin/sh.
		trimmed := strings.ToLower(strings.TrimSpace(string(head)))
		if strings.HasPrefix(trimmed, "@echo") || strings.HasPrefix(trimmed, "rem ") || strings.HasPrefix(trimmed, "setlocal") {
			return nil
		}
		return fmt.Errorf("%w: %q is not a valid Windows executable or launcher", ErrInvalidExecutable, filepath.Base(path))
	case "linux":
		if n >= 4 && head[0] == 0x7f && head[1] == 'E' && head[2] == 'L' && head[3] == 'F' {
			return nil
		}
		return fmt.Errorf("%w: %q is not a valid Linux ELF binary or script", ErrInvalidExecutable, filepath.Base(path))
	case "darwin":
		if n >= 4 {
			// Mach-O 32/64 little/big-endian & Universal fat binary magic numbers.
			if bytes.Equal(head[:4], []byte{0xcf, 0xfa, 0xed, 0xfe}) ||
				bytes.Equal(head[:4], []byte{0xfe, 0xed, 0xfa, 0xcf}) ||
				bytes.Equal(head[:4], []byte{0xce, 0xfa, 0xed, 0xfe}) ||
				bytes.Equal(head[:4], []byte{0xfe, 0xed, 0xfa, 0xce}) ||
				bytes.Equal(head[:4], []byte{0xca, 0xfe, 0xba, 0xbe}) ||
				bytes.Equal(head[:4], []byte{0xbe, 0xba, 0xfe, 0xca}) ||
				bytes.Equal(head[:4], []byte{0xca, 0xfe, 0xba, 0xbf}) ||
				bytes.Equal(head[:4], []byte{0xbf, 0xba, 0xfe, 0xca}) {
				return nil
			}
		}
		return fmt.Errorf("%w: %q is not a valid macOS Mach-O binary or script", ErrInvalidExecutable, filepath.Base(path))
	default:
		return nil
	}
}

func validateManagedExecutableForHost(path string) error {
	return validateManagedExecutable(path, runtime.GOOS)
}

// parseGitHubDigest extracts a lowercase 64-char SHA-256 hex digest from a
// GitHub Release asset digest field (e.g. "sha256:abcdef...").
func parseGitHubDigest(digest string) string {
	d := strings.TrimSpace(digest)
	if d == "" {
		return ""
	}
	if rest, ok := strings.CutPrefix(strings.ToLower(d), "sha256:"); ok {
		rest = strings.TrimSpace(rest)
		if isValidSHA256Hex(rest) {
			return rest
		}
	}
	return ""
}
