package overlay

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func readState(t *testing.T, path string) State {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read state: %v", err)
	}
	var st State
	if err := json.Unmarshal(data, &st); err != nil {
		t.Fatalf("decode state: %v", err)
	}
	return st
}

func TestPublisherActiveThenAction(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sub", "overlay.json")
	p := NewPublisher(path)
	now := time.Unix(1000, 0)
	p.now = func() time.Time { return now }

	p.Active("DP-1")
	if p.Path() != path {
		t.Fatalf("Path() = %q, want %q", p.Path(), path)
	}
	st := readState(t, path)
	if st.Version != Version {
		t.Errorf("version = %d, want %d", st.Version, Version)
	}
	if st.Seq != 1 {
		t.Errorf("seq = %d, want 1", st.Seq)
	}
	if st.Monitor != "DP-1" {
		t.Errorf("monitor = %q, want DP-1", st.Monitor)
	}
	if want := now.UnixMilli() + DefaultTTL.Milliseconds(); st.ActiveUntilMS != want {
		t.Errorf("active_until_ms = %d, want %d", st.ActiveUntilMS, want)
	}
	if st.Actions == nil || len(st.Actions) != 0 {
		t.Errorf("actions = %#v, want empty non-nil slice", st.Actions)
	}

	now = now.Add(time.Second)
	p.Action("DP-1", "click", 100, 200)
	st = readState(t, path)
	if st.Seq != 2 {
		t.Errorf("seq = %d, want 2", st.Seq)
	}
	if want := now.UnixMilli() + DefaultTTL.Milliseconds(); st.ActiveUntilMS != want {
		t.Errorf("active_until_ms after action = %d, want %d", st.ActiveUntilMS, want)
	}
	if len(st.Actions) != 1 {
		t.Fatalf("actions = %d, want 1", len(st.Actions))
	}
	a := st.Actions[0]
	if a.ID != "1-2" {
		// pid is the test process PID; only check the sequence suffix and separator.
		if !strings.HasSuffix(a.ID, "-2") || !strings.Contains(a.ID, "-") {
			t.Errorf("action id = %q, want <pid>-2", a.ID)
		}
	}
	if a.Kind != "click" || a.Monitor != "DP-1" || a.X != 100 || a.Y != 200 {
		t.Errorf("action = %+v", a)
	}
	if a.AtMS != now.UnixMilli() {
		t.Errorf("at_ms = %d, want %d", a.AtMS, now.UnixMilli())
	}
	if a.DurationMS != int(HaloDuration.Milliseconds()) || a.DurationMS != 500 {
		t.Errorf("duration_ms = %d, want 500", a.DurationMS)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "overlay.json" {
		t.Errorf("dir entries = %v, want only overlay.json", entries)
	}
	if info, err := os.Stat(path); err == nil && info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %o, want 600", info.Mode().Perm())
	}
}

func TestPublisherActionWithoutMonitorIsSkipped(t *testing.T) {
	path := filepath.Join(t.TempDir(), "overlay.json")
	p := NewPublisher(path)
	p.Active("DP-1")
	p.Action("", "click", 1, 2)
	p.Action("   ", "click", 1, 2)
	st := readState(t, path)
	if st.Seq != 1 || len(st.Actions) != 0 {
		t.Fatalf("seq=%d actions=%d, want seq=1 actions=0", st.Seq, len(st.Actions))
	}
}

func TestPublisherPrunesOldActionsAndCapsLength(t *testing.T) {
	path := filepath.Join(t.TempDir(), "overlay.json")
	p := NewPublisher(path)
	now := time.Unix(2000, 0)
	p.now = func() time.Time { return now }

	for i := 0; i < 40; i++ {
		now = now.Add(50 * time.Millisecond)
		p.Action("DP-1", "click", i, i*2)
	}
	st := readState(t, path)
	if len(st.Actions) != maxActions {
		t.Fatalf("actions = %d, want %d (cap)", len(st.Actions), maxActions)
	}
	if st.Actions[0].X != 8 || st.Actions[len(st.Actions)-1].X != 39 {
		t.Errorf("retained first/last X = %d/%d, want 8/39", st.Actions[0].X, st.Actions[len(st.Actions)-1].X)
	}

	// Продвинуть время за retention: старые действия уходят, TTL плашки обновляется.
	now = now.Add(actionRetention*time.Second + time.Second)
	p.Action("DP-2", "drag", 7, 8)
	st = readState(t, path)
	if len(st.Actions) != 1 || st.Actions[0].Kind != "drag" || st.Actions[0].Monitor != "DP-2" {
		t.Fatalf("actions after retention = %+v, want single drag action", st.Actions)
	}
	if st.Monitor != "DP-2" || st.ActiveUntilMS != now.UnixMilli()+DefaultTTL.Milliseconds() {
		t.Errorf("state after retention = %+v", st)
	}
}

func TestNilPublisherAndDefaultPath(t *testing.T) {
	var nilPub *Publisher
	nilPub.Active("DP-1")
	nilPub.Action("DP-1", "click", 0, 0)
	if nilPub.Path() != "" {
		t.Errorf("nil publisher Path() = %q, want empty", nilPub.Path())
	}

	t.Setenv("CU_OVERLAY_STATE", "/tmp/custom-overlay.json")
	if got := DefaultPath(); got != "/tmp/custom-overlay.json" {
		t.Errorf("DefaultPath override = %q", got)
	}
	t.Setenv("CU_OVERLAY_STATE", "  /tmp/spaced.json  ")
	if got := DefaultPath(); got != "/tmp/spaced.json" {
		t.Errorf("DefaultPath trimmed = %q", got)
	}
	p := NewPublisher("")
	if p.Path() == "" {
		t.Fatal("NewPublisher(\"\") returned empty path")
	}

	// Без override путь оканчивается на computer-use/overlay.json.
	t.Setenv("CU_OVERLAY_STATE", "")
	if got := DefaultPath(); !strings.HasSuffix(got, filepath.Join("computer-use", "overlay.json")) {
		t.Errorf("DefaultPath suffix = %q", got)
	}
}

func TestDisabledEnv(t *testing.T) {
	cases := map[string]bool{
		"": false, "0": false, "false": false, "off": false, "no": false,
		"1": true, "true": true, "TRUE": true, " yes ": true, "on": true,
	}
	for val, want := range cases {
		t.Setenv("CU_OVERLAY_DISABLE", val)
		if got := Disabled(); got != want {
			t.Errorf("Disabled(%q) = %v, want %v", val, got, want)
		}
	}
}
