package screen

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestTryHyprlandCursorMove(t *testing.T) {
	t.Run("dispatches and verifies target", func(t *testing.T) {
		cx, cy := 0, 0
		dispatches := 0
		err := tryHyprlandCursorMove(640, 360,
			func() error {
				dispatches++
				cx, cy = 640, 360
				return nil
			},
			func() (int, int, error) { return cx, cy, nil },
			func(time.Duration) { t.Fatal("sleep should not be needed") },
		)
		if err != nil || dispatches != 1 {
			t.Fatalf("err=%v dispatches=%d, want nil/1", err, dispatches)
		}
	})

	t.Run("polls until cursor arrives", func(t *testing.T) {
		calls := 0
		sleeps := 0
		err := tryHyprlandCursorMove(100, 200,
			func() error { return nil },
			func() (int, int, error) {
				calls++
				if calls == 1 {
					return 0, 0, nil
				}
				return 101, 199, nil
			},
			func(time.Duration) { sleeps++ },
		)
		if err != nil || sleeps != 1 {
			t.Fatalf("err=%v sleeps=%d, want nil/1", err, sleeps)
		}
	})

	t.Run("dispatch failure skips cursor check", func(t *testing.T) {
		cursorCalls := 0
		wantErr := errors.New("dispatch failed")
		err := tryHyprlandCursorMove(1, 2,
			func() error { return wantErr },
			func() (int, int, error) { cursorCalls++; return 0, 0, nil },
			func(time.Duration) {},
		)
		if !errors.Is(err, wantErr) || cursorCalls != 0 {
			t.Fatalf("err=%v cursorCalls=%d, want dispatch error and no cursor calls", err, cursorCalls)
		}
	})

	t.Run("cursor mismatch is an error", func(t *testing.T) {
		err := tryHyprlandCursorMove(100, 200,
			func() error { return nil },
			func() (int, int, error) { return 10, 20, nil },
			func(time.Duration) {},
		)
		if err == nil || !strings.Contains(err.Error(), "курсор в (10,20)") {
			t.Fatalf("err=%v, want cursor mismatch", err)
		}
	})

	t.Run("cursor read failure is an error", func(t *testing.T) {
		err := tryHyprlandCursorMove(100, 200,
			func() error { return nil },
			func() (int, int, error) { return 0, 0, errors.New("no cursorpos") },
			func(time.Duration) {},
		)
		if err == nil || !strings.Contains(err.Error(), "не удалось проверить позицию") {
			t.Fatalf("err=%v, want cursor read error", err)
		}
	})
}

func TestAgentTypeDelay(t *testing.T) {
	cases := []struct {
		name string
		env  string
		want []string
	}{
		{"default 2ms", "", []string{"type", "--delay", "2", "--", "hello world"}},
		{"zero allowed", "0", []string{"type", "--delay", "0", "--", "hello world"}},
		{"max 100", "100", []string{"type", "--delay", "100", "--", "hello world"}},
		{"trim spaces", " 7 ", []string{"type", "--delay", "7", "--", "hello world"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("CU_TYPE_DELAY_MS", tc.env)
			got, err := agentTypeCommand("hello world")
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("agentTypeCommand = %v, want %v", got, tc.want)
			}
		})
	}
	for _, bad := range []string{"abc", "-1", "101", "1.5"} {
		t.Run("invalid "+bad, func(t *testing.T) {
			t.Setenv("CU_TYPE_DELAY_MS", bad)
			if _, err := agentTypeCommand("x"); !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("err = %v, want ErrInvalidArgument", err)
			}
		})
	}
}
