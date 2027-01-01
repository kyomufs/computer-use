#!/usr/bin/env bash
# E2E пользовательского экрана :0 (Hyprland): метаданные, фокус и window-relative ввод.
# Осторожно: на время теста на :0 открываются два xterm-зонда, затем они закрываются,
# фокус возвращается на исходное окно. Записи на user идут с confirm:true.
# Запуск: ./scripts/e2e-user.sh (по умолчанию собирает bin/computer-used).
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
BIN="${CU_E2E_BIN:-$ROOT/bin/computer-used}"
if [ "${CU_E2E_NO_BUILD:-0}" != "1" ]; then
  (cd "$ROOT" && go build -o "$BIN" ./cmd/computer-used)
fi
[ -x "$BIN" ] || { echo "FAIL: нет $BIN"; exit 1; }

UID_RT="/run/user/$(id -u)"
BUS="unix:path=$UID_RT/bus"
export XDG_RUNTIME_DIR="$UID_RT"
export DBUS_SESSION_BUS_ADDRESS="$BUS"
[ -S "$UID_RT/bus" ] || { echo "FAIL: нет пользовательской DBus-шины $UID_RT/bus"; exit 1; }
SIG="$(ls "$UID_RT/hypr" 2>/dev/null | head -n1 || true)"
[ -n "$SIG" ] || { echo "FAIL: Hyprland пользователя не запущен ($UID_RT/hypr пуст)"; exit 1; }
WAYLAND_DISPLAY_USER="wayland-1"

TMP="$(mktemp -d)"
export CU_OVERLAY_STATE="$TMP/overlay.json"
UNIT_A="cu-e2e-user-a-$$"
UNIT_B="cu-e2e-user-b-$$"
PID_A=""
PID_B=""
PREV_FOCUS=""
RESTORED=0
LAUNCH_UNIT=""
LAUNCH_PID=""

call() { "$BIN" call "$@"; }

fail() { echo "FAIL: $*" >&2; exit 1; }

stop_units() {
  systemctl --user stop "$UNIT_A.service" "$UNIT_B.service" >/dev/null 2>&1 || true
}

stop_launch_probe() {
  if [ -n "$LAUNCH_UNIT" ]; then
    systemctl --user stop "$LAUNCH_UNIT.service" >/dev/null 2>&1 || true
  fi
  if [ -n "$LAUNCH_PID" ]; then
    kill "$LAUNCH_PID" >/dev/null 2>&1 || true
  fi
}

restore_prev_focus() {
  if [ -n "${PREV_FOCUS:-}" ]; then
    call focus_window "{\"screen\":\"user\",\"window_id\":\"$PREV_FOCUS\",\"confirm\":true}" >/dev/null 2>&1 || true
  fi
}

cleanup() {
  local rc=$?
  trap - EXIT INT TERM
  stop_launch_probe
  stop_units
  if [ "$RESTORED" != "1" ]; then
    sleep 0.4
    restore_prev_focus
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

assert_focused() {
  local file="$1" want="$2"
  python3 - "$file" "$want" <<'PY'
import json, sys
wins = json.load(open(sys.argv[1]))
want = sys.argv[2]
active = [w for w in wins if w.get("focused") is True]
assert len(active) == 1 and active[0]["id"] == want, [(w.get("id"), w.get("app"), w.get("title"), w.get("focused")) for w in wins]
PY
}

check_focus_result() {
  python3 - "$1" "$2" <<'PY'
import json, sys
d = json.load(open(sys.argv[1]))
assert d.get("ok") is True and d["window"]["id"] == sys.argv[2], d
PY
}

wait_window_for_pid() {
  local pid="$1" file="$2" line
  for _ in $(seq 1 60); do
    call windows '{"screen":"user"}' >"$file"
    line="$(python3 - "$file" "$pid" <<'PY'
import json, sys
wins = json.load(open(sys.argv[1]))
pid = int(sys.argv[2])
for w in wins:
    if w.get("pid") == pid and w.get("visible") and not w.get("minimized") and w.get("on_screen"):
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

# --- Исходное состояние :0: capabilities, displays, windows ---
call capabilities '{"screen":"user"}' >"$TMP/caps.json"
python3 - "$TMP/caps.json" <<'PY'
import json, sys
caps = json.load(open(sys.argv[1]))
assert caps.get("screen") == "user", caps
for key in ("displays", "screenshot", "windows", "focus", "input"):
    assert caps.get(key) is True, (key, caps)
a11y = caps.get("a11y")
assert isinstance(a11y, dict) and a11y.get("available") is True, caps
assert caps.get("apps") is True, caps
assert caps.get("launch") is True, caps
print("OK capabilities user: focus/input/screenshot/windows/displays=true, a11y.available=true, apps=true, launch=true")
PY

call displays '{"screen":"user"}' >"$TMP/displays.json"
python3 - "$TMP/displays.json" <<'PY'
import json, sys
displays = json.load(open(sys.argv[1]))
assert len(displays) >= 2, displays
by_name = {d["name"]: d for d in displays}
for name, rect in (("eDP-1", {"x": 0, "y": 0, "w": 1920, "h": 1080}), ("HDMI-A-1", {"x": 1920, "y": 0, "w": 1920, "h": 1080})):
    d = by_name.get(name)
    assert d, (name, [x.get("name") for x in displays])
    assert d["rect"] == rect, (name, d)
    assert (d.get("x"), d.get("y"), d.get("width"), d.get("height")) == (rect["x"], rect["y"], rect["w"], rect["h"]), d
    assert d["scale"] == 1 and d["transform"] == 0, d
    assert d["physical_width"] == 1920 and d["physical_height"] == 1080, d
    for key in ("primary", "focused"):
        assert isinstance(d.get(key), bool), (key, d)
print("OK displays user: eDP-1 1920x1080@0,0 + HDMI-A-1 1920x1080@1920,0, scale=1 transform=0")
PY

call windows '{"screen":"user"}' >"$TMP/initial-wins.json"
PREV_FOCUS="$(python3 - "$TMP/initial-wins.json" <<'PY'
import json, sys
wins = json.load(open(sys.argv[1]))
if not wins:
    raise SystemExit("FAIL: windows user пуст")
required = {
    "id", "app", "title", "workspace", "x", "y", "w", "h", "rect", "focused",
    "display_id", "monitor", "scale", "transform", "on_screen", "visible",
    "minimized", "floating", "fullscreen", "pid", "z_hint", "z_source", "occluded_by",
}
for w in wins:
    missing = required - set(w)
    assert not missing, (w.get("id"), sorted(missing))
    assert w["rect"] == {"x": w["x"], "y": w["y"], "w": w["w"], "h": w["h"]}, w
    assert isinstance(w["focused"], bool), w
    assert isinstance(w["transform"], int) and w["scale"] > 0, w
    assert w["z_source"] == "focus_history" and isinstance(w["z_hint"], int), w
    assert isinstance(w["occluded_by"], list), w
    assert isinstance(w["pid"], int) and w["pid"] > 0, w
focused = [w["id"] for w in wins if w.get("focused")]
assert len(focused) <= 1, focused
for w in wins:
    if w.get("focused"):
        assert w["z_hint"] == 0, w
print(focused[0] if focused else "")
print(f"OK windows user: {len(wins)} окон, обязательные поля присутствуют, z_source=focus_history", file=sys.stderr)
PY
)"
INITIAL_LAYOUT="$(python3 - "$TMP/initial-wins.json" <<'PY'
import json, sys
wins = json.load(open(sys.argv[1]))
print(json.dumps({w["id"]: [w["x"], w["y"], w["w"], w["h"]] for w in wins}, sort_keys=True))
PY
)"
echo "OK исходный фокус: ${PREV_FOCUS:-нет}"

