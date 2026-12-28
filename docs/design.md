# computer-use для Linux — дизайн и план

Статус: черновик, согласование в процессе. Дата: 2026-12-17.

## Цель

Агент (DSH) управляет компьютером через MCP-инструменты, как это делает Codex computer-use:

- **`:99` — экран агента.** Собственный Xvfb + openbox + AT-SPI. Полный доступ: пиксели,
  семантика, ввод. Всё, что ломается, ломается здесь.
- **`:0` — реальный экран пользователя** (Hyprland, Xwayland). Чтение: скриншот всего
  вывода, список окон/воркспейсов. Ввод — только по явному разрешению, через uinput.

## Не цели v1

- Native-Wayland-управление (плагин cua для Hyprland, `CUA_DRIVER_RS_ENABLE_WAYLAND`) —
  experimental, Chromium/Electron не покрывает. Оставлено на потом.
- Фоновый ввод в окна `:0` без фокуса.
- Мультипользовательский режим, удалённый доступ.

## Архитектура

```
DSH ──MCP(stdio)──> computer-used (Go, один бинарь)
                       ├─ policy  (mode, confirm, audit)
                       ├─ backend "agent"  ──MCP(stdio)──> agent-desktop   (:99)
                       └─ backend "user"   ──exec────────> grim/hyprctl/ydotool (:0)
```

Почему так:

| Слой | Выбор | Причина |
|---|---|---|
| Семантика | `agent-desktop` 1.4.1 (уже стоит) | зрелый AT-SPI-снапшот с `@ref`, дисциплина «доставлено/не доставлено», 60 команд |
| Пиксели `:0` | `grim` | работает с Hyprland без плагинов, проверено |
| Окна `:0` | `hyprctl clients/workspaces/dispatch` | единственный авторитетный источник toplevel-ов на Hyprland |
| Ввод `:0` | `ydotool` (uinput) | ядро, не зависит от композитора; `/dev/uinput` уже доступен на запись |
| Ввод `:99` | XTest/AT-SPI внутри agent-desktop | X11-путь, полный |
| Экран `:99` | Xvfb + openbox + своя dbus/AT-SPI | изоляция; своя шина нужна для AT-SPI |

`cua-driver` (PyPI 0.73.7, бинарь `cua-driver mcp`) — опция на потом: его Hyprland-путь
experimental, а Xwayland-путь не даёт ничего сверх нашего.

## Политика доступа

| Экран | Чтение | Ввод | По умолчанию |
|---|---|---|---|
| `:99` | да | да | `full` |
| `:0` | да | по подтверждению | `confirm` |

Режимы: `read` (только чтение), `confirm` (ввод требует `confirm=true` в аргументе),
`full`. Каждое действие пишется в аудит-лог `~/.local/state/computer-use/audit.jsonl`.
Стоп-кран: `computer-used stop` / env `CU_DISABLE=1`.

Точечное подтверждение (v2): `grant_access` с `confirm:true` выдаёт in-memory lease
на окно или `"*"`-сессию (`window_id`, `actions`, `ttl_sec` 1–900, по умолчанию 60);
write-инструменты принимают `lease_id` вместо `confirm:true`, а `Policy.Check`
проверяет screen, window, action и срок. `revoke_access` отзывает lease; `read`
запрещает всё, включая валидный lease и confirm. `batch` выполняет 1–50 write-шагов
с одним верхним `confirm`/lease, без вложенных `confirm`/`lease_id`/launch/batch,
останавливается на первой ошибке (`BATCH_STOPPED`) и пишет в аудит `lease_id` и
`batch_id` для каждого шага и обёртки.

## MCP-инструменты (v1)

| Инструмент | Аргументы | Экраны |
|---|---|---|
| `screenshot` | `screen`, `window?` | оба |
| `windows` | `screen` | оба |
| `focus` | `screen`, `window` | оба |
| `click` | `screen`, `x`, `y`, `button?` | оба |
| `drag` | `screen`, `x1,y1,x2,y2` | оба |
| `scroll` | `screen`, `dx`, `dy` | оба |
| `type` | `screen`, `text` | оба |
| `key` | `screen`, `combo` (например `ctrl+shift+t`) | оба |
| `snapshot` | `screen`, `app?` | `:99` (v1) |
| `find` | `screen`, `role?/name?/text?` | `:99` (v1) |
| `click_ref` | `screen`, `ref` | `:99` (v1) |
| `set_value` | `screen`, `ref`, `value` | `:99` (v1) |
| `wait_for` | `screen`, `text?/window?/ms?` | оба |
| `audit_tail` | `n?` | — |

