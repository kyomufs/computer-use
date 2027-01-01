package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/jpeg"
	"image/png"
	"os"
	"strings"
	"testing"

	"github.com/kyomufs/computer-use/internal/ocr"
	"github.com/kyomufs/computer-use/internal/policy"
	"github.com/kyomufs/computer-use/internal/screen"
)

type testOCRLine struct {
	text       string
	x, y, w, h int
}

func testTSV(lines ...testOCRLine) []byte {
	var b strings.Builder
	b.WriteString("level\tpage_num\tblock_num\tpar_num\tline_num\tword_num\tleft\ttop\twidth\theight\tconf\ttext\n")
	for i, ln := range lines {
		block := i + 1
		fmt.Fprintf(&b, "1\t1\t%d\t1\t1\t0\t%d\t%d\t%d\t%d\t-1\t\n", block, ln.x, ln.y, ln.w, ln.h)
		fmt.Fprintf(&b, "4\t1\t%d\t1\t1\t0\t%d\t%d\t%d\t%d\t-1\t\n", block, ln.x, ln.y, ln.w, ln.h)
		fmt.Fprintf(&b, "5\t1\t%d\t1\t1\t1\t%d\t%d\t%d\t%d\t90\t%s\n", block, ln.x, ln.y, ln.w, ln.h, ln.text)
	}
	return []byte(b.String())
}

func TestScreenshotDefaultFastModelImage(t *testing.T) {
	shot, _ := makeShot(t, t.TempDir(), 2000, 1000)
	fake := &fakeBackend{shotResult: shot}
	a := newTestApp(fake)

	res, err := a.RunTool("screenshot", map[string]any{"screen": "agent"})
	if err != nil {
		t.Fatal(err)
	}
	if res.MimeType != "image/jpeg" {
		t.Fatalf("default mime = %q, want image/jpeg", res.MimeType)
	}
	img, err := jpeg.Decode(bytes.NewReader(res.Image))
	if err != nil {
		t.Fatalf("default image is not JPEG: %v", err)
	}
	if got := img.Bounds(); got.Dx() != 1280 || got.Dy() != 640 {
		t.Fatalf("default jpeg size = %dx%d, want 1280x640", got.Dx(), got.Dy())
	}
	if !strings.Contains(res.Text, `"path": "`+shot.Meta.Path+`"`) {
		t.Fatalf("metadata lost: %s", res.Text)
	}

	res, err = a.RunTool("window_screenshot", map[string]any{"screen": "agent", "window_id": "0x1"})
	if err != nil {
		t.Fatal(err)
	}
	if res.MimeType != "image/jpeg" {
		t.Fatalf("window default mime = %q, want image/jpeg", res.MimeType)
	}
	img, err = jpeg.Decode(bytes.NewReader(res.Image))
	if err != nil || img.Bounds().Dx() != 1280 {
		t.Fatalf("window default jpeg invalid: err=%v bounds=%v", err, img.Bounds())
	}

	res, err = a.RunTool("screenshot", map[string]any{"screen": "agent", "format": "png", "max_width": 0})
	if err != nil {
		t.Fatal(err)
	}
	if res.MimeType != "image/png" {
		t.Fatalf("explicit png mime = %q", res.MimeType)
	}
	pimg, err := png.Decode(bytes.NewReader(res.Image))
	if err != nil || pimg.Bounds().Dx() != 2000 {
		t.Fatalf("explicit original png invalid: err=%v bounds=%v", err, pimg.Bounds())
	}

	res, err = a.RunTool("screenshot", map[string]any{"screen": "agent", "format": "png"})
	if err != nil {
		t.Fatal(err)
	}
	if res.MimeType != "image/png" {
		t.Fatalf("format=png mime = %q", res.MimeType)
	}
	pimg, err = png.Decode(bytes.NewReader(res.Image))
	if err != nil || pimg.Bounds().Dx() != 2000 {
		t.Fatalf("format=png without max_width must preserve size: err=%v bounds=%v", err, pimg.Bounds())
	}
}

