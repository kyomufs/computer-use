#!/usr/bin/env bash
# E2E экрана агента :99 (без OCR: проверяет PNG-снимки и метаданные для vision/modlens).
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
cleanup() {
  if [ -n "$XPID" ]; then
    kill -TERM -- "-$XPID" 2>/dev/null || true
    sleep 0.2
    kill -KILL -- "-$XPID" 2>/dev/null || true
  fi
  rm -rf "$TMP"
}
trap cleanup EXIT

call() { "$BIN" call "$@"; }

fail() { echo "FAIL: $*" >&2; exit 1; }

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
XPID="$(sed -n 's/^launch: pid \([0-9][0-9]*\)$/\1/p' "$TMP/launch.txt" | head -n1)"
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
call window_screenshot "{\"screen\":\"agent\",\"window_id\":\"$WIN_ID\"}" >"$TMP/win.json"
check_meta "$TMP/win.json" window "$WIN_W" "$WIN_H" "$MON_NAME" "$WIN_ID"
read -r RX RY RW RH < <(python3 - "$TMP/win.json" <<'PY'
import json, sys
r = json.load(open(sys.argv[1]))["source_rect_logical"]
print(r["x"], r["y"], r["w"], r["h"])
PY
)
[ "$RW" = "$WIN_W" ] && [ "$RH" = "$WIN_H" ] || fail "source_rect_logical окна не совпадает с windows"

# --- screenshot(region): PNG = размер области ---
call screenshot "{\"screen\":\"agent\",\"region\":{\"x\":$RX,\"y\":$RY,\"w\":$RW,\"h\":$RH}}" >"$TMP/region.json"
check_meta "$TMP/region.json" region "$RW" "$RH" "$MON_NAME"
python3 - "$TMP/region.json" "$RX" "$RY" "$RW" "$RH" <<'PY'
import json, sys
d = json.load(open(sys.argv[1]))
want = {"x": int(sys.argv[2]), "y": int(sys.argv[3]), "w": int(sys.argv[4]), "h": int(sys.argv[5])}
assert d["source_rect_logical"] == want, (d["source_rect_logical"], want)
print("OK source_rect_logical region:", want)
PY

# --- screenshot(display+region): выбранный выход ---
call screenshot "{\"screen\":\"agent\",\"display\":0,\"region\":{\"x\":0,\"y\":0,\"w\":200,\"h\":100}}" >"$TMP/region-disp.json"
check_meta "$TMP/region-disp.json" region 200 100 "$MON_NAME"
python3 - "$TMP/region-disp.json" <<'PY'
import json, sys
d = json.load(open(sys.argv[1]))
assert d["display_id"] == 0, d
print("OK display+region: display_id=0")
PY

# --- screenshot полного экрана ---
call screenshot '{"screen":"agent"}' >"$TMP/full.json"
check_meta "$TMP/full.json" screen "$MON_W" "$MON_H" "$MON_NAME"

# --- ошибки валидации/границ ---
expect_error INVALID_ARGUMENT call screenshot "{\"screen\":\"agent\",\"window_id\":\"$WIN_ID\",\"region\":{\"x\":0,\"y\":0,\"w\":10,\"h\":10}}"
expect_error REGION_OUT_OF_BOUNDS call screenshot '{"screen":"agent","region":{"x":3000,"y":0,"w":100,"h":100}}'
expect_error WINDOW_NOT_FOUND call window_screenshot '{"screen":"agent","window_id":"0xdead"}'
expect_error INVALID_ARGUMENT call window_screenshot '{"screen":"agent"}'

echo "OK: e2e :99 (S2: window/region/display + метаданные) пройден"
