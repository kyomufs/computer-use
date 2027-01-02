#!/usr/bin/env bash
# E2E экрана агента :99 (без OCR: проверяет PNG-снимки и метаданные для vision-инструментов).
# Запуск: ./scripts/e2e-99.sh (по умолчанию собирает bin/computer-used).
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
BIN="${CU_E2E_BIN:-$ROOT/bin/computer-used}"
if [ "${CU_E2E_NO_BUILD:-0}" != "1" ]; then
  (cd "$ROOT" && go build -o "$BIN" ./cmd/computer-used)
fi
[ -x "$BIN" ] || { echo "FAIL: нет $BIN"; exit 1; }

TMP="$(mktemp -d)"
XPID=""
EXTRA_PIDS=()
cleanup() {
  for pid in "$XPID" "${EXTRA_PIDS[@]}"; do
    if [ -n "$pid" ]; then
      kill -TERM -- "-$pid" 2>/dev/null || true
      sleep 0.2
      kill -KILL -- "-$pid" 2>/dev/null || true
    fi
  done
  rm -rf "$TMP"
}
trap cleanup EXIT

call() { "$BIN" call "$@"; }

fail() { echo "FAIL: $*" >&2; exit 1; }

launch_pid() {
  python3 - "$1" <<'PY'
import json, sys
d = json.load(open(sys.argv[1]))
assert isinstance(d, dict), d
pid = d.get("pid")
assert isinstance(pid, int) and pid > 0, d
assert isinstance(d.get("log"), str) and d["log"], d
print(pid)
PY
}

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

check_meta() {
  local file="$1" kind="$2" want_w="$3" want_h="$4" monitor="${5:-screen0}" window_id="${6:-}"
  python3 - "$file" "$kind" "$want_w" "$want_h" "$monitor" "$window_id" <<'PY'
import json, os, struct, sys

file, kind, want_w, want_h, monitor, window_id = sys.argv[1:7]
data = json.load(open(file))
want_w, want_h = int(want_w), int(want_h)
assert data.get("coordinate_space") == "logical", data
assert data.get("kind") == kind, data
assert data.get("image_px") == {"w": want_w, "h": want_h}, data
assert data.get("monitor") == monitor, data
assert data.get("scale") == 1 and data.get("transform") == 0, data
if window_id:
    assert data.get("window_id") == window_id, data
path = data.get("path")
assert path and os.path.isfile(path), f"PNG не создан: {path}"
with open(path, "rb") as f:
    head = f.read(24)
assert head[:8] == b"\x89PNG\r\n\x1a\n", f"не PNG: {path}"
w, h = struct.unpack(">II", head[16:24])
assert (w, h) == (want_w, want_h), f"PNG {w}x{h} != метаданные {want_w}x{want_h}: {path}"
print(f"OK {kind}: {path} {w}x{h} monitor={monitor}")
PY
}

# --- Запуск окна-зонда на :99 ---
call launch '{"screen":"agent","command":"xterm","args":["-class","CUE2E","-geometry","80x24+100+100"]}' >"$TMP/launch.txt"
XPID="$(launch_pid "$TMP/launch.txt")" || fail "не удалось получить pid xterm: $(cat "$TMP/launch.txt")"
[ -n "$XPID" ] || fail "не удалось получить pid xterm: $(cat "$TMP/launch.txt")"

WIN_ID=""
WIN_W=""
WIN_H=""
for _ in $(seq 1 60); do
  call windows '{"screen":"agent"}' >"$TMP/windows.json"
  LINE="$(python3 - "$TMP/windows.json" "$XPID" <<'PY'
import json, sys
wins = json.load(open(sys.argv[1]))
pid = int(sys.argv[2])
for w in wins:
    if w.get("pid") == pid or "CUE2E" in (w.get("app") or ""):
        print(w["id"], w["w"], w["h"])
        break
