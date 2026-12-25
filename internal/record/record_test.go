package record

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kyomufs/computer-use/internal/overlay"
)

func newTestManager(t *testing.T) *Manager {
	t.Helper()
	m := NewManager(filepath.Join(t.TempDir(), "recordings"))
	m.OverlayPath = filepath.Join(t.TempDir(), "overlay", "recording.json")
	m.WaitTimeout = 1500 * time.Millisecond
	m.StartGrace = 100 * time.Millisecond
	t.Cleanup(m.WaitWatchers)
	return m
}

func shellBuild(script string) BuildFunc {
	return func(out string) (Plan, error) {
		// out подставляется позиционным параметром, без проблем с экранированием.
		return Plan{Argv: []string{"/bin/sh", "-c", script, "sh", out}, Env: os.Environ()}, nil
	}
}

func TestStartStopAndIndicator(t *testing.T) {
	m := newTestManager(t)
	rec, err := m.Start(StartOptions{Screen: "user", FPS: 30}, shellBuild(`printf frame > "$1"; sleep 30`))
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if rec.ID == "" || rec.Status != "recording" || rec.PID <= 0 {
		t.Fatalf("bad recording: %+v", rec)
	}
	if !strings.HasPrefix(rec.ID, "rec-") {
		t.Errorf("recording_id = %q", rec.ID)
	}
	if fi, err := os.Stat(rec.Path); err != nil {
		t.Fatalf("output: %v", err)
	} else if fi.Mode().Perm() != 0o600 {
		t.Errorf("output mode = %o, want 600", fi.Mode().Perm())
	}
	ind, err := overlay.ReadRecording(m.OverlayPath)
	if err != nil {
		t.Fatalf("ReadRecording: %v", err)
	}
	if !ind.Active || ind.ID != rec.ID || ind.Screen != "user" || ind.Path != rec.Path || ind.StartedAtMS != rec.StartedAt.UnixMilli() {
		t.Fatalf("bad indicator: %+v", ind)
	}

	// Вторая запись на тот же экран запрещена.
	if _, err := m.Start(StartOptions{Screen: "user", FPS: 30}, shellBuild(`sleep 30`)); !errors.Is(err, ErrActive) {
		t.Fatalf("second Start: got %v, want RECORDING_ACTIVE", err)
	}

	list, err := m.List()
	if err != nil || len(list) != 1 || list[0].Status != "recording" || list[0].ID != rec.ID {
		t.Fatalf("List active: %+v, err=%v", list, err)
	}

	stopped, err := m.Stop("", "user")
	if err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if stopped.Status != "completed" || stopped.SizeBytes != int64(len("frame")) || stopped.StoppedAt == nil {
		t.Fatalf("bad stopped recording: %+v", stopped)
	}
	if stopped.Error != "" {
		t.Errorf("unexpected error: %q", stopped.Error)
	}
	if groupAlive(rec.PID) {
		t.Errorf("process group %d still alive after Stop", rec.PID)
	}
	ind, err = overlay.ReadRecording(m.OverlayPath)
	if err != nil {
		t.Fatalf("ReadRecording: %v", err)
	}
	if ind.Active {
		t.Fatalf("indicator still active after Stop: %+v", ind)
	}
	list, err = m.List()
	if err != nil || len(list) != 1 || list[0].Status != "completed" {
		t.Fatalf("List completed: %+v, err=%v", list, err)
	}
	if _, err := m.Stop("", "user"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second Stop: got %v, want RECORD_NOT_FOUND", err)
	}
}

