package app

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/kyomufs/computer-use/internal/ocr"
	"github.com/kyomufs/computer-use/internal/screen"
)

func boolArgDefault(args map[string]any, key string, def bool) (bool, error) {
	v, ok := args[key]
	if !ok || v == nil {
		return def, nil
	}
	b, ok := v.(bool)
	if !ok {
		return false, fmt.Errorf("%w: %s: ожидается boolean", screen.ErrInvalidArgument, key)
	}
	return b, nil
}

type observeOptions struct {
	mode         string
	app          string
	lang         string
	detail       string
	fast         bool
	includeImage bool
	settle       time.Duration
	shot         screen.ScreenshotOptions
	img          modelImageOptions
}

func parseObserveOptions(args map[string]any) (observeOptions, error) {
	var opts observeOptions
	opts.mode = strings.ToLower(strings.TrimSpace(str(args, "mode")))
	if opts.mode == "" {
		opts.mode = "auto"
	}
	switch opts.mode {
	case "auto", "a11y", "ocr", "screenshot":
	default:
		return opts, fmt.Errorf("%w: observe.mode: ожидается auto|a11y|ocr|screenshot", screen.ErrInvalidArgument)
	}
	opts.app = strings.TrimSpace(str(args, "app"))
	opts.lang = strings.TrimSpace(str(args, "lang"))
	if opts.lang == "" {
		opts.lang = ocr.DefaultLang
	}
	if err := ocr.ValidateLang(opts.lang); err != nil {
		return opts, err
	}
	opts.detail = str(args, "detail")
	if opts.detail == "" {
		opts.detail = "compact"
	}
	if opts.detail != "compact" && opts.detail != "full" {
		return opts, fmt.Errorf("%w: observe.detail: ожидается compact|full", screen.ErrInvalidArgument)
	}
	var err error
	if opts.fast, err = boolArgDefault(args, "fast", true); err != nil {
		return opts, err
	}
	if opts.includeImage, err = boolArgDefault(args, "include_image", true); err != nil {
		return opts, err
	}
	if ms, present, err := intArg(args, "settle_ms"); err != nil {
		return opts, err
	} else if present {
		if ms < 0 || ms > 10000 {
			return opts, fmt.Errorf("%w: observe.settle_ms должен быть от 0 до 10000", screen.ErrInvalidArgument)
		}
		opts.settle = time.Duration(ms) * time.Millisecond
	}
	if opts.shot, err = screenshotOptions(args); err != nil {
		return opts, err
	}
	if opts.img, err = parseModelImageOptions(args); err != nil {
		return opts, err
	}
	return opts, nil
}

func (a *App) observeTool() Tool {
	return Tool{
		Name: "observe",
		Description: "Единое read-only наблюдение: auto (по умолчанию) сначала пробует AT-SPI snapshot, при ошибке — быстрый компактный OCR (fast=true), при ошибке OCR — JPEG-кадр. " +
			"Возвращает JSON {mode, observation, screenshot?, a11y_error?, ocr_error?, image_error?} и при include_image=true (по умолчанию) прикладывает JPEG-кадр ≤1280 px; файл в path всегда исходный PNG. " +
			"mode=a11y|ocr|screenshot выбирает источник явно; app фильтрует snapshot по приложению; window_id/region/display ограничивают кадр; settle_ms ждёт перед снимком. " +
			"Для точного текста без картинки используй ocr, для решений по внешнему виду — screenshot или include_image=true. policy: read-only.",
		Schema: map[string]any{"type": "object", "properties": map[string]any{
			"screen":    screenEnum(),
			"window_id": map[string]any{"type": "string", "description": "id окна из windows (взаимоисключающе с region)"},
			"region": map[string]any{"type": "object", "properties": map[string]any{
				"x": map[string]any{"type": "integer"}, "y": map[string]any{"type": "integer"},
				"w": map[string]any{"type": "integer"}, "h": map[string]any{"type": "integer"},
			}, "required": []string{"x", "y", "w", "h"}, "description": "Логический прямоугольник на экране"},
			"display": map[string]any{"type": "integer", "description": "id монитора из displays (опционально)"},
			"mode": map[string]any{"type": "string", "enum": []string{"auto", "a11y", "ocr", "screenshot"},
				"description": "auto (по умолчанию): a11y → OCR fast → JPEG; a11y/ocr/screenshot — явный источник"},
			"app":  map[string]any{"type": "string", "description": "Приложение для a11y snapshot (точное имя или уникальная подстрока)"},
			"lang": map[string]any{"type": "string", "description": "Языки Tesseract через +, по умолчанию rus+eng"},
			"detail": map[string]any{"type": "string", "enum": []string{"compact", "full"},
				"description": "Детализация OCR: compact (по умолчанию) — плоские lines[], full — blocks[].lines[].words[]"},
			"fast":          map[string]any{"type": "boolean", "description": "Быстрый OCR с уменьшением кадра в 2 раза (по умолчанию true)"},
			"include_image": map[string]any{"type": "boolean", "description": "Приложить кадр для модели (по умолчанию true); для mode=a11y false не запускает скриншот"},
			"format":        imageFormatProp(),
			"max_width":     imageMaxWidthProp(),
			"quality":       imageQualityProp(),
			"settle_ms": map[string]any{"type": "integer", "minimum": 0, "maximum": 10000,
				"description": "Пауза перед наблюдением в миллисекундах (по умолчанию 0)"},
		}, "required": []string{"screen"}},
		Run: func(a *App, args map[string]any) (Result, error) {
			return a.observe(args)
		},
	}
}

