// Package audit пишет журнал действий агента в JSONL.
package audit

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Entry — одна запись журнала.
type Entry struct {
	Time    string `json:"ts"`
	Tool    string `json:"tool"`
	Screen  string `json:"screen,omitempty"`
	Args    any    `json:"args,omitempty"`
	OK      bool   `json:"ok"`
	Error   string `json:"error,omitempty"`
	LeaseID string `json:"lease_id,omitempty"`
	BatchID string `json:"batch_id,omitempty"`
	// RecordingID/Path — идентификатор и файл видео для инструмента record.
	RecordingID string `json:"recording_id,omitempty"`
	Path        string `json:"path,omitempty"`
}

// Log — append-only JSONL-файл.
type Log struct {
	path string
	mu   sync.Mutex
}

// DefaultPath: ~/.local/state/computer-use/audit.jsonl или CU_AUDIT_PATH.
func DefaultPath() string {
	if p := os.Getenv("CU_AUDIT_PATH"); p != "" {
		return p
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "state", "computer-use", "audit.jsonl")
}

// Open создаёт каталог и файл журнала.
func Open(path string) (*Log, error) {
	if path == "" {
		path = DefaultPath()
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	if _, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err != nil {
		return nil, err
	}
	return &Log{path: path}, nil
}

// Append добавляет запись. Ошибка записи не должна ломать действие.
func (l *Log) Append(e Entry) {
	if l == nil {
		return
	}
	if e.Time == "" {
		e.Time = time.Now().Format(time.RFC3339)
	}
	b, err := json.Marshal(e)
	if err != nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	f, err := os.OpenFile(l.path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(b, '\n'))
}

// Tail возвращает последние n записей (n<=0 — 20).
func (l *Log) Tail(n int) []Entry {
	if l == nil {
		return nil
	}
	if n <= 0 {
		n = 20
	}
	data, err := os.ReadFile(l.path)
	if err != nil {
		return nil
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	out := make([]Entry, 0, len(lines))
	for _, ln := range lines {
		if ln == "" {
			continue
		}
		var e Entry
		if json.Unmarshal([]byte(ln), &e) == nil {
			out = append(out, e)
		}
	}
	return out
}
