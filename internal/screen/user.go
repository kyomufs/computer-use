package screen

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// User — реальный экран пользователя :0 (Hyprland). Чтение/ввод как в v1, плюс
// семантика AT-SPI пользовательской сессии и запуск программ (Launch в launch.go).
// Снимок делает grim (весь bounding box всех мониторов), окна — hyprctl, ввод — uinput.
type User struct {
	env []string
	sem *semanticSession
}

// NewUser собирает окружение :0: XDG_RUNTIME_DIR=/run/user/1000, Wayland,
// Hyprland-подпись, сокет ydotoold, сессионная DBus-шина и DISPLAY=:0. Это же
// окружение используется для AT-SPI (плюс свежий AT_SPI_BUS_ADDRESS) и launch.
// Переопределяется через CU_USER_XDG_RUNTIME_DIR / CU_WAYLAND_DISPLAY /
// CU_HYPRLAND_INSTANCE_SIGNATURE / CU_YDOTOOL_SOCKET / CU_USER_DISPLAY.
func NewUser() *User {
	runtime := envOr("CU_USER_XDG_RUNTIME_DIR", "/run/user/1000")
	wayland := envOr("CU_WAYLAND_DISPLAY", detectWayland(runtime))
	sig := envOr("CU_HYPRLAND_INSTANCE_SIGNATURE", detectHyprSig(runtime))
	sock := envOr("CU_YDOTOOL_SOCKET", filepath.Join(runtime, ".ydotool_socket"))
	display := envOr("CU_USER_DISPLAY", ":0")
	env := setEnv(os.Environ(),
		"XDG_RUNTIME_DIR="+runtime,
		"WAYLAND_DISPLAY="+wayland,
		"HYPRLAND_INSTANCE_SIGNATURE="+sig,
		"YDOTOOL_SOCKET="+sock,
		"DBUS_SESSION_BUS_ADDRESS=unix:path="+filepath.Join(runtime, "bus"),
		"DISPLAY="+display,
		"XDG_SESSION_TYPE=wayland",
		"XDG_CURRENT_DESKTOP="+envOr("CU_USER_XDG_CURRENT_DESKTOP", "Hyprland"),
	)
	u := &User{env: env}
	u.sem = newUserSemantics(u, runtime, os.Getenv("CU_USER_AT_SPI_ADDRESS"))
	return u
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

func (u *User) Screenshot(opts ScreenshotOptions) (ScreenshotResult, error) {
	if opts.WindowID != "" && opts.Region != nil {
		return ScreenshotResult{}, fmt.Errorf("%w: window_id и region взаимоисключающие", ErrInvalidArgument)
	}
	if opts.Region != nil && (opts.Region.W <= 0 || opts.Region.H <= 0) {
		return ScreenshotResult{}, fmt.Errorf("%w: region: w и h должны быть > 0", ErrInvalidArgument)
	}
	displays, err := u.Displays()
	if err != nil {
		return ScreenshotResult{}, err
	}
	if len(displays) == 0 {
		return ScreenshotResult{}, fmt.Errorf("screenshot: экран user не содержит мониторов")
	}

	kind := "screen"
	var target Rect
	var d *Display
	var win *Window
	fullScreen := false
	switch {
	case opts.WindowID != "":
		wins, err := u.Windows()
		if err != nil {
			return ScreenshotResult{}, err
		}
		for i := range wins {
			if strings.EqualFold(wins[i].ID, opts.WindowID) {
				win = &wins[i]
				break
			}
		}
		if win == nil {
			return ScreenshotResult{}, fmt.Errorf("%w: окно %q не найдено", ErrWindowNotFound, opts.WindowID)
		}
		if !win.Visible || win.Minimized || win.W <= 0 || win.H <= 0 || !win.OnScreen {
			return ScreenshotResult{}, fmt.Errorf("%w: окно %q скрыто/свёрнуто/вне экрана", ErrWindowNotVisible, opts.WindowID)
		}
		d = BestDisplayForWindow(displays, *win, win.Monitor)
		if d == nil {
			return ScreenshotResult{}, fmt.Errorf("%w: окно %q не пересекается ни с одним монитором", ErrWindowNotVisible, opts.WindowID)
		}
		if opts.DisplayID != nil && *opts.DisplayID != d.ID {
			return ScreenshotResult{}, fmt.Errorf("%w: окно %q находится на мониторе %d (%s), а не на %d", ErrInvalidArgument, opts.WindowID, d.ID, d.Name, *opts.DisplayID)
		}
		clipped, ok := ClipRect(win.Rect, d.Rect)
		if !ok {
			return ScreenshotResult{}, fmt.Errorf("%w: окно %q не пересекается с монитором %q", ErrWindowNotVisible, opts.WindowID, d.Name)
		}
		target, kind = clipped, "window"
	case opts.Region != nil:
		if opts.DisplayID != nil {
			dd, err := DisplayByID(displays, *opts.DisplayID)
			if err != nil {
				return ScreenshotResult{}, err
			}
			if !RectContains(dd.Rect, *opts.Region) {
				return ScreenshotResult{}, fmt.Errorf("%w: регион %+v вне монитора %q %+v", ErrRegionOutOfBounds, *opts.Region, dd.Name, dd.Rect)
			}
			d = &dd
		} else {
			dd, err := DisplayForRegion(displays, *opts.Region)
			if err != nil {
				return ScreenshotResult{}, err
			}
			d = &dd
		}
		target, kind = *opts.Region, "region"
	case opts.DisplayID != nil:
		dd, err := DisplayByID(displays, *opts.DisplayID)
		if err != nil {
			return ScreenshotResult{}, err
		}
		d = &dd
		target, kind = dd.Rect, "display"
	default:
		fullScreen = true
		target, kind = UnionRects(displayRects(displays)...), "screen"
	}

	src := shotPath("user-src")
	var crop *Rect
	if fullScreen {
		if _, err := run(u.env, 15*time.Second, "grim", src); err != nil {
			os.Remove(src)
			return ScreenshotResult{}, err
		}
	} else {
		pixel, err := LogicalToPixel(*d, target)
		if err != nil {
			return ScreenshotResult{}, err
		}
		crop = &pixel
		if _, err := run(u.env, 15*time.Second, "grim", "-o", d.Name, src); err != nil {
			os.Remove(src)
			return ScreenshotResult{}, err
		}
	}
	pngBytes, finalPath, size, err := saveScreenshot("user", src, crop)
	if err != nil {
		return ScreenshotResult{}, err
	}
	meta := ScreenshotMeta{
		Path: finalPath, Screen: "user", Kind: kind, CoordinateSpace: "logical",
		SourceRectLogical: target, ImagePx: size,
	}
	if fullScreen {
		meta.Monitor = "all"
		if len(displays) > 0 {
			scale, transform := displays[0].Scale, displays[0].Transform
			if scale <= 0 {
				scale = 1
			}
			same := true
			for _, dd := range displays[1:] {
				if dd.Scale != scale || dd.Transform != transform {
					same = false
					break
				}
			}
			if same {
				meta.Scale, meta.Transform = scale, transform
			}
		}
	} else {
		meta.DisplayID = &d.ID
		meta.Monitor = d.Name
		meta.Scale = d.Scale
		if meta.Scale <= 0 {
			meta.Scale = 1
		}
		meta.Transform = d.Transform
	}
	if win != nil {
		meta.WindowID = win.ID
		meta.OccludedBy = append([]string(nil), win.OccludedBy...)
		meta.Occluded = len(win.OccludedBy) > 0
		if meta.Occluded {
			meta.Warnings = append(meta.Warnings, "occluded")
		}
	}
	return ScreenshotResult{PNG: pngBytes, Meta: meta}, nil
}

func displayRects(displays []Display) []Rect {
	out := make([]Rect, 0, len(displays))
	for _, d := range displays {
		out = append(out, d.Rect)
	}
	return out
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
	cap := Capabilities{
		Screen: "user", Displays: true, Screenshot: true, Windows: true,
		Focus: true, Input: true, Launch: true,
	}
	cap.A11y = u.semantics().capability()
	cap.Apps = cap.A11y.Available
	return cap, nil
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
	// Hyprland 0.57 принимает Lua-диспетчеры; адрес окна — строка "address:0x...".
	canon := normalizeXID(id)
	hex := strings.TrimPrefix(canon, "0x")
	valid := len(hex) > 0 && len(hex) <= 16
	for _, r := range hex {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
			valid = false
			break
		}
	}
	if !valid || canon == hex || !strings.HasPrefix(canon, "0x") {
		return fmt.Errorf("focus: некорректный id окна %q", id)
	}
	expr := fmt.Sprintf(`hl.dsp.focus({ window = "address:%s" })`, canon)
	out, err := run(u.env, 5*time.Second, "hyprctl", "dispatch", expr)
	if err != nil {
		return err
	}
	if got := strings.TrimSpace(string(out)); got != "ok" {
		return fmt.Errorf("focus: %s", got)
	}
	return nil
}

