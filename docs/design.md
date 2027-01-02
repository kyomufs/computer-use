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

Спека: `docs/specs/computer-use-v3/spec.md` (OCR на Tesseract; overlay без Quickshell).
Всего 24 инструмента (`computer-used tools`): к v2 добавлен `ocr`.

### OCR

- Пакет `internal/ocr`: `OCR{bin}` → `ocr.New()`; `Recognize(ctx, meta screen.ScreenshotMeta, lang string) (Result, error)` запускает `tesseract <png> stdout -l <lang> --psm 3 tsv` (таймаут 20 с, `OMP_THREAD_LIMIT=2`; путь `tesseract` из `Bin`, `OCR_BIN` или `PATH`, PNG — `meta.Path`). Ошибки: `OCR_UNAVAILABLE` (тула нет), `OCR_FAILED` (код/пустой/нечитаемый TSV), `INVALID_ARGUMENT`.
- `ParseTSV` берёт только level=5 (слова), склеивает строки/блоки, считает средний confidence, переводит пиксельные bbox в **глобальные логические** `bbox_logical` по `ImagePx` и `SourceRectLogical` с клампом в границы снимка. Результат: `screen`, `engine: "tesseract"`, `lang`, `kind`, `coordinate_space: "logical"`, `path` (PNG), `source_rect_logical`, `image_px`, `display_id`, `monitor`, `window_id`, `scale`, `blocks[].lines[].words[]` (`text`, `confidence`, `bbox_logical`), `text`.
- Инструмент `ocr` (read-only, `screen` обязателен): `window_id` или `region{x,y,w,h}` взаимоисключающие, опционально `display`, `lang` (по умолчанию `rus+eng`). Делает свежий снимок теми же `ScreenshotOptions`, что `screenshot`/`window_screenshot`. Клик по тексту — центр `bbox_logical` без `window_id` (глобальные координаты) либо с вычитанием начала окна.
- Вижн (`dsh-vision-lite`: `vision_describe`, `vision_ocr`) остаётся для картинок и сложной вёрстки; AT-SPI `snapshot`/`find` — приоритетный путь для семантики.

### Overlay на `:0`

- Go-publisher `internal/overlay`: JSON-файл состояния `/run/user/<uid>/computer-use/overlay.json` (`CU_OVERLAY_STATE` переопределяет; `CU_OVERLAY_DISABLE=1` выключает запись). Запись через временный файл (0600) + `rename`, каталог 0700. `State{version:1, seq, active_until_ms, monitor, actions[]}`, `Action{id, kind, monitor, x, y, at_ms, duration_ms}` — координаты **локальные логические координаты монитора** (от левого верхнего угла прямоугольника выхода). TTL плашки 3000 мс от последнего события; халло 500 мс; хранятся последние 32 действия не старше 5 с.
- Хуки в `internal/app`: `overlayActivity("user")` при каждом разрешённом вызове с `screen:"user"` (в `RunTool`); `overlayHalo("user", kind, gx, gy)` для `click` (глобальная точка), `drag` (обе точки), `scroll` (точка). `screen:"agent"` (`:99`) оверлей не трогает; read-вызовы на `:0` тоже продлевают плашку. Точка выбирается по монитору (`displayForPoint`), плашка — на активном/первом выходе (`pickDisplay`).
- C++20-демон `overlay/` (`computer-use-overlay-0.3.0`, `overlay/default.nix`): Wayland client + `wlr-layer-shell-unstable-v1` + `xdg-output-unstable-v1` + `wl_shm` + Cairo/Pango + `nlohmann_json`; без Qt/GTK/Quickshell. Слои: плашка `layer=overlay`, anchor top, `exclusive_zone=0` (уходит под верхний бар Noctalia, по центру монитора, fade/slide 180 мс, пульс точки 1400 мс, текст 13.5 px semibold, Geist→DejaVu Sans fallback); халло — surface 96×96, anchor top/left, margin = x0/y0 (центр − 48), `exclusive_zone=-1` (иначе Hyprland сдвигает вниз на высоту exclusive-зоны верхнего бара), пустой `input-region`, `keyboard_interactivity=none`; цвета `click #8AB4F8`, `drag #C9C7FF`, `scroll #94E2D5`, два кольца с задержкой 110 мс.
- Демон читает state по inotify (каталог) + poll Wayland; без активных поверхностей таймер отключён (0 CPU). Нет Wayland — сообщение и exit 1. Собирается `make -C overlay` или `nix-build ./overlay`; устанавливается systemPackages, user-юнит `computer-use-overlay.service` из `modules/apps/ai/computer-use.nix`.
- На `:0` оверлей работает под Wayland через layer-shell; мониторы берутся из вывода Hyprland (например, `eDP-1` и `HDMI-A-1`).
- `dsh-plugin` 0.2.0 → 0.3.0: `COMMANDS` + `tesseract`, `computer-use-overlay`; статус проверяет `computer-use-overlay.service` (6 проверок, 18 команд); `ROUTING_TEXT` — AT-SPI первым, `ocr` для канвасов/точных `bbox_logical`; ToolMap — строки `Computer-use (desktop)` и `Text on screens (OCR)`.

