package app

import (
	"errors"
	"fmt"
	"strings"

	"github.com/kyomufs/computer-use/internal/ocr"
	"github.com/kyomufs/computer-use/internal/screen"
)

// ErrTextNotFound — target_text не встретился в OCR-строках кадра.
var ErrTextNotFound = errors.New("TEXT_NOT_FOUND")

func normalizeMatchText(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(s)), " ")
}

// findOCRTextLine ищет подстроку без учёта регистра в строках OCR.
// matchIndex выбирает N-е совпадение (0 — первое).
func findOCRTextLine(lines []ocr.Line, query string, matchIndex int) (ocr.Line, int, error) {
	needle := normalizeMatchText(query)
	if needle == "" {
		return ocr.Line{}, 0, fmt.Errorf("%w: target_text пуст", screen.ErrInvalidArgument)
	}
	if matchIndex < 0 {
		return ocr.Line{}, 0, fmt.Errorf("%w: match_index должен быть >= 0", screen.ErrInvalidArgument)
	}
	matches := make([]ocr.Line, 0, 1)
	for _, line := range lines {
		if line.BBox.W <= 0 || line.BBox.H <= 0 {
			continue
		}
		if strings.Contains(normalizeMatchText(line.Text), needle) {
			matches = append(matches, line)
		}
	}
	if matchIndex >= len(matches) {
		return ocr.Line{}, len(matches), fmt.Errorf("%w: текст %q не найден (совпадений: %d, match_index=%d); попробуй fast=false, ocr или observe",
			ErrTextNotFound, query, len(matches), matchIndex)
	}
	return matches[matchIndex], len(matches), nil
}
