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

func TestSharpenPreservesFlatAndAmplifiesEdge(t *testing.T) {
	flat := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for i := 0; i < len(flat.Pix); i += 4 {
		flat.Pix[i], flat.Pix[i+1], flat.Pix[i+2], flat.Pix[i+3] = 100, 100, 100, 255
	}
	got := Sharpen(flat, 1.0)
	if got.RGBAAt(1, 1).R != 100 || got.RGBAAt(2, 2).R != 100 {
		t.Fatalf("flat region changed: %+v", got.RGBAAt(1, 1))
	}

	edge := image.NewRGBA(image.Rect(0, 0, 3, 3))
	for y := 0; y < 3; y++ {
		for x := 0; x < 3; x++ {
			v := uint8(50)
			if x == 1 && y == 1 {
				v = 150
			}
			edge.SetRGBA(x, y, color.RGBA{R: v, G: v, B: v, A: 255})
		}
	}
	sharp := Sharpen(edge, 1.0)
	if sharp.RGBAAt(0, 0).R >= edge.RGBAAt(0, 0).R {
		t.Fatalf("neighbor of bright center should darken: got %d", sharp.RGBAAt(0, 0).R)
	}
}
