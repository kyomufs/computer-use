#!/usr/bin/env bash
# E2E записи экрана (v4): :99 xwd+ffmpeg, :0 wf-recorder, авто-стоп по duration,
# REC-плашка в overlay на :0, ffprobe H.264, ошибки. Запуск: ./scripts/e2e-record.sh
# Требуются установленные xwd, ffmpeg, wf-recorder, ffprobe, grim, timeout,
# hyprctl, tesseract и ImageMagick (convert/magick). На :0 запись идёт с confirm:true.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
BIN="${CU_E2E_BIN:-$ROOT/bin/computer-used}"
if [ "${CU_E2E_NO_BUILD:-0}" != "1" ]; then
  (cd "$ROOT" && go build -o "$BIN" ./cmd/computer-used)
fi
[ -x "$BIN" ] || { echo "FAIL: нет $BIN"; exit 1; }

fail() { echo "FAIL: $*" >&2; exit 1; }
call() { "$BIN" call "$@"; }

for cmd in xwd ffmpeg ffprobe wf-recorder grim timeout hyprctl tesseract; do
  command -v "$cmd" >/dev/null 2>&1 || fail "нет команды $cmd в PATH (nixos-config modules/apps/ai/computer-use.nix)"
done
if command -v magick >/dev/null 2>&1; then IMG="magick"
elif command -v convert >/dev/null 2>&1; then IMG="convert"
else fail "нет ImageMagick (magick/convert)"; fi

UID_RT="/run/user/$(id -u)"
export XDG_RUNTIME_DIR="$UID_RT"
export DBUS_SESSION_BUS_ADDRESS="unix:path=$UID_RT/bus"
[ -S "$UID_RT/bus" ] || fail "нет пользовательской DBus-шины $UID_RT/bus"
SIG="$(ls "$UID_RT/hypr" 2>/dev/null | head -n1 || true)"
[ -n "$SIG" ] || fail "Hyprland пользователя не запущен ($UID_RT/hypr пуст)"
export HYPRLAND_INSTANCE_SIGNATURE="$SIG"
export WAYLAND_DISPLAY="wayland-1"
export DISPLAY=":0"
# Индикатор REC должен попасть в живой overlay, поэтому state/recording пути —
# стандартные (/run/user/<uid>/computer-use/...), а не временные.
unset CU_OVERLAY_STATE CU_OVERLAY_RECORDING CU_OVERLAY_DISABLE

TMP="$(mktemp -d)"
export CU_RECORDINGS_DIR="$TMP/recordings"
REC_JSON="$UID_RT/computer-use/recording.json"

cleanup() {
  local rc=$?
  trap - EXIT INT TERM
  call record '{"action":"stop","screen":"agent"}' >/dev/null 2>&1 || true
  call record '{"action":"stop","screen":"user"}' >/dev/null 2>&1 || true
  rm -rf "$TMP"
  exit "$rc"
}
trap cleanup EXIT INT TERM

field() { # file key
  python3 - "$1" "$2" <<'PY'
import json, sys
data = json.load(open(sys.argv[1]))
print(data.get(sys.argv[2], ""))
PY
}

status_field() { # status.json recording_id key
  python3 - "$1" "$2" "$3" <<'PY'
import json, sys
data = json.load(open(sys.argv[1]))
rid, key = sys.argv[2], sys.argv[3]
for r in data.get("recordings", []):
    if r.get("recording_id") == rid:
        print(r.get(key, ""))
        raise SystemExit(0)
print("")
PY
}

check_mp4() { # path label
  local path="$1" label="$2" codec size dur
  [ -s "$path" ] || fail "$label: файл пуст или отсутствует: $path"
  codec="$(ffprobe -v error -select_streams v:0 -show_entries stream=codec_name -of default=nw=1:nk=1 "$path" | head -n1)"
  [ "$codec" = "h264" ] || fail "$label: кодек $codec, ожидался h264"
  size="$(stat -c%s "$path")"
  dur="$(ffprobe -v error -show_entries format=duration -of default=nw=1:nk=1 "$path" | head -n1)"
  echo "OK $label: h264, size=${size}B, duration=${dur}s"
}

