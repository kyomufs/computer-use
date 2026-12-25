package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kyomufs/computer-use/internal/overlay"
	"github.com/kyomufs/computer-use/internal/policy"
	"github.com/kyomufs/computer-use/internal/screen"
)

func overlayTestDisplays() []screen.Display {
	return []screen.Display{
		{ID: 0, Name: "DP-1", Rect: screen.Rect{W: 1920, H: 1080}, X: 0, Y: 0, Width: 1920, Height: 1080, Primary: true},
		{ID: 1, Name: "HDMI-A-1", Rect: screen.Rect{X: 1920, W: 2560, H: 1440}, X: 1920, Y: 0, Width: 2560, Height: 1440},
	}
}

// newOverlayTestApp собирает App с политикой full для :0 и :99 и publisher'ом
// во временном каталоге; оверлей не трогает реальный /run/user.
func newOverlayTestApp(t *testing.T, fake *fakeBackend) (*App, *overlay.Publisher) {
	t.Helper()
	if fake.displays == nil {
		fake.displays = overlayTestDisplays()
	}
	pub := overlay.NewPublisher(filepath.Join(t.TempDir(), "overlay.json"))
	a := &App{
		User:    fake,
		Agent:   fake,
		Overlay: pub,
		Pol:     policy.Policy{User: policy.Full, Agent: policy.Full, Leases: policy.NewLeaseManager()},
	}
	return a, pub
}

func readOverlayState(t *testing.T, pub *overlay.Publisher) overlay.State {
	t.Helper()
	data, err := os.ReadFile(pub.Path())
	if err != nil {
		t.Fatalf("read overlay state: %v", err)
	}
	var st overlay.State
	if err := json.Unmarshal(data, &st); err != nil {
		t.Fatalf("decode overlay state: %v", err)
	}
	return st
}

func TestOverlayActivityOnUserCallsOnly(t *testing.T) {
	fake := &fakeBackend{}
	a, pub := newOverlayTestApp(t, fake)
	before := time.Now().UnixMilli()

	if _, err := a.RunTool("windows", map[string]any{"screen": "user"}); err != nil {
		t.Fatalf("windows user: %v", err)
	}
	st := readOverlayState(t, pub)
	if st.Seq != 1 || st.Monitor != "DP-1" || len(st.Actions) != 0 {
		t.Fatalf("after user read: %+v", st)
	}
	if st.ActiveUntilMS < before+overlay.DefaultTTL.Milliseconds()-50 ||
		st.ActiveUntilMS > time.Now().Add(overlay.DefaultTTL+time.Second).UnixMilli() {
		t.Errorf("active_until_ms = %d out of expected TTL window", st.ActiveUntilMS)
	}

	// Экран агента (:99) не публикует события оверлея на :0.
	if _, err := a.RunTool("windows", map[string]any{"screen": "agent"}); err != nil {
		t.Fatalf("windows agent: %v", err)
	}
	if _, err := a.RunTool("click", map[string]any{"screen": "agent", "x": 10, "y": 20}); err != nil {
		t.Fatalf("click agent: %v", err)
	}
	st = readOverlayState(t, pub)
	if st.Seq != 1 || len(st.Actions) != 0 {
		t.Fatalf("agent call changed overlay state: %+v", st)
	}

	// Отказ валидации (битый аргумент) на user всё равно продлевает плашку
	// (activity пишется до запуска обработчика), но халло не создаёт.
	if _, err := a.RunTool("click", map[string]any{"screen": "user"}); err == nil {
		t.Fatal("click without coords: ожидалась ошибка")
	}
	st = readOverlayState(t, pub)
	if st.Seq != 2 || len(st.Actions) != 0 {
		t.Fatalf("after invalid user click: %+v", st)
	}
}

