package updates

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
)

var (
	// ErrChecksumMismatch reports a SHA-256 verification failure.
	ErrChecksumMismatch = errors.New("SHA-256 checksum mismatch")
	// ErrMissingChecksum reports that no expected SHA-256 checksum was provided or found.
	ErrMissingChecksum = errors.New("missing expected SHA-256 checksum")
	// ErrInvalidChecksum reports a malformed SHA-256 hex digest.
	ErrInvalidChecksum = errors.New("invalid SHA-256 checksum")
)

// ChecksumMismatchError gives structured details for a failed SHA-256 check.
type ChecksumMismatchError struct {
	Expected string
	Actual   string
	URL      string
}

func (e *ChecksumMismatchError) Error() string {
	return fmt.Sprintf("%v: expected %s, got %s", ErrChecksumMismatch, e.Expected, e.Actual)
}

func (e *ChecksumMismatchError) Unwrap() error {
	return ErrChecksumMismatch
}

// NormalizeSHA256 normalizes a SHA-256 hex digest (optionally prefixed with
// "sha256:") to 64 lowercase hex characters.
func NormalizeSHA256(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(strings.ToLower(s), "sha256:") {
		s = strings.TrimSpace(s[len("sha256:"):])
	}
	if len(s) != 64 {
		return "", fmt.Errorf("%w: length %d, want 64 hex characters", ErrInvalidChecksum, len(s))
	}
	decoded, err := hex.DecodeString(s)
	if err != nil || len(decoded) != sha256.Size {
		return "", fmt.Errorf("%w: non-hex characters", ErrInvalidChecksum)
	}
	return strings.ToLower(s), nil
}

// ParseChecksums parses a sha256sum / GoReleaser checksums.txt document into a
// map of asset filename -> lowercase 64-char SHA-256 hex digest.
func ParseChecksums(r io.Reader) (map[string]string, error) {
	result := make(map[string]string)
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 16*1024), 1<<20)
	lineNum := 0
	for scanner.Scan() {
		lineNum++
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			return nil, fmt.Errorf("checksums line %d: expected '<sha256> <filename>'", lineNum)
		}
		sum, err := NormalizeSHA256(fields[0])
		if err != nil {
			return nil, fmt.Errorf("checksums line %d: %w", lineNum, err)
		}
		name := strings.TrimPrefix(fields[1], "*")
		name = strings.TrimPrefix(name, "./")
		if name == "" || strings.Contains(name, "..") || strings.ContainsRune(name, '\\') {
			return nil, fmt.Errorf("checksums line %d: unsafe filename %q", lineNum, fields[1])
		}
		base := path.Base(name)
		if base == "" || base == "." || base == "/" {
			return nil, fmt.Errorf("checksums line %d: invalid filename %q", lineNum, fields[1])
		}
		result[base] = sum
		if name != base {
			result[name] = sum
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if len(result) == 0 {
		return nil, fmt.Errorf("%w: checksum manifest is empty", ErrMissingChecksum)
	}
	return result, nil
}

// ParseSingleChecksum parses either a single-hash .sha256 file or a
// checksums.txt line matching assetName.
func ParseSingleChecksum(r io.Reader, assetName string) (string, error) {
	data, err := io.ReadAll(io.LimitReader(r, 1<<20))
	if err != nil {
		return "", err
	}
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" {
		return "", fmt.Errorf("%w: empty checksum file", ErrMissingChecksum)
	}
	if sum, err := NormalizeSHA256(trimmed); err == nil {
		return sum, nil
	}
	table, err := ParseChecksums(strings.NewReader(trimmed))
	if err != nil {
		return "", err
	}
	base := path.Base(assetName)
	if sum, ok := table[assetName]; ok {
		return sum, nil
	}
	if sum, ok := table[base]; ok {
		return sum, nil
	}
	return "", fmt.Errorf("%w: no entry for %q", ErrMissingChecksum, assetName)
}

// FileSHA256 computes the SHA-256 digest and byte size of a regular file,
// refusing symbolic links and non-regular files.
func FileSHA256(filePath string) (string, int64, error) {
	info, err := os.Lstat(filePath)
	if err != nil {
		return "", 0, err
	}
	if !info.Mode().IsRegular() {
		return "", 0, fmt.Errorf("file %q is not a regular file", filePath)
	}
	f, err := os.Open(filePath)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	hasher := sha256.New()
	n, err := io.Copy(hasher, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(hasher.Sum(nil)), n, nil
}
