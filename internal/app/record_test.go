package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kyomufs/computer-use/internal/audit"
	"github.com/kyomufs/computer-use/internal/overlay"
	"github.com/kyomufs/computer-use/internal/policy"
	"github.com/kyomufs/computer-use/internal/record"
	"github.com/kyomufs/computer-use/internal/screen"
)

func recordDisplays() []screen.Display {
	return []screen.Display{
		{Name: "eDP-1", Rect: screen.Rect{X: 0, Y: 0, W: 1920, H: 1080}, X: 0, Y: 0, Width: 1920, Height: 1080, Primary: true, Focused: true},
		{Name: "HDMI-A-1", Rect: screen.Rect{X: 1920, Y: 0, W: 1920, H: 1080}, X: 1920, Y: 0, Width: 1920, Height: 1080},
	}
}

func newRecordTestApp(t *testing.T) (*App, *fakeBackend) {
	t.Helper()
	dir := t.TempDir()
	log, err := audit.Open(filepath.Join(dir, "audit.jsonl"))
	if err != nil {
		t.Fatalf("audit.Open: %v", err)
	}
	fake := &fakeBackend{displays: recordDisplays()}
	fake.recordPlanFunc = func(opts screen.RecordOptions) (screen.RecordPlan, error) {
		return screen.RecordPlan{
			Argv: []string{"/bin/sh", "-c", `printf frame > "$1"; sleep 20`, "sh", opts.OutputPath},
			Env:  os.Environ(),
		}, nil
	}
	a := &App{
		User:   fake,
		Agent:  fake,
		Audit:  log,
		Pol:    policy.Policy{User: policy.Confirm, Agent: policy.Full, Leases: policy.NewLeaseManager()},
		Record: record.NewManager(filepath.Join(dir, "recordings")),
	}
	a.Record.OverlayPath = filepath.Join(dir, "overlay", "recording.json")
	a.Record.StartGrace = 100 * time.Millisecond
	a.Record.WaitTimeout = 1500 * time.Millisecond
	t.Cleanup(func() {
		list, _ := a.Record.List()
		for _, r := range list {
			if r.Status == "recording" {
				_, _ = a.Record.Stop(r.ID, "")
			}
		}
	})
	return a, fake
}

