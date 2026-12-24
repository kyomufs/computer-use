package app

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kyomufs/computer-use/internal/audit"
	"github.com/kyomufs/computer-use/internal/policy"
	"github.com/kyomufs/computer-use/internal/screen"
)

func newS6App(t *testing.T, userMode, agentMode policy.Mode) (*App, *fakeBackend) {
	t.Helper()
	oldSettle := focusSettle
	focusSettle = 0
	t.Cleanup(func() { focusSettle = oldSettle })

	fake := &fakeBackend{
		wins: []screen.Window{
			{ID: "0x00000010", Title: "A", App: "xterm", X: 0, Y: 0, W: 800, H: 600, Visible: true, OnScreen: true, Focused: true, Workspace: "1"},
			{ID: "0x00000020", Title: "B", App: "xterm", X: 100, Y: 50, W: 200, H: 100, Visible: true, OnScreen: true, Workspace: "1"},
		},
		active: "0x00000010",
	}
	log, err := audit.Open(filepath.Join(t.TempDir(), "audit.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	a := &App{
		User:  fake,
		Agent: fake,
		Pol:   policy.Policy{User: userMode, Agent: agentMode, Leases: policy.NewLeaseManager()},
		Audit: log,
	}
	return a, fake
}

func grantLease(t *testing.T, a *App, args map[string]any) policy.Lease {
	t.Helper()
	if _, ok := args["confirm"]; !ok {
		args["confirm"] = true
	}
	res, err := a.RunTool("grant_access", args)
	if err != nil {
		t.Fatalf("grant_access: %v", err)
	}
	l, ok := res.Data.(policy.Lease)
	if !ok {
		t.Fatalf("grant_access Data type %T, want policy.Lease", res.Data)
	}
	return l
}

func batchArgs(screenName string, extra map[string]any, steps ...map[string]any) map[string]any {
	arr := make([]any, 0, len(steps))
	for _, s := range steps {
		arr = append(arr, s)
	}
	args := map[string]any{"screen": screenName, "actions": arr}
	for k, v := range extra {
		args[k] = v
	}
	return args
}

func step(tool string, args map[string]any) map[string]any {
	m := map[string]any{"tool": tool}
	if args != nil {
		m["args"] = args
	}
	return m
}

func TestGrantAccessRequiresConfirmAndReadDenies(t *testing.T) {
	a, _ := newS6App(t, policy.Confirm, policy.Full)
	base := func() map[string]any {
		return map[string]any{"screen": "user", "window_id": "0x00000010", "actions": []any{"type"}, "confirm": true}
	}

	// Без confirm — CONFIRM_REQUIRED и запись в аудит.
	args := base()
	delete(args, "confirm")
	if _, err := a.RunTool("grant_access", args); !errors.Is(err, policy.ErrConfirm) {
		t.Fatalf("no confirm: got %v, want CONFIRM_REQUIRED", err)
	}
	// Даже на agent full grant требует явного confirm.
	agentNoConfirm := map[string]any{"screen": "agent", "window_id": "0x00000010", "actions": []any{"type"}}
	if _, err := a.RunTool("grant_access", agentNoConfirm); !errors.Is(err, policy.ErrConfirm) {
		t.Fatalf("agent no confirm: got %v, want CONFIRM_REQUIRED", err)
	}

	// Успешный grant: нормализация focus_window→focus, дедупликация, TTL по умолчанию.
	ok := map[string]any{"screen": "user", "window_id": "0x00000010", "actions": []any{"focus_window", "type", "type"}, "confirm": true}
	res, err := a.RunTool("grant_access", ok)
	if err != nil {
		t.Fatal(err)
	}
	lease := res.Data.(policy.Lease)
	if !strings.HasPrefix(lease.ID, "lease-") || lease.Screen != "user" || lease.WindowID != "0x00000010" {
		t.Fatalf("bad lease: %+v", lease)
	}
	if lease.TTLSeconds != 60 {
		t.Fatalf("default ttl=%d, want 60", lease.TTLSeconds)
	}
	if strings.Join(lease.Actions, ",") != "focus,type" {
		t.Fatalf("actions=%v, want [focus type]", lease.Actions)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(res.Text), &parsed); err != nil {
		t.Fatalf("grant text not json: %v", err)
	}
	for _, key := range []string{"lease_id", "screen", "window_id", "actions", "ttl_sec", "expires_at"} {
		if _, exists := parsed[key]; !exists {
			t.Fatalf("grant json missing %q: %s", key, res.Text)
		}
	}

	// Кастомный TTL и session lease.
	sess := grantLease(t, a, map[string]any{"screen": "user", "window_id": "*", "actions": []any{"type", "key"}, "ttl_sec": 30})
	if sess.TTLSeconds != 30 || sess.WindowID != "*" {
		t.Fatalf("bad session lease: %+v", sess)
	}

	// Плохие аргументы.
	badCases := []struct {
		name string
		set  func(map[string]any)
	}{
		{"bad screen", func(m map[string]any) { m["screen"] = "desktop" }},
		{"empty screen", func(m map[string]any) { m["screen"] = "" }},
		{"empty window", func(m map[string]any) { m["window_id"] = " " }},
		{"missing actions", func(m map[string]any) { delete(m, "actions") }},
		{"empty actions", func(m map[string]any) { m["actions"] = []any{} }},
		{"actions not strings", func(m map[string]any) { m["actions"] = []any{"type", 5} }},
		{"unknown action", func(m map[string]any) { m["actions"] = []any{"screenshot"} }},
		{"ttl string", func(m map[string]any) { m["ttl_sec"] = "30" }},
		{"ttl zero", func(m map[string]any) { m["ttl_sec"] = 0 }},
		{"ttl negative", func(m map[string]any) { m["ttl_sec"] = -1 }},
		{"ttl too big", func(m map[string]any) { m["ttl_sec"] = 901 }},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			m := base()
			tc.set(m)
			_, err := a.RunTool("grant_access", m)
			if !errors.Is(err, screen.ErrInvalidArgument) && !errors.Is(err, policy.ErrInvalid) {
				t.Fatalf("got %v, want INVALID_ARGUMENT", err)
			}
			if !strings.Contains(err.Error(), "INVALID_ARGUMENT") {
				t.Fatalf("error without code: %v", err)
			}
		})
	}

	// read-режим запрещает grant даже с confirm:true, и read побеждает confirm.
	readApp, _ := newS6App(t, policy.Read, policy.Read)
	if _, err := readApp.RunTool("grant_access", base()); !errors.Is(err, policy.ErrDenied) {
		t.Fatalf("read grant confirm: got %v, want POLICY_DENIED", err)
	}
	noConfirm := base()
	delete(noConfirm, "confirm")
	if _, err := readApp.RunTool("grant_access", noConfirm); !errors.Is(err, policy.ErrDenied) {
		t.Fatalf("read grant no confirm: got %v, want POLICY_DENIED", err)
	}
	// Agent full и user confirm: grant с confirm работает.
	if _, err := a.RunTool("grant_access", map[string]any{"screen": "agent", "window_id": "0x00000010", "actions": []any{"type"}, "confirm": true}); err != nil {
		t.Fatalf("agent grant with confirm: %v", err)
	}
}

