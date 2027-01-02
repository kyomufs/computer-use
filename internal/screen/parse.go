package screen

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// normalizeXID приводит X11 window id к виду 0x%08x, чтобы id из wmctrl,
// xdotool и _NET_CLIENT_LIST_STACKING совпадали.
func normalizeXID(id string) string {
	v, err := strconv.ParseUint(strings.TrimPrefix(strings.ToLower(strings.TrimSpace(id)), "0x"), 16, 64)
	if err != nil {
		return strings.TrimSpace(id)
	}
	return fmt.Sprintf("0x%08x", v)
}

// XIDEqual сравнивает id окон с нормализацией формата 0x... .
func XIDEqual(a, b string) bool {
	return normalizeXID(a) == normalizeXID(b)
}

// parseWmctrlList разбирает `wmctrl -lpGx`:
// id desktop pid x y w h class host title...
func parseWmctrlList(out []byte) []Window {
	wins := []Window{}
	for _, ln := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if strings.TrimSpace(ln) == "" {
			continue
		}
		f := strings.Fields(ln)
		if len(f) < 9 {
			continue
		}
		x, _ := strconv.Atoi(f[3])
		y, _ := strconv.Atoi(f[4])
		w, _ := strconv.Atoi(f[5])
		h, _ := strconv.Atoi(f[6])
		pid, _ := strconv.Atoi(f[2])
		title := strings.Join(f[9:], " ")
		win := Window{
			ID:        normalizeXID(f[0]),
			App:       f[7],
			Title:     title,
			Workspace: f[1],
			X:         x, Y: y, W: w, H: h,
			Rect:    Rect{X: x, Y: y, W: w, H: h},
			PID:     pid,
			Visible: true,
		}
		wins = append(wins, win)
	}
	return wins
}

// parseActiveDesktop возвращает номер активного рабочего стола из `wmctrl -d`
// (строка со звёздочкой в поле состояния).
func parseActiveDesktop(out []byte) string {
	for _, ln := range strings.Split(string(out), "\n") {
		f := strings.Fields(ln)
		if len(f) >= 2 && f[1] == "*" {
			return f[0]
		}
	}
	return ""
}

// parseXdotoolGeometry разбирает `xdotool getwindowgeometry --shell <id>`.
// В отличие от `wmctrl -lG`, xdotool возвращает реальные координаты клиента
// (wmctrl на Openbox прибавляет к Y высоту декорации).
func parseXdotoolGeometry(out []byte) (Rect, bool) {
	var r Rect
	seen := 0
	for _, ln := range strings.Split(string(out), "\n") {
		kv := strings.SplitN(strings.TrimSpace(ln), "=", 2)
		if len(kv) != 2 {
			continue
		}
		n, err := strconv.Atoi(strings.TrimSpace(kv[1]))
		if err != nil {
			continue
		}
		switch kv[0] {
		case "X":
			r.X = n
			seen++
		case "Y":
			r.Y = n
			seen++
		case "WIDTH":
			r.W = n
			seen++
		case "HEIGHT":
			r.H = n
			seen++
		}
	}
	if seen != 4 || r.W <= 0 || r.H <= 0 {
		return Rect{}, false
	}
	return r, true
}

// parseStackingOrder достаёт window id из вывода
// `xprop -root _NET_CLIENT_LIST_STACKING` (порядок снизу вверх).
func parseStackingOrder(out []byte) []string {
	re := regexp.MustCompile(`0x[0-9a-fA-F]+`)
	var ids []string
	for _, m := range re.FindAllString(string(out), -1) {
		ids = append(ids, normalizeXID(m))
	}
	return ids
}

// parseXdpyinfoDisplays разбирает `xdpyinfo` для Xvfb :99 (один экран).
func parseXdpyinfoDisplays(out []byte) ([]Display, error) {
	re := regexp.MustCompile(`(?m)^\s*dimensions:\s+(\d+)x(\d+)\s+pixels`)
	m := re.FindSubmatch(out)
	if len(m) != 3 {
		return nil, fmt.Errorf("xdpyinfo: не найдены dimensions")
	}
	w, _ := strconv.Atoi(string(m[1]))
	h, _ := strconv.Atoi(string(m[2]))
	if w <= 0 || h <= 0 {
		return nil, fmt.Errorf("xdpyinfo: некорректные dimensions %dx%d", w, h)
	}
	return []Display{{
		ID: 0, Name: "screen0", Rect: Rect{X: 0, Y: 0, W: w, H: h},
		X: 0, Y: 0, Width: w, Height: h,
		PhysicalWidth: w, PhysicalHeight: h,
		Scale: 1, Transform: 0, Primary: true, Focused: true,
	}}, nil
}

// logicalDisplaySize переводит физический режим монитора в логический размер
// с учётом scale и transform (transform 1/3/5/7 меняет ширину и высоту местами).
func logicalDisplaySize(physW, physH int, scale float64, transform int) (int, int) {
	if scale <= 0 {
		scale = 1
	}
	w := int(math.Round(float64(physW) / scale))
	h := int(math.Round(float64(physH) / scale))
	if transform%2 != 0 {
		w, h = h, w
	}
	return w, h
}