func TestObserveAutoSnapshotWithImage(t *testing.T) {
	shot, _ := makeShot(t, t.TempDir(), 200, 100)
	a, fake := newS6App(t, policy.Full, policy.Full)
	fake.shotResult = shot
	fake.snapshot = map[string]any{"app": "termix", "ref_count": 2}

	res, err := a.RunTool("observe", map[string]any{"screen": "agent", "app": "termix"})
	if err != nil {
		t.Fatal(err)
	}
	data, ok := res.Data.(map[string]any)
	if !ok {
		t.Fatalf("data type = %T", res.Data)
	}
	if data["mode"] != "a11y" {
		t.Fatalf("mode = %v, want a11y", data["mode"])
	}
	if len(fake.snapshotApps) != 1 || fake.snapshotApps[0] != "termix" {
		t.Fatalf("snapshot apps = %v", fake.snapshotApps)
	}
	if fake.shotCalls != 1 || res.MimeType != "image/jpeg" || len(res.Image) == 0 {
		t.Fatalf("expected attached JPEG: shotCalls=%d mime=%q len=%d", fake.shotCalls, res.MimeType, len(res.Image))
	}
	if _, ok := data["observation"].(map[string]any); !ok {
		t.Fatalf("observation type = %T", data["observation"])
	}
}

func TestObserveA11yWithoutImageSkipsScreenshot(t *testing.T) {
	a, fake := newS6App(t, policy.Full, policy.Full)
	fake.snapshot = map[string]any{"app": "termix"}
	res, err := a.RunTool("observe", map[string]any{
		"screen": "agent", "include_image": false,
	})
	if err != nil {
		t.Fatal(err)
	}
	data := res.Data.(map[string]any)
	if data["mode"] != "a11y" {
		t.Fatalf("mode = %v", data["mode"])
	}
	if fake.shotCalls != 0 || len(res.Image) != 0 {
		t.Fatalf("include_image=false must not screenshot: calls=%d len=%d", fake.shotCalls, len(res.Image))
	}
}

func TestObserveAutoFallbackOCRAndScreenshot(t *testing.T) {
	shot, _ := makeShot(t, t.TempDir(), 200, 200)
	a, fake := newS6App(t, policy.Full, policy.Full)
	fake.shotResult = shot
	fake.snapshotErr = errors.New("A11Y_UNAVAILABLE: no bus")
	a.OCR = &ocr.OCR{Run: func(ctx context.Context, path, lang string) ([]byte, error) {
		return testTSV(testOCRLine{text: "Open", x: 10, y: 10, w: 40, h: 20}), nil
	}}

	res, err := a.RunTool("observe", map[string]any{"screen": "agent"})
	if err != nil {
		t.Fatal(err)
	}
	data := res.Data.(map[string]any)
	if data["mode"] != "ocr" {
		t.Fatalf("mode = %v, want ocr", data["mode"])
	}
	if _, ok := data["a11y_error"]; !ok {
		t.Fatal("a11y_error not reported")
	}
	obs, ok := data["observation"].(ocr.Result)
	if !ok {
		t.Fatalf("observation type = %T", data["observation"])
	}
	if len(obs.Lines) != 1 || obs.Lines[0].Text != "Open" || len(obs.Blocks) != 0 {
		t.Fatalf("observation must be compact OCR lines: %+v", obs)
	}
	foundFast := false
	for _, w := range obs.Warnings {
		if strings.Contains(w, "ocr.fast") {
			foundFast = true
		}
	}
	if !foundFast {
		t.Fatalf("auto OCR fallback must default fast=true, warnings=%v", obs.Warnings)
	}
	if res.MimeType != "image/jpeg" || len(res.Image) == 0 {
		t.Fatalf("observe must attach JPEG: mime=%q len=%d", res.MimeType, len(res.Image))
	}

	// Ошибка OCR при include_image=true — фолбэк на screenshot с ocr_error.
	a2, fake2 := newS6App(t, policy.Full, policy.Full)
	fake2.shotResult = shot
	fake2.snapshotErr = errors.New("A11Y_TIMEOUT")
	a2.OCR = &ocr.OCR{Run: func(ctx context.Context, path, lang string) ([]byte, error) {
		return nil, errors.New("OCR_FAILED: boom")
	}}
	res2, err := a2.RunTool("observe", map[string]any{"screen": "agent"})
	if err != nil {
		t.Fatal(err)
	}
	data2 := res2.Data.(map[string]any)
	if data2["mode"] != "screenshot" || data2["ocr_error"] == nil {
		t.Fatalf("want screenshot fallback with ocr_error: %v", data2)
	}
	if res2.MimeType != "image/jpeg" || len(res2.Image) == 0 {
		t.Fatal("fallback screenshot must attach JPEG")
	}

	// include_image=false и ошибка OCR — наблюдения нет, возвращаем ошибку.
	a3, fake3 := newS6App(t, policy.Full, policy.Full)
	fake3.shotResult = shot
	fake3.snapshotErr = errors.New("A11Y_TIMEOUT")
	a3.OCR = &ocr.OCR{Run: func(ctx context.Context, path, lang string) ([]byte, error) {
		return nil, errors.New("OCR_FAILED: boom")
	}}
	if _, err := a3.RunTool("observe", map[string]any{"screen": "agent", "include_image": false}); err == nil {
		t.Fatal("want OCR error when include_image=false")
	}

	// Явный screenshot всегда возвращает кадр.
	res4, err := a2.RunTool("observe", map[string]any{"screen": "agent", "mode": "screenshot", "include_image": false})
	if err != nil {
		t.Fatal(err)
	}
	if res4.MimeType != "image/jpeg" || len(res4.Image) == 0 {
		t.Fatal("mode=screenshot must attach image")
	}
}