func TestRecordStartStopAgentAndUser(t *testing.T) {
	a, fake := newRecordTestApp(t)

	// agent: полный доступ, confirm не нужен; FPS по умолчанию 10.
	res, err := a.RunTool("record", map[string]any{"action": "start", "screen": "agent"})
	if err != nil {
		t.Fatalf("start agent: %v", err)
	}
	agentRec, ok := res.Data.(record.Recording)
	if !ok {
		t.Fatalf("Data type %T, want record.Recording", res.Data)
	}
	if agentRec.Status != "recording" || agentRec.Screen != "agent" || agentRec.FPS != 10 || agentRec.Monitor != "" || agentRec.Audio {
		t.Fatalf("bad agent rec: %+v", agentRec)
	}
	if len(fake.recordOpts) != 1 || fake.recordOpts[0].OutputPath != agentRec.Path || fake.recordOpts[0].FPS != 10 || fake.recordOpts[0].Monitor != "" {
		t.Fatalf("agent RecordPlan opts: %+v", fake.recordOpts)
	}
	if _, err := os.Stat(agentRec.Path); err != nil {
		t.Fatalf("agent output: %v", err)
	}
	tail := a.Audit.Tail(1)
	if len(tail) != 1 || tail[0].Tool != "record" || tail[0].Screen != "agent" || !tail[0].OK || tail[0].RecordingID != agentRec.ID || tail[0].Path != agentRec.Path {
		t.Fatalf("agent audit: %+v", tail)
	}

	// user без confirm → CONFIRM_REQUIRED, запись не стартует.
	if _, err := a.RunTool("record", map[string]any{"action": "start", "screen": "user"}); !errors.Is(err, policy.ErrConfirm) {
		t.Fatalf("start user without confirm: got %v, want CONFIRM_REQUIRED", err)
	}
	tail = a.Audit.Tail(1)
	if len(tail) != 1 || tail[0].Tool != "record" || tail[0].Screen != "user" || tail[0].OK || tail[0].RecordingID != "" || !strings.Contains(tail[0].Error, "CONFIRM_REQUIRED") {
		t.Fatalf("denied user audit: %+v", tail)
	}
	if len(fake.recordOpts) != 1 {
		t.Fatalf("denied start called RecordPlan")
	}
	// user с confirm → старт, monitor по умолчанию — сфокусированный eDP-1, FPS 30.
	res, err = a.RunTool("record", map[string]any{"action": "start", "screen": "user", "confirm": true})
	if err != nil {
		t.Fatalf("start user: %v", err)
	}
	userRec := res.Data.(record.Recording)
	if userRec.Status != "recording" || userRec.Screen != "user" || userRec.FPS != 30 || userRec.Monitor != "eDP-1" {
		t.Fatalf("bad user rec: %+v", userRec)
	}
	if len(fake.recordOpts) != 2 || fake.recordOpts[1].Monitor != "eDP-1" || fake.recordOpts[1].FPS != 30 || fake.recordOpts[1].OutputPath != userRec.Path {
		t.Fatalf("user RecordPlan opts: %+v", fake.recordOpts)
	}
	ind, err := overlay.ReadRecording(a.Record.OverlayPath)
	if err != nil || !ind.Active || ind.ID != userRec.ID || ind.Screen != "user" {
		t.Fatalf("indicator with both active: %+v, err=%v", ind, err)
	}

	// Остановка по recording_id (agent) и по screen (user), без confirm.
	res, err = a.RunTool("record", map[string]any{"action": "stop", "recording_id": agentRec.ID})
	if err != nil {
		t.Fatalf("stop agent: %v", err)
	}
	stoppedAgent := res.Data.(record.Recording)
	if stoppedAgent.Status != "completed" || stoppedAgent.SizeBytes != 5 || stoppedAgent.ID != agentRec.ID {
		t.Fatalf("stopped agent: %+v", stoppedAgent)
	}
	last := a.Audit.Tail(1)[0]
	if last.Tool != "record" || !last.OK || last.RecordingID != agentRec.ID || last.Path != agentRec.Path {
		t.Fatalf("stop audit: %+v", last)
	}
	res, err = a.RunTool("record", map[string]any{"action": "stop", "screen": "user"})
	if err != nil {
		t.Fatalf("stop user: %v", err)
	}
	if stoppedUser := res.Data.(record.Recording); stoppedUser.Status != "completed" || stoppedUser.ID != userRec.ID || stoppedUser.SizeBytes != 5 {
		t.Fatalf("stopped user: %+v", stoppedUser)
	}
	ind, err = overlay.ReadRecording(a.Record.OverlayPath)
	if err != nil || ind.Active {
		t.Fatalf("indicator after stops: %+v, err=%v", ind, err)
	}

	// status — read-действие: работает в read-режиме, показывает 2 completed.
	a.Pol.User, a.Pol.Agent = policy.Read, policy.Read
	res, err = a.RunTool("record", map[string]any{"action": "status"})
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	payload, ok := res.Data.(map[string]any)
	if !ok {
		t.Fatalf("status Data type %T", res.Data)
	}
	if payload["active"] != 0 {
		t.Fatalf("status active=%v", payload["active"])
	}
	if list, _ := payload["recordings"].([]record.Recording); len(list) != 2 {
		t.Fatalf("status recordings=%v", payload["recordings"])
	}
}

