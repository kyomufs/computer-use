// Package screen — бэкенды двух экранов: :0 (реальный, Hyprland) и :99 (агентский Xvfb).
package screen

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// ErrUnsupported — операция не поддерживается этим экраном.
var ErrUnsupported = errors.New("UNSUPPORTED")

// Window — окно на экране.
type Window struct {
	ID        string `json:"id"`
	App       string `json:"app,omitempty"`
	Title     string `json:"title"`
	Workspace string `json:"workspace,omitempty"`
	X         int    `json:"x"`
	Y         int    `json:"y"`
	W         int    `json:"w"`
	H         int    `json:"h"`
	Focused   bool   `json:"focused,omitempty"`
}

// run выполняет команду с окружением и таймаутом, возвращает stdout.
func run(env []string, timeout time.Duration, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = env
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err := cmd.Run()
	if err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg != "" {
			return out.Bytes(), fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, msg)
		}
		return out.Bytes(), fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}
	return out.Bytes(), nil
}

// setEnv возвращает окружение с заменёнными ключами.
func setEnv(base []string, kv ...string) []string {
	out := make([]string, 0, len(base)+len(kv))
	seen := map[string]bool{}
	for _, k := range kv {
		i := strings.IndexByte(k, '=')
		if i > 0 {
			seen[k[:i]] = true
		}
	}
	for _, e := range base {
		i := strings.IndexByte(e, '=')
		if i > 0 && seen[e[:i]] {
			continue
		}
		out = append(out, e)
	}
	return append(out, kv...)
}

// unsetEnv убирает ключи из окружения: унаследованный AT_SPI_BUS_ADDRESS
// сессионной шины не должен просочиться на :99.
func unsetEnv(base []string, keys ...string) []string {
	out := make([]string, 0, len(base))
	for _, e := range base {
		i := strings.IndexByte(e, '=')
		if i <= 0 {
			continue
		}
		skip := false
		for _, k := range keys {
			if e[:i] == k {
				skip = true
				break
			}
		}
		if !skip {
			out = append(out, e)
		}
	}
	return out
}

func envOr(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func cacheDir() string {
	if d := os.Getenv("CU_CACHE_DIR"); d != "" {
		_ = os.MkdirAll(d, 0o700)
		return d
	}
	base, err := os.UserCacheDir()
	if err != nil || base == "" {
		base = "/tmp"
	}
	d := base + "/computer-use"
	_ = os.MkdirAll(d, 0o700)
	return d
}

func shotPath(screen string) string {
	return fmt.Sprintf("%s/%s-%d.png", cacheDir(), screen, time.Now().UnixNano())
}
