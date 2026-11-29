# Jupyter-тетрадки `ruspell` (Google Colab и локальный Jupyter)

Интерактивные тетрадки для знакомства с трёхслойной моделью `ruspell`, разбора защиты правильных слов и честного сравнения с `Hunspell`, `SymSpell`, `autocorrect` и `pyspellchecker`.

### Список тетрадок

| Тетрадка | Что разбирает | Colab |
|---|---|---|
| [01 · Защита слов, раскладка и бенчмарк](01_spellcheck_and_benchmarks.ipynb) | Состав трёхслойной модели (`model/manifest.json`), контрольные наборы, сводная таблица `benchmarks/results.json` (`RUSpellRU`, `MultidomainGold`, доля испорченных слов) и запуск Go-примера `examples/04_load_model` | [Открыть](https://colab.research.google.com/github/DimaKorshikov/ruspeller/blob/main/examples/notebooks/01_spellcheck_and_benchmarks.ipynb) |

> В следующих версиях (`v0.2.0` с биграммами и склейками, `v0.3.0` с Python-обёрткой и WebAssembly) здесь появятся тетрадки с живым Python API, сравнением строгого и сбалансированного профилей и связкой `ruspell → rulemma`.

### Локальный запуск

```bash
jupyter notebook examples/notebooks/
```
