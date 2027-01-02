package app

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/kyomufs/computer-use/internal/ocr"
	"github.com/kyomufs/computer-use/internal/policy"
	"github.com/kyomufs/computer-use/internal/screen"
)

// sequenceBackend — fakeBackend с управляемым списком окон по номеру вызова.
type sequenceBackend struct {
	*fakeBackend
	mu           sync.Mutex
	windowsCalls int
	windowsAt    func(call int) ([]screen.Window, error)
}

func (s *sequenceBackend) Windows() ([]screen.Window, error) {
	s.mu.Lock()
	s.windowsCalls++
	n := s.windowsCalls
	s.mu.Unlock()
	return s.windowsAt(n)
}

func (s *sequenceBackend) calls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.windowsCalls
}

func TestBatchPrevalidatesReadStepsBeforeWrites(t *testing.T) {
	a, fake := newS6App(t, policy.Confirm, policy.Full)
	cases := []struct {
		name string
		step map[string]any
	}{
		{"assert without condition", step("assert", map[string]any{})},
		{"assert with ms", step("assert", map[string]any{"ms": 1})},
		{"assert unknown arg", step("assert", map[string]any{"title": "A", "bogus": true})},
		{"wait_for without condition", step("wait_for", map[string]any{})},
		{"wait_for ms and title", step("wait_for", map[string]any{"ms": 1, "title": "A"})},
		{"wait_for ms zero", step("wait_for", map[string]any{"ms": 0})},
		{"wait_for negative timeout", step("wait_for", map[string]any{"title": "A", "timeout_ms": -1})},
		{"wait_for timeout too large", step("wait_for", map[string]any{"title": "A", "timeout_ms": 60001})},
		{"wait_for poll too small", step("wait_for", map[string]any{"title": "A", "poll_ms": 5})},
		{"wait_for poll too large", step("wait_for", map[string]any{"title": "A", "poll_ms": 5001})},
		{"wait_for ocr opts without ocr_text", step("wait_for", map[string]any{"title": "A", "lang": "eng"})},
		{"wait_for app without text", step("wait_for", map[string]any{"app": "xterm"})},
		{"assert window_id and region", step("assert", map[string]any{"window_id": "0x00000010", "ocr_text": "x", "region": map[string]any{"x": 0, "y": 0, "w": 10, "h": 10}})},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := a.RunTool("batch", batchArgs("user", map[string]any{"confirm": true},
				step("type", map[string]any{"text": "must-not-run"}),
				tc.step,
			))
			if !errors.Is(err, screen.ErrInvalidArgument) {
				t.Fatalf("got %v, want INVALID_ARGUMENT", err)
			}
		})
	}
	if len(fake.typeCalls) != 0 || len(fake.focusCalls) != 0 {
		t.Fatalf("invalid batch executed writes: type=%v focus=%v", fake.typeCalls, fake.focusCalls)
	}
}

func TestBatchReadOnlyWorksInReadMode(t *testing.T) {
	a, _ := newS6App(t, policy.Read, policy.Read)
	res, err := a.RunTool("batch", batchArgs("user", nil,
		step("assert", map[string]any{"title": "A"}),
		step("wait_for", map[string]any{"ms": 1}),
	))
	if err != nil {
		t.Fatalf("read-only batch in read mode: %v", err)
	}
	data := res.Data.(map[string]any)
	if data["executed"] != 2 {
		t.Fatalf("executed = %v, want 2", data["executed"])
	}
	results := data["results"].([]batchStepResult)
	if len(results) != 2 || results[0].Tool != "assert" || results[1].Tool != "wait_for" || !strings.Contains(results[0].Text, "assert: ") {
		t.Fatalf("unexpected results: %+v", results)
	}
}

