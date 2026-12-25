package screen

import (
	"math"
	"testing"
	"time"
)

// TestMovePointerDampsPointerAcceleration воспроизводит симптом :0:
// Hyprland ускоряет относительные движения ydotool, и полный шаг 20–30 px
// приводит к перелёту и колебанию вокруг цели.
func TestMovePointerDampsPointerAcceleration(t *testing.T) {
	cases := []struct {
		name                             string
		startX, startY, targetX, targetY int
	}{
		{"observed click geometry", 776, 516, 760, 540},
		{"right and up", 101, 99, 960, 540},
		{"long right and slightly down", 955, 541, 1800, 900},
		{"to bottom-right", 1256, 931, 760, 540},
		{"to top-left corner", 432, 876, 5, 5},
		{"across screen", 10, 10, 1900, 1050},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cx, cy := tc.startX, tc.startY
			cursor := func() (int, int, error) { return cx, cy, nil }
			move := func(sx, sy int) error {
				mag := max(absInt(sx), absInt(sy))
				gain := 1.0
				if mag >= 12 {
					gain = 2.0
				} else if mag >= 8 {
					gain = 1.5
				}
				cx += int(math.Round(float64(sx) * gain))
				cy += int(math.Round(float64(sy) * gain))
				return nil
			}
			sleep := func(time.Duration) {}
			if err := movePointer(tc.targetX, tc.targetY, cursor, move, sleep); err != nil {
				t.Fatalf("movePointer: %v (cursor at %d,%d, target %d,%d)",
					err, cx, cy, tc.targetX, tc.targetY)
			}
		})
	}
}
