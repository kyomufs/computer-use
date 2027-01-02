package screen

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Agent — экран агента :99: Xvfb + openbox + своя dbus/AT-SPI.
// Пиксели/ввод — imagemagick import, wmctrl, xdotool; семантика — CLI agent-desktop.
type Agent struct {
	display string
	runtime string
	bus     string
	core    string
	atspi   string
	sem     *semanticSession
}

// NewAgent собирает окружение :99. Переопределение: CU_AGENT_XDG_RUNTIME_DIR,
// CU_AGENT_DISPLAY, CU_AGENT_DBUS_ADDRESS, CU_AGENT_AT_SPI_ADDRESS, AT_SPI2_CORE.
func NewAgent() *Agent {
	display := envOr("CU_AGENT_DISPLAY", ":99")
	runtime := envOr("CU_AGENT_XDG_RUNTIME_DIR", "/run/user/1000/cu99")
	bus := envOr("CU_AGENT_DBUS_ADDRESS", "unix:path="+filepath.Join(runtime, "bus"))
	a := &Agent{
		display: display,
		runtime: runtime,
		bus:     bus,
		core:    os.Getenv("AT_SPI2_CORE"),
		atspi:   envOr("CU_AGENT_AT_SPI_ADDRESS", ""),
	}
	a.sem = newAgentSemantics(a)
	return a
}

// baseEnv — окружение :99 без шины доступности: пиксели, окна и ввод.
func (a *Agent) baseEnv() []string {
	kv := []string{
		"DISPLAY=" + a.display,
		"XDG_RUNTIME_DIR=" + a.runtime,
		"DBUS_SESSION_BUS_ADDRESS=" + a.bus,
	}
	if a.core != "" {
		kv = append(kv, "XDG_DATA_DIRS="+a.core+"/share:/run/current-system/sw/share")
	}
	return unsetEnv(setEnv(os.Environ(), kv...), "AT_SPI_BUS_ADDRESS")
}

func (a *Agent) Screenshot(opts ScreenshotOptions) (ScreenshotResult, error) {
	if opts.WindowID != "" && opts.Region != nil {
		return ScreenshotResult{}, fmt.Errorf("%w: window_id и region взаимоисключающие", ErrInvalidArgument)
	}
	if opts.Region != nil && (opts.Region.W <= 0 || opts.Region.H <= 0) {
		return ScreenshotResult{}, fmt.Errorf("%w: region: w и h должны быть > 0", ErrInvalidArgument)
	}
	displays, err := a.Displays()
	if err != nil {
		return ScreenshotResult{}, err
	}
	if len(displays) == 0 {
		return ScreenshotResult{}, fmt.Errorf("screenshot: экран agent не содержит мониторов")
	}
	d := displays[0]
	if opts.DisplayID != nil && *opts.DisplayID != d.ID {
		return ScreenshotResult{}, fmt.Errorf("%w: монитор с id %d не найден на экране agent", ErrInvalidArgument, *opts.DisplayID)
	}

	kind := "screen"
	var target Rect
	var win *Window
	switch {
	case opts.WindowID != "":
		wins, err := a.Windows()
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
		if !win.OnActiveWorkspace {
			return ScreenshotResult{}, fmt.Errorf("%w: окно %q не на активном рабочем столе (workspace %s)", ErrWindowNotVisible, opts.WindowID, win.Workspace)
		}
		if !win.Visible || win.Minimized || win.W <= 0 || win.H <= 0 || !win.OnScreen {
			return ScreenshotResult{}, fmt.Errorf("%w: окно %q скрыто/свёрнуто/вне экрана", ErrWindowNotVisible, opts.WindowID)
		}
		clipped, ok := ClipRect(win.Rect, d.Rect)
		if !ok {
			return ScreenshotResult{}, fmt.Errorf("%w: окно %q не пересекается с монитором %q", ErrWindowNotVisible, opts.WindowID, d.Name)
		}
		target, kind = clipped, "window"
	case opts.Region != nil:
		if !RectContains(d.Rect, *opts.Region) {
			return ScreenshotResult{}, fmt.Errorf("%w: регион %+v вне монитора %q %+v", ErrRegionOutOfBounds, *opts.Region, d.Name, d.Rect)
		}
		target, kind = *opts.Region, "region"
	default:
		target = d.Rect
	}

	pixel, err := LogicalToPixel(d, target)
	if err != nil {
		return ScreenshotResult{}, err
	}
	var pngBytes []byte
	var finalPath string
	var size ImageSize
	if b, p, s, xerr := a.captureAgentXWD(pixel); xerr == nil {
		pngBytes, finalPath, size = b, p, s
	} else {
		// Резервный путь: ImageMagick import (окно напрямую или root).
		src := shotPath("agent-src")
		direct := win != nil
		if direct {
			if _, err := run(a.baseEnv(), 15*time.Second, "import", "-window", win.ID, src); err != nil {
				os.Remove(src)
				direct = false
			}
		}
		if !direct {
			if _, err := run(a.baseEnv(), 15*time.Second, "import", "-window", "root", src); err != nil {
				os.Remove(src)
				return ScreenshotResult{}, err
			}
		}
		crop := &pixel
		if direct {
			if win.Rect == target {
				crop = nil
			} else {
				rel := Rect{X: target.X - win.Rect.X, Y: target.Y - win.Rect.Y, W: target.W, H: target.H}
				crop = &rel
			}
		}
		pngBytes, finalPath, size, err = saveScreenshot("agent", src, crop)
		if err != nil {
			return ScreenshotResult{}, err
		}
	}
	scale := d.Scale
	if scale <= 0 {
		scale = 1
	}
	meta := ScreenshotMeta{
		Path: finalPath, Screen: "agent", Kind: kind, CoordinateSpace: "logical",
		SourceRectLogical: target, ImagePx: size,
		DisplayID: &d.ID, Monitor: d.Name, Scale: scale, Transform: d.Transform,
	}
	if win != nil {
		meta.WindowID = win.ID
		meta.OccludedBy = append([]string(nil), win.OccludedBy...)
		meta.Occluded = len(win.OccludedBy) > 0
		if meta.Occluded {
			meta.Warnings = []string{"occluded"}
		}
	}
	return ScreenshotResult{PNG: pngBytes, Meta: meta}, nil
}

