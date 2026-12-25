package app

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"

	"github.com/kyomufs/computer-use/internal/record"
	"github.com/kyomufs/computer-use/internal/screen"
)

func (a *App) recordManager() *record.Manager {
	if a.Record == nil {
		a.Record = record.NewManager("")
	}
	return a.Record
}

// recordInt читает целочисленный аргумент (JSON float64/int/json.Number),
// проверяя диапазон. Отсутствие или nil даёт def.
func recordInt(args map[string]any, key string, def, min, max int) (int, error) {
	raw, ok := args[key]
	if !ok || raw == nil {
		return def, nil
	}
	var n int
	switch v := raw.(type) {
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || math.Trunc(v) != v || v > math.MaxInt32 || v < math.MinInt32 {
			return 0, fmt.Errorf("%w: %s должен быть целым числом", screen.ErrInvalidArgument, key)
		}
		n = int(v)
	case int:
		n = v
	case json.Number:
		i, err := v.Int64()
		if err != nil {
			return 0, fmt.Errorf("%w: %s должен быть целым числом", screen.ErrInvalidArgument, key)
		}
		n = int(i)
	default:
		return 0, fmt.Errorf("%w: %s должен быть целым числом", screen.ErrInvalidArgument, key)
	}
	if n < min || n > max {
		return 0, fmt.Errorf("%w: %s должен быть в диапазоне %d..%d", screen.ErrInvalidArgument, key, min, max)
	}
	return n, nil
}

func recordRegion(raw any) (*screen.Rect, error) {
	if raw == nil {
		return nil, nil
	}
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%w: region должен быть объектом {x,y,w,h}", screen.ErrInvalidArgument)
	}
	intVal := func(key string) (int, error) {
		v, ok := m[key]
		if !ok {
			return 0, fmt.Errorf("%w: region.%s обязателен", screen.ErrInvalidArgument, key)
		}
		switch x := v.(type) {
		case float64:
			if math.IsNaN(x) || math.IsInf(x, 0) || math.Trunc(x) != x {
				return 0, fmt.Errorf("%w: region.%s должен быть целым", screen.ErrInvalidArgument, key)
			}
			return int(x), nil
		case int:
			return x, nil
		case json.Number:
			i, err := x.Int64()
			if err != nil {
				return 0, fmt.Errorf("%w: region.%s должен быть целым", screen.ErrInvalidArgument, key)
			}
			return int(i), nil
		default:
			return 0, fmt.Errorf("%w: region.%s должен быть целым", screen.ErrInvalidArgument, key)
		}
	}
	x, err := intVal("x")
	if err != nil {
		return nil, err
	}
	y, err := intVal("y")
	if err != nil {
		return nil, err
	}
	w, err := intVal("w")
	if err != nil {
		return nil, err
	}
	h, err := intVal("h")
	if err != nil {
		return nil, err
	}
	if x < 0 || y < 0 || w <= 0 || h <= 0 {
		return nil, fmt.Errorf("%w: region: x,y >= 0 и w,h > 0", screen.ErrInvalidArgument)
	}
	return &screen.Rect{X: x, Y: y, W: w, H: h}, nil
}

