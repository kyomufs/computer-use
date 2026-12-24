package screen

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func TestPhysicalSize(t *testing.T) {
	d := Display{Rect: Rect{W: 1080, H: 1920}, PhysicalWidth: 1920, PhysicalHeight: 1080, Scale: 1, Transform: 1}
	w, h := PhysicalSize(d)
	if w != 1080 || h != 1920 {
		t.Fatalf("transform odd swap: got %dx%d", w, h)
	}
	d2 := Display{Rect: Rect{W: 1920, H: 1200}, Scale: 1.5}
	w, h = PhysicalSize(d2)
	if w != 2880 || h != 1800 {
		t.Fatalf("fallback from rect*scale: got %dx%d", w, h)
	}
}

func TestLogicalToPixelScaleTransformNegativeX(t *testing.T) {
	d := Display{
		Name: "eDP-1", Rect: Rect{X: -1920, Y: 0, W: 1080, H: 1920},
		PhysicalWidth: 1920, PhysicalHeight: 1080, Scale: 1, Transform: 1,
	}
	r := Rect{X: -1920, Y: 0, W: 1080, H: 1920}
	px, err := LogicalToPixel(d, r)
	if err != nil {
		t.Fatal(err)
	}
	if px != (Rect{X: 0, Y: 0, W: 1080, H: 1920}) {
		t.Fatalf("full rotated display wrong: %+v", px)
	}
	sub := Rect{X: -1820, Y: 100, W: 100, H: 200}
	px, err = LogicalToPixel(d, sub)
	if err != nil {
		t.Fatal(err)
	}
	if px != (Rect{X: 100, Y: 100, W: 100, H: 200}) {
		t.Fatalf("sub rotated display wrong: %+v", px)
	}

	// Другой монитор: scale 1.5, физический 2880x1800, логический 1920x1200.
	d2 := Display{
		Name: "main", Rect: Rect{X: 0, Y: 0, W: 1920, H: 1200},
		PhysicalWidth: 2880, PhysicalHeight: 1800, Scale: 1.5, Transform: 0,
	}
	px, err = LogicalToPixel(d2, Rect{X: 100, Y: 200, W: 400, H: 300})
	if err != nil {
		t.Fatal(err)
	}
	if px != (Rect{X: 150, Y: 300, W: 600, H: 450}) {
		t.Fatalf("scale 1.5 mapping wrong: %+v", px)
	}
	if _, err := LogicalToPixel(d2, Rect{X: 1900, Y: 0, W: 100, H: 10}); !errors.Is(err, ErrRegionOutOfBounds) {
		t.Fatalf("expected REGION_OUT_OF_BOUNDS, got %v", err)
	}
	if _, err := LogicalToPixel(d2, Rect{X: 0, Y: 0, W: 0, H: 10}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected INVALID_ARGUMENT, got %v", err)
	}
}

func TestDisplayForRegionMultiMonitor(t *testing.T) {
	displays := []Display{
		{ID: 0, Name: "eDP-1", Rect: Rect{X: -1920, Y: 0, W: 1920, H: 1080}},
		{ID: 1, Name: "HDMI-A-1", Rect: Rect{X: 0, Y: 0, W: 1920, H: 1080}},
	}
	d, err := DisplayForRegion(displays, Rect{X: -100, Y: 10, W: 50, H: 50})
	if err != nil || d.Name != "eDP-1" {
		t.Fatalf("negative-x display: %+v %v", d, err)
	}
	d, err = DisplayForRegion(displays, Rect{X: 100, Y: 10, W: 50, H: 50})
	if err != nil || d.Name != "HDMI-A-1" {
		t.Fatalf("second display: %+v %v", d, err)
	}
	if _, err := DisplayForRegion(displays, Rect{X: -100, Y: 10, W: 300, H: 50}); !errors.Is(err, ErrRegionOutOfBounds) {
		t.Fatalf("spanning region must be REGION_OUT_OF_BOUNDS, got %v", err)
	}
	if _, err := DisplayForRegion(displays, Rect{X: 5000, Y: 0, W: 10, H: 10}); !errors.Is(err, ErrRegionOutOfBounds) {
		t.Fatalf("outside region must be REGION_OUT_OF_BOUNDS, got %v", err)
	}
	if _, err := DisplayForRegion(displays, Rect{X: 0, Y: 0, W: 0, H: 10}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("zero region must be INVALID_ARGUMENT, got %v", err)
	}
	bad := []Display{{ID: 0, Name: "a", Rect: Rect{X: 0, Y: 0, W: 100, H: 100}}, {ID: 1, Name: "b", Rect: Rect{X: 0, Y: 0, W: 100, H: 100}}}
	if _, err := DisplayForRegion(bad, Rect{X: 10, Y: 10, W: 10, H: 10}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("ambiguous display must be INVALID_ARGUMENT, got %v", err)
	}
	if _, err := DisplayByID(displays, 99); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("unknown display must be INVALID_ARGUMENT, got %v", err)
	}
}

