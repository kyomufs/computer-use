package screen

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// layoutSwitch — переключение одной клавиатуры Hyprland на US-раскладку и обратно.
type layoutSwitch struct {
	Name string
	From int
	To   int
}

// usLayoutSwitches разбирает `hyprctl -j devices` и возвращает клавиатуры,
// которые сейчас не на US-раскладке. Если в списке раскладок клавиатуры нет us,
// возвращается ошибка: иначе ydotool напечатал бы кириллицу вместо ASCII.
func usLayoutSwitches(raw []byte) ([]layoutSwitch, error) {
	var devices struct {
		Keyboards []struct {
			Name              string `json:"name"`
			Layout            string `json:"layout"`
			ActiveLayoutIndex int    `json:"active_layout_index"`
		} `json:"keyboards"`
	}
	if err := json.Unmarshal(raw, &devices); err != nil {
		return nil, fmt.Errorf("hyprctl devices: %w", err)
	}
	var out []layoutSwitch
	for _, kb := range devices.Keyboards {
		if strings.TrimSpace(kb.Layout) == "" || kb.ActiveLayoutIndex < 0 {
			continue
		}
		to := -1
		for i, part := range strings.Split(kb.Layout, ",") {
			if strings.TrimSpace(part) == "us" {
				to = i
				break
			}
		}
		if to < 0 {
			return nil, fmt.Errorf("у клавиатуры %q (%s) нет US-раскладки", kb.Name, kb.Layout)
		}
		if kb.ActiveLayoutIndex != to {
			out = append(out, layoutSwitch{Name: kb.Name, From: kb.ActiveLayoutIndex, To: to})
		}
	}
	return out, nil
}

// switchKeyLayout переключает раскладку клавиатуры через hyprctl.
func (u *User) switchKeyLayout(name string, idx int) error {
	out, err := run(u.env, 3*time.Second, "hyprctl", "switchxkblayout", name, strconv.Itoa(idx))
	if err != nil {
		return err
	}
	if got := strings.TrimSpace(string(out)); got != "ok" {
		return fmt.Errorf("hyprctl switchxkblayout %s %d: %q", name, idx, got)
	}
	return nil
}

// withUSLayout временно включает US-раскладку на клавиатурах Hyprland на время fn
// и возвращает исходные раскладки. Нужна потому, что ydotool шлёт скан-коды, а
// активная раскладка пользователя может быть русской.
func (u *User) withUSLayout(fn func() error) error {
	out, err := run(u.env, 3*time.Second, "hyprctl", "-j", "devices")
	if err != nil {
		return fmt.Errorf("ввод на :0: %w", err)
	}
	changes, err := usLayoutSwitches(out)
	if err != nil {
		return fmt.Errorf("ввод на :0: %w", err)
	}
	var applied []layoutSwitch
	restore := func() error {
		var errs []string
		for i := len(applied) - 1; i >= 0; i-- {
			c := applied[i]
			if e := u.switchKeyLayout(c.Name, c.From); e != nil {
				errs = append(errs, e.Error())
			}
		}
		if len(errs) > 0 {
			return fmt.Errorf("не удалось вернуть раскладку: %s", strings.Join(errs, "; "))
		}
		return nil
	}
	for _, c := range changes {
		if err := u.switchKeyLayout(c.Name, c.To); err != nil {
			_ = restore()
			return fmt.Errorf("переключить раскладку %q на US: %w", c.Name, err)
		}
		applied = append(applied, c)
	}
	runErr := fn()
	restErr := restore()
	if runErr != nil {
		return runErr
	}
	return restErr
}
