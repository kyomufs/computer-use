// Package record управляет фоновыми видеозаписями экранов computer-use.
//
// Менеджер хранит состояние в state.json, запускает переданный план команды
// в отдельной сессии (setsid), останавливает запись сигналом SIGINT группе
// процессов и финализирует статус по файлу. Индикатор REC публикуется в
// recording.json для нативного оверлея на :0.
package record

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/kyomufs/computer-use/internal/overlay"
)

const (
	// StateVersion — версия формата state.json.
	StateVersion = 1
	// MaxDurationSec — максимальная длительность записи (0 = до stop).
	MaxDurationSec = 600
	// KeepFinalized — сколько последних завершённых записей хранить в state.json.
	KeepFinalized = 20
)

var (
	// ErrFailed — запись не запустилась/завершилась без файла.
	ErrFailed = errors.New("RECORD_FAILED")
	// ErrNotFound — активная запись не найдена.
	ErrNotFound = errors.New("RECORD_NOT_FOUND")
	// ErrActive — на экране уже идёт запись.
	ErrActive = errors.New("RECORDING_ACTIVE")
	// ErrInvalidArgument — неверные аргументы менеджера.
	ErrInvalidArgument = errors.New("INVALID_ARGUMENT")
)

// Region — логический прямоугольник записи (глобальные координаты экрана).
type Region struct {
	X int `json:"x"`
	Y int `json:"y"`
	W int `json:"w"`
	H int `json:"h"`
}

// StartOptions — параметры запуска записи.
type StartOptions struct {
	Screen      string
	FPS         int
	DurationSec int
	Monitor     string
	Region      *Region
	Audio       bool
}

// Plan — готовый план запуска внешнего процесса записи.
type Plan struct {
	Argv []string
	Env  []string
}

// BuildFunc строит план под конкретный путь выходного MP4.
type BuildFunc func(outPath string) (Plan, error)

// Recording — запись в state.json и результат инструмента record.
type Recording struct {
	ID          string     `json:"recording_id"`
	Screen      string     `json:"screen"`
	Status      string     `json:"status"`
	Path        string     `json:"path"`
	LogPath     string     `json:"log"`
	PID         int        `json:"pid"`
	FPS         int        `json:"fps"`
	DurationSec int        `json:"duration_sec"`
	Monitor     string     `json:"monitor,omitempty"`
	Region      *Region    `json:"region,omitempty"`
	Audio       bool       `json:"audio,omitempty"`
	StartedAt   time.Time  `json:"started_at"`
	StoppedAt   *time.Time `json:"stopped_at,omitempty"`
	Error       string     `json:"error,omitempty"`
	SizeBytes   int64      `json:"size_bytes,omitempty"`
}

type stateFile struct {
	Version    int         `json:"version"`
	Recordings []Recording `json:"recordings"`
}

// Manager — хранилище и запуск записей. Нулевые Now/WaitTimeout/StartGrace
// заменяются значениями по умолчанию.
type Manager struct {
	Dir             string
	OverlayPath     string
	Now             func() time.Time
	WaitTimeout     time.Duration
	StartGrace      time.Duration
	WatchExecutable string

	watchers sync.WaitGroup
}