## v3: OCR (Tesseract) и нативный overlay `:0`

Спека: `docs/specs/computer-use-v3/spec.md` (решения пользователя m05399 —
OCR только Tesseract; m05470 — overlay без Quickshell; m05479 — «давай делай»).
Всего 24 инструмента (`computer-used tools`): к v2 добавлен `ocr`.

### OCR

- Пакет `internal/ocr`: `OCR{bin}` → `ocr.New()`; `Recognize(ctx, meta screen.ScreenshotMeta, lang string) (Result, error)` запускает `tesseract <png> stdout -l <lang> --psm 3 tsv` (таймаут 20 с, `OMP_THREAD_LIMIT=2`; путь `tesseract` из `Bin`, `OCR_BIN` или `PATH`, PNG — `meta.Path`). Ошибки: `OCR_UNAVAILABLE` (тула нет), `OCR_FAILED` (код/пустой/нечитаемый TSV), `INVALID_ARGUMENT`.
- `ParseTSV` берёт только level=5 (слова), склеивает строки/блоки, считает средний confidence, переводит пиксельные bbox в **глобальные логические** `bbox_logical` по `ImagePx` и `SourceRectLogical` с клампом в границы снимка. Результат: `screen`, `engine: "tesseract"`, `lang`, `kind`, `coordinate_space: "logical"`, `path` (PNG), `source_rect_logical`, `image_px`, `display_id`, `monitor`, `window_id`, `scale`, `blocks[].lines[].words[]` (`text`, `confidence`, `bbox_logical`), `text`.
- Инструмент `ocr` (read-only, `screen` обязателен): `window_id` или `region{x,y,w,h}` взаимоисключающие, опционально `display`, `lang` (по умолчанию `rus+eng`). Делает свежий снимок теми же `ScreenshotOptions`, что `screenshot`/`window_screenshot`. Клик по тексту — центр `bbox_logical` без `window_id` (глобальные координаты) либо с вычитанием начала окна.
- Вижн (`readimage`/vision-инструменты профиля, например `vision_describe`) остаётся для картинок и сложной вёрстки; AT-SPI `snapshot`/`find` — приоритетный путь для семантики.

### Overlay на `:0`

