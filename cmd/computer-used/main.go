// computer-used — computer-use для Linux: экран агента :99 и доступ к :0 через MCP.
package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"strconv"

	"github.com/kyomufs/computer-use/internal/app"
	"github.com/kyomufs/computer-use/internal/mcp"
	"github.com/kyomufs/computer-use/internal/record"
	"github.com/kyomufs/computer-use/internal/version"
)

func usage() {
	fmt.Fprintln(os.Stderr, `computer-used — computer-use для Linux

Usage:
  computer-used mcp                     запустить MCP-сервер (stdio)
  computer-used tools                   список инструментов + JSON Schema
  computer-used call <tool> <json>      вызвать инструмент из CLI (отладка, как у agent-desktop)
  computer-used version

Экраны: agent = :99 (Xvfb+openbox+AT-SPI), user = :0 (Hyprland: grim/hyprctl/ydotool).
Переменные: CU_USER_MODE=read|confirm|full (по умолчанию confirm), CU_AGENT_MODE (full),
CU_DISABLE=1 стоп-кран, CU_AUDIT_PATH, CU_AGENT_XDG_RUNTIME_DIR, CU_USER_XDG_RUNTIME_DIR.`)
}

func main() {
	if len(os.Args) >= 2 && os.Args[1] == "__record-watch" {
		if len(os.Args) < 5 {
			os.Exit(2)
		}
		pid, err := strconv.Atoi(os.Args[2])
		if err != nil {
			os.Exit(2)
		}
		record.WatchDaemon(pid, os.Args[3], os.Args[4])
		return
	}
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	switch os.Args[1] {
	case "version":
		fmt.Println("computer-used", version.Version)
	case "mcp":
		a, err := app.New()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		if err := mcp.Serve(a, os.Stdin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	case "tools":
		a, err := app.New()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		out := []map[string]any{}
		for _, t := range a.Tools() {
			out = append(out, map[string]any{"name": t.Name, "description": t.Description, "write": t.Write, "inputSchema": t.Schema})
		}
		mcp.Emit(out)
	case "call":
		if len(os.Args) < 4 {
			usage()
			os.Exit(2)
		}
		a, err := app.New()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		args := map[string]any{}
		if raw := os.Args[3]; raw != "" && raw != "-" {
			if err := json.Unmarshal([]byte(raw), &args); err != nil {
				fmt.Fprintf(os.Stderr, "bad json: %v\n", err)
				os.Exit(2)
			}
		}
		res, err := a.RunTool(os.Args[2], args)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		if res.Text != "" {
			fmt.Println(res.Text)
		}
		if len(res.Image) > 0 {
			ext := ".png"
			if res.MimeType == "image/jpeg" {
				ext = ".jpg"
			}
			path := fmt.Sprintf("%s/mcp-%d%s", os.TempDir(), os.Getpid(), ext)
			if err := os.WriteFile(path, res.Image, 0o600); err != nil {
				fmt.Fprintf(os.Stderr, "write image: %v\n", err)
				os.Exit(1)
			}
			fmt.Fprintf(os.Stderr, "[image %d bytes -> %s]\n", len(res.Image), path)
			_ = base64.StdEncoding
		}
	default:
		usage()
		os.Exit(2)
	}
}
