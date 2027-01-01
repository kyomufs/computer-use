// Package imageutil — небольшие преобразования изображений без внешних зависимостей.
package imageutil

import (
	"image"
	"image/draw"
)

// Resize уменьшает изображение до dstW×dstH усреднением по площади (box filter).
// Для скриншотов это сохраняет читаемость текста лучше, чем nearest-neighbor.
func Resize(src image.Image, dstW, dstH int) *image.RGBA {
	if dstW < 1 {
		dstW = 1
	}
	if dstH < 1 {
		dstH = 1
	}
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	if sw < 1 || sh < 1 {
		return image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	}
	flat := image.NewRGBA(image.Rect(0, 0, sw, sh))
	draw.Draw(flat, flat.Bounds(), src, sb.Min, draw.Src)
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	for y := 0; y < dstH; y++ {
		sy0 := y * sh / dstH
		sy1 := (y + 1) * sh / dstH
		if sy1 <= sy0 {
			sy1 = sy0 + 1
		}
		if sy1 > sh {
			sy1 = sh
		}
		for x := 0; x < dstW; x++ {
			sx0 := x * sw / dstW
			sx1 := (x + 1) * sw / dstW
			if sx1 <= sx0 {
				sx1 = sx0 + 1
			}
			if sx1 > sw {
				sx1 = sw
			}
			var r, g, b, a uint32
			for sy := sy0; sy < sy1; sy++ {
				row := sy * flat.Stride
				for sx := sx0; sx < sx1; sx++ {
					i := row + sx*4
					r += uint32(flat.Pix[i])
					g += uint32(flat.Pix[i+1])
					b += uint32(flat.Pix[i+2])
					a += uint32(flat.Pix[i+3])
				}
			}
			n := uint32((sx1 - sx0) * (sy1 - sy0))
			di := y*dst.Stride + x*4
			dst.Pix[di] = uint8(r / n)
			dst.Pix[di+1] = uint8(g / n)
			dst.Pix[di+2] = uint8(b / n)
			dst.Pix[di+3] = uint8(a / n)
		}
	}
	return dst
}

// DownscaleWidth уменьшает изображение до ширины maxWidth с сохранением пропорций.
// maxWidth <= 0 или ширина уже не больше maxWidth — возвращает исходник.
func DownscaleWidth(src image.Image, maxWidth int) image.Image {
	if maxWidth <= 0 {
		return src
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= maxWidth || w < 1 || h < 1 {
		return src
	}
	dstH := h * maxWidth / w
	if dstH < 1 {
		dstH = 1
	}
	return Resize(src, maxWidth, dstH)
}
