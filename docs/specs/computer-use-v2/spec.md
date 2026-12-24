---
id: computer-use-v2
class: T3
status: draft
updated: 2026-12-24
scope_paths: internal/**, cmd/**, scripts/**, dsh-plugin/**, docs/**, README.md
---

# computer-use v2 — окна, координаты, Wayland/AT-SPI и удобное подтверждение

## Problem

Агент пользуется `mcp__computer-use__*` на реальном экране `:0` и на `:99`, но API v1
недостаточен:

1. `screenshot` умеет только весь экран (`screen`), без окна/области/монитора.
2. `focus` фокусирует окно по id без проверки результата и без выбора по title/app.
3. Ввод (`click`/`drag`/`scroll`/`type`/`key`) всегда глобальный; `click(window_id,x,y)`
   и относительных координат нет. На `:0` ранее наблюдалось расхождение абсолютных
   координат `ydotool` примерно в 2 раза.
4. `snapshot`/`find`/`click_ref`/`set_value` на `:0` возвращают `UNSUPPORTED`, хотя
   AT-SPI-шина пользователя доступна (`org.a11y.Bus` отвечает); Flutter/FlClash на
   Wayland отдаёт пустое дерево или таймаут без понятной ошибки.
5. `launch` работает только на `:99`, на `:0` — `UNSUPPORTED`.
6. `windows` не отдаёт мониторы, scale/transform, `on_screen`, minimized, z/перекрытия,
   логические/физические координаты; `windows` на `:99` вообще без геометрии.
7. В режиме `confirm` каждый клик/клавиша на `:0` требует отдельного `confirm: true`;
   нет аренды на окно/сессию и batch-режима для серии действий.

## Goal

Сделать MCP-инструменты computer-use предсказуемыми для агента на обоих экранах:
адресный скриншот окна/области/монитора с метаданными координат; надёжная
фокусировка и ввод относительно окна; семантика AT-SPI на `:0` там, где приложение
её отдаёт, с явной диагностикой и визуальным фолбэком через скриншоты и vision-модель
(modlens); запуск приложений в пользовательской
сессии; богатые метаданные окон/мониторов; удобные ограниченные подтверждения
(lease на окно/сессию и batch), не ослабляя `read`-режим и аудит.

В объём входят изменения `internal/screen`, `internal/app`, `internal/mcp`,
`cmd/computer-used`, тесты, скрипты e2e, `dsh-plugin`
(список команд/версия/документация), `README.md`, `docs/design.md`,
`docs/specs/computer-use-v2/spec.md` и NixOS-модуль `computer-use.nix`
(X11-утилиты `xprop`/`xwininfo`). OCR не входит. Изменения в `nixos-config` —
отдельный коммит/деплой.

## Out of scope

- Принудительное включение семантики внутри Flutter/FlClash или иных приложений;
  локальный OCR/`tesseract` и собственный OCR-движок. Визуальный фолбэк — скриншоты
  и внешняя vision-модель/modlens (`modlens_readimage`), не часть computer-use.
- Фоновый ввод в неактивное окно на `:0` в обход композитора (Wayland не даёт
  глобального протокола; ввод идёт только в активное окно).
- Управление `:0` без фокуса/через XTest; замена `ydotool` на Hyprland-плагин.
- Полноценный z-order всех toplevel-окон Hyprland, если IPC его не отдаёт:
  отдаём честный `z_hint` + `z_source` + геометрические `occluded_by`.
- Новый UI настроек в DSH под lease/batch (настройки плагина не меняются по смыслу).
- Маскирование секретов в аргументах аудита (`text`/`value` сейчас пишутся в
  `audit.jsonl`) — отдельная задача, см. Found.

## Acceptance

- AC-1 (адресный скриншот): `screenshot` принимает взаимоисключающие `window_id` или
  `region:{x,y,w,h}` и опциональный `display`; есть `window_screenshot(screen, window_id)`;
  ответ — PNG + JSON-метаданные (`path` — локальный PNG для vision/modlens,
  `coordinate_space`, `source_rect_logical`, `image_px`, `monitor`, `scale`,
  `transform`, `occluded`, `occluded_by`).
  check: `go test ./...` (unit на валидацию/кроп/метаданные) и `./scripts/e2e-99.sh`
  (размеры PNG окна/области совпадают с геометрией; exit 0).
- AC-2 (фокус): `focus_window` выбирает окно по `window_id|title|app` (exact → unique
  substring, иначе `AMBIGUOUS_WINDOW`/`WINDOW_NOT_FOUND`), активирует и проверяет
  `activewindow`; `focus` остаётся совместимым алиасом. При `window_id` в
  `click/drag/scroll/type/key` сервер фокусирует и повторно проверяет окно
  непосредственно перед вводом; при несовпадении ввод не отправляется, ошибка
  `FOCUS_MISMATCH`/`FOCUS_FAILED`.
  check: `go test ./...` + `./scripts/e2e-99.sh` + `./scripts/e2e-user.sh` (фокус по
  id/title/app, ввод в проверенное окно; exit 0).
- AC-3 (координаты относительно окна): при `window_id` `x,y` (и `x1,y1,x2,y2` у drag,
  опциональные `x,y` у scroll) — логические координаты относительно переданной
  геометрии окна; выход за границы → `OUT_OF_BOUNDS`; без `window_id` — глобальные
  логические координаты. На `:0` исправлено позиционирование `ydotool`: после
  `click(window_id,x,y)` курсор/клик попадает в целевую точку (проверка
  `hyprctl cursorpos -j` и запись файла тестовым xterm).
  check: `./scripts/e2e-user.sh` (probe-окно пишет файл после window-relative
  click/type; exit 0).
- AC-4 (Semantics на `:0`): `User` использует AT-SPI пользовательской сессии
  (`DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus`,
  `AT_SPI_BUS_ADDRESS` из `org.a11y.Bus.GetAddress`); `snapshot/find/click_ref/
  set_value/apps` работают для приложений с деревом; недоступность/таймаут — явная
  ошибка `A11Y_UNAVAILABLE` с `reason`/`hint` за ограниченное время, без зависания.
  Для Flutter/FlClash с пустым деревом — структурированная ошибка, после которой
  агент использует `window_screenshot` (PNG + `path`) → vision/modlens →
  window-relative click; OCR-тула и OCR-зависимостей нет.
  check: `go test ./...` + `./scripts/e2e-user.sh` (capabilities/snapshot; exit 0).
- AC-5 (launch на `:0`): `launch(screen="user", command, args)` запускает отсоединённый
  процесс в сессии пользователя через `systemd-run --user` (fallback — `setsid` с
  env сессии), передаёт Wayland/Hyprland/DBus-переменные, возвращает `pid/unit/log`;
  не использует shell; окно появляется в `windows user`.
  check: `./scripts/e2e-user.sh` (запуск xterm-пробы на `:0` и её закрытие; exit 0).
- AC-6 (метаданные): `windows` отдаёт `display/monitor`, `scale`, `transform`,
  `rect` в логических координатах, `on_screen`, `visible`, `minimized`, `focused`,
  `floating`, `fullscreen`, `pid`, `z_hint`, `z_source`, `occluded_by`; новый
  `displays` отдаёт границы мониторов и физические/логические размеры.
  Screenshot-метаданные содержат ту же систему координат. На `:99` точный
  stacking order X11; на `:0` `z_hint` — `focusHistoryID` (0 = самый недавний),
  `z_source:"focus_history"`; перекрытие вычисляется геометрически.
  check: `go test ./...` (синтетика scale/transform/negative x) + `./scripts/e2e-user.sh`
  (оба монитора 1920x1080 при scale 1, поля присутствуют; exit 0).
- AC-7 (подтверждение): `grant_access` создаёт lease на окно (или `"*"`-сессию для
  `:0`) с TTL и списком действий, только при `confirm:true`; write-инструменты
  принимают `lease_id` и он валиден только для matching screen/window/action и до
  истечения TTL; `revoke_access` отзывает; `read` никогда не обходится lease/confirm.
  `batch` выполняет до 50 write-действий (без вложенного batch/launch) с одним
  `confirm`/lease, последовательно, останавливается на первой ошибке, аудирует
  каждое действие (`lease_id`/`batch_id`).
  check: `go test ./...` (policy/lease/batch/audit unit + MCP grant/revoke/batch) +
  `./scripts/e2e-user.sh` (постоянная MCP-сессия: без confirm — `CONFIRM_REQUIRED`;
  с lease — ввод проходит; после revoke/истечения — снова `CONFIRM_REQUIRED`;
  batch с lease, stop-on-error, `read`-deny; exit 0).
- AC-8 (контракт/документация/сборка): `computer-used tools` содержит все новые
  инструменты (и старые 16), `go vet ./...`, `go test ./...`, `go build -o
  bin/computer-used ./cmd/computer-used`, `gofmt -l .` пуст, README/design/plugin
  README/COMMANDS синхронизированы; nix-модуль собирается с новыми пакетами.
  check: `go vet ./... && go test ./... && test -z "$(gofmt -l .)"` (exit 0);
  `./scripts/e2e-99.sh` (exit 0); в nixos-config `./tools/ch/ch` и
  `nixos-rebuild build --flake .#asusfx506hc` (exit 0).

## Plan

### Phase 1 — фундамент чтения и адресного ввода

| # | Шаг (вертикальный срез) | Файлы | Проверка | Зависит |
| --- | --- | --- | --- | --- |
| S1 | Модели `Rect/Display/Window` (расширенные поля), `Capabilities`, `Displays()/Capabilities()` у `Agent` и `User`; `windows` отдаёт геометрию и метаданные на обоих экранах (`wmctrl`/`xdotool`/`xprop` + `_NET_CLIENT_LIST_STACKING` для `:99`; `hyprctl -j clients/monitors` для `:0`), новый тул `displays` (и базовый `capabilities`), юнит-тесты на парсинг/флаги. | `internal/screen/common.go`, `agent.go`, `user.go`, `internal/app/app.go`, `internal/mcp/server_test.go`, новый `internal/screen/parse_test.go` | `go test ./...`; `computer-used call displays '{"screen":"user"}'`; e2e `:99` xterm-геометрия | — |
| S2 | Чистый пакет преобразований логических координат в пиксели скриншота (scale/transform/несколько мониторов, отрицательные x) + `Backend.Screenshot(ScreenshotOptions)` с `window_id`/`region`/`display`; Go-кроп PNG; новые `window_screenshot` и расширенный `screenshot` с JSON-метаданными; на `:0` съёмка нужного выхода `grim -o` и кроп, на `:99` — `import -window root` + кроп; ошибки `WINDOW_NOT_VISIBLE`/`REGION_OUT_OF_BOUNDS`/`INVALID_ARGUMENT`, предупреждение `occluded`; в JSON-метаданных есть `path` — локальный PNG для vision/modlens. | `internal/screen/types.go` (новый), `coords.go` (новый), `agent.go`, `user.go`, `internal/app/app.go`, тесты `coords_test.go`, `app_test.go` (fake backend) | `go test ./...`; `./scripts/e2e-99.sh` (окно/область/дисплей + метаданные); `computer-used call window_screenshot ...` на `:0` | S1 |
| S3 | `WindowSelector` (id/title/app) и `focus_window` (+ совместимый `focus`); `ActiveWindow()`/проверка фокуса после активации (`xdotool getactivewindow`/`wmctrl` на `:99`, `hyprctl -j activewindow` на `:0`); мьютекс ввода на экран; `window_id` в `click/drag/scroll/type/key` с проверкой фокуса перед каждым вводом, относительными координатами и `OUT_OF_BOUNDS`; исправление абсолютного `ydotool` (`hyprctl cursorpos -j` калибровка/проверка перед кликом). | `internal/screen/common.go`, `agent.go`, `user.go`, `internal/app/app.go`, новые тесты `input_test.go`; обновить `internal/mcp/server_test.go` | `go test ./...`; `./scripts/e2e-99.sh` (фокус по title/app, ввод в окно после смены фокуса, файл-результат); `./scripts/e2e-user.sh` (probe xterm, window-relative click/type) | S1, S2 |

### Phase 2 — возможности пользовательской сессии

| # | Шаг | Файлы | Проверка | Зависит |
| --- | --- | --- | --- | --- |
| S4 | `User` semanticEnv для AT-SPI сессии `:0` (сессионная шина + `org.a11y.Bus.GetAddress` + Wayland/Hyprland env, таймауты); `Snapshot/Find/ClickRef/SetValue/Apps` для `User` через `agent-desktop`; структурированные ошибки `A11Y_UNAVAILABLE`/`A11Y_TIMEOUT` с `reason`/`hint`; `capabilities` показывает доступность a11y и приложений; тесты на парсинг/ошибки/таймаут; ручная проверка Zen/FlClash. | `internal/screen/user.go`, новый `semantic.go` (или общие helper'ы), `internal/app/app.go`, тесты | `go test ./...`; `computer-used call snapshot '{"screen":"user","app":"FlClash"}'` → быстрый JSON `A11Y_UNAVAILABLE`, `apps user` → список; e2e `:0` для доступного приложения | S1 |
| S5 | `User.Launch`: `systemd-run --user --collect --unit=computer-use-launch-<...> --setenv=...` (env `:0`: `XDG_RUNTIME_DIR`, `WAYLAND_DISPLAY`, `HYPRLAND_INSTANCE_SIGNATURE`, `DISPLAY=:0`, `DBUS_SESSION_BUS_ADDRESS`, `XDG_SESSION_TYPE=wayland`, `XDG_CURRENT_DESKTOP`, PATH; лог в `~/.cache/computer-use/launch-user.log`), fallback `setsid`, возврат `pid/unit`, без shell; `launch` в app для `user`/`agent`; юнит-тесты сборки env и команды. | `internal/screen/user.go`, `agent.go` (сигнатура Launch), `internal/app/app.go`, тесты, `scripts/e2e-user.sh` | `go test ./...`; e2e `:0`: `launch user xterm -class CUProbe -title CUProbe -e sleep 20`, появление в `windows user`, закрытие своего pid; `:99` launch регрессия | S1 |

### Phase 3 — подтверждения и релиз

| # | Шаг | Файлы | Проверка | Зависит |
| --- | --- | --- | --- | --- |
| S6 | Lease-подтверждения: `grant_access`/`revoke_access`, `policy.Lease` (screen, window_id или `*`-сессия, actions, TTL, expires_at, id), `Policy.Check` с учётом lease и запретом обхода `read`; `lease_id` в write-тулах; `batch` (≤50 действий, только write-тулы ввода/фокуса/ref, один confirm/lease, stop-on-error, per-action audit с `batch_id`/`lease_id`); тесты policy/lease/batch/audit + обновление описаний схем. | `internal/policy/policy.go`, `lease.go` (новый), `internal/app/app.go`, `access.go` (новый), `internal/audit/audit.go`, тесты `policy_test.go`, `lease_test.go`, `access_test.go`, `audit_test.go`, `mcp/server_test.go`, `scripts/e2e-user.sh` | `go test ./...`; `./scripts/e2e-user.sh` lease/expiry/revoke/batch/read-deny | S3 |
| S7 | Синхронизация контракта и релиз: обновить `dsh-plugin` (COMMANDS на все новые тулы, версия, README, строка ROUTING_TEXT про координаты/окно/lease), `README.md`, `docs/design.md`; проверить количество тулов; полный verify gate; собрать `bin/computer-used`; задеплоить: nixos-config `ch`/`nixos-rebuild build` → switch, коммит/пуш репозитория, обновить pinned SHA плагина в `~/.agent` при изменении `dsh-plugin`, `agent-core profile sync --force`, перезапуск DSH/agent-core для нового MCP-бинаря; e2e `:99` и `:0` после деплоя. | `dsh-plugin/index.js`, `dsh-plugin/README.md`, `dsh-plugin/package.json`, `README.md`, `docs/design.md`, `scripts/*`, `bin/computer-used` (пересборка) | `go vet ./... && go test ./... && test -z "$(gofmt -l .)"`; `./scripts/e2e-99.sh`; `./scripts/e2e-user.sh`; `computer-used tools | jq 'length'`; nix build/switch exit 0; проверка нового процесса MCP | S1–S6 |

## Decisions

- **Координатная система API — логические координаты композитора.** Все `x,y,w,h` в
  `windows`/вводе/`region` — логические; скриншоты — физические пиксели, их
  привязка возвращается в JSON-метаданных. Это устраняет неоднозначность на
  мониторах с `scale != 1` и при `transform`; why: Hyprland `clients`/`monitors`
  работают в логических координатах, а `grim` — в физических.
- **`screenshot` остаётся одним тулом с опциями + `window_screenshot`-алиас.**
  Why: агент может пользоваться привычным `screenshot` и явным адресным вызовом;
  `window_id` и `region` взаимоисключающие, `display` уточняет `region`.
- **Фокус — обязательная проверка, а не побочный эффект.** Перед каждым вводом с
  `window_id` сервер заново получает геометрию и `activewindow`; на `:0` гарантия
  best-effort (мьютекс только внутри нашего процесса; Wayland не даёт глобальной
  блокировки фокуса). Why: честная семантика вместо ложного «гарантировано».
- **`z_hint` на `:0` — `focusHistoryID` + геометрическое перекрытие.** Hyprland
  `hyprctl clients -j` не отдаёт точный stacking index toplevel-окон (есть
  `focusHistoryID`, `visible`, `hidden`, `monitor`, `workspace`, `at`, `size`).
  На `:99` используем точный `_NET_CLIENT_LIST_STACKING`; на `:0` явно помечаем
  `z_source:"focus_history"`. Why: не выдумывать z-order, которого нет в IPC.
- **Окно на `:0` снимается кропом вывода, если оно видимо; скрытое/на другом
  воркспейсе — ошибка `WINDOW_NOT_VISIBLE`.** Перекрытое окно физически содержит
  пиксели перекрывающего; возвращаем `occluded:true` и `occluded_by` (композитор
  Wayland не даёт per-window offscreen capture без специального протокола).
- **Подтверждение — два независимых механизма:** `lease_id` (явное разрешение на
  окно/сессию с TTL и whitelist действий, отзываемое) и `batch` (одна серия
  последовательных действий с одним confirm, ≤50, stop-on-error). `read`-режим
  всегда запрещает ввод, даже с lease/confirm. Why: убирает клики по одному,
  сохраняя контроль пользователя и аудит.
- **OCR не используется; визуальный фолбэк — скриншоты + vision/modlens.**
  `screenshot`/`window_screenshot` возвращают PNG и локальный путь `path`
  (для `modlens_readimage`) + JSON-метаданные координат; агент читает изображение
  vision-моделью и кликает по window-relative координатам. OCR-тулов и `tesseract`
  в NixOS нет. Why: vision покрывает Flutter/иконки/сложную раскладку и не тащит
  OCR-зависимость; точные bbox текста остаются у AT-SPI там, где оно доступно.
  Для Flutter/FlClash `snapshot` вернёт структурированную ошибку — агент переходит
  на `window_screenshot` → vision/modlens → `click(window_id,x,y)`.
- **Запуск на `:0` — через `systemd-run --user`** (транзиентный юнит, явные env,
  `--collect`, лог в кеш), fallback `setsid` только если systemd-run недоступен.
  Why: процесс не живёт в cgroup MCP и получает окружение Wayland/Hyprland.
- **Тул-сет расширяется аддитивно; старые 16 тулов и их аргументы сохраняются**
  (кроме исправления багов и новых необязательных параметров). Why: не ломать
  существующего агента и промпт DSH.

## Risks and rollback

| Риск | Сигнал | Митигация |
| --- | --- | --- |
| `ydotool` absolute-координаты на `:0` не откалибровать линейно (ранее видели ~2×) | e2e-курсор не совпадает с целью, клик мимо | S3 начинается с калибровочного probe `hyprctl cursorpos` до/после; при нелинейности перейти на относительное перемещение от текущей позиции или явно задокументировать+ошибку `POINTER_CALIBRATION_FAILED`; не отправлять клик без проверки позиции |
| Wayland-окно перекрыто/на скрытом воркспейсе → скриншот не тот | визуально чужой контент, `occluded:true`/`WINDOW_NOT_VISIBLE` | проверять `visible/on_screen` до съёмки; предупреждать `occluded_by`; e2e с перекрытием |
| Гонка фокуса на `:0` между проверкой и uinput | ввод ушёл в другое окно | per-screen mutex, повторная проверка `activewindow` непосредственно перед вводом, ошибка без ввода; документировать best-effort; e2e с намеренной сменой фокуса |
| `systemd-run --user` недоступен/не поднимает GUI | `launch user` ошибка или окно не появляется | предварительный probe `systemctl --user is-system-running`; fallback `setsid` с тем же env; вернуть понятную ошибку и `launch.log`; e2e с xterm-пробой |
| Vision-модель/modlens недоступна или ошибается в координатах | агент не читает UI/кликает мимо | отдавать PNG + `path` + `image_px`/`source_rect_logical`/`scale`; AT-SPI — основной путь; явно указывать систему координат; визуальный фолбэк последний; OCR не добавлять |
| Lease обходит политику или остаётся после перезапуска/закрытия окна | тест `read`/чужое окно/просрочка | проверять screen+window_id+action+expiry на каждом вызове; `read` всегда deny; lease только in-memory, TTL потолок; ревокация; unit-тесты на негативные случаи |
| Расширенные `windows`/`screenshot` ломают существующего агента/плагин | DSH-агент не находит поля, `mcp/server_test.go`, UI-список команд | сохранять старые поля/имена; добавлять новые поля и тулы; обновить тесты (count), plugin COMMANDS, README; проверить на живом DSH после деплоя |
| NixOS-сборка/switch задевает пользовательскую сессию | build/switch exit != 0 или пропал :0 | `nixos-rebuild build` сначала, затем switch; бэкап nixos-config; изменения только в `computer-use.nix`; e2e после перезапуска DSH |
| `audit.jsonl` пишет чувствительные `text`/`value` | секреты в журнале | вне объёма; запись в Found; в lease/batch добавить id, но не менять формат аргументов без отдельного решения |

## Status

### Done (verified)
| What | Evidence |
| --- | --- |
| План v2 записан в `docs/specs/computer-use-v2/spec.md`; код v1 не изменялся | `git status --short` (новый файл spec) |
| План пересмотрен по решению пользователя (m03407): OCR исключён, фолбэк — screenshot → vision/modlens → window-relative click | `git status --short` → только `?? docs/specs/` (код v1 не изменялся) |
| S1: расширены модели `Rect/Display/Window`/`Capabilities`, добавлены `Displays()`/`Capabilities()` и парсеры `wmctrl`/`xdpyinfo`/`hyprctl`; `windows` отдаёт geometry/display/scale/transform/visible/minimized/focus/z_hint/occluded_by; добавлены тулы `displays` и `capabilities` (всего 18) | `gofmt -w ...`, `go test ./...` exit 0, `go vet ./...` exit 0, `test -z "$(gofmt -l .)"` exit 0; CLI-пробы `displays`/`capabilities`/`windows user`/`windows agent` exit 0 |
| S1 e2e на `:99`: запущен xterm-зонд, окно найдено с `display_id=0, monitor=screen0, scale=1, on_screen=true, visible=true, minimized=false, pid=10436, z_hint=0, z_source=wmctrl_order`, geometry 484x316 в точке 102,144; зонд завершён | `go run ./cmd/computer-used call launch ...` exit 0; `go run ./cmd/computer-used call windows '{"screen":"agent"}'` exit 0; `kill 10436` |
| S2: `ScreenshotOptions`/`ScreenshotMeta`, `internal/screen/coords.go` (scale/transform/несколько мониторов/отрицательные x), Go-кроп PNG, `window_screenshot` + расширенный `screenshot` с `path`/`coordinate_space`/`source_rect_logical`/`image_px`/`monitor`/`scale`/`transform`/`occluded`; ошибки `INVALID_ARGUMENT`/`REGION_OUT_OF_BOUNDS`/`WINDOW_NOT_FOUND`; всего 19 тулов | `go test ./...` exit 0, `go vet ./...` exit 0, `test -z "$(gofmt -l .)"` exit 0; `./scripts/e2e-99.sh` exit 0: window 484x316, region 484x316, display+region 200x100, full 1920x1080, PNG-размеры совпали с метаданными; `window_screenshot` на `:0` (окно code 1880x1021, `occluded:true`, `occluded_by:["0x643e43fad760"]`) exit 0 |
| S3: `WindowSelector` (`window_id`/`title`/`app`) и `focus_window` (+ совместимый `focus`), проверка фокуса через `xdotool getactivewindow`/`wmctrl` на `:99` и `hyprctl activewindow` на `:0`, мьютекс ввода на экран, `window_id` в `click/drag/scroll/type/key` с window-relative координатами и ошибками `OUT_OF_BOUNDS`/`FOCUS_FAILED`/`FOCUS_MISMATCH`; на `:0` `MovePointer` переведён на шаги ≤25 px с обратной связью по `hyprctl cursorpos`, а `withUSLayout` временно переключает клавиатуры Hyprland на US и возвращает исходную раскладку; всего 20 тулов | `gofmt -l .` пусто, `go test ./...` exit 0, `go vet ./...` exit 0; `./scripts/e2e-99.sh` exit 0 ×3; `./scripts/e2e-user.sh` exit 0 ×2 |
| S4: общий `semanticSession` (`internal/screen/semantic.go`) для `:99` и `:0`; `User` semanticEnv через сессионную шину и `org.a11y.Bus.GetAddress`; `Snapshot/Find/ClickRef/SetValue/Apps` на `:0`; структурированные `A11Y_UNAVAILABLE`/`A11Y_TIMEOUT` (JSON `code`/`reason`/`hint`); `capabilities` показывает `a11y.available=true`/`apps=true`/`launch=false`; тесты `semantic_test.go` (парсинг, шина, capability, apps/snapshot/find/ref, пустое дерево, таймаут `run`, `isEmptyTree`) | `gofmt -l .` пусто, `go test ./...` exit 0, `go vet ./...` exit 0, `go build` ok; `./scripts/e2e-user.sh` exit 0 (capabilities, apps=5, snapshot Throne 174 refs, NoSuchApp→`A11Y_UNAVAILABLE`); `./scripts/e2e-99.sh` exit 0 |
| S5: `User.Launch` в `internal/screen/launch.go`: `systemd-run --user --collect --unit=computer-use-launch-<...>` с env сессии `:0`, лог `~/.cache/computer-use/launch-user.log` (`600`), fallback `setsid` (`fallback:true`), возврат `pid/unit/log`; `Agent.Launch` возвращает `LaunchResult` (`pid/log`); `launch` в app отдаёт JSON для обоих экранов; `User.Capabilities` — `launch:true`, `confirm:true` на `:0`; тесты `launch_test.go`; `scripts/e2e-user.sh` проверяет CONFIRM_REQUIRED, systemd-run, окно, env сессии, лог и закрытие; `scripts/e2e-99.sh` парсит новый JSON | `gofmt -l .` пусто, `go test ./...` exit 0, `go vet ./...` exit 0, `go build` ok; `./scripts/e2e-user.sh` exit 0 (S5 launch + S4 + S3); `./scripts/e2e-99.sh` exit 0 (S2/S3) |
| S6: `Grant`/`Revoke` leases в памяти (`internal/policy/lease.go`: окно или `"*"`, whitelist действий, TTL 1–900 с, по умолчанию 60); `Policy.Check` проверяет lease после `confirm` и запрещает обход `read`; `grant_access`/`revoke_access`/`batch` в `internal/app/access.go` (batch 1–50 write-шагов, вложенные `confirm`/`lease_id`/batch/launch запрещены, stop-on-error `BATCH_STOPPED`, `audit.LeaseID`/`BatchID` в каждой записи); тесты `lease_test.go`, `access_test.go`, `audit_test.go`, MCP-сессия grant→revoke; всего 23 тула | `gofmt -l .` пусто, `go test ./...` exit 0, `go vet ./...` exit 0, `go build` ok; `./scripts/e2e-user.sh` exit 0 (MCP: lease type/key, отказ по окну/действию, revoke и TTL→CONFIRM_REQUIRED, session lease, batch с lease, stop-on-error, валидация, `read`-deny, аудит `lease_id`/`batch_id`); `./scripts/e2e-99.sh` exit 0 |
| S7: контракт v2 синхронизирован в `dsh-plugin` (`ROUTING_TEXT`: логические координаты, `window_id`-relative, `window_screenshot`→vision, lease/revoke/TTL/batch/read-deny; версия 0.2.0; README) и корневом README; коммит `ad73fce` и тег `v0.2.0` отправлены в `origin/main`; в `~/.agent`: manifest `computer-use` → `v0.2.0`, шаблон профиля → `github:kyomufs/computer-use#ad73fce6::path:dsh-plugin`, комментарий шаблона про 23 тула, коммит `62c28c0`; `agent-core sync`, `profile sync --force`, `doctor` (mcp-computer-use 23 ok), `plan`/`profile status` exit 0; установлен `~/.agent/tools/computer-use/v0.2.0/bin/computer-used`, симлинк `~/.agent/bin/computer-used` → `v0.2.0`; e2e на задеплоенном бинаре `:99`/`:0` exit 0 | `node --check` ok; `go vet ./...`, `go test ./...`, `gofmt -l .` пусто; `computer-used tools` → 23; `agent-core plan` exit 0; `CU_E2E_BIN=$HOME/.agent/bin/computer-used CU_E2E_NO_BUILD=1` оба e2e exit 0. Nix-модуль в v2 не менялся (OCR исключён, новых системных пакетов нет): `nixos-rebuild switch` не выполнялся, т.к. в `~/.config/nixos-config` есть чужие незакоммиченные правки (`zenbrowser.nix`, `hypr/_rules.nix`, `portal.nix`, `flclash/package.nix`). Живой DSH (`pid 3577`, MCP-ребёнок `pid 3630`) ещё работает на старом процессе/плагине до перезапуска `agent-core.service` |

### Doing
- S1–S7 реализованы и задеплоены в файлы; остался только перезапуск живого DSH.

### Next
- Перезапустить `agent-core.service` (вне этой сессии, т.к. он её обслуживает):
  `XDG_RUNTIME_DIR=/run/user/1000 DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus systemctl --user restart agent-core.service`;
  после перезапуска проверить в Settings → Computer Use и новый MCP-процесс.

### Blocked
- Нет.

## Found (not fixed)

| file:line | symptom | risk | where |
| --- | --- | --- | --- |
| `internal/app/app.go:124-130` | `audit()` пишет все `args` как есть, включая `type.text`/`set_value.value` | секреты/пароли в `audit.jsonl`; отдельная задача на редакцию/хэш | вне scope v2 |

## Research

| claim | source | date | version | confidence |
| --- | --- | --- | --- | --- |
| Мониторы `:0`: eDP-1 1920x1080 scale=1 (0,0), HDMI-A-1 1920x1080 scale=1 (1920,0); `grim` всего экрана = 3840x1080 | локальный `hyprctl -j monitors`, `identify` | 2026-12-24 | Hyprland 0.57.2 | high |
| `hyprctl -j clients` ключи: `address, class, title, at, size, workspace, monitor, mapped, hidden, visible, focusHistoryID, floating, fullscreen, pid`; отдельного z-index нет | локальный `hyprctl -j clients` (3 окна) | 2026-12-24 | Hyprland 0.57.2 | high |
| Пользовательская AT-SPI-шина: `org.a11y.Bus.GetAddress` на `unix:path=/run/user/1000/bus` → `unix:path=/run/user/1000/at-spi/bus_0`; `agent-desktop list-apps` видит `zen`, `FlClash`, `code` | локальный probe | 2026-12-24 | agent-desktop 2.7 | high |
| `agent-desktop snapshot --app FlClash --compact` на `:0` падает `TIMEOUT` 3000 ms; Flutter/Wayland может не отдавать дерево | локальный probe | 2026-12-24 | agent-desktop 2.7 | high |
| `grim -g '343,49 1234x1021'` создаёт PNG ровно 1234x1021 | локальный probe | 2026-12-24 | grim | high |
| `tesseract`, `xprop`, `xwininfo` отсутствуют в текущем PATH; `grim`, `slurp`, `wl-copy`, `convert`, `magick`, `xdotool`, `wmctrl` есть (`tesseract` не нужен — OCR исключён) | `command -v` loop | 2026-12-24 | текущая система | high |
| `agent-desktop` CLI принимает app/env и возвращает JSON `{ok, data, error}`; для `:99` уже используется `AT_SPI_BUS_ADDRESS` из `cu99` | `internal/screen/agent.go:62-113` | 2026-12-24 | код репо | high |
| На `:0` относительный `ydotool mousemove -x/-y`: 20 px ≈1×, 100 px ≈1.2×, 200–300 px ≈1.6–1.8× (ускорение Hyprland); активная русская раскладка даёт `ydotool type abc123` → `фис123`, `hyprctl switchxkblayout all 0` → `abc123`; scrolling-layout может оставлять окно частично вне монитора, `window_screenshot` кропает до пересечения с монитором | локальные пробы 2026-12-25 (`hyprctl cursorpos -j`, `hyprctl -j devices`, `switchxkblayout`, `grim -o`) | 2026-12-25 | Hyprland 0.57.2 | high |
| `:0` AT-SPI: `capabilities user` → `a11y.available=true, apps=true, launch=false`; `apps user` → 5 приложений (`zen`, `Throne`, `termix`, `.xdg-desktop-portal-gtk-wrapped`, `.AyuGram-wrapped`); `snapshot termix` 4 refs (~0.5 с), `Throne` 174 refs (~0.16 с); `NoSuchApp`/`FlClash` → `APP_NOT_FOUND` → `A11Y_UNAVAILABLE` (~0.2 с); `zen` → `AMBIGUOUS_TARGET`; пустое дерево и TIMEOUT покрыты unit-тестами | локальные пробы 2026-12-25 (`bin/computer-used call ...`) | 2026-12-25 | agent-desktop 2.7, Hyprland 0.57.2 | high |
| `:0` launch: `systemd-run --user` с env сессии создаёт окно xterm (pid совпадает с `MainPID`), процесс видит `DISPLAY=:0`, `WAYLAND_DISPLAY=wayland-1`, `HYPRLAND_INSTANCE_SIGNATURE`, `XDG_RUNTIME_DIR=/run/user/1000`, `DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus`, `XDG_SESSION_TYPE=wayland`, `XDG_CURRENT_DESKTOP=Hyprland`; лог `~/.cache/computer-use/launch-user.log`; `systemd-run` может дать `MainPID` не сразу — ожидание до 3 с, fallback `setsid` | локальный запуск + `scripts/e2e-user.sh` | 2026-12-25 | systemd, Hyprland 0.57.2 | high |

## Verify log

| date | command | exit |
| --- | --- | --- |
| 2026-12-24 | `git status --short` (после создания spec — только новый файл spec) | 0 |
| 2026-12-24 | `git status --short` (после правки spec: только новый каталог `docs/specs/`, код не изменён) | 0 |
| 2026-12-24 | `gofmt -w internal/screen/common.go internal/screen/parse.go internal/screen/agent.go internal/screen/user.go internal/app/app.go internal/mcp/server_test.go internal/screen/parse_test.go && go test ./...` | 0 |
| 2026-12-24 | `go vet ./...` | 0 |
| 2026-12-24 | `test -z "$(gofmt -l .)"` | 0 |
| 2026-12-24 | `go run ./cmd/computer-used call displays '{"screen":"user"}'` (2 монитора), `... displays '{"screen":"agent"}'` (screen0 1920x1080), `... capabilities` user/agent, `... windows '{"screen":"user"}'` | 0 |
| 2026-12-24 | `go run ./cmd/computer-used call launch '{"screen":"agent","command":"xterm","args":["-class","CUProbe","-title","CUProbe Window","-geometry","80x24+100+100"]}'`; `... call windows '{"screen":"agent"}'`; `kill 10436` | 0 |
| 2026-12-24 | `go run ./cmd/computer-used tools \| python3 ...` → 18 тулов, включая `displays`, `capabilities` | 0 |
| 2026-12-24 | `gofmt -w ... && go test ./...` (S2, после исправления двух тестовых ожиданий) | 0 |
| 2026-12-24 | `go vet ./...` (S2) | 0 |
| 2026-12-24 | `./scripts/e2e-99.sh` (S2: окно/область/выход/полный экран + ошибки валидации; xterm-зонд убран в trap) | 0 |
| 2026-12-24 | `computer-used call window_screenshot '{"screen":"user","window_id":"0x643e441b2ab0"}'` и `... screenshot '{"screen":"user","display":0,"region":{"x":20,"y":49,"w":300,"h":200}}'` | 0 |
| 2026-12-24 | S3: `gofmt -l .` (пусто), `go test ./...`, `go vet ./...` | 0 |
| 2026-12-25 | `./scripts/e2e-99.sh` ×3 (фокус, window-relative ввод, ошибки) | 0 (3/3) |
| 2026-12-25 | `./scripts/e2e-user.sh` ×2 (focus title/app/id, type/key, click (363,79), window_screenshot 323x1021 — пересечение окна с монитором, cleanup фокуса/раскладки) | 0 (2/2) |
| 2026-12-25 | `GO` unit layout: `TestUSLayoutSwitches` (ru+US, US второй, нет US, битый JSON) | 0 |
| 2026-12-25 | S4: `gofmt -l .` (пусто), `go test ./...`, `go vet ./...`, `go build -o bin/computer-used ./cmd/computer-used`, `tools` → 20 | 0 |
| 2026-12-25 | S4 CLI: `capabilities user` (a11y/apps true, launch false), `apps user` (5), `snapshot user NoSuchApp` → `A11Y_UNAVAILABLE` 208 мс, `FlClash` → `A11Y_UNAVAILABLE` 198 мс, `termix` 523 мс (4 refs), `Throne` 158 мс (174 refs), `capabilities agent`/`apps agent`/`find user termix` | 0 / 1 (ожидаемые ошибки) |
| 2026-12-25 | `CU_E2E_NO_BUILD=1 ./scripts/e2e-user.sh` (S4: capabilities, apps, `A11Y_UNAVAILABLE`, snapshot Throne 174 refs, плюс регрессия S3) | 0 |
| 2026-12-25 | `CU_E2E_NO_BUILD=1 ./scripts/e2e-99.sh` (регрессия после выноса semantic-слоя) | 0 |
| 2026-12-25 | S5: `gofmt -l .` (пусто), `go test ./...`, `go vet ./...`, `go build -o bin/computer-used ./cmd/computer-used`, `tools` → 20 | 0 |
| 2026-12-25 | S5 CLI: `launch user` (caps `launch:true`; без confirm → CONFIRM_REQUIRED; с confirm → JSON pid/unit/log), окно `CU_LAUNCH_ENV` в `windows user`, env-маркер содержит все переменные сессии, `systemctl --user stop <unit>` закрывает окно | 0 |
| 2026-12-25 | S5 e2e: `./scripts/e2e-user.sh` (CONFIRM_REQUIRED, systemd-run launch, ожидание окна, env из процесса, лог, остановка unit, cleanup, плюс S4/S3) | 0 |
| 2026-12-25 | S5 регрессия: `./scripts/e2e-99.sh` после обновления парсинга JSON-ответа launch | 0 |
| 2026-12-25 | S6: `gofmt -l .` (пусто), `go vet ./...`, `go test ./...` (policy/lease, app/access, audit, mcp grant/revoke/batch), `go build -o bin/computer-used ./cmd/computer-used`, `bash -n scripts/e2e-user.sh` | 0 |
| 2026-12-25 | S6 e2e: `./scripts/e2e-user.sh` — постоянная MCP-сессия: lease type+key на `:0` выполнил команду, чужое окно/действие/без `window_id` → `POLICY_DENIED`, revoke → `CONFIRM_REQUIRED`, TTL 1 с → `CONFIRM_REQUIRED`, session lease, batch с lease, stop-on-error шаг 2/2 и 2/3, 7 кейсов валидации, `read`-deny, `lease_id`/`batch_id` в audit.jsonl; cleanup фокуса и раскладки | 0 |
| 2026-12-25 | S6 регрессия: `./scripts/e2e-99.sh` (S3/S2 на `:99`) | 0 |
| 2026-12-25 | S7: `node --check dsh-plugin/index.js dsh-plugin/client.js`; `git push origin main`; `git tag v0.2.0` + `git push origin v0.2.0`; `agent-core sync`; `agent-core profile sync --force`; `agent-core plan`; `agent-core profile status`; `agent-core doctor` (mcp-computer-use 23 ok); `~/.agent/bin/computer-used tools` → 23 | 0 |
| 2026-12-25 | S7 post-deploy: `CU_E2E_BIN=$HOME/.agent/bin/computer-used CU_E2E_NO_BUILD=1 ./scripts/e2e-99.sh` и `CU_E2E_BIN=$HOME/.agent/bin/computer-used CU_E2E_NO_BUILD=1 ./scripts/e2e-user.sh` (S6+S5+S4+S3 на установленном v0.2.0) | 0 / 0 |
