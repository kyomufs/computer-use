#!/usr/bin/env bash
# Обёртка спайка: даёт пакеты из nixpkgs, закреплённого во flake NIXOS_FLAKE,
# и запускает scripts/spike-99.sh. Ничего не ставит в систему.
set -euo pipefail

FLAKE="${NIXOS_FLAKE:?set NIXOS_FLAKE to a NixOS flake path or URL}"
LEGACY='p = f.inputs.nixpkgs.legacyPackages.x86_64-linux; in'

EXPR="let f = builtins.getFlake \"$FLAKE\"; $LEGACY [ p.xorgserver p.xorg.xdpyinfo p.openbox p.at-spi2-core p.ydotool p.imagemagick p.xterm p.zenity p.wmctrl p.xdotool p.dbus p.procps ]"
AT_SPI=$(nix build --impure --no-link --print-out-paths --expr \
  "let f = builtins.getFlake \"$FLAKE\"; $LEGACY p.at-spi2-core")

here=$(cd "$(dirname "$0")" && pwd)
if [ "$#" -eq 0 ]; then set -- bash "$here/spike-99.sh"; fi
exec nix shell --impure --expr "$EXPR" -c env AT_SPI2_CORE="$AT_SPI" "$@"
