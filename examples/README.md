# Примеры использования `ruspell`

Все локальные примеры работают без сети и внешних зависимостей и автоматически проверяются в CI командой `make test-examples`.

## Локальные примеры (`01..05` и CLI, пополняется на каждом этапе)

| Пример | Язык | Что показывает |
|---|---|---|
| [`01_layout_fixer`](01_layout_fixer/) | Go | Исправление неверной раскладки EN↔RU (`ghbdtn vbh → привет мир`, `gj;fkeqcnf → пожалуйста`, `[jhjij → хорошо`) с защитой брендов (`xiaomi`, `bosch`, `iphone`) |
| [`02_zero_harm_guardrails`](02_zero_harm_guardrails/) | Go | Защита от ложных правок: URL, email, артикулы (`RTX-4070`, `WD-40`), числа с единицами (`256гб`), римские цифры, повторы и подключение своих списков через `WithWhitelist` / `WithOverrides` |
| [`03_typo_correction_basics`](03_typo_correction_basics/) | Go | Униграммный SymSpell на байтовых аренах, ЙЦУКЕН и фонетические веса ошибок, структурированный вывод `Check()` (`Pos`, `Row`, `Col`, `Kind`, `Confidence`, `Candidates`) |
| [`04_load_model`](04_load_model/) | Go | Загрузка версионированной модели `ruspell.Load("model")` (3 062 346 известных форм, 65 000 униграмм, 500 000 биграмм, проверка SHA-256 `manifest.json`) и доменные оверлеи без копирования памяти |
| [`05_cli_and_segmentation`](05_cli_and_segmentation/) | Go | Контекстные биграммы (`60 ват → 60 ватт`, `много фотографи → фотографий`), разделение `1→2` (`купитьтелефон`, `вообщем`), дефисы (`ктото → кто-то`), склейки `2→1`/`3→1` (`в ме сте → вместе`) и контраст `ProfileSafe` vs `ProfileBalanced` |
| [`cmd/ruspell`](../cmd/ruspell/) | CLI | Потоковый инструмент: `fix`, `layout`, `check --json`, `tsv --workers N` (детерминированный порядок строк), `info`, `version` |

## Интерактивные Jupyter-тетрадки (Google Colab)

См. [examples/notebooks/README.md](notebooks/README.md) — все `.ipynb` проверяются в CI на формат `nbformat 4`, пустые `outputs: []`, синтаксис, живое выполнение локальных ячеек и отсутствие секретов:
- [01_spellcheck_and_benchmarks.ipynb](notebooks/01_spellcheck_and_benchmarks.ipynb) — разбор 4-слойной модели, пошагового вклада биграмм и сегментации, контрольных наборов, бенчмарка (`RUSpellRU`, `MultidomainGold`, доля испорченных слов) и запуск Go-примеров.

*(На этапе `v0.3.0` сюда добавятся примеры Python `ctypes`, браузерного WASM и связки `ruspell → rulemma`.)*
