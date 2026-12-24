package app

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/kyomufs/computer-use/internal/policy"
	"github.com/kyomufs/computer-use/internal/screen"
)

func newInputApp(fake *fakeBackend) *App {
	return &App{
		User:  fake,
		Agent: fake,
		Pol:   policy.Policy{User: policy.Full, Agent: policy.Full},
	}
}

func inputFixture() []screen.Window {
	return []screen.Window{
		{ID: "0x00000001", App: "kitty", Title: "Terminal — zsh", X: 0, Y: 0, W: 800, H: 600, Visible: true, OnScreen: true},
		{ID: "0x00000002", App: "zen", Title: "GitHub — Zen", X: 100, Y: 50, W: 800, H: 600, Visible: true, OnScreen: true},
		{ID: "0x00000010", App: "kitty", Title: "Editor", X: 100, Y: 50, W: 200, H: 100, Visible: true, OnScreen: true},
	}
}

func TestFocusWindowTool(t *testing.T) {
	fake := &fakeBackend{wins: inputFixture(), active: "0x00000002"}
	a := newInputApp(fake)

	res, err := a.RunTool("focus_window", map[string]any{"screen": "agent", "title": "terminal"})
	if err != nil {
		t.Fatalf("focus by title: %v", err)
	}
	if len(fake.focusCalls) != 1 || fake.focusCalls[0] != "0x00000001" {
		t.Fatalf("focus calls: %v", fake.focusCalls)
	}
	if fake.active != "0x00000001" {
		t.Fatalf("active: %s", fake.active)
	}
	data, ok := res.Data.(map[string]any)
	if !ok {
		t.Fatalf("data type %T", res.Data)
	}
	if w, ok := data["window"].(screen.Window); !ok || w.ID != "0x00000001" {
		t.Fatalf("data window: %#v", data["window"])
	}
	if !strings.Contains(res.Text, `"window_id"`) && !strings.Contains(res.Text, "Terminal") {
		t.Fatalf("text missing window: %s", res.Text)
	}

	if _, err := a.RunTool("focus_window", map[string]any{"screen": "agent", "app": "zen"}); err != nil {
		t.Fatalf("focus by app: %v", err)
	}
	if _, err := a.RunTool("focus_window", map[string]any{"screen": "agent", "window_id": "0x10"}); err != nil {
		t.Fatalf("focus by id: %v", err)
	}
	if _, err := a.RunTool("focus", map[string]any{"screen": "agent", "id": "0x00000002"}); err != nil {
		t.Fatalf("legacy focus: %v", err)
	}
	want := []string{"0x00000001", "0x00000002", "0x00000010", "0x00000002"}
	if len(fake.focusCalls) != len(want) {
		t.Fatalf("focus calls %v, want %v", fake.focusCalls, want)
	}
	for i := range want {
		if fake.focusCalls[i] != want[i] {
			t.Fatalf("focus calls %v, want %v", fake.focusCalls, want)
		}
	}

	before := len(fake.focusCalls)
	if _, err := a.RunTool("focus_window", map[string]any{"screen": "agent"}); !errors.Is(err, screen.ErrInvalidArgument) {
		t.Fatalf("empty selector: %v", err)
	}
	if _, err := a.RunTool("focus_window", map[string]any{"screen": "agent", "title": "x", "app": "y"}); !errors.Is(err, screen.ErrInvalidArgument) {
		t.Fatalf("two selectors: %v", err)
	}
	if _, err := a.RunTool("focus_window", map[string]any{"screen": "agent", "title": "missing"}); !errors.Is(err, screen.ErrWindowNotFound) {
		t.Fatalf("missing title: %v", err)
	}
	if _, err := a.RunTool("focus_window", map[string]any{"screen": "agent", "app": "kitty"}); !errors.Is(err, screen.ErrAmbiguousWindow) {
		t.Fatalf("ambiguous app: %v", err)
	}
	if len(fake.focusCalls) != before {
		t.Fatalf("failed calls must not focus: %v", fake.focusCalls)
	}
}

