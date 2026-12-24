package screen

import (
	"errors"
	"strings"
	"testing"
)

func TestWindowSelectorValidate(t *testing.T) {
	for _, sel := range []WindowSelector{{}, {ID: "0x1", Title: "x"}, {ID: " ", App: " "}} {
		if err := sel.Validate(); !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("selector %+v: want INVALID_ARGUMENT, got %v", sel, err)
		}
	}
	for _, sel := range []WindowSelector{{ID: "0x1"}, {Title: "t"}, {App: "a"}} {
		if err := sel.Validate(); err != nil {
			t.Fatalf("selector %+v: %v", sel, err)
		}
	}
}

func TestResolveWindow(t *testing.T) {
	wins := []Window{
		{ID: "0x00000001", App: "kitty", Title: "Terminal — zsh"},
		{ID: "0x00000002", App: "kitty", Title: "Terminal 2 — vim"},
		{ID: "0x00000003", App: "zen", Title: "GitHub — Zen"},
		{ID: "0x00000003", App: "zen", Title: "GitHub — Zen"}, // дубль не создаёт неоднозначность
		{ID: "0x00000004", App: "org.gnome.Calculator", Title: "Калькулятор"},
	}
	cases := []struct {
		name string
		sel  WindowSelector
		id   string
		err  error
	}{
		{"id hex", WindowSelector{ID: "0x1"}, "0x00000001", nil},
		{"id canonical", WindowSelector{ID: "0x00000002"}, "0x00000002", nil},
		{"title exact unique", WindowSelector{Title: "github — zen"}, "0x00000003", nil},
		{"title substring unique", WindowSelector{Title: "vim"}, "0x00000002", nil},
		{"title ambiguous", WindowSelector{Title: "Terminal"}, "", ErrAmbiguousWindow},
		{"title missing", WindowSelector{Title: "firefox"}, "", ErrWindowNotFound},
		{"app exact ambiguous", WindowSelector{App: "kitty"}, "", ErrAmbiguousWindow},
		{"app exact unique", WindowSelector{App: "ZEN"}, "0x00000003", nil},
		{"app substring unique", WindowSelector{App: "Calculator"}, "0x00000004", nil},
		{"app substring ambiguous", WindowSelector{App: "kit"}, "", ErrAmbiguousWindow},
		{"app missing", WindowSelector{App: "no-such"}, "", ErrWindowNotFound},
		{"id missing", WindowSelector{ID: "0xdead"}, "", ErrWindowNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w, err := ResolveWindow(wins, tc.sel)
			if tc.err != nil {
				if !errors.Is(err, tc.err) {
					t.Fatalf("want %v, got %v", tc.err, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if w.ID != tc.id {
				t.Fatalf("want %s, got %s", tc.id, w.ID)
			}
		})
	}
	// Точное совпадение приоритетнее подстроки.
	exact := []Window{
		{ID: "0x00000010", Title: "Terminal"},
		{ID: "0x00000011", Title: "Terminal 1"},
		{ID: "0x00000012", Title: "Terminal 2"},
	}
	if w, err := ResolveWindow(exact, WindowSelector{Title: "terminal"}); err != nil || w.ID != "0x00000010" {
		t.Fatalf("exact title priority: %+v, %v", w, err)
	}
}

func TestGlobalPoint(t *testing.T) {
	win := &Window{ID: "0x10", X: 100, Y: 50, W: 200, H: 100}
	if gx, gy, err := GlobalPoint(win, 0, 0); err != nil || gx != 100 || gy != 50 {
		t.Fatalf("origin: %d,%d %v", gx, gy, err)
	}
	if gx, gy, err := GlobalPoint(win, 199, 99); err != nil || gx != 299 || gy != 149 {
		t.Fatalf("max corner: %d,%d %v", gx, gy, err)
	}
	for _, pt := range [][2]int{{-1, 0}, {0, -1}, {200, 0}, {0, 100}, {250, 20}} {
		if _, _, err := GlobalPoint(win, pt[0], pt[1]); !errors.Is(err, ErrOutOfBounds) {
			t.Fatalf("point %v: want OUT_OF_BOUNDS, got %v", pt, err)
		}
	}
	if gx, gy, err := GlobalPoint(nil, -5, 20); err != nil || gx != -5 || gy != 20 {
		t.Fatalf("global: %d,%d %v", gx, gy, err)
	}
}

func TestParseXdotoolID(t *testing.T) {
	cases := []struct {
		in, want string
		ok       bool
	}{
		{"14680076\n", "0x00e0000c", true},
		{"0x00e0000c", "0x00e0000c", true},
		{"0X1", "0x00000001", true},
		{"", "", false},
		{"not-a-number", "", false},
	}
	for _, tc := range cases {
		got, err := parseXdotoolID(tc.in)
		if tc.ok && (err != nil || got != tc.want) {
			t.Fatalf("%q: got %q, %v; want %q", tc.in, got, err, tc.want)
		}
		if !tc.ok && err == nil {
			t.Fatalf("%q: want error, got %q", tc.in, got)
		}
	}
}

func TestParseHyprActiveWindow(t *testing.T) {
	if id, err := parseHyprActiveWindow([]byte(`{"address":"0x643e43fad760"}`)); err != nil || id != "0x643e43fad760" {
		t.Fatalf("got %q, %v", id, err)
	}
	if _, err := parseHyprActiveWindow([]byte(`{}`)); err == nil {
		t.Fatal("empty address must fail")
	}
	if _, err := parseHyprActiveWindow([]byte(`not json`)); err == nil || !strings.Contains(err.Error(), "hyprctl activewindow") {
		t.Fatalf("invalid json: %v", err)
	}
}
