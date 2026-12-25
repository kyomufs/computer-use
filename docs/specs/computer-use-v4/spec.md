---
id: computer-use-v4
class: T3
status: done
updated: 2026-12-25
scope_paths: internal/record/**, internal/screen/**, internal/app/**, internal/overlay/**, internal/audit/**, internal/mcp/**, overlay/**, dsh-plugin/**, scripts/**, docs/**, README.md
---

# computer-use v4 — запись видео (record) и индикатор REC

## Problem

Агент умеет снимать скриншоты и делать OCR, но не может записать видео
действий на `:99` или на реальном экране пользователя `:0`. Пользователь
просил добавить запись видео и обсудил план (m06608–m06614), затем сказал
«давай» (m06615). Нужен аккуратный MVP: один MCP-инструмент `record`, фоновые
записи, авто-стоп по длительности, политика подтверждения для `:0`, аудит и
постоянная плашка `REC` в существующем нативном оверлее.

## Goal

Добавить инструмент `record` (`start`/`stop`/`status`) для записи MP4 (H.264):

- `screen:"agent"` (`:99`) — `xwd`-кадры в `ffmpeg -f xwd_pipe` (в сборке
  ffmpeg 9.0.2 нет x11grab), без звука; фактический темп съёмки ~10 fps.
- `screen:"user"` (`:0`) — `wf-recorder` в окружении пользовательской сессии
  (`XDG_RUNTIME_DIR=/run/user/1000`, `WAYLAND_DISPLAY=wayland-1`), опционально
  `monitor` (по умолчанию focused-монитор), `region` или `audio`; старт в
  режиме `confirm` требует `confirm:true`, в `read` запрещён, в `full`
  разрешён. В `:99` запись — read-level действие.
- Файлы и состояние: `~/.local/state/computer-use/recordings/` (`state.json`,
  MP4 и `.log`, права 0600/0700), фоновые процессы в отдельной сессии (`setsid`),
  остановка `SIGINT` группе с ожиданием финализации и `SIGKILL` по таймауту.
- REC-индикатор: `recording.json` рядом с `overlay.json`; оверлей на `:0`
  показывает постоянную тёмную плашку с пульсирующей красной точкой и `REC mm:ss` (обновляется раз в ~250 мс, чтобы не крутить CPU на каждом buffer-release),
  пока активна любая запись, и убирает её после stop/ошибки.

## Decisions

- Отдельный пакет `internal/record` (менеджер состояния, lock `flock`,
  spawn/stop, refresh завершившихся по duration) + `screen.Recorder`-план в
  `internal/screen/record.go` (строит argv/env/скрипт для конкретного экрана;
  его же удобно тестировать без реальных X11/Wayland).
- Один инструмент `record` (`Write:false` на уровне реестра, т.к. `status` и
  `stop` не write); политика старта на `:0` проверяется в обработчике через
  `a.Pol.Check("user", true, confirm)` — `read` запрещает, `confirm` требует
  `confirm:true`, `full` пропускает.
- `:99` без `ffmpeg x11grab`: `/bin/sh`-цикл `xwd -root -silent` + `sleep`
  пайпится в `ffmpeg -f xwd_pipe -framerate FPS -i -`; регион — `-vf crop=...`;
  вывод H.264/yuv420p/mp4. `xwd` и `ffmpeg` ищутся в PATH с fallback в
  `/run/current-system/sw/bin`; `CU_XWD`/`CU_FFMPEG`/`CU_WF_RECORDER` —
  переопределения для тестов/деплоя.
- `wf-recorder` обязателен при записи `:0`; при нескольких выходах без `-o`
  он спрашивает в stdin и падает, поэтому менеджер/приложение всегда передаёт
  output (focused по умолчанию). `monitor` и `region` взаимоисключающие;
  `audio` только для `:0`. При отсутствии бинаря — `RECORD_UNAVAILABLE: ...`.
- `duration_sec` (0 = до stop, максимум 600): для `:0` через
  `timeout --signal=INT --kill-after=3s N wf-recorder ...`; для `:99` —
  `-t N` у ffmpeg и ограничение числа кадров в цикле xwd.
- `state.json` хранит `recordings[]` (id `rec-<hex>`, screen, status
  `recording|completed|failed`, path, log, pid, fps, duration_sec, monitor,
  region, audio, started_at, stopped_at, error, size_bytes). Один активный
  recording на экран; при `List`/`Stop` зависшие записи (процесс умер/зомби)
  финализируются как `completed` при непустом файле, иначе `failed`.
- 25-й инструмент в `Tools()` (baseTools→accessTools→record в `Tools()`);
  `Tools()`/`ToolNames()` и MCP `tools/list` отдают `record`. `mcp-computer-use`
  остаётся 25 tools, `dsh-plugin` версия `0.4.0`, overlay `0.4.0`.
- Аудит: `record` пишет обычную запись; при наличии результата добавляются
  поля `recording_id` и `path` в `audit.jsonl`.
- NixOS: в модуль `modules/apps/ai/computer-use.nix` добавить `pkgs.ffmpeg`,
  `pkgs.xwd`, `pkgs.wf-recorder`; оверлей уже стартует из
  `~/.agent/bin/computer-use-overlay`.

## Out of scope

- Пауза/возобновление записи, стрим в сеть, GIF, выгрузка в UI DSH,
  кнопка записи в composer, отдельный выбор аудиоустройства и громкости,
  монтаж/обрезка, сжатие/лимиты диска сверх хранения последних 20 записей.
- Запись экранов, отличных от `:99`/`:0`; несколько одновременных записей
  одного экрана; аудио на `:99`.

## Acceptance

- AC-1 (`internal/record`): пакет с `Manager{Dir, OverlayPath, Now, WaitTimeout}`
  и `Start/Stop/List`; lock-файл защищает конкурентные вызовы; при старте
  проверяются активные записи экрана, создаётся запись и `recording.json`;
  stop шлёт SIGINT группе, ждёт, делает SIGKILL по таймауту, финализирует
  статус и размер; `List` финализирует завершившиеся/зомби-процессы; файлы
  0600, каталоги 0700; state/indicator пишутся атомарно.
  check: `go test ./internal/record` (exit 0), включая shell-процесс-заглушку.
- AC-2 (`internal/screen`): `RecordPlan(screen.RecordOptions) (screen.RecordPlan, error)`
  на `Agent` (xwd+ffmpeg, `DISPLAY=:99`, crop для region, duration/fps, env
  `CU_XWD`/`CU_FFMPEG`) и `User` (wf-recorder, env сессии :0, `-o` monitor,
  `-g` region, `-a` audio, `timeout` для duration, `CU_WF_RECORDER`);
  ошибки отсутствия бинаря `RECORD_UNAVAILABLE`, невалидные аргументы
  `INVALID_ARGUMENT`. Оба реализуют `app.Backend`.
  check: `go test ./internal/screen` (exit 0).
- AC-3 (`internal/app`): `record` — 25-й инструмент (MCP `tools/list` и
  `computer-used tools`); `start` валидирует `screen`, `fps` 1–60 (default
  agent 10 / user 30), `duration_sec` 0–600, `region` x/y≥0,w/h>0,
  `monitor` только user и взаимоисключающе с region, `audio` только user;
  user-старт в режиме `confirm` без `confirm:true` → `CONFIRM_REQUIRED`, в
  `read` → `POLICY_DENIED`, с `confirm:true`/`full` → ok; stop/status не
  требуют confirm; результат start/stop: JSON `recording_id`, `status`,
  `path`, `log`, ...; status: `{recordings:[...]}`; аудит получает
  `recording_id`/`path`; повторный start того же экрана → ошибка
  `RECORDING_ACTIVE`; `CU_RECORDINGS_DIR` переопределяет каталог.
  check: `go test ./internal/app ./internal/mcp ./internal/audit` (exit 0).
- AC-4 (overlay REC): Go overlay пишет `recording.json`
  (`{version,active,id,screen,started_at_ms,path}`) в тот же runtime-каталог,
  что `overlay.json` (`CU_OVERLAY_RECORDING` override); C++ overlay через
  inotify читает оба файла, создаёт постоянную layer-surface
  `computer-use-overlay-rec` (OVERLAY, пустой input-region, keyboard none) на
  основном/активном выходе, рисует тёмную капсулу с пульсирующей красной
  точкой и текстом `REC mm:ss` (или `REC h:mm:ss`), обновляет раз ~250 мс (throttle в `tick()`, иначе `wl_buffer.release` вызывал busy-loop 84% CPU),
  скрывает при `active:false`/удалении файла; в idle без REC — как раньше
  poll без отрисовки; пересборка `nix-build ./overlay` (exit 0), live-проверка
  на `:0` (скриншот с REC во время записи :99/:0, исчезновение после stop).
  check: `go test ./internal/overlay` + `nix-build ./overlay` + live screenshot.
- AC-5 (интеграция/деплой): плагин `0.4.0`: `COMMANDS` + `record`,
  `ROUTING_TEXT` про запись (когда и как: start/stop/status, confirm на :0,
  путь к файлу, REC), ToolMap-строка в шаблоне, README/dsh-plugin README,
  `docs/design.md`, `docs/specs/computer-use-v4/spec.md`; NixOS-модуль с
  `ffmpeg`, `xwd`, `wf-recorder` (nixfmt опционально, `nixos-rebuild build`
  exit 0); e2e-запись на `:99` и `:0` (start → активная запись/файл → stop →
  ffprobe h264, размер>0; duration авто-стоп; REC-слой `computer-use-overlay-rec`
  и OCR `REC … :0`; после stop слой исчезает), все прежние тесты и
  e2e-99/e2e-user/e2e-ocr зелёные; коммит, тег `v0.4.0`, `~/.agent` manifest
  `v0.4.0`, plugin pin, `agent-core sync`, `profile sync --force`, `plan` exit 0,
  `doctor` 25 ok; перезапуск DSH — за пользователем/с его согласия.

## Plan (tracer bullets)

1. `internal/record`: типы/менеджер/файл состояния/индикатор + тесты.
2. `internal/screen/record.go`: планы для Agent/User + тесты; `Backend` + fake.
3. `internal/app/record.go`: инструмент, политика, аудит; `Tools()` + тесты,
   MCP/CLI-списки, счётчики 25.
4. `internal/overlay`: запись `recording.json` + тесты; C++ REC-плашка в
   `overlay/src/main.cpp`, `default.nix` 0.4.0, сборка.
5. Плагин 0.4.0 (`COMMANDS`, `ROUTING_TEXT`, client Settings/ToolMap счётчики),
   README/design/spec, NixOS-модуль, e2e-скрипты.
6. Проверки: `gofmt`, `go vet`, `go test ./...`, pre-existing e2e, новые e2e
   записи, live REC-скриншоты, `nix-build ./overlay`, `nixos-rebuild build`.
7. Коммит/тег/push, деплой в `~/.agent`, doctor/plan, финальный отчёт.

## Verify log

- 2026-12-25 S1–S3 (record/overlay): `gofmt -l .` пусто, `go vet ./...` exit 0, `go test ./...` exit 0 (record/overlay/screen/app/mcp); `internal/record` shell-заглушка, `internal/screen/record_test.go`, `internal/app/record_test.go`, `internal/overlay/recording_test.go` зелёные.
- 2026-12-25 overlay 0.4.0: `cd overlay && nix-build` (exit 0) → `/nix/store/qjc8pl9dqjjm1ajmkmqmmk6b3xn2852f-computer-use-overlay-0.4.0`; live :0 при `recording.json active:true` слой `computer-use-overlay-rec` 158x56+1750+41, OCR `REC 00:01 · :0`; после stop слой исчезает; CPU после throttle 250 мс ~0.7–2%.
- 2026-12-25 e2e-record (nix shell `xwd wf-recorder`): :99 manual h264 1.5s/12042B, :99 duration h264 2s/12442B, :0 manual h264 3.8s/536228B + REC OCR, :0 duration h264 1.93s/304493B, REC слой исчезает, ошибки RECORDING_ACTIVE/INVALID_ARGUMENT — exit 0.
- 2026-12-25 финальные проверки: `test -z "$(gofmt -l .)"` ok, `go vet ./...` exit 0, `go test ./...` exit 0; `node --check` index/client ok, `bash -n scripts/*.sh` ok; MCP `tools/list` = 25; `e2e-99.sh` exit 0 (первый прогон дал транзиентный флейк type/key на :99, повтор зелёный — существующее поведение openbox/фокус не из v4), `e2e-user.sh` exit 0 (overlay click/scroll/read, lease/batch/S4/S5/S6 зелёные), `e2e-ocr.sh` exit 0, `e2e-record.sh` exit 0.
- 2026-12-25 сборка/деплой: `cd overlay && nix-build` exit 0 → `/nix/store/qjc8pl9dqjjm1ajmkmqmmk6b3xn2852f-...-0.4.0`; повторный `nix-build --no-out-link` exit 0 → `/nix/store/cq9gcwqri0fhva2kxrycq805bacfxa1p-...` (бинарники идентичны по sha256 `e530da37...`), `overlay/result` обновлён; `nixfmt` модуля ok; `nixos-rebuild build --flake .#asusfx506hc` exit 0 → `/nix/store/ygpnn41wkjy0dagcm1sxwsavl2zmkm55-nixos-system-asusfx506hc-26.11.20261130.8ffbc60`; `git commit 1a7c586`, tag `v0.4.0` в origin; `~/.agent` commit `4d45dc5`: manifest `v0.4.0`, pin `1a7c586e...::path:dsh-plugin`, ToolMap `Screen recording (MP4)` и комментарий 25 тулов; `agent-core sync` exit 0 → `~/.agent/tools/computer-use/v0.4.0/bin/computer-used`; `agent-core profile sync --force` exit 0 → установлен `dsh-computer-use 0.4.0`; `agent-core plan` exit 0 («изменений нет»); `agent-core profile status` exit 0; `agent-core doctor`: `mcp-computer-use 25 ok`; `CU_E2E_BIN=~/.agent/bin/computer-used CU_E2E_NO_BUILD=1 nix shell nixpkgs#xwd nixpkgs#wf-recorder -c ./scripts/e2e-record.sh` exit 0; overlay service перезапущен на новый store path, `agent-screen/ydotoold/computer-use-overlay` active. DSH (`agent-core.service`) не перезапускал — нужен рестарт с согласия пользователя; `nixos-rebuild switch` — за пользователем.

## Fix v0.4.1 (2026-12-25): OCR и окна для текстовых моделей

По итогам чистого теста агента (DeepSeek V4.1 Flash, без подсказок) на `:99`:
`windows` путал `:0`-подобные window-id и не отделял скрытые рабочие столы;
`ocr` с `window_id` брал кроп root-скриншота, а на Openbox `wmctrl -lG` даёт
`y=104` вместо реального `Y=82` (текст окна оказывался выше кропа); полный JSON
`ocr` с `blocks[]/words[]` раздувался до десятков килобайт; для текста агент
шёл в тяжёлую цепочку `read_image`/`modlens` вместо `ocr`, а вызов ModLens
завис (это отдельная проблема доступности/таймаута движка, не отсутствие
зрения у ModLens).

- AC-6 (`internal/screen`): `Window.OnActiveWorkspace` (`json:"on_active_workspace"`);
  `parseActiveDesktop` (`wmctrl -d`), `parseXdotoolGeometry`; `Agent.Windows`
  уточняет геометрию через `xdotool getwindowgeometry --shell` и выставляет
  `workspace`, `on_active_workspace`, `on_screen` (окно на другом WS —
  `visible:false`, `on_screen:false`). `Agent.Screenshot` с `window_id` на
  `:99` снимает окно напрямую (`import -window <id>`, fallback root) и для
  неактивного WS возвращает `WINDOW_NOT_VISIBLE`. На `:0`
  `parseHyprlandClients` ставит `OnActiveWorkspace = visible && mapped && !hidden`.
- AC-7 (`internal/ocr`, `internal/app`): `ocr.Result` — `Lines []Line`
  (`json:"lines,omitempty"`), `Occluded`, `OccludedBy`, `Warnings`;
  `Result.Compact()` разворачивает `blocks[].lines[]` в плоские `lines[]` без
  `words` (не мутируя исходник). Инструмент `ocr` принимает `detail`
  (`compact` по умолчанию, `full` — старые `blocks[].lines[].words[]`), валидирует
  его до снимка и возвращает compact по умолчанию. `ParseTSV` копирует
  `Occluded/OccludedBy/Warnings`.
- AC-8 (плагин `0.4.2`): `ROUTING_TEXT` — `windows` с workspace-полями;
  для текста — полноэкранный `ocr {screen}` без `window_id` (compact
  `text`+`lines[]` с `bbox_logical`), `window_id` только для активного окна;
  `modlens_read_image` работает и для текстовой модели (ModLens использует
  собственный vision-движок), `read_image` — для нативно мультимодальных
  моделей; при зависании/недоступности ModLens — откат на `ocr`, без
  бесконечных повторов.

Verify log v0.4.1:

- `internal/app/ocr_test.go` (compact/full/invalid detail), новые
  `internal/screen/geometry_test.go`, `internal/ocr/compact_test.go`;
  `scripts/e2e-ocr.sh` `check_ocr` понимает compact `lines[]` и full `blocks[]`.
- `gofmt` ok, `go vet ./...` exit 0, `go test ./...` exit 0, `go build -o
  bin/computer-used ./cmd/computer-used` ok, `node --check dsh-plugin/index.js`
  ok, `bash -n scripts/e2e-ocr.sh` ok.
- `CU_E2E_NO_BUILD=1 timeout 170 ./scripts/e2e-ocr.sh` exit 0 (agent/window
  HELLO, agent/region HELLO, INVALID_ARGUMENT ×2, WINDOW_NOT_FOUND, user/window
  USER, overlay read, user/region USER, cleanup; compact-путь проверен).
- Живой зонд на `:99`: скрытый Chromium `0x00e00002` (WS1) — `on_active_workspace:false`,
  `on_screen:false`, `screenshot window_id` → `WINDOW_NOT_VISIBLE`; xterm
  `0x01c0000c` rect `{41,82,1044,274}` (вместо wmctrl `y=82`/`104`), `ocr`
  compact — 3 строки, `ocr` окна — точный текст, `occluded:false`.
- Деплой v0.4.1: коммит `09a622a`, tag `v0.4.1` в `origin`; `~/.agent` коммит
  `93e5a41` (manifest `computer-use` `v0.4.1`, pin плагина `09a622a0...`);
  `agent-core sync` + `agent-core profile sync --force` exit 0 (установлен
  `dsh-computer-use 0.4.1`), `agent-core plan` exit 0, `agent-core profile
  status` exit 0, `agent-core doctor`: `mcp-computer-use 25 ok`; повторный
  `CU_E2E_BIN=~/.agent/bin/computer-used CU_E2E_NO_BUILD=1 ./scripts/e2e-ocr.sh`
  exit 0; для нового ROUTING_TEXT в DSH нужен перезапуск `agent-core.service`.

### Исправление формулировки v0.4.2 (2026-12-25)

В v0.4.1 ошибочно запретили `modlens_read_image` для текстовых моделей.
На самом деле ModLens — это плагин, дающий зрение текстовым моделям через
собственную vision-модель; его зависание в тесте — не повод запрещать
инструмент. В промпте `0.4.2`: `modlens_read_image` разрешён и для текстовых
моделей, `ocr` рекомендован для текста и `bbox_logical`, при зависании/ошибке
ModLens — откат на `ocr`.
- Проверки v0.4.2: `node --check dsh-plugin/index.js` ok; коммит `c8b682c`,
  tag `v0.4.2` в `origin`; `~/.agent` коммит `05a0298` (manifest `v0.4.2`, pin
  `c8b682cc...`); `agent-core sync` + `profile sync --force` exit 0 (установлен
  `dsh-computer-use 0.4.2`), `plan`/`profile status` exit 0, `doctor`:
  `mcp-computer-use 25 ok`; бинарь `~/.agent/tools/computer-use/v0.4.2/bin/computer-used`.

### Исправления v0.4.3 (2026-12-25)

По договорённости с пользователем сделаны P1–P3, P4 (lease в одноразовом
CLI) не менялся.

- P1, темп записи `:99`: в `internal/screen/record.go` цикл `xwd` спал
  фиксированные `1/fps - 0.065` секунды и успевал захватить намного больше
  кадров за секунду, чем `fps` в `-framerate`; видео при `fps=15` шло в
  замедлении в несколько раз. Теперь цикл `Agent.RecordPlan` сверяется с
  абсолютными метками `date +%s%N` (`start + n*PERIOD_NS`) и спит только
  остаток до следующего кадра; `PERIOD_NS = 1e9/fps`, `DATE` ищется как
  `date`/`CU_DATE`.
  - Проверка: `go test ./...` exit 0; живая запись `:99`
    `record start fps=15 duration_sec=3` → ffprobe `duration=3.000000`,
    `nb_frames=45`, `avg_frame_rate=15/1`; прежний дефект давал ~111 с
    видео при 39 с реального времени.
- P2, курсор `:0`: `User.MovePointer` использовал полный шаг до 25 px;
  при ускорении Hyprland диагональный шаг 16×24 px давал перелёт и
  устойчивое колебание (`POINTER_CALIBRATION_FAILED: курсор в (776,516),
  цель (760,540)`). `pointerStep` демпфирует шаг вдвое (scale 0.5) с
  сохранением ограничения 25 px; логика вынесена в `movePointer` для теста
  без `ydotool`.
  - Проверка: `TestMovePointerDampsPointerAcceleration` (симуляция
    ускорения 1.5–2×, 6 траекторий) проходит; live на пустом ws5:
    `click` в (776,516), (760,540), (960,540), (100,100) — `click: ok`,
    150–417 мс, курсор в пределах ±1 px; ws4/Zen восстановлен.
- P3, версия: единая `internal/version.Version = "0.4.3"` используется в
  `computer-used version` и `mcp` `serverInfo`; синхронизированы
  `dsh-plugin/package.json` (0.4.3), `overlay/default.nix` (0.4.3),
  `dsh-plugin/README.md`. Проверка: `bin/computer-used version` →
  `computer-used 0.4.3`; MCP `initialize` → `serverInfo.version=0.4.3`;
  `node --check dsh-plugin/index.js && node --check dsh-plugin/client.js` ok.
- Деплой v0.4.3 (2026-12-25): коммит `58a316d`, аннотированный tag `v0.4.3`
  (SSH-подпись) в `origin`; `~/.agent`: manifest `v0.4.3`, шаблон профиля
  pin `58a316d…::path:dsh-plugin`; `agent-core sync` exit 0 (установлен
  `/home/kyomufs/.agent/tools/computer-use/v0.4.3/bin/computer-used`,
  `render` без изменений), `profile sync --force` exit 0
  (`dsh-computer-use 0.4.3`), `plan`/`profile status`/`status` exit 0,
  `doctor --only mcp-computer-use` → `25 ok`, `bin/computer-used version`
  → `computer-used 0.4.3`.

### Зависшая плашка REC (2026-12-25)

Причина: `record.Manager` обновлял `recording.json` только из
`Start/Stop/List`. При авто-остановке (`duration_sec=2`) или выходе
рекордера по ошибке одноразовый CLI-процесс уже завершался, и оверлей
продолжал показывать `REC`, пока кто-нибудь не вызовет `record status`.
Решение:
- `Manager.Start` запускает горутину `cmd.Wait()` → `finalizeExited()`
  (финализация state.json + `syncIndicatorLocked`) и отдельный короткий
  helper `computer-used __record-watch <pid> <dir> <overlay>` в новой
  сессии, переживающий CLI-процесс; при выходе рекордера helper обновляет
  `state.json` и переписывает `recording.json` в `active:false`;
- регрессионный тест `TestAutoFinalizeIndicatorWithoutManagerCall`:
  после старта короткой записи опрашивается только `recording.json`
  (без `List/status`), плашка гаснет сама.
- Проверка: `go test ./internal/record ./internal/app ./internal/mcp` exit 0;
  live CLI `record start agent fps=15 duration_sec=2` → сразу
  `recording.json active:true`, через 3.5 с без вызовов `record` —
  `{"version":1,"active":false}`, в `state.json` статус `completed`,
  ffprobe `duration=2.000000`, `nb_frames=30`, watcher завершился.
  Live на развёрнутом `~/.agent/bin/computer-used` v0.4.3: запись
  `fps=15 duration_sec=1` → через 2.8 с без вызовов `record`
  `recording.json` `{"version":1,"active":false}`, state `completed`
  (`rec-ae6c3b9b`, 3117 B), watcher завершился. Для загрузки новой
  версии в уже работающем DSH нужен перезапуск `agent-core.service`.