wait_not_active() { # label timeout_steps
  local label="$1" steps="${2:-30}" i
  for i in $(seq 1 "$steps"); do
    call record '{"action":"status"}' >"$TMP/status.json"
    if ! python3 - "$TMP/status.json" <<'PY'
import json, sys
data = json.load(open(sys.argv[1]))
sys.exit(0 if any(r.get("status") == "recording" for r in data.get("recordings", [])) else 1)
PY
    then
      return 0
    fi
    sleep 0.25
  done
  fail "$label: запись не остановилась за отведённое время"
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

# REC-плашка — отдельный слой computer-use-overlay-rec; адрес берём из hyprctl,
# чтобы проверить и сам слой, и читаемый текст «REC … :0» на скриншоте.
rec_layer_rect() { # hyprctl_layers_text
  python3 - "$1" <<'PY'
import re, sys
m = re.search(r'xywh:\s+(\d+) (\d+) (\d+) (\d+).*namespace:\s*computer-use-overlay-rec\b', sys.argv[1])
print(' '.join(m.groups()) if m else '')
PY
}
rec_ocr() { # png crop
  local psm ocr
  for psm in 6 11 7; do
    ocr="$(tesseract "$1" stdout -l eng --psm "$psm" 2>/dev/null | tr -d ' \n' | tr '[:lower:]' '[:upper:]')"
    case "$ocr" in *REC*) echo "$ocr"; return 0 ;; esac
  done
  echo "$ocr"
  return 1
}

# 0. Не должно быть чужих активных записей.
call record '{"action":"status"}' >"$TMP/status0.json"
if python3 - "$TMP/status0.json" <<'PY'
import json, sys
data = json.load(open(sys.argv[1]))
sys.exit(0 if any(r.get("status") == "recording" for r in data.get("recordings", [])) else 1)
PY
then fail "на экране уже идёт запись; остановите её перед e2e-record"; fi

# 1. :99 — ручной start/stop, файл растёт, ffprobe h264.
echo "== :99 start/stop =="
call record '{"action":"start","screen":"agent","fps":10}' >"$TMP/agent.json"
RID_A="$(field "$TMP/agent.json" recording_id)"
PATH_A="$(field "$TMP/agent.json" path)"
[ -n "$RID_A" ] && [ -f "$PATH_A" ] || fail ":99 start не вернул recording_id/path"
sleep 1.2
[ -f "$PATH_A" ] || fail ":99 файл исчез во время записи"
echo "OK :99 запись идёт (файл создан; MP4 финализируется при stop)"
call record '{"action":"status"}' >"$TMP/status-a.json"
[ "$(status_field "$TMP/status-a.json" "$RID_A" status)" = "recording" ] || fail ":99 status не показывает recording"
call record "{\"action\":\"stop\",\"recording_id\":\"$RID_A\"}" >"$TMP/stop-a.json"
[ "$(field "$TMP/stop-a.json" status)" = "completed" ] || fail ":99 stop не completed: $(cat "$TMP/stop-a.json")"
check_mp4 "$PATH_A" ":99 manual"

# 2. :99 — авто-стоп по duration_sec=2 (без stop), REC на :0 не должен висеть.
echo "== :99 duration_sec =="
call record '{"action":"start","screen":"agent","fps":10,"duration_sec":2}' >"$TMP/agent2.json"
RID_A2="$(field "$TMP/agent2.json" recording_id)"
PATH_A2="$(field "$TMP/agent2.json" path)"
DONE_A=0
for _ in $(seq 1 40); do
  call record '{"action":"status"}' >"$TMP/status-a2.json"
  if [ "$(status_field "$TMP/status-a2.json" "$RID_A2" status)" = "completed" ]; then DONE_A=1; break; fi
  if [ "$(status_field "$TMP/status-a2.json" "$RID_A2" status)" = "failed" ]; then fail ":99 duration_sec запись failed"; fi
  sleep 0.25
done
[ "$DONE_A" -eq 1 ] || fail ":99 duration_sec не остановилась сама"
check_mp4 "$PATH_A2" ":99 duration"