PY
)"
  if [ -n "$LINE" ]; then
    read -r WIN_ID WIN_W WIN_H <<<"$LINE"
    break
  fi
  sleep 0.1
done
[ -n "$WIN_ID" ] || fail "окно xterm CUE2E не появилось на :99"
echo "OK окно: $WIN_ID ${WIN_W}x${WIN_H}"

# --- displays ---
call displays '{"screen":"agent"}' >"$TMP/displays.json"
read -r MON_W MON_H MON_NAME < <(python3 - "$TMP/displays.json" <<'PY'
import json, sys
displays = json.load(open(sys.argv[1]))
d = next(d for d in displays if d["id"] == 0)
print(d["rect"]["w"], d["rect"]["h"], d["name"])
PY
)

# --- window_screenshot: PNG = геометрия окна ---
call window_screenshot "{\"screen\":\"agent\",\"window_id\":\"$WIN_ID\",\"format\":\"png\",\"max_width\":0}" >"$TMP/win.json"
check_meta "$TMP/win.json" window "$WIN_W" "$WIN_H" "$MON_NAME" "$WIN_ID"
read -r RX RY RW RH < <(python3 - "$TMP/win.json" <<'PY'
import json, sys
r = json.load(open(sys.argv[1]))["source_rect_logical"]
print(r["x"], r["y"], r["w"], r["h"])
PY
)
[ "$RW" = "$WIN_W" ] && [ "$RH" = "$WIN_H" ] || fail "source_rect_logical окна не совпадает с windows"

# --- screenshot(region): PNG = размер области ---
call screenshot "{\"screen\":\"agent\",\"region\":{\"x\":$RX,\"y\":$RY,\"w\":$RW,\"h\":$RH},\"format\":\"png\",\"max_width\":0}" >"$TMP/region.json"
check_meta "$TMP/region.json" region "$RW" "$RH" "$MON_NAME"
python3 - "$TMP/region.json" "$RX" "$RY" "$RW" "$RH" <<'PY'
import json, sys
d = json.load(open(sys.argv[1]))
want = {"x": int(sys.argv[2]), "y": int(sys.argv[3]), "w": int(sys.argv[4]), "h": int(sys.argv[5])}
assert d["source_rect_logical"] == want, (d["source_rect_logical"], want)
print("OK source_rect_logical region:", want)
PY

# --- screenshot(display+region): выбранный выход ---
call screenshot "{\"screen\":\"agent\",\"display\":0,\"region\":{\"x\":0,\"y\":0,\"w\":200,\"h\":100},\"format\":\"png\",\"max_width\":0}" >"$TMP/region-disp.json"
check_meta "$TMP/region-disp.json" region 200 100 "$MON_NAME"
python3 - "$TMP/region-disp.json" <<'PY'
import json, sys
d = json.load(open(sys.argv[1]))
assert d["display_id"] == 0, d
print("OK display+region: display_id=0")
PY

# --- screenshot полного экрана ---
call screenshot '{"screen":"agent","format":"png","max_width":0}' >"$TMP/full.json"
check_meta "$TMP/full.json" screen "$MON_W" "$MON_H" "$MON_NAME"

# --- ошибки валидации/границ ---
expect_error INVALID_ARGUMENT call screenshot "{\"screen\":\"agent\",\"window_id\":\"$WIN_ID\",\"region\":{\"x\":0,\"y\":0,\"w\":10,\"h\":10}}"
expect_error REGION_OUT_OF_BOUNDS call screenshot '{"screen":"agent","region":{"x":3000,"y":0,"w":100,"h":100}}'
expect_error WINDOW_NOT_FOUND call window_screenshot '{"screen":"agent","window_id":"0xdead"}'
expect_error INVALID_ARGUMENT call window_screenshot '{"screen":"agent"}'


