package workspace

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"
)

var (
	ErrText    = errors.New("expected a UTF-8 text file")
	ErrRegular = errors.New("expected a regular file")
)

// Document is an immutable disk snapshot. Text uses the editor's LF line endings.
type Document struct {
	Path          string // Project-relative path.
	Text          string
	LineEndings   string // LF, CRLF, CR or Mixed in this disk snapshot.
	Encoding      string
	HasBOM        bool
	NativeToASCII bool
	Kind          FileKind
	Binary        bool
	ReadOnly      bool
	AsText        bool

	project             *project
	raw                 string
	sourceText          string
	sourceEncoding      string
	sourceHasBOM        bool
	sourceNativeToASCII bool
	info                fs.FileInfo
}

func (d *Document) Folder() *Folder {
	return &Folder{Path: d.project.path, Dir: ".", project: d.project}
}

func (d *Document) AbsolutePath() string {
	return filepath.Join(d.project.path, d.Path)
}

func (d *Document) ReadCurrent() (*Document, error) {
	return d.Folder().OpenDocument(d.Path)
}

// SameDiskVersion compares two readings of the same project-relative path.
func (d *Document) SameDiskVersion(other *Document) bool {
	return d.Path == other.Path && os.SameFile(d.info, other.info) &&
		d.info.Mode() == other.info.Mode() && d.info.ModTime().Equal(other.info.ModTime()) &&
		d.info.Size() == other.info.Size() && d.raw == other.raw
}

func (f *Folder) OpenDocument(path string) (*Document, error) {
	if !filepath.IsLocal(path) || !fs.ValidPath(filepath.ToSlash(path)) {
		return nil, &fs.PathError{Op: "open", Path: path, Err: fs.ErrInvalid}
	}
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
	raw, err := readText(file)
	if err != nil {
		return nil, err
	}
	hasBOM := strings.HasPrefix(raw, bom)
	return &Document{Path: path, Text: editorText(raw), LineEndings: lineEndings(raw), Encoding: "utf-8", HasBOM: hasBOM,
		ReadOnly: info.Size() > LargeFileThreshold, project: f.project, raw: raw,
		sourceText: strings.TrimPrefix(raw, bom), sourceEncoding: "utf-8", sourceHasBOM: hasBOM, info: info}, nil
}

func readText(file *os.File) (string, error) {
	return readTextContext(context.Background(), file)
}

func readTextContext(ctx context.Context, file *os.File) (string, error) {
	var out strings.Builder
	var block [32 * 1024]byte
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, err := file.Read(block[:])
		if bytes.IndexByte(block[:n], 0) >= 0 {
			return "", ErrText
		}
		out.Write(block[:n])
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
	}
	raw := out.String()
	if !utf8.ValidString(raw) {
		return "", ErrText
	}
	return raw, nil
}

// Check the directory entry as well as the open handle so the editor never
// silently replaces a symlink with a file on save.
func openRegular(root *os.Root, name string, flags int) (*os.File, fs.FileInfo, error) {
	entry, err := root.Lstat(name)
	if err != nil {
		return nil, nil, err
	}
	if !entry.Mode().IsRegular() {
		return nil, nil, ErrRegular
	}
	file, err := root.OpenFile(name, flags|nonblock, 0)
	if err != nil {
		return nil, nil, err
	}
	info, err := file.Stat()
	if err == nil && os.SameFile(entry, info) {
		return file, info, nil
	}
	file.Close()
	if err != nil {
		return nil, nil, err
	}
	return nil, nil, ErrChanged
}

// Save replaces the file only after staging the new bytes and comparing the
// current file with this snapshot. A successful save returns the next baseline.
func (d *Document) Save(text string) (*Document, error) {
	raw, sourceText, err := d.encoded(text)
	if err != nil {
		return nil, err
	}
	p := d.project
	p.saves.Lock()
	defer p.saves.Unlock()
	return d.saveLocked(text, raw, sourceText)
}

// EncodedBytes returns the exact bytes Save would persist for text without
// writing them. Remote workspace synchronization uses this to preserve the
// document's selected encoding and BOM policy.
func (d *Document) EncodedBytes(text string) ([]byte, error) {
	raw, _, err := d.encoded(text)
	if err != nil {
		return nil, err
	}
	return []byte(raw), nil
}

