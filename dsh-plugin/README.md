# dsh-computer-use

Плагин DeepSeek Harness для `computer-used`: host (`index.js`) и web-клиент
(`client.js`) в одном пакете.

- Host: `systemPrompt.section` с правилом про `:99`/`:0`, логические координаты и
  `window_id`-relative ввод, `window_screenshot`/vision, `ocr` (сначала AT-SPI
  `snapshot`/`find`; Tesseract для канвасов/картинок/точных `bbox_logical`), а
  также `grant_access`/`revoke_access`/`batch` (lease, TTL, `read`-deny);
  `tools.guard`, скрывающий `mcp__computer-use__*` при `enabled: false`;
  синхронизация MCP-записи `mcp-computer-use` через
  `pluginManager.setPluginEnabled`; owner-only маршруты
  `GET /computer-use/status` (6 проверок: `agent-screen`, `ydotoold`,
  `computer-use-overlay`, `:99`, зеркало, `:0`; 18 команд) и
  `POST /computer-use/view` (открывает `vncviewer -Shared 127.0.0.1:5999` —
  интерактивное окно, ввод уходит в `:99`).
- Клиент: слот `settings.section` (**Computer Use** — тумблер, статусы,
  проверка пакетов/команд, открытие зеркала) и кнопка **Agent screen** в
  `conversation.input.right` рядом с выбором модели. Данные — конфиг-форма
  (`form.set('enabled', next)`), статус — `GET /computer-use/status`.
- Версия `0.3.0`: контракт с 24 инструментами (`ocr`) и overlay-индикатором.
- Установка и нюансы (двойное объявление записи, `hmr.executing.exit`,
  `tigervnc`) описаны в корневом `README.md`, раздел «Плагин для DSH».

Проверка синтаксиса: `node --check index.js && node --check client.js`.
