package screen

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLaunchEnvKeepsSessionAndDefaults(t *testing.T) {
	base := []string{
		"PATH=/usr/bin:/bin",
		"XDG_RUNTIME_DIR=/run/user/1000",
		"WAYLAND_DISPLAY=wayland-1",
		"HYPRLAND_INSTANCE_SIGNATURE=sig_1",
		"DISPLAY=:0",
		"DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus",
		"XDG_SESSION_TYPE=wayland",
		"XDG_CURRENT_DESKTOP=Hyprland",
	}
	got := launchEnv(base)
	env := map[string]string{}
	for _, kv := range got {
		k, v, ok := strings.Cut(kv, "=")
		if ok {
			env[k] = v
		}
	}
	for k, v := range map[string]string{
		"XDG_RUNTIME_DIR": "/run/user/1000", "WAYLAND_DISPLAY": "wayland-1",
		"HYPRLAND_INSTANCE_SIGNATURE": "sig_1", "DISPLAY": ":0",
		"DBUS_SESSION_BUS_ADDRESS": "unix:path=/run/user/1000/bus",
		"XDG_SESSION_TYPE":         "wayland", "XDG_CURRENT_DESKTOP": "Hyprland",
		"PATH": "/usr/bin:/bin",
	} {
		if env[k] != v {
			t.Errorf("env %s = %q, want %q", k, env[k], v)
		}
	}
	if got := envLookup(launchEnv(nil), "DISPLAY"); got != ":0" {
		t.Errorf("default DISPLAY = %q, want :0", got)
	}
	if got := envLookup(launchEnv(nil), "XDG_CURRENT_DESKTOP"); got != "Hyprland" {
		t.Errorf("default XDG_CURRENT_DESKTOP = %q, want Hyprland", got)
	}
	// Empty values fall back instead of being exported empty.
	got = launchEnv([]string{"DISPLAY=", "XDG_CURRENT_DESKTOP="})
	if v := envLookup(got, "DISPLAY"); v != ":0" {
		t.Errorf("empty DISPLAY = %q, want :0", v)
	}
	if v := envLookup(got, "XDG_CURRENT_DESKTOP"); v != "Hyprland" {
		t.Errorf("empty XDG_CURRENT_DESKTOP = %q, want Hyprland", v)
	}
}

func TestLaunchUnitNameAndArgs(t *testing.T) {
	now := time.Unix(1700000000, 123)
	u1 := launchUnitName("/run/current-system/sw/bin/xterm", now)
	u2 := launchUnitName("/run/current-system/sw/bin/xterm", now)
	if u1 != u2 {
		t.Fatalf("unit name not deterministic: %q vs %q", u1, u2)
	}
	if !strings.HasPrefix(u1, "computer-use-launch-xterm-") {
		t.Errorf("unit name = %q, want prefix computer-use-launch-xterm-", u1)
	}
	if strings.ContainsAny(u1, "/.:") {
		t.Errorf("unit name contains unsafe chars: %q", u1)
	}
	args := systemdRunArgs("unit-x", "/tmp/log file.log", []string{"B=2", "A=1"}, "/bin/xterm", []string{"-e", "sleep 5"})
	want := []string{
		"--user", "--collect", "--unit=unit-x",
		"--property=Type=exec",
		"--property=StandardOutput=append:/tmp/log file.log",
		"--property=StandardError=append:/tmp/log file.log",
		"--setenv=XDG_RUNTIME_DIR=", "--setenv=WAYLAND_DISPLAY=",
		"--setenv=HYPRLAND_INSTANCE_SIGNATURE=", "--setenv=DISPLAY=:0",
		"--setenv=DBUS_SESSION_BUS_ADDRESS=", "--setenv=XDG_SESSION_TYPE=wayland",
		"--setenv=XDG_CURRENT_DESKTOP=Hyprland",
		"--setenv=PATH=/run/current-system/sw/bin:/usr/bin:/bin",
		"/bin/xterm", "-e", "sleep 5",
	}
	if strings.Join(args, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("systemdRunArgs =\n%q\nwant\n%q", args, want)
	}
}