// resolveRecordGeometry выбирает monitor для :0 (по умолчанию — сфокусированный,
// затем primary, затем первый) и проверяет region в координатах выбранного
// монитора. Для :99 проверяет region в координатах единственного экрана.
func (a *App) resolveRecordGeometry(scr, monitor string, region *screen.Rect) (string, error) {
	if scr == "agent" {
		if region == nil {
			return "", nil
		}
		ds, err := a.Agent.Displays()
		if err != nil {
			return "", fmt.Errorf("record: не удалось получить дисплеи agent: %w", err)
		}
		if len(ds) == 0 {
			return "", fmt.Errorf("%w: region требует известных дисплеев agent", screen.ErrInvalidArgument)
		}
		r := displayRect(ds[0])
		if region.X+region.W > r.W || region.Y+region.H > r.H {
			return "", fmt.Errorf("%w: region %dx%d+%d+%d выходит за экран agent %dx%d", screen.ErrInvalidArgument, region.W, region.H, region.X, region.Y, r.W, r.H)
		}
		return "", nil
	}

	monitor = strings.TrimSpace(monitor)
	ds, err := a.User.Displays()
	if err != nil {
		if monitor == "" && region == nil {
			return "", fmt.Errorf("record: не удалось получить мониторы :0: %w", err)
		}
		return "", fmt.Errorf("record: не удалось получить мониторы :0: %w", err)
	}
	if len(ds) == 0 {
		if region != nil {
			return "", fmt.Errorf("%w: region требует известных мониторов :0", screen.ErrInvalidArgument)
		}
		return monitor, nil
	}
	var chosen *screen.Display
	if monitor != "" {
		for i := range ds {
			if ds[i].Name == monitor {
				chosen = &ds[i]
				break
			}
		}
		if chosen == nil {
			names := make([]string, 0, len(ds))
			for _, d := range ds {
				names = append(names, d.Name)
			}
			return "", fmt.Errorf("%w: monitor %q не найден (доступны: %s)", screen.ErrInvalidArgument, monitor, strings.Join(names, ", "))
		}
	} else {
		for i := range ds {
			if ds[i].Focused {
				chosen = &ds[i]
				break
			}
		}
		if chosen == nil {
			for i := range ds {
				if ds[i].Primary {
					chosen = &ds[i]
					break
				}
			}
		}
		if chosen == nil {
			chosen = &ds[0]
		}
		monitor = chosen.Name
	}
	if region != nil {
		r := displayRect(*chosen)
		if region.X+region.W > r.W || region.Y+region.H > r.H {
			return "", fmt.Errorf("%w: region %dx%d+%d+%d выходит за монитор %s (%dx%d)", screen.ErrInvalidArgument, region.W, region.H, region.X, region.Y, chosen.Name, r.W, r.H)
		}
	}
	return monitor, nil
}

func (a *App) recordStart(args map[string]any) (Result, error) {
	scr := strings.TrimSpace(str(args, "screen"))
	if scr != "agent" && scr != "user" {
		return Result{}, fmt.Errorf("%w: action=start требует screen \"agent\" или \"user\"", screen.ErrInvalidArgument)
	}
	if perr := a.Pol.Check(scr, true, flag(args, "confirm")); perr != nil {
		return Result{}, perr
	}
	defFPS := 10
	if scr == "user" {
		defFPS = 30
	}
	fps, err := recordInt(args, "fps", defFPS, 1, 60)
	if err != nil {
		return Result{}, err
	}
	duration, err := recordInt(args, "duration_sec", 0, 0, record.MaxDurationSec)
	if err != nil {
		return Result{}, err
	}
	region, err := recordRegion(args["region"])
	if err != nil {
		return Result{}, err
	}
	monitor := strings.TrimSpace(str(args, "monitor"))
	if monitor != "" && region != nil {
		return Result{}, fmt.Errorf("%w: monitor и region взаимоисключающие", screen.ErrInvalidArgument)
	}
	if scr == "agent" && monitor != "" {
		return Result{}, fmt.Errorf("%w: monitor применим только к screen=user (wf-recorder -o)", screen.ErrInvalidArgument)
	}
	if scr == "agent" && flag(args, "audio") {
		return Result{}, fmt.Errorf("%w: audio поддерживается только на screen=user (wf-recorder --audio)", screen.ErrInvalidArgument)
	}
	monitor, err = a.resolveRecordGeometry(scr, monitor, region)
	if err != nil {
		return Result{}, err
	}
	audio := flag(args, "audio") && scr == "user"

	var recRegion *record.Region
	var planRegion *screen.Rect
	if region != nil {
		recRegion = &record.Region{X: region.X, Y: region.Y, W: region.W, H: region.H}
		r := *region
		planRegion = &r
	}
	build := func(outPath string) (record.Plan, error) {
		b, berr := a.backend(scr)
		if berr != nil {
			return record.Plan{}, berr
		}
		plan, perr := b.RecordPlan(screen.RecordOptions{
			OutputPath:  outPath,
			FPS:         fps,
			DurationSec: duration,
			Monitor:     monitor,
			Region:      planRegion,
			Audio:       audio,
		})
		if perr != nil {
			return record.Plan{}, perr
		}
		return record.Plan{Argv: plan.Argv, Env: plan.Env}, nil
	}
	recording, err := a.recordManager().Start(record.StartOptions{
		Screen:      scr,
		FPS:         fps,
		DurationSec: duration,
		Monitor:     monitor,
		Region:      recRegion,
		Audio:       audio,
	}, build)
	if err != nil {
		return Result{}, err
	}
	j, _ := json.MarshalIndent(recording, "", "  ")
	return Result{Text: string(j), Data: recording}, nil
}

