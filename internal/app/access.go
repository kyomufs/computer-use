package app

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/kyomufs/computer-use/internal/policy"
	"github.com/kyomufs/computer-use/internal/screen"
)

var batchAllowedTools = []string{
	"focus_window", "focus", "click", "drag", "scroll", "type", "key", "click_ref", "set_value",
}

var batchAllowedSet = func() map[string]bool {
	m := make(map[string]bool, len(batchAllowedTools))
	for _, n := range batchAllowedTools {
		m[n] = true
	}
	return m
}()

type batchStep struct {
	tool string
	args map[string]any
}

type batchStepResult struct {
	Tool string `json:"tool"`
	OK   bool   `json:"ok"`
	Text string `json:"text"`
}

// batchStopError — ошибка остановленного batch; RunTool извлекает из неё
// batch_id для аудита обёртки.
type batchStopError struct {
	batchID  string
	step     int
	total    int
	executed int
	tool     string
	err      error
}

func (e *batchStopError) Error() string {
	return fmt.Sprintf("BATCH_STOPPED: шаг %d/%d (%s): %v (batch_id=%s, выполнено=%d)",
		e.step, e.total, e.tool, e.err, e.batchID, e.executed)
}

func (e *batchStopError) Unwrap() error { return e.err }

func newBatchID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err == nil {
		return "batch-" + hex.EncodeToString(b[:])
	}
	return fmt.Sprintf("batch-%x", time.Now().UnixNano())
}

// leaseWindowID определяет окно, к которому относится write-действие, для
// проверки lease. focus_window использует window_id, алиас focus — id.
func leaseWindowID(tool string, args map[string]any) string {
	if tool == "focus" {
		return strings.TrimSpace(str(args, "id"))
	}
	return strings.TrimSpace(str(args, "window_id"))
}

func stringList(v any) ([]string, bool) {
	switch xs := v.(type) {
	case []string:
		return append([]string(nil), xs...), true
	case []any:
		out := make([]string, 0, len(xs))
		for _, x := range xs {
			s, ok := x.(string)
			if !ok {
				return nil, false
			}
			out = append(out, s)
		}
		return out, true
	}
	return nil, false
}

// grantAccessTool создаёт lease только при confirm:true; read-режим запрещает
// выдачу, даже если пришёл confirm.
func (a *App) grantAccessTool(args map[string]any) (Result, error) {
	scr := strings.TrimSpace(str(args, "screen"))
	if scr != "agent" && scr != "user" {
		return Result{}, fmt.Errorf("%w: screen: ожидается \"agent\" или \"user\", получено %q", screen.ErrInvalidArgument, scr)
	}
	mode := a.Pol.Agent
	if scr == "user" {
		mode = a.Pol.User
	}
	switch mode {
	case policy.Read:
		return Result{}, fmt.Errorf("%w: экран %q только для чтения (CU_USER_MODE=read) — grant_access запрещён", policy.ErrDenied, scr)
	case policy.Confirm, policy.Full:
	default:
		return Result{}, fmt.Errorf("%w: неизвестный режим %q", policy.ErrDenied, mode)
	}
	if !flag(args, "confirm") {
		return Result{}, fmt.Errorf("%w: grant_access требует confirm=true, если пользователь согласовал выдачу доступа", policy.ErrConfirm)
	}
	if a.Pol.Leases == nil {
		return Result{}, fmt.Errorf("%w: менеджер lease не инициализирован", policy.ErrDenied)
	}
	windowID := strings.TrimSpace(str(args, "window_id"))
	if windowID == "" {
		return Result{}, fmt.Errorf("%w: window_id обязателен (id окна из windows или \"*\")", policy.ErrInvalid)
	}
	actions, ok := stringList(args["actions"])
	if !ok {
		return Result{}, fmt.Errorf("%w: actions обязателен и должен быть массивом строк", policy.ErrInvalid)
	}
	ttlSec, hasTTL, err := intArg(args, "ttl_sec")
	if err != nil {
		return Result{}, err
	}
	var ttl time.Duration
	if hasTTL {
		if ttlSec <= 0 {
			return Result{}, fmt.Errorf("%w: ttl_sec должен быть от %d до %d", policy.ErrInvalid, int(policy.MinLeaseTTL/time.Second), int(policy.MaxLeaseTTL/time.Second))
		}
		if ttlSec > int(policy.MaxLeaseTTL/time.Second) {
			return Result{}, fmt.Errorf("%w: ttl_sec не может превышать %d секунд", policy.ErrInvalid, int(policy.MaxLeaseTTL/time.Second))
		}
		ttl = time.Duration(ttlSec) * time.Second
	}
	lease, err := a.Pol.Leases.Grant(scr, windowID, actions, ttl)
	if err != nil {
		return Result{}, err
	}
	j, _ := json.MarshalIndent(lease, "", "  ")
	return Result{Text: string(j), Data: lease}, nil
}