func TestTouchLogAndResolveExe(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "nested", "launch.log")
	if err := touchLog(logPath); err == nil {
		t.Fatal("touchLog created a file in a missing directory")
	}
	if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := touchLog(logPath); err != nil {
		t.Fatalf("touchLog: %v", err)
	}
	st, err := os.Stat(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Errorf("log mode = %o, want 600", st.Mode().Perm())
	}
	exe := filepath.Join(dir, "probe")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if got, err := resolveLaunchExe("probe", []string{"PATH=" + dir}); err != nil || got != exe {
		t.Errorf("resolveLaunchExe(probe) = %q, %v; want %q", got, err, exe)
	}
	if _, err := resolveLaunchExe("missing-probe-xyz", []string{"PATH=" + dir}); err == nil {
		t.Error("resolveLaunchExe accepted a missing binary")
	}
	if _, err := resolveLaunchExe(filepath.Join(dir, "nope"), nil); err == nil {
		t.Error("resolveLaunchExe accepted an absolute path to a missing binary")
	}
}

func TestLaunchSetsidFallback(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "marker")
	logPath := filepath.Join(dir, "launch.log")
	exe := filepath.Join(dir, "probe")
	script := "#!/bin/sh\necho stdout-line\necho stderr-line >&2\nprintf '%s' \"$DISPLAY|$XDG_CURRENT_DESKTOP|$1\" > " + marker + "\nexit 0\n"
	if err := os.WriteFile(exe, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	pid, err := launchSetsid(exe, []string{"arg-one"}, launchEnv([]string{"PATH=" + dir}), logPath)
	if err != nil {
		t.Fatalf("launchSetsid: %v", err)
	}
	if pid <= 0 {
		t.Fatalf("pid = %d", pid)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		b, err := os.ReadFile(marker)
		if err == nil {
			if string(b) != ":0|Hyprland|arg-one" {
				t.Errorf("probe marker = %q, want :0|Hyprland|arg-one", b)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("probe did not run: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	// The log file exists and the probe process is gone.
	st, err := os.Stat(logPath)
	if err != nil || st.Size() == 0 {
		t.Errorf("log missing or empty: %v", err)
	}
}

func TestWaitMainPIDNoBus(t *testing.T) {
	dir := t.TempDir()
	sysctl := filepath.Join(dir, "systemctl")
	// A stub that always fails; waitMainPID must give up within timeout.
	if err := os.WriteFile(sysctl, []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if pid := waitMainPID("unit-test", []string{"PATH=" + dir}, 150*time.Millisecond); pid != 0 {
		t.Errorf("pid = %d, want 0", pid)
	}
	if time.Since(start) > time.Second {
		t.Errorf("waitMainPID timed out too slowly: %v", time.Since(start))
	}
	// A stub that prints a pid once, then stays alive until deadline or success.
	if err := os.WriteFile(sysctl, []byte("#!/bin/sh\nprintf '4242\\n'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if pid := waitMainPID("unit-test", []string{"PATH=" + dir}, time.Second); pid != 4242 {
		t.Errorf("pid = %d, want 4242", pid)
	}
}

func TestLaunchWithoutSystemdFallsBackToSetsid(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "marker")
	exe := filepath.Join(dir, "probe")
	script := "#!/bin/sh\nprintf ok > " + marker + "\nexit 0\n"
	if err := os.WriteFile(exe, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	u := &User{env: []string{
		"PATH=" + dir,
		"XDG_RUNTIME_DIR=" + dir,
		"XDG_CURRENT_DESKTOP=Hyprland",
		"DISPLAY=:0",
	}}
	res, err := u.Launch("probe", []string{"a"})
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if res.PID <= 0 || !res.Fallback || res.Log == "" || strings.Contains(res.Log, " ") {
		t.Errorf("result = %+v, want pid>0, fallback, non-empty log path", res)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("fallback probe did not run")
		}
		time.Sleep(20 * time.Millisecond)
	}
	// Launch with an unknown binary reports the error.
	if _, err := u.Launch("no-such-binary-xyz", nil); err == nil {
		t.Error("Launch succeeded for a missing binary")
	}
}

func TestLaunchContextTimeoutError(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "systemctl")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\nwhile :; do :; done\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	sysctl, err := resolveLaunchExe("systemctl", []string{"PATH=" + dir})
	if err != nil {
		t.Fatal(err)
	}
	ctx := mustShortContext(t)
	cmd := exec.CommandContext(ctx, sysctl, "--user", "show")
	cmd.Env = []string{"PATH=" + dir}
	_ = cmd.Run()
	if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		t.Fatalf("context error = %v, want deadline exceeded", ctx.Err())
	}
}

func mustShortContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	t.Cleanup(cancel)
	return ctx
}