# 3. :0 — start с confirm, REC-плашка видна и исчезает после stop.
echo "== :0 wf-recorder + REC =="
call record '{"action":"start","screen":"user","fps":30,"confirm":true}' >"$TMP/user.json"
RID_U="$(field "$TMP/user.json" recording_id)"
PATH_U="$(field "$TMP/user.json" path)"
[ -n "$RID_U" ] && [ -n "$PATH_U" ] || fail ":0 start не вернул recording_id/path"
sleep 1.2
[ -f "$REC_JSON" ] || fail "нет $REC_JSON при активной записи :0"
python3 - "$REC_JSON" "$RID_U" <<'PY'
import json, sys
d = json.load(open(sys.argv[1]))
assert d.get("active") is True, d
assert d.get("id") == sys.argv[2], d
assert d.get("screen") == "user", d
PY
echo "OK recording.json active для :0"
RECT="$(rec_layer_rect "$(hyprctl layers)")"
[ -n "$RECT" ] || fail "нет слоя computer-use-overlay-rec при активной записи :0"
read -r LX LY LW LH <<< "$RECT"
grim "$TMP/record.png"
"$IMG" "$TMP/record.png" -crop "${LW}x${LH}+${LX}+${LY}" +repage -resize 400% -colorspace Gray "$TMP/rec-crop.png"
OCR="$(rec_ocr "$TMP/rec-crop.png")" || fail "плашка REC не распознана (OCR: $OCR)"
echo "OK REC-плашка видна на :0: слой ${LW}x${LH}+${LX}+${LY}, OCR=$OCR"
sleep 1.2
[ -f "$PATH_U" ] || fail ":0 файл исчез во время записи"
call record "{\"action\":\"stop\",\"recording_id\":\"$RID_U\"}" >"$TMP/stop-u.json"
[ "$(field "$TMP/stop-u.json" status)" = "completed" ] || fail ":0 stop не completed: $(cat "$TMP/stop-u.json")"
check_mp4 "$PATH_U" ":0 manual"
sleep 0.8
[ -z "$(rec_layer_rect "$(hyprctl layers)")" ] || fail "слой computer-use-overlay-rec не исчез после stop"
echo "OK REC-плашка исчезла после stop"

# 4. :0 — авто-стоп по duration_sec=2.
echo "== :0 duration_sec =="
call record '{"action":"start","screen":"user","fps":30,"duration_sec":2,"confirm":true}' >"$TMP/user2.json"
RID_U2="$(field "$TMP/user2.json" recording_id)"
PATH_U2="$(field "$TMP/user2.json" path)"
DONE_U=0
for _ in $(seq 1 60); do
  call record '{"action":"status"}' >"$TMP/status-u2.json"
  if [ "$(status_field "$TMP/status-u2.json" "$RID_U2" status)" = "completed" ]; then DONE_U=1; break; fi
  if [ "$(status_field "$TMP/status-u2.json" "$RID_U2" status)" = "failed" ]; then fail ":0 duration_sec запись failed: $(tail -5 "$PATH_U2.log" 2>/dev/null || true)"; fi
  sleep 0.25
done
[ "$DONE_U" -eq 1 ] || fail ":0 duration_sec не остановилась сама"
check_mp4 "$PATH_U2" ":0 duration"
wait_not_active "after duration"
if [ -f "$REC_JSON" ]; then
  python3 - "$REC_JSON" <<'PY'
import json, sys
d = json.load(open(sys.argv[1]))
assert d.get("active") is False, d
PY
fi

# 5. Ошибки: повторный start и неверные комбинации аргументов.
echo "== errors =="
call record '{"action":"start","screen":"agent","fps":10}' >"$TMP/dup.json"
RID_D="$(field "$TMP/dup.json" recording_id)"
expect_error "RECORDING_ACTIVE" "$BIN" call record '{"action":"start","screen":"agent","fps":10}'
expect_error "INVALID_ARGUMENT" "$BIN" call record '{"action":"start","screen":"agent","monitor":"eDP-1"}'
expect_error "INVALID_ARGUMENT" "$BIN" call record '{"action":"start","screen":"agent","audio":true}'
expect_error "INVALID_ARGUMENT" "$BIN" call record '{"action":"start","screen":"user","confirm":true,"monitor":"eDP-1","region":{"x":0,"y":0,"w":100,"h":100}}'
call record "{\"action\":\"stop\",\"recording_id\":\"$RID_D\"}" >"$TMP/stop-d.json"

echo "ALL RECORD E2E OK"
