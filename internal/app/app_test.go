package app

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/kyomufs/computer-use/internal/screen"
)

type fakeBackend struct {
	shotOpts   screen.ScreenshotOptions
	shotResult screen.ScreenshotResult
	shotErr    error
	shotCalls  int

	snapshot      any
	snapshotErr   error
	snapshotApps  []string
	snapshotCalls int

	displays    []screen.Display
	displaysErr error

	wins      []screen.Window
	winsErr   error
	winsCalls int

	active         string
	activeErr      error
	noAutoActivate bool
	activeCalls    int
	focusCalls     []string
	focusErr       error

	moveCalls   [][2]int
	moveErr     error
	clickCalls  []fakeClick
	clickErr    error
	dragCalls   []fakeDrag
	scrollCalls []fakeScroll
	typeCalls   []string
	typeErr     error
	pasteCalls  []string
	pasteErr    error
	keyCalls    []string
	keyErr      error

	recordOpts     []screen.RecordOptions
	recordPlanFunc func(screen.RecordOptions) (screen.RecordPlan, error)
	recordPlan     screen.RecordPlan
	recordPlanErr  error
}

type fakeClick struct {
	X, Y   int
	Button string
}

type fakeDrag struct{ X1, Y1, X2, Y2 int }

type fakeScroll struct{ DX, DY int }

func (f *fakeBackend) Screenshot(opts screen.ScreenshotOptions) (screen.ScreenshotResult, error) {
	f.shotCalls++
	f.shotOpts = opts
	return f.shotResult, f.shotErr
}
func (f *fakeBackend) Displays() ([]screen.Display, error) { return f.displays, f.displaysErr }
func (f *fakeBackend) Capabilities() (screen.Capabilities, error) {
	return screen.Capabilities{}, nil
}
func (f *fakeBackend) Windows() ([]screen.Window, error) {
	f.winsCalls++
	return f.wins, f.winsErr
}
func (f *fakeBackend) ActiveWindow() (string, error) {
	f.activeCalls++
	if f.activeErr != nil {
		return "", f.activeErr
	}
	return f.active, nil
}
func (f *fakeBackend) Focus(id string) error {
	f.focusCalls = append(f.focusCalls, id)
	if f.focusErr != nil {
		return f.focusErr
	}
	if !f.noAutoActivate {
		f.active = id
	}
	return nil
}
func (f *fakeBackend) MovePointer(x, y int) error {
	f.moveCalls = append(f.moveCalls, [2]int{x, y})
	return f.moveErr
}
func (f *fakeBackend) Click(x, y int, button string) error {
	f.clickCalls = append(f.clickCalls, fakeClick{x, y, button})
	return f.clickErr
}
func (f *fakeBackend) Drag(x1, y1, x2, y2 int) error {
	f.dragCalls = append(f.dragCalls, fakeDrag{x1, y1, x2, y2})
	return nil
}
func (f *fakeBackend) Scroll(dx, dy int) error {
	f.scrollCalls = append(f.scrollCalls, fakeScroll{dx, dy})
	return nil
}
func (f *fakeBackend) Type(text string) error {
	f.typeCalls = append(f.typeCalls, text)
	return f.typeErr
}
func (f *fakeBackend) Paste(text string) error {
	f.pasteCalls = append(f.pasteCalls, text)
	return f.pasteErr
}
func (f *fakeBackend) Key(combo string) error {
	f.keyCalls = append(f.keyCalls, combo)
	return f.keyErr
}
func (f *fakeBackend) Snapshot(app string) (any, error) {
	f.snapshotCalls++
	f.snapshotApps = append(f.snapshotApps, app)
	return f.snapshot, f.snapshotErr
}
func (f *fakeBackend) Find(app, role, name, text string) (any, error) { return nil, nil }
func (f *fakeBackend) ClickRef(ref string) error                      { return nil }
func (f *fakeBackend) SetValue(ref, value string) error               { return nil }
func (f *fakeBackend) Apps() (any, error)                             { return nil, nil }
func (f *fakeBackend) Launch(name string, args []string) (screen.LaunchResult, error) {
	return screen.LaunchResult{PID: 42, Log: "/tmp/test.log"}, nil
}
func (f *fakeBackend) RecordPlan(opts screen.RecordOptions) (screen.RecordPlan, error) {
	f.recordOpts = append(f.recordOpts, opts)
	if f.recordPlanFunc != nil {
		return f.recordPlanFunc(opts)
	}
	return f.recordPlan, f.recordPlanErr
}

func newTestApp(fake *fakeBackend) *App {
	return &App{User: fake, Agent: fake}
}

