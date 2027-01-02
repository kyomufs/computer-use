# dsh-computer-use

Плагин DeepSeek Harness для `computer-used`: host (`index.js`) и web-клиент
(`client.js`) в одном пакете.

- Host: `systemPrompt.section` с правилом про `:99`/`:0`, логические координаты,
  `workspace`/`on_active_workspace` у `windows` и `window_id`-relative ввод,
  `window_screenshot`/vision (`dsh-vision-lite`: `vision_describe`,
  `vision_ocr`; `ocr` — fallback и для точных `bbox_logical`),
  `ocr` (сначала AT-SPI `snapshot`/`find`; полноэкранный compact `ocr` без
  `window_id`; `detail:"full"` для вложенных blocks/words; `window_id` —
  активное окно), `record` (MP4 H.264: `:99` xwd+ffmpeg, `:0` wf-recorder с `confirm:true`,
  статус/путь, REC-плашка на `:0`), а
  также `grant_access`/`revoke_access`/`batch` (lease, TTL, `read`-deny);
  `tools.guard`, скрывающий `mcp__computer-use__*` при `enabled: false`;
  синхронизация MCP-записи `mcp-computer-use` через
  `pluginManager.setPluginEnabled`; owner-only маршруты
  `GET /computer-use/status` (6 проверок: `agent-screen`, `ydotoold`,
  `computer-use-overlay`, `:99`, зеркало, `:0`; 22 команды, включая
  `ffmpeg`/`xwd`/`wf-recorder`/`timeout`) и
  `POST /computer-use/view` (открывает `vncviewer -Shared 127.0.0.1:5999` —
  интерактивное окно, ввод уходит в `:99`).
- Клиент: слот `settings.section` (**Computer Use** — тумблер, статусы,
  проверка пакетов/команд, открытие зеркала) и кнопка **Agent screen** в
  `conversation.input.right` рядом с выбором модели. Данные — конфиг-форма
  (`form.set('enabled', next)`), статус — `GET /computer-use/status`.
- Версия `0.4.6`: контракт с 26 инструментами, включая read-only `observe`
  (авто-выбор AT-SPI → быстрый OCR → JPEG), JPEG по умолчанию 1280px для
  скриншотов модели, read-only `batch`-наблюдение с `settle_ms`, OCR с
  `detail=compact`/кэшем/fast-режимом с fallback на полный кадр, `click` по
  видимому тексту (`target_text`), быстрый указатель `:0` через Hyprland и
  уменьшенная задержка набора в `:99`.
- Версия `0.4.7`: захват `:99` через `xwd` + Go (fallback `import`) и sharpen
  для fast OCR — observe/click быстрее без потери распознавания меток.
- Версия `0.4.8`: `batch` умеет read-only `wait_for`/`assert` с окнами,
  активным окном, AT-SPI и OCR, кеширует список окон на время batch и
  останавливается на `ASSERT_FAILED`; standalone `wait_for` получил те же
  условия; `type paste:true` на `:0` вставляет через `wl-copy` + Ctrl+V без
  переключения раскладки.
- Установка и нюансы (двойное объявление записи, `hmr.executing.exit`,
  `tigervnc`) описаны в корневом `README.md`, раздел «Плагин для DSH».

Проверка синтаксиса: `node --check index.js && node --check client.js`.
