package mcp

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/kyomufs/computer-use/internal/app"
)

func TestListAndPolicyDeny(t *testing.T) {
	t.Setenv("CU_USER_MODE", "confirm")
	t.Setenv("CU_AUDIT_PATH", t.TempDir()+"/audit.jsonl")
	a, err := app.New()
	if err != nil {
		t.Fatal(err)
	}
	reqs := []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"click","arguments":{"screen":"user","x":10,"y":10}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"bogus"}`,
	}
	var in, out bytes.Buffer
	in.WriteString(strings.Join(reqs, "\n") + "\n")
	if err := Serve(a, &in, &out); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 4 {
		t.Fatalf("want 4 responses (notification skipped), got %d:\n%s", len(lines), out.String())
	}
	var init, list, call, bogus map[string]any
	for i, dst := range []*map[string]any{&init, &list, &call, &bogus} {
		if err := json.Unmarshal([]byte(lines[i]), dst); err != nil {
			t.Fatalf("line %d: %v", i, err)
		}
	}
	if init["result"].(map[string]any)["serverInfo"].(map[string]any)["name"] != "computer-use" {
		t.Fatalf("init: %v", init)
	}
	tools := list["result"].(map[string]any)["tools"].([]any)
	if len(tools) != 26 {
		t.Fatalf("want 26 tools, got %d", len(tools))
	}
	names := map[string]bool{}
	for _, it := range tools {
		names[it.(map[string]any)["name"].(string)] = true
	}
	for _, want := range []string{"displays", "capabilities", "windows", "screenshot", "window_screenshot", "observe", "ocr", "focus_window", "grant_access", "revoke_access", "batch", "record"} {
		if !names[want] {
			t.Fatalf("tools/list не содержит %q", want)
		}
	}
	res := call["result"].(map[string]any)
	if res["isError"] != true {
		t.Fatalf("want policy error, got %v", call)
	}
	txt := res["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(txt, "CONFIRM_REQUIRED") {
		t.Fatalf("want CONFIRM_REQUIRED, got %q", txt)
	}
	if bogus["error"] == nil {
		t.Fatalf("want JSON-RPC error for unknown method, got %v", bogus)
	}
}

func TestGrantRevokeAndBatchErrorsOverMCP(t *testing.T) {
	t.Setenv("CU_USER_MODE", "confirm")
	t.Setenv("CU_AGENT_MODE", "full")
	auditPath := t.TempDir() + "/audit.jsonl"
	t.Setenv("CU_AUDIT_PATH", auditPath)
	a, err := app.New()
	if err != nil {
		t.Fatal(err)
	}
	call := func(id int, name string, args map[string]any) string {
		b, err := json.Marshal(map[string]any{
			"jsonrpc": "2.0", "id": id, "method": "tools/call",
			"params": map[string]any{"name": name, "arguments": args},
		})
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	reqs := []string{
		`{"jsonrpc":"2.0","id":100,"method":"initialize","params":{"protocolVersion":"2024-11-05"}}`,
		call(1, "grant_access", map[string]any{"screen": "user", "window_id": "0x00000010", "actions": []any{"type"}}),
		call(2, "grant_access", map[string]any{"screen": "user", "window_id": "0x00000010", "actions": []any{"type", "key"}, "ttl_sec": 30, "confirm": true}),
		call(3, "revoke_access", map[string]any{"lease_id": "__LEASE__"}),
		call(4, "revoke_access", map[string]any{"lease_id": "__LEASE__"}),
		call(5, "batch", map[string]any{"screen": "user", "confirm": true, "actions": []any{map[string]any{"tool": "bogus", "args": map[string]any{}}}}),
		call(6, "batch", map[string]any{"screen": "user", "confirm": true, "actions": []any{}}),
		call(7, "batch", map[string]any{"screen": "user", "actions": []any{map[string]any{"tool": "type", "args": map[string]any{"window_id": "0x00000010", "text": "x"}}}}),
		call(8, "revoke_access", map[string]any{"lease_id": " "}),
	}

	// Первый проход: получаем lease_id из ответа id=2.
	var in, out bytes.Buffer
	in.WriteString(strings.Join(reqs, "\n") + "\n")
	if err := Serve(a, &in, &out); err != nil {
		t.Fatal(err)
	}
	responses := map[int]map[string]any{}
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("bad response line %q: %v", line, err)
		}
		if idf, ok := m["id"].(float64); ok {
			responses[int(idf)] = m
		}
	}
	if len(responses) != 9 {
		t.Fatalf("want 9 responses, got %d:\n%s", len(responses), out.String())
	}
	resultText := func(id int) (string, bool) {
		t.Helper()
		resp := responses[id]
		res, ok := resp["result"].(map[string]any)
		if !ok {
			t.Fatalf("response %d has no result: %v", id, resp)
		}
		content := res["content"].([]any)[0].(map[string]any)
		text, _ := content["text"].(string)
		isErr, _ := res["isError"].(bool)
		return text, isErr
	}

	// id=1: grant без confirm.
	if text, isErr := resultText(1); !isErr || !strings.Contains(text, "CONFIRM_REQUIRED") {
		t.Fatalf("id=1: isErr=%v text=%q", isErr, text)
	}
	// id=2: grant с confirm, возвращает lease_id.
	leaseJSON, isErr := resultText(2)
	if isErr {
		t.Fatalf("id=2 grant failed: %s", leaseJSON)
	}
	var lease struct {
		LeaseID   string   `json:"lease_id"`
		Screen    string   `json:"screen"`
		WindowID  string   `json:"window_id"`
		Actions   []string `json:"actions"`
		TTL       int      `json:"ttl_sec"`
		ExpiresAt string   `json:"expires_at"`
	}
	if err := json.Unmarshal([]byte(leaseJSON), &lease); err != nil {
		t.Fatalf("lease json: %v\n%s", err, leaseJSON)
	}
	if !strings.HasPrefix(lease.LeaseID, "lease-") || lease.Screen != "user" || lease.WindowID != "0x00000010" || strings.Join(lease.Actions, ",") != "type,key" || lease.TTL != 30 || lease.ExpiresAt == "" {
		t.Fatalf("bad lease: %+v", lease)
	}
	// id=5,6: структурная валидация batch.
	for _, id := range []int{5, 6} {
		if text, isErr := resultText(id); !isErr || !strings.Contains(text, "INVALID_ARGUMENT") {
			t.Fatalf("id=%d: isErr=%v text=%q", id, isErr, text)
		}
	}
	// id=7: batch без confirm останавливается до backend.
	if text, isErr := resultText(7); !isErr || !strings.Contains(text, "CONFIRM_REQUIRED") || !strings.Contains(text, "BATCH_STOPPED: шаг 1/1 (type)") || !strings.Contains(text, "выполнено=0") {
		t.Fatalf("id=7: isErr=%v text=%q", isErr, text)
	}
	// id=8: пустой lease_id.
	if text, isErr := resultText(8); !isErr || !strings.Contains(text, "INVALID_ARGUMENT") {
		t.Fatalf("id=8: isErr=%v text=%q", isErr, text)
	}

	// Второй проход с реальным lease_id для revoke (id=3) и повторного revoke (id=4);
	// id=2 здесь снова создаст новый lease, но id=3/4 проверяем на первом.
	reqs[3] = strings.ReplaceAll(reqs[3], "__LEASE__", lease.LeaseID)
	reqs[4] = strings.ReplaceAll(reqs[4], "__LEASE__", lease.LeaseID)
	reqs = append(reqs[:2], reqs[3:]...)
	in.Reset()
	out.Reset()
	in.WriteString(strings.Join(reqs, "\n") + "\n")
	if err := Serve(a, &in, &out); err != nil {
		t.Fatal(err)
	}
	responses = map[int]map[string]any{}
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatal(err)
		}
		if idf, ok := m["id"].(float64); ok {
			responses[int(idf)] = m
		}
	}
	if text, isErr := resultText(3); isErr || !strings.Contains(text, `"revoked": true`) || !strings.Contains(text, lease.LeaseID) {
		t.Fatalf("id=3: isErr=%v text=%q", isErr, text)
	}
	if text, isErr := resultText(4); isErr || !strings.Contains(text, `"revoked": false`) {
		t.Fatalf("id=4: isErr=%v text=%q", isErr, text)
	}
	// Аудит содержит lease_id и batch_id для S6 вызовов.
	raw, err := os.ReadFile(auditPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"lease_id":"`+lease.LeaseID+`"`) || !strings.Contains(string(raw), `"batch_id":"batch-`) {
		t.Fatalf("audit jsonl missing lease/batch metadata:\n%s", raw)
	}
}
