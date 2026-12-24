package screen

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	codeA11yUnavailable = "A11Y_UNAVAILABLE"
	codeA11yTimeout     = "A11Y_TIMEOUT"
)

const (
	semanticHintAgent = "проверь, что agent-screen и AT-SPI-шина :99 отвечают; если окно не отвечает, используй screenshot/window_screenshot и vision"
	semanticHintUser  = "используй window_screenshot или screenshot (path → vision/modlens) и window-relative click/drag/type; OCR не нужен"
)

// A11yError — структурированная ошибка семантического слоя. Error() отдаёт
// компактный JSON: агент видит code/reason/hint и может сам выбрать визуальный
// фолбэк вместо повторных попыток AT-SPI.
type A11yError struct {
	Code   string `json:"code"`
	Reason string `json:"reason"`
	Hint   string `json:"hint,omitempty"`
}

func (e *A11yError) Error() string {
	b, err := json.Marshal(e)
	if err != nil {
		return e.Code + ": " + e.Reason
	}
	return string(b)
}

func a11yErrorf(code, reason, hint string) *A11yError {
	return &A11yError{Code: code, Reason: reason, Hint: hint}
}

// a11yDetails достаёт reason/hint для Capabilities (без JSON-обёртки).
func a11yDetails(err error) (string, string) {
	var ae *A11yError
	if errors.As(err, &ae) {
		return ae.Reason, ae.Hint
	}
	if err == nil {
		return "", ""
	}
	return err.Error(), ""
}

var errSemanticTimeout = errors.New("semantic timeout")

// semanticSession — общий слой AT-SPI для :99 (своя шина agent-screen) и :0
// (сессионная шина пользователя). Отдельные поля-функции позволяют тестировать
// таймауты и ошибки шины без запуска dbus/agent-desktop.
type semanticSession struct {
	label    string
	hint     string
	baseEnv  func() []string
	queryBus string
	override string
	lookup   func(string) (string, error)
	query    func(string) (string, error)
	ping     func(string) error
	runCmd   func(env []string, timeout time.Duration, name string, args ...string) ([]byte, error)
}

func newAgentSemantics(a *Agent) *semanticSession {
	return &semanticSession{
		label:    ":99",
		hint:     semanticHintAgent,
		baseEnv:  a.baseEnv,
		queryBus: a.bus,
		override: a.atspi,
		lookup:   exec.LookPath,
		query:    queryATSPIAddressErr,
		ping:     pingBus,
	}
}

func newUserSemantics(u *User, runtime, override string) *semanticSession {
	return &semanticSession{
		label:    ":0",
		hint:     semanticHintUser,
		baseEnv:  func() []string { return u.env },
		queryBus: "unix:path=" + filepath.Join(runtime, "bus"),
		override: override,
		lookup:   exec.LookPath,
		query:    queryATSPIAddressErr,
		ping:     pingBus,
	}
}

func (s *semanticSession) execute(env []string, timeout time.Duration, name string, args ...string) ([]byte, error) {
	if s.runCmd != nil {
		return s.runCmd(env, timeout, name, args...)
	}
	return run(env, timeout, name, args...)
}

// env возвращает окружение для agent-desktop: базовые переменные экрана плюс
// свежий AT_SPI_BUS_ADDRESS. Адрес перепроверяется на каждом вызове: после
// перезапуска agent-screen (или at-spi-bus-launcher) старый адрес мёртв, а
// молчаливый откат на сессионную шину показал бы агенту чужие окна.
func (s *semanticSession) env() ([]string, error) {
	lookup := s.lookup
	if lookup == nil {
		lookup = exec.LookPath
	}
	if _, err := lookup("agent-desktop"); err != nil {
		return nil, a11yErrorf(codeA11yUnavailable,
			"agent-desktop не найден в PATH",
			"установи agent-desktop (agent-core profile sync) или "+s.hint)
	}
	addr := s.override
	if addr == "" {
		query := s.query
		if query == nil {
			query = queryATSPIAddressErr
		}
		a, err := query(s.queryBus)
		if err != nil {
			return nil, a11yErrorf(codeA11yUnavailable,
				fmt.Sprintf("шина доступности %s недоступна: не удалось запросить org.a11y.Bus на %s: %v", s.label, s.queryBus, err),
				s.hint)
		}
		if strings.TrimSpace(a) == "" {
			return nil, a11yErrorf(codeA11yUnavailable,
				fmt.Sprintf("шина доступности %s недоступна: org.a11y.Bus не вернул адрес", s.label),
				s.hint)
		}
		addr = strings.TrimSpace(a)
	}
	ping := s.ping
	if ping == nil {
		ping = pingBus
	}
	if err := ping(addr); err != nil {
		return nil, a11yErrorf(codeA11yUnavailable,
			fmt.Sprintf("шина доступности %s не отвечает (%s): %v", s.label, addr, err),
			s.hint)
	}
	base := []string(nil)
	if s.baseEnv != nil {
		base = s.baseEnv()
	}
	return setEnv(base, "AT_SPI_BUS_ADDRESS="+addr), nil
}