// DefaultDir возвращает каталог записей: CU_RECORDINGS_DIR,
// иначе ~/.local/state/computer-use/recordings.
func DefaultDir() string {
	if p := strings.TrimSpace(os.Getenv("CU_RECORDINGS_DIR")); p != "" {
		return p
	}
	state := strings.TrimSpace(os.Getenv("XDG_STATE_HOME"))
	if state == "" {
		home, _ := os.UserHomeDir()
		state = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(state, "computer-use", "recordings")
}

// NewManager создаёт менеджер для каталога dir (пусто = DefaultDir()).
func NewManager(dir string) *Manager {
	if strings.TrimSpace(dir) == "" {
		dir = DefaultDir()
	}
	watchExe := ""
	if exe, err := os.Executable(); err == nil && filepath.Base(exe) == "computer-used" {
		watchExe = exe
	}
	return &Manager{
		Dir:             dir,
		OverlayPath:     overlay.RecordingPath(),
		Now:             time.Now,
		WaitTimeout:     5 * time.Second,
		StartGrace:      350 * time.Millisecond,
		WatchExecutable: watchExe,
	}
}

func (m *Manager) dir() string {
	if strings.TrimSpace(m.Dir) == "" {
		return DefaultDir()
	}
	return m.Dir
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

func (m *Manager) waitTimeout() time.Duration {
	if m.WaitTimeout > 0 {
		return m.WaitTimeout
	}
	return 5 * time.Second
}

func (m *Manager) startGrace() time.Duration {
	if m.StartGrace > 0 {
		return m.StartGrace
	}
	return 350 * time.Millisecond
}

func (m *Manager) overlayPath() string {
	if strings.TrimSpace(m.OverlayPath) != "" {
		return m.OverlayPath
	}
	return overlay.RecordingPath()
}

func (m *Manager) statePath() string { return filepath.Join(m.dir(), "state.json") }
func (m *Manager) lockPath() string  { return filepath.Join(m.dir(), ".lock") }

func (m *Manager) ensureDir() error {
	if err := os.MkdirAll(m.dir(), 0o700); err != nil {
		return err
	}
	return os.Chmod(m.dir(), 0o700)
}

func (m *Manager) lock() (func(), error) {
	if err := m.ensureDir(); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(m.lockPath(), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		_ = f.Close()
		return nil, err
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}

func (m *Manager) loadLocked() (stateFile, error) {
	st := stateFile{Version: StateVersion}
	data, err := os.ReadFile(m.statePath())
	if err != nil {
		if os.IsNotExist(err) {
			return st, nil
		}
		return st, err
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return st, nil
	}
	if err := json.Unmarshal(data, &st); err != nil {
		return st, fmt.Errorf("%w: state.json: %v", ErrFailed, err)
	}
	if st.Version == 0 {
		st.Version = StateVersion
	}
	return st, nil
}

func (m *Manager) saveLocked(st *stateFile) error {
	st.Version = StateVersion
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp := fmt.Sprintf("%s.tmp.%d", m.statePath(), os.Getpid())
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, m.statePath()); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func (m *Manager) syncIndicatorLocked(st *stateFile) {
	var active *Recording
	for i := range st.Recordings {
		r := &st.Recordings[i]
		if r.Status != "recording" {
			continue
		}
		if active == nil || (r.Screen == "user" && active.Screen != "user") {
			active = r
		}
	}
	ind := overlay.RecordingIndicator{Version: overlay.RecordingVersion}
	if active != nil {
		ind.Active = true
		ind.ID = active.ID
		ind.Screen = active.Screen
		ind.StartedAtMS = active.StartedAt.UnixMilli()
		ind.Path = active.Path
	}
	_ = overlay.WriteRecording(m.overlayPath(), ind)
}

// processAlive сообщает, жив ли процесс pid. Зомби считается мёртвым.
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		// /proc может быть недоступен (не Linux) — fallback на kill(pid, 0).
		if os.IsNotExist(err) {
			return false
		}
		err = syscall.Kill(pid, 0)
		return err == nil || errors.Is(err, syscall.EPERM)
	}
	s := string(data)
	i := strings.LastIndexByte(s, ')')
	if i < 0 || i+2 >= len(s) {
		return false
	}
	state := s[i+2]
	return state != 'Z' && state != 'X'
}

// groupAlive сообщает, остался ли хоть один процесс в группе pgid=pid.
func groupAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(-pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func waitGone(pid int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if !groupAlive(pid) {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func randomID() string {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%08x", time.Now().UnixNano()&0xffffffff)
	}
	return hex.EncodeToString(b[:])
}

func logTail(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	s := strings.TrimSpace(string(data))
	if s == "" {
		return ""
	}
	// Оставляем хвост последних строк и схлопываем переводы строк.
	lines := strings.Split(s, "\n")
	if len(lines) > 6 {
		lines = lines[len(lines)-6:]
	}
	s = strings.Join(lines, " | ")
	if len(s) > 600 {
		s = s[len(s)-600:]
	}
	return s
}

func (m *Manager) finalizeRecLocked(r *Recording, now time.Time) {
	r.StoppedAt = &now
	_ = os.Chmod(r.Path, 0o600)
	if st, err := os.Stat(r.Path); err == nil && st.Size() > 0 {
		r.Status = "completed"
		r.SizeBytes = st.Size()
		r.Error = ""
		return
	}
	r.Status = "failed"
	r.SizeBytes = 0
	msg := "RECORD_FAILED: файл записи пуст или не создан"
	if tail := logTail(r.LogPath); tail != "" {
		msg += ": " + tail
	}
	r.Error = msg
}

// refreshLocked финализирует записи, чьи процессы уже завершились, и чистит
// старую историю. Возвращает true, если state изменился.
func (m *Manager) refreshLocked(st *stateFile, now time.Time) bool {
	changed := false
	for i := range st.Recordings {
		r := &st.Recordings[i]
		if r.Status == "recording" && !processAlive(r.PID) {
			m.finalizeRecLocked(r, now)
			changed = true
		}
	}
	// Оставляем все активные и последние KeepFinalized завершённых.
	finalized := make([]int, 0, len(st.Recordings))
	for i, r := range st.Recordings {
		if r.Status != "recording" {
			finalized = append(finalized, i)
		}
	}
	if len(finalized) > KeepFinalized {
		drop := make(map[int]bool, len(finalized)-KeepFinalized)
		for _, i := range finalized[:len(finalized)-KeepFinalized] {
			drop[i] = true
		}
		kept := make([]Recording, 0, len(st.Recordings)-len(drop))
		for i, r := range st.Recordings {
			if !drop[i] {
				kept = append(kept, r)
			}
		}
		st.Recordings = kept
		changed = true
	}
	return changed
}

// Start запускает фоновую запись. На одном экране допускается только одна
// активная запись.
func (m *Manager) Start(opts StartOptions, build BuildFunc) (Recording, error) {
	if build == nil {
		return Recording{}, fmt.Errorf("%w: не задан построитель плана записи", ErrFailed)
	}
	if strings.TrimSpace(opts.Screen) == "" {
		return Recording{}, fmt.Errorf("%w: screen обязателен", ErrInvalidArgument)
	}
	unlock, err := m.lock()
	if err != nil {
		return Recording{}, fmt.Errorf("%w: %v", ErrFailed, err)
	}
	defer unlock()

	now := m.now()
	st, err := m.loadLocked()
	if err != nil {
		return Recording{}, err
	}
	m.refreshLocked(&st, now)
	for _, r := range st.Recordings {
		if r.Status == "recording" && r.Screen == opts.Screen {
			return Recording{}, fmt.Errorf("%w: запись на экране %q уже идёт (recording_id=%s, path=%s)", ErrActive, opts.Screen, r.ID, r.Path)
		}
	}

	id := "rec-" + randomID()
	base := fmt.Sprintf("%s-%s-%s", now.Format("20060102-150405"), opts.Screen, id)
	outPath := filepath.Join(m.dir(), base+".mp4")
	logPath := filepath.Join(m.dir(), base+".log")
	plan, err := build(outPath)
	if err != nil {
		return Recording{}, err
	}
	if len(plan.Argv) == 0 || strings.TrimSpace(plan.Argv[0]) == "" {
		return Recording{}, fmt.Errorf("%w: пустая команда записи", ErrFailed)
	}
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return Recording{}, fmt.Errorf("%w: лог: %v", ErrFailed, err)
	}
	cmd := exec.Command(plan.Argv[0], plan.Argv[1:]...)
	if len(plan.Env) > 0 {
		cmd.Env = plan.Env
	} else {
		cmd.Env = os.Environ()
	}
	cmd.Stdin = nil
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		_ = os.Remove(logPath)
		return Recording{}, fmt.Errorf("%w: запуск %q: %v", ErrFailed, plan.Argv[0], err)
	}
	_ = logFile.Close()
	pid := cmd.Process.Pid
	// Горутина reap'ит дочерний процесс и сама финализирует запись/плашку REC:
	// без этого после авто-стопа (duration_sec) или падения рекордера
	// recording.json оставался active=true до следующего вызова record.
	m.watchers.Add(1)
	go func() {
		defer m.watchers.Done()
		_ = cmd.Wait()
		m.finalizeExited()
	}()

	// Даём процессу шанс сразу упасть (нет дисплея, неверный output и т.п.).
	deadline := time.Now().Add(m.startGrace())
	died := false
	for time.Now().Before(deadline) {
		if !processAlive(pid) {
			died = true
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if died {
		_ = os.Remove(outPath)
		tail := logTail(logPath)
		_ = os.Remove(logPath)
		if tail != "" {
			return Recording{}, fmt.Errorf("%w: процесс записи завершился сразу после запуска: %s", ErrFailed, tail)
		}
		return Recording{}, fmt.Errorf("%w: процесс записи завершился сразу после запуска", ErrFailed)
	}
	_ = os.Chmod(outPath, 0o600)

	var region *Region
	if opts.Region != nil {
		r := *opts.Region
		region = &r
	}
	rec := Recording{
		ID:          id,
		Screen:      opts.Screen,
		Status:      "recording",
		Path:        outPath,
		LogPath:     logPath,
		PID:         pid,
		FPS:         opts.FPS,
		DurationSec: opts.DurationSec,
		Monitor:     opts.Monitor,
		Region:      region,
		Audio:       opts.Audio,
		StartedAt:   now,
	}
	st.Recordings = append(st.Recordings, rec)
	if err := m.saveLocked(&st); err != nil {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		return Recording{}, fmt.Errorf("%w: state: %v", ErrFailed, err)
	}
	m.syncIndicatorLocked(&st)
	m.startDetachedWatcher(pid)
	return rec, nil
}

// finalizeExited финализирует завершившиеся процессы и переписывает
// recording.json, чтобы плашка REC исчезла сразу после выхода рекордера.
func (m *Manager) finalizeExited() {
	unlock, err := m.lock()
	if err != nil {
		return
	}
	defer unlock()
	now := m.now()
	st, err := m.loadLocked()
	if err != nil {
		return
	}
	if m.refreshLocked(&st, now) {
		_ = m.saveLocked(&st)
	}
	m.syncIndicatorLocked(&st)
}

// WaitWatchers ждёт завершения горутин, следящих за процессами записи.
// Нужен тестам, чтобы временный каталог не удалялся под работающим watcher.
func (m *Manager) WaitWatchers() { m.watchers.Wait() }

// startDetachedWatcher запускает короткоживущий helper, который переживает
// одноразовый CLI-процесс `computer-used call record start` и обновляет
// state.json/recording.json, когда фоновый рекордер завершился сам.
func (m *Manager) startDetachedWatcher(pid int) {
	if pid <= 0 || strings.TrimSpace(m.WatchExecutable) == "" {
		return
	}
	cmd := exec.Command(m.WatchExecutable, "__record-watch", strconv.Itoa(pid), m.dir(), m.overlayPath())
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return
	}
	go func() { _ = cmd.Wait() }()
}

// WatchDaemon — скрытый режим CLI: ждёт выхода процесса записи pid и
// финализирует её состояние и индикатор REC.
func WatchDaemon(pid int, dir, overlayPath string) {
	if pid <= 0 {
		return
	}
	m := NewManager(dir)
	m.OverlayPath = overlayPath
	m.WatchExecutable = ""
	for processAlive(pid) {
		time.Sleep(150 * time.Millisecond)
	}
	m.finalizeExited()
}

// Stop останавливает активную запись по recording_id либо по screen
// (если активна ровно одна). Без recording_id и screen останавливает
// единственную активную запись.
func (m *Manager) Stop(recordingID, screen string) (Recording, error) {
	recordingID = strings.TrimSpace(recordingID)
	screen = strings.TrimSpace(screen)
	unlock, err := m.lock()
	if err != nil {
		return Recording{}, fmt.Errorf("%w: %v", ErrFailed, err)
	}
	defer unlock()

	now := m.now()
	st, err := m.loadLocked()
	if err != nil {
		return Recording{}, err
	}
	changed := m.refreshLocked(&st, now)

	idx := -1
	activeCount := 0
	for i := range st.Recordings {
		r := &st.Recordings[i]
		if r.Status != "recording" {
			continue
		}
		activeCount++
		if recordingID != "" {
			if r.ID == recordingID {
				idx = i
			}
			continue
		}
		if screen != "" && r.Screen != screen {
			continue
		}
		if idx == -1 {
			idx = i
		}
	}
	if idx == -1 {
		if changed {
			_ = m.saveLocked(&st)
			m.syncIndicatorLocked(&st)
		}
		if recordingID != "" {
			return Recording{}, fmt.Errorf("%w: активная запись %q не найдена", ErrNotFound, recordingID)
		}
		return Recording{}, fmt.Errorf("%w: активной записи нет", ErrNotFound)
	}
	if recordingID == "" && screen == "" && activeCount > 1 {
		ids := make([]string, 0, activeCount)
		for _, r := range st.Recordings {
			if r.Status == "recording" {
				ids = append(ids, r.ID+" ("+r.Screen+")")
			}
		}
		return Recording{}, fmt.Errorf("%w: активно несколько записей — укажи recording_id или screen (%s)", ErrInvalidArgument, strings.Join(ids, ", "))
	}

	rec := &st.Recordings[idx]
	pid := rec.PID
	_ = syscall.Kill(-pid, syscall.SIGINT)
	if !waitGone(pid, m.waitTimeout()) {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		waitGone(pid, time.Second)
	}
	stopTime := m.now()
	m.finalizeRecLocked(rec, stopTime)
	if err := m.saveLocked(&st); err != nil {
		return *rec, fmt.Errorf("%w: state: %v", ErrFailed, err)
	}
	m.syncIndicatorLocked(&st)
	return *rec, nil
}

// List возвращает активные и последние завершённые записи (активные первыми,
// внутри — от новых к старым), попутно финализируя завершившиеся процессы.
func (m *Manager) List() ([]Recording, error) {
	unlock, err := m.lock()
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrFailed, err)
	}
	defer unlock()

	now := m.now()
	st, err := m.loadLocked()
	if err != nil {
		return nil, err
	}
	if m.refreshLocked(&st, now) {
		_ = m.saveLocked(&st)
	}
	m.syncIndicatorLocked(&st)

	out := make([]Recording, len(st.Recordings))
	copy(out, st.Recordings)
	sort.SliceStable(out, func(i, j int) bool {
		ai := out[i].Status == "recording"
		aj := out[j].Status == "recording"
		if ai != aj {
			return ai
		}
		return out[i].StartedAt.After(out[j].StartedAt)
	})
	return out, nil
}
