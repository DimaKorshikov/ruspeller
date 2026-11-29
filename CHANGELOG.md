# Changelog

Все заметные изменения в `ruspell` фиксируются в этом файле.
Формат основан на [Keep a Changelog](https://keepachangelog.com/ru/1.1.0/), а проект следует [Semantic Versioning 2.0.0](https://semver.org/lang/ru/).

## [Unreleased]

### Добавлено

- Первичная инициализация публичного репозитория `ruspell` (MIT, Go `1.23`, 0 внешних зависимостей).
- Контракт версионирования в `version.go` (`Version = "0.1.0-dev"`, `ABIVersion = 1`, `ModelSchemaVersion = 1`) и smoke-тест `version_test.go`.
- Архитектурное исследование рынка, точных бенчмарков `AI Forever SAGE`, архитектуры `JamSpell` и Яндекс.Спеллера, а также обоснование выбора Go: `docs/research/2026-11-29-landscape-and-architecture.md`.
- Исследование конкурентов по всем 8 языковым экосистемам (Python, Go, JS/TS, PHP, C#/.NET, Java/Kotlin, Rust, Cloud/LLM), стратегия многоязычных биндингов (WASM + C-ABI) и 2-контурный план бенчмарков: `docs/research/2026-11-29-cross-language-competitors-and-bindings.md`.
- Дорожная карта `ROADMAP.md` с Gate-критериями (Zero-Harm / Broken Rate < 0.5%), единой политикой версионирования, планом проверяемых примеров/тетрадок и волнами многоязычных биндингов (`v0.1.0` → `v1.0.0`).
- Инфраструктура качества и CI: `tools/release_check.py`, `CONTRIBUTING.md`, `.github/workflows/ci.yml` и интеграционный раннер примеров `tests/test_examples.py`.
- Ядро `v0.1.0` на чистом Go (`stdlib`, 0 зависимостей):
  - публичный API и контракты `Options`, `ProfileSafe`/`ProfileBalanced`, `Check`/`Fix`/`FixLayout`/`FixBatch`, `LoadFS`/`LoadMemory`/`LoadTable`, zero-copy `WithWhitelist`/`WithOverrides`, совместимость с кодами и битовой маской классического Speller API (`options.go`, `memfs.go`, `ruspell.go`);
  - lossless UTF-8 токенизатор (`tokenizer.go`) и защитный контур Zero-Harm (`guard.go`: URL, email, хештеги, числа+единицы, артикулы, римские цифры/ГОСТ, КАПС, белый список, валидные слова);
  - детектор и корректор раскладки EN↔RU (`layout.go`) с обработкой внутрисловной/граничной пунктуации ЙЦУКЕН (`gj;fkeqcnf`, `[jhjij`, `hf,jnf`, `k.,k.`, `'nj`), двухпроходным контекстом коротких слов и защитой английских слов/брендов;
  - взвешенная модель ошибок ЙЦУКЕН + русская фонетика + удвоения + перестановки (`error_model.go`);
  - плоские байтовые арены без GC-указателей + Bloom-фильтр + префиксный SymSpell delete-индекс (`symSpellMaxPrefixBucket = 128` для точного префикса длинных слов вроде `электросамокат`) + 48-битная radix-таблица `compactValidSet` для 3 млн защитных форм в ~11.5 МБ RAM без GC-указателей (`arena.go`, `symspell.go`);
  - консервативная обратная раскладка `RU→EN` (`руддщ цщкдв → hello world`), локализация контекста раскладки по границам фраз/строк, защита латинских аббревиатур (`BBC`, `KFC`, `DST`) и конечной пунктуации (`Nettrader.`, `hl.`), защита `TitleCase` имён собственных в середине фразы, коротких русских аббревиатур, смешанного регистра (`опереЖУ`) и коллапс 3+ повторов букв (`каааак → как`);
  - версионированная 3-слойная открытая модель `model/` (`2026.11.1`, `2.06 МБ` на диске): `unigrams.tsv.gz` (65 000 чистых униграмм), `valid_words.fc.gz` (2 957 123 чистых форм OpenCorpora без `Erro`/`Dist`/`Abbr` + современный русский 2018–2026 + единицы СИ/IT и стандартные RU-сокращения в front-coded gzip) и `manifest.json` с SHA-256 и атрибуцией; генераторы `tools/build_model.py` и `tools/update_manifest.py`;
  - независимый стенд сравнения `benchmarks/` (`eval_ruspell`, `compare_models.py`, `render_charts.py`), результаты `benchmarks/results.json`, `benchmarks/RESULTS.md` и Light/Dark SVG-графики `assets/{benchmark,pipeline}-{light,dark}.svg`;
  - золотые наборы `tests/golden/{golden_layout,golden_guardrails,golden_typos,golden_zero_harm}.tsv`, тест модели `TestBundledModelGate` и 4 проверяемых Go-примера `examples/01..04`.

### Исправлено

- Сохранение загруженной модели при вызове `LoadTable` через zero-copy клоны `WithWhitelist` / `WithOverrides` (убраны промежуточные карты, `validSet` и `words` переиспользуются атомарно за O(1) с откатом при ошибке).
- Строгая проверка `Load(dir)`, пустого `fs.FS`, `schema_version`, SemVer `engine_min_version`, `SHA-256` и счётчиков `manifest.json`.
- Детерминированное ранжирование и индексация (`freq DESC, word ASC`), расчёт `Confidence` до усечения `MaxCandidates` и воздержание от автоправки при точной ничьей в `ProfileSafe`.
- Защита известных валидных слов в `ProfileBalanced` (до появления контекстных биграмм в `v0.2.0`), изоляция `FixLayout` от пользовательских `WithOverrides` и разрыв контекста раскладки на границах строк/предложений (`ghbdtn.\nНа рисунке ось z`).