func TestScreenshotOptionsValidation(t *testing.T) {
	if _, err := screenshotOptions(map[string]any{
		"window_id": "0x1",
		"region":    map[string]any{"x": float64(0), "y": float64(0), "w": float64(10), "h": float64(10)},
	}); !errors.Is(err, screen.ErrInvalidArgument) {
		t.Fatalf("window_id+region must be INVALID_ARGUMENT, got %v", err)
	}
	if _, err := screenshotOptions(map[string]any{
		"region": map[string]any{"x": float64(0), "y": float64(0), "w": float64(0), "h": float64(10)},
	}); !errors.Is(err, screen.ErrInvalidArgument) {
		t.Fatalf("zero w must be INVALID_ARGUMENT, got %v", err)
	}
	if _, err := screenshotOptions(map[string]any{
		"region": map[string]any{"x": float64(0), "y": float64(0), "w": float64(1.5), "h": float64(10)},
	}); !errors.Is(err, screen.ErrInvalidArgument) {
		t.Fatalf("non-integer w must be INVALID_ARGUMENT, got %v", err)
	}
	if _, err := screenshotOptions(map[string]any{
		"region": map[string]any{"x": float64(0), "y": float64(0), "w": float64(10)},
	}); !errors.Is(err, screen.ErrInvalidArgument) {
		t.Fatalf("missing h must be INVALID_ARGUMENT, got %v", err)
	}
	if _, err := screenshotOptions(map[string]any{"display": "main"}); !errors.Is(err, screen.ErrInvalidArgument) {
		t.Fatalf("string display must be INVALID_ARGUMENT, got %v", err)
	}
	opts, err := screenshotOptions(map[string]any{
		"region":  map[string]any{"x": json.Number("-5"), "y": float64(2), "w": int(30), "h": float64(40)},
		"display": float64(1),
	})
	if err != nil {
		t.Fatal(err)
	}
	if opts.Region == nil || *opts.Region != (screen.Rect{X: -5, Y: 2, W: 30, H: 40}) {
		t.Fatalf("region parse wrong: %+v", opts.Region)
	}
	if opts.DisplayID == nil || *opts.DisplayID != 1 {
		t.Fatalf("display parse wrong: %v", opts.DisplayID)
	}
}

func TestScreenshotToolReturnsMetadata(t *testing.T) {
	var fake fakeBackend
	fake.shotResult = screen.ScreenshotResult{
		PNG: []byte{1, 2, 3},
		Meta: screen.ScreenshotMeta{
			Path: "/tmp/shot.png", Screen: "user", Kind: "window", CoordinateSpace: "logical",
			SourceRectLogical: screen.Rect{X: 1, Y: 2, W: 30, H: 40},
			ImagePx:           screen.ImageSize{W: 30, H: 40},
			Monitor:           "eDP-1", Scale: 1, Transform: 0,
		},
	}
	a := newTestApp(&fake)
	res, err := a.RunTool("screenshot", map[string]any{
		"screen": "user", "window_id": "0xabc", "format": "png", "max_width": 0,
	})
	if err != nil {
		t.Fatal(err)
	}
	if fake.shotOpts.WindowID != "0xabc" || fake.shotOpts.Region != nil || fake.shotOpts.DisplayID != nil {
		t.Fatalf("opts not passed: %+v", fake.shotOpts)
	}
	if len(res.Image) != 3 {
		t.Fatalf("image missing: %v", res.Image)
	}
	var meta screen.ScreenshotMeta
	if err := json.Unmarshal([]byte(res.Text), &meta); err != nil {
		t.Fatalf("metadata is not json: %v\n%s", err, res.Text)
	}
	if meta.Path != "/tmp/shot.png" || meta.ImagePx != (screen.ImageSize{W: 30, H: 40}) || meta.Kind != "window" {
		t.Fatalf("metadata wrong: %+v", meta)
	}
}

func TestWindowScreenshotTool(t *testing.T) {
	var fake fakeBackend
	fake.shotResult = screen.ScreenshotResult{
		PNG:  []byte{9},
		Meta: screen.ScreenshotMeta{Path: "/tmp/w.png", Screen: "agent", Kind: "window", CoordinateSpace: "logical", Scale: 1, WindowID: "0x1"},
	}
	a := newTestApp(&fake)
	res, err := a.RunTool("window_screenshot", map[string]any{"screen": "agent", "window_id": "0x1", "format": "png", "max_width": 0})
	if err != nil {
		t.Fatal(err)
	}
	if fake.shotOpts.WindowID != "0x1" || fake.shotOpts.Region != nil {
		t.Fatalf("window_screenshot opts wrong: %+v", fake.shotOpts)
	}
	if !strings.Contains(res.Text, `"path": "/tmp/w.png"`) {
		t.Fatalf("metadata text missing path: %s", res.Text)
	}
	if _, err := a.RunTool("window_screenshot", map[string]any{"screen": "agent"}); !errors.Is(err, screen.ErrInvalidArgument) {
		t.Fatalf("missing window_id must be INVALID_ARGUMENT, got %v", err)
	}
}

func TestScreenshotToolPropagatesErrors(t *testing.T) {
	fake := fakeBackend{shotErr: screen.ErrWindowNotVisible}
	a := newTestApp(&fake)
	_, err := a.RunTool("window_screenshot", map[string]any{"screen": "user", "window_id": "0xdead"})
	if !errors.Is(err, screen.ErrWindowNotVisible) {
		t.Fatalf("expected WINDOW_NOT_VISIBLE, got %v", err)
	}
	fake.shotErr = nil
	if _, err := a.RunTool("screenshot", map[string]any{
		"screen":    "user",
		"region":    map[string]any{"x": float64(0), "y": float64(0), "w": float64(10), "h": float64(10)},
		"display":   float64(7),
		"format":    "png",
		"max_width": 0,
	}); err != nil {
		t.Fatal(err)
	}
	if fake.shotOpts.DisplayID == nil || *fake.shotOpts.DisplayID != 7 || fake.shotOpts.Region == nil {
		t.Fatalf("region/display opts wrong: %+v", fake.shotOpts)
	}
}

func TestToolRegistryS2(t *testing.T) {
	a := &App{}
	names := map[string]bool{}
	for _, name := range a.ToolNames() {
		names[name] = true
	}
	if len(names) != 26 {
		t.Fatalf("want 26 tools, got %d", len(names))
	}
	for _, want := range []string{"screenshot", "window_screenshot", "observe", "ocr", "displays", "capabilities", "focus_window", "grant_access", "revoke_access", "batch", "record"} {
		if !names[want] {
			t.Fatalf("missing tool %q", want)
		}
	}
}
