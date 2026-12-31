package workspace

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type FileKind uint8

const (
	TextFile FileKind = iota
	ImageFile
	HexFile
)

const (
	LargeFileThreshold = 50 * 1024 * 1024
	MaxTextViewSize    = 512 * 1024 * 1024
	MaxImageSize       = 64 * 1024 * 1024
	HexPageSize        = 64 * 1024
)

var (
	ErrReadOnly = errors.New("file is read-only")
	ErrFileSize = errors.New("file exceeds the viewer size limit")
)

func IsImagePath(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".svg", ".ico", ".bmp", ".avif":
		return true
	}
	return false
}

func IsMarkdownPath(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".md", ".markdown", ".mdown", ".mkd", ".mkdn", ".mdwn":
		return true
	}
	return false
}

func IsMDXPath(path string) bool {
	return strings.EqualFold(filepath.Ext(path), ".mdx")
}

func IsRSTPath(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".rst", ".rest":
		return true
	}
	return false
}

func (d *Document) Size() int64 {
	if d == nil || d.info == nil {
		return 0
	}
	return d.info.Size()
}

func (d *Document) LargeText() bool {
	return d != nil && d.info != nil && d.info.Size() > LargeFileThreshold
}

func (d *Document) CanWrite() bool {
	return d != nil && d.Kind == TextFile && !d.ReadOnly && d.info.Mode().Perm()&0o222 != 0
}

// AssociatedFilePath checks the same rooted file boundary as the editors
// before returning the path for an explicit open in the platform's default app.
func (f *Folder) AssociatedFilePath(path string) (string, error) {
	if !filepath.IsLocal(path) || !fs.ValidPath(filepath.ToSlash(path)) {
		return "", fs.ErrInvalid
	}
	root, err := f.project.open()
	if err != nil {
		return "", err
	}
	defer root.Close()
	file, _, err := openRegular(root, path, os.O_RDONLY)
	if err != nil {
		return "", err
	}
	file.Close()
	return filepath.Join(f.Path, path), nil
}

// OpenEditorDocument selects the native editor kind before loading its
// contents. Binary and large files retain only their disk identity.
func (f *Folder) OpenEditorDocument(path string, asText bool) (*Document, error) {
	return f.OpenEditorDocumentWithEncoding(path, asText, EncodingOptions{Fallback: "utf-8"})
}

func (f *Folder) OpenEditorDocumentWithEncoding(path string, asText bool, options EncodingOptions) (*Document, error) {
	if !filepath.IsLocal(path) || !fs.ValidPath(filepath.ToSlash(path)) {
		return nil, fs.ErrInvalid
	}
	options = f.editorConfigEncoding(path, options)
	root, err := f.project.open()
	if err != nil {
		return nil, err
	}
	defer root.Close()
	file, info, err := openRegular(root, path, os.O_RDONLY)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	doc := &Document{Path: path, Encoding: "utf-8", project: f.project, info: info, AsText: asText}
	if IsImagePath(path) && !asText {
		doc.Kind, doc.ReadOnly = ImageFile, true
		return doc, nil
	}
	if !asText {
		head, err := io.ReadAll(io.LimitReader(file, 8192))
		if err != nil {
			return nil, err
		}
		binary := bytes.IndexByte(head, 0) >= 0 && !hasUnicodeBOM(head) && sniffUTF16(head) == "" &&
			!options.ForceEncoding && !isUTF16Encoding(editorFallbackEncoding(path, options))
		if binary || info.Size() > LargeFileThreshold {
			if err := unchangedFile(root, file, path, info); err != nil {
				return nil, err
			}
			doc.Kind, doc.ReadOnly, doc.Binary = HexFile, true, binary
			return doc, nil
		}
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			return nil, err
		}
	}
	limit := int64(LargeFileThreshold)
	if asText {
		limit = MaxTextViewSize
	}
	if info.Size() > limit {
		return nil, ErrFileSize
	}
	raw, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > limit {
		return nil, ErrFileSize
	}
	if err := unchangedFile(root, file, path, info); err != nil {
		return nil, err
	}
	sourceText, encodingName, hasBOM, binary, err := decodeEditorBytes(raw, path, options)
	if err != nil {
		return nil, err
	}
	if binary {
		if asText {
			return nil, ErrText
		}
		doc.Kind, doc.Binary, doc.ReadOnly = HexFile, true, true
		return doc, nil
	}
	doc.raw = string(raw)
	doc.sourceText = sourceText
	doc.sourceEncoding = encodingName
	doc.sourceHasBOM = hasBOM
	doc.Encoding = encodingName
	doc.HasBOM = hasBOM
	doc.NativeToASCII = options.NativeToASCII && strings.EqualFold(filepath.Ext(path), ".properties")
	displayText := sourceText
	if doc.NativeToASCII {
		displayText = DecodePropertiesEscapes(sourceText)
	}
	doc.Text, doc.LineEndings = editorText(displayText), lineEndings(sourceText)
	doc.sourceNativeToASCII = doc.NativeToASCII
	doc.ReadOnly = info.Size() > LargeFileThreshold
	return doc, nil
}

