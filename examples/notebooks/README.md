# Jupyter-тетрадки `ruspell` (Google Colab и локальный Jupyter)

Интерактивные тетрадки для изучения 3-слойной модели `ruspell`, проверки метрик Zero-Harm (`F1` против `Broken Rate`) и честного сравнения с `Hunspell`, `SymSpell`, `autocorrect` и `pyspellchecker`.

### Список тетрадок

| Тетрадка | Что разбирает | Colab |
|---|---|---|
| [01 · Gate 1: Zero-Harm, раскладка и бенчмарк](01_ruspell_gate1_zero_harm.ipynb) | Разбор 3-слойной модели (`model/manifest.json`), 4 золотых наборов, сводной таблицы `benchmarks/results.json` (`RUSpellRU`, `MultidomainGold`, `RuSpellGold`, `Broken Rate`) и запуск Go-примера `examples/04_load_model` | [Открыть](https://colab.research.google.com/github/DimaKorshikov/ruspell/blob/main/examples/notebooks/01_ruspell_gate1_zero_harm.ipynb) |

> По мере выхода `v0.2.0` (биграммы, склейки/разрывы, CLI) и `v0.3.0` (Python `ctypes` wheels и браузерный WASM) сюда добавятся тетрадки с живым Python API, разбором профилей `safe` vs `balanced` и связкой `ruspell → rulemma`.

### Локальный запуск

```bash
jupyter notebook examples/notebooks/
```
