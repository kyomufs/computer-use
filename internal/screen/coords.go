package screen

import (
	"bytes"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"math"
	"os"
)

// PhysicalSize возвращает размер физического кадра монитора (как его отдаёт
// grim -o / import): нечётный transform меняет ширину и высоту местами.
func PhysicalSize(d Display) (int, int) {
	w, h := d.PhysicalWidth, d.PhysicalHeight
	if w <= 0 || h <= 0 {
		scale := d.Scale
		if scale <= 0 {
			scale = 1
		}
		w = int(math.Round(float64(d.Rect.W) * scale))
		h = int(math.Round(float64(d.Rect.H) * scale))
		return w, h
	}
	if d.Transform%2 != 0 {
		w, h = h, w
	}
	return w, h
}

// RectContains сообщает, что inner целиком внутри outer (нулевые размеры — нет).
func RectContains(outer, inner Rect) bool {
	return inner.W > 0 && inner.H > 0 &&
		inner.X >= outer.X && inner.Y >= outer.Y &&
		inner.X+inner.W <= outer.X+outer.W && inner.Y+inner.H <= outer.Y+outer.H
}

// ClipRect пересекает r с bounds.
func ClipRect(r, bounds Rect) (Rect, bool) {
	x0 := max(r.X, bounds.X)
	y0 := max(r.Y, bounds.Y)
	x1 := min(r.X+r.W, bounds.X+bounds.W)
	y1 := min(r.Y+r.H, bounds.Y+bounds.H)
	if x1 <= x0 || y1 <= y0 {
		return Rect{}, false
	}
	return Rect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}, true
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// DisplayByID находит монитор по id. Ошибка — INVALID_ARGUMENT.
func DisplayByID(displays []Display, id int) (Display, error) {
	for _, d := range displays {
		if d.ID == id {
			return d, nil
		}
	}
	return Display{}, fmt.Errorf("%w: монитор с id %d не найден", ErrInvalidArgument, id)
}

// DisplayForRegion находит монитор, целиком содержащий логический регион.
// Регион вне мониторов → REGION_OUT_OF_BOUNDS; несколько мониторов → INVALID_ARGUMENT.
func DisplayForRegion(displays []Display, r Rect) (Display, error) {
	if r.W <= 0 || r.H <= 0 {
		return Display{}, fmt.Errorf("%w: region: w и h должны быть > 0", ErrInvalidArgument)
	}
	var found []Display
	for _, d := range displays {
		if RectContains(d.Rect, r) {
			found = append(found, d)
		}
	}
	switch len(found) {
	case 0:
		return Display{}, fmt.Errorf("%w: регион %+v не попадает целиком ни в один монитор (передай display или выбери регион в пределах монитора)", ErrRegionOutOfBounds, r)
	case 1:
		return found[0], nil
	default:
		return Display{}, fmt.Errorf("%w: регион %+v попадает сразу в несколько мониторов — укажи display", ErrInvalidArgument, r)
	}
}

// LogicalToPixel переводит логический прямоугольник внутри монитора в пиксели
// его физического снимка (scale и transform учтены в PhysicalSize).
func LogicalToPixel(d Display, r Rect) (Rect, error) {
	if d.Rect.W <= 0 || d.Rect.H <= 0 {
		return Rect{}, fmt.Errorf("%w: у монитора %q нулевые размеры", ErrInvalidArgument, d.Name)
	}
	if r.W <= 0 || r.H <= 0 {
		return Rect{}, fmt.Errorf("%w: регион: w и h должны быть > 0", ErrInvalidArgument)
	}
	if !RectContains(d.Rect, r) {
		return Rect{}, fmt.Errorf("%w: %+v вне монитора %q %+v", ErrRegionOutOfBounds, r, d.Name, d.Rect)
	}
	pxW, pxH := PhysicalSize(d)
	if pxW <= 0 || pxH <= 0 {
		return Rect{}, fmt.Errorf("%w: у монитора %q нулевой физический размер", ErrInvalidArgument, d.Name)
	}
	if r == d.Rect {
		return Rect{X: 0, Y: 0, W: pxW, H: pxH}, nil
	}
	sx := float64(pxW) / float64(d.Rect.W)
	sy := float64(pxH) / float64(d.Rect.H)
	x0 := int(math.Round(float64(r.X-d.Rect.X) * sx))
	y0 := int(math.Round(float64(r.Y-d.Rect.Y) * sy))
	x1 := int(math.Round(float64(r.X+r.W-d.Rect.X) * sx))
	y1 := int(math.Round(float64(r.Y+r.H-d.Rect.Y) * sy))
	x0, y0 = max(0, min(pxW, x0)), max(0, min(pxH, y0))
	x1, y1 = max(0, min(pxW, x1)), max(0, min(pxH, y1))
	if x1 <= x0 {
		x1 = min(pxW, x0+1)
	}
	if y1 <= y0 {
		y1 = min(pxH, y0+1)
	}
	return Rect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}, nil
}

