package plugins

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const (
	MaxPackageArchiveBytes int64 = 64 << 20  // 64 MiB compressed .niplugin
	MaxPackageEntryBytes   int64 = 32 << 20  // 32 MiB single entry
	MaxPackageTotalBytes   int64 = 128 << 20 // 128 MiB extracted total
	MaxPackageEntryCount         = 2048
)

var (
	ErrUnsafeArchive   = errors.New("plugins: unsafe .niplugin archive")
	ErrArchiveTooLarge = errors.New("plugins: .niplugin archive exceeds size limit")
)

// ExtractPackageZIP safely extracts a .niplugin ZIP payload into destDir.
// It rejects path traversal (".."), absolute paths, Windows drive letters,
// symlinks, special file modes, duplicate entries, and oversized payloads.
func ExtractPackageZIP(data []byte, destDir string) error {
	return ExtractPackageZIPContext(context.Background(), data, destDir)
}

// ExtractPackageZIPContext safely extracts a .niplugin ZIP payload into destDir
// while honoring cancellation via ctx.
func ExtractPackageZIPContext(ctx context.Context, data []byte, destDir string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if int64(len(data)) > MaxPackageArchiveBytes {
		return fmt.Errorf("%w: compressed size %d exceeds %d bytes", ErrArchiveTooLarge, len(data), MaxPackageArchiveBytes)
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return fmt.Errorf("%w: open zip: %v", ErrUnsafeArchive, err)
	}
	if len(zr.File) == 0 {
		return fmt.Errorf("%w: archive is empty", ErrUnsafeArchive)
	}
	if len(zr.File) > MaxPackageEntryCount {
		return fmt.Errorf("%w: archive contains more than %d entries", ErrArchiveTooLarge, MaxPackageEntryCount)
	}

	absDest, err := filepath.Abs(destDir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(absDest, 0o755); err != nil {
		return err
	}

	seen := make(map[string]struct{}, len(zr.File))
	var totalBytes int64
	copyBuf := make([]byte, 32<<10)

	for _, f := range zr.File {
		if err := ctx.Err(); err != nil {
			return err
		}
		mode := f.Mode()
		if mode&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: symlink entry %q is not allowed", ErrUnsafeArchive, f.Name)
		}
		if mode&(os.ModeDevice|os.ModeNamedPipe|os.ModeSocket|os.ModeCharDevice) != 0 {
			return fmt.Errorf("%w: special file entry %q is not allowed", ErrUnsafeArchive, f.Name)
		}

		rel, isDir, err := sanitizeZipPath(f.Name, f.FileInfo().IsDir())
		if err != nil {
			return err
		}
		if rel == "" {
			continue
		}
		if _, dup := seen[rel]; dup {
			return fmt.Errorf("%w: duplicate archive entry %q", ErrUnsafeArchive, rel)
		}
		seen[rel] = struct{}{}

		targetPath := filepath.Join(absDest, filepath.FromSlash(rel))
		checkRel, err := filepath.Rel(absDest, targetPath)
		if err != nil || checkRel == ".." || strings.HasPrefix(checkRel, ".."+string(filepath.Separator)) || filepath.IsAbs(checkRel) {
			return fmt.Errorf("%w: entry %q escapes staging directory", ErrUnsafeArchive, f.Name)
		}

		if isDir {
			if err := os.MkdirAll(targetPath, 0o755); err != nil {
				return err
			}
			continue
		}

		if f.UncompressedSize64 > uint64(MaxPackageEntryBytes) {
			return fmt.Errorf("%w: entry %q exceeds %d bytes", ErrArchiveTooLarge, f.Name, MaxPackageEntryBytes)
		}
		if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
			return err
		}

		rc, err := f.Open()
		if err != nil {
			return fmt.Errorf("%w: open entry %q: %v", ErrUnsafeArchive, f.Name, err)
		}
		out, err := os.OpenFile(targetPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			_ = rc.Close()
			return err
		}
		n, copyErr := copyWithContext(ctx, out, io.LimitReader(rc, MaxPackageEntryBytes+1), copyBuf)
		closeOutErr := out.Close()
		closeInErr := rc.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeOutErr != nil {
			return closeOutErr
		}
		if closeInErr != nil {
			return closeInErr
		}
		if n > MaxPackageEntryBytes {
			return fmt.Errorf("%w: entry %q exceeds %d bytes", ErrArchiveTooLarge, f.Name, MaxPackageEntryBytes)
		}
		totalBytes += n
		if totalBytes > MaxPackageTotalBytes {
			return fmt.Errorf("%w: extracted payload exceeds %d bytes", ErrArchiveTooLarge, MaxPackageTotalBytes)
		}
	}
	return nil
}

