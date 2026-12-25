#!/usr/bin/env bash
# E2E OCR (Tesseract): окно и регион на :99 и :0, bbox_logical, lang, ошибки.
# Осторожно: на время теста открывает по одному xterm-зонду на :99 и :0, затем
# закрывает их. Записи на user идут с confirm:true.
# Запуск: ./scripts/e2e-ocr.sh (по умолчанию собирает bin/computer-used).
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
BIN="${CU_E2E_BIN:-$ROOT/bin/computer-used}"
if [ "${CU_E2E_NO_BUILD:-0}" != "1" ]; then
  (cd "$ROOT" && go build -o "$BIN" ./cmd/computer-used)
fi
[ -x "$BIN" ] || { echo "FAIL: нет $BIN"; exit 1; }

fail() { echo "FAIL: $*" >&2; exit 1; }
call() { "$BIN" call "$@"; }

if ! command -v tesseract >/dev/null 2>&1; then
  fail "tesseract не найден в PATH (нужен пакет tesseract с языками eng+rus: nixos-config modules/apps/ai/computer-use.nix)"
fi
if ! tesseract --list-langs 2>/dev/null | grep -qx 'eng'; then
  fail "у tesseract нет языковых данных eng (tesseractLanguages eng+rus в nixos-config)"
fi
if ! tesseract --list-langs 2>/dev/null | grep -qx 'rus'; then
  echo "WARN: у tesseract нет русских данных (rus); проверка пойдёт на eng+rus, но кириллица может не распознаться" >&2
fi

UID_RT="/run/user/$(id -u)"
BUS="unix:path=$UID_RT/bus"
export XDG_RUNTIME_DIR="$UID_RT"
export DBUS_SESSION_BUS_ADDRESS="$BUS"
[ -S "$UID_RT/bus" ] || fail "нет пользовательской DBus-шины $UID_RT/bus"
SIG="$(ls "$UID_RT/hypr" 2>/dev/null | head -n1 || true)"
[ -n "$SIG" ] || fail "Hyprland пользователя не запущен ($UID_RT/hypr пуст)"
export HYPRLAND_INSTANCE_SIGNATURE="$SIG"
WAYLAND_DISPLAY_USER="wayland-1"

TMP="$(mktemp -d)"
export CU_OVERLAY_STATE="$TMP/overlay.json"
AGENT_PID=""
USER_UNIT=""
USER_PID=""

cleanup() {
  local rc=$?
  trap - EXIT INT TERM
  if [ -n "$AGENT_PID" ]; then
    kill -TERM -- "-$AGENT_PID" 2>/dev/null || true
    sleep 0.2
    kill -KILL -- "-$AGENT_PID" 2>/dev/null || true
  fi
  if [ -n "$USER_UNIT" ]; then
    systemctl --user stop "$USER_UNIT" >/dev/null 2>&1 || true
  fi
  if [ -n "$USER_PID" ]; then
    kill "$USER_PID" >/dev/null 2>&1 || true
  fi
  rm -rf "$TMP"
  exit "$rc"
}
trap cleanup EXIT INT TERM

expect_error() {
  local pattern="$1"; shift
  local out rc
  set +e
  out="$("$@" 2>&1)"
  rc=$?
  set -e
  if [ "$rc" -eq 0 ]; then fail "ожидалась ошибка $pattern, получен успех: $out"; fi
  case "$out" in
    *"$pattern"*) ;;
    *) fail "ожидалась ошибка $pattern, получено: $out" ;;
  esac
  echo "OK ошибка: $pattern"
}

wait_window_pid() {
  local screen="$1" pid="$2" file="$3" line
  for _ in $(seq 1 80); do
    call windows "{\"screen\":\"$screen\"}" >"$file"
    line="$(python3 - "$file" "$pid" <<'PY'
import json, sys
wins = json.load(open(sys.argv[1]))
pid = int(sys.argv[2])
for w in wins:
    if w.get("pid") == pid and w.get("visible") and not w.get("minimized"):
        print(w["id"])
        break
PY
)"
    if [ -n "$line" ]; then
      printf '%s\n' "$line"
      return 0
    fi
    sleep 0.1
  done
  return 1
}

