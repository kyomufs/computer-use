# computer-use

MCP-сервер для агента: собственный экран `:99` (Xvfb + openbox + AT-SPI) и
доступ к реальной сессии `:0` (Hyprland через grim/hyprctl/ydotool).
Вдохновлён codex computer-use: агент получает скриншоты, окна, клики, ввод
и дерево доступности как инструменты, а не как «магию».

## Что умеет

23 инструмента (`computer-used tools`):

| Инструмент | `:99` (agent) | `:0` (user) |
|---|---|---|
| `screenshot` / `window_screenshot` | `import -window root` + PNG-кроп | `grim -o` + PNG-кроп (окно/область/выход) |
| `windows` | `wmctrl` + `_NET_CLIENT_LIST_STACKING` | `hyprctl clients` (`z_source: focus_history`) |
| `displays` / `capabilities` | `xdpyinfo` / JSON возможностей | `hyprctl monitors` / JSON возможностей |
| `focus` / `focus_window` | `wmctrl -i -a` | Hyprland Lua `focuswindow`; выбор по id/title/app |
| `click` / `drag` / `scroll` | `xdotool` | `ydotool` (шаги курсора с обратной связью) |
| `type` / `key` | `xdotool` | `ydotool` (временно US-раскладка, затем возврат) |
| `snapshot` / `find` / `click_ref` / `set_value` | `agent-desktop` (AT-SPI `:99`) | `agent-desktop` (AT-SPI пользовательской сессии) |
| `apps` | `agent-desktop list-apps` | `agent-desktop list-apps` (шина `:0`) |
| `launch` | запуск с env `:99` | `systemd-run --user` в сессии `:0` (fallback `setsid`), `confirm:true` |
| `grant_access` / `revoke_access` | lease на окно или `"*"`-сессию (`screen`, `window_id`, `actions`, `ttl_sec`) | то же (требует `confirm:true`, TTL 1–900 с) |
| `batch` | до 50 write-действий с одним `confirm`/lease, stop-on-error | то же |
| `wait_for`, `audit_tail` | оба | оба |

Скриншоты возвращают PNG, локальный `path` и JSON-метаданные (`source_rect_logical`,
`image_px`, `monitor`, `scale`, `transform`, `occluded`, `occluded_by`). OCR нет:
изображение читает vision-модель (`modlens_readimage`), а координаты для клика
берутся в логической системе `windows`. На `:0` `window_screenshot` возвращает
только видимую часть окна, если оно частично за пределами монитора (например,
scrolling-layout Hyprland); `source_rect_logical` показывает точное пересечение.

С `window_id` у `click`/`drag`/`scroll`/`type`/`key` координаты `x,y` (а у `drag`
`x1,y1,x2,y2`) относительны окну: сервер сам фокусирует окно и проверяет фокус
перед вводом (`FOCUS_FAILED`/`FOCUS_MISMATCH`), точка вне окна — `OUT_OF_BOUNDS`.
`focus_window` принимает ровно один из `window_id`/`title`/`app` (точное совпадение,
затем уникальная подстрока без учёта регистра; иначе `AMBIGUOUS_WINDOW`/
`WINDOW_NOT_FOUND`). На `:0` запись требует `confirm: true`, на `:99` — нет.

Политика: `:99` — полный доступ; `:0` — по умолчанию `confirm` (запись требует
`confirm: true`), `read` запрещает ввод. Каждый вызов пишется в
`~/.local/state/computer-use/audit.jsonl`.

Подтверждение можно выдавать точечно: `grant_access` с `confirm:true` создаёт
lease на окно (или на всю сессию с `window_id:"*"`) со списком действий и TTL
(1–900 с, по умолчанию 60). Write-инструменты принимают `lease_id` вместо
`confirm:true`; lease проверяется по screen/window/action и сроку, `revoke_access`
отзывает его. `read`-режим никогда не обходится lease или confirm. `batch`
выполняет 1–50 write-действий (`focus_window`/`focus`, `click`, `drag`, `scroll`,
`type`, `key`, `click_ref`, `set_value`) последовательно с одним `confirm` или
lease, останавливается на первой ошибке (`BATCH_STOPPED: шаг ...`) и пишет в
аудит `batch_id`/`lease_id` для каждого шага и обёртки.