func TestWriteToolsAcceptLeaseWildcardAndRevoke(t *testing.T) {
	a, fake := newS6App(t, policy.Confirm, policy.Full)

	// Без confirm и без lease — отказ.
	if _, err := a.RunTool("type", map[string]any{"screen": "user", "window_id": "0x00000010", "text": "denied"}); !errors.Is(err, policy.ErrConfirm) {
		t.Fatalf("type without confirm/lease: got %v, want CONFIRM_REQUIRED", err)
	}
	if _, err := a.RunTool("launch", map[string]any{"screen": "user", "command": "xterm"}); !errors.Is(err, policy.ErrConfirm) {
		t.Fatalf("launch without confirm/lease: got %v, want CONFIRM_REQUIRED", err)
	}

	l1 := grantLease(t, a, map[string]any{"screen": "user", "window_id": "0x00000010", "actions": []any{"type", "key"}, "ttl_sec": 30})
	if _, err := a.RunTool("type", map[string]any{"screen": "user", "window_id": "0x00000010", "text": "hello", "lease_id": l1.ID}); err != nil {
		t.Fatalf("type with lease: %v", err)
	}
	if _, err := a.RunTool("key", map[string]any{"screen": "user", "window_id": "0x00000010", "combo": "Return", "lease_id": l1.ID}); err != nil {
		t.Fatalf("key with lease: %v", err)
	}
	if len(fake.typeCalls) != 1 || fake.typeCalls[0] != "hello" || len(fake.keyCalls) != 1 || fake.keyCalls[0] != "Return" {
		t.Fatalf("unexpected input calls: type=%v key=%v", fake.typeCalls, fake.keyCalls)
	}

	// Неверное окно, действие и отсутствие window_id при window-lease.
	if _, err := a.RunTool("type", map[string]any{"screen": "user", "window_id": "0x00000020", "text": "wrong-window", "lease_id": l1.ID}); !errors.Is(err, policy.ErrDenied) {
		t.Fatalf("wrong window: got %v, want POLICY_DENIED", err)
	}
	if _, err := a.RunTool("click", map[string]any{"screen": "user", "window_id": "0x00000010", "x": 5, "y": 5, "lease_id": l1.ID}); !errors.Is(err, policy.ErrDenied) {
		t.Fatalf("wrong action: got %v, want POLICY_DENIED", err)
	}
	if _, err := a.RunTool("type", map[string]any{"screen": "user", "text": "no-window", "lease_id": l1.ID}); !errors.Is(err, policy.ErrDenied) {
		t.Fatalf("window lease without window_id: got %v, want POLICY_DENIED", err)
	}
	if len(fake.typeCalls) != 1 || len(fake.clickCalls) != 0 {
		t.Fatalf("denied calls reached backend: type=%v click=%v", fake.typeCalls, fake.clickCalls)
	}

	// Отзыв и повторный отзыв.
	revRes, err := a.RunTool("revoke_access", map[string]any{"lease_id": l1.ID})
	if err != nil {
		t.Fatal(err)
	}
	rev := revRes.Data.(map[string]any)
	if rev["lease_id"] != l1.ID || rev["revoked"] != true {
		t.Fatalf("bad revoke result: %v", rev)
	}
	revUnknown, err := a.RunTool("revoke_access", map[string]any{"lease_id": l1.ID})
	if err != nil {
		t.Fatal(err)
	}
	if got := revUnknown.Data.(map[string]any); got["revoked"] != false {
		t.Fatalf("second revoke should be false: %v", got)
	}
	if _, err := a.RunTool("type", map[string]any{"screen": "user", "window_id": "0x00000010", "text": "after-revoke", "lease_id": l1.ID}); !errors.Is(err, policy.ErrConfirm) {
		t.Fatalf("after revoke: got %v, want CONFIRM_REQUIRED", err)
	}
	if len(fake.typeCalls) != 1 {
		t.Fatalf("revoked lease reached backend: %v", fake.typeCalls)
	}
	if _, err := a.RunTool("revoke_access", map[string]any{"lease_id": " "}); !errors.Is(err, screen.ErrInvalidArgument) {
		t.Fatalf("empty revoke id: got %v, want INVALID_ARGUMENT", err)
	}

	// Session lease: глобальный click и launch без window_id.
	sess := grantLease(t, a, map[string]any{"screen": "user", "window_id": "*", "actions": []any{"click", "launch", "type"}, "ttl_sec": 30})
	if _, err := a.RunTool("click", map[string]any{"screen": "user", "x": 12, "y": 34, "lease_id": sess.ID}); err != nil {
		t.Fatalf("session click: %v", err)
	}
	if len(fake.clickCalls) != 1 || fake.clickCalls[0] != (fakeClick{12, 34, "left"}) {
		t.Fatalf("click calls: %+v", fake.clickCalls)
	}
	if _, err := a.RunTool("launch", map[string]any{"screen": "user", "command": "xterm", "args": []any{"-e", "sleep 1"}, "lease_id": sess.ID}); err != nil {
		t.Fatalf("session launch: %v", err)
	}
	if _, err := a.RunTool("key", map[string]any{"screen": "user", "combo": "Return", "lease_id": sess.ID}); !errors.Is(err, policy.ErrDenied) {
		t.Fatalf("session wrong action: got %v, want POLICY_DENIED", err)
	}

	// Истечение TTL: через 1.1 с lease больше не действует.
	exp := grantLease(t, a, map[string]any{"screen": "user", "window_id": "0x00000010", "actions": []any{"type"}, "ttl_sec": 1})
	time.Sleep(1100 * time.Millisecond)
	if _, err := a.RunTool("type", map[string]any{"screen": "user", "window_id": "0x00000010", "text": "late", "lease_id": exp.ID}); !errors.Is(err, policy.ErrConfirm) {
		t.Fatalf("expired lease: got %v, want CONFIRM_REQUIRED", err)
	}
	if len(fake.typeCalls) != 1 {
		t.Fatalf("expired lease reached backend: %v", fake.typeCalls)
	}

	// Аудит: lease_id есть у успешных и отклонённых write-действий.
	tail := a.Audit.Tail(100)
	foundLeaseOK, foundExpired := false, false
	for _, e := range tail {
		if e.Tool == "type" && e.LeaseID == l1.ID && e.OK && e.Error == "" && e.BatchID == "" {
			foundLeaseOK = true
		}
		if e.Tool == "type" && e.LeaseID == exp.ID && !e.OK && strings.Contains(e.Error, "CONFIRM_REQUIRED") {
			foundExpired = true
		}
	}
	if !foundLeaseOK || !foundExpired {
		t.Fatalf("audit lease metadata missing: foundLeaseOK=%v foundExpired=%v tail=%+v", foundLeaseOK, foundExpired, tail)
	}
	// audit_tail отдаёт lease_id в JSON.
	at, err := a.RunTool("audit_tail", map[string]any{"n": 100})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(at.Text, `"lease_id": "`+l1.ID+`"`) {
		t.Fatalf("audit_tail json missing lease_id %q:\n%s", l1.ID, at.Text)
	}
}

