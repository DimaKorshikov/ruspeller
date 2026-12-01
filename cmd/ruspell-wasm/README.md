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