// Displays возвращает единственный экран Xvfb :99 по данным xdpyinfo.
func (a *Agent) Displays() ([]Display, error) {
	out, err := run(a.baseEnv(), 5*time.Second, "xdpyinfo")
	if err != nil {
		return nil, err
	}
	return parseXdpyinfoDisplays(out)
}

func (a *Agent) Capabilities() (Capabilities, error) {
	cap := Capabilities{
		Screen: "agent", Displays: true, Screenshot: true, Windows: true,
		Focus: true, Input: true, Launch: true,
	}
	cap.A11y = a.semantics().capability()
	cap.Apps = cap.A11y.Available
	return cap, nil
}

func (a *Agent) Windows() ([]Window, error) {
	out, err := run(a.baseEnv(), 5*time.Second, "wmctrl", "-lpGx")
	if err != nil {
		return nil, err
	}
	wins := parseWmctrlList(out)
	active := ""
	if desks, derr := run(a.baseEnv(), 3*time.Second, "wmctrl", "-d"); derr == nil {
		active = parseActiveDesktop(desks)
	}

	focusedID, _ := a.ActiveWindow()

	displays, derr := a.Displays()
	var d0 Display
	if derr == nil && len(displays) > 0 {
		d0 = displays[0]
	} else {
		d0 = Display{ID: 0, Name: "screen0", Scale: 1}
	}
	for i := range wins {
		if geo, gerr := run(a.baseEnv(), 2*time.Second, "xdotool", "getwindowgeometry", "--shell", wins[i].ID); gerr == nil {
			if r, ok := parseXdotoolGeometry(geo); ok {
				wins[i].X, wins[i].Y, wins[i].W, wins[i].H = r.X, r.Y, r.W, r.H
				wins[i].Rect = r
			}
		}
		wins[i].Focused = strings.EqualFold(wins[i].ID, focusedID)
		wins[i].DisplayID = d0.ID
		wins[i].Monitor = d0.Name
		wins[i].Scale = d0.Scale
		if wins[i].Scale <= 0 {
			wins[i].Scale = 1
		}
		wins[i].Transform = d0.Transform
		wins[i].OnActiveWorkspace = active == "" || wins[i].Workspace == active
		visible := wins[i].OnActiveWorkspace && wins[i].W > 0 && wins[i].H > 0
		wins[i].Visible = visible
		if len(displays) > 0 {
			wins[i].OnScreen = visible && wins[i].Rect.Intersects(d0.Rect)
		} else {
			wins[i].OnScreen = visible
		}
		wins[i].Minimized = false
	}

	order := make([]string, 0, len(wins))
	source := "wmctrl_order"
	if stack, err := run(a.baseEnv(), 3*time.Second, "xprop", "-root", "_NET_CLIENT_LIST_STACKING"); err == nil {
		if ids := parseStackingOrder(stack); len(ids) > 0 {
			order = ids
			source = "net_client_list_stacking"
		}
	}
	if len(order) == 0 {
		for _, w := range wins {
			order = append(order, w.ID)
		}
	}
	return annotateStacking(wins, order, source, false), nil
}

func (a *Agent) Focus(id string) error {
	if id == "" {
		return fmt.Errorf("focus: пустой id окна")
	}
	_, err := run(a.baseEnv(), 5*time.Second, "wmctrl", "-i", "-a", id)
	return err
}

// ActiveWindow возвращает id активного окна :99 в каноническом hex.
// xdotool печатает десятичное число — парсер принимает decimal и hex.
func (a *Agent) ActiveWindow() (string, error) {
	out, err := run(a.baseEnv(), 3*time.Second, "xdotool", "getactivewindow")
	if err != nil {
		return "", fmt.Errorf("activewindow: %w", err)
	}
	return parseXdotoolID(string(out))
}