func TestBatchWithoutConfirmStopsAndAudits(t *testing.T) {
	a, fake := newS6App(t, policy.Confirm, policy.Full)
	args := batchArgs("user", nil,
		step("type", map[string]any{"window_id": "0x00000010", "text": "nope"}),
		step("key", map[string]any{"window_id": "0x00000010", "combo": "Return"}),
	)
	_, err := a.RunTool("batch", args)
	if !errors.Is(err, policy.ErrConfirm) {
		t.Fatalf("batch without confirm: got %v, want CONFIRM_REQUIRED", err)
	}
	msg := err.Error()
	for _, want := range []string{"BATCH_STOPPED: шаг 1/2 (type)", "CONFIRM_REQUIRED", "выполнено=0", "batch_id=batch-"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("batch error missing %q: %s", want, msg)
		}
	}
	if len(fake.typeCalls) != 0 || len(fake.keyCalls) != 0 {
		t.Fatalf("stopped batch touched backend: type=%v key=%v", fake.typeCalls, fake.keyCalls)
	}
	tail := a.Audit.Tail(10)
	if len(tail) < 2 {
		t.Fatalf("audit entries missing: %+v", tail)
	}
	inner, wrapper := tail[len(tail)-2], tail[len(tail)-1]
	if wrapper.Tool != "batch" || wrapper.OK || wrapper.BatchID == "" || !strings.Contains(wrapper.Error, "BATCH_STOPPED") {
		t.Fatalf("bad batch wrapper audit: %+v", wrapper)
	}
	if inner.Tool != "type" || inner.OK || inner.BatchID != wrapper.BatchID || !strings.Contains(inner.Error, "CONFIRM_REQUIRED") {
		t.Fatalf("bad inner audit: %+v (wrapper batch %q)", inner, wrapper.BatchID)
	}
}