func TestOverlayClickDragScrollHalos(t *testing.T) {
	fake := &fakeBackend{}
	a, pub := newOverlayTestApp(t, fake)

	// Глобальный клик на user: Active (seq 1) + halo (seq 2).
	if _, err := a.RunTool("click", map[string]any{"screen": "user", "x": 100, "y": 50, "button": "right"}); err != nil {
		t.Fatalf("click user: %v", err)
	}
	st := readOverlayState(t, pub)
	if st.Seq != 2 || len(st.Actions) != 1 {
		t.Fatalf("after click: %+v", st)
	}
	act := st.Actions[0]
	if act.Kind != "click" || act.Monitor != "DP-1" || act.X != 100 || act.Y != 50 || act.DurationMS != 500 {
		t.Errorf("click halo = %+v", act)
	}
	if len(fake.clickCalls) != 1 || fake.clickCalls[0] != (fakeClick{100, 50, "right"}) {
		t.Errorf("fake clickCalls = %+v", fake.clickCalls)
	}

	// Клик вне всех мониторов: Active продлевается, halo пропускается.
	if _, err := a.RunTool("click", map[string]any{"screen": "user", "x": 9000, "y": 50}); err != nil {
		t.Fatalf("click offscreen: %v", err)
	}
	st = readOverlayState(t, pub)
	if st.Seq != 3 || len(st.Actions) != 1 {
		t.Fatalf("after offscreen click: seq=%d actions=%d, want seq=3 actions=1", st.Seq, len(st.Actions))
	}

	// Drag: Active + два halo, второй монитор (локальные координаты от 1920).
	if _, err := a.RunTool("drag", map[string]any{"screen": "user", "x1": 10, "y1": 20, "x2": 2000, "y2": 30}); err != nil {
		t.Fatalf("drag user: %v", err)
	}
	st = readOverlayState(t, pub)
	if st.Seq != 6 || len(st.Actions) != 3 {
		t.Fatalf("after drag: seq=%d actions=%d, want seq=6 actions=3", st.Seq, len(st.Actions))
	}
	d1, d2 := st.Actions[1], st.Actions[2]
	if d1.Kind != "drag" || d1.Monitor != "DP-1" || d1.X != 10 || d1.Y != 20 {
		t.Errorf("drag halo 1 = %+v", d1)
	}
	if d2.Kind != "drag" || d2.Monitor != "HDMI-A-1" || d2.X != 80 || d2.Y != 30 {
		t.Errorf("drag halo 2 = %+v (want HDMI-A-1 80,30)", d2)
	}
	if len(fake.dragCalls) != 1 || fake.dragCalls[0] != (fakeDrag{10, 20, 2000, 30}) {
		t.Errorf("fake dragCalls = %+v", fake.dragCalls)
	}

	// Scroll с глобальной точкой: Active + halo scroll.
	if _, err := a.RunTool("scroll", map[string]any{"screen": "user", "dy": -3, "x": 500, "y": 600}); err != nil {
		t.Fatalf("scroll user point: %v", err)
	}
	st = readOverlayState(t, pub)
	if st.Seq != 8 || len(st.Actions) != 4 {
		t.Fatalf("after scroll with point: seq=%d actions=%d, want seq=8 actions=4", st.Seq, len(st.Actions))
	}
	sc := st.Actions[3]
	if sc.Kind != "scroll" || sc.Monitor != "DP-1" || sc.X != 500 || sc.Y != 600 {
		t.Errorf("scroll halo = %+v", sc)
	}
	if len(fake.moveCalls) != 1 || fake.moveCalls[0] != [2]int{500, 600} {
		t.Errorf("moveCalls = %+v", fake.moveCalls)
	}

	// Scroll без точки: только Active, без halo.
	if _, err := a.RunTool("scroll", map[string]any{"screen": "user", "dy": 2}); err != nil {
		t.Fatalf("scroll user no point: %v", err)
	}
	st = readOverlayState(t, pub)
	if st.Seq != 9 || len(st.Actions) != 4 {
		t.Fatalf("after scroll without point: seq=%d actions=%d, want seq=9 actions=4", st.Seq, len(st.Actions))
	}
}

func TestOverlayWindowRelativeHalos(t *testing.T) {
	win := screen.Window{
		ID: "0x00000010", App: "demo", Title: "Demo",
		X: 200, Y: 100, W: 100, H: 50, Rect: screen.Rect{X: 200, Y: 100, W: 100, H: 50},
		OnScreen: true, Visible: true, Monitor: "DP-1",
	}
	fake := &fakeBackend{wins: []screen.Window{win}}
	a, pub := newOverlayTestApp(t, fake)

	// Клик относительно окна (10,20) → глобальные (210,120).
	if _, err := a.RunTool("click", map[string]any{
		"screen": "user", "window_id": win.ID, "x": 10, "y": 20, "confirm": true,
	}); err != nil {
		t.Fatalf("click window: %v", err)
	}
	st := readOverlayState(t, pub)
	if st.Seq != 2 || len(st.Actions) != 1 {
		t.Fatalf("after window click: %+v", st)
	}
	if act := st.Actions[0]; act.Kind != "click" || act.X != 210 || act.Y != 120 || act.Monitor != "DP-1" {
		t.Errorf("window click halo = %+v", act)
	}
	if len(fake.clickCalls) != 1 || fake.clickCalls[0] != (fakeClick{210, 120, "left"}) {
		t.Errorf("fake clickCalls = %+v", fake.clickCalls)
	}

	// Drag относительно окна: (1,1)→(50,40) → (201,101)→(250,140).
	if _, err := a.RunTool("drag", map[string]any{
		"screen": "user", "window_id": win.ID, "x1": 1, "y1": 1, "x2": 50, "y2": 40,
	}); err != nil {
		t.Fatalf("drag window: %v", err)
	}
	st = readOverlayState(t, pub)
	if st.Seq != 5 || len(st.Actions) != 3 {
		t.Fatalf("after window drag: seq=%d actions=%d", st.Seq, len(st.Actions))
	}
	if a1, a2 := st.Actions[1], st.Actions[2]; a1.X != 201 || a1.Y != 101 || a2.X != 250 || a2.Y != 140 {
		t.Errorf("window drag halos = %+v / %+v", a1, a2)
	}

	// Scroll в окне без координат: центр (50,25) → (250,125).
	if _, err := a.RunTool("scroll", map[string]any{
		"screen": "user", "window_id": win.ID, "dy": -1,
	}); err != nil {
		t.Fatalf("scroll window: %v", err)
	}
	st = readOverlayState(t, pub)
	if st.Seq != 7 || len(st.Actions) != 4 {
		t.Fatalf("after window scroll: seq=%d actions=%d", st.Seq, len(st.Actions))
	}
	if act := st.Actions[3]; act.Kind != "scroll" || act.X != 250 || act.Y != 125 {
		t.Errorf("window scroll halo = %+v", act)
	}
}

