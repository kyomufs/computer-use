package screen

import (
	"strings"
	"testing"
)

func TestUSLayoutSwitches(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		want    []layoutSwitch
		wantErr string
	}{
		{
			name: "main and touchpad on Russian, virtual on US",
			raw: `{"keyboards":[
				{"name":"keychron","layout":"us,ru","active_layout_index":1},
				{"name":"touchpad","layout":"us,ru","active_layout_index":1},
				{"name":"ydotoold-virtual-device","layout":"us,ru","active_layout_index":0}]}`,
			want: []layoutSwitch{
				{Name: "keychron", From: 1, To: 0},
				{Name: "touchpad", From: 1, To: 0},
			},
		},
		{
			name: "all on US",
			raw:  `{"keyboards":[{"name":"kb","layout":"us,ru","active_layout_index":0}]}`,
			want: nil,
		},
		{
			name: "US is second layout",
			raw:  `{"keyboards":[{"name":"kb","layout":"ru,us","active_layout_index":0}]}`,
			want: []layoutSwitch{{Name: "kb", From: 0, To: 1}},
		},
		{
			name:    "no US layout",
			raw:     `{"keyboards":[{"name":"kb","layout":"ru","active_layout_index":0}]}`,
			wantErr: "нет US-раскладки",
		},
		{
			name:    "invalid JSON",
			raw:     "{",
			wantErr: "hyprctl devices",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := usLayoutSwitches([]byte(tc.raw))
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want substring %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("got %+v, want %+v", got, tc.want)
				}
			}
		})
	}
}