// SaveWithLineSeparator saves editor text using an explicit line separator.
// The editor keeps LF internally, while the document service writes the
// selected separator to disk and retains the same snapshot checks as Save.
func (d *Document) SaveWithLineSeparator(text, separator string) (*Document, error) {
	if separator == "" || separator == "Auto" {
		return d.Save(text)
	}
	if separator != "LF" && separator != "CRLF" && separator != "CR" {
		return nil, ErrText
	}
	if d.Kind != TextFile || d.ReadOnly {
		return nil, ErrReadOnly
	}
	if !utf8.ValidString(text) || strings.ContainsAny(text, "\x00\r") {
		return nil, ErrText
	}
	ending := "\n"
	if separator == "CRLF" {
		ending = "\r\n"
	} else if separator == "CR" {
		ending = "\r"
	}
	sourceText := strings.ReplaceAll(strings.TrimPrefix(text, bom), "\n", ending)
	diskText := sourceText
	if d.NativeToASCII && strings.EqualFold(filepath.Ext(d.Path), ".properties") {
		diskText = EncodePropertiesASCII(diskText)
	}
	bytes, err := EncodeFileText(diskText, d.fileEncoding(), d.HasBOM || strings.HasPrefix(text, bom))
	if err != nil {
		return nil, err
	}
	raw := string(bytes)
	p := d.project
	p.saves.Lock()
	defer p.saves.Unlock()
	return d.saveLocked(text, raw, diskText)
}

func (d *Document) saveLocked(text, raw, sourceText string) (*Document, error) {
	p := d.project
	root, err := p.open()
	if err != nil {
		return nil, err
	}
	defer root.Close()
	dir, err := root.OpenRoot(filepath.Dir(d.Path))
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	return d.replace(root, dir, text, raw, sourceText)
}

func (d *Document) encoded(text string) (string, string, error) {
	if d.Kind != TextFile || d.ReadOnly {
		return "", "", ErrReadOnly
	}
	if !utf8.ValidString(text) || strings.ContainsAny(text, "\x00\r") {
		return "", "", ErrText
	}
	encodingName := d.fileEncoding()
	if text == d.Text && encodingName == d.sourceEncoding && d.HasBOM == d.sourceHasBOM && d.NativeToASCII == d.sourceNativeToASCII {
		return d.raw, d.sourceText, nil
	}
	sourceText := d.diskText(text)
	diskText := sourceText
	if d.NativeToASCII && strings.EqualFold(filepath.Ext(d.Path), ".properties") {
		diskText = EncodePropertiesASCII(diskText)
	}
	bytes, err := EncodeFileText(diskText, encodingName, d.HasBOM || strings.HasPrefix(text, bom))
	if err != nil {
		return "", "", err
	}
	return string(bytes), diskText, nil
}

func (d *Document) fileEncoding() string {
	if d.Encoding == "" {
		return "utf-8"
	}
	return d.Encoding
}

func (d *Document) WithEncoding(name string) (*Document, error) {
	canonical, ok := CanonicalFileEncoding(name)
	if !ok {
		return nil, fmt.Errorf("unknown file encoding %q", name)
	}
	if d.Kind != TextFile || d.ReadOnly {
		return nil, ErrReadOnly
	}
	next := *d
	next.Encoding = canonical
	if canonical != "utf-8" && canonical != "utf-16le" && canonical != "utf-16be" {
		next.HasBOM = false
	}
	return &next, nil
}

func (d *Document) WithBOM(hasBOM bool) (*Document, error) {
	if d.Kind != TextFile || d.ReadOnly || d.fileEncoding() != "utf-8" || d.NativeToASCII {
		return nil, fmt.Errorf("the byte-order mark can only be changed on writable UTF-8 text")
	}
	next := *d
	next.HasBOM = hasBOM
	return &next, nil
}

func (d *Document) ReloadWithEncoding(name string) (*Document, error) {
	canonical, ok := CanonicalFileEncoding(name)
	if !ok {
		return nil, fmt.Errorf("unknown file encoding %q", name)
	}
	return d.Folder().OpenEditorDocumentWithEncoding(d.Path, d.AsText, EncodingOptions{
		Fallback: canonical, Properties: canonical, NativeToASCII: d.NativeToASCII, ForceEncoding: true,
	})
}

