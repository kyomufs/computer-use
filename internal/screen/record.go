package screen

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// ErrRecordUnavailable — нет внешнего инструмента записи (ffmpeg/xwd/wf-recorder).
var ErrRecordUnavailable = errors.New("RECORD_UNAVAILABLE")

// RecordOptions — параметры записи экрана (передаются из app после валидации).
type RecordOptions struct {
	OutputPath  string
	FPS         int
	DurationSec int
	Monitor     string
	Region      *Rect
	Audio       bool
}

// RecordPlan — команда запуска фоновой записи и её окружение.
type RecordPlan struct {
	Argv []string
	Env  []string
}

func validateRecordOptions(opts RecordOptions) error {
	if strings.TrimSpace(opts.OutputPath) == "" {
		return fmt.Errorf("%w: пустой путь выходного файла", ErrInvalidArgument)
	}
	if opts.FPS < 1 || opts.FPS > 60 {
		return fmt.Errorf("%w: fps должен быть в диапазоне 1..60", ErrInvalidArgument)
	}
	if opts.DurationSec < 0 || opts.DurationSec > 600 {
		return fmt.Errorf("%w: duration_sec должен быть 0..600", ErrInvalidArgument)
	}
	if opts.Region != nil && (opts.Region.W <= 0 || opts.Region.H <= 0 || opts.Region.X < 0 || opts.Region.Y < 0) {
		return fmt.Errorf("%w: region: x,y >= 0 и w,h > 0", ErrInvalidArgument)
	}
	return nil
}

// findRecordBinary ищет бинарник: envKey, затем PATH, затем типовые каталоги NixOS.
func findRecordBinary(envKey, name string) (string, error) {
	if p := strings.TrimSpace(os.Getenv(envKey)); p != "" {
		if err := isExecutableFile(p); err != nil {
			return "", fmt.Errorf("%w: %s=%q: %v", ErrRecordUnavailable, envKey, p, err)
		}
		return p, nil
	}
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	dirs := []string{"/run/current-system/sw/bin", "/run/current-profile/bin", "/usr/bin", "/bin"}
	if home, err := os.UserHomeDir(); err == nil {
		dirs = append(dirs, filepath.Join(home, ".nix-profile", "bin"))
	}
	for _, dir := range dirs {
		cand := filepath.Join(dir, name)
		if isExecutableFile(cand) == nil {
			return cand, nil
		}
	}
	return "", fmt.Errorf("%w: %s не найден в PATH (переопределение: %s)", ErrRecordUnavailable, name, envKey)
}

// shellQuote безопасно оборачивает строку для /bin/sh (одинарные кавычки).
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// RecordPlan для :99: xwd-кадры пайпом в ffmpeg (xwd_pipe), H.264/MP4.
// В сборке ffmpeg на хосте нет x11grab, поэтому используется xwd -root.
func (a *Agent) RecordPlan(opts RecordOptions) (RecordPlan, error) {
	if err := validateRecordOptions(opts); err != nil {
		return RecordPlan{}, err
	}
	ffmpeg, err := findRecordBinary("CU_FFMPEG", "ffmpeg")
	if err != nil {
		return RecordPlan{}, err
	}
	xwd, err := findRecordBinary("CU_XWD", "xwd")
	if err != nil {
		return RecordPlan{}, err
	}
	dateBin, err := findRecordBinary("CU_DATE", "date")
	if err != nil {
		return RecordPlan{}, err
	}
	filter := "pad=ceil(iw/2)*2:ceil(ih/2)*2"
	if opts.Region != nil {
		r := opts.Region
		filter = fmt.Sprintf("crop=%d:%d:%d:%d,pad=ceil(iw/2)*2:ceil(ih/2)*2", r.W, r.H, r.X, r.Y)
	}
	frames := 0
	if opts.DurationSec > 0 {
		frames = opts.FPS*opts.DurationSec + opts.FPS
	}
	periodNS := 1000000000 / opts.FPS
	// Параметры передаются через окружение, чтобы не экранировать их в скрипте.
	// Захват идёт по абсолютным меткам времени: каждый кадр n должен уйти не
	// раньше start + n*period. Раньше цикл спал фиксированные 1/fps-0.065 и
	// захватывал xwd с фактической скоростью ~50-100 fps, из-за чего видео
	// при fps=15 проигрывалось в замедлении в несколько раз.
	script := `set -eu
n=0
if [ "$DURATION" -gt 0 ]; then
  set -- -t "$DURATION"
else
  set --
fi
start=$("$DATE" +%s%N)
while :; do
  if [ "$FRAMES" -gt 0 ] && [ "$n" -ge "$FRAMES" ]; then break; fi
  "$XWD" -root -silent
  n=$((n + 1))
  target=$((start + n * PERIOD_NS))
  now=$("$DATE" +%s%N)
  if [ "$now" -lt "$target" ]; then
    wait_ns=$((target - now))
    sleep "$(printf '%d.%09d' $((wait_ns / 1000000000)) $((wait_ns % 1000000000)))"
  fi
done | "$FFMPEG" -hide_banner -loglevel error -nostdin -y -f xwd_pipe -framerate "$FPS" -i - -an -vf "$FILTER" "$@" -c:v libx264 -preset veryfast -crf 23 -pix_fmt yuv420p -movflags +faststart "$OUT"`
	env := setEnv(a.baseEnv(),
		"XWD="+xwd,
		"DATE="+dateBin,
		"FFMPEG="+ffmpeg,
		"OUT="+opts.OutputPath,
		"FPS="+strconv.Itoa(opts.FPS),
		"DURATION="+strconv.Itoa(opts.DurationSec),
		"FRAMES="+strconv.Itoa(frames),
		"PERIOD_NS="+strconv.Itoa(periodNS),
		"FILTER="+filter,
	)
	return RecordPlan{Argv: []string{"/bin/sh", "-c", script}, Env: env}, nil
}

// RecordPlan для :0 (Hyprland/Wayland): wf-recorder с env пользовательской
// сессии. monitor — выход wf-recorder (-o); region и monitor взаимоисключающие
// (проверяется в app); при duration>0 запускается через timeout с SIGINT.
func (u *User) RecordPlan(opts RecordOptions) (RecordPlan, error) {
	if err := validateRecordOptions(opts); err != nil {
		return RecordPlan{}, err
	}
	wf, err := findRecordBinary("CU_WF_RECORDER", "wf-recorder")
	if err != nil {
		return RecordPlan{}, fmt.Errorf("%w: для записи :0 нужен wf-recorder (pkgs.wf-recorder; переопределение CU_WF_RECORDER)", err)
	}
	args := []string{"-f", opts.OutputPath, "-r", strconv.Itoa(opts.FPS)}
	if opts.Monitor != "" {
		args = append(args, "-o", opts.Monitor)
	}
	if opts.Region != nil {
		r := opts.Region
		args = append(args, "-g", fmt.Sprintf("%d,%d %dx%d", r.X, r.Y, r.W, r.H))
	}
	if opts.Audio {
		args = append(args, "--audio")
	}
	var argv []string
	if opts.DurationSec > 0 {
		timeoutBin, err := findRecordBinary("CU_TIMEOUT", "timeout")
		if err != nil {
			return RecordPlan{}, err
		}
		argv = []string{timeoutBin, "--signal=INT", "--kill-after=3s", strconv.Itoa(opts.DurationSec) + "s"}
	}
	argv = append(argv, wf)
	argv = append(argv, args...)
	return RecordPlan{Argv: argv, Env: u.env}, nil
}