- Go-publisher `internal/overlay`: JSON-файл состояния `/run/user/<uid>/computer-use/overlay.json` (`CU_OVERLAY_STATE` переопределяет; `CU_OVERLAY_DISABLE=1` выключает запись). Запись через временный файл (0600) + `rename`, каталог 0700. `State{version:1, seq, active_until_ms, monitor, actions[]}`, `Action{id, kind, monitor, x, y, at_ms, duration_ms}` — координаты **локальные логические координаты монитора** (от левого верхнего угла прямоугольника выхода). TTL плашки 3000 мс от последнего события; халло 500 мс; хранятся последние 32 действия не старше 5 с.
- Хуки в `internal/app`: `overlayActivity("user")` при каждом разрешённом вызове с `screen:"user"` (в `RunTool`); `overlayHalo("user", kind, gx, gy)` для `click` (глобальная точка), `drag` (обе точки), `scroll` (точка). `screen:"agent"` (`:99`) оверлей не трогает; read-вызовы на `:0` тоже продлевают плашку. Точка выбирается по монитору (`displayForPoint`), плашка — на активном/первом выходе (`pickDisplay`).
- C++20-демон `overlay/` (`computer-use-overlay-0.3.0`, `overlay/default.nix`): Wayland client + `wlr-layer-shell-unstable-v1` + `xdg-output-unstable-v1` + `wl_shm` + Cairo/Pango + `nlohmann_json`; без Qt/GTK/Quickshell. Слои: плашка `layer=overlay`, anchor top, `exclusive_zone=0` (уходит под верхний бар Noctalia, по центру монитора, fade/slide 180 мс, пульс точки 1400 мс, текст 13.5 px semibold, Geist→DejaVu Sans fallback); халло — surface 96×96, anchor top/left, margin = x0/y0 (центр − 48), `exclusive_zone=-1` (иначе Hyprland сдвигает вниз на высоту exclusive-зоны верхнего бара), пустой `input-region`, `keyboard_interactivity=none`; цвета `click #8AB4F8`, `drag #C9C7FF`, `scroll #94E2D5`, два кольца с задержкой 110 мс.
- Демон читает state по inotify (каталог) + poll Wayland; без активных поверхностей таймер отключён (0 CPU). Нет Wayland — сообщение и exit 1. Собирается `make -C overlay` или `nix-build ./overlay`; устанавливается systemPackages, user-юнит `computer-use-overlay.service` из `modules/apps/ai/computer-use.nix`.
- На хосте (`asusfx506hc`): `:0` работает под Wayland (`HYPRLAND_INSTANCE_SIGNATURE=11cbc6c577b84ffb1edf4df3fc5b6128c3ae6947_1798153686_457932402`), мониторы `eDP-1 1920x1080@0,0` и `HDMI-A-1 1920x1080@1920,0`.
- `dsh-plugin` 0.2.0 → 0.3.0: `COMMANDS` + `tesseract`, `computer-use-overlay`; статус проверяет `computer-use-overlay.service` (6 проверок, 18 команд); `ROUTING_TEXT` — AT-SPI первым, `ocr` для канвасов/точных `bbox_logical`; ToolMap — строки `Computer-use (desktop)` и `Text on screens (OCR)`.

## Критерии готовности (проверяемые)

1. `computer-used tools/list` → ≥12 инструментов, exit 0.
2. `:99`: через MCP-вызовы открыть xterm, напечатать `echo hi > /tmp/agent-ok`, файл
   существует и содержит `hi`.
3. `:0`: `screenshot user` отдаёт PNG 3840x1080 (eDP-1 + HDMI-A-1 по 1920x1080), свежий
   (меняется при движении на экране).
4. `:0`: `windows user` отдаёт ≥4 окна с классами (`kitty`, `zen`, `code`).
5. `:0` ввод при `mode=read` → `POLICY_DENIED`, запись в аудите.
6. `go vet ./... && go test ./...` → exit 0.
7. nixos-config: `nixos-rebuild build` → exit 0; после switch `systemctl --user is-active
   agent-screen` → `active`; `DISPLAY=:99 xdpyinfo` → 1920x1080.

## Срезы (slices)

| # | Срез | Проверка |
|---|---|---|
| S1 | Спайк `:99` через `nix shell`: Xvfb + openbox + dbus + AT-SPI | `xdpyinfo`, `import -window root`, `agent-desktop snapshot --app xterm` |
| S2 | Спайк `:0`: grim + hyprctl + ydotool | PNG, список окон, печать в фокус |
| S3 | Скелет Go: policy, audit, `screenshot`, `windows` | unit-тесты + смоук на обоих экранах |
| S4 | Ввод: click/drag/scroll/type/key на обоих экранах | смоук `:99` (xterm), `:0` (dry-run в режиме confirm) |
| S5 | MCP-сервер stdio + регистрация в DSH | `tools/list`, реальный вызов агентом |
| S6 | nix-модуль в nixos-config + rebuild | AC 7 |
| S7 | Смоук на живых приложениях | AC 2–4 |

## Журнал проверок

