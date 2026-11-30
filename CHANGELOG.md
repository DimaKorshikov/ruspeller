# Changelog

Все заметные изменения в `ruspell` фиксируются в этом файле.
Формат основан на [Keep a Changelog](https://keepachangelog.com/ru/1.1.0/), а проект следует [Semantic Versioning 2.0.0](https://semver.org/lang/ru/).

## [Unreleased]

## [0.1.1] - 2026-11-30

Исправляющий релиз по итогам независимого аудита Astra 6.2 (`medium`): закрыта лицензионная комплектность модели, усилена отказоустойчивость загрузчика и декодера, добавлена защита кириллицы с комбинируемыми знаками, введено явное квантование частот и обновлён версионированный оценщик (`v2.0`).

### Исправлено и усилено

- **Лицензионная атрибуция модели (`THIRD_PARTY_LICENSES`, `model/LICENSE`, `model/manifest.json`, `README.md`):**
  - явно разграничены лицензия кода (`MIT`) и лицензия комплектных данных `model/` (`CC-BY-SA-3.0` по OpenCorpora через `pymorphy3-dicts-ru 2.4.417150.4580142` + `MIT` для слоя современной лексики `rulemma` + `Unicode-3.0` для единиц Unicode CLDR 49);
  - убран внешний вспомогательный частотник с неоднозначными правами; модель `2026.11.2` собрана строго из обезличенных агрегированных частот письменной русской речи и документированных открытых источников.
- **Явное 64-уровневое квантование частот (`tools/build_model.py`, `tools/update_manifest.py`, `tools/release_check.py`):**
  - все частоты в `unigrams.tsv.gz` (65 000 записей, `296 КБ`) отображаются на 61 дискретный логарифмический уровень (`log10-grid-v1`, `[2..10 000 000]`), общий размер модели уменьшился до `1.98 МБ`, а допустимое множество уровней проверяется в `update_manifest.py --check` и `release_check.py --strict`.
- **Отказоустойчивый декодер и бюджеты загрузки (`arena.go`, `symspell.go`, `error_model.go`):**
  - устранена возможность `panic` при повреждённом `front-coded-v1` файле (контроль границ `runeOff`, переполнения префикса, длины слова и валидности UTF-8 до изменения состояния декодера);
  - добавлены бюджеты сжатого/распакованного размера, числа записей и арены (`ErrModelLimitExceeded`, защита от zip-bomb) и лимит длины для публичного `WeightedEditCost` и `suggestTypo`;
  - невалидные или нулевые частоты в TSV теперь возвращают ошибку вместо молчаливой подстановки `1`.
- **Строгий манифест, неизменяемый снимок и глубокая копия (`ruspell.go`, `guard.go`, `layout.go`):**
  - `model` и `manifest` объединены в единый неизменяемый снимок `engineSnapshot`, который считывается один раз на весь вызов `CheckWithOptions`;
  - `Manifest()` возвращает глубокую копию (включая `Files`, `Counts`, `SHA256`), исключая мутацию общего состояния и гонки;
  - `LoadTable("manifest.json", ...)` буферизует новый манифест и публикует его атомарно вместе с проверенными таблицами (при ошибке таблицы активная версия и модель остаются нетронутыми);
  - `LoadFS` больше не считает пустой `{"schema_version":1}` успешной загрузкой и строго валидирует SemVer, пути, SHA-256 и семантические счётчики.
- **Защита кириллицы с комбинируемыми знаками (`tokenizer.go`, `guard.go`, `tests/golden/golden_zero_harm.tsv`):**
  - знаки категории Unicode Mark (`\u0301`, NFD `\u0308`, `\u0306`) включаются в границы слова и защищаются от искажений (`приве́т`, `Ёлка`, `йогурт` сохраняются без изменений).
- **Оценщик `v2.0` и строгие проверки (`benchmarks/compare_models.py`, `tests/test_evaluator.py`, `tools/release_check.py`):**
  - раздельный учёт `broken_clean` (`0..100%`) и `extra_insertions`, независимая оценка соседних 1-к-1 замен, проверка равенства длин, SHA-256 отпечатки наборов, очищенный от пересечения с `train` срез `RUSpellRU`, отдельный отложенный срез раскладки (`EN→RU` и `RU→EN`) и раздельный контроль чистых строк для `FixLayout` и полного `Fix`;
  - `tools/release_check.py --strict` пересчитывает метрики напрямую из сырых счётчиков и проверяет все пороги (с явным отражением принятого отклонения униграммного `v0.1.x` по `RUSpellRU Precision`).
- **Обновлён `ROADMAP.md`:** добавлены этап расширенной оценки и ранних прототипов `v0.4.0`, запрет регрессии относительно прошлого тега, совместимость пар «старый/новый движок × модель», поправка `Pyodide / JupyterLite` и три свежих контекстных кейса обратной связи для `v0.2.0`.

## [0.1.0] - 2026-11-29

Первый публичный релиз `ruspell` — Zero-Harm корректора русских опечаток и неверной раскладки клавиатуры на чистом Go (`stdlib`, 0 зависимостей, MIT).

### Добавлено

- **Контракты версионирования (`version.go`, `doc.go`):** `Version = "0.1.0"`, `ABIVersion = 1`, `ModelSchemaVersion = 1` и пакетная документация для `pkg.go.dev`.
- **Ядро Go (`options.go`, `ruspell.go`, `memfs.go`, `tokenizer.go`, `guard.go`, `layout.go`, `error_model.go`, `arena.go`, `symspell.go`):**
  - публичный API `Check` / `Fix` / `FixLayout` / `FixBatch`, профили `ProfileSafe` и `ProfileBalanced`, `Load` / `LoadFS` / `LoadMemory` / `LoadTable`, zero-copy `WithWhitelist` / `WithOverrides` и битовая маска опций классического Speller API;
  - lossless UTF-8 токенизатор и защитный контур Zero-Harm (URL, email, хештеги/упоминания, числа+единицы, артикулы, римские цифры/ГОСТ, КАПС, смешанный внутренний регистр `опереЖУ`, `TitleCase`-имена собственные в середине фразы, короткие аббревиатуры);
  - детектор и корректор раскладки `EN→RU` (с внутрисловной и граничной пунктуацией ЙЦУКЕН `gj;fkeqcnf`, `[jhjij`, `hf,jnf`, `k.,k.`, `'nj` и локализацией контекста в пределах фразы) и консервативный `RU→EN` (`руддщ цщкдв → hello world`, `знерщт → python`) с защитой брендов, латинских аббревиатур (`BBC`, `KFC`, `DST`) и конечной пунктуации (`Nettrader.`, `hl.`);
  - взвешенная модель ошибок ЙЦУКЕН + русская фонетика (`о/а`, `е/и`, `у/ю`, `о/е` после шипящих, `ь/ъ`, удвоения, перестановки) с длиной-зависимой шкалой `maxCost(qLen)` и безопасным коллапсом 3+ повторов букв (`каааак → как`);
  - плоские байтовые арены без GC-указателей + Bloom-фильтр + префиксный SymSpell (`symSpellMaxPrefixBucket = 128` для длинных слов вроде `электросамокат`) + 48-битная radix-таблица `compactValidSet` для 3 млн защитных форм в `~11.5 МБ` RAM.
- **Чистая 3-слойная открытая модель `model/` (`2026.11.1`, `2.06 МБ` на диске):**
  - `unigrams.tsv.gz` (`65 000` верифицированных униграмм);
  - `valid_words.fc.gz` (`2 957 123` чистых форм OpenCorpora без `Erro`/`Dist`/`Abbr` + живой русский 2018–2026 + единицы CLDR 49 + стандартные RU-сокращения в front-coded gzip);
  - `manifest.json` с `schema_version = 1`, `SHA-256`, счётчиками и атрибуцией + генераторы `tools/build_model.py` и `tools/update_manifest.py`.
- **Независимый стенд бенчмарков и графика (`benchmarks/`, `assets/`):**
  - `benchmarks/eval_ruspell`, `benchmarks/compare_models.py`, `benchmarks/render_charts.py`, `benchmarks/results.json`, `benchmarks/RESULTS.md` (`RUSpellRU F1 = 44.0%`, `MultidomainGold F1 = 42.2%`, `Broken Rate = 0.21% / 0.43%`, раскладка `0/2 020` поломок, `443k слов/с`, `40.4 МБ` RSS после загрузки);
  - журнально-акварельная обложка `assets/cover.jpg` и Light/Dark SVG-графики `assets/{benchmark,pipeline}-{light,dark}.svg`.
- **Тесты, примеры, Colab-тетрадка и GitHub-инфраструктура:**
  - золотые наборы `tests/golden/{golden_layout,golden_guardrails,golden_typos,golden_zero_harm}.tsv` и тест модели `TestBundledModelGate`;
  - 4 проверяемых Go-примера `examples/01..04` и Google Colab тетрадка `examples/notebooks/01_spellcheck_and_benchmarks.ipynb` (проверяются в CI через `tests/test_examples.py`);
  - `tools/release_check.py --strict`, `CONTRIBUTING.md`, шаблоны `.github/ISSUE_TEMPLATE/` (включая форму для Zero-Harm `false_positive`), `.github/PULL_REQUEST_TEMPLATE.md` и GitHub Actions CI.
- **Исследования и дорожная карта:** `ROADMAP.md`, `docs/research/2026-11-29-landscape-and-architecture.md` и `docs/research/2026-11-29-cross-language-competitors-and-bindings.md`.

### Осознанные компромиссы `v0.1.0`

- **Склейки и контекстные омофоны отложены в `v0.2.0`:** униграммный движок намеренно не меняет уже валидные слова (`не`/`ни`) и ещё не разделяет слитные фразы (`вообщем` → `в общем`, `ктото` → `кто-то`, `купитьтелефон` → `купить телефон`). Пропуски снижают Recall, а попытки исправить слитные несловарные токены одним словом (`wrong_fix`) вместе с единичными ложными правками (`broken_clean`) ограничивают Precision на `RUSpellRU test` уровнем `64.7%` на оценщике v1 (`69.4%` на оценщике v2 в `v0.1.1`) при очень низком `Broken Rate = 0.20–0.21%` на чистых словах.
- **Приватные списки брендов строго вне репозитория:** открытый `ruspell` содержит только базовую защиту международных брендов, фонотактику и `TitleCase`/аббревиатурные правила; отраслевые списки подключаются извне через zero-copy `WithWhitelist` / `WithOverrides`.

[Unreleased]: https://github.com/DimaKorshikov/ruspeller/compare/v0.1.1...HEAD
[0.1.1]: https://github.com/DimaKorshikov/ruspeller/compare/v0.1.0...v0.1.1
[0.1.0]: https://github.com/DimaKorshikov/ruspeller/releases/tag/v0.1.0