func TestBatchConfirmSuccessAuditAndInnerScreen(t *testing.T) {
	a, fake := newS6App(t, policy.Confirm, policy.Full)
	args := batchArgs("user", map[string]any{"confirm": true},
		step("type", map[string]any{"window_id": "0x00000010", "text": "abc"}),
		step("key", map[string]any{"window_id": "0x00000010", "combo": "Return"}),
		step("click", map[string]any{"window_id": "0x00000010", "x": 30, "y": 40, "screen": "user"}),
	)
	res, err := a.RunTool("batch", args)
	if err != nil {
		t.Fatal(err)
	}
	data := res.Data.(map[string]any)
	if data["ok"] != true || data["executed"] != 3 {
		t.Fatalf("bad batch result: %+v", data)
	}
	batchID, _ := data["batch_id"].(string)
	if !strings.HasPrefix(batchID, "batch-") {
		t.Fatalf("bad batch_id %q", batchID)
	}
	var parsed struct {
		BatchID  string `json:"batch_id"`
		OK       bool   `json:"ok"`
		Executed int    `json:"executed"`
		Results  []struct {
			Tool string `json:"tool"`
			OK   bool   `json:"ok"`
			Text string `json:"text"`
		} `json:"results"`
	}
	if err := json.Unmarshal([]byte(res.Text), &parsed); err != nil {
		t.Fatalf("batch json: %v", err)
	}
	if parsed.BatchID != batchID || !parsed.OK || parsed.Executed != 3 || len(parsed.Results) != 3 {
		t.Fatalf("bad batch json: %+v", parsed)
	}
	for i, want := range []string{"type", "key", "click"} {
		if parsed.Results[i].Tool != want || !parsed.Results[i].OK || parsed.Results[i].Text != want+": ok" {
			t.Fatalf("result %d: %+v", i, parsed.Results[i])
		}
	}
	if len(fake.typeCalls) != 1 || fake.typeCalls[0] != "abc" || len(fake.keyCalls) != 1 || fake.keyCalls[0] != "Return" {
		t.Fatalf("backend input: type=%v key=%v", fake.typeCalls, fake.keyCalls)
	}
	if len(fake.clickCalls) != 1 || fake.clickCalls[0] != (fakeClick{30, 40, "left"}) {
		t.Fatalf("click calls: %+v", fake.clickCalls)
	}
	var entries []audit.Entry
	for _, e := range a.Audit.Tail(50) {
		if e.BatchID == batchID {
			entries = append(entries, e)
		}
	}
	if len(entries) != 4 {
		t.Fatalf("want 3 inner + 1 wrapper audit entries, got %d: %+v", len(entries), entries)
	}
	wantTools := []string{"type", "key", "click", "batch"}
	for i, want := range wantTools {
		if entries[i].Tool != want || !entries[i].OK || entries[i].LeaseID != "" || entries[i].BatchID != batchID {
			t.Fatalf("entry %d = %+v, want tool=%s ok lease empty batch=%s", i, entries[i], want, batchID)
		}
	}
	at, err := a.RunTool("audit_tail", map[string]any{"n": 10})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(at.Text, `"batch_id": "`+batchID+`"`) {
		t.Fatalf("audit_tail missing batch_id %q:\n%s", batchID, at.Text)
	}
}

