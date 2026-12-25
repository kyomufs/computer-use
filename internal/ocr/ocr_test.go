package ocr

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/kyomufs/computer-use/internal/screen"
)

func TestRecognizeUsesRunnerAndParses(t *testing.T) {
	var gotPath, gotLang string
	o := &OCR{
		Timeout: time.Second,
		Run: func(ctx context.Context, path, lang string) ([]byte, error) {
			gotPath, gotLang = path, lang
			if _, ok := ctx.Deadline(); !ok {
				t.Error("runner context has no deadline")
			}
			return []byte(sampleParseTSV), nil
		},
	}
	res, err := o.Recognize(context.Background(), parseMeta(), "eng")
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/tmp/shots/shot.png" || gotLang != "eng" {
		t.Fatalf("runner called with path=%q lang=%q", gotPath, gotLang)
	}
	if res.Lang != "eng" || res.Text == "" || len(res.Blocks) != 2 {
		t.Fatalf("result wrong: %+v", res)
	}
}

func TestRecognizeMissingTesseract(t *testing.T) {
	o := &OCR{Bin: "/nonexistent/tesseract-xyz"}
	_, err := o.Recognize(context.Background(), parseMeta(), DefaultLang)
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("want OCR_UNAVAILABLE, got %v", err)
	}
}

func TestRecognizeRejectsBadArguments(t *testing.T) {
	o := &OCR{Run: func(ctx context.Context, path, lang string) ([]byte, error) {
		t.Fatal("runner must not be called for invalid arguments")
		return nil, nil
	}}
	if _, err := o.Recognize(context.Background(), parseMeta(), "rus;id"); !errors.Is(err, screen.ErrInvalidArgument) {
		t.Fatalf("bad lang: want INVALID_ARGUMENT, got %v", err)
	}
	meta := parseMeta()
	meta.Path = " "
	if _, err := o.Recognize(context.Background(), meta, DefaultLang); !errors.Is(err, ErrFailed) {
		t.Fatalf("empty path: want OCR_FAILED, got %v", err)
	}
	meta = parseMeta()
	meta.ImagePx.W = 0
	if _, err := o.Recognize(context.Background(), meta, DefaultLang); !errors.Is(err, ErrFailed) {
		t.Fatalf("bad meta: want OCR_FAILED, got %v", err)
	}
}

func TestRecognizeTimeout(t *testing.T) {
	o := &OCR{
		Timeout: 20 * time.Millisecond,
		Run: func(ctx context.Context, path, lang string) ([]byte, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		},
	}
	_, err := o.Recognize(context.Background(), parseMeta(), DefaultLang)
	if !errors.Is(err, ErrFailed) || !strings.Contains(err.Error(), "таймаут") {
		t.Fatalf("want OCR_FAILED timeout, got %v", err)
	}
}

func TestRecognizeRunnerErrorPropagates(t *testing.T) {
	sentinel := errors.New("boom")
	o := &OCR{Run: func(ctx context.Context, path, lang string) ([]byte, error) { return nil, sentinel }}
	if _, err := o.Recognize(context.Background(), parseMeta(), DefaultLang); !errors.Is(err, sentinel) {
		t.Fatalf("want runner error, got %v", err)
	}
}
