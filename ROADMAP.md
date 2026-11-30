# Дорожная карта `ruspell`

> **Статус:** `v0.1.0` (выпущен 2026-11-29: Go-ядро, чистая 3-слойная модель `2026.11.1` на 3.02M защитных форм, независимый бенчмарк против 6 конкурентов, Light/Dark SVG-графики, 4 Go-примера и Google Colab тетрадка; следующий этап — `v0.2.0`)
> **Контур:** открытый open-source проект (MIT для кода; происхождение и условия словарной/частотной основы указываются отдельно в `model/manifest.json`), сателлит экосистемы [rulemma](https://github.com/DimaKorshikov/rulemma)
> **Стек:** единое ядро Go `stdlib` (0 зависимостей) → `C-ABI (ABI=1)` + `WASM` → Python (`PyPI`/`conda-forge`), TS/JS (`npm`), PHP (`Composer`), C# (`NuGet`), Java/Kotlin (`Maven`), CLI

---

## 1. Миссия, архитектура и границы ответственности

`ruspell` — быстрый, предсказуемый, безопасный для брендов и технических терминов корректор русских опечаток, неверной раскладки клавиатуры и склеек/разделений слов, работающий локально на CPU без GPU и внешних зависимостей.

**Принцип «не делать монстра»:**
- Внутри `ruspell`:
  - защитный слой Zero-Harm (не трогать валидные слова, числа с единицами, артикулы, URL, email, хештеги, римские цифры, пользовательский белый список брендов и терминов);
  - детектор и корректор раскладки EN↔RU (`ghbdtn` → `привет`, включая внутрисловную пунктуацию `gj;fkeqcnf`, `[jhjij`, `hf,jnf`, `k.,k.`, `'nj` и консервативный обратный `RU→EN` вроде `руддщ цщкдв → hello world`) с локализацией контекста в пределах фразы и защитой английских слов/брендов;
  - исправление склеенных и разорванных слов (`купитьтелефон` → `купить телефон`, `в ме сте` → `вместе`, этап `v0.2.0`) и подсветка повторов подряд (`на на Кипр`);
  - компактный индекс удалений (префиксный SymSpell + Bloom-фильтр) в плоских байтовых аренах Go без GC-указателей;
  - вероятностный скоринг Noisy Channel: квантованные униграммы (`v0.1`) и биграммы (`v0.2`) + матрица ошибок ЙЦУКЕН и частых русских фонетических/орфографических замен;
  - профили строгости (`ProfileSafe` — максимальный Precision, воздержание от автоправки при точной ничьей кандидатов; `ProfileBalanced` — более широкий recall на несловарных опечатках при сохранении защиты валидных слов до появления контекста);
  - структурированный вывод `Check(text)` с координатами `Pos`, `Len`, `Row`, `Col`, `Word`, `Candidates`, `Kind` (`typo|layout|split|merge|repeat|override`) и `Confidence` + прозрачные опции (`CheckDigits`, `CheckURLs`, `CheckRomanNumerals`, `IgnoreUppercase`, `IgnoreLatin`, `FindRepeatWords`, `ByWords`);
  - единая модель загрузки `Load` / `LoadFS` / `LoadMemory` / `LoadTable` со строгой проверкой `manifest.json` (`schema_version`, `engine_min_version`, `SHA-256`, `counts`, rollback при ошибке) и zero-copy overlay `WithWhitelist` / `WithOverrides` поверх общих read-only арен.
- Строго вне `ruspell`:
  - морфология, лемматизация, склонение (`rulemma`);
  - индексный фонетический матчинг справочников брендов/организаций (`rufuzzy`);
  - нейросети (FredT5/M2M100/BERT, PyTorch, ONNX) — для задач с GPU-трансформерами есть `ai-forever/sage`;
  - пунктуация, стилистика и синтаксический рерайт предложений;
  - закрытые коммерческие белые списки брендов и отраслевые словари частот (подключаются пользователем извне поверх открытого ядра через `WithWhitelist` / `WithOverrides`).

---

## 2. Логика версионирования и правила обратной совместимости

`ruspell` следует единому стандарту экосистемы `rulemma` ([Semantic Versioning 2.0.0](https://semver.org/lang/ru/) + [Keep a Changelog 1.1.0](https://keepachangelog.com/ru/1.1.0/)) с **четырьмя версионируемыми контрактами**:

| Контракт | Где фиксируется | Правила инкремента и совместимости |
|---|---|---|
| **Версия движка** | `version.go` (`Version`) | До `v1.0.0`: `0.X.0` — крупный этап, `0.X.Y` — багфиксы и калибровка весов без слома API. Расширение Go API строго через `Options` / `With*` и именованные `struct`; контроль `apidiff` против прошлого тега |
| **C-ABI контракт** | `version.go` (`ABIVersion = 1`, `v0.3.0+`) | Строго append-only (`ruspell_*`). Экспортируются `ruspell_abi_version()`, `ruspell_version()`, `ruspell_free_str()` и `ruspell_free_engine()`; все обёртки проверяют ABI при загрузке |
| **Схема модели** | `version.go` (`ModelSchemaVersion = 1`) | `Load`/`LoadFS`/`LoadMemory`/`LoadTable` строго проверяют `schema_version`, SemVer `engine_min_version`, `SHA-256` и `counts`. При ошибке догрузки сохраняется предыдущий рабочий снимок |
| **Версия частотной модели** | `model/manifest.json` (`model_version: YYYY.MM.N`, SHA-256) | Отдельно фиксирует происхождение 3 слоёв (униграммы, защитные формы, условия распространения) и контрольные суммы для детерминированной воспроизводимости |

**Обязательный контроль качества при каждом релизе (`make test` + `python3 tools/release_check.py --strict`):**
- Для стабильных (не `-dev`) версий и флага `--strict` отсутствие `model/manifest.json`, `benchmarks/results.json`, `benchmarks/RESULTS.md` или провал порога `Broken Rate` **блокирует выпуск**.
- Все Go-тесты проходят с `-count=1 -race ./...` (включая детерминизм при ничьих, идемпотентность и атомарность `LoadTable`), все примеры `examples/` и тетрадки `examples/notebooks/` проверяются по фактическому выводу в `tests/test_examples.py`.

---

## 3. Карта конкурентов по языкам, 3-слойная модель и контуры бенчмарков

Подробный разбор всех конкурентов и протокол замеров см. в [docs/research/2026-11-29-cross-language-competitors-and-bindings.md](docs/research/2026-11-29-cross-language-competitors-and-bindings.md).

### 3.1. Архитектура 3 слоёв открытой модели `v0.1.0`
1. **Слой кандидатов и частот (`unigrams.tsv.gz`):** агрегированные квантованные частоты чистой письменной русской речи, прошедшие валидацию против чистого канонического словаря (без сырых текстов СМИ, без шумных ASR-субтитров и без случайных опечаток).
2. **Слой защитных валидных форм (`valid_words.tsv.gz`):** только чистые канонические формы (OpenCorpora без OOV-опечаток + слой современного русского 2018–2026 + единицы СИ/IT) — **без** сырого импорта ключей лемматизатора, где могут встречаться частые опечатки (`манитор`, `аккамулятор`, `кросовки`, `телфон`). Проверяется двумя встречными тестами: «редкие/современные верные формы защищены» vs «типовые опечатки НЕ в `valid_words` и исправляются».
3. **Метаданные и атрибуция (`model/manifest.json`):** версия `YYYY.MM.N`, `schema_version`, `engine_min_version`, `counts`, `sha256` и явное разделение лицензии кода (`MIT`) и происхождения словарных/частотных таблиц.

### 3.2. Независимые эталоны и честный протокол замера
- **Открытые ручные эталоны (`eval`, скачиваются в `benchmarks/data/`):**
  - **AI Forever `SAGE` (`MIT`):** `RUSpellRU test` (`2 008` пар; `train` используется отдельно для калибровки, без утечки в `test`) и `MultidomainGold test` (`4 107` пар, 7 доменов);
  - **`RuSpellGold` (`Apache-2.0`, `1 711` пар):** все `1 711` пар целиком входят в `MultidomainGold` — публикуем отдельно как исторический 5-доменный срез, **не усредняя** оба набора как независимые;
  - **Контроль `Broken Rate` раскладки и чистых текстов:** `>= 1 500` независимых чистых запросов/предложений (статистическая верхняя 95%-я граница `< 0.2%` при `0` ошибок), с раздельным учётом направлений `EN→RU` и `RU→EN`, неверных замен на опечатках и порчи изначально правильных слов.
- **Обязательный минимум Контура 1 (5 участников, единый оценщик, изолированные подпроцессы):**
  1. `No-Op` (оставить ввод — нулевая линия);
  2. `ruspell` (`ProfileSafe` и `ProfileBalanced`);
  3. `Hunspell` (`ru_RU` с зафиксированным словарём и политикой выбора top-1);
  4. `JamSpell` (фиксированная модель или явный статус отказа сборки на Python 3.12+);
  5. `SymSpell` (`symspellpy` на тех же униграммах + опционально стандартный частотник SymSpell).
- **Внешние ориентиры:** `Яндекс.Спеллер` (строго как внешний eval-ориентир, без дистилляции ToS / СБ ОРФО™) и `SAGE FredT5` / `GPT-4` с явным разделением протоколов оценки (`ruspelleval` vs `ERRANT Spell`).

### 3.3. Чёткие Gate-критерии (без размытых вилок)

1. **Gate 1 (`v0.1.0` — надёжное ядро + чистая 3-слойная модель + независимый стенд):**
   - **Раскладка (`EN→RU` и `RU→EN` раздельно):** точность `EN→RU >= 98%` на регрессионном/валидационном наборе, `Broken Rate < 0.2%` на независимой чистой выборке `>= 1 500` строк (не ломает бренды, английские слова и обозначения вроде `ось z`).
   - **Униграммные опечатки (на независимом `RUSpellRU test` / `MultidomainGold test`):**
     - **Zero-Harm:** `Broken Rate < 0.5%` на чистых словах в `ProfileSafe`;
     - **Полезность униграммного ядра:** `ProfileSafe` **существенно обгоняет `Hunspell ru_RU` по Precision и F1** (минимум: `RUSpellRU F1 >= 42%` и `Precision >= 70%`, `MultidomainGold F1 >= 30%` и `Precision >= 55%` при `Broken Rate < 0.5%`).
   - **Раздельные бюджеты производительности и памяти (на реальной модели `v0.1.0`, 1 поток Go):**
     - вес модели на диске (`.tsv.gz`): `< 5 МБ`;
     - установившийся `HeapAlloc` / RSS после загрузки: `< 55 МБ`;
     - пиковый RSS при загрузке/построении индекса: `< 110 МБ`;
     - скорость на реальных текстах (`RUSpellRU`/`MultidomainGold`, 1 поток Go): `>= 80 000 слов/с`.
2. **Gate 2 (`v0.2.0` — контекстные биграммы + склейки/разрывы + профили + CLI):**
   - Превзойти `JamSpell` (`36.9%` / `28.0%`), `Hunspell` (`33.0%` / `23.0%`) и `SymSpell LookupCompound`:
     - **`RUSpellRU test`:** минимум `F1 >= 50%` (цель `>= 58%`) при `Precision >= 72%` (`ProfileSafe`);
     - **`MultidomainGold test`:** минимум `F1 >= 38%` (цель `>= 45%`) при `Precision >= 55%` (`ProfileSafe`);
   - **Zero-Harm:** `Broken Rate < 0.5%` на чистом контрольном наборе;
   - **Раздельные бюджеты памяти и скорости (с биграммами):** установившийся RSS `<= 80 МБ` (цель `<= 55 МБ`), скорость `>= 30 000 слов/с` (цель `>= 50 000 слов/с`), с отдельным замером вклада биграмм, склеек и сжатия (выбор MPHF / схемы сглаживания по результату замера).

---

## 4. Этапы развития (`v0.1.0` → `v1.0.0`)

### Этап 0 — Инициализация и ресёрч ✅ (2026-11-29)
- Репозиторий (MIT, Go `1.23`, `go.mod`, `version.go`, `CHANGELOG.md`, `ROADMAP.md`, `Makefile`).
- Исследования рынка, конкурентов во всех 8 экосистемах и протокола бенчмарков:
  - [docs/research/2026-11-29-landscape-and-architecture.md](docs/research/2026-11-29-landscape-and-architecture.md)
  - [docs/research/2026-11-29-cross-language-competitors-and-bindings.md](docs/research/2026-11-29-cross-language-competitors-and-bindings.md)

### Этап 1 — `v0.1.0`: Надёжное ядро, чистая 3-слойная модель и независимый стенд ✅ (2026-11-29)
- **Ядро Go (`doc.go`, `options.go`, `ruspell.go`, `memfs.go`, `tokenizer.go`, `guard.go`, `layout.go`, `error_model.go`, `arena.go`, `symspell.go`):** ✅ реализовано и покрыто регрессиями (`-count=1 -race`, детерминизм при ничьих, идемпотентность, строгая валидация `manifest.json` + rollback при ошибке `LoadTable`, 48-битный `compactValidSet` без GC-указателей, локализация контекста раскладки по фразам, `EN→RU` и консервативный `RU→EN`, защита латинских/русских аббревиатур, `TitleCase` имён в середине фразы, коллапс 3+ повторов букв).
- **Инфраструктура качества:** ✅ `tools/release_check.py --strict`, `tools/update_manifest.py --check`, `CONTRIBUTING.md`, `.github/workflows/ci.yml`, `.github/ISSUE_TEMPLATE/`, `tests/golden/` (`golden_layout.tsv`, `golden_guardrails.tsv`, `golden_typos.tsv`, `golden_zero_harm.tsv`), 4 проверяемых Go-примера `examples/01..04` и Google Colab тетрадка `examples/notebooks/01_spellcheck_and_benchmarks.ipynb` с проверкой в `tests/test_examples.py`.
- **Чистая 3-слойная модель `model/` (`2026.11.1`, `2.06 МБ`):** ✅ `65 000` чистых униграмм (`unigrams.tsv.gz`) + `2 957 123` защитных форм (`valid_words.fc.gz`, front-coded OpenCorpora без `Erro`/`Dist`/`Abbr` + современный русский 2018–2026 + CLDR единицы + стандартные RU-сокращения) + встречный тест `TestBundledModelGate` (`0/22` опечаток в `valid_words`, `21/21` опечаток чинится, `15/15` чистых фраз защищено).
- **Независимый стенд `benchmarks/` и Light/Dark SVG `assets/`:** ✅ прогнан на `RUSpellRU test` (2 008), `MultidomainGold test` (4 107), `RuSpellGold` (1 711 subset) и `2 020` чистых строках раскладки: `ruspell 0.1.0 Safe` — `RUSpellRU F1 = 44.0%` (`P = 64.7%`, `Broken = 0.21%`), `MultidomainGold F1 = 42.2%` (`P = 57.4%`, `Broken = 0.43%`), раскладка `EN→RU 22/22`, `RU→EN 4/4`, `Clean Broken = 0/2 020` (`0.000%`, Clopper-Pearson 95% upper `0.148%`), `443k слов/с` (1 поток Go), `40.4 МБ` RSS после загрузки (`33.5 МБ` Heap, `72.9 МБ` пик). Обходит `Hunspell` (+14.5/+15.9 п.п. F1, в 9–10× меньше порчи), `symspellpy`, `autocorrect` и `pyspellchecker`. *(Открытое расхождение с целевым `RUSpellRU P >= 70%` — `64.7%` из-за слитных фраз вроде `вообщем`/`ктото`, которые закрываются сегментацией `segment.go` в `v0.2.0`.)*

### Этап 2 — `v0.2.0`: Контекстные биграммы, склейка/разделение, профили и потоковый CLI
- **Контекстная биграммная модель (`lm_mphf.go`):** поэтапный замер простого биграммного скоринга → выбор оптимальной схемы сжатия (MPHF + проверочный отпечаток с контролем ложных совпадений) и сглаживания (Kneser-Ney / Stupid Backoff) по фактическому приросту F1/Precision и бюджету RAM.
- **Склейки и разрывы (`segment.go`):** `купитьтелефон` → `купить телефон`, `в ме сте` → `вместе` (операции `1→N` и `N→1`, защита сложных слов `электросамокат`, `видеокарта`), прямое сравнение с `SymSpell LookupCompound`.
- **Профили (`ProfileSafe`, `ProfileBalanced`) и контрастный набор:** 50 контрастных пар `safe` vs `balanced` (выделенная калибровка на `dev`).
- **Потоковый CLI (`cmd/ruspell`):** `fix`, `layout`, `check --json`, `tsv --workers N`, `version`, `info` + проверяемый CLI-пример `examples/07_go_and_cli_pipeline` в `tests/test_examples.py`.
- **Проверка Gate 2 + обновление SVG-графиков и релизный бриф.**

### Этап 3 — `v0.3.0`: Стабильный C-ABI (`ABI=1`), Python `ctypes`, WASM и Jupyter-тетрадки
- **Стабильный C-ABI (`capi/`, `ABIVersion=1`):** публичный заголовок `capi/libruspell.h` (исключён из `*.h` в `.gitignore`), явный жизненный цикл экземпляра (`ruspell_load` / `ruspell_free_engine` / `ruspell_free_str`), владение строками, тест C-потребителя и кросс-языковой тест совпадения координат на тексте с **emoji + переносом строки + многобайтовой кириллицей** (UTF-8 байты vs Unicode code points vs UTF-16 code units).
- **Python-пакет (`python/ruspell/`, 0 pip-зависимостей):** `ctypes`, проверка ABI, защита от `os.fork()` (`_LOADED_PID` + тесты `fork`/`spawn`), батчевый API с замеренным размером чанка, keyword-only опции.
- **WebAssembly (`cmd/ruspell-wasm`, `make build-wasm`):** 2 чётко определённых профиля — `ruspell-thin.wasm` (раскладка + `LoadMemory`/`LoadTable` по `fetch()`) и `ruspell-core.wasm` (раскладка + компактный униграммный SymSpell), выбор дополнительных профилей строго по измеренному gzip-размеру.
- **Примеры (`examples/08..10`) и Jupyter-тетрадки (`examples/notebooks/`):** привязаны к реально доступным артефактам сборки; `outputs: []` в git + проверка выполнения в чистом окружении.

### Этап 4 — `v0.5.0`: Дистрибуция в PyPI (`pip`) и `conda-forge` (`conda` / `mamba` / `pixi`)

Контур: **`[PUBLIC: ruspell]`** (публикуется только открытое ядро и базовая 3-слойная модель `model/`; имена `ruspell` и `ruspeller` на `2026-11-29` свободны на PyPI). Цель — установка одной командой `pip install ruspell` и `conda install -c conda-forge ruspell` без компилятора Go на Linux, macOS и Windows ещё до заморозки `v1.0.0`.

- **1. Подготовка пакета и переносимости:**
  - `MANIFEST.in` + проверка `sdist` (`python -m build --sdist` и установка из `.tar.gz` в чистом окружении): включить Go-исходники (`*.go`, `capi/`, `go.mod`), `model/unigrams.tsv.gz`, `model/valid_words.fc.gz`, `model/manifest.json`, `LICENSE`, `THIRD_PARTY_LICENSES` (атрибуция OpenCorpora `CC-BY-SA` / CLDR 49) и документацию.
  - `setup.py`: собирать `.so`/`.dylib`/`.dll` прямо в `self.build_lib / "ruspell"` (не засоряя `python/ruspell/` в дереве исходников) с флагами `-ldflags="-s -w"` (стрип символов, минус ~25–30% размера бинарника).
  - **Windows-совместимость (`win_amd64`):** сборка `libruspell.dll` через CGO + MinGW-w64 в GitHub Actions; освобождение строк строго через `ruspell_free_str` (т.к. `ctypes.CDLL(None)` на Windows недоступен), `os.add_dll_directory` и корректные UTF-8 пути.
  - `pyproject.toml` и отображение на PyPI: `license = "MIT"`, `setuptools>=77`, классификатор `Operating System :: Microsoft :: Windows`, проверка через `twine check`, абсолютные `raw.githubusercontent.com/DimaKorshikov/ruspeller/...` пути для ассетов PyPI-описания (локальные относительные `assets/*.svg` на PyPI не рендерятся).
- **2. Публикация в PyPI (`pip install ruspell`):**
  - **Одноразовая настройка владельца:** аккаунты с 2FA и **Pending Publishers (OIDC Trusted Publishing)** на `test.pypi.org` (`testpypi`) и `pypi.org` (`pypi`) для `DimaKorshikov/ruspeller` + `.github/workflows/release-pypi.yml` + GitHub Environments `testpypi` и `pypi` (без ручных API-токенов).
  - **GitHub Actions (`.github/workflows/release-pypi.yml`):** благодаря `ctypes` и тегу **`py3-none-<plat>`** один wheel на платформу покрывает Python `3.9–3.14` → всего **5 wheels + 1 sdist**:
    - Linux `manylinux_2_28_x86_64` и `manylinux_2_28_aarch64` (сборка в `manylinux`-контейнере + `auditwheel repair`, т.к. сырой `linux_x86_64` PyPI отклоняет);
    - macOS `macosx_11_0_arm64` (Apple Silicon) и `macosx_10_15_x86_64` (Intel);
    - Windows `win_amd64`;
    - исходный `sdist` (`ruspell-X.Y.Z.tar.gz`).
  - **Приёмка до продового PyPI:** каждый wheel устанавливается и тестируется на чистом раннере **без Go** из `/tmp` (включая `fork`/`spawn`-safety через `_LOADED_PID` и проверку SHA-256 `model/manifest.json`); сначала пробный прогон на **TestPyPI** (`pip install -i https://test.pypi.org/simple/ ruspell`), затем автопубликация по тегу `vX.Y.Z` через `pypa/gh-action-pypi-publish` + прикрепление wheels в GitHub Release.
- **3. Публикация в `conda-forge` (`conda install -c conda-forge ruspell`):**
  - **Предпосылка:** опубликованный тег `v0.5.0` на GitHub (tarball `archive/refs/tags/v0.5.0.tar.gz` или `sdist` на PyPI) и проверенная сборка на всех 5 платформах (отдельный аккаунт на `anaconda.org` не нужен).
  - **Рецепт (`recipe.yaml` v1 + `build.sh` / `bld.bat`):** компиляторы `${{ compiler('c') }}`, `${{ stdlib('c') }}` и **`${{ compiler('go-cgo') }}`** (нужен `-buildmode=c-shared`), `host`/`run: python >=3.9` (не `noarch`, т.к. пакет содержит нативную библиотеку), лицензия `MIT` + `THIRD_PARTY_LICENSES`, `extra.recipe-maintainers: [DimaKorshikov]`, smoke-тест импорта и `Fix` / `FixLayout`.
  - **Раздельные вехи:** (1) публикация PyPI → (2) форк `conda-forge/staged-recipes` и PR с `recipes/ruspell/` + зелёный CI по 5 платформам (`linux-64`, `linux-aarch64`, `osx-64`, `osx-arm64`, `win-64`) → (3) принятие сопровождающими и автоматическое создание `conda-forge/ruspell-feedstock` (дальнейшие релизы открывает `regro-cf-autotick-bot`).
  - **Пост-релиз:** добавить бейджи PyPI и `conda-forge` + команды `pip install` / `conda install` в `README.md` и релизный бриф для `rulemma.ru`.

### Этап 5 — `v0.6.0` (Волна 1 биндингов): TypeScript / JavaScript (`npm`) и PHP 8.x (`Packagist / Composer`)
Контур: **`[PUBLIC: ruspell]`** (переиспользует артефакты CI `.wasm` и `.so/.dylib/.dll`).
- **#1 ⭐ TypeScript / JavaScript (`npm i ruspell`):**
  - тонкая TS-обёртка (`.d.ts`) поверх `ruspell-thin.wasm` / `ruspell-core.wasm`;
  - пошаговая обкатка на [rulemma.ru](https://rulemma.ru/): собрать WASM → реализовать первый браузерный инструмент (`/tools/keyboard-layout/`, затем `/tools/spellcheck/`) → проверить npm-кандидат в браузере и Node.js → проверить паритет ответов с Go → проверить обновление кэша и откат (отдельная проверка рантаймов Bun / Deno / Cloudflare Workers из-за отличий загрузки WASM; приватные белые списки остаются строго в серверном HTTP API);
  - **Контур 2 бенчмарка (JS):** `ruspell` (WASM) vs `nspell + dictionary-ru`, `typo-js`, `spell-checker-js`, `convert-layout` (размер бандла, старт, расходы обёртки, `F1`, `Broken Rate`, раскладка);
  - **Опция Pyodide / JupyterLite (`v0.6.x`, после выпуска WASM и `npm`-пакета):** вместо несовместимого с Go нативного `wasm32-emscripten` (PEP 783) добавить лёгкий Python-адаптер (`sys.platform == "emscripten"` → вызов готового `ruspell-thin.wasm` / `ruspell-core.wasm` через JS-мост Pyodide `import js`), чтобы пакет ставился через `micropip` и работал в браузерных ноутбуках без сервера.
- **#2 PHP 8.x (`composer require ruspell/ruspell`):**
  - явно выбираемые режимы: локальный `PHP FFI` (~150 строк поверх `libruspell.so`, закрывает удаление `ext-pspell` из PHP 8.4) и опциональный HTTP-клиент (после появления серверных маршрутов API);
  - **Контур 2 бенчмарка (PHP):** `ruspell` (FFI) vs `tigitz/php-spellchecker` (Hunspell CLI) vs `ext-enchant`.

### Этап 6 — `v0.7.0` (Волна 2 биндингов): C# / .NET (`NuGet`), Java / Kotlin (`Maven`) и Node/Bun native FFI
- **#3 C# / .NET 8–10 (`NuGet`):** `[LibraryImport]` P/Invoke (Native AOT) + замеры установки, старта, накладных расходов и качества против `WeCantSpell.Hunspell` и `SymSpell` (.NET).
- **#4 Java / Kotlin (`Maven Central`):** Panama FFM (`java.lang.foreign`, Java 22+/25 LTS) + честные замеры установки, старта, фактического RAM и качества против `LanguageTool` и `Lucene DirectSpellChecker`.
- **Серверный Node.js / Bun / Deno native FFI:** `bun:ffi` / `Deno.dlopen` / `koffi` + замер разницы против WASM.

### Этап 7 — `v0.8+` (Волна 3 по спросу) и `v1.0.0` (Заморозка контракта)
- **Rust (`crates.io`) / C-UDF (PostgreSQL / ClickHouse) / Elasticsearch-OpenSearch плагин:** стартуют строго при появлении конкретного потребителя; 1С/Ruby/Swift/Dart — через OpenAPI HTTP-клиент / Docker.
- **`v1.0.0`:** проверенное обновление движка и модели с предыдущего тега, тест обратной совместимости, наблюдение доли отменённых/ошибочных автоправок на живом потоке, проверенный откат модели; заморозка `Go API`, `ABIVersion = 1`, `ModelSchemaVersion = 1`.
