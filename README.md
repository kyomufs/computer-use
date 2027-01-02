# computer-use

MCP-сервер для агента: собственный экран `:99` (Xvfb + openbox + AT-SPI) и
доступ к реальной сессии `:0` (Hyprland через grim/hyprctl/ydotool).
Вдохновлён codex computer-use: агент получает скриншоты, окна, клики, ввод
и дерево доступности как инструменты, а не как «магию».

## Что умеет

26 инструментов (`computer-used tools`):

| Инструмент | `:99` (agent) | `:0` (user) |
|---|---|---|
| `screenshot` / `window_screenshot` | `xwd -root` + Go-декодирование/кроп/PNG (fallback `import`), ~0.11 с; модели по умолчанию отдаётся JPEG ≤1280px (`format`, `max_width`, `quality`), `path` остаётся PNG | `grim -o` + PNG-кроп (окно/область/выход); те же параметры сжатия |
| `windows` | `wmctrl` + `_NET_CLIENT_LIST_STACKING` + `xdotool getwindowgeometry`; `workspace`, `on_active_workspace`, `on_screen` | `hyprctl clients` (`z_source: focus_history`); те же поля |
| `displays` / `capabilities` | `xdpyinfo` / JSON возможностей | `hyprctl monitors` / JSON возможностей |
| `focus` / `focus_window` | `wmctrl -i -a` | Hyprland Lua `focuswindow`; выбор по id/title/app |
| `click` / `drag` / `scroll` | `xdotool` | `ydotool`; `click` сначала пробует абсолютный Hyprland Lua `cursor.move` с проверкой позиции, затем шаги с обратной связью |
| `type` / `key` | `xdotool` (`type`: задержка 2 мс, `CU_TYPE_DELAY_MS` 0–100) | `ydotool` (временно US-раскладка, затем возврат); `type paste:true` → `wl-copy` + Ctrl+V без смены раскладки |
| `snapshot` / `find` / `click_ref` / `set_value` | `agent-desktop` (AT-SPI `:99`) | `agent-desktop` (AT-SPI пользовательской сессии) |
| `apps` | `agent-desktop list-apps` | `agent-desktop list-apps` (шина `:0`) |
| `launch` | запуск с env `:99` | `systemd-run --user` в сессии `:0` (fallback `setsid`), `confirm:true` |
| `grant_access` / `revoke_access` | lease на окно или `"*"`-сессию (`screen`, `window_id`, `actions`, `ttl_sec`) | то же (требует `confirm:true`, TTL 1–900 с) |
| `batch` | до 50 шагов: write-действия и read-only `wait_for`/`assert`, один `confirm`/lease, stop-on-error, кеш окон; `observe` — финальный кадр/OCR в том же вызове | то же |
| `wait_for`, `audit_tail` | ожидание окна/активного окна/AT-SPI/OCR (`timeout_ms`/`poll_ms`) или пауза `ms`; аудит | то же |
| `ocr` | Tesseract на свежем снимке; compact `text`+`lines[]` или `detail:"full"` → `blocks[]`; `bbox_logical`; `fast:true` (2× downscale + sharpen), кэш по содержимому кадра | то же (`window_id`, `region`, `display`, `lang`, `detail`, `fast`) |
| `observe` | один read-only вызов: `auto` → AT-SPI `snapshot` → быстрый compact OCR → JPEG; режимы `a11y`/`ocr`/`screenshot`, `include_image`, `settle_ms` | то же |
| `record` | MP4 H.264: `xwd` → `ffmpeg`, по умолчанию 10 fps | `wf-recorder` (по умолчанию 30 fps, `confirm:true`), `monitor`/`region`/`audio`, REC-плашка |