const diskStatRacyWindow = 2 * time.Second

func (d *Document) ReadEditorCurrent() (*Document, error) {
	return d.Folder().OpenEditorDocumentWithEncoding(d.Path, d.AsText, EncodingOptions{
		Fallback: d.fileEncoding(), Properties: d.fileEncoding(), NativeToASCII: d.NativeToASCII, ForceEncoding: true,
	})
}

// statMatchesUnchanged reports whether info matches d's baseline disk identity
// and metadata outside the racy-clean mtime window, proving the file has not
// changed without opening or reading its contents.
func (d *Document) statMatchesUnchanged(info fs.FileInfo, now time.Time) bool {
	if d == nil || d.info == nil || info == nil || !info.Mode().IsRegular() {
		return false
	}
	if !os.SameFile(d.info, info) || d.info.Mode() != info.Mode() ||
		!d.info.ModTime().Equal(info.ModTime()) || d.info.Size() != info.Size() {
		return false
	}
	return now.Sub(info.ModTime()) > diskStatRacyWindow
}

// ReadEditorCurrentIfChanged checks the file's disk metadata first and skips
// opening, reading, and decoding the file when it is provably unchanged outside
// the racy-clean window. Returns (d, false, nil) when unchanged, or the freshly
// read document and whether its version/kind/read-only state changed.
func (d *Document) ReadEditorCurrentIfChanged() (*Document, bool, error) {
	if d == nil || d.project == nil {
		return nil, false, fs.ErrInvalid
	}
	if !filepath.IsLocal(d.Path) || !fs.ValidPath(filepath.ToSlash(d.Path)) {
		return nil, true, fs.ErrInvalid
	}
	root, err := d.project.open()
	if err != nil {
		return nil, true, err
	}
	info, statErr := root.Lstat(d.Path)
	_ = root.Close()
	if statErr != nil {
		return nil, true, statErr
	}
	if d.statMatchesUnchanged(info, time.Now()) {
		return d, false, nil
	}
	next, err := d.ReadEditorCurrent()
	if err != nil {
		return nil, true, err
	}
	changed := !d.SameDiskVersion(next) || d.Kind != next.Kind || d.ReadOnly != next.ReadOnly
	return next, changed, nil
}

// ReadRange reads a slice of the displayed disk version. The window
// can cache pages because every read checks the same file identity.
func (d *Document) ReadRange(offset int64, length int) ([]byte, error) {
	if offset < 0 || length < 0 || length > HexPageSize {
		return nil, fs.ErrInvalid
	}
	return d.readBytes(offset, int64(length))
}

func (d *Document) ImageBytes() ([]byte, error) {
	if d.Kind != ImageFile {
		return nil, fs.ErrInvalid
	}
	if d.Size() > MaxImageSize {
		return nil, ErrFileSize
	}
	return d.readBytes(0, d.Size())
}

func (d *Document) readBytes(offset, length int64) ([]byte, error) {
	root, err := d.project.open()
	if err != nil {
		return nil, err
	}
	defer root.Close()
	file, _, err := openRegular(root, d.Path, os.O_RDONLY)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if err := unchangedFile(root, file, d.Path, d.info); err != nil {
		return nil, err
	}
	offset = min(offset, d.Size())
	data := make([]byte, min(length, d.Size()-offset))
	if len(data) > 0 {
		if _, err := file.ReadAt(data, offset); err != nil {
			return nil, err
		}
	}
	if err := unchangedFile(root, file, d.Path, d.info); err != nil {
		return nil, err
	}
	return data, nil
}

func unchangedFile(root *os.Root, file *os.File, path string, baseline fs.FileInfo) error {
	handle, err := file.Stat()
	if err != nil {
		return err
	}
	entry, err := root.Lstat(path)
	if err != nil {
		return err
	}
	same := func(info fs.FileInfo) bool {
		return os.SameFile(baseline, info) && baseline.Size() == info.Size() &&
			baseline.Mode() == info.Mode() && baseline.ModTime().Equal(info.ModTime())
	}
	if !same(handle) || !same(entry) {
		return ErrChanged
	}
	return nil
}