func TestBatchWithLeaseMismatchStopAndAudit(t *testing.T) {
	a, fake := newS6App(t, policy.Confirm, policy.Full)
	l := grantLease(t, a, map[string]any{"screen": "user", "window_id": "0x00000010", "actions": []any{"focus_window", "type", "key"}, "ttl_sec": 30})

	// Успешный batch с одним window lease без confirm.
	okArgs := batchArgs("user", map[string]any{"lease_id": l.ID},
		step("focus_window", map[string]any{"window_id": "0x00000010"}),
		step("type", map[string]any{"window_id": "0x00000010", "text": "leased"}),
		step("key", map[string]any{"window_id": "0x00000010", "combo": "Return"}),
	)
	res, err := a.RunTool("batch", okArgs)
	if err != nil {
		t.Fatalf("leased batch: %v", err)
	}
	okData := res.Data.(map[string]any)
	okBatchID, _ := okData["batch_id"].(string)
	if okData["executed"] != 3 {
		t.Fatalf("leased batch result: %+v", okData)
	}
	if len(fake.typeCalls) != 1 || fake.typeCalls[0] != "leased" || len(fake.keyCalls) != 1 || fake.keyCalls[0] != "Return" {
		t.Fatalf("backend input: type=%v key=%v", fake.typeCalls, fake.keyCalls)
	}
	for _, e := range a.Audit.Tail(50) {
		if e.BatchID == okBatchID && e.LeaseID != l.ID {
			t.Fatalf("lease_id not recorded for batch entry: %+v", e)
		}
	}
	innerOK := 0
	for _, e := range a.Audit.Tail(50) {
		if e.BatchID == okBatchID && e.Tool != "batch" {
			if !e.OK || e.LeaseID != l.ID {
				t.Fatalf("bad inner leased audit: %+v", e)
			}
			innerOK++
		}
	}
	if innerOK != 3 {
		t.Fatalf("want 3 inner leased entries, got %d", innerOK)
	}

	// Lease без click: шаг 2 падает POLICY_DENIED, шаг 3 не выполняется.
	l2 := grantLease(t, a, map[string]any{"screen": "user", "window_id": "0x00000010", "actions": []any{"focus", "type"}, "ttl_sec": 30})
	_, err = a.RunTool("batch", batchArgs("user", map[string]any{"lease_id": l2.ID},
		step("focus_window", map[string]any{"window_id": "0x00000010"}),
		step("click", map[string]any{"window_id": "0x00000010", "x": 1, "y": 1}),
		step("type", map[string]any{"window_id": "0x00000010", "text": "never"}),
	))
	if !errors.Is(err, policy.ErrDenied) {
		t.Fatalf("lease action mismatch: got %v, want POLICY_DENIED", err)
	}
	msg := err.Error()
	for _, want := range []string{"BATCH_STOPPED: шаг 2/3 (click)", "POLICY_DENIED", "выполнено=1", "batch_id=batch-"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("mismatch error missing %q: %s", want, msg)
		}
	}
	if len(fake.clickCalls) != 0 || len(fake.typeCalls) != 1 {
		t.Fatalf("stopped leased batch touched backend: click=%v type=%v", fake.clickCalls, fake.typeCalls)
	}
	tail := a.Audit.Tail(10)
	wrapper := tail[len(tail)-1]
	if wrapper.Tool != "batch" || wrapper.OK || wrapper.LeaseID != l2.ID || wrapper.BatchID == "" {
		t.Fatalf("bad lease batch wrapper audit: %+v", wrapper)
	}
	// Последние записи с batch_id: focus_window ok, click fail, wrapper.
	var filtered []audit.Entry
	for _, e := range a.Audit.Tail(50) {
		if e.BatchID == wrapper.BatchID {
			filtered = append(filtered, e)
		}
	}
	if len(filtered) != 3 {
		t.Fatalf("want focus, click, wrapper entries, got %+v", filtered)
	}
	if filtered[0].Tool != "focus_window" || !filtered[0].OK || filtered[1].Tool != "click" || filtered[1].OK || !strings.Contains(filtered[1].Error, "POLICY_DENIED") {
		t.Fatalf("bad filtered audit: %+v", filtered)
	}
	for _, e := range filtered {
		if e.LeaseID != l2.ID {
			t.Fatalf("lease_id missing in stopped batch audit: %+v", e)
		}
	}
	// Нет записи шага 3.
	for _, e := range filtered {
		if e.Tool == "type" {
			t.Fatalf("third step must not be audited: %+v", e)
		}
	}

	// Окно не совпадает с lease.
	l3 := grantLease(t, a, map[string]any{"screen": "user", "window_id": "0x00000020", "actions": []any{"type"}, "ttl_sec": 30})
	_, err = a.RunTool("batch", batchArgs("user", map[string]any{"lease_id": l3.ID},
		step("type", map[string]any{"window_id": "0x00000010", "text": "wrong-window"}),
	))
	if !errors.Is(err, policy.ErrDenied) || !strings.Contains(err.Error(), "шаг 1/1 (type)") || !strings.Contains(err.Error(), "выполнено=0") {
		t.Fatalf("lease window mismatch: %v", err)
	}
	if len(fake.typeCalls) != 1 {
		t.Fatalf("window-mismatch lease reached backend: %v", fake.typeCalls)
	}
}