// ActiveWindow возвращает адрес активного окна Hyprland в каноническом hex.
func (u *User) ActiveWindow() (string, error) {
	out, err := run(u.env, 3*time.Second, "hyprctl", "activewindow", "-j")
	if err != nil {
		return "", fmt.Errorf("activewindow: %w", err)
	}
	return parseHyprActiveWindow(out)
}

func ydotool(u *User, args ...string) error {
	_, err := run(u.env, 10*time.Second, "ydotool", args...)
	return err
}

func (u *User) cursorPos() (int, int, error) {
	out, err := run(u.env, 3*time.Second, "hyprctl", "cursorpos", "-j")
	if err != nil {
		return 0, 0, err
	}
	var p struct {
		X int `json:"x"`
		Y int `json:"y"`
	}
	if err := json.Unmarshal(out, &p); err != nil {
		return 0, 0, fmt.Errorf("hyprctl cursorpos: %w", err)
	}
	return p.X, p.Y, nil
}

// MovePointer переводит курсор в глобальные логические координаты замкнутым
// циклом по hyprctl cursorpos. Относительные события ydotool на :0 при больших
// шагах ускоряются Hyprland (до ~2×), поэтому шаг ограничен 25 px: на таких
// шагах масштаб близок к 1×, а обратная связь по фактической позиции гасит
// остаточную ошибку. Без ограничения шага большие броски осциллируют.
func (u *User) MovePointer(x, y int) error {
	if err := tryHyprlandCursorMove(x, y, func() error { return u.hyprCursorDispatch(x, y) }, u.cursorPos, time.Sleep); err == nil {
		return nil
	}
	return movePointer(x, y, u.cursorPos, func(sx, sy int) error {
		return ydotool(u, "mousemove", "-x", strconv.Itoa(sx), "-y", strconv.Itoa(sy))
	}, time.Sleep)
}

