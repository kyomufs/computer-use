// Package app — инструменты computer-use поверх двух экранов и политики доступа.
package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/kyomufs/computer-use/internal/audit"
	"github.com/kyomufs/computer-use/internal/ocr"
	"github.com/kyomufs/computer-use/internal/overlay"
	"github.com/kyomufs/computer-use/internal/policy"
	"github.com/kyomufs/computer-use/internal/record"
	"github.com/kyomufs/computer-use/internal/screen"
)

// Backend — общий интерфейс экрана.
type Backend interface {
	Screenshot(opts screen.ScreenshotOptions) (screen.ScreenshotResult, error)
	Displays() ([]screen.Display, error)
	Capabilities() (screen.Capabilities, error)
	Windows() ([]screen.Window, error)
	Focus(id string) error
	ActiveWindow() (string, error)
	MovePointer(x, y int) error
	Click(x, y int, button string) error
	Drag(x1, y1, x2, y2 int) error
	Scroll(dx, dy int) error
	Type(text string) error
	Key(combo string) error
	Snapshot(app string) (any, error)
	Find(app, role, name, text string) (any, error)
	ClickRef(ref string) error
	SetValue(ref, value string) error
	Apps() (any, error)
	Launch(name string, args []string) (screen.LaunchResult, error)
	RecordPlan(opts screen.RecordOptions) (screen.RecordPlan, error)
}

// App — рантайм.
type App struct {
	User    Backend
	Agent   Backend
	Pol     policy.Policy
	Audit   *audit.Log
	OCR     *ocr.OCR
	Overlay *overlay.Publisher
	Record  *record.Manager

	muAgent sync.Mutex
	muUser  sync.Mutex
}

// lockInput сериализует фокус/ввод на одном экране.
func (a *App) lockInput(scr string) func() {
	mu := &a.muAgent
	if scr == "user" {
		mu = &a.muUser
	}
	mu.Lock()
	return mu.Unlock
}

// New собирает приложение с реальными бэкендами.
func New() (*App, error) {
	log, err := audit.Open("")
	if err != nil {
		return nil, fmt.Errorf("audit: %w", err)
	}
	var pub *overlay.Publisher
	if !overlay.Disabled() {
		pub = overlay.NewPublisher("")
	}
	return &App{
		User:    screen.NewUser(),
		Agent:   screen.NewAgent(),
		Pol:     policy.FromEnv(),
		Audit:   log,
		OCR:     ocr.New(),
		Overlay: pub,
		Record:  record.NewManager(""),
	}, nil
}

// Result — результат инструмента.
type Result struct {
	Text     string
	Image    []byte // PNG или JPEG, если есть
	MimeType string // image/png по умолчанию, image/jpeg для сжатых кадров
	Data     any
}

// Tool — описание MCP-инструмента.
type Tool struct {
	Name        string
	Description string
	Schema      map[string]any
	Write       bool
	Run         func(a *App, args map[string]any) (Result, error)
}

// RunTool выполняет инструмент по имени с проверкой политики и аудитом.
func (a *App) RunTool(name string, args map[string]any) (res Result, err error) {
	if policy.Enabled() {
		return Result{}, fmt.Errorf("POLICY_DENIED: computer-use выключен (CU_DISABLE)")
	}
	if args == nil {
		args = map[string]any{}
	}
	for _, t := range a.Tools() {
		if t.Name != name {
			continue
		}
		screenName, _ := args["screen"].(string)
		leaseID := ""
		batchID := ""
		if t.Write {
			leaseID = strings.TrimSpace(str(args, "lease_id"))
			confirm, _ := args["confirm"].(bool)
			use := policy.LeaseUse{
				LeaseID:  leaseID,
				WindowID: leaseWindowID(name, args),
				Action:   name,
			}
			// record проверяет политику сам: status — чтение, stop — управление
			// уже согласованной записью, confirm нужен только для start.
			if name != "record" {
				if perr := a.Pol.Check(screenName, true, confirm, use); perr != nil {
					a.auditMeta(name, screenName, args, leaseID, "", false, perr)
					return Result{}, perr
				}
			}
		} else if name == "batch" || name == "revoke_access" {
			leaseID = strings.TrimSpace(str(args, "lease_id"))
		}
		if screenName == "user" {
			a.overlayActivity(screenName)
		}
		res, err = t.Run(a, args)
		if name == "batch" {
			if err == nil {
				if m, ok := res.Data.(map[string]any); ok {
					batchID, _ = m["batch_id"].(string)
				}
			} else {
				var stop *batchStopError
				if errors.As(err, &stop) {
					batchID = stop.batchID
				}
			}
		}
		recordingID, recPath := "", ""
		if name == "record" && err == nil {
			switch d := res.Data.(type) {
			case record.Recording:
				recordingID, recPath = d.ID, d.Path
			case *record.Recording:
				if d != nil {
					recordingID, recPath = d.ID, d.Path
				}
			}
		}
		a.auditMetaRecord(name, screenName, args, leaseID, batchID, recordingID, recPath, err == nil, err)
		return res, err
	}
	return Result{}, fmt.Errorf("неизвестный инструмент %q", name)
}

func (a *App) audit(tool, scr string, args map[string]any, ok bool, err error) {
	a.auditMeta(tool, scr, args, "", "", ok, err)
}

func (a *App) auditMeta(tool, scr string, args map[string]any, leaseID, batchID string, ok bool, err error) {
	a.auditMetaRecord(tool, scr, args, leaseID, batchID, "", "", ok, err)
}

func (a *App) auditMetaRecord(tool, scr string, args map[string]any, leaseID, batchID, recordingID, path string, ok bool, err error) {
	e := audit.Entry{Tool: tool, Screen: scr, OK: ok, LeaseID: leaseID, BatchID: batchID, RecordingID: recordingID, Path: path}
	if args != nil {
		red := make(map[string]any, len(args))
		for k, v := range args {
			red[k] = v
		}
		e.Args = red
	}
	if err != nil {
		e.Error = err.Error()
	}
	a.Audit.Append(e)
}