func TestBatchRuntimeErrorStopsOnFirstFailure(t *testing.T) {
	a, fake := newS6App(t, policy.Confirm, policy.Full)
	_, err := a.RunTool("batch", batchArgs("user", map[string]any{"confirm": true},
		step("type", map[string]any{"window_id": "0x00000010", "text": "first"}),
		step("type", map[string]any{"window_id": "0xdead", "text": "second"}),
		step("type", map[string]any{"window_id": "0x00000010", "text": "third"}),
	))
	if !errors.Is(err, screen.ErrWindowNotFound) {
		t.Fatalf("batch runtime error: got %v, want WINDOW_NOT_FOUND", err)
	}
	msg := err.Error()
	for _, want := range []string{"BATCH_STOPPED: шаг 2/3 (type)", "WINDOW_NOT_FOUND", "выполнено=1"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("runtime error missing %q: %s", want, msg)
		}
	}
	if len(fake.typeCalls) != 1 || fake.typeCalls[0] != "first" {
		t.Fatalf("batch should execute only first step, got %v", fake.typeCalls)
	}
	last := a.Audit.Tail(1)[0]
	if last.Tool != "batch" || last.OK || last.BatchID == "" || !strings.Contains(last.Error, "BATCH_STOPPED") {
		t.Fatalf("bad wrapper audit: %+v", last)
	}
	var inner []audit.Entry
	for _, e := range a.Audit.Tail(50) {
		if e.BatchID == last.BatchID && e.Tool != "batch" {
			inner = append(inner, e)
		}
	}
	if len(inner) != 2 || !inner[0].OK || inner[1].OK || !strings.Contains(inner[1].Error, "WINDOW_NOT_FOUND") {
		t.Fatalf("want first ok + second error audit entries, got %+v", inner)
	}
}