# --- S4: семантика AT-SPI на :0 (apps, snapshot доступного приложения, ошибки) ---
call apps '{"screen":"user"}' >"$TMP/apps.json"
python3 - "$TMP/apps.json" <<'PY'
import json, sys
d = json.load(open(sys.argv[1]))
assert isinstance(d, dict) and isinstance(d.get("apps"), list) and d["apps"], d
names = [a.get("name") for a in d["apps"] if isinstance(a, dict) and a.get("name")]
assert names, d
print(f"OK apps user: {len(names)} приложений на AT-SPI-шине: {', '.join(names[:8])}")
PY

# Несуществующее приложение — быстрый структурированный A11Y_UNAVAILABLE.
expect_error '"code":"A11Y_UNAVAILABLE"' "$BIN" call snapshot '{"screen":"user","app":"NoSuchApp-e2e"}'

# Snapshot доступного приложения: перебираем apps с шины до первого рабочего дерева.
SNAP_OK=""
while IFS=$'\t' read -r APP_NAME APP_ARGS; do
  [ -n "$APP_NAME" ] || continue
  set +e
  "$BIN" call snapshot "$APP_ARGS" >"$TMP/snap.json" 2>"$TMP/snap.err"
  rc=$?
  set -e
  COUNT=""
  if [ "$rc" -eq 0 ]; then
    set +e
    COUNT="$(python3 - "$TMP/snap.json" <<'PY'
import json, sys
d = json.load(open(sys.argv[1]))
assert isinstance(d, dict), d
assert isinstance(d.get("ref_count"), int) and d["ref_count"] > 0, d
assert d.get("tree"), d
print(d["ref_count"])
PY
)"
    rc=$?
    set -e
  fi
  if [ "$rc" -eq 0 ] && [ -n "$COUNT" ]; then
    SNAP_OK="$APP_NAME($COUNT refs)"
    break
  fi
  echo "SKIP snapshot $APP_NAME: $(head -c 200 "$TMP/snap.err")"
done < <(python3 - "$TMP/apps.json" <<'PY'
import json, sys
d = json.load(open(sys.argv[1]))
for a in d.get("apps", [])[:10]:
    name = a.get("name") if isinstance(a, dict) else None
    if not name:
        continue
    print(name + "\t" + json.dumps({"screen": "user", "app": name}, ensure_ascii=False))
PY
)
[ -n "$SNAP_OK" ] || fail "snapshot :0 не сработал ни для одного приложения с шины"
echo "OK snapshot user: $SNAP_OK"

