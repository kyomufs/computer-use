package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image/jpeg"
	"image/png"
	"strings"

	"github.com/kyomufs/computer-use/internal/imageutil"
	"github.com/kyomufs/computer-use/internal/screen"
)

type modelImageOptions struct {
	format   string // "png" или "jpeg"
	maxWidth int    // 0 — не уменьшать
	quality  int    // JPEG quality
}

func defaultModelImageOptions() modelImageOptions {
	return modelImageOptions{format: "jpeg", maxWidth: 1280, quality: 80}
}

func parseModelImageOptions(args map[string]any) (modelImageOptions, error) {
	opts := defaultModelImageOptions()
	formatPresent := false
	if _, present := args["format"]; present {
		formatPresent = true
		switch strings.ToLower(strings.TrimSpace(str(args, "format"))) {
		case "", "png":
			opts.format = "png"
		case "jpeg", "jpg":
			opts.format = "jpeg"
		default:
			return opts, fmt.Errorf("%w: format: ожидается png|jpeg", screen.ErrInvalidArgument)
		}
	}
	if formatPresent && opts.format == "png" {
		// Явный PNG без max_width сохраняет прежнее поведение: исходный размер.
		opts.maxWidth = 0
	}
	if maxWidth, present, err := intArg(args, "max_width"); err != nil {
		return opts, err
	} else if present {
		if maxWidth < 0 || maxWidth > 10000 {
			return opts, fmt.Errorf("%w: max_width должен быть от 0 до 10000", screen.ErrInvalidArgument)
		}
		opts.maxWidth = maxWidth
	}
	if quality, present, err := intArg(args, "quality"); err != nil {
		return opts, err
	} else if present {
		if quality < 1 || quality > 95 {
			return opts, fmt.Errorf("%w: quality должен быть от 1 до 95", screen.ErrInvalidArgument)
		}
		opts.quality = quality
	}
	return opts, nil
}

// encodeModelImage возвращает кадр для модели в выбранном формате.
// PNG/JPEG на диске (meta.Path) остаётся исходным и пригоден для OCR.
func encodeModelImage(pngBytes []byte, opts modelImageOptions) ([]byte, string, error) {
	if opts.format == "png" && opts.maxWidth == 0 {
		return pngBytes, "image/png", nil
	}
	img, err := png.Decode(bytes.NewReader(pngBytes))
	if err != nil {
		return nil, "", fmt.Errorf("сжатие кадра: декодирование PNG: %v", err)
	}
	out := imageutil.DownscaleWidth(img, opts.maxWidth)
	var buf bytes.Buffer
	if opts.format == "jpeg" {
		if err := jpeg.Encode(&buf, out, &jpeg.Options{Quality: opts.quality}); err != nil {
			return nil, "", fmt.Errorf("сжатие кадра: JPEG: %v", err)
		}
		return buf.Bytes(), "image/jpeg", nil
	}
	if err := png.Encode(&buf, out); err != nil {
		return nil, "", fmt.Errorf("сжатие кадра: PNG: %v", err)
	}
	return buf.Bytes(), "image/png", nil
}

func screenshotImageResult(res screen.ScreenshotResult, opts modelImageOptions) (Result, error) {
	img, mime, err := encodeModelImage(res.PNG, opts)
	if err != nil {
		return Result{}, err
	}
	j, _ := json.MarshalIndent(res.Meta, "", "  ")
	return Result{Text: string(j), Image: img, MimeType: mime, Data: res.Meta}, nil
}

func imageFormatProp() map[string]any {
	return map[string]any{"type": "string", "enum": []string{"png", "jpeg"}, "description": "Формат кадра для модели: jpeg (по умолчанию) или png; файл в path остаётся исходным PNG"}
}

func imageMaxWidthProp() map[string]any {
	return map[string]any{"type": "integer", "minimum": 0, "maximum": 10000, "description": "Уменьшить кадр для модели до этой ширины (0 — оригинал; по умолчанию 1280 для JPEG, для явного PNG — 0)"}
}

func imageQualityProp() map[string]any {
	return map[string]any{"type": "integer", "minimum": 1, "maximum": 95, "description": "Качество JPEG 1..95 (по умолчанию 80)"}
}
