# computer-use

MCP-сервер для агента: собственный экран `:99` (Xvfb + openbox + AT-SPI) и
доступ к реальной сессии `:0` (Hyprland через grim/hyprctl/ydotool).
Вдохновлён codex computer-use: агент получает скриншоты, окна, клики, ввод
и дерево доступности как инструменты, а не как «магию».

## Что умеет

16 инструментов (`computer-used tools`):

| Инструмент | `:99` (agent) | `:0` (user) |
|---|---|---|
| `screenshot` | `import -window root` | `grim` (оба монитора) |
| `windows` | `wmctrl -l` | `hyprctl clients` |
| `focus` | `wmctrl -i -a` | `hyprctl dispatch focuswindow` |
| `click` / `drag` / `scroll` | `xdotool` | `ydotool` (uinput) |
| `type` / `key` | `xdotool` | `ydotool` |
| `snapshot` / `find` / `click_ref` / `set_value` | `agent-desktop` (AT-SPI) | — |
| `apps` | `agent-desktop list-apps` (AT-SPI) | — |
| `launch` | запуск программы с окружением `:99` | — |
| `wait_for`, `audit_tail` | оба | оба |

Политика: `:99` — полный доступ; `:0` — по умолчанию `confirm` (запись требует
`confirm: true`), `read` запрещает ввод. Каждый вызов пишется в
`~/.local/state/computer-use/audit.jsonl`.

## Сборка и запуск

```sh
go build -o bin/computer-used ./cmd/computer-used
./bin/computer-used mcp          # stdio, для DSH
./bin/computer-used tools        # список инструментов
./bin/computer-used call windows '{"screen":"user"}'
```

Окружение (все необязательны, значения по умолчанию — как на этом хосте):

| Переменная | Смысл |
|---|---|
| `CU_AGENT_DISPLAY` | дисплей агента, `:99` |
| `CU_AGENT_XDG_RUNTIME_DIR` | `XDG_RUNTIME_DIR` для `:99`, `/run/user/1000/cu99` |
| `CU_USER_MODE` | `read` \| `confirm` \| `full` (по умолчанию `confirm`) |
| `CU_AGENT_MODE` | то же для `:99` (по умолчанию `full`) |
| `CU_AUDIT_PATH` | путь журнала |
| `CU_DISABLE` | `1` — выключить всё |

## Зависимости

Системные пакеты и юниты ставит `nixos-config` (`apps.agent.computerUse`):
Xvfb, openbox, at-spi2-core, xdotool, wmctrl, imagemagick, ydotool, xterm;
юнит `agent-screen` поднимает `:99`, `ydotoold` — приёмник ввода для `:0`.
MCP-движок `agent-desktop` ставит `agent-core` (`~/.agent/bin/agent-desktop`).

Приложения на `:99` запускай через `launch` (или с окружением экрана: `DISPLAY=:99`,
`XDG_RUNTIME_DIR=/run/user/1000/cu99`, `DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/cu99/bus`):
только тогда они регистрируются на шине доступности `:99` и попадают в
`apps`/`snapshot`. У `:99` своя шина доступности `cu99/at-spi/bus_99` — окна `:0`
туда не попадают, а `:0` не видит окна `:99`. Адрес шины сервер спрашивает у
`org.a11y.Bus` на каждом вызове и пингует его; вывод запущенных программ —
`~/.cache/computer-use/launch.log`. Смотреть экран агента глазами: `x11vnc` на
`127.0.0.1:5999` (localhost, без пароля; подключайся VNC-клиентом к `:5999`).

Активация (выполнено на хосте): `sudo nixos-rebuild switch --flake ~/.config/nixos-config#asusfx506hc`,
user-юниты `agent-screen` и `ydotoold` запущены. Чтобы DSH подхватил новую
сборку `computer-used` и `preference: light`, перезапусти `agent-core.service`.
Первый `launch` сразу после старта `agent-screen` может не успеть
зарегистрироваться — повтори через 2–3 с.

## Проверки

```sh
go vet ./... && go test ./...          # unit + протокол MCP
./scripts/spike-99.sh                  # ручной :99 без nix-модуля
```

Документация: `docs/design.md` — архитектура, политика, критерии и журнал.