| Дата | Команда | Результат |
|---|---|---|
| 2026-12-17 | `hyprctl monitors` с `XDG_RUNTIME_DIR=/run/user/1000` | exit 0, Hyprland 0.57.2, eDP-1 1920x1080 |
| 2026-12-17 | `grim /tmp/real.png` | exit 0, PNG 1 МБ |
| 2026-12-17 | `DISPLAY=:0 xdotool search --onlyvisible --name .` | 0 окон → приложения Wayland-native |
| 2026-12-17 | `go vet ./... && go test ./... && go build` | exit 0, 16 инструментов, MCP-протокол зелёный |
| 2026-12-17 | живой MCP stdio: initialize, tools/list, screenshot agent, windows user | 14 tools, content `['text','image']`, isError false |
| 2026-12-17 | `:99` end-to-end: focus xterm → type `echo hi > /tmp/agent-ok` → key Return | `/tmp/agent-ok` = `hi` (AC 2) |
| 2026-12-17 | `agent-core doctor` после регистрации MCP | `mcp-computer-use 14 ok`, exit 0 (на момент проверки было 14) |
| 2026-12-17 | nixos-config: `./tools/ch/ch` + `nixos-rebuild build --flake .#asusfx506hc` | ИТОГ: OK, toplevel собран, юниты `agent-screen`/`ydotoold` в `default.target.wants` |
| 2026-12-17 | собранный `agent-screen` вручную: `XDG_RUNTIME_DIR=/run/user/1000` | `:99` 1920x1080, `screenshot` 390 байт |
| 2026-12-17 | `launch` zenity → `apps` → `snapshot --app zenity` → `set_value` → `key Return` | окно на шине `.zenity-wrapped`, дерево с `@ref`, значение `привет :99` записано, Return закрыл окно |
| 2026-12-17 | `gofmt -l`, `go vet ./... && go test ./... && go build` | пусто, exit 0, 16 инструментов |
| 2026-12-17 | утечка `:0` в `apps agent` (`.quickshell-wrapped`): скрипт поднимал dbus-daemon до `XDG_RUNTIME_DIR=$run` и без `DISPLAY=:99` → a11y-лаунчер сел на `/run/user/1000/at-spi/bus_0` | фикс: env перед dbus-daemon; `semanticEnv()` спрашивает адрес шины и пингует его на каждом вызове |
| 2026-12-17 | `./tools/ch/ch` + `nixos-rebuild switch --flake .#asusfx506hc` | ИТОГ: OK, exit 0; юниты `agent-screen`/`ydotoold` active, сокеты `cu99/bus` и `cu99/at-spi/bus_99` на месте |
| 2026-12-17 | на развёрнутом юните: `apps agent` → `[]`; `launch` zenity → `apps` (`.zenity-wrapped`) → `snapshot` → `set_value` «test :99» → `key Return` | проходит; первый `launch` сразу после старта юнита может не успеть зарегистрироваться — повторить через 2–3 с |
| 2026-12-17 | `agent-core profile status` после чистки шаблона | «профиль и шаблон совпадают», status 18/0/0, doctor 16 ok |
| 2026-12-17 | x11vnc в `agent-screen`: `127.0.0.1:5999` (localhost-only, `-nopw`, env без WAYLAND_*) | `ss`: LISTEN 127.0.0.1:5999; юнит active, `launch` zenity → `.zenity-wrapped` → `snapshot` ok |
| 2026-12-23 | плагин `dsh-computer-use`: `node --check index.js client.js` | exit 0 |
| 2026-12-23 | unit-тест host-плагина (секция промпта, guard, статус, маршруты, toggle) | ok |
| 2026-12-23 | temp DSH `:3099` + Playwright: Settings → Computer Use toggle OFF → ON | OFF: `mcp-computer-use` enabled:false, бейдж disabled, кнопка в композере скрыта, `POST /computer-use/view` 409; ON: enabled:true, кнопка снова видна; `GET /computer-use/status` 200, checks 5/5, commands 16; ToolMap содержит `Computer-use (desktop)`; кнопка «Open agent screen window» открыла `vncviewer` (pid 53122) |
| 2026-12-23 | `agent-core profile sync` + `agent-core render` + `agent-core plan` / `profile status` | render exit 0 (бэкап `.bak-1798050366`), plan exit 0 «изменений нет», profile status exit 0 |
| 2026-12-23 | nixos-config: `./tools/ch/ch index`, `ch`, `ch --full`, `nixos-rebuild build --flake .#asusfx506hc --option substituters cache.nixos.org` | exit 0; юнит `agent-screen` получил `-viewonly` в модуле, system-профиль переключён (`vncviewer` в `/run/current-system/sw/bin`) |
| 2026-12-23 | `home-manager-kyomufs.service` при switch | упал: дрейф `~/.config/user-dirs.dirs` (XDG_PROJECTS_DIR=`$HOME/projects` vs HM `~/Projects`); вне задачи, не правилось; агентский `agent-screen` остался старым до фикса HM |
| 2026-12-24 | зеркало :99 интерактивное: снят `-viewonly` у x11vnc и `-ViewOnly` у vncviewer; `./tools/ch/ch` | exit 0, ИТОГ: OK; nixos-config commit 808f07b в main (9fd8d84) |
| 2026-12-24 | `nixos-rebuild build/switch --flake ~/.config/nixos-config#asusfx506hc --option substitute false` | exit 0, ревизия `9fd8d84`, HM и `agent-screen` active, x11vnc `-display :99 -rfbport 5999 -localhost -forever -shared -nopw -quiet -noxdamage`, `failed` пусто |
| 2026-12-24 | RFB 3.8 клиент к `127.0.0.1:5999`: PointerEvent + KeyEvent `a` + Return в xterm на :99 | файл `/tmp/vnc-test` стал `a` → ввод через зеркало доходит |
| 2026-12-24 | `vncviewer -Shared 127.0.0.1:5999` с env сессии :0 | окно `asusfx506hc:99 - TigerVNC` (Vncviewer) на :0, workspace 4, pid 68696 |
| 2026-12-24 | e2e через живое окно vncviewer на :0: клик + type + Return → xterm на :99 | файл-приёмник изменился с `ready` на введённую строку → клики и клавиши из окна доходят до :99 |
| 2026-12-24 | найдено вне задачи: `computer-used click` на :0 (`ydotool mousemove -a -x 410 -y 290`) | указатель Hyprland оказался в (821,581) ≈ 2×; `type` на русской раскладке :0 даёт кириллицу; координаты/раскладку user-ввода нужно чинить отдельно |

