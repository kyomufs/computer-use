package imageutil

import (
	"image"
	"image/color"
	"testing"
)

func TestResizeDownscalesAndAverages(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 4, 2))
	for x := 0; x < 4; x++ {
		for y := 0; y < 2; y++ {
			src.SetRGBA(x, y, color.RGBA{R: 255, G: uint8(x * 40), B: 0, A: 255})
		}
	}
	got := Resize(src, 2, 1)
	if got.Bounds().Dx() != 2 || got.Bounds().Dy() != 1 {
		t.Fatalf("bounds = %v, want 2x1", got.Bounds())
	}
	// Первые два исходных пикселя (G=0 и G=40) дают среднее G=20.
	if g := got.RGBAAt(0, 0).G; g != 20 {
		t.Fatalf("pixel(0,0).G = %d, want 20", g)
	}
	if r := got.RGBAAt(0, 0).R; r != 255 {
		t.Fatalf("pixel(0,0).R = %d, want 255", r)
	}
}

func TestDownscaleWidthKeepsAspectAndSmallImages(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 1920, 1080))
	got := DownscaleWidth(src, 1280)
	if got.Bounds().Dx() != 1280 || got.Bounds().Dy() != 720 {
		t.Fatalf("bounds = %v, want 1280x720", got.Bounds())
	}
	if DownscaleWidth(src, 0) != src || DownscaleWidth(src, 4000) != src {
		t.Fatal("small/disabled downscale must return the source image")
	}
}
