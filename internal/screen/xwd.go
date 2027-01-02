package screen

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/png"
	"os"
	"time"
)

// decodeXWD декодирует XWD v7 (ZPixmap, 32bpp TrueColor, LSBFirst) в RGBA.
// Это быстрый путь для экрана агента :99: xwd снимает root-окно за ~20 ms,
// без запуска ImageMagick import (~430 ms).
func decodeXWD(data []byte) (*image.RGBA, error) {
	const headerLen = 100
	if len(data) < headerLen {
		return nil, fmt.Errorf("xwd: файл короче заголовка")
	}
	var h [25]uint32
	for i := range h {
		h[i] = binary.BigEndian.Uint32(data[i*4 : i*4+4])
	}
	headerSize := int(h[0])
	version := h[1]
	pixmapFormat := h[2]
	depth := h[3]
	width := int(h[4])
	height := int(h[5])
	byteOrder := h[7]
	bitsPerPixel := h[11]
	bytesPerLine := int(h[12])
	visualClass := h[13]
	redMask, greenMask, blueMask := h[14], h[15], h[16]
	ncolors := int(h[19])
	if version != 7 || pixmapFormat != 2 {
		return nil, fmt.Errorf("xwd: неподдерживаемый формат version=%d format=%d", version, pixmapFormat)
	}
	if depth != 24 || bitsPerPixel != 32 || visualClass != 4 || byteOrder != 0 {
		return nil, fmt.Errorf("xwd: неподдерживаемый формат depth=%d bpp=%d class=%d order=%d", depth, bitsPerPixel, visualClass, byteOrder)
	}
	if redMask != 0xff0000 || greenMask != 0xff00 || blueMask != 0xff {
		return nil, fmt.Errorf("xwd: неподдерживаемые маски %x/%x/%x", redMask, greenMask, blueMask)
	}
	if headerSize < headerLen || width <= 0 || height <= 0 || bytesPerLine < width*4 {
		return nil, fmt.Errorf("xwd: некорректная геометрия %dx%d stride=%d header=%d", width, height, bytesPerLine, headerSize)
	}
	offset := headerSize + ncolors*12
	if offset < headerSize || len(data) < offset+bytesPerLine*height {
		return nil, fmt.Errorf("xwd: усечённые данные (%d байт, нужно %d)", len(data), offset+bytesPerLine*height)
	}
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	src := data[offset:]
	for y := 0; y < height; y++ {
		srow := src[y*bytesPerLine : y*bytesPerLine+width*4]
		drow := img.Pix[y*img.Stride : y*img.Stride+width*4]
		for x := 0; x < width; x++ {
			s := srow[x*4 : x*4+4]
			d := drow[x*4 : x*4+4]
			// LSBFirst, маски RGB: байты в памяти B, G, R, X.
			d[0], d[1], d[2], d[3] = s[2], s[1], s[0], 0xff
		}
	}
	return img, nil
}

// captureAgentXWD снимает root :99 через xwd, вырезает pixel-область и
// сохраняет PNG. Ошибка означает, что вызывающий код должен откатиться на import.
func (a *Agent) captureAgentXWD(pixel Rect) ([]byte, string, ImageSize, error) {
	tmp, err := os.CreateTemp(cacheDir(), "agent-xwd-*.xwd")
	if err != nil {
		return nil, "", ImageSize{}, err
	}
	tmpPath := tmp.Name()
	_ = tmp.Close()
	_ = os.Remove(tmpPath)
	defer os.Remove(tmpPath)
	if _, err := run(a.baseEnv(), 15*time.Second, "xwd", "-root", "-silent", "-out", tmpPath); err != nil {
		return nil, "", ImageSize{}, err
	}
	raw, err := os.ReadFile(tmpPath)
	if err != nil {
		return nil, "", ImageSize{}, err
	}
	img, err := decodeXWD(raw)
	if err != nil {
		return nil, "", ImageSize{}, err
	}
	full := Rect{X: 0, Y: 0, W: img.Bounds().Dx(), H: img.Bounds().Dy()}
	if !RectContains(full, pixel) {
		return nil, "", ImageSize{}, fmt.Errorf("%w: кроп %+v вне изображения %+v", ErrRegionOutOfBounds, pixel, full)
	}
	out := img
	if pixel != full {
		out = img.SubImage(image.Rect(pixel.X, pixel.Y, pixel.X+pixel.W, pixel.Y+pixel.H)).(*image.RGBA)
	}
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&buf, out); err != nil {
		return nil, "", ImageSize{}, err
	}
	finalPath := shotPath("agent")
	if err := os.WriteFile(finalPath, buf.Bytes(), 0o600); err != nil {
		return nil, "", ImageSize{}, err
	}
	return buf.Bytes(), finalPath, ImageSize{W: pixel.W, H: pixel.H}, nil
}