# --- S3: фокус и window-relative ввод ---
wait_window_for_pid() {
  local pid="$1" file="$2" line
  for _ in $(seq 1 60); do
    call windows '{"screen":"agent"}' >"$file"
    line="$(python3 - "$file" "$pid" <<'PY'
import json, sys
wins = json.load(open(sys.argv[1]))
pid = int(sys.argv[2])
for w in wins:
    if w.get("pid") == pid and w.get("visible") and not w.get("minimized"):
        print(w["id"], w["x"], w["y"], w["w"], w["h"])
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

assert_focused() {
  local file="$1" want="$2"
  python3 - "$file" "$want" <<'PY'
import json, sys
wins = json.load(open(sys.argv[1]))
want = sys.argv[2]
active = [w for w in wins if w.get("focused") is True]
assert len(active) == 1 and active[0]["id"] == want, [(w.get("id"), w.get("app"), w.get("title"), w.get("pid"), w.get("focused")) for w in wins]
PY
}

check_focus_result() {
  python3 - "$1" "$2" <<'PY'
import json, sys
d = json.load(open(sys.argv[1]))
assert d.get("ok") is True and d["window"]["id"] == sys.argv[2], d
PY
}

# Окно 1: bash для ввода команд, class CueProbe, title CueProbe Title.
call launch '{"screen":"agent","command":"xterm","args":["-class","CueProbe","-T","CueProbe Title","-geometry","40x8+10+10","-e","bash","--noprofile","--norc"]}' >"$TMP/probe1.txt"
WPID1="$(launch_pid "$TMP/probe1.txt")" || fail "не удалось запустить xterm-зонд 1: $(cat "$TMP/probe1.txt")"
[ -n "$WPID1" ] || fail "не удалось запустить xterm-зонд 1: $(cat "$TMP/probe1.txt")"
EXTRA_PIDS+=("$WPID1")
LINE="$(wait_window_for_pid "$WPID1" "$TMP/probe1-wins.json")" || fail "окно-зонд 1 не появилось"
read -r WID1 WX1 WY1 WW1 WH1 <<<"$LINE"
echo "OK окно-зонд 1: $WID1 ${WW1}x${WH1}+${WX1}+${WY1}"

# Окно 2: class CueOther, title CueOther Title.
call launch '{"screen":"agent","command":"xterm","args":["-class","CueOther","-T","CueOther Title","-geometry","40x8+500+100","-e","sleep","60"]}' >"$TMP/probe2.txt"
WPID2="$(launch_pid "$TMP/probe2.txt")" || fail "не удалось запустить xterm-зонд 2: $(cat "$TMP/probe2.txt")"
[ -n "$WPID2" ] || fail "не удалось запустить xterm-зонд 2: $(cat "$TMP/probe2.txt")"
EXTRA_PIDS+=("$WPID2")
LINE="$(wait_window_for_pid "$WPID2" "$TMP/probe2-wins.json")" || fail "окно-зонд 2 не появилось"
read -r WID2 WX2 WY2 WW2 WH2 <<<"$LINE"
echo "OK окно-зонд 2: $WID2 ${WW2}x${WH2}+${WX2}+${WY2}"

# focus_window по title (без учёта регистра).
call focus_window '{"screen":"agent","title":"cueprobe title"}' >"$TMP/focus-title.json"
check_focus_result "$TMP/focus-title.json" "$WID1"
call windows '{"screen":"agent"}' >"$TMP/wins-focus1.json"
assert_focused "$TMP/wins-focus1.json" "$WID1"
echo "OK focus_window по title → $WID1"

# focus_window по app (подстрока класса xterm.CueOther).
call focus_window '{"screen":"agent","app":"CueOther"}' >"$TMP/focus-app.json"
check_focus_result "$TMP/focus-app.json" "$WID2"
call windows '{"screen":"agent"}' >"$TMP/wins-focus2.json"
assert_focused "$TMP/wins-focus2.json" "$WID2"
echo "OK focus_window по app → $WID2"

# Legacy focus по id (для обратной совместимости).
call focus "{\"screen\":\"agent\",\"id\":\"$WID1\"}" >"$TMP/focus-legacy.json"
python3 - "$TMP/focus-legacy.json" "$WID1" <<'PY'
import json, sys
d = json.load(open(sys.argv[1]))
assert d.get("ok") is True and d["window"]["id"] == sys.argv[2], d
PY
call windows '{"screen":"agent"}' >"$TMP/wins-focus3.json"
assert_focused "$TMP/wins-focus3.json" "$WID1"
echo "OK focus по id → $WID1"

# type(window_id) после смены фокуса на окно 2: должен сам сфокусировать окно 1 и напечатать команду.
call focus_window '{"screen":"agent","app":"CueOther"}' >/dev/null
call windows '{"screen":"agent"}' >"$TMP/wins-focus4.json"
assert_focused "$TMP/wins-focus4.json" "$WID2"
TYPE_ARGS="$(printf '{"screen":"agent","window_id":"%s","text":"printf ok > %s/win-ok"}' "$WID1" "$TMP")"
call type "$TYPE_ARGS" >/dev/null
call windows '{"screen":"agent"}' >"$TMP/wins-focus5.json"
assert_focused "$TMP/wins-focus5.json" "$WID1"
echo "OK type(window_id) сам сфокусировал окно $WID1"

# key(window_id) после повторного ухода фокуса на окно 2: Return должен выполнить команду в окне 1.
call focus_window '{"screen":"agent","app":"CueOther"}' >/dev/null
call windows '{"screen":"agent"}' >"$TMP/wins-focus6.json"
assert_focused "$TMP/wins-focus6.json" "$WID2"
KEY_ARGS="$(printf '{"screen":"agent","window_id":"%s","combo":"Return"}' "$WID1")"
call key "$KEY_ARGS" >/dev/null
for _ in $(seq 1 50); do
  [ -f "$TMP/win-ok" ] && break
  sleep 0.1
done
[ -f "$TMP/win-ok" ] || fail "команда, введённая через window-relative type/key, не выполнилась"
[ "$(cat "$TMP/win-ok")" = "ok" ] || fail "неожиданное содержимое win-ok: $(cat "$TMP/win-ok")"
echo "OK key(window_id) сфокусировал окно $WID1 и выполнил команду"

# window-relative click: курсор должен оказаться в (win.x+x, win.y+y).
call click "{\"screen\":\"agent\",\"window_id\":\"$WID1\",\"x\":20,\"y\":30}" >/dev/null
POINTER="$(DISPLAY=:99 xdotool getmouselocation --shell)"
PX="$(printf '%s\n' "$POINTER" | sed -n 's/^X=//p')"
PYC="$(printf '%s\n' "$POINTER" | sed -n 's/^Y=//p')"
[ "$PX" -eq "$((WX1 + 20))" ] && [ "$PYC" -eq "$((WY1 + 30))" ] || fail "click window-relative: курсор ($PX,$PYC), ожидалось ($((WX1 + 20)),$((WY1 + 30)))"
echo "OK click window-relative → ($PX,$PYC)"

# window-relative drag: курсор должен закончить в (win.x+x2, win.y+y2).
call drag "{\"screen\":\"agent\",\"window_id\":\"$WID1\",\"x1\":20,\"y1\":30,\"x2\":60,\"y2\":40}" >/dev/null
POINTER="$(DISPLAY=:99 xdotool getmouselocation --shell)"
PX="$(printf '%s\n' "$POINTER" | sed -n 's/^X=//p')"
PYC="$(printf '%s\n' "$POINTER" | sed -n 's/^Y=//p')"
[ "$PX" -eq "$((WX1 + 60))" ] && [ "$PYC" -eq "$((WY1 + 40))" ] || fail "drag window-relative: курсор ($PX,$PYC), ожидалось ($((WX1 + 60)),$((WY1 + 40)))"
echo "OK drag window-relative → ($PX,$PYC)"

# Ошибки селектора и границ.
expect_error INVALID_ARGUMENT call focus_window '{"screen":"agent"}'
expect_error INVALID_ARGUMENT call focus_window "{\"screen\":\"agent\",\"title\":\"CueProbe Title\",\"app\":\"CueOther\"}"
expect_error AMBIGUOUS_WINDOW call focus_window '{"screen":"agent","app":"xterm"}'
expect_error WINDOW_NOT_FOUND call focus_window '{"screen":"agent","title":"No Such Title"}'
expect_error OUT_OF_BOUNDS call click "{\"screen\":\"agent\",\"window_id\":\"$WID1\",\"x\":10000,\"y\":10}"
expect_error OUT_OF_BOUNDS call drag "{\"screen\":\"agent\",\"window_id\":\"$WID1\",\"x1\":9999,\"y1\":10,\"x2\":10,\"y2\":10}"
echo "OK: e2e :99 (S3: фокус и window-relative ввод) пройден"

# Batch с read-only wait_for/assert: фокус, клик, type, ожидание окна, key, пауза.
BATCH_ARGS="$(python3 - "$WID1" "$WID2" "$TMP" <<'PY'
import json, sys
wid1, wid2, tmp = sys.argv[1:4]
def st(tool, args):
    return {"tool": tool, "args": args}
actions = [
    st("focus_window", {"window_id": wid2}),
    st("assert", {"active_window": wid2}),
    st("focus_window", {"window_id": wid1}),
    st("click", {"window_id": wid1, "x": 20, "y": 30}),
    st("type", {"window_id": wid1, "text": f"printf ok > {tmp}/b"}),
    st("wait_for", {"title": "CueProbe Title", "timeout_ms": 2000, "poll_ms": 50}),
    st("key", {"window_id": wid1, "combo": "Return"}),
    st("wait_for", {"ms": 20}),
    st("assert", {"active_window": wid1}),
]
print(json.dumps({"screen": "agent", "confirm": True, "actions": actions}))
PY
)"
call batch "$BATCH_ARGS" >"$TMP/batch.json"
python3 - "$TMP/batch.json" <<'PY'
import json, sys
d = json.load(open(sys.argv[1]))
assert d.get("ok") is True, d
assert d.get("executed") == 9, d
results = d.get("results") or []
assert len(results) == 9 and all(r.get("ok") for r in results), results
PY
for _ in $(seq 1 50); do
  [ -f "$TMP/b" ] && break
  sleep 0.1
