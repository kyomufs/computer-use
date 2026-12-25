package overlay

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestWriteReadRecording(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sub", "recording.json")
	ind, err := ReadRecording(path)
	if err != nil {
		t.Fatalf("ReadRecording absent: %v", err)
	}
	if ind.Active || ind.Version != RecordingVersion || ind.ID != "" {
		t.Fatalf("absent indicator = %+v", ind)
	}
	want := RecordingIndicator{
		Active: true, ID: "rec-1234", Screen: "user",
		StartedAtMS: 1766600000123, Path: "/tmp/rec.mp4",
	}
	if err := WriteRecording(path, want); err != nil {
		t.Fatalf("WriteRecording: %v", err)
	}
	// Версия выставляется писателем; поля совпадают.
	want.Version = RecordingVersion
	got, err := ReadRecording(path)
	if err != nil {
		t.Fatalf("ReadRecording: %v", err)
	}
	if got != want {
		t.Fatalf("ReadRecording = %+v, want %+v", got, want)
	}
	// Права 0600 и валидный JSON.
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("mode = %o, want 600", fi.Mode().Perm())
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var back map[string]any
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if back["active"] != true || back["id"] != "rec-1234" {
		t.Errorf("json fields: %v", back)
	}
	// Переключение в неактивное состояние.
	if err := WriteRecording(path, RecordingIndicator{}); err != nil {
		t.Fatalf("WriteRecording inactive: %v", err)
	}
	got, err = ReadRecording(path)
	if err != nil || got.Active || got.Version != RecordingVersion {
		t.Fatalf("inactive read = %+v, err=%v", got, err)
	}
	// Битый файл — ошибка, не паника.
	if err := os.WriteFile(path, []byte("{bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadRecording(path); err == nil {
		t.Fatalf("broken json: want error")
	}
}

func TestRecordingPath(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CU_OVERLAY_STATE", filepath.Join(dir, "overlay.json"))
	t.Setenv("CU_OVERLAY_RECORDING", "")
	if got, want := RecordingPath(), filepath.Join(dir, "recording.json"); got != want {
		t.Fatalf("RecordingPath() = %q, want %q", got, want)
	}
	alt := filepath.Join(dir, "alt", "rec.json")
	t.Setenv("CU_OVERLAY_RECORDING", alt)
	if got := RecordingPath(); got != alt {
		t.Fatalf("RecordingPath() override = %q, want %q", got, alt)
	}
}
