package screen

import (
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func okSession() *semanticSession {
	return &semanticSession{
		label: ":0",
		hint:  semanticHintUser,
		baseEnv: func() []string {
			return []string{"XDG_RUNTIME_DIR=/run/user/1000", "DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus"}
		},
		queryBus: "unix:path=/run/user/1000/bus",
		lookup: func(name string) (string, error) {
			if name != "agent-desktop" {
				return "", exec.ErrNotFound
			}
			return "/usr/bin/agent-desktop", nil
		},
		query: func(string) (string, error) { return "unix:path=/run/user/1000/at-spi/bus_0", nil },
		ping:  func(string) error { return nil },
		runCmd: func(env []string, timeout time.Duration, name string, args ...string) ([]byte, error) {
			if name != "agent-desktop" {
				return nil, fmt.Errorf("unexpected command %s", name)
			}
			if len(args) > 0 && args[0] == "list-apps" {
				return []byte(`{"ok":true,"data":{"apps":[{"name":"termix"},{"name":"Throne"}]}}`), nil
			}
			if len(args) > 0 && args[0] == "snapshot" {
				return []byte(`{"ok":true,"data":{"app":"termix","ref_count":2,"tree":{"role":"frame"}}}`), nil
			}
			return []byte(`{"ok":true,"data":{}}`), nil
		},
	}
}

func envHas(env []string, want string) bool {
	for _, e := range env {
		if e == want {
			return true
		}
	}
	return false
}

func envCountPrefix(env []string, prefix string) int {
	n := 0
	for _, e := range env {
		if strings.HasPrefix(e, prefix) {
			n++
		}
	}
	return n
}

func requireA11y(t *testing.T, err error, code, wantReason string) *A11yError {
	t.Helper()
	var ae *A11yError
	if !errors.As(err, &ae) {
		t.Fatalf("want *A11yError, got %T: %v", err, err)
	}
	if ae.Code != code {
		t.Fatalf("code = %q, want %q (err=%v)", ae.Code, code, ae)
	}
	if ae.Hint == "" {
		t.Fatalf("hint is empty: %+v", ae)
	}
	if wantReason != "" && !strings.Contains(ae.Reason, wantReason) {
		t.Fatalf("reason %q does not contain %q", ae.Reason, wantReason)
	}
	var js map[string]any
	if err := jsonUnmarshal(ae.Error(), &js); err != nil {
		t.Fatalf("A11yError.Error() is not valid JSON: %v (%s)", err, ae.Error())
	}
	if js["code"] != code {
		t.Fatalf("JSON code = %v, want %s", js["code"], code)
	}
	if js["reason"] == "" || js["reason"] == nil {
		t.Fatalf("JSON reason is empty: %s", ae.Error())
	}
	return ae
}

func jsonUnmarshal(s string, v any) error {
	return json.Unmarshal([]byte(s), v)
}

func TestParseSemanticOutput(t *testing.T) {
	hint := "fallback-hint"
	t.Run("ok", func(t *testing.T) {
		v, err := parseSemanticOutput([]byte(`{"ok":true,"data":{"x":1}}`), nil, time.Second, []string{"list-apps"}, hint)
		if err != nil {
			t.Fatal(err)
		}
		m, ok := v.(map[string]any)
		if !ok || m["ok"] != true {
			t.Fatalf("unexpected value: %#v", v)
		}
	})
	t.Run("timeout json", func(t *testing.T) {
		out := []byte(`{"ok":false,"error":{"code":"TIMEOUT","message":"Operation exceeded its deadline"}}`)
		_, err := parseSemanticOutput(out, nil, time.Second, []string{"snapshot", "--app", "zen"}, hint)
		ae := requireA11y(t, err, codeA11yTimeout, "TIMEOUT")
		if !strings.Contains(ae.Reason, "deadline") || ae.Hint != hint {
			t.Fatalf("unexpected timeout error: %+v", ae)
		}
	})
	t.Run("app not found", func(t *testing.T) {
		out := []byte(`{"ok":false,"error":{"code":"APP_NOT_FOUND","message":"No running application matches 'FlClash'"}}`)
		_, err := parseSemanticOutput(out, nil, time.Second, []string{"snapshot", "--app", "FlClash"}, hint)
		ae := requireA11y(t, err, codeA11yUnavailable, "APP_NOT_FOUND")
		if !strings.Contains(ae.Reason, "FlClash") {
			t.Fatalf("reason lost app name: %q", ae.Reason)
		}
	})
	t.Run("ambiguous target keeps call text", func(t *testing.T) {
		out := []byte(`{"ok":false,"error":{"code":"AMBIGUOUS_TARGET","message":"More than one window","suggestion":"Use --window-id"}}`)
		_, err := parseSemanticOutput(out, nil, time.Second, []string{"snapshot", "--app", "zen"}, hint)
		if err == nil {
			t.Fatal("expected error")
		}
		var ae *A11yError
		if errors.As(err, &ae) {
			t.Fatalf("AMBIGUOUS_TARGET must not become A11yError: %v", err)
		}
		for _, want := range []string{"agent-desktop snapshot --app zen", "AMBIGUOUS_TARGET", "More than one window", "Use --window-id"} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("error %q does not contain %q", err.Error(), want)
			}
		}
	})
	t.Run("command timeout", func(t *testing.T) {
		_, err := parseSemanticOutput(nil, errSemanticTimeout, 3*time.Second, []string{"snapshot", "--app", "termix"}, hint)
		ae := requireA11y(t, err, codeA11yTimeout, "не ответил")
		if !strings.Contains(ae.Reason, "3s") {
			t.Fatalf("reason lacks timeout duration: %q", ae.Reason)
		}
	})
	t.Run("timeout wins over ok json", func(t *testing.T) {
		_, err := parseSemanticOutput([]byte(`{"ok":true,"data":{}}`), errSemanticTimeout, time.Second, []string{"snapshot"}, hint)
		requireA11y(t, err, codeA11yTimeout, "не ответил")
	})
	t.Run("other error passes through", func(t *testing.T) {
		boom := errors.New("boom")
		_, err := parseSemanticOutput([]byte("not json"), boom, time.Second, []string{"snapshot"}, hint)
		if !errors.Is(err, boom) {
			t.Fatalf("want boom, got %v", err)
		}
	})
	t.Run("other json error keeps text", func(t *testing.T) {
		out := []byte(`{"ok":false,"error":{"code":"INVALID_ARGS","message":"no role"}}`)
		_, err := parseSemanticOutput(out, nil, time.Second, []string{"find"}, hint)
		if err == nil || !strings.Contains(err.Error(), "INVALID_ARGS: no role") {
			t.Fatalf("unexpected error: %v", err)
		}
	})
}

