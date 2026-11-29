# Дорожная карта `ruspell`

> **Статус:** `v0.1.0-dev` (стадия проектирования, бенчмарк-каркаса и подготовки старта `v0.1.0`, 2026-11-29)
> **Контур:** открытый open-source проект (MIT), сателлит экосистемы [rulemma](https://github.com/DimaKorshikov/rulemma)
> **Стек:** единое ядро Go `stdlib` (0 зависимостей) → `C-ABI (ABI=1)` + `WASM` → Python (`PyPI`/`conda-forge`), TS/JS (`npm`), PHP (`Composer`), C# (`NuGet`), Java/Kotlin (`Maven`), CLI

---

## 1. Миссия, архитектура и границы ответственности

`ruspell` — быстрый, предсказуемый, безопасный для брендов и технических терминов корректор русских опечаток, неверной раскладки клавиатуры и склеек/разделений слов, работающий локально на CPU без GPU и внешних зависимостей.

**Принцип «не делать монстра»:**
- Внутри `ruspell`:
  - защитный слой Zero-Harm (не трогать валидные слова, числа с единицами, артикулы, URL, римские цифры, пользовательский белый список брендов и терминов);
  - детектор и корректор раскладки EN↔RU (`ghbdtn` → `привет`, включая смешанные и частично битые запросы с защитой английских слов и брендов);
  - исправление склеенных и разорванных слов (`купитьтелефон` → `купить телефон`, `в ме сте` → `вместе`) и подсветка повторов подряд (`на на Кипр`);
  - компактный индекс удалений (SymSpell + Bloom-фильтр) в плоских байтовых аренах Go без GC-указателей с самого старта (`v0.1.0`, по опыту `rulemma v0.4`);
  - вероятностный скоринг Noisy Channel: квантованные униграммы и биграммы (MPHF) + матрица ошибок ЙЦУКЕН и частых русских фонетических/орфографических замен;
  - профили строгости (`ProfileSafe` — максимальный Precision / минимум ложных правок, `ProfileBalanced` — баланс для общих текстов и запросов);
  - структурированный вывод `Check(text)` с координатами `Pos`, `Len`, `Row`, `Col`, `Word`, `Candidates`, `Kind` (`typo|layout|split|merge|repeat`) и `Confidence` + прозрачные опции (`IgnoreDigits`, `IgnoreURLs`, `IgnoreUppercase`, `IgnoreLatin`, `IgnoreRomanNumerals`, `IgnoreCapitalization`, `FindRepeatWords`, `ByWords`);
  - единая модель загрузки `LoadFS` / `LoadMemory` / `LoadTable` (ленивая дозагрузка таблиц в WASM) и zero-copy overlay `WithWhitelist` / `WithOverrides` (общие read-only арены без копирования десятков МБ памяти).
- Строго вне `ruspell`:
  - морфология, лемматизация, склонение (`rulemma`);
  - индексный фонетический матчинг справочников брендов/организаций (`rufuzzy`);
  - нейросети (FredT5/M2M100/BERT, PyTorch, ONNX) — для задач, где нужны 100-миллисекундные трансформеры на GPU, есть `ai-forever/sage`;
  - пунктуация, стилистика и синтаксический рерайт предложений;
  - закрытые коммерческие белые списки брендов и отраслевые словари частот (подключаются пользователем извне поверх открытого ядра через `WithWhitelist` / `WithOverrides`).

---

## 2. Логика версионирования и правила обратной совместимости

`ruspell` следует единому стандарту экосистемы `rulemma` ([Semantic Versioning 2.0.0](https://semver.org/lang/ru/) + [Keep a Changelog 1.1.0](https://keepachangelog.com/ru/1.1.0/)) с **четырьмя версионируемыми контрактами**:

| Контракт | Где фиксируется | Правила инкремента и совместимости |
|---|---|---|
| **Версия движка** | `version.go` (`Version`) | До `v1.0.0`: `0.X.0` — крупный этап, `0.X.Y` — багфиксы и калибровка весов без слома API. Расширение Go API строго через `Options` / `With*` и именованные `struct`; контроль `apidiff` против прошлого тега |
| **C-ABI контракт** | `version.go` (`ABIVersion = 1`) | Строго append-only (`ruspell_*`). С первого дня C-ABI экспортируются `ruspell_abi_version()`, `ruspell_version()` и `ruspell_free_str()` (для совместимости с Windows `win_amd64`). Все обёртки (Python, Node FFI, PHP, C#, Java) проверяют ABI при загрузке |
| **Схема бинарной модели** | `version.go` (`ModelSchemaVersion = 1`) | Бинарный заголовок файла модели и `model/manifest.json` проверяют `ModelSchemaVersion` и `engine_min_version`. Код обратно совместим с моделями без биграмм (работает в униграммном режиме) |
| **Версия частотной модели** | `model/manifest.json` (`model_version: YYYY.MM.N`, SHA-256) | Обновляется при пересборке частотника/защитного словаря; детерминированная воспроизводимость результатов |

**Дополнительные инженерные инварианты (перенесены из опыта `rulemma`):**
- **Python API (`0` pip-зависимостей):** новые параметры только keyword-only после `*`; защита от `os.fork()` через `_LOADED_PID` с явным `RuntimeError` и автотестами (`fork-after-load` / `spawn`); однопроходный батчевый API с чанкингом (`50k`).
- **Обязательный контроль качества при каждом релизе (`make release-check` + CI):**
  - единая синхронизация версий, `manifest.json` (SHA-256 и счётчики), цифр в `README.md` с `benchmarks/results.json`, `CHANGELOG.md` и чистота git (`tools/release_check.py`);
  - `go vet ./...`, `go test -v -race ./...`, золотые тесты `tests/golden/`, прогон всех примеров `examples/01..N` и валидация Jupyter-тетрадок `examples/notebooks/*.ipynb` (`make test-examples`);
  - обязательный отчёт **«Исправлено (`Fix Rate / P / R / F1`) vs Испорчено (`Broken Rate`)»** на открытых эталонах `RUSpellRU`, `MultidomainGold` и `RuSpellGold` + `bench_gate` (нет деградации скорости `> -10%` и RSS `> +10%`).

---

## 3. Карта конкурентов по языкам и контуры бенчмарков

Подробный разбор всех конкурентов и протокол замеров см. в [docs/research/2026-11-29-cross-language-competitors-and-bindings.md](docs/research/2026-11-29-cross-language-competitors-and-bindings.md).

### 3.1. С кем сравниваем `ruspell` в каждом языке

| Экосистема | Основные конкуренты для сравнения | Главные слабости конкурентов на русском |
|---|---|---|
| **Python** *(контур 1, каждый релиз)* | `JamSpell`, `Hunspell` (`pyenchant`/`spylls`), `symspellpy`, `pyspellchecker`, `autocorrect`, `pyaspeller` + ориентиры `SAGE` (`FredT5`, `GPT-4`) и `Яндекс.Спеллер` | `JamSpell` сломан на Python 3.12+ (SWIG), `138–341 МБ` RAM, `P = 25.7%` на `MultidomainGold`; `Hunspell` даёт `Broken Rate 3–7%`; у `symspellpy` нет RU-модели/ЙЦУКЕН/раскладки; нейросети и LLM медленны/дороги и требуют GPU |
| **Go** *(контур 1, нативный)* | `sajari/fuzzy`, `snapp-incubator/go-symspell`, cgo-обёртки к `Hunspell` | Нет готового русского частотника, раскладки, склеек и Zero-Harm; cgo ломает кросс-компиляцию и WASM |
| **TypeScript / JS (`npm`)** *(контур 2, Волна 1)* | `nspell + dictionary-ru`, `typo-js`, `spell-checker-js`, `spellchecker-wasm`, `convert-layout`, `yaspeller`/`yandex-speller` | Либо слепая замена раскладки (`convert-layout` ломает бренды), либо тяжёлый словарный Hunspell без контекста, либо облачный API с лимитами |
| **PHP 8.x (`Composer`)** *(контур 2, Волна 1)* | `ext-pspell` (удалён из ядра PHP 8.4 → PECL), `ext-enchant`, `tigitz/php-spellchecker` (CLI-обёртка к Hunspell/Aspell/LanguageTool) | Нет быстрого локального движка без внешних бинарников/демонов и боли установки на PHP 8.4+ |
| **C# / .NET (`NuGet`)** *(контур 2, Волна 2)* | `WeCantSpell.Hunspell`, `NHunspell`, `SymSpell` (.NET) | Словарный Hunspell без контекста/раскладки или «голый» SymSpell без русской модели и Zero-Harm |
| **Java / Kotlin (`Maven`)** *(контур 2, Волна 2)* | `LanguageTool`, `Apache Lucene DirectSpellChecker`, `Hunspell JNA` | `LanguageTool` требует `1–4 ГБ` JVM heap; Lucene привязан к своему индексу и не чинит раскладку/склейки |
| **Rust (`crates.io`) / C++** *(по спросу, Волна 3)* | `zspell`, `spellbook`/`hunspell-rs`, `symspell_rs`, `Nuspell`/`Hunspell` | Словарные движки без контекста или алгоритмы без готовой русской модели и Zero-Harm |

### 3.2. Честные эталоны и Gate-критерии

Данные и эталоны — строго лицензионно чистые (без скрейпинга или дистилляции проприетарных облачных API вроде Яндекс.Спеллера / СБ ОРФО™):
- **Открытые ручные эталоны (`eval`, скачиваются в `benchmarks/data/`):**
  - **AI Forever `SAGE` (`MIT`):** `RUSpellRU` (`2 008` пар), `MultidomainGold` (`4 107` пар, 7 доменов), `MedSpellChecker`, `GitHubTypoCorpusRu`;
  - **`RuSpellGold` (`Apache-2.0`):** `1 711` пар;
  - **Открытые регрессионные наборы репозитория (`tests/golden/`):** `golden_layout.tsv`, `golden_guardrails.tsv`, `golden_typos.tsv`, `golden_split_merge.tsv`, `golden_zero_harm.tsv` и 50 контрастных пар `safe` vs `balanced`.
- **Чистые источники для построения открытой частотной модели:**
  - Агрегированные квантованные частоты (1-граммы и 2-граммы) чистой письменной русской речи (наружу только числовые таблицы, без сырых текстов и без шумных автосубтитров речи);
  - Очищенный морфологический словарь валидных словоформ на базе открытого `rulemma` (225k+ форм, включая слой живого современного русского 2018–2026) как опора Zero-Harm;
  - Синтетический генератор русских ошибок (ЙЦУКЕН, фонетика, перестановки, раскладка, склейки) для калибровки весов `P(typo | w)`.
- **Изолированные замеры (`benchmarks/compare_models.py`):** каждый конкурент запускается в отдельном подпроцессе (честный пик RSS и холодный старт), результаты сохраняются в `benchmarks/results.json`, откуда строятся `benchmarks/RESULTS.md` и Light/Dark SVG-графики `assets/*-{light,dark}.svg`.

**Критерии прохождения Gate:**
1. **Gate 1 (`v0.1.0` — Zero-Harm + раскладка EN↔RU + униграммный SymSpell на аренах):**
   - Раскладка EN↔RU: точность `> 98%` при `Broken Rate < 0.2%` на смешанных RU/EN запросах (не ломает `apple`, `bosch`, `xiaomi`, `iphone`!).
   - Скорость: `> 100 000` слов/с в одном потоке Go, память модели `< 35 МБ` (плоские байтовые арены без GC).
2. **Gate 2 (`v0.2.0` — биграммная MPHF-модель + склейки/разделения + ЙЦУКЕН/фонетика + CLI):**
   - Превзойти `JamSpell` и `Hunspell` на `RUSpellRU` (`F1 > 45–55%`, против `36.9%` у `JamSpell` и `33.0%` у `Hunspell`) и `MultidomainGold` (`F1 > 36–45%`, против `28.0%` и `23.0%`) при **существенно более высоком Precision**;
   - **Zero-Harm:** `Broken Rate < 0.5%` на чистом контрольном наборе (включая редкие слова, бренды и современную лексику 2018–2026);
   - Память полной модели с биграммами `< 50–80 МБ` RAM (`2–5×` компактнее `JamSpell` с его `138–341 МБ`) и скорость `> 30 000–50 000` слов/с на CPU.

---

## 4. Этапы развития (`v0.1.0` → `v1.0.0`)

### Этап 0 — Инициализация, ресёрч и стандарт качества ✅ (2026-11-29)
- Создан репозиторий (MIT, Go `1.23`, `go.mod`, `version.go`, `CHANGELOG.md`, `ROADMAP.md`, `Makefile`).
- Проведены два базовых исследования:
  - [docs/research/2026-11-29-landscape-and-architecture.md](docs/research/2026-11-29-landscape-and-architecture.md) — рынок, точные метрики `SAGE`, архитектура `JamSpell` / `Яндекс.Спеллера`, выбор Go;
  - [docs/research/2026-11-29-cross-language-competitors-and-bindings.md](docs/research/2026-11-29-cross-language-competitors-and-bindings.md) — карта конкурентов во всех 8 экосистемах (Python, Go, JS/TS, PHP, C#, Java, Rust, Cloud), свободные имена во всех 5 реестрах, протокол 2-контурного бенчмарка и волны биндингов.

### Этап 1 — `v0.1.0`: Каркас качества, Zero-Harm, раскладка EN↔RU и униграммный SymSpell на аренах
- **Инфраструктура качества с первого дня:** `tools/release_check.py`, `CONTRIBUTING.md`, `.github/workflows/ci.yml`, `tests/golden/` (`golden_layout.tsv`, `golden_guardrails.tsv`, `golden_typos.tsv`, `golden_zero_harm.tsv`).
- **Публичный Go API (`ruspell.go`, `options.go`):** `Fix(text)`, `FixLayout(text)`, `Check(text) Result` (координаты `Pos/Len/Row/Col`, `Kind`, `Confidence`, `Candidates`, флаги `IgnoreDigits`, `IgnoreURLs`, `IgnoreUppercase`, `IgnoreLatin`, `IgnoreRomanNumerals`, `IgnoreCapitalization`, `FindRepeatWords`, `ByWords`), `LoadFS`/`LoadMemory`/`LoadTable`, zero-copy `WithWhitelist`/`WithOverrides`.
- **Guardrails (`guard.go`):** классификатор неприкосновенных токенов — URL, email, хештеги, числа и числа+единицы (`256гб`, `12в`), артикулы/модели (`RTX-4070`, `WD-40`), римские цифры, КАПС, белый список и опора на очищенный словарь валидных форм `rulemma` (включая слой 2018–2026).
- **Корректор раскладки (`layout.go`):** детектор ЙЦУКЕН↔QWERTY (символьные биграммы + словарь) с защитой английских слов и латинских брендов.
- **Униграммный SymSpell + ЙЦУКЕН/фонетика (`arena.go`, `symspell.go`, `error_model.go`):** delete-индекс (`maxEdit=2`) поверх плоских байтовых арен без GC-указателей + Bloom-фильтр + взвешенная матрица ошибок + `model/manifest.json` (`tools/update_manifest.py`).
- **Контур 1 бенчмарка (`benchmarks/`):** изолированные замеры на `RUSpellRU`, `MultidomainGold`, `RuSpellGold` и `Zero-Harm` против `JamSpell`, `Hunspell`, `symspellpy`, `pyspellchecker`, `autocorrect` (плюс опциональный `--with-yandex` и ориентиры `SAGE`/`GPT-4`) + `benchmarks/render_charts.py` (Light/Dark SVG).
- **Первые проверяемые примеры (`examples/01..03`, Go + `tests/test_examples.py`):** `01_layout_fixer`, `02_zero_harm_guardrails`, `03_typo_correction_basics`.
- **Проверка Gate 1 + релизный бриф и анонс.**

### Этап 2 — `v0.2.0`: Контекстные биграммы (MPHF), склейка/разделение, профили и потоковый CLI
- **Сжатая языковая модель (`lm_mphf.go`):** Minimal Perfect Hash (CHD / RecSplit) + 16-битный проверочный хэш + 16-битные логарифмически квантованные частоты для униграмм и биграмм в плоской арене без GC; Kneser-Ney / Stupid Backoff для окна `±1..2`.
- **Склейки и разрывы (`segment.go`):** `купитьтелефон` → `купить телефон`, `в ме сте` → `вместе` с проверкой прироста правдоподобия и защитой валидных сложных слов (`электросамокат`, `видеокарта`).
- **Профили строгости (`ProfileSafe`, `ProfileBalanced`) и внешние оверлеи:** zero-copy `WithWhitelist` / `WithOverrides` + 50 контрастных пар `safe` vs `balanced`.
- **Потоковый CLI (`cmd/ruspell`):** режимы `fix`, `layout`, `check --json`, `tsv --workers N`, `version`, `info`.
- **Примеры (`examples/04..07`):** `04_split_and_merge`, `05_safe_vs_balanced_profiles`, `06_custom_whitelist_and_overrides`, `07_go_and_cli_pipeline`.
- **Проверка Gate 2 + обновление SVG-графиков (`version-evolution`, `benchmark`, `pipeline`) + релизный бриф.**

### Этап 3 — `v0.3.0`: Стабильный C-ABI (`ABI=1`), Python `ctypes`, WASM и Jupyter-тетрадки
- **Стабильный C-ABI (`capi/`, `ABIVersion=1`):** append-only экспорт (`ruspell_abi_version`, `ruspell_version`, `ruspell_free_str`, `ruspell_load`, `ruspell_fix`, `ruspell_fix_batch`, `ruspell_fix_layout`, `ruspell_check`).
- **Python-пакет (`python/ruspell/`, 0 pip-зависимостей):** `ctypes`, проверка ABI, защита от `os.fork()` (`_LOADED_PID` + тесты `fork`/`spawn`), батчевый API с чанкингом, keyword-only опции.
- **WebAssembly (`cmd/ruspell-wasm`, `make build-wasm`):** 3 профиля по схеме `rulemma` — `ruspell-thin.wasm` (раскладка + `LoadMemory`/`LoadTable` по `fetch()`), `ruspell-core.wasm` (раскладка + компактный униграммный SymSpell).
- **Примеры (`examples/08..10`) и 5 Jupyter-тетрадок (`examples/notebooks/01..05.ipynb` с Google Colab):**
  - локальные примеры: `08_jamspell_hunspell_migration`, `09_batch_million_queries`, **`10_ruspell_to_rulemma_pipeline`**;
  - Colab-тетрадки (с автовалидацией в `tests/test_examples.py`: `outputs: []`, `compile()`, без секретов): быстрый старт, Zero-Harm для e-commerce, склейки и профили, сквозной конвейер `ruspell → rulemma`, батч CSV/TSV и HTTP API.

### Этап 4 — `v0.5.0`: Публикация в PyPI (`pip install ruspell`) и `conda-forge`
- 5 предсобранных wheels (`py3-none-<plat>`: Linux `manylinux_2_28` x86_64/aarch64, macOS arm64/x86_64, Windows `win_amd64`) + `sdist` через GitHub Actions OIDC Trusted Publishing (`license = "MIT"`, `setuptools>=77`, тест установки из `/tmp` без Go).
- Версионированная раздача компактных моделей с проверкой SHA-256 через `manifest.json`.
- Подача рецепта (`recipe.yaml`, `go-cgo`) в `conda-forge/staged-recipes`.
- *Важно:* собранные на этом этапе артефакты (`.so/.dylib/.dll` под 5 платформ + `.wasm`) становятся общей базой для всех языковых волн ниже без дублирования логики.

### Этап 5 — `v0.6.0` (Волна 1 биндингов): TypeScript / JavaScript (`npm`) и PHP 8.x (`Packagist / Composer`)
Контур: **`[PUBLIC: ruspell]`** — максимальный охват веб-разработчиков и e-commerce в РФ минимальной ценой.
- **#1 ⭐ TypeScript / JavaScript (`npm i ruspell`):**
  - тонкая TS-обёртка с полными `.d.ts` типами поверх готового `ruspell-thin.wasm` / `ruspell-core.wasm` — работает в браузере, Next.js/Astro, Node.js 22/24, Bun, Deno и Cloudflare/Vercel Edge без `node-gyp` и компиляторов;
  - **боевой dogfooding на [rulemma.ru](https://rulemma.ru/) (`/tools/keyboard-layout/`, `/tools/spellcheck/`):** перевод фронтенда браузерных инструментов с ручной обвязки `wasm_exec.js` / Web Worker на официальный `npm`-пакет `ruspell` (обкатка Astro/Vite, Web Worker, Cache Storage и всех браузеров на живом трафике; при этом в браузерном npm/WASM остаётся только открытое ядро и базовая модель, а расширенные коммерческие белые списки живут строго на сервере в HTTP API);
  - **Контур 2 бенчмарка (JS):** `ruspell` (WASM) vs `nspell + dictionary-ru`, `typo-js`, `spell-checker-js`, `convert-layout` (размер бандла, старт, скорость, `F1`, `Broken Rate`, раскладка).
- **#2 PHP 8.x (`composer require ruspell/ruspell`):**
  - встроенный `PHP FFI` (~150 строк поверх `libruspell.so` — закрывает боль удаления `ext-pspell` из ядра PHP 8.4) + лёгкий HTTP-клиент к `rulemma.ru/v1/*` для shared-хостинга без FFI;
  - **Контур 2 бенчмарка (PHP):** `ruspell` (FFI) vs `tigitz/php-spellchecker` (Hunspell CLI) vs `ext-enchant`.

### Этап 6 — `v0.7.0` (Волна 2 биндингов): C# / .NET (`NuGet`), Java / Kotlin (`Maven`) и Node/Bun native FFI
Контур: **`[PUBLIC: ruspell]`** — выход в корпоративный бэкенд, ритейл и highload Node/Bun.
- **#3 C# / .NET 8–10 (`NuGet`):** стандартный `[LibraryImport]` P/Invoke к `libruspell.dll/.so/.dylib` (совместимо с Native AOT, без C++/CLI) + бенчмарк против `WeCantSpell.Hunspell` и `SymSpell` (.NET).
- **#4 Java / Kotlin (`Maven Central`):** стабильный Panama FFM API (`java.lang.foreign`, Java 22+/25 LTS) напрямую к `libruspell.so` без JNI + бенчмарк против `LanguageTool` (показывая 20–50× выигрыш по RAM) и `Lucene DirectSpellChecker`.
- **Серверный Node.js / Bun / Deno native FFI (`ruspell-native` / автовыбор):** `bun:ffi` / `Deno.dlopen` / `koffi` поверх готовых бинарников `.so/.dylib/.dll` + сравнение с WASM-вариантом на батче 100k запросов.

### Этап 7 — `v0.8+` (Волна 3 по спросу) и `v1.0.0` (Заморозка контракта)
- **#5 Rust (`crates.io`) и C/C++ (по реальному запросу):** `ruspell-sys` + safe-обёртка поверх `capi/libruspell.h`; тот же C-хедер открывает путь к UDF для **PostgreSQL / ClickHouse**.
- **Поисковые движки (по спросу):** плагин-анализатор для **Elasticsearch / OpenSearch**.
- **1С, Ruby, Swift, Dart (Flutter):** единый OpenAPI HTTP-клиент к `rulemma.ru/v1/*` или self-hosted Docker-контейнер (без распыления на нативные биндинги).
- **`v1.0.0`:** боевая обкатка на реальных потоках поисковых запросов и текстов; заморозка `Go API`, `ABIVersion = 1`, `ModelSchemaVersion = 1`.