// hyprCursorDispatch двигает курсор абсолютной Lua-командой Hyprland.
// Старый ydotool-цикл остаётся фолбэком: на части сборок диспетчер может
// вернуть ok и не переместить курсор.
func (u *User) hyprCursorDispatch(x, y int) error {
	expr := fmt.Sprintf(`hl.dsp.cursor.move({ x = %d, y = %d })`, x, y)
	out, err := run(u.env, 3*time.Second, "hyprctl", "dispatch", expr)
	if err != nil {
		return err
	}
	if got := strings.TrimSpace(string(out)); got != "ok" {
		return fmt.Errorf("hyprctl dispatch cursor: %s", got)
	}
	return nil
}

// tryHyprlandCursorMove пробует быстрый абсолютный путь и убеждается по
// фактической позиции курсора, что он сработал. Без подтверждения ok от
// композитора не считается успехом.
func tryHyprlandCursorMove(x, y int, dispatch func() error, cursor func() (int, int, error), sleep func(time.Duration)) error {
	if err := dispatch(); err != nil {
		return err
	}
	deadline := time.Now().Add(150 * time.Millisecond)
	var cx, cy int
	var lastErr error
	for {
		cx, cy, lastErr = cursor()
		if lastErr == nil && absInt(x-cx) <= 1 && absInt(y-cy) <= 1 {
			return nil
		}
		if !time.Now().Before(deadline) {
			break
		}
		sleep(5 * time.Millisecond)
	}
	if lastErr != nil {
		return fmt.Errorf("hyprctl cursor: не удалось проверить позицию: %v", lastErr)
	}
	return fmt.Errorf("hyprctl cursor: курсор в (%d,%d), цель (%d,%d)", cx, cy, x, y)
}

