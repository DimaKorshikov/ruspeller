# Примеры использования `ruspell`

Все локальные примеры работают без сети и внешних зависимостей и автоматически проверяются в CI командой `make test-examples`.

## Локальные примеры (`01..04`, пополняется на каждом этапе)

| Пример | Язык | Что показывает |
|---|---|---|
| [`01_layout_fixer`](01_layout_fixer/) | Go | Исправление неверной раскладки EN↔RU (`ghbdtn vbh → привет мир`, `gj;fkeqcnf → пожалуйста`, `[jhjij → хорошо`) с защитой брендов (`xiaomi`, `bosch`, `iphone`) |
| [`02_zero_harm_guardrails`](02_zero_harm_guardrails/) | Go | Контур Zero-Harm: защита URL, email, артикулов (`RTX-4070`, `WD-40`), чисел+единиц (`256гб`), римских цифр, повторов и zero-copy `WithWhitelist` / `WithOverrides` |
| [`03_typo_correction_basics`](03_typo_correction_basics/) | Go | Униграммный SymSpell на байтовых аренах, ЙЦУКЕН и фонетические веса ошибок, структурированный вывод `Check()` (`Pos`, `Row`, `Col`, `Kind`, `Confidence`, `Candidates`) |
| [`04_load_model`](04_load_model/) | Go | Загрузка версионированной 3-слойной модели `ruspell.Load("model")` (65k униграмм + 3.02M защитных форм, проверка SHA-256 `manifest.json`) и zero-copy доменные оверлеи |

## Интерактивные Jupyter-тетрадки (Google Colab)

См. [examples/notebooks/README.md](notebooks/README.md) — все `.ipynb` проверяются в CI на формат `nbformat 4`, пустые `outputs: []`, синтаксис и отсутствие секретов:
- [01_ruspell_gate1_zero_harm.ipynb](notebooks/01_ruspell_gate1_zero_harm.ipynb) — разбор 3-слойной модели, золотых наборов, бенчмарка `RUSpellRU` / `MultidomainGold` / `Broken Rate` и запуск Go-примера.

*(По мере развития этапов `v0.2.0` → `v0.3.0` сюда добавятся примеры склеек/разрывов, профилей `safe` vs `balanced`, CLI, Python `ctypes` и связки `ruspell → rulemma`.)*
