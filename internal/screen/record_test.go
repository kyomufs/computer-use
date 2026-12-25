package screen

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func envValue(env []string, key string) string {
	prefix := key + "="
	val := ""
	for _, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			val = strings.TrimPrefix(kv, prefix)
		}
	}
	return val
}

func fakeExe(t *testing.T, dir, name string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestAgentRecordPlan(t *testing.T) {
	dir := t.TempDir()
	ffmpeg := fakeExe(t, dir, "ffmpeg")
	xwd := fakeExe(t, dir, "xwd")
	date := fakeExe(t, dir, "date")
	t.Setenv("CU_FFMPEG", ffmpeg)
	t.Setenv("CU_XWD", xwd)
	t.Setenv("CU_DATE", date)
	a := NewAgent()
	out := filepath.Join(dir, "out.mp4")

	plan, err := a.RecordPlan(RecordOptions{OutputPath: out, FPS: 15, DurationSec: 10})
	if err != nil {
		t.Fatalf("RecordPlan: %v", err)
	}
	if len(plan.Argv) != 3 || plan.Argv[0] != "/bin/sh" || plan.Argv[1] != "-c" {
		t.Fatalf("argv = %q", plan.Argv)
	}
	script := plan.Argv[2]
	for _, want := range []string{
		`"$XWD" -root -silent`,
		`start=$("$DATE" +%s%N)`,
		`target=$((start + n * PERIOD_NS))`,
		`sleep "$(printf '%d.%09d' $((wait_ns / 1000000000)) $((wait_ns % 1000000000)))"`,
		`-f xwd_pipe -framerate "$FPS" -i - -an`,
		`-c:v libx264 -preset veryfast -crf 23 -pix_fmt yuv420p -movflags +faststart "$OUT"`,
		`set -- -t "$DURATION"`,
	} {
		if !strings.Contains(script, want) {
			t.Errorf("script missing %q:\n%s", want, script)
		}
	}
	if got := envValue(plan.Env, "XWD"); got != xwd {
		t.Errorf("XWD=%q, want %q", got, xwd)
	}
	if got := envValue(plan.Env, "DATE"); got != date {
		t.Errorf("DATE=%q, want %q", got, date)
	}
	if got := envValue(plan.Env, "FFMPEG"); got != ffmpeg {
		t.Errorf("FFMPEG=%q, want %q", got, ffmpeg)
	}
	if got := envValue(plan.Env, "OUT"); got != out {
		t.Errorf("OUT=%q, want %q", got, out)
	}
	if got := envValue(plan.Env, "FPS"); got != "15" {
		t.Errorf("FPS=%q", got)
	}
	if got := envValue(plan.Env, "DURATION"); got != "10" {
		t.Errorf("DURATION=%q", got)
	}
	if got := envValue(plan.Env, "FRAMES"); got != "165" {
		t.Errorf("FRAMES=%q, want 165", got)
	}
	if got := envValue(plan.Env, "FILTER"); got != "pad=ceil(iw/2)*2:ceil(ih/2)*2" {
		t.Errorf("FILTER=%q", got)
	}
	if got := envValue(plan.Env, "PERIOD_NS"); got != "66666666" {
		t.Errorf("PERIOD_NS=%q, want 66666666", got)
	}
	if got := envValue(plan.Env, "DISPLAY"); got != ":99" {
		t.Errorf("DISPLAY=%q, want :99", got)
	}

	// Region → crop-фильтр; duration=0 → 0 кадров (бесконечно до stop).
	plan, err = a.RecordPlan(RecordOptions{OutputPath: out, FPS: 10, Region: &Rect{X: 10, Y: 20, W: 800, H: 600}})
	if err != nil {
		t.Fatalf("RecordPlan region: %v", err)
	}
	if got, want := envValue(plan.Env, "FILTER"), "crop=800:600:10:20,pad=ceil(iw/2)*2:ceil(ih/2)*2"; got != want {
		t.Errorf("FILTER=%q, want %q", got, want)
	}
	if got := envValue(plan.Env, "FRAMES"); got != "0" {
		t.Errorf("FRAMES=%q, want 0", got)
	}
	if got := envValue(plan.Env, "PERIOD_NS"); got != "100000000" {
		t.Errorf("PERIOD_NS=%q, want 100000000", got)
	}

	// Ошибки валидации.
	for name, opts := range map[string]RecordOptions{
		"empty out":    {FPS: 10},
		"fps=0":        {OutputPath: out, FPS: 0},
		"fps=61":       {OutputPath: out, FPS: 61},
		"duration<0":   {OutputPath: out, FPS: 10, DurationSec: -1},
		"duration>600": {OutputPath: out, FPS: 10, DurationSec: 601},
		"zero region":  {OutputPath: out, FPS: 10, Region: &Rect{W: 0, H: 10}},
	} {
		if _, err := a.RecordPlan(opts); !errors.Is(err, ErrInvalidArgument) {
			t.Errorf("%s: got %v, want INVALID_ARGUMENT", name, err)
		}
	}
	// Неисполняемый/несуществующий xwd → RECORD_UNAVAILABLE.
	t.Setenv("CU_XWD", filepath.Join(dir, "missing-xwd"))
	if _, err := a.RecordPlan(RecordOptions{OutputPath: out, FPS: 10}); !errors.Is(err, ErrRecordUnavailable) {
		t.Errorf("missing xwd: got %v, want RECORD_UNAVAILABLE", err)
	}
}

func TestUserRecordPlan(t *testing.T) {
	dir := t.TempDir()
	wf := fakeExe(t, dir, "wf-recorder")
	timeoutBin := fakeExe(t, dir, "timeout")
	t.Setenv("CU_WF_RECORDER", wf)
	t.Setenv("CU_TIMEOUT", timeoutBin)
	u := NewUser()
	out := filepath.Join(dir, "out.mp4")

	plan, err := u.RecordPlan(RecordOptions{OutputPath: out, FPS: 30, Monitor: "eDP-1"})
	if err != nil {
		t.Fatalf("RecordPlan: %v", err)
	}
	want := []string{wf, "-f", out, "-r", "30", "-o", "eDP-1"}
	if strings.Join(plan.Argv, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("argv = %q, want %q", plan.Argv, want)
	}
	if envValue(plan.Env, "WAYLAND_DISPLAY") == "" || envValue(plan.Env, "XDG_RUNTIME_DIR") == "" {
		t.Errorf("user env incomplete: WAYLAND_DISPLAY=%q XDG_RUNTIME_DIR=%q", envValue(plan.Env, "WAYLAND_DISPLAY"), envValue(plan.Env, "XDG_RUNTIME_DIR"))
	}

	// Duration → timeout префикс; region + audio + monitor.
	plan, err = u.RecordPlan(RecordOptions{OutputPath: out, FPS: 15, DurationSec: 5, Monitor: "HDMI-A-1", Region: &Rect{X: 10, Y: 20, W: 800, H: 600}, Audio: true})
	if err != nil {
		t.Fatalf("RecordPlan full: %v", err)
	}
	want = []string{
		timeoutBin, "--signal=INT", "--kill-after=3s", "5s",
		wf, "-f", out, "-r", "15", "-o", "HDMI-A-1", "-g", "10,20 800x600", "--audio",
	}
	if strings.Join(plan.Argv, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("argv = %q, want %q", plan.Argv, want)
	}

	// Ошибки валидации и отсутствие wf-recorder.
	if _, err := u.RecordPlan(RecordOptions{OutputPath: out, FPS: 99}); !errors.Is(err, ErrInvalidArgument) {
		t.Errorf("fps=99: got %v", err)
	}
	t.Setenv("CU_WF_RECORDER", filepath.Join(dir, "missing-wf"))
	if _, err := u.RecordPlan(RecordOptions{OutputPath: out, FPS: 30}); !errors.Is(err, ErrRecordUnavailable) {
		t.Errorf("missing wf: got %v, want RECORD_UNAVAILABLE", err)
	}
}
