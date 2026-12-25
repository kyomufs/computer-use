// Package overlay публикует события активности computer-use для нативного
// Wayland-оверлея на экране пользователя (:0).
//
// Протокол — JSON-файл состояния: оверлей следит за ним через inotify, плашка
// видна до active_until_ms, а действия (халло) имеют собственные at_ms и
// duration_ms. Запись атомарная (tmp + rename), TTL ограничивает зависание
// плашки, если MCP-процесс умер.
package overlay

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// Version — версия формата state-файла.
	Version = 1
	// DefaultTTL — сколько плашка «агент управляет ПК» остаётся видимой после
	// последнего события без новых действий.
	DefaultTTL = 3 * time.Second
	// HaloDuration — длительность анимации клик-халло.
	HaloDuration = 500 * time.Millisecond
	// maxActions — сколько последних действий хранить в state-файле.
	maxActions = 32
	// actionRetention — сколько секунд действия остаются в файле для читателя.
	actionRetention = 5 * time.Second
)

// Action — точка действия для халло. X/Y — локальные логические координаты
// монитора Monitor (от левого верхнего угла его логического прямоугольника).
type Action struct {
	ID         string `json:"id"`
	Kind       string `json:"kind"`
	Monitor    string `json:"monitor"`
	X          int    `json:"x"`
	Y          int    `json:"y"`
	AtMS       int64  `json:"at_ms"`
	DurationMS int    `json:"duration_ms"`
}

// State — содержимое state-файла.
type State struct {
	Version       int      `json:"version"`
	Seq           int64    `json:"seq"`
	ActiveUntilMS int64    `json:"active_until_ms"`
	Monitor       string   `json:"monitor,omitempty"`
	Actions       []Action `json:"actions"`
}

// Publisher пишет state-файл. Безопасен для конкурентных вызовов.
type Publisher struct {
	path string
	pid  int
	now  func() time.Time

	mu    sync.Mutex
	seq   int64
	state State
}

// Disabled сообщает, отключена ли запись событий через CU_OVERLAY_DISABLE
// (1/true/yes; пустое и 0 — включено). Используется и тестами/e2e.
func Disabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("CU_OVERLAY_DISABLE"))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// DefaultPath возвращает путь state-файла. CU_OVERLAY_STATE переопределяет его
// (согласовано с C++ оверлеем); по умолчанию /run/user/<uid>/computer-use/overlay.json,
// с fallback в XDG_RUNTIME_DIR и /tmp, если /run/user/<uid> недоступен.
func DefaultPath() string {
	if p := strings.TrimSpace(os.Getenv("CU_OVERLAY_STATE")); p != "" {
		return p
	}
	uid := os.Getuid()
	runtimeDir := fmt.Sprintf("/run/user/%d", uid)
	if st, err := os.Stat(runtimeDir); err != nil || !st.IsDir() {
		if xdg := strings.TrimSpace(os.Getenv("XDG_RUNTIME_DIR")); xdg != "" {
			runtimeDir = xdg
		} else {
			runtimeDir = filepath.Join(os.TempDir(), "computer-use-"+strconv.Itoa(uid))
		}
	}
	return filepath.Join(runtimeDir, "computer-use", "overlay.json")
}

// NewPublisher создаёт писатель для path (пусто = DefaultPath).
func NewPublisher(path string) *Publisher {
	if strings.TrimSpace(path) == "" {
		path = DefaultPath()
	}
	return &Publisher{
		path:  path,
		pid:   os.Getpid(),
		now:   time.Now,
		state: State{Version: Version, Actions: []Action{}},
	}
}

// Path — путь state-файла (для тестов/диагностики).
func (p *Publisher) Path() string {
	if p == nil {
		return ""
	}
	return p.path
}

// Active продлевает видимость плашки на TTL и сообщает монитор для неё
// (пусто — оверлей выберет основной/первый выход).
func (p *Publisher) Active(monitor string) {
	if p == nil || p.path == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now().UnixMilli()
	p.state.Version = Version
	p.state.Seq++
	p.state.ActiveUntilMS = now + DefaultTTL.Milliseconds()
	p.state.Monitor = monitor
	p.pruneLocked(now)
	p.writeLocked()
}

// Action добавляет клик-халло на мониторе monitor в локальных координатах
// (x,y) и продлевает TTL плашки. Без имени монитора действие пропускается:
// его нельзя корректно разместить на выходе.
func (p *Publisher) Action(monitor, kind string, x, y int) {
	if p == nil || p.path == "" || strings.TrimSpace(monitor) == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now().UnixMilli()
	p.state.Version = Version
	p.state.Seq++
	p.state.ActiveUntilMS = now + DefaultTTL.Milliseconds()
	p.state.Monitor = monitor
	act := Action{
		ID:         fmt.Sprintf("%d-%d", p.pid, p.state.Seq),
		Kind:       kind,
		Monitor:    monitor,
		X:          x,
		Y:          y,
		AtMS:       now,
		DurationMS: int(HaloDuration.Milliseconds()),
	}
	p.pruneLocked(now)
	p.state.Actions = append(p.state.Actions, act)
	if len(p.state.Actions) > maxActions {
		p.state.Actions = append([]Action(nil), p.state.Actions[len(p.state.Actions)-maxActions:]...)
	}
	p.writeLocked()
}

func (p *Publisher) pruneLocked(nowMS int64) {
	keep := make([]Action, 0, len(p.state.Actions))
	cutoff := nowMS - actionRetention.Milliseconds()
	for _, a := range p.state.Actions {
		if a.AtMS >= cutoff {
			keep = append(keep, a)
		}
	}
	p.state.Actions = keep
}

func (p *Publisher) writeLocked() {
	if err := os.MkdirAll(filepath.Dir(p.path), 0o700); err != nil {
		return
	}
	data, err := json.Marshal(p.state)
	if err != nil {
		return
	}
	data = append(data, '\n')
	tmp := fmt.Sprintf("%s.tmp.%d.%d", p.path, p.pid, p.state.Seq)
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return
	}
	if err := os.Rename(tmp, p.path); err != nil {
		_ = os.Remove(tmp)
	}
}
