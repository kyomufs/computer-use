package ocr

import (
	"errors"
	"math"
	"testing"

	"github.com/kyomufs/computer-use/internal/screen"
)

func parseMeta() screen.ScreenshotMeta {
	return screen.ScreenshotMeta{
		Path:              "/tmp/shots/shot.png",
		Screen:            "user",
		Kind:              "window",
		CoordinateSpace:   "logical",
		SourceRectLogical: screen.Rect{X: 100, Y: 200, W: 500, H: 400},
		ImagePx:           screen.ImageSize{W: 1000, H: 800},
		Monitor:           "DP-1",
		WindowID:          "0xabc",
		Scale:             1,
	}
}

const sampleParseTSV = "level\tpage_num\tblock_num\tpar_num\tline_num\tword_num\tleft\ttop\twidth\theight\tconf\ttext\n" +
	"1\t1\t1\t1\t1\t0\t0\t0\t1000\t800\t-1\t\n" +
	"4\t1\t1\t1\t1\t0\t100\t100\t200\t40\t-1\t\n" +
	"5\t1\t1\t1\t1\t1\t100\t100\t120\t40\t91.5\tПривет\n" +
	"5\t1\t1\t1\t1\t2\t240\t100\t60\t40\t84\tмир\n" +
	"5\t1\t1\t1\t2\t1\t100\t160\t100\t40\t70.25\tвторая\n" +
	"5\t1\t1\t1\t2\t2\t220\t160\t80\t40\t60\tстрока\n" +
	"5\t1\t2\t1\t1\t1\t100\t300\t100\t40\t88\tАбзац\n" +
	"5\t1\t2\t1\t1\t2\t210\t300\t0\t40\t50\t\n" +
	"5\t1\t2\t1\t2\t1\t100\t300\t100\t40\t-1\tмусор\n"

func TestParseTSVMapsBoxesAndGroups(t *testing.T) {
	res, err := ParseTSV([]byte(sampleParseTSV), parseMeta(), "rus+eng")
	if err != nil {
		t.Fatal(err)
	}
	if res.Engine != "tesseract" || res.Lang != "rus+eng" || res.Screen != "user" || res.Kind != "window" ||
		res.CoordinateSpace != "logical" || res.Path != "/tmp/shots/shot.png" || res.Monitor != "DP-1" || res.WindowID != "0xabc" {
		t.Fatalf("metadata not copied: %+v", res)
	}
	if res.SourceRectLogical != (screen.Rect{X: 100, Y: 200, W: 500, H: 400}) ||
		res.ImagePx != (screen.ImageSize{W: 1000, H: 800}) {
		t.Fatalf("source/image not copied: %+v", res)
	}
	if len(res.Blocks) != 2 {
		t.Fatalf("want 2 blocks, got %d: %+v", len(res.Blocks), res.Blocks)
	}
	b1 := res.Blocks[0]
	if len(b1.Lines) != 2 {
		t.Fatalf("want 2 lines in block 1, got %d", len(b1.Lines))
	}
	l1 := b1.Lines[0]
	if l1.Text != "Привет мир" || l1.BBox != (screen.Rect{X: 150, Y: 250, W: 100, H: 20}) {
		t.Fatalf("line 1 wrong: %+v", l1)
	}
	if len(l1.Words) != 2 || l1.Words[0] != (Word{Text: "Привет", BBox: screen.Rect{X: 150, Y: 250, W: 60, H: 20}, Confidence: 91.5}) {
		t.Fatalf("word 1 wrong: %+v", l1.Words)
	}
	if l1.Words[1].BBox != (screen.Rect{X: 220, Y: 250, W: 30, H: 20}) || l1.Words[1].Confidence != 84 {
		t.Fatalf("word 2 wrong: %+v", l1.Words[1])
	}
	if !almostEqual(l1.Confidence, 87.8) {
		t.Fatalf("line 1 confidence = %v, want 87.8", l1.Confidence)
	}
	l2 := b1.Lines[1]
	if l2.Text != "вторая строка" || l2.BBox != (screen.Rect{X: 150, Y: 280, W: 100, H: 20}) {
		t.Fatalf("line 2 wrong: %+v", l2)
	}
	if !almostEqual(l2.Confidence, 65.1) {
		t.Fatalf("line 2 confidence = %v, want 65.1", l2.Confidence)
	}
	if b1.BBox != (screen.Rect{X: 150, Y: 250, W: 100, H: 50}) || !almostEqual(b1.Confidence, 76.4) {
		t.Fatalf("block 1 wrong: %+v", b1)
	}
	if len(b1.Lines) > 0 && b1.Lines[0].Words == nil {
		t.Fatal("words must be a non-nil slice")
	}

	b2 := res.Blocks[1]
	if len(b2.Lines) != 1 {
		t.Fatalf("want 1 line in block 2 (empty and negative conf words skipped), got %d", len(b2.Lines))
	}
	if b2.Lines[0].Text != "Абзац" || b2.BBox != (screen.Rect{X: 150, Y: 350, W: 50, H: 20}) {
		t.Fatalf("block 2 wrong: %+v", b2)
	}
	wantText := "Привет мир\nвторая строка\n\nАбзац"
	if res.Text != wantText {
		t.Fatalf("text = %q, want %q", res.Text, wantText)
	}
}