func (a *App) observe(args map[string]any) (Result, error) {
	opts, err := parseObserveOptions(args)
	if err != nil {
		return Result{}, err
	}
	b, err := a.backend(str(args, "screen"))
	if err != nil {
		return Result{}, err
	}
	if opts.settle > 0 {
		time.Sleep(opts.settle)
	}

	out := map[string]any{"mode": opts.mode}
	var image []byte
	var mime string
	var shot *screen.ScreenshotResult

	takeShot := func() (*screen.ScreenshotResult, error) {
		if shot != nil {
			return shot, nil
		}
		r, err := b.Screenshot(opts.shot)
		if err != nil {
			return nil, err
		}
		shot = &r
		return shot, nil
	}
	encode := func() error {
		if !opts.includeImage || shot == nil {
			return nil
		}
		var err error
		image, mime, err = encodeModelImage(shot.PNG, opts.img)
		if err != nil {
			return err
		}
		out["screenshot"] = shot.Meta
		return nil
	}
	finish := func() (Result, error) {
		j, _ := json.MarshalIndent(out, "", "  ")
		return Result{Text: string(j), Image: image, MimeType: mime, Data: out}, nil
	}

	if opts.mode == "screenshot" {
		if _, err := takeShot(); err != nil {
			return Result{}, err
		}
		out["observation"] = shot.Meta
		// Явный режим screenshot всегда возвращает кадр, даже при include_image=false.
		opts.includeImage = true
		if err := encode(); err != nil {
			return Result{}, err
		}
		return finish()
	}

	if opts.mode == "a11y" || opts.mode == "auto" {
		snap, snapErr := b.Snapshot(opts.app)
		if snapErr == nil {
			out["mode"] = "a11y"
			out["observation"] = snap
			if opts.includeImage {
				if _, err := takeShot(); err != nil {
					out["image_error"] = err.Error()
				} else if err := encode(); err != nil {
					return Result{}, err
				}
			}
			return finish()
		}
		if opts.mode == "a11y" {
			return Result{}, snapErr
		}
		out["a11y_error"] = snapErr.Error()
	}

	// auto после ошибки a11y, либо явный ocr.
	if _, err := takeShot(); err != nil {
		return Result{}, err
	}
	engine := a.OCR
	if engine == nil {
		engine = ocr.New()
	}
	textRes, ocrErr := engine.RecognizeWith(context.Background(), shot.Meta, opts.lang, ocr.Options{
		Fast:     opts.fast,
		CachePNG: shot.PNG,
	})
	if ocrErr != nil {
		if opts.mode == "ocr" {
			return Result{}, ocrErr
		}
		out["ocr_error"] = ocrErr.Error()
		if !opts.includeImage {
			return Result{}, ocrErr
		}
		out["mode"] = "screenshot"
		out["observation"] = shot.Meta
		if err := encode(); err != nil {
			return Result{}, err
		}
		return finish()
	}
	if opts.detail == "compact" {
		textRes = textRes.Compact()
	}
	out["mode"] = "ocr"
	out["observation"] = textRes
	if err := encode(); err != nil {
		return Result{}, err
	}
	return finish()
}
