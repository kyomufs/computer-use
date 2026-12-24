// Package app — инструменты computer-use поверх двух экранов и политики доступа.
package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/kyomufs/computer-use/internal/audit"
	"github.com/kyomufs/computer-use/internal/policy"
	"github.com/kyomufs/computer-use/internal/screen"
)

// Backend — общий интерфейс экрана.
type Backend interface {
	Screenshot(opts screen.ScreenshotOptions) (screen.ScreenshotResult, error)
	Displays() ([]screen.Display, error)
	Capabilities() (screen.Capabilities, error)
	Windows() ([]screen.Window, error)
	Focus(id string) error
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
	Launch(name string, args []string) (int, error)
}

// App — рантайм.
type App struct {
	User  Backend
	Agent Backend
	Pol   policy.Policy
	Audit *audit.Log
}

// New собирает приложение с реальными бэкендами.
func New() (*App, error) {
	log, err := audit.Open("")
	if err != nil {
		return nil, fmt.Errorf("audit: %w", err)
	}
	return &App{
		User:  screen.NewUser(),
		Agent: screen.NewAgent(),
		Pol:   policy.FromEnv(),
		Audit: log,
	}, nil
}

// Result — результат инструмента.
type Result struct {
	Text  string
	Image []byte // PNG, если есть
	Data  any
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
	for _, t := range a.Tools() {
		if t.Name != name {
			continue
		}
		screenName, _ := args["screen"].(string)
		if t.Write {
			confirm, _ := args["confirm"].(bool)
			if perr := a.Pol.Check(screenName, true, confirm); perr != nil {
				a.audit(name, screenName, args, false, perr)
				return Result{}, perr
			}
		}
		res, err = t.Run(a, args)
		a.audit(name, screenName, args, err == nil, err)
		return res, err
	}
	return Result{}, fmt.Errorf("неизвестный инструмент %q", name)
}