func (a *App) backend(scr string) (Backend, error) {
	switch scr {
	case "user":
		return a.User, nil
	case "agent":
		return a.Agent, nil
	default:
		return nil, fmt.Errorf("screen: ожидается \"agent\" или \"user\", получено %q", scr)
	}
}

// ---- helpers для аргументов ----

func str(args map[string]any, key string) string {
	s, _ := args[key].(string)
	return s
}

func num(args map[string]any, key string) int {
	switch v := args[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case json.Number:
		n, _ := v.Int64()
		return int(n)
	}
	return 0
}

func flag(args map[string]any, key string) bool {
	b, _ := args[key].(bool)
	return b
}

func intValue(v any) (int, bool) {
	switch n := v.(type) {
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) || math.Trunc(n) != n {
			return 0, false
		}
		return int(n), true
	case int:
		return n, true
	case int64:
		return int(n), true
	case json.Number:
		i, err := n.Int64()
		if err != nil {
			return 0, false
		}
		return int(i), true
	}
	return 0, false
}

func intArg(args map[string]any, key string) (int, bool, error) {
	v, ok := args[key]
	if !ok || v == nil {
		return 0, false, nil
	}
	n, ok := intValue(v)
	if !ok {
		return 0, false, fmt.Errorf("%w: %s должно быть целым числом", screen.ErrInvalidArgument, key)
	}
	return n, true, nil
}

func requiredInt(args map[string]any, key string) (int, error) {
	n, present, err := intArg(args, key)
	if err != nil {
		return 0, err
	}
	if !present {
		return 0, fmt.Errorf("%w: %s обязателен", screen.ErrInvalidArgument, key)
	}
	return n, nil
}

func requiredPoint(args map[string]any, xk, yk string) (int, int, error) {
	x, err := requiredInt(args, xk)
	if err != nil {
		return 0, 0, err
	}
	y, err := requiredInt(args, yk)
	if err != nil {
		return 0, 0, err
	}
	return x, y, nil
}

// optionalPoint читает опциональные x,y: либо оба, либо ни одного.
func optionalPoint(args map[string]any) (x, y int, has bool, err error) {
	x, px, err := intArg(args, "x")
	if err != nil {
		return 0, 0, false, err
	}
	y, py, err := intArg(args, "y")
	if err != nil {
		return 0, 0, false, err
	}
	if px != py {
		return 0, 0, false, fmt.Errorf("%w: x и y должны быть заданы вместе", screen.ErrInvalidArgument)
	}
	return x, y, px, nil
}

// focusWait — сколько ждать, пока окно станет активным (переопределяется в тестах).
var focusWait = 800 * time.Millisecond

// focusSettle — пауза после подтверждённой смены фокуса: на :0 клавиатурный
// фокус Wayland/XWayland доезжает чуть позже, чем activewindow, и первые
// символы немедленного ввода иначе теряются.
var focusSettle = 100 * time.Millisecond

