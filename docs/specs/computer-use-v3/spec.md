---
id: computer-use-v3
class: T3
status: doing
updated: 2026-12-25
scope_paths: internal/ocr/**, internal/overlay/**, internal/app/**, overlay/**, dsh-plugin/**, scripts/**, docs/**, README.md
---

# computer-use v3 — OCR (Tesseract) и нативный overlay :0

## Problem

Агент читает UI через AT-SPI и vision-модель, но для точного текста на скриншоте
(Flutter/FlClash, канвасы, игры, произвольные окна) нет дешёвого локального OCR.
Пользователь также не видит, когда агент работает на реальном экране `:0`; нужен
красивый индикатор «ПК используется агентом» и подсветка кликов. Quickshell
отклонён пользователем как слишком тяжёлая зависимость.

## Goal

Добавить read-only инструмент `ocr` на Tesseract (rus+eng, bbox в логических
координатах) и лёгкий нативный оверлей на `:0`: плашка сверху по центру и
клик-халло в точках действий. Оверлей — отдельный C++20 бинарь на Cairo/Pango +
Wayland (`zwlr_layer_shell_v1`, `wl_shm`), без Qt/GTK/Quickshell. События пишет
Go-пакет `internal/overlay` в state-файл с TTL.

## Out of scope

- Второй аппаратный курсор/независимый seat на `:0` (Cua Hyprland plugin) — только
  визуальный слой поверх существующего курсора.
- Кнопка Stop/отзыв доступа из плашки — следующий шаг; сейчас плашка информационная,
  клики проходят насквозь.
- OCR поверх AT-SPI или альтернативные движки (RapidOCR/Paddle/Surya) — только
  Tesseract.
- Постоянная история действий, настройки оверлея в DSH UI, локализация плашки.
- Маскирование секретов в `audit.jsonl`.
- Изменение контракта существующих 23 инструментов.

## Acceptance

- AC-1 (OCR): `ocr` — 24-й инструмент, read-only (`Write:false`), параметры
  `screen`, взаимоисключающие `window_id` / `region{x,y,w,h}` (и `display`),
  опциональный `lang` (default `rus+eng`, валидные символы `[A-Za-z0-9_+]+`).
  Снимает экран существующим `Screenshot`, запускает `tesseract <png> stdout -l
  <lang> --psm 3 tsv`; возвращает JSON: `text`, `blocks[].lines[].words[]` с
  `bbox_logical` (глобальные логические координаты), `confidence`, `source_rect_logical`,
  `image_px`, `path`, `monitor/window_id` (если есть), `engine:"tesseract"`.
  Нет `tesseract` → `OCR_UNAVAILABLE`; ошибка движка → `OCR_FAILED`; пустой
  результат — валидный `text:""`, `blocks:[]`.
  check: `go test ./internal/ocr ./internal/app ./internal/mcp` (exit 0).
- AC-2 (события оверлея): каждый разрешённый вызов инструмента с `screen:"user"`
  обновляет state-файл `overlay.json` (`active_until_ms` TTL 3000 мс, `seq`,
  `monitor`); `click`/`drag`/`scroll` с известной точкой добавляют `actions[]`
  (id, kind, monitor, локальные x/y, at_ms, duration_ms=500) и продлевают TTL.
  `click` без `window_id` и с `window_id` даёт глобальную→локальную точку монитора;
  `drag` — две точки; `batch` продлевает TTL на каждом шаге. Ошибки записи
  оверлея не ломают инструмент; `CU_OVERLAY_DISABLE=1` отключает запись; для
  `screen:"agent"` state не меняется.
  check: `go test ./internal/overlay ./internal/app` (exit 0).
- AC-3 (C++ оверлей): `overlay/` собирается в бинарь `computer-use-overlay`;
  подключается к `WAYLAND_DISPLAY` на `:0`, через `zwlr_layer_shell_v1` создаёт
  layer-surface в `OVERLAY` с пустым input-region и `keyboard_interactivity=none`;
  читает state через inotify; плашка — компактная поверхность сверху по центру
  (тёмная капсула, рамка, тень, акцентная пульсирующая точка, Pango-текст
  «Computer Use — agent is controlling the PC», fade/slide 180 мс); халло — отдельные
  маленькие поверхности в точках действий (2 расходящихся кольца, ~500 мс) на
  нужном `wl_output` (через `xdg-output` name/logical size); рамка фокуса —
  скруглённая авроровая кромка (inset 10 px, radius 24 px, градиент голубой →
  лаванда → мята, многослойное свечение) на активном мониторе
  (`computer-use-overlay-frame`: 4 угла 40×40 + 4 полосы 24 px, без швов,
  `exclusive_zone=-1`); 8-фрагментный рендер кэширует арт и масштабирует альфу,
  анимация ждёт vblank через frame-callback (fade-in 240 мс / fade-out 360 мс,
  пульс 4.2 с, вспышка на новом `seq`); в idle процесс не
  рисует и спит на poll Wayland/inotify; при недоступном Wayland завершается с
  понятной ошибкой, systemd перезапускает.
  check: `nix-build ./overlay` (exit 0); live-запуск на `:0` + скриншоты `:0`,
  на которых видны плашка и халло.
- AC-4 (контракт и деплой): `dsh-plugin` 0.3.0: `COMMANDS` содержит `ocr`,
  `ROUTING_TEXT` упоминает `ocr` (сначала AT-SPI, потом OCR, разметка bbox),
  ToolMap и README обновлены; `README.md`, `docs/design.md`,
  `dsh-plugin/README.md` синхронизированы; `computer-used tools` → 24;
  nixos-config: `tesseract` (+ `tesseractLanguages` eng+rus) в
  `modules/apps/ai/computer-use.nix`, user-сервис `computer-use-overlay.service`
  (бинарь из `~/.agent/bin/computer-use-overlay`); `~/.agent` manifest →
  `v0.3.0` с overlay binary и новым pinned SHA плагина; e2e `:99`/`:0` зелёные;
  проверка в живом DSH после перезапуска.
  check: `go vet ./... && go test ./... && test -z "$(gofmt -l .)"`; `./scripts/e2e-99.sh`;
  `./scripts/e2e-user.sh`; `nixos-rebuild build --flake .#asusfx506hc`; live e2e.

## Plan

| # | Step (tracer bullet) | Files | Check | Blocked by |
| --- | --- | --- | --- | --- |
| S1 | Tesseract OCR: парсер TSV + преобразование bbox image→logical, запуск `tesseract` с таймаутом/ошибками, тесты; тул `ocr` (24-й) в `baseTools`, обновить тесты MCP на 24 и `ocr` | `internal/ocr/ocr.go`, `parse.go`, `*_test.go`; `internal/app/app.go`; `internal/mcp/server_test.go` | `go test ./internal/ocr ./internal/app ./internal/mcp` | — |
| S2 | Go publisher состояния: `State/Action`, TTL, атомарная запись, `App.Overlay`; хуки `RunTool`/`batchTool`/`click`/`drag`/`scroll`; `screen:"agent"` игнор; тесты | `internal/overlay/state.go`, `state_test.go`; `internal/app/app.go`, `access.go`, тесты | `go test ./internal/overlay ./internal/app ./...` | — |
| S3 | C++20 оверлей: state JSON reader (nlohmann), Wayland+layer-shell+wl_shm+xdg-output, SHM/Cairo/Pango рендер плашки и халло, анимации, inotify/poll loop, Nix-пакет `overlay/default.nix` | `overlay/CMakeLists.txt` (или Makefile), `overlay/default.nix`, `overlay/src/*` | `nix-build ./overlay`; live-запуск и скриншоты :0 | S2 |
| S4 | Контракт, документация, e2e: plugin 0.3.0/COMMANDS/ROUTING/README, ToolMap, README/design, `scripts/e2e-ocr.sh` и проверка overlay state в e2e-user | `dsh-plugin/*`, `README.md`, `docs/design.md`, `scripts/*` | `go vet ./... && go test ./... && test -z "$(gofmt -l .)"`; e2e-99; e2e-user; e2e-ocr | S1–S3 |
| S5 | Деплой: собрать `bin/computer-used`+overlay; `~/.agent` manifest `v0.3.0` (thur binary) и pinned плагин; nixos-config tesseract+langs+overlay service; `ch`/build/switch; перезапуск DSH/overlay; live OCR и скриншоты плашки/халло | `~/.agent/manifest/tools.yaml`, `~/.agent/agents/dsh/*`, `~/.config/nixos-config/modules/apps/ai/computer-use.nix` | `nixos-rebuild build`/`switch`; live `computer-used ocr`; скрин :0 с плашкой/халло | S4 |

## Decisions

- **OCR только Tesseract** — выбор пользователя (m05399): системный бинарь, eng+rus,
  без Python/ML-рантайма; RapidOCR/Paddle/Surya вне объёма.
- **Оверлей без Quickshell** — выбор пользователя (m05470, m05479): C++20 +
  Cairo/Pango + прямой Wayland layer-shell; один маленький бинарь, системные
  библиотеки; отрисовка в `wl_shm`, никакого Qt/GTK/JS.
- **События через state-файл с TTL, а не IPC** — оверлей не зависит от жизни
  MCP-процесса: запись атомарная, читатель следит inotify, при отсутствии событий
  плашка гаснет по TTL; проще тестировать (unit на JSON), нет демона-посредника.
- **Плашка на всех разрешённых вызовах `screen:"user"` (read+write)** — TTL 3 с;
  халло только для действий с координатами; если пользователь захочет иначе —
  меняется в одном месте publisher/hooks. Reason: пользователь не выбрал
  read-vs-write, выбран безопасный заметный дефолт.
- **Координаты в state — локальные логические координаты монитора** (x/y от
  левого верхнего угла `wl_output`), монитор — по имени Hyprland (`DP-1`), которое
  совпадает с `xdg-output` name; Go переводит глобальные `GlobalPoint` в
  локальные через `Displays()`.
- **Плашка и каждое халло — отдельные маленькие layer-surface**, а не один
  полноэкранный буфер: память/CPU минимальны, input-region пустой, окна не
  двигаются (`exclusive_zone=0`), compositor сам выводит поверх окон.
- **OCR-тул read-only** — снимок+распознавание не меняют состояние `:0`, не требуют
  confirm/lease; в `batch` не входит (не write).

## Risks and rollback

| Risk | Signal | Mitigation |
| --- | --- | --- |
| Tesseract rus отсутствует или плохое качество | `tesseract` ошибка `Failed loading language 'rus'` / пустой текст | Nix `tesseractLanguages = tesseractLanguages // { rus = ...; }`/`tesseract` в systemPackages; проверить `tesseract --list-langs`; вернуть `OCR_FAILED` с stderr и hint |
| Wayland-соединение/слой не поднимается в user service | процесс exit 1, `wl_display_connect failed` | systemd `Restart=on-failure`; понятный stderr; fallback не нужен — инструмент не зависит от оверлея |
| Имена мониторов Hyprland ≠ wl_output name | оверлей не находит output для action | использовать `xdg-output` name (то же, что `hyprctl monitors`), fallback на focused/first output; проверить live |
| Шрифт/иконки на плашке не совпадают с темой | визуально чужеродная плашка | использовать Pango/system font, аккуратная палитра; после скриншотов поправить |
| Оверлей ест CPU в idle или мешает кликам | CPU-график/клики не доходят | пустой input-region; frame-callback только при анимации; poll Wayland+inotify без busy-loop; проверить `ps`/клики |
| nixos-config содержит чужие незакоммиченные файлы | `git status` показывает `ayugram.nix`, `zenbrowser.nix`, `_rules.nix`, `portal.nix` | не трогать их; менять только `modules/apps/ai/computer-use.nix`; build/switch только по согласованию/после проверки |
| Tesseract-вывод содержит чувствительные данные в ответе | текст на экране попадает в ответ модели | OCR только по явному вызову агента, не автоматически; аудит аргументов не меняется (найденное ранее — отдельно) |

## Status

### Done (verified)

| What | Evidence |
| --- | --- |
| План v3 записан | `docs/specs/computer-use-v3/spec.md` |
| S1 OCR | `internal/ocr/{ocr,parse}.go`, `*_test.go`, `internal/app/ocr_test.go`, `internal/mcp/server_test.go` (24 тула); `go test ./internal/ocr ./internal/app ./internal/mcp` exit 0 |
| S2 overlay publisher | `internal/overlay/state.go`, `state_test.go`, `internal/app/overlay.go`, `overlay_test.go`, хуки в `app.go`/`access.go`; `go test ./...` exit 0; e2e-user проверяет `CU_OVERLAY_STATE` (click/scroll/read, agent не трогает) exit 0 |
| S3 C++ overlay | `overlay/{Makefile,default.nix,src/main.cpp}`; `nix-build ./overlay --no-out-link` → `/nix/store/vxigy6r3jh6wh6bgmkb70nl4lxj1q3mw-computer-use-overlay-0.3.0` exit 0; live-пиксели на `:0`: плашка + халло click/drag/scroll с центрами в точках, idle 0 CPU, без Wayland exit 1 |
| S4 контракт/доки/e2e | `dsh-plugin` 0.3.0 (`COMMANDS` 18, checks 6), ToolMap, README/design, `scripts/e2e-ocr.sh`; `gofmt -l .` пусто, `go vet ./...`/`go test ./...` exit 0, `node --check` ok; `e2e-99` exit 0; `e2e-user` exit 0; `e2e-ocr` с tesseract 5.5.4 eng+rus (nix store) exit 0 |

### Doing
- S5: деплой v0.3.0 (`~/.agent` manifest/overlay/плагин, nixos-config tesseract + unit, switch, живой DSH, live OCR и скриншоты).

### Next
- S5: коммит/тег `v0.3.0` → `~/.agent` manifest `v0.3.0` + `kind: link` overlay + pin SHA; `agent-core sync`; `nixos-config`: tesseract eng+rus + `computer-use-overlay.service`; `ch`/build/switch; перезапуск `agent-core.service`; live-проверка OCR/оверлея/DSH.

### Blocked
- Нет.

## Found (not fixed)

| file:line | symptom | risk | where |
| --- | --- | --- | --- |
| `internal/app/app.go:124-130` | `audit()` пишет `type.text`/`set_value.value` без редакции | секреты в журнале | вне scope v3 |

## Research

| claim | source | date | version | confidence |
| --- | --- | --- | --- | --- |
| Tesseract CLI `tsv` вывод содержит колонки level/page/block/par/line/word/left/top/width/height/conf/text | https://tesseract-ocr.github.io/tessdoc/Command-Line-Usage.html | 2026-12-25 | 5.5.4 (nixpkgs) | high |
| `zwlr_layer_shell_v1` из wlr-protocols; слой OVERLAY, input_region, keyboard_interactivity NONE | https://github.com/swaywm/wlr-protocols/blob/master/unstable/wlr-layer-shell-unstable-v1.xml | 2026-12-25 | 0-unstable-2022-09-05 (nixpkgs) | high |
| `xdg-output-unstable-v1` даёт name/logical_position/logical_size для wl_output | https://gitlab.freedesktop.org/wayland/wayland-protocols/-/blob/main/unstable/xdg-output/xdg-output-unstable-v1.xml | 2026-12-25 | 1.50 (nixpkgs) | high |
| Cairo 1.18.6 + Pango 1.58.2 доступны в nixpkgs; Quickshell 0.3.2 установлен, но отклонён пользователем | `nix eval nixpkgs#cairo.version`/`#pango.version`; local `qs --version` | 2026-12-25 | cairo 1.18.6, pango 1.58.2 | high |
| Hyprland 0.57.2 на :0, два монитора 1920x1080 scale 1 (по e2e v2) | `docs/specs/computer-use-v2/spec.md`; live `hyprctl` | 2026-12-25 | 0.57.2 | high |

## Verify log

| date | command | exit |
| --- | --- | --- |
