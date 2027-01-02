package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/kyomufs/computer-use/internal/ocr"
	"github.com/kyomufs/computer-use/internal/screen"
)

const (
	defaultWaitTimeout = 10 * time.Second
	maxWaitTimeout     = 60 * time.Second
	defaultWaitPoll    = 100 * time.Millisecond
	minWaitPoll        = 25 * time.Millisecond
	maxWaitPoll        = 5 * time.Second
	batchWindowsTTL    = 500 * time.Millisecond
)

var (
	ErrWaitTimeout  = errors.New("WAIT_TIMEOUT")
	ErrAssertFailed = errors.New("ASSERT_FAILED")
)

// stepCondition — разобранное условие wait_for/assert. Один парсер и одна
// проверка используются и в batch, и в standalone wait_for.
type stepCondition struct {
	mode string
	ms   int

	id           string
	windowID     string
	title        string
	windowApp    string
	activeWindow string
	text         string
	app          string
	ocrText      string
	lang         string
	detail       string
	fast         bool
	hasOCR       bool

	timeout time.Duration
	poll    time.Duration
	shot    screen.ScreenshotOptions
}

func hasKey(args map[string]any, key string) bool {
	_, ok := args[key]
	return ok
}

func conditionString(args map[string]any, key string) (string, error) {
	v, ok := args[key]
	if !ok || v == nil {
		return "", nil
	}
	s, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("%w: %s должно быть строкой", screen.ErrInvalidArgument, key)
	}
	return strings.TrimSpace(s), nil
}

// parseStepCondition проверяет аргументы wait_for/assert до выполнения шагов.
func parseStepCondition(args map[string]any, mode string) (stepCondition, error) {
	cond := stepCondition{mode: mode, lang: ocr.DefaultLang, detail: "compact", fast: true}
	allowed := map[string]bool{
		"screen": true, "id": true, "window_id": true, "title": true,
		"window_app": true, "active_window": true, "text": true, "app": true,
		"ocr_text": true, "lang": true, "fast": true, "detail": true,
		"region": true, "display": true,
	}
	if mode == "wait_for" {
		allowed["ms"] = true
		allowed["timeout_ms"] = true
		allowed["poll_ms"] = true
	}
	for k := range args {
		if !allowed[k] {
			if mode == "assert" && (k == "ms" || k == "timeout_ms" || k == "poll_ms") {
				return cond, fmt.Errorf("%w: assert: %s запрещён (условие проверяется сразу)", screen.ErrInvalidArgument, k)
			}
			return cond, fmt.Errorf("%w: %s: неизвестный аргумент %q", screen.ErrInvalidArgument, mode, k)
		}
	}

	var err error
	for _, item := range []struct {
		key string
		dst *string
	}{
		{"id", &cond.id}, {"window_id", &cond.windowID}, {"title", &cond.title},
		{"window_app", &cond.windowApp}, {"active_window", &cond.activeWindow},
		{"text", &cond.text}, {"app", &cond.app}, {"ocr_text", &cond.ocrText},
	} {
		if *item.dst, err = conditionString(args, item.key); err != nil {
			return cond, err
		}
	}
	cond.hasOCR = cond.ocrText != ""
	hasWindow := cond.windowID != "" || cond.id != "" || cond.title != "" || cond.windowApp != ""
	hasOther := hasWindow || cond.activeWindow != "" || cond.text != "" || cond.hasOCR

	ms, hasMS, err := intArg(args, "ms")
	if err != nil {
		return cond, err
	}
	if mode == "assert" && hasMS {
		return cond, fmt.Errorf("%w: assert: ms запрещён (условие проверяется сразу)", screen.ErrInvalidArgument)
	}
	if hasMS {
		if ms <= 0 {
			return cond, fmt.Errorf("%w: wait_for: ms должен быть > 0", screen.ErrInvalidArgument)
		}
		if hasOther || hasKey(args, "app") {
			return cond, fmt.Errorf("%w: wait_for: ms нельзя сочетать с условиями", screen.ErrInvalidArgument)
		}
		cond.ms = ms
		return cond, nil
	}
	if !hasOther {
		return cond, fmt.Errorf("%w: %s: укажи условие окна, active_window, text или ocr_text", screen.ErrInvalidArgument, mode)
	}
	if hasKey(args, "app") && cond.text == "" {
		return cond, fmt.Errorf("%w: %s: app имеет смысл только вместе с text", screen.ErrInvalidArgument, mode)
	}

	// Параметры OCR/снимка допустимы только вместе с ocr_text.
	hasOCROpts := hasKey(args, "lang") || hasKey(args, "fast") || hasKey(args, "detail") ||
		hasKey(args, "region") || hasKey(args, "display")
	if hasOCROpts && !cond.hasOCR {
		return cond, fmt.Errorf("%w: %s: lang/fast/detail/region/display допустимы только с ocr_text", screen.ErrInvalidArgument, mode)
	}
	if cond.hasOCR {
		rawLang, err := conditionString(args, "lang")
		if err != nil {
			return cond, err
		}
		if rawLang != "" {
			cond.lang = rawLang
		}
		if err := ocr.ValidateLang(cond.lang); err != nil {
			return cond, err
		}
		rawDetail, err := conditionString(args, "detail")
		if err != nil {
			return cond, err
		}
		if rawDetail != "" {
			cond.detail = rawDetail
		}
		if cond.detail != "compact" && cond.detail != "full" {
			return cond, fmt.Errorf("%w: %s.detail: ожидается compact|full", screen.ErrInvalidArgument, mode)
		}
		if cond.fast, err = boolArgDefault(args, "fast", true); err != nil {
			return cond, err
		}
		if cond.shot, err = screenshotOptions(args); err != nil {
			return cond, err
		}
	}

	if mode == "wait_for" {
		timeoutMs, hasTimeout, err := intArg(args, "timeout_ms")
		if err != nil {
			return cond, err
		}
		if hasTimeout && timeoutMs < 0 {
			return cond, fmt.Errorf("%w: wait_for: timeout_ms должен быть >= 0", screen.ErrInvalidArgument)
		}
		if timeoutMs == 0 {
			cond.timeout = defaultWaitTimeout
		} else {
			cond.timeout = time.Duration(timeoutMs) * time.Millisecond
		}
		if cond.timeout > maxWaitTimeout {
			return cond, fmt.Errorf("%w: wait_for: timeout_ms не может превышать %d", screen.ErrInvalidArgument, int(maxWaitTimeout/time.Millisecond))
		}
		pollMs, hasPoll, err := intArg(args, "poll_ms")
		if err != nil {
			return cond, err
		}
		if !hasPoll {
			cond.poll = defaultWaitPoll
		} else {
			if pollMs < int(minWaitPoll/time.Millisecond) || pollMs > int(maxWaitPoll/time.Millisecond) {
				return cond, fmt.Errorf("%w: wait_for: poll_ms должен быть от %d до %d", screen.ErrInvalidArgument, int(minWaitPoll/time.Millisecond), int(maxWaitPoll/time.Millisecond))
			}
			cond.poll = time.Duration(pollMs) * time.Millisecond
		}
	}
	return cond, nil
}