Скриншоты возвращают локальный `path` (исходный PNG), JPEG-кадр модели
(≤1280px по умолчанию) и JSON-метаданные (`source_rect_logical`, `image_px`,
`monitor`, `scale`, `transform`, `occluded`, `occluded_by`). Для точного PNG
модели передай `format:"png"` и `max_width:0`; для другого размера/качества —
`max_width` и `quality`. `observe` — один read-only вызов вместо цепочки
снимок → AT-SPI → OCR: по умолчанию `auto` пробует `snapshot`, при
`A11Y_UNAVAILABLE` делает быстрый compact OCR (`fast:true`), а если и OCR не
удался — возвращает JPEG-кадр с `ocr_error`. `include_image:false` отключает
картинку у успешных режимов; `settle_ms` ждёт перед снимком. В `batch` можно добавить
`observe:{kind:"screenshot"|"ocr", settle_ms}`: после шагов сервер сам сделает
финальный кадр (по умолчанию JPEG до 1280px) или OCR и вернёт его вместе с
результатами действий, без отдельного round-trip. Для
чтения текста сначала пробуй семантику через AT-SPI (`snapshot`, `find`), а если
её нет или нужны точные координаты текста на канвасе/картинке — вызывай `ocr`
(Tesseract, `lang` по умолчанию `rus+eng`): он делает свежий снимок как
`screenshot` (read-only; `window_id` или `region`, опционально `display`).
По умолчанию `detail:"compact"` возвращает компактные `text` и плоские
`lines[]` (`text`, `confidence`, `bbox_logical` в глобальных логических
координатах) плюс `path` PNG и метаданные снимка; `detail:"full"` добавляет
вложенные `blocks[].lines[].words[]`. Для текстовой модели надёжнее
полноэкранный `ocr` без `window_id` (или `region`); `window_id` — когда нужно
содержимое конкретного окна на активном рабочем столе (`:99` снимает окно
напрямую, `:0` кропает full-screen). `windows` отдаёт `workspace`,
`on_active_workspace`, `on_screen` и `visible`: окно с другого рабочего стола
не попадает на скриншоты, а его `window_id` даёт `WINDOW_NOT_VISIBLE`.
Ошибки: `OCR_UNAVAILABLE` (нет `tesseract`), `OCR_FAILED`, `INVALID_ARGUMENT`.
Клик по тексту: `click` принимает `target_text` вместо `x,y` (регистр не
важен, `match_index` для повторяющихся строк, `fast:true` по умолчанию) и сам
находит строку по OCR, фокусирует окно и кликает по центру bbox; без
совпадения — `TEXT_NOT_FOUND`. Для ручного клика — центр `bbox_logical`
(без `window_id`; для window-relative ввода вычти начало окна). Для картинок и сложной вёрстки используй
vision-инструменты профиля (`dsh-vision-lite`: `vision_describe`,
`vision_ocr`) или нативный ввод изображения моделью; `ocr`
или `vision_ocr` — для текста и его координат. Если vision-инструмент
недоступен, откатывайся на `ocr`. На `:0` `window_screenshot` возвращает только
видимую часть окна, если оно частично за пределами монитора (например,
scrolling-layout Hyprland); `source_rect_logical` показывает точное пересечение.