# --- Запуск двух xterm-зондов на :0 через systemd-run --user ---
launch_probe() {
  local unit="$1" class="$2" title="$3"; shift 3
  local log="$TMP/$unit.log"
  env XDG_RUNTIME_DIR="$UID_RT" DBUS_SESSION_BUS_ADDRESS="$BUS" \
    systemd-run --user --collect --unit="$unit" --property=Type=exec \
    --setenv=DISPLAY=:0 \
    --setenv=WAYLAND_DISPLAY="$WAYLAND_DISPLAY_USER" \
    --setenv=HYPRLAND_INSTANCE_SIGNATURE="$SIG" \
    --setenv=XDG_RUNTIME_DIR="$UID_RT" \
    --setenv=DBUS_SESSION_BUS_ADDRESS="$BUS" \
    --setenv=XDG_SESSION_TYPE=wayland \
    xterm -class "$class" -T "$title" -geometry 40x8+120+120 "$@" >"$log" 2>&1 \
    || fail "systemd-run $unit: $(cat "$log")"
}

launch_probe "$UNIT_A" "CueUserA" "CueUserA Title" -e bash --noprofile --norc
PID_A="$(systemctl --user show -p MainPID --value "$UNIT_A.service")"
[[ "$PID_A" =~ ^[0-9]+$ ]] && [ "$PID_A" -gt 0 ] || fail "нет MainPID у $UNIT_A"
LINE="$(wait_window_for_pid "$PID_A" "$TMP/probes-wins.json")" || fail "окно-зонд A не появилось на :0"
read -r WID_A WX_A WY_A WW_A WH_A <<<"$LINE"
echo "OK окно-зонд A: $WID_A ${WW_A}x${WH_A}+${WX_A}+${WY_A} pid=$PID_A"

launch_probe "$UNIT_B" "CueUserB" "CueUserB Title" -e sleep 180
PID_B="$(systemctl --user show -p MainPID --value "$UNIT_B.service")"
[[ "$PID_B" =~ ^[0-9]+$ ]] && [ "$PID_B" -gt 0 ] || fail "нет MainPID у $UNIT_B"
LINE="$(wait_window_for_pid "$PID_B" "$TMP/probes-wins.json")" || fail "окно-зонд B не появилось на :0"
read -r WID_B WX_B WY_B WW_B WH_B <<<"$LINE"
echo "OK окно-зонд B: $WID_B ${WW_B}x${WH_B}+${WX_B}+${WY_B} pid=$PID_B"

# --- window_screenshot: PNG + та же система координат ---
call windows '{"screen":"user"}' >"$TMP/wins-pre-shot.json"
call displays '{"screen":"user"}' >"$TMP/disps-pre-shot.json"
call window_screenshot "{\"screen\":\"user\",\"window_id\":\"$WID_A\",\"format\":\"png\",\"max_width\":0}" >"$TMP/win-shot.json"
python3 - "$TMP/win-shot.json" "$WID_A" "$TMP/wins-pre-shot.json" "$TMP/disps-pre-shot.json" <<'PY'
import json, os, struct, sys
meta = json.load(open(sys.argv[1]))
wid = sys.argv[2]
wins = json.load(open(sys.argv[3]))
displays = json.load(open(sys.argv[4]))
assert meta.get("kind") == "window" and meta.get("window_id") == wid, meta
assert meta.get("coordinate_space") == "logical", meta
assert isinstance(meta.get("display_id"), int), meta
assert meta.get("monitor") and meta.get("scale", 0) > 0 and isinstance(meta.get("transform"), int), meta
assert isinstance(meta.get("occluded"), bool), meta
src = meta.get("source_rect_logical") or {}
px = meta.get("image_px") or {}
assert src.get("w", 0) > 0 and src.get("h", 0) > 0, meta
assert px.get("w", 0) > 0 and px.get("h", 0) > 0, meta
win = next((w for w in wins if w["id"] == wid), None)
assert win is not None, f"окно {wid} пропало перед снимком"
disp = next((d for d in displays if d["name"] == meta["monitor"]), None)
assert disp is not None and disp["id"] == meta["display_id"], (disp, meta)
# Окно на :0 может быть частично вне монитора (например, scrolling-layout
# сдвигает нефокусированное окно за край): снимок = пересечение окна с монитором.
d = disp["rect"]
x1, y1 = max(win["x"], d["x"]), max(win["y"], d["y"])
x2, y2 = min(win["x"] + win["w"], d["x"] + d["w"]), min(win["y"] + win["h"], d["y"] + d["h"])
expected = {"x": x1, "y": y1, "w": x2 - x1, "h": y2 - y1}
assert src == expected, (src, expected, win, d)
assert px == {"w": expected["w"], "h": expected["h"]}, (px, expected)
path = meta.get("path")
assert path and os.path.isfile(path), f"PNG не создан: {path}"
with open(path, "rb") as f:
    head = f.read(24)
assert head[:8] == b"\x89PNG\r\n\x1a\n", f"не PNG: {path}"
w, h = struct.unpack(">II", head[16:24])
assert (w, h) == (px["w"], px["h"]), (w, h, px)
clipped = " (окно видно частично: " + f"{expected['w']}x{expected['h']} из {win['w']}x{win['h']})" if expected["w"] != win["w"] or expected["h"] != win["h"] else ""
print(f"OK window_screenshot user: {path} {w}x{h} window={wid} rect={expected}{clipped}")
PY

# --- Фокус по title / app / id с проверкой activewindow ---
call focus_window '{"screen":"user","title":"cueusera title","confirm":true}' >"$TMP/focus-title.json"
check_focus_result "$TMP/focus-title.json" "$WID_A"
call windows '{"screen":"user"}' >"$TMP/wins-focus1.json"
assert_focused "$TMP/wins-focus1.json" "$WID_A"
echo "OK focus_window по title → $WID_A"