func (s *semanticSession) capability() A11yCapability {
	if _, err := s.env(); err != nil {
		reason, hint := a11yDetails(err)
		return A11yCapability{Available: false, Reason: reason, Hint: hint}
	}
	return A11yCapability{Available: true}
}

func (s *semanticSession) call(timeout time.Duration, args ...string) (any, error) {
	env, err := s.env()
	if err != nil {
		return nil, err
	}
	out, runErr := s.execute(env, timeout, "agent-desktop", args...)
	return parseSemanticOutput(out, runErr, timeout, args, s.hint)
}

func semanticErrorFields(m map[string]any) (code, msg, suggestion string) {
	if e, ok := m["error"].(map[string]any); ok {
		code, _ = e["code"].(string)
		msg, _ = e["message"].(string)
		suggestion, _ = e["suggestion"].(string)
	}
	return
}

func semanticTimeoutError(cmd string, timeout time.Duration, hint string) *A11yError {
	return a11yErrorf(codeA11yTimeout,
		fmt.Sprintf("agent-desktop %s не ответил за %s: приложение не отдаёт AT-SPI-дерево или зависло", cmd, timeout),
		hint)
}

// parseSemanticOutput разбирает ответ agent-desktop и превращает TIMEOUT и
// недоступность AT-SPI в структурированные A11yError. Остальные ошибки CLI
// сохраняют прежний текст (agent-desktop ...: CODE: message).
func parseSemanticOutput(out []byte, runErr error, timeout time.Duration, args []string, hint string) (any, error) {
	cmd := strings.Join(args, " ")
	var v any
	jerr := json.Unmarshal(out, &v)
	if jerr == nil {
		if m, ok := v.(map[string]any); ok {
			if okv, _ := m["ok"].(bool); !okv {
				code, msg, suggestion := semanticErrorFields(m)
				switch code {
				case "TIMEOUT":
					return nil, a11yErrorf(codeA11yTimeout,
						fmt.Sprintf("agent-desktop %s: TIMEOUT: %s", cmd, msg), hint)
				case "APP_NOT_FOUND", "A11Y_UNAVAILABLE", "AT_SPI_UNAVAILABLE", "ACCESSIBILITY_UNAVAILABLE":
					return nil, a11yErrorf(codeA11yUnavailable,
						fmt.Sprintf("AT-SPI недоступен для приложения: agent-desktop %s: %s: %s", cmd, code, msg), hint)
				}
				if runErr != nil && errors.Is(runErr, errSemanticTimeout) {
					return nil, semanticTimeoutError(cmd, timeout, hint)
				}
				if code == "" {
					code = "ERROR"
				}
				if suggestion != "" {
					return nil, fmt.Errorf("agent-desktop %s: %s: %s (%s)", cmd, code, msg, suggestion)
				}
				return nil, fmt.Errorf("agent-desktop %s: %s: %s", cmd, code, msg)
			}
		}
		if runErr == nil {
			return v, nil
		}
	}
	if runErr != nil {
		if errors.Is(runErr, errSemanticTimeout) {
			return nil, semanticTimeoutError(cmd, timeout, hint)
		}
		return nil, runErr
	}
	return string(out), nil
}

func (s *semanticSession) resolveApp(query string) string {
	if query == "" {
		return ""
	}
	v, err := s.call(5*time.Second, "list-apps")
	if err != nil {
		return query
	}
	data, _ := unwrap(v).(map[string]any)
	apps, _ := data["apps"].([]any)
	names := make([]string, 0, len(apps))
	for _, it := range apps {
		if m, ok := it.(map[string]any); ok {
			if n, ok := m["name"].(string); ok {
				names = append(names, n)
			}
		}
	}
	for _, n := range names {
		if strings.EqualFold(n, query) {
			return n
		}
	}
	q := strings.ToLower(query)
	for _, n := range names {
		if strings.Contains(strings.ToLower(n), q) {
			return n
		}
	}
	return query
}