// ensureFocused активирует окно и убеждается по ActiveWindow, что оно стало активным.
func ensureFocused(b Backend, win screen.Window) error {
	if active, err := b.ActiveWindow(); err == nil && strings.EqualFold(active, win.ID) {
		return nil
	}
	if err := b.Focus(win.ID); err != nil {
		return fmt.Errorf("%w: не удалось активировать окно %q (%s): %v", screen.ErrFocusFailed, win.ID, win.Title, err)
	}
	deadline := time.Now().Add(focusWait)
	last := ""
	var lastErr error
	for {
		active, err := b.ActiveWindow()
		if err != nil {
			lastErr = err
		} else {
			last, lastErr = active, nil
			if strings.EqualFold(active, win.ID) {
				if focusSettle > 0 {
					time.Sleep(focusSettle)
				}
				return nil
			}
		}
		if !time.Now().Before(deadline) {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if last == "" && lastErr != nil {
		return fmt.Errorf("%w: не удалось проверить активное окно: %v", screen.ErrFocusFailed, lastErr)
	}
	return fmt.Errorf("%w: окно %q не стало активным (активно %q), ввод отменён", screen.ErrFocusMismatch, win.ID, last)
}

// inputWindow разрешает window_id для ввода относительно окна.
// nil без window_id — глобальные координаты/текущий фокус.
func inputWindow(b Backend, args map[string]any) (*screen.Window, error) {
	raw := strings.TrimSpace(str(args, "window_id"))
	if raw == "" {
		return nil, nil
	}
	win, err := resolveWindowRefreshing(b, screen.WindowSelector{ID: raw})
	if err != nil {
		return nil, err
	}
	if !win.Visible || win.Minimized || !win.OnScreen || win.W <= 0 || win.H <= 0 {
		return nil, fmt.Errorf("%w: окно %q скрыто/свёрнуто/вне экрана", screen.ErrWindowNotVisible, win.ID)
	}
	return &win, nil
}

// resolveWindowRefreshing резолвит окно и при промахе один раз обновляет кеш
// списка окон (актуально для шагов batch, где cachedBackend живёт между шагами).
func resolveWindowRefreshing(b Backend, sel screen.WindowSelector) (screen.Window, error) {
	wins, err := b.Windows()
	if err != nil {
		return screen.Window{}, err
	}
	win, err := screen.ResolveWindow(wins, sel)
	if errors.Is(err, screen.ErrWindowNotFound) {
		if _, cached := b.(interface{ InvalidateWindows() }); cached {
			// Внутри batch список окон может быть кеширован; окно могло появиться
			// после предыдущего шага.
			invalidateWindows(b)
			wins, err = b.Windows()
			if err != nil {
				return screen.Window{}, err
			}
			win, err = screen.ResolveWindow(wins, sel)
		}
	}
	return win, err
}

func focusForInput(b Backend, win *screen.Window) error {
	if win == nil {
		return nil
	}
	return ensureFocused(b, *win)
}

func focusSelectorWindow(args map[string]any) (screen.WindowSelector, error) {
	sel := screen.WindowSelector{ID: str(args, "window_id"), Title: str(args, "title"), App: str(args, "app")}
	if err := sel.Validate(); err != nil {
		return sel, err
	}
	return sel, nil
}

func focusSelectorID(args map[string]any) (screen.WindowSelector, error) {
	sel := screen.WindowSelector{ID: str(args, "id")}
	if err := sel.Validate(); err != nil {
		return sel, err
	}
	return sel, nil
}

func (a *App) focusTool(args map[string]any, selFn func(map[string]any) (screen.WindowSelector, error)) (Result, error) {
	scr := str(args, "screen")
	b, err := a.backend(scr)
	if err != nil {
		return Result{}, err
	}
	sel, err := selFn(args)
	if err != nil {
		return Result{}, err
	}
	unlock := a.lockInput(scr)
	defer unlock()
	win, err := resolveWindowRefreshing(b, sel)
	if err != nil {
		return Result{}, err
	}
	if err := ensureFocused(b, win); err != nil {
		return Result{}, err
	}
	out := map[string]any{"ok": true, "window": win}
	j, _ := json.MarshalIndent(out, "", "  ")
	return Result{Text: string(j), Data: out}, nil
}

func screenshotOptions(args map[string]any) (screen.ScreenshotOptions, error) {
	var opts screen.ScreenshotOptions
	opts.WindowID = str(args, "window_id")
	if raw, ok := args["region"]; ok && raw != nil {
		m, ok := raw.(map[string]any)
		if !ok {
			return opts, fmt.Errorf("%w: region должно быть объектом {x,y,w,h}", screen.ErrInvalidArgument)
		}
		vals := map[string]int{}
		for _, k := range []string{"x", "y", "w", "h"} {
			n, present, err := intArg(m, k)
			if err != nil {
				return opts, err
			}
			if !present {
				return opts, fmt.Errorf("%w: region.%s обязателен", screen.ErrInvalidArgument, k)
			}
			vals[k] = n
		}
		if vals["w"] <= 0 || vals["h"] <= 0 {
			return opts, fmt.Errorf("%w: region: w и h должны быть > 0", screen.ErrInvalidArgument)
		}
		r := screen.Rect{X: vals["x"], Y: vals["y"], W: vals["w"], H: vals["h"]}
		opts.Region = &r
	}
	if id, present, err := intArg(args, "display"); err != nil {
		return opts, err
	} else if present {
		opts.DisplayID = &id
	}
	if opts.WindowID != "" && opts.Region != nil {
		return opts, fmt.Errorf("%w: window_id и region взаимоисключающие", screen.ErrInvalidArgument)
	}
	return opts, nil
}

func screenEnum() map[string]any {
	return map[string]any{"type": "string", "enum": []string{"agent", "user"}, "description": "agent = :99 (песочница агента), user = :0 (реальный экран)"}
}

func confirmProp() map[string]any {
	return map[string]any{"type": "boolean", "description": "Подтверждение действия на экране user (режим confirm)"}
}

// baseTools возвращает базовый реестр инструментов (S1–S5).
func (a *App) baseTools() []Tool {
	return []Tool{
		{
			Name:        "screenshot",
			Description: "Снимок экрана + JSON-метаданные: path (исходный PNG на диске для vision/OCR), coordinate_space (logical), source_rect_logical, image_px, monitor, scale, transform, occluded/occluded_by. Кадр для модели по умолчанию — JPEG ≤1280 px (quality 80, быстрее и легче для контекста); явно format=png (без max_width) или max_width=0 вернёт исходный PNG. Без параметров — весь экран; взаимоисключающие window_id или region{x,y,w,h} — конкретное окно/область; display — id монитора из displays (опционально, нужен для региона/окна на нужном выходе). На :0 снимается нужный выход grim -o.",
			Schema: map[string]any{"type": "object", "properties": map[string]any{
				"screen":    screenEnum(),
				"window_id": map[string]any{"type": "string", "description": "id окна из windows (взаимоисключающе с region)"},
				"region": map[string]any{"type": "object", "properties": map[string]any{
					"x": map[string]any{"type": "integer"}, "y": map[string]any{"type": "integer"},
					"w": map[string]any{"type": "integer"}, "h": map[string]any{"type": "integer"},
				}, "required": []string{"x", "y", "w", "h"}, "description": "Логический прямоугольник на экране"},
				"display":   map[string]any{"type": "integer", "description": "id монитора из displays (опционально)"},
				"format":    imageFormatProp(),
				"max_width": imageMaxWidthProp(),
				"quality":   imageQualityProp(),
			}, "required": []string{"screen"}},
			Run: func(a *App, args map[string]any) (Result, error) {
				b, err := a.backend(str(args, "screen"))
				if err != nil {
					return Result{}, err
				}
				opts, err := screenshotOptions(args)
				if err != nil {
					return Result{}, err
				}
				imgOpts, err := parseModelImageOptions(args)
				if err != nil {
					return Result{}, err
				}
				res, err := b.Screenshot(opts)
				if err != nil {
					return Result{}, err
				}
				return screenshotImageResult(res, imgOpts)
			},
		},
		a.observeTool(),
		{
			Name:        "window_screenshot",
			Description: "Снимок конкретного окна + JSON-метаданные (path — исходный PNG, source_rect_logical в логических координатах, image_px, monitor, scale, transform, occluded/occluded_by). Требует window_id из windows; на :0 снимает монитор окна через grim -o и обрезает. Кадр для модели по умолчанию — JPEG ≤1280 px; явно format=png (без max_width) или max_width=0 вернёт исходный PNG.",
			Schema: map[string]any{"type": "object", "properties": map[string]any{
				"screen":    screenEnum(),
				"window_id": map[string]any{"type": "string", "description": "id окна из windows"},
				"format":    imageFormatProp(),
				"max_width": imageMaxWidthProp(),
				"quality":   imageQualityProp(),
			}, "required": []string{"screen", "window_id"}},
			Run: func(a *App, args map[string]any) (Result, error) {
				b, err := a.backend(str(args, "screen"))
				if err != nil {
					return Result{}, err
				}
				windowID := str(args, "window_id")
				if strings.TrimSpace(windowID) == "" {
					return Result{}, fmt.Errorf("%w: window_id обязателен", screen.ErrInvalidArgument)
				}
				imgOpts, err := parseModelImageOptions(args)
				if err != nil {
					return Result{}, err
				}
				res, err := b.Screenshot(screen.ScreenshotOptions{WindowID: windowID})
				if err != nil {
					return Result{}, err
				}
				return screenshotImageResult(res, imgOpts)
			},
		},
		{
			Name:        "windows",
			Description: "Список окон: id, app/class, title, workspace (и on_active_workspace), геометрия (rect в логических координатах клиента), display/monitor, scale, transform, on_screen/visible/minimized/focused/floating/fullscreen, pid, z_hint/z_source, occluded_by. Окно на другом рабочем столе имеет on_screen=false, on_active_workspace=false.",
			Schema:      map[string]any{"type": "object", "properties": map[string]any{"screen": screenEnum()}, "required": []string{"screen"}},
			Run: func(a *App, args map[string]any) (Result, error) {
				b, err := a.backend(str(args, "screen"))
				if err != nil {
					return Result{}, err
				}
				wins, err := b.Windows()
				if err != nil {
					return Result{}, err
				}
				j, _ := json.MarshalIndent(wins, "", "  ")
				return Result{Text: string(j), Data: wins}, nil
			},
		},
		{
			Name:        "ocr",
			Description: "Распознать текст на снимке экрана через Tesseract (read-only, локально). Основной путь для текста: вызови ocr {screen} БЕЗ window_id — полноэкранный снимок читает все видимые окна. Если указан window_id, окно должно быть на активном рабочем столе; на :99 снимается само содержимое окна (без перекрывающих окон), occluded/occluded_by описывают геометрическое перекрытие. Возвращает JSON: text, lines[] (text, confidence, bbox_logical — глобальные логические координаты), source_rect_logical, image_px, path PNG; detail=compact (по умолчанию) без вложенных blocks/words, detail=full — полная структура blocks[].lines[].words[]. lang — языки Tesseract, по умолчанию rus+eng. fast=true уменьшает кадр в 2 раза (быстрее, но может снизить точность мелкого текста); повторный OCR того же кадра с теми же параметрами берётся из кэша. Ошибки: OCR_UNAVAILABLE (нет tesseract), OCR_FAILED, INVALID_ARGUMENT. Сначала пробуй AT-SPI snapshot/find; OCR — для канвасов, Flutter, картинок и точных координат текста.",
			Schema: map[string]any{"type": "object", "properties": map[string]any{
				"screen":    screenEnum(),
				"window_id": map[string]any{"type": "string", "description": "id окна из windows (взаимоисключающе с region)"},
				"region": map[string]any{"type": "object", "properties": map[string]any{
					"x": map[string]any{"type": "integer"}, "y": map[string]any{"type": "integer"},
					"w": map[string]any{"type": "integer"}, "h": map[string]any{"type": "integer"},
				}, "required": []string{"x", "y", "w", "h"}, "description": "Логический прямоугольник на экране"},
				"display": map[string]any{"type": "integer", "description": "id монитора из displays (опционально)"},
				"lang":    map[string]any{"type": "string", "description": "Языки Tesseract через +, по умолчанию rus+eng"},
				"detail":  map[string]any{"type": "string", "enum": []string{"compact", "full"}, "description": "compact (по умолчанию): плоские lines[] без words; full: blocks[].lines[].words[]"},
				"fast":    map[string]any{"type": "boolean", "description": "Уменьшить кадр в 2 раза перед OCR (быстрее; bbox пересчитываются в исходные координаты)"},
			}, "required": []string{"screen"}},
			Run: func(a *App, args map[string]any) (Result, error) {
				b, err := a.backend(str(args, "screen"))
				if err != nil {
					return Result{}, err
				}
				opts, err := screenshotOptions(args)
				if err != nil {
					return Result{}, err
				}
				lang := strings.TrimSpace(str(args, "lang"))
				if lang == "" {
					lang = ocr.DefaultLang
				}
				if err := ocr.ValidateLang(lang); err != nil {
					return Result{}, err
				}
				detail := str(args, "detail")
				if detail == "" {
					detail = "compact"
				}
				if detail != "compact" && detail != "full" {
					return Result{}, fmt.Errorf("%w: ocr.detail: ожидается compact|full", screen.ErrInvalidArgument)
				}
				shot, err := b.Screenshot(opts)
				if err != nil {
					return Result{}, err
				}
				engine := a.OCR
				if engine == nil {
					engine = ocr.New()
				}
				res, err := engine.RecognizeWith(context.Background(), shot.Meta, lang, ocr.Options{
					Fast:     flag(args, "fast"),
					CachePNG: shot.PNG,
				})
				if err != nil {
					return Result{}, err
				}
				if detail == "compact" {
					res = res.Compact()
				}
				j, _ := json.MarshalIndent(res, "", "  ")
				return Result{Text: string(j), Data: res}, nil
			},
		},
		{
			Name:        "displays",
			Description: "Мониторы экрана: id, name, логические координаты rect/x/y/width/height, физические physical_width/physical_height, scale, transform, focused. Для :0 — Hyprland monitors, для :99 — Xvfb (xdpyinfo).",
			Schema:      map[string]any{"type": "object", "properties": map[string]any{"screen": screenEnum()}, "required": []string{"screen"}},
			Run: func(a *App, args map[string]any) (Result, error) {
				b, err := a.backend(str(args, "screen"))
				if err != nil {
					return Result{}, err
				}
				displays, err := b.Displays()
				if err != nil {
					return Result{}, err
				}
				j, _ := json.MarshalIndent(displays, "", "  ")
				return Result{Text: string(j), Data: displays}, nil
			},
		},
		{
			Name:        "capabilities",
			Description: "Возможности экрана: displays, screenshot, windows, focus, input, a11y (available/reason/hint), apps, launch. Помогает агенту выбрать доступный путь (AT-SPI или скриншоты/vision).",
			Schema:      map[string]any{"type": "object", "properties": map[string]any{"screen": screenEnum()}, "required": []string{"screen"}},
			Run: func(a *App, args map[string]any) (Result, error) {
				b, err := a.backend(str(args, "screen"))
				if err != nil {
					return Result{}, err
				}
				cap, err := b.Capabilities()
				if err != nil {
					return Result{}, err
				}
				j, _ := json.MarshalIndent(cap, "", "  ")
				return Result{Text: string(j), Data: cap}, nil
			},
		},
		{
			Name:        "focus_window",
			Description: "Сфокусировать окно и дождаться, пока оно станет активным. Укажи ровно одно из window_id | title | app: window_id — точно из windows; title/app — точное совпадение или уникальная подстрока без учёта регистра. Ошибки: WINDOW_NOT_FOUND, AMBIGUOUS_WINDOW, FOCUS_FAILED, FOCUS_MISMATCH, INVALID_ARGUMENT.",
			Schema: map[string]any{"type": "object", "properties": map[string]any{
				"screen":    screenEnum(),
				"window_id": map[string]any{"type": "string", "description": "id окна из windows"},
				"title":     map[string]any{"type": "string", "description": "заголовок окна или уникальная подстрока"},
				"app":       map[string]any{"type": "string", "description": "приложение (класс/класс окна) или уникальная подстрока"},
				"confirm":   confirmProp(),
			}, "required": []string{"screen"}},
			Write: true,
			Run: func(a *App, args map[string]any) (Result, error) {
				return a.focusTool(args, focusSelectorWindow)
			},
		},
		{
			Name:        "focus",
			Description: "Совместимый алиас focus_window по id окна из windows (эквивалент focus_window с window_id): активирует и проверяет активное окно.",
			Schema: map[string]any{"type": "object", "properties": map[string]any{
				"screen": screenEnum(), "id": map[string]any{"type": "string"}, "confirm": confirmProp(),
			}, "required": []string{"screen", "id"}},
			Write: true,
			Run: func(a *App, args map[string]any) (Result, error) {
				return a.focusTool(args, focusSelectorID)
			},
		},
		{
			Name:        "click",
			Description: "Клик мышью по координатам (x,y) ИЛИ по тексту (target_text): второй вариант делает свежий снимок, ищет подстроку без учёта регистра в OCR-строках (match_index — какое совпадение, с 0) и кликает в центр строки; при ненайденном тексте — TEXT_NOT_FOUND без клика. Без window_id координаты/цель глобальные; с window_id — относительно окна (0..w-1, 0..h-1), окно активируется и фокус проверяется перед вводом, иначе FOCUS_FAILED/FOCUS_MISMATCH; точка вне окна — OUT_OF_BOUNDS. button: left|right|middle.",
			Schema: map[string]any{"type": "object", "properties": map[string]any{
				"screen":    screenEnum(),
				"window_id": map[string]any{"type": "string", "description": "id окна из windows; x,y станут относительными"},
				"x":         map[string]any{"type": "integer"}, "y": map[string]any{"type": "integer"},
				"target_text": map[string]any{"type": "string", "description": "Найти текст на свежем снимке и кликнуть в центр строки (вместо x,y)"},
				"match_index": map[string]any{"type": "integer", "minimum": 0, "description": "Индекс совпадения target_text, начиная с 0 (по умолчанию 0)"},
				"lang":        map[string]any{"type": "string", "description": "Языки Tesseract для target_text, по умолчанию rus+eng"},
				"fast":        map[string]any{"type": "boolean", "description": "Быстрый OCR для target_text (по умолчанию true); для мелкого текста передай false"},
				"button":      map[string]any{"type": "string", "enum": []string{"left", "right", "middle"}},
				"confirm":     confirmProp(),
			}, "required": []string{"screen"}},
			Write: true,
			Run: func(a *App, args map[string]any) (Result, error) {
				scr := str(args, "screen")
				b, err := a.backend(scr)
				if err != nil {
					return Result{}, err
				}
				btn := str(args, "button")
				if btn == "" {
					btn = "left"
				}
				if btn != "left" && btn != "right" && btn != "middle" {
					return Result{}, fmt.Errorf("%w: click: неизвестная кнопка %q", screen.ErrInvalidArgument, btn)
				}
				if targetText := strings.TrimSpace(str(args, "target_text")); targetText != "" {
					if _, ok := args["x"]; ok {
						return Result{}, fmt.Errorf("%w: target_text и x взаимоисключающие", screen.ErrInvalidArgument)
					}
					if _, ok := args["y"]; ok {
						return Result{}, fmt.Errorf("%w: target_text и y взаимоисключающие", screen.ErrInvalidArgument)
					}
					lang := strings.TrimSpace(str(args, "lang"))
					if lang == "" {
						lang = ocr.DefaultLang
					}
					if err := ocr.ValidateLang(lang); err != nil {
						return Result{}, err
					}
					fast, err := boolArgDefault(args, "fast", true)
					if err != nil {
						return Result{}, err
					}
					matchIndex, present, err := intArg(args, "match_index")
					if err != nil {
						return Result{}, err
					}
					if !present {
						matchIndex = 0
					}
					shotOpts, err := screenshotOptions(args)
					if err != nil {
						return Result{}, err
					}
					unlock := a.lockInput(scr)
					defer unlock()
					win, err := inputWindow(b, args)
					if err != nil {
						return Result{}, err
					}
					if err := focusForInput(b, win); err != nil {
						return Result{}, err
					}
					shot, err := b.Screenshot(shotOpts)
					if err != nil {
						return Result{}, err
					}
					engine := a.OCR
					if engine == nil {
						engine = ocr.New()
					}
					textRes, err := engine.RecognizeWith(context.Background(), shot.Meta, lang, ocr.Options{
						Fast:     fast,
						CachePNG: shot.PNG,
					})
					if err != nil {
						return Result{}, err
					}
					textRes = textRes.Compact()
					line, matched, err := findOCRTextLine(textRes.Lines, targetText, matchIndex)
					if err != nil && fast && errors.Is(err, ErrTextNotFound) {
						// Быстрый OCR мог пропустить мелкую строку; перед отказом
						// проверяем полный кадр, чтобы не кликнуть мимо цели.
						fullRes, fullErr := engine.RecognizeWith(context.Background(), shot.Meta, lang, ocr.Options{
							Fast:     false,
							CachePNG: shot.PNG,
						})
						if fullErr == nil {
							if l, m, findErr := findOCRTextLine(fullRes.Compact().Lines, targetText, matchIndex); findErr == nil {
								line, matched, err = l, m, nil
							}
						}
					}
					if err != nil {
						return Result{}, err
					}
					gx, gy := line.BBox.X+line.BBox.W/2, line.BBox.Y+line.BBox.H/2
					x, y := gx, gy
					if win != nil {
						x, y = gx-win.X, gy-win.Y
					}
					gx, gy, err = screen.GlobalPoint(win, x, y)
					if err != nil {
						return Result{}, err
					}
					if err := b.Click(gx, gy, btn); err != nil {
						return Result{}, err
					}
					a.overlayHalo(scr, "click", gx, gy)
					return Result{Text: "click: ok", Data: map[string]any{
						"matched": matched, "match_index": matchIndex, "line": line.Text,
						"x": gx, "y": gy, "bbox_logical": line.BBox,
					}}, nil
				}
				x, y, err := requiredPoint(args, "x", "y")
				if err != nil {
					return Result{}, err
				}
				unlock := a.lockInput(scr)
				defer unlock()
				win, err := inputWindow(b, args)
				if err != nil {
					return Result{}, err
				}
				gx, gy, err := screen.GlobalPoint(win, x, y)
				if err != nil {
					return Result{}, err
				}
				if err := focusForInput(b, win); err != nil {
					return Result{}, err
				}
				if err := b.Click(gx, gy, btn); err != nil {
					return Result{}, err
				}
				a.overlayHalo(scr, "click", gx, gy)
				return Result{Text: "click: ok"}, nil
			},
		},
		{
			Name:        "drag",
			Description: "Перетаскивание мышью. Без window_id — глобальные (x1,y1)->(x2,y2). С window_id — координаты относительно окна (0..w-1, 0..h-1), автофокус и проверка активного окна перед вводом; точки вне окна — OUT_OF_BOUNDS.",
			Schema: map[string]any{"type": "object", "properties": map[string]any{
				"screen":    screenEnum(),
				"window_id": map[string]any{"type": "string", "description": "id окна из windows; координаты станут относительными"},
				"x1":        map[string]any{"type": "integer"}, "y1": map[string]any{"type": "integer"},
				"x2": map[string]any{"type": "integer"}, "y2": map[string]any{"type": "integer"},
				"confirm": confirmProp(),
			}, "required": []string{"screen", "x1", "y1", "x2", "y2"}},
			Write: true,
			Run: func(a *App, args map[string]any) (Result, error) {
				scr := str(args, "screen")
				b, err := a.backend(scr)
				if err != nil {
					return Result{}, err
				}
				x1, y1, err := requiredPoint(args, "x1", "y1")
				if err != nil {
					return Result{}, err
				}
				x2, y2, err := requiredPoint(args, "x2", "y2")
				if err != nil {
					return Result{}, err
				}
				unlock := a.lockInput(scr)
				defer unlock()
				win, err := inputWindow(b, args)
				if err != nil {
					return Result{}, err
				}
				gx1, gy1, err := screen.GlobalPoint(win, x1, y1)
				if err != nil {
					return Result{}, err
				}
				gx2, gy2, err := screen.GlobalPoint(win, x2, y2)
				if err != nil {
					return Result{}, err
				}
				if err := focusForInput(b, win); err != nil {
					return Result{}, err
				}
				if err := b.Drag(gx1, gy1, gx2, gy2); err != nil {
					return Result{}, err
				}
				a.overlayHalo(scr, "drag", gx1, gy1)
				a.overlayHalo(scr, "drag", gx2, gy2)
				return Result{Text: "drag: ok"}, nil
			},
		},
		{
			Name:        "scroll",
			Description: "Прокрутка колесом: dy>0 вверх, dy<0 вниз, dx по горизонтали. Без window_id — опциональные глобальные x,y позиционируют курсор (без них — текущая позиция). С window_id — автофокус и проверка активного окна, опциональные x,y относительно окна (по умолчанию центр окна); точка вне окна — OUT_OF_BOUNDS.",
			Schema: map[string]any{"type": "object", "properties": map[string]any{
				"screen":    screenEnum(),
				"window_id": map[string]any{"type": "string", "description": "id окна из windows; прокрутка в нём"},
				"dx":        map[string]any{"type": "integer"}, "dy": map[string]any{"type": "integer"},
				"x":       map[string]any{"type": "integer", "description": "опционально: относительно окна с window_id или глобально без него"},
				"y":       map[string]any{"type": "integer", "description": "опционально, вместе с x"},
				"confirm": confirmProp(),
			}, "required": []string{"screen"}},
			Write: true,
			Run: func(a *App, args map[string]any) (Result, error) {
				scr := str(args, "screen")
				b, err := a.backend(scr)
				if err != nil {
					return Result{}, err
				}
				dx, _, err := intArg(args, "dx")
				if err != nil {
					return Result{}, err
				}
				dy, _, err := intArg(args, "dy")
				if err != nil {
					return Result{}, err
				}
				x, y, hasXY, err := optionalPoint(args)
				if err != nil {
					return Result{}, err
				}
				unlock := a.lockInput(scr)
				defer unlock()
				win, err := inputWindow(b, args)
				if err != nil {
					return Result{}, err
				}
				gx, gy, hasPoint := 0, 0, false
				if win != nil {
					tx, ty := win.W/2, win.H/2
					if hasXY {
						tx, ty = x, y
					}
					gx, gy, err = screen.GlobalPoint(win, tx, ty)
					if err != nil {
						return Result{}, err
					}
					if err := focusForInput(b, win); err != nil {
						return Result{}, err
					}
					if err := b.MovePointer(gx, gy); err != nil {
						return Result{}, err
					}
					hasPoint = true
				} else if hasXY {
					gx, gy = x, y
					if err := b.MovePointer(x, y); err != nil {
						return Result{}, err
					}
					hasPoint = true
				}
				if err := b.Scroll(dx, dy); err != nil {
					return Result{}, err
				}
				if hasPoint {
					a.overlayHalo(scr, "scroll", gx, gy)
				}
				return Result{Text: "scroll: ok"}, nil
			},
		},
		{
			Name:        "type",
			Description: "Ввести текст с клавиатуры. Без window_id — в активное окно. С window_id — активирует окно и проверяет фокус перед вводом (FOCUS_FAILED/FOCUS_MISMATCH). paste:true на :0 вставляет текст через wl-copy+Ctrl+V без переключения раскладки (для смешанного/длинного текста; на :99 — UNSUPPORTED).",
			Schema: map[string]any{"type": "object", "properties": map[string]any{
				"screen": screenEnum(), "window_id": map[string]any{"type": "string", "description": "опционально: id окна из windows"}, "text": map[string]any{"type": "string"},
				"paste":   map[string]any{"type": "boolean", "description": "Вставить через буфер обмена (wl-copy + Ctrl+V) вместо ydotool type; на :0 обходит смену раскладки"},
				"confirm": confirmProp(),
			}, "required": []string{"screen", "text"}},
			Write: true,
			Run: func(a *App, args map[string]any) (Result, error) {
				scr := str(args, "screen")
				b, err := a.backend(scr)
				if err != nil {
					return Result{}, err
				}
				paste, err := boolArgDefault(args, "paste", false)
				if err != nil {
					return Result{}, err
				}
				unlock := a.lockInput(scr)
				defer unlock()
				win, err := inputWindow(b, args)
				if err != nil {
					return Result{}, err
				}
				if err := focusForInput(b, win); err != nil {
					return Result{}, err
				}
				text := str(args, "text")
				if paste {
					paster, ok := b.(interface{ Paste(string) error })
					if !ok {
						return Result{}, fmt.Errorf("%w: paste недоступен на экране %q; используй type без paste", screen.ErrUnsupported, scr)
					}
					if err := paster.Paste(text); err != nil {
						return Result{}, err
					}
					return Result{Text: "type: ok (paste)"}, nil
				}
				if err := b.Type(text); err != nil {
					return Result{}, err
				}
				return Result{Text: "type: ok"}, nil
			},
		},
		{
			Name:        "key",
			Description: "Нажать комбинацию клавиш, например ctrl+shift+t или Return. С window_id — активирует окно и проверяет фокус перед вводом (FOCUS_FAILED/FOCUS_MISMATCH).",
			Schema: map[string]any{"type": "object", "properties": map[string]any{
				"screen": screenEnum(), "window_id": map[string]any{"type": "string", "description": "опционально: id окна из windows"}, "combo": map[string]any{"type": "string"}, "confirm": confirmProp(),
			}, "required": []string{"screen", "combo"}},
			Write: true,
			Run: func(a *App, args map[string]any) (Result, error) {
				scr := str(args, "screen")
				b, err := a.backend(scr)
				if err != nil {
					return Result{}, err
				}
				unlock := a.lockInput(scr)
				defer unlock()
				win, err := inputWindow(b, args)
				if err != nil {
					return Result{}, err
				}
				if err := focusForInput(b, win); err != nil {
					return Result{}, err
				}
				if err := b.Key(str(args, "combo")); err != nil {
					return Result{}, err
				}
				return Result{Text: "key: ok"}, nil
			},
		},
		{
			Name:        "snapshot",
			Description: "Семантическое дерево приложения через AT-SPI (agent :99 и user :0). Возвращает @ref для click_ref/set_value; пустое дерево/недоступность — A11Y_UNAVAILABLE, таймаут — A11Y_TIMEOUT (JSON reason/hint; фолбэк — window_screenshot и vision).",
			Schema: map[string]any{"type": "object", "properties": map[string]any{
				"screen": screenEnum(), "app": map[string]any{"type": "string", "description": "Имя приложения (опционально)"},
			}, "required": []string{"screen"}},
			Run: func(a *App, args map[string]any) (Result, error) {
				b, err := a.backend(str(args, "screen"))
				if err != nil {
					return Result{}, err
				}
				v, err := b.Snapshot(str(args, "app"))
				if err != nil {
					return Result{}, err
				}
				j, _ := json.MarshalIndent(v, "", "  ")
				return Result{Text: string(j), Data: v}, nil
			},
		},
		{
			Name:        "find",
			Description: "Найти элементы по role/name/text в AT-SPI-дереве (agent :99 и user :0).",
			Schema: map[string]any{"type": "object", "properties": map[string]any{
				"screen": screenEnum(), "app": map[string]any{"type": "string"},
				"role": map[string]any{"type": "string"}, "name": map[string]any{"type": "string"}, "text": map[string]any{"type": "string"},
			}, "required": []string{"screen"}},
			Run: func(a *App, args map[string]any) (Result, error) {
				b, err := a.backend(str(args, "screen"))
				if err != nil {
					return Result{}, err
				}
				v, err := b.Find(str(args, "app"), str(args, "role"), str(args, "name"), str(args, "text"))
				if err != nil {
					return Result{}, err
				}
				j, _ := json.MarshalIndent(v, "", "  ")
				return Result{Text: string(j), Data: v}, nil
			},
		},
		{
			Name:        "click_ref",
			Description: "Кликнуть элемент по @ref из snapshot (agent :99 и user :0); запись на user требует confirm:true.",
			Schema:      map[string]any{"type": "object", "properties": map[string]any{"screen": screenEnum(), "ref": map[string]any{"type": "string"}, "confirm": confirmProp()}, "required": []string{"screen", "ref"}},
			Write:       true,
			Run: func(a *App, args map[string]any) (Result, error) {
				b, err := a.backend(str(args, "screen"))
				if err != nil {
					return Result{}, err
				}
				if err := b.ClickRef(str(args, "ref")); err != nil {
					return Result{}, err
				}
				return Result{Text: "click_ref: ok"}, nil
			},
		},
		{
			Name:        "set_value",
			Description: "Установить значение поля по @ref (agent :99 и user :0); запись на user требует confirm:true.",
			Schema: map[string]any{"type": "object", "properties": map[string]any{
				"screen": screenEnum(), "ref": map[string]any{"type": "string"}, "value": map[string]any{"type": "string"}, "confirm": confirmProp(),
			}, "required": []string{"screen", "ref", "value"}},
			Write: true,
			Run: func(a *App, args map[string]any) (Result, error) {
				b, err := a.backend(str(args, "screen"))
				if err != nil {
					return Result{}, err
				}
				if err := b.SetValue(str(args, "ref"), str(args, "value")); err != nil {
					return Result{}, err
				}
				return Result{Text: "set_value: ok"}, nil
			},
		},
		{
			Name:        "wait_for",
			Description: "Подождать: ms миллисекунд ИЛИ условие (id/window_id/title/window_app — окно, active_window — активное окно, text — подстрока в AT-SPI-дереве, ocr_text — подстрока в OCR-тексте свежего снимка). Условия проверяются опросом до timeout_ms (по умолчанию 10000, максимум 60000), poll_ms по умолчанию 100 (25..5000). ms нельзя сочетать с условиями; при таймауте — WAIT_TIMEOUT. Для assert внутри batch — тот же набор условий без ms/timeout_ms/poll_ms.",
			Schema: map[string]any{"type": "object", "properties": map[string]any{
				"screen":        screenEnum(),
				"ms":            map[string]any{"type": "integer", "description": "Просто подождать N мс (нельзя сочетать с условиями)"},
				"id":            map[string]any{"type": "string", "description": "Подстрока id или title окна (без учёта регистра)"},
				"window_id":     map[string]any{"type": "string", "description": "Точный id окна из windows"},
				"title":         map[string]any{"type": "string", "description": "Подстрока title окна"},
				"window_app":    map[string]any{"type": "string", "description": "Подстрока класса/приложения окна"},
				"active_window": map[string]any{"type": "string", "description": "id активного окна (activewindow)"},
				"text":          map[string]any{"type": "string", "description": "Подстрока в AT-SPI-дереве (JSON snapshot), с учётом регистра"},
				"app":           map[string]any{"type": "string", "description": "Приложение для text"},
				"ocr_text":      map[string]any{"type": "string", "description": "Подстрока в OCR-тексте свежего снимка (без учёта регистра)"},
				"lang":          map[string]any{"type": "string", "description": "Языки Tesseract для ocr_text, по умолчанию rus+eng"},
				"fast":          map[string]any{"type": "boolean", "description": "Быстрый OCR для ocr_text (по умолчанию true)"},
				"detail":        map[string]any{"type": "string", "enum": []string{"compact", "full"}, "description": "Детализация OCR для ocr_text, по умолчанию compact"},
				"region":        map[string]any{"type": "object", "description": "Область снимка для ocr_text: {x,y,w,h} (логические)"},
				"display":       map[string]any{"type": "integer", "description": "id монитора из displays (опционально)"},
				"timeout_ms":    map[string]any{"type": "integer", "description": "Таймаут ожидания, по умолчанию 10000, максимум 60000"},
				"poll_ms":       map[string]any{"type": "integer", "description": "Интервал опроса, по умолчанию 100 (25..5000)"},
			}, "required": []string{"screen"}},
			Run: func(a *App, args map[string]any) (Result, error) {
				return a.waitFor(args)
			},
		},
		{
			Name:        "apps",
			Description: "Приложения с деревом доступности на AT-SPI-шине (agent :99 и user :0): name, pid, presentation.",
			Schema:      map[string]any{"type": "object", "properties": map[string]any{"screen": screenEnum()}, "required": []string{"screen"}},
			Run: func(a *App, args map[string]any) (Result, error) {
				b, err := a.backend(str(args, "screen"))
				if err != nil {
					return Result{}, err
				}
				v, err := b.Apps()
				if err != nil {
					return Result{}, err
				}
				j, _ := json.MarshalIndent(v, "", "  ")
				return Result{Text: string(j), Data: v}, nil
			},
		},
		{
			Name:        "launch",
			Description: "Запустить программу на экране agent (:99) или user (:0) отдельным процессом; возвращает JSON pid/unit/log. На user — systemd-run --user в сессии пользователя (fallback setsid), запись требует confirm:true. Аргументы — массив строк, shell не используется.",
			Schema: map[string]any{"type": "object", "properties": map[string]any{
				"screen":  screenEnum(),
				"command": map[string]any{"type": "string", "description": "Имя или путь исполняемого файла"},
				"args":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"confirm": confirmProp(),
			}, "required": []string{"screen", "command"}},
			Write: true,
			Run: func(a *App, args map[string]any) (Result, error) {
				b, err := a.backend(str(args, "screen"))
				if err != nil {
					return Result{}, err
				}
				var argv []string
				if raw, ok := args["args"].([]any); ok {
					for _, it := range raw {
						if s, ok := it.(string); ok {
							argv = append(argv, s)
						}
					}
				}
				res, err := b.Launch(str(args, "command"), argv)
				if err != nil {
					return Result{}, err
				}
				j, _ := json.MarshalIndent(res, "", "  ")
				return Result{Text: string(j), Data: res}, nil
			},
		},
		{
			Name:        "audit_tail",
			Description: "Последние записи журнала действий.",
			Schema:      map[string]any{"type": "object", "properties": map[string]any{"n": map[string]any{"type": "integer"}}},
			Run: func(a *App, args map[string]any) (Result, error) {
				n := num(args, "n")
				if n <= 0 {
					n = 20
				}
				j, _ := json.MarshalIndent(a.Audit.Tail(n), "", "  ")
				return Result{Text: string(j)}, nil
			},
		},
	}
}

// Tools возвращает полный реестр инструментов.
func (a *App) Tools() []Tool {
	tools := append(a.baseTools(), a.accessTools()...)
	return append(tools, a.recordTools()...)
}

// ToolNames — имена всех инструментов.
func (a *App) ToolNames() []string {
	ts := a.Tools()
	out := make([]string, 0, len(ts))
	for _, t := range ts {
		out = append(out, t.Name)
	}
	return out
}
