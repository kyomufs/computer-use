package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/kyomufs/computer-use/internal/ocr"
	"github.com/kyomufs/computer-use/internal/policy"
	"github.com/kyomufs/computer-use/internal/screen"
)

var batchAllowedTools = []string{
	"focus_window", "focus", "click", "drag", "scroll", "type", "key", "click_ref", "set_value",
}

// batchReadTools — read-шаги, которые batch выполняет между write-действиями
// без отдельного round-trip.
var batchReadTools = []string{"wait_for", "assert"}

func batchStepToolEnum() []string {
	out := make([]string, 0, len(batchAllowedTools)+len(batchReadTools))
	out = append(out, batchAllowedTools...)
	out = append(out, batchReadTools...)
	return out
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
	def  Tool
	cond *stepCondition // для read-шагов wait_for/assert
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
	defs := make(map[string]Tool)
	for _, t := range a.baseTools() {
		defs[t.Name] = t
	}
	allowedDesc := strings.Join(batchStepToolEnum(), ", ")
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
		isRead := tool == "wait_for" || tool == "assert"
		if !batchAllowedSet[tool] && !isRead {
			return nil, fmt.Errorf("%w: шаг %d: инструмент %q недопустим в batch (разрешены: %s)", screen.ErrInvalidArgument, num, tool, allowedDesc)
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
		if isRead {
			cond, err := parseStepCondition(args, tool)
			if err != nil {
				return nil, fmt.Errorf("шаг %d: %w", num, err)
			}
			steps = append(steps, batchStep{tool: tool, args: args, cond: &cond})
			continue
		}
		def, found := defs[tool]
		if !found || !def.Write {
			return nil, fmt.Errorf("%w: шаг %d: инструмент %q не является write-действием", screen.ErrInvalidArgument, num, tool)
		}
		steps = append(steps, batchStep{tool: tool, args: args, def: def})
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

type batchObservation struct {
	kind     string
	settle   time.Duration
	shotOpts screen.ScreenshotOptions
	imgOpts  modelImageOptions
	lang     string
	detail   string
	fast     bool
}

// parseBatchObservation проверяет observe до выполнения действий, чтобы
// неверные аргументы не трогали backend.
func (a *App) parseBatchObservation(raw any, scr string) (batchObservation, error) {
	obs := batchObservation{kind: "none"}
	if raw == nil {
		return obs, nil
	}
	m, ok := raw.(map[string]any)
	if !ok {
		return obs, fmt.Errorf("%w: observe должно быть объектом", screen.ErrInvalidArgument)
	}
	kind := strings.ToLower(strings.TrimSpace(str(m, "kind")))
	if kind == "" {
		kind = "none"
	}
	switch kind {
	case "none", "screenshot", "ocr":
	default:
		return obs, fmt.Errorf("%w: observe.kind: ожидается none|screenshot|ocr", screen.ErrInvalidArgument)
	}
	obs.kind = kind
	if kind == "none" {
		return obs, nil
	}
	settleMs, present, err := intArg(m, "settle_ms")
	if err != nil {
		return obs, err
	}
	if !present {
		settleMs = 150
	}
	if settleMs < 0 || settleMs > 10000 {
		return obs, fmt.Errorf("%w: observe.settle_ms должен быть от 0 до 10000", screen.ErrInvalidArgument)
	}
	obs.settle = time.Duration(settleMs) * time.Millisecond

	obsArgs := make(map[string]any, len(m)+1)
	for k, v := range m {
		obsArgs[k] = v
	}
	obsArgs["screen"] = scr
	shotOpts, err := screenshotOptions(obsArgs)
	if err != nil {
		return obs, err
	}
	obs.shotOpts = shotOpts

	if kind == "screenshot" {
		imgArgs := map[string]any{"format": "jpeg", "max_width": 1280, "quality": 80}
		for _, k := range []string{"format", "max_width", "quality"} {
			if v, exists := m[k]; exists && v != nil {
				imgArgs[k] = v
			}
		}
		imgOpts, err := parseModelImageOptions(imgArgs)
		if err != nil {
			return obs, err
		}
		obs.imgOpts = imgOpts
		return obs, nil
	}

	lang := strings.TrimSpace(str(m, "lang"))
	if lang == "" {
		lang = ocr.DefaultLang
	}
	if err := ocr.ValidateLang(lang); err != nil {
		return obs, err
	}
	detail := str(m, "detail")
	if detail == "" {
		detail = "compact"
	}
	if detail != "compact" && detail != "full" {
		return obs, fmt.Errorf("%w: observe.detail: ожидается compact|full", screen.ErrInvalidArgument)
	}
	obs.lang, obs.detail, obs.fast = lang, detail, flag(m, "fast")
	return obs, nil
}

// applyBatchObservation делает финальный снимок/OCR после шагов batch.
// Ошибка наблюдения не отменяет уже выполненные действия: она попадает в
// observation_error, а results остаются в ответе.
func (a *App) applyBatchObservation(scr string, obs batchObservation, out map[string]any) ([]byte, string) {
	if obs.kind == "none" {
		return nil, ""
	}
	if obs.settle > 0 {
		time.Sleep(obs.settle)
	}
	b, err := a.backend(scr)
	if err != nil {
		out["observation_error"] = err.Error()
		return nil, ""
	}
	shot, err := b.Screenshot(obs.shotOpts)
	if err != nil {
		out["observation_error"] = err.Error()
		return nil, ""
	}
	switch obs.kind {
	case "screenshot":
		img, mime, err := encodeModelImage(shot.PNG, obs.imgOpts)
		if err != nil {
			out["observation_error"] = err.Error()
			return nil, ""
		}
		out["observation"] = shot.Meta
		return img, mime
	case "ocr":
		engine := a.OCR
		if engine == nil {
			engine = ocr.New()
		}
		res, err := engine.RecognizeWith(context.Background(), shot.Meta, obs.lang, ocr.Options{
			Fast:     obs.fast,
			CachePNG: shot.PNG,
		})
		if err != nil {
			out["observation_error"] = err.Error()
			return nil, ""
		}
		if obs.detail == "compact" {
			res = res.Compact()
		}
		out["observation"] = res
		return nil, ""
	}
	return nil, ""
}

// batchTool последовательно выполняет шаги с одним confirm/lease,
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
	obs, err := a.parseBatchObservation(args["observe"], scr)
	if err != nil {
		return Result{}, err
	}
	orig, err := a.backend(scr)
	if err != nil {
		return Result{}, err
	}
	cached := newCachedBackend(orig, scr)
	batchApp := &App{
		User: a.User, Agent: a.Agent, Pol: a.Pol, Audit: a.Audit,
		OCR: a.OCR, Overlay: a.Overlay, Record: a.Record,
	}
	if scr == "user" {
		batchApp.User = cached
	} else {
		batchApp.Agent = cached
	}
	// Один lock на весь batch: фокус и ввод не перемежаются с параллельными
	// вызовами этого экрана.
	unlock := a.lockInput(scr)
	defer unlock()
	batchID := newBatchID()
	confirm := flag(args, "confirm")
	leaseID := strings.TrimSpace(str(args, "lease_id"))
	results := make([]batchStepResult, 0, len(steps))
	for i, step := range steps {
		num := i + 1
		var res Result
		var rerr error
		if step.cond != nil {
			switch step.tool {
			case "wait_for":
				res, rerr = a.runWaitFor(cached, *step.cond)
			case "assert":
				res, rerr = a.runAssert(cached, *step.cond)
			}
			a.auditMeta(step.tool, scr, step.args, leaseID, batchID, rerr == nil, rerr)
			if rerr != nil {
				return Result{}, &batchStopError{
					batchID: batchID, step: num, total: len(steps), executed: len(results), tool: step.tool, err: rerr,
				}
			}
			results = append(results, batchStepResult{Tool: step.tool, OK: true, Text: res.Text})
			continue
		}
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
		res, rerr = step.def.Run(batchApp, step.args)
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
	img, mime := a.applyBatchObservation(scr, obs, out)
	j, _ := json.MarshalIndent(out, "", "  ")
	return Result{Text: string(j), Image: img, MimeType: mime, Data: out}, nil
}

func batchObserveSchema() map[string]any {
	return map[string]any{
		"type":        "object",
		"description": "Финальное наблюдение после шагов одним вызовом: screenshot (по умолчанию JPEG до 1280px) или ocr. settle_ms — пауза перед снимком (по умолчанию 150). При ошибке наблюдения действия не отменяются, ошибка возвращается в observation_error.",
		"properties": map[string]any{
			"kind":      map[string]any{"type": "string", "enum": []string{"none", "screenshot", "ocr"}, "description": "none (по умолчанию), screenshot или ocr"},
			"window_id": map[string]any{"type": "string", "description": "опционально: окно для наблюдения"},
			"region": map[string]any{"type": "object", "properties": map[string]any{
				"x": map[string]any{"type": "integer"}, "y": map[string]any{"type": "integer"},
				"w": map[string]any{"type": "integer"}, "h": map[string]any{"type": "integer"},
			}, "required": []string{"x", "y", "w", "h"}, "description": "Логический прямоугольник"},
			"display":   map[string]any{"type": "integer", "description": "id монитора из displays"},
			"settle_ms": map[string]any{"type": "integer", "minimum": 0, "maximum": 10000, "description": "Пауза после шагов перед наблюдением, мс (по умолчанию 150)"},
			"format":    imageFormatProp(),
			"max_width": map[string]any{"type": "integer", "minimum": 0, "maximum": 10000, "description": "Ширина кадра наблюдения (по умолчанию 1280; 0 — оригинал)"},
			"quality":   imageQualityProp(),
			"lang":      map[string]any{"type": "string", "description": "Для ocr: языки Tesseract, по умолчанию rus+eng"},
			"detail":    map[string]any{"type": "string", "enum": []string{"compact", "full"}, "description": "Для ocr: compact (по умолчанию) или full"},
			"fast":      map[string]any{"type": "boolean", "description": "Для ocr: уменьшить кадр в 2 раза"},
		},
	}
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
			Description: "Выполнить серию до 50 шагов на одном экране последовательно с одним confirm или lease_id. Write-действия: " + strings.Join(batchAllowedTools, ", ") + ". Read-шаги: wait_for (аргументы как у standalone wait_for, кроме screen), assert (то же условие без ms/timeout_ms, проверяется сразу; ошибка ASSERT_FAILED останавливает batch). screen наследуется шагам; confirm/lease_id задаются только на верхнем уровне. Аргументы read-шагов проверяются до первого действия; write-шаги проверяют свои аргументы при выполнении. Останавливается на первой ошибке: BATCH_STOPPED: шаг i/n (tool): причина (batch_id=..., выполнено=k). Каждое действие аудируется с batch_id и lease_id; lease проверяется по действию, окну и TTL на каждом шаге. Список окон кешируется на время batch до 500мс и обновляется при промахе и при каждом опросе wait_for/assert; wait_for и assert никогда не работают с устаревшим списком окон. batch целиком держит lock экрана. observe позволяет после последнего шага одним вызовом получить финальный кадр (screenshot, по умолчанию JPEG до 1280px) или OCR (ocr); это убирает отдельный round-trip.",
			Schema: map[string]any{"type": "object", "properties": map[string]any{
				"screen":   screenEnum(),
				"confirm":  confirmProp(),
				"lease_id": map[string]any{"type": "string", "description": "lease_id из grant_access (если не используется confirm)"},
				"actions": map[string]any{
					"type": "array", "minItems": 1, "maxItems": 50,
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"tool": map[string]any{"type": "string", "enum": batchStepToolEnum()},
							"args": map[string]any{"type": "object", "description": "Аргументы шага без confirm/lease_id; screen можно не указывать"},
						},
						"required": []string{"tool"},
					},
					"description": "Последовательность шагов {tool,args}",
				},
				"observe": batchObserveSchema(),
			}, "required": []string{"screen", "actions"}},
			Run: func(a *App, args map[string]any) (Result, error) {
				return a.batchTool(args)
			},
		},
	}
}