// parseHyprlandMonitors разбирает `hyprctl monitors -j`.
func parseHyprlandMonitors(out []byte) ([]Display, error) {
	var raw []struct {
		ID          int     `json:"id"`
		Name        string  `json:"name"`
		Description string  `json:"description"`
		Width       int     `json:"width"`
		Height      int     `json:"height"`
		X           int     `json:"x"`
		Y           int     `json:"y"`
		Scale       float64 `json:"scale"`
		Transform   int     `json:"transform"`
		Focused     bool    `json:"focused"`
		Disabled    bool    `json:"disabled"`
	}
	if err := json.Unmarshal(out, &raw); err != nil {
		return nil, fmt.Errorf("hyprctl monitors -j: %w", err)
	}
	displays := make([]Display, 0, len(raw))
	for _, r := range raw {
		if r.Disabled {
			continue
		}
		scale := r.Scale
		if scale <= 0 {
			scale = 1
		}
		lw, lh := logicalDisplaySize(r.Width, r.Height, scale, r.Transform)
		displays = append(displays, Display{
			ID: r.ID, Name: r.Name, Description: r.Description,
			Rect: Rect{X: r.X, Y: r.Y, W: lw, H: lh},
			X:    r.X, Y: r.Y, Width: lw, Height: lh,
			PhysicalWidth: r.Width, PhysicalHeight: r.Height,
			Scale: scale, Transform: r.Transform, Focused: r.Focused,
		})
	}
	return displays, nil
}

// parseHyprlandClients разбирает `hyprctl clients -j` и добавляет
// z_hint/focus_history + геометрическое перекрытие.
func parseHyprlandClients(out []byte, monitors []Display) ([]Window, error) {
	var raw []struct {
		Address   string `json:"address"`
		Mapped    bool   `json:"mapped"`
		Hidden    bool   `json:"hidden"`
		Visible   bool   `json:"visible"`
		Class     string `json:"class"`
		Title     string `json:"title"`
		At        []int  `json:"at"`
		Size      []int  `json:"size"`
		Workspace struct {
			Name string `json:"name"`
		} `json:"workspace"`
		Floating       bool `json:"floating"`
		Fullscreen     int  `json:"fullscreen"`
		Monitor        int  `json:"monitor"`
		PID            int  `json:"pid"`
		FocusHistoryID int  `json:"focusHistoryID"`
	}
	if err := json.Unmarshal(out, &raw); err != nil {
		return nil, fmt.Errorf("hyprctl clients -j: %w", err)
	}
	monByID := make(map[int]Display, len(monitors))
	for _, m := range monitors {
		monByID[m.ID] = m
	}
	wins := make([]Window, 0, len(raw))
	orderIdx := make([]int, 0, len(raw))
	for i, r := range raw {
		x, y, w, h := 0, 0, 0, 0
		if len(r.At) == 2 {
			x, y = r.At[0], r.At[1]
		}
		if len(r.Size) == 2 {
			w, h = r.Size[0], r.Size[1]
		}
		m, hasMon := monByID[r.Monitor]
		win := Window{
			ID: r.Address, App: r.Class, Title: r.Title,
			Workspace: r.Workspace.Name,
			X:         x, Y: y, W: w, H: h,
			Rect:              Rect{X: x, Y: y, W: w, H: h},
			Focused:           r.FocusHistoryID == 0,
			DisplayID:         r.Monitor,
			OnScreen:          r.Visible && r.Mapped && !r.Hidden,
			OnActiveWorkspace: r.Visible && r.Mapped && !r.Hidden,
			Visible:           r.Mapped && !r.Hidden,
			Minimized:         !r.Mapped || r.Hidden,
			Floating:          r.Floating,
			Fullscreen:        r.Fullscreen != 0,
			PID:               r.PID,
			ZHint:             r.FocusHistoryID,
			ZSource:           "focus_history",
		}
		if hasMon {
			win.Monitor = m.Name
			win.Scale = m.Scale
			win.Transform = m.Transform
		}
		wins = append(wins, win)
		orderIdx = append(orderIdx, i)
	}
	// focusHistoryID 0 — самый недавний (предположительно верхний).
	// Для геометрического перекрытия строим порядок снизу вверх: большие id первыми.
	sort.SliceStable(orderIdx, func(i, j int) bool {
		return raw[orderIdx[i]].FocusHistoryID > raw[orderIdx[j]].FocusHistoryID
	})
	order := make([]string, 0, len(orderIdx))
	for _, i := range orderIdx {
		order = append(order, raw[i].Address)
	}
	return annotateStacking(wins, order, "focus_history", true), nil
}

// annotateStacking проставляет z_hint/z_source и вычисляет occluded_by
// по порядку снизу вверх (orderBottomToTop). Если preserveHint=true, z_hint
// уже заполнен (focusHistoryID); иначе z_hint = ранг сверху (0 — верхнее).
func annotateStacking(wins []Window, orderBottomToTop []string, source string, preserveHint bool) []Window {
	idxByID := make(map[string]int, len(wins))
	for i, w := range wins {
		idxByID[w.ID] = i
	}
	full := make([]string, 0, len(wins))
	seen := make(map[string]bool, len(wins))
	for _, id := range orderBottomToTop {
		if _, ok := idxByID[id]; ok && !seen[id] {
			full = append(full, id)
			seen[id] = true
		}
	}
	for _, w := range wins {
		if !seen[w.ID] {
			full = append(full, w.ID)
			seen[w.ID] = true
		}
	}
	pos := make(map[string]int, len(full))
	for i, id := range full {
		pos[id] = i
	}
	for i := range wins {
		p, ok := pos[wins[i].ID]
		if !ok {
			continue
		}
		if !preserveHint {
			wins[i].ZHint = len(full) - 1 - p
		}
		wins[i].ZSource = source
		wins[i].OccludedBy = []string{}
		if !wins[i].OnScreen {
			continue
		}
		occ := []string{}
		for q := p + 1; q < len(full); q++ {
			ci, ok := idxByID[full[q]]
			if !ok {
				continue
			}
			cand := wins[ci]
			if !cand.OnScreen || !cand.Visible {
				continue
			}
			if wins[i].Rect.Intersects(cand.Rect) {
				occ = append(occ, cand.ID)
			}
		}
		wins[i].OccludedBy = occ
	}
	return wins
}
