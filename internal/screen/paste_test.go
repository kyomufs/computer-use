package screen

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeStub(t *testing.T, dir, name, body string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestUserPaste(t *testing.T) {
	t.Run("copies text and sends ctrl+v without layout switch", func(t *testing.T) {
		dir := t.TempDir()
		writeStub(t, dir, "wl-copy", `while IFS= read -r line || [ -n "$line" ]; do printf '%s\n' "$line"; done > "$CAPTURE_DIR/clipboard"`+"\n")
		writeStub(t, dir, "ydotool", `printf '%s\n' "$*" > "$CAPTURE_DIR/ydotool"`+"\n")
		t.Setenv("PATH", dir+":/bin:/usr/bin")
		u := &User{env: []string{
			"PATH=" + dir + ":/bin:/usr/bin",
			"CAPTURE_DIR=" + dir,
		}}
		const wantClipboard = "привет\nworld\n"
		if err := u.Paste(wantClipboard); err != nil {
			t.Fatal(err)
		}
		gotClipboard, err := os.ReadFile(filepath.Join(dir, "clipboard"))
		if err != nil {
			t.Fatal(err)
		}
		if string(gotClipboard) != wantClipboard {
			t.Fatalf("clipboard = %q", gotClipboard)
		}
		gotArgs, err := os.ReadFile(filepath.Join(dir, "ydotool"))
		if err != nil {
			t.Fatal(err)
		}
		if strings.TrimSpace(string(gotArgs)) != "key 29:1 47:1 47:0 29:0" {
			t.Fatalf("ydotool args = %q", gotArgs)
		}
	})

	t.Run("empty text is a no-op", func(t *testing.T) {
		dir := t.TempDir()
		u := &User{env: []string{"PATH=" + dir + ":/bin:/usr/bin"}}
		if err := u.Paste(""); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("wl-copy error is reported", func(t *testing.T) {
		dir := t.TempDir()
		writeStub(t, dir, "wl-copy", "exit 1\n")
		writeStub(t, dir, "ydotool", "exit 0\n")
		t.Setenv("PATH", dir+":/bin:/usr/bin")
		u := &User{env: []string{"PATH=" + dir + ":/bin:/usr/bin"}}
		err := u.Paste("x")
		if err == nil || !strings.Contains(err.Error(), "wl-copy") {
			t.Fatalf("err = %v, want wl-copy error", err)
		}
	})
}