call focus_window '{"screen":"user","app":"CueUserB","confirm":true}' >"$TMP/focus-app.json"
check_focus_result "$TMP/focus-app.json" "$WID_B"
call windows '{"screen":"user"}' >"$TMP/wins-focus2.json"
assert_focused "$TMP/wins-focus2.json" "$WID_B"
echo "OK focus_window по app → $WID_B"

call focus "{\"screen\":\"user\",\"id\":\"$WID_A\",\"confirm\":true}" >"$TMP/focus-legacy.json"
check_focus_result "$TMP/focus-legacy.json" "$WID_A"
call windows '{"screen":"user"}' >"$TMP/wins-focus3.json"
assert_focused "$TMP/wins-focus3.json" "$WID_A"
echo "OK focus по id → $WID_A"

# --- Ввод в проверенное окно: type/key с window_id сами переключают фокус ---
call focus_window '{"screen":"user","app":"CueUserB","confirm":true}' >/dev/null
call windows '{"screen":"user"}' >"$TMP/wins-focus4.json"
assert_focused "$TMP/wins-focus4.json" "$WID_B"

OKFILE="$TMP/user-ok"
TYPE_ARGS="$(printf '{"screen":"user","window_id":"%s","text":"printf ok > %s","confirm":true}' "$WID_A" "$OKFILE")"
call type "$TYPE_ARGS" >/dev/null
call windows '{"screen":"user"}' >"$TMP/wins-focus5.json"
assert_focused "$TMP/wins-focus5.json" "$WID_A"
echo "OK type(window_id) сам сфокусировал окно $WID_A"

call focus_window '{"screen":"user","app":"CueUserB","confirm":true}' >/dev/null
call windows '{"screen":"user"}' >"$TMP/wins-focus6.json"
assert_focused "$TMP/wins-focus6.json" "$WID_B"

KEY_ARGS="$(printf '{"screen":"user","window_id":"%s","combo":"Return","confirm":true}' "$WID_A")"
call key "$KEY_ARGS" >/dev/null
for _ in $(seq 1 50); do
  [ -f "$OKFILE" ] && break
  sleep 0.1
done
[ -f "$OKFILE" ] || fail "команда, введённая через window-relative type/key, не выполнилась на :0"
[ "$(cat "$OKFILE")" = "ok" ] || fail "неожиданное содержимое $OKFILE: [$(cat "$OKFILE")]"
echo "OK key(window_id) сфокусировал окно $WID_A и выполнил команду"

# --- window-relative click: курсор попадает в (win.x+x, win.y+y) ---
call windows '{"screen":"user"}' >"$TMP/wins-before-click.json"
read -r WX_A WY_A < <(python3 - "$TMP/wins-before-click.json" "$WID_A" <<'PY'
import json, sys
for w in json.load(open(sys.argv[1])):
    if w["id"] == sys.argv[2]:
        print(w["x"], w["y"])
        break
PY
)
call click "{\"screen\":\"user\",\"window_id\":\"$WID_A\",\"x\":20,\"y\":30,\"confirm\":true}" >/dev/null
POINTER="$(env HYPRLAND_INSTANCE_SIGNATURE="$SIG" XDG_RUNTIME_DIR="$UID_RT" hyprctl cursorpos -j)"
PX="$(python3 -c 'import json,sys; d=json.load(sys.stdin); print(int(d["x"]))' <<<"$POINTER")"
PY="$(python3 -c 'import json,sys; d=json.load(sys.stdin); print(int(d["y"]))' <<<"$POINTER")"
WANT_X=$((WX_A + 20))
WANT_Y=$((WY_A + 30))
[ $((PX - WANT_X)) -ge -1 ] && [ $((PX - WANT_X)) -le 1 ] && [ $((PY - WANT_Y)) -ge -1 ] && [ $((PY - WANT_Y)) -le 1 ] \
  || fail "click window-relative на :0: курсор ($PX,$PY), ожидалось ($WANT_X,$WANT_Y) ±1"
echo "OK click window-relative → ($PX,$PY), цель ($WANT_X,$WANT_Y)"

# --- v3 overlay: state-файл плашки/халло (без живого демона, свой CU_OVERLAY_STATE) ---
python3 - "$TMP/overlay.json" "$TMP/displays.json" "$WANT_X" "$WANT_Y" <<'PYOV'
import json, sys, time
state = json.load(open(sys.argv[1]))
displays = json.load(open(sys.argv[2]))
gx, gy = int(sys.argv[3]), int(sys.argv[4])
now = int(time.time() * 1000)
assert state["version"] == 1, state
assert state["seq"] >= 1, state
assert now + 2000 <= state["active_until_ms"] <= now + 4000, state
d = next(x for x in displays if x["rect"]["x"] <= gx < x["rect"]["x"] + x["rect"]["w"] and x["rect"]["y"] <= gy < x["rect"]["y"] + x["rect"]["h"])
assert state["monitor"] == d["name"], (state["monitor"], d["name"])
acts = state["actions"]
assert len(acts) == 1, acts
a = acts[0]
assert a["kind"] == "click" and a["monitor"] == d["name"], a
assert (a["x"], a["y"]) == (gx - d["rect"]["x"], gy - d["rect"]["y"]), (a, gx, gy, d["rect"])
assert a["duration_ms"] == 500 and abs(a["at_ms"] - now) <= 2500, a
print(f"OK overlay click: {a['monitor']} ({a['x']},{a['y']}), duration={a['duration_ms']}ms")
PYOV