// isEmptyTree — признак того, что приложение не отдало AT-SPI-дерево
// (Flutter/Electron/FlClash часто не регистрируются на шине или отдают пустой
// снимок). Для агента это структурированная A11Y_UNAVAILABLE, а не пустой JSON.
func isEmptyTree(v any) bool {
	if v == nil {
		return true
	}
	m, ok := v.(map[string]any)
	if !ok {
		return false
	}
	if rc, has := m["ref_count"]; has {
		switch n := rc.(type) {
		case float64:
			if n == 0 {
				return true
			}
		case int:
			if n == 0 {
				return true
			}
		}
	}
	tree, has := m["tree"]
	if !has || tree == nil {
		return true
	}
	switch t := tree.(type) {
	case map[string]any:
		if len(t) == 0 {
			return true
		}
	case string:
		if strings.TrimSpace(t) == "" {
			return true
		}
	}
	return false
}

func (s *semanticSession) snapshot(app string) (any, error) {
	app = s.resolveApp(app)
	args := []string{"snapshot", "--compact"}
	if app != "" {
		args = append(args, "--app", app)
	}
	v, err := s.call(15*time.Second, args...)
	if err != nil {
		return nil, err
	}
	data := unwrap(v)
	if isEmptyTree(data) {
		name := app
		if name == "" {
			name = "focused window"
		}
		return nil, a11yErrorf(codeA11yUnavailable,
			fmt.Sprintf("AT-SPI вернул пустое дерево для %s: приложение не публикует интерфейс (Flutter/Electron/FlClash?)", name),
			s.hint)
	}
	return data, nil
}

func (s *semanticSession) find(app, role, name, text string) (any, error) {
	app = s.resolveApp(app)
	args := []string{"find"}
	if app != "" {
		args = append(args, "--app", app)
	}
	if role != "" {
		args = append(args, "--role", role)
	}
	if name != "" {
		args = append(args, "--name", name)
	}
	if text != "" {
		args = append(args, "--text", text)
	}
	v, err := s.call(15*time.Second, args...)
	if err != nil {
		return nil, err
	}
	return unwrap(v), nil
}

// apps — список приложений, зарегистрированных на AT-SPI-шине экрана.
func (s *semanticSession) apps() (any, error) {
	v, err := s.call(5*time.Second, "list-apps")
	if err != nil {
		return nil, err
	}
	return unwrap(v), nil
}

func (s *semanticSession) clickRef(ref string) error {
	_, err := s.call(15*time.Second, "click", ref)
	return err
}

func (s *semanticSession) setValue(ref, value string) error {
	_, err := s.call(15*time.Second, "set-value", ref, value)
	return err
}

// unwrap достаёт поле data из ответа agent-desktop ({"ok":true,"data":...}),
// при ошибке возвращает сам ответ как есть.
func unwrap(v any) any {
	m, ok := v.(map[string]any)
	if !ok {
		return v
	}
	if okv, _ := m["ok"].(bool); okv {
		if data, has := m["data"]; has {
			return data
		}
	}
	return v
}

func pingBus(addr string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "dbus-send", "--bus="+addr, "--print-reply",
		"--dest=org.freedesktop.DBus", "/", "org.freedesktop.DBus.Peer.Ping")
	out, err := cmd.CombinedOutput()
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return fmt.Errorf("dbus-send timeout: %w", ctx.Err())
		}
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// queryATSPIAddressErr спрашивает адрес шины доступности у лаунчера at-spi2-core.
func queryATSPIAddressErr(bus string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "dbus-send", "--bus="+bus, "--print-reply",
		"--dest=org.a11y.Bus", "/org/a11y/bus", "org.a11y.Bus.GetAddress")
	out, err := cmd.CombinedOutput()
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return "", fmt.Errorf("dbus-send timeout: %w", ctx.Err())
		}
		return "", fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	s := string(out)
	i, j := strings.IndexByte(s, '"'), strings.LastIndexByte(s, '"')
	if i < 0 || j <= i {
		return "", fmt.Errorf("неожиданный ответ: %s", strings.TrimSpace(s))
	}
	return strings.TrimSpace(s[i+1 : j]), nil
}