На `:0` семантические инструменты работают через пользовательскую AT-SPI-шину:
адрес берётся у `org.a11y.Bus` на сессионной шине и пингуется на каждом вызове.
Если приложение не публикует дерево, не найдено или не отвечает, возвращается
компактная JSON-ошибка `A11Y_UNAVAILABLE` или `A11Y_TIMEOUT` с `reason`/`hint`
(например, `snapshot` для `FlClash` без запущенного приложения отвечает
`A11Y_UNAVAILABLE` за ~0.2 с). После такой ошибки агент переходит на
`window_screenshot` → vision/modlens → `click` с `window_id`. OCR нет.

На `:0` `launch` запускает программу через `systemd-run --user --collect` с
окружением пользовательской сессии (`DISPLAY=:0`, `WAYLAND_DISPLAY`,
`HYPRLAND_INSTANCE_SIGNATURE`, `XDG_RUNTIME_DIR`, `DBUS_SESSION_BUS_ADDRESS`,
`XDG_SESSION_TYPE=wayland`, `XDG_CURRENT_DESKTOP=Hyprland`), без shell, и
возвращает JSON `{pid, unit, log}`. Лог пишется в
`~/.cache/computer-use/launch-user.log` (права `600`). Если `systemd-run`
недоступен, сервер явно откатывается на `setsid` (`fallback: true`). Запуск на
`:0` требует `confirm: true`. На `:99` `launch` возвращает `{pid, log}` с логом
`~/.cache/computer-use/launch.log`.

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
| `CU_USER_AT_SPI_ADDRESS` | готовый адрес AT-SPI-шины `:0` (иначе спрашивается у `org.a11y.Bus`) |
| `CU_AGENT_AT_SPI_ADDRESS` | то же для `:99` |
| `CU_USER_MODE` | `read` \| `confirm` \| `full` (по умолчанию `confirm`) |
| `CU_AGENT_MODE` | то же для `:99` (по умолчанию `full`) |
| `CU_AUDIT_PATH` | путь журнала |
| `CU_DISABLE` | `1` — выключить всё |

## Зависимости

Системные пакеты и юниты ставит `nixos-config` (`apps.agent.computerUse`):
Xvfb, openbox, at-spi2-core, xdotool, wmctrl, imagemagick, ydotool, xterm,
tigervnc (`vncviewer` для интерактивного зеркала); юнит `agent-screen` поднимает
`:99`, x11vnc (`127.0.0.1:5999`, localhost, без пароля, ввод разрешён) и
AT-SPI, `ydotoold` — приёмник ввода для `:0`.
MCP-движок `agent-desktop` ставит `agent-core` (`~/.agent/bin/agent-desktop`).

Приложения на `:99` запускай через `launch` (или с окружением экрана: `DISPLAY=:99`,
`XDG_RUNTIME_DIR=/run/user/1000/cu99`, `DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/cu99/bus`):
только тогда они регистрируются на шине доступности `:99` и попадают в
`apps`/`snapshot`. У `:99` своя шина доступности `cu99/at-spi/bus_99` — окна `:0`
туда не попадают, а `:0` не видит окна `:99`. Адрес шины сервер спрашивает у
`org.a11y.Bus` на каждом вызове и пингует его; вывод запущенных программ —
`~/.cache/computer-use/launch.log`. Смотреть экран агента глазами: `x11vnc` на
`127.0.0.1:5999` (localhost, без пароля, интерактивное зеркало — клики и
клавиши уходят в `:99`); в DSH зеркало открывается кнопкой **Agent screen**
рядом с выбором модели (`vncviewer -Shared 127.0.0.1:5999` в окне на `:0`,
нужен пакет `vncviewer` из `tigervnc`). Ввод из окна зеркала идёт в `:99`
одновременно с агентом: не кликай и не печатай в нём, пока агент работает на
этом же экране, и не открывай порт наружу.

