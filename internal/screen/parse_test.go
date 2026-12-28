package screen

import (
	"os/exec"
	"testing"
)

func TestParseWmctrlList(t *testing.T) {
	out := []byte("0x00e0000c  0 9592   719  412  484  316  xterm.CUProbe         desktop-host CUProbe Window\n")
	wins := parseWmctrlList(out)
	if len(wins) != 1 {
		t.Fatalf("want 1 window, got %d", len(wins))
	}
	w := wins[0]
	if w.ID != "0x00e0000c" || w.App != "xterm.CUProbe" || w.Title != "CUProbe Window" {
		t.Fatalf("unexpected window: %+v", w)
	}
	if w.PID != 9592 || w.Workspace != "0" || w.X != 719 || w.Y != 412 || w.W != 484 || w.H != 316 {
		t.Fatalf("unexpected geometry/meta: %+v", w)
	}
	if w.Rect != (Rect{X: 719, Y: 412, W: 484, H: 316}) {
		t.Fatalf("unexpected rect: %+v", w.Rect)
	}
	if !w.Visible {
		t.Fatalf("wmctrl window should be visible")
	}
}

func TestParseStackingOrder(t *testing.T) {
	out := []byte("_NET_CLIENT_LIST_STACKING(WINDOW): window id # 0x40000c, 0xe0000c\n")
	ids := parseStackingOrder(out)
	if len(ids) != 2 || ids[0] != "0x0040000c" || ids[1] != "0x00e0000c" {
		t.Fatalf("unexpected ids: %v", ids)
	}
	if normalizeXID("0xE0000C") != "0x00e0000c" {
		t.Fatalf("normalizeXID failed")
	}
}

