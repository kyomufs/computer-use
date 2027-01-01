package ocr

import (
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/kyomufs/computer-use/internal/screen"
)

func writeTestPNG(t *testing.T, dir string, w, h int) (string, []byte) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: 255, G: 255, B: 255, A: 255})
		}
	}
	path := filepath.Join(dir, "shot.png")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return path, raw
}

func TestRecognizeWithFastDownscalesAndRemaps(t *testing.T) {
	path, _ := writeTestPNG(t, t.TempDir(), 200, 100)
	meta := screen.ScreenshotMeta{
		Path:              path,
		Screen:            "user",
		SourceRectLogical: screen.Rect{X: 0, Y: 0, W: 200, H: 100},
		ImagePx:           screen.ImageSize{W: 200, H: 100},
	}
	var gotW, gotH int
	var gotPath string
	o := &OCR{Run: func(ctx context.Context, p, lang string) ([]byte, error) {
		gotPath = p
		f, err := os.Open(p)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		cfg, err := png.DecodeConfig(f)
		if err != nil {
			return nil, err
		}
		gotW, gotH = cfg.Width, cfg.Height
		return []byte("level\tpage_num\tblock_num\tpar_num\tline_num\tword_num\tleft\ttop\twidth\theight\tconf\ttext\n" +
			"1\t1\t1\t1\t1\t0\t0\t0\t100\t50\t-1\t\n" +
			"4\t1\t1\t1\t1\t0\t50\t25\t20\t10\t-1\t\n" +
			"5\t1\t1\t1\t1\t1\t50\t25\t20\t10\t90\tHi\n"), nil
	}}
	res, err := o.RecognizeWith(context.Background(), meta, "eng", Options{Fast: true})
	if err != nil {
		t.Fatal(err)
	}
	if gotW != 100 || gotH != 50 {
		t.Fatalf("fast raster = %dx%d, want 100x50", gotW, gotH)
	}
	if gotPath == path {
		t.Fatal("fast OCR must run on a downscaled copy")
	}
	if res.Path != path || res.ImagePx != meta.ImagePx {
		t.Fatalf("metadata not restored: path=%q image_px=%+v", res.Path, res.ImagePx)
	}
	if len(res.Blocks) != 1 || len(res.Blocks[0].Lines) != 1 {
		t.Fatalf("unexpected structure: %+v", res.Blocks)
	}
	got := res.Blocks[0].Lines[0].BBox
	if got != (screen.Rect{X: 100, Y: 50, W: 40, H: 20}) {
		t.Fatalf("fast bbox = %+v, want original logical coordinates", got)
	}
	if len(res.Warnings) == 0 {
		t.Fatal("fast OCR must warn about downscale")
	}
}

func TestRecognizeWithCacheByContent(t *testing.T) {
	path, raw := writeTestPNG(t, t.TempDir(), 100, 100)
	meta := screen.ScreenshotMeta{
		Path:              path,
		Screen:            "agent",
		SourceRectLogical: screen.Rect{X: 0, Y: 0, W: 100, H: 100},
		ImagePx:           screen.ImageSize{W: 100, H: 100},
	}
	calls := 0
	o := &OCR{Run: func(ctx context.Context, p, lang string) ([]byte, error) {
		calls++
		return []byte("level\tpage_num\tblock_num\tpar_num\tline_num\tword_num\tleft\ttop\twidth\theight\tconf\ttext\n" +
			"5\t1\t1\t1\t1\t1\t10\t20\t30\t15\t90\tHi\n"), nil
	}}
	for i := 0; i < 2; i++ {
		if _, err := o.RecognizeWith(context.Background(), meta, "eng", Options{CachePNG: raw}); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 1 {
		t.Fatalf("same frame must hit cache, runner calls=%d", calls)
	}
	other := append([]byte(nil), raw...)
	other[len(other)-1] ^= 0xff
	if _, err := o.RecognizeWith(context.Background(), meta, "eng", Options{CachePNG: other}); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("different frame bytes must miss cache, runner calls=%d", calls)
	}
	if _, err := o.RecognizeWith(context.Background(), meta, "rus", Options{CachePNG: other}); err != nil {
		t.Fatal(err)
	}
	if calls != 3 {
		t.Fatalf("different lang must miss cache, runner calls=%d", calls)
	}
	if _, err := o.RecognizeWith(context.Background(), meta, "eng", Options{CachePNG: raw, Fast: true}); err != nil {
		t.Fatal(err)
	}
	if calls != 4 {
		t.Fatalf("fast mode must miss normal cache, runner calls=%d", calls)
	}
}

func TestRecognizeWithFastEmptyFallsBackToFull(t *testing.T) {
	path, _ := writeTestPNG(t, t.TempDir(), 200, 100)
	meta := screen.ScreenshotMeta{
		Path:              path,
		Screen:            "agent",
		SourceRectLogical: screen.Rect{X: 0, Y: 0, W: 200, H: 100},
		ImagePx:           screen.ImageSize{W: 200, H: 100},
	}
	var paths []string
	o := &OCR{Run: func(ctx context.Context, p, lang string) ([]byte, error) {
		paths = append(paths, p)
		if p != path {
			// Уменьшенная копия: Tesseract вернул только пустые/пробельные строки.
			return []byte("level\tpage_num\tblock_num\tpar_num\tline_num\tword_num\tleft\ttop\twidth\theight\tconf\ttext\n" +
				"5\t1\t1\t1\t1\t1\t0\t0\t20\t10\t95\t \n"), nil
		}
		return []byte("level\tpage_num\tblock_num\tpar_num\tline_num\tword_num\tleft\ttop\twidth\theight\tconf\ttext\n" +
			"5\t1\t1\t1\t1\t1\t50\t25\t20\t10\t90\tHi\n"), nil
	}}
	res, err := o.RecognizeWith(context.Background(), meta, "eng", Options{Fast: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != 2 || paths[0] == path || paths[1] != path {
		t.Fatalf("runner paths = %v, want downscaled then full %q", paths, path)
	}
	if len(res.Lines) != 0 || len(res.Blocks) != 1 || len(res.Blocks[0].Lines) != 1 || res.Text != "Hi" {
		t.Fatalf("fallback result = %+v, want full-frame Hi", res)
	}
	if res.Path != path || res.ImagePx != meta.ImagePx {
		t.Fatalf("metadata not restored: path=%q image_px=%+v", res.Path, res.ImagePx)
	}
	got := res.Blocks[0].Lines[0].BBox
	if got != (screen.Rect{X: 50, Y: 25, W: 20, H: 10}) {
		t.Fatalf("fallback bbox = %+v, want full-frame coordinates", got)
	}
	if len(res.Warnings) == 0 {
		t.Fatal("fallback must add a warning")
	}
}