call scroll "{\"screen\":\"user\",\"window_id\":\"$WID_A\",\"x\":20,\"y\":30,\"dy\":1,\"confirm\":true}" >/dev/null
python3 - "$TMP/overlay.json" "$TMP/displays.json" "$WANT_X" "$WANT_Y" <<'PYOV'
import json, sys, time
state = json.load(open(sys.argv[1]))
displays = json.load(open(sys.argv[2]))
gx, gy = int(sys.argv[3]), int(sys.argv[4])
now = int(time.time() * 1000)
assert state["active_until_ms"] >= now + 2000, state
d = next(x for x in displays if x["rect"]["x"] <= gx < x["rect"]["x"] + x["rect"]["w"] and x["rect"]["y"] <= gy < x["rect"]["y"] + x["rect"]["h"])
a = state["actions"][-1]
assert a["kind"] == "scroll" and a["monitor"] == d["name"], a
assert (a["x"], a["y"]) == (gx - d["rect"]["x"], gy - d["rect"]["y"]), (a, gx, gy, d["rect"])
print(f"OK overlay scroll: {a['monitor']} ({a['x']},{a['y']})")
PYOV

# read-вызов на :0 продлевает только плашку (новый state без actions).
call windows '{"screen":"user"}' >"$TMP/wins-overlay-read.json"
python3 - "$TMP/overlay.json" <<'PYOV'
import json, sys, time
state = json.load(open(sys.argv[1]))
now = int(time.time() * 1000)
assert state["version"] == 1 and state["seq"] >= 1, state
assert state["active_until_ms"] >= now + 2000, state
assert state["actions"] == [], state
print("OK overlay read activity: плашка активна, actions пуст")
PYOV
cp "$TMP/overlay.json" "$TMP/overlay-before-agent.json"
call windows '{"screen":"agent"}' >/dev/null
cmp -s "$TMP/overlay-before-agent.json" "$TMP/overlay.json" || fail "вызов на :99 изменил overlay state :0"
echo "OK overlay: screen agent не трогает state :0"

# --- Ошибки политики/селекторов/границ на :0 ---
expect_error CONFIRM_REQUIRED call focus_window '{"screen":"user","title":"cueusera title"}'
expect_error INVALID_ARGUMENT call focus_window '{"screen":"user","confirm":true}'
expect_error AMBIGUOUS_WINDOW call focus_window '{"screen":"user","app":"CueUser","confirm":true}'
expect_error WINDOW_NOT_FOUND call focus_window '{"screen":"user","title":"No Such Title","confirm":true}'
expect_error OUT_OF_BOUNDS call click "{\"screen\":\"user\",\"window_id\":\"$WID_A\",\"x\":99999,\"y\":10,\"confirm\":true}"

# --- S5: launch на :0 через пользовательскую сессию (systemd-run --user) ---
expect_error CONFIRM_REQUIRED "$BIN" call launch '{"screen":"user","command":"xterm","args":["-T","CueLaunchNoConfirm"]}'

LAUNCH_ENV="$TMP/launch-env.txt"
LAUNCH_ARGS="$(python3 - "$LAUNCH_ENV" <<'PY'
import json, sys
print(json.dumps({
    "screen": "user",
    "command": "xterm",
    "args": ["-class", "CueUserL", "-T", "CueUserL Title", "-geometry", "40x8+120+120",
             "-e", "sh", "-c", f"env > {sys.argv[1]}; sleep 180"],
    "confirm": True,
}))
PY
)"
call launch "$LAUNCH_ARGS" >"$TMP/launch.json" || fail "launch user не сработал"
python3 - "$TMP/launch.json" <<'PY'
import json, os, sys
d = json.load(open(sys.argv[1]))
assert isinstance(d.get("pid"), int) and d["pid"] > 0, d
unit = d.get("unit") or ""
assert unit.startswith("computer-use-launch-xterm-"), d
log = d.get("log") or ""
assert log and os.path.isfile(log), d
st = os.stat(log)
assert st.st_mode & 0o077 == 0, (oct(st.st_mode), log)
assert not d.get("fallback"), d
print(f"OK launch user: pid={d['pid']} unit={unit} log={log}")
PY
LAUNCH_PID="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["pid"])' "$TMP/launch.json")"
LAUNCH_UNIT="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1])).get("unit",""))' "$TMP/launch.json")"
LINE="$(wait_window_for_pid "$LAUNCH_PID" "$TMP/launch-wins.json")" || fail "окно launch-зонда не появилось на :0"
read -r WID_L LX LY LW LH <<<"$LINE"
echo "OK окно launch: $WID_L ${LW}x${LH}+${LX}+${LY} pid=$LAUNCH_PID"

for _ in $(seq 1 50); do
  [ -s "$LAUNCH_ENV" ] && break
  sleep 0.1
done
[ -s "$LAUNCH_ENV" ] || fail "launch-зонд не записал окружение в $LAUNCH_ENV"
python3 - "$LAUNCH_ENV" "$UID_RT" "$BUS" "$SIG" "$WAYLAND_DISPLAY_USER" <<'PY'
import sys
path, rt, bus, sig, wayland = sys.argv[1:6]
env = {}
for line in open(path, encoding="utf-8", errors="replace"):
    if "=" in line:
        k, v = line.rstrip("\n").split("=", 1)
        env[k] = v
