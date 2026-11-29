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
  - плоские байтовые арены без GC-указателей + Bloom-фильтр + префиксный SymSpell delete-индекс (`arena.go`, `symspell.go`);
  - золотые наборы `tests/golden/golden_layout.tsv`, `tests/golden/golden_guardrails.tsv` и 3 проверяемых Go-примера `examples/01..03`.