func TestFocusVerificationErrors(t *testing.T) {
	old := focusWait
	focusWait = 5 * time.Millisecond
	t.Cleanup(func() { focusWait = old })

	t.Run("mismatch", func(t *testing.T) {
		fake := &fakeBackend{wins: inputFixture(), active: "0x00000001", noAutoActivate: true}
		a := newInputApp(fake)
		_, err := a.RunTool("focus_window", map[string]any{"screen": "agent", "window_id": "0x00000010"})
		if !errors.Is(err, screen.ErrFocusMismatch) {
			t.Fatalf("want FOCUS_MISMATCH, got %v", err)
		}
		if len(fake.focusCalls) != 1 {
			t.Fatalf("focus calls: %v", fake.focusCalls)
		}
	})

	t.Run("focus command fails", func(t *testing.T) {
		fake := &fakeBackend{wins: inputFixture(), active: "0x00000001", focusErr: errors.New("wmctrl failed")}
		a := newInputApp(fake)
		_, err := a.RunTool("focus_window", map[string]any{"screen": "agent", "window_id": "0x00000010"})
		if !errors.Is(err, screen.ErrFocusFailed) {
			t.Fatalf("want FOCUS_FAILED, got %v", err)
		}
	})

	t.Run("active query fails", func(t *testing.T) {
		fake := &fakeBackend{wins: inputFixture(), activeErr: errors.New("hyprctl failed")}
		a := newInputApp(fake)
		_, err := a.RunTool("focus_window", map[string]any{"screen": "agent", "window_id": "0x00000010"})
		if !errors.Is(err, screen.ErrFocusFailed) {
			t.Fatalf("want FOCUS_FAILED, got %v", err)
		}
	})
}

func TestWindowRelativeClick(t *testing.T) {
	fake := &fakeBackend{wins: inputFixture(), active: "0x00000010"}
	a := newInputApp(fake)

	if _, err := a.RunTool("click", map[string]any{
		"screen": "agent", "window_id": "0x00000010", "x": 10, "y": 20, "button": "right",
	}); err != nil {
		t.Fatalf("relative click: %v", err)
	}
	if len(fake.focusCalls) != 0 {
		t.Fatalf("already active must not focus: %v", fake.focusCalls)
	}
	if len(fake.clickCalls) != 1 || fake.clickCalls[0] != (fakeClick{110, 70, "right"}) {
		t.Fatalf("click calls: %+v", fake.clickCalls)
	}

	fake.clickCalls = nil
	fake.active = "0x00000001"
	if _, err := a.RunTool("click", map[string]any{
		"screen": "agent", "window_id": "0x00000010", "x": 0, "y": 0,
	}); err != nil {
		t.Fatalf("relative click with focus: %v", err)
	}
	if len(fake.focusCalls) != 1 || fake.focusCalls[0] != "0x00000010" {
		t.Fatalf("focus calls: %v", fake.focusCalls)
	}
	if len(fake.clickCalls) != 1 || fake.clickCalls[0] != (fakeClick{100, 50, "left"}) {
		t.Fatalf("click calls: %+v", fake.clickCalls)
	}

	fake.clickCalls = nil
	fake.focusCalls = nil
	if _, err := a.RunTool("click", map[string]any{
		"screen": "agent", "window_id": "0x00000010", "x": 200, "y": 10,
	}); !errors.Is(err, screen.ErrOutOfBounds) {
		t.Fatalf("want OUT_OF_BOUNDS, got %v", err)
	}
	if len(fake.clickCalls) != 0 || len(fake.focusCalls) != 0 {
		t.Fatalf("out-of-bounds click must not focus/click: %v %v", fake.focusCalls, fake.clickCalls)
	}

	if _, err := a.RunTool("click", map[string]any{
		"screen": "agent", "window_id": "0xdead", "x": 0, "y": 0,
	}); !errors.Is(err, screen.ErrWindowNotFound) {
		t.Fatalf("missing window: %v", err)
	}
	if _, err := a.RunTool("click", map[string]any{
		"screen": "agent", "window_id": "0x00000010", "x": 1.5, "y": 0,
	}); !errors.Is(err, screen.ErrInvalidArgument) {
		t.Fatalf("non-integer x: %v", err)
	}
	if _, err := a.RunTool("click", map[string]any{
		"screen": "agent", "window_id": "0x00000010", "x": 0, "y": 0, "button": "side",
	}); !errors.Is(err, screen.ErrInvalidArgument) {
		t.Fatalf("bad button: %v", err)
	}

	t.Run("hidden window", func(t *testing.T) {
		fake := &fakeBackend{wins: inputFixture(), active: "0x00000010"}
		fake.wins[2].Visible = false
		a := newInputApp(fake)
		if _, err := a.RunTool("click", map[string]any{
			"screen": "agent", "window_id": "0x00000010", "x": 1, "y": 1,
		}); !errors.Is(err, screen.ErrWindowNotVisible) {
			t.Fatalf("want WINDOW_NOT_VISIBLE, got %v", err)
		}
		if len(fake.clickCalls) != 0 || len(fake.focusCalls) != 0 {
			t.Fatalf("hidden click must not focus/click")
		}
	})

	t.Run("focus mismatch aborts input", func(t *testing.T) {
		old := focusWait
		focusWait = 5 * time.Millisecond
		t.Cleanup(func() { focusWait = old })
		fake := &fakeBackend{wins: inputFixture(), active: "0x00000001", noAutoActivate: true}
		a := newInputApp(fake)
		if _, err := a.RunTool("click", map[string]any{
			"screen": "agent", "window_id": "0x00000010", "x": 1, "y": 1,
		}); !errors.Is(err, screen.ErrFocusMismatch) {
			t.Fatalf("want FOCUS_MISMATCH, got %v", err)
		}
		if len(fake.clickCalls) != 0 {
			t.Fatalf("clicked despite focus mismatch: %+v", fake.clickCalls)
		}
	})
}