func TestBatchSequenceWaitAssertAndWindowCache(t *testing.T) {
	a, fake := newS6App(t, policy.Confirm, policy.Full)
	win10 := screen.Window{ID: "0x00000010", Title: "A", App: "xterm", X: 0, Y: 0, W: 800, H: 600, Visible: true, OnScreen: true, Focused: true}
	win20 := screen.Window{ID: "0x00000020", Title: "B", App: "xterm", X: 100, Y: 50, W: 200, H: 100, Visible: true, OnScreen: true}
	seq := &sequenceBackend{fakeBackend: fake}
	seq.windowsAt = func(call int) ([]screen.Window, error) {
		if call <= 2 {
			return []screen.Window{win10}, nil
		}
		return []screen.Window{win10, win20}, nil
	}
	a.User, a.Agent = seq, seq
	fake.active = "0x00000010"
	fake.snapshot = map[string]any{"nodes": []any{map[string]any{"name": "Ready"}}}

	res, err := a.RunTool("batch", batchArgs("user", map[string]any{"confirm": true},
		step("type", map[string]any{"window_id": "0x00000010", "text": "first"}),
		step("assert", map[string]any{"title": "a"}),
		step("wait_for", map[string]any{"window_id": "0x20", "timeout_ms": 300, "poll_ms": 25}),
		step("click", map[string]any{"window_id": "0x00000020", "x": 10, "y": 10}),
		step("type", map[string]any{"window_id": "0x00000020", "text": "second"}),
		step("assert", map[string]any{"active_window": "0x20"}),
	))
	if err != nil {
		t.Fatalf("batch sequence: %v", err)
	}
	data := res.Data.(map[string]any)
	if data["executed"] != 6 {
		t.Fatalf("executed = %v, want 6", data["executed"])
	}
	if got := strings.Join(fake.typeCalls, ","); got != "first,second" {
		t.Fatalf("type calls = %q", got)
	}
	if len(fake.clickCalls) != 1 || fake.clickCalls[0].X != 110 || fake.clickCalls[0].Y != 60 {
		t.Fatalf("click calls = %+v", fake.clickCalls)
	}
	if len(fake.focusCalls) != 1 || fake.focusCalls[0] != "0x00000020" {
		t.Fatalf("focus calls = %v", fake.focusCalls)
	}
	// #1 — type(0x10), #2 — первый опрос wait_for(0x20), #3 — второй опрос.
	// assert(title) и шаги с window_id после wait_for используют кеш.
	if seq.calls() != 3 {
		t.Fatalf("Windows calls = %d, want 3", seq.calls())
	}
	if fake.snapshotCalls != 0 || fake.shotCalls != 0 {
		t.Fatalf("unexpected extra observation: snapshot=%d shot=%d", fake.snapshotCalls, fake.shotCalls)
	}

	tail := a.Audit.Tail(20)
	wrapper := tail[len(tail)-1]
	if wrapper.Tool != "batch" || !wrapper.OK || wrapper.BatchID == "" {
		t.Fatalf("bad wrapper audit: %+v", wrapper)
	}
	var inner []string
	for _, e := range tail {
		if e.BatchID == wrapper.BatchID && e.Tool != "batch" {
			if !e.OK {
				t.Fatalf("inner step failed in audit: %+v", e)
			}
			inner = append(inner, e.Tool)
		}
	}
	if got := strings.Join(inner, ","); got != "type,assert,wait_for,click,type,assert" {
		t.Fatalf("audited inner tools = %q", got)
	}
}

func TestBatchWindowCacheRefreshesOnMiss(t *testing.T) {
	a, fake := newS6App(t, policy.Confirm, policy.Full)
	win10 := screen.Window{ID: "0x00000010", Title: "A", App: "xterm", X: 0, Y: 0, W: 800, H: 600, Visible: true, OnScreen: true}
	win20 := screen.Window{ID: "0x00000020", Title: "B", App: "xterm", X: 100, Y: 50, W: 200, H: 100, Visible: true, OnScreen: true}
	seq := &sequenceBackend{fakeBackend: fake}
	seq.windowsAt = func(call int) ([]screen.Window, error) {
		if call == 1 {
			return []screen.Window{win10}, nil
		}
		return []screen.Window{win10, win20}, nil
	}
	a.User, a.Agent = seq, seq
	fake.active = "0x00000010"

	_, err := a.RunTool("batch", batchArgs("user", map[string]any{"confirm": true},
		step("type", map[string]any{"window_id": "0x00000010", "text": "cached"}),
		step("click", map[string]any{"window_id": "0x00000020", "x": 10, "y": 10}),
	))
	if err != nil {
		t.Fatalf("batch miss refresh: %v", err)
	}
	if seq.calls() != 2 {
		t.Fatalf("Windows calls = %d, want 2 (initial + refresh on miss)", seq.calls())
	}
	if len(fake.clickCalls) != 1 || fake.clickCalls[0].X != 110 || fake.clickCalls[0].Y != 60 {
		t.Fatalf("click calls = %+v", fake.clickCalls)
	}
}

