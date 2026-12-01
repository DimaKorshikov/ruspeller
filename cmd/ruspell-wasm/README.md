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
