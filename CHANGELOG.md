# Changelog

Все заметные изменения в `ruspell` фиксируются в этом файле.
Формат основан на [Keep a Changelog](https://keepachangelog.com/ru/1.1.0/), а проект следует [Semantic Versioning 2.0.0](https://semver.org/lang/ru/).

## [Unreleased]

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

- **Склейки и контекстные омофоны отложены в `v0.2.0`:** униграммный движок намеренно не меняет уже валидные слова (`не`/`ни`) и ещё не разделяет слитные фразы (`вообщем` → `в общем`, `ктото` → `кто-то`, `купитьтелефон` → `купить телефон`). Из-за этого на `RUSpellRU test` Precision равен `64.7%` (при очень низком `Broken Rate = 0.21%` на чистых словах).
- **Приватные списки брендов строго вне репозитория:** открытый `ruspell` содержит только базовую защиту международных брендов, фонотактику и `TitleCase`/аббревиатурные правила; отраслевые списки подключаются извне через zero-copy `WithWhitelist` / `WithOverrides`.

[Unreleased]: https://github.com/DimaKorshikov/ruspeller/compare/v0.1.0...HEAD
[0.1.0]: https://github.com/DimaKorshikov/ruspeller/releases/tag/v0.1.0