func TestBatchWaitForMSInvalidatesWindows(t *testing.T) {
	a, fake := newS6App(t, policy.Confirm, policy.Full)
	win10 := screen.Window{ID: "0x00000010", Title: "A", App: "xterm", X: 0, Y: 0, W: 800, H: 600, Visible: true, OnScreen: true}
	seq := &sequenceBackend{fakeBackend: fake}
	seq.windowsAt = func(call int) ([]screen.Window, error) { return []screen.Window{win10}, nil }
	a.User, a.Agent = seq, seq
	fake.active = "0x00000010"

	_, err := a.RunTool("batch", batchArgs("user", map[string]any{"confirm": true},
		step("type", map[string]any{"window_id": "0x00000010", "text": "one"}),
		step("wait_for", map[string]any{"ms": 1}),
		step("type", map[string]any{"window_id": "0x00000010", "text": "two"}),
	))
	if err != nil {
		t.Fatalf("batch wait ms: %v", err)
	}
	if seq.calls() != 2 {
		t.Fatalf("Windows calls = %d, want 2 (cache invalidated after pause)", seq.calls())
	}
}

func TestBatchAssertFailureStopsAndSkipsObservation(t *testing.T) {
	a, fake := newS6App(t, policy.Confirm, policy.Full)
	fake.active = "0x00000010"
	_, err := a.RunTool("batch", batchArgs("user", map[string]any{"confirm": true, "observe": map[string]any{"kind": "screenshot"}},
		step("type", map[string]any{"text": "before"}),
		step("assert", map[string]any{"active_window": "0xdead"}),
		step("type", map[string]any{"text": "after"}),
	))
	if !errors.Is(err, ErrAssertFailed) {
		t.Fatalf("got %v, want ASSERT_FAILED", err)
	}
	for _, want := range []string{"BATCH_STOPPED: шаг 2/3 (assert)", "ASSERT_FAILED", "выполнено=1"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error missing %q: %s", want, err)
		}
	}
	if got := strings.Join(fake.typeCalls, ","); got != "before" {
		t.Fatalf("type calls = %q, want only before", got)
	}
	if fake.shotCalls != 0 {
		t.Fatalf("observation ran after failure: shotCalls=%d", fake.shotCalls)
	}
	tail := a.Audit.Tail(20)
	wrapper := tail[len(tail)-1]
	if wrapper.Tool != "batch" || wrapper.OK || wrapper.BatchID == "" {
		t.Fatalf("bad wrapper audit: %+v", wrapper)
	}
	var inner []string
	for _, e := range tail {
		if e.BatchID == wrapper.BatchID && e.Tool != "batch" {
			inner = append(inner, e.Tool)
		}
	}
	if got := strings.Join(inner, ","); got != "type,assert" {
		t.Fatalf("audited inner tools = %q", got)
	}
}

func TestWaitForConditionVariants(t *testing.T) {
	a, fake := newS6App(t, policy.Full, policy.Full)
	shot, _ := makeShot(t, t.TempDir(), 200, 100)
	fake.shotResult = shot
	fake.wins = []screen.Window{{ID: "0x00000010", Title: "A", App: "xterm", Visible: true, OnScreen: true}}
	fake.active = "0x00000010"
	fake.snapshot = map[string]any{"nodes": []any{map[string]any{"name": "Ready"}}}
	a.OCR = &ocr.OCR{Run: func(ctx context.Context, path, lang string) ([]byte, error) {
		return testTSV(testOCRLine{text: "Ready", x: 1, y: 1, w: 20, h: 10}), nil
	}}

	for name, args := range map[string]map[string]any{
		"window":        {"screen": "agent", "window_id": "0x00000010"},
		"active_window": {"screen": "agent", "active_window": "0x00000010"},
		"text":          {"screen": "agent", "text": "Ready", "app": "xterm"},
		"ocr_text":      {"screen": "agent", "ocr_text": "ready"},
	} {
		t.Run(name, func(t *testing.T) {
			res, err := a.RunTool("wait_for", args)
			if err != nil {
				t.Fatalf("wait_for: %v", err)
			}
			if !strings.HasPrefix(res.Text, "wait_for: ") {
				t.Fatalf("unexpected text: %q", res.Text)
			}
		})
	}
	if fake.shotCalls != 1 {
		t.Fatalf("ocr wait shotCalls = %d, want 1", fake.shotCalls)
	}

	_, err := a.RunTool("wait_for", map[string]any{"screen": "agent", "title": "missing", "timeout_ms": 30, "poll_ms": 25})
	if !errors.Is(err, ErrWaitTimeout) || !strings.Contains(err.Error(), "WAIT_TIMEOUT") {
		t.Fatalf("timeout error = %v, want WAIT_TIMEOUT", err)
	}
	if _, err := a.RunTool("wait_for", map[string]any{"screen": "agent", "ms": 5, "title": "A"}); !errors.Is(err, screen.ErrInvalidArgument) {
		t.Fatalf("ms+condition: got %v, want INVALID_ARGUMENT", err)
	}
}

