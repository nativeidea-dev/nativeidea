package workbench

import (
	"context"
	"io"
	"io/fs"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type pendingMarkdownImageImport struct {
	start, end int
	cancel     context.CancelFunc
}

func (d *document) cancelPendingImageImports() {
	if d == nil {
		return
	}
	for pending := range d.pendingImageImports {
		if pending.cancel != nil {
			pending.cancel()
		}
	}
}

func (d *document) trackMarkdownImageImports(before, after string) {
	if len(d.pendingImageImports) == 0 {
		return
	}
	edit := editorReplacement(before, after)
	old := workspace.IndexText(before)
	start, end := old.Offset(workspace.Position(edit.Range.Start)), old.Offset(workspace.Position(edit.Range.End))
	newEnd := start + len(edit.Text)
	mapOffset := func(offset int) int {
		if offset < start {
			return offset
		}
		if offset <= end {
			return newEnd
		}
		return offset + newEnd - end
	}
	for pending := range d.pendingImageImports {
		pending.start, pending.end = mapOffset(pending.start), mapOffset(pending.end)
	}
}

func isMarkdownImageName(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".avif", ".bmp", ".svg", ".ico", ".tif", ".tiff":
		return true
	}
	return false
}

func markdownImageName(file core.PastedFile, pattern string, now time.Time) string {
	if file.Name != "" && file.Name != "image.png" && isMarkdownImageName(file.Name) {
		return filepath.Base(strings.ReplaceAll(file.Name, `\`, "/"))
	}
	if pattern = strings.TrimSpace(pattern); pattern == "" {
		pattern = "image-{timestamp}"
	}
	stem := strings.Map(func(r rune) rune {
		if r < ' ' || strings.ContainsRune(`<>:"/\|?*`, r) {
			return '-'
		}
		return r
	}, strings.ReplaceAll(pattern, "{timestamp}", now.Format("20060102-150405")))
	return stem + filepath.Ext(imagePathForMIME(file.MIME))
}

func fileDropImages(uris []string) bool {
	return len(uris) != 0 && !slices.ContainsFunc(uris, func(uri string) bool {
		u, err := url.Parse(uri)
		return err != nil || !isMarkdownImageName(u.Path) && !isMarkdownImageName(u.Fragment)
	})
}

func readMarkdownImage(uri string) (core.PastedFile, error) {
	file, err := core.FileFromURL(uri)
	if err != nil {
		return core.PastedFile{}, err
	}
	if file.Size > workspace.MaxMarkdownImageSize {
		return core.PastedFile{}, workspace.ErrFileSize
	}
	if file.Path != "" {
		data, err := workspace.ReadMarkdownImage(file.Path)
		return core.PastedFile{Name: file.Name, MIME: file.MIME, Data: data}, err
	}
	input, err := file.Open()
	if err != nil {
		return core.PastedFile{}, err
	}
	defer input.Close()
	data, err := io.ReadAll(io.LimitReader(input, workspace.MaxMarkdownImageSize+1))
	return core.PastedFile{Name: file.Name, MIME: file.MIME, Data: data}, err
}

func (w *workbench) pasteMarkdownImages(cx *core.Scope, b *buffer, event core.PasteEvent) bool {
	if fileDropImages(event.URIs) {
		return w.importMarkdownImages(cx, b, nil, event.URIs)
	}
	var images []core.PastedFile
	for _, file := range event.Files {
		if imagePathForMIME(file.MIME) != "" || isMarkdownImageName(file.Name) {
			images = append(images, file)
		}
	}
	if len(images) == 0 {
		return false
	}
	return w.importMarkdownImages(cx, b, images, nil)
}

func (w *workbench) importMarkdownImages(cx *core.Scope, b *buffer, images []core.PastedFile, uris []string) bool {
	disk := b.disk
	if disk == nil || b.markdown == nil || b.isReadOnly() || b.composing.Get() || w.closing.Get() {
		return false
	}
	selections := b.ref.Selections()
	if len(selections) == 0 {
		return false
	}
	selection := selections[len(selections)-1]
	start, end := selection.Anchor, selection.Head
	if comparePosition(start, end) > 0 {
		start, end = end, start
	}
	if len(uris) > 0 {
		start = end
	}
	importCtx, cancel := context.WithCancel(cx.Context())
	now := w.cx.WallTime()
	tree, path := w.project.Get(), b.path.Get()
	index := workspace.IndexText(b.text)
	pending := &pendingMarkdownImageImport{
		start:  index.Offset(workspace.Position(start)),
		end:    index.Offset(workspace.Position(end)),
		cancel: cancel,
	}
	if b.pendingImageImports == nil {
		b.pendingImageImports = make(map[*pendingMarkdownImageImport]struct{})
	}
	b.pendingImageImports[pending] = struct{}{}
	prefs := w.currentEditorGeneral.Get()
	go func() {
		var links, paths []string
		var failure error
		for _, uri := range uris {
			if importCtx.Err() != nil {
				break
			}
			file, err := readMarkdownImage(uri)
			if err != nil {
				failure = err
				images = nil
				break
			}
			images = append(images, file)
		}
		for _, file := range images {
			if importCtx.Err() != nil {
				break
			}
			name := file.Name
			if len(uris) == 0 {
				name = markdownImageName(file, prefs.ImageNamePattern, now)
			}
			if !isMarkdownImageName(name) {
				failure = fs.ErrInvalid
				break
			}
			target, link, err := disk.SaveMarkdownImage(importCtx, prefs.ImageFolder, name, file.Data)
			if err != nil {
				failure = err
				break
			}
			paths = append(paths, target)
			links = append(links, "![]("+link+")")
		}
		w.cx.Post(func() {
			defer cancel()
			delete(b.pendingImageImports, pending)
			if importCtx.Err() != nil || w.project.Get() != tree || b.path.Get() != path || b.isReadOnly() || !slices.Contains(b.group.tabs.Get(), b) {
				return
			}
			if tree != nil && filepath.IsLocal(path) {
				for _, file := range paths {
					tree.read(filepath.Dir(file))
				}
				tree.read(filepath.Dir(path))
			}
			if failure != nil {
				b.message.Set(locales.MarkdownImageImportFailed(w.cx, w.reason(failure)))
			}
			if len(links) != 0 && !b.composing.Get() {
				current := workspace.IndexText(b.text)
				span := editor.Range{Start: editor.Position(current.Position(pending.start)), End: editor.Position(current.Position(pending.end))}
				b.ref.Edit([]editor.Edit{{Range: span, Text: strings.Join(links, "\n")}})
			}
		})
	}()
	return true
}