# ocr_with_retry <out> <token> <args for computer-used call ocr...>
# Окно/текст может перерисоваться не мгновенно; пробуем несколько раз, пока
# в text не появится ожидаемый токен (таймаут ~4 с).
ocr_with_retry() {
  local out="$1" token="$2"; shift 2
  for _ in 1 2 3 4 5 6; do
    if call ocr "$@" >"$out" 2>"$out.err"; then
      if python3 - "$out" "$token" <<'PYTOK'
import json, sys
d = json.load(open(sys.argv[1]))
text = (d.get("text") or "").lower()
raise SystemExit(0 if sys.argv[2].lower() in text else 1)
PYTOK
      then
        return 0
      fi
    fi
    sleep 0.6
  done
  echo "--- последний OCR ($out) ---" >&2
  head -c 1200 "$out" >&2 2>/dev/null || true
  echo >&2
  cat "$out.err" >&2 2>/dev/null || true
  return 1
}

# check_ocr <json> <screen> <kind> <expected token> <source x> <source y> <source w> <source h> <lang>
check_ocr() {
  python3 - "$@" <<'PY'
import json, os, sys
path, screen, kind, token, sx, sy, sw, sh, lang = sys.argv[1:10]
sx, sy, sw, sh = int(sx), int(sy), int(sw), int(sh)
d = json.load(open(path))
assert d.get("screen") == screen, d
assert d.get("engine") == "tesseract", d
assert d.get("kind") == kind, d
assert d.get("coordinate_space") == "logical", d
assert d.get("lang") == lang, (d.get("lang"), lang)
assert d.get("source_rect_logical") == {"x": sx, "y": sy, "w": sw, "h": sh}, (d.get("source_rect_logical"), [sx, sy, sw, sh])
assert isinstance(d.get("image_px"), dict) and d["image_px"].get("w", 0) > 0 and d["image_px"].get("h", 0) > 0, d
png = d.get("path", "")
assert png and os.path.isfile(png) and os.path.getsize(png) > 0, d
with open(png, "rb") as f:
    assert f.read(8) == b"\x89PNG\r\n\x1a\n", png
text = d.get("text") or ""
assert token.lower() in text.lower(), (token, text)
words = 0
if d.get("blocks"):
  for b in d.get("blocks", []):
    bb = b["bbox_logical"]
    assert 0 <= bb["x"] and 0 <= bb["y"] and bb["w"] > 0 and bb["h"] > 0, bb
    assert bb["x"] + bb["w"] <= sx + sw and bb["y"] + bb["h"] <= sy + sh, (bb, sx, sy, sw, sh)
    assert 0.0 <= b["confidence"] <= 100.0, b
    for ln in b.get("lines", []):
        lb = ln["bbox_logical"]
        assert 0 <= lb["x"] and 0 <= lb["y"] and lb["w"] > 0 and lb["h"] > 0, lb
        assert lb["x"] + lb["w"] <= sx + sw and lb["y"] + lb["h"] <= sy + sh, (lb, sx, sy, sw, sh)
        for w in ln.get("words", []):
            wb = w["bbox_logical"]
            assert w.get("text"), w
            assert isinstance(w.get("confidence"), (int, float)) and 0.0 <= w["confidence"] <= 100.0, w
            assert 0 <= wb["x"] and 0 <= wb["y"] and wb["w"] > 0 and wb["h"] > 0, wb
            assert wb["x"] + wb["w"] <= sx + sw and wb["y"] + wb["h"] <= sy + sh, (wb, sx, sy, sw, sh)
            words += 1
else:
  for ln in d.get("lines", []):
    lb = ln["bbox_logical"]
    assert 0 <= lb["x"] and 0 <= lb["y"] and lb["w"] > 0 and lb["h"] > 0, lb
    assert lb["x"] + lb["w"] <= sx + sw and lb["y"] + lb["h"] <= sy + sh, (lb, sx, sy, sw, sh)
    assert isinstance(ln.get("confidence"), (int, float)) and 0.0 <= ln["confidence"] <= 100.0, ln
    assert ln.get("text"), ln
    words += 1
assert words > 0, ("нет слов OCR", text)
print(f"OK ocr {screen}/{kind}: слов={words}, lang={lang}, source=({sx},{sy},{sw},{sh}), token={token!r}")
PY
}

