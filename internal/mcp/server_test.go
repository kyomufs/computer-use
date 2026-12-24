package mcp

import (
	"bytes"
	"encoding/json"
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
	if len(tools) != 20 {
		t.Fatalf("want 20 tools, got %d", len(tools))
	}
	names := map[string]bool{}
	for _, it := range tools {
		names[it.(map[string]any)["name"].(string)] = true
	}
	for _, want := range []string{"displays", "capabilities", "windows", "screenshot", "window_screenshot", "focus_window"} {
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
