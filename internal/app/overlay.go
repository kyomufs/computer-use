package app

import (
	"github.com/kyomufs/computer-use/internal/overlay"
	"github.com/kyomufs/computer-use/internal/screen"
)

// displayRect возвращает логический прямоугольник монитора.
func displayRect(d screen.Display) screen.Rect {
	if d.Rect.W > 0 && d.Rect.H > 0 {
		return d.Rect
	}
	return screen.Rect{X: d.X, Y: d.Y, W: d.Width, H: d.Height}
}

// pickDisplay выбирает монитор для плашки: focused, затем primary, затем первый
// с ненулевым размером.
func pickDisplay(ds []screen.Display) (screen.Display, bool) {
	for _, d := range ds {
		if d.Focused && displayRect(d).W > 0 && displayRect(d).H > 0 {
			return d, true
		}
	}
	for _, d := range ds {
		if d.Primary && displayRect(d).W > 0 && displayRect(d).H > 0 {
			return d, true
		}
	}
	for _, d := range ds {
		if displayRect(d).W > 0 && displayRect(d).H > 0 {
			return d, true
		}
	}
	return screen.Display{}, false
}

// displayForPoint находит монитор, содержащий глобальную логическую точку.
func displayForPoint(ds []screen.Display, x, y int) (screen.Display, bool) {
	for _, d := range ds {
		r := displayRect(d)
		if r.W <= 0 || r.H <= 0 {
			continue
		}
		if x >= r.X && x < r.X+r.W && y >= r.Y && y < r.Y+r.H {
			return d, true
		}
	}
	return screen.Display{}, false
}

// overlayActivity продлевает плашку «агент управляет ПК» для screen=user.
// Ошибки получения списка мониторов не мешают действию: плашка просто будет
// показана оверлеем на основном выходе.
func (a *App) overlayActivity(scr string) {
	if a.Overlay == nil || scr != "user" || a.User == nil {
		return
	}
	mon := ""
	if ds, err := a.User.Displays(); err == nil {
		if d, ok := pickDisplay(ds); ok {
			mon = d.Name
		}
	}
	a.Overlay.Active(mon)
}

// overlayHalo публикует точку действия (глобальные логические координаты) на
// том мониторе, которому она принадлежит. Точка вне всех мониторов пропускается.
func (a *App) overlayHalo(scr, kind string, gx, gy int) {
	if a.Overlay == nil || scr != "user" || a.User == nil {
		return
	}
	ds, err := a.User.Displays()
	if err != nil {
		return
	}
	d, ok := displayForPoint(ds, gx, gy)
	if !ok {
		return
	}
	r := displayRect(d)
	a.Overlay.Action(d.Name, kind, gx-r.X, gy-r.Y)
}

// OverlayDisabled — включена ли запись событий оверлея в окружении.
func OverlayDisabled() bool { return overlay.Disabled() }
