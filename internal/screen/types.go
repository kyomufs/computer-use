package screen

import "errors"

// Коды ошибок адресных скриншотов и выбора окна.
var (
	ErrWindowNotFound    = errors.New("WINDOW_NOT_FOUND")
	ErrWindowNotVisible  = errors.New("WINDOW_NOT_VISIBLE")
	ErrRegionOutOfBounds = errors.New("REGION_OUT_OF_BOUNDS")
	ErrInvalidArgument   = errors.New("INVALID_ARGUMENT")
)

// ImageSize — размер PNG в пикселях.
type ImageSize struct {
	W int `json:"w"`
	H int `json:"h"`
}

// ScreenshotOptions задаёт адресный снимок. WindowID и Region взаимоисключающие.
// DisplayID — id монитора из displays (опционально).
type ScreenshotOptions struct {
	WindowID  string
	Region    *Rect
	DisplayID *int
}

// ScreenshotMeta — метаданные снимка. Все координаты, кроме image_px, логические.
type ScreenshotMeta struct {
	Path              string    `json:"path"`
	Screen            string    `json:"screen"`
	Kind              string    `json:"kind"`
	CoordinateSpace   string    `json:"coordinate_space"`
	SourceRectLogical Rect      `json:"source_rect_logical"`
	ImagePx           ImageSize `json:"image_px"`
	DisplayID         *int      `json:"display_id,omitempty"`
	Monitor           string    `json:"monitor,omitempty"`
	WindowID          string    `json:"window_id,omitempty"`
	Scale             float64   `json:"scale"`
	Transform         int       `json:"transform"`
	Occluded          bool      `json:"occluded"`
	OccludedBy        []string  `json:"occluded_by,omitempty"`
	Warnings          []string  `json:"warnings,omitempty"`
}

// ScreenshotResult — PNG, путь к нему и метаданные.
type ScreenshotResult struct {
	PNG  []byte
	Meta ScreenshotMeta
}