Запись видео — инструмент `record` (`action`: `start`/`stop`/`status`):
`start` требует `screen` (`agent`/`user`), пишет MP4 H.264 в
`~/.local/state/computer-use/recordings/` (`0600`) и возвращает
`recording_id`/`path`; `duration_sec` (0 — до `stop`, максимум 600) и
`fps` опциональны. На `:99` используется `xwd` + `ffmpeg` (`xwd_pipe`,
10 fps по умолчанию), на `:0` — `wf-recorder` (30 fps, `confirm:true` в
режиме `confirm`; опционально `monitor` — имя выхода Hyprland, `region`
в логических координатах выбранного монитора, `audio`). `monitor` и `region`
взаимоисключающие. `stop` принимает `recording_id` или `screen` (SIGINT,
затем SIGKILL группе), `status` отдаёт активные и последние завершённые
записи. Ошибки отсутствия бинарей — `RECORD_UNAVAILABLE`, повторный
`start` на тот же экран — `RECORDING_ACTIVE`. Аудит `record` дополняется
полями `recording_id`/`path`. Во время записи на `:0` overlay показывает
красную плашку `● REC mm:ss` (см. ниже).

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
отзывает его. `read`-режим никогда не обходится lease или confirm. `batch` выполняет 1–50 шагов последовательно с одним `confirm` или lease:
write-действия (`focus_window`/`focus`, `click`, `drag`, `scroll`, `type`, `key`,
`click_ref`, `set_value`) и read-only `wait_for`/`assert`. Read-шаги не требуют
confirm/lease и валидируются до первого действия; `assert` проверяет условие
сразу и при несоответствии останавливает batch с `ASSERT_FAILED`; `wait_for` ждёт
окно (`id`/`window_id`/`title`/`window_app`), `active_window`, текст AT-SPI
(`text`+`app`) или OCR (`ocr_text`+`lang`/`fast`/`detail`/`region`/`display`) с
`timeout_ms`/`poll_ms`, либо просто спит `ms`. Любая ошибка останавливает batch
(`BATCH_STOPPED: шаг ...`), последующие шаги не выполняются; в аудит пишутся
`batch_id`/`lease_id` каждого шага и обёртки. На время batch список окон
кешируется (TTL 500 мс), при промахе `window_id` и в каждом опросе
`wait_for`/`assert` обновляется; активное окно и снимки не кешируются.
Standalone `wait_for` принимает те же условия, `timeout_ms` (по умолчанию 10000,
максимум 60000) и `poll_ms` (100, 25–5000), сохраняя старые `ms`/`id`/`text`.
`type` с `paste:true` на `:0` кладёт текст в clipboard через `wl-copy` и шлёт
Ctrl+V evdev-кодами без переключения раскладки; на `:99` возвращается
`UNSUPPORTED`.

На `:0` семантические инструменты работают через пользовательскую AT-SPI-шину:
адрес берётся у `org.a11y.Bus` на сессионной шине и пингуется на каждом вызове.
Если приложение не публикует дерево, не найдено или не отвечает, возвращается
компактная JSON-ошибка `A11Y_UNAVAILABLE` или `A11Y_TIMEOUT` с `reason`/`hint`
(например, `snapshot` для `FlClash` без запущенного приложения отвечает
`A11Y_UNAVAILABLE` за ~0.2 с). После такой ошибки агент переходит на
`window_screenshot` → vision-инструменты → `click` с `window_id`, либо `ocr` →
`click` по центру `bbox_logical`.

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
| `CU_OVERLAY_STATE` | путь state-файла индикатора, по умолчанию `/run/user/1000/computer-use/overlay.json` |
| `CU_OVERLAY_DISABLE` | `1` — не публиковать события индикатора (например, в тестах) |
| `CU_DISABLE` | `1` — выключить всё |

## Зависимости

Установи в систему (пакетным менеджером или декларативной конфигурацией):
Xvfb, openbox, at-spi2-core, xdotool, wmctrl, imagemagick, ydotool, xterm,
tigervnc (`vncviewer` для интерактивного зеркала), grim, Hyprland (`hyprctl`),
tesseract с языками `eng` и `rus` (для `ocr`), ffmpeg, xwd, wf-recorder.
Сервис экрана `:99` должен поднимать Xvfb, openbox, x11vnc (`127.0.0.1:5999`,
localhost, без пароля) и AT-SPI; `ydotoold` — приёмник ввода для `:0`;
пользовательский сервис индикатора запускает `computer-use-overlay` и рисует
плашку/халло на `:0`. MCP-движок `agent-desktop` (AT-SPI-мост) и `computer-used`
должны быть доступны в PATH.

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

Активация: установи сервисы `agent-screen`, `ydotoold` и
`computer-use-overlay` так, чтобы они запускались при старте сессии (для
ручного запуска — `systemctl --user restart agent-screen ydotoold
computer-use-overlay`). Чтобы DSH подхватил новую сборку `computer-used` и
плагина, перезапусти свой процесс/профиль DSH.
Первый `launch` сразу после старта `agent-screen` может не успеть
зарегистрироваться — повтори через 2–3 с.