Активация (выполнено на хосте): `sudo nixos-rebuild switch --flake ~/.config/nixos-config#asusfx506hc`,
user-юниты `agent-screen` и `ydotoold` запущены. Чтобы DSH подхватил новую
сборку `computer-used` и `preference: light`, перезапусти `agent-core.service`.
Первый `launch` сразу после старта `agent-screen` может не успеть
зарегистрироваться — повтори через 2–3 с.

## Плагин для DSH (`dsh-plugin/`)

`dsh-computer-use` — host + web-client плагин для DeepSeek Harness:

- **Settings → Computer Use**: переключатель *Enable computer use* (при
  выключении запись `mcp-computer-use` выключается через
  `pluginManager.setPluginEnabled`, инструменты `mcp__computer-use__*`
  скрываются из набора агента, кнопка в композере исчезает), статус
  `agent-screen.service`, `ydotoold.service`, сокета `:99`, зеркала
  `127.0.0.1:5999` и сессии `:0`, проверка 16 команд с путями, кнопка
  **Open agent screen window**.
- **Кнопка «Agent screen»** в композере рядом с выбором модели:
  `POST /computer-use/view` открывает `vncviewer` на `:0` (интерактивное окно:
  клики и клавиши уходят в `:99`; при выключенном computer-use вернёт 409).
- **Системный промпт**: секция с правилом «по умолчанию экран агента `:99`;
  `:0` — только для Wayland-native задач или по явной просьбе пользователя»,
  а также про логические координаты и `window_id`-relative ввод,
  `window_screenshot` → vision вместо OCR и `grant_access`/`revoke_access`/`batch`
  (lease, TTL, `read`-deny).
- **ToolMap**: строка `Computer-use (desktop)` с `mcp__computer-use__*`.
- Маршруты (только owner): `GET /computer-use/status`,
  `POST /computer-use/view`.

Установка в профиль DSH:

1. В `~/.agent/agents/dsh/package.json` (шаблон): зависимость
   `dsh-computer-use: github:kyomufs/computer-use#<commit>::path:dsh-plugin`
   (для локальной разработки — `file:/home/kyomufs/projects/computer-use/dsh-plugin`)
   и бандл `dsh-computer-use`.
2. В `cordis.patch.yml.tmpl` — только config-override:
   `- id: computer-use`, `name: dsh-computer-use`, `config: {enabled: true}`.
   Строку с `id: computer-use` в `insert` шаблона добавлять **нельзя**:
   запись вставляет сам бандл, а двойное объявление ломает запись настроек
   (`Configuration for "computer-use" is overridden by a home patch...`).
3. `agent-core profile sync`, `agent-core render`; сверить
   `agent-core plan` и `agent-core profile status` (exit 0).

Особенности реализации:

- `pluginManager.listPlugins()` отдаёт Loader-id вида
  `include:mcp-computer-use`, поэтому запись ищется по
  `patchId === 'mcp-computer-use'` (с откатом на `entryId === 'include:'+id`).
- Слушать `loader/volatile-update` нужно на том же fiber-ctx (`ctx.on`), иначе
  Loader не уведомляет слушателя.
- Вызов `pluginManager.setPluginEnabled()` из обработчика идёт внутри
  HMR-транзакции; плагин выходит из неё через `hmr.executing.exit(...)` (иначе
  `HMR transactions cannot be nested`). На хосте без HMR включение ранее
  выключенной MCP-записи может примениться только после перезапуска DSH.
- `agent-core render` перезаписывает live-конфиг из шаблона (с `.bak-*`);
  после ручных переключений в UI live-конфиг может разойтись с шаблоном —
  тогда `agent-core plan` покажет расхождение.

## Проверки

```sh
go vet ./... && go test ./...          # unit + протокол MCP
./scripts/spike-99.sh                  # ручной :99 без nix-модуля
```

Документация: `docs/design.md` — архитектура, политика, критерии и журнал.