func TestRecordPolicyAndErrors(t *testing.T) {
	a, fake := newRecordTestApp(t)

	// read-режим: start запрещён на обоих экранах даже с confirm.
	a.Pol.Agent = policy.Read
	if _, err := a.RunTool("record", map[string]any{"action": "start", "screen": "agent"}); !errors.Is(err, policy.ErrDenied) {
		t.Fatalf("agent read start: got %v, want POLICY_DENIED", err)
	}
	a.Pol.User = policy.Read
	if _, err := a.RunTool("record", map[string]any{"action": "start", "screen": "user", "confirm": true}); !errors.Is(err, policy.ErrDenied) {
		t.Fatalf("user read start: got %v, want POLICY_DENIED", err)
	}
	last := a.Audit.Tail(1)[0]
	if last.Tool != "record" || last.Screen != "user" || last.OK || !strings.Contains(last.Error, "POLICY_DENIED") {
		t.Fatalf("read-mode audit: %+v", last)
	}
	if _, err := a.RunTool("record", map[string]any{"action": "status"}); err != nil {
		t.Fatalf("status in read mode: %v", err)
	}
	if len(fake.recordOpts) != 0 {
		t.Fatalf("denied starts called RecordPlan: %+v", fake.recordOpts)
	}

	// Сброс в full и проверка INVALID_ARGUMENT (без запуска процессов).
	a.Pol.User, a.Pol.Agent = policy.Full, policy.Full
	bad := []map[string]any{
		{},
		{"action": "pause", "screen": "agent"},
		{"action": "start"},
		{"action": "start", "screen": "desktop"},
		{"action": "start", "screen": "agent", "fps": float64(0)},
		{"action": "start", "screen": "agent", "fps": float64(61)},
		{"action": "start", "screen": "agent", "fps": float64(10.5)},
		{"action": "start", "screen": "agent", "fps": "10"},
		{"action": "start", "screen": "agent", "duration_sec": float64(-1)},
		{"action": "start", "screen": "agent", "duration_sec": float64(601)},
		{"action": "start", "screen": "agent", "duration_sec": float64(1.5)},
		{"action": "start", "screen": "agent", "audio": true},
		{"action": "start", "screen": "agent", "monitor": "eDP-1"},
		{"action": "start", "screen": "agent", "region": "0,0 10x10"},
		{"action": "start", "screen": "agent", "region": map[string]any{"x": float64(0), "y": float64(0), "w": float64(10)}},
		{"action": "start", "screen": "agent", "region": map[string]any{"x": float64(0), "y": float64(0), "w": float64(0), "h": float64(10)}},
		{"action": "start", "screen": "agent", "region": map[string]any{"x": float64(-1), "y": float64(0), "w": float64(10), "h": float64(10)}},
		{"action": "start", "screen": "agent", "region": map[string]any{"x": float64(0.5), "y": float64(0), "w": float64(10), "h": float64(10)}},
		{"action": "start", "screen": "agent", "region": map[string]any{"x": float64(1900), "y": float64(0), "w": float64(100), "h": float64(10)}},
		{"action": "start", "screen": "user", "monitor": "eDP-1", "region": map[string]any{"x": float64(0), "y": float64(0), "w": float64(100), "h": float64(100)}},
		{"action": "start", "screen": "user", "monitor": "NOPE-1"},
		{"action": "start", "screen": "user", "monitor": "HDMI-A-1", "region": map[string]any{"x": float64(0), "y": float64(0), "w": float64(1921), "h": float64(100)}},
		{"action": "stop", "screen": "desktop"},
		{"action": "stop", "screen": "agent"}, // активной записи нет → RECORD_NOT_FOUND
	}
	for i, args := range bad {
		if _, err := a.RunTool("record", args); err == nil {
			t.Errorf("case %d (%v): want error", i, args)
		}
	}
	if len(fake.recordOpts) != 0 {
		t.Fatalf("bad cases called RecordPlan: %+v", fake.recordOpts)
	}
	// build вернул RECORD_UNAVAILABLE (нет xwd/wf-recorder) — ошибка и аудит.
	fake.recordPlanFunc = func(opts screen.RecordOptions) (screen.RecordPlan, error) {
		return screen.RecordPlan{}, screen.ErrRecordUnavailable
	}
	if _, err := a.RunTool("record", map[string]any{"action": "start", "screen": "agent"}); !errors.Is(err, screen.ErrRecordUnavailable) {
		t.Fatalf("unavailable: got %v", err)
	}
	last = a.Audit.Tail(1)[0]
	if last.Tool != "record" || last.OK || last.RecordingID != "" || !strings.Contains(last.Error, "RECORD_UNAVAILABLE") {
		t.Fatalf("unavailable audit: %+v", last)
	}
}

