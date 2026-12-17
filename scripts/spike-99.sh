#!/usr/bin/env bash
# Спайк экрана агента :99. Запускается через scripts/run-spike.sh (даёт пакеты в PATH).
# Портрет будущего systemd-юнита agent-screen: dbus -> Xvfb -> AT-SPI -> openbox.
set -euo pipefail

DISP="${DISP:-:99}"
RUN="${RUN:-/run/user/1000/cu99}"
SOCK="$RUN/bus"
: "${AT_SPI2_CORE:?AT_SPI2_CORE не задан — запускай через run-spike.sh}"

mkdir -p "$RUN"
chmod 700 "$RUN"
# Своя runtime-директория: dbus и at-spi не должны трогать runtime :0.
export XDG_RUNTIME_DIR="$RUN"

cleanup() {
  local p
  for p in openbox.pid registryd.pid xvfb.pid dbus.pid; do
    [ -f "$RUN/$p" ] && kill "$(cat "$RUN/$p")" 2>/dev/null || true
  done
}
if [ "${KEEP:-0}" = "1" ]; then
  echo "KEEP=1: процессы остаются жить, cleanup не вызывается"
else
  trap cleanup EXIT
fi

# 1. Своя сессионная шина для :99 — иначе AT-SPI и apps используют шину :0.
if ! [ -S "$SOCK" ]; then
  dbus-daemon --session --address="unix:path=$SOCK" --fork --print-pid >"$RUN/dbus.pid"
fi
export DBUS_SESSION_BUS_ADDRESS="unix:path=$SOCK"

# 2. Автозапуск AT-SPI через dbus-activation (org.a11y.Bus.service из at-spi2-core).
export XDG_DATA_DIRS="$AT_SPI2_CORE/share:${XDG_DATA_DIRS:-/run/current-system/sw/share}"

# 3. Xvfb.
Xvfb "$DISP" -screen 0 1920x1080x24 -nolisten tcp >"$RUN/xvfb.log" 2>&1 &
echo $! >"$RUN/xvfb.pid"
export DISPLAY="$DISP"

for _ in $(seq 1 50); do xdpyinfo >/dev/null 2>&1 && break; sleep 0.1; done
xdpyinfo >/dev/null 2>&1 || { echo "FAIL: Xvfb $DISP не поднялся"; cat "$RUN/xvfb.log"; exit 1; }

# 4. AT-SPI: launcher поднимает шину, registryd регистрирует org.a11y.atspi.Registry.
#    Пакет at-spi2-core не содержит org.a11y.atspi.Registry.service, поэтому запускаем явно.
dbus-send --session --dest=org.a11y.Bus --print-reply \
  /org/a11y/bus org.a11y.Bus.GetAddress 2>/dev/null | sed -n 's/.*string "\(.*\)"/AT-SPI bus: \1/p' || true
"$AT_SPI2_CORE/libexec/at-spi2-registryd" >"$RUN/registryd.log" 2>&1 &
echo $! >"$RUN/registryd.pid"
sleep 0.5

# 5. Оконный менеджер.
openbox >"$RUN/openbox.log" 2>&1 &
echo $! >"$RUN/openbox.pid"
sleep 0.5

# 6. Доказательства.
echo "--- xdpyinfo ---"
xdpyinfo | grep -E 'name of display|dimensions|number of screens'
echo "--- screenshot ---"
import -window root "$RUN/root.png"
identify "$RUN/root.png" | sed 's/^/  /'
echo "--- windows ---"
wmctrl -l 2>/dev/null || true
echo "OK: :99 готов"
