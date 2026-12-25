// Package ocr распознаёт текст на PNG-снимке через Tesseract CLI (TSV-вывод).
package ocr

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/kyomufs/computer-use/internal/screen"
)

// DefaultLang — языки Tesseract по умолчанию для русского интерфейса и агента.
const DefaultLang = "rus+eng"

var (
	// ErrUnavailable — исполняемый файл tesseract не найден.
	ErrUnavailable = errors.New("OCR_UNAVAILABLE")
	// ErrFailed — tesseract завершился с ошибкой или вернул нечитаемый вывод.
	ErrFailed = errors.New("OCR_FAILED")
)

var validLang = regexp.MustCompile(`^[A-Za-z0-9_]+(\+[A-Za-z0-9_]+)*$`)

// ValidateLang проверяет список языков Tesseract: lang1+lang2+..., без пробелов
// и посторонних символов (аргумент передаётся в exec без shell).
func ValidateLang(lang string) error {
	if lang == "" || len(lang) > 128 || !validLang.MatchString(lang) {
		return fmt.Errorf("%w: ocr.lang: ожидается список языков вида \"rus+eng\"", screen.ErrInvalidArgument)
	}
	return nil
}

// Rect — логический прямоугольник в координатах исходного снимка.
// Алиас на screen.Rect, чтобы JSON-контракт совпадал с остальными инструментами.
type Rect = screen.Rect

// BBox — логический bbox элемента на снимке.
type BBox = screen.Rect

// Word — распознанное слово.
type Word struct {
	Text       string  `json:"text"`
	BBox       BBox    `json:"bbox_logical"`
	Confidence float64 `json:"confidence"`
}

// Line — строка Tesseract.
type Line struct {
	Text       string  `json:"text"`
	BBox       BBox    `json:"bbox_logical"`
	Confidence float64 `json:"confidence"`
	Words      []Word  `json:"words"`
}

// Block — логический блок TSV (page+block) со строками.
type Block struct {
	BBox       BBox    `json:"bbox_logical"`
	Confidence float64 `json:"confidence"`
	Lines      []Line  `json:"lines"`
}

// Result — результат OCR: текст и структура с логическими координатами.
type Result struct {
	Screen            string           `json:"screen,omitempty"`
	Engine            string           `json:"engine"`
	Lang              string           `json:"lang"`
	Kind              string           `json:"kind,omitempty"`
	CoordinateSpace   string           `json:"coordinate_space"`
	Path              string           `json:"path,omitempty"`
	SourceRectLogical screen.Rect      `json:"source_rect_logical"`
	ImagePx           screen.ImageSize `json:"image_px"`
	DisplayID         *int             `json:"display_id,omitempty"`
	Monitor           string           `json:"monitor,omitempty"`
	WindowID          string           `json:"window_id,omitempty"`
	Scale             float64          `json:"scale"`
	Text              string           `json:"text"`
	Lines             []Line           `json:"lines,omitempty"`
	Blocks            []Block          `json:"blocks,omitempty"`
	Occluded          bool             `json:"occluded"`
	OccludedBy        []string         `json:"occluded_by,omitempty"`
	Warnings          []string         `json:"warnings,omitempty"`
}

// Compact возвращает компактное представление: плоский список строк
// (text/bbox_logical/confidence, без вложенных words) и без blocks.
func (r Result) Compact() Result {
	lines := make([]Line, 0, len(r.Blocks))
	for _, b := range r.Blocks {
		for _, ln := range b.Lines {
			ln.Words = nil
			lines = append(lines, ln)
		}
	}
	r.Lines = lines
	r.Blocks = nil
	return r
}

// OCR — движок распознавания. Нулевое значение использует tesseract из PATH.
type OCR struct {
	// Run подменяет запуск tesseract (для тестов); при nil вызывается бинарь.
	Run     func(ctx context.Context, path, lang string) ([]byte, error)
	Timeout time.Duration
	// Bin — путь к tesseract; пусто — OCR_BIN или "tesseract" из PATH.
	Bin string
}

// New возвращает OCR с таймаутом по умолчанию.
func New() *OCR {
	return &OCR{Timeout: 20 * time.Second}
}

// Recognize запускает tesseract на готовом PNG и разбирает TSV.
// Все bbox в результате переводятся из пикселей изображения в глобальные
// логические координаты снимка (как в screenshot meta).
func (o *OCR) Recognize(ctx context.Context, meta screen.ScreenshotMeta, lang string) (Result, error) {
	if o == nil {
		o = New()
	}
	if err := ValidateLang(lang); err != nil {
		return Result{}, err
	}
	if strings.TrimSpace(meta.Path) == "" {
		return Result{}, fmt.Errorf("%w: у снимка нет пути к PNG", ErrFailed)
	}
	if meta.ImagePx.W <= 0 || meta.ImagePx.H <= 0 || meta.SourceRectLogical.W <= 0 || meta.SourceRectLogical.H <= 0 {
		return Result{}, fmt.Errorf("%w: некорректные метаданные снимка (image_px=%dx%d, source=%dx%d)",
			ErrFailed, meta.ImagePx.W, meta.ImagePx.H, meta.SourceRectLogical.W, meta.SourceRectLogical.H)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx := ctx
	var cancel context.CancelFunc
	if o.Timeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, o.Timeout)
		defer cancel()
	}
	raw, err := o.runTSV(runCtx, meta.Path, lang)
	if err != nil {
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			return Result{}, fmt.Errorf("%w: tesseract не уложился в таймаут %s", ErrFailed, o.Timeout)
		}
		if errors.Is(err, context.Canceled) || errors.Is(runCtx.Err(), context.Canceled) {
			return Result{}, fmt.Errorf("%w: tesseract отменён", ErrFailed)
		}
		return Result{}, err
	}
	return ParseTSV(raw, meta, lang)
}

func (o *OCR) runTSV(ctx context.Context, path, lang string) ([]byte, error) {
	if o.Run != nil {
		return o.Run(ctx, path, lang)
	}
	bin := o.Bin
	if bin == "" {
		bin = os.Getenv("OCR_BIN")
	}
	if bin == "" {
		bin = "tesseract"
	}
	resolved, lookErr := exec.LookPath(bin)
	if lookErr != nil {
		return nil, fmt.Errorf("%w: tesseract не найден (%s); установи tesseract с языками rus+eng", ErrUnavailable, bin)
	}
	cmd := exec.CommandContext(ctx, resolved, path, "stdout", "-l", lang, "--psm", "3", "tsv")
	// Не даём Tesseract занять все ядра машины во время обычной работы агента.
	cmd.Env = append(os.Environ(), "OMP_THREAD_LIMIT=2")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("%w: tesseract: %s", ErrFailed, msg)
	}
	return stdout.Bytes(), nil
}