func TestBatchValidation(t *testing.T) {
	a, fake := newS6App(t, policy.Confirm, policy.Full)
	tooMany := make([]any, 51)
	for i := range tooMany {
		tooMany[i] = step("type", map[string]any{"text": "x"})
	}
	cases := []struct {
		name string
		args map[string]any
	}{
		{"bad screen", batchArgs("desktop", map[string]any{"confirm": true}, step("type", map[string]any{"text": "x"}))},
		{"missing actions", map[string]any{"screen": "user", "confirm": true}},
		{"empty actions", batchArgs("user", map[string]any{"confirm": true})},
		{"actions not array", map[string]any{"screen": "user", "confirm": true, "actions": "x"}},
		{"too many actions", map[string]any{"screen": "user", "confirm": true, "actions": tooMany}},
		{"step not object", batchArgs("user", map[string]any{"confirm": true}, map[string]any{"tool": 5})},
		{"missing tool", batchArgs("user", map[string]any{"confirm": true}, map[string]any{"args": map[string]any{}})},
		{"unknown tool", batchArgs("user", map[string]any{"confirm": true}, step("bogus", nil))},
		{"read tool", batchArgs("user", map[string]any{"confirm": true}, step("screenshot", nil))},
		{"launch nested", batchArgs("user", map[string]any{"confirm": true}, step("launch", map[string]any{"command": "xterm"}))},
		{"batch nested", batchArgs("user", map[string]any{"confirm": true}, step("batch", nil))},
		{"grant nested", batchArgs("user", map[string]any{"confirm": true}, step("grant_access", nil))},
		{"revoke nested", batchArgs("user", map[string]any{"confirm": true}, step("revoke_access", nil))},
		{"args not object", batchArgs("user", map[string]any{"confirm": true}, map[string]any{"tool": "type", "args": "x"})},
		{"nested confirm", batchArgs("user", map[string]any{"confirm": true}, step("type", map[string]any{"text": "x", "confirm": true}))},
		{"nested lease", batchArgs("user", map[string]any{"confirm": true}, step("type", map[string]any{"text": "x", "lease_id": "lease-x"}))},
		{"screen mismatch", batchArgs("user", map[string]any{"confirm": true}, step("type", map[string]any{"screen": "agent", "text": "x"}))},
		{"screen not string", batchArgs("user", map[string]any{"confirm": true}, step("type", map[string]any{"screen": 5, "text": "x"}))},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := a.RunTool("batch", tc.args)
			if !errors.Is(err, screen.ErrInvalidArgument) {
				t.Fatalf("got %v, want INVALID_ARGUMENT", err)
			}
		})
	}
	if len(fake.typeCalls) != 0 {
		t.Fatalf("invalid batches touched backend: %v", fake.typeCalls)
	}

	// 50 шагов допустимы.
	fifty := make([]any, 50)
	for i := range fifty {
		fifty[i] = step("type", map[string]any{"text": "x"})
	}
	a2, fake2 := newS6App(t, policy.Confirm, policy.Full)
	res, err := a2.RunTool("batch", map[string]any{"screen": "agent", "actions": fifty})
	if err != nil {
		t.Fatalf("50 actions should be accepted: %v", err)
	}
	if got := res.Data.(map[string]any)["executed"]; got != 50 || len(fake2.typeCalls) != 50 {
		t.Fatalf("50-action batch: executed=%v typeCalls=%d", got, len(fake2.typeCalls))
	}

	// Явный screen, совпадающий с batch, допустим.
	if _, err := a.RunTool("batch", batchArgs("user", map[string]any{"confirm": true}, step("type", map[string]any{"screen": "user", "text": "ok"}))); err != nil {
		t.Fatalf("matching inner screen: %v", err)
	}
	if len(fake.typeCalls) != 1 || fake.typeCalls[0] != "ok" {
		t.Fatalf("matching inner screen not executed: %v", fake.typeCalls)
	}
}

func TestBatchReadModeDenied(t *testing.T) {
	a, fake := newS6App(t, policy.Read, policy.Full)
	_, err := a.RunTool("batch", batchArgs("user", map[string]any{"confirm": true}, step("type", map[string]any{"text": "x"})))
	if !errors.Is(err, policy.ErrDenied) {
		t.Fatalf("batch read: got %v, want POLICY_DENIED", err)
	}
	msg := err.Error()
	for _, want := range []string{"BATCH_STOPPED: шаг 1/1 (type)", "POLICY_DENIED", "выполнено=0"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("batch read error missing %q: %s", want, msg)
		}
	}
	if len(fake.typeCalls) != 0 {
		t.Fatalf("read-mode batch reached backend: %v", fake.typeCalls)
	}
	tail := a.Audit.Tail(2)
	if len(tail) != 2 || tail[0].Tool != "type" || tail[0].OK || tail[1].Tool != "batch" || tail[1].OK || tail[0].BatchID != tail[1].BatchID {
		t.Fatalf("bad read-mode batch audit: %+v", tail)
	}
}