func TestSemanticEnv(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		var gotQuery, gotPing string
		s := okSession()
		s.query = func(bus string) (string, error) { gotQuery = bus; return "unix:path=/run/user/1000/at-spi/bus_0", nil }
		s.ping = func(addr string) error { gotPing = addr; return nil }
		env, err := s.env()
		if err != nil {
			t.Fatal(err)
		}
		if gotQuery != "unix:path=/run/user/1000/bus" {
			t.Fatalf("query bus = %q", gotQuery)
		}
		if gotPing != "unix:path=/run/user/1000/at-spi/bus_0" {
			t.Fatalf("ping addr = %q", gotPing)
		}
		if !envHas(env, "AT_SPI_BUS_ADDRESS=unix:path=/run/user/1000/at-spi/bus_0") {
			t.Fatalf("env lacks AT_SPI_BUS_ADDRESS: %v", env)
		}
		if envCountPrefix(env, "AT_SPI_BUS_ADDRESS=") != 1 {
			t.Fatalf("AT_SPI_BUS_ADDRESS duplicated: %v", env)
		}
		if !envHas(env, "XDG_RUNTIME_DIR=/run/user/1000") || !envHas(env, "DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus") {
			t.Fatalf("base env lost: %v", env)
		}
	})
	t.Run("override skips query", func(t *testing.T) {
		s := okSession()
		s.override = "unix:path=/custom/bus"
		s.query = func(string) (string, error) { t.Fatal("query must not be called with override"); return "", nil }
		var gotPing string
		s.ping = func(addr string) error { gotPing = addr; return nil }
		env, err := s.env()
		if err != nil {
			t.Fatal(err)
		}
		if gotPing != "unix:path=/custom/bus" || !envHas(env, "AT_SPI_BUS_ADDRESS=unix:path=/custom/bus") {
			t.Fatalf("override not applied: ping=%q env=%v", gotPing, env)
		}
	})
	t.Run("missing agent-desktop", func(t *testing.T) {
		s := okSession()
		queried := false
		s.lookup = func(string) (string, error) { return "", exec.ErrNotFound }
		s.query = func(string) (string, error) { queried = true; return "x", nil }
		_, err := s.env()
		ae := requireA11y(t, err, codeA11yUnavailable, "agent-desktop не найден")
		if queried {
			t.Fatal("query called without agent-desktop")
		}
		if !strings.Contains(ae.Hint, "agent-core profile sync") {
			t.Fatalf("hint lacks install step: %q", ae.Hint)
		}
	})
	t.Run("query error", func(t *testing.T) {
		s := okSession()
		pinged := false
		s.query = func(bus string) (string, error) { return "", fmt.Errorf("connection refused on %s", bus) }
		s.ping = func(string) error { pinged = true; return nil }
		_, err := s.env()
		ae := requireA11y(t, err, codeA11yUnavailable, "org.a11y.Bus")
		if !strings.Contains(ae.Reason, "unix:path=/run/user/1000/bus") {
			t.Fatalf("reason lacks session bus: %q", ae.Reason)
		}
		if pinged {
			t.Fatal("ping must not run when query failed")
		}
	})
	t.Run("query empty address", func(t *testing.T) {
		s := okSession()
		s.query = func(string) (string, error) { return "  ", nil }
		_, err := s.env()
		requireA11y(t, err, codeA11yUnavailable, "не вернул адрес")
	})
	t.Run("ping fails", func(t *testing.T) {
		s := okSession()
		s.ping = func(addr string) error { return fmt.Errorf("no reply from %s", addr) }
		_, err := s.env()
		ae := requireA11y(t, err, codeA11yUnavailable, "не отвечает")
		if !strings.Contains(ae.Reason, "at-spi/bus_0") {
			t.Fatalf("reason lacks atspi addr: %q", ae.Reason)
		}
	})
}

