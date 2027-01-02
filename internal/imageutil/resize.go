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

// Sharpen усиливает края (unsharp mask с box-размытием 3×3). Важно для OCR
// после box-downscale: Tesseract psm 3 иначе читает "CLICK" как "LICK".
func Sharpen(src *image.RGBA, amount float64) *image.RGBA {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	at := func(x, y int) int {
		if x < 0 {
			x = 0
		} else if x >= w {
			x = w - 1
		}
		if y < 0 {
			y = 0
		} else if y >= h {
			y = h - 1
		}
		return y*src.Stride + x*4
	}
	clamp := func(v float64) uint8 {
		if v < 0 {
			return 0
		}
		if v > 255 {
			return 255
		}
		return uint8(v + 0.5)
	}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := at(x, y)
			blurIdx := [9]int{
				at(x-1, y-1), at(x, y-1), at(x+1, y-1),
				at(x-1, y), at(x, y), at(x+1, y),
				at(x-1, y+1), at(x, y+1), at(x+1, y+1),
			}
			weights := [9]float64{1, 2, 1, 2, 4, 2, 1, 2, 1}
			for c := 0; c < 3; c++ {
				blur := 0.0
				for k, j := range blurIdx {
					blur += float64(src.Pix[j+c]) * weights[k]
				}
				blur /= 16
				dst.Pix[i+c] = clamp(float64(src.Pix[i+c]) + amount*(float64(src.Pix[i+c])-blur))
			}
			dst.Pix[i+3] = 0xff
		}
	}
	return dst
}