// movePointer — замкнутый цикл с обратной связью по позиции курсора.
// Вынесен отдельно, чтобы поведение можно было проверить без ydotool.
func movePointer(x, y int, cursor func() (int, int, error), move func(int, int) error, sleep func(time.Duration)) error {
	const maxStep = 25
	const attempts = 400
	var cx, cy int
	for i := 0; i < attempts; i++ {
		var err error
		cx, cy, err = cursor()
		if err != nil {
			return fmt.Errorf("%w: %v", ErrPointerCalibrationFailed, err)
		}
		dx, dy := x-cx, y-cy
		if absInt(dx) <= 1 && absInt(dy) <= 1 {
			return nil
		}
		sx, sy := pointerStep(dx, dy)
		if err := move(sx, sy); err != nil {
			return fmt.Errorf("%w: %v", ErrPointerCalibrationFailed, err)
		}
		deadline := time.Now().Add(300 * time.Millisecond)
		for time.Now().Before(deadline) {
			nx, ny, err := cursor()
			if err == nil && (nx != cx || ny != cy) {
				break
			}
			sleep(5 * time.Millisecond)
		}
	}
	cx, cy, err := cursor()
	if err != nil {
		return fmt.Errorf("%w: %v", ErrPointerCalibrationFailed, err)
	}
	if absInt(x-cx) <= 1 && absInt(y-cy) <= 1 {
		return nil
	}
	return fmt.Errorf("%w: курсор в (%d,%d), цель (%d,%d)", ErrPointerCalibrationFailed, cx, cy, x, y)
}

// pointerStep ограничивает шаг и демпфирует его вдвое: ydotool на :0
// ускоряет относительные движения (особенно диагональные), поэтому
// полный шаг к цели около 20–30 px даёт перелёт и устойчивое колебание.
func pointerStep(dx, dy int) (int, int) {
	const maxStep = 25
	step := func(delta int) int {
		if delta == 0 {
			return 0
		}
		// Округление половины от нуля: 1→1, 2→1, 3→2, −3→−2.
		s := delta / 2
		if delta > 0 {
			s = (delta + 1) / 2
		} else {
			s = (delta - 1) / 2
		}
		return clampStep(s, maxStep)
	}
	return step(dx), step(dy)
}

// clampStep ограничивает шаг курсора диапазоном [-max, max].
func clampStep(delta, max int) int {
	if delta > max {
		return max
	}
	if delta < -max {
		return -max
	}
	return delta
}

func (u *User) Click(x, y int, button string) error {
	code := map[string]string{"left": "0xC0", "right": "0xC1", "middle": "0xC2"}[button]
	if code == "" {
		return fmt.Errorf("click: неизвестная кнопка %q", button)
	}
	if err := u.MovePointer(x, y); err != nil {
		return err
	}
	return ydotool(u, "click", code)
}

func (u *User) Drag(x1, y1, x2, y2 int) error {
	if err := u.MovePointer(x1, y1); err != nil {
		return err
	}
	if err := ydotool(u, "click", "0x40"); err != nil { // left down
		return err
	}
	time.Sleep(80 * time.Millisecond)
	if err := u.MovePointer(x2, y2); err != nil {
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
	return u.withUSLayout(func() error {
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
	})
}

// Paste кладёт текст в Wayland-clipboard и отправляет Ctrl+V evdev-кодами.
// Раскладка не переключается: сочетание Ctrl+V не зависит от активного языка,
// а wl-copy не требует клавиатурного ввода. Это обходит клавиатуры Hyprland без
// US-раскладки, из-за которых withUSLayout завершается ошибкой.
func (u *User) Paste(text string) error {
	if text == "" {
		return nil
	}
	if _, err := runInput(u.env, 3*time.Second, text, "wl-copy"); err != nil {
		return fmt.Errorf("paste на :0: wl-copy: %w", err)
	}
	if err := ydotool(u, "key", "29:1", "47:1", "47:0", "29:0"); err != nil {
		return fmt.Errorf("paste на :0: Ctrl+V: %w", err)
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
	return u.withUSLayout(func() error {
		return ydotool(u, append([]string{"key"}, args...)...)
	})
}

func (u *User) semantics() *semanticSession {
	if u.sem == nil {
		runtime := envOr("CU_USER_XDG_RUNTIME_DIR", "/run/user/1000")
		u.sem = newUserSemantics(u, runtime, os.Getenv("CU_USER_AT_SPI_ADDRESS"))
	}
	return u.sem
}

// Semantics on :0 use the user's own AT-SPI session; when an app does not
// expose a tree, callers get structured A11Y_UNAVAILABLE/A11Y_TIMEOUT errors
// and should fall back to window_screenshot + vision tools.
func (u *User) Snapshot(app string) (any, error) {
	return u.semantics().snapshot(app)
}

func (u *User) Find(app, role, name, text string) (any, error) {
	return u.semantics().find(app, role, name, text)
}

func (u *User) ClickRef(ref string) error { return u.semantics().clickRef(ref) }

func (u *User) SetValue(ref, value string) error {
	return u.semantics().setValue(ref, value)
}

func (u *User) Apps() (any, error) { return u.semantics().apps() }