// revokeAccessTool отзывает lease; для неизвестного lease возвращает revoked:false.
func (a *App) revokeAccessTool(args map[string]any) (Result, error) {
	id := strings.TrimSpace(str(args, "lease_id"))
	if id == "" {
		return Result{}, fmt.Errorf("%w: lease_id обязателен", screen.ErrInvalidArgument)
	}
	revoked := false
	if a.Pol.Leases != nil {
		revoked = a.Pol.Leases.Revoke(id)
	}
	out := map[string]any{"lease_id": id, "revoked": revoked}
	j, _ := json.MarshalIndent(out, "", "  ")
	return Result{Text: string(j), Data: out}, nil
}

func (a *App) parseBatchSteps(raw any, scr string) ([]batchStep, error) {
	arr, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("%w: actions обязателен и должен быть массивом шагов {tool,args}", screen.ErrInvalidArgument)
	}
	if len(arr) == 0 {
		return nil, fmt.Errorf("%w: actions не должен быть пустым (1..50 шагов)", screen.ErrInvalidArgument)
	}
	if len(arr) > 50 {
		return nil, fmt.Errorf("%w: actions не может содержать больше 50 шагов (получено %d)", screen.ErrInvalidArgument, len(arr))
	}
	steps := make([]batchStep, 0, len(arr))
	for i, item := range arr {
		num := i + 1
		m, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%w: шаг %d: ожидается объект {tool,args}", screen.ErrInvalidArgument, num)
		}
		tool, _ := m["tool"].(string)
		tool = strings.TrimSpace(tool)
		if tool == "" {
			return nil, fmt.Errorf("%w: шаг %d: tool обязателен", screen.ErrInvalidArgument, num)
		}
		if !batchAllowedSet[tool] {
			return nil, fmt.Errorf("%w: шаг %d: инструмент %q недопустим в batch (разрешены: %s)", screen.ErrInvalidArgument, num, tool, strings.Join(batchAllowedTools, ", "))
		}
		def, found := a.findBaseTool(tool)
		if !found || !def.Write {
			return nil, fmt.Errorf("%w: шаг %d: инструмент %q не является write-действием", screen.ErrInvalidArgument, num, tool)
		}
		var args map[string]any
		switch rawArgs := m["args"].(type) {
		case nil:
			args = map[string]any{}
		case map[string]any:
			args = make(map[string]any, len(rawArgs)+1)
			for k, v := range rawArgs {
				args[k] = v
			}
		default:
			return nil, fmt.Errorf("%w: шаг %d: args должен быть объектом", screen.ErrInvalidArgument, num)
		}
		if _, exists := args["confirm"]; exists {
			return nil, fmt.Errorf("%w: шаг %d: confirm передаётся только на верхнем уровне batch", screen.ErrInvalidArgument, num)
		}
		if _, exists := args["lease_id"]; exists {
			return nil, fmt.Errorf("%w: шаг %d: lease_id передаётся только на верхнем уровне batch", screen.ErrInvalidArgument, num)
		}
		if rawScreen, exists := args["screen"]; exists {
			s, ok := rawScreen.(string)
			if !ok || (s != "" && s != scr) {
				return nil, fmt.Errorf("%w: шаг %d: screen должен совпадать с экраном batch (%q)", screen.ErrInvalidArgument, num, scr)
			}
		}
		args["screen"] = scr
		steps = append(steps, batchStep{tool: tool, args: args})
	}
	return steps, nil
}

func (a *App) findBaseTool(name string) (Tool, bool) {
	for _, t := range a.baseTools() {
		if t.Name == name {
			return t, true
		}
	}
	return Tool{}, false
}