func (d *Document) replace(root, dir *os.Root, text, raw, sourceText string) (*Document, error) {
	name := filepath.Base(d.Path)
	original, info, err := openRegular(dir, name, os.O_RDWR)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, ErrRegular) {
		return nil, ErrChanged
	}
	if err != nil {
		return nil, err
	}
	originalClosed := false
	defer func() {
		if !originalClosed {
			_ = original.Close()
		}
	}()
	if !os.SameFile(info, d.info) || info.Size() != int64(len(d.raw)) {
		return nil, ErrChanged
	}
	if info.Mode().Perm()&0222 == 0 {
		return nil, fs.ErrPermission
	}

	tempName, staged, err := stageText(dir, original, info, raw)
	if err != nil {
		return nil, err
	}
	defer dir.Remove(tempName)

	current, err := io.ReadAll(io.LimitReader(original, int64(len(d.raw))+1))
	if err != nil {
		return nil, err
	}
	entry, err := root.Lstat(d.Path)
	if err != nil || !os.SameFile(entry, info) || !entry.ModTime().Equal(info.ModTime()) ||
		entry.Mode() != info.Mode() || string(current) != d.raw {
		return nil, ErrChanged
	}
	// Close the target handle before renaming so Windows filesystems without
	// POSIX rename semantics do not fail with a sharing violation.
	originalClosed = true
	if err := original.Close(); err != nil {
		return nil, err
	}
	if err := dir.Rename(tempName, name); err != nil {
		return nil, err
	}
	hasBOM := fileHasBOM(raw, d.fileEncoding())
	return &Document{Path: d.Path, Text: text, LineEndings: lineEndings(sourceText), Encoding: d.fileEncoding(),
		HasBOM: hasBOM, NativeToASCII: d.NativeToASCII, AsText: d.AsText, project: d.project, raw: raw,
		sourceText: sourceText, sourceEncoding: d.fileEncoding(), sourceHasBOM: hasBOM,
		sourceNativeToASCII: d.NativeToASCII, info: staged}, nil
}

// SaveCopy creates a new sibling without overwriting an existing file. Copies
// are private to the user, including when the original has been deleted.
func (d *Document) SaveCopy(text string) (*Document, error) {
	raw, sourceText, err := d.encoded(text)
	if err != nil {
		return nil, err
	}
	root, err := d.project.open()
	if err != nil {
		return nil, err
	}
	defer root.Close()
	parent := filepath.Dir(d.Path)
	dir, err := root.OpenRoot(parent)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	tempName, info, err := stageText(dir, nil, nil, raw)
	if err != nil {
		return nil, err
	}
	defer dir.Remove(tempName)
	// A Go recovery copy ends in .copy so builds cannot pick it up as source.
	base := filepath.Base(d.Path) + ".copy"
	for i := 1; ; i++ {
		name := base
		if i > 1 {
			name += "-" + strconv.Itoa(i)
		}
		err := dir.Link(tempName, name)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		hasBOM := fileHasBOM(raw, d.fileEncoding())
		return &Document{Path: filepath.Join(parent, name), Text: text, LineEndings: lineEndings(sourceText),
			Encoding: d.fileEncoding(), HasBOM: hasBOM, NativeToASCII: d.NativeToASCII, project: d.project,
			raw: raw, sourceText: sourceText, sourceEncoding: d.fileEncoding(), sourceHasBOM: hasBOM,
			sourceNativeToASCII: d.NativeToASCII, info: info}, nil
	}
}

// stageText returns a closed, fully written sibling. The caller owns its
// directory entry and can publish it with one rename or exclusive link.
func stageText(dir *os.Root, original *os.File, info fs.FileInfo, raw string) (string, fs.FileInfo, error) {
	name := ".nativeidea-" + rand.Text()
	file, err := dir.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", nil, err
	}
	staged, err := writeStaged(file, original, info, raw)
	err = errors.Join(err, file.Close())
	if err != nil {
		dir.Remove(name)
		return "", nil, err
	}
	return name, staged, nil
}

func writeStaged(file, original *os.File, info fs.FileInfo, raw string) (fs.FileInfo, error) {
	if original != nil {
		if err := copyMetadata(original, file, info); err != nil {
			return nil, err
		}
	}
	if _, err := file.WriteString(raw); err != nil {
		return nil, err
	}
	if err := file.Sync(); err != nil {
		return nil, err
	}
	return file.Stat()
}