func TestTypePasteBackendAndFallback(t *testing.T) {
	a, fake := newS6App(t, policy.Full, policy.Full)
	res, err := a.RunTool("type", map[string]any{"screen": "user", "text": "привет", "paste": true})
	if err != nil {
		t.Fatalf("type paste: %v", err)
	}
	if res.Text != "type: ok (paste)" {
		t.Fatalf("text = %q", res.Text)
	}
	if len(fake.pasteCalls) != 1 || fake.pasteCalls[0] != "привет" || len(fake.typeCalls) != 0 {
		t.Fatalf("paste=%v type=%v", fake.pasteCalls, fake.typeCalls)
	}
	if _, err := a.RunTool("type", map[string]any{"screen": "user", "text": "plain"}); err != nil {
		t.Fatal(err)
	}
	if len(fake.typeCalls) != 1 || fake.typeCalls[0] != "plain" {
		t.Fatalf("type calls = %v", fake.typeCalls)
	}

	_, err = a.RunTool("batch", batchArgs("user", map[string]any{"confirm": false},
		step("type", map[string]any{"text": "via-paste", "paste": true}),
		step("type", map[string]any{"text": "plain-batch"}),
	))
	if err != nil {
		t.Fatalf("batch paste: %v", err)
	}
	if len(fake.pasteCalls) != 2 || fake.pasteCalls[1] != "via-paste" {
		t.Fatalf("paste calls = %v", fake.pasteCalls)
	}
	if len(fake.typeCalls) != 2 || fake.typeCalls[1] != "plain-batch" {
		t.Fatalf("type calls = %v", fake.typeCalls)
	}

	// screen.Agent не реализует Paste — type с paste:true обязан вернуть UNSUPPORTED.
	agentApp := &App{
		Agent: &screen.Agent{},
		Pol:   policy.Policy{User: policy.Full, Agent: policy.Full},
	}
	_, err = agentApp.RunTool("type", map[string]any{"screen": "agent", "text": "x", "paste": true})
	if !errors.Is(err, screen.ErrUnsupported) || !strings.Contains(err.Error(), "paste") {
		t.Fatalf("agent paste error = %v, want UNSUPPORTED", err)
	}

	// batch-обёртка не должна маскировать отсутствие paste на :99.
	_, err = agentApp.RunTool("batch", batchArgs("agent", nil,
		step("type", map[string]any{"text": "x", "paste": true}),
	))
	if !errors.Is(err, screen.ErrUnsupported) || !strings.Contains(err.Error(), "paste") {
		t.Fatalf("agent batch paste error = %v, want UNSUPPORTED", err)
	}
}

func TestBatchFocusWindowRefreshesWindowCacheOnMiss(t *testing.T) {
	a, fake := newS6App(t, policy.Confirm, policy.Full)
	win20 := screen.Window{ID: "0x00000020", Title: "New", App: "xterm", X: 0, Y: 0, W: 200, H: 100, Visible: true, OnScreen: true}
	seq := &sequenceBackend{fakeBackend: fake}
	seq.windowsAt = func(call int) ([]screen.Window, error) {
		if call == 1 {
			return nil, nil
		}
		return []screen.Window{win20}, nil
	}
	a.User, a.Agent = seq, seq
	fake.active = win20.ID
	res, err := a.RunTool("batch", batchArgs("user", map[string]any{"confirm": true},
		step("focus_window", map[string]any{"window_id": "0x20"}),
	))
	if err != nil {
		t.Fatalf("batch focus on new window: %v", err)
	}
	if data := res.Data.(map[string]any); data["executed"] != 1 {
		t.Fatalf("executed = %v, want 1", data["executed"])
	}
	if seq.calls() != 2 {
		t.Fatalf("Windows calls = %d, want 2 (initial miss + refresh)", seq.calls())
	}
}

func TestWaitForDisplaySchemaIsInteger(t *testing.T) {
	a, _ := newS6App(t, policy.Read, policy.Read)
	tool, ok := a.findBaseTool("wait_for")
	if !ok {
		t.Fatal("wait_for tool not found")
	}
	props, ok := tool.Schema["properties"].(map[string]any)
	if !ok {
		t.Fatalf("properties = %#v", tool.Schema["properties"])
	}
	display, ok := props["display"].(map[string]any)
	if !ok || display["type"] != "integer" {
		t.Fatalf("display schema = %#v, want integer monitor id", props["display"])
	}
}
