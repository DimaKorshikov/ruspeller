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

### Замеры в браузере (Playwright Chromium, `v0.5.5`, модель `2026.12.11`)

Два отдельных контекста замера из `benchmarks/supplementary_v040.json`: выделенный **Web Worker (1× CPU)** (с замером `requestAnimationFrame` на основном потоке UI) и **прямой запуск (`window.runDirect`)** в мобильном viewport `390×844` под проверенным `CDP Emulation.setCPUThrottlingRate(4)`. Объём в колонке «По сети (gzip-9)» рассчитан из размеров файлов артефактов, время старта и загрузки модели отсчитывается **после** получения их байтов, а в колонке памяти указан объём **линейной памяти WASM** (`instance.exports.mem.buffer.byteLength`). Релизный прогон финальной сборки `v0.5.5` снят на общем сервере при фоновой нагрузке CPU.

| Профиль | По сети (gzip-9) | Контекст исполнения | Старт | Загрузка модели | p50 вызова | Линейная память WASM | Max frame UI | Рекомендация |
|---|---:|---|---:|---:|---:|---:|---:|---|
| `ruspell-thin.wasm` (`3.28 МиБ` raw) | `949.3 КиБ` | Web Worker (1× CPU) | `31.6 мс` | `0 мс` | `0.1 мс` | `25.9 МиБ` | `16.7 мс` | Мобильные и десктопные браузеры |
| `ruspell-thin.wasm` (`3.28 МиБ` raw) | `949.3 КиБ` | Прямой запуск (4× CPU) | `84.3 мс` | `0 мс` | `0.5 мс` | `25.9 МиБ` | — | Быстрый старт даже на слабом CPU |
| `ruspell-core.wasm` + `unigrams.tsv.gz` | `1.43 МиБ` (`1469.3 КиБ`) | Web Worker (1× CPU) | `23.7 мс` | `1.52 с` | `0.2 мс` | `126.1 МиБ` | `16.8 мс` | Фоновый Web Worker (десктоп / мощные смартфоны) |
| `ruspell-core.wasm` + `unigrams.tsv.gz` | `1.43 МиБ` (`1469.3 КиБ`) | Прямой запуск (4× CPU) | `82.5 мс` | `6.74 с` | `1.0 мс` | `118.1 МиБ` | — | Загружать только в фоне Web Worker |
| `ruspell-core.wasm` + полная модель (`4.83 МиБ`) | `5.97 МиБ` (`6114.0 КиБ`) | Web Worker (1× CPU) | `20.9 мс` | `10.94 с` | `0.2 мс` | `198.1 МиБ` | `16.8 мс` | Только десктопный Web Worker |