func TestClipUnionBestDisplay(t *testing.T) {
	if r, ok := ClipRect(Rect{X: -10, Y: -10, W: 50, H: 50}, Rect{X: 0, Y: 0, W: 100, H: 100}); !ok || r != (Rect{X: 0, Y: 0, W: 40, H: 40}) {
		t.Fatalf("clip wrong: %+v %v", r, ok)
	}
	if _, ok := ClipRect(Rect{X: 200, Y: 0, W: 10, H: 10}, Rect{X: 0, Y: 0, W: 100, H: 100}); ok {
		t.Fatal("non-overlap must be false")
	}
	u := UnionRects(Rect{X: -1920, Y: 0, W: 1920, H: 1080}, Rect{X: 0, Y: 0, W: 1920, H: 1080})
	if u != (Rect{X: -1920, Y: 0, W: 3840, H: 1080}) {
		t.Fatalf("union wrong: %+v", u)
	}
	displays := []Display{
		{ID: 0, Name: "eDP-1", Rect: Rect{X: 0, Y: 0, W: 1000, H: 1000}},
		{ID: 1, Name: "HDMI-A-1", Rect: Rect{X: 1000, Y: 0, W: 1000, H: 1000}},
	}
	w := Window{Rect: Rect{X: 700, Y: 100, W: 400, H: 300}}
	if d := BestDisplayForWindow(displays, w, ""); d == nil || d.Name != "eDP-1" {
		t.Fatalf("largest intersection expected eDP-1: %+v", d)
	}
	w.Rect = Rect{X: 1200, Y: 100, W: 300, H: 300}
	if d := BestDisplayForWindow(displays, w, "HDMI-A-1"); d == nil || d.ID != 1 {
		t.Fatalf("monitor name preference expected HDMI-A-1: %+v", d)
	}
	if d := BestDisplayForWindow(displays, Window{Rect: Rect{X: 5000, Y: 0, W: 10, H: 10}}, ""); d != nil {
		t.Fatalf("off-screen window expected nil, got %+v", d)
	}
}

func writeTestPNG(t *testing.T, path string, w, h int) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: 77, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestSaveScreenshotCropAndMove(t *testing.T) {
	t.Setenv("CU_CACHE_DIR", t.TempDir())
	src := filepath.Join(t.TempDir(), "src.png")
	writeTestPNG(t, src, 200, 100)
	crop := Rect{X: 10, Y: 20, W: 30, H: 40}
	pngBytes, path, size, err := saveScreenshot("test", src, &crop)
	if err != nil {
		t.Fatal(err)
	}
	if size != (ImageSize{W: 30, H: 40}) {
		t.Fatalf("image_px wrong: %+v", size)
	}
	if len(pngBytes) == 0 || path == "" {
		t.Fatal("empty result")
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds().Dx() != 30 || img.Bounds().Dy() != 40 {
		t.Fatalf("cropped png size wrong: %v", img.Bounds())
	}
	r, g, b, _ := img.At(0, 0).RGBA()
	if r>>8 != 10 || g>>8 != 20 || b>>8 != 77 {
		t.Fatalf("cropped pixel wrong: %d,%d,%d", r>>8, g>>8, b>>8)
	}
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Fatalf("source should be removed after crop: %v", err)
	}

	src2 := filepath.Join(t.TempDir(), "src2.png")
	writeTestPNG(t, src2, 50, 60)
	_, path2, size2, err := saveScreenshot("test", src2, nil)
	if err != nil {
		t.Fatal(err)
	}
	if size2 != (ImageSize{W: 50, H: 60}) || path2 == "" {
		t.Fatalf("full move wrong: %+v %q", size2, path2)
	}
	if _, err := os.Stat(path2); err != nil {
		t.Fatal(err)
	}

	src3 := filepath.Join(t.TempDir(), "src3.png")
	writeTestPNG(t, src3, 50, 60)
	bad := Rect{X: 40, Y: 0, W: 20, H: 10}
	if _, _, _, err := saveScreenshot("test", src3, &bad); !errors.Is(err, ErrRegionOutOfBounds) {
		t.Fatalf("out-of-bounds crop expected REGION_OUT_OF_BOUNDS, got %v", err)
	}
	if _, err := os.Stat(src3); !os.IsNotExist(err) {
		t.Fatalf("source should be removed after bad crop: %v", err)
	}
}