### Fast path 0.4.6

- 26 инструментов: добавлен read-only `observe` (`auto` → AT-SPI snapshot → быстрый compact OCR → JPEG; явные `a11y`/`ocr`/`screenshot`, `include_image`, `settle_ms`).
- `screenshot`/`window_screenshot` по умолчанию отдают модели JPEG ≤1280px (`quality=80`); `path` остаётся исходным PNG, для точного PNG — `format:"png"` (без `max_width` сохраняет исходный размер) или `max_width:0`.
- `ocr` `fast:true` уменьшает кадр в 2 раза; если уменьшенная копия не дала слов (psm 3 на разреженном кадре), сервер автоматически повторяет распознавание на полном PNG.
- `click` принимает `target_text` (регистронезависимая подстрока в строках OCR, `match_index`, `fast` по умолчанию true); при быстром промахе повторяет поиск на полном кадре, затем кликает по центру bbox с обычной policy/audit.
- На `:0` `MovePointer` сначала вызывает Hyprland Lua `hl.dsp.cursor.move`, проверяет `cursorpos` и откатывается на прежний ydotool-цикл при ошибке/промахе за 150 мс. На `:99` `xdotool type` использует `--delay 2` (`CU_TYPE_DELAY_MS=0..100`).
- `batch.observe` (`kind: screenshot|ocr`, `settle_ms`) возвращает финальный кадр/OCR в том же вызове.

### Fast path 0.4.7

- `:99` `screenshot`/`window_screenshot`/`ocr`/`observe`/`click target_text` снимают root через `xwd -root -silent` и декодируют XWD v7 (ZPixmap 32bpp TrueColor LSBFirst) в Go; кроп и PNG-кодирование (`BestSpeed`) выполняются в памяти. При другом формате XWD или ошибке — прежний fallback на ImageMagick `import`. Замер: `screenshot` 535 → ~111–134 мс, `ocr fast` 920 → ~400 мс.
- `prepareFastPNG` после box-downscale применяет unsharp mask (`imageutil.Sharpen`, 3×3, amount 1.0): без него Tesseract psm 3 читал `CLICK ME` как `LICK ME`; с sharpen быстрый OCR распознаёт метку и больше не уходит в полный fallback. PNG для OCR кодируется `BestSpeed`.
- `click target_text` переиспользует OCR-кэш MCP-процесса по тому же кадру: после `observe` клик по видимой метке занимает ~0.17 с вместо ~1.39 с.
- Замер DSH-агентом на демо-странице (:99): MCP-инструменты observe + click + observe — 3.76 с → 1.61 с; полный прогон агента 32.8 → 24.9 с (остальное — задержка модели/сеть).

### Batch sequence fast path 0.4.8

- `batch.actions` принимает read-only `wait_for`/`assert` вместе с write-шагами; аргументы read-шагов проверяются до первого действия. `assert` проверяет условие сразу и останавливает batch с `ASSERT_FAILED`, `wait_for` ждёт до `timeout_ms` (по умолчанию 10000, максимум 60000, опрос 100 мс, 25–5000) и возвращает `WAIT_TIMEOUT`; ошибка оборачивается в `BATCH_STOPPED` с номером шага и `batch_id`, последующие шаги не выполняются. Read-шаги не требуют confirm/lease, аудируются как остальные.
- Условия общие для standalone `wait_for` и batch: окно (`id`, `window_id`, `title`, `window_app`), `active_window`, текст AT-SPI (`text`+`app`), OCR (`ocr_text`+`lang`/`fast`/`detail`/`region`/`display`); `ms` — пауза, несовместимая с условиями. Старые `ms`/`id`/`text` совместимы; XID сравниваются с нормализацией (`0x10` = `0x00000010`).
- На время batch `cachedBackend` кеширует `Windows()` с TTL 500 мс; промах `window_id` сбрасывает кеш и повторяет запрос один раз, `wait_for`/`assert` сбрасывают кеш на каждом опросе, пауза `wait_for ms` — после сна. `ActiveWindow` и снимки не кешируются. Весь batch удерживает input-lock экрана.
- `type paste:true`: `screen.User.Paste` кладёт текст в clipboard (stdin `wl-copy`) и шлёт `ydotool key 29:1 47:1 47:0 29:0`; `withUSLayout` и `hyprctl` для этого не вызываются. Backend без `Paste` (`:99`) возвращает `UNSUPPORTED`; `cachedBackend.Paste` проксирует метод только если он есть у базового backend. Policy/lease/audit остаются как у `type`.
- E2E `scripts/e2e-99.sh` включает batch-сценарий с `assert`/`wait_for`/`wait_for ms` и проверкой остановки после `ASSERT_FAILED`; unit-тесты — `sequence_test.go`, `paste_test.go`, `go test ./...`.

