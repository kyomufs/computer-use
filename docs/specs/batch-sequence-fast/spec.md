---
id: computer-use-batch-sequence-fast
class: T3
status: active
updated: 2027-01-02
scope_paths: internal/**, docs/**, README.md, dsh-plugin/**, scripts/**
---

# computer-use batch sequence fast path

## Problem

`batch` (v0.4.7) выполняет только write-шаги и умеет одно финальное наблюдение.
Агент всё ещё вынужден возвращаться в модель между «клик → дождаться окна/текста →
проверить результат → следующий клик», а внутри одного batch каждый write-шаг заново
перечисляет окна через `Windows()`. На `:0` ввод текста зависит от переключения
раскладки всех клавиатур Hyprland и ломается, если среди устройств есть
consumer-control клавиатура без `us`.

## Goal

Сделать `batch` полноценным быстрым исполнителем заранее заданного сценария и
закрыть типовые причины лишних round-trip'ов:

1. В `actions` batch разрешить read-only шаги `wait_for` и `assert` рядом с write-
   шагами. `wait_for` умеет ждать: окно (`id`/`window_id`/`title`/`window_app`),
   активное окно (`active_window`), текст AT-SPI (`text` + `app`) и текст OCR
   (`ocr_text` + `lang`/`fast`/`detail`, опционально `window_id`/`region`/`display`);
   поля `timeout_ms`, `poll_ms`; `ms` — пауза. `assert` проверяет те же условия
   немедленно (`ms`/`timeout_ms`/`poll_ms` запрещены) и при несоответствии
   останавливает batch с `ASSERT_FAILED`. Все аргументы read-шагов проверяются до
   выполнения первого действия.
2. На время batch удерживать input-lock экрана и кешировать `Windows()` (TTL 500 мс)
   через обёртку backend; при промахе резолва окна и в каждой итерации `wait_for`/
   `assert` кеш принудительно обновляется. `ActiveWindow` и снимки не кешируются;
   OCR использует существующий кеш по PNG (`CachePNG`).
3. В `type` добавить `paste: true`: на `:0` текст кладётся в clipboard через
   `wl-copy`, затем отправляется Ctrl+V evdev-кодами (`29`/`47`) без переключения
   раскладки. При недоступности paste backend возвращает понятную ошибку; policy,
   lease и audit остаются как у `type`.
4. Расширить standalone `wait_for` теми же условиями окна/активного окна/OCR и
   `poll_ms`, сохранив обратную совместимость `ms`, `id`, `text`.
5. Обновить описания инструментов, README, `docs/design.md`, MCP prompt, версию
   (`0.4.8`) и e2e-покрытие; подтвердить скорость замером.

## Out of scope

- Realtime-видео/аудио стриминг как Skydive и обсуждение моделей (пункт 2).
- Полноценный язык сценариев: ветвления, циклы, выражения, вложенные batch,
  произвольные read-инструменты в `actions` (разрешены только `wait_for`/`assert`).
- Новые внешние зависимости и изменения NixOS-модуля.
- Замена OCR/AT-SPI и изменение форматов существующих ответов `click`/`observe`.

## Acceptance

- AC-1 (batch read-steps): `actions` принимает `wait_for` и `assert`; `ms`, `id`,
  `window_id`, `title`, `window_app`, `active_window`, `text`, `app`, `ocr_text`,
  `lang`, `fast`, `detail`, `window_id`/`region`/`display` (для OCR), `timeout_ms`,
  `poll_ms`. Неверные аргументы отклоняются до любых действий. Read-шаги не требуют
  `confirm`/`lease`, аудируются с `batch_id`; write-шаги по-прежнему требуют
  policy/lease по действию и окну. Первый неуспешный `assert`/таймаут `wait_for`
  останавливает batch (`BATCH_STOPPED: шаг i/n (tool): ...`), последующие действия
  не выполняются. check: `go test ./internal/app -run 'TestBatchPrevalidatesReadStepsBeforeWrites|TestBatchReadOnlyWorksInReadMode|TestBatchAssertFailureStopsAndSkipsObservation'`.
- AC-2 (windows cache): в batch несколько write-шагов по одному `window_id` вызывают
  `Windows()` у backend не более одного раза, пока кеш свеж; промах `window_id`
  вызывает повторный запрос и заканчивается `WINDOW_NOT_FOUND`, если окна нет;
  `wait_for`/`assert` обновляют список окон на каждой итерации. check:
  `go test ./internal/app -run 'TestBatchSequenceWaitAssertAndWindowCache|TestBatchWindowCacheRefreshesOnMiss|TestBatchWaitForMSInvalidatesWindows|TestBatchFocusWindowRefreshesWindowCacheOnMiss'`.
- AC-3 (`type paste`): `type` с `paste:true` вызывает paste-метод backend; на `:0`
  это `wl-copy` + `ydotool key 29:1 47:1 47:0 29:0` без `hyprctl`-переключения
  раскладки. `paste:true` на backend без paste даёт `UNSUPPORTED`; policy/lease/audit
  и фокус проверяются как для обычного `type`. check:
  `go test ./internal/app -run 'TestTypePasteBackendAndFallback'` и
  `go test ./internal/screen -run 'TestUserPaste'`.
- AC-4 (standalone wait_for): `wait_for` поддерживает `window_id`, `title`,
  `window_app`, `active_window`, `ocr_text`, `poll_ms`; старые `ms`, `id`, `text`
  работают как раньше. check: `go test ./internal/app -run 'TestWaitForConditionVariants|TestWaitForDisplaySchemaIsInteger'`.
- AC-5 (docs/checks): описания `batch`/`wait_for`/`type`, README, `docs/design.md`,
  MCP prompt и версия обновлены; `gofmt -l .` пусто, `go vet ./...`, `go test ./...`,
  `node --check dsh-plugin/index.js`, `go build ./...` — exit 0; `./scripts/e2e-99.sh`
  проходит и содержит сценарий batch с wait/assert; независимый review не имеет P0/P1.

## Decisions

- Расширяем существующий `batch`, а не вводим новый инструмент: сохраняется
  26-инструментный контракт, единый confirm/lease/audit и финальное `observe`.
- `assert` — batch-only псевдо-инструмент; отдельный MCP-инструмент не добавляется.
- Read-шаги в batch не требуют lease: они не меняют состояние, как `observe`/
  `wait_for` вне batch. Write-шаги проверяются на каждом шаге, как раньше.
- `wait_for` и `assert` используют общий парсер `stepCondition`; `assert` вызывает
  проверку один раз (timeout=0). `wait_for` с `ms` — только пауза.
- `ActiveWindow()` и скриншоты не кешируются, чтобы не пропустить смену фокуса или
  изменившийся экран; кешируется только список окон, и только пока жив batch.
- `paste` на `:0` использует `wl-copy` и прямые evdev-коды Ctrl+V: это обходит
  проблему раскладок и быстрее посимвольного `ydotool type` для длинного текста.
  Clipboard пользователя при этом заменяется — это осознанный побочный эффект.
- `poll_ms` по умолчанию 100 мс (допустимо 25..5000); OCR-wait по умолчанию
  `fast=true`, `detail=compact`, `lang=rus+eng`, чтобы одна проверка занимала
  сотни миллисекунд, а не секунды.

## Plan

1. `internal/screen/layout.go`/`user.go`: `User.Paste`, команда Ctrl+V без
   переключения раскладки, unit-тест с временным PATH-стабом `wl-copy`/`ydotool`.
2. `internal/app`: общий `stepCondition` + `waitFor`/`assert`, расширение
   standalone `wait_for`; `type paste`; `parseBatchSteps` с read-шагами;
   `batchTool` с `cachedBackend`, удержанием lock, pre-validation и аудитом.
3. Expressive unit-тесты: batch wait/assert, остановка, аудит, pre-validation,
   кеш окон, деградация окна, type paste policy, standalone wait_for, screen paste.
4. Обновить документы/CMd prompt/версию, расширить e2e-99 сценарий.
5. `gofmt`, `go test ./...`, `go vet ./...`, `go build ./...`, `node --check`;
   e2e-99; замер batch-сценария; независимый review (P0/P1), исправить, повторить
   проверки; коммит, тег v0.4.8, push; обновить установленный Nix-пакет и DSH-плагин.

## Verify log

- 2027-01-02: spec заведён перед первой правкой кода; предыдущая веха v0.4.7
  (`0e8ad77`) проверена и установлена.
- 2027-01-02: `gofmt -l .` пусто, `go vet ./...` exit 0, `go test ./...` exit 0,
  `go build ./...` exit 0, `node --check dsh-plugin/index.js && node --check
  dsh-plugin/client.js` exit 0, `bash -n scripts/e2e-99.sh` exit 0.
- 2027-01-02: `./scripts/e2e-99.sh` exit 0; добавленный сценарий `batch` выполнил 9
  шагов (focus/assert/click/type/wait_for title/key/wait_for ms/assert), а
  `assert` с неверным `active_window` вернул `ASSERT_FAILED` и не выполнил
  следующий `key` (маркер не создан).
- 2027-01-02: замер на `:99` локальным бинарём v0.4.8 (7 прогонов после
  прогрева): эквивалентная последовательность focus/click/wait_for/click/wait_for
  отдельными CLI-вызовами — 5 вызовов, медиана 0.317 с (0.311–0.342); одним
  `batch` — 6 действий, медиана 0.289 с (0.285–0.302), ~1.10× по wall-clock при
  одном round trip и переиспользовании списка окон внутри batch.
- 2027-01-02: независимое ревью нашло P1: `focus_window`/`focus` не обновляли
  кеш окон при промахе, `wait_for.display` в схеме был строкой при integer в
  рантайме, а описание `batch` обещало предвалидацию всех шагов вместо read-only.
  Исправлено: общий `resolveWindowRefreshing` с одним refresh при
  `ErrWindowNotFound` для `inputWindow` и `focusTool`; схема `display` —
  `integer`; описание уточнено. Регрессионные тесты
  `TestBatchFocusWindowRefreshesWindowCacheOnMiss`,
  `TestWaitForDisplaySchemaIsInteger`; `go vet ./...`, `go test ./...`,
  `go build ./...` exit 0.
