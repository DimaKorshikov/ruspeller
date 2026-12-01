# Changelog

Все заметные изменения в `ruspell` фиксируются в этом файле.
Формат основан на [Keep a Changelog](https://keepachangelog.com/ru/1.1.0/), а проект следует [Semantic Versioning 2.0.0](https://semver.org/lang/ru/).

## [Unreleased]

## [0.3.0] - 2026-12-01

Стабильный кросс-языковой слой **C-ABI (`ABI=1`)**, нативный **Python-пакет `ruspell`** (`ctypes`, `0` pip-зависимостей) для промышленных пакетных и потоковых конвейеров и два профиля **WebAssembly** (`thin` и `core`). Качество и Zero-Harm сохранены 1-в-1 относительно `v0.2.0` (`RUSpellRU F1 60.52%`, `Broken 0.212%`; `MultidomainGold F1 49.41%`, `Broken 0.475%`), а пакетная обработка `fix_batch` из Python достигает **`1.41M слов/с`** (`138.3k строк/с`) на 50k строк.

### Добавлено

- **Стабильный C-ABI (`capi/libruspell.h`, `capi/capi.go`, `ABIVersion = 1`):**
  - публичный C-заголовок `capi/libruspell.h` (под контролем git, исключён из `*.h`) с явными длинами буферов `(const char*, size_t)`, thread-local диагностикой `ruspell_last_error()` и освобождением памяти строго через `ruspell_free_str()`;
  - lossless-сохранение встроенных NUL-байтов (`\0`) в текстовых вызовах, запрет `\0` в путях, строгая проверка UTF-8 (`RUSPELL_ERR_UTF8`), идемпотентный `ruspell_free_engine()` под конкурентной нагрузкой;
  - zero-copy оверлеи (`ruspell_with_options`, `ruspell_with_whitelist`, `ruspell_with_whitelist_file`, `ruspell_with_overrides_json` с проверкой одиночных UTF-16 суррогатов, `ruspell_with_overrides_file`), интроспекция `ruspell_stats_json`;
  - высокоскоростной бинарный framing для батчей (`ruspell_fix_batch_framed`, `ruspell_fix_layout_batch_framed` — безопасно для `\n`, `\t`, emoji и `\0`, `workers <= 0` → авто) и атомарный потоковый `ruspell_fix_tsv_file` (запись через временный файл, проверка `Flush`/`Close` и `os.SameFile`, сохранение прежнего выходного файла при ошибке);
  - тест настоящего C-потребителя `tests/capi_consumer_test.c` (`cc -Wall -Wextra -Werror -pthread`, 12 проверок включая `pthreads`-стресс конкурентного `fix`/`free_engine` и изоляцию thread-local `ruspell_last_error()`), встроенный в `make test-capi` и CI; сборка с `-trimpath -buildvcs=false` (без путей сборочной машины и лишнего символа `main`).
- **Аддитивные расширения Go API (`options.go`, `ruspell.go`; обратная совместимость с `v0.2.0` для именованных литералов и обращений к полям — в `Correction` добавлены `UTF16Pos` и `UTF16Len`):**
  - поля `Correction.UTF16Pos` и `Correction.UTF16Len` (вычисляются за один линейный проход `O(len(text))`, 0 аллокаций) для точной индексации в JS/WASM/C#/Java на тексте с emoji и переносами строк;
  - `Engine.WithWhitelistFile`, `Engine.WithOverridesFile`, `Engine.FixBatchWithOptions`, `Engine.FixLayoutBatch`, `Engine.CheckBatchWithOptions` и детерминированный `Engine.Fingerprint()` (однозначный length-prefixed SHA-256 отпечаток версии, всех полей `Options`, метаданных манифеста, канонических дайджестов всех активных таблиц и оверлеев — пригоден как самостоятельный ключ кеша).
- **Нативный Python-пакет (`python/ruspell/`, `pyproject.toml`, `setup.py`, `MANIFEST.in`, `0` pip-зависимостей):**
  - клиент `RuSpell` с context manager, строгой проверкой контракта (`abi_version`, строгий SemVer 2.0.0 в `min_version` и `strict_version`, `version_info()`, `stats()`, `manifest`, нативный `profile` в `fingerprint`), keyword-only опциями, `fix`, `fix_layout`, `check`, `fix_batch`, `fix_layout_batch`, `fix_tsv`, zero-copy `with_whitelist*`/`with_overrides*`;
  - защита от `os.fork()` после загрузки Go CGO (`_LOADED_PID` → явный `RuntimeError` без deadlock в дочернем процессе и безопасный `close()`/`__del__`), подтверждена подпроцессными тестами `fork` и `spawn` в `tests/test_python_api.py`;
  - платформенный wheel (`py3-none-linux_x86_64`, `5.93 МиБ`, `platlib`-корень, строго одна копия `model/`, SPDX `MIT AND BSD-3-Clause AND CC-BY-SA-3.0 AND Unicode-3.0` + PEP 639 `license-files` с уведомлением Go SDK в `THIRD_PARTY_LICENSES`), жёсткий отказ сборки при отсутствии библиотеки или файла модели, проверен циклом `sdist → wheel` и установкой в чистый venv с запуском из `/tmp` (`tests/test_packaging.py`).
- **WebAssembly (`cmd/ruspell-wasm/`, `make build-wasm`, `tests/test_wasm.py`):**
  - `ruspell-thin.wasm` (`0.85 МиБ` gzip-9 + `4.2 КиБ` `wasm_exec.js`): только раскладка `EN↔RU` и защитные правила, старт в браузерном Web Worker `40 мс`, первый ответ `7.5 мс`, память WASM `25.8 МиБ`;
  - `ruspell-core.wasm` (`1.07 МиБ` gzip-9): мгновенный старт раскладки + загрузка таблиц модели по запросу в Web Worker (`ruspellInit`, `ruspellLoadTable`, `ruspellCall` с буквальной обработкой любых строк включая JSON, типизированным объектом опций и валидацией `Uint8Array` и бюджетов до аллокации); сквозная проверка координат `utf16_pos`/`utf16_len` в Node.js (`String.prototype.slice`) и Playwright Chromium.
- **Примеры, тетрадка и CI:**
  - запускаемые Python-примеры `examples/06_python_quickstart` и `examples/07_python_batch_and_whitelist`, 2-я Colab-тетрадка `examples/notebooks/02_python_bindings_and_batch.ipynb`, обновлённые `Makefile`, `.github/workflows/ci.yml` и расширенная проверка версий/ABI в `tools/release_check.py`;
  - переносимость `tests/test_manifest_tools.py` для систем без Linux `RENAME_EXCHANGE` (закрыто P2 из аудита `v0.2.0`).

## [0.2.0] - 2026-11-30

Контекстные биграммы без указателей GC, сегментация склеенных и разорванных слов (`1→2`, дефисы по словарю, `2→1` и `3→1`), 50 контрастных пар профилей `ProfileSafe` vs `ProfileBalanced` и потоковый CLI (`cmd/ruspell`). На независимых наборах `AI Forever SAGE` (оценщик `v2.0`) качество в `ProfileSafe` выросло с `46.35%` до **`60.52%` F1** (`Precision 78.58%`, `Broken Rate 0.212%`) на `RUSpellRU` и с `41.87%` до **`49.41%` F1** (`Precision 62.82%`, `Broken Rate 0.475%`) на `MultidomainGold` при установившемся RSS **`42.5 МиБ`** и скорости **`192 446 слов/с`**.

### Добавлено

- **Контекстная биграммная модель (`lm_bigram.go`, `model/bigrams.tsv.gz`, модель `2026.11.3`):**
  - 500 000 чистых квантованных письменных русских биграмм (строго пары из проверенного словаря + однобуквенные служебные слова + обобщённый числовой токен `<num>`, 64-уровневая логарифмическая сетка, `2.78 МиБ` на диске);
  - компактная 48-битная radix-таблица `compactBigramTable` по 5 байт на биграмму (~`2.75 МиБ` RAM, 0 GC-указателей, 0 аллокаций на поиск, измеренная доля ложных совпадений `0/100 000` в `TestBigramTableEmpiricalFPRAndZeroAlloc`);
  - биграммный реранкинг кандидатов SymSpell (`Stupid Backoff`) и узкая высокоточная контекстная дезамбигуация редких форм с пропуском удвоенной согласной при строгом контекстном подтверждении (`лампа 60 ват → лампа 60 ватт`, `драгоценный метал и камень → драгоценный металл и камень`, при 100% сохранении `он метал копье`, `купить вату`, `со сменной обувью`, `В соре нашли старую монету`);
  - полная поддержка `bigrams.tsv[.gz]` в `LoadFS`, `LoadMemory`, `LoadTable` (как overlay и в атомарном 3-табличном staged `manifest.json`) с сохранением обратной совместимости: `v0.2.0` штатно загружает модели `v0.1.x` без биграмм, а новая модель с биграммами требует `engine_min_version = "0.2.0"`.
- **Сегментация склеек и разрывов (`segment.go`):**
  - разделение `1→2` (`KindSplit`): биграммные и длинные склейки (`купитьтелефон → купить телефон`, `незнаю → не знаю`, `небыло → не было`, `потомучто → потому что`, `вообщем`/`вобщем → в общем`, `всмысле → в смысле`, `еслиб → если б`, `ктож → кто ж`) с защитой русских префиксоидов (`автомойка`, `самоочистки`, `видеокарта`, `электросамокат`);
  - словарная вставка дефисов по `40 223` каноническим дефисным формам OpenCorpora в `valid_words.fc.gz` (`ктото → кто-то`, `ктолибо → кто-либо`, `изза → из-за`, `полюбому → по-любому`, `понастоящему → по-настоящему`);
  - склейки `2→1` и `3→1` (`KindMerge`): разорванные фрагменты (`в ме сте → вместе`), связанные дефисные частицы и предлоги (`кого нибудь → кого-нибудь`, `из под → из-под`, `из за → из-за`) и контекстные склейки (`по тому что → потому что`, `пол часа → полчаса`, `ни кого → никого`) с защитой контрастных раздельных фраз (`Я понял, что либо ты, либо я ошибаюсь`, `по тому пути`, `в том месте`, `что бы ни случилось`, `выдал и`, `час а`).
- **Аддитивное расширение Go API (`options.go`):** новые поля `Options.DisableBigrams`, `Options.DisableRealWordContext`, `Options.DisableSegmentation`, `Options.DisableSplit`, `Options.DisableMerge` (с нулевым дефолтом, включены по умолчанию) и `Stats.Bigrams` — 100% обратная совместимость с `v0.1.x`.
- **Потоковый CLI (`cmd/ruspell/`):**
  - подкоманды `fix`, `layout`, `check --json`, `tsv --workers N` (`--col`, `--keep-orig`, `--max-queue`, `--max-line-bytes`), `info`, `version`;
  - детерминированный порядок вывода при `--workers N` с ограниченным окном в полёте (`windowSem`), строгим лимитом длины строки (с корректной обработкой CRLF на границе 64 КиБ и одиночного `\r` перед EOF), валидацией флагов до загрузки модели, проверкой UTF-8 и мгновенным завершением без зависания при обрыве `stdout` (`broken pipe`) на открытом `stdin`, проверено `-race` тестами `workers=1 == workers=4` и `io.Pipe`.
- **Эталонные наборы, пример, сборка и расширенный бенчмарк:**
  - `tests/golden/golden_domain_clean.tsv` (`66` чистых доменных фраз, `0/66` поломок), `tests/golden/golden_split_merge.tsv` (`52` кейса `1→2`/`2→1`/дефисов/контекста) и `tests/golden/golden_profiles.tsv` (`50` контрастных пар `ProfileSafe` vs `ProfileBalanced` с 25 подтверждёнными расхождениями);
  - проверяемый пример `examples/05_cli_and_segmentation/`, живой CLI-тест в `tests/test_examples.py` и автотесты `tests/test_manifest_tools.py` (атомарная сборка модели и сохранение `engine_min_version >= 0.2.0` в `update_manifest.py`);
  - прямое сравнение с `symspellpy 6.10 LookupCompound` (`60.5%` vs `13.2%` F1; `0.21%` vs `25.12%` порчи) и монотонная 5-ступенчатая абляция в `benchmarks/compare_models.py` и `benchmarks/RESULTS.md`.

### Осознанные компромиссы `v0.2.0`

- **Реальные слова по контексту:** в `ProfileSafe` правка уже валидного слова ограничивается редкими формами вне верхних 65k униграмм при пропуске удвоенной согласной и только при числовом контексте (`<num>`) либо двустороннем биграммном подтверждении (`60 ват → 60 ватт`, `драгоценный метал и камень → драгоценный металл и камень`, при 100% сохранении `В соре нашли старую монету`, `Пустая сума для хлеба висела на крюке.`, `Старик оставил суму около печи.`, `Мы знали, что технологи придут завтра.`). Односторонние предложные/союзные замены и телеграфные запросы (`в метал корпусе`, `метал корпусе`) намеренно исключены из `ProfileSafe`, чтобы удержать `Broken Rate < 0.50%` на 7 доменах `MultidomainGold` (`0.475%`) и на чистом срезе полного `Fix` (`0.479%`).
- **Склейки без биграммы:** чтобы не резать новые составные слова и слова с приставками (`автомойка`, `самоочистки`, `подзарядка`), безбиграммное разделение `1→2` в `ProfileSafe` разрешено только для длинных частотных пар (`5+5` и `4+5`/`5+4` с высокой частотой) и блокирует продуктивные русские префиксоиды.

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

[Unreleased]: https://github.com/DimaKorshikov/ruspeller/compare/v0.3.0...HEAD
[0.3.0]: https://github.com/DimaKorshikov/ruspeller/compare/v0.2.0...v0.3.0
[0.2.0]: https://github.com/DimaKorshikov/ruspeller/compare/v0.1.1...v0.2.0
[0.1.1]: https://github.com/DimaKorshikov/ruspeller/compare/v0.1.0...v0.1.1
[0.1.0]: https://github.com/DimaKorshikov/ruspeller/releases/tag/v0.1.0
