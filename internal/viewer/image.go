package viewer

import (
	"bytes"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"path/filepath"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/webp"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

type Image struct {
	source core.ImageSource
	svg    *core.SVG
	size   core.Size
}

func ReadImage(disk *workspace.Document) (*Image, error) {
	data, err := disk.ImageBytes()
	if err != nil {
		return nil, err
	}
	return DecodeImage(data, disk.Path)
}

func DecodeImage(data []byte, path string) (*Image, error) {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".svg":
		svg, err := core.ParseSVG(data)
		if err != nil {
			return nil, err
		}
		w, h := svg.Size()
		if w <= 0 || h <= 0 {
			w, h = 300, 150
		}
		return &Image{svg: svg, size: core.Size{Width: w, Height: h}}, nil
	}
	result := &Image{source: core.ImageSource{Data: data}}
	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		// These formats can be decoded by the platform's image service.
		switch strings.ToLower(filepath.Ext(path)) {
		case ".ico", ".avif":
			return result, nil
		default:
			return nil, err
		}
	}
	if config.Width <= 0 || config.Height <= 0 || int64(config.Width)*int64(config.Height) > 100_000_000 {
		return nil, workspace.ErrFileSize
	}
	result.size = core.Size{Width: core.Points(config.Width), Height: core.Points(config.Height)}
	result.source.Size = result.size
	return result, nil
}

func (im *Image) View(id, label string, style func() core.Style, loaded func(core.Size), failed func(error)) core.Node {
	if im.svg != nil {
		return core.SVGView{TestID: id, Label: label, SVG: im.svg, StyleFunc: style}
	}
	return core.Image{TestID: id, Label: label, Source: im.source, StyleFunc: style,
		OnLoad: loaded, OnError: failed}
}

func (im *Image) Prepare(cx *core.Scope, done func(*Image, error)) {
	if im.size.Width > 0 && im.size.Height > 0 {
		done(im, nil)
		return
	}
	cx.ImageSize(im.source, func(size core.Size, err error) {
		if err == nil && (size.Width <= 0 || size.Height <= 0 || float64(size.Width)*float64(size.Height) > 100_000_000) {
			err = workspace.ErrFileSize
		}
		if err == nil {
			im.size, im.source.Size = size, size
		}
		done(im, err)
	})
}

func (im *Image) Size() core.Size { return im.size }

func (im *Image) Draw(d *core.Drawing, x, y core.Points, size core.Size) {
	if im.svg == nil {
		d.DrawImageIn(im.source, float32(x), float32(y), float32(size.Width), float32(size.Height))
		return
	}
	d.Save().Translate(float32(x), float32(y))
	im.svg.Draw(d, size, core.RGB(0x000000))
	d.Restore()
}
