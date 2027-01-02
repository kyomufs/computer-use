---
id: computer-use-performance-fast-path
class: T3
status: active
updated: 2027-01-02
scope_paths: internal/**, dsh-plugin/**, docs/**, README.md
---

# computer-use performance fast path

## Problem

По замерам v0.4.5 (`internal/app/speedup_test.go`, e2e на :99 и :0) базовый цикл
«действие → наблюдение» тратит время на полный PNG для модели, обычный OCR при
ошибке AT-SPI, закрытый цикл `ydotool` при перемещении курсора на :0 и медленный
`xdotool type --delay 12` на :99. Агент вынужден делать лишние раунды, чтобы понять
результат и найти текст для клика.

## Goal

Сделать типичный цикл наблюдения и ввода предсказуемо быстрым без потери надёжности
и без ослабления policy/audit:

1. Кадр для модели по умолчанию — JPEG ≤1280 px (оригинальный PNG остаётся в `path`).
2. Один read-only инструмент `observe` сам выбирает лучший доступный источник
   наблюдения: AT-SPI snapshot → быстрый компактный OCR → JPEG-скриншот, и умеет
   приложить кадр к текстовому ответу.
3. `click` умеет `target_text`: локальный OCR находит строку и кликает по её центру,
   не требуя отдельного раунда `ocr` → `click`.
4. На :0 `MovePointer` использует Lua-диспетчер Hyprland как быстрый путь и
   проверяет фактическую позицию курсора; при неудаче откатывается на прежний
   замкнутый цикл `ydotool`.
5. На :99 задержка `xdotool type` снижается с 12 мс до 2 мс (переопределяется
   `CU_TYPE_DELAY_MS=0..100`).
6. Документация, MCP prompt и e2e предпочитают `observe`/`batch observe` и сообщают
   новые значения по умолчанию.

## Out of scope

- Полный стриминг видео/аудио как в Skydive: MCP-транспорт «запрос → ответ».
- Изменение политики доступа: `observe` — read-only; `click target_text` остаётся
  write-действием с `confirm`/`lease_id` и аудитом.
- OCR-кэш между разными кадрами и фоновый прогрев Tesseract.
- Замена `ydotool click`/`type`/`key` на другие инструменты :0.
- Новые зависимости и изменения NixOS-модуля.

## Acceptance

- AC-1 (кадр по умолчанию): `screenshot`/`window_screenshot` без аргументов формата
  возвращают `image/jpeg` с шириной ≤1280 (если исходник шире), `path` указывает на
  неизменённый PNG; явный `format=png` без `max_width` сохраняет исходный размер,
  `max_width=0` — явный запрет уменьшения, `quality` — качество JPEG.
  check: `go test ./internal/app -run 'TestScreenshotDefaultFastModelImage|TestScreenshotModelImageCompression|TestWindowScreenshotModelImageCompression'`.
- AC-2 (`observe`): read-only инструмент с `mode=auto|a11y|ocr|screenshot`; auto при
  успешном `Snapshot` возвращает kind=a11y; при ошибке Snapshot переходит на OCR
  `fast=true` и `Compact()`; при ошибке OCR возвращает JPEG-кадр с `ocr_error`, если
  `include_image=true`. `include_image=false` не запускает съёмку для a11y.
  check: `go test ./internal/app -run 'TestObserve'`.
- AC-3 (`click target_text`): при `target_text` без `x/y` делает свежий снимок,
  ищет подстроку без учёта регистра в строках OCR (индекс `match_index`), переводит
  bbox в глобальные/оконные координаты, фокусирует окно при `window_id`, кликает в
  центр; при отсутствии — `TEXT_NOT_FOUND` без клика; `x/y` и `target_text`
  взаимоисключающие; policy требует подтверждение/аренду как для обычного `click`.
  check: `go test ./internal/app -run 'TestClickTargetText'`.
- AC-4 (курсор :0): `tryHyprlandCursorMove` проверяет позицию после `hyprctl dispatch`
  (≤150 мс) и возвращает ошибку при промахе; `User.MovePointer` при ошибке быстрого
  пути использует `movePointer`; замкнутый цикл и его тесты не меняются.
  check: `go test ./internal/screen -run 'TestMovePointer|TestTryHyprlandCursorMove'`
  и замер `./scripts/e2e-99.sh`/`./scripts/bench-0.sh`.
- AC-5 (быстрый ввод :99): `Agent.Type` передаёт `--delay 2` по умолчанию,
  `CU_TYPE_DELAY_MS` переопределяет задержку; невалидное значение — ошибка.
  check: `go test ./internal/screen -run 'TestAgentTypeDelay'`.
- AC-6 (документация и промпт): README, docs/design.md, MCP prompt dsh-plugin и
  описания инструментов описывают default JPEG/1280, `observe`, `batch.observe`,
  `target_text`; старые упоминания «PNG по умолчанию» исправлены.
  check: `go test ./...` и `go vet ./...`, затем `go build ./...`.
- AC-7 (быстрый захват :99 и sharpen для OCR): `Agent.Screenshot` сначала
  использует `xwd` + `decodeXWD` + Go-кроп/PNG, при ошибке/неподдерживаемом XWD
  откатывается на `import`; `prepareFastPNG` применяет `imageutil.Sharpen`,
  поэтому Tesseract psm 3 на уменьшенном кадре читает кнопку `CLICK ME`, а
  `click target_text` не уходит в полный OCR-fallback.
  check: `go test ./... -run 'TestDecodeXWD|TestSharpen'` и смоук на :99
  демо-страницы (observe → click target_text → verify), `./scripts/e2e-99.sh`.

## Decisions

- `observe` не заменяет `snapshot`/`find`/`ocr`: это верхнеуровневый read-only выбор
  источника; проверенные точечные инструменты остаются для предсказуемого вызова.
- OCR-фолбэк в `observe` использует `fast=true`; при мелком тексте агент вызывает
  `ocr` с `fast=false` или `mode=ocr fast=false`.
- `target_text` ищет в строках, не в словах: координаты строки достаточно для клика,
  а `match_index` разрешает неоднозначность.
- Быстрый путь курсора не считается успешным только по ответу `ok`: обязательна
  проверка `hyprctl cursorpos -j`; иначе fallback.
- `CU_TYPE_DELAY_MS` ограничен диапазоном 0..100; 0 допустим для приложений, которые
  не теряют символы.

## Plan

1. Default fast model image + тесты; `observe` tool + тесты; `click target_text` +
   тесты; обновить описания инструментов.
2. Быстрый Hyprland-курсор с проверкой/fallback + тесты; env-задержка Agent.Type +
   тесты.
3. Обновить README/docs/design.md/MCP prompt.
4. `gofmt`, `go test ./...`, `go vet ./...`, `go build ./...`; замеры на :99/:0;
   независимый review; исправить находки; коммит и push.

## Verify log

- 2027-01-02: Hyprland `hyprctl dispatch 'hl.dsp.cursor.move({ x = ..., y = ... })'`
  возвращает `ok` и перемещает курсор в абсолютные координаты (проверено на :0).
- 2027-01-02: `gofmt -l .` пусто, `go vet ./...` exit 0, `go test ./...` exit 0,
  `node --check dsh-plugin/index.js` exit 0, `go build ./...` exit 0.
- 2027-01-02: смоук на `:99`: `observe mode=ocr` вернул `text` и JPEG, 0.546 с;
  `click` с `target_text` по `window_id` вернул `click: ok`.
- 2027-01-02: найден и исправлен дефект быстрого OCR: на разреженном кадре
  (xterm на пустом фоне) Tesseract psm 3 на уменьшенной копии возвращал пустой
  текст. `RecognizeWith(Fast)` теперь повторяет распознавание на полном PNG при
  пустом результате (`TestRecognizeWithFastEmptyFallsBackToFull`), а `click
  target_text` при быстром промахе ищет на полном кадре
  (`TestClickTargetTextRetriesFullOCR`).
- 2027-01-02: независимое ревью нашло P1: явный `format:"png"` без `max_width`
  наследовал лимит 1280 и молча уменьшал PNG. Исправлено: явный PNG без
  `max_width` сохраняет исходный размер (`TestScreenshotDefaultFastModelImage`);
  e2e-скрипты явно запрашивают PNG там, где проверяют геометрию файла.
- 2027-01-02: `Agent.Screenshot` на `:99` переведён на `xwd` + Go XWD v7
  (декодер `internal/screen/xwd.go`, fallback `import`); `prepareFastPNG`
  применяет unsharp mask `imageutil.Sharpen`. Замеры CLI (3 прогона):
  `screenshot` 111–134 мс, `ocr fast eng` 396–404 мс, `observe auto` 551–563 мс,
  `click target_text` 530 мс (fresh) / 166 мс (кэш после `observe`).
  DSH-агент на демо-странице: observe/click/observe 1.61 с против 3.76 с на
  v0.4.6, полный прогон 24.9 с против 32.8 с; `go test ./...` exit 0.
