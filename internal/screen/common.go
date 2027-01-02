// Package screen — бэкенды двух экранов: :0 (реальный, Hyprland) и :99 (агентский Xvfb).
package screen

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// ErrUnsupported — операция не поддерживается этим экраном.
var ErrUnsupported = errors.New("UNSUPPORTED")

// Rect — прямоугольник в логических координатах композитора.
type Rect struct {
	X int `json:"x"`
	Y int `json:"y"`
	W int `json:"w"`
	H int `json:"h"`
}

// Intersects сообщает, есть ли у прямоугольников общая площадь.
func (r Rect) Intersects(o Rect) bool {
	return r.W > 0 && r.H > 0 && o.W > 0 && o.H > 0 &&
		r.X < o.X+o.W && o.X < r.X+r.W &&
		r.Y < o.Y+o.H && o.Y < r.Y+r.H
}

// Display — монитор (выход) экрана. Rect/X/Y/Width/Height — логические;
// PhysicalWidth/PhysicalHeight — физические пиксели режима.
type Display struct {
	ID             int     `json:"id"`
	Name           string  `json:"name"`
	Description    string  `json:"description,omitempty"`
	Rect           Rect    `json:"rect"`
	X              int     `json:"x"`
	Y              int     `json:"y"`
	Width          int     `json:"width"`
	Height         int     `json:"height"`
	PhysicalWidth  int     `json:"physical_width"`
	PhysicalHeight int     `json:"physical_height"`
	Scale          float64 `json:"scale"`
	Transform      int     `json:"transform"`
	Primary        bool    `json:"primary"`
	Focused        bool    `json:"focused"`
}

// Window — окно на экране. Старые поля x/y/w/h сохранены для совместимости;
// rect дублирует их в логических координатах.
type Window struct {
	ID                string   `json:"id"`
	App               string   `json:"app,omitempty"`
	Title             string   `json:"title"`
	Workspace         string   `json:"workspace,omitempty"`
	X                 int      `json:"x"`
	Y                 int      `json:"y"`
	W                 int      `json:"w"`
	H                 int      `json:"h"`
	Rect              Rect     `json:"rect"`
	Focused           bool     `json:"focused"`
	DisplayID         int      `json:"display_id"`
	Monitor           string   `json:"monitor"`
	Scale             float64  `json:"scale"`
	Transform         int      `json:"transform"`
	OnScreen          bool     `json:"on_screen"`
	OnActiveWorkspace bool     `json:"on_active_workspace"`
	Visible           bool     `json:"visible"`
	Minimized         bool     `json:"minimized"`
	Floating          bool     `json:"floating"`
	Fullscreen        bool     `json:"fullscreen"`
	PID               int      `json:"pid"`
	ZHint             int      `json:"z_hint"`
	ZSource           string   `json:"z_source"`
	OccludedBy        []string `json:"occluded_by"`
}

// A11yCapability — доступность семантического слоя AT-SPI на экране.
type A11yCapability struct {
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
	Hint      string `json:"hint,omitempty"`
}

// Capabilities — что умеет бэкенд экрана.
type Capabilities struct {
	Screen     string         `json:"screen"`
	Displays   bool           `json:"displays"`
	Screenshot bool           `json:"screenshot"`
	Windows    bool           `json:"windows"`
	Focus      bool           `json:"focus"`
	Input      bool           `json:"input"`
	A11y       A11yCapability `json:"a11y"`
	Apps       bool           `json:"apps"`
	Launch     bool           `json:"launch"`
}

// run выполняет команду с окружением и таймаутом, возвращает stdout.
// По истечении таймаута ошибка оборачивает errSemanticTimeout, чтобы
// семантический слой мог отличить зависание приложения от его ошибки.
func run(env []string, timeout time.Duration, name string, args ...string) ([]byte, error) {
	return runInput(env, timeout, "", name, args...)
}

// runInput выполняет команду с необязательным stdin.
func runInput(env []string, timeout time.Duration, input, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = env
	if input != "" {
		cmd.Stdin = strings.NewReader(input)
	}
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err := cmd.Run()
	if err != nil {
		msg := strings.TrimSpace(errb.String())
		if ctx.Err() == context.DeadlineExceeded {
			if msg != "" {
				return out.Bytes(), fmt.Errorf("%s %s: %w after %s: %s", name, strings.Join(args, " "), errSemanticTimeout, timeout, msg)
			}
			return out.Bytes(), fmt.Errorf("%s %s: %w after %s", name, strings.Join(args, " "), errSemanticTimeout, timeout)
		}
		if msg != "" {
			return out.Bytes(), fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, msg)
		}
		return out.Bytes(), fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}
	return out.Bytes(), nil
}

// setEnv возвращает окружение с заменёнными ключами.
func setEnv(base []string, kv ...string) []string {
	out := make([]string, 0, len(base)+len(kv))
	seen := map[string]bool{}
	for _, k := range kv {
		i := strings.IndexByte(k, '=')
		if i > 0 {
			seen[k[:i]] = true
		}
	}
	for _, e := range base {
		i := strings.IndexByte(e, '=')
		if i > 0 && seen[e[:i]] {
			continue
		}
		out = append(out, e)
	}
	return append(out, kv...)
}

// unsetEnv убирает ключи из окружения: унаследованный AT_SPI_BUS_ADDRESS
// сессионной шины не должен просочиться на :99.
func unsetEnv(base []string, keys ...string) []string {
	out := make([]string, 0, len(base))
	for _, e := range base {
		i := strings.IndexByte(e, '=')
		if i <= 0 {
			continue
		}
		skip := false
		for _, k := range keys {
			if e[:i] == k {
				skip = true
				break
			}
		}
		if !skip {
			out = append(out, e)
		}
	}
	return out
}

func envOr(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func cacheDir() string {
	if d := os.Getenv("CU_CACHE_DIR"); d != "" {
		_ = os.MkdirAll(d, 0o700)
		return d
	}
	base, err := os.UserCacheDir()
	if err != nil || base == "" {
		base = "/tmp"
	}
	d := base + "/computer-use"
	_ = os.MkdirAll(d, 0o700)
	return d
}

func shotPath(screen string) string {
	return fmt.Sprintf("%s/%s-%d.png", cacheDir(), screen, time.Now().UnixNano())
}