func (a *App) recordStop(args map[string]any) (Result, error) {
	scr := strings.TrimSpace(str(args, "screen"))
	if scr != "" && scr != "agent" && scr != "user" {
		return Result{}, fmt.Errorf("%w: screen должен быть \"agent\" или \"user\"", screen.ErrInvalidArgument)
	}
	rec, err := a.recordManager().Stop(strings.TrimSpace(str(args, "recording_id")), scr)
	if err != nil {
		return Result{}, err
	}
	j, _ := json.MarshalIndent(rec, "", "  ")
	return Result{Text: string(j), Data: rec}, nil
}

func (a *App) recordStatus(args map[string]any) (Result, error) {
	list, err := a.recordManager().List()
	if err != nil {
		return Result{}, err
	}
	active := 0
	for _, r := range list {
		if r.Status == "recording" {
			active++
		}
	}
	payload := map[string]any{
		"active":     active,
		"recordings": list,
		"state_dir":  a.recordManager().Dir,
	}
	j, _ := json.MarshalIndent(payload, "", "  ")
	return Result{Text: string(j), Data: payload}, nil
}

func (a *App) recordTool(args map[string]any) (Result, error) {
	action := strings.TrimSpace(str(args, "action"))
	switch action {
	case "start":
		return a.recordStart(args)
	case "stop":
		return a.recordStop(args)
	case "status":
		return a.recordStatus(args)
	default:
		return Result{}, fmt.Errorf("%w: action должен быть start, stop или status", screen.ErrInvalidArgument)
	}
}

func (a *App) recordTools() []Tool {
	return []Tool{
		{
			Name:        "record",
			Description: "Записать видео экрана в MP4 (H.264). action=start запускает фоновую запись (на :99 — xwd→ffmpeg xwd_pipe, по умолчанию 10 fps; на :0 — wf-recorder, по умолчанию 30 fps; на :0 start требует confirm=true или разрешён политикой full; monitor и region взаимоисключающие; region на user — в координатах выбранного monitor, на agent — в координатах :99; audio только user). Возвращает recording_id и path. action=stop останавливает запись по recording_id или screen (SIGINT, затем SIGKILL группе) и возвращает финальный статус (completed/failed, size_bytes). action=status показывает активные и последние завершённые записи. duration_sec=0 — до stop, максимум 600. Файлы: ~/.local/state/computer-use/recordings/<time>-<screen>-<id>.mp4 (0600).",
			Schema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"action":       map[string]any{"type": "string", "enum": []string{"start", "stop", "status"}, "description": "start | stop | status"},
					"screen":       screenEnum(),
					"fps":          map[string]any{"type": "integer", "minimum": 1, "maximum": 60, "description": "Кадров в секунду (по умолчанию: agent 10, user 30)"},
					"duration_sec": map[string]any{"type": "integer", "minimum": 0, "maximum": record.MaxDurationSec, "description": "Длительность записи; 0 — до stop (максимум 600 с)"},
					"monitor":      map[string]any{"type": "string", "description": "Для screen=user: имя выхода Hyprland (wf-recorder -o), например eDP-1; по умолчанию сфокусированный/primary. Нельзя вместе с region"},
					"region": map[string]any{
						"type":        "object",
						"description": "Область записи в логических координатах: на user — выбранного monitor (или сфокусированного, если не задан), на agent — экрана :99. Нельзя вместе с monitor",
						"properties": map[string]any{
							"x": map[string]any{"type": "integer", "minimum": 0},
							"y": map[string]any{"type": "integer", "minimum": 0},
							"w": map[string]any{"type": "integer", "minimum": 1},
							"h": map[string]any{"type": "integer", "minimum": 1},
						},
						"required": []string{"x", "y", "w", "h"},
					},
					"audio":        map[string]any{"type": "boolean", "description": "Только user: захват звука (wf-recorder --audio)"},
					"recording_id": map[string]any{"type": "string", "description": "Для action=stop: id записи; если не задан — по screen или единственная активная"},
					"confirm":      confirmProp(),
				},
				"required": []string{"action"},
			},
			Write: true,
			Run: func(a *App, args map[string]any) (Result, error) {
				return a.recordTool(args)
			},
		},
	}
}