# --- :99 (agent): xterm-зонд с текстом ---
AGENT_ARGS="$(python3 - <<'PY'
import json
print(json.dumps({
    "screen": "agent",
    "command": "xterm",
    "args": ["-class", "CueOcrA", "-T", "CueOcrA Title", "-fa", "monospace", "-fs", "16",
             "-geometry", "76x10+120+120", "-e", "sh", "-c",
             "printf '\\nHELLO OCR AGENT 99\\nПРИВЕТ МИР 42\\n\\n'; sleep 120"],
}, ensure_ascii=False))
PY
)"
call launch "$AGENT_ARGS" >"$TMP/agent-launch.json" || fail "launch xterm на :99 не сработал: $(cat "$TMP/agent-launch.json" 2>/dev/null)"
AGENT_PID="$(python3 - "$TMP/agent-launch.json" <<'PY'
import json, sys
d = json.load(open(sys.argv[1]))
assert isinstance(d.get("pid"), int) and d["pid"] > 0, d
print(d["pid"])
PY
)" || fail "не удалось получить pid xterm на :99"
WA="$(wait_window_pid agent "$AGENT_PID" "$TMP/agent-wins.json")" || fail "окно xterm на :99 (pid $AGENT_PID) не появилось"
sleep 1.2

ocr_with_retry "$TMP/ocr-agent-win.json" HELLO "{\"screen\":\"agent\",\"window_id\":\"$WA\"}" || fail "ocr agent window не распознал HELLO"
python3 - "$TMP/agent-wins.json" "$WA" "$TMP/ocr-agent-rect" <<'PY'
import json, sys
for w in json.load(open(sys.argv[1])):
    if w["id"] == sys.argv[2]:
        r = w["rect"]
        open(sys.argv[3], "w").write(f'{r["x"]} {r["y"]} {r["w"]} {r["h"]}\n')
        break
else:
    raise SystemExit("окно не найдено")
PY
read -r AW_X AW_Y AW_W AW_H < "$TMP/ocr-agent-rect"
check_ocr "$TMP/ocr-agent-win.json" agent window HELLO "$AW_X" "$AW_Y" "$AW_W" "$AW_H" "rus+eng"

ocr_with_retry "$TMP/ocr-agent-region.json" HELLO '{"screen":"agent","region":{"x":100,"y":100,"w":700,"h":400},"lang":"eng"}' || fail "ocr agent region не распознал HELLO"
check_ocr "$TMP/ocr-agent-region.json" agent region HELLO 100 100 700 400 "eng"

expect_error INVALID_ARGUMENT "$BIN" call ocr "{\"screen\":\"agent\",\"window_id\":\"$WA\",\"region\":{\"x\":0,\"y\":0,\"w\":100,\"h\":100}}"
expect_error INVALID_ARGUMENT "$BIN" call ocr '{"screen":"agent","lang":"eng;rm -rf"}'
expect_error WINDOW_NOT_FOUND "$BIN" call ocr '{"screen":"agent","window_id":"0xdead"}'

