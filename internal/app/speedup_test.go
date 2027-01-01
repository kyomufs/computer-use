package app

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kyomufs/computer-use/internal/ocr"
	"github.com/kyomufs/computer-use/internal/policy"
	"github.com/kyomufs/computer-use/internal/screen"
)

func makeShot(t *testing.T, dir string, w, h int) (screen.ScreenshotResult, []byte) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: 200, G: 220, B: 255, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "screen.png")
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	meta := screen.ScreenshotMeta{
		Path:              path,
		Screen:            "agent",
		Kind:              "screen",
		CoordinateSpace:   "logical",
		SourceRectLogical: screen.Rect{X: 0, Y: 0, W: w, H: h},
		ImagePx:           screen.ImageSize{W: w, H: h},
		Scale:             1,
	}
	return screen.ScreenshotResult{Meta: meta, PNG: buf.Bytes()}, buf.Bytes()
}

func TestScreenshotModelImageCompression(t *testing.T) {
	shot, _ := makeShot(t, t.TempDir(), 200, 100)
	fake := &fakeBackend{shotResult: shot}
	a := newTestApp(fake)
	res, err := a.RunTool("screenshot", map[string]any{
		"screen": "agent", "format": "jpeg", "max_width": 100, "quality": 85,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.MimeType != "image/jpeg" {
		t.Fatalf("mime = %q, want image/jpeg", res.MimeType)
	}
	img, err := jpeg.Decode(bytes.NewReader(res.Image))
	if err != nil {
		t.Fatalf("result is not JPEG: %v", err)
	}
	if got := img.Bounds(); got.Dx() != 100 || got.Dy() != 50 {
		t.Fatalf("jpeg size = %dx%d, want 100x50", got.Dx(), got.Dy())
	}
	// Файл на диске обязан остаться исходным PNG для OCR.
	if !bytes.Equal(fake.shotResult.PNG, shot.PNG) || fake.shotResult.Meta.Path != shot.Meta.Path {
		t.Fatal("disk PNG must not be modified by model compression")
	}
	if !strings.Contains(res.Text, `"path": "`+shot.Meta.Path+`"`) {
		t.Fatalf("metadata lost: %s", res.Text)
	}

	for _, bad := range []map[string]any{
		{"screen": "agent", "format": "webp"},
		{"screen": "agent", "quality": 0},
		{"screen": "agent", "max_width": -1},
	} {
		if _, err := a.RunTool("screenshot", bad); !errors.Is(err, screen.ErrInvalidArgument) {
			t.Fatalf("args %v: want INVALID_ARGUMENT, got %v", bad, err)
		}
	}
}

func TestWindowScreenshotModelImageCompression(t *testing.T) {
	shot, _ := makeShot(t, t.TempDir(), 120, 80)
	fake := &fakeBackend{shotResult: shot}
	a := newTestApp(fake)
	res, err := a.RunTool("window_screenshot", map[string]any{
		"screen": "agent", "window_id": "0x1", "format": "png", "max_width": 60,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.MimeType != "image/png" {
		t.Fatalf("mime = %q, want image/png", res.MimeType)
	}
	img, err := png.Decode(bytes.NewReader(res.Image))
	if err != nil {
		t.Fatalf("result is not PNG: %v", err)
	}
	if got := img.Bounds(); got.Dx() != 60 || got.Dy() != 40 {
		t.Fatalf("png size = %dx%d, want 60x40", got.Dx(), got.Dy())
	}
}

func TestBatchObserveScreenshot(t *testing.T) {
	a, fake := newS6App(t, policy.Full, policy.Full)
	shot, _ := makeShot(t, t.TempDir(), 200, 100)
	fake.shotResult = shot
	args := batchArgs("agent", map[string]any{
		"observe": map[string]any{"kind": "screenshot", "settle_ms": float64(0)},
	}, step("type", map[string]any{"text": "hi"}))
	res, err := a.RunTool("batch", args)
	if err != nil {
		t.Fatal(err)
	}
	if len(fake.typeCalls) != 1 || fake.typeCalls[0] != "hi" {
		t.Fatalf("type calls = %v", fake.typeCalls)
	}
	if res.MimeType != "image/jpeg" || len(res.Image) == 0 {
		t.Fatalf("observe must attach JPEG, mime=%q len=%d", res.MimeType, len(res.Image))
	}
	img, err := jpeg.Decode(bytes.NewReader(res.Image))
	if err != nil {
		t.Fatalf("observe image is not JPEG: %v", err)
	}
	if img.Bounds().Dx() != 200 || img.Bounds().Dy() != 100 {
		t.Fatalf("observe jpeg size = %v", img.Bounds())
	}
	if !strings.Contains(res.Text, `"observation"`) || !strings.Contains(res.Text, `"executed": 1`) {
		t.Fatalf("batch text lacks observation/results: %s", res.Text)
	}
}

func TestBatchObserveOCRFastCompact(t *testing.T) {
	a, fake := newS6App(t, policy.Full, policy.Full)
	shot, _ := makeShot(t, t.TempDir(), 100, 100)
	fake.shotResult = shot
	calls := 0
	a.OCR = &ocr.OCR{Run: func(ctx context.Context, p, lang string) ([]byte, error) {
		calls++
		return []byte("level\tpage_num\tblock_num\tpar_num\tline_num\tword_num\tleft\ttop\twidth\theight\tconf\ttext\n" +
			"1\t1\t1\t1\t1\t0\t0\t0\t50\t50\t-1\t\n" +
			"4\t1\t1\t1\t1\t0\t10\t10\t20\t10\t-1\t\n" +
			"5\t1\t1\t1\t1\t1\t10\t10\t10\t10\t90\tHi\n"), nil
	}}
	args := batchArgs("agent", map[string]any{
		"observe": map[string]any{"kind": "ocr", "fast": true, "settle_ms": float64(0), "lang": "eng"},
	}, step("type", map[string]any{"text": "x"}))
	res, err := a.RunTool("batch", args)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 || len(res.Image) != 0 {
		t.Fatalf("ocr calls=%d image=%d", calls, len(res.Image))
	}
	out, ok := res.Data.(map[string]any)
	if !ok {
		t.Fatalf("batch Data type %T", res.Data)
	}
	obs, ok := out["observation"].(ocr.Result)
	if !ok {
		t.Fatalf("observation type %T", out["observation"])
	}
	if obs.Blocks != nil || len(obs.Lines) != 1 || obs.Lines[0].Text != "Hi" {
		t.Fatalf("compact OCR observation wrong: %+v", obs)
	}
	if len(obs.Warnings) == 0 {
		t.Fatal("fast OCR warning missing in batch observation")
	}
	if !strings.Contains(res.Text, `"observation"`) {
		t.Fatalf("text lacks observation: %s", res.Text)
	}
}

func TestBatchObserveErrorKeepsActions(t *testing.T) {
	a, fake := newS6App(t, policy.Full, policy.Full)
	fake.shotErr = errors.New("boom")
	args := batchArgs("agent", map[string]any{
		"observe": map[string]any{"kind": "screenshot", "settle_ms": float64(0)},
	}, step("type", map[string]any{"text": "ok"}))
	res, err := a.RunTool("batch", args)
	if err != nil {
		t.Fatalf("observation failure must not fail completed batch: %v", err)
	}
	if len(fake.typeCalls) != 1 || len(res.Image) != 0 {
		t.Fatalf("type calls=%d image=%d", len(fake.typeCalls), len(res.Image))
	}
	if !strings.Contains(res.Text, "observation_error") || !strings.Contains(res.Text, "boom") {
		t.Fatalf("observation_error missing: %s", res.Text)
	}
}

func TestBatchObserveValidation(t *testing.T) {
	a, fake := newS6App(t, policy.Full, policy.Full)
	bad := []any{
		"x",
		map[string]any{"kind": "nope"},
		map[string]any{"kind": "screenshot", "settle_ms": -1},
		map[string]any{"kind": "screenshot", "format": "webp"},
		map[string]any{"kind": "ocr", "lang": "rus;id"},
		map[string]any{"kind": "ocr", "detail": "words"},
		map[string]any{"kind": "screenshot", "window_id": "0x1", "region": map[string]any{"x": 0, "y": 0, "w": 1, "h": 1}},
	}
	for _, obs := range bad {
		args := batchArgs("agent", map[string]any{"observe": obs}, step("type", map[string]any{"text": "x"}))
		if _, err := a.RunTool("batch", args); !errors.Is(err, screen.ErrInvalidArgument) {
			t.Fatalf("observe %v: want INVALID_ARGUMENT, got %v", obs, err)
		}
	}
	if len(fake.typeCalls) != 0 {
		t.Fatalf("invalid observe must not execute actions: %v", fake.typeCalls)
	}
}