// UnionRects возвращает охватывающий прямоугольник.
func UnionRects(rs ...Rect) Rect {
	if len(rs) == 0 {
		return Rect{}
	}
	x0, y0 := rs[0].X, rs[0].Y
	x1, y1 := rs[0].X+rs[0].W, rs[0].Y+rs[0].H
	for _, r := range rs[1:] {
		x0, y0 = min(x0, r.X), min(y0, r.Y)
		x1, y1 = max(x1, r.X+r.W), max(y1, r.Y+r.H)
	}
	return Rect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
}

// DisplayForPoint находиет монитор, содержащий точку; если такого нет — nil.
func DisplayForPoint(displays []Display, x, y int) *Display {
	for i := range displays {
		r := displays[i].Rect
		if x >= r.X && x < r.X+r.W && y >= r.Y && y < r.Y+r.H {
			return &displays[i]
		}
	}
	return nil
}

// BestDisplayForWindow выбирает монитор с наибольшим пересечением окна,
// предпочитая монитор с именем monitorName.
func BestDisplayForWindow(displays []Display, w Window, monitorName string) *Display {
	if monitorName != "" {
		for i := range displays {
			if displays[i].Name == monitorName {
				return &displays[i]
			}
		}
	}
	best := -1
	bestArea := 0
	for i := range displays {
		inter, ok := ClipRect(w.Rect, displays[i].Rect)
		if !ok {
			continue
		}
		if a := inter.W * inter.H; a > bestArea {
			bestArea, best = a, i
		}
	}
	if best < 0 {
		return nil
	}
	return &displays[best]
}

// saveScreenshot переносит/обрезает PNG из srcPath в окончательный путь и
// возвращает байты, путь и размер image_px. crop == nil — весь кадр.
func saveScreenshot(screenName, srcPath string, crop *Rect) ([]byte, string, ImageSize, error) {
	f, err := os.Open(srcPath)
	if err != nil {
		return nil, "", ImageSize{}, err
	}
	cfg, err := png.DecodeConfig(f)
	if err != nil {
		f.Close()
		return nil, "", ImageSize{}, fmt.Errorf("screenshot: decode png: %w", err)
	}
	f.Close()
	full := Rect{X: 0, Y: 0, W: cfg.Width, H: cfg.Height}
	if crop == nil {
		crop = &full
	}
	if !RectContains(full, *crop) {
		os.Remove(srcPath)
		return nil, "", ImageSize{}, fmt.Errorf("%w: кроп %+v вне изображения %+v", ErrRegionOutOfBounds, *crop, full)
	}
	finalPath := shotPath(screenName)
	if *crop == full {
		if err := os.Rename(srcPath, finalPath); err != nil {
			os.Remove(srcPath)
			return nil, "", ImageSize{}, err
		}
		b, err := os.ReadFile(finalPath)
		return b, finalPath, ImageSize{W: cfg.Width, H: cfg.Height}, err
	}
	f, err = os.Open(srcPath)
	if err != nil {
		return nil, "", ImageSize{}, err
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		return nil, "", ImageSize{}, fmt.Errorf("screenshot: decode png: %w", err)
	}
	sub := image.NewRGBA(image.Rect(0, 0, crop.W, crop.H))
	draw.Draw(sub, sub.Bounds(), img, image.Pt(img.Bounds().Min.X+crop.X, img.Bounds().Min.Y+crop.Y), draw.Src)
	var buf bytes.Buffer
	if err := png.Encode(&buf, sub); err != nil {
		return nil, "", ImageSize{}, fmt.Errorf("screenshot: encode png: %w", err)
	}
	if err := os.WriteFile(finalPath, buf.Bytes(), 0o600); err != nil {
		return nil, "", ImageSize{}, err
	}
	os.Remove(srcPath)
	return buf.Bytes(), finalPath, ImageSize{W: crop.W, H: crop.H}, nil
}