want = {
    "XDG_RUNTIME_DIR": rt,
    "DBUS_SESSION_BUS_ADDRESS": bus,
    "DISPLAY": ":0",
    "WAYLAND_DISPLAY": wayland,
    "HYPRLAND_INSTANCE_SIGNATURE": sig,
    "XDG_SESSION_TYPE": "wayland",
    "XDG_CURRENT_DESKTOP": "Hyprland",
}
for k, v in want.items():
    assert env.get(k) == v, (k, env.get(k), v)
print("OK launch env: DISPLAY=:0, WAYLAND_DISPLAY=" + wayland + ", Hyprland instance, user bus/runtime")
PY

call windows '{"screen":"user"}' >"$TMP/launch-wins2.json"
python3 - "$TMP/launch-wins2.json" "$WID_L" "$LAUNCH_PID" <<'PY'
import json, sys
wins = json.load(open(sys.argv[1]))
wid, pid = sys.argv[2], int(sys.argv[3])
w = next((x for x in wins if x.get("id") == wid), None)
assert w is not None, f"окно {wid} пропало"
assert w.get("title") == "CueUserL Title", w
assert w.get("pid") == pid, (w.get("pid"), pid)
assert w.get("visible") is True and w.get("on_screen") is True, w
PY

if [ -n "$LAUNCH_UNIT" ]; then
  systemctl --user stop "$LAUNCH_UNIT.service" || fail "не удалось остановить $LAUNCH_UNIT"
fi
GONE="no"
for _ in $(seq 1 50); do
  call windows '{"screen":"user"}' >"$TMP/launch-after.json"
  GONE="$(python3 - "$TMP/launch-after.json" "$LAUNCH_PID" <<'PY'
import json, sys
wins = json.load(open(sys.argv[1]))
pid = int(sys.argv[2])
print("no" if any(w.get("pid") == pid for w in wins) else "yes")
PY
)"
  [ "$GONE" = "yes" ] && break
  sleep 0.1
done
[ "$GONE" = "yes" ] || fail "окно launch-зонда не закрылось после остановки unit"
LAUNCH_UNIT=""
LAUNCH_PID=""
echo "OK launch cleanup: окно закрыто, юнит остановлен"

# --- S6: lease/revoke/expiry, batch, read-deny через постоянную MCP-сессию ---
python3 - "$BIN" "$WID_A" "$WID_B" "$TMP" <<'PY'
import json
import os
import subprocess
import sys
import time

bin_path, wid_a, wid_b, tmp = sys.argv[1:5]
audit_path = os.path.join(tmp, "s6-audit.jsonl")


def wait_file(path, timeout=8.0):
    deadline = time.time() + timeout
    while time.time() < deadline:
        if os.path.exists(path):
            return
        time.sleep(0.1)
    raise AssertionError(f"файл не появился: {path}")


class Mcp:
    def __init__(self, mode, audit=audit_path):
        env = os.environ.copy()
        env.update({
            "CU_USER_MODE": mode,
            "CU_AGENT_MODE": "full" if mode != "read" else "read",
            "CU_AUDIT_PATH": audit,
        })
        self.err_path = os.path.join(tmp, f"s6-mcp-{mode}.err")
        self.err = open(self.err_path, "ab")
        self.proc = subprocess.Popen(
            [bin_path, "mcp"], stdin=subprocess.PIPE, stdout=subprocess.PIPE,
            stderr=self.err, text=True, bufsize=1, env=env,
        )
        self.next_id = 1
        self.raw("initialize", {"protocolVersion": "2024-11-05"})
        self.proc.stdin.write(json.dumps({"jsonrpc": "2.0", "method": "notifications/initialized"}) + "\n")
        self.proc.stdin.flush()

    def raw(self, method, params):
        rid = self.next_id
        self.next_id += 1
        req = {"jsonrpc": "2.0", "id": rid, "method": method, "params": params}
        self.proc.stdin.write(json.dumps(req) + "\n")
        self.proc.stdin.flush()
        while True:
            line = self.proc.stdout.readline()
            if not line:
                raise RuntimeError("MCP закрылся: " + open(self.err_path, errors="replace").read())
            msg = json.loads(line)
            if msg.get("id") != rid:
                continue
            if "error" in msg:
                raise RuntimeError(f"{method}: {msg['error']}")
            return msg["result"]

    def call(self, name, args):
        res = self.raw("tools/call", {"name": name, "arguments": args})
        text = res["content"][0]["text"]
        return bool(res.get("isError")), text

    def close(self):
        try:
            self.proc.stdin.close()
            self.proc.wait(timeout=5)
        except Exception:
            self.proc.kill()
        finally:
            self.err.close()


def ok(m, name, args):
    is_err, text = m.call(name, args)
    assert not is_err, f"{name}: {text}"
    return text


def err(m, name, args, *patterns):
    is_err, text = m.call(name, args)
    assert is_err, f"{name}: ожидалась ошибка {patterns}, получено: {text}"
    for pattern in patterns:
        assert pattern in text, f"{name}: нет {pattern!r} в {text!r}"
    return text