## Критерии готовности (проверяемые)

1. `computer-used tools/list` → ≥12 инструментов, exit 0.
2. `:99`: через MCP-вызовы открыть xterm, напечатать `echo hi > /tmp/agent-ok`, файл
   существует и содержит `hi`.
3. `:0`: `screenshot user` отдаёт PNG 3840x1080 (eDP-1 + HDMI-A-1 по 1920x1080), свежий
   (меняется при движении на экране).
4. `:0`: `windows user` отдаёт ≥4 окна с классами (`kitty`, `zen`, `code`).
5. `:0` ввод при `mode=read` → `POLICY_DENIED`, запись в аудите.
6. `go vet ./... && go test ./...` → exit 0.
7. NixOS-модуль: `nixos-rebuild build` → exit 0; после switch `systemctl --user is-active
   agent-screen` → `active`; `DISPLAY=:99 xdpyinfo` → 1920x1080.

## Срезы (slices)

| # | Срез | Проверка |
|---|---|---|
| S1 | Спайк `:99` через `nix shell`: Xvfb + openbox + dbus + AT-SPI | `xdpyinfo`, `import -window root`, `agent-desktop snapshot --app xterm` |
| S2 | Спайк `:0`: grim + hyprctl + ydotool | PNG, список окон, печать в фокус |
| S3 | Скелет Go: policy, audit, `screenshot`, `windows` | unit-тесты + смоук на обоих экранах |
| S4 | Ввод: click/drag/scroll/type/key на обоих экранах | смоук `:99` (xterm), `:0` (dry-run в режиме confirm) |
| S5 | MCP-сервер stdio + регистрация в DSH | `tools/list`, реальный вызов агентом |
| S6 | NixOS-модуль + rebuild | AC 7 |
| S7 | Смоук на живых приложениях | AC 2–4 |

## Регистрация в DSH

- `manifest/tools.yaml`: `computer-use` (`kind: link` →
  `bin/computer-used`, `mcp: true`).
- `agents/dsh/cordis.patch.yml.tmpl`: блок `mcp-computer-use`
  (stdio, `computer-used mcp`, `toolLoading: on-demand`).
- Применить: `agent-core sync` (render + симлинк в `bin/`), проверить
  `agent-core doctor`, перезапустить сервис DSH.
- Инструменты: `apps` (список приложений на шине доступности) и `launch`
  (запуск программы на `:99` с окружением экрана; без него приложение не
  регистрируется на `bus_99`, и `snapshot` его не видит; на `:0` — через
  `systemd-run --user` в пользовательской сессии с env `:0`, см. README).
- Плагин `dsh-computer-use` (`dsh-plugin/`): в шаблоне профиля — только
  config-override `id: computer-use`; саму запись вставляет бандл
  `dsh-computer-use` (`agents/dsh/package.json`). `agent-core profile
  sync` + `agent-core render`. Клиент: Settings → Computer Use + кнопка
  «Agent screen» в `conversation.input.right`; host: `systemPrompt.section`,
  `tools.guard`, `pluginManager.setPluginEnabled` (через
  `hmr.executing.exit`), маршруты `/computer-use/status` и
  `/computer-use/view`.
- ToolMap: строка `Computer-use (desktop)` → `mcp__computer-use__*`.

## Проверка

- `gofmt -l .`, `go vet ./...`, `go test ./...` — без замечаний.
- `node --check dsh-plugin/index.js dsh-plugin/client.js` — exit 0.
- `scripts/e2e-99.sh`, `scripts/e2e-user.sh`, `scripts/e2e-ocr.sh`,
  `scripts/e2e-record.sh` — проверяют соответствующие экраны и инструменты.