func (c stepCondition) windowDescription() string {
	parts := make([]string, 0, 4)
	if c.windowID != "" {
		parts = append(parts, "window_id="+c.windowID)
	}
	if c.id != "" {
		parts = append(parts, "id содержит "+c.id)
	}
	if c.title != "" {
		parts = append(parts, "title содержит "+c.title)
	}
	if c.windowApp != "" {
		parts = append(parts, "window_app содержит "+c.windowApp)
	}
	return "окно не найдено (" + strings.Join(parts, ", ") + ")"
}

func containsFold(s, sub string) bool {
	return strings.Contains(strings.ToLower(s), strings.ToLower(sub))
}

// evaluate возвращает описание результата и признак выполнения условия.
func (c stepCondition) evaluate(ctx context.Context, a *App, b Backend) (string, bool) {
	hasWindow := c.windowID != "" || c.id != "" || c.title != "" || c.windowApp != ""
	if hasWindow {
		wins, err := b.Windows()
		if err != nil {
			return "не удалось получить окна: " + err.Error(), false
		}
		matched := false
		for _, w := range wins {
			if c.windowID != "" && !screen.XIDEqual(w.ID, c.windowID) {
				continue
			}
			if c.id != "" && !containsFold(w.ID, c.id) && !containsFold(w.Title, c.id) {
				continue
			}
			if c.title != "" && !containsFold(w.Title, c.title) {
				continue
			}
			if c.windowApp != "" && !containsFold(w.App, c.windowApp) {
				continue
			}
			matched = true
			break
		}
		if !matched {
			return c.windowDescription(), false
		}
	}
	if c.activeWindow != "" {
		active, err := b.ActiveWindow()
		if err != nil {
			return "не удалось проверить активное окно: " + err.Error(), false
		}
		if !screen.XIDEqual(active, c.activeWindow) {
			return fmt.Sprintf("активное окно %q, ожидалось %q", active, c.activeWindow), false
		}
	}
	if c.text != "" {
		snap, err := b.Snapshot(c.app)
		if err != nil {
			return "AT-SPI snapshot: " + err.Error(), false
		}
		raw, _ := json.Marshal(snap)
		if !strings.Contains(string(raw), c.text) {
			return fmt.Sprintf("текст %q не найден в AT-SPI", c.text), false
		}
	}
	if c.hasOCR {
		shot, err := b.Screenshot(c.shot)
		if err != nil {
			return "снимок для OCR: " + err.Error(), false
		}
		engine := a.OCR
		if engine == nil {
			engine = ocr.New()
		}
		res, err := engine.RecognizeWith(ctx, shot.Meta, c.lang, ocr.Options{
			Fast:     c.fast,
			CachePNG: shot.PNG,
		})
		if err != nil {
			return "OCR: " + err.Error(), false
		}
		if c.detail == "compact" {
			res = res.Compact()
		}
		if !containsFold(res.Text, c.ocrText) {
			return fmt.Sprintf("OCR-текст %q не найден", c.ocrText), false
		}
	}

	switch {
	case hasWindow:
		return "окно найдено", true
	case c.activeWindow != "":
		return "окно активно: " + c.activeWindow, true
	case c.text != "":
		return "текст найден: " + c.text, true
	case c.hasOCR:
		return "OCR-текст найден: " + c.ocrText, true
	}
	return "ok", true
}