func TestWindowRelativeDragScrollTypeKey(t *testing.T) {
	fake := &fakeBackend{wins: inputFixture(), active: "0x00000010"}
	a := newInputApp(fake)

	if _, err := a.RunTool("drag", map[string]any{
		"screen": "agent", "window_id": "0x00000010", "x1": 1, "y1": 2, "x2": 3, "y2": 4,
	}); err != nil {
		t.Fatalf("relative drag: %v", err)
	}
	if len(fake.dragCalls) != 1 || fake.dragCalls[0] != (fakeDrag{101, 52, 103, 54}) {
		t.Fatalf("drag calls: %+v", fake.dragCalls)
	}
	fake.dragCalls = nil
	if _, err := a.RunTool("drag", map[string]any{
		"screen": "agent", "window_id": "0x00000010", "x1": 1, "y1": 2, "x2": 3, "y2": 100,
	}); !errors.Is(err, screen.ErrOutOfBounds) {
		t.Fatalf("drag OOB: %v", err)
	}
	if len(fake.dragCalls) != 0 {
		t.Fatalf("drag called with OOB coords: %+v", fake.dragCalls)
	}

	// scroll с window_id без x,y — центр окна.
	if _, err := a.RunTool("scroll", map[string]any{
		"screen": "agent", "window_id": "0x00000010", "dy": -3,
	}); err != nil {
		t.Fatalf("scroll window center: %v", err)
	}
	if len(fake.moveCalls) != 1 || fake.moveCalls[0] != [2]int{200, 100} {
		t.Fatalf("move calls: %v", fake.moveCalls)
	}
	if len(fake.scrollCalls) != 1 || fake.scrollCalls[0] != (fakeScroll{0, -3}) {
		t.Fatalf("scroll calls: %+v", fake.scrollCalls)
	}

	// scroll с window_id и явными относительными x,y + автофокус.
	fake.moveCalls, fake.scrollCalls, fake.focusCalls = nil, nil, nil
	fake.active = "0x00000001"
	if _, err := a.RunTool("scroll", map[string]any{
		"screen": "agent", "window_id": "0x00000010", "dx": 2, "dy": 1, "x": 5, "y": 7,
	}); err != nil {
		t.Fatalf("scroll relative point: %v", err)
	}
	if len(fake.focusCalls) != 1 || fake.focusCalls[0] != "0x00000010" {
		t.Fatalf("focus calls: %v", fake.focusCalls)
	}
	if len(fake.moveCalls) != 1 || fake.moveCalls[0] != [2]int{105, 57} {
		t.Fatalf("move calls: %v", fake.moveCalls)
	}
	if len(fake.scrollCalls) != 1 || fake.scrollCalls[0] != (fakeScroll{2, 1}) {
		t.Fatalf("scroll calls: %+v", fake.scrollCalls)
	}

	fake.moveCalls, fake.scrollCalls, fake.focusCalls = nil, nil, nil
	if _, err := a.RunTool("scroll", map[string]any{
		"screen": "agent", "window_id": "0x00000010", "dy": 1, "x": 200, "y": 1,
	}); !errors.Is(err, screen.ErrOutOfBounds) {
		t.Fatalf("scroll OOB: %v", err)
	}
	if len(fake.moveCalls) != 0 || len(fake.scrollCalls) != 0 || len(fake.focusCalls) != 0 {
		t.Fatalf("OOB scroll must not focus/move/scroll")
	}

	// scroll без window_id: x,y — глобальная позиция.
	fake.moveCalls, fake.scrollCalls, fake.focusCalls = nil, nil, nil
	fake.active = "0x00000001"
	if _, err := a.RunTool("scroll", map[string]any{
		"screen": "agent", "dx": 0, "dy": 4, "x": 300, "y": 400,
	}); err != nil {
		t.Fatalf("global scroll with position: %v", err)
	}
	if len(fake.moveCalls) != 1 || fake.moveCalls[0] != [2]int{300, 400} {
		t.Fatalf("move calls: %v", fake.moveCalls)
	}
	if len(fake.scrollCalls) != 1 || fake.scrollCalls[0] != (fakeScroll{0, 4}) {
		t.Fatalf("scroll calls: %+v", fake.scrollCalls)
	}
	if len(fake.focusCalls) != 0 {
		t.Fatalf("global scroll must not focus: %v", fake.focusCalls)
	}

	fake.moveCalls, fake.scrollCalls = nil, nil
	if _, err := a.RunTool("scroll", map[string]any{"screen": "agent", "dy": 1}); err != nil {
		t.Fatalf("global scroll at pointer: %v", err)
	}
	if len(fake.moveCalls) != 0 || len(fake.scrollCalls) != 1 {
		t.Fatalf("scroll at pointer: move %v scroll %+v", fake.moveCalls, fake.scrollCalls)
	}
	fake.scrollCalls = nil
	if _, err := a.RunTool("scroll", map[string]any{"screen": "agent", "x": 10, "dy": 1}); !errors.Is(err, screen.ErrInvalidArgument) {
		t.Fatalf("scroll x without y: %v", err)
	}
	if len(fake.scrollCalls) != 0 || len(fake.moveCalls) != 0 {
		t.Fatalf("invalid scroll must not call backend")
	}

	// type/key с window_id: автофокус и проверка.
	fake.focusCalls = nil
	fake.active = "0x00000001"
	if _, err := a.RunTool("type", map[string]any{
		"screen": "agent", "window_id": "0x00000010", "text": "hi",
	}); err != nil {
		t.Fatalf("type: %v", err)
	}
	if len(fake.focusCalls) != 1 || fake.focusCalls[0] != "0x00000010" || len(fake.typeCalls) != 1 || fake.typeCalls[0] != "hi" {
		t.Fatalf("type calls: focus %v type %v", fake.focusCalls, fake.typeCalls)
	}

	fake.focusCalls = nil
	fake.active = "0x00000001"
	if _, err := a.RunTool("key", map[string]any{
		"screen": "agent", "window_id": "0x00000010", "combo": "Return",
	}); err != nil {
		t.Fatalf("key: %v", err)
	}
	if len(fake.focusCalls) != 1 || fake.focusCalls[0] != "0x00000010" || len(fake.keyCalls) != 1 || fake.keyCalls[0] != "Return" {
		t.Fatalf("key calls: focus %v key %v", fake.focusCalls, fake.keyCalls)
	}

	fake.focusCalls = nil
	if _, err := a.RunTool("type", map[string]any{"screen": "agent", "text": "plain"}); err != nil {
		t.Fatalf("type global: %v", err)
	}
	if len(fake.focusCalls) != 0 || len(fake.typeCalls) != 2 || fake.typeCalls[1] != "plain" {
		t.Fatalf("global type: focus %v type %v", fake.focusCalls, fake.typeCalls)
	}

	fake.typeCalls = nil
	fake.wins[2].Visible = false
	if _, err := a.RunTool("type", map[string]any{
		"screen": "agent", "window_id": "0x00000010", "text": "x",
	}); !errors.Is(err, screen.ErrWindowNotVisible) {
		t.Fatalf("type hidden window: %v", err)
	}
	if len(fake.typeCalls) != 0 {
		t.Fatalf("typed into hidden window: %v", fake.typeCalls)
	}
}