## Регистрация в DSH

- `~/.agent/manifest/tools.yaml`: `computer-use` (`kind: link` →
  `~/projects/computer-use/bin/computer-used`, `mcp: true`).
- `~/.agent/agents/dsh/cordis.patch.yml.tmpl`: блок `mcp-computer-use`
  (stdio, `computer-used mcp`, `toolLoading: on-demand`).
- Применить: `agent-core sync` (render + симлинк в `~/.agent/bin`), проверить
  `agent-core doctor`, перезапустить сервис DSH.
- Инструменты: `apps` (список приложений на шине доступности) и `launch`
  (запуск программы на `:99` с окружением экрана; без него приложение не
  регистрируется на `bus_99`, и `snapshot` его не видит; на `:0` — через
  `systemd-run --user` в пользовательской сессии с env `:0`, см. README).

- Плагин `dsh-computer-use` (`dsh-plugin/`): в шаблоне профиля — только
  config-override `id: computer-use`; саму запись вставляет бандл
  `dsh-computer-use` (`~/.agent/agents/dsh/package.json`). `agent-core profile
  sync` + `agent-core render`. Клиент: Settings → Computer Use + кнопка
  «Agent screen» в `conversation.input.right`; host: `systemPrompt.section`,
  `tools.guard`, `pluginManager.setPluginEnabled` (через
  `hmr.executing.exit`), маршруты `/computer-use/status` и
  `/computer-use/view`.
- ToolMap: строка `Computer-use (desktop)` → `mcp__computer-use__*`.