func (a *App) runWaitFor(b Backend, cond stepCondition) (Result, error) {
	if cond.ms > 0 {
		time.Sleep(time.Duration(cond.ms) * time.Millisecond)
		invalidateWindows(b)
		return Result{Text: fmt.Sprintf("wait_for: slept %dms", cond.ms)}, nil
	}
	deadline := time.Now().Add(cond.timeout)
	for {
		// Внутри batch список окон кешируется; ожидание должно видеть свежие окна.
		invalidateWindows(b)
		ctx, cancel := context.WithDeadline(context.Background(), deadline)
		detail, ok := cond.evaluate(ctx, a, b)
		cancel()
		if ok {
			return Result{Text: "wait_for: " + detail}, nil
		}
		if !time.Now().Before(deadline) {
			return Result{}, fmt.Errorf("%w: таймаут %dms: %s", ErrWaitTimeout, cond.timeout.Milliseconds(), detail)
		}
		sleep := cond.poll
		if rem := time.Until(deadline); rem < sleep {
			sleep = rem
		}
		if sleep > 0 {
			time.Sleep(sleep)
		}
	}
}

func (a *App) runAssert(b Backend, cond stepCondition) (Result, error) {
	invalidateWindows(b)
	detail, ok := cond.evaluate(context.Background(), a, b)
	if !ok {
		return Result{}, fmt.Errorf("%w: %s", ErrAssertFailed, detail)
	}
	return Result{Text: "assert: " + detail}, nil
}

func (a *App) waitFor(args map[string]any) (Result, error) {
	scr := strings.TrimSpace(str(args, "screen"))
	if scr == "" {
		return Result{}, fmt.Errorf("%w: screen обязателен", screen.ErrInvalidArgument)
	}
	b, err := a.backend(scr)
	if err != nil {
		return Result{}, err
	}
	cond, err := parseStepCondition(args, "wait_for")
	if err != nil {
		return Result{}, err
	}
	return a.runWaitFor(b, cond)
}

// cachedBackend кеширует только список окон на время одного batch.
// ActiveWindow, снимки и OCR сюда не попадают: их свежесть важнее экономии.
type cachedBackend struct {
	Backend
	screen    string
	mu        sync.Mutex
	windows   []screen.Window
	windowsAt time.Time
}

func newCachedBackend(b Backend, scr string) *cachedBackend {
	return &cachedBackend{Backend: b, screen: scr}
}

// Paste проксирует буфер обмена, если базовый backend его умеет (User на :0).
// Для :99 базовый Agent метода не имеет и получает UNSUPPORTED.
func (c *cachedBackend) Paste(text string) error {
	p, ok := c.Backend.(interface{ Paste(string) error })
	if !ok {
		return fmt.Errorf("%w: paste недоступен на экране %q; используй type без paste", screen.ErrUnsupported, c.screen)
	}
	return p.Paste(text)
}

func (c *cachedBackend) Windows() ([]screen.Window, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.windowsAt.IsZero() || time.Since(c.windowsAt) > batchWindowsTTL {
		wins, err := c.Backend.Windows()
		if err != nil {
			return nil, err
		}
		c.windows = append([]screen.Window(nil), wins...)
		c.windowsAt = time.Now()
	}
	return append([]screen.Window(nil), c.windows...), nil
}

func (c *cachedBackend) InvalidateWindows() {
	c.mu.Lock()
	c.windows = nil
	c.windowsAt = time.Time{}
	c.mu.Unlock()
}

func invalidateWindows(b Backend) {
	if c, ok := b.(interface{ InvalidateWindows() }); ok {
		c.InvalidateWindows()
	}
}
