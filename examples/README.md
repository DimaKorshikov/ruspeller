# Примеры использования `ruspell`

Все локальные примеры работают без сети и внешних зависимостей и автоматически проверяются в CI командой `make test-examples`.

## Локальные примеры (`01..04`, пополняется на каждом этапе)

| Пример | Язык | Что показывает |
|---|---|---|
| [`01_layout_fixer`](01_layout_fixer/) | Go | Исправление неверной раскладки EN↔RU (`ghbdtn vbh → привет мир`, `gj;fkeqcnf → пожалуйста`, `[jhjij → хорошо`) с защитой брендов (`xiaomi`, `bosch`, `iphone`) |
| [`02_zero_harm_guardrails`](02_zero_harm_guardrails/) | Go | Защита от ложных правок: URL, email, артикулы (`RTX-4070`, `WD-40`), числа с единицами (`256гб`), римские цифры, повторы и подключение своих списков через `WithWhitelist` / `WithOverrides` |
| [`03_typo_correction_basics`](03_typo_correction_basics/) | Go | Униграммный SymSpell на байтовых аренах, ЙЦУКЕН и фонетические веса ошибок, структурированный вывод `Check()` (`Pos`, `Row`, `Col`, `Kind`, `Confidence`, `Candidates`) |
| [`04_load_model`](04_load_model/) | Go | Загрузка версионированной трёхслойной модели `ruspell.Load("model")` (3 022 123 известных формы, включая 65 000 униграмм, проверка SHA-256 `manifest.json`) и доменные оверлеи без копирования памяти |

## Интерактивные Jupyter-тетрадки (Google Colab)

См. [examples/notebooks/README.md](notebooks/README.md) — все `.ipynb` проверяются в CI на формат `nbformat 4`, пустые `outputs: []`, синтаксис и отсутствие секретов:
- [01_spellcheck_and_benchmarks.ipynb](notebooks/01_spellcheck_and_benchmarks.ipynb) — разбор трёхслойной модели, контрольных наборов, бенчмарка (`RUSpellRU`, `MultidomainGold`, доля испорченных слов) и запуск Go-примера.

*(По мере развития этапов `v0.2.0` → `v0.3.0` сюда добавятся примеры склеек/разрывов, профилей `safe` vs `balanced`, CLI, Python `ctypes` и связки `ruspell → rulemma`.)*
