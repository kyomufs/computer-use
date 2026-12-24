package screen

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// LaunchResult — результат запуска программы на экране: pid, unit (для
// systemd-run) и путь к логу. Fallback=true означает, что systemd-run был
// недоступен и процесс запущен через setsid.
type LaunchResult struct {
	PID      int    `json:"pid"`
	Unit     string `json:"unit,omitempty"`
	Log      string `json:"log"`
	Fallback bool   `json:"fallback,omitempty"`
}

// launchEnvKeys — переменные сессии :0, которые получает запущенная программа.
var launchEnvKeys = []string{
	"XDG_RUNTIME_DIR",
	"WAYLAND_DISPLAY",
	"HYPRLAND_INSTANCE_SIGNATURE",
	"DISPLAY",
	"DBUS_SESSION_BUS_ADDRESS",
	"XDG_SESSION_TYPE",
	"XDG_CURRENT_DESKTOP",
	"PATH",
}

func envLookup(env []string, key string) string {
	prefix := key + "="
	for i := len(env) - 1; i >= 0; i-- {
		if strings.HasPrefix(env[i], prefix) {
			return env[i][len(prefix):]
		}
	}
	return ""
}

// launchEnv отдаёт отсортированный по launchEnvKeys срез KEY=VALUE с
// безопасными значениями по умолчанию для обязательных переменных сессии.
func launchEnv(base []string) []string {
	out := make([]string, 0, len(launchEnvKeys))
	for _, k := range launchEnvKeys {
		v := envLookup(base, k)
		switch k {
		case "DISPLAY":
			if v == "" {
				v = ":0"
			}
		case "XDG_SESSION_TYPE":
			if v == "" {
				v = "wayland"
			}
		case "XDG_CURRENT_DESKTOP":
			if v == "" {
				v = "Hyprland"
			}
		case "PATH":
			if v == "" {
				v = "/run/current-system/sw/bin:/usr/bin:/bin"
			}
		}
		out = append(out, k+"="+v)
	}
	return out
}

func isExecutableFile(path string) error {
	st, err := os.Stat(path)
	if err != nil {
		return err
	}
	if st.IsDir() {
		return fmt.Errorf("%s — каталог", path)
	}
	if st.Mode()&0o111 == 0 {
		return fmt.Errorf("%s не исполняемый", path)
	}
	return nil
}

// resolveLaunchExe ищет исполняемый файл в PATH из окружения запуска.
func resolveLaunchExe(name string, env []string) (string, error) {
	if strings.TrimSpace(name) == "" {
		return "", fmt.Errorf("launch: пустая команда")
	}
	if strings.ContainsRune(name, os.PathSeparator) {
		if err := isExecutableFile(name); err != nil {
			return "", fmt.Errorf("launch: %q: %w", name, err)
		}
		return name, nil
	}
	for _, dir := range filepath.SplitList(envLookup(env, "PATH")) {
		if dir == "" {
			dir = "."
		}
		cand := filepath.Join(dir, name)
		if err := isExecutableFile(cand); err == nil {
			return cand, nil
		}
	}
	return "", fmt.Errorf("launch: %q не найден в PATH сессии", name)
}

func sanitizeUnitPart(exe string) string {
	base := filepath.Base(exe)
	var b strings.Builder
	for _, r := range base {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-_")
	if out == "" {
		out = "app"
	}
	if len(out) > 24 {
		out = out[:24]
	}
	return strings.ToLower(out)
}

// launchUnitName — уникальное имя transient-юнита computer-use-launch-<...>.
func launchUnitName(exe string, now time.Time) string {
	return fmt.Sprintf("computer-use-launch-%s-%d-%d", sanitizeUnitPart(exe), os.Getpid(), now.UnixNano())
}

// systemdRunArgs собирает argv для `systemd-run --user`: без shell, команда и
// аргументы идут отдельными элементами; вывод дописывается в лог.
func systemdRunArgs(unit, logPath string, env []string, exe string, args []string) []string {
	out := []string{
		"--user",
		"--collect",
		"--unit=" + unit,
		"--property=Type=exec",
		"--property=StandardOutput=append:" + logPath,
		"--property=StandardError=append:" + logPath,
	}
	for _, kv := range launchEnv(env) {
		out = append(out, "--setenv="+kv)
	}
	out = append(out, exe)
	out = append(out, args...)
	return out
}

func touchLog(path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	return f.Close()
}

func waitMainPID(unit string, env []string, timeout time.Duration) int {
	sysctl, err := resolveLaunchExe("systemctl", env)
	if err != nil {
		return 0
	}
	deadline := time.Now().Add(timeout)
	for {
		cmd := exec.Command(sysctl, "--user", "show", "-p", "MainPID", "--value", unit+".service")
		cmd.Env = env
		out, err := cmd.Output()
		if err == nil {
			if pid, _ := strconv.Atoi(strings.TrimSpace(string(out))); pid > 0 {
				return pid
			}
		}
		if time.Now().After(deadline) {
			return 0
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func stopUnit(unit string, env []string) {
	sysctl, err := resolveLaunchExe("systemctl", env)
	if err != nil {
		return
	}
	cmd := exec.Command(sysctl, "--user", "stop", unit+".service")
	cmd.Env = env
	_ = cmd.Run()
}

func launchSetsid(exe string, args []string, env []string, logPath string) (int, error) {
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	cmd := exec.Command(exe, args...)
	cmd.Env = env
	cmd.Stdout, cmd.Stderr = f, f
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	pid := cmd.Process.Pid
	if err := cmd.Process.Release(); err != nil {
		return pid, nil
	}
	return pid, nil
}

// Launch запускает программу на :0 в сессии пользователя: сначала через
// `systemd-run --user` с env сессии и логом launch-user.log; если systemd-run
// или user-manager недоступны — отсоединённый setsid с тем же env. Shell не
// используется: exe и args передаются массивами.
func (u *User) Launch(name string, args []string) (LaunchResult, error) {
	exe, err := resolveLaunchExe(name, u.env)
	if err != nil {
		return LaunchResult{}, err
	}
	logPath := filepath.Join(cacheDir(), "launch-user.log")
	if err := touchLog(logPath); err != nil {
		return LaunchResult{}, fmt.Errorf("launch: лог %s: %w", logPath, err)
	}
	unit := launchUnitName(exe, time.Now())
	var sysErr error
	if runExe, lookErr := resolveLaunchExe("systemd-run", u.env); lookErr == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		cmd := exec.CommandContext(ctx, runExe, systemdRunArgs(unit, logPath, u.env, exe, args)...)
		cmd.Env = u.env
		out, err := cmd.CombinedOutput()
		cancel()
		if err == nil {
			if pid := waitMainPID(unit, u.env, 3*time.Second); pid > 0 {
				return LaunchResult{PID: pid, Unit: unit, Log: logPath}, nil
			}
			stopUnit(unit, u.env)
			sysErr = fmt.Errorf("systemd-run: юнит %s запущен, но MainPID не найден", unit)
		} else {
			sysErr = fmt.Errorf("systemd-run: %w: %s", err, strings.TrimSpace(string(out)))
		}
	} else {
		sysErr = fmt.Errorf("systemd-run недоступен: %w", lookErr)
	}
	pid, ferr := launchSetsid(exe, args, u.env, logPath)
	if ferr != nil {
		return LaunchResult{}, fmt.Errorf("launch: %v; fallback setsid: %w", sysErr, ferr)
	}
	return LaunchResult{PID: pid, Log: logPath, Fallback: true}, nil
}
