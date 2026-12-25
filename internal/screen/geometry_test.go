package screen

import "testing"

func TestParseActiveDesktop(t *testing.T) {
	out := []byte("0  - DG: 1920x1080  VP: 0,0  WA: 0,0 1920x1080  desktop 1\n1  * DG: 1920x1080  VP: 0,0  WA: 0,0 1920x1080  desktop 2\n")
	if got := parseActiveDesktop(out); got != "1" {
		t.Fatalf("parseActiveDesktop = %q, want 1", got)
	}
	if got := parseActiveDesktop([]byte("garbage")); got != "" {
		t.Fatalf("parseActiveDesktop(garbage) = %q, want empty", got)
	}
}

func TestParseXdotoolGeometry(t *testing.T) {
	out := []byte("WINDOW=29360140\nX=41\nY=82\nWIDTH=1044\nHEIGHT=274\nSCREEN=0\n")
	got, ok := parseXdotoolGeometry(out)
	if !ok {
		t.Fatal("parseXdotoolGeometry failed")
	}
	want := Rect{X: 41, Y: 82, W: 1044, H: 274}
	if got != want {
		t.Fatalf("parseXdotoolGeometry = %+v, want %+v", got, want)
	}
	if _, ok := parseXdotoolGeometry([]byte("X=1\nY=2\n")); ok {
		t.Fatal("incomplete geometry must be rejected")
	}
}