m = Mcp("confirm")
try:
    # grant без confirm и grant с confirm: normalizes actions, TTL, JSON.
    err(m, "grant_access", {"screen": "user", "window_id": wid_a, "actions": ["type", "key"]}, "CONFIRM_REQUIRED")
    grant = json.loads(ok(m, "grant_access", {
        "screen": "user", "window_id": wid_a, "actions": ["type", "key"], "ttl_sec": 30, "confirm": True,
    }))
    lease_id = grant["lease_id"]
    assert lease_id.startswith("lease-") and grant["actions"] == ["type", "key"] and grant["ttl_sec"] == 30, grant
    assert grant["screen"] == "user" and grant["window_id"] == wid_a and grant["expires_at"], grant

    # type+key с lease без confirm реально выполняют команду в xterm на :0.
    leased_file = os.path.join(tmp, "s6-leased")
    ok(m, "type", {"screen": "user", "window_id": wid_a, "text": f"printf leased > {leased_file}", "lease_id": lease_id})
    ok(m, "key", {"screen": "user", "window_id": wid_a, "combo": "Return", "lease_id": lease_id})
    wait_file(leased_file)

    # Неверное окно / действие / отсутствие window_id при window-lease.
    err(m, "type", {"screen": "user", "window_id": wid_b, "text": "echo bad", "lease_id": lease_id}, "POLICY_DENIED")
    err(m, "click", {"screen": "user", "window_id": wid_a, "x": 5, "y": 5, "lease_id": lease_id}, "POLICY_DENIED")
    err(m, "type", {"screen": "user", "text": "echo bad", "lease_id": lease_id}, "POLICY_DENIED")

    # revoke идемпотентен; после отзыва lease не действует.
    rev = json.loads(ok(m, "revoke_access", {"lease_id": lease_id}))
    assert rev == {"lease_id": lease_id, "revoked": True}, rev
    rev2 = json.loads(ok(m, "revoke_access", {"lease_id": lease_id}))
    assert rev2 == {"lease_id": lease_id, "revoked": False}, rev2
    err(m, "type", {"screen": "user", "window_id": wid_a, "text": "echo bad", "lease_id": lease_id}, "CONFIRM_REQUIRED")
    err(m, "revoke_access", {"lease_id": " "}, "INVALID_ARGUMENT")

    # Истечение TTL (1 с).
    short = json.loads(ok(m, "grant_access", {
        "screen": "user", "window_id": wid_a, "actions": ["type"], "ttl_sec": 1, "confirm": True,
    }))["lease_id"]
    time.sleep(1.25)
    err(m, "type", {"screen": "user", "window_id": wid_a, "text": "echo bad", "lease_id": short}, "CONFIRM_REQUIRED")

    # Session lease (window_id="*"): глобальный key разрешён, неподходящее действие — нет.
    session = json.loads(ok(m, "grant_access", {
        "screen": "user", "window_id": "*", "actions": ["key"], "ttl_sec": 30, "confirm": True,
    }))["lease_id"]
    ok(m, "key", {"screen": "user", "combo": "ctrl", "lease_id": session})
    err(m, "type", {"screen": "user", "text": "echo bad", "lease_id": session}, "POLICY_DENIED")

    # batch без confirm останавливается на первом шаге до backend.
    err(m, "batch", {
        "screen": "user", "actions": [{"tool": "type", "args": {"window_id": wid_a, "text": "echo bad"}}],
    }, "BATCH_STOPPED: шаг 1/1 (type)", "CONFIRM_REQUIRED", "выполнено=0")

    # batch с lease: type+key без confirm, результат и аудит с batch_id.
    batch_file = os.path.join(tmp, "s6-batch")
    batch_lease = json.loads(ok(m, "grant_access", {
        "screen": "user", "window_id": wid_a, "actions": ["type", "key"], "ttl_sec": 30, "confirm": True,
    }))["lease_id"]
    batch_res = json.loads(ok(m, "batch", {
        "screen": "user", "lease_id": batch_lease,
        "actions": [
            {"tool": "type", "args": {"window_id": wid_a, "text": f"printf batched > {batch_file}"}},
            {"tool": "key", "args": {"window_id": wid_a, "combo": "Return"}},
        ],
    }))
    assert batch_res["ok"] is True and batch_res["executed"] == 2 and len(batch_res["results"]) == 2, batch_res
    assert batch_res["batch_id"].startswith("batch-"), batch_res
    assert [r["tool"] for r in batch_res["results"]] == ["type", "key"], batch_res
    wait_file(batch_file)

    # Lease только на key: шаг с click падает POLICY_DENIED, выполнено=1.
    key_only = json.loads(ok(m, "grant_access", {
        "screen": "user", "window_id": wid_a, "actions": ["key"], "ttl_sec": 30, "confirm": True,
    }))["lease_id"]
    err(m, "batch", {
        "screen": "user", "lease_id": key_only,
        "actions": [
            {"tool": "key", "args": {"window_id": wid_a, "combo": "ctrl+c"}},
            {"tool": "click", "args": {"window_id": wid_a, "x": 5, "y": 5}},
        ],
    }, "BATCH_STOPPED: шаг 2/2 (click)", "POLICY_DENIED", "выполнено=1")

    # Runtime-ошибка: шаг 2 с несуществующим окном, шаг 3 (Return) не выполняется.
    leak_file = os.path.join(tmp, "s6-runtime-leak")
    err(m, "batch", {
        "screen": "user", "confirm": True,
        "actions": [
            {"tool": "type", "args": {"window_id": wid_a, "text": f"echo leak > {leak_file}"}},
            {"tool": "type", "args": {"window_id": "0xdeadbeef", "text": "x"}},
            {"tool": "key", "args": {"window_id": wid_a, "combo": "Return"}},
        ],
    }, "BATCH_STOPPED: шаг 2/3 (type)", "WINDOW_NOT_FOUND", "выполнено=1")
    time.sleep(0.4)
    assert not os.path.exists(leak_file), "шаг 3 выполнился после ошибки шага 2"
    ok(m, "key", {"screen": "user", "window_id": wid_a, "combo": "ctrl+c", "confirm": True})

    # Валидация batch.
    too_many = [{"tool": "type", "args": {"text": "x"}}] * 51
    err(m, "batch", {"screen": "user", "confirm": True, "actions": too_many}, "INVALID_ARGUMENT")
    err(m, "batch", {"screen": "user", "confirm": True, "actions": []}, "INVALID_ARGUMENT")
    err(m, "batch", {"screen": "user", "confirm": True, "actions": [
        {"tool": "type", "args": {"window_id": wid_a, "text": "x", "confirm": True}},
    ]}, "INVALID_ARGUMENT")
    err(m, "batch", {"screen": "user", "confirm": True, "actions": [
        {"tool": "type", "args": {"window_id": wid_a, "text": "x", "lease_id": lease_id}},
    ]}, "INVALID_ARGUMENT")
    err(m, "batch", {"screen": "user", "confirm": True, "actions": [{"tool": "screenshot", "args": {}}]}, "INVALID_ARGUMENT")
    err(m, "batch", {"screen": "user", "confirm": True, "actions": [{"tool": "batch", "args": {}}]}, "INVALID_ARGUMENT")
    err(m, "batch", {"screen": "user", "confirm": True, "actions": [{"tool": "bogus", "args": {}}]}, "INVALID_ARGUMENT")

    # Аудит: lease_id и batch_id в JSONL.
    raw = open(audit_path, encoding="utf-8").read()
    assert f'"lease_id":"{lease_id}"' in raw, "audit без lease_id"
    assert f'"lease_id":"{batch_lease}"' in raw, "audit без lease_id batch"
    assert f'"batch_id":"{batch_res["batch_id"]}"' in raw, "audit без batch_id"
    print("OK S6 MCP: lease type/key, отказ по окну/действию, revoke, TTL, session lease, batch lease/stop/валидация, аудит lease_id/batch_id")
