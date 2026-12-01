# ruspell WebAssembly (`cmd/ruspell-wasm`)

Два профиля сборки для запуска в браузере (рекомендуется внутри **Web Worker**, чтобы не блокировать основной поток UI):

1. **Тонкий профиль (`bin/ruspell-thin.wasm`)** — только раскладка `EN↔RU` и защитные правила без файлов модели:
   ```bash
   make build-wasm-thin
   ```
2. **Полный профиль с подгрузкой по запросу (`bin/ruspell-core.wasm`)** — мгновенно стартует в режиме раскладки, а затем принимает файлы модели (`manifest.json`, `unigrams.tsv.gz`, `valid_words.fc.gz`, `bigrams.tsv.gz`) в Web Worker через `ruspellInit(filesMap)` или `ruspellLoadTable(name, uint8Array)`:
   ```bash
   make build-wasm-core
   ```

Координаты `check` возвращают поля `utf16_pos` и `utf16_len`, напрямую совпадающие со срезом `text.slice(c.utf16_pos, c.utf16_pos + c.utf16_len)` в JavaScript (включая emoji и суррогатные пары).

### Контракт вызовов в Web Worker (`core`)

- `ruspellInit({ "manifest.json": Uint8Array, ... })` и `ruspellLoadTable(name, Uint8Array)` принимают строго `Uint8Array` / `Uint8ClampedArray` (не сырой `ArrayBuffer`) с контролем бюджета (до `32 МиБ` на файл и `64 МиБ` суммарно) до выделения памяти.
- `ruspellCall("fix", text, opts?)` и `ruspellCall("check", text, opts?)` всегда обрабатывают строковый `text` целиком как буквальный текст (включая `{}` и JSON-строки); необязательный третий аргумент `opts` передаётся обычным JS-объектом (`{ profile: "balanced", by_words: true, ... }`). Также поддерживается явный объект запроса `ruspellCall("fix", { text: "...", by_words: true })`.

### Замеры в браузере (Playwright Chromium, `v0.4.0`)

Два отдельных контекста замера: выделенный **Web Worker (1× CPU)** (с замером `requestAnimationFrame` на основном потоке UI) и **прямой запуск (`window.runDirect`)** в мобильном viewport `390×844` под проверенным `CDP Emulation.setCPUThrottlingRate(4)`. В колонке памяти указан объём **линейной памяти WASM** (`instance.exports.mem.buffer.byteLength`).

| Профиль | По сети (gzip-9) | Контекст исполнения | Старт | Загрузка модели | p50 вызова | Линейная память WASM | Max frame UI | Рекомендация |
|---|---:|---|---:|---:|---:|---:|---:|---|
| `ruspell-thin.wasm` | `877 КиБ` | Web Worker (1× CPU) | `43.0 мс` | `0 мс` | `0.2 мс` | `25.8 МиБ` | `16.7 мс` | Мобильные и десктопные браузеры |
| `ruspell-thin.wasm` | `877 КиБ` | Прямой запуск (4× CPU) | `139.9 мс` | `0 мс` | `0.6 мс` | `25.8 МиБ` | — | Быстрый старт даже на слабом CPU |
| `ruspell-core.wasm` + `unigrams.tsv.gz` | `1.36 МиБ` | Web Worker (1× CPU) | `59.0 мс` | `1.45 с` | `0.2 мс` | `118.1 МиБ` | `16.8 мс` | Фоновый Web Worker (десктоп / мощные смартфоны) |
| `ruspell-core.wasm` + `unigrams.tsv.gz` | `1.36 МиБ` | Прямой запуск (4× CPU) | `164.2 мс` | `7.01 с` | `0.3 мс` | `118.1 МиБ` | — | Загружать только в фоне Web Worker |
| `ruspell-core.wasm` + полная модель (`4.82 МиБ`) | `5.89 МиБ` | Web Worker (1× CPU) | `34.9 мс` | `8.08 с` | `0.2 мс` | `222.1 МиБ` | `16.8 мс` | Только десктопный Web Worker |
