package viewer

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"
)

func encodeTestPNG(t *testing.T, w, h int, paint func(x, y int) color.NRGBA) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetNRGBA(x, y, paint(x, y))
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestIsComparableImagePath(t *testing.T) {
	for _, ok := range []string{"a.png", "photo.JPG", "x.jpeg", "anim.gif", "hero.webp"} {
		if !IsComparableImagePath(ok) {
			t.Fatalf("IsComparableImagePath(%q) = false, want true", ok)
		}
	}
	for _, no := range []string{"main.go", "icon.svg", "README.md", ""} {
		if IsComparableImagePath(no) {
			t.Fatalf("IsComparableImagePath(%q) = true, want false", no)
		}
	}
}

func TestComputeImagePixelDiff(t *testing.T) {
	before := encodeTestPNG(t, 4, 4, func(x, y int) color.NRGBA {
		return color.NRGBA{R: 20, G: 40, B: 60, A: 255}
	})
	identical, err := ComputeImagePixelDiff(before, before)
	if err != nil {
		t.Fatal(err)
	}
	if identical.ChangedPixels != 0 || identical.TotalPixels != 16 || identical.ChangePercent != 0 {
		t.Fatalf("identical diff = %+v", identical)
	}

	after := encodeTestPNG(t, 4, 4, func(x, y int) color.NRGBA {
		if x == 1 && y == 2 {
			return color.NRGBA{R: 255, G: 255, B: 255, A: 255}
		}
		return color.NRGBA{R: 20, G: 40, B: 60, A: 255}
	})
	changed, err := ComputeImagePixelDiff(before, after)
	if err != nil {
		t.Fatal(err)
	}
	if changed.ChangedPixels != 1 || changed.TotalPixels != 16 || len(changed.DiffPNG) == 0 {
		t.Fatalf("changed diff = %+v", changed)
	}
	decoded, _, err := image.Decode(bytes.NewReader(changed.DiffPNG))
	if err != nil {
		t.Fatal(err)
	}
	gotColor := color.NRGBAModel.Convert(decoded.At(1, 2)).(color.NRGBA)
	if gotColor.R != 255 || gotColor.G != 45 || gotColor.B != 85 {
		t.Fatalf("changed pixel highlight = %+v, want magenta-red (255,45,85)", gotColor)
	}

	// Single-sided added image (before == nil)
	added, err := ComputeImagePixelDiff(nil, after)
	if err != nil || added.ChangedPixels != 16 || added.BeforeWidth != 0 || added.AfterWidth != 4 {
		t.Fatalf("added image diff = (%+v, %v)", added, err)
	}
}