finally:
    m.close()

# Read-режим: grant и batch запрещены до confirm.
rm = Mcp("read", audit=os.path.join(tmp, "s6-read-audit.jsonl"))
try:
    err(rm, "grant_access", {
        "screen": "agent", "window_id": wid_a, "actions": ["type"], "confirm": True,
    }, "POLICY_DENIED")
    err(rm, "batch", {
        "screen": "user", "confirm": True,
        "actions": [{"tool": "type", "args": {"window_id": wid_a, "text": "echo bad"}}],
    }, "BATCH_STOPPED: шаг 1/1 (type)", "POLICY_DENIED", "выполнено=0")
    print("OK S6 read-deny: grant_access и batch запрещены в read-режиме")
finally:
    rm.close()
PY

# --- Завершение: закрыть зонды, вернуть фокус и раскладку ---
stop_units
for _ in $(seq 1 50); do
  call windows '{"screen":"user"}' >"$TMP/after-stop.json"
  GONE="$(python3 - "$TMP/after-stop.json" "$PID_A" "$PID_B" <<'PY'
import json, sys
wins = json.load(open(sys.argv[1]))
pids = {int(sys.argv[2]), int(sys.argv[3])}
print("yes" if not any(w.get("pid") in pids for w in wins) else "no")
PY
)"
  [ "$GONE" = "yes" ] && break
  sleep 0.1
done
[ "$GONE" = "yes" ] || fail "xterm-зонды не закрылись после остановки unit'ов"
restore_prev_focus
RESTORED=1
sleep 0.3
call windows '{"screen":"user"}' >"$TMP/final-wins.json"
python3 - "$TMP/final-wins.json" "$PREV_FOCUS" "$INITIAL_LAYOUT" <<'PY'
import json, sys
wins = json.load(open(sys.argv[1]))
prev = sys.argv[2]
initial = json.loads(sys.argv[3])
if prev:
    focused = [w["id"] for w in wins if w.get("focused")]
    assert focused == [prev], (focused, prev)
print("OK cleanup: зонды закрыты, исходный фокус восстановлен")
layout = {w["id"]: [w["x"], w["y"], w["w"], w["h"]] for w in wins}
if layout != initial:
    print("WARN cleanup: геометрия окон отличается от исходной (возможно, действие пользователя):", file=sys.stderr)
    print("  до:", initial, file=sys.stderr)
    print("  после:", layout, file=sys.stderr)
else:
    print("OK cleanup: раскладка окон восстановлена")
PY

echo "OK: e2e :0 (S6: lease/revoke/TTL/batch/read-deny, S5: launch в сессии пользователя, S4: AT-SPI semantics, S3: фокус, window-relative ввод, метаданные, screenshot) пройден"