func copyWithContext(ctx context.Context, dst io.Writer, src io.Reader, buf []byte) (int64, error) {
	var written int64
	for {
		if err := ctx.Err(); err != nil {
			return written, err
		}
		nr, rerr := src.Read(buf)
		if nr > 0 {
			nw, werr := dst.Write(buf[:nr])
			if nw > 0 {
				written += int64(nw)
			}
			if werr != nil {
				return written, werr
			}
			if nr != nw {
				return written, io.ErrShortWrite
			}
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				return written, nil
			}
			return written, rerr
		}
	}
}

func sanitizeZipPath(raw string, isDir bool) (string, bool, error) {
	if raw == "" {
		return "", false, fmt.Errorf("%w: empty entry name", ErrUnsafeArchive)
	}
	if strings.ContainsRune(raw, '\x00') {
		return "", false, fmt.Errorf("%w: NUL byte in entry name %q", ErrUnsafeArchive, raw)
	}
	if strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, `\`) {
		return "", false, fmt.Errorf("%w: absolute entry path %q", ErrUnsafeArchive, raw)
	}
	normalized := strings.ReplaceAll(raw, `\`, "/")
	if len(normalized) >= 2 && normalized[1] == ':' {
		return "", false, fmt.Errorf("%w: drive-prefixed entry path %q", ErrUnsafeArchive, raw)
	}
	trailingSlash := strings.HasSuffix(normalized, "/")
	parts := strings.Split(strings.TrimSuffix(normalized, "/"), "/")
	cleanParts := make([]string, 0, len(parts))
	for _, part := range parts {
		switch part {
		case "", ".":
			continue
		case "..":
			return "", false, fmt.Errorf("%w: path traversal in entry %q", ErrUnsafeArchive, raw)
		default:
			cleanParts = append(cleanParts, part)
		}
	}
	if len(cleanParts) == 0 {
		return "", true, nil
	}
	return strings.Join(cleanParts, "/"), isDir || trailingSlash, nil
}

// BuildPackageZIP packs all regular files in srcDir into a deterministic .niplugin ZIP buffer.
func BuildPackageZIP(srcDir string) ([]byte, error) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	err := filepath.WalkDir(srcDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: cannot pack symlink %q", ErrUnsafeArchive, path)
		}
		rel, err := filepath.Rel(srcDir, path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		w, err := zw.Create(filepath.ToSlash(rel))
		if err != nil {
			return err
		}
		_, err = w.Write(data)
		return err
	})
	if err != nil {
		_ = zw.Close()
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// MakeTreeReadOnly marks all files and subdirectories under root read-only
// before calling nativeext.Host.LoadManifest to mitigate filesystem TOCTOU.
func MakeTreeReadOnly(root string) error {
	var dirs []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			dirs = append(dirs, path)
			return nil
		}
		ext := strings.ToLower(filepath.Ext(path))
		mode := os.FileMode(0o444)
		if ext == ".dylib" || ext == ".so" || ext == ".dll" {
			mode = 0o555
		}
		return os.Chmod(path, mode)
	})
	if err != nil {
		return err
	}
	// Chmod directories bottom-up so child files remain accessible during traversal.
	for i := len(dirs) - 1; i >= 0; i-- {
		if err := os.Chmod(dirs[i], 0o555); err != nil {
			return err
		}
	}
	return nil
}

// RemoveReadOnlyTree restores write bits on directories/files before removing root.
func RemoveReadOnlyTree(root string) error {
	if _, err := os.Lstat(root); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.IsDir() {
			_ = os.Chmod(path, 0o700)
		} else {
			_ = os.Chmod(path, 0o600)
		}
		return nil
	})
	return os.RemoveAll(root)
}