done
[ -f "$TMP/b" ] || fail "batch-команда не выполнилась"
[ "$(cat "$TMP/b")" = "ok" ] || fail "неожиданное содержимое batch-маркера: $(cat "$TMP/b")"
echo "OK batch: wait_for/assert/wait_for ms сценарий выполнен"

# assert-ошибка должна остановить batch до key (команда не выполнится).
BATCH_FAIL_ARGS="$(python3 - "$WID1" "$TMP" <<'PY'
import json, sys
wid1, tmp = sys.argv[1:3]
def st(tool, args):
    return {"tool": tool, "args": args}
actions = [
    st("focus_window", {"window_id": wid1}),
    st("type", {"window_id": wid1, "text": f"printf bad > {tmp}/f"}),
    st("assert", {"active_window": "0xdead"}),
    st("key", {"window_id": wid1, "combo": "Return"}),
]
print(json.dumps({"screen": "agent", "confirm": True, "actions": actions}))
PY
)"
expect_error ASSERT_FAILED call batch "$BATCH_FAIL_ARGS"
sleep 0.2
[ ! -f "$TMP/f" ] || fail "batch выполнил key после ASSERT_FAILED"
echo "OK batch: assert остановил сценарий до key"

echo "OK: e2e :99 (S2: window/region/display + метаданные) пройден"