func TestSemanticCapability(t *testing.T) {
	s := okSession()
	cap := s.capability()
	if !cap.Available || cap.Reason != "" || cap.Hint != "" {
		t.Fatalf("unexpected available cap: %+v", cap)
	}
	s.lookup = func(string) (string, error) { return "", exec.ErrNotFound }
	cap = s.capability()
	if cap.Available || cap.Reason == "" || cap.Hint == "" {
		t.Fatalf("unexpected unavailable cap: %+v", cap)
	}
	if !strings.Contains(cap.Reason, "agent-desktop") {
		t.Fatalf("cap reason lacks cause: %q", cap.Reason)
	}
}

func TestSemanticAppsAndSnapshot(t *testing.T) {
	t.Run("apps unwraps data and passes env", func(t *testing.T) {
		s := okSession()
		var gotEnv []string
		var gotArgs []string
		s.runCmd = func(env []string, timeout time.Duration, name string, args ...string) ([]byte, error) {
			gotEnv, gotArgs = env, args
			return []byte(`{"ok":true,"data":{"apps":[{"name":"termix"},{"name":"Throne"}]}}`), nil
		}
		v, err := s.apps()
		if err != nil {
			t.Fatal(err)
		}
		m := v.(map[string]any)
		if len(m["apps"].([]any)) != 2 {
			t.Fatalf("apps not unwrapped: %#v", v)
		}
		if strings.Join(gotArgs, " ") != "list-apps" {
			t.Fatalf("args = %v", gotArgs)
		}
		if !envHas(gotEnv, "AT_SPI_BUS_ADDRESS=unix:path=/run/user/1000/at-spi/bus_0") {
			t.Fatalf("env lacks AT_SPI: %v", gotEnv)
		}
	})
	t.Run("apps unavailable", func(t *testing.T) {
		s := okSession()
		s.lookup = func(string) (string, error) { return "", exec.ErrNotFound }
		_, err := s.apps()
		requireA11y(t, err, codeA11yUnavailable, "agent-desktop")
	})
	t.Run("snapshot resolves app and unwraps", func(t *testing.T) {
		s := okSession()
		var calls [][]string
		s.runCmd = func(env []string, timeout time.Duration, name string, args ...string) ([]byte, error) {
			calls = append(calls, append([]string(nil), args...))
			if args[0] == "list-apps" {
				return []byte(`{"ok":true,"data":{"apps":[{"name":"Throne"},{"name":"termix"}]}}`), nil
			}
			if args[0] == "snapshot" {
				return []byte(`{"ok":true,"data":{"app":"Throne","ref_count":3,"tree":{"role":"frame","children":[]}}}`), nil
			}
			return nil, fmt.Errorf("unexpected args %v", args)
		}
		v, err := s.snapshot("TERM")
		if err != nil {
			t.Fatal(err)
		}
		m, ok := v.(map[string]any)
		if !ok || m["app"] != "Throne" || m["ref_count"].(float64) != 3 {
			t.Fatalf("snapshot not unwrapped: %#v", v)
		}
		if len(calls) != 2 || strings.Join(calls[0], " ") != "list-apps" || strings.Join(calls[1], " ") != "snapshot --compact --app termix" {
			t.Fatalf("unexpected calls: %v", calls)
		}
	})
	t.Run("snapshot empty tree", func(t *testing.T) {
		s := okSession()
		s.runCmd = func(env []string, timeout time.Duration, name string, args ...string) ([]byte, error) {
			if args[0] == "list-apps" {
				return []byte(`{"ok":true,"data":{"apps":[{"name":"FlClash"}]}}`), nil
			}
			return []byte(`{"ok":true,"data":{"app":"FlClash","ref_count":0,"tree":{}}}`), nil
		}
		_, err := s.snapshot("FlClash")
		ae := requireA11y(t, err, codeA11yUnavailable, "пустое дерево")
		if !strings.Contains(ae.Reason, "FlClash") {
			t.Fatalf("reason lacks app: %q", ae.Reason)
		}
		if !strings.Contains(ae.Hint, "window_screenshot") || !strings.Contains(ae.Hint, "vision") {
			t.Fatalf("hint must point to visual fallback: %q", ae.Hint)
		}
	})
	t.Run("snapshot command timeout", func(t *testing.T) {
		s := okSession()
		s.runCmd = func(env []string, timeout time.Duration, name string, args ...string) ([]byte, error) {
			if args[0] == "list-apps" {
				return []byte(`{"ok":true,"data":{"apps":[{"name":"zen"}]}}`), nil
			}
			return nil, errSemanticTimeout
		}
		_, err := s.snapshot("zen")
		ae := requireA11y(t, err, codeA11yTimeout, "не ответил")
		if !strings.Contains(ae.Reason, "snapshot --compact --app zen") {
			t.Fatalf("timeout reason lacks command: %q", ae.Reason)
		}
	})
	t.Run("snapshot app not found", func(t *testing.T) {
		s := okSession()
		s.runCmd = func(env []string, timeout time.Duration, name string, args ...string) ([]byte, error) {
			if args[0] == "list-apps" {
				return []byte(`{"ok":true,"data":{"apps":[]}}`), nil
			}
			return []byte(`{"ok":false,"error":{"code":"APP_NOT_FOUND","message":"No running application matches 'FlClash'"}}`), nil
		}
		_, err := s.snapshot("FlClash")
		requireA11y(t, err, codeA11yUnavailable, "APP_NOT_FOUND")
	})
	t.Run("find args and data", func(t *testing.T) {
		s := okSession()
		var gotArgs []string
		s.runCmd = func(env []string, timeout time.Duration, name string, args ...string) ([]byte, error) {
			if args[0] == "list-apps" {
				return []byte(`{"ok":true,"data":{"apps":[{"name":"Throne"}]}}`), nil
			}
			gotArgs = args
			return []byte(`{"ok":true,"data":{"matches":[{"ref":"e1"}]}}`), nil
		}
		v, err := s.find("Throne", "button", "OK", "Save")
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := v.(map[string]any)["matches"]; !ok {
			t.Fatalf("find data not unwrapped: %#v", v)
		}
		if strings.Join(gotArgs, " ") != "find --app Throne --role button --name OK --text Save" {
			t.Fatalf("args = %v", gotArgs)
		}
	})
	t.Run("click and set value args", func(t *testing.T) {
		s := okSession()
		var got [][]string
		s.runCmd = func(env []string, timeout time.Duration, name string, args ...string) ([]byte, error) {
			got = append(got, append([]string(nil), args...))
			return []byte(`{"ok":true,"data":{"ok":true}}`), nil
		}
		if err := s.clickRef("e12"); err != nil {
			t.Fatal(err)
		}
		if err := s.setValue("e12", "hello world"); err != nil {
			t.Fatal(err)
		}
		if strings.Join(got[0], " ") != "click e12" || strings.Join(got[1], " ") != "set-value e12 hello world" {
			t.Fatalf("unexpected calls: %v", got)
		}
	})
}

func TestIsEmptyTree(t *testing.T) {
	cases := []struct {
		name string
		v    any
		want bool
	}{
		{"nil", nil, true},
		{"zero refs", map[string]any{"ref_count": float64(0), "tree": map[string]any{"role": "frame"}}, true},
		{"empty tree", map[string]any{"tree": map[string]any{}}, true},
		{"no tree", map[string]any{"app": "x"}, true},
		{"has refs", map[string]any{"ref_count": float64(3), "tree": map[string]any{"role": "frame"}}, false},
		{"tree without count", map[string]any{"tree": map[string]any{"role": "frame"}}, false},
		{"scalar", "not a map", false},
	}
	for _, c := range cases {
		if got := isEmptyTree(c.v); got != c.want {
			t.Errorf("%s: isEmptyTree = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestRunTimeoutWrapsSentinel(t *testing.T) {
	start := time.Now()
	_, err := run(nil, 20*time.Millisecond, "sleep", "2")
	if !errors.Is(err, errSemanticTimeout) {
		t.Fatalf("run timeout error = %v, want errSemanticTimeout", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("run timeout took too long: %v", elapsed)
	}
}