func TestParseXdpyinfoDisplays(t *testing.T) {
	out := []byte("screen #0:\n  dimensions:    1920x1080 pixels (488x274 millimeters)\n  resolution:    100x100 dots per inch\n")
	ds, err := parseXdpyinfoDisplays(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(ds) != 1 {
		t.Fatalf("want 1 display, got %d", len(ds))
	}
	d := ds[0]
	if d.Name != "screen0" || d.Rect != (Rect{X: 0, Y: 0, W: 1920, H: 1080}) ||
		d.PhysicalWidth != 1920 || d.PhysicalHeight != 1080 || d.Scale != 1 || !d.Primary {
		t.Fatalf("unexpected display: %+v", d)
	}
}

func TestParseHyprlandMonitors(t *testing.T) {
	out := []byte(`[
		{"id":0,"name":"eDP-1","description":"built-in","width":2880,"height":1800,"x":-1920,"y":0,"scale":1.5,"transform":0,"focused":false,"disabled":false},
		{"id":1,"name":"HDMI-A-1","width":1920,"height":1080,"x":0,"y":0,"scale":1,"transform":1,"focused":true,"disabled":false},
		{"id":2,"name":"DP-1","width":1920,"height":1080,"x":0,"y":0,"scale":1,"transform":0,"focused":false,"disabled":true}
	]`)
	ds, err := parseHyprlandMonitors(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(ds) != 2 {
		t.Fatalf("want 2 active displays, got %d", len(ds))
	}
	d0 := ds[0]
	if d0.Rect != (Rect{X: -1920, Y: 0, W: 1920, H: 1200}) {
		t.Fatalf("scale/negative x wrong: %+v", d0.Rect)
	}
	if d0.PhysicalWidth != 2880 || d0.PhysicalHeight != 1800 {
		t.Fatalf("physical size wrong: %+v", d0)
	}
	d1 := ds[1]
	if d1.Rect != (Rect{X: 0, Y: 0, W: 1080, H: 1920}) || !d1.Focused {
		t.Fatalf("transform swap wrong: %+v", d1)
	}
}

func TestParseHyprlandClients(t *testing.T) {
	monitors := []Display{{ID: 0, Name: "eDP-1", Scale: 1, Transform: 0}}
	out := []byte(`[
		{"address":"0xaaa","mapped":true,"hidden":false,"visible":true,"class":"A","title":"Top","at":[0,0],"size":[500,500],"workspace":{"name":"1"},"focusHistoryID":0},
		{"address":"0xbbb","mapped":true,"hidden":false,"visible":true,"class":"B","title":"Below","at":[100,100],"size":[300,300],"workspace":{"name":"1"},"focusHistoryID":1},
		{"address":"0xccc","mapped":false,"hidden":true,"visible":false,"class":"C","title":"Min","at":[0,0],"size":[300,300],"workspace":{"name":"2"},"focusHistoryID":2},
		{"address":"0xddd","mapped":true,"hidden":false,"visible":false,"class":"D","title":"Other","at":[0,0],"size":[300,300],"workspace":{"name":"3"},"focusHistoryID":3}
	]`)
	wins, err := parseHyprlandClients(out, monitors)
	if err != nil {
		t.Fatal(err)
	}
	if len(wins) != 4 {
		t.Fatalf("want all 4 windows, got %d", len(wins))
	}
	top, below, min, other := wins[0], wins[1], wins[2], wins[3]
	if !top.OnScreen || !top.Visible || top.Minimized || !top.Focused || top.ZHint != 0 || top.ZSource != "focus_history" {
		t.Fatalf("top window meta wrong: %+v", top)
	}
	if top.Monitor != "eDP-1" || top.Scale != 1 || top.DisplayID != 0 || top.Rect != (Rect{X: 0, Y: 0, W: 500, H: 500}) {
		t.Fatalf("top window display/rect wrong: %+v", top)
	}
	if len(top.OccludedBy) != 0 {
		t.Fatalf("top window must not be occluded: %+v", top.OccludedBy)
	}
	if len(below.OccludedBy) != 1 || below.OccludedBy[0] != "0xaaa" {
		t.Fatalf("below window should be occluded by top: %+v", below.OccludedBy)
	}
	if !min.Minimized || min.OnScreen || min.Visible || len(min.OccludedBy) != 0 {
		t.Fatalf("minimized window meta wrong: %+v", min)
	}
	if other.OnScreen || other.Minimized || !other.Visible {
		t.Fatalf("other-workspace window meta wrong: %+v", other)
	}
}

func TestAnnotateStackingX11(t *testing.T) {
	wins := []Window{
		{ID: "0x00000001", Rect: Rect{X: 0, Y: 0, W: 500, H: 500}, Visible: true, OnScreen: true},
		{ID: "0x00000002", Rect: Rect{X: 100, Y: 100, W: 300, H: 300}, Visible: true, OnScreen: true},
		{ID: "0x00000003", Rect: Rect{X: 700, Y: 700, W: 100, H: 100}, Visible: true, OnScreen: true},
	}
	order := []string{"0x00000001", "0x00000002", "0x00000003"}
	got := annotateStacking(wins, order, "net_client_list_stacking", false)
	if got[0].ZHint != 2 || got[1].ZHint != 1 || got[2].ZHint != 0 {
		t.Fatalf("z_hint rank wrong: %+v", got)
	}
	if len(got[0].OccludedBy) != 1 || got[0].OccludedBy[0] != "0x00000002" {
		t.Fatalf("bottom window occlusion wrong: %+v", got[0].OccludedBy)
	}
	if len(got[1].OccludedBy) != 0 || len(got[2].OccludedBy) != 0 {
		t.Fatalf("upper windows must not be occluded: %+v %+v", got[1].OccludedBy, got[2].OccludedBy)
	}
	if got[0].ZSource != "net_client_list_stacking" {
		t.Fatalf("z_source wrong: %q", got[0].ZSource)
	}
}

func TestRectIntersects(t *testing.T) {
	a := Rect{X: 0, Y: 0, W: 100, H: 100}
	if !a.Intersects(Rect{X: 50, Y: 50, W: 100, H: 100}) {
		t.Fatal("touching area should intersect")
	}
	if a.Intersects(Rect{X: 100, Y: 0, W: 100, H: 100}) {
		t.Fatal("edge-only contact must not intersect")
	}
	if a.Intersects(Rect{X: 0, Y: 0, W: 0, H: 100}) {
		t.Fatal("zero-size rect must not intersect")
	}
}

func TestUserCapabilities(t *testing.T) {
	u := &User{sem: okSession()}
	cap, err := u.Capabilities()
	if err != nil {
		t.Fatal(err)
	}
	if cap.Screen != "user" || !cap.Displays || !cap.Screenshot || !cap.Windows || !cap.Focus || !cap.Input {
		t.Fatalf("unexpected user caps: %+v", cap)
	}
	if !cap.A11y.Available || cap.A11y.Reason != "" || !cap.Apps {
		t.Fatalf("user a11y/apps should be available with a live bus: %+v", cap)
	}
	if !cap.Launch {
		t.Fatalf("user launch should be available: %+v", cap)
	}

	broken := okSession()
	broken.lookup = func(string) (string, error) { return "", exec.ErrNotFound }
	u2 := &User{sem: broken}
	cap, err = u2.Capabilities()
	if err != nil {
		t.Fatal(err)
	}
	if cap.A11y.Available || cap.A11y.Reason == "" || cap.A11y.Hint == "" || cap.Apps {
		t.Fatalf("broken bus must disable a11y/apps with reason/hint: %+v", cap)
	}
	if !cap.Launch {
		t.Fatalf("launch must not depend on AT-SPI bus: %+v", cap)
	}
}
