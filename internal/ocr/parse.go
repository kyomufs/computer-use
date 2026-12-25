package ocr

import (
	"bufio"
	"bytes"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/kyomufs/computer-use/internal/screen"
)

// ParseTSV разбирает вывод `tesseract ... tsv` (уровень 5 = слова) и переводит
// bbox из пикселей PNG в глобальные логические координаты снимка.
func ParseTSV(data []byte, meta screen.ScreenshotMeta, lang string) (Result, error) {
	if err := validateMeta(meta); err != nil {
		return Result{}, err
	}
	out := Result{
		Screen:            meta.Screen,
		Engine:            "tesseract",
		Lang:              lang,
		Kind:              meta.Kind,
		CoordinateSpace:   "logical",
		Path:              meta.Path,
		SourceRectLogical: meta.SourceRectLogical,
		ImagePx:           meta.ImagePx,
		DisplayID:         meta.DisplayID,
		Monitor:           meta.Monitor,
		WindowID:          meta.WindowID,
		Scale:             meta.Scale,
		Occluded:          meta.Occluded,
		OccludedBy:        append([]string(nil), meta.OccludedBy...),
		Warnings:          append([]string(nil), meta.Warnings...),
		Blocks:            []Block{},
	}

	type lineAcc struct {
		bbox    screen.Rect
		confSum float64
		words   []Word
	}
	type blockAcc struct {
		bbox    screen.Rect
		confSum float64
		nWords  int
		lines   []*lineAcc
	}

	blockByKey := map[string]*blockAcc{}
	blocks := []*blockAcc{}
	lineByKey := map[string]*lineAcc{}

	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		fields := strings.Split(sc.Text(), "\t")
		if len(fields) < 12 {
			continue
		}
		level, err := strconv.Atoi(strings.TrimSpace(fields[0]))
		if err != nil || level != 5 {
			continue
		}
		page, err1 := strconv.Atoi(fields[1])
		block, err2 := strconv.Atoi(fields[2])
		par, err3 := strconv.Atoi(fields[3])
		line, err4 := strconv.Atoi(fields[4])
		left, err5 := strconv.Atoi(fields[6])
		top, err6 := strconv.Atoi(fields[7])
		width, err7 := strconv.Atoi(fields[8])
		height, err8 := strconv.Atoi(fields[9])
		conf, err9 := strconv.ParseFloat(strings.TrimSpace(fields[10]), 64)
		text := strings.TrimSpace(strings.Join(fields[11:], "\t"))
		if err1 != nil || err2 != nil || err3 != nil || err4 != nil ||
			err5 != nil || err6 != nil || err7 != nil || err8 != nil || err9 != nil {
			continue
		}
		if text == "" || width <= 0 || height <= 0 {
			continue
		}
		// Tesseract может вернуть -1 для не-словесных уровней; для слов conf >= 0.
		if conf < 0 {
			continue
		}
		bbox, err := mapRect(screen.Rect{X: left, Y: top, W: width, H: height}, meta)
		if err != nil {
			return Result{}, err
		}
		word := Word{Text: text, BBox: bbox, Confidence: round1(conf)}

		lineKey := fmt.Sprintf("%d/%d/%d/%d", page, block, par, line)
		la := lineByKey[lineKey]
		blockKey := fmt.Sprintf("%d/%d", page, block)
		ba := blockByKey[blockKey]
		if ba == nil {
			ba = &blockAcc{bbox: bbox, confSum: conf, nWords: 1}
			blockByKey[blockKey] = ba
			blocks = append(blocks, ba)
		} else {
			ba.bbox = unionRect(ba.bbox, bbox)
			ba.confSum += conf
			ba.nWords++
		}
		if la == nil {
			la = &lineAcc{bbox: bbox, confSum: conf, words: []Word{word}}
			lineByKey[lineKey] = la
			ba.lines = append(ba.lines, la)
		} else {
			la.bbox = unionRect(la.bbox, bbox)
			la.confSum += conf
			la.words = append(la.words, word)
		}
	}
	if err := sc.Err(); err != nil {
		return Result{}, fmt.Errorf("%w: разбор TSV: %v", ErrFailed, err)
	}

	var textParts []string
	for _, ba := range blocks {
		b := Block{
			BBox:       ba.bbox,
			Confidence: round1(ba.confSum / float64(ba.nWords)),
			Lines:      make([]Line, 0, len(ba.lines)),
		}
		var blockLines []string
		for _, la := range ba.lines {
			var lineText []string
			for _, w := range la.words {
				lineText = append(lineText, w.Text)
			}
			b.Lines = append(b.Lines, Line{
				Text:       strings.Join(lineText, " "),
				BBox:       la.bbox,
				Confidence: round1(la.confSum / float64(len(la.words))),
				Words:      la.words,
			})
			blockLines = append(blockLines, strings.Join(lineText, " "))
		}
		out.Blocks = append(out.Blocks, b)
		textParts = append(textParts, strings.Join(blockLines, "\n"))
	}
	out.Text = strings.Join(textParts, "\n\n")
	return out, nil
}

func validateMeta(meta screen.ScreenshotMeta) error {
	if meta.ImagePx.W <= 0 || meta.ImagePx.H <= 0 || meta.SourceRectLogical.W <= 0 || meta.SourceRectLogical.H <= 0 {
		return fmt.Errorf("%w: некорректные метаданные снимка (image_px=%dx%d, source=%dx%d)",
			ErrFailed, meta.ImagePx.W, meta.ImagePx.H, meta.SourceRectLogical.W, meta.SourceRectLogical.H)
	}
	return nil
}

// mapRect переводит bbox в пикселях PNG в логические координаты снимка.
func mapRect(r screen.Rect, meta screen.ScreenshotMeta) (screen.Rect, error) {
	if err := validateMeta(meta); err != nil {
		return screen.Rect{}, err
	}
	src := meta.SourceRectLogical
	sx := float64(src.W) / float64(meta.ImagePx.W)
	sy := float64(src.H) / float64(meta.ImagePx.H)
	x := int(math.Round(float64(src.X) + float64(r.X)*sx))
	y := int(math.Round(float64(src.Y) + float64(r.Y)*sy))
	w := int(math.Round(float64(r.W) * sx))
	h := int(math.Round(float64(r.H) * sy))
	if x < src.X {
		x = src.X
	}
	if y < src.Y {
		y = src.Y
	}
	if x > src.X+src.W-1 {
		x = src.X + src.W - 1
	}
	if y > src.Y+src.H-1 {
		y = src.Y + src.H - 1
	}
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	if x+w > src.X+src.W {
		w = src.X + src.W - x
	}
	if y+h > src.Y+src.H {
		h = src.Y + src.H - y
	}
	return screen.Rect{X: x, Y: y, W: w, H: h}, nil
}

func unionRect(a, b screen.Rect) screen.Rect {
	x1 := a.X
	if b.X < x1 {
		x1 = b.X
	}
	y1 := a.Y
	if b.Y < y1 {
		y1 = b.Y
	}
	x2 := a.X + a.W
	if b.X+b.W > x2 {
		x2 = b.X + b.W
	}
	y2 := a.Y + a.H
	if b.Y+b.H > y2 {
		y2 = b.Y + b.H
	}
	return screen.Rect{X: x1, Y: y1, W: x2 - x1, H: y2 - y1}
}

func round1(v float64) float64 {
	return math.Round(v*10) / 10
}