| 2026-12-24 | S1–S2 v2: `displays`/`capabilities`, расширенные окна/дисплеи, `ScreenshotOptions`/`ScreenshotMeta`, Go-кроп PNG, `window_screenshot` | `go test ./...`, `go vet ./...` exit 0; `./scripts/e2e-99.sh` exit 0; всего 20 тулов |
| 2026-12-25 | S3 v2: `focus_window`/`WindowSelector`, проверка фокуса, мьютекс ввода, window-relative `click/drag/scroll/type/key` | `gofmt -l .` пусто, `go test ./...` exit 0, `go vet ./...` exit 0; `./scripts/e2e-99.sh` ×3 exit 0 |
| 2026-12-25 | S3 на `:0`: калибровка `ydotool`: 20 px ≈1×, 100 px ≈1.2×, 200–300 px ≈1.6–1.8×; `MovePointer` ограничен шагом 25 px + обратная связь по `hyprctl cursorpos` | `e2e-user`: click попал в `(363,79)` ±1 |
| 2026-12-25 | S3 на `:0`: русская раскладка (`abc123` → `фис123`); `withUSLayout` переключает клавиатуры через `hyprctl switchxkblayout` и возвращает исходную | `TestUSLayoutSwitches` ok; `e2e-user` раскладка восстановлена |
| 2026-12-25 | `./scripts/e2e-user.sh` ×2 (фокус title/app/id, type/key в окно после смены фокуса, click, window_screenshot 323x1021 = пересечение частично видимого окна с монитором, ошибки, cleanup) | exit 0 ×2 |
| 2026-12-25 | S4 v2: общий слой `semanticSession` (`internal/screen/semantic.go`) для `:99` и `:0`; `User` использует сессионную шину и `org.a11y.Bus.GetAddress`; `Apps/Snapshot/Find/ClickRef/SetValue` на `:0`; ошибки `A11Y_UNAVAILABLE`/`A11Y_TIMEOUT` — компактный JSON с `reason`/`hint` | `gofmt -l .` пусто, `go test ./...` exit 0, `go vet ./...` exit 0; `e2e-user` exit 0 (capabilities a11y/apps, apps=5, snapshot Throne 174 refs, NoSuchApp→`A11Y_UNAVAILABLE`); `e2e-99` exit 0 |
| 2026-12-25 | S5 v2: `User.Launch` (`internal/screen/launch.go`): `systemd-run --user --collect` с env сессии `:0`, лог `launch-user.log`, fallback `setsid`; `Agent.Launch` возвращает `LaunchResult`; `launch` в app для `:0`/`:99` отдаёт структурированный JSON (`pid/unit/log`), на `:0` требует `confirm:true`; `User.Capabilities` показывает `launch:true` | `gofmt -l .` пусто, `go test ./...` exit 0, `go vet ./...` exit 0; `e2e-user` exit 0 (launch env/окно/лог/остановка + S4/S3); `e2e-99` exit 0 (парсинг нового JSON launch) |
| 2026-12-25 | S6 v2: lease/batch (`internal/policy/lease.go`, `Policy.Check`, `internal/app/access.go`): `grant_access`/`revoke_access` (окно или `"*"`, whitelist действий, TTL 1–900 с), `lease_id` в write-тулах, `batch` 1–50 шагов со stop-on-error и per-action аудитом `lease_id`/`batch_id`; `read` не обходится; всего 23 тула | `gofmt -l .` пусто, `go test ./...` exit 0 (policy/lease, app/access, audit, mcp), `go vet ./...` exit 0; `./scripts/e2e-user.sh` exit 0 (MCP lease/revoke/TTL/session/batch/валидация/read-deny/аудит, плюс S5/S4/S3); `./scripts/e2e-99.sh` exit 0 |
| 2026-12-25 | S7 v2: `dsh-plugin` 0.2.0 и README синхронизированы с контрактом v2; коммит `ad73fce` и тег `v0.2.0` в `origin`; `~/.agent`: manifest `computer-use` `v0.2.0`, pin плагина `ad73fce6::path:dsh-plugin`, шаблон-комментарий 23 тула, коммит `62c28c0`; `agent-core sync` + `profile sync --force`; установлен `~/.agent/tools/computer-use/v0.2.0/bin/computer-used` (симлинк `~/.agent/bin/computer-used`) | `node --check` ok; `agent-core doctor`: `mcp-computer-use 23 ok`; `plan`/`profile status` exit 0; оба e2e против установленного бинаря exit 0; живой DSH ещё требует перезапуска `agent-core.service` |
| 2026-12-25 | S1–S2 v3: `internal/ocr` (Tesseract TSV → логические bbox), 24-й тул `ocr` (read-only, 20 с таймаут, `OMP_THREAD_LIMIT=2`, `--psm 3`), `internal/overlay` state publisher + хуки `RunTool`/`batch`/click/drag/scroll, `CU_OVERLAY_STATE`/`CU_OVERLAY_DISABLE` | `go test ./...` exit 0; coverage: `internal/ocr` 82.1%, `internal/overlay` 88.5%, `internal/app` 76.9%; `go vet ./...` exit 0 |
| 2026-12-25 | S3 v3: C++20 overlay (`overlay/src/main.cpp` ~1100 строк: Wayland layer-shell, xdg-output, wl_shm, Cairo/Pango, inotify+poll, плашка и халло), `overlay/default.nix` + `Makefile` | `cd overlay && nix-build --no-out-link` → `/nix/store/vxigy6r3jh6wh6bgmkb70nl4lxj1q3mw-computer-use-overlay-0.3.0` exit 0; live :0: плашка/халло видны (пиксельные центры click/drag/scroll совпадают), idle 0 CPU, без Wayland exit 1 |
| 2026-12-25 | S4 v3: `dsh-plugin` 0.3.0 (OCR/overlay checks, 18 команд, ROUTING), ToolMap (OCR строка), README/design/plugin README, `scripts/e2e-ocr.sh` + overlay-проверки в `e2e-user.sh` | `go vet ./...`/`go test ./...` exit 0, `gofmt -l .` пусто; `node --check` ok; `e2e-99` exit 0; `e2e-user` exit 0; `e2e-ocr` (tesseract 5.5.4 eng+rus из nix store) exit 0; `bash -n` ok; `nix-build ./overlay --no-out-link` exit 0 |
| 2026-12-25 | S1–S3 v4: `internal/record` (Manager/Start/Stop/List, lock, SIGINT→SIGKILL, state.json, recording.json), `internal/screen/record.go` (Agent xwd+ffmpeg 10 fps, User wf-recorder 30 fps, monitor/region/audio, timeout), `internal/app/record.go` (25-й тул `record`, policy confirm :0, аудит recording_id/path), MCP/CLI 25 tools | `gofmt -l .` пусто, `go vet ./...` exit 0, `go test ./...` exit 0; `e2e-record.sh` exit 0 |
| 2026-12-25 | S4 v4: C++ overlay 0.4.0 REC-плашка (`computer-use-overlay-rec`, inotify `recording.json`, throttle 250 мс после busy-loop 84% CPU, pulse-точка, тёмная капсула), `overlay/default.nix` 0.4.0 | `cd overlay && nix-build` exit 0 → `/nix/store/qjc8pl9dqjjm1ajmkmqmmk6b3xn2852f-computer-use-overlay-0.4.0`; live :0 REC 158x56+1750+41 OCR `REC 00:01 · :0`; idle CPU ok |
| 2026-12-25 | S5 v4: плагин 0.4.0 (22 команды, record/ffmpeg/xwd/wf-recorder/timeout, ROUTING record, ToolMap `Screen recording (MP4)`), NixOS-модуль + ffmpeg/xwd/wf-recorder, README, `scripts/e2e-record.sh` (REC через hyprctl layers + OCR), spec/design | `go test ./...` exit 0; `e2e-record.sh` exit 0 (все шаги :99/:0/REC/ошибки); `nixos-rebuild build --flake .#asusfx506hc` exit 0; commit `1a7c586`, tag/push `v0.4.0`; `~/.agent` commit `4d45dc5`, sync/profile sync --force, `plan`/`profile status` exit 0, doctor `mcp-computer-use 25 ok`; deployed e2e-record exit 0 |
| 2026-12-25 | Fix v0.4.1 по чистому тесту текстового агента: `windows` добавляет `on_active_workspace`/`on_screen` и уточняет геометрию через `xdotool getwindowgeometry`; `screenshot` с `window_id` на `:99` снимает окно напрямую и даёт `WINDOW_NOT_VISIBLE` для скрытого WS; `ocr` compact `lines[]` по умолчанию (`detail:"full"` — blocks/words), полноэкранный маршрут для текстовых моделей в промпте | `go test ./...` exit 0; `e2e-ocr.sh` exit 0; live :99: скрытый Chromium `on_screen:false`→`WINDOW_NOT_VISIBLE`, xterm rect `{41,82,1044,274}`, compact OCR 3 строки, OCR окна точен |
| 2026-12-25 | Fix v0.4.2: исправлена ошибка формулировки промпта — `modlens_read_image` разрешён и текстовым моделям (ModLens использует собственную vision-модель); `ocr` — для текста и координат, откат на `ocr` при зависании/недоступности ModLens | `node --check dsh-plugin/index.js` ok; тесты не менялись (промпт/доки); деплой v0.4.2 |
| 2026-12-25 | Fix v0.4.3 (P1–P3): `internal/screen/record.go` — захват `xwd` по абсолютным меткам `date +%s%N` (`PERIOD_NS=1e9/fps`), без ложной скорости кадров; `internal/screen/user.go` — `pointerStep` демпфирует шаг вдвое против ускорения Hyprland, `movePointer` для тестов; `internal/version.Version=0.4.3` в CLI/MCP, синхронизированы plugin/overlay/README; P4 (lease в CLI) не менялся | `gofmt -l .` пусто, `go vet ./...`/`go test ./...` exit 0; live `:99` record fps=15 duration_sec=3 → 45 кадров, 3.000000 с; live `:0` click 4 цели на ws5 → ok 150–417 мс, cursor ±1 px; CLI/MCP `0.4.3`; `node --check` ok; деплой не выполнялся |
| 2026-12-25 | Fix REC-hang: `internal/record/record.go` — после `cmd.Wait()` горутина `finalizeExited` финализирует запись и `recording.json`; `Manager.Start` запускает отцепленный `computer-used __record-watch <pid> <dir> <overlay>` для одноразового CLI; `cmd/computer-used/main.go` — скрытый режим watcher; регрессионный тест `TestAutoFinalizeIndicatorWithoutManagerCall` | `go test ./internal/record ./internal/app ./internal/mcp` exit 0; live CLI agent fps=15 duration_sec=2 → через 3.5 с без вызовов `record` `recording.json` `active:false`, state `completed`, 30 кадров/2.000 с, watcher завершился; деплой не выполнялся |
| 2026-12-25 | Release v0.4.3: коммит `58a316d`, tag `v0.4.3` push; `~/.agent` manifest `v0.4.3`, pin плагина `58a316d::path:dsh-plugin`; `agent-core sync`, `profile sync --force` | `sync`/`profile sync --force` exit 0, `plan`/`profile status`/`status` exit 0, `doctor --only mcp-computer-use` `25 ok`, `bin/computer-used version` `0.4.3`; live deployed запись `duration_sec=1` → `recording.json active:false` сама, state `completed` (3117 B), watcher завершился; для работающего DSH нужен перезапуск `agent-core.service` |
| 2026-12-28 | UI-релиз рамки фокуса «Aurora Glass Ring» (`overlay/src/main.cpp`): вместо 4 угловатых полос — 8 фрагментов (4 угла 40×40 + 4 полосы 24 px, total ~142k px вместо 2.07M), скруглённая кромка inset 10 px / radius 24 px с градиентом голубой → лаванда → мята, 8-слойное свечение, тёмная подложка, внутренний блик; пульс 4.2 с, fade-in 240 мс / fade-out 360 мс, boost 260 мс; арт кэшируется на кадр, на каждом кадре только масштабирование альфы; добавлен `wl_surface_frame` callback для синхронизации с vblank + тайм-гейт `kFrameMs=16` для плашки/хало (до этого wake-loop перерисовывал плашку на каждом событии буфера и жрал ~80–98% ядра); `kVersion` 0.4.3 | `cd overlay && nix-build .` exit 0 → `/nix/store/kp15fs0gim3bj9sisw9kzs3k9gg8vqbk-computer-use-overlay-0.4.3`; live `systemd` active, `hyprctl layers` = 8 surfaces `computer-use-overlay-frame`; pixel profile: кромка x/y=9–10 (peak diff 129–143), внутренний aura до 17 px, диагональ угла i=16–17, швы x=36..44 / y=36..44 непрерывны; CPU в активной фазе 25 тиков за 3 с (~8% ядра), idle 0; `--version` 0.4.3; `nixos-rebuild`/manifest не менялись |
