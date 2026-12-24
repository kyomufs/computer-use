package screen

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Коды ошибок фокуса и ввода относительно окна.
var (
	ErrAmbiguousWindow          = errors.New("AMBIGUOUS_WINDOW")
	ErrOutOfBounds              = errors.New("OUT_OF_BOUNDS")
	ErrFocusFailed              = errors.New("FOCUS_FAILED")
	ErrFocusMismatch            = errors.New("FOCUS_MISMATCH")
	ErrPointerCalibrationFailed = errors.New("POINTER_CALIBRATION_FAILED")
)

// WindowSelector выбирает ровно одно окно по id, title или app.
type WindowSelector struct {
	ID    string
	Title string
	App   string
}

// Validate требует ровно один непустой критерий.
func (s WindowSelector) Validate() error {
	n := 0
	for _, v := range []string{s.ID, s.Title, s.App} {
		if strings.TrimSpace(v) != "" {
			n++
		}
	}
	if n != 1 {
		return fmt.Errorf("%w: укажи ровно одно из window_id, title, app", ErrInvalidArgument)
	}
	return nil
}

// ResolveWindow находит окно: id — точно; title/app — точное совпадение,
// иначе уникальная подстрока (без учёта регистра).
func ResolveWindow(wins []Window, sel WindowSelector) (Window, error) {
	if err := sel.Validate(); err != nil {
		return Window{}, err
	}
	if id := strings.TrimSpace(sel.ID); id != "" {
		want := normalizeXID(id)
		for _, w := range wins {
			if strings.EqualFold(w.ID, want) {
				return w, nil
			}
		}
		return Window{}, fmt.Errorf("%w: окно с id %q не найдено", ErrWindowNotFound, sel.ID)
	}
	field, query := "title", strings.TrimSpace(sel.Title)
	if query == "" {
		field, query = "app", strings.TrimSpace(sel.App)
	}
	var value func(Window) string
	if field == "title" {
		value = func(w Window) string { return w.Title }
	} else {
		value = func(w Window) string { return w.App }
	}
	if m := selectByField(wins, field, query, value, false); len(m) > 0 {
		return uniqueWindow(m, field, query)
	}
	if m := selectByField(wins, field, query, value, true); len(m) > 0 {
		return uniqueWindow(m, field, query)
	}
	return Window{}, fmt.Errorf("%w: окно с %s %q не найдено", ErrWindowNotFound, field, query)
}

// selectByField — общий поиск по title или app; matchValue извлекает нужное поле окна.
func selectByField(wins []Window, field, query string, matchValue func(Window) string, substring bool) []Window {
	q := strings.ToLower(strings.TrimSpace(query))
	var out []Window
	seen := map[string]bool{}
	for _, w := range wins {
		if seen[w.ID] {
			continue
		}
		v := strings.ToLower(strings.TrimSpace(matchValue(w)))
		ok := v == q
		if substring {
			ok = strings.Contains(v, q)
		}
		if ok {
			seen[w.ID] = true
			out = append(out, w)
		}
	}
	return out
}

func uniqueWindow(m []Window, field, query string) (Window, error) {
	if len(m) > 1 {
		return Window{}, fmt.Errorf("%w: по %s %q найдено %d окон — уточни запрос", ErrAmbiguousWindow, field, query, len(m))
	}
	return m[0], nil
}

// GlobalPoint переводит координаты относительно окна в глобальные логические.
// win == nil означает уже глобальные координаты.
func GlobalPoint(win *Window, x, y int) (int, int, error) {
	if win == nil {
		return x, y, nil
	}
	if win.W <= 0 || win.H <= 0 || x < 0 || y < 0 || x >= win.W || y >= win.H {
		return 0, 0, fmt.Errorf("%w: точка (%d,%d) вне окна %q размером %dx%d", ErrOutOfBounds, x, y, win.ID, win.W, win.H)
	}
	return win.X + x, win.Y + y, nil
}

// parseXdotoolID разбирает id от xdotool getactivewindow: там десятичное число,
// а wmctrl/hyprctl используют 0x%08x. Возвращает канонический hex.
func parseXdotoolID(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", fmt.Errorf("xdotool getactivewindow: пустой ответ")
	}
	base := 10
	if strings.HasPrefix(strings.ToLower(s), "0x") {
		base, s = 16, s[2:]
	}
	v, err := strconv.ParseUint(s, base, 64)
	if err != nil {
		return "", fmt.Errorf("xdotool getactivewindow: не разобрать id %q: %w", raw, err)
	}
	return fmt.Sprintf("0x%08x", v), nil
}

// parseHyprActiveWindow разбирает `hyprctl activewindow -j`.
func parseHyprActiveWindow(out []byte) (string, error) {
	var raw struct {
		Address string `json:"address"`
	}
	if err := json.Unmarshal(out, &raw); err != nil {
		return "", fmt.Errorf("hyprctl activewindow: %w", err)
	}
	if strings.TrimSpace(raw.Address) == "" {
		return "", fmt.Errorf("hyprctl activewindow: нет активного окна")
	}
	return normalizeXID(raw.Address), nil
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