// MovePointer перемещает курсор :99 в глобальные логические координаты.
func (a *Agent) MovePointer(x, y int) error {
	_, err := run(a.baseEnv(), 5*time.Second, "xdotool", "mousemove", strconv.Itoa(x), strconv.Itoa(y))
	return err
}

func (a *Agent) Click(x, y int, button string) error {
	btn := map[string]string{"left": "1", "middle": "2", "right": "3"}[button]
	if btn == "" {
		return fmt.Errorf("click: неизвестная кнопка %q", button)
	}
	_, err := run(a.baseEnv(), 10*time.Second, "xdotool", "mousemove", strconv.Itoa(x), strconv.Itoa(y), "click", btn)
	return err
}

func (a *Agent) Drag(x1, y1, x2, y2 int) error {
	_, err := run(a.baseEnv(), 10*time.Second, "xdotool",
		"mousemove", strconv.Itoa(x1), strconv.Itoa(y1), "mousedown", "1",
		"sleep", "0.05",
		"mousemove", strconv.Itoa(x2), strconv.Itoa(y2), "sleep", "0.05", "mouseup", "1")
	return err
}

func (a *Agent) Scroll(dx, dy int) error {
	axis := 4 // up
	n := dy
	switch {
	case dy < 0:
		axis, n = 5, -dy
	case dx != 0:
		n = dx
		if dx < 0 {
			axis, n = 6, -dx
		} else {
			axis = 7
		}
	}
	if n == 0 {
		return nil
	}
	_, err := run(a.baseEnv(), 10*time.Second, "xdotool", "click", "--repeat", strconv.Itoa(n), strconv.Itoa(axis))
	return err
}

func (a *Agent) Type(text string) error {
	if text == "" {
		return nil
	}
	args, err := agentTypeCommand(text)
	if err != nil {
		return err
	}
	_, err = run(a.baseEnv(), 30*time.Second, "xdotool", args...)
	return err
}

// agentTypeDelayMS returns the xdotool inter-key delay: 2ms by default,
// overridable via CU_TYPE_DELAY_MS in 0..100.
func agentTypeDelayMS() (int, error) {
	raw := strings.TrimSpace(os.Getenv("CU_TYPE_DELAY_MS"))
	if raw == "" {
		return 2, nil
	}
	delay, err := strconv.Atoi(raw)
	if err != nil || delay < 0 || delay > 100 {
		return 0, fmt.Errorf("%w: CU_TYPE_DELAY_MS=%q: нужно целое 0..100", ErrInvalidArgument, raw)
	}
	return delay, nil
}

func agentTypeCommand(text string) ([]string, error) {
	delay, err := agentTypeDelayMS()
	if err != nil {
		return nil, err
	}
	return []string{"type", "--delay", strconv.Itoa(delay), "--", text}, nil
}

func (a *Agent) Key(combo string) error {
	if combo == "" {
		return fmt.Errorf("key: пустой combo")
	}
	_, err := run(a.baseEnv(), 10*time.Second, "xdotool", "key", "--", combo)
	return err
}

func (a *Agent) semantics() *semanticSession {
	if a.sem == nil {
		a.sem = newAgentSemantics(a)
	}
	return a.sem
}

func (a *Agent) Snapshot(app string) (any, error) {
	return a.semantics().snapshot(app)
}

func (a *Agent) Find(app, role, name, text string) (any, error) {
	return a.semantics().find(app, role, name, text)
}

// Launch запускает программу на :99 с окружением экрана (своя dbus и AT-SPI —
// без них приложение не попадёт в дерево доступности). Вывод — в лог.
func (a *Agent) Launch(name string, args []string) (LaunchResult, error) {
	if strings.TrimSpace(name) == "" {
		return LaunchResult{}, fmt.Errorf("launch: пустая команда")
	}
	logPath := filepath.Join(cacheDir(), "launch.log")
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return LaunchResult{}, fmt.Errorf("launch: %w", err)
	}
	defer f.Close()
	env, err := a.semantics().env()
	if err != nil {
		return LaunchResult{}, err
	}
	cmd := exec.Command(name, args...)
	cmd.Env = env
	cmd.Stdout, cmd.Stderr = f, f
	// Своя сессия: процесс переживает вызов инструмента и не ловит сигналы MCP.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return LaunchResult{}, fmt.Errorf("launch %s: %w", name, err)
	}
	pid := cmd.Process.Pid
	if err := cmd.Process.Release(); err != nil {
		return LaunchResult{PID: pid, Log: logPath}, nil
	}
	return LaunchResult{PID: pid, Log: logPath}, nil
}

// Apps — приложения с деревом доступности на :99.
func (a *Agent) Apps() (any, error) {
	return a.semantics().apps()
}

func (a *Agent) ClickRef(ref string) error {
	return a.semantics().clickRef(ref)
}

func (a *Agent) SetValue(ref, value string) error {
	return a.semantics().setValue(ref, value)
}