# --- :0 (user): xterm-зонд на реальном рабочем столе ---
USER_ARGS="$(python3 - <<'PY'
import json
print(json.dumps({
    "screen": "user",
    "command": "xterm",
    "args": ["-class", "CueOcrU", "-T", "CueOcrU Title", "-fa", "monospace", "-fs", "16",
             "-geometry", "76x10+120+120", "-e", "sh", "-c",
             "printf '\\nHELLO OCR USER 77\\nПРИВЕТ МИР 55\\n\\n'; sleep 120"],
    "confirm": True,
}, ensure_ascii=False))
PY
)"
call launch "$USER_ARGS" >"$TMP/user-launch.json" || fail "launch xterm на :0 не сработал: $(cat "$TMP/user-launch.json" 2>/dev/null)"
read -r USER_PID USER_UNIT < <(python3 - "$TMP/user-launch.json" <<'PY'
import json, sys
d = json.load(open(sys.argv[1]))
assert isinstance(d.get("pid"), int) and d["pid"] > 0, d
unit = d.get("unit") or ""
assert unit.startswith("computer-use-launch-xterm-"), d
print(d["pid"], unit)
PY
) || fail "не удалось разобрать launch user"
WU="$(wait_window_pid user "$USER_PID" "$TMP/user-wins.json")" || fail "окно xterm на :0 (pid $USER_PID) не появилось"
sleep 1.8

ocr_with_retry "$TMP/ocr-user-win.json" USER "{\"screen\":\"user\",\"window_id\":\"$WU\"}" || fail "ocr user window не распознал USER"
python3 - "$TMP/user-wins.json" "$WU" "$TMP/ocr-user-rect" <<'PY'
import json, sys
for w in json.load(open(sys.argv[1])):
    if w["id"] == sys.argv[2]:
        r = w["rect"]
        open(sys.argv[3], "w").write(f'{r["x"]} {r["y"]} {r["w"]} {r["h"]}\n')
        break
else:
    raise SystemExit("окно не найдено")
PY
read -r UW_X UW_Y UW_W UW_H < "$TMP/ocr-user-rect"
check_ocr "$TMP/ocr-user-win.json" user window USER "$UW_X" "$UW_Y" "$UW_W" "$UW_H" "rus+eng"

# OCR — read-вызов на :0: он тоже продлевает плашку overlay (без actions).
python3 - "$TMP/overlay.json" "$TMP/user-wins.json" "$WU" <<'PYOV'
import json, sys, time
state = json.load(open(sys.argv[1]))
windows = json.load(open(sys.argv[2]))
wid = sys.argv[3]
win = next(w for w in windows if w["id"] == wid)
now = int(time.time() * 1000)
assert state["version"] == 1 and state["seq"] >= 1, state
assert state["active_until_ms"] >= now + 2000, state
assert state["monitor"] == win["monitor"], (state["monitor"], win["monitor"])
assert state["actions"] == [], state
print(f"OK overlay read activity после ocr user: monitor={state['monitor']}, actions пуст")
PYOV

ocr_with_retry "$TMP/ocr-user-region.json" USER '{"screen":"user","region":{"x":200,"y":40,"w":800,"h":500},"lang":"eng"}' || fail "ocr user region не распознал USER"
check_ocr "$TMP/ocr-user-region.json" user region USER 200 40 800 500 "eng"

# --- Уборка: закрыть xterm-зонды ---
if [ -n "$USER_UNIT" ]; then
  systemctl --user stop "$USER_UNIT" >/dev/null 2>&1 || true
fi
if [ -n "$AGENT_PID" ]; then
  kill -TERM -- "-$AGENT_PID" 2>/dev/null || true
fi
for _ in $(seq 1 50); do
  call windows '{"screen":"agent"}' >"$TMP/agent-after.json"
  call windows '{"screen":"user"}' >"$TMP/user-after.json"
  GONE="$(python3 - "$TMP/agent-after.json" "$TMP/user-after.json" "$AGENT_PID" "$USER_PID" <<'PY'
import json, sys
agent_wins = json.load(open(sys.argv[1]))
user_wins = json.load(open(sys.argv[2]))
ap, up = int(sys.argv[3]), int(sys.argv[4])
print("yes" if not any(w.get("pid") == ap for w in agent_wins) and not any(w.get("pid") == up for w in user_wins) else "no")
PY
)"
  [ "$GONE" = "yes" ] && break
  sleep 0.1
done
[ "$GONE" = "yes" ] || fail "xterm-зонды OCR не закрылись"
echo "OK cleanup: зонды OCR закрыты"

echo "OK: e2e OCR (Tesseract на :99 и :0, окно/регион, bbox_logical, lang, ошибки, overlay activity) пройден"