func TestStartImmediateFailure(t *testing.T) {
	m := newTestManager(t)
	if _, err := m.Start(StartOptions{Screen: "agent", FPS: 10}, shellBuild(`echo boom >&2; exit 7`)); !errors.Is(err, ErrFailed) {
		t.Fatalf("Start failed script: got %v, want RECORD_FAILED", err)
	} else if !strings.Contains(err.Error(), "boom") {
		t.Errorf("error lacks log tail: %v", err)
	}
	entries, _ := os.ReadDir(m.Dir)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".mp4") || strings.HasSuffix(e.Name(), ".log") {
			t.Errorf("leftover file after failed start: %s", e.Name())
		}
	}
	if _, err := m.Start(StartOptions{Screen: "agent", FPS: 10}, func(string) (Plan, error) {
		return Plan{Argv: []string{"/nonexistent/recorder"}}, nil
	}); !errors.Is(err, ErrFailed) {
		t.Fatalf("missing binary: got %v, want RECORD_FAILED", err)
	}
	if _, err := m.Start(StartOptions{Screen: "agent", FPS: 10}, func(string) (Plan, error) {
		return Plan{}, errors.New("build failed")
	}); err == nil || !strings.Contains(err.Error(), "build failed") {
		t.Fatalf("build error: got %v", err)
	}
	if _, err := m.Start(StartOptions{}, shellBuild(`sleep 1`)); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("empty screen: got %v", err)
	}
	if _, err := m.Start(StartOptions{Screen: "agent"}, nil); !errors.Is(err, ErrFailed) {
		t.Fatalf("nil build: got %v", err)
	}
	list, err := m.List()
	if err != nil || len(list) != 0 {
		t.Fatalf("List after failures: %+v, err=%v", list, err)
	}
}

func TestAutoFinalizeCompleted(t *testing.T) {
	m := newTestManager(t)
	rec, err := m.Start(StartOptions{Screen: "agent", FPS: 10}, shellBuild(`printf frame > "$1"; sleep 0.25`))
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		list, err := m.List()
		if err != nil {
			t.Fatalf("List: %v", err)
		}
		if len(list) == 1 && list[0].Status == "completed" {
			if list[0].ID != rec.ID || list[0].SizeBytes != 5 || list[0].StoppedAt == nil {
				t.Fatalf("auto-finalized: %+v", list[0])
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("recording not auto-finalized in time: %+v", list)
		}
		time.Sleep(30 * time.Millisecond)
	}
	ind, err := overlay.ReadRecording(m.OverlayPath)
	if err != nil || ind.Active {
		t.Fatalf("indicator after auto-finalize: %+v, err=%v", ind, err)
	}
}

// Плашка REC должна исчезать сама после выхода процесса записи, даже если
// никто не вызывает status/List/Stop (например, CLI-процесс уже завершился).
func TestAutoFinalizeIndicatorWithoutManagerCall(t *testing.T) {
	m := newTestManager(t)
	rec, err := m.Start(StartOptions{Screen: "agent", FPS: 10}, shellBuild(`printf frame > "$1"; sleep 0.25`))
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		ind, err := overlay.ReadRecording(m.OverlayPath)
		if err != nil {
			t.Fatalf("ReadRecording: %v", err)
		}
		if !ind.Active {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("REC indicator did not clear after recorder exited: %+v", ind)
		}
		time.Sleep(30 * time.Millisecond)
	}
	list, err := m.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(list) != 1 || list[0].ID != rec.ID || list[0].Status != "completed" {
		t.Fatalf("recording not finalized: %+v", list)
	}
}

func TestStopEscalatesToSIGKILL(t *testing.T) {
	m := newTestManager(t)
	m.WaitTimeout = 250 * time.Millisecond
	rec, err := m.Start(StartOptions{Screen: "agent", FPS: 10}, shellBuild(`trap '' INT; printf frame > "$1"; while :; do :; done`))
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	start := time.Now()
	stopped, err := m.Stop(rec.ID, "")
	if err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if time.Since(start) < 200*time.Millisecond {
		t.Logf("Stop returned after %v (SIGINT handled?)", time.Since(start))
	}
	if stopped.Status != "completed" || stopped.SizeBytes != 5 {
		t.Fatalf("stopped: %+v", stopped)
	}
	if groupAlive(rec.PID) {
		t.Fatalf("process group %d still alive after SIGKILL", rec.PID)
	}
}

