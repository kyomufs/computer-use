package audit

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAppendTailAndMetadataJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	t.Setenv("CU_AUDIT_PATH", path)
	if DefaultPath() != path {
		t.Fatalf("DefaultPath()=%q, want %q", DefaultPath(), path)
	}
	log, err := Open("")
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("audit file mode=%o, want 600", perm)
	}
	log.Append(Entry{
		Tool: "type", Screen: "user", Args: map[string]any{"text": "hello"},
		OK: true, LeaseID: "lease-1", BatchID: "batch-1",
	})
	// zero time заполняется, ошибка и пустой ok сохраняются.
	log.Append(Entry{Tool: "click", Screen: "user", OK: false, Error: "CONFIRM_REQUIRED"})

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 2 {
		t.Fatalf("want 2 jsonl lines, got %d: %q", len(lines), raw)
	}
	var first map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &first); err != nil {
		t.Fatal(err)
	}
	if first["ts"] == "" || first["tool"] != "type" || first["screen"] != "user" || first["ok"] != true {
		t.Fatalf("bad base fields: %v", first)
	}
	if first["lease_id"] != "lease-1" || first["batch_id"] != "batch-1" {
		t.Fatalf("lease/batch metadata missing: %v", first)
	}
	if args, ok := first["args"].(map[string]any); !ok || args["text"] != "hello" {
		t.Fatalf("args not preserved: %v", first["args"])
	}
	var second map[string]any
	if err := json.Unmarshal([]byte(lines[1]), &second); err != nil {
		t.Fatal(err)
	}
	if _, exists := second["lease_id"]; exists {
		t.Fatalf("empty lease_id must be omitted: %v", second)
	}
	if _, exists := second["batch_id"]; exists {
		t.Fatalf("empty batch_id must be omitted: %v", second)
	}
	if second["ok"] != false || second["error"] != "CONFIRM_REQUIRED" || second["ts"] == "" {
		t.Fatalf("bad second entry: %v", second)
	}

	tail := log.Tail(1)
	if len(tail) != 1 || tail[0].Tool != "click" || tail[0].OK || tail[0].Error != "CONFIRM_REQUIRED" {
		t.Fatalf("Tail(1)=%+v", tail)
	}
	all := log.Tail(10)
	if len(all) != 2 || all[0].LeaseID != "lease-1" || all[0].BatchID != "batch-1" {
		t.Fatalf("Tail(10)=%+v", all)
	}

	// n<=0 — последние 20 записей.
	for i := 0; i < 25; i++ {
		log.Append(Entry{Tool: "wait_for", OK: true})
	}
	if got := len(log.Tail(0)); got != 20 {
		t.Fatalf("Tail(0) len=%d, want 20", got)
	}
	if got := len(log.Tail(100)); got != 27 {
		t.Fatalf("Tail(100) len=%d, want 27", got)
	}
}

func TestNilLogAndBadPathDoNotPanic(t *testing.T) {
	var nilLog *Log
	nilLog.Append(Entry{Tool: "type"})
	if got := nilLog.Tail(5); got != nil {
		t.Fatalf("nil Tail=%v, want nil", got)
	}
	// Append в недоступный путь не паникует и не ломает действие.
	dir := t.TempDir()
	bad := &Log{path: filepath.Join(dir, "missing", "audit.jsonl")}
	bad.Append(Entry{Tool: "type"})
	if got := bad.Tail(5); got != nil {
		t.Fatalf("bad path Tail=%v, want nil", got)
	}
	parentFile := filepath.Join(dir, "file-not-dir")
	if err := os.WriteFile(parentFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(filepath.Join(parentFile, "x.jsonl")); err == nil {
		t.Fatal("want error when parent is a file")
	}
}