func TestParseTSVEmpty(t *testing.T) {
	res, err := ParseTSV([]byte("level\tpage_num\tblock_num\n"), parseMeta(), DefaultLang)
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "" || res.Blocks == nil || len(res.Blocks) != 0 {
		t.Fatalf("empty OCR must have text \"\" and blocks [], got %+v", res)
	}
}

func TestParseTSVBadMeta(t *testing.T) {
	meta := parseMeta()
	meta.ImagePx = screen.ImageSize{}
	if _, err := ParseTSV([]byte(sampleParseTSV), meta, DefaultLang); !errors.Is(err, ErrFailed) {
		t.Fatalf("want OCR_FAILED, got %v", err)
	}
	meta = parseMeta()
	meta.SourceRectLogical.W = 0
	if _, err := ParseTSV(nil, meta, DefaultLang); !errors.Is(err, ErrFailed) {
		t.Fatalf("want OCR_FAILED, got %v", err)
	}
}

func TestMapRectScaleAndClamp(t *testing.T) {
	meta := screen.ScreenshotMeta{
		SourceRectLogical: screen.Rect{X: 100, Y: 50, W: 640, H: 360},
		ImagePx:           screen.ImageSize{W: 800, H: 450},
	}
	got, err := mapRect(screen.Rect{X: 100, Y: 100, W: 50, H: 25}, meta)
	if err != nil {
		t.Fatal(err)
	}
	if got != (screen.Rect{X: 180, Y: 130, W: 40, H: 20}) {
		t.Fatalf("scaled rect = %+v", got)
	}
	// Слово у самого края не должно выходить за source_rect_logical.
	got, err = mapRect(screen.Rect{X: 798, Y: 448, W: 10, H: 10}, meta)
	if err != nil {
		t.Fatal(err)
	}
	if got.X+got.W > 740 || got.Y+got.H > 410 || got.W < 1 || got.H < 1 {
		t.Fatalf("clamped rect out of source: %+v", got)
	}
}

func TestValidateLang(t *testing.T) {
	valid := []string{"rus+eng", "eng", "rus", "deu+eng+rus", "chi_sim+eng", "osd"}
	for _, l := range valid {
		if err := ValidateLang(l); err != nil {
			t.Errorf("ValidateLang(%q) = %v, want nil", l, err)
		}
	}
	invalid := []string{"", "rus+", "+eng", "rus++eng", "rus eng", "rus;rm", "rus+eng\n", "ru s", "rus/eng"}
	for _, l := range invalid {
		err := ValidateLang(l)
		if !errors.Is(err, screen.ErrInvalidArgument) {
			t.Errorf("ValidateLang(%q) = %v, want INVALID_ARGUMENT", l, err)
		}
	}
}

func almostEqual(a, b float64) bool {
	return math.Abs(a-b) < 1e-9
}