func TestMultipleActiveAndUserIndicator(t *testing.T) {
	m := newTestManager(t)
	agent, err := m.Start(StartOptions{Screen: "agent", FPS: 10}, shellBuild(`printf a > "$1"; sleep 30`))
	if err != nil {
		t.Fatalf("Start agent: %v", err)
	}
	user, err := m.Start(StartOptions{Screen: "user", FPS: 30}, shellBuild(`printf u > "$1"; sleep 30`))
	if err != nil {
		t.Fatalf("Start user: %v", err)
	}
	// Индикатор в оверлее предпочитает user, когда активны обе записи.
	if ind, err := overlay.ReadRecording(m.OverlayPath); err != nil || !ind.Active || ind.ID != user.ID || ind.Screen != "user" {
		t.Fatalf("indicator = %+v, err=%v, want user %s", ind, err, user.ID)
	}
	if _, err := m.Stop("", ""); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("Stop without selector: got %v, want INVALID_ARGUMENT", err)
	}
	// По recording_id можно остановить agent, оставив user.
	if rec, err := m.Stop(agent.ID, ""); err != nil || rec.ID != agent.ID || rec.Status != "completed" {
		t.Fatalf("Stop agent by id: %+v, err=%v", rec, err)
	}
	if ind, err := overlay.ReadRecording(m.OverlayPath); err != nil || !ind.Active || ind.ID != user.ID {
		t.Fatalf("indicator after agent stop = %+v, err=%v", ind, err)
	}
	// Без селектора останавливается единственная оставшаяся запись.
	if rec, err := m.Stop("", ""); err != nil || rec.ID != user.ID || rec.Status != "completed" {
		t.Fatalf("Stop last: %+v, err=%v", rec, err)
	}
	if ind, err := overlay.ReadRecording(m.OverlayPath); err != nil || ind.Active {
		t.Fatalf("indicator after last stop = %+v, err=%v", ind, err)
	}
}

func TestStateSurvivesManagerRestartAndPrune(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "recordings")
	m := NewManager(dir)
	m.OverlayPath = filepath.Join(t.TempDir(), "recording.json")
	m.StartGrace = 80 * time.Millisecond
	rec, err := m.Start(StartOptions{Screen: "agent", FPS: 10}, shellBuild(`printf frame > "$1"; sleep 30`))
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	// Новый Manager читает тот же state.json и может остановить запись.
	m2 := NewManager(dir)
	m2.OverlayPath = m.OverlayPath
	m2.WaitTimeout = time.Second
	list, err := m2.List()
	if err != nil || len(list) != 1 || list[0].ID != rec.ID || list[0].Status != "recording" {
		t.Fatalf("List from new manager: %+v, err=%v", list, err)
	}
	if stopped, err := m2.Stop(rec.ID, ""); err != nil || stopped.Status != "completed" || stopped.SizeBytes != 5 {
		t.Fatalf("Stop from new manager: %+v, err=%v", stopped, err)
	}

	// История: 25 завершённых → остаётся KeepFinalized (20) последних.
	st, err := m2.loadLocked()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < KeepFinalized+5; i++ {
		st.Recordings = append(st.Recordings, Recording{
			ID: fmt.Sprintf("old-%02d", i), Screen: "agent", Status: "completed",
			Path:      filepath.Join(dir, fmt.Sprintf("old-%02d.mp4", i)),
			StartedAt: base.Add(time.Duration(i) * time.Second),
		})
	}
	if err := m2.saveLocked(&st); err != nil {
		t.Fatalf("save: %v", err)
	}
	// Старый рекордер лежит в состоянии как completed, но проверим именно prune
	// на свежем состоянии: вызываем List на state без активных.
	raw, _ := os.ReadFile(m2.statePath())
	var check stateFile
	if err := json.Unmarshal(raw, &check); err != nil {
		t.Fatalf("state json: %v", err)
	}
	if len(check.Recordings) != KeepFinalized+6 {
		t.Fatalf("prepared %d entries, want %d", len(check.Recordings), KeepFinalized+6)
	}
	list, err = m2.List()
	if err != nil {
		t.Fatalf("List prune: %v", err)
	}
	if len(list) != KeepFinalized {
		t.Fatalf("after prune len=%d, want %d", len(list), KeepFinalized)
	}
	ids := map[string]bool{}
	for _, r := range list {
		ids[r.ID] = true
	}
	for _, gone := range []string{"old-00", "old-04"} {
		if ids[gone] {
			t.Errorf("old recording %q not pruned", gone)
		}
	}
	if !ids["old-05"] || !ids["old-24"] {
		t.Errorf("kept set wrong: old-05=%v old-24=%v", ids["old-05"], ids["old-24"])
	}
}