// batchTool последовательно выполняет write-шаги с одним confirm/lease,
// останавливается на первой ошибке и аудирует каждую попытку с batch_id.
func (a *App) batchTool(args map[string]any) (Result, error) {
	scr := strings.TrimSpace(str(args, "screen"))
	if scr != "agent" && scr != "user" {
		return Result{}, fmt.Errorf("%w: screen: ожидается \"agent\" или \"user\", получено %q", screen.ErrInvalidArgument, scr)
	}
	steps, err := a.parseBatchSteps(args["actions"], scr)
	if err != nil {
		return Result{}, err
	}
	batchID := newBatchID()
	confirm := flag(args, "confirm")
	leaseID := strings.TrimSpace(str(args, "lease_id"))
	results := make([]batchStepResult, 0, len(steps))
	for i, step := range steps {
		num := i + 1
		use := policy.LeaseUse{
			LeaseID:  leaseID,
			WindowID: leaseWindowID(step.tool, step.args),
			Action:   step.tool,
		}
		if perr := a.Pol.Check(scr, true, confirm, use); perr != nil {
			a.auditMeta(step.tool, scr, step.args, leaseID, batchID, false, perr)
			return Result{}, &batchStopError{
				batchID: batchID, step: num, total: len(steps), executed: len(results), tool: step.tool, err: perr,
			}
		}
		if scr == "user" {
			a.overlayActivity(scr)
		}
		def, _ := a.findBaseTool(step.tool)
		res, rerr := def.Run(a, step.args)
		a.auditMeta(step.tool, scr, step.args, leaseID, batchID, rerr == nil, rerr)
		if rerr != nil {
			return Result{}, &batchStopError{
				batchID: batchID, step: num, total: len(steps), executed: len(results), tool: step.tool, err: rerr,
			}
		}
		results = append(results, batchStepResult{Tool: step.tool, OK: true, Text: res.Text})
	}
	out := map[string]any{
		"batch_id": batchID,
		"ok":       true,
		"executed": len(results),
		"results":  results,
	}
	j, _ := json.MarshalIndent(out, "", "  ")
	return Result{Text: string(j), Data: out}, nil
}

// accessTools добавляет инструменты S6: lease-подтверждения и batch.
func (a *App) accessTools() []Tool {
	return []Tool{
		{
			Name:        "grant_access",
			Description: "Выдать lease (in-memory, до перезапуска процесса) на окно (window_id из windows) или сессию (\"*\") для набора действий на одном экране. Только при confirm:true; read-режим запрещает выдачу. lease_id затем передаётся в write-инструменты или batch вместо confirm. Действия: " + strings.Join(policy.ValidLeaseActions(), ", ") + " (focus_window нормализуется в focus). TTL по умолчанию 60 с, от 1 до 900 с.",
			Schema: map[string]any{"type": "object", "properties": map[string]any{
				"screen":    screenEnum(),
				"window_id": map[string]any{"type": "string", "description": "id окна из windows или \"*\" (сессия на любые окна экрана)"},
				"actions": map[string]any{
					"type": "array", "minItems": 1, "uniqueItems": true,
					"items":       map[string]any{"type": "string", "enum": policy.ValidLeaseActions()},
					"description": "Разрешённые действия; focus_window нормализуется в focus",
				},
				"ttl_sec": map[string]any{"type": "integer", "minimum": 1, "maximum": int(policy.MaxLeaseTTL / time.Second), "description": "TTL в секундах (по умолчанию 60, максимум 900)"},
				"confirm": confirmProp(),
			}, "required": []string{"screen", "window_id", "actions", "confirm"}},
			Run: func(a *App, args map[string]any) (Result, error) {
				return a.grantAccessTool(args)
			},
		},
		{
			Name:        "revoke_access",
			Description: "Отозвать lease по lease_id. Идемпотентно: для неизвестного/уже отозванного/истёкшего возвращает {revoked:false}. После отзыва write-действия с этим lease_id снова требуют confirm (CONFIRM_REQUIRED).",
			Schema: map[string]any{"type": "object", "properties": map[string]any{
				"lease_id": map[string]any{"type": "string", "description": "lease_id из grant_access"},
			}, "required": []string{"lease_id"}},
			Run: func(a *App, args map[string]any) (Result, error) {
				return a.revokeAccessTool(args)
			},
		},
		{
			Name:        "batch",
			Description: "Выполнить серию до 50 write-действий на одном экране последовательно с одним confirm или lease_id. Разрешены только: " + strings.Join(batchAllowedTools, ", ") + " (без batch, launch, grant/revoke и read-тулов). screen наследуется шагам; confirm/lease_id задаются только на верхнем уровне. Останавливается на первой ошибке: BATCH_STOPPED: шаг i/n (tool): причина (batch_id=..., выполнено=k). Каждое действие аудируется с batch_id и lease_id; lease проверяется по действию, окну и TTL на каждом шаге.",
			Schema: map[string]any{"type": "object", "properties": map[string]any{
				"screen":   screenEnum(),
				"confirm":  confirmProp(),
				"lease_id": map[string]any{"type": "string", "description": "lease_id из grant_access (если не используется confirm)"},
				"actions": map[string]any{
					"type": "array", "minItems": 1, "maxItems": 50,
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"tool": map[string]any{"type": "string", "enum": batchAllowedTools},
							"args": map[string]any{"type": "object", "description": "Аргументы шага без confirm/lease_id; screen можно не указывать"},
						},
						"required": []string{"tool"},
					},
					"description": "Последовательность шагов {tool,args}",
				},
			}, "required": []string{"screen", "actions"}},
			Run: func(a *App, args map[string]any) (Result, error) {
				return a.batchTool(args)
			},
		},
	}
}