## Индикатор на `:0` (overlay)

Нативный индикатор активности агента для Hyprland/Wayland: при любом разрешённом
вызове с `screen: "user"` (read или write) Go-сервер (`internal/overlay`) пишет
событие в `overlay.json` (атомарно, через `rename`), а C++-демон
`computer-use-overlay` (`overlay/`, C++20 + Wayland layer-shell + `wl_shm` +
Cairo/Pango, без Quickshell/Qt/GTK) рисует его поверх всех окон на нужном
мониторе. Плашка живёт 3000 мс после последнего события, халло — 500 мс;
`screen: "agent"` (`:99`) индикатор не трогает.

- **Плашка** сверху по центру активного монитора: тёмная капсула с пульсирующей
  синей точкой и текстом «Computer Use — agent is controlling the PC», появляется с
  fade/slide и исчезает через TTL. На мониторах с верхним баром (Noctalia)
  `exclusive_zone=0` кладёт её сразу под бар; поверх всех окон (`overlay`-слой).
- **Халло** вокруг точки действия на мониторе: `click` — синее (#8AB4F8),
  `drag` — сиреневое (#C9C7FF, на обеих точках начала и конца), `scroll` —
  бирюзовое (#94E2D5). Два расходящихся кольца + вспышка, `exclusive_zone=-1`,
  чтобы координаты совпадали с логическими координатами действия; `input-region`
  пустой — оверлей не перехватывает ввод.
- **Рамка фокуса** по краю активного монитора («Aurora Glass Ring»): тонкая
  скруглённая стеклянная кромка (отступ 10 px, радиус 24 px, 1.5 px) с
  диагональным авроровым градиентом голубой → лаванда → мята, многослойным
  мягким свечением, тёмной подложкой для контраста на светлых обоях и
  внутренним бликом. 4.2-секундное «дыхание» и короткая вспышка на новом
  действии; появляется на мониторе, где агент действует на `:0`, и плавно
  гаснет по TTL (~3 с после последнего действия). Рисуется восемью
  фрагментами (`computer-use-overlay-frame`: 4 угла 40×40 и 4 полосы 24 px;
  `overlay`-слой, `exclusive_zone=-1`, пустой `input-region`) — углы цельные,
  стыки бесшовные, клики проходят насквозь. Арт отрисовывается один раз и
  масштабируется по альфе на кадрах; анимация синхронизирована с vblank через
  frame-callback (~8% ядра в активной фазе, 0% в idle).
- **Idle**: без активных событий и при истёкшем TTL демон спит в `poll` (0 CPU);
  нет Wayland-сессии — понятная ошибка и exit 1.
- **REC**: пока идёт запись (`recording.json` рядом с `overlay.json`, пишет
  Go-менеджер записи), в правом верхнем углу активного монитора рисуется
  тёмная капсула с пульсирующей красной точкой и текстом `REC mm:ss`; она
  обновляется раз в 250 мс, не перехватывает ввод и исчезает при `stop`.

Переменные демона: `CU_OVERLAY_STATE` (путь JSON, должен совпадать с сервером),
`CU_OVERLAY_RECORDING` (путь `recording.json`, по умолчанию рядом с state),
`WAYLAND_DISPLAY`/`XDG_RUNTIME_DIR` — окружение пользовательской сессии `:0`.
`CU_OVERLAY_DISABLE=1` отключает запись событий на стороне Go (используется в
тестах). Сборка:

```sh
make -C overlay                       # нужен wayland-scanner, pkg-config, g++, cairo, pango
NIX_PATH=nixpkgs=flake:nixpkgs nix-build ./overlay --no-out-link
```

Бинарь `overlay/result/bin/computer-use-overlay` (сборка `cd overlay && nix-build`,
пакет `overlay/default.nix`) кладётся в PATH; пользовательский сервис
`computer-use-overlay.service` запускает его в сессии `:0`.

## Плагин для DSH (`dsh-plugin/`)

`dsh-computer-use` — host + web-client плагин для DeepSeek Harness:

- **Settings → Computer Use**: переключатель *Enable computer use* (при
  выключении запись `mcp-computer-use` выключается через
  `pluginManager.setPluginEnabled`, инструменты `mcp__computer-use__*`
  скрываются из набора агента, кнопка в композере исчезает), статус
  `agent-screen.service`, `ydotoold.service`, `computer-use-overlay.service`,
  сокета `:99`, зеркала `127.0.0.1:5999` и сессии `:0`, проверка 22 команд с
  путями (включая `tesseract`, `computer-use-overlay`, `ffmpeg`, `xwd`,
  `wf-recorder`), кнопка
  **Open agent screen window**.
- **Кнопка «Agent screen»** в композере рядом с выбором модели:
  `POST /computer-use/view` открывает `vncviewer` на `:0` (интерактивное окно:
  клики и клавиши уходят в `:99`; при выключенном computer-use вернёт 409).
- **Системный промпт**: секция с правилом «по умолчанию экран агента `:99`;
  `:0` — только для Wayland-native задач или по явной просьбе пользователя»,
  а также про логические координаты и `window_id`-relative ввод,
  `window_screenshot` → vision-инструменты профиля (`dsh-vision-lite`:
  `vision_describe`, `vision_ocr`) или нативный ввод
  изображения моделью; `ocr`/`vision_ocr` (AT-SPI сначала, полноэкранный
  compact `ocr`, `detail:"full"` при необходимости, Tesseract для текста и
  точных `bbox_logical`), запись
  `record` (MP4, `confirm:true` на `:0`,
  REC-плашка) и `grant_access`/`revoke_access`/`batch` (lease, TTL,
  `read`-deny).
- **ToolMap**: плагин не задаёт маршруты сам; при желании добавь
  `mcp__computer-use__*` в свой `dsh-toolmap`.
- Маршруты (только owner): `GET /computer-use/status`,
  `POST /computer-use/view`.

Установка в профиль DSH:

1. Добавь в профиль DSH зависимость
   `dsh-computer-use: github:kyomufs/computer-use#<commit>::path:dsh-plugin`
   (для локальной разработки — `file:<путь>/dsh-plugin`) и бандл
   `dsh-computer-use` (например, через `plugin_manager install_bundle` или
   `package.json` профиля).
2. В конфиге профиля — только config-override:
   `- id: computer-use`, `name: dsh-computer-use`, `config: {enabled: true}`.
   Строку с `id: computer-use` в `insert` шаблона добавлять **нельзя**:
   запись вставляет сам бандл, а двойное объявление ломает запись настроек
   (`Configuration for "computer-use" is overridden by a home patch...`).
3. Перезапусти/обнови профиль DSH и проверь, что инструменты
   `mcp__computer-use__*` доступны агенту.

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
- Если конфиг профиля генерируется из шаблона, ручные переключения в UI могут
  разойтись с шаблоном; перегенерируй профиль перед обновлением.

## Проверки

```sh
go vet ./... && go test ./... && test -z "$(gofmt -l .)"   # unit + протокол MCP
./scripts/e2e-99.sh                    # живой :99 (S2/S3: метаданные, фокус, ввод)
./scripts/e2e-user.sh                  # живой :0 (окна, ввод, lease, launch, overlay state)
./scripts/e2e-ocr.sh                   # OCR на :99 и :0 + проверки bbox (нужен tesseract)
./scripts/e2e-record.sh                # запись :99 и :0, ffprobe H.264, duration, REC overlay
nix-build ./overlay --no-out-link      # сборка C++ оверлея
./scripts/spike-99.sh                  # ручной :99 без nix-модуля
```

Документация: `docs/design.md` — архитектура, политика, критерии и журнал.