func TestOverlayBatchActivityAndHalos(t *testing.T) {
	fake := &fakeBackend{}
	a, pub := newOverlayTestApp(t, fake)
	_, err := a.RunTool("batch", map[string]any{
		"screen": "user",
		"actions": []any{
			map[string]any{"tool": "click", "args": map[string]any{"x": 10, "y": 20}},
			map[string]any{"tool": "scroll", "args": map[string]any{"dy": -1, "x": 30, "y": 40}},
		},
		"confirm": true,
	})
	if err != nil {
		t.Fatalf("batch: %v", err)
	}
	st := readOverlayState(t, pub)
	// batch (Active) → click (Active + halo) → scroll (Active + halo).
	if st.Seq != 5 || len(st.Actions) != 2 {
		t.Fatalf("after batch: seq=%d actions=%d, want seq=5 actions=2", st.Seq, len(st.Actions))
	}
	if st.Actions[0].Kind != "click" || st.Actions[0].X != 10 || st.Actions[0].Y != 20 {
		t.Errorf("batch click halo = %+v", st.Actions[0])
	}
	if st.Actions[1].Kind != "scroll" || st.Actions[1].X != 30 || st.Actions[1].Y != 40 {
		t.Errorf("batch scroll halo = %+v", st.Actions[1])
	}
	if len(fake.clickCalls) != 1 || len(fake.scrollCalls) != 1 {
		t.Errorf("calls click=%d scroll=%d, want 1/1", len(fake.clickCalls), len(fake.scrollCalls))
	}
}

func TestOverlayNilPublisherIsSafe(t *testing.T) {
	fake := &fakeBackend{displays: overlayTestDisplays()}
	a := &App{
		User: fake, Agent: fake,
		Pol: policy.Policy{User: policy.Full, Agent: policy.Full, Leases: policy.NewLeaseManager()},
	}
	if _, err := a.RunTool("windows", map[string]any{"screen": "user"}); err != nil {
		t.Fatalf("windows with nil overlay: %v", err)
	}
	if _, err := a.RunTool("click", map[string]any{"screen": "user", "x": 1, "y": 2}); err != nil {
		t.Fatalf("click with nil overlay: %v", err)
	}
}

func TestOverlayNewRespectsDisableEnv(t *testing.T) {
	t.Setenv("CU_AUDIT_PATH", filepath.Join(t.TempDir(), "audit.jsonl"))
	t.Setenv("CU_OVERLAY_STATE", filepath.Join(t.TempDir(), "overlay.json"))
	t.Setenv("CU_OVERLAY_DISABLE", "1")
	a, err := New()
	if err != nil {
		t.Fatalf("New disabled: %v", err)
	}
	if a.Overlay != nil {
		t.Errorf("New with CU_OVERLAY_DISABLE=1: Overlay = %#v, want nil", a.Overlay)
	}

	t.Setenv("CU_OVERLAY_DISABLE", "0")
	a, err = New()
	if err != nil {
		t.Fatalf("New enabled: %v", err)
	}
	if a.Overlay == nil || a.Overlay.Path() != os.Getenv("CU_OVERLAY_STATE") {
		t.Fatalf("New enabled: Overlay = %#v, want path %q", a.Overlay, os.Getenv("CU_OVERLAY_STATE"))
	}
	if OverlayDisabled() {
		t.Error("OverlayDisabled() = true with CU_OVERLAY_DISABLE=0")
	}
}