func TestRecordGeometryAndOverrides(t *testing.T) {
	a, fake := newRecordTestApp(t)
	a.Pol.User, a.Pol.Agent = policy.Full, policy.Full

	// user: явный monitor + audio + duration + fps (region с monitor несовместим).
	res, err := a.RunTool("record", map[string]any{
		"action":       "start",
		"screen":       "user",
		"monitor":      "HDMI-A-1",
		"fps":          float64(15),
		"duration_sec": float64(5),
		"audio":        true,
	})
	if err != nil {
		t.Fatalf("start user monitor geometry: %v", err)
	}
	rec := res.Data.(record.Recording)
	if rec.Monitor != "HDMI-A-1" || rec.FPS != 15 || rec.DurationSec != 5 || !rec.Audio || rec.Region != nil {
		t.Fatalf("user rec geometry: %+v", rec)
	}
	opts := fake.recordOpts[len(fake.recordOpts)-1]
	if opts.Monitor != "HDMI-A-1" || opts.FPS != 15 || opts.DurationSec != 5 || !opts.Audio || opts.Region != nil {
		t.Fatalf("user RecordPlan geometry: %+v", opts)
	}
	if _, err := a.RunTool("record", map[string]any{"action": "stop", "screen": "user"}); err != nil {
		t.Fatalf("stop user: %v", err)
	}
	// fakeBackend выполняет sleep 20, остановка должна уложиться в WaitTimeout.

	// user: region без monitor → относительно монитора по умолчанию (focused eDP-1).
	res, err = a.RunTool("record", map[string]any{
		"action": "start", "screen": "user",
		"region": map[string]any{"x": float64(10), "y": float64(20), "w": float64(800), "h": float64(600)},
	})
	if err != nil {
		t.Fatalf("start user region: %v", err)
	}
	rec = res.Data.(record.Recording)
	opts = fake.recordOpts[len(fake.recordOpts)-1]
	if rec.Monitor != "eDP-1" || rec.Region == nil || *rec.Region != (record.Region{X: 10, Y: 20, W: 800, H: 600}) ||
		opts.Monitor != "eDP-1" || opts.Region == nil || *opts.Region != (screen.Rect{X: 10, Y: 20, W: 800, H: 600}) {
		t.Fatalf("user region geometry: rec=%+v opts=%+v", rec, opts)
	}
	if _, err := a.RunTool("record", map[string]any{"action": "stop", "screen": "user"}); err != nil {
		t.Fatalf("stop user region: %v", err)
	}

	// user: monitor по умолчанию при смене фокуса.
	fake.displays[0].Focused, fake.displays[1].Focused = false, true
	if _, err := a.RunTool("record", map[string]any{"action": "start", "screen": "user"}); err != nil {
		t.Fatalf("start user focus HDMI: %v", err)
	}
	if got := fake.recordOpts[len(fake.recordOpts)-1].Monitor; got != "HDMI-A-1" {
		t.Fatalf("default monitor = %q, want HDMI-A-1", got)
	}
	if _, err := a.RunTool("record", map[string]any{"action": "stop", "screen": "user"}); err != nil {
		t.Fatalf("stop user focus HDMI: %v", err)
	}

	// agent: region в координатах :99.
	res, err = a.RunTool("record", map[string]any{
		"action": "start", "screen": "agent",
		"region": map[string]any{"x": float64(100), "y": float64(100), "w": float64(640), "h": float64(480)},
		"fps":    float64(20),
		"audio":  false,
	})
	if err != nil {
		t.Fatalf("start agent region: %v", err)
	}
	agentRec := res.Data.(record.Recording)
	opts = fake.recordOpts[len(fake.recordOpts)-1]
	if agentRec.Monitor != "" || opts.Monitor != "" || opts.Region == nil || *opts.Region != (screen.Rect{X: 100, Y: 100, W: 640, H: 480}) || opts.FPS != 20 {
		t.Fatalf("agent region opts: %+v rec=%+v", opts, agentRec)
	}
	// Вторая запись на тот же экран → RECORDING_ACTIVE.
	if _, err := a.RunTool("record", map[string]any{"action": "start", "screen": "agent"}); !errors.Is(err, record.ErrActive) {
		t.Fatalf("second agent start: got %v, want RECORDING_ACTIVE", err)
	}
	if _, err := a.RunTool("record", map[string]any{"action": "stop", "screen": "agent"}); err != nil {
		t.Fatalf("stop agent region: %v", err)
	}

	// agent: регион за пределами :99.
	if _, err := a.RunTool("record", map[string]any{
		"action": "start", "screen": "agent",
		"region": map[string]any{"x": float64(1800), "y": float64(0), "w": float64(200), "h": float64(100)},
	}); !errors.Is(err, screen.ErrInvalidArgument) {
		t.Fatalf("agent region outside: got %v", err)
	}
	// Displays() ошибка на user для start без monitor/region.
	fake.displaysErr = errors.New("no compositor")
	if _, err := a.RunTool("record", map[string]any{"action": "start", "screen": "user"}); err == nil {
		t.Fatalf("user start without displays: want error")
	}
	tail := a.Audit.Tail(1)[0]
	if tail.Tool != "record" || tail.OK || tail.RecordingID != "" {
		t.Fatalf("geometry failure audit: %+v", tail)
	}
}

func TestRecordToolRegistry(t *testing.T) {
	a := &App{}
	var tool *Tool
	for _, tl := range a.Tools() {
		if tl.Name == "record" {
			t := tl
			tool = &t
		}
	}
	if tool == nil {
		t.Fatalf("record tool missing")
	}
	if !tool.Write {
		t.Errorf("record.Write = false, want true")
	}
	props, _ := tool.Schema["properties"].(map[string]any)
	action, _ := props["action"].(map[string]any)
	if action == nil || action["type"] != "string" {
		t.Errorf("action schema: %v", action)
	}
	req, _ := tool.Schema["required"].([]string)
	if len(req) != 1 || req[0] != "action" {
		t.Errorf("required = %v, want [action]", req)
	}
}
