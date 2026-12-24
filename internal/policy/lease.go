package policy

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// SessionWindow — окно-сессия: lease действует на любые окна экрана.
	SessionWindow = "*"
	// DefaultLeaseTTL — TTL lease по умолчанию.
	DefaultLeaseTTL = 60 * time.Second
	// MinLeaseTTL — минимальный TTL lease.
	MinLeaseTTL = time.Second
	// MaxLeaseTTL — потолок TTL lease.
	MaxLeaseTTL = 15 * time.Minute
)

// ErrInvalid — неверные аргументы lease (код INVALID_ARGUMENT).
var ErrInvalid = errors.New("INVALID_ARGUMENT")

var leaseActions = []string{"focus", "click", "drag", "scroll", "type", "key", "click_ref", "set_value", "launch"}

var leaseActionSet = func() map[string]bool {
	m := make(map[string]bool, len(leaseActions))
	for _, a := range leaseActions {
		m[a] = true
	}
	return m
}()

// ValidLeaseActions возвращает канонические действия, разрешаемые в lease.
func ValidLeaseActions() []string {
	out := make([]string, len(leaseActions))
	copy(out, leaseActions)
	return out
}

// NormalizeAction приводит действие к каноническому имени.
func NormalizeAction(action string) (string, bool) {
	a := strings.ToLower(strings.TrimSpace(action))
	if a == "focus_window" {
		a = "focus"
	}
	if !leaseActionSet[a] {
		return "", false
	}
	return a, true
}

// Lease — выданное разрешение на ограниченный набор действий.
type Lease struct {
	ID         string   `json:"lease_id"`
	Screen     string   `json:"screen"`
	WindowID   string   `json:"window_id"`
	Actions    []string `json:"actions"`
	TTLSeconds int      `json:"ttl_sec"`
	ExpiresAt  string   `json:"expires_at"`

	expiresAt time.Time
}

// LeaseManager хранит активные lease в памяти процесса.
type LeaseManager struct {
	mu     sync.Mutex
	leases map[string]*Lease
	now    func() time.Time
	seq    atomic.Uint64
}

// NewLeaseManager создаёт пустой менеджер lease.
func NewLeaseManager() *LeaseManager {
	return &LeaseManager{leases: map[string]*Lease{}, now: time.Now}
}

func (m *LeaseManager) timeNow() time.Time {
	if m != nil && m.now != nil {
		return m.now()
	}
	return time.Now()
}

func cloneLease(l *Lease) Lease {
	out := *l
	out.Actions = append([]string(nil), l.Actions...)
	return out
}

func (m *LeaseManager) newID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err == nil {
		return "lease-" + hex.EncodeToString(b[:])
	}
	return fmt.Sprintf("lease-%x-%x", m.timeNow().UnixNano(), m.seq.Add(1))
}

// Grant создаёт lease. ttl==0 означает DefaultLeaseTTL; допустимый диапазон —
// MinLeaseTTL..MaxLeaseTTL. Действия нормализуются и дедуплицируются.
func (m *LeaseManager) Grant(screen, windowID string, actions []string, ttl time.Duration) (Lease, error) {
	if m == nil {
		return Lease{}, fmt.Errorf("%w: менеджер lease не инициализирован", ErrInvalid)
	}
	screen = strings.ToLower(strings.TrimSpace(screen))
	if screen != "user" && screen != "agent" {
		return Lease{}, fmt.Errorf("%w: screen: ожидается \"agent\" или \"user\", получено %q", ErrInvalid, screen)
	}
	windowID = strings.TrimSpace(windowID)
	if windowID == "" {
		return Lease{}, fmt.Errorf("%w: window_id обязателен (id окна или \"*\")", ErrInvalid)
	}
	if ttl == 0 {
		ttl = DefaultLeaseTTL
	}
	if ttl < MinLeaseTTL || ttl > MaxLeaseTTL {
		return Lease{}, fmt.Errorf("%w: ttl_sec должен быть от %d до %d", ErrInvalid, int(MinLeaseTTL/time.Second), int(MaxLeaseTTL/time.Second))
	}
	if len(actions) == 0 {
		return Lease{}, fmt.Errorf("%w: actions обязателен и не должен быть пустым", ErrInvalid)
	}
	norm := make([]string, 0, len(actions))
	seen := make(map[string]bool, len(actions))
	for _, raw := range actions {
		a, ok := NormalizeAction(raw)
		if !ok {
			return Lease{}, fmt.Errorf("%w: неизвестное действие %q (допустимо: %s)", ErrInvalid, raw, strings.Join(leaseActions, ", "))
		}
		if !seen[a] {
			seen[a] = true
			norm = append(norm, a)
		}
	}
	now := m.timeNow()
	exp := now.Add(ttl)
	l := &Lease{
		ID:         m.newID(),
		Screen:     screen,
		WindowID:   windowID,
		Actions:    norm,
		TTLSeconds: int(ttl / time.Second),
		ExpiresAt:  exp.UTC().Format(time.RFC3339Nano),
		expiresAt:  exp,
	}
	m.mu.Lock()
	if m.leases == nil {
		m.leases = map[string]*Lease{}
	}
	for id, active := range m.leases {
		if !now.Before(active.expiresAt) {
			delete(m.leases, id)
		}
	}
	m.leases[l.ID] = l
	m.mu.Unlock()
	return cloneLease(l), nil
}

// Revoke удаляет активный lease. Для неизвестного/истёкшего lease возвращает false.
func (m *LeaseManager) Revoke(id string) bool {
	if m == nil {
		return false
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.leases[id]
	if !ok {
		return false
	}
	delete(m.leases, id)
	return m.timeNow().Before(l.expiresAt)
}

// active возвращает копию действующего lease или false для неизвестного,
// отозванного и истёкшего.
func (m *LeaseManager) active(id string) (Lease, bool) {
	if m == nil {
		return Lease{}, false
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return Lease{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.leases[id]
	if !ok {
		return Lease{}, false
	}
	if !m.timeNow().Before(l.expiresAt) {
		delete(m.leases, id)
		return Lease{}, false
	}
	return cloneLease(l), true
}

// LeaseUse — параметры проверки lease для конкретного write-вызова.
type LeaseUse struct {
	LeaseID  string
	WindowID string
	Action   string
}

func (l Lease) allowsWindow(windowID string) bool {
	if l.WindowID == SessionWindow {
		return true
	}
	w := strings.TrimSpace(windowID)
	return w != "" && strings.EqualFold(strings.TrimSpace(l.WindowID), w)
}

func (l Lease) allowsAction(action string) bool {
	want, ok := NormalizeAction(action)
	if !ok {
		return false
	}
	for _, a := range l.Actions {
		if a == want {
			return true
		}
	}
	return false
}
