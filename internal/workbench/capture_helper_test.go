package workbench

import "image"

func captureIsBlack(shot image.Image) bool {
	bounds := shot.Bounds()
	r, g, b, _ := shot.At(bounds.Max.X-30, bounds.Max.Y-30).RGBA()
	return r == 0 && g == 0 && b == 0
}
