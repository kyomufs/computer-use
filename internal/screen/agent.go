package screen

import (
	"context"
	"encoding/json"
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
}

// NewAgent собирает окружение :99. Переопределение: CU_AGENT_XDG_RUNTIME_DIR,
// CU_AGENT_DISPLAY, CU_AGENT_DBUS_ADDRESS, CU_AGENT_AT_SPI_ADDRESS, AT_SPI2_CORE.
func NewAgent() *Agent {
	display := envOr("CU_AGENT_DISPLAY", ":99")
	runtime := envOr("CU_AGENT_XDG_RUNTIME_DIR", "/run/user/1000/cu99")
	bus := envOr("CU_AGENT_DBUS_ADDRESS", "unix:path="+filepath.Join(runtime, "bus"))
	return &Agent{
		display: display,
		runtime: runtime,
		bus:     bus,
		core:    os.Getenv("AT_SPI2_CORE"),
		atspi:   envOr("CU_AGENT_AT_SPI_ADDRESS", ""),
	}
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

// semanticEnv — окружение для AT-SPI. Адрес шины перепроверяется на каждом
// вызове: после перезапуска agent-screen старый адрес мёртв, а молчаливый
// откат на сессионную шину показал бы агенту окна :0 вместо :99.
func (a *Agent) semanticEnv() ([]string, error) {
	addr, err := a.atspiAddress()
	if err != nil {
		return nil, err
	}
	return setEnv(a.baseEnv(), "AT_SPI_BUS_ADDRESS="+addr), nil
}

func (a *Agent) atspiAddress() (string, error) {
	addr := a.atspi
	if addr == "" {
		addr = queryATSPIAddress(a.bus)
	}
	if addr == "" {
		return "", fmt.Errorf("шина доступности :99 не отвечает: запущен ли agent-screen?")
	}
	// Проверяем не файл сокета (лаунчер создаёт его лениво), а живое
	// соединение: Ping попутно активирует лаунчер.
	if err := pingBus(addr); err != nil {
		return "", fmt.Errorf("шина доступности :99 не отвечает (%s): %w", addr, err)
	}
	return addr, nil
}

func pingBus(addr string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "dbus-send", "--bus="+addr, "--print-reply",
		"--dest=org.freedesktop.DBus", "/", "org.freedesktop.DBus.Peer.Ping")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// queryATSPIAddress спрашивает адрес шины доступности у лаунчера at-spi2-core.
func queryATSPIAddress(bus string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "dbus-send", "--bus="+bus, "--print-reply",
		"--dest=org.a11y.Bus", "/org/a11y/bus", "org.a11y.Bus.GetAddress")
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	s := string(out)
	i, j := strings.IndexByte(s, '"'), strings.LastIndexByte(s, '"')
	if i < 0 || j <= i {
		return ""
	}
	return strings.TrimSpace(s[i+1 : j])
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
	src := shotPath("agent-src")
	if _, err := run(a.baseEnv(), 15*time.Second, "import", "-window", "root", src); err != nil {
		os.Remove(src)
		return ScreenshotResult{}, err
	}
	crop := pixel
	if kind == "screen" {
		crop = pixel
	}
	pngBytes, finalPath, size, err := saveScreenshot("agent", src, &crop)
	if err != nil {
		return ScreenshotResult{}, err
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
	if _, err := exec.LookPath("agent-desktop"); err != nil {
		cap.A11y = A11yCapability{
			Reason: "agent-desktop не найден в PATH",
			Hint:   "установи agent-desktop (agent-core profile sync)",
		}
		return cap, nil
	}
	if _, err := a.atspiAddress(); err != nil {
		cap.A11y = A11yCapability{
			Reason: err.Error(),
			Hint:   "проверь, что agent-screen запущен и AT-SPI-шина :99 отвечает",
		}
		return cap, nil
	}
	cap.A11y = A11yCapability{Available: true}
	cap.Apps = true
	return cap, nil
}

func (a *Agent) Windows() ([]Window, error) {
	out, err := run(a.baseEnv(), 5*time.Second, "wmctrl", "-lpGx")
	if err != nil {
		return nil, err
	}
	wins := parseWmctrlList(out)

	focusedID, _ := a.ActiveWindow()

	displays, derr := a.Displays()
	var d0 Display
	if derr == nil && len(displays) > 0 {
		d0 = displays[0]
	} else {
		d0 = Display{ID: 0, Name: "screen0", Scale: 1}
	}
	for i := range wins {
		wins[i].Focused = strings.EqualFold(wins[i].ID, focusedID)
		wins[i].DisplayID = d0.ID
		wins[i].Monitor = d0.Name
		wins[i].Scale = d0.Scale
		if wins[i].Scale <= 0 {
			wins[i].Scale = 1
		}
		wins[i].Transform = d0.Transform
		if len(displays) > 0 {
			wins[i].OnScreen = wins[i].Rect.Intersects(d0.Rect)
		} else {
			wins[i].OnScreen = wins[i].W > 0 && wins[i].H > 0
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
	_, err := run(a.baseEnv(), 30*time.Second, "xdotool", "type", "--delay", "12", "--", text)
	return err
}

func (a *Agent) Key(combo string) error {
	if combo == "" {
		return fmt.Errorf("key: пустой combo")
	}
	_, err := run(a.baseEnv(), 10*time.Second, "xdotool", "key", "--", combo)
	return err
}

func (a *Agent) agentDesktop(timeout time.Duration, args ...string) (any, error) {
	env, err := a.semanticEnv()
	if err != nil {
		return nil, err
	}
	out, err := run(env, timeout, "agent-desktop", args...)
	var v any
	if jerr := json.Unmarshal(out, &v); jerr == nil {
		// agent-desktop печатает ошибку JSON'ом и выходит с кодом 1: без разбора
		// остаётся бесполезное «exit status 1».
		if m, ok := v.(map[string]any); ok {
			if okv, _ := m["ok"].(bool); !okv {
				if e, _ := m["error"].(map[string]any); e != nil {
					return nil, fmt.Errorf("agent-desktop %s: %v: %v", strings.Join(args, " "), e["code"], e["message"])
				}
			}
		}
		if err == nil {
			return v, nil
		}
	}
	if err != nil {
		return nil, err
	}
	return string(out), nil
}

// resolveApp приводит имя к тому, что знает agent-desktop: list-apps отдаёт
// имена вида ".zenity-wrapped", а агент зовёт приложение "zenity".
func (a *Agent) resolveApp(query string) string {
	if query == "" {
		return ""
	}
	v, err := a.agentDesktop(5*time.Second, "list-apps")
	if err != nil {
		return query
	}
	data, _ := unwrap(v).(map[string]any)
	apps, _ := data["apps"].([]any)
	names := make([]string, 0, len(apps))
	for _, it := range apps {
		if m, ok := it.(map[string]any); ok {
			if n, ok := m["name"].(string); ok {
				names = append(names, n)
			}
		}
	}
	for _, n := range names {
		if strings.EqualFold(n, query) {
			return n
		}
	}
	q := strings.ToLower(query)
	for _, n := range names {
		if strings.Contains(strings.ToLower(n), q) {
			return n
		}
	}
	return query
}

func (a *Agent) Snapshot(app string) (any, error) {
	app = a.resolveApp(app)
	args := []string{"snapshot", "--compact"}
	if app != "" {
		args = append(args, "--app", app)
	}
	v, err := a.agentDesktop(15*time.Second, args...)
	if err != nil {
		return nil, err
	}
	return unwrap(v), nil
}

func (a *Agent) Find(app, role, name, text string) (any, error) {
	app = a.resolveApp(app)
	args := []string{"find"}
	if app != "" {
		args = append(args, "--app", app)
	}
	if role != "" {
		args = append(args, "--role", role)
	}
	if name != "" {
		args = append(args, "--name", name)
	}
	if text != "" {
		args = append(args, "--text", text)
	}
	v, err := a.agentDesktop(15*time.Second, args...)
	if err != nil {
		return nil, err
	}
	return unwrap(v), nil
}

// Apps — приложения с деревом доступности на :99.
func (a *Agent) Apps() (any, error) {
	v, err := a.agentDesktop(5*time.Second, "list-apps")
	if err != nil {
		return nil, err
	}
	return unwrap(v), nil
}

// Launch запускает программу на :99 с окружением экрана (своя dbus и AT-SPI —
// без них приложение не попадёт в дерево доступности). Вывод — в лог.
func (a *Agent) Launch(name string, args []string) (int, error) {
	if strings.TrimSpace(name) == "" {
		return 0, fmt.Errorf("launch: пустая команда")
	}
	logPath := filepath.Join(cacheDir(), "launch.log")
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return 0, fmt.Errorf("launch: %w", err)
	}
	defer f.Close()
	env, err := a.semanticEnv()
	if err != nil {
		return 0, err
	}
	cmd := exec.Command(name, args...)
	cmd.Env = env
	cmd.Stdout, cmd.Stderr = f, f
	// Своя сессия: процесс переживает вызов инструмента и не ловит сигналы MCP.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return 0, fmt.Errorf("launch %s: %w", name, err)
	}
	pid := cmd.Process.Pid
	if err := cmd.Process.Release(); err != nil {
		return pid, nil
	}
	return pid, nil
}

func (a *Agent) ClickRef(ref string) error {
	_, err := a.agentDesktop(15*time.Second, "click", ref)
	return err
}

func (a *Agent) SetValue(ref, value string) error {
	_, err := a.agentDesktop(15*time.Second, "set-value", ref, value)
	return err
}

// unwrap достаёт поле data из ответа agent-desktop ({"ok":true,"data":...}),
// при ошибке возвращает сам ответ как есть.
func unwrap(v any) any {
	m, ok := v.(map[string]any)
	if !ok {
		return v
	}
	if okv, _ := m["ok"].(bool); okv {
		if data, has := m["data"]; has {
			return data
		}
	}
	return v
}
