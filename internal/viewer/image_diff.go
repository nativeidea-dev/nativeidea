package viewer

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/png"
	"path/filepath"
	"strings"
)

// ErrNoComparableImages is returned when neither revision supplies image data.
var ErrNoComparableImages = errors.New("no image data available to compare")

// IsComparableImagePath reports whether path names a raster image format
// supported by the native pixel-diff comparator (PNG, JPEG, GIF, WebP).
func IsComparableImagePath(path string) bool {
	switch strings.ToLower(filepath.Ext(strings.TrimSpace(path))) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp":
		return true
	default:
		return false
	}
}

// ImageDiffResult summarizes a native pixel-by-pixel comparison of two image
// revisions and includes a PNG-encoded visual difference image.
type ImageDiffResult struct {
	BeforeWidth   int
	BeforeHeight  int
	AfterWidth    int
	AfterHeight   int
	DiffWidth     int
	DiffHeight    int
	ChangedPixels int
	TotalPixels   int
	ChangePercent float64
	DiffPNG       []byte
}

// ComputeImagePixelDiff decodes beforeBytes and afterBytes (either may be empty
// for newly added or deleted images), computes pixel differences across the
// union bounding box, and encodes a PNG highlighting changed pixels in bright
// magenta-red over a muted grayscale reference of unchanged pixels.
func ComputeImagePixelDiff(beforeBytes, afterBytes []byte) (*ImageDiffResult, error) {
	if len(beforeBytes) == 0 && len(afterBytes) == 0 {
		return nil, ErrNoComparableImages
	}
	var beforeImg, afterImg image.Image
	var err error
	if len(beforeBytes) > 0 {
		beforeImg, _, err = image.Decode(bytes.NewReader(beforeBytes))
		if err != nil {
			return nil, err
		}
	}
	if len(afterBytes) > 0 {
		afterImg, _, err = image.Decode(bytes.NewReader(afterBytes))
		if err != nil {
			return nil, err
		}
	}
	var bw, bh, aw, ah int
	var bBounds, aBounds image.Rectangle
	if beforeImg != nil {
		bBounds = beforeImg.Bounds()
		bw, bh = bBounds.Dx(), bBounds.Dy()
	}
	if afterImg != nil {
		aBounds = afterImg.Bounds()
		aw, ah = aBounds.Dx(), aBounds.Dy()
	}
	dw := max(bw, aw)
	dh := max(bh, ah)
	if dw <= 0 || dh <= 0 || int64(dw)*int64(dh) > 25_000_000 {
		return nil, ErrNoComparableImages
	}

	diffCanvas := image.NewNRGBA(image.Rect(0, 0, dw, dh))
	changed := 0
	total := dw * dh

	for y := range dh {
		for x := range dw {
			inBefore := beforeImg != nil && x < bw && y < bh
			inAfter := afterImg != nil && x < aw && y < ah
			var bc, ac color.NRGBA
			if inBefore {
				bc = color.NRGBAModel.Convert(beforeImg.At(bBounds.Min.X+x, bBounds.Min.Y+y)).(color.NRGBA)
			}
			if inAfter {
				ac = color.NRGBAModel.Convert(afterImg.At(aBounds.Min.X+x, aBounds.Min.Y+y)).(color.NRGBA)
			}
			if inBefore && inAfter && bc == ac {
				// Dimmed grayscale for unchanged context so changed regions pop.
				lum := uint8((299*int(ac.R) + 587*int(ac.G) + 114*int(ac.B)) / 1000)
				muted := uint8((int(lum) + 255*2) / 3)
				alpha := ac.A
				if alpha < 80 {
					alpha = 80
				}
				diffCanvas.SetNRGBA(x, y, color.NRGBA{R: muted, G: muted, B: muted, A: alpha})
				continue
			}
			changed++
			switch {
			case !inBefore && inAfter:
				// Added area (new pixel/region): vivid green highlight
				diffCanvas.SetNRGBA(x, y, color.NRGBA{R: 46, G: 204, B: 113, A: 255})
			case inBefore && !inAfter:
				// Removed area: vivid red highlight
				diffCanvas.SetNRGBA(x, y, color.NRGBA{R: 235, G: 77, B: 75, A: 255})
			default:
				// Modified pixel: high-contrast magenta/crimson scaled by intensity delta
				diffCanvas.SetNRGBA(x, y, color.NRGBA{R: 255, G: 45, B: 85, A: 255})
			}
		}
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, diffCanvas); err != nil {
		return nil, err
	}
	pct := 0.0
	if total > 0 {
		pct = float64(changed) * 100.0 / float64(total)
	}
	return &ImageDiffResult{
		BeforeWidth:   bw,
		BeforeHeight:  bh,
		AfterWidth:    aw,
		AfterHeight:   ah,
		DiffWidth:     dw,
		DiffHeight:    dh,
		ChangedPixels: changed,
		TotalPixels:   total,
		ChangePercent: pct,
		DiffPNG:       buf.Bytes(),
	}, nil
}