func (a *App) audit(tool, scr string, args map[string]any, ok bool, err error) {
	e := audit.Entry{Tool: tool, Screen: scr, OK: ok}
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

// Tools возвращает реестр инструментов.
func (a *App) Tools() []Tool {
	return []Tool{
		{
			Name:        "screenshot",
			Description: "Снимок экрана (PNG) + JSON-метаданные: path (локальный PNG для vision/modlens), coordinate_space (logical), source_rect_logical, image_px, monitor, scale, transform, occluded/occluded_by. Без параметров — весь экран; взаимоисключающие window_id или region{x,y,w,h} — конкретное окно/область; display — id монитора из displays (опционально, нужен для региона/окна на нужном выходе). На :0 снимается нужный выход grim -o.",
			Schema: map[string]any{"type": "object", "properties": map[string]any{
				"screen":    screenEnum(),
				"window_id": map[string]any{"type": "string", "description": "id окна из windows (взаимоисключающе с region)"},
				"region": map[string]any{"type": "object", "properties": map[string]any{
					"x": map[string]any{"type": "integer"}, "y": map[string]any{"type": "integer"},
					"w": map[string]any{"type": "integer"}, "h": map[string]any{"type": "integer"},
				}, "required": []string{"x", "y", "w", "h"}, "description": "Логический прямоугольник на экране"},
				"display": map[string]any{"type": "integer", "description": "id монитора из displays (опционально)"},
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
				res, err := b.Screenshot(opts)
				if err != nil {
					return Result{}, err
				}
				j, _ := json.MarshalIndent(res.Meta, "", "  ")
				return Result{Text: string(j), Image: res.PNG, Data: res.Meta}, nil
			},
		},
		{
			Name:        "window_screenshot",
			Description: "Снимок конкретного окна (PNG) + JSON-метаданные (path, source_rect_logical в логических координатах, image_px, monitor, scale, transform, occluded/occluded_by). Требует window_id из windows; на :0 снимает монитор окна через grim -o и обрезает. Результат path пригоден для vision/modlens.",
			Schema: map[string]any{"type": "object", "properties": map[string]any{
				"screen":    screenEnum(),
				"window_id": map[string]any{"type": "string", "description": "id окна из windows"},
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
				res, err := b.Screenshot(screen.ScreenshotOptions{WindowID: windowID})
				if err != nil {
					return Result{}, err
				}
				j, _ := json.MarshalIndent(res.Meta, "", "  ")
				return Result{Text: string(j), Image: res.PNG, Data: res.Meta}, nil
			},
		},
		{
			Name:        "windows",
			Description: "Список окон: id, app/class, title, workspace, геометрия (rect в логических координатах), display/monitor, scale, transform, on_screen/visible/minimized/focused/floating/fullscreen, pid, z_hint/z_source, occluded_by.",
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
			Name:        "focus",
			Description: "Сфокусировать окно по id из windows.",
			Schema:      map[string]any{"type": "object", "properties": map[string]any{"screen": screenEnum(), "id": map[string]any{"type": "string"}, "confirm": confirmProp()}, "required": []string{"screen", "id"}},
			Write:       true,
			Run: func(a *App, args map[string]any) (Result, error) {
				b, err := a.backend(str(args, "screen"))
				if err != nil {
					return Result{}, err
				}
				if err := b.Focus(str(args, "id")); err != nil {
					return Result{}, err
				}
				return Result{Text: "focus: ok"}, nil
			},
		},
		{
			Name:        "click",
			Description: "Клик мышью в координатах (x,y) экрана. button: left|right|middle.",
			Schema: map[string]any{"type": "object", "properties": map[string]any{
				"screen": screenEnum(),
				"x":      map[string]any{"type": "integer"}, "y": map[string]any{"type": "integer"},
				"button":  map[string]any{"type": "string", "enum": []string{"left", "right", "middle"}},
				"confirm": confirmProp(),
			}, "required": []string{"screen", "x", "y"}},
			Write: true,
			Run: func(a *App, args map[string]any) (Result, error) {
				b, err := a.backend(str(args, "screen"))
				if err != nil {
					return Result{}, err
				}
				btn := str(args, "button")
				if btn == "" {
					btn = "left"
				}
				if err := b.Click(num(args, "x"), num(args, "y"), btn); err != nil {
					return Result{}, err
				}
				return Result{Text: "click: ok"}, nil
			},
		},
		{
			Name:        "drag",
			Description: "Перетаскивание мышью из (x1,y1) в (x2,y2).",
			Schema: map[string]any{"type": "object", "properties": map[string]any{
				"screen": screenEnum(),
				"x1":     map[string]any{"type": "integer"}, "y1": map[string]any{"type": "integer"},
				"x2": map[string]any{"type": "integer"}, "y2": map[string]any{"type": "integer"},
				"confirm": confirmProp(),
			}, "required": []string{"screen", "x1", "y1", "x2", "y2"}},
			Write: true,
			Run: func(a *App, args map[string]any) (Result, error) {
				b, err := a.backend(str(args, "screen"))
				if err != nil {
					return Result{}, err
				}
				if err := b.Drag(num(args, "x1"), num(args, "y1"), num(args, "x2"), num(args, "y2")); err != nil {
					return Result{}, err
				}
				return Result{Text: "drag: ok"}, nil
			},
		},
		{
			Name:        "scroll",
			Description: "Прокрутка колесом: dy>0 вверх, dy<0 вниз, dx по горизонтали.",
			Schema: map[string]any{"type": "object", "properties": map[string]any{
				"screen": screenEnum(), "dx": map[string]any{"type": "integer"}, "dy": map[string]any{"type": "integer"},
				"confirm": confirmProp(),
			}, "required": []string{"screen"}},
			Write: true,
			Run: func(a *App, args map[string]any) (Result, error) {
				b, err := a.backend(str(args, "screen"))
				if err != nil {
					return Result{}, err
				}
				if err := b.Scroll(num(args, "dx"), num(args, "dy")); err != nil {
					return Result{}, err
				}
				return Result{Text: "scroll: ok"}, nil
			},
		},
		{
			Name:        "type",
			Description: "Ввести текст с клавиатуры (активное окно).",
			Schema: map[string]any{"type": "object", "properties": map[string]any{
				"screen": screenEnum(), "text": map[string]any{"type": "string"}, "confirm": confirmProp(),
			}, "required": []string{"screen", "text"}},
			Write: true,
			Run: func(a *App, args map[string]any) (Result, error) {
				b, err := a.backend(str(args, "screen"))
				if err != nil {
					return Result{}, err
				}
				if err := b.Type(str(args, "text")); err != nil {
					return Result{}, err
				}
				return Result{Text: "type: ok"}, nil
			},
		},
		{
			Name:        "key",
			Description: "Нажать комбинацию клавиш, например ctrl+shift+t или Return.",
			Schema: map[string]any{"type": "object", "properties": map[string]any{
				"screen": screenEnum(), "combo": map[string]any{"type": "string"}, "confirm": confirmProp(),
			}, "required": []string{"screen", "combo"}},
			Write: true,
			Run: func(a *App, args map[string]any) (Result, error) {
				b, err := a.backend(str(args, "screen"))
				if err != nil {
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
			Description: "Семантическое дерево приложения через AT-SPI (только экран agent). Возвращает @ref для click_ref/set_value.",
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
			Description: "Найти элементы по role/name/text в AT-SPI-дереве (только agent).",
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
			Description: "Кликнуть элемент по @ref из snapshot (только agent).",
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
			Description: "Установить значение поля по @ref (только agent).",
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
			Description: "Подождать: ms миллисекунд, или появление окна с id/подстрокой title, или текст в AT-SPI-дереве (agent).",
			Schema: map[string]any{"type": "object", "properties": map[string]any{
				"screen": screenEnum(), "ms": map[string]any{"type": "integer"},
				"id": map[string]any{"type": "string"}, "text": map[string]any{"type": "string"},
				"timeout_ms": map[string]any{"type": "integer", "description": "Таймаут ожидания, по умолчанию 10000"},
			}, "required": []string{"screen"}},
			Run: func(a *App, args map[string]any) (Result, error) {
				b, err := a.backend(str(args, "screen"))
				if err != nil {
					return Result{}, err
				}
				if ms := num(args, "ms"); ms > 0 {
					time.Sleep(time.Duration(ms) * time.Millisecond)
					return Result{Text: fmt.Sprintf("wait_for: slept %dms", ms)}, nil
				}
				id, text := str(args, "id"), str(args, "text")
				if id == "" && text == "" {
					return Result{}, errors.New("wait_for: укажи ms, id или text")
				}
				timeout := num(args, "timeout_ms")
				if timeout <= 0 {
					timeout = 10000
				}
				deadline := time.Now().Add(time.Duration(timeout) * time.Millisecond)
				for {
					if id != "" {
						if wins, err := b.Windows(); err == nil {
							for _, w := range wins {
								if strings.Contains(w.ID, id) || strings.Contains(w.Title, id) {
									return Result{Text: "wait_for: окно появилось: " + w.Title}, nil
								}
							}
						}
					}
					if text != "" {
						snap, serr := b.Snapshot(str(args, "app"))
						if serr == nil {
							j, _ := json.Marshal(snap)
							if strings.Contains(string(j), text) {
								return Result{Text: "wait_for: текст найден: " + text}, nil
							}
						}
					}
					if time.Now().After(deadline) {
						return Result{}, fmt.Errorf("wait_for: таймаут %dms", timeout)
					}
					time.Sleep(300 * time.Millisecond)
				}
			},
		},
		{
			Name:        "apps",
			Description: "Приложения с деревом доступности (только экран agent): name, pid, presentation.",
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
			Description: "Запустить программу на экране agent (:99) с окружением экрана — без этого приложение не попадёт в AT-SPI. Аргументы — массив строк.",
			Schema: map[string]any{"type": "object", "properties": map[string]any{
				"screen":  screenEnum(),
				"command": map[string]any{"type": "string", "description": "Имя или путь исполняемого файла"},
				"args":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"confirm": confirmProp(),
			}, "required": []string{"screen", "command"}},
			Write: true,
			Run: func(a *App, args map[string]any) (Result, error) {
				if str(args, "screen") != "agent" {
					return Result{}, fmt.Errorf("launch: только экран agent: %w", screen.ErrUnsupported)
				}
				var argv []string
				if raw, ok := args["args"].([]any); ok {
					for _, it := range raw {
						if s, ok := it.(string); ok {
							argv = append(argv, s)
						}
					}
				}
				pid, err := a.Agent.Launch(str(args, "command"), argv)
				if err != nil {
					return Result{}, err
				}
				return Result{Text: fmt.Sprintf("launch: pid %d", pid)}, nil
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

// ToolNames — имена всех инструментов.
func (a *App) ToolNames() []string {
	ts := a.Tools()
	out := make([]string, 0, len(ts))
	for _, t := range ts {
		out = append(out, t.Name)
	}
	return out
}
