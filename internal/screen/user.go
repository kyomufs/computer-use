package screen

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// User — реальный экран пользователя :0 (Hyprland). Только чтение + ввод через ydotool.
// Снимок делает grim (весь bounding box всех мониторов), окна — hyprctl, ввод — uinput.
type User struct {
	env []string
}

// NewUser собирает окружение :0: XDG_RUNTIME_DIR=/run/user/1000, Wayland, Hyprland-подпись,
// сокет ydotoold. Переопределяется через CU_USER_XDG_RUNTIME_DIR / CU_WAYLAND_DISPLAY /
// CU_HYPRLAND_INSTANCE_SIGNATURE / CU_YDOTOOL_SOCKET.
func NewUser() *User {
	runtime := envOr("CU_USER_XDG_RUNTIME_DIR", "/run/user/1000")
	wayland := envOr("CU_WAYLAND_DISPLAY", detectWayland(runtime))
	sig := envOr("CU_HYPRLAND_INSTANCE_SIGNATURE", detectHyprSig(runtime))
	sock := envOr("CU_YDOTOOL_SOCKET", filepath.Join(runtime, ".ydotool_socket"))
	env := setEnv(os.Environ(),
		"XDG_RUNTIME_DIR="+runtime,
		"WAYLAND_DISPLAY="+wayland,
		"HYPRLAND_INSTANCE_SIGNATURE="+sig,
		"YDOTOOL_SOCKET="+sock,
	)
	return &User{env: env}
}

func detectWayland(runtime string) string {
	if matches, _ := filepath.Glob(filepath.Join(runtime, "wayland-*")); len(matches) > 0 {
		for _, m := range matches {
			if !strings.HasSuffix(m, ".lock") {
				return filepath.Base(m)
			}
		}
	}
	return "wayland-1"
}

func detectHyprSig(runtime string) string {
	dir := filepath.Join(runtime, "hypr")
	ents, err := os.ReadDir(dir)
	if err != nil || len(ents) == 0 {
		return ""
	}
	type cand struct {
		name string
		mod  time.Time
	}
	var cs []cand
	for _, e := range ents {
		if info, err := e.Info(); err == nil {
			cs = append(cs, cand{e.Name(), info.ModTime()})
		}
	}
	sort.Slice(cs, func(i, j int) bool { return cs[i].mod.After(cs[j].mod) })
	return cs[0].name
}

func (u *User) Screenshot() ([]byte, string, error) {
	path := shotPath("user")
	if _, err := run(u.env, 15*time.Second, "grim", path); err != nil {
		return nil, "", err
	}
	b, err := os.ReadFile(path)
	return b, path, err
}

// Displays возвращает мониторы Hyprland в логических координатах.
func (u *User) Displays() ([]Display, error) {
	out, err := run(u.env, 5*time.Second, "hyprctl", "monitors", "-j")
	if err != nil {
		return nil, err
	}
	return parseHyprlandMonitors(out)
}

func (u *User) Capabilities() (Capabilities, error) {
	return Capabilities{
		Screen: "user", Displays: true, Screenshot: true, Windows: true,
		Focus: true, Input: true, Launch: false, Apps: false,
		A11y: A11yCapability{
			Available: false,
			Reason:    "AT-SPI для экрана user ещё не реализован",
			Hint:      "используй window_screenshot/screenshot и визуальный анализ",
		},
	}, nil
}

func (u *User) Windows() ([]Window, error) {
	out, err := run(u.env, 5*time.Second, "hyprctl", "clients", "-j")
	if err != nil {
		return nil, err
	}
	monitors, _ := u.Displays()
	return parseHyprlandClients(out, monitors)
}

func (u *User) Focus(id string) error {
	if id == "" {
		return fmt.Errorf("focus: пустой id окна")
	}
	_, err := run(u.env, 5*time.Second, "hyprctl", "dispatch", "focuswindow", "address:"+id)
	return err
}

func ydotool(u *User, args ...string) error {
	_, err := run(u.env, 10*time.Second, "ydotool", args...)
	return err
}

func (u *User) Click(x, y int, button string) error {
	if err := ydotool(u, "mousemove", "-a", "-x", strconv.Itoa(x), "-y", strconv.Itoa(y)); err != nil {
		return err
	}
	code := map[string]string{"left": "0xC0", "right": "0xC1", "middle": "0xC2"}[button]
	if code == "" {
		return fmt.Errorf("click: неизвестная кнопка %q", button)
	}
	return ydotool(u, "click", code)
}

func (u *User) Drag(x1, y1, x2, y2 int) error {
	if err := ydotool(u, "mousemove", "-a", "-x", strconv.Itoa(x1), "-y", strconv.Itoa(y1)); err != nil {
		return err
	}
	if err := ydotool(u, "click", "0x40"); err != nil { // left down
		return err
	}
	time.Sleep(80 * time.Millisecond)
	if err := ydotool(u, "mousemove", "-a", "-x", strconv.Itoa(x2), "-y", strconv.Itoa(y2)); err != nil {
		_ = ydotool(u, "click", "0x80")
		return err
	}
	time.Sleep(80 * time.Millisecond)
	return ydotool(u, "click", "0x80") // left up
}

// Scroll: dy>0 — вверх, dy<0 — вниз; dx>0 — вправо.
func (u *User) Scroll(dx, dy int) error {
	return ydotool(u, "mousemove", "--wheel", "-x", strconv.Itoa(dx), "-y", strconv.Itoa(dy))
}

func (u *User) Type(text string) error {
	if text == "" {
		return nil
	}
	parts := strings.Split(text, "\n")
	for i, p := range parts {
		if i > 0 {
			if err := ydotool(u, "key", "28:1", "28:0"); err != nil {
				return err
			}
		}
		if p == "" {
			continue
		}
		if err := ydotool(u, "type", "-e", "0", "--", p); err != nil {
			return err
		}
	}
	return nil
}

func (u *User) Key(combo string) error {
	codes, err := parseCombo(combo)
	if err != nil {
		return err
	}
	args := make([]string, 0, len(codes)*2)
	for _, c := range codes {
		args = append(args, strconv.Itoa(c)+":1")
	}
	for i := len(codes) - 1; i >= 0; i-- {
		args = append(args, strconv.Itoa(codes[i])+":0")
	}
	return ydotool(u, append([]string{"key"}, args...)...)
}

// Семантика на :0 в v1 не поддерживается: агент видит экран пикселями.
func (u *User) Snapshot(app string) (any, error) { return nil, ErrUnsupported }
func (u *User) Find(app, role, name, text string) (any, error) {
	return nil, ErrUnsupported
}
func (u *User) ClickRef(ref string) error        { return ErrUnsupported }
func (u *User) SetValue(ref, value string) error { return ErrUnsupported }
func (u *User) Apps() (any, error)               { return nil, ErrUnsupported }
func (u *User) Launch(name string, args []string) (int, error) {
	return 0, ErrUnsupported
}