func TestObserveOptionsValidation(t *testing.T) {
	opts, err := parseObserveOptions(map[string]any{"screen": "agent"})
	if err != nil {
		t.Fatal(err)
	}
	if opts.mode != "auto" || !opts.fast || !opts.includeImage || opts.img.format != "jpeg" || opts.img.maxWidth != 1280 {
		t.Fatalf("unexpected defaults: %+v", opts)
	}
	for _, bad := range []map[string]any{
		{"screen": "agent", "mode": "vision"},
		{"screen": "agent", "settle_ms": -1},
		{"screen": "agent", "fast": "yes"},
		{"screen": "agent", "detail": "words"},
	} {
		if _, err := parseObserveOptions(bad); !errors.Is(err, screen.ErrInvalidArgument) {
			t.Fatalf("args %v: want INVALID_ARGUMENT, got %v", bad, err)
		}
	}
}

func TestClickTargetText(t *testing.T) {
	shot, _ := makeShot(t, t.TempDir(), 400, 300)
	a, fake := newS6App(t, policy.Full, policy.Full)
	fake.shotResult = shot
	a.OCR = &ocr.OCR{Run: func(ctx context.Context, path, lang string) ([]byte, error) {
		return testTSV(
			testOCRLine{text: "Save", x: 10, y: 20, w: 100, h: 20},
			testOCRLine{text: "Save changes", x: 110, y: 70, w: 100, h: 20},
			testOCRLine{text: "Cancel", x: 10, y: 120, w: 100, h: 20},
		), nil
	}}

	res, err := a.RunTool("click", map[string]any{"screen": "agent", "target_text": "save", "fast": false})
	if err != nil {
		t.Fatal(err)
	}
	if len(fake.clickCalls) != 1 || fake.clickCalls[0] != (fakeClick{60, 30, "left"}) {
		t.Fatalf("click calls = %+v, want (60,30,left)", fake.clickCalls)
	}
	data := res.Data.(map[string]any)
	if data["matched"] != 2 || data["match_index"] != 0 || data["line"] != "Save" {
		t.Fatalf("unexpected data: %v", data)
	}

	if _, err := a.RunTool("click", map[string]any{"screen": "agent", "target_text": "sAvE", "match_index": 1, "fast": false}); err != nil {
		t.Fatal(err)
	}
	if len(fake.clickCalls) != 2 || fake.clickCalls[1] != (fakeClick{160, 80, "left"}) {
		t.Fatalf("match_index click = %+v, want (160,80,left)", fake.clickCalls)
	}

	beforeClicks := len(fake.clickCalls)
	if _, err := a.RunTool("click", map[string]any{"screen": "agent", "target_text": "missing", "fast": false}); !errors.Is(err, ErrTextNotFound) {
		t.Fatalf("missing text err = %v, want TEXT_NOT_FOUND", err)
	}
	if len(fake.clickCalls) != beforeClicks {
		t.Fatal("click must not fire when text not found")
	}

	if _, err := a.RunTool("click", map[string]any{"screen": "agent", "target_text": "Save", "x": 1, "y": 2}); !errors.Is(err, screen.ErrInvalidArgument) {
		t.Fatalf("target_text+x err = %v, want INVALID_ARGUMENT", err)
	}
	if _, err := a.RunTool("click", map[string]any{"screen": "agent", "target_text": "Save", "match_index": -1}); !errors.Is(err, screen.ErrInvalidArgument) {
		t.Fatalf("negative match_index err = %v, want INVALID_ARGUMENT", err)
	}
}

