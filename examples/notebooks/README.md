# Jupyter-тетрадки `ruspell` (Google Colab и локальный Jupyter)

Интерактивные тетрадки для знакомства с библиотекой `ruspell v0.5.5` (часть открытой экосистемы [rulemma.ru](https://rulemma.ru/), [онлайн-инструменты](https://rulemma.ru/tools/), [HTTP API](https://rulemma.ru/api/), пакет [PyPI](https://pypi.org/project/ruspell/)): разбор четырёхслойной модели, вклада биграмм и сегментации, защиты правильных слов, нативного Python-пакета без зависимостей и сравнения с `Hunspell`, `SymSpell`, `LookupCompound`, `autocorrect` и `pyspellchecker`.

### Список тетрадок

| Тетрадка | Что разбирает | Colab |
|---|---|---|
| [01 · Биграммы, склейки, защита слов и бенчмарк](01_spellcheck_and_benchmarks.ipynb) | Состав 4-слойной модели (`model/manifest.json`), чистый доменный набор, 50 контрастных пар `Safe` / `Balanced`, 5-ступенчатая абляция, бенчмарк (`RUSpellRU`, `MultidomainGold`) и Go-пример `05` | [Открыть](https://colab.research.google.com/github/DimaKorshikov/ruspeller/blob/v0.5.5/examples/notebooks/01_spellcheck_and_benchmarks.ipynb) |
| [02 · Нативный Python-пакет, батчи и оверлеи](02_python_bindings_and_batch.ipynb) | Подключение `ruspell` из Python через `ctypes` (0 зависимостей), проверка версий и C-ABI (`ABI=1`), координаты Python / UTF-8 / UTF-16, zero-copy `with_whitelist`/`with_overrides`, `fix_batch` и `fix_tsv` | [Открыть](https://colab.research.google.com/github/DimaKorshikov/ruspeller/blob/v0.5.5/examples/notebooks/02_python_bindings_and_batch.ipynb) |

### Локальный запуск

```bash
make build-lib
jupyter notebook examples/notebooks/
```
