package app

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/kyomufs/computer-use/internal/ocr"
	"github.com/kyomufs/computer-use/internal/screen"
)

const appOCRTestTSV = "level\tpage_num\tblock_num\tpar_num\tline_num\tword_num\tleft\ttop\twidth\theight\tconf\ttext\n" +
	"5\t1\t1\t1\t1\t1\t100\t100\t120\t40\t91.5\tПривет\n"

func ocrTestShot() screen.ScreenshotResult {
	return screen.ScreenshotResult{
		PNG: []byte{1, 2, 3},
		Meta: screen.ScreenshotMeta{
			Path:              "/tmp/shot.png",
			Screen:            "user",
			Kind:              "window",
			CoordinateSpace:   "logical",
			SourceRectLogical: screen.Rect{X: 100, Y: 200, W: 500, H: 400},
			ImagePx:           screen.ImageSize{W: 1000, H: 800},
			Monitor:           "DP-1",
			WindowID:          "0xabc",
			Scale:             1,
		},
	}
}

func TestOCRTool(t *testing.T) {
	fake := &fakeBackend{shotResult: ocrTestShot()}
	var gotPath, gotLang string
	a := &App{
		User: fake, Agent: fake,
		OCR: &ocr.OCR{
			Timeout: time.Second,
			Run: func(ctx context.Context, path, lang string) ([]byte, error) {
				gotPath, gotLang = path, lang
				return []byte(appOCRTestTSV), nil
			},
		},
	}
	res, err := a.RunTool("ocr", map[string]any{"screen": "user", "window_id": "0xabc"})
	if err != nil {
		t.Fatal(err)
	}
	if fake.shotOpts.WindowID != "0xabc" || fake.shotOpts.Region != nil {
		t.Fatalf("screenshot opts wrong: %+v", fake.shotOpts)
	}
	if gotPath != "/tmp/shot.png" || gotLang != ocr.DefaultLang {
		t.Fatalf("ocr called path=%q lang=%q", gotPath, gotLang)
	}
	var out ocr.Result
	if err := json.Unmarshal([]byte(res.Text), &out); err != nil {
		t.Fatalf("ocr result is not json: %v\n%s", err, res.Text)
	}
	if out.Engine != "tesseract" || out.Lang != "rus+eng" || out.Text != "Привет" ||
		len(out.Blocks) != 0 || len(out.Lines) != 1 || len(out.Lines[0].Words) != 0 ||
		out.Lines[0].BBox != (screen.Rect{X: 150, Y: 250, W: 60, H: 20}) {
		t.Fatalf("ocr result wrong: %+v", out)
	}
	if _, ok := res.Data.(ocr.Result); !ok {
		t.Fatalf("Data type = %T, want ocr.Result", res.Data)
	}
	if res.Image != nil {
		t.Fatal("ocr must not return the screenshot image")
	}

	// detail=full возвращает вложенные blocks/lines/words.
	resFull, err := a.RunTool("ocr", map[string]any{"screen": "user", "window_id": "0xabc", "detail": "full"})
	if err != nil {
		t.Fatal(err)
	}
	var full ocr.Result
	if err := json.Unmarshal([]byte(resFull.Text), &full); err != nil {
		t.Fatalf("full ocr result is not json: %v\n%s", err, resFull.Text)
	}
	if len(full.Blocks) != 1 || len(full.Blocks[0].Lines[0].Words) != 1 ||
		full.Blocks[0].Lines[0].Words[0].BBox != (screen.Rect{X: 150, Y: 250, W: 60, H: 20}) {
		t.Fatalf("full ocr result wrong: %+v", full)
	}

	// Явный lang доходит до движка.
	if _, err := a.RunTool("ocr", map[string]any{"screen": "user", "lang": "eng", "region": map[string]any{"x": 0, "y": 0, "w": 10, "h": 10}}); err != nil {
		t.Fatal(err)
	}
	if gotLang != "eng" {
		t.Fatalf("lang = %q, want eng", gotLang)
	}
	if fake.shotOpts.Region == nil || fake.shotOpts.Region.W != 10 {
		t.Fatalf("region opts not passed: %+v", fake.shotOpts)
	}
}

func TestOCRToolErrors(t *testing.T) {
	fake := &fakeBackend{shotResult: ocrTestShot()}
	a := &App{User: fake, Agent: fake, OCR: &ocr.OCR{Run: func(ctx context.Context, path, lang string) ([]byte, error) {
		t.Fatal("runner must not be called on invalid lang")
		return nil, nil
	}}}
	fake.shotOpts = screen.ScreenshotOptions{}
	if _, err := a.RunTool("ocr", map[string]any{"screen": "user", "lang": "rus+;id"}); !errors.Is(err, screen.ErrInvalidArgument) {
		t.Fatalf("want INVALID_ARGUMENT, got %v", err)
	}
	if _, err := a.RunTool("ocr", map[string]any{"screen": "user", "detail": "verbose"}); !errors.Is(err, screen.ErrInvalidArgument) {
		t.Fatalf("want INVALID_ARGUMENT for bad detail, got %v", err)
	}
	if fake.shotOpts != (screen.ScreenshotOptions{}) {
		t.Fatalf("screenshot must not be called before lang validation: %+v", fake.shotOpts)
	}

	a.OCR = &ocr.OCR{Bin: "/nonexistent/tesseract-xyz"}
	_, err := a.RunTool("ocr", map[string]any{"screen": "user"})
	if !errors.Is(err, ocr.ErrUnavailable) || !strings.Contains(err.Error(), "OCR_UNAVAILABLE") {
		t.Fatalf("want OCR_UNAVAILABLE, got %v", err)
	}
}