func TestClickTargetTextRetriesFullOCR(t *testing.T) {
	shot, _ := makeShot(t, t.TempDir(), 400, 300)
	a, fake := newS6App(t, policy.Full, policy.Full)
	fake.shotResult = shot
	runs := 0
	a.OCR = &ocr.OCR{Run: func(ctx context.Context, path, lang string) ([]byte, error) {
		runs++
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		cfg, err := png.DecodeConfig(f)
		if err != nil {
			return nil, err
		}
		if cfg.Width == 200 {
			// Быстрый кадр содержит другой текст и не находит цель.
			return testTSV(testOCRLine{text: "Other", x: 10, y: 20, w: 100, h: 20}), nil
		}
		return testTSV(testOCRLine{text: "Save", x: 10, y: 20, w: 100, h: 20}), nil
	}}

	if _, err := a.RunTool("click", map[string]any{"screen": "agent", "target_text": "save"}); err != nil {
		t.Fatal(err)
	}
	if runs != 2 {
		t.Fatalf("OCR runs = %d, want fast + full retry", runs)
	}
	if len(fake.clickCalls) != 1 || fake.clickCalls[0] != (fakeClick{60, 30, "left"}) {
		t.Fatalf("click calls = %+v, want (60,30,left)", fake.clickCalls)
	}
}

func TestClickTargetTextWindowRelativeAndFocused(t *testing.T) {
	shot, _ := makeShot(t, t.TempDir(), 400, 300)
	shot.Meta.WindowID = "0x00000020"
	shot.Meta.SourceRectLogical = screen.Rect{X: 0, Y: 0, W: 400, H: 300}
	shot.Meta.ImagePx = screen.ImageSize{W: 400, H: 300}
	a, fake := newS6App(t, policy.Full, policy.Full)
	fake.shotResult = shot
	fake.active = "0x00000010"
	a.OCR = &ocr.OCR{Run: func(ctx context.Context, path, lang string) ([]byte, error) {
		// Окно 0x20 находится в (100,50); bbox глобальный (130,80,80,20) → центр (170,90).
		return testTSV(testOCRLine{text: "Apply", x: 130, y: 80, w: 80, h: 20}), nil
	}}

	if _, err := a.RunTool("click", map[string]any{
		"screen": "agent", "window_id": "0x00000020", "target_text": "apply", "fast": false,
	}); err != nil {
		t.Fatal(err)
	}
	if len(fake.focusCalls) != 1 || fake.focusCalls[0] != "0x00000020" {
		t.Fatalf("focus calls = %v", fake.focusCalls)
	}
	if len(fake.clickCalls) != 1 || fake.clickCalls[0] != (fakeClick{170, 90, "left"}) {
		t.Fatalf("window click calls = %+v, want (170,90,left)", fake.clickCalls)
	}
}

func TestClickTargetTextRequiresPolicyConfirm(t *testing.T) {
	a, fake := newS6App(t, policy.Confirm, policy.Full)
	shot, _ := makeShot(t, t.TempDir(), 100, 100)
	fake.shotResult = shot
	if _, err := a.RunTool("click", map[string]any{"screen": "user", "target_text": "Save"}); !errors.Is(err, policy.ErrConfirm) {
		t.Fatalf("err = %v, want CONFIRM_REQUIRED", err)
	}
	if fake.shotCalls != 0 || len(fake.clickCalls) != 0 {
		t.Fatal("policy must reject before screenshot/click")
	}
}
